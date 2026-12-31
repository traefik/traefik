package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/provider"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func (p *Provider) loadHTTPRoute(ctx context.Context, gateways []gatewayWithListeners, route *gatev1.HTTPRoute, conf *dynamic.Configuration, attachedRoutes attachedRoutes, servedRules servedRules, statusReport *StatusReport) {
	logger := log.Ctx(ctx).With().
		Str("http_route", route.Name).
		Str("namespace", route.Namespace).
		Logger()

	routeParentRefs := matchingGatewayListenersForParentRef(gateways, route.Namespace, route.Spec.ParentRefs)
	if len(routeParentRefs) == 0 {
		return
	}

	for _, match := range routeParentRefs {
		acceptedCondition := metav1.Condition{
			Type:               string(gatev1.RouteConditionAccepted),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonNoMatchingParent),
		}

		var resolvedRefCondition *metav1.Condition
		for _, listener := range match.Listeners {
			// A parentRef can target specific listeners through its SectionName or Port.
			accepted := matchListener(listener, match.ParentRef)

			if accepted && !allowRoute(listener, route.Namespace, kindHTTPRoute) {
				if acceptedCondition.Status == metav1.ConditionFalse {
					acceptedCondition.Reason = string(gatev1.RouteReasonNotAllowedByListeners)
				}
				accepted = false
			}

			hostnames, ok := findMatchingHostnames(listener.Hostname, route.Spec.Hostnames)
			if accepted && !ok {
				if acceptedCondition.Status == metav1.ConditionFalse {
					acceptedCondition.Reason = string(gatev1.RouteReasonNoMatchingListenerHostname)
				}
				accepted = false
			}

			ref := listenerRef{
				GatewayNamespace: match.GatewayNamespace,
				GatewayName:      match.GatewayName,
				SectionName:      listener.SectionName,
			}
			if accepted && attachedRoutes.Conflicts(ref, kindHTTPRoute, hostnames) {
				if acceptedCondition.Status == metav1.ConditionFalse {
					acceptedCondition.Reason = string(routeReasonHostnameConflict)
				}
				accepted = false
			}

			if accepted {
				// Gateway listener should have AttachedRoutes set even when Gateway has unresolved refs.
				listener.Status.AttachedRoutes++

				attachedRoutes.Record(ref, kindHTTPRoute, hostnames)
			}

			routeParentRef := dynamic.MakeKubernetesRef(route, fmt.Sprintf("/spec/parentRefs/%d", match.ParentRefIndex))

			// The ResolvedRefs condition must be reported for every parentRef,
			// even when the route does not attach to the listener.
			routerConfs, condition := p.loadHTTPRouteConfiguration(logger.WithContext(ctx), match.GatewayName, match.GatewayNamespace, listener, route, routeParentRef, hostnames, statusReport)
			if resolvedRefCondition == nil || resolvedRefCondition.Status == metav1.ConditionTrue {
				resolvedRefCondition = new(condition)
			}

			if accepted && listener.Attached {
				for _, rc := range routerConfs {
					router := rc.Conf.HTTP.Routers[rc.Name]
					if servedBy, alreadyServed := servedRules.register(rc.Name, router.ParentRefs, router.Rule); alreadyServed {
						logger.Warn().Msgf("Traefik does not create router %q, because router %q serves the rule %q under the same parent routers", rc.Name, servedBy, router.Rule)
						continue
					}

					mergeHTTPConfiguration(rc.Conf, conf)
				}

				// Only consider the route attached if the listener is in an "attached" state.
				acceptedCondition.Reason = string(gatev1.RouteReasonAccepted)
				acceptedCondition.Status = metav1.ConditionTrue
			}
		}

		parentStatusConditions := []metav1.Condition{acceptedCondition}
		if resolvedRefCondition != nil {
			parentStatusConditions = append(parentStatusConditions, *resolvedRefCondition)
		}

		statusReport.RecordHTTPRouteStatus(ktypes.NamespacedName{Namespace: route.Namespace, Name: route.Name}, gatev1.RouteParentStatus{
			ParentRef:      match.ParentRef,
			ControllerName: controllerName,
			Conditions:     parentStatusConditions,
		})
	}
}

// httpRouteRouter is a router of an HTTPRoute, with the configuration of its resources.
type httpRouteRouter struct {
	Name string
	Conf *dynamic.Configuration
}

func (p *Provider) loadHTTPRouteConfiguration(ctx context.Context, gatewayName, gatewayNamespace string, listener gatewayListener, route *gatev1.HTTPRoute, routeParentRef dynamic.KubernetesRef, hostnames []gatev1.Hostname, statusReport *StatusReport) ([]httpRouteRouter, metav1.Condition) {
	var routers []httpRouteRouter

	condition := metav1.Condition{
		Type:               string(gatev1.RouteConditionResolvedRefs),
		Status:             metav1.ConditionTrue,
		ObservedGeneration: route.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             string(gatev1.RouteConditionResolvedRefs),
	}

	for ri, routeRule := range route.Spec.Rules {
		ruleSource := dynamic.MakeKubernetesRef(route, fmt.Sprintf("/spec/rules/%d", ri))

		var respondingTimeouts *dynamic.RouterRespondingTimeouts
		if routeRule.Timeouts != nil {
			if routeRule.Timeouts.Request != nil {
				// The CRD CEL validation guarantees a valid GEP-2257 duration string.
				// Both timeouts count from the same instant, so they share a single deadline bounding the whole request.
				// A zero duration disables the timeout, lifting the entrypoint read and write deadlines, as GEP-1742 requires.
				if d, err := time.ParseDuration(string(*routeRule.Timeouts.Request)); err != nil {
					// TODO: Maybe it would be better to handle the error and put the routers in error.
					log.Ctx(ctx).Error().Err(err).Msg("Ignoring HTTPRoute timeouts.request: invalid duration")
				} else {
					respondingTimeouts = &dynamic.RouterRespondingTimeouts{
						ReadTimeout:  new(ptypes.Duration(d)),
						WriteTimeout: new(ptypes.Duration(d)),
					}
				}
			}
		}

		var retry *dynamic.Middleware
		if routeRule.Retry != nil {
			retry = createRetry(ctx, routeRule.Retry, p.RetryMaxRequestBodyBytes)
			retry.Metadata = k8s.NewMetadata(dynamic.MakeKubernetesRef(route, ruleSource.Path+"/retry"))
		}

		for mi, match := range routeRule.Matches {
			rule, priority := buildMatchRule(hostnames, match)
			router := dynamic.Router{
				// "default" stands for the default rule syntax in Traefik v3, i.e. the v3 syntax.
				RuleSyntax:         "default",
				Rule:               rule,
				Priority:           priority + len(route.Spec.Rules) - ri,
				ParentRefs:         listener.RouterNames,
				RespondingTimeouts: respondingTimeouts,
				Metadata: k8s.NewMetadata(
					routeParentRef,
					dynamic.MakeKubernetesRef(route, fmt.Sprintf("%s/matches/%d", ruleSource.Path, mi)),
					listener.ListenerSource,
				),
			}

			routerName := makeRouterName(strings.ToLower(kindHTTPRoute), rule, route.Namespace, route.Name, gatewayNamespace, gatewayName, listener.EPName, ri)

			routerConf := &dynamic.Configuration{
				HTTP: &dynamic.HTTPConfiguration{
					Routers:           make(map[string]*dynamic.Router),
					Middlewares:       make(map[string]*dynamic.Middleware),
					Services:          make(map[string]*dynamic.Service),
					ServersTransports: make(map[string]*dynamic.ServersTransport),
				},
			}

			var err error
			// TODO the filters loading issues should be reported in the route conditions, which is not done yet:
			//  - an unsupported filter, or an invalid ExtensionRef or URLRewrite filter, makes the rule respond
			//    with a 500 status, but the route keeps ResolvedRefs=True, whereas the spec requires a warning condition.
			//    Backend-level filters already report it as ResolvedRefs=False with the InvalidKind reason, see loadService.
			//  - an invalid RequestMirror backend reference only drops the mirror, as per the spec, but the route keeps
			//    ResolvedRefs=True, whereas the spec requires ResolvedRefs=False, with the RefNotPermitted reason when
			//    the reference is not allowed by a ReferenceGrant. This applies to backend-level filters too.
			router.Middlewares, err = p.loadMiddlewares(ctx, gatewayName, gatewayNamespace, listener, routerConf, routerName, route, ruleSource, routeRule.Filters, match.Path, statusReport)
			switch {
			case err != nil:
				log.Ctx(ctx).Debug().Err(err).Msg("Unable to load HTTPRoute filters")

				errWrrName := routerName + "-err-wrr"
				routerConf.HTTP.Services[errWrrName] = &dynamic.Service{
					Weighted: &dynamic.WeightedRoundRobin{
						Services: []dynamic.WRRService{
							{
								Name:   "invalid-httproute-filter",
								Status: new(500),
								Weight: new(1),
							},
						},
					},
					Metadata: k8s.NewServiceMetadata(dynamic.MakeKubernetesRef(route, ruleSource.Path+"/filters")),
				}
				router.Service = errWrrName

			case len(routeRule.BackendRefs) == 1 && isInternalService(routeRule.BackendRefs[0].BackendRef):
				if !isCrossProviderNamespaceAllowed(p.CrossProviderNamespaces, route.Namespace) {
					condition = metav1.Condition{
						Type:               string(gatev1.RouteConditionResolvedRefs),
						Status:             metav1.ConditionFalse,
						ObservedGeneration: route.Generation,
						LastTransitionTime: metav1.Now(),
						Reason:             string(gatev1.RouteReasonRefNotPermitted),
						Message:            fmt.Sprintf("Cannot load HTTPRoute BackendRef %s: internal service reference is not allowed: HTTPRoute namespace %q is not in crossProviderNamespaces", routeRule.BackendRefs[0].Name, route.Namespace),
					}
				} else {
					router.Service = string(routeRule.BackendRefs[0].Name)
				}

			default:
				var serviceCondition *metav1.Condition
				router.Service, serviceCondition = p.loadWRRService(ctx, gatewayName, gatewayNamespace, listener, routerConf, routerName, routeRule, route, ruleSource, match.Path, statusReport)
				if serviceCondition != nil {
					condition = *serviceCondition
				}
			}

			if err == nil && retry != nil {
				// The retry middleware comes last, so that only the call to the backend is retried.
				retryName := routerName + "-retry"
				routerConf.HTTP.Middlewares[retryName] = retry
				router.Middlewares = append(router.Middlewares, retryName)
			}

			p.applyRouterTransform(ctx, &router, route)

			routerConf.HTTP.Routers[routerName] = &router
			routers = append(routers, httpRouteRouter{Name: routerName, Conf: routerConf})
		}
	}

	return routers, condition
}

func (p *Provider) loadWRRService(ctx context.Context, gatewayName, gatewayNamespace string, listener gatewayListener, conf *dynamic.Configuration, routerName string, routeRule gatev1.HTTPRouteRule, route *gatev1.HTTPRoute, ruleSource dynamic.KubernetesRef, pathMatch *gatev1.HTTPPathMatch, statusReport *StatusReport) (string, *metav1.Condition) {
	name := routerName + "-wrr"
	if _, ok := conf.HTTP.Services[name]; ok {
		return name, nil
	}

	// A rule with omitted or empty backendRefs, and without any filter that
	// could make the request receive a response, has no backend to forward to,
	// and must explicitly respond with a 500 status code.
	if len(routeRule.BackendRefs) == 0 && len(routeRule.Filters) == 0 {
		conf.HTTP.Services[name] = &dynamic.Service{
			Weighted: &dynamic.WeightedRoundRobin{
				Services: []dynamic.WRRService{
					{
						Name:   "no-backend-refs",
						Status: new(500),
						Weight: new(1),
					},
				},
			},
			Metadata: k8s.NewServiceMetadata(ruleSource),
		}

		return name, nil
	}

	// The backend request timeout is enforced by the transport until the backend response headers are received.
	// Unlike what GEP-1742 describes, it does not bound reading the response body.
	// A zero duration disables the timeout, which is the transport default.
	var responseHeaderTimeout ptypes.Duration
	if routeRule.Timeouts != nil && routeRule.Timeouts.BackendRequest != nil {
		// The CRD CEL validation guarantees a valid GEP-2257 duration string.
		if d, err := time.ParseDuration(string(*routeRule.Timeouts.BackendRequest)); err != nil {
			log.Ctx(ctx).Error().Err(err).Msg("Ignoring HTTPRoute timeouts.backendRequest: invalid duration")
		} else {
			responseHeaderTimeout = ptypes.Duration(d)
		}
	}

	var wrr dynamic.WeightedRoundRobin
	var condition *metav1.Condition
	for bi, backendRef := range routeRule.BackendRefs {
		backendSource := dynamic.MakeKubernetesRef(route, fmt.Sprintf("%s/backendRefs/%d", ruleSource.Path, bi))

		// TODO in loadService we need to always return a non-nil serviceName even when there is an error which is not the
		// usual defacto.
		svcName, errCondition := p.loadService(ctx, gatewayName, gatewayNamespace, listener, conf, routerName, route, bi, backendRef, backendSource, ruleSource, pathMatch, responseHeaderTimeout, statusReport)
		weight := new(int(ptr.Deref(backendRef.Weight, 1)))
		if errCondition != nil {
			log.Ctx(ctx).Debug().Msgf("Unable to load HTTPRoute backend: %s", errCondition.Message)

			condition = errCondition
			wrr.Services = append(wrr.Services, dynamic.WRRService{
				Name:   svcName,
				Status: new(500),
				Weight: weight,
			})
			continue
		}

		wrr.Services = append(wrr.Services, dynamic.WRRService{
			Name:   svcName,
			Weight: weight,
		})
	}

	conf.HTTP.Services[name] = &dynamic.Service{
		Weighted: &wrr,
		Metadata: k8s.NewServiceMetadata(dynamic.MakeKubernetesRef(route, ruleSource.Path+"/backendRefs")),
	}
	return name, condition
}

// loadService returns a dynamic.Service config corresponding to the given gatev1.HTTPBackendRef.
// Note that the returned dynamic.Service config can be nil (for cross-provider, internal services, and backendFunc).
func (p *Provider) loadService(ctx context.Context, gatewayName, gatewayNamespace string, listener gatewayListener, conf *dynamic.Configuration, routerName string, route *gatev1.HTTPRoute, backendIndex int, backendRef gatev1.HTTPBackendRef, backendSource, ruleSource dynamic.KubernetesRef, pathMatch *gatev1.HTTPPathMatch, responseHeaderTimeout ptypes.Duration, statusReport *StatusReport) (string, *metav1.Condition) {
	kind := ptr.Deref(backendRef.Kind, kindService)

	group := groupCore
	if backendRef.Group != nil && *backendRef.Group != "" {
		group = string(*backendRef.Group)
	}

	namespace := route.Namespace
	if backendRef.Namespace != nil && *backendRef.Namespace != "" {
		namespace = string(*backendRef.Namespace)

		if strings.Contains(string(backendRef.Name), "@") {
			return provider.Normalize(fmt.Sprintf("%s-svc-%s-%s-%d", routerName, namespace, backendRef.Name, backendIndex)), &metav1.Condition{
				Type:               string(gatev1.RouteConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: route.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.RouteReasonRefNotPermitted),
				Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s/%s/%s: namespace is not allowed with a cross-provider reference", group, kind, namespace, backendRef.Name),
			}
		}
	}

	serviceName := fmt.Sprintf("%s-svc-%s-%s-%d", routerName, namespace, backendRef.Name, backendIndex)

	if err := p.isReferenceGranted(kindHTTPRoute, route.Namespace, group, string(kind), string(backendRef.Name), namespace); err != nil {
		return serviceName, &metav1.Condition{
			Type:               string(gatev1.RouteConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonRefNotPermitted),
			Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s/%s/%s: %s", group, kind, namespace, backendRef.Name, err),
		}
	}

	middlewares, err := p.loadMiddlewares(ctx, gatewayName, gatewayNamespace, listener, conf, serviceName, route, backendSource, backendRef.Filters, pathMatch, statusReport)
	if err != nil {
		return serviceName, &metav1.Condition{
			Type:               string(gatev1.RouteConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonInvalidKind),
			Message:            fmt.Sprintf("Cannot load filters on HTTPBackendRef %s/%s/%s/%s: %s", group, kind, namespace, backendRef.Name, err),
		}
	}

	// TODO may be we could incorporate this "ignored" case into the loadHTTPBackendRef.
	if group != groupCore || kind != kindService {
		name, service, err := p.loadHTTPBackendRef(namespace, backendRef)
		if err != nil {
			return serviceName, &metav1.Condition{
				Type:               string(gatev1.RouteConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: route.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.RouteReasonInvalidKind),
				Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s/%s/%s: %s", group, kind, namespace, backendRef.Name, err),
			}
		}

		if service != nil {
			service.Middlewares = middlewares
			conf.HTTP.Services[name] = service
		}

		return name, nil
	}

	port := ptr.Deref(backendRef.Port, gatev1.PortNumber(0))
	if port == 0 {
		return serviceName, &metav1.Condition{
			Type:               string(gatev1.RouteConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonUnsupportedProtocol),
			Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s/%s/%s: port is required", group, kind, namespace, backendRef.Name),
		}
	}

	lb, st, metadata, errCondition := p.loadHTTPServers(gatewayName, gatewayNamespace, namespace, route, backendRef, listener, statusReport)
	if errCondition != nil {
		return serviceName, errCondition
	}

	if responseHeaderTimeout > 0 {
		timeoutsSource := dynamic.MakeKubernetesRef(route, ruleSource.Path+"/timeouts")
		if st == nil {
			st = &dynamic.ServersTransport{Metadata: k8s.NewMetadata(timeoutsSource)}
		}
		st.Metadata.Kubernetes.Sources.Add(timeoutsSource)

		st.ForwardingTimeouts = &dynamic.ForwardingTimeouts{}
		st.ForwardingTimeouts.SetDefaults()
		st.ForwardingTimeouts.ResponseHeaderTimeout = responseHeaderTimeout
	}

	if st != nil {
		lb.ServersTransport = serviceName
		conf.HTTP.ServersTransports[serviceName] = st
	}

	metadata.Kubernetes.Sources.Add(backendSource)

	conf.HTTP.Services[serviceName] = &dynamic.Service{LoadBalancer: lb, Middlewares: middlewares, Metadata: metadata}

	return serviceName, nil
}

func (p *Provider) loadHTTPBackendRef(namespace string, backendRef gatev1.HTTPBackendRef) (string, *dynamic.Service, error) {
	// Support for cross-provider references (e.g: api@internal).
	// This provides the same behavior as for IngressRoutes.
	if *backendRef.Kind == "TraefikService" && strings.Contains(string(backendRef.Name), "@") {
		if !isCrossProviderNamespaceAllowed(p.CrossProviderNamespaces, namespace) {
			return "", nil, fmt.Errorf("TraefikService %q reference is not allowed: namespace %q is not in crossProviderNamespaces", string(backendRef.Name), namespace)
		}

		return string(backendRef.Name), nil, nil
	}

	backendFunc, ok := p.groupKindBackendFuncs[string(*backendRef.Group)][string(*backendRef.Kind)]
	if !ok {
		return "", nil, fmt.Errorf("unsupported HTTPBackendRef %s/%s/%s", *backendRef.Group, *backendRef.Kind, backendRef.Name)
	}
	if backendFunc == nil {
		return "", nil, fmt.Errorf("undefined backendFunc for HTTPBackendRef %s/%s/%s", *backendRef.Group, *backendRef.Kind, backendRef.Name)
	}

	return backendFunc(string(backendRef.Name), namespace)
}

func (p *Provider) loadMiddlewares(ctx context.Context, gatewayName, gatewayNamespace string, listener gatewayListener, conf *dynamic.Configuration, parentName string, route *gatev1.HTTPRoute, ruleSource dynamic.KubernetesRef, filters []gatev1.HTTPRouteFilter, pathMatch *gatev1.HTTPPathMatch, statusReport *StatusReport) ([]string, error) {
	type namedMiddleware struct {
		Name   string
		Config *dynamic.Middleware
	}

	pm := ptr.Deref(pathMatch, gatev1.HTTPPathMatch{
		Type:  new(gatev1.PathMatchPathPrefix),
		Value: new("/"),
	})

	var middlewares []namedMiddleware
	for i, filter := range filters {
		name := fmt.Sprintf("%s-%s-%d", parentName, strings.ToLower(string(filter.Type)), i)
		filterSource := dynamic.MakeKubernetesRef(route, fmt.Sprintf("%s/filters/%d", ruleSource.Path, i))

		switch filter.Type {
		case gatev1.HTTPRouteFilterRequestRedirect:
			middlewares = append(middlewares, namedMiddleware{
				name,
				createRequestRedirect(filter.RequestRedirect, pm, filterSource),
			})

		case gatev1.HTTPRouteFilterRequestHeaderModifier:
			middlewares = append(middlewares, namedMiddleware{
				name,
				createRequestHeaderModifier(filter.RequestHeaderModifier, filterSource),
			})

		case gatev1.HTTPRouteFilterResponseHeaderModifier:
			middlewares = append(middlewares, namedMiddleware{
				name,
				createResponseHeaderModifier(filter.ResponseHeaderModifier, filterSource),
			})

		case gatev1.HTTPRouteFilterExtensionRef:
			name, middleware, err := p.loadHTTPRouteFilterExtensionRef(route.Namespace, filter.ExtensionRef)
			if err != nil {
				return nil, fmt.Errorf("loading ExtensionRef filter %s: %w", filter.Type, err)
			}
			middlewares = append(middlewares, namedMiddleware{
				name,
				middleware,
			})

		case gatev1.HTTPRouteFilterURLRewrite:
			middleware, err := createURLRewrite(filter.URLRewrite, pm, filterSource)
			if err != nil {
				return nil, fmt.Errorf("invalid filter %s: %w", filter.Type, err)
			}
			middlewares = append(middlewares, namedMiddleware{
				name,
				middleware,
			})

		case gatev1.HTTPRouteFilterCORS:
			middlewares = append(middlewares, namedMiddleware{
				name,
				createCORS(filter.CORS, filterSource),
			})

		case gatev1.HTTPRouteFilterRequestMirror:
			middleware, err := p.loadRequestMirror(ctx, gatewayName, gatewayNamespace, listener, conf, name, route, filterSource, filter.RequestMirror, pathMatch, statusReport)
			if err != nil {
				// As per the spec, an invalid mirror is dropped without failing the request.
				log.Ctx(ctx).Debug().Err(err).Msg("Dropping RequestMirror filter")
				continue
			}
			middlewares = append(middlewares, namedMiddleware{
				name,
				middleware,
			})

		default:
			// As per the spec: https://gateway-api.sigs.k8s.io/api-types/httproute/#filters-optional
			// In all cases where incompatible or unsupported filters are
			// specified, implementations MUST add a warning condition to
			// status.
			return nil, fmt.Errorf("unsupported filter %s", filter.Type)
		}
	}

	var middlewareNames []string
	for _, m := range middlewares {
		if m.Config != nil {
			conf.HTTP.Middlewares[m.Name] = m.Config
		}
		middlewareNames = append(middlewareNames, m.Name)
	}

	return middlewareNames, nil
}

func (p *Provider) loadHTTPRouteFilterExtensionRef(namespace string, extensionRef *gatev1.LocalObjectReference) (string, *dynamic.Middleware, error) {
	if extensionRef == nil {
		return "", nil, errors.New("filter extension ref undefined")
	}

	filterFunc, ok := p.groupKindFilterFuncs[string(extensionRef.Group)][string(extensionRef.Kind)]
	if !ok {
		return "", nil, fmt.Errorf("unsupported filter extension ref %s/%s/%s", extensionRef.Group, extensionRef.Kind, extensionRef.Name)
	}
	if filterFunc == nil {
		return "", nil, fmt.Errorf("undefined filterFunc for filter extension ref %s/%s/%s", extensionRef.Group, extensionRef.Kind, extensionRef.Name)
	}

	return filterFunc(string(extensionRef.Name), namespace)
}

func (p *Provider) loadHTTPServers(gatewayName, gatewayNamespace, namespace string, route *gatev1.HTTPRoute, backendRef gatev1.HTTPBackendRef, listener gatewayListener, statusReport *StatusReport) (*dynamic.ServersLoadBalancer, *dynamic.ServersTransport, *dynamic.ServiceMetadata, *metav1.Condition) {
	backendAddresses, svcPort, metadata, err := p.getBackendAddresses(namespace, backendRef.BackendRef)
	if err != nil {
		return nil, nil, nil, &metav1.Condition{
			Type:               string(gatev1.RouteConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonBackendNotFound),
			Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s: %s", namespace, backendRef.Name, err),
		}
	}

	backendTLSPolicies, err := p.k8sClient.ListBackendTLSPoliciesForService(namespace, string(backendRef.Name))
	if err != nil {
		return nil, nil, nil, &metav1.Condition{
			Type:               string(gatev1.RouteConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: route.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.RouteReasonRefNotPermitted),
			Message:            fmt.Sprintf("Cannot list BackendTLSPolicies for Service %s/%s: %s", namespace, string(backendRef.Name), err),
		}
	}

	// Sort BackendTLSPolicies by creation timestamp, then by name to match the BackendTLSPolicy requirements.
	slices.SortStableFunc(backendTLSPolicies, func(a, b *gatev1.BackendTLSPolicy) int {
		cmpTime := a.CreationTimestamp.Time.Compare(b.CreationTimestamp.Time)
		if cmpTime == 0 {
			return strings.Compare(a.Name, b.Name)
		}
		return cmpTime
	})

	var serversTransport *dynamic.ServersTransport
	for _, policy := range backendTLSPolicies {
		for _, targetRef := range policy.Spec.TargetRefs {
			// Skip targetRefs that doesn't match the backendRef,
			// since a BackendTLSPolicy can select multiple services.
			if targetRef.Name != backendRef.Name {
				continue
			}
			// Skip the targetRef if the sectionName doesn't match the backendRef port.
			if targetRef.SectionName != nil && svcPort.Name != string(*targetRef.SectionName) {
				continue
			}

			policyAncestorStatus := gatev1.PolicyAncestorStatus{
				AncestorRef: gatev1.ParentReference{
					Group:       new(gatev1.Group(groupGateway)),
					Kind:        new(gatev1.Kind(kindGateway)),
					Namespace:   new(gatev1.Namespace(gatewayNamespace)),
					Name:        gatev1.ObjectName(gatewayName),
					SectionName: new(gatev1.SectionName(listener.SectionName)),
				},
				ControllerName: controllerName,
			}

			// Multiple BackendTLSPolicies can match the same service port, meaning that there is a conflict.
			if serversTransport != nil {
				policyAncestorStatus.Conditions = append(
					policyAncestorStatus.Conditions,
					metav1.Condition{
						Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
						Status:             metav1.ConditionFalse,
						ObservedGeneration: policy.Generation,
						LastTransitionTime: metav1.Now(),
						Reason:             string(gatev1.BackendTLSPolicyReasonResolvedRefs),
					},
					metav1.Condition{
						Type:               string(gatev1.PolicyConditionAccepted),
						Status:             metav1.ConditionFalse,
						ObservedGeneration: policy.Generation,
						LastTransitionTime: metav1.Now(),
						Reason:             string(gatev1.PolicyReasonConflicted),
					},
				)

				statusReport.RecordBackendTLSPolicyStatus(ktypes.NamespacedName{Namespace: policy.Namespace, Name: policy.Name}, policyAncestorStatus)

				continue
			}

			var resolvedRefCondition metav1.Condition
			serversTransport, resolvedRefCondition = p.loadServersTransport(namespace, policy, listener.BackendClientCertificates)

			policyAncestorStatus.Conditions = append(policyAncestorStatus.Conditions, resolvedRefCondition)

			// An invalid TLS option rejects the policy as an unresolved reference does,
			// so that the backend is not reached with TLS settings weaker than the ones the policy asks for.
			var errReason gatev1.PolicyConditionReason
			var errMessage string
			if resolvedRefCondition.Status == metav1.ConditionFalse {
				errReason, errMessage = gatev1.BackendTLSPolicyReasonNoValidCACertificate, resolvedRefCondition.Message
			} else if err := applyTLSOptions(serversTransport, policy.Spec.Options); err != nil {
				errReason, errMessage = gatev1.PolicyReasonInvalid, err.Error()
			}

			if errReason != "" {
				policyAncestorStatus.Conditions = append(policyAncestorStatus.Conditions, metav1.Condition{
					Type:               string(gatev1.PolicyConditionAccepted),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(errReason),
					Message:            errMessage,
				})
			} else {
				policyAncestorStatus.Conditions = append(policyAncestorStatus.Conditions, metav1.Condition{
					Type:               string(gatev1.PolicyConditionAccepted),
					Status:             metav1.ConditionTrue,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.PolicyReasonAccepted),
				})
			}

			statusReport.RecordBackendTLSPolicyStatus(ktypes.NamespacedName{Namespace: policy.Namespace, Name: policy.Name}, policyAncestorStatus)

			// When something wen wrong during the loading of a ServersTransport,
			// we stop here and return a route condition error.
			if errReason != "" {
				return nil, nil, nil, &metav1.Condition{
					Type:               string(gatev1.RouteConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: route.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.RouteReasonRefNotPermitted),
					Message:            fmt.Sprintf("Cannot apply BackendTLSPolicy for Service %s/%s: %s", namespace, string(backendRef.Name), errMessage),
				}
			}

			if len(listener.BackendClientCertificates) > 0 {
				serversTransport.Metadata.Kubernetes.Sources.Add(listener.BackendTLSSource)
			}
		}
	}

	lb := &dynamic.ServersLoadBalancer{}
	lb.SetDefaults()

	// If a ServersTransport is set, it means a BackendTLSPolicy matched the service port, and we can safely assume the protocol is HTTPS.
	// When no ServersTransport is set, we need to determine the protocol based on the service port.
	protocol := "https"
	if serversTransport == nil {
		protocol, err = getHTTPServiceProtocol(svcPort)
		if err != nil {
			return nil, nil, nil, &metav1.Condition{
				Type:               string(gatev1.RouteConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: route.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.RouteReasonUnsupportedProtocol),
				Message:            fmt.Sprintf("Cannot load HTTPBackendRef %s/%s: %s", namespace, backendRef.Name, err),
			}
		}
	}

	for _, ba := range backendAddresses {
		lb.Servers = append(lb.Servers, dynamic.Server{
			URL: fmt.Sprintf("%s://%s", protocol, net.JoinHostPort(ba.IP, strconv.Itoa(int(ba.Port)))),
		})
	}
	return lb, serversTransport, metadata, nil
}

func (p *Provider) loadServersTransport(namespace string, policy *gatev1.BackendTLSPolicy, clientCertificates tls.Certificates) (*dynamic.ServersTransport, metav1.Condition) {
	st := &dynamic.ServersTransport{
		ServerName:   string(policy.Spec.Validation.Hostname),
		Certificates: clientCertificates,
		Metadata:     k8s.NewMetadata(dynamic.MakeKubernetesRef(policy, "/spec")),
	}

	if len(policy.Spec.Validation.SubjectAltNames) > 0 {
		// Per the Gateway API specification the Hostname should only be used for authentication
		// and not for certificate validation. Thus, if SubjectAltNames is specified, we ignore
		// the Hostname validation by setting the InsecureSkipVerify option to true.
		st.InsecureSkipVerify = true

		for _, san := range policy.Spec.Validation.SubjectAltNames {
			switch san.Type {
			case gatev1.URISubjectAltNameType:
				st.PeerCertSANs = append(st.PeerCertSANs, tls.SAN{
					Type:  tls.SANURIType,
					Value: string(san.URI),
				})
			case gatev1.HostnameSubjectAltNameType:
				st.PeerCertSANs = append(st.PeerCertSANs, tls.SAN{
					Type:  tls.SANDNSNameType,
					Value: string(san.Hostname),
				})
			default:
				return nil, metav1.Condition{
					Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.BackendTLSPolicyReasonInvalidKind),
					Message:            fmt.Sprintf("Unsupported SubjectAltName type %q; only URI and Hostname types are supported", san.Type),
				}
			}
		}
	}

	if policy.Spec.Validation.WellKnownCACertificates != nil {
		return st, metav1.Condition{
			Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
			Status:             metav1.ConditionTrue,
			ObservedGeneration: policy.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             string(gatev1.BackendTLSPolicyReasonResolvedRefs),
		}
	}

	for _, caCertRef := range policy.Spec.Validation.CACertificateRefs {
		isConfigMapOrSecret := (caCertRef.Group == "" || caCertRef.Group == groupCore) && (caCertRef.Kind == kindConfigMap || caCertRef.Kind == kindSecret)
		isClusterTrustBundle := caCertRef.Group == groupCertificates && caCertRef.Kind == kindClusterTrustBundle

		if !isClusterTrustBundle && !isConfigMapOrSecret {
			return nil, metav1.Condition{
				Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: policy.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.BackendTLSPolicyReasonInvalidKind),
				Message:            "Only ConfigMaps, Secrets, and ClusterTrustBundles are supported",
			}
		}

		// GEP-5075 requires the InvalidKind reason when the cluster does not serve the ClusterTrustBundle API.
		if isClusterTrustBundle && !p.k8sClient.clusterTrustBundleAPIServed {
			return nil, metav1.Condition{
				Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: policy.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.BackendTLSPolicyReasonInvalidKind),
				Message:            "ClusterTrustBundles are not supported, the cluster does not serve the certificates.k8s.io/v1 API",
			}
		}

		if isClusterTrustBundle && !p.k8sClient.clusterTrustBundleAllowed {
			return nil, metav1.Condition{
				Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: policy.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.BackendTLSPolicyReasonInvalidKind),
				Message:            "ClusterTrustBundles are not supported, Traefik is not allowed to list and watch clustertrustbundles",
			}
		}

		var caCRT string
		switch caCertRef.Kind {
		case kindConfigMap:
			configmap, err := p.k8sClient.GetConfigMap(namespace, string(caCertRef.Name))
			if err != nil {
				return nil, metav1.Condition{
					Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.BackendTLSPolicyReasonInvalidCACertificateRef),
					Message:            fmt.Sprintf("getting configmap %s/%s: %s", namespace, string(caCertRef.Name), err),
				}
			}
			caCRT = configmap.Data["ca.crt"]
		case kindSecret:
			secret, err := p.k8sClient.GetSecret(namespace, string(caCertRef.Name))
			if err != nil {
				return nil, metav1.Condition{
					Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.BackendTLSPolicyReasonInvalidCACertificateRef),
					Message:            fmt.Sprintf("getting secret %s/%s: %s", namespace, string(caCertRef.Name), err),
				}
			}
			caCRT = string(secret.Data["ca.crt"])

		case kindClusterTrustBundle:
			ctb, err := p.k8sClient.GetClusterTrustBundle(string(caCertRef.Name))
			if err != nil {
				return nil, metav1.Condition{
					Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.BackendTLSPolicyReasonInvalidCACertificateRef),
					Message:            fmt.Sprintf("Cannot get ClusterTrustBundle %s: %s", string(caCertRef.Name), err),
				}
			}

			if ctb.Spec.TrustBundle == "" {
				return nil, metav1.Condition{
					Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
					Status:             metav1.ConditionFalse,
					ObservedGeneration: policy.Generation,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatev1.BackendTLSPolicyReasonInvalidCACertificateRef),
					Message:            fmt.Sprintf("ClusterTrustBundle %s has an empty trustBundle", string(caCertRef.Name)),
				}
			}

			caCRT = ctb.Spec.TrustBundle
		}

		if caCRT == "" {
			return nil, metav1.Condition{
				Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: policy.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             string(gatev1.BackendTLSPolicyReasonInvalidCACertificateRef),
				Message:            fmt.Sprintf("%s %s/%s does not have a ca.crt", caCertRef.Kind, namespace, string(caCertRef.Name)),
			}
		}

		st.RootCAs = append(st.RootCAs, types.FileOrContent(caCRT))
	}

	return st, metav1.Condition{
		Type:               string(gatev1.BackendTLSPolicyConditionResolvedRefs),
		Status:             metav1.ConditionTrue,
		ObservedGeneration: policy.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             string(gatev1.BackendTLSPolicyReasonResolvedRefs),
	}
}

// backendTLSOptions holds the TLS settings from the options of a BackendTLSPolicy.
type backendTLSOptions struct {
	MinVersion       string
	MaxVersion       string
	CipherSuites     []string
	CurvePreferences []string
}

// applyTLSOptions sets the TLS settings from the BackendTLSPolicy options on the given ServersTransport.
// The options of the other implementations are ignored.
func applyTLSOptions(st *dynamic.ServersTransport, options map[gatev1.AnnotationKey]gatev1.AnnotationValue) error {
	opts, err := parseTLSOptions(options)
	if err != nil {
		return err
	}

	st.MinVersion = opts.MinVersion
	st.MaxVersion = opts.MaxVersion
	st.CipherSuites = opts.CipherSuites
	st.CurvePreferences = opts.CurvePreferences

	return nil
}

// applyTCPTLSOptions sets the TLS settings from the BackendTLSPolicy options on the given TCP ServersTransport TLS configuration.
// The options of the other implementations are ignored.
func applyTCPTLSOptions(tlsConfig *dynamic.TLSClientConfig, options map[gatev1.AnnotationKey]gatev1.AnnotationValue) error {
	opts, err := parseTLSOptions(options)
	if err != nil {
		return err
	}

	tlsConfig.MinVersion = opts.MinVersion
	tlsConfig.MaxVersion = opts.MaxVersion
	tlsConfig.CipherSuites = opts.CipherSuites
	tlsConfig.CurvePreferences = opts.CurvePreferences

	return nil
}

// parseTLSOptions reads and validates the TLS settings from the BackendTLSPolicy options.
// The options of the other implementations are ignored.
func parseTLSOptions(options map[gatev1.AnnotationKey]gatev1.AnnotationValue) (backendTLSOptions, error) {
	var opts backendTLSOptions

	// The options are sorted to report a stable error.
	for _, key := range slices.Sorted(maps.Keys(options)) {
		if !strings.HasPrefix(string(key), annotationsPrefix) {
			continue
		}

		value := string(options[key])

		switch key {
		case tlsOptionMinVersion:
			if _, ok := tls.MinVersion[value]; !ok {
				return backendTLSOptions{}, fmt.Errorf("invalid TLS option %q: unknown version %q", key, value)
			}
			opts.MinVersion = value
		case tlsOptionMaxVersion:
			if _, ok := tls.MaxVersion[value]; !ok {
				return backendTLSOptions{}, fmt.Errorf("invalid TLS option %q: unknown version %q", key, value)
			}
			opts.MaxVersion = value
		case tlsOptionCipherSuites:
			opts.CipherSuites = splitTLSOption(value)
			for _, cipherSuite := range opts.CipherSuites {
				if _, ok := tls.CipherSuites[cipherSuite]; !ok {
					return backendTLSOptions{}, fmt.Errorf("invalid TLS option %q: unknown cipher suite %q", key, cipherSuite)
				}
			}
		case tlsOptionCurvePreferences:
			opts.CurvePreferences = splitTLSOption(value)
			for _, curve := range opts.CurvePreferences {
				if _, ok := tls.CurveIDs[curve]; !ok {
					return backendTLSOptions{}, fmt.Errorf("invalid TLS option %q: unknown curve %q", key, curve)
				}
			}
		default:
			return backendTLSOptions{}, fmt.Errorf("unsupported TLS option %q", key)
		}
	}

	// An invalid TLS setting would make the ServersTransport fall back on the default TLS configuration.
	if opts.MaxVersion != "" && tls.MinVersion[opts.MinVersion] > tls.MaxVersion[opts.MaxVersion] {
		return backendTLSOptions{}, fmt.Errorf("invalid TLS options: minimum version %s is above the maximum version %s", opts.MinVersion, opts.MaxVersion)
	}

	return opts, nil
}

func splitTLSOption(value string) []string {
	var values []string
	for v := range strings.SplitSeq(value, ",") {
		values = append(values, strings.TrimSpace(v))
	}

	return values
}

func buildHostRule(hostnames []gatev1.Hostname) (string, int) {
	var rules []string
	var priority int

	for _, hostname := range hostnames {
		host := string(hostname)

		if priority < len(host) {
			priority = len(host)
		}

		rules = append(rules, fmt.Sprintf("Host(%q)", hostnameMatcherValue(host)))
	}

	switch len(rules) {
	case 0:
		return "", 0
	case 1:
		return rules[0], priority
	default:
		return fmt.Sprintf("(%s)", strings.Join(rules, " || ")), priority
	}
}

// buildMatchRule builds the route rule and computes its priority.
// The current priority computing is rather naive but aims to fulfill Conformance tests suite requirement.
// The priority is computed to match the following precedence order:
//
// * "Exact" path match (+100000).
// * "Prefix" path match with largest number of characters (+10000 + nb_characters*100).
// * Method match (+1000).
// * Largest number of header matches (+100 each).
// * Largest number of query param matches (+10 each).
//
// In case of multiple matches for a route, the maximum priority among all matches is retain.
func buildMatchRule(hostnames []gatev1.Hostname, match gatev1.HTTPRouteMatch) (string, int) {
	path := ptr.Deref(match.Path, gatev1.HTTPPathMatch{
		Type:  new(gatev1.PathMatchPathPrefix),
		Value: new("/"),
	})

	var priority int
	var matchRules []string

	pathRule, pathPriority := buildPathRule(path)
	matchRules = append(matchRules, pathRule)
	priority += pathPriority

	if match.Method != nil {
		matchRules = append(matchRules, fmt.Sprintf("Method(%q)", *match.Method))
		priority += 1000
	}

	headerRules, headersPriority := buildHeaderRules(match.Headers)
	matchRules = append(matchRules, headerRules...)
	priority += headersPriority

	queryParamRules, queryParamsPriority := buildQueryParamRules(match.QueryParams)
	matchRules = append(matchRules, queryParamRules...)
	priority += queryParamsPriority

	matchRulesStr := strings.Join(matchRules, " && ")

	hostRule, hostPriority := buildHostRule(hostnames)

	if hostRule == "" {
		return matchRulesStr, priority
	}

	// A route with a host should match over the same route with no host.
	priority += hostPriority
	return hostRule + " && " + matchRulesStr, priority
}

func buildPathRule(pathMatch gatev1.HTTPPathMatch) (string, int) {
	pathType := ptr.Deref(pathMatch.Type, gatev1.PathMatchPathPrefix)
	pathValue := ptr.Deref(pathMatch.Value, "/")

	switch pathType {
	case gatev1.PathMatchExact:
		return fmt.Sprintf("Path(%q)", pathValue), 100000

	case gatev1.PathMatchPathPrefix:
		// PathPrefix(`/`) rule is a catch-all,
		// here we ensure it would be evaluated last.
		if pathValue == "/" {
			return `PathPrefix("/")`, 1
		}

		pv := strings.TrimSuffix(pathValue, "/")
		return fmt.Sprintf("(Path(%q) || PathPrefix(%q))", pv, fmt.Sprintf("%s/", pv)), 10000 + len(pathValue)*100

	case gatev1.PathMatchRegularExpression:
		return fmt.Sprintf("PathRegexp(%q)", pathValue), 10000 + len(pathValue)*100

	default:
		return `PathPrefix("/")`, 1
	}
}

func buildHeaderRules(headers []gatev1.HTTPHeaderMatch) ([]string, int) {
	var (
		rules    []string
		priority int
	)
	for _, header := range headers {
		typ := ptr.Deref(header.Type, gatev1.HeaderMatchExact)
		switch typ {
		case gatev1.HeaderMatchExact:
			rules = append(rules, fmt.Sprintf("Header(%q,%q)", header.Name, header.Value))
		case gatev1.HeaderMatchRegularExpression:
			rules = append(rules, fmt.Sprintf("HeaderRegexp(%q,%q)", header.Name, header.Value))
		}
		priority += 100
	}

	return rules, priority
}

func buildQueryParamRules(queryParams []gatev1.HTTPQueryParamMatch) ([]string, int) {
	var (
		rules    []string
		priority int
	)
	for _, qp := range queryParams {
		typ := ptr.Deref(qp.Type, gatev1.QueryParamMatchExact)
		switch typ {
		case gatev1.QueryParamMatchExact:
			rules = append(rules, fmt.Sprintf("Query(%q,%q)", qp.Name, qp.Value))
		case gatev1.QueryParamMatchRegularExpression:
			rules = append(rules, fmt.Sprintf("QueryRegexp(%q,%q)", qp.Name, qp.Value))
		}
		priority += 10
	}

	return rules, priority
}

// createRequestHeaderModifier does not enforce/check the configuration,
// as the spec indicates that either the webhook or CEL (since v1.0 GA Release) should enforce that.
func createRequestHeaderModifier(filter *gatev1.HTTPHeaderFilter, filterSource dynamic.KubernetesRef) *dynamic.Middleware {
	sets := map[string]string{}
	for _, header := range filter.Set {
		sets[string(header.Name)] = header.Value
	}

	adds := map[string]string{}
	for _, header := range filter.Add {
		adds[string(header.Name)] = header.Value
	}

	return &dynamic.Middleware{
		RequestHeaderModifier: &dynamic.HeaderModifier{
			Set:    sets,
			Add:    adds,
			Remove: filter.Remove,
		},
		Metadata: k8s.NewMetadata(filterSource),
	}
}

// createResponseHeaderModifier does not enforce/check the configuration,
// as the spec indicates that either the webhook or CEL (since v1.0 GA Release) should enforce that.
func createResponseHeaderModifier(filter *gatev1.HTTPHeaderFilter, filterSource dynamic.KubernetesRef) *dynamic.Middleware {
	sets := map[string]string{}
	for _, header := range filter.Set {
		sets[string(header.Name)] = header.Value
	}

	adds := map[string]string{}
	for _, header := range filter.Add {
		adds[string(header.Name)] = header.Value
	}

	return &dynamic.Middleware{
		ResponseHeaderModifier: &dynamic.HeaderModifier{
			Set:    sets,
			Add:    adds,
			Remove: filter.Remove,
		},
		Metadata: k8s.NewMetadata(filterSource),
	}
}

func createRequestRedirect(filter *gatev1.HTTPRequestRedirectFilter, pathMatch gatev1.HTTPPathMatch, filterSource dynamic.KubernetesRef) *dynamic.Middleware {
	var hostname *string
	if filter.Hostname != nil {
		hostname = new(string(*filter.Hostname))
	}

	var port *string
	filterScheme := ptr.Deref(filter.Scheme, "")
	if filterScheme == schemeHTTP || filterScheme == schemeHTTPS {
		port = new("")
	}
	if filter.Port != nil {
		port = new(strconv.Itoa(int(*filter.Port)))
	}

	var path *string
	var pathPrefix *string
	if filter.Path != nil {
		switch filter.Path.Type {
		case gatev1.FullPathHTTPPathModifier:
			path = filter.Path.ReplaceFullPath
		case gatev1.PrefixMatchHTTPPathModifier:
			path = filter.Path.ReplacePrefixMatch
			pathPrefix = pathMatch.Value
		}
	}

	return &dynamic.Middleware{
		RequestRedirect: &dynamic.RequestRedirect{
			Scheme:     filter.Scheme,
			Hostname:   hostname,
			Port:       port,
			Path:       path,
			PathPrefix: pathPrefix,
			StatusCode: ptr.Deref(filter.StatusCode, http.StatusFound),
		},
		Metadata: k8s.NewMetadata(filterSource),
	}
}

func createURLRewrite(filter *gatev1.HTTPURLRewriteFilter, pathMatch gatev1.HTTPPathMatch, filterSource dynamic.KubernetesRef) (*dynamic.Middleware, error) {
	if filter.Path == nil && filter.Hostname == nil {
		return nil, errors.New("empty configuration")
	}

	var host *string
	if filter.Hostname != nil {
		host = new(string(*filter.Hostname))
	}

	var path *string
	var pathPrefix *string
	if filter.Path != nil {
		switch filter.Path.Type {
		case gatev1.FullPathHTTPPathModifier:
			path = filter.Path.ReplaceFullPath
		case gatev1.PrefixMatchHTTPPathModifier:
			path = filter.Path.ReplacePrefixMatch
			pathPrefix = pathMatch.Value
		}
	}

	return &dynamic.Middleware{
		URLRewrite: &dynamic.URLRewrite{
			Hostname:   host,
			Path:       path,
			PathPrefix: pathPrefix,
		},
		Metadata: k8s.NewMetadata(filterSource),
	}, nil
}

func createCORS(filter *gatev1.HTTPCORSFilter, filterSource dynamic.KubernetesRef) *dynamic.Middleware {
	var allowOrigins, allowOriginsRegex []string
	for _, origin := range filter.AllowOrigins {
		if prefix, suffix, found := strings.Cut(string(origin), "*"); found {
			switch {
			case prefix != "" || suffix != "":
				allowOriginsRegex = append(allowOriginsRegex, "^"+regexp.QuoteMeta(prefix)+`.*`+regexp.QuoteMeta(suffix)+"$")
			default:
				// Convert to regex so the middleware echoes the specific request origin rather than the literal "*".
				// The Gateway API conformance tests require the specific origin, even when AllowCredentials is false/unset.
				allowOriginsRegex = append(allowOriginsRegex, ".*")
			}
			continue
		}

		allowOrigins = append(allowOrigins, string(origin))
	}

	var allowMethods []string
	for _, m := range filter.AllowMethods {
		allowMethods = append(allowMethods, string(m))
	}

	var allowHeaders []string
	for _, h := range filter.AllowHeaders {
		allowHeaders = append(allowHeaders, string(h))
	}

	var exposeHeaders []string
	for _, h := range filter.ExposeHeaders {
		exposeHeaders = append(exposeHeaders, string(h))
	}

	return &dynamic.Middleware{
		Headers: &dynamic.Headers{
			AccessControlAllowCredentials:     ptr.Deref(filter.AllowCredentials, false),
			AccessControlAllowOriginList:      allowOrigins,
			AccessControlAllowOriginListRegex: allowOriginsRegex,
			AccessControlAllowMethods:         allowMethods,
			AccessControlAllowHeaders:         allowHeaders,
			AccessControlExposeHeaders:        exposeHeaders,
			AccessControlMaxAge:               new(int64(filter.MaxAge)),
		},
		Metadata: k8s.NewMetadata(filterSource),
	}
}

func createRetry(ctx context.Context, retry *gatev1.HTTPRouteRetry, maxRequestBodyBytes int64) *dynamic.Middleware {
	// The Gateway API attempts are the number of retries,
	// whereas the Traefik ones also count the initial request, hence the +1.
	r := &dynamic.Retry{
		Attempts:            ptr.Deref(retry.Attempts, 1) + 1,
		MaxRequestBodyBytes: &maxRequestBodyBytes,
	}

	for _, code := range retry.Codes {
		r.Status = append(r.Status, strconv.Itoa(int(code)))
	}

	if retry.Backoff != nil {
		// The CRD validation guarantees a valid GEP-2257 duration string.
		if backoff, err := time.ParseDuration(string(*retry.Backoff)); err != nil {
			log.Ctx(ctx).Error().Err(err).Msg("Ignoring HTTPRoute retry.backoff: invalid duration")
		} else {
			r.InitialInterval = ptypes.Duration(backoff)
		}
	}

	return &dynamic.Middleware{Retry: r}
}

func getHTTPServiceProtocol(portSpec corev1.ServicePort) (string, error) {
	if portSpec.Protocol != corev1.ProtocolTCP {
		return "", errors.New("only TCP protocol is supported")
	}

	if portSpec.AppProtocol == nil {
		// Without an appProtocol the backend is assumed to serve plain HTTP.
		return schemeHTTP, nil
	}

	switch ap := strings.ToLower(*portSpec.AppProtocol); ap {
	case appProtocolH2C:
		return schemeH2C, nil
	case appProtocolHTTP, appProtocolWS:
		return schemeHTTP, nil
	case appProtocolHTTPS, appProtocolWSS:
		return schemeHTTPS, nil
	default:
		return "", fmt.Errorf("unsupported application protocol %s", ap)
	}
}

func mergeHTTPConfiguration(from, to *dynamic.Configuration) {
	if from == nil || from.HTTP == nil || to == nil {
		return
	}

	if to.HTTP == nil {
		to.HTTP = from.HTTP
		return
	}

	if to.HTTP.Routers == nil {
		to.HTTP.Routers = map[string]*dynamic.Router{}
	}
	for name, router := range from.HTTP.Routers {
		if router == nil {
			continue
		}

		existing, ok := to.HTTP.Routers[name]
		if !ok || existing == nil {
			to.HTTP.Routers[name] = router
			continue
		}

		// A route attaching to overlapping listeners on the same entry point produces the same router name
		// for distinct parent routers; merge their parent references and Kubernetes sources instead of overwriting.
		parentRefs := slices.Clone(existing.ParentRefs)
		for _, parentRef := range router.ParentRefs {
			if !slices.Contains(parentRefs, parentRef) {
				parentRefs = append(parentRefs, parentRef)
			}
		}
		existing.ParentRefs = parentRefs

		if router.Metadata != nil && router.Metadata.Kubernetes != nil {
			if existing.Metadata == nil {
				existing.Metadata = &dynamic.Metadata{}
			}
			if existing.Metadata.Kubernetes == nil {
				existing.Metadata.Kubernetes = &dynamic.KubernetesMetadata{
					Primary: router.Metadata.Kubernetes.Primary,
				}
			}
			existing.Metadata.Kubernetes.Sources.Add(router.Metadata.Kubernetes.Sources...)
		}
	}

	if to.HTTP.Middlewares == nil {
		to.HTTP.Middlewares = map[string]*dynamic.Middleware{}
	}
	maps.Copy(to.HTTP.Middlewares, from.HTTP.Middlewares)

	if to.HTTP.Services == nil {
		to.HTTP.Services = map[string]*dynamic.Service{}
	}
	maps.Copy(to.HTTP.Services, from.HTTP.Services)

	if to.HTTP.ServersTransports == nil {
		to.HTTP.ServersTransports = map[string]*dynamic.ServersTransport{}
	}
	maps.Copy(to.HTTP.ServersTransports, from.HTTP.ServersTransports)
}

// loadRequestMirror returns the middleware mirroring the requests to the backend of the given filter.
func (p *Provider) loadRequestMirror(ctx context.Context, gatewayName, gatewayNamespace string, listener gatewayListener, conf *dynamic.Configuration, name string, route *gatev1.HTTPRoute, filterSource dynamic.KubernetesRef, filter *gatev1.HTTPRequestMirrorFilter, pathMatch *gatev1.HTTPPathMatch, statusReport *StatusReport) (*dynamic.Middleware, error) {
	if filter == nil {
		return nil, errors.New("missing configuration")
	}

	mirrorBackendRef := gatev1.HTTPBackendRef{BackendObjectReference: filter.BackendRef}
	backendSource := dynamic.MakeKubernetesRef(route, filterSource.Path+"/requestMirror/backendRef")
	serviceName, errCondition := p.loadService(ctx, gatewayName, gatewayNamespace, listener, conf, name, route, 0, mirrorBackendRef, backendSource, dynamic.KubernetesRef{}, pathMatch, 0, statusReport)
	if errCondition != nil {
		return nil, errors.New(errCondition.Message)
	}

	// When neither the percent nor the fraction is set, all the requests are mirrored.
	var numerator, denominator int64 = 1, 1
	switch {
	case filter.Percent != nil:
		numerator, denominator = min(max(int64(*filter.Percent), 0), 100), 100

	case filter.Fraction != nil:
		denominator = int64(ptr.Deref(filter.Fraction.Denominator, 100))
		if denominator <= 0 {
			numerator, denominator = 0, 1
		} else {
			numerator = min(max(int64(filter.Fraction.Numerator), 0), denominator)
		}
	}

	return &dynamic.Middleware{
		RequestMirror: &dynamic.RequestMirror{
			Service:     serviceName,
			Numerator:   numerator,
			Denominator: denominator,
		},
		Metadata: k8s.NewMetadata(filterSource),
	}, nil
}
