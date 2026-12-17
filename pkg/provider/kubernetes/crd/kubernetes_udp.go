package crd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	traefikv1alpha1 "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/traefikio/v1alpha1"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func (p *Provider) loadIngressRouteUDPConfiguration(ctx context.Context, client *Client) *dynamic.UDPConfiguration {
	conf := &dynamic.UDPConfiguration{
		Routers:  map[string]*dynamic.UDPRouter{},
		Services: map[string]*dynamic.UDPService{},
	}

	for _, ingressRouteUDP := range client.GetIngressRouteUDPs() {
		logger := log.Ctx(ctx).With().Str("ingress", ingressRouteUDP.Name).Str("namespace", ingressRouteUDP.Namespace).Logger()

		ingressClassName, usingDeprecatedAnnotation := getIngressClassName(ingressRouteUDP.Spec.IngressClassName, ingressRouteUDP.Annotations)
		if usingDeprecatedAnnotation {
			logger.Warn().Msgf("'%s' is a deprecated annotation, please use spec.ingressClassName instead.", annotationKubernetesIngressClass)
		}
		if !shouldProcessIngress(p.IngressClass, ingressClassName) {
			continue
		}

		ingressName := ingressRouteUDP.Name
		if len(ingressName) == 0 {
			ingressName = ingressRouteUDP.GenerateName
		}

		for i, route := range ingressRouteUDP.Spec.Routes {
			routeIndex := strconv.Itoa(i)

			routerName := p.nameBuilder.udpRouter(ingressRouteUDP.Namespace, ingressName, i)

			serviceName := routerName

			var wrrName string
			if p.nameBuilder.safe && len(route.Services) > 1 {
				wrrName = makeSafeKey(ingressRouteUDP.Namespace, ingressName, routeIndex, roleWRR)
			}

			for si, service := range route.Services {
				balancerServerUDP, err := p.createLoadBalancerServerUDP(client, ingressRouteUDP.Namespace, service)
				if err != nil {
					logger.Error().
						Str("serviceName", service.Name).
						Stringer("servicePort", &service.Port).
						Err(err).
						Msg("Cannot create service")
					continue
				}

				balancerServerUDP.Metadata.Kubernetes.Sources.Add(dynamic.MakeKubernetesRef(ingressRouteUDP, fmt.Sprintf("/spec/routes/%d/services/%d", i, si)))

				// If there is only one service defined, we skip the creation of the load balancer of services,
				// i.e. the service on top is directly a load balancer of servers.
				if len(route.Services) == 1 {
					if p.nameBuilder.safe {
						serviceName = makeSafeKey(ingressRouteUDP.Namespace, ingressName, routeIndex, roleLB)
					}
					addToConfig(&logger, "service", serviceName, conf.Services, balancerServerUDP)
					break
				}

				var serviceKey string
				if p.nameBuilder.safe {
					serviceName = wrrName
					serviceKey = makeSafeKey(ingressRouteUDP.Namespace, ingressName, routeIndex, roleWRR, strconv.Itoa(si), namespaceOrParentNamespace(service.Namespace, ingressRouteUDP.Namespace), service.Name, service.Port.String())
				} else {
					serviceKey = fmt.Sprintf("%s-%s-%s", serviceName, service.Name, service.Port.String())
				}

				addToConfig(&logger, "service", serviceKey, conf.Services, balancerServerUDP)

				srv := dynamic.UDPWRRService{Name: serviceKey}
				srv.SetDefaults()
				if service.Weight != nil {
					srv.Weight = service.Weight
				}

				if conf.Services[serviceName] == nil {
					conf.Services[serviceName] = &dynamic.UDPService{
						Weighted: &dynamic.UDPWeightedRoundRobin{},
						Metadata: k8s.NewServiceMetadata(dynamic.MakeKubernetesRef(ingressRouteUDP, fmt.Sprintf("/spec/routes/%d/services", i))),
					}
				}
				conf.Services[serviceName].Weighted.Services = append(conf.Services[serviceName].Weighted.Services, srv)
			}

			addToConfig(&logger, "router", routerName, conf.Routers, &dynamic.UDPRouter{
				EntryPoints: ingressRouteUDP.Spec.EntryPoints,
				Service:     serviceName,
				Metadata:    k8s.NewMetadata(dynamic.MakeKubernetesRef(ingressRouteUDP, fmt.Sprintf("/spec/routes/%d", i))),
			})
		}
	}

	return conf
}

func (p *Provider) createLoadBalancerServerUDP(client *Client, parentNamespace string, service traefikv1alpha1.ServiceUDP) (*dynamic.UDPService, error) {
	ns := parentNamespace
	if len(service.Namespace) > 0 {
		if !isNamespaceAllowed(p.AllowCrossNamespace, parentNamespace, service.Namespace) {
			return nil, fmt.Errorf("udp service %s/%s is not in the parent resource namespace %s", service.Namespace, service.Name, ns)
		}

		ns = service.Namespace
	}

	servers, metadata, err := p.loadUDPServers(client, ns, service)
	if err != nil {
		return nil, err
	}

	udpService := &dynamic.UDPService{
		LoadBalancer: &dynamic.UDPServersLoadBalancer{
			Servers: servers,
		},
		Metadata: metadata,
	}

	return udpService, nil
}

// loadUDPServers returns the servers of svc, along with a reference to the Service port they are built from.
func (p *Provider) loadUDPServers(client *Client, namespace string, svc traefikv1alpha1.ServiceUDP) ([]dynamic.UDPServer, *dynamic.ServiceMetadata, error) {
	service, exists, err := client.GetService(namespace, svc.Name)
	if err != nil {
		return nil, nil, err
	}

	if !exists {
		return nil, nil, errors.New("service not found")
	}

	if service.Spec.Type == corev1.ServiceTypeExternalName && !p.AllowExternalNameServices {
		return nil, nil, fmt.Errorf("externalName services not allowed: %s/%s", namespace, svc.Name)
	}

	svcPort, err := getServicePort(service, svc.Port)
	if err != nil {
		return nil, nil, err
	}

	metadata := k8s.NewServiceMetadata(dynamic.MakeKubernetesRef(service, servicePortPath(service, svcPort)))
	metadata.Kubernetes.ServicePort = svc.Port.String()

	var servers []dynamic.UDPServer
	if service.Spec.Type == corev1.ServiceTypeNodePort && svc.NodePortLB {
		if p.DisableClusterScopeResources {
			return nil, nil, errors.New("nodes lookup is disabled")
		}

		allnodes, nodesExists, nodesErr := client.GetNodes()
		if nodesErr != nil {
			return nil, nil, nodesErr
		}

		if !nodesExists || len(nodes) == 0 {
			return nil, nil, fmt.Errorf("nodes not found for NodePort service %s/%s", svc.Namespace, svc.Name)
		}

		filteredNodes := allnodes
		// if service traffic policy is Local, then only use the nodes where pod is running
		if service.Spec.ExternalTrafficPolicy == corev1.ServiceExternalTrafficPolicyTypeLocal {
			filteredNodes = make([]*corev1.Node, 0)
			endpointSlices, err := client.GetEndpointSlicesForService(namespace, svc.Name)
			if err != nil {
				return nil, fmt.Errorf("getting endpointslices: %w", err)
			}

			for _, endpointSlice := range endpointSlices {
				for _, endpoint := range endpointSlice.Endpoints {
					// if endpoint is ready, take the node name filter the nodes
					if endpoint.Conditions.Ready == nil || !*endpoint.Conditions.Ready {
						continue
					}
					// filter nodes by node name
					for _, node := range allnodes {
						if node.Name == *endpoint.NodeName {
							filteredNodes = append(filteredNodes, node)
							break
						}
					}
				}
			}
		}

		for _, node := range filteredNodes {
			for _, addr := range node.Status.Addresses {
				if addr.Type == corev1.NodeInternalIP {
					servers = append(servers, dynamic.UDPServer{
						Address: net.JoinHostPort(addr.Address, strconv.Itoa(int(svcPort.NodePort))),
					})
				}
			}
		}

		if len(servers) == 0 {
			return nil, nil, fmt.Errorf("no servers were generated for service %s/%s", svc.Namespace, svc.Name)
		}

		return servers, metadata, nil
	}

	if service.Spec.Type == corev1.ServiceTypeExternalName {
		servers = append(servers, dynamic.UDPServer{
			Address: net.JoinHostPort(service.Spec.ExternalName, strconv.Itoa(int(svcPort.Port))),
		})
	} else {
		nativeLB := p.NativeLBByDefault
		if svc.NativeLB != nil {
			nativeLB = *svc.NativeLB
		}
		if nativeLB {
			address, err := getNativeServiceAddress(*service, *svcPort)
			if err != nil {
				return nil, nil, fmt.Errorf("getting native Kubernetes Service address: %w", err)
			}

			return []dynamic.UDPServer{{Address: address}}, metadata, nil
		}

		endpointSlices, err := client.GetEndpointSlicesForService(namespace, svc.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("getting endpointslices: %w", err)
		}

		addresses := map[string]struct{}{}
		for _, endpointSlice := range endpointSlices {
			var port int32
			for _, p := range endpointSlice.Ports {
				if p.Name != nil && svcPort.Name == *p.Name {
					port = ptr.Deref(p.Port, 0)
					break
				}
			}
			if port == 0 {
				continue
			}

			for _, endpoint := range endpointSlice.Endpoints {
				if !ptr.Deref(endpoint.Conditions.Ready, true) {
					continue
				}

				for _, address := range endpoint.Addresses {
					if _, ok := addresses[address]; ok {
						continue
					}

					addresses[address] = struct{}{}
					servers = append(servers, dynamic.UDPServer{
						Address: net.JoinHostPort(address, strconv.Itoa(int(port))),
					})
				}
			}
		}
	}

	if len(servers) == 0 && !p.AllowEmptyServices {
		return nil, nil, fmt.Errorf("no servers found for %s/%s", namespace, svc.Name)
	}

	return servers, metadata, nil
}
