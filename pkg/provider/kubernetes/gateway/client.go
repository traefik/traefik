package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"github.com/traefik/traefik/v3/pkg/types"
	authorizationv1 "k8s.io/api/authorization/v1"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	kerror "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	ktypes "k8s.io/apimachinery/pkg/types"
	kinformers "k8s.io/client-go/informers"
	kclientset "k8s.io/client-go/kubernetes"
	kscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
	gateclientset "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned"
	gatescheme "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/scheme"
	gateinformers "sigs.k8s.io/gateway-api/pkg/client/informers/externalversions"
)

const (
	resyncPeriod = 10 * time.Minute

	// minGatewayAPIVersion is the minimum version of the Gateway API CRDs required by the provider.
	// It is not the version of the Gateway API dependency, which can be a later patch version.
	minGatewayAPIVersion = "v1.7.0"
)

// Client reads the Kubernetes resources that the provider builds the configuration from.
type Client struct {
	csGateway gateclientset.Interface
	csKube    kclientset.Interface

	factoryNamespace    kinformers.SharedInformerFactory
	factoryGatewayClass gateinformers.SharedInformerFactory
	factoriesGateway    map[string]gateinformers.SharedInformerFactory
	factoriesKube       map[string]kinformers.SharedInformerFactory
	factoriesSecret     map[string]kinformers.SharedInformerFactory

	isNamespaceAll    bool
	watchedNamespaces []string

	gatewayClass  string
	labelSelector string

	// The ClusterTrustBundle API is optional, and an informer that cannot list or watch
	// the resource blocks the cache sync, so both are checked before watching it.
	clusterTrustBundleAPIServed bool
	clusterTrustBundleAllowed   bool
}

// NewClient creates a client that reads the resources from the given clientsets, with the options of the provider.
func NewClient(provider *Provider, csKube kclientset.Interface, csGateway gateclientset.Interface) *Client {
	return &Client{
		csGateway:        csGateway,
		csKube:           csKube,
		factoriesGateway: make(map[string]gateinformers.SharedInformerFactory),
		factoriesKube:    make(map[string]kinformers.SharedInformerFactory),
		factoriesSecret:  make(map[string]kinformers.SharedInformerFactory),
		gatewayClass:     provider.GatewayClass,
		labelSelector:    provider.LabelSelector,
	}
}

// WatchAll starts namespace-specific controllers for all relevant kinds.
func (c *Client) WatchAll(ctx context.Context, namespaces []string, stopCh <-chan struct{}) (<-chan any, error) {
	logger := log.Ctx(ctx)

	eventCh := make(chan any, 1)
	eventHandler := &k8s.ResourceEventHandler{Ev: eventCh}

	if len(namespaces) == 0 {
		namespaces = []string{metav1.NamespaceAll}
		c.isNamespaceAll = true
	}

	c.watchedNamespaces = namespaces

	notOwnedByHelm := func(opts *metav1.ListOptions) {
		opts.LabelSelector = "owner!=helm"
	}

	gatewayClassOptions := func(options *metav1.ListOptions) {
		switch {
		case c.labelSelector != "":
			options.LabelSelector = c.labelSelector
		case c.gatewayClass != "":
			options.FieldSelector = fields.OneTermEqualSelector("metadata.name", c.gatewayClass).String()
		}
	}

	c.factoryNamespace = kinformers.NewSharedInformerFactoryWithOptions(c.csKube, resyncPeriod, kinformers.WithTransform(k8s.StripManagedFields))
	err := addEventHandler(logger, c.factoryNamespace.Core().V1().Namespaces().Informer(), eventHandler)
	if err != nil {
		return nil, err
	}

	c.clusterTrustBundleAPIServed, err = c.isClusterTrustBundleAPIServed(ctx)
	if err != nil {
		return nil, fmt.Errorf("checking ClusterTrustBundle API availability: %w", err)
	}

	if c.clusterTrustBundleAPIServed {
		c.clusterTrustBundleAllowed, err = c.isClusterTrustBundleAllowed(ctx)
		if err != nil {
			return nil, fmt.Errorf("checking ClusterTrustBundle permissions: %w", err)
		}
	}

	if c.clusterTrustBundleAPIServed && c.clusterTrustBundleAllowed {
		err = addEventHandler(logger, c.factoryNamespace.Certificates().V1().ClusterTrustBundles().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
	}

	c.factoryGatewayClass = gateinformers.NewSharedInformerFactoryWithOptions(c.csGateway, resyncPeriod, gateinformers.WithTweakListOptions(gatewayClassOptions), gateinformers.WithTransform(k8s.StripManagedFields))
	err = addEventHandler(logger, c.factoryGatewayClass.Gateway().V1().GatewayClasses().Informer(), eventHandler)
	if err != nil {
		return nil, err
	}

	for _, ns := range namespaces {
		factoryKube := kinformers.NewSharedInformerFactoryWithOptions(c.csKube, resyncPeriod, kinformers.WithNamespace(ns), kinformers.WithTransform(k8s.StripManagedFieldsAndSetGVK(kscheme.Scheme)))
		err = addEventHandler(logger, factoryKube.Core().V1().Services().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		endpointSliceInformer := factoryKube.Discovery().V1().EndpointSlices().Informer()
		if err = endpointSliceInformer.AddIndexers(k8s.EndpointSliceByServiceNameIndexers); err != nil {
			return nil, err
		}
		err = addEventHandler(logger, endpointSliceInformer, eventHandler)
		if err != nil {
			return nil, err
		}

		factoryGateway := gateinformers.NewSharedInformerFactoryWithOptions(c.csGateway, resyncPeriod, gateinformers.WithNamespace(ns), gateinformers.WithTransform(k8s.StripManagedFieldsAndSetGVK(gatescheme.Scheme)))
		err = addEventHandler(logger, factoryGateway.Gateway().V1().Gateways().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		err = addEventHandler(logger, factoryGateway.Gateway().V1().HTTPRoutes().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		err = addEventHandler(logger, factoryGateway.Gateway().V1().GRPCRoutes().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		err = addEventHandler(logger, factoryGateway.Gateway().V1().ReferenceGrants().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		err = addEventHandler(logger, factoryGateway.Gateway().V1().BackendTLSPolicies().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}
		err = addEventHandler(logger, factoryKube.Core().V1().ConfigMaps().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}

		err = addEventHandler(logger, factoryGateway.Gateway().V1().TLSRoutes().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}

		err = addEventHandler(logger, factoryGateway.Gateway().V1().ListenerSets().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}

		err = addEventHandler(logger, factoryGateway.Gateway().V1().TCPRoutes().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}

		factorySecret := kinformers.NewSharedInformerFactoryWithOptions(c.csKube, resyncPeriod, kinformers.WithNamespace(ns), kinformers.WithTweakListOptions(notOwnedByHelm), kinformers.WithTransform(k8s.StripManagedFields))
		err = addEventHandler(logger, factorySecret.Core().V1().Secrets().Informer(), eventHandler)
		if err != nil {
			return nil, err
		}

		c.factoriesGateway[ns] = factoryGateway
		c.factoriesKube[ns] = factoryKube
		c.factoriesSecret[ns] = factorySecret
	}

	c.factoryNamespace.Start(stopCh)
	c.factoryGatewayClass.Start(stopCh)

	for _, ns := range namespaces {
		c.factoriesGateway[ns].Start(stopCh)
		c.factoriesKube[ns].Start(stopCh)
		c.factoriesSecret[ns].Start(stopCh)
	}

	for t, ok := range c.factoryNamespace.WaitForCacheSync(stopCh) {
		if !ok {
			return nil, fmt.Errorf("timed out waiting for controller caches to sync %s", t.String())
		}
	}

	for t, ok := range c.factoryGatewayClass.WaitForCacheSync(stopCh) {
		if !ok {
			return nil, fmt.Errorf("timed out waiting for controller caches to sync %s", t.String())
		}
	}

	for _, ns := range namespaces {
		for t, ok := range c.factoriesGateway[ns].WaitForCacheSync(stopCh) {
			if !ok {
				return nil, fmt.Errorf("timed out waiting for controller caches to sync %s in namespace %q", t.String(), ns)
			}
		}

		for t, ok := range c.factoriesKube[ns].WaitForCacheSync(stopCh) {
			if !ok {
				return nil, fmt.Errorf("timed out waiting for controller caches to sync %s in namespace %q", t.String(), ns)
			}
		}

		for t, ok := range c.factoriesSecret[ns].WaitForCacheSync(stopCh) {
			if !ok {
				return nil, fmt.Errorf("timed out waiting for controller caches to sync %s in namespace %q", t.String(), ns)
			}
		}
	}

	return eventCh, nil
}

func (c *Client) ListNamespaces(selector labels.Selector) ([]string, error) {
	ns, err := c.factoryNamespace.Core().V1().Namespaces().Lister().List(selector)
	if err != nil {
		return nil, err
	}

	var namespaces []string
	for _, namespace := range ns {
		if !c.isWatchedNamespace(namespace.Name) {
			log.Warn().Msgf("Namespace %q is not within %q watched namespaces", selector, namespace)
			continue
		}
		namespaces = append(namespaces, namespace.Name)
	}
	return namespaces, nil
}

func (c *Client) ListHTTPRoutes() ([]*gatev1.HTTPRoute, error) {
	var httpRoutes []*gatev1.HTTPRoute
	for _, namespace := range c.watchedNamespaces {
		routes, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().HTTPRoutes().Lister().HTTPRoutes(namespace).List(labels.Everything())
		if err != nil {
			return nil, fmt.Errorf("listing HTTP routes in namespace %s", namespace)
		}

		httpRoutes = append(httpRoutes, routes...)
	}

	return httpRoutes, nil
}

func (c *Client) ListGRPCRoutes() ([]*gatev1.GRPCRoute, error) {
	var grpcRoutes []*gatev1.GRPCRoute
	for _, namespace := range c.watchedNamespaces {
		routes, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().GRPCRoutes().Lister().GRPCRoutes(namespace).List(labels.Everything())
		if err != nil {
			return nil, fmt.Errorf("listing GRPC routes in namespace %s", namespace)
		}

		grpcRoutes = append(grpcRoutes, routes...)
	}

	return grpcRoutes, nil
}

func (c *Client) ListTCPRoutes() ([]*gatev1.TCPRoute, error) {
	var tcpRoutes []*gatev1.TCPRoute
	for _, namespace := range c.watchedNamespaces {
		routes, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().TCPRoutes().Lister().TCPRoutes(namespace).List(labels.Everything())
		if err != nil {
			return nil, fmt.Errorf("listing TCP routes in namespace %s", namespace)
		}

		tcpRoutes = append(tcpRoutes, routes...)
	}

	return tcpRoutes, nil
}

func (c *Client) ListTLSRoutes() ([]*gatev1.TLSRoute, error) {
	var tlsRoutes []*gatev1.TLSRoute
	for _, namespace := range c.watchedNamespaces {
		routes, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().TLSRoutes().Lister().TLSRoutes(namespace).List(labels.Everything())
		if err != nil {
			return nil, fmt.Errorf("listing TLS routes in namespace %s", namespace)
		}

		tlsRoutes = append(tlsRoutes, routes...)
	}

	return tlsRoutes, nil
}

func (c *Client) ListReferenceGrants(namespace string) ([]*gatev1.ReferenceGrant, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get ReferenceGrants: namespace %s is not within watched namespaces", namespace)
	}

	referenceGrants, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().ReferenceGrants().Lister().ReferenceGrants(namespace).List(labels.Everything())
	if err != nil {
		return nil, err
	}

	return referenceGrants, nil
}

func (c *Client) ListGateways() []*gatev1.Gateway {
	var result []*gatev1.Gateway

	for ns, factory := range c.factoriesGateway {
		gateways, err := factory.Gateway().V1().Gateways().Lister().Gateways(ns).List(labels.Everything())
		if err != nil {
			log.Error().Err(err).Msgf("Failed to list Gateways in namespace %s", ns)
			continue
		}
		result = append(result, gateways...)
	}

	return result
}

// GetGateway returns the cached Gateway with the given name, nil when it does not exist.
func (c *Client) GetGateway(gateway ktypes.NamespacedName) (*gatev1.Gateway, error) {
	if !c.isWatchedNamespace(gateway.Namespace) {
		return nil, fmt.Errorf("cannot get Gateway %s/%s: namespace is not within watched namespaces", gateway.Namespace, gateway.Name)
	}

	currentGateway, err := c.factoriesGateway[c.lookupNamespace(gateway.Namespace)].Gateway().V1().Gateways().Lister().Gateways(gateway.Namespace).Get(gateway.Name)
	if err != nil {
		if kerror.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}

	return currentGateway, nil
}

func (c *Client) ListListenerSets() []*gatev1.ListenerSet {
	var result []*gatev1.ListenerSet

	for ns, factory := range c.factoriesGateway {
		listenerSets, err := factory.Gateway().V1().ListenerSets().Lister().ListenerSets(ns).List(labels.Everything())
		if err != nil {
			log.Error().Err(err).Msgf("Failed to list ListenerSets in namespace %s", ns)
			continue
		}
		result = append(result, listenerSets...)
	}

	return result
}

func (c *Client) ListGatewayClasses() ([]*gatev1.GatewayClass, error) {
	return c.factoryGatewayClass.Gateway().V1().GatewayClasses().Lister().List(labels.Everything())
}

// ListEndpointSlicesForService returns the EndpointSlices for the given service name in the given namespace.
func (c *Client) ListEndpointSlicesForService(namespace, serviceName string) ([]*discoveryv1.EndpointSlice, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get endpointslices for service %s/%s: namespace is not within watched namespaces", namespace, serviceName)
	}

	return k8s.EndpointSlicesByServiceName(
		c.factoriesKube[c.lookupNamespace(namespace)].Discovery().V1().EndpointSlices().Informer().GetIndexer(),
		namespace,
		serviceName,
	)
}

// ListBackendTLSPoliciesForService returns the BackendTLSPolicy for the given service name in the given namespace.
func (c *Client) ListBackendTLSPoliciesForService(namespace, serviceName string) ([]*gatev1.BackendTLSPolicy, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get BackendTLSPolicies for service %s/%s: namespace is not within watched namespaces", namespace, serviceName)
	}

	policies, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().BackendTLSPolicies().Lister().BackendTLSPolicies(namespace).List(labels.Everything())
	if err != nil {
		return nil, fmt.Errorf("failed to list BackendTLSPolicies in namespace %s", namespace)
	}

	var servicePolicies []*gatev1.BackendTLSPolicy
	for _, policy := range policies {
		for _, ref := range policy.Spec.TargetRefs {
			// The policy does not target the service.
			if (ref.Group != "" && ref.Group != groupCore) || ref.Kind != kindService || string(ref.Name) != serviceName {
				continue
			}

			servicePolicies = append(servicePolicies, policy)
		}
	}

	return servicePolicies, nil
}

// GetClusterTrustBundle returns the named ClusterTrustBundle.
func (c *Client) GetClusterTrustBundle(name string) (*certificatesv1.ClusterTrustBundle, error) {
	return c.factoryNamespace.Certificates().V1().ClusterTrustBundles().Lister().Get(name)
}

// GetService returns the named service from the given namespace.
func (c *Client) GetService(namespace, name string) (*corev1.Service, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get service %s/%s: namespace is not within watched namespaces", namespace, name)
	}
	return c.factoriesKube[c.lookupNamespace(namespace)].Core().V1().Services().Lister().Services(namespace).Get(name)
}

// GetSecret returns the named secret from the given namespace.
func (c *Client) GetSecret(namespace, name string) (*corev1.Secret, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get secret %s/%s: namespace is not within watched namespaces", namespace, name)
	}
	return c.factoriesSecret[c.lookupNamespace(namespace)].Core().V1().Secrets().Lister().Secrets(namespace).Get(name)
}

// GetConfigMap returns the named configMap from the given namespace.
func (c *Client) GetConfigMap(namespace, name string) (*corev1.ConfigMap, error) {
	if !c.isWatchedNamespace(namespace) {
		return nil, fmt.Errorf("failed to get configMap %s/%s: namespace is not within watched namespaces", namespace, name)
	}
	return c.factoriesKube[c.lookupNamespace(namespace)].Core().V1().ConfigMaps().Lister().ConfigMaps(namespace).Get(name)
}

func (c *Client) UpdateGatewayClassStatus(ctx context.Context, name string, status gatev1.GatewayClassStatus) error {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentGatewayClass, err := c.factoryGatewayClass.Gateway().V1().GatewayClasses().Lister().Get(name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		if conditionsEqual(currentGatewayClass.Status.Conditions, status.Conditions) {
			return nil
		}

		currentGatewayClass = currentGatewayClass.DeepCopy()
		currentGatewayClass.Status = status

		if _, err = c.csGateway.GatewayV1().GatewayClasses().UpdateStatus(ctx, currentGatewayClass, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update GatewayClass %s status: %w", name, err)
	}

	return nil
}

func (c *Client) UpdateGatewayStatus(ctx context.Context, gateway ktypes.NamespacedName, status gatev1.GatewayStatus) error {
	if !c.isWatchedNamespace(gateway.Namespace) {
		return fmt.Errorf("cannot update Gateway status %s/%s: namespace is not within watched namespaces", gateway.Namespace, gateway.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentGateway, err := c.factoriesGateway[c.lookupNamespace(gateway.Namespace)].Gateway().V1().Gateways().Lister().Gateways(gateway.Namespace).Get(gateway.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		if gatewayStatusEqual(withoutForeignConditions(currentGateway.Status), status) {
			return nil
		}

		currentGateway = currentGateway.DeepCopy()
		currentGateway.Status = mergeGatewayStatus(currentGateway.Status, status)

		if _, err = c.csGateway.GatewayV1().Gateways(gateway.Namespace).UpdateStatus(ctx, currentGateway, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update Gateway %s/%s status: %w", gateway.Namespace, gateway.Name, err)
	}

	return nil
}

// ClearGatewayStatus removes the fields and conditions Traefik owns from the Gateway status,
// keeping the conditions written by other controllers.
func (c *Client) ClearGatewayStatus(ctx context.Context, gateway ktypes.NamespacedName) error {
	if !c.isWatchedNamespace(gateway.Namespace) {
		return fmt.Errorf("cannot clear Gateway status %s/%s: namespace is not within watched namespaces", gateway.Namespace, gateway.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentGateway, err := c.factoriesGateway[c.lookupNamespace(gateway.Namespace)].Gateway().V1().Gateways().Lister().Gateways(gateway.Namespace).Get(gateway.Name)
		if err != nil {
			if kerror.IsNotFound(err) {
				return nil
			}

			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		cleared := withoutTraefikOwnedStatus(currentGateway.Status)
		if gatewayStatusEqual(currentGateway.Status, cleared) {
			return nil
		}

		currentGateway = currentGateway.DeepCopy()
		currentGateway.Status = cleared

		if _, err = c.csGateway.GatewayV1().Gateways(gateway.Namespace).UpdateStatus(ctx, currentGateway, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to clear Gateway %s/%s status: %w", gateway.Namespace, gateway.Name, err)
	}

	return nil
}

// ClearBackendTLSPolicyAncestors removes the Traefik ancestor status entries referencing the given Gateway.
func (c *Client) ClearBackendTLSPolicyAncestors(ctx context.Context, gateway ktypes.NamespacedName) error {
	for _, namespace := range c.watchedNamespaces {
		policies, err := c.factoriesGateway[c.lookupNamespace(namespace)].Gateway().V1().BackendTLSPolicies().Lister().BackendTLSPolicies(namespace).List(labels.Everything())
		if err != nil {
			return fmt.Errorf("failed to list BackendTLSPolicies in namespace %s: %w", namespace, err)
		}

		for _, policy := range policies {
			if err := c.clearBackendTLSPolicyAncestors(ctx, policy, gateway); err != nil {
				return err
			}
		}
	}

	return nil
}

func ancestorRefMatchesGateway(ref gatev1.ParentReference, policyNamespace string, gateway ktypes.NamespacedName) bool {
	if ptr.Deref(ref.Group, groupGateway) != groupGateway || ptr.Deref(ref.Kind, kindGateway) != kindGateway {
		return false
	}

	return string(ref.Name) == gateway.Name && string(ptr.Deref(ref.Namespace, gatev1.Namespace(policyNamespace))) == gateway.Namespace
}

func (c *Client) UpdateHTTPRouteStatus(ctx context.Context, route ktypes.NamespacedName, gateways []gatewayWithListeners, status gatev1.HTTPRouteStatus) error {
	if !c.isWatchedNamespace(route.Namespace) {
		return fmt.Errorf("updating HTTPRoute status %s/%s: namespace is not within watched namespaces", route.Namespace, route.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentRoute, err := c.factoriesGateway[c.lookupNamespace(route.Namespace)].Gateway().V1().HTTPRoutes().Lister().HTTPRoutes(route.Namespace).Get(route.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		parentStatuses := mergeRouteParentStatuses(route.Namespace, currentRoute.Status.Parents, status.Parents, gateways)

		// do not update status when nothing has changed.
		if routeParentStatusesEqual(currentRoute.Status.Parents, parentStatuses) {
			return nil
		}

		currentRoute = currentRoute.DeepCopy()
		currentRoute.Status = gatev1.HTTPRouteStatus{
			Parents: parentStatuses,
		}

		if _, err = c.csGateway.GatewayV1().HTTPRoutes(route.Namespace).UpdateStatus(ctx, currentRoute, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update HTTPRoute %s/%s status: %w", route.Namespace, route.Name, err)
	}

	return nil
}

func (c *Client) UpdateGRPCRouteStatus(ctx context.Context, route ktypes.NamespacedName, gateways []gatewayWithListeners, status gatev1.GRPCRouteStatus) error {
	if !c.isWatchedNamespace(route.Namespace) {
		return fmt.Errorf("updating GRPCRoute status %s/%s: namespace is not within watched namespaces", route.Namespace, route.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentRoute, err := c.factoriesGateway[c.lookupNamespace(route.Namespace)].Gateway().V1().GRPCRoutes().Lister().GRPCRoutes(route.Namespace).Get(route.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		parentStatuses := mergeRouteParentStatuses(route.Namespace, currentRoute.Status.Parents, status.Parents, gateways)

		// do not update status when nothing has changed.
		if routeParentStatusesEqual(currentRoute.Status.Parents, parentStatuses) {
			return nil
		}

		currentRoute = currentRoute.DeepCopy()
		currentRoute.Status = gatev1.GRPCRouteStatus{
			Parents: parentStatuses,
		}

		if _, err = c.csGateway.GatewayV1().GRPCRoutes(route.Namespace).UpdateStatus(ctx, currentRoute, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update GRPCRoute %q status: %w", route.Name, err)
	}

	return nil
}

func (c *Client) UpdateTCPRouteStatus(ctx context.Context, route ktypes.NamespacedName, gateways []gatewayWithListeners, status gatev1.TCPRouteStatus) error {
	if !c.isWatchedNamespace(route.Namespace) {
		return fmt.Errorf("updating TCPRoute status %s/%s: namespace is not within watched namespaces", route.Namespace, route.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentRoute, err := c.factoriesGateway[c.lookupNamespace(route.Namespace)].Gateway().V1().TCPRoutes().Lister().TCPRoutes(route.Namespace).Get(route.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		parentStatuses := mergeRouteParentStatuses(route.Namespace, currentRoute.Status.Parents, status.Parents, gateways)

		// do not update status when nothing has changed.
		if routeParentStatusesEqual(currentRoute.Status.Parents, parentStatuses) {
			return nil
		}

		currentRoute = currentRoute.DeepCopy()
		currentRoute.Status = gatev1.TCPRouteStatus{
			Parents: parentStatuses,
		}

		if _, err = c.csGateway.GatewayV1().TCPRoutes(route.Namespace).UpdateStatus(ctx, currentRoute, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update TCPRoute %s/%s status: %w", route.Namespace, route.Name, err)
	}

	return nil
}

func (c *Client) UpdateTLSRouteStatus(ctx context.Context, route ktypes.NamespacedName, gateways []gatewayWithListeners, status gatev1.TLSRouteStatus) error {
	if !c.isWatchedNamespace(route.Namespace) {
		return fmt.Errorf("updating TLSRoute status %s/%s: namespace is not within watched namespaces", route.Namespace, route.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentRoute, err := c.factoriesGateway[c.lookupNamespace(route.Namespace)].Gateway().V1().TLSRoutes().Lister().TLSRoutes(route.Namespace).Get(route.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		parentStatuses := mergeRouteParentStatuses(route.Namespace, currentRoute.Status.Parents, status.Parents, gateways)

		// do not update status when nothing has changed.
		if routeParentStatusesEqual(currentRoute.Status.Parents, parentStatuses) {
			return nil
		}

		currentRoute = currentRoute.DeepCopy()
		currentRoute.Status = gatev1.TLSRouteStatus{
			Parents: parentStatuses,
		}

		if _, err = c.csGateway.GatewayV1().TLSRoutes(route.Namespace).UpdateStatus(ctx, currentRoute, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update TLSRoute %s/%s status: %w", route.Namespace, route.Name, err)
	}

	return nil
}

func (c *Client) UpdateBackendTLSPolicyStatus(ctx context.Context, policy ktypes.NamespacedName, status gatev1.PolicyStatus) error {
	if !c.isWatchedNamespace(policy.Namespace) {
		return fmt.Errorf("updating BackendTLSPolicy status %s/%s: namespace is not within watched namespaces", policy.Namespace, policy.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentPolicy, err := c.factoriesGateway[c.lookupNamespace(policy.Namespace)].Gateway().V1().BackendTLSPolicies().Lister().BackendTLSPolicies(policy.Namespace).Get(policy.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		ancestorStatuses := make([]gatev1.PolicyAncestorStatus, len(status.Ancestors))
		copy(ancestorStatuses, status.Ancestors)

		for _, ancestorStatus := range currentPolicy.Status.Ancestors {
			// Keep statuses added by other gateway controllers.
			if ancestorStatus.ControllerName != controllerName {
				ancestorStatuses = append(ancestorStatuses, ancestorStatus)
				continue
			}
		}

		if len(ancestorStatuses) > 16 {
			return fmt.Errorf("failed to update BackendTLSPolicy %s/%s status: PolicyAncestor statuses count exceeds 16", policy.Namespace, policy.Name)
		}

		// Do not update status when nothing has changed.
		if policyAncestorStatusesEqual(currentPolicy.Status.Ancestors, ancestorStatuses) {
			return nil
		}

		currentPolicy = currentPolicy.DeepCopy()
		currentPolicy.Status = gatev1.PolicyStatus{
			Ancestors: ancestorStatuses,
		}

		if _, err = c.csGateway.GatewayV1().BackendTLSPolicies(policy.Namespace).UpdateStatus(ctx, currentPolicy, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update BackendTLSPolicy %s/%s status: %w", policy.Namespace, policy.Name, err)
	}

	return nil
}

func (c *Client) UpdateListenerSetStatus(ctx context.Context, listenerSet ktypes.NamespacedName, status gatev1.ListenerSetStatus) error {
	if !c.isWatchedNamespace(listenerSet.Namespace) {
		return fmt.Errorf("cannot update ListenerSet status %s/%s: namespace is not within watched namespaces", listenerSet.Namespace, listenerSet.Name)
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentListenerSet, err := c.factoriesGateway[c.lookupNamespace(listenerSet.Namespace)].Gateway().V1().ListenerSets().Lister().ListenerSets(listenerSet.Namespace).Get(listenerSet.Name)
		if err != nil {
			// We have to return err itself here (not wrapped inside another error) so that RetryOnConflict can identify it correctly.
			return err
		}

		if listenerSetStatusEqual(currentListenerSet.Status, status) {
			return nil
		}

		currentListenerSet = currentListenerSet.DeepCopy()
		currentListenerSet.Status = status

		if _, err = c.csGateway.GatewayV1().ListenerSets(listenerSet.Namespace).UpdateStatus(ctx, currentListenerSet, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error) so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to update ListenerSet %s/%s status: %w", listenerSet.Namespace, listenerSet.Name, err)
	}

	return nil
}

func (c *Client) clearBackendTLSPolicyAncestors(ctx context.Context, policy *gatev1.BackendTLSPolicy, gateway ktypes.NamespacedName) error {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		currentPolicy, err := c.factoriesGateway[c.lookupNamespace(policy.Namespace)].Gateway().V1().BackendTLSPolicies().Lister().BackendTLSPolicies(policy.Namespace).Get(policy.Name)
		if err != nil {
			if kerror.IsNotFound(err) {
				return nil
			}

			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		ancestors := slices.DeleteFunc(slices.Clone(currentPolicy.Status.Ancestors), func(ancestor gatev1.PolicyAncestorStatus) bool {
			return ancestor.ControllerName == controllerName && ancestorRefMatchesGateway(ancestor.AncestorRef, policy.Namespace, gateway)
		})
		if len(ancestors) == len(currentPolicy.Status.Ancestors) {
			return nil
		}

		currentPolicy = currentPolicy.DeepCopy()
		currentPolicy.Status.Ancestors = ancestors

		if _, err = c.csGateway.GatewayV1().BackendTLSPolicies(currentPolicy.Namespace).UpdateStatus(ctx, currentPolicy, metav1.UpdateOptions{}); err != nil {
			// We have to return err itself here (not wrapped inside another error)
			// so that RetryOnConflict can identify it correctly.
			return err
		}

		return nil
	})
	if err != nil {
		// Do not wrap the error returned by RetryOnConflict, it must stay identifiable.
		return fmt.Errorf("failed to clear BackendTLSPolicy %s/%s status: %w", policy.Namespace, policy.Name, err)
	}

	return nil
}

// lookupNamespace returns the lookup namespace listenerKey for the given namespace.
// When listening on all namespaces, it returns the client-go identifier ("")
// for all-namespaces. Otherwise, it returns the given namespace.
// The distinction is necessary because we index all informers on the special
// identifier iff all-namespaces are requested but receive specific namespace
// identifiers from the Kubernetes API, so we have to bridge this gap.
func (c *Client) lookupNamespace(namespace string) string {
	if c.isNamespaceAll {
		return metav1.NamespaceAll
	}
	return namespace
}

// isWatchedNamespace checks to ensure that the namespace is being watched before we request
// it to ensure we don't panic by requesting an out-of-watch object.
func (c *Client) isWatchedNamespace(namespace string) bool {
	if c.isNamespaceAll {
		return true
	}

	return slices.Contains(c.watchedNamespaces, namespace)
}

// isClusterTrustBundleAPIServed reports whether the cluster serves the ClusterTrustBundle API.
// When the discovery is forbidden, for example on hardened clusters, the API is assumed to be served,
// and the informer logs the error if it is not.
func (c *Client) isClusterTrustBundleAPIServed(ctx context.Context) (bool, error) {
	resourceList, err := c.csKube.Discovery().ServerResourcesForGroupVersion(certificatesv1.SchemeGroupVersion.String())
	if err != nil {
		switch {
		case kerror.IsNotFound(err):
			return false, nil
		case kerror.IsForbidden(err):
			log.Ctx(ctx).Warn().Err(err).Msg("Cannot check ClusterTrustBundle API availability, assuming it is served")
			return true, nil
		}

		return false, fmt.Errorf("discovering %s resources: %w", certificatesv1.SchemeGroupVersion, err)
	}

	return slices.ContainsFunc(resourceList.APIResources, func(r metav1.APIResource) bool { return r.Name == "clustertrustbundles" }), nil
}

// isClusterTrustBundleAllowed reports whether Traefik is allowed to list and watch ClusterTrustBundles.
// When the access review is forbidden, for example on hardened clusters, the access is assumed to be granted,
// and the informer logs the error if it is not.
func (c *Client) isClusterTrustBundleAllowed(ctx context.Context) (bool, error) {
	for _, verb := range []string{"list", "watch"} {
		review := &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authorizationv1.ResourceAttributes{
					Group:    certificatesv1.GroupName,
					Resource: "clustertrustbundles",
					Verb:     verb,
				},
			},
		}

		review, err := c.csKube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
		if kerror.IsForbidden(err) {
			log.Ctx(ctx).Warn().Err(err).Msg("Cannot check ClusterTrustBundle permissions, assuming they are granted")
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("checking %s permission on clustertrustbundles: %w", verb, err)
		}

		if !review.Status.Allowed {
			return false, nil
		}
	}

	return true, nil
}

// addEventHandler adds the event handler to the informer, and logs the errors preventing the informer from listing and watching its resource.
func addEventHandler(logger *zerolog.Logger, informer cache.SharedIndexInformer, eventHandler cache.ResourceEventHandler) error {
	if err := informer.SetWatchErrorHandler(newWatchErrorHandler(logger)); err != nil {
		return fmt.Errorf("setting watch error handler: %w", err)
	}

	if _, err := informer.AddEventHandler(eventHandler); err != nil {
		return fmt.Errorf("adding event handler: %w", err)
	}

	return nil
}

// newWatchErrorHandler returns a handler logging the list and watch errors of an informer with the provider logger.
// It copies the cases of the client-go cache.DefaultWatchErrorHandler, which logs with klog,
// and adds a hint on the fix to the errors keeping an informer from syncing until the CRDs or the RBAC are updated,
// as the provider waits for all the informers to sync before loading any configuration.
func newWatchErrorHandler(logger *zerolog.Logger) cache.WatchErrorHandler {
	return func(r *cache.Reflector, err error) {
		switch {
		case kerror.IsResourceExpired(err) || kerror.IsGone(err):
			// The reflector lists the resources again from the last observed resource version.
			logger.Debug().Err(err).Msgf("Watch of %s expired, listing the resources again", r.TypeDescription())
		case errors.Is(err, io.EOF):
			// The watch closed normally.
		case errors.Is(err, io.ErrUnexpectedEOF):
			logger.Debug().Err(err).Msgf("Watch of %s interrupted, restarting it", r.TypeDescription())
		case kerror.IsNotFound(err):
			logger.Error().Err(err).Msgf("Cannot list or watch %s, the resource is not served: install the Gateway API CRDs %s or later", r.TypeDescription(), minGatewayAPIVersion)
		case kerror.IsForbidden(err):
			logger.Error().Err(err).Msgf("Cannot list or watch %s, the access is forbidden: update the Traefik RBAC for the Kubernetes Gateway API provider", r.TypeDescription())
		default:
			logger.Error().Err(err).Msgf("Cannot list or watch %s", r.TypeDescription())
		}
	}
}

func createClientsetsFromConfig(c *rest.Config, qps, burst int) (kclientset.Interface, gateclientset.Interface, error) {
	c.QPS = float32(qps)
	c.Burst = burst

	csGateway, err := gateclientset.NewForConfig(c)
	if err != nil {
		return nil, nil, err
	}

	csKube, err := kclientset.NewForConfig(c)
	if err != nil {
		return nil, nil, err
	}

	return csKube, csGateway, nil
}

// newInClusterClientsets returns the clientsets of a Provider client that is expected to run
// inside the cluster.
func newInClusterClientsets(endpoint string, qps, burst int) (kclientset.Interface, gateclientset.Interface, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create in-cluster configuration: %w", err)
	}

	if endpoint != "" {
		config.Host = endpoint
	}

	return createClientsetsFromConfig(config, qps, burst)
}

func newExternalClusterClientsetsFromFile(file string, qps, burst int) (kclientset.Interface, gateclientset.Interface, error) {
	configFromFlags, err := clientcmd.BuildConfigFromFlags("", file)
	if err != nil {
		return nil, nil, err
	}
	return createClientsetsFromConfig(configFromFlags, qps, burst)
}

// newExternalClusterClientsets returns the clientsets of a Provider client that may run outside of the cluster.
// The endpoint parameter must not be empty.
func newExternalClusterClientsets(endpoint, caFilePath string, token types.FileOrContent, qps, burst int) (kclientset.Interface, gateclientset.Interface, error) {
	if endpoint == "" {
		return nil, nil, errors.New("endpoint missing for external cluster client")
	}

	tokenData, err := token.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("read token: %w", err)
	}

	config := &rest.Config{
		Host:        endpoint,
		BearerToken: string(tokenData),
	}

	if caFilePath != "" {
		caData, err := os.ReadFile(caFilePath)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read CA file %s: %w", caFilePath, err)
		}

		config.TLSClientConfig = rest.TLSClientConfig{CAData: caData}
	}

	return createClientsetsFromConfig(config, qps, burst)
}

// mergeRouteParentStatuses returns the desired parentStatuses augmented with the current parentStatuses Traefik does not own.
func mergeRouteParentStatuses(routeNamespace string, currentParents, desiredParents []gatev1.RouteParentStatus, gateways []gatewayWithListeners) []gatev1.RouteParentStatus {
	parentStatuses := make([]gatev1.RouteParentStatus, len(desiredParents))
	copy(parentStatuses, desiredParents)

	for _, currentParent := range currentParents {
		// Keep statuses added by other gateway controllers.
		if currentParent.ControllerName != controllerName {
			parentStatuses = append(parentStatuses, currentParent)
			continue
		}

		// TODO: Implement a mechanism to clean up old parentStatus for gateways that no instance manages.
		// Also, keep statuses from gateways managed by other Traefik instances.
		// We consider a status managed by the current instance when the parentRef targets one of the managed gateways.
		// A ListenerSet parentRef is managed when one of the managed gateways loads the listeners of that ListenerSet.
		// SectionName or Port is not used.
		owner := listenerOwner{
			Kind:      string(ptr.Deref(currentParent.ParentRef.Kind, kindGateway)),
			Namespace: string(ptr.Deref(currentParent.ParentRef.Namespace, gatev1.Namespace(routeNamespace))),
			Name:      string(currentParent.ParentRef.Name),
		}
		if gatewayForOwner(gateways, owner) == nil {
			parentStatuses = append(parentStatuses, currentParent)
		}
	}

	return parentStatuses
}

// gatewayConditionTypes and listenerConditionTypes are the condition types Traefik writes,
// conditions of any other type are owned by other controllers and must be preserved.
var (
	gatewayConditionTypes = []string{
		string(gatev1.GatewayConditionAccepted),
		string(gatev1.GatewayConditionProgrammed),
		string(gatev1.GatewayConditionResolvedRefs),
		string(gatev1.GatewayConditionInsecureFrontendValidationMode),
	}
	listenerConditionTypes = []string{
		string(gatev1.ListenerConditionAccepted),
		string(gatev1.ListenerConditionConflicted),
		string(gatev1.ListenerConditionProgrammed),
		string(gatev1.ListenerConditionResolvedRefs),
	}
)

// withoutForeignConditions returns the status without the Gateway and listener conditions not owned by Traefik.
func withoutForeignConditions(status gatev1.GatewayStatus) gatev1.GatewayStatus {
	filtered := status.DeepCopy()
	filtered.Conditions = slices.DeleteFunc(filtered.Conditions, func(condition metav1.Condition) bool {
		return !slices.Contains(gatewayConditionTypes, condition.Type)
	})

	for i := range filtered.Listeners {
		filtered.Listeners[i].Conditions = slices.DeleteFunc(filtered.Listeners[i].Conditions, func(condition metav1.Condition) bool {
			return !slices.Contains(listenerConditionTypes, condition.Type)
		})
	}

	return *filtered
}

// withoutTraefikOwnedStatus returns the status without the fields Traefik owns, keeping
// the Gateway and listener conditions owned by other controllers.
func withoutTraefikOwnedStatus(status gatev1.GatewayStatus) gatev1.GatewayStatus {
	cleared := gatev1.GatewayStatus{}

	for _, condition := range status.Conditions {
		if !slices.Contains(gatewayConditionTypes, condition.Type) {
			cleared.Conditions = append(cleared.Conditions, condition)
		}
	}

	for _, listener := range status.Listeners {
		kept := *listener.DeepCopy()
		kept.Conditions = slices.DeleteFunc(kept.Conditions, func(condition metav1.Condition) bool {
			return slices.Contains(listenerConditionTypes, condition.Type)
		})
		if len(kept.Conditions) == 0 {
			continue
		}

		// AttachedRoutes is maintained by Traefik, only the foreign listener conditions are kept.
		kept.AttachedRoutes = 0
		cleared.Listeners = append(cleared.Listeners, kept)
	}

	return cleared
}

// mergeGatewayStatus returns the desired status, with the Gateway and listener conditions
// of the current status that are not owned by Traefik.
func mergeGatewayStatus(current, desired gatev1.GatewayStatus) gatev1.GatewayStatus {
	status := desired.DeepCopy()
	for _, condition := range current.Conditions {
		if !slices.Contains(gatewayConditionTypes, condition.Type) {
			status.Conditions = append(status.Conditions, condition)
		}
	}

	for i, listener := range status.Listeners {
		idx := slices.IndexFunc(current.Listeners, func(l gatev1.ListenerStatus) bool {
			return l.Name == listener.Name
		})
		if idx < 0 {
			continue
		}

		for _, condition := range current.Listeners[idx].Conditions {
			if !slices.Contains(listenerConditionTypes, condition.Type) {
				status.Listeners[i].Conditions = append(status.Listeners[i].Conditions, condition)
			}
		}
	}

	return *status
}

func gatewayStatusEqual(statusA, statusB gatev1.GatewayStatus) bool {
	return reflect.DeepEqual(statusA.Addresses, statusB.Addresses) &&
		reflect.DeepEqual(statusA.AttachedListenerSets, statusB.AttachedListenerSets) &&
		listenersStatusEqual(statusA.Listeners, statusB.Listeners) &&
		conditionsEqual(statusA.Conditions, statusB.Conditions)
}

func policyAncestorStatusesEqual(policyAncestorStatusesA, policyAncestorStatusesB []gatev1.PolicyAncestorStatus) bool {
	if len(policyAncestorStatusesA) != len(policyAncestorStatusesB) {
		return false
	}

	for _, sA := range policyAncestorStatusesA {
		if !slices.ContainsFunc(policyAncestorStatusesB, func(sB gatev1.PolicyAncestorStatus) bool {
			return policyAncestorStatusEqual(sB, sA)
		}) {
			return false
		}
	}

	for _, sB := range policyAncestorStatusesB {
		if !slices.ContainsFunc(policyAncestorStatusesA, func(sA gatev1.PolicyAncestorStatus) bool {
			return policyAncestorStatusEqual(sA, sB)
		}) {
			return false
		}
	}

	return true
}

func policyAncestorStatusEqual(sA, sB gatev1.PolicyAncestorStatus) bool {
	return sA.ControllerName == sB.ControllerName &&
		reflect.DeepEqual(sA.AncestorRef, sB.AncestorRef) &&
		conditionsEqual(sA.Conditions, sB.Conditions)
}

func routeParentStatusesEqual(routeParentStatusesA, routeParentStatusesB []gatev1.RouteParentStatus) bool {
	if len(routeParentStatusesA) != len(routeParentStatusesB) {
		return false
	}

	for _, sA := range routeParentStatusesA {
		if !slices.ContainsFunc(routeParentStatusesB, func(sB gatev1.RouteParentStatus) bool {
			return routeParentStatusEqual(sB, sA)
		}) {
			return false
		}
	}

	for _, sB := range routeParentStatusesB {
		if !slices.ContainsFunc(routeParentStatusesA, func(sA gatev1.RouteParentStatus) bool {
			return routeParentStatusEqual(sA, sB)
		}) {
			return false
		}
	}

	return true
}

func routeParentStatusEqual(sA, sB gatev1.RouteParentStatus) bool {
	return sA.ControllerName == sB.ControllerName &&
		reflect.DeepEqual(sA.ParentRef, sB.ParentRef) &&
		conditionsEqual(sA.Conditions, sB.Conditions)
}

func listenersStatusEqual(listenerA, listenerB []gatev1.ListenerStatus) bool {
	return slices.EqualFunc(listenerA, listenerB, func(lA gatev1.ListenerStatus, lB gatev1.ListenerStatus) bool {
		return lA.Name == lB.Name &&
			lA.AttachedRoutes == lB.AttachedRoutes &&
			conditionsEqual(lA.Conditions, lB.Conditions)
	})
}

func conditionsEqual(conditionsA, conditionsB []metav1.Condition) bool {
	return slices.EqualFunc(conditionsA, conditionsB, func(cA metav1.Condition, cB metav1.Condition) bool {
		return cA.Type == cB.Type &&
			cA.Reason == cB.Reason &&
			cA.Status == cB.Status &&
			cA.Message == cB.Message &&
			cA.ObservedGeneration == cB.ObservedGeneration
	})
}

func listenerSetStatusEqual(statusA, statusB gatev1.ListenerSetStatus) bool {
	return listenerEntryStatusesEqual(statusA.Listeners, statusB.Listeners) &&
		conditionsEqual(statusA.Conditions, statusB.Conditions)
}

func listenerEntryStatusesEqual(listenersA, listenersB []gatev1.ListenerEntryStatus) bool {
	return slices.EqualFunc(listenersA, listenersB, func(lA gatev1.ListenerEntryStatus, lB gatev1.ListenerEntryStatus) bool {
		return lA.Name == lB.Name &&
			lA.AttachedRoutes == lB.AttachedRoutes &&
			conditionsEqual(lA.Conditions, lB.Conditions)
	})
}
