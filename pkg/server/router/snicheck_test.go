package router

import (
	stdtls "crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/middlewares/requestdecorator"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/server/middleware"
	"github.com/traefik/traefik/v3/pkg/server/service"
	"github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

// TestRouterManager_SNICheckEquivalentTLSOptions ensures the SNI check compares
// the effective TLS options instead of only their names.
func TestRouterManager_SNICheckEquivalentTLSOptions(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	hostOptions := traefiktls.Options{}
	hostOptions.SetDefaults()

	strictOptions := hostOptions
	strictOptions.MinVersion = "VersionTLS13"

	tlsOptions := map[string]traefiktls.Options{
		traefiktls.DefaultTLSConfigName: traefiktls.DefaultTLSOptions,
		"alpha":                         hostOptions,
		"beta":                          hostOptions,
		"strict":                        strictOptions,
	}

	rtConf := runtime.NewConfig(dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers: map[string]*dynamic.Router{
				"alpha": {
					EntryPoints: []string{"web"},
					Service:     "service",
					Rule:        "Host(`alpha.example.com`)",
					TLS: &dynamic.RouterTLSConfig{
						Options:         "alpha",
						ResolvedOptions: "alpha",
					},
				},
				"beta": {
					EntryPoints: []string{"web"},
					Service:     "service",
					Rule:        "Host(`beta.example.com`)",
					TLS: &dynamic.RouterTLSConfig{
						Options:         "beta",
						ResolvedOptions: "beta",
					},
				},
			},
			Services: map[string]*dynamic.Service{
				"service": {
					LoadBalancer: &dynamic.ServersLoadBalancer{
						Servers: []dynamic.Server{{URL: backend.URL}},
					},
				},
			},
			Middlewares: map[string]*dynamic.Middleware{},
		},
		TLS: &dynamic.TLSConfiguration{Options: tlsOptions},
	})

	transportManager := service.NewTransportManager(nil)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	serviceManager := service.NewManager(rtConf.Services, nil, nil, transportManager, proxyBuilderMock{})
	middlewaresBuilder := middleware.NewBuilder(rtConf.Middlewares, serviceManager, nil)
	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, tlsOptions, nil)

	parser, err := httpmuxer.NewSyntaxParser()
	require.NoError(t, err)

	routerManager := NewManager(rtConf, serviceManager, middlewaresBuilder, nil, tlsManager, parser, []string{})
	handlers := routerManager.BuildHandlers(t.Context(), []string{"web"}, true)
	handler := handlers["web"]
	require.NotNil(t, handler)

	testCases := []struct {
		desc           string
		host           string
		optionsName    string
		expectedStatus int
	}{
		{
			desc:           "same TLS options under different names",
			host:           "alpha.example.com",
			optionsName:    "beta",
			expectedStatus: http.StatusOK,
		},
		{
			desc:           "default and host options with equivalent effective settings",
			host:           "alpha.example.com",
			optionsName:    traefiktls.DefaultTLSConfigName,
			expectedStatus: http.StatusOK,
		},
		{
			desc:           "different effective TLS options",
			host:           "alpha.example.com",
			optionsName:    "strict",
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc:           "same TLS options name",
			host:           "alpha.example.com",
			optionsName:    "alpha",
			expectedStatus: http.StatusOK,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://"+test.host+"/", nil)
			req.TLS = &stdtls.ConnectionState{ServerName: test.host}
			req = req.WithContext(tcp.AddTLSOptionsNameInContext(req.Context(), test.optionsName))

			recorder := httptest.NewRecorder()
			requestdecorator.New(nil).ServeHTTP(recorder, req, handler.ServeHTTP)

			assert.Equal(t, test.expectedStatus, recorder.Code)
		})
	}
}
