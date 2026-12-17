package ingressnginx

import (
	"context"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/muxer"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/utils/ptr"
)

// translate converts a model produced by Phase 1 into a Traefik dynamic.Configuration.
func (p *Provider) translate(ctx context.Context, mc *model) *dynamic.Configuration {
	conf := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers:           make(map[string]*dynamic.Router),
			Middlewares:       make(map[string]*dynamic.Middleware),
			Services:          make(map[string]*dynamic.Service),
			ServersTransports: make(map[string]*dynamic.ServersTransport),
		},
		TCP: &dynamic.TCPConfiguration{
			Routers:  make(map[string]*dynamic.TCPRouter),
			Services: make(map[string]*dynamic.TCPService),
		},
		TLS: &dynamic.TLSConfiguration{
			Options: make(map[string]tls.Options),
		},
	}

	lb := &dynamic.ServersLoadBalancer{}
	lb.SetDefaults()
	conf.HTTP.Services[unavailableServiceName] = &dynamic.Service{LoadBalancer: lb, Metadata: newServiceMetadata()}

	for _, k := range slices.Sorted(maps.Keys(mc.Certs)) {
		cp := mc.Certs[k]
		conf.TLS.Certificates = append(conf.TLS.Certificates, &tls.CertAndStores{
			CertFile: types.FileOrContent(cp.Cert),
			KeyFile:  types.FileOrContent(cp.Key),
		})
	}

	if mc.DefaultBackend != nil {
		var (
			serversTransportName string
			backendSources       []dynamic.KubernetesRef
		)
		if loc := mc.DefaultBackendLocation; loc != nil {
			backendSources = loc.BackendSources
			if loc.ServersTransport != nil && loc.ServersTransportName != "" {
				serversTransportName = loc.ServersTransportName
				addServersTransport(conf, loc)
			}
		}

		conf.HTTP.Services[defaultBackendName] = buildService(mc.DefaultBackend, serversTransportName, backendSources...)

		rt := &dynamic.Router{
			EntryPoints: p.NonTLSEntryPoints,
			Rule:        `PathPrefix("/")`,
			RuleSyntax:  "default",
			Priority:    math.MinInt32,
			Service:     defaultBackendName,
			Metadata:    newMetadata(),
		}
		rtTLS := &dynamic.Router{
			EntryPoints: p.TLSEntryPoints,
			Rule:        `PathPrefix("/")`,
			RuleSyntax:  "default",
			Priority:    math.MinInt32,
			Service:     defaultBackendName,
			TLS:         &dynamic.RouterTLSConfig{},
			Metadata:    newMetadata(),
		}

		registered := p.addNonTLSRouter(conf, defaultBackendName, rt)
		conf.HTTP.Routers[defaultBackendTLSName] = rtTLS

		// Apply the full middleware stack from the ingress location annotations to
		// both catch-all routers, so options like enable-cors, custom-headers,
		// rate-limits, redirects, etc. configured on a "spec.defaultBackend only"
		// ingress reach its catch-all routers.
		if loc := mc.DefaultBackendLocation; loc != nil {
			rt.Metadata = loc.metadata()
			rtTLS.Metadata = loc.metadata()

			if registered {
				p.applyMiddlewares(mc, loc, defaultBackendName, rt, conf)
			}
			p.applyMiddlewares(mc, loc, defaultBackendTLSName, rtTLS, conf)
		}
	}

	for _, pt := range mc.PassthroughBackends {
		backend, ok := mc.Backends[pt.BackendName]
		if !ok {
			log.Ctx(ctx).Error().Msgf("Passthrough backend %q not found in metamodel", pt.BackendName)
			continue
		}

		lb := &dynamic.TCPServersLoadBalancer{}
		for _, ep := range backend.Endpoints {
			lb.Servers = append(lb.Servers, dynamic.TCPServer{Address: ep.Address})
		}

		addTCPService(conf, pt.BackendName, &dynamic.TCPService{LoadBalancer: lb, Metadata: buildServiceMetadata(backend, pt.BackendSources...)})
		conf.TCP.Routers[pt.RouterKey] = &dynamic.TCPRouter{
			EntryPoints: p.TLSEntryPoints,
			Rule:        fmt.Sprintf("HostSNI(%q)", pt.Hostname),
			RuleSyntax:  "default",
			Service:     pt.BackendName,
			TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
			Metadata:    newMetadata(pt.Sources...),
		}
	}

	wildcardHosts := modelWildcardHosts(mc)

	for _, srv := range mc.Servers {
		if srv.AuthTLSError != "" {
			p.addAuthTLSErrorRouters(ctx, mc, srv, conf)
			continue
		}

		for _, loc := range srv.Locations {
			if loc.ServersTransport != nil && loc.ServersTransportName != "" {
				addServersTransport(conf, loc)
			}

			backend, ok := mc.Backends[loc.BackendName]
			if !ok {
				log.Ctx(ctx).Error().Msgf("Backend %q not found for location %s%s", loc.BackendName, srv.Hostname, loc.Path)
				continue
			}

			primarySvcName := loc.BackendName
			primarySvc := buildServiceWithLocConfig(backend, loc.ServersTransportName, loc.Config, loc.BackendSources...)
			addService(conf, primarySvcName, primarySvc)

			routerSvcName := primarySvcName
			canarySvcName := primarySvcName + "-canary"
			var routerSources []dynamic.KubernetesRef
			if loc.Canary != nil {
				canaryBackend, ok := mc.Backends[loc.Canary.BackendName]
				if ok {
					canaryWRRName := primarySvcName + "-wrr"

					canarySvc := buildServiceWithLocConfig(canaryBackend, loc.ServersTransportName, loc.Config, slices.Concat(loc.BackendSources, loc.Canary.BackendSources)...)
					addService(conf, canarySvcName, canarySvc)

					addService(conf, canaryWRRName, &dynamic.Service{
						Weighted: &dynamic.WeightedRoundRobin{
							Sticky: buildSticky(loc.Config, "wrr"),
							Services: []dynamic.WRRService{
								{Name: primarySvcName, Weight: new(loc.Canary.WeightTotal - loc.Canary.Weight)},
								{Name: canarySvcName, Weight: new(loc.Canary.Weight)},
							},
						},
						Metadata: newServiceMetadata(slices.Concat(loc.BackendSources, loc.Canary.Sources)...),
					})
					routerSvcName = canaryWRRName
					routerSources = loc.Canary.Sources
				}
			}

			rule := buildRule(srv.Hostname, loc)
			priority := exactHostPriority(srv.Hostname, rule, wildcardHosts)

			var routerKey string
			if loc.IsIngressDefaultBackend {
				routerKey = makeKey(loc.Namespace, loc.IngressName) + fmt.Sprintf("-rule-%d-default-backend", loc.RuleIndex)
			} else {
				routerKey = makeKey(loc.Namespace, loc.IngressName) + fmt.Sprintf("-rule-%d-path-%d", loc.RuleIndex, loc.LocationIndex)
			}

			rt := &dynamic.Router{
				EntryPoints: p.NonTLSEntryPoints,
				Rule:        rule,
				RuleSyntax:  "default",
				Priority:    priority,
				Service:     routerSvcName,
				Metadata:    loc.metadata(slices.Concat(routerSources, loc.UseRegexSources)...),
			}

			// TODO: in case we want to add the unavailable service only when it is used this should be done here.
			if loc.Error {
				rt.Service = unavailableServiceName
			}

			registered := p.addNonTLSRouter(conf, routerKey, rt)

			if !loc.Error && registered {
				p.applyMiddlewares(mc, loc, routerKey, rt, conf)
				applyFromToWwwRedirect(loc, routerKey, rt, conf)
				applyAppRootRedirect(loc, routerKey, rt, conf)
			}

			// An ssl-passthrough host is served over TCP on the TLS entryPoints, so it gets no TLS router at all.
			var rtTLS *dynamic.Router
			if !loc.SSLPassthrough {
				rtTLS = &dynamic.Router{
					EntryPoints: p.TLSEntryPoints,
					Rule:        rule,
					RuleSyntax:  "default",
					Priority:    priority,
					Service:     routerSvcName,
					TLS: &dynamic.RouterTLSConfig{
						Options: srv.TLSOptionName,
					},
					Metadata: loc.metadata(slices.Concat(routerSources, loc.UseRegexSources)...),
				}

				if srv.TLSOption != nil {
					conf.TLS.Options[srv.TLSOptionName] = *srv.TLSOption
				}

				if loc.Error {
					rtTLS.Service = unavailableServiceName
				}

				conf.HTTP.Routers[routerKey+"-tls"] = rtTLS

				if !loc.Error {
					p.applyMiddlewares(mc, loc, routerKey+"-tls", rtTLS, conf)
					applyFromToWwwRedirect(loc, routerKey+"-tls", rtTLS, conf)
					applyAppRootRedirect(loc, routerKey+"-tls", rtTLS, conf)
				}
			}

			derivedPriority := priority
			if derivedPriority != 0 {
				derivedPriority++
			}

			if loc.Canary != nil && loc.Canary.RequiresCanaryRouter() {
				canaryKey := routerKey + "-canary"
				canaryRouter := &dynamic.Router{
					EntryPoints: rt.EntryPoints,
					Rule:        appendCanaryRule(rule, loc.Canary),
					RuleSyntax:  rt.RuleSyntax,
					Priority:    derivedPriority,
					Service:     canarySvcName,
					Metadata:    withRouterSources(rt.Metadata, loc.Canary.Sources...),
				}
				if p.addNonTLSRouter(conf, canaryKey, canaryRouter) {
					p.applyMiddlewares(mc, loc, canaryKey, canaryRouter, conf)
				}

				if rtTLS != nil {
					canaryKeyTLS := canaryKey + "-tls"
					canaryRouterTLS := &dynamic.Router{
						EntryPoints: rtTLS.EntryPoints,
						Rule:        appendCanaryRule(rule, loc.Canary),
						RuleSyntax:  rtTLS.RuleSyntax,
						Priority:    derivedPriority,
						Service:     canarySvcName,
						TLS:         rtTLS.TLS,
						Metadata:    withRouterSources(rtTLS.Metadata, loc.Canary.Sources...),
					}
					conf.HTTP.Routers[canaryKeyTLS] = canaryRouterTLS
					p.applyMiddlewares(mc, loc, canaryKeyTLS, canaryRouterTLS, conf)
				}
			}

			if loc.Canary != nil && loc.Canary.RequiresNonCanaryRouter() {
				nonCanaryKey := routerKey + "-non-canary"
				nonCanaryRouter := &dynamic.Router{
					EntryPoints: rt.EntryPoints,
					Rule:        appendNonCanaryRule(rule, loc.Canary),
					RuleSyntax:  rt.RuleSyntax,
					Priority:    derivedPriority,
					Service:     primarySvcName,
					Metadata:    withRouterSources(rt.Metadata, loc.Canary.Sources...),
				}
				if p.addNonTLSRouter(conf, nonCanaryKey, nonCanaryRouter) {
					p.applyMiddlewares(mc, loc, nonCanaryKey, nonCanaryRouter, conf)
				}

				if rtTLS != nil {
					nonCanaryKeyTLS := nonCanaryKey + "-tls"
					nonCanaryRouterTLS := &dynamic.Router{
						EntryPoints: rtTLS.EntryPoints,
						Rule:        appendNonCanaryRule(rule, loc.Canary),
						RuleSyntax:  rtTLS.RuleSyntax,
						Priority:    derivedPriority,
						Service:     primarySvcName,
						TLS:         rtTLS.TLS,
						Metadata:    withRouterSources(rtTLS.Metadata, loc.Canary.Sources...),
					}
					conf.HTTP.Routers[nonCanaryKeyTLS] = nonCanaryRouterTLS
					p.applyMiddlewares(mc, loc, nonCanaryKeyTLS, nonCanaryRouterTLS, conf)
				}
			}
		}
	}

	return conf
}

// addNonTLSRouter registers a router on the non-TLS entryPoints,
// unless non-TLS routers are disabled.
func (p *Provider) addNonTLSRouter(conf *dynamic.Configuration, key string, rt *dynamic.Router) bool {
	if p.DisableNonTLSRouters {
		return false
	}
	conf.HTTP.Routers[key] = rt
	return true
}

// addService registers the service, and keeps the sources of the service it replaces:
// the locations of an Ingress sharing a backend share its services.
func addService(conf *dynamic.Configuration, name string, svc *dynamic.Service) {
	if existing, ok := conf.HTTP.Services[name]; ok && existing.Metadata != nil {
		svc.Metadata.Merge(existing.Metadata)
	}

	conf.HTTP.Services[name] = svc
}

// addTCPService registers the service, and keeps the sources of the service it replaces:
// the passthrough hosts sharing a backend share its service.
func addTCPService(conf *dynamic.Configuration, name string, svc *dynamic.TCPService) {
	if existing, ok := conf.TCP.Services[name]; ok && existing.Metadata != nil {
		svc.Metadata.Merge(existing.Metadata)
	}

	conf.TCP.Services[name] = svc
}

// addServersTransport registers the serversTransport of the location, which the locations of an Ingress share.
func addServersTransport(conf *dynamic.Configuration, loc *location) {
	conf.HTTP.ServersTransports[loc.ServersTransportName] = loc.ServersTransport
}

// newMetadata returns the metadata of an object built for the resource of the first of the given sources.
func newMetadata(sources ...dynamic.KubernetesRef) *dynamic.Metadata {
	if len(sources) == 0 {
		return &dynamic.Metadata{Kubernetes: &dynamic.KubernetesMetadata{}}
	}

	return k8s.NewMetadata(sources[0], sources[1:]...)
}

// newServiceMetadata returns the metadata of a service built for the resource of the first of the given sources.
func newServiceMetadata(sources ...dynamic.KubernetesRef) *dynamic.ServiceMetadata {
	if len(sources) == 0 {
		return &dynamic.ServiceMetadata{Kubernetes: &dynamic.KubernetesServiceMetadata{}}
	}

	return k8s.NewServiceMetadata(sources[0], sources[1:]...)
}

// withServiceSources returns a copy of metadata with the given parts of Kubernetes resources, or nil when metadata is nil.
func withServiceSources(metadata *dynamic.ServiceMetadata, sources ...dynamic.KubernetesRef) *dynamic.ServiceMetadata {
	if metadata == nil {
		return nil
	}

	metadata = metadata.DeepCopy()
	metadata.Kubernetes.Sources.Add(sources...)

	return metadata
}

// metadata returns the metadata of an object built from the location, and from the given parts of Kubernetes resources.
func (l *location) metadata(sources ...dynamic.KubernetesRef) *dynamic.Metadata {
	return newMetadata(slices.Concat(l.Sources, sources)...)
}

// withRouterSources returns a copy of metadata with the given parts of Kubernetes resources.
func withRouterSources(metadata *dynamic.Metadata, sources ...dynamic.KubernetesRef) *dynamic.Metadata {
	metadata = metadata.DeepCopy()
	metadata.Kubernetes.Sources.Add(sources...)

	return metadata
}

func buildServiceMetadata(b *backend, sources ...dynamic.KubernetesRef) *dynamic.ServiceMetadata {
	// The primary resource is the backend Service, or the Ingress declaring the backend when the Service is missing.
	metadata := withServiceSources(b.Metadata, sources...)
	if metadata == nil {
		metadata = newServiceMetadata(sources...)
	}
	metadata.Kubernetes.ServicePort = b.ServicePort

	return metadata
}

func buildService(backend *backend, serversTransportName string, sources ...dynamic.KubernetesRef) *dynamic.Service {
	lb := &dynamic.ServersLoadBalancer{}
	lb.SetDefaults()

	if serversTransportName != "" {
		lb.ServersTransport = serversTransportName
	}

	svc := &dynamic.Service{
		LoadBalancer: lb,
		Metadata:     buildServiceMetadata(backend, sources...),
	}
	for _, ep := range backend.Endpoints {
		svc.LoadBalancer.Servers = append(svc.LoadBalancer.Servers, dynamic.Server{
			URL:    fmt.Sprintf("http://%s", ep.Address),
			Fenced: ep.Fenced,
		})
	}

	return svc
}

func buildServiceWithLocConfig(backend *backend, serversTransportName string, locCfg IngressConfig, sources ...dynamic.KubernetesRef) *dynamic.Service {
	lb := &dynamic.ServersLoadBalancer{}
	lb.SetDefaults()

	if serversTransportName != "" && len(backend.Endpoints) > 0 {
		lb.ServersTransport = serversTransportName
	}

	lb.Sticky = buildSticky(locCfg, "")

	if upstreamHashBy := ptr.Deref(locCfg.UpstreamHashBy, ""); upstreamHashBy != "" {
		lb.Strategy = dynamic.BalancerStrategyHRW
		lb.NginxUpstreamHashBy = upstreamHashBy
	}

	scheme := parseBackendProtocol(ptr.Deref(locCfg.BackendProtocol, "HTTP"))
	svc := &dynamic.Service{
		LoadBalancer: lb,
		Metadata:     buildServiceMetadata(backend, sources...),
	}
	for _, ep := range backend.Endpoints {
		svc.LoadBalancer.Servers = append(svc.LoadBalancer.Servers, dynamic.Server{
			URL:    fmt.Sprintf("%s://%s", scheme, ep.Address),
			Fenced: ep.Fenced,
		})
	}

	return svc
}

func appendCanaryRule(rule string, c *canaryConfig) string {
	var rules []string
	if c.Header != "" {
		switch {
		case c.HeaderValue == "" && c.HeaderPattern != "":
			rules = append(rules, fmt.Sprintf("HeaderRegexp(%q, %q)", c.Header, c.HeaderPattern))
		case c.HeaderValue != "":
			rules = append(rules, fmt.Sprintf("Header(%q, %q)", c.Header, c.HeaderValue))
		default:
			rules = append(rules, fmt.Sprintf(`Header(%q, "always")`, c.Header))
		}
	}

	if c.Cookie != "" {
		cookieRule := fmt.Sprintf(`HeaderRegexp("Cookie", %q)`,
			fmt.Sprintf(`(^|;\s*)%s=always(;|$)`, regexp.QuoteMeta(c.Cookie)))
		if c.Header != "" && c.HeaderValue == "" && c.HeaderPattern == "" {
			cookieRule = fmt.Sprintf("(%s && !%s)", cookieRule, fmt.Sprintf(`Header(%q, "never")`, c.Header))
		}
		rules = append(rules, cookieRule)
	}

	return fmt.Sprintf("(%s) && (%s)", rule, strings.Join(rules, " || "))
}

func appendNonCanaryRule(rule string, c *canaryConfig) string {
	var rules []string
	if c.Header != "" && c.HeaderValue == "" && c.HeaderPattern == "" {
		rules = append(rules, fmt.Sprintf(`Header(%q, "never")`, c.Header))
	}
	if c.Cookie != "" {
		rules = append(rules, fmt.Sprintf(`HeaderRegexp("Cookie", %q)`,
			fmt.Sprintf(`(^|;\s*)%s=never(;|$)`, regexp.QuoteMeta(c.Cookie))))
	}
	return fmt.Sprintf("(%s) && (%s)", rule, strings.Join(rules, " || "))
}

func appendLimitAllowlistRule(rule string, allowlist []string) string {
	quoted := make([]string, 0, len(allowlist))
	for _, cidr := range allowlist {
		quoted = append(quoted, fmt.Sprintf("%q", cidr))
	}

	return fmt.Sprintf("(%s) && ClientIP(%s)", rule, strings.Join(quoted, ", "))
}

// buildSticky returns a Sticky model if the affinity model is set to "cookie" and nil otherwise.
// It also appends the given nameSuffix to the cookie name if not empty.
func buildSticky(cfg IngressConfig, nameSuffix string) *dynamic.Sticky {
	if ptr.Deref(cfg.Affinity, "") != "cookie" {
		return nil
	}

	name := ptr.Deref(cfg.SessionCookieName, "INGRESSCOOKIE")
	if nameSuffix != "" {
		name += "-" + nameSuffix
	}

	return &dynamic.Sticky{
		Cookie: &dynamic.Cookie{
			Name:               name,
			Secure:             ptr.Deref(cfg.SessionCookieSecure, false),
			HTTPOnly:           true,
			SameSite:           strings.ToLower(ptr.Deref(cfg.SessionCookieSameSite, "")),
			MaxAge:             ptr.Deref(cfg.SessionCookieMaxAge, 0),
			Expires:            ptr.Deref(cfg.SessionCookieExpires, 0),
			Path:               new(ptr.Deref(cfg.SessionCookiePath, "/")),
			Domain:             ptr.Deref(cfg.SessionCookieDomain, ""),
			PreserveLeadingDot: true,
		},
	}
}

func (p *Provider) applyMiddlewares(mc *model, loc *location, routerKey string, rt *dynamic.Router, conf *dynamic.Configuration) {
	p.buildMiddlewareChain(mc, loc, routerKey, rt, conf, true)

	// Every router carrying the location middlewares needs its own limit exemption.
	p.applyLimitAllowlist(mc, loc, routerKey, rt, conf)
}

// applyLimitAllowlist adds a router matching the allowlisted client IPs, carrying the
// same middleware chain as rt without the rate and connection limits. Bypassing the
// limits with a dedicated router keeps the exemption in the routing layer, and covers
// limit-connections the same way nginx does by emptying the shared counting key.
func (p *Provider) applyLimitAllowlist(mc *model, loc *location, routerKey string, rt *dynamic.Router, conf *dynamic.Configuration) {
	if len(loc.LimitAllowlist) == 0 || !loc.hasLimits() {
		return
	}

	allowlistKey := routerKey + "-limit-allowlist"
	allowlistRouter := &dynamic.Router{
		EntryPoints:   rt.EntryPoints,
		Rule:          appendLimitAllowlistRule(rt.Rule, loc.LimitAllowlist),
		RuleSyntax:    rt.RuleSyntax,
		Service:       rt.Service,
		TLS:           rt.TLS,
		Observability: rt.Observability,
		Metadata:      rt.Metadata.DeepCopy(),
	}

	// The rule wrapping makes the allowlist rule longer than the rule it exempts, and
	// the default priority is the rule length: left implicit, the allowlist router
	// outranks unrelated routers of the same host and steals their traffic.
	priority := rt.Priority
	if priority == 0 {
		priority = httpmuxer.GetRulePriority(rt.Rule)
	}
	allowlistRouter.Priority = priority + 1

	conf.HTTP.Routers[allowlistKey] = allowlistRouter

	p.buildMiddlewareChain(mc, loc, allowlistKey, allowlistRouter, conf, false)
}

func (p *Provider) buildMiddlewareChain(mc *model, loc *location, routerKey string, rt *dynamic.Router, conf *dynamic.Configuration, withLimits bool) {
	if loc.SSLRedirectOnly && rt.TLS == nil {
		name := routerKey + "-redirect-scheme"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{
			RedirectScheme: &dynamic.RedirectScheme{Scheme: "https", ForcePermanentRedirect: true},
			Metadata:       loc.metadata(),
		}
		rt.Middlewares = []string{name}
	}

	if loc.AccessLog != nil {
		if rt.Observability == nil {
			rt.Observability = &dynamic.RouterObservabilityConfig{}
		}
		rt.Observability.AccessLogs = new(*loc.AccessLog)
	}

	if loc.CustomHTTPErrors != nil {
		e := loc.CustomHTTPErrors
		errorSvcName := e.ErrorServiceName
		if e.ErrorBackendName != "" {
			errorSvcName = "default-backend-" + routerKey
			if errBackend, ok := mc.Backends[e.ErrorBackendName]; ok {
				conf.HTTP.Services[errorSvcName] = buildServiceWithLocConfig(errBackend, "", loc.Config, loc.Sources...)
			}
		}
		headers := http.Header{
			"X-Namespaces":   {e.Namespace},
			"X-Ingress-Name": {e.IngressName},
			"X-Service-Name": {e.ServiceName},
			"X-Service-Port": {e.ServicePort},
		}
		name := routerKey + "-custom-http-errors"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{
			Errors: &dynamic.ErrorPage{
				Status:       e.Status,
				Service:      errorSvcName,
				NginxHeaders: &headers,
			},
			Metadata: loc.metadata(),
		}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.AppRoot != nil {
		name := routerKey + "-app-root"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{AppRoot: loc.AppRoot, Metadata: loc.metadata(loc.AppRootSources...)}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.CORS != nil {
		name := routerKey + "-cors"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{Headers: loc.CORS, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.Redirect != nil {
		name := routerKey + "-redirect"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{RedirectRegex: loc.Redirect, Metadata: loc.metadata(loc.UseRegexSources...)}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.BasicAuth != nil {
		name := routerKey + "-basic-auth"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{BasicAuth: loc.BasicAuth, URNRefs: loc.AuthURNRefs, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.DigestAuth != nil {
		name := routerKey + "-digest-auth"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{DigestAuth: loc.DigestAuth, URNRefs: loc.AuthURNRefs, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	// Mirrors the proxy_set_header Authorization "" directive ingress-nginx emits alongside basic
	// and digest auth. It is a service middleware because ingress-nginx still forwards the header
	// to the auth-url service, which Traefik reaches through a router middleware.
	if loc.BasicAuth != nil || loc.DigestAuth != nil {
		if svc, ok := conf.HTTP.Services[rt.Service]; ok {
			name := rt.Service + "-remove-authorization-header"
			middleware := &dynamic.Middleware{
				Headers:  &dynamic.Headers{CustomRequestHeaders: map[string]string{"Authorization": ""}},
				Metadata: loc.metadata(),
			}

			if existing, ok := conf.HTTP.Middlewares[name]; ok && existing.Metadata != nil {
				middleware.Metadata.Merge(existing.Metadata)
			}
			conf.HTTP.Middlewares[name] = middleware

			// The TLS and non-TLS routers of a location share the same service.
			if !slices.Contains(svc.Middlewares, name) {
				svc.Middlewares = append(svc.Middlewares, name)
			}
		}
	}

	if loc.Buffering != nil {
		name := routerKey + "-buffering"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{Buffering: loc.Buffering, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.IPAllowList != nil {
		name := routerKey + "-allowed-source-range"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{IPAllowList: loc.IPAllowList, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.RewriteTarget != nil {
		name := routerKey + "-rewrite-target"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{RewriteTarget: loc.RewriteTarget, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if withLimits {
		if loc.RateLimitRPM != nil {
			name := routerKey + "-limit-rpm"
			conf.HTTP.Middlewares[name] = &dynamic.Middleware{RateLimit: loc.RateLimitRPM, Metadata: loc.metadata()}
			rt.Middlewares = append(rt.Middlewares, name)
		}
		if loc.RateLimitRPS != nil {
			name := routerKey + "-limit-rps"
			conf.HTTP.Middlewares[name] = &dynamic.Middleware{RateLimit: loc.RateLimitRPS, Metadata: loc.metadata()}
			rt.Middlewares = append(rt.Middlewares, name)
		}

		if loc.LimitConnections != nil {
			name := routerKey + "-limit-connections"
			conf.HTTP.Middlewares[name] = &dynamic.Middleware{InFlightReq: loc.LimitConnections, Metadata: loc.metadata()}
			rt.Middlewares = append(rt.Middlewares, name)
		}
	}

	// The middleware is attached to the plaintext router as well, and not only to the TLS one:
	// it owns the Ssl-Client-* headers, and is what removes the values a client supplied for them.
	if loc.AuthTLSPassCert != nil {
		name := routerKey + "-pass-certificate-to-upstream"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{AuthTLSPassCertificateToUpstream: loc.AuthTLSPassCert, Metadata: loc.metadata(loc.AuthTLSPassCertSources...)}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if len(loc.ResolvedCustomHeaders) > 0 {
		name := routerKey + "-custom-headers"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{
			Headers:  &dynamic.Headers{CustomResponseHeaders: loc.ResolvedCustomHeaders},
			Metadata: loc.metadata(),
		}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.SnippetAuth != nil {
		name := routerKey + "-snippet"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{Snippet: loc.SnippetAuth, Metadata: loc.metadata(loc.ServerSnippetSources...)}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	// Apply upstream-vhost after auth so auth-signin uses the original request host.
	if loc.UpstreamVhost != nil {
		name := routerKey + "-vhost"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{UpstreamVHost: loc.UpstreamVhost, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if loc.Retry != nil {
		name := routerKey + "-retry"
		conf.HTTP.Middlewares[name] = &dynamic.Middleware{Retry: loc.Retry, Metadata: loc.metadata()}
		rt.Middlewares = append(rt.Middlewares, name)
	}

	if p.applyMiddlewareFunc != nil {
		if err := p.applyMiddlewareFunc(routerKey, rt, conf, loc.Config); err != nil {
			log.Error().Err(err).Str("router", routerKey).Msg("Error in ApplyMiddlewareFunc")
		}
	} else if ptr.Deref(loc.Config.EnableModSecurity, false) ||
		ptr.Deref(loc.Config.EnableOWASPCoreRules, false) ||
		ptr.Deref(loc.Config.ModSecuritySnippet, "") != "" ||
		ptr.Deref(loc.Config.ModSecurityTransactionID, "") != "" {
		log.Error().Str("router", routerKey).Msg("mod-security annotations require ApplyMiddlewareFunc to be set")
	}
}

func applyFromToWwwRedirect(loc *location, routerKey string, rt *dynamic.Router, conf *dynamic.Configuration) {
	if loc.FromToWwwRedirect == nil {
		return
	}

	f := loc.FromToWwwRedirect
	mwName := routerKey + "-from-to-www-redirect"
	conf.HTTP.Middlewares[mwName] = &dynamic.Middleware{
		RedirectRegex: &dynamic.RedirectRegex{
			// Anchored to prevent ReplaceAllString from rewriting past the leading URL.
			// The trailing slash is dropped to mirror ingress-nginx ngx_srv_redirect.lua.
			Regex:       `^(https?)://(?:\[[^/\]]*\]|[^/:]+)(:[0-9]+)?[^/]*/(.*?)/?$`,
			Replacement: fmt.Sprintf("$1://%s$2/$3", f.TargetHostname),
			StatusCode:  new(http.StatusPermanentRedirect),
		},
		Metadata: loc.metadata(),
	}

	// The redirect router does not carry the location middlewares (auth included),
	// so it must never reach the backend.
	conf.HTTP.Routers[routerKey+"-from-to-www-redirect"] = &dynamic.Router{
		EntryPoints:   rt.EntryPoints,
		Rule:          f.ExtraRouterRule,
		Priority:      rt.Priority,
		RuleSyntax:    "default",
		Middlewares:   []string{mwName},
		Service:       unavailableServiceName,
		TLS:           rt.TLS,
		Observability: rt.Observability,
		Metadata:      rt.Metadata.DeepCopy(),
	}
}

// applyAppRootRedirect registers the extra router matching "/" for the app-root
// middleware. The middleware itself is registered by applyMiddlewares.
func applyAppRootRedirect(loc *location, routerKey string, rt *dynamic.Router, conf *dynamic.Configuration) {
	if loc.AppRoot == nil || loc.AppRootExtraRouterRule == "" {
		return
	}

	// The redirect router does not carry the location middlewares (auth included),
	// so it must never reach the backend.
	conf.HTTP.Routers[routerKey+"-app-root-redirect"] = &dynamic.Router{
		EntryPoints:   rt.EntryPoints,
		Rule:          loc.AppRootExtraRouterRule,
		Priority:      rt.Priority,
		RuleSyntax:    "default",
		Middlewares:   []string{routerKey + "-app-root"},
		Service:       unavailableServiceName,
		TLS:           rt.TLS,
		Observability: rt.Observability,
		Metadata:      rt.Metadata.DeepCopy(),
	}
}

// buildAppRootRouterRule builds the rule of the extra "/" router carrying the app-root middleware.
// A host-less rule lands on the ingress-nginx catch-all server, which redirects "/" too.
func buildAppRootRouterRule(host string, aliases []string) string {
	if host == "" {
		return `Path("/")`
	}
	return fmt.Sprintf("%s && Path(%q)", buildHostRule(host, aliases), "/")
}

// addAuthTLSErrorRouters registers the routers answering 403 to every request for a host whose auth-tls-secret cannot be used.
// ingress-nginx returns 403 at the server level, before selecting a location, so none of the locations of the host,
// and none of their middlewares, ever handle a request, over HTTPS as well as over HTTP.
func (p *Provider) addAuthTLSErrorRouters(ctx context.Context, mc *model, srv *server, conf *dynamic.Configuration) {
	log.Ctx(ctx).Error().Msgf("Host %q answers 403: %s", srv.Hostname, srv.AuthTLSError)

	if _, exists := conf.HTTP.Services[forbiddenServiceName]; !exists {
		conf.HTTP.Services[forbiddenServiceName] = &dynamic.Service{
			Weighted: &dynamic.WeightedRoundRobin{
				Services: []dynamic.WRRService{
					{
						Name:   forbiddenServiceName,
						Status: new(http.StatusForbidden),
						Weight: new(1),
					},
				},
			},
		}
	}

	var rule string
	priority := math.MaxInt32
	if srv.Hostname != "" {
		// The host is matched before any path, so the routers of other servers with a longer rule must not win.
		rule = buildHostRule(srv.Hostname, serverAliases(srv))
	} else {
		// The default server only receives the requests for the hosts no other server matches,
		// and the routers it loses to have a lower priority than the routers of these hosts.
		rule = `PathPrefix("/")`
		priority = 1

		var hosts []string
		for _, other := range mc.Servers {
			if other.Hostname != "" {
				hosts = append(hosts, other.Hostname)
				hosts = append(hosts, serverAliases(other)...)
			}
		}
		slices.Sort(hosts)
		hosts = slices.Compact(hosts)

		if len(hosts) > 0 {
			rule += " && !" + buildHostRule(hosts[0], hosts[1:])
		}
	}

	// The hostname comes last, after the scheme, so that the names of two servers cannot collide:
	// as a suffix, "-tls" would give the same name to the TLS router of "foo" and to the other router of "foo-tls".
	routerKey, routerKeyTLS := "auth-tls-error-http", "auth-tls-error-https"
	if srv.Hostname != "" {
		routerKey += "-" + srv.Hostname
		routerKeyTLS += "-" + srv.Hostname
	}
	p.addNonTLSRouter(conf, routerKey, &dynamic.Router{
		EntryPoints: p.NonTLSEntryPoints,
		Rule:        rule,
		RuleSyntax:  "default",
		Priority:    priority,
		Service:     forbiddenServiceName,
	})
	conf.HTTP.Routers[routerKeyTLS] = &dynamic.Router{
		EntryPoints: p.TLSEntryPoints,
		Rule:        rule,
		RuleSyntax:  "default",
		Priority:    priority,
		Service:     forbiddenServiceName,
		TLS: &dynamic.RouterTLSConfig{
			Options: srv.TLSOptionName,
		},
	}

	// ingress-nginx answers 403 without configuring client auth on the server block,
	// so a host keeps a TLS option of its own, free of the client auth the default one may carry.
	if srv.Hostname != "" {
		tlsOption := tls.Options{}
		tlsOption.SetDefaults()
		conf.TLS.Options[srv.TLSOptionName] = tlsOption
	}
}

// serverAliases returns the sorted server-alias hostnames resolved for the locations of a server.
func serverAliases(srv *server) []string {
	var aliases []string
	for _, loc := range srv.Locations {
		aliases = append(aliases, loc.Aliases...)
	}
	slices.Sort(aliases)

	return slices.Compact(aliases)
}

// buildHostRule builds the host part of a router rule, covering the hostname and
// all the server-alias hostnames resolved for the location.
func buildHostRule(host string, aliases []string) string {
	hostRules := make([]string, 0, len(aliases)+1)
	for _, h := range append([]string{host}, aliases...) {
		hostRules = append(hostRules, fmt.Sprintf("Host(%q)", h))
	}

	if len(hostRules) > 1 {
		return "(" + strings.Join(hostRules, " || ") + ")"
	}

	return hostRules[0]
}

// wildcardHostPriorityOffset is larger than any rule length, so the routers of an exact host outrank the routers of a wildcard host covering it whatever the length of their rules.
const wildcardHostPriorityOffset = 1 << 20

// exactHostPriority returns the priority of a router of an exact host that a wildcard host covers.
// ingress-nginx selects the server block by name before looking at its locations, so an exact host must win over every wildcard host covering it.
func exactHostPriority(host, rule string, wildcardHosts []string) int {
	if host == "" || strings.Contains(host, "*") || !hostCoveredByWildcard(host, wildcardHosts) {
		return 0
	}

	return httpmuxer.GetRulePriority(rule) + wildcardHostPriorityOffset
}

func hostCoveredByWildcard(host string, wildcardHosts []string) bool {
	return slices.ContainsFunc(wildcardHosts, func(wildcard string) bool {
		return wildcard == "*" || muxer.DomainMatchHostExpression(host, wildcard)
	})
}

// modelWildcardHosts returns the wildcard host expressions of the servers and of their aliases.
func modelWildcardHosts(mc *model) []string {
	var hosts []string
	for _, srv := range mc.Servers {
		if strings.Contains(srv.Hostname, "*") {
			hosts = append(hosts, srv.Hostname)
		}

		for _, loc := range srv.Locations {
			for _, alias := range loc.Aliases {
				if strings.Contains(alias, "*") {
					hosts = append(hosts, alias)
				}
			}
		}
	}

	slices.Sort(hosts)
	return slices.Compact(hosts)
}

func buildRule(host string, loc *location) string {
	var rules []string

	if host != "" {
		rules = append(rules, buildHostRule(host, loc.Aliases))
	}

	if len(loc.Path) > 0 {
		pathType := ptr.Deref(loc.PathType, netv1.PathTypePrefix)

		regexPath := loc.Path
		if pathType == netv1.PathTypeImplementationSpecific {
			pathType = netv1.PathTypePrefix
			if hasAbsoluteRewriteTarget(loc) {
				regexPath = makeTrailingGroupOptional(loc.Path)
			}
		}

		switch pathType {
		case netv1.PathTypeExact:
			rules = append(rules, fmt.Sprintf("Path(%q)", loc.Path))
		case netv1.PathTypePrefix:
			if loc.UseRegex {
				rules = append(rules, fmt.Sprintf("PathRegexp(%q)", "(?i)^"+regexPath))
			} else {
				rules = append(rules, buildPrefixRule(loc.Path))
			}
		}
	}

	return strings.Join(rules, " && ")
}

// buildPrefixRule is a helper function to build a path prefix rule that matches path prefix split by `/`.
// For example, the paths `/abc`, `/abc/`, and `/abc/def` would all match the prefix `/abc`,
// but the path `/abcd` would not. See TestStrictPrefixMatchingRule() for more examples.
//
// "PathPrefix" in Kubernetes Gateway API is semantically equivalent to the "Prefix" path type in the
// Kubernetes Ingress API.
func buildPrefixRule(path string) string {
	if path == "/" {
		return `PathPrefix("/")`
	}
	path = strings.TrimSuffix(path, "/")
	return fmt.Sprintf("(Path(%q) || PathPrefix(%q))", path, path+"/")
}

// hasAbsoluteRewriteTarget reports whether the location's rewrite-target
// annotation is an absolute URL (e.g. https://bar.example.org/$1).
// With an absolute rewrite-target, requests that do not match the nginx
// location fall through to the implicit catch-all whose rewrite still issues
// the redirect, so nginx answers 302 for any path on the host. Traefik has no
// such catch-all: widening the route regex with makeTrailingGroupOptional
// approximates it for paths sharing the location prefix. With a non-absolute
// rewrite-target, the catch-all proxies to the default backend (404), so the
// route must not be widened.
func hasAbsoluteRewriteTarget(loc *location) bool {
	rewrite := ptr.Deref(loc.Config.RewriteTarget, "")
	if rewrite == "" {
		return false
	}
	parsed, err := url.Parse(rewrite)
	return err == nil && parsed.Scheme != ""
}

// makeTrailingGroupOptional converts an ImplementationSpecific regex path like /foo/(.*)
// into /foo(?:/(.*))? so it also matches the bare /foo (without trailing slash).
// Only applies when the path starts with a literal prefix (not a capture group),
// and the group opened after the last "/(" closes at the very end of the path:
// otherwise trailing literals (e.g. /foo/(.*)/bar) would become optional too.
func makeTrailingGroupOptional(path string) string {
	if strings.HasPrefix(path, "/(") {
		return path
	}
	idx := strings.LastIndex(path, "/(")
	if idx < 0 {
		return path
	}

	depth := 0
	for i := idx + 1; i < len(path); i++ {
		switch path[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(path)-1 {
				return path
			}
		}
	}
	if depth != 0 {
		return path
	}

	return path[:idx] + "(?:" + path[idx:] + ")?"
}
