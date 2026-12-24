package server

import (
	"context"
	"slices"
	"strings"

	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/observability/logs"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"github.com/traefik/traefik/v3/pkg/server/provider"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

// Aggregate merges the configurations of the providers into the configuration that the ConfigurationWatcher gives to its listeners.
func Aggregate(configurations dynamic.Configurations, defaultEntryPoints []string, strictTLSOptions bool) dynamic.Configuration {
	conf := mergeConfiguration(configurations.DeepCopy(), defaultEntryPoints)
	conf = applyModel(conf)
	if conf.HTTP != nil {
		conf.HTTP.Routers = resolveHTTPTLSOptions(conf.HTTP.Routers, strictTLSOptions)
	}

	return conf
}

func mergeConfiguration(configurations dynamic.Configurations, defaultEntryPoints []string) dynamic.Configuration {
	// TODO: see if we can use DeepCopies inside, so that the given argument is left
	// untouched, and the modified copy is returned.
	conf := dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers:           make(map[string]*dynamic.Router),
			Middlewares:       make(map[string]*dynamic.Middleware),
			Services:          make(map[string]*dynamic.Service),
			Models:            make(map[string]*dynamic.Model),
			ServersTransports: make(map[string]*dynamic.ServersTransport),
		},
		TCP: &dynamic.TCPConfiguration{
			Routers:           make(map[string]*dynamic.TCPRouter),
			Services:          make(map[string]*dynamic.TCPService),
			Middlewares:       make(map[string]*dynamic.TCPMiddleware),
			Models:            make(map[string]*dynamic.TCPModel),
			ServersTransports: make(map[string]*dynamic.TCPServersTransport),
		},
		UDP: &dynamic.UDPConfiguration{
			Routers:  make(map[string]*dynamic.UDPRouter),
			Services: make(map[string]*dynamic.UDPService),
		},
		TLS: &dynamic.TLSConfiguration{
			Stores:  make(map[string]traefiktls.Store),
			Options: make(map[string]traefiktls.Options),
		},
	}

	var defaultTLSOptionProviders []string
	var defaultTLSStoreProviders []string
	for pvd, configuration := range configurations {
		if configuration.HTTP != nil {
			for routerName, router := range configuration.HTTP.Routers {
				// If no entrypoint is defined, and the router has no parentRefs (i.e. is not a child router),
				// we set the default entrypoints.
				if len(router.EntryPoints) == 0 && router.ParentRefs == nil {
					log.Debug().
						Str(logs.RouterName, routerName).
						Strs(logs.EntryPointName, defaultEntryPoints).
						Msg("No entryPoint defined for this router, using the default one(s) instead")
					router.EntryPoints = slices.Clone(defaultEntryPoints)
				}

				// The `ruleSyntax` option is deprecated.
				// We exclude the "default" value to avoid logging it,
				// as it is the value used for internal models and computed rules.
				if router.RuleSyntax != "" && router.RuleSyntax != "default" {
					log.Warn().
						Str(logs.RouterName, routerName).
						Msg("Router's `ruleSyntax` option is deprecated, please remove any usage of this option.")
				}

				var qualifiedParentRefs []string
				for _, parentRef := range router.ParentRefs {
					if parts := strings.Split(parentRef, "@"); len(parts) == 1 {
						parentRef = provider.MakeQualifiedName(pvd, parentRef)
					}

					qualifiedParentRefs = append(qualifiedParentRefs, parentRef)
				}
				router.ParentRefs = qualifiedParentRefs

				conf.HTTP.Routers[provider.MakeQualifiedName(pvd, routerName)] = router
			}
			for middlewareName, middleware := range configuration.HTTP.Middlewares {
				conf.HTTP.Middlewares[provider.MakeQualifiedName(pvd, middlewareName)] = middleware
			}
			for serviceName, service := range configuration.HTTP.Services {
				conf.HTTP.Services[provider.MakeQualifiedName(pvd, serviceName)] = service
			}
			for modelName, model := range configuration.HTTP.Models {
				conf.HTTP.Models[provider.MakeQualifiedName(pvd, modelName)] = model
			}
			for serversTransportName, serversTransport := range configuration.HTTP.ServersTransports {
				conf.HTTP.ServersTransports[provider.MakeQualifiedName(pvd, serversTransportName)] = serversTransport
			}
		}

		if configuration.TCP != nil {
			for routerName, router := range configuration.TCP.Routers {
				if len(router.EntryPoints) == 0 {
					log.Debug().
						Str(logs.RouterName, routerName).
						Msgf("No entryPoint defined for this TCP router, using the default one(s) instead: %+v", defaultEntryPoints)
					router.EntryPoints = slices.Clone(defaultEntryPoints)
				}
				conf.TCP.Routers[provider.MakeQualifiedName(pvd, routerName)] = router
			}
			for middlewareName, middleware := range configuration.TCP.Middlewares {
				conf.TCP.Middlewares[provider.MakeQualifiedName(pvd, middlewareName)] = middleware
			}
			for serviceName, service := range configuration.TCP.Services {
				conf.TCP.Services[provider.MakeQualifiedName(pvd, serviceName)] = service
			}
			for modelName, model := range configuration.TCP.Models {
				conf.TCP.Models[provider.MakeQualifiedName(pvd, modelName)] = model
			}
			for serversTransportName, serversTransport := range configuration.TCP.ServersTransports {
				conf.TCP.ServersTransports[provider.MakeQualifiedName(pvd, serversTransportName)] = serversTransport
			}
		}

		if configuration.UDP != nil {
			for routerName, router := range configuration.UDP.Routers {
				conf.UDP.Routers[provider.MakeQualifiedName(pvd, routerName)] = router
			}
			for serviceName, service := range configuration.UDP.Services {
				conf.UDP.Services[provider.MakeQualifiedName(pvd, serviceName)] = service
			}
		}

		if configuration.TLS != nil {
			for _, cert := range configuration.TLS.Certificates {
				if slices.Contains(cert.Stores, tlsalpn01.ACMETLS1Protocol) && pvd != "tlsalpn.acme" {
					continue
				}

				conf.TLS.Certificates = append(conf.TLS.Certificates, cert)
			}

			for key, store := range configuration.TLS.Stores {
				if key != traefiktls.DefaultTLSStoreName {
					key = provider.MakeQualifiedName(pvd, key)
				} else {
					defaultTLSStoreProviders = append(defaultTLSStoreProviders, pvd)
				}
				conf.TLS.Stores[key] = store
			}

			for tlsOptionsName, options := range configuration.TLS.Options {
				if tlsOptionsName != "default" {
					tlsOptionsName = provider.MakeQualifiedName(pvd, tlsOptionsName)
				} else {
					defaultTLSOptionProviders = append(defaultTLSOptionProviders, pvd)
				}

				conf.TLS.Options[tlsOptionsName] = options
			}
		}
	}

	if len(defaultTLSStoreProviders) > 1 {
		log.Error().Msgf("Default TLS Store defined in multiple providers: %v", defaultTLSStoreProviders)
		delete(conf.TLS.Stores, traefiktls.DefaultTLSStoreName)
	}

	if len(defaultTLSOptionProviders) == 0 {
		conf.TLS.Options[traefiktls.DefaultTLSConfigName] = traefiktls.DefaultTLSOptions
	} else if len(defaultTLSOptionProviders) > 1 {
		log.Error().Msgf("Default TLS Options defined in multiple providers %v", defaultTLSOptionProviders)
		// We do not set an empty tls.TLS{} as above so that we actually get a "cascading failure" later on,
		// i.e. routers depending on this missing TLS option will fail to initialize as well.
		delete(conf.TLS.Options, traefiktls.DefaultTLSConfigName)
	}

	return conf
}

// resolveHTTPTLSOptions resolves the TLS options for the given routers, on a per
// entryPoint basis.
//
// TLS options conflicts (i.e. the same host served with different TLS options) can
// only be detected and arbitrated within a single TLS listener, that is to say within
// a single entryPoint. To honor that, routers are grouped per entryPoint and the
// conflict detection is run independently for each entryPoint.
//
// A router keeps its original name, and its resolved TLS options, for the entryPoints
// on which it does not conflict. For each entryPoint on which it conflicts, that
// entryPoint is removed from the router and a dedicated copy is emitted, named
// following the "ep-conflicted-name@provider" pattern.
//
// The conflict on that copy is arbitrated by falling back to the default TLS options,
// unless strictTLSOptions is enabled, in which case the copy is flagged as conflicting,
// which disables it.
func resolveHTTPTLSOptions(routers map[string]*dynamic.Router, strictTLSOptions bool) map[string]*dynamic.Router {
	if len(routers) == 0 {
		return routers
	}

	newRouters := make(map[string]*dynamic.Router)

	// Split every router per entryPoint.
	// Routers always have at least one entryPoint at this stage, as they are
	// defaulted in mergeConfiguration before applyModel and this resolution run.
	routersByEntryPoint := map[string]map[string]*dynamic.Router{}
	for name, router := range routers {
		if router.TLS == nil {
			newRouters[name] = router
			continue
		}

		router.TLS.ResolvedOptions = traefiktls.DefaultTLSConfigName
		if len(router.TLS.Options) > 0 && router.TLS.Options != traefiktls.DefaultTLSConfigName {
			router.TLS.ResolvedOptions = provider.GetQualifiedName(provider.AddInContext(context.Background(), name), router.TLS.Options)
		}

		for _, ep := range router.EntryPoints {
			if routersByEntryPoint[ep] == nil {
				routersByEntryPoint[ep] = map[string]*dynamic.Router{}
			}

			routersByEntryPoint[ep][name] = router
		}
	}

	// Resolve the TLS options independently for each entryPoint.
	conflictingRouters := make(map[string][]string, len(routersByEntryPoint))
	for ep, epRouters := range routersByEntryPoint {
		conflictingRouters[ep] = findConflictingRouters(ep, epRouters, strictTLSOptions)
	}

	// Copies of the routers renamed because of a TLS options conflict, keyed by their original name.
	conflictedCopies := map[string][]string{}

	for name, router := range routers {
		router.EntryPoints = slices.DeleteFunc(router.EntryPoints, func(ep string) bool {
			deleted := slices.Contains(conflictingRouters[ep], name)
			if deleted {
				rt := router.DeepCopy()
				if strictTLSOptions {
					rt.TLS.ConflictingOptions = true
				} else {
					rt.TLS.ResolvedOptions = traefiktls.DefaultTLSConfigName
				}
				rt.EntryPoints = []string{ep}
				// The new name is not collision free but has very small possibility to collide.
				// TODO: rework this naming whenever we'll introduce a resource reference mechanism not based on a string.
				copyName := ep + "-conflicted-" + name
				newRouters[copyName] = rt
				conflictedCopies[name] = append(conflictedCopies[name], copyName)
			}

			return deleted
		})

		if len(router.EntryPoints) > 0 {
			newRouters[name] = router
		}
	}

	// Child routers reference their parent routers by name, so a parent router renamed
	// because of a TLS options conflict must be replaced by its copies in the ParentRefs
	// of its children. Otherwise the children are left attached to a parent that no longer
	// serves the entryPoint, and the renamed parent is disabled as it has no child routers.
	if len(conflictedCopies) > 0 {
		for _, router := range newRouters {
			if len(router.ParentRefs) == 0 {
				continue
			}

			var parentRefs []string
			for _, ref := range router.ParentRefs {
				copies, renamed := conflictedCopies[ref]
				if !renamed {
					parentRefs = append(parentRefs, ref)
					continue
				}

				// The parent keeps its name on the entryPoints on which it does not conflict.
				if _, ok := newRouters[ref]; ok {
					parentRefs = append(parentRefs, ref)
				}

				parentRefs = append(parentRefs, copies...)
			}

			router.ParentRefs = parentRefs
		}
	}

	return newRouters
}

// findConflictingRouters returns the names of the routers, among the given
// single-entryPoint routers, that serve a host (SNI) also served by another router
// with a different resolved TLS option. Such routers are arbitrated by falling back
// to the default TLS options, or, when strictTLSOptions is enabled, by disabling them.
func findConflictingRouters(ep string, routers map[string]*dynamic.Router, strictTLSOptions bool) []string {
	var conflicting []string

	// For each host (SNI, already lower-cased by the domain parsing), the routers
	// serving it grouped by their resolved TLS option. A host with more than one
	// group is served with conflicting TLS options.
	routersByHostAndOption := map[string]map[string][]string{}

	for name, router := range routers {
		if router.TLS == nil {
			continue
		}

		domains, err := httpmuxer.ParseDomains(router.Rule)
		if err != nil {
			continue
		}

		// The configured TLSOptions on a router without a domain in its rule cannot be selected when evaluating the SNI,
		// so if it is not the default one, it is a conflict.
		if len(domains) == 0 && router.TLS.ResolvedOptions != traefiktls.DefaultTLSConfigName {
			conflicting = append(conflicting, name)

			if strictTLSOptions {
				log.Error().Msgf("On EntryPoint %q, router %q, with no domains in its rule, is configured with a TLS options different than the default one, the fallback to the default TLS options being disabled, it will be disabled", ep, name)
				continue
			}

			log.Error().Msgf("On EntryPoint %q, router %q, with no domains in its rule, is configured with a TLS options different than the default one, default TLSOptions will be applied for it", ep, name)
			continue
		}

		for _, domain := range domains {
			// The Host and HostSNI matchers ignore a trailing dot,
			// so "example.com." and "example.com" are the same host.
			domain = strings.TrimSuffix(domain, ".")

			if routersByHostAndOption[domain] == nil {
				routersByHostAndOption[domain] = map[string][]string{}
			}
			option := router.TLS.ResolvedOptions
			routersByHostAndOption[domain][option] = append(routersByHostAndOption[domain][option], name)
		}
	}

	for domain, routersByOption := range routersByHostAndOption {
		if len(routersByOption) == 1 {
			continue
		}

		var routersInConflict []string
		for _, names := range routersByOption {
			conflicting = append(conflicting, names...)
			routersInConflict = append(routersInConflict, names...)
		}

		if strictTLSOptions {
			log.Error().Msgf("On EntryPoint %q, Host %q is served by multiple routers with different TLS options, the fallback to the default TLS options being disabled, the following routers are disabled: %v", ep, domain, routersInConflict)
			continue
		}

		log.Error().Msgf("On EntryPoint %q, Host %q is served by multiple routers with different TLS options, default TLSOptions will be applied for the following routers: %v", ep, domain, routersInConflict)
	}

	return conflicting
}

func applyModel(cfg dynamic.Configuration) dynamic.Configuration {
	if cfg.HTTP != nil && len(cfg.HTTP.Models) > 0 {
		rts := make(map[string]*dynamic.Router)

		modelRouterNames := make(map[string][]string)
		for name, rt := range cfg.HTTP.Routers {
			// Only root routers can have models applied.
			if rt.ParentRefs != nil {
				rts[name] = rt
				continue
			}

			router := rt.DeepCopy()

			if !router.DefaultRule && router.RuleSyntax == "" {
				for modelName, model := range cfg.HTTP.Models {
					// models cannot be provided by another provider than the internal one.
					if !strings.HasSuffix(modelName, "@internal") {
						continue
					}
					router.RuleSyntax = model.DefaultRuleSyntax
					break
				}
			}

			eps := router.EntryPoints
			router.EntryPoints = nil

			for _, epName := range eps {
				m, ok := cfg.HTTP.Models[epName+"@internal"]
				if ok {
					cp := router.DeepCopy()

					cp.EntryPoints = []string{epName}

					if cp.TLS == nil {
						// The TLS options resolution writes into the router TLS config.
						// Each router needs its own copy, or the routers of one entryPoint share one config.
						cp.TLS = m.TLS.DeepCopy()
					}

					// The entryPoint middlewares must be copied: appending to them
					// would reuse their backing array, so routers of one entryPoint
					// would overwrite each other's middlewares.
					cp.Middlewares = slices.Concat(m.Middlewares, cp.Middlewares)

					if m.DeniedEncodedPathCharacters != nil {
						// As the denied encoded path characters option is not configurable at the router level,
						// we can simply copy the whole structure to override the router's default config.
						cp.DeniedEncodedPathCharacters = m.DeniedEncodedPathCharacters
					}

					if cp.Observability == nil {
						cp.Observability = &dynamic.RouterObservabilityConfig{}
					}

					if cp.Observability.AccessLogs == nil {
						cp.Observability.AccessLogs = m.Observability.AccessLogs
					}

					if cp.Observability.Metrics == nil {
						cp.Observability.Metrics = m.Observability.Metrics
					}

					if cp.Observability.Tracing == nil {
						cp.Observability.Tracing = m.Observability.Tracing
					}

					if cp.Observability.TraceVerbosity == "" {
						cp.Observability.TraceVerbosity = m.Observability.TraceVerbosity
					}

					rtName := name
					if len(eps) > 1 {
						rtName = epName + "-" + name
						modelRouterNames[name] = append(modelRouterNames[name], rtName)
					}

					rts[rtName] = cp
				} else {
					router.EntryPoints = append(router.EntryPoints, epName)

					rts[name] = router
				}
			}
		}

		for _, rt := range rts {
			if rt.ParentRefs == nil {
				continue
			}

			var parentRefs []string
			for _, ref := range rt.ParentRefs {
				// Only add the initial parent ref if it still exists.
				if _, ok := rts[ref]; ok {
					parentRefs = append(parentRefs, ref)
				}

				if names, ok := modelRouterNames[ref]; ok {
					parentRefs = append(parentRefs, names...)
				}
			}

			rt.ParentRefs = parentRefs
		}

		cfg.HTTP.Routers = rts
	}

	// Apply the default observability model to HTTP routers.
	applyDefaultObservabilityModel(cfg)

	if cfg.TCP == nil || len(cfg.TCP.Models) == 0 {
		return cfg
	}

	tcpRouters := make(map[string]*dynamic.TCPRouter)

	for name, rt := range cfg.TCP.Routers {
		router := rt.DeepCopy()

		if router.RuleSyntax == "" {
			for _, model := range cfg.TCP.Models {
				router.RuleSyntax = model.DefaultRuleSyntax
				break
			}
		}

		tcpRouters[name] = router
	}

	cfg.TCP.Routers = tcpRouters

	return cfg
}

// applyDefaultObservabilityModel applies the default observability model to the configuration.
// This function is used to ensure that the observability configuration is set for all routers,
// and make sure it is serialized and available in the API.
// We could have introduced a "default" model, but it would have been more complex to manage for now.
// This could be generalized in the future.
// TODO: check if we can remove this and rely on the SetDefaults instead.
func applyDefaultObservabilityModel(cfg dynamic.Configuration) {
	if cfg.HTTP != nil {
		for _, router := range cfg.HTTP.Routers {
			// Only root routers can have models applied.
			if router.ParentRefs != nil {
				continue
			}

			if router.Observability == nil {
				router.Observability = &dynamic.RouterObservabilityConfig{
					AccessLogs:     new(true),
					Metrics:        new(true),
					Tracing:        new(true),
					TraceVerbosity: otypes.MinimalVerbosity,
				}

				continue
			}

			if router.Observability.AccessLogs == nil {
				router.Observability.AccessLogs = new(true)
			}

			if router.Observability.Metrics == nil {
				router.Observability.Metrics = new(true)
			}

			if router.Observability.Tracing == nil {
				router.Observability.Tracing = new(true)
			}

			if router.Observability.TraceVerbosity == "" {
				router.Observability.TraceVerbosity = otypes.MinimalVerbosity
			}
		}
	}
}
