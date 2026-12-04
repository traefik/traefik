package crd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/ip"
	"github.com/traefik/traefik/v3/pkg/job"
	"github.com/traefik/traefik/v3/pkg/observability/logs"
	traefikclientset "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/generated/clientset/versioned"
	traefikv1alpha1 "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/traefikio/v1alpha1"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/gateway"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"github.com/traefik/traefik/v3/pkg/safe"
	"github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
	corev1 "k8s.io/api/core/v1"
	apiextensionv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	kclientset "k8s.io/client-go/kubernetes"
)

const (
	annotationKubernetesIngressClass = "kubernetes.io/ingress.class"
	traefikDefaultIngressClass       = "traefik"
)

const (
	// ProviderName is the Kubernetes CRD provider name.
	ProviderName               = "kubernetescrd"
	providerNamespaceSeparator = "@"
)

// Roles of the services generated for a route.
const (
	roleWRR       = "wrr"
	roleLB        = "lb"
	roleMirroring = "mirroring"
	roleMirror    = "mirror"
	roleHRW       = "hrw"
	roleFailover  = "failover"
	roleFallback  = "fallback"
)

// Provider holds configurations of the provider.
type Provider struct {
	Endpoint                     string              `description:"Kubernetes server endpoint (required for external cluster client)." json:"endpoint,omitempty" toml:"endpoint,omitempty" yaml:"endpoint,omitempty"`
	Token                        types.FileOrContent `description:"Kubernetes bearer token (not needed for in-cluster client). It accepts either a token value or a file path to the token." json:"token,omitempty" toml:"token,omitempty" yaml:"token,omitempty" loggable:"false"`
	CertAuthFilePath             string              `description:"Kubernetes certificate authority file path (not needed for in-cluster client)." json:"certAuthFilePath,omitempty" toml:"certAuthFilePath,omitempty" yaml:"certAuthFilePath,omitempty"`
	Namespaces                   []string            `description:"Kubernetes namespaces." json:"namespaces,omitempty" toml:"namespaces,omitempty" yaml:"namespaces,omitempty" export:"true"`
	AllowCrossNamespace          bool                `description:"Allow cross namespace resource reference." json:"allowCrossNamespace,omitempty" toml:"allowCrossNamespace,omitempty" yaml:"allowCrossNamespace,omitempty" export:"true"`
	AllowExternalNameServices    bool                `description:"Allow ExternalName services." json:"allowExternalNameServices,omitempty" toml:"allowExternalNameServices,omitempty" yaml:"allowExternalNameServices,omitempty" export:"true"`
	CrossProviderNamespaces      *[]string           `description:"List of namespaces from which IngressRoute, IngressRouteTCP, IngressRouteUDP, and TraefikService are allowed to declare cross-provider references." json:"crossProviderNamespaces,omitempty" toml:"crossProviderNamespaces,omitempty" yaml:"crossProviderNamespaces,omitempty" export:"true"`
	LabelSelector                string              `description:"Kubernetes label selector to use." json:"labelSelector,omitempty" toml:"labelSelector,omitempty" yaml:"labelSelector,omitempty" export:"true"`
	IngressClass                 string              `description:"Value of ingressClassName field or kubernetes.io/ingress.class annotation to watch for." json:"ingressClass,omitempty" toml:"ingressClass,omitempty" yaml:"ingressClass,omitempty" export:"true"`
	ThrottleDuration             ptypes.Duration     `description:"Ingress refresh throttle duration" json:"throttleDuration,omitempty" toml:"throttleDuration,omitempty" yaml:"throttleDuration,omitempty" export:"true"`
	AllowEmptyServices           bool                `description:"Allow the creation of services without endpoints." json:"allowEmptyServices,omitempty" toml:"allowEmptyServices,omitempty" yaml:"allowEmptyServices,omitempty" export:"true"`
	DefaultTLSResourcesNamespace string              `description:"Namespace allowed to define the default TLSOption and TLSStore resources. When empty, they can be defined in any namespace." json:"defaultTLSResourcesNamespace,omitempty" toml:"defaultTLSResourcesNamespace,omitempty" yaml:"defaultTLSResourcesNamespace,omitempty" export:"true"`
	NativeLBByDefault            bool                `description:"Defines whether to use Native Kubernetes load-balancing mode by default." json:"nativeLBByDefault,omitempty" toml:"nativeLBByDefault,omitempty" yaml:"nativeLBByDefault,omitempty" export:"true"`
	DisableClusterScopeResources bool                `description:"Disables the lookup of cluster scope resources (incompatible with IngressClasses and NodePortLB enabled services)." json:"disableClusterScopeResources,omitempty" toml:"disableClusterScopeResources,omitempty" yaml:"disableClusterScopeResources,omitempty" export:"true"`
	// SafeNaming enables collision-safe naming for generated routers, middlewares and services.
	SafeNaming *bool `description:"Enable collision-safe naming for the Kubernetes CRD provider." json:"safeNaming,omitempty" toml:"safeNaming,omitempty" yaml:"safeNaming,omitempty" export:"true"`

	routerTransform k8s.RouterTransform

	// nameBuilder builds the names of the routers, services, middlewares, and other objects generated
	// by this Provider. It is initialized once according to whether SafeNaming is enabled.
	nameBuilder nameBuilder
}

// Init the provider.
func (p *Provider) Init() error {
	// SafeNaming defaults to false (legacy naming) when left unset.
	p.nameBuilder = nameBuilder{safe: p.SafeNaming != nil && *p.SafeNaming}

	return nil
}

// Provide allows the k8s provider to provide configurations to traefik
// using the given configuration channel.
func (p *Provider) Provide(configurationChan chan<- dynamic.Message, pool *safe.Pool) error {
	logger := log.With().Str(logs.ProviderName, ProviderName).Logger()
	ctxLog := logger.WithContext(context.Background())

	k8sClient, err := p.newK8sClient(ctxLog)
	if err != nil {
		return err
	}

	if p.AllowCrossNamespace {
		logger.Warn().Msg("Cross-namespace reference between IngressRoutes and resources is enabled, please ensure that this is expected (see AllowCrossNamespace option)")
	}

	if p.AllowExternalNameServices {
		logger.Info().Msg("ExternalName service loading is enabled, please ensure that this is expected (see AllowExternalNameServices option)")
	}

	if p.CrossProviderNamespaces != nil {
		logger.Warn().Msgf("Cross-provider references are restricted to namespaces %v (see CrossProviderNamespaces option)", *p.CrossProviderNamespaces)
	}

	if p.SafeNaming == nil {
		logger.Warn().Msg("SafeNaming is not explicitly set: generated routers, middlewares and services will use the legacy naming scheme, " +
			"under which names can collide across namespaces or resources. " +
			"It is recommended to explicitly set the SafeNaming option, to `true` on new setups, or to `false` to keep the legacy behavior and silence this warning. " +
			"Refer to the documentation for more details: https://doc.traefik.io/traefik/v3.8/migrate/v3/#safe-naming-configuration-option")
	}

	pool.GoCtx(func(ctxPool context.Context) {
		operation := func() error {
			eventsChan, err := k8sClient.WatchAll(p.Namespaces, ctxPool.Done())
			if err != nil {
				logger.Error().Err(err).Msg("Error watching kubernetes events")
				timer := time.NewTimer(1 * time.Second)
				select {
				case <-timer.C:
					return err
				case <-ctxPool.Done():
					return nil
				}
			}

			throttleDuration := time.Duration(p.ThrottleDuration)
			throttledChan := throttleEvents(ctxLog, throttleDuration, pool, eventsChan)
			if throttledChan != nil {
				eventsChan = throttledChan
			}

			for {
				select {
				case <-ctxPool.Done():
					return nil
				case <-eventsChan:
					// Note that event is the *first* event that came in during this throttling interval -- if we're hitting our throttle, we may have dropped events.
					// This is fine, because we don't treat different event types differently.
					// But if we do in the future, we'll need to track more information about the dropped events.
					conf := p.BuildConfiguration(ctxLog, k8sClient)

					configurationChan <- dynamic.Message{
						ProviderName:  ProviderName,
						Configuration: conf,
					}

					// If we're throttling,
					// we sleep here for the throttle duration to enforce that we don't refresh faster than our throttle.
					// time.Sleep returns immediately if p.ThrottleDuration is 0 (no throttle).
					time.Sleep(throttleDuration)
				}
			}
		}

		notify := func(err error, time time.Duration) {
			logger.Error().Err(err).Msgf("Provider error, retrying in %s", time)
		}
		err := backoff.RetryNotify(safe.OperationWithRecover(operation), backoff.WithContext(job.NewBackOff(backoff.NewExponentialBackOff()), ctxPool), notify)
		if err != nil {
			logger.Error().Err(err).Msg("Cannot retrieve data")
		}
	})

	return nil
}

func (p *Provider) SetRouterTransform(routerTransform k8s.RouterTransform) {
	p.routerTransform = routerTransform
}

func (p *Provider) FillExtensionBuilderRegistry(registry gateway.ExtensionBuilderRegistry) {
	registry.RegisterFilterFuncs(traefikv1alpha1.GroupName, "Middleware", func(name, namespace string) (string, *dynamic.Middleware, error) {
		if len(p.Namespaces) > 0 && !slices.Contains(p.Namespaces, namespace) {
			return "", nil, fmt.Errorf("namespace %q is not allowed", namespace)
		}

		return p.nameBuilder.makeID(namespace, name) + providerNamespaceSeparator + ProviderName, nil, nil
	})

	registry.RegisterBackendFuncs(traefikv1alpha1.GroupName, "TraefikService", func(name, namespace string) (string, *dynamic.Service, error) {
		if len(p.Namespaces) > 0 && !slices.Contains(p.Namespaces, namespace) {
			return "", nil, fmt.Errorf("namespace %q is not allowed", namespace)
		}

		return p.nameBuilder.makeID(namespace, name) + providerNamespaceSeparator + ProviderName, nil, nil
	})
}

// BuildConfiguration builds the dynamic configuration from the resources that the client gives.
func (p *Provider) BuildConfiguration(ctx context.Context, client *Client) *dynamic.Configuration {
	stores, tlsConfigs := p.buildTLSStores(ctx, client)
	if tlsConfigs == nil {
		tlsConfigs = make(map[string]*tls.CertAndStores)
	}

	conf := &dynamic.Configuration{
		// TODO: choose between mutating and returning tlsConfigs
		HTTP: p.loadIngressRouteConfiguration(ctx, client, tlsConfigs),
		TCP:  p.loadIngressRouteTCPConfiguration(ctx, client, tlsConfigs),
		UDP:  p.loadIngressRouteUDPConfiguration(ctx, client),
		TLS: &dynamic.TLSConfiguration{
			Options: p.buildTLSOptions(ctx, client),
			Stores:  stores,
		},
	}

	// Done after because tlsConfigs is mutated by the others above.
	conf.TLS.Certificates = getTLSConfig(tlsConfigs)

	for _, middleware := range client.GetMiddlewares() {
		id := p.nameBuilder.makeID(middleware.Namespace, middleware.Name)
		logger := log.Ctx(ctx).With().Str(logs.MiddlewareName, id).Logger()
		ctxMid := logger.WithContext(ctx)

		refs := k8s.URNRefs{}

		basicAuth, err := createBasicAuthMiddleware(client, middleware.Namespace, middleware.Spec.BasicAuth, refs)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading basic auth middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		digestAuth, err := createDigestAuthMiddleware(client, middleware.Namespace, middleware.Spec.DigestAuth, refs)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading digest auth middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		forwardAuth, err := createForwardAuthMiddleware(client, middleware.Namespace, middleware.Spec.ForwardAuth, refs)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading forward auth middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		errorPage, errorPageService, err := p.createErrorPageMiddleware(ctxMid, client, middleware.Namespace, id+"-errorpage-service", middleware.Spec.Errors)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading error page middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}
		if errorPageService != nil {
			errorPageService.Metadata.Kubernetes.Sources.Add(dynamic.MakeKubernetesRef(middleware, "/spec/errors/service"))
			addToConfig(log.Ctx(ctxMid), "service", errorPage.Service, conf.HTTP.Services, errorPageService)
		}

		plugin, err := createPluginMiddleware(client, middleware.Namespace, middleware.Spec.Plugin, refs)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading plugins middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		rateLimit, err := createRateLimitMiddleware(client, middleware.Namespace, middleware.Spec.RateLimit, refs)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading rateLimit middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		retry, err := createRetryMiddleware(middleware.Spec.Retry)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading retry middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		circuitBreaker, err := createCircuitBreakerMiddleware(middleware.Spec.CircuitBreaker)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading circuit breaker middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		if err := validateIPAllowList(middleware.Spec); err != nil {
			logger.Error().Err(err).Msg("Error validating ipAllowList middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		chain, err := p.createChainMiddleware(ctxMid, middleware.Namespace, middleware.Spec.Chain)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading chain middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}

		tap, tapServices, err := p.createTapMiddleware(ctxMid, client, middleware, id)
		if err != nil {
			logger.Error().Err(err).Msg("Error while reading tap middleware")
			writeMiddlewareStatus(ctx, client, middleware, err)
			continue
		}
		for serviceName, service := range tapServices {
			addToConfig(log.Ctx(ctxMid), "service", serviceName, conf.HTTP.Services, service)
		}

		addToConfig(log.Ctx(ctxMid), "middleware", id, conf.HTTP.Middlewares, &dynamic.Middleware{
			AddPrefix:         middleware.Spec.AddPrefix,
			StripPrefix:       middleware.Spec.StripPrefix,
			StripPrefixRegex:  middleware.Spec.StripPrefixRegex,
			ReplacePath:       middleware.Spec.ReplacePath,
			ReplacePathRegex:  middleware.Spec.ReplacePathRegex,
			Chain:             chain,
			IPWhiteList:       middleware.Spec.IPWhiteList,
			IPAllowList:       middleware.Spec.IPAllowList,
			Headers:           middleware.Spec.Headers,
			EncodedCharacters: middleware.Spec.EncodedCharacters,
			Errors:            errorPage,
			RateLimit:         rateLimit,
			RedirectRegex:     middleware.Spec.RedirectRegex,
			RedirectScheme:    middleware.Spec.RedirectScheme,
			BasicAuth:         basicAuth,
			DigestAuth:        digestAuth,
			ForwardAuth:       forwardAuth,
			InFlightReq:       middleware.Spec.InFlightReq,
			Buffering:         createBufferingMiddleware(middleware.Spec.Buffering),
			CircuitBreaker:    circuitBreaker,
			Compress:          createCompressMiddleware(middleware.Spec.Compress),
			PassTLSClientCert: middleware.Spec.PassTLSClientCert,
			Retry:             retry,
			ContentType:       middleware.Spec.ContentType,
			GrpcWeb:           middleware.Spec.GrpcWeb,
			Tap:               tap,
			Plugin:            plugin,
			URNRefs:           refs.OrNil(),
			Metadata:          k8s.NewMetadata(dynamic.MakeKubernetesRef(middleware, "/spec")),
		})

		writeMiddlewareStatus(ctx, client, middleware, nil)
	}

	for _, middlewareTCP := range client.GetMiddlewareTCPs() {
		id := p.nameBuilder.makeID(middlewareTCP.Namespace, middlewareTCP.Name)

		addToConfig(log.Ctx(ctx), "TCP middleware", id, conf.TCP.Middlewares, &dynamic.TCPMiddleware{
			InFlightConn: middlewareTCP.Spec.InFlightConn,
			IPWhiteList:  middlewareTCP.Spec.IPWhiteList,
			IPAllowList:  middlewareTCP.Spec.IPAllowList,
			Metadata:     k8s.NewMetadata(dynamic.MakeKubernetesRef(middlewareTCP, "/spec")),
		})
	}

	cb := configBuilder{
		client:                    client,
		allowCrossNamespace:       p.AllowCrossNamespace,
		allowExternalNameServices: p.AllowExternalNameServices,
		allowEmptyServices:        p.AllowEmptyServices,
		crossProviderNamespaces:   p.CrossProviderNamespaces,
		nameBuilder:               p.nameBuilder,
	}

	for _, service := range client.GetTraefikServices() {
		err := cb.buildTraefikService(ctx, service, conf.HTTP.Services)
		if err != nil {
			log.Ctx(ctx).Error().Str(logs.ServiceName, service.Name).Err(err).
				Msg("Error while building TraefikService")
			continue
		}
	}

	for _, serversTransport := range client.GetServersTransports() {
		logger := log.Ctx(ctx).With().
			Str(logs.ServersTransportName, serversTransport.Name).
			Str("namespace", serversTransport.Namespace).
			Logger()

		if len(serversTransport.Spec.RootCAsSecrets) > 0 {
			logger.Warn().Msg("RootCAsSecrets option is deprecated, please use the RootCA option instead.")
		}

		var rootCAs []types.FileOrContent
		for _, secret := range serversTransport.Spec.RootCAsSecrets {
			caSecret, err := loadCASecret(serversTransport.Namespace, secret, client)
			if err != nil {
				logger.Error().
					Err(err).
					Str("secret", secret).
					Msg("Error while loading CA Secret")
				continue
			}

			rootCAs = append(rootCAs, types.FileOrContent(caSecret))
		}

		for _, rootCA := range serversTransport.Spec.RootCAs {
			if rootCA.Secret != nil && rootCA.ConfigMap != nil {
				logger.Error().Msg("Error while loading CA: both Secret and ConfigMap are defined")
				continue
			}

			if rootCA.Secret != nil {
				ca, err := loadCASecret(serversTransport.Namespace, *rootCA.Secret, client)
				if err != nil {
					logger.Error().
						Err(err).
						Str("secret", *rootCA.Secret).
						Msg("Error while loading CA Secret")
					continue
				}

				rootCAs = append(rootCAs, types.FileOrContent(ca))
				continue
			}

			ca, err := loadCAConfigMap(serversTransport.Namespace, *rootCA.ConfigMap, client)
			if err != nil {
				logger.Error().
					Err(err).
					Str("configMap", *rootCA.ConfigMap).
					Msg("Error while loading CA ConfigMap")
				continue
			}

			rootCAs = append(rootCAs, types.FileOrContent(ca))
		}

		var certs tls.Certificates
		for _, secret := range serversTransport.Spec.CertificatesSecrets {
			tlsSecret, tlsKey, err := loadAuthTLSSecret(serversTransport.Namespace, secret, client)
			if err != nil {
				logger.Error().Err(err).Msgf("Error while loading certificates %s", secret)
				continue
			}

			certs = append(certs, tls.Certificate{
				CertFile: types.FileOrContent(tlsSecret),
				KeyFile:  types.FileOrContent(tlsKey),
			})
		}

		var cipherSuites []string
		if serversTransport.Spec.CipherSuites != nil {
			for _, cipher := range serversTransport.Spec.CipherSuites {
				if _, exists := tls.CipherSuites[cipher]; exists {
					cipherSuites = append(cipherSuites, cipher)
				} else {
					logger.Error().Msgf("cipher suite not supported: %s, falling back to default CipherSuite.", cipher)
					cipherSuites = nil
					break
				}
			}
		}

		var minVersion string
		var minVersionID uint16
		if serversTransport.Spec.MinVersion != "" {
			if id, exists := tls.MinVersion[serversTransport.Spec.MinVersion]; exists {
				minVersion = serversTransport.Spec.MinVersion
				minVersionID = id
			} else {
				logger.Error().Msgf("invalid TLS minimum version: %s", serversTransport.Spec.MinVersion)
			}
		}

		var maxVersion string
		var maxVersionID uint16
		if serversTransport.Spec.MaxVersion != "" {
			if id, exists := tls.MaxVersion[serversTransport.Spec.MaxVersion]; exists {
				maxVersion = serversTransport.Spec.MaxVersion
				maxVersionID = id
			} else {
				logger.Error().Msgf("invalid TLS maximum version: %s", serversTransport.Spec.MaxVersion)
			}
		}

		if serversTransport.Spec.MinVersion != "" && serversTransport.Spec.MaxVersion != "" {
			if minVersionID >= maxVersionID {
				log.Error().Msgf("CipherSuite MinVersion, %s, above or equal to the MaxVersion, %s. Falling back to default MaxVersion and MinVersion", serversTransport.Spec.MinVersion, serversTransport.Spec.MaxVersion)
				minVersion = "VersionTLS12"
				maxVersion = ""
			}
		}

		forwardingTimeout := &dynamic.ForwardingTimeouts{}
		forwardingTimeout.SetDefaults()

		if serversTransport.Spec.ForwardingTimeouts != nil {
			if serversTransport.Spec.ForwardingTimeouts.DialTimeout != nil {
				err := forwardingTimeout.DialTimeout.Set(serversTransport.Spec.ForwardingTimeouts.DialTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading DialTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.ResponseHeaderTimeout != nil {
				err := forwardingTimeout.ResponseHeaderTimeout.Set(serversTransport.Spec.ForwardingTimeouts.ResponseHeaderTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading ResponseHeaderTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.IdleConnTimeout != nil {
				err := forwardingTimeout.IdleConnTimeout.Set(serversTransport.Spec.ForwardingTimeouts.IdleConnTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading IdleConnTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.ReadIdleTimeout != nil {
				err := forwardingTimeout.ReadIdleTimeout.Set(serversTransport.Spec.ForwardingTimeouts.ReadIdleTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading ReadIdleTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.PingTimeout != nil {
				err := forwardingTimeout.PingTimeout.Set(serversTransport.Spec.ForwardingTimeouts.PingTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading PingTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.ReadTimeout != nil {
				err := forwardingTimeout.ReadTimeout.Set(serversTransport.Spec.ForwardingTimeouts.ReadTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading ReadTimeout")
				}
			}

			if serversTransport.Spec.ForwardingTimeouts.WriteTimeout != nil {
				err := forwardingTimeout.WriteTimeout.Set(serversTransport.Spec.ForwardingTimeouts.WriteTimeout.String())
				if err != nil {
					logger.Error().Err(err).Msg("Error while reading WriteTimeout")
				}
			}
		}

		id := p.nameBuilder.makeID(serversTransport.Namespace, serversTransport.Name)
		addToConfig(&logger, "servers transport", id, conf.HTTP.ServersTransports, &dynamic.ServersTransport{
			ServerName:          serversTransport.Spec.ServerName,
			InsecureSkipVerify:  serversTransport.Spec.InsecureSkipVerify,
			RootCAs:             rootCAs,
			Certificates:        certs,
			CipherSuites:        cipherSuites,
			MinVersion:          minVersion,
			MaxVersion:          maxVersion,
			DisableHTTP2:        serversTransport.Spec.DisableHTTP2,
			MaxIdleConnsPerHost: serversTransport.Spec.MaxIdleConnsPerHost,
			ForwardingTimeouts:  forwardingTimeout,
			PeerCertURI:         serversTransport.Spec.PeerCertURI,
			PeerCertSANs:        serversTransport.Spec.PeerCertSANs,
			Spiffe:              serversTransport.Spec.Spiffe,
			Metadata:            k8s.NewMetadata(dynamic.MakeKubernetesRef(serversTransport, "/spec")),
		})
	}

	for _, serversTransportTCP := range client.GetServersTransportTCPs() {
		logger := log.Ctx(ctx).With().Str(logs.ServersTransportName, serversTransportTCP.Name).Logger()

		var tcpServerTransport dynamic.TCPServersTransport
		tcpServerTransport.SetDefaults()
		tcpServerTransport.Metadata = k8s.NewMetadata(dynamic.MakeKubernetesRef(serversTransportTCP, "/spec"))

		if serversTransportTCP.Spec.DialTimeout != nil {
			err := tcpServerTransport.DialTimeout.Set(serversTransportTCP.Spec.DialTimeout.String())
			if err != nil {
				logger.Error().Err(err).Msg("Error while reading DialTimeout")
			}
		}

		if serversTransportTCP.Spec.DialKeepAlive != nil {
			err := tcpServerTransport.DialKeepAlive.Set(serversTransportTCP.Spec.DialKeepAlive.String())
			if err != nil {
				logger.Error().Err(err).Msg("Error while reading DialKeepAlive")
			}
		}

		if serversTransportTCP.Spec.TerminationDelay != nil {
			err := tcpServerTransport.TerminationDelay.Set(serversTransportTCP.Spec.TerminationDelay.String())
			if err != nil {
				logger.Error().Err(err).Msg("Error while reading TerminationDelay")
			}
		}

		if serversTransportTCP.Spec.ProxyProtocol != nil {
			tcpServerTransport.ProxyProtocol = serversTransportTCP.Spec.ProxyProtocol
		}

		if serversTransportTCP.Spec.TLS != nil {
			if len(serversTransportTCP.Spec.TLS.RootCAsSecrets) > 0 {
				logger.Warn().Msg("RootCAsSecrets option is deprecated, please use the RootCA option instead.")
			}

			var rootCAs []types.FileOrContent
			for _, secret := range serversTransportTCP.Spec.TLS.RootCAsSecrets {
				caSecret, err := loadCASecret(serversTransportTCP.Namespace, secret, client)
				if err != nil {
					logger.Error().
						Err(err).
						Str("secret", secret).
						Msg("Error while loading CA Secret")
					continue
				}

				rootCAs = append(rootCAs, types.FileOrContent(caSecret))
			}

			for _, rootCA := range serversTransportTCP.Spec.TLS.RootCAs {
				if rootCA.Secret != nil && rootCA.ConfigMap != nil {
					logger.Error().Msg("Error while loading CA: both Secret and ConfigMap are defined")
					continue
				}

				if rootCA.Secret != nil {
					ca, err := loadCASecret(serversTransportTCP.Namespace, *rootCA.Secret, client)
					if err != nil {
						logger.Error().
							Err(err).
							Str("secret", *rootCA.Secret).
							Msg("Error while loading CA Secret")
						continue
					}

					rootCAs = append(rootCAs, types.FileOrContent(ca))
					continue
				}

				ca, err := loadCAConfigMap(serversTransportTCP.Namespace, *rootCA.ConfigMap, client)
				if err != nil {
					logger.Error().
						Err(err).
						Str("configMap", *rootCA.ConfigMap).
						Msg("Error while loading CA ConfigMap")
					continue
				}

				rootCAs = append(rootCAs, types.FileOrContent(ca))
			}

			var certs tls.Certificates
			for _, secret := range serversTransportTCP.Spec.TLS.CertificatesSecrets {
				tlsCert, tlsKey, err := loadAuthTLSSecret(serversTransportTCP.Namespace, secret, client)
				if err != nil {
					logger.Error().
						Err(err).
						Str("certificates", secret).
						Msg("Error while loading certificates")
					continue
				}

				certs = append(certs, tls.Certificate{
					CertFile: types.FileOrContent(tlsCert),
					KeyFile:  types.FileOrContent(tlsKey),
				})
			}

			tcpServerTransport.TLS = &dynamic.TLSClientConfig{
				ServerName:         serversTransportTCP.Spec.TLS.ServerName,
				InsecureSkipVerify: serversTransportTCP.Spec.TLS.InsecureSkipVerify,
				RootCAs:            rootCAs,
				Certificates:       certs,
				PeerCertURI:        serversTransportTCP.Spec.TLS.PeerCertURI,
			}

			tcpServerTransport.TLS.Spiffe = serversTransportTCP.Spec.TLS.Spiffe
		}

		id := p.nameBuilder.makeID(serversTransportTCP.Namespace, serversTransportTCP.Name)
		addToConfig(&logger, "TCP servers transport", id, conf.TCP.ServersTransports, &tcpServerTransport)
	}

	return conf
}

func (p *Provider) applyRouterTransform(ctx context.Context, rt *dynamic.Router, ingress *traefikv1alpha1.IngressRoute) {
	if p.routerTransform == nil {
		return
	}

	err := p.routerTransform.Apply(ctx, rt, ingress)
	if err != nil {
		log.Ctx(ctx).Error().Err(err).Msg("Apply router transform")
	}
}

func (p *Provider) newK8sClient(ctx context.Context) (*Client, error) {
	_, err := labels.Parse(p.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid label selector: %q", p.LabelSelector)
	}
	log.Ctx(ctx).Info().Msgf("label selector is: %q", p.LabelSelector)

	withEndpoint := ""
	if p.Endpoint != "" {
		withEndpoint = fmt.Sprintf(" with endpoint %s", p.Endpoint)
	}

	var (
		csKube kclientset.Interface
		csCrd  traefikclientset.Interface
	)
	switch {
	case os.Getenv("KUBERNETES_SERVICE_HOST") != "" && os.Getenv("KUBERNETES_SERVICE_PORT") != "":
		log.Ctx(ctx).Info().Msgf("Creating in-cluster Provider client%s", withEndpoint)
		csKube, csCrd, err = newInClusterClientsets(p.Endpoint)
	case os.Getenv("KUBECONFIG") != "":
		log.Ctx(ctx).Info().Msgf("Creating cluster-external Provider client from KUBECONFIG %s", os.Getenv("KUBECONFIG"))
		csKube, csCrd, err = newExternalClusterClientsetsFromFile(os.Getenv("KUBECONFIG"))
	default:
		log.Ctx(ctx).Info().Msgf("Creating cluster-external Provider client%s", withEndpoint)
		csKube, csCrd, err = newExternalClusterClientsets(p.Endpoint, p.CertAuthFilePath, p.Token)
	}

	if err != nil {
		return nil, err
	}

	return NewClient(p, csKube, csCrd), nil
}

func (p *Provider) createErrorPageMiddleware(ctx context.Context, client *Client, namespace, serviceKey string, errorPage *traefikv1alpha1.ErrorPage) (*dynamic.ErrorPage, *dynamic.Service, error) {
	if errorPage == nil {
		return nil, nil, nil
	}

	cb := configBuilder{
		client:                    client,
		allowCrossNamespace:       p.AllowCrossNamespace,
		allowExternalNameServices: p.AllowExternalNameServices,
		allowEmptyServices:        p.AllowEmptyServices,
		crossProviderNamespaces:   p.CrossProviderNamespaces,
		nameBuilder:               p.nameBuilder,
	}

	serviceName, service, err := cb.nameAndService(ctx, namespace, errorPage.Service.LoadBalancerSpec, serviceKey)
	if err != nil {
		return nil, nil, err
	}

	errp := &dynamic.ErrorPage{
		Status:              errorPage.Status,
		StatusRewrites:      errorPage.StatusRewrites,
		Query:               errorPage.Query,
		ErrorRequestHeaders: errorPage.ErrorRequestHeaders,
		Service:             serviceName,
	}
	if service != nil {
		errp.Service = serviceKey
	}

	return errp, service, nil
}

// createTapMiddleware returns the tap middleware configuration of middleware,
// along with the services to register for the destinations referencing a Kubernetes Service.
func (p *Provider) createTapMiddleware(ctx context.Context, client *Client, middleware *traefikv1alpha1.Middleware, id string) (*dynamic.Tap, map[string]*dynamic.Service, error) {
	tap := middleware.Spec.Tap
	if tap == nil {
		return nil, nil, nil
	}

	namespace := middleware.Namespace

	var conf dynamic.Tap

	services := make(map[string]*dynamic.Service)
	cb := configBuilder{
		client:                    client,
		allowCrossNamespace:       p.AllowCrossNamespace,
		allowExternalNameServices: p.AllowExternalNameServices,
		allowEmptyServices:        p.AllowEmptyServices,
		crossProviderNamespaces:   p.CrossProviderNamespaces,
		nameBuilder:               p.nameBuilder,
	}

	if tap.Request != nil {
		serviceKey := id + "-tap-request-service"

		record, service, err := createTapRecord(ctx, cb, namespace, serviceKey, *tap.Request)
		if err != nil {
			return nil, nil, fmt.Errorf("creating tap request record: %w", err)
		}

		conf.Request = record

		if service != nil {
			service.Metadata.Kubernetes.Sources.Add(dynamic.MakeKubernetesRef(middleware, "/spec/tap/request/service"))
			services[serviceKey] = service
		}
	}

	if tap.Response != nil {
		serviceKey := id + "-tap-response-service"

		record, service, err := createTapRecord(ctx, cb, namespace, serviceKey, tap.Response.TapRequest)
		if err != nil {
			return nil, nil, fmt.Errorf("creating tap response record: %w", err)
		}

		if service != nil {
			service.Metadata.Kubernetes.Sources.Add(dynamic.MakeKubernetesRef(middleware, "/spec/tap/response/service"))
			services[serviceKey] = service
		}

		conf.Response = &dynamic.TapResponse{
			TapRequest:     *record,
			RequestHeaders: tap.Response.RequestHeaders,
		}
	}

	return &conf, services, nil
}

func (p *Provider) createChainMiddleware(ctx context.Context, parentNamespace string, chain *traefikv1alpha1.Chain) (*dynamic.Chain, error) {
	if chain == nil {
		return nil, nil
	}

	var mds []string
	for _, mi := range chain.Middlewares {
		ctxMid := log.Ctx(ctx).With().Str("middlewareRef", mi.Namespace+"/"+mi.Name).Logger().WithContext(ctx)

		middlewareRef, err := p.resolveReference(ctxMid, parentNamespace, mi.Namespace, mi.Name)
		if err != nil {
			return nil, fmt.Errorf("invalid reference to middleware %s: %w", mi.Name, err)
		}

		mds = append(mds, middlewareRef)
	}

	return &dynamic.Chain{Middlewares: mds}, nil
}

// createTapRecord returns the tap record configuration,
// along with the service to register under serviceKey when the destination references a Kubernetes Service.
func createTapRecord(ctx context.Context, cb configBuilder, namespace, serviceKey string, record traefikv1alpha1.TapRequest) (*dynamic.TapRequest, *dynamic.Service, error) {
	serviceName, service, err := cb.nameAndService(ctx, namespace, record.Service.LoadBalancerSpec, serviceKey)
	if err != nil {
		return nil, nil, err
	}

	conf := &dynamic.TapRequest{}
	conf.SetDefaults()

	conf.RecordBody = record.RecordBody
	conf.RejectOnRecordError = record.RejectOnRecordError

	conf.Service = serviceName
	if service != nil {
		conf.Service = serviceKey
	}

	if record.Path != "" {
		conf.Path = record.Path
	}

	if record.MaxRecordBodySize != nil {
		conf.MaxRecordBodySize = record.MaxRecordBodySize
	}

	if record.Timeout != nil {
		if err := conf.Timeout.Set(record.Timeout.String()); err != nil {
			return nil, nil, fmt.Errorf("setting timeout value: %w", err)
		}
	}

	return conf, service, nil
}

// getServicePort always returns a valid port, an error otherwise.
func getServicePort(svc *corev1.Service, port intstr.IntOrString) (*corev1.ServicePort, error) {
	if svc == nil {
		return nil, errors.New("service is not defined")
	}

	if (port.Type == intstr.Int && port.IntVal == 0) || (port.Type == intstr.String && port.StrVal == "") {
		return nil, errors.New("ingressRoute service port not defined")
	}

	hasValidPort := false
	for _, p := range svc.Spec.Ports {
		if (port.Type == intstr.Int && port.IntVal == p.Port) || (port.Type == intstr.String && port.StrVal == p.Name) {
			return &p, nil
		}

		if p.Port != 0 {
			hasValidPort = true
		}
	}

	if svc.Spec.Type != corev1.ServiceTypeExternalName || port.Type == intstr.String {
		return nil, fmt.Errorf("service port not found: %s", port.String())
	}

	if hasValidPort {
		log.Warn().Msgf("The port %s from IngressRoute doesn't match with ports defined in the ExternalName service %s/%s.",
			&port, svc.Namespace, svc.Name)
	}

	return &corev1.ServicePort{Port: port.IntVal}, nil
}

func getNativeServiceAddress(service corev1.Service, svcPort corev1.ServicePort) (string, error) {
	if service.Spec.ClusterIP == "None" {
		return "", fmt.Errorf("no clusterIP on headless service: %s/%s", service.Namespace, service.Name)
	}

	if service.Spec.ClusterIP == "" {
		return "", fmt.Errorf("no clusterIP found for service: %s/%s", service.Namespace, service.Name)
	}

	return net.JoinHostPort(service.Spec.ClusterIP, strconv.Itoa(int(svcPort.Port))), nil
}

func createPluginMiddleware(k8sClient *Client, ns string, plugins map[string]apiextensionv1.JSON, refs k8s.URNRefs) (map[string]dynamic.PluginConf, error) {
	if plugins == nil {
		return nil, nil
	}

	data, err := json.Marshal(plugins)
	if err != nil {
		return nil, err
	}

	pcMap := map[string]dynamic.PluginConf{}
	if err = json.Unmarshal(data, &pcMap); err != nil {
		return nil, err
	}

	for name, pc := range pcMap {
		for key, value := range pc {
			// A ConfigMap holds no credential, so its value is set in the configuration, where the API shows it.
			if pc[key], err = loadConfigMapValues(k8sClient, ns, value); err != nil {
				return nil, err
			}

			if err = loadSecretKeys(k8sClient, ns, dynamic.JSONPointer("plugin", name, key), pc[key], refs); err != nil {
				return nil, err
			}
		}
	}

	return pcMap, nil
}

// loadSecretKeys records in refs the value of every Secret URN found in value, under the JSON Pointer of the URN.
// The URNs stay in the configuration: the middleware builder replaces them with their values.
func loadSecretKeys(k8sClient *Client, ns, pointer string, value any, refs k8s.URNRefs) error {
	switch v := value.(type) {
	case string:
		if !strings.HasPrefix(v, k8s.SecretURNPrefix) {
			return nil
		}

		secretValue, err := getSecretValue(k8sClient, ns, v)
		if err != nil {
			return err
		}

		refs[pointer] = secretValue

	case []any:
		for i, item := range v {
			if err := loadSecretKeys(k8sClient, ns, pointer+"/"+strconv.Itoa(i), item, refs); err != nil {
				return err
			}
		}

	case map[string]any:
		for key, item := range v {
			if err := loadSecretKeys(k8sClient, ns, pointer+dynamic.JSONPointer(key), item, refs); err != nil {
				return err
			}
		}
	}

	return nil
}

// loadConfigMapValues returns value where every ConfigMap URN is replaced with the value it references.
func loadConfigMapValues(k8sClient *Client, ns string, value any) (any, error) {
	var err error
	switch v := value.(type) {
	case string:
		if !strings.HasPrefix(v, k8s.ConfigMapURNPrefix) {
			return v, nil
		}

		return getConfigMapValue(k8sClient, ns, v)

	case []any:
		for i, item := range v {
			if v[i], err = loadConfigMapValues(k8sClient, ns, item); err != nil {
				return nil, err
			}
		}

	case map[string]any:
		for key, item := range v {
			if v[key], err = loadConfigMapValues(k8sClient, ns, item); err != nil {
				return nil, err
			}
		}
	}

	return value, nil
}

// getConfigMapValue reads one key of a ConfigMap, from Data or BinaryData alike: a reference names a key, not a shape.
func getConfigMapValue(c *Client, ns, urn string) (string, error) {
	name, key, err := parseURN(urn)
	if err != nil {
		return "", err
	}

	configMap, ok, err := c.GetConfigMap(ns, name)
	if err != nil {
		return "", err
	}

	if !ok {
		return "", fmt.Errorf("configMap %s/%s is not found", ns, name)
	}

	if value, ok := configMap.Data[key]; ok {
		return value, nil
	}

	if value, ok := configMap.BinaryData[key]; ok {
		return string(value), nil
	}

	return "", fmt.Errorf("key %q not found in configMap %s/%s", key, ns, name)
}

func getSecretValue(c *Client, ns, urn string) (string, error) {
	secretName, secretKey, err := parseURN(urn)
	if err != nil {
		return "", err
	}

	secret, ok, err := c.GetSecret(ns, secretName)
	if err != nil {
		return "", err
	}

	if !ok {
		return "", fmt.Errorf("secret %s/%s is not found", ns, secretName)
	}

	secretValue, ok := secret.Data[secretKey]
	if !ok {
		return "", fmt.Errorf("key %q not found in secret %s/%s", secretKey, ns, secretName)
	}

	return string(secretValue), nil
}

// parseURN returns the name and the key of a urn:k8s:<kind>:<name>:<key> reference.
// The URN has no namespace on purpose: the object is read from the namespace of the Middleware, so a Middleware cannot read another namespace.
func parseURN(urn string) (name, key string, err error) {
	parts := strings.Split(urn, ":")
	if len(parts) != 5 || parts[3] == "" || parts[4] == "" {
		return "", "", fmt.Errorf("malformed URN %q", urn)
	}

	return parts[3], parts[4], nil
}

func createCircuitBreakerMiddleware(circuitBreaker *traefikv1alpha1.CircuitBreaker) (*dynamic.CircuitBreaker, error) {
	if circuitBreaker == nil {
		return nil, nil
	}

	cb := &dynamic.CircuitBreaker{Expression: circuitBreaker.Expression}
	cb.SetDefaults()

	if circuitBreaker.CheckPeriod != nil {
		if err := cb.CheckPeriod.Set(circuitBreaker.CheckPeriod.String()); err != nil {
			return nil, err
		}
	}

	if circuitBreaker.FallbackDuration != nil {
		if err := cb.FallbackDuration.Set(circuitBreaker.FallbackDuration.String()); err != nil {
			return nil, err
		}
	}

	if circuitBreaker.RecoveryDuration != nil {
		if err := cb.RecoveryDuration.Set(circuitBreaker.RecoveryDuration.String()); err != nil {
			return nil, err
		}
	}

	if circuitBreaker.ResponseCode != 0 {
		cb.ResponseCode = circuitBreaker.ResponseCode
	}

	return cb, nil
}

func createCompressMiddleware(compress *traefikv1alpha1.Compress) *dynamic.Compress {
	if compress == nil {
		return nil
	}

	c := &dynamic.Compress{}
	c.SetDefaults()

	if compress.ExcludedContentTypes != nil {
		c.ExcludedContentTypes = compress.ExcludedContentTypes
	}

	if compress.IncludedContentTypes != nil {
		c.IncludedContentTypes = compress.IncludedContentTypes
	}

	if compress.MinResponseBodyBytes != nil {
		c.MinResponseBodyBytes = *compress.MinResponseBodyBytes
	}

	if compress.Encodings != nil {
		c.Encodings = compress.Encodings
	}

	if compress.DefaultEncoding != nil {
		c.DefaultEncoding = *compress.DefaultEncoding
	}

	return c
}

func createRateLimitMiddleware(client *Client, namespace string, rateLimit *traefikv1alpha1.RateLimit, refs k8s.URNRefs) (*dynamic.RateLimit, error) {
	if rateLimit == nil {
		return nil, nil
	}

	rl := &dynamic.RateLimit{}
	rl.SetDefaults()

	if rateLimit.Average != nil {
		rl.Average = *rateLimit.Average
	}

	if rateLimit.Burst != nil {
		rl.Burst = *rateLimit.Burst
	}

	if rateLimit.Period != nil {
		err := rl.Period.Set(rateLimit.Period.String())
		if err != nil {
			return nil, err
		}
	}

	if rateLimit.SourceCriterion != nil {
		rl.SourceCriterion = rateLimit.SourceCriterion
	}

	if rateLimit.Redis != nil {
		rl.Redis = &dynamic.Redis{
			DB:             rateLimit.Redis.DB,
			PoolSize:       rateLimit.Redis.PoolSize,
			MinIdleConns:   rateLimit.Redis.MinIdleConns,
			MaxActiveConns: rateLimit.Redis.MaxActiveConns,
		}
		rl.Redis.SetDefaults()

		if len(rateLimit.Redis.Endpoints) > 0 {
			rl.Redis.Endpoints = rateLimit.Redis.Endpoints
		}

		if rateLimit.Redis.TLS != nil {
			rl.Redis.TLS = &types.ClientTLS{
				InsecureSkipVerify: rateLimit.Redis.TLS.InsecureSkipVerify,
			}

			if len(rateLimit.Redis.TLS.CASecret) > 0 {
				caSecret, err := loadCASecret(namespace, rateLimit.Redis.TLS.CASecret, client)
				if err != nil {
					return nil, fmt.Errorf("failed to load auth ca secret: %w", err)
				}
				rl.Redis.TLS.CA = caSecret
			}

			if len(rateLimit.Redis.TLS.CertSecret) > 0 {
				authSecretCert, authSecretKey, err := loadAuthTLSSecret(namespace, rateLimit.Redis.TLS.CertSecret, client)
				if err != nil {
					return nil, fmt.Errorf("failed to load auth secret: %w", err)
				}
				rl.Redis.TLS.Cert = refs.Add("/rateLimit/redis/tls/cert", rateLimit.Redis.TLS.CertSecret, "tls.crt", authSecretCert)
				rl.Redis.TLS.Key = refs.Add("/rateLimit/redis/tls/key", rateLimit.Redis.TLS.CertSecret, "tls.key", authSecretKey)
			}
		}

		if rateLimit.Redis.DialTimeout != nil {
			err := rl.Redis.DialTimeout.Set(rateLimit.Redis.DialTimeout.String())
			if err != nil {
				return nil, err
			}
		}

		if rateLimit.Redis.ReadTimeout != nil {
			err := rl.Redis.ReadTimeout.Set(rateLimit.Redis.ReadTimeout.String())
			if err != nil {
				return nil, err
			}
		}

		if rateLimit.Redis.WriteTimeout != nil {
			err := rl.Redis.WriteTimeout.Set(rateLimit.Redis.WriteTimeout.String())
			if err != nil {
				return nil, err
			}
		}

		if rateLimit.Redis.Secret != "" {
			username, password, err := loadRedisCredentials(namespace, rateLimit.Redis.Secret, client)
			if err != nil {
				return nil, err
			}
			rl.Redis.Username = refs.Add("/rateLimit/redis/username", rateLimit.Redis.Secret, "username", username)
			rl.Redis.Password = refs.Add("/rateLimit/redis/password", rateLimit.Redis.Secret, "password", password)
		}
	}

	return rl, nil
}

func loadRedisCredentials(namespace, secretName string, k8sClient *Client) (string, string, error) {
	secret, exists, err := k8sClient.GetSecret(namespace, secretName)
	if err != nil {
		return "", "", fmt.Errorf("failed to fetch secret '%s/%s': %w", namespace, secretName, err)
	}

	if !exists {
		return "", "", fmt.Errorf("secret '%s/%s' not found", namespace, secretName)
	}

	if secret == nil {
		return "", "", fmt.Errorf("data for secret '%s/%s' must not be nil", namespace, secretName)
	}

	username, usernameExists := secret.Data["username"]
	password, passwordExists := secret.Data["password"]
	if !usernameExists || !passwordExists {
		return "", "", fmt.Errorf("secret '%s/%s' must contain both username and password keys", secret.Namespace, secret.Name)
	}
	return string(username), string(password), nil
}

func createRetryMiddleware(retry *traefikv1alpha1.Retry) (*dynamic.Retry, error) {
	if retry == nil {
		return nil, nil
	}

	r := &dynamic.Retry{
		Attempts:                   retry.Attempts,
		Status:                     retry.Status,
		DisableRetryOnNetworkError: retry.DisableRetryOnNetworkError,
		RetryNonIdempotentMethod:   retry.RetryNonIdempotentMethod,
	}
	r.SetDefaults()

	err := r.InitialInterval.Set(retry.InitialInterval.String())
	if err != nil {
		return nil, err
	}

	err = r.Timeout.Set(retry.Timeout.String())
	if err != nil {
		return nil, err
	}

	if retry.MaxRequestBodyBytes != nil {
		r.MaxRequestBodyBytes = retry.MaxRequestBodyBytes
	}

	return r, nil
}

func createForwardAuthMiddleware(k8sClient *Client, namespace string, auth *traefikv1alpha1.ForwardAuth, refs k8s.URNRefs) (*dynamic.ForwardAuth, error) {
	if auth == nil {
		return nil, nil
	}
	if len(auth.Address) == 0 {
		return nil, errors.New("forward authentication requires an address")
	}

	forwardAuth := &dynamic.ForwardAuth{
		Address:                  auth.Address,
		TrustForwardHeader:       auth.TrustForwardHeader,
		AuthResponseHeaders:      auth.AuthResponseHeaders,
		AuthResponseHeadersRegex: auth.AuthResponseHeadersRegex,
		AuthRequestHeaders:       auth.AuthRequestHeaders,
		AddAuthCookiesToResponse: auth.AddAuthCookiesToResponse,
		HeaderField:              auth.HeaderField,
		ForwardBody:              auth.ForwardBody,
		PreserveLocationHeader:   auth.PreserveLocationHeader,
		PreserveRequestMethod:    auth.PreserveRequestMethod,
		AuthSigninURL:            auth.AuthSigninURL,
	}
	forwardAuth.SetDefaults()

	if auth.MaxResponseBodySize != nil {
		forwardAuth.MaxResponseBodySize = auth.MaxResponseBodySize
	}

	if auth.MaxBodySize != nil {
		forwardAuth.MaxBodySize = auth.MaxBodySize
	}

	if auth.TLS != nil {
		forwardAuth.TLS = &dynamic.ClientTLS{
			InsecureSkipVerify: auth.TLS.InsecureSkipVerify,
		}

		if len(auth.TLS.CASecret) > 0 {
			caSecret, err := loadCASecret(namespace, auth.TLS.CASecret, k8sClient)
			if err != nil {
				return nil, fmt.Errorf("failed to load auth ca secret: %w", err)
			}
			forwardAuth.TLS.CA = caSecret
		}

		if len(auth.TLS.CertSecret) > 0 {
			authSecretCert, authSecretKey, err := loadAuthTLSSecret(namespace, auth.TLS.CertSecret, k8sClient)
			if err != nil {
				return nil, fmt.Errorf("failed to load auth secret: %w", err)
			}
			forwardAuth.TLS.Cert = refs.Add("/forwardAuth/tls/cert", auth.TLS.CertSecret, "tls.crt", authSecretCert)
			forwardAuth.TLS.Key = refs.Add("/forwardAuth/tls/key", auth.TLS.CertSecret, "tls.key", authSecretKey)
		}

		forwardAuth.TLS.CAOptional = auth.TLS.CAOptional
	}

	return forwardAuth, nil
}

func loadCASecret(namespace, secretName string, k8sClient *Client) (string, error) {
	secret, ok, err := k8sClient.GetSecret(namespace, secretName)
	if err != nil {
		return "", fmt.Errorf("failed to fetch secret '%s/%s': %w", namespace, secretName, err)
	}

	if !ok {
		return "", fmt.Errorf("secret '%s/%s' not found", namespace, secretName)
	}

	if secret == nil {
		return "", fmt.Errorf("data for secret '%s/%s' must not be nil", namespace, secretName)
	}

	tlsCAData, err := getCABlocks(secret, namespace, secretName)
	if err == nil {
		return tlsCAData, nil
	}

	// TODO: remove this behavior in the next major version (v4)
	if len(secret.Data) == 1 {
		// For backwards compatibility, use the only available secret data as CA if both 'ca.crt' and 'tls.ca' are missing.
		for _, v := range secret.Data {
			return string(v), nil
		}
	}

	return "", fmt.Errorf("secret '%s/%s' has no CA block: %w", namespace, secretName, err)
}

func loadCAConfigMap(namespace, name string, k8sClient *Client) (string, error) {
	configMap, ok, err := k8sClient.GetConfigMap(namespace, name)
	if err != nil {
		return "", fmt.Errorf("failed to fetch configMap '%s/%s': %w", namespace, name, err)
	}

	if !ok {
		return "", fmt.Errorf("configMap '%s/%s' not found", namespace, name)
	}

	if configMap == nil {
		return "", fmt.Errorf("data for configMap '%s/%s' must not be nil", namespace, name)
	}

	tlsCAData, err := getCABlocksFromConfigMap(configMap, namespace, name)
	if err == nil {
		return tlsCAData, nil
	}

	return "", fmt.Errorf("configMap '%s/%s' has no CA block: %w", namespace, name, err)
}

func loadAuthTLSSecret(namespace, secretName string, k8sClient *Client) (string, string, error) {
	secret, exists, err := k8sClient.GetSecret(namespace, secretName)
	if err != nil {
		return "", "", fmt.Errorf("failed to fetch secret '%s/%s': %w", namespace, secretName, err)
	}

	if !exists {
		return "", "", fmt.Errorf("secret '%s/%s' does not exist", namespace, secretName)
	}

	if secret == nil {
		return "", "", fmt.Errorf("data for secret '%s/%s' must not be nil", namespace, secretName)
	}

	return getCertificateBlocks(secret, namespace, secretName)
}

func createBasicAuthMiddleware(client *Client, namespace string, basicAuth *traefikv1alpha1.BasicAuth, refs k8s.URNRefs) (*dynamic.BasicAuth, error) {
	if basicAuth == nil {
		return nil, nil
	}

	if basicAuth.Secret == "" {
		return nil, errors.New("auth secret must be set")
	}

	secret, ok, err := client.GetSecret(namespace, basicAuth.Secret)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch secret '%s/%s': %w", namespace, basicAuth.Secret, err)
	}
	if !ok {
		return nil, fmt.Errorf("secret '%s/%s' not found", namespace, basicAuth.Secret)
	}
	if secret == nil {
		return nil, fmt.Errorf("data for secret '%s/%s' must not be nil", namespace, basicAuth.Secret)
	}

	if secret.Type == corev1.SecretTypeBasicAuth {
		credentials, err := loadBasicAuthCredentials(secret)
		if err != nil {
			return nil, fmt.Errorf("failed to load basic auth credentials: %w", err)
		}

		return &dynamic.BasicAuth{
			// The user is computed from both keys: the password key is the one that must not be exposed.
			Users:        refs.AddUsers("/basicAuth/users", basicAuth.Secret, "password", credentials),
			Realm:        basicAuth.Realm,
			RemoveHeader: basicAuth.RemoveHeader,
			HeaderField:  basicAuth.HeaderField,
		}, nil
	}

	key, credentials, err := loadAuthCredentials(secret)
	if err != nil {
		return nil, fmt.Errorf("failed to load basic auth credentials: %w", err)
	}

	return &dynamic.BasicAuth{
		Users:        refs.AddUsers("/basicAuth/users", basicAuth.Secret, key, credentials),
		Realm:        basicAuth.Realm,
		RemoveHeader: basicAuth.RemoveHeader,
		HeaderField:  basicAuth.HeaderField,
	}, nil
}

func createDigestAuthMiddleware(client *Client, namespace string, digestAuth *traefikv1alpha1.DigestAuth, refs k8s.URNRefs) (*dynamic.DigestAuth, error) {
	if digestAuth == nil {
		return nil, nil
	}

	if digestAuth.Secret == "" {
		return nil, errors.New("auth secret must be set")
	}

	secret, ok, err := client.GetSecret(namespace, digestAuth.Secret)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch secret '%s/%s': %w", namespace, digestAuth.Secret, err)
	}
	if !ok {
		return nil, fmt.Errorf("secret '%s/%s' not found", namespace, digestAuth.Secret)
	}
	if secret == nil {
		return nil, fmt.Errorf("data for secret '%s/%s' must not be nil", namespace, digestAuth.Secret)
	}

	key, credentials, err := loadAuthCredentials(secret)
	if err != nil {
		return nil, fmt.Errorf("failed to load digest auth credentials: %w", err)
	}

	return &dynamic.DigestAuth{
		Users:        refs.AddUsers("/digestAuth/users", digestAuth.Secret, key, credentials),
		Realm:        digestAuth.Realm,
		RemoveHeader: digestAuth.RemoveHeader,
		HeaderField:  digestAuth.HeaderField,
	}, nil
}

func createBufferingMiddleware(buffering *traefikv1alpha1.Buffering) *dynamic.Buffering {
	if buffering == nil {
		return nil
	}

	return &dynamic.Buffering{
		MemRequestBodyBytes:   buffering.MemRequestBodyBytes,
		MaxRequestBodyBytes:   buffering.MaxRequestBodyBytes,
		MemResponseBodyBytes:  buffering.MemResponseBodyBytes,
		MaxResponseBodyBytes:  buffering.MaxResponseBodyBytes,
		RetryExpression:       buffering.RetryExpression,
		DisableRequestBuffer:  buffering.DisableRequestBuffer,
		DisableResponseBuffer: buffering.DisableResponseBuffer,
	}
}

func loadBasicAuthCredentials(secret *corev1.Secret) ([]string, error) {
	username, usernameExists := secret.Data["username"]
	password, passwordExists := secret.Data["password"]
	if !(usernameExists && passwordExists) {
		return nil, fmt.Errorf("secret '%s/%s' must contain both username and password keys", secret.Namespace, secret.Name)
	}

	hash := sha1.New()
	hash.Write(password)
	passwordSum := base64.StdEncoding.EncodeToString(hash.Sum(nil))

	return []string{fmt.Sprintf("%s:{SHA}%s", username, passwordSum)}, nil
}

// loadAuthCredentials returns the key of the single entry of the secret, and the credentials it holds, one per line.
func loadAuthCredentials(secret *corev1.Secret) (string, []string, error) {
	if len(secret.Data) != 1 {
		return "", nil, fmt.Errorf("found %d elements for secret '%s/%s', must be single element exactly", len(secret.Data), secret.Namespace, secret.Name)
	}

	var (
		key         string
		firstSecret []byte
	)
	for k, v := range secret.Data {
		key, firstSecret = k, v
		break
	}

	var credentials []string
	scanner := bufio.NewScanner(bytes.NewReader(firstSecret))
	for scanner.Scan() {
		if cred := scanner.Text(); len(cred) > 0 {
			credentials = append(credentials, cred)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", nil, fmt.Errorf("error reading secret for %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	if len(credentials) == 0 {
		return "", nil, fmt.Errorf("secret '%s/%s' does not contain any credentials", secret.Namespace, secret.Name)
	}

	return key, credentials, nil
}

func (p *Provider) buildTLSOptions(ctx context.Context, client *Client) map[string]tls.Options {
	tlsOptionsCRDs := client.GetTLSOptions()
	var tlsOptions map[string]tls.Options

	if len(tlsOptionsCRDs) == 0 {
		return tlsOptions
	}
	tlsOptions = make(map[string]tls.Options)
	var nsDefault []string

	for _, tlsOptionsCRD := range tlsOptionsCRDs {
		logger := log.Ctx(ctx).With().Str("tlsOption", tlsOptionsCRD.Name).Str("namespace", tlsOptionsCRD.Namespace).Logger()

		// When a namespace is explicitly configured, the default TLS options can only be defined in this namespace.
		if tlsOptionsCRD.Name == tls.DefaultTLSConfigName &&
			p.DefaultTLSResourcesNamespace != "" && tlsOptionsCRD.Namespace != p.DefaultTLSResourcesNamespace {
			logger.Warn().Msgf("Ignoring default TLS options: they can only be defined in the %q namespace", p.DefaultTLSResourcesNamespace)
			continue
		}

		var clientCAs []types.FileOrContent

		for _, secretName := range tlsOptionsCRD.Spec.ClientAuth.SecretNames {
			secret, exists, err := client.GetSecret(tlsOptionsCRD.Namespace, secretName)
			if err != nil {
				logger.Error().Err(err).Msgf("Failed to fetch secret %s/%s", tlsOptionsCRD.Namespace, secretName)
				continue
			}

			if !exists {
				logger.Warn().Msgf("Secret %s/%s does not exist", tlsOptionsCRD.Namespace, secretName)
				continue
			}

			cert, err := getCABlocks(secret, tlsOptionsCRD.Namespace, secretName)
			if err != nil {
				logger.Error().Err(err).Msgf("Failed to extract CA from secret %s/%s", tlsOptionsCRD.Namespace, secretName)
				continue
			}

			clientCAs = append(clientCAs, types.FileOrContent(cert))
		}

		id := p.nameBuilder.makeRawID(tlsOptionsCRD.Namespace, tlsOptionsCRD.Name)
		// If the name is default, we override the default config.
		if tlsOptionsCRD.Name == tls.DefaultTLSConfigName {
			id = tlsOptionsCRD.Name
			nsDefault = append(nsDefault, tlsOptionsCRD.Namespace)
		}

		tlsOption := tls.Options{}
		tlsOption.SetDefaults()

		tlsOption.MinVersion = tlsOptionsCRD.Spec.MinVersion
		tlsOption.MaxVersion = tlsOptionsCRD.Spec.MaxVersion

		if tlsOptionsCRD.Spec.CipherSuites != nil {
			tlsOption.CipherSuites = tlsOptionsCRD.Spec.CipherSuites
		}

		tlsOption.CurvePreferences = tlsOptionsCRD.Spec.CurvePreferences
		tlsOption.ClientAuth = tls.ClientAuth{
			CAFiles:        clientCAs,
			ClientAuthType: tlsOptionsCRD.Spec.ClientAuth.ClientAuthType,
		}
		tlsOption.SniStrict = tlsOptionsCRD.Spec.SniStrict

		if tlsOptionsCRD.Spec.ALPNProtocols != nil {
			tlsOption.ALPNProtocols = tlsOptionsCRD.Spec.ALPNProtocols
		}

		tlsOption.DisableSessionTickets = tlsOptionsCRD.Spec.DisableSessionTickets

		addToConfig(&logger, "TLS option", id, tlsOptions, tlsOption)
	}

	if len(nsDefault) > 1 {
		delete(tlsOptions, tls.DefaultTLSConfigName)
		log.Ctx(ctx).Error().Msgf("Default TLS Options defined in multiple namespaces: %v", nsDefault)
	}

	return tlsOptions
}

func (p *Provider) buildTLSStores(ctx context.Context, client *Client) (map[string]tls.Store, map[string]*tls.CertAndStores) {
	tlsStoreCRD := client.GetTLSStores()
	if len(tlsStoreCRD) == 0 {
		return nil, nil
	}

	var nsDefault []string
	tlsStores := make(map[string]tls.Store)
	tlsConfigs := make(map[string]*tls.CertAndStores)

	for _, t := range tlsStoreCRD {
		logger := log.Ctx(ctx).With().Str("TLSStore", t.Name).Str("namespace", t.Namespace).Logger()

		// When a namespace is explicitly configured, the default TLS store can only be defined in this namespace.
		if t.Name == tls.DefaultTLSStoreName &&
			p.DefaultTLSResourcesNamespace != "" && t.Namespace != p.DefaultTLSResourcesNamespace {
			logger.Warn().Msgf("Ignoring default TLS store: it can only be defined in the %q namespace", p.DefaultTLSResourcesNamespace)
			continue
		}

		id := p.nameBuilder.makeRawID(t.Namespace, t.Name)

		// If the name is default, we override the default config.
		if t.Name == tls.DefaultTLSStoreName {
			id = t.Name
			nsDefault = append(nsDefault, t.Namespace)
		}

		var tlsStore tls.Store

		if t.Spec.DefaultCertificate != nil {
			secretName := t.Spec.DefaultCertificate.SecretName

			secret, exists, err := client.GetSecret(t.Namespace, secretName)
			if err != nil {
				logger.Error().Err(err).Msgf("Failed to fetch secret %s/%s", t.Namespace, secretName)
				continue
			}
			if !exists {
				logger.Error().Msgf("Secret %s/%s does not exist", t.Namespace, secretName)
				continue
			}

			cert, key, err := getCertificateBlocks(secret, t.Namespace, secretName)
			if err != nil {
				logger.Error().Err(err).Msg("Could not get certificate blocks")
				continue
			}

			tlsStore.DefaultCertificate = &tls.Certificate{
				CertFile: types.FileOrContent(cert),
				KeyFile:  types.FileOrContent(key),
			}
		}

		if t.Spec.DefaultGeneratedCert != nil {
			tlsStore.DefaultGeneratedCert = &tls.GeneratedCert{
				Resolver: t.Spec.DefaultGeneratedCert.Resolver,
				Domain:   t.Spec.DefaultGeneratedCert.Domain,
			}
		}

		// buildCertificates now handles missing secrets gracefully and continues processing
		// other certificates, so we don't fail the entire TLS store if one certificate is missing
		buildCertificates(ctx, client, id, t.Namespace, t.Spec.Certificates, tlsConfigs)

		addToConfig(&logger, "TLS store", id, tlsStores, tlsStore)
	}

	if len(nsDefault) > 1 {
		delete(tlsStores, tls.DefaultTLSStoreName)
		log.Ctx(ctx).Error().Msgf("Default TLS Stores defined in multiple namespaces: %v", nsDefault)
	}

	return tlsStores, tlsConfigs
}

// buildCertificates loads TLSStore certificates from secrets and sets them into tlsConfigs.
// It continues processing other certificates even if one fails, making the TLS store resilient
// to missing or invalid secrets. Missing secrets are logged as errors but don't prevent
// the TLS store from being created with the certificates that are available.
func buildCertificates(ctx context.Context, client *Client, tlsStore, namespace string, certificates []traefikv1alpha1.Certificate, tlsConfigs map[string]*tls.CertAndStores) {
	logger := log.Ctx(ctx).With().Str("TLSStore", tlsStore).Str("namespace", namespace).Logger()

	for _, c := range certificates {
		configKey := namespace + "/" + c.SecretName
		if _, tlsExists := tlsConfigs[configKey]; !tlsExists {
			certAndStores, err := getTLS(client, c.SecretName, namespace)
			if err != nil {
				logger.Error().Err(err).Msgf("Unable to read certificate secret %s/%s, skipping (will retry on next configuration refresh)", namespace, c.SecretName)
				continue
			}

			certAndStores.Stores = []string{tlsStore}
			tlsConfigs[configKey] = certAndStores
		}
	}
}

// addToConfig assigns obj to objects[name], logging a warning if name is already assigned to a
// different object: in that case, the existing object is dropped from the configuration, and silently
// replaced by obj. This is most likely to happen when SafeNaming is disabled, as the legacy naming scheme
// does not guarantee that generated names are unique.
func addToConfig[T any](logger *zerolog.Logger, kind, name string, objects map[string]T, obj T) {
	if existing, ok := objects[name]; ok {
		// We want to record all different sources that contribute to the creation of a resource.
		mergeMetadata(obj, existing)

		if !equalWithoutMetadata(existing, obj) {
			logger.Warn().Msgf("Name collision: %s %q is defined more than once, the previous definition will be overridden", kind, name)
		}
	}

	objects[name] = obj
}

// mergeMetadata tries to call the Merge method on src to merge the Metadata of src into the one of dst.
func mergeMetadata[T any](dst, src T) {
	vDst, vSrc := reflect.Indirect(reflect.ValueOf(dst)), reflect.Indirect(reflect.ValueOf(src))
	if vDst.Kind() != reflect.Struct || vSrc.Kind() != reflect.Struct {
		return
	}

	mDst, mSrc := vDst.FieldByName("Metadata"), vSrc.FieldByName("Metadata")
	if !mDst.IsValid() || mDst.IsZero() || mSrc.IsZero() {
		return
	}

	merge := mDst.MethodByName("Merge")
	if !merge.IsValid() || merge.Type().NumIn() != 1 || !mSrc.Type().AssignableTo(merge.Type().In(0)) {
		return
	}

	merge.Call([]reflect.Value{mSrc})
}

// equalWithoutMetadata reports whether a and b are equal, ignoring their Metadata field.
func equalWithoutMetadata[T any](a, b T) bool {
	va, vb := reflect.Indirect(reflect.ValueOf(a)), reflect.Indirect(reflect.ValueOf(b))
	if va.Kind() != reflect.Struct || vb.Kind() != reflect.Struct || !va.FieldByName("Metadata").IsValid() {
		return reflect.DeepEqual(a, b)
	}

	ca, cb := reflect.New(va.Type()).Elem(), reflect.New(vb.Type()).Elem()
	ca.Set(va)
	cb.Set(vb)
	ca.FieldByName("Metadata").SetZero()
	cb.FieldByName("Metadata").SetZero()

	return reflect.DeepEqual(ca.Interface(), cb.Interface())
}

func shouldProcessIngress(ingressClass, ingressClassName string) bool {
	return ingressClass == ingressClassName ||
		(len(ingressClass) == 0 && ingressClassName == traefikDefaultIngressClass)
}

// getIngressClassName returns the ingress class name from the spec field or falls back to the
// deprecated annotation. Returns the class name and whether the deprecated annotation was used.
func getIngressClassName(specIngressClassName *string, annotations map[string]string) (string, bool) {
	if specIngressClassName != nil {
		return *specIngressClassName, false
	}
	if annotation, ok := annotations[annotationKubernetesIngressClass]; ok && annotation != "" {
		return annotation, true
	}
	return "", false
}

func getTLS(k8sClient *Client, secretName, namespace string) (*tls.CertAndStores, error) {
	secret, exists, err := k8sClient.GetSecret(namespace, secretName)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch secret %s/%s: %w", namespace, secretName, err)
	}
	if !exists {
		return nil, fmt.Errorf("secret %s/%s does not exist", namespace, secretName)
	}

	cert, key, err := getCertificateBlocks(secret, namespace, secretName)
	if err != nil {
		return nil, err
	}

	return &tls.CertAndStores{
		CertFile: types.FileOrContent(cert),
		KeyFile:  types.FileOrContent(key),
	}, nil
}

func getTLSConfig(tlsConfigs map[string]*tls.CertAndStores) []*tls.CertAndStores {
	var secretNames []string
	for secretName := range tlsConfigs {
		secretNames = append(secretNames, secretName)
	}
	sort.Strings(secretNames)

	var configs []*tls.CertAndStores
	for _, secretName := range secretNames {
		configs = append(configs, tlsConfigs[secretName])
	}

	return configs
}

func getCertificateBlocks(secret *corev1.Secret, namespace, secretName string) (string, string, error) {
	var missingEntries []string

	tlsCrtData, tlsCrtExists := secret.Data["tls.crt"]
	if !tlsCrtExists {
		missingEntries = append(missingEntries, "tls.crt")
	}

	tlsKeyData, tlsKeyExists := secret.Data["tls.key"]
	if !tlsKeyExists {
		missingEntries = append(missingEntries, "tls.key")
	}

	if len(missingEntries) > 0 {
		return "", "", fmt.Errorf("secret %s/%s is missing the following TLS data entries: %s",
			namespace, secretName, strings.Join(missingEntries, ", "))
	}

	cert := string(tlsCrtData)
	if cert == "" {
		missingEntries = append(missingEntries, "tls.crt")
	}

	key := string(tlsKeyData)
	if key == "" {
		missingEntries = append(missingEntries, "tls.key")
	}

	if len(missingEntries) > 0 {
		return "", "", fmt.Errorf("secret %s/%s contains the following empty TLS data entries: %s",
			namespace, secretName, strings.Join(missingEntries, ", "))
	}

	return cert, key, nil
}

func getCABlocks(secret *corev1.Secret, namespace, secretName string) (string, error) {
	tlsCrtData, tlsCrtExists := secret.Data["tls.ca"]
	if tlsCrtExists {
		return string(tlsCrtData), nil
	}

	tlsCrtData, tlsCrtExists = secret.Data["ca.crt"]
	if tlsCrtExists {
		return string(tlsCrtData), nil
	}

	return "", fmt.Errorf("secret %s/%s contains neither tls.ca nor ca.crt", namespace, secretName)
}

func getCABlocksFromConfigMap(configMap *corev1.ConfigMap, namespace, name string) (string, error) {
	tlsCrtData, tlsCrtExists := configMap.Data["tls.ca"]
	if tlsCrtExists {
		return tlsCrtData, nil
	}

	tlsCrtData, tlsCrtExists = configMap.Data["ca.crt"]
	if tlsCrtExists {
		return tlsCrtData, nil
	}

	return "", fmt.Errorf("config map %s/%s contains neither tls.ca nor ca.crt", namespace, name)
}

func throttleEvents(ctx context.Context, throttleDuration time.Duration, pool *safe.Pool, eventsChan <-chan any) chan any {
	if throttleDuration == 0 {
		return nil
	}
	// Create a buffered channel to hold the pending event (if we're delaying processing the event due to throttling)
	eventsChanBuffered := make(chan any, 1)

	// Run a goroutine that reads events from eventChan and does a non-blocking write to pendingEvent.
	// This guarantees that writing to eventChan will never block,
	// and that pendingEvent will have something in it if there's been an event since we read from that channel.
	pool.GoCtx(func(ctxPool context.Context) {
		for {
			select {
			case <-ctxPool.Done():
				return
			case nextEvent := <-eventsChan:
				select {
				case eventsChanBuffered <- nextEvent:
				default:
					// We already have an event in eventsChanBuffered, so we'll do a refresh as soon as our throttle allows us to.
					// It's fine to drop the event and keep whatever's in the buffer -- we don't do different things for different events
					log.Ctx(ctx).Debug().Msgf("Dropping event kind %T due to throttling", nextEvent)
				}
			}
		}
	})

	return eventsChanBuffered
}

func isNamespaceAllowed(allowCrossNamespace bool, parentNamespace, namespace string) bool {
	// If allowCrossNamespace option is not defined the default behavior is to allow cross namespace references.
	return allowCrossNamespace || parentNamespace == namespace
}

// isCrossProviderNamespaceAllowed reports whether the given namespace is allowed to declare cross-provider references.
// A nil allowList means the option is not set: every namespace is allowed.
// A non-nil allowList pointing to an empty (or nil) slice means the option is set to an empty list: every namespace is rejected.
func isCrossProviderNamespaceAllowed(allowList *[]string, namespace string) bool {
	if allowList == nil {
		return true
	}

	return slices.Contains(*allowList, namespace)
}

func (p *Provider) resolveReference(ctx context.Context, parentNs, ns, name string) (string, error) {
	return resolveReference(ctx, parentNs, ns, name, p.CrossProviderNamespaces, p.AllowCrossNamespace, p.nameBuilder)
}

func resolveReference(ctx context.Context, parentNs, ns, name string, crossProviderNamespaces *[]string, allowCrossNamespace bool, nb nameBuilder) (string, error) {
	if strings.Contains(name, providerNamespaceSeparator) {
		if !allowCrossNamespace && strings.HasSuffix(name, providerNamespaceSeparator+ProviderName) {
			return "", errors.New("when allowCrossNamespace is disabled, @kubernetescrd references are disallowed")
		}

		if !isCrossProviderNamespaceAllowed(crossProviderNamespaces, parentNs) {
			return "", fmt.Errorf("namespace %q is not in crossProviderNamespaces", parentNs)
		}

		if ns != "" {
			log.Ctx(ctx).Warn().Msgf("Namespace %q is ignored in cross-provider context", ns)
		}

		return name, nil
	}

	ns = namespaceOrParentNamespace(ns, parentNs)

	if !isNamespaceAllowed(allowCrossNamespace, parentNs, ns) {
		return "", errors.New("allowCrossNamespace is disabled, cross-namespace are disallowed")
	}

	return nb.makeID(ns, name), nil
}

// validateIPAllowList checks that all sourceRange entries in ipAllowList and ipWhiteList are valid IPs or CIDRs.
func validateIPAllowList(spec traefikv1alpha1.MiddlewareSpec) error {
	if spec.IPAllowList != nil && len(spec.IPAllowList.SourceRange) > 0 {
		if _, err := ip.NewChecker(spec.IPAllowList.SourceRange); err != nil {
			return fmt.Errorf("ipAllowList sourceRange: %w", err)
		}
	}
	if spec.IPWhiteList != nil && len(spec.IPWhiteList.SourceRange) > 0 {
		if _, err := ip.NewChecker(spec.IPWhiteList.SourceRange); err != nil {
			return fmt.Errorf("ipWhiteList sourceRange: %w", err)
		}
	}
	return nil
}

// writeMiddlewareStatus updates the status condition on the Middleware CRD object.
// A nil err sets condition Valid=True; a non-nil err sets Valid=False with the error message.
func writeMiddlewareStatus(ctx context.Context, client *Client, middleware *traefikv1alpha1.Middleware, validationErr error) {
	condition := metav1.Condition{
		Type:               "Valid",
		ObservedGeneration: middleware.Generation,
		LastTransitionTime: metav1.Now(),
	}

	if validationErr == nil {
		condition.Status = metav1.ConditionTrue
		condition.Reason = "Valid"
		condition.Message = "Middleware configuration is valid"
	} else {
		condition.Status = metav1.ConditionFalse
		condition.Reason = "InvalidConfiguration"
		condition.Message = validationErr.Error()
	}

	status := traefikv1alpha1.MiddlewareStatus{
		Conditions: []metav1.Condition{condition},
	}

	if err := client.UpdateMiddlewareStatus(ctx, middleware.Namespace, middleware.Name, status); err != nil {
		log.Ctx(ctx).Error().Err(err).
			Str("namespace", middleware.Namespace).
			Str("name", middleware.Name).
			Msg("Failed to update Middleware status")
	}
}
