package server

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/provider/traefik"
	"github.com/traefik/traefik/v3/pkg/safe"
	"github.com/traefik/traefik/v3/pkg/server/service"
	"github.com/traefik/traefik/v3/pkg/tcp"
	"github.com/traefik/traefik/v3/pkg/tls"
)

func TestCreateRoutersWithEntryPointMiddlewareFromUnloadedProvider(t *testing.T) {
	staticConfig := static.Configuration{
		EntryPoints: map[string]*static.EntryPoint{
			"web": {
				Address: ":80",
			},
			"websecure": {
				Address: ":443",
				HTTP: static.HTTPConfig{
					Middlewares: []string{"hostname@file"},
					Redirections: &static.Redirections{
						EntryPoint: &static.RedirectEntryPoint{
							To:     "web",
							Scheme: "http",
						},
					},
				},
			},
		},
	}

	pool := safe.NewPool(t.Context())
	t.Cleanup(pool.Stop)

	provider := traefik.New(staticConfig)
	messages := make(chan dynamic.Message, 1)
	require.NoError(t, provider.Provide(messages, pool))
	internalConfiguration := (<-messages).Configuration

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, proxyBuilderMock{}, nil, nil)
	tlsManager := tls.NewManager(nil)
	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})

	factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	var buf bytes.Buffer
	previousLogger := log.Logger
	previousContextLogger := zerolog.DefaultContextLogger
	log.Logger = zerolog.New(&buf)
	zerolog.DefaultContextLogger = &log.Logger
	t.Cleanup(func() {
		log.Logger = previousLogger
		zerolog.DefaultContextLogger = previousContextLogger
	})

	partialConfig := Aggregate(dynamic.Configurations{"internal": internalConfiguration}, []string{"web", "websecure"}, false)
	partialRuntimeConfig := runtime.NewConfig(partialConfig)
	factory.CreateRouters(partialRuntimeConfig)

	assert.Falsef(t, hasErrorLogFor(buf.String(), "hostname@file"), "unexpected error log:\n%s", buf.String())
	router := partialRuntimeConfig.Routers["websecure-to-web@internal"]
	require.NotNil(t, router)
	assert.Contains(t, router.Err, `middleware "hostname@file" does not exist`)

	buf.Reset()

	fileConfiguration := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Middlewares: map[string]*dynamic.Middleware{
				"hostname": {
					Headers: &dynamic.Headers{
						CustomRequestHeaders: map[string]string{"X-Hostname": "traefik"},
					},
				},
			},
		},
	}

	completeConfig := Aggregate(dynamic.Configurations{
		"internal": internalConfiguration,
		"file":     fileConfiguration,
	}, []string{"web", "websecure"}, false)
	completeRuntimeConfig := runtime.NewConfig(completeConfig)
	factory.CreateRouters(completeRuntimeConfig)

	assert.Falsef(t, hasErrorLogFor(buf.String(), "hostname@file"), "unexpected error log:\n%s", buf.String())
	router = completeRuntimeConfig.Routers["websecure-to-web@internal"]
	require.NotNil(t, router)
	assert.Empty(t, router.Err)
	assert.Contains(t, router.Middlewares, "hostname@file")

	buf.Reset()

	missingMiddlewareConfig := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Middlewares: map[string]*dynamic.Middleware{
				"other": {
					Headers: &dynamic.Headers{
						CustomRequestHeaders: map[string]string{"X-Other": "traefik"},
					},
				},
			},
		},
	}

	missingConfig := Aggregate(dynamic.Configurations{
		"internal": internalConfiguration,
		"file":     missingMiddlewareConfig,
	}, []string{"web", "websecure"}, false)
	missingRuntimeConfig := runtime.NewConfig(missingConfig)
	factory.CreateRouters(missingRuntimeConfig)

	assert.Truef(t, hasErrorLogFor(buf.String(), "hostname@file"), "expected error log:\n%s", buf.String())
	router = missingRuntimeConfig.Routers["websecure-to-web@internal"]
	require.NotNil(t, router)
	assert.Contains(t, router.Err, `middleware "hostname@file" does not exist`)
}

func hasErrorLogFor(output, substring string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		if strings.Contains(line, `"level":"error"`) && strings.Contains(line, substring) {
			return true
		}
	}

	return false
}
