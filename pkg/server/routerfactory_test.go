package server

import (
	"context"
	stdtls "crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/gateway"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/ingress"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"github.com/traefik/traefik/v3/pkg/proxy/httputil"
	"github.com/traefik/traefik/v3/pkg/server/middleware"
	"github.com/traefik/traefik/v3/pkg/server/service"
	"github.com/traefik/traefik/v3/pkg/tcp"
	th "github.com/traefik/traefik/v3/pkg/testhelpers"
	"github.com/traefik/traefik/v3/pkg/tls"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	kscheme "k8s.io/client-go/kubernetes/scheme"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
	gatefake "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/fake"
)

func TestReuseService(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	defer testServer.Close()

	staticConfig := static.Configuration{
		EntryPoints: map[string]*static.EntryPoint{
			"web": {},
		},
	}

	dynamicConfigs := th.BuildConfiguration(
		th.WithRouters(
			th.WithRouter("foo",
				th.WithEntryPoints("web"),
				th.WithServiceName("bar"),
				th.WithRule("Path(`/ok`)")),
			th.WithRouter("foo2",
				th.WithEntryPoints("web"),
				th.WithRule("Path(`/unauthorized`)"),
				th.WithServiceName("bar"),
				th.WithRouterMiddlewares("basicauth")),
		),
		th.WithMiddlewares(th.WithMiddleware("basicauth",
			th.WithBasicAuth(&dynamic.BasicAuth{Users: []string{"foo:bar"}}),
		)),
		th.WithServices(
			th.WithService("bar", th.WithServiceServersLoadBalancer(th.WithServers(th.WithServer(testServer.URL)))),
		),
	)

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, proxyBuilderMock{}, nil, nil)
	tlsManager := tls.NewManager(nil)

	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
	factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	entryPointsHandlers, _ := factory.CreateRouters(runtime.NewConfig(dynamic.Configuration{HTTP: dynamicConfigs}))

	// Test that the /ok path returns a status 200.
	responseRecorderOk := &httptest.ResponseRecorder{}
	requestOk := httptest.NewRequest(http.MethodGet, testServer.URL+"/ok", nil)
	entryPointsHandlers["web"].GetHTTPHandler().ServeHTTP(responseRecorderOk, requestOk)

	assert.Equal(t, http.StatusOK, responseRecorderOk.Result().StatusCode, "status code")

	// Test that the /unauthorized path returns a 401 because of
	// the basic authentication defined on the frontend.
	responseRecorderUnauthorized := &httptest.ResponseRecorder{}
	requestUnauthorized := httptest.NewRequest(http.MethodGet, testServer.URL+"/unauthorized", nil)
	entryPointsHandlers["web"].GetHTTPHandler().ServeHTTP(responseRecorderUnauthorized, requestUnauthorized)

	assert.Equal(t, http.StatusUnauthorized, responseRecorderUnauthorized.Result().StatusCode, "status code")
}

func TestServerResponseEmptyBackend(t *testing.T) {
	const requestPath = "/path"
	const routeRule = "Path(`" + requestPath + "`)"

	testCases := []struct {
		desc               string
		config             func(testServerURL string) *dynamic.HTTPConfiguration
		expectedStatusCode int
	}{
		{
			desc: "Ok",
			config: func(testServerURL string) *dynamic.HTTPConfiguration {
				return th.BuildConfiguration(
					th.WithRouters(th.WithRouter("foo",
						th.WithEntryPoints("web"),
						th.WithServiceName("bar"),
						th.WithRule(routeRule)),
					),
					th.WithServices(
						th.WithService("bar", th.WithServiceServersLoadBalancer(th.WithServers(th.WithServer(testServerURL)))),
					),
				)
			},
			expectedStatusCode: http.StatusOK,
		},
		{
			desc: "No Frontend",
			config: func(testServerURL string) *dynamic.HTTPConfiguration {
				return th.BuildConfiguration()
			},
			expectedStatusCode: http.StatusNotFound,
		},
		{
			desc: "Empty Backend LB",
			config: func(testServerURL string) *dynamic.HTTPConfiguration {
				return th.BuildConfiguration(
					th.WithRouters(th.WithRouter("foo",
						th.WithEntryPoints("web"),
						th.WithServiceName("bar"),
						th.WithRule(routeRule)),
					),
					th.WithServices(
						th.WithService("bar", th.WithServiceServersLoadBalancer()),
					),
				)
			},
			expectedStatusCode: http.StatusServiceUnavailable,
		},
		{
			desc: "Empty Backend LB Sticky",
			config: func(testServerURL string) *dynamic.HTTPConfiguration {
				return th.BuildConfiguration(
					th.WithRouters(th.WithRouter("foo",
						th.WithEntryPoints("web"),
						th.WithServiceName("bar"),
						th.WithRule(routeRule)),
					),
					th.WithServices(
						th.WithService("bar", th.WithServiceServersLoadBalancer(th.WithSticky("test"))),
					),
				)
			},
			expectedStatusCode: http.StatusServiceUnavailable,
		},
		{
			desc: "Empty Backend LB Sticky",
			config: func(testServerURL string) *dynamic.HTTPConfiguration {
				return th.BuildConfiguration(
					th.WithRouters(th.WithRouter("foo",
						th.WithEntryPoints("web"),
						th.WithServiceName("bar"),
						th.WithRule(routeRule)),
					),
					th.WithServices(
						th.WithService("bar", th.WithServiceServersLoadBalancer(th.WithSticky("test"))),
					),
				)
			},
			expectedStatusCode: http.StatusServiceUnavailable,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			testServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			}))
			defer testServer.Close()

			staticConfig := static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {},
				},
			}

			transportManager := service.NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

			managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, proxyBuilderMock{}, nil, nil)
			tlsManager := tls.NewManager(nil)

			dialerManager := tcp.NewDialerManager(nil)
			dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
			observabiltyMgr := middleware.NewObservabilityMgr(staticConfig, nil, nil, nil, nil, nil)
			factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, observabiltyMgr, nil, dialerManager)
			require.NoError(t, err)

			entryPointsHandlers, _ := factory.CreateRouters(runtime.NewConfig(dynamic.Configuration{HTTP: test.config(testServer.URL)}))

			responseRecorder := &httptest.ResponseRecorder{}
			request := httptest.NewRequest(http.MethodGet, testServer.URL+requestPath, nil)

			entryPointsHandlers["web"].GetHTTPHandler().ServeHTTP(responseRecorder, request)

			assert.Equal(t, test.expectedStatusCode, responseRecorder.Result().StatusCode, "status code")
		})
	}
}

func TestInternalServices(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	defer testServer.Close()

	staticConfig := static.Configuration{
		API: &static.API{},
		EntryPoints: map[string]*static.EntryPoint{
			"web": {},
		},
	}

	dynamicConfigs := th.BuildConfiguration(
		th.WithRouters(
			th.WithRouter("foo",
				th.WithEntryPoints("web"),
				th.WithServiceName("api@internal"),
				th.WithRule("PathPrefix(`/api`)")),
		),
	)

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, nil, nil, nil)
	tlsManager := tls.NewManager(nil)

	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
	factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	entryPointsHandlers, _ := factory.CreateRouters(runtime.NewConfig(dynamic.Configuration{HTTP: dynamicConfigs}))

	// Test that the /ok path returns a status 200.
	responseRecorderOk := &httptest.ResponseRecorder{}
	requestOk := httptest.NewRequest(http.MethodGet, testServer.URL+"/api/rawdata", nil)
	entryPointsHandlers["web"].GetHTTPHandler().ServeHTTP(responseRecorderOk, requestOk)

	assert.Equal(t, http.StatusOK, responseRecorderOk.Result().StatusCode, "status code")
}

func TestRecursionService(t *testing.T) {
	testServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	defer testServer.Close()

	staticConfig := static.Configuration{
		EntryPoints: map[string]*static.EntryPoint{
			"web": {},
		},
	}

	dynamicConfigs := th.BuildConfiguration(
		th.WithRouters(
			th.WithRouter("foo@provider1",
				th.WithEntryPoints("web"),
				th.WithServiceName("bar"),
				th.WithRule("Path(`/ok`)")),
		),
		th.WithMiddlewares(th.WithMiddleware("customerror",
			th.WithErrorPage(&dynamic.ErrorPage{Service: "bar"}),
		)),
		th.WithServices(
			th.WithService("bar@provider1", th.WithServiceWRR(th.WithWRRServices(th.WithWRRService("foo")))),
			th.WithService("foo@provider1", th.WithServiceWRR(th.WithWRRServices(th.WithWRRService("bar")))),
		),
	)

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	tlsManager := tls.NewManager(nil)
	managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, nil, nil, tlsManager)

	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
	factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	rtConf := runtime.NewConfig(dynamic.Configuration{HTTP: dynamicConfigs})
	entryPointsHandlers, _ := factory.CreateRouters(rtConf)

	// Test that the /ok path returns a status 404.
	responseRecorderOk := &httptest.ResponseRecorder{}
	requestOk := httptest.NewRequest(http.MethodGet, testServer.URL+"/ok", nil)
	entryPointsHandlers["web"].GetHTTPHandler().ServeHTTP(responseRecorderOk, requestOk)

	assert.Equal(t, http.StatusNotFound, responseRecorderOk.Result().StatusCode, "status code")

	require.NotNil(t, rtConf.Routers["foo@provider1"])
	assert.Contains(t, rtConf.Routers["foo@provider1"].Err, "building HTTP service \"foo\": building HTTP service \"bar\": could not instantiate service bar@provider1: recursion detected in service:bar@provider1->service:foo@provider1->service:bar@provider1")
	require.NotNil(t, rtConf.Services["bar@provider1"])
	assert.Contains(t, rtConf.Services["bar@provider1"].Err, "could not instantiate service bar@provider1: recursion detected in service:bar@provider1->service:foo@provider1->service:bar@provider1")
}

func TestGatewayHTTPSRouteWithIngress(t *testing.T) {
	const ingressManifest = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: app
  namespace: default
  annotations:
    traefik.ingress.kubernetes.io/router.entrypoints: websecure
    traefik.ingress.kubernetes.io/router.tls: "true"
spec:
  tls:
    - hosts: [example.com]
      secretName: supersecret
  rules:
    - host: example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: ingress
                port:
                  number: 80
`

	require.NoError(t, gatev1.Install(kscheme.Scheme))
	manifest, err := os.ReadFile("../provider/kubernetes/gateway/fixtures/httproute/with_protocol_https.yml")
	require.NoError(t, err)

	for _, test := range []struct {
		name     string
		hostname *gatev1.Hostname
	}{
		{name: "exact listener hostname", hostname: new(gatev1.Hostname("example.com"))},
		{name: "no listener hostname"},
	} {
		t.Run(test.name, func(t *testing.T) {
			objects := k8s.MustParseYaml(manifest)
			secret := objects[0].(*corev1.Secret)
			gwClass := objects[1].(*gatev1.GatewayClass)
			gw := objects[2].(*gatev1.Gateway)
			route := objects[3].(*gatev1.HTTPRoute)
			gw.Spec.Listeners[0].Hostname = test.hostname
			route.Spec.Hostnames = []gatev1.Hostname{"example.com"}
			route.Spec.Rules[0].Matches[0].Path = &gatev1.HTTPPathMatch{
				Type:  new(gatev1.PathMatchPathPrefix),
				Value: new("/backend"),
			}

			kubeObjects := append(k8s.MustParseYaml([]byte(ingressManifest)), secret)
			for name, body := range map[string]string{"ingress": "ingress", "whoami": "httproute"} {
				backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
					_, _ = io.WriteString(rw, body)
				}))
				t.Cleanup(backend.Close)

				host, port, err := net.SplitHostPort(backend.Listener.Addr().String())
				require.NoError(t, err)
				portNumber, err := strconv.ParseInt(port, 10, 32)
				require.NoError(t, err)

				kubeObjects = append(kubeObjects, []k8sruntime.Object{
					&corev1.Service{
						ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
						Spec: corev1.ServiceSpec{
							Ports: []corev1.ServicePort{{Name: "web", Port: 80, Protocol: corev1.ProtocolTCP}},
						},
					},
					&discoveryv1.EndpointSlice{
						ObjectMeta: metav1.ObjectMeta{
							Name: name, Namespace: "default",
							Labels: map[string]string{discoveryv1.LabelServiceName: name},
						},
						AddressType: discoveryv1.AddressTypeIPv4,
						Ports:       []discoveryv1.EndpointPort{{Name: new("web"), Port: new(int32(portNumber))}},
						Endpoints: []discoveryv1.Endpoint{{
							Addresses:  []string{host},
							Conditions: discoveryv1.EndpointConditions{Ready: new(true)},
						}},
					},
				}...)
			}
			kubeClient := kubefake.NewClientset(kubeObjects...)

			gatewayClient := gatefake.NewSimpleClientset(gwClass, route)
			_, err := gatewayClient.GatewayV1().Gateways("default").Create(t.Context(), gw, metav1.CreateOptions{})
			require.NoError(t, err)

			gatewayProvider := &gateway.Provider{EntryPoints: map[string]gateway.Entrypoint{"websecure": {Address: ":443"}}}
			gatewayWatcher := gateway.NewClient(gatewayProvider, kubeClient, gatewayClient)
			require.NoError(t, gatewayProvider.InitWithClient(gatewayWatcher))
			_, err = gatewayWatcher.WatchAll(t.Context(), nil, t.Context().Done())
			require.NoError(t, err)
			gatewayConfig, _, err := gatewayProvider.BuildConfiguration(t.Context())
			require.NoError(t, err)
			require.Len(t, gatewayConfig.HTTP.Services, 2)

			ingressProvider := &ingress.Provider{}
			ingressWatcher := ingress.NewClient(ingressProvider, kubeClient)
			_, err = ingressWatcher.WatchAll(nil, t.Context().Done())
			require.NoError(t, err)
			ingressConfig := ingressProvider.BuildConfiguration(t.Context(), ingressWatcher)

			configs := dynamic.Configurations{
				gateway.ProviderName: gatewayConfig,
				ingress.ProviderName: ingressConfig,
				"internal": &dynamic.Configuration{
					HTTP: &dynamic.HTTPConfiguration{
						Models: map[string]*dynamic.Model{"websecure": {TLS: &dynamic.RouterTLSConfig{}}},
					},
				},
			}
			conf := Aggregate(configs, []string{"websecure"}, false)
			tlsManager := tls.NewManager(nil)
			tlsManager.UpdateConfigs(t.Context(), conf.TLS.Stores, conf.TLS.Options, conf.TLS.Certificates)

			epConfig := &static.EntryPoint{Address: "127.0.0.1:0"}
			epConfig.SetDefaults()
			staticConfig := static.Configuration{EntryPoints: map[string]*static.EntryPoint{"websecure": epConfig}}
			transportManager := service.NewTransportManager(nil)
			transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})
			managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, httputil.NewProxyBuilder(transportManager, nil), nil, tlsManager)
			factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, tcp.NewDialerManager(nil))
			require.NoError(t, err)

			handlers, _ := factory.CreateRouters(runtime.NewConfig(conf))
			t.Cleanup(factory.cancelPrevState)
			require.NotNil(t, handlers["websecure"])
			entryPoint, err := NewTCPEntryPoint(t.Context(), "websecure", epConfig, nil, nil)
			require.NoError(t, err)
			entryPoint.SwitchRouter(handlers["websecure"])
			go entryPoint.Start(t.Context())
			t.Cleanup(func() { entryPoint.Shutdown(context.Background()) })

			ca := x509.NewCertPool()
			require.True(t, ca.AppendCertsFromPEM(secret.Data["tls.crt"]))
			transport := &http.Transport{
				TLSClientConfig: &stdtls.Config{RootCAs: ca, ServerName: "example.com"},
			}
			t.Cleanup(transport.CloseIdleConnections)
			client := &http.Client{Transport: transport, Timeout: 5 * time.Second}

			for _, req := range []struct {
				path string
				body string
			}{
				{path: "/", body: "ingress"},
				{path: "/backend", body: "httproute"},
				{path: "/backend/subpath", body: "httproute"},
				{path: "/backends", body: "ingress"},
			} {
				request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+entryPoint.listener.Addr().String()+req.path, nil)
				require.NoError(t, err)
				request.Host = "example.com"
				response, err := client.Do(request)
				require.NoError(t, err)

				body, err := io.ReadAll(response.Body)
				require.NoError(t, response.Body.Close())
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, response.StatusCode, req.path)
				assert.Equal(t, req.body, string(body), req.path)
			}
		})
	}
}

type proxyBuilderMock struct{}

func (p proxyBuilderMock) Build(_ string, _ *url.URL, _, _ bool, _ time.Duration) (http.Handler, error) {
	return http.HandlerFunc(func(responseWriter http.ResponseWriter, req *http.Request) {}), nil
}

func (p proxyBuilderMock) Update(_ map[string]*dynamic.ServersTransport) {
	panic("implement me")
}
