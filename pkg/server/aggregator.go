package server

import (
	"context"
	"slices"
	"strings"

	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/traefik/traefik/v2/pkg/config/dynamic"
	"github.com/traefik/traefik/v2/pkg/log"
	httpmuxer "github.com/traefik/traefik/v2/pkg/muxer/http"
	"github.com/traefik/traefik/v2/pkg/server/provider"
	traefiktls "github.com/traefik/traefik/v2/pkg/tls"
)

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
			Routers:     make(map[string]*dynamic.TCPRouter),
			Services:    make(map[string]*dynamic.TCPService),
			Middlewares: make(map[string]*dynamic.TCPMiddleware),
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
				if len(router.EntryPoints) == 0 {
					log.WithoutContext().
						WithField(log.RouterName, routerName).
						Debugf("No entryPoint defined for this router, using the default one(s) instead: %+v", defaultEntryPoints)
					router.EntryPoints = slices.Clone(defaultEntryPoints)
				}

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
					log.WithoutContext().
						WithField(log.RouterName, routerName).
						Debugf("No entryPoint defined for this TCP router, using the default one(s) instead: %+v", defaultEntryPoints)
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
		log.WithoutContext().Errorf("Default TLS Store defined in multiple providers: %v", defaultTLSStoreProviders)
		delete(conf.TLS.Stores, traefiktls.DefaultTLSStoreName)
	}

	if len(defaultTLSOptionProviders) == 0 {
		conf.TLS.Options[traefiktls.DefaultTLSConfigName] = traefiktls.DefaultTLSOptions
	} else if len(defaultTLSOptionProviders) > 1 {
		log.WithoutContext().Errorf("Default TLS Options defined in multiple providers %v", defaultTLSOptionProviders)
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
				newRouters[ep+"-conflicted-"+name] = rt
			}

			return deleted
		})

		if len(router.EntryPoints) > 0 {
			newRouters[name] = router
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
				log.WithoutContext().Errorf("On EntryPoint %q, router %q, with no domains in its rule, is configured with a TLS options different than the default one, the fallback to the default TLS options being disabled, it will be disabled", ep, name)
				continue
			}

			log.WithoutContext().Errorf("On EntryPoint %q, router %q, with no domains in its rule, is configured with a TLS options different than the default one, default TLSOptions will be applied for it", ep, name)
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
			log.WithoutContext().Errorf("On EntryPoint %q, Host %q is served by multiple routers with different TLS options, the fallback to the default TLS options being disabled, the following routers are disabled: %v", ep, domain, routersInConflict)
			continue
		}

		log.WithoutContext().Errorf("On EntryPoint %q, Host %q is served by multiple routers with different TLS options, default TLSOptions will be applied for the following routers: %v", ep, domain, routersInConflict)
	}

	return conflicting
}

func applyModel(cfg dynamic.Configuration) dynamic.Configuration {
	if cfg.HTTP == nil || len(cfg.HTTP.Models) == 0 {
		return cfg
	}

	rts := make(map[string]*dynamic.Router)

	for name, rt := range cfg.HTTP.Routers {
		router := rt.DeepCopy()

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

				cp.Middlewares = append(m.Middlewares, cp.Middlewares...)

				if m.DeniedEncodedPathCharacters != nil {
					// As the denied encoded path characters option is not configurable at the router level,
					// we can simply copy the whole structure to override the router's default config.
					cp.DeniedEncodedPathCharacters = m.DeniedEncodedPathCharacters
				}

				rtName := name
				if len(eps) > 1 {
					rtName = epName + "-" + name
				}
				rts[rtName] = cp
			} else {
				router.EntryPoints = append(router.EntryPoints, epName)

				rts[name] = router
			}
		}
	}

	cfg.HTTP.Routers = rts

	return cfg
}
