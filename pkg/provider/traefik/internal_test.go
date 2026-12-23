package traefik

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/static"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"github.com/traefik/traefik/v3/pkg/ping"
	acmeprovider "github.com/traefik/traefik/v3/pkg/provider/acme"
	"github.com/traefik/traefik/v3/pkg/provider/rest"
	"github.com/traefik/traefik/v3/pkg/types"
)

var updateExpected = flag.Bool("update_expected", false, "Update expected files in fixtures")

func Test_createConfiguration(t *testing.T) {
	testCases := []struct {
		desc      string
		staticCfg static.Configuration
	}{
		{
			desc: "full_configuration.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  true,
					Dashboard: true,
					Debug:     true,
				},
				Ping: &ping.Handler{
					EntryPoint:    "test",
					ManualRouting: false,
				},
				Providers: &static.Providers{
					Rest: &rest.Provider{
						Insecure: true,
					},
				},
				Metrics: &otypes.Metrics{
					Prometheus: &otypes.Prometheus{
						EntryPoint:    "test",
						ManualRouting: false,
					},
				},
			},
		},
		{
			desc: "full_configuration_secure.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  false,
					Dashboard: true,
				},
				Ping: &ping.Handler{
					EntryPoint:    "test",
					ManualRouting: true,
				},
				Providers: &static.Providers{
					Rest: &rest.Provider{
						Insecure: false,
					},
				},
				Metrics: &otypes.Metrics{
					Prometheus: &otypes.Prometheus{
						EntryPoint:    "test",
						ManualRouting: true,
					},
				},
			},
		},
		{
			desc: "api_insecure_with_dashboard.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  true,
					Dashboard: true,
				},
			},
		},
		{
			desc: "api_insecure_without_dashboard.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  true,
					Dashboard: false,
				},
			},
		},
		{
			desc: "api_secure_with_dashboard.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  false,
					Dashboard: true,
				},
			},
		},
		{
			desc: "api_secure_without_dashboard.json",
			staticCfg: static.Configuration{
				API: &static.API{
					Insecure:  false,
					Dashboard: false,
				},
			},
		},
		{
			desc: "ping_simple.json",
			staticCfg: static.Configuration{
				Ping: &ping.Handler{
					EntryPoint:    "test",
					ManualRouting: false,
				},
			},
		},
		{
			desc: "ping_custom.json",
			staticCfg: static.Configuration{
				Ping: &ping.Handler{
					EntryPoint:    "test",
					ManualRouting: true,
				},
			},
		},
		{
			desc: "rest_insecure.json",
			staticCfg: static.Configuration{
				Providers: &static.Providers{
					Rest: &rest.Provider{
						Insecure: true,
					},
				},
			},
		},
		{
			desc: "rest_secure.json",
			staticCfg: static.Configuration{
				Providers: &static.Providers{
					Rest: &rest.Provider{
						Insecure: false,
					},
				},
			},
		},
		{
			desc: "prometheus_simple.json",
			staticCfg: static.Configuration{
				Metrics: &otypes.Metrics{
					Prometheus: &otypes.Prometheus{
						EntryPoint:    "test",
						ManualRouting: false,
					},
				},
			},
		},
		{
			desc: "prometheus_custom.json",
			staticCfg: static.Configuration{
				Metrics: &otypes.Metrics{
					Prometheus: &otypes.Prometheus{
						EntryPoint:    "test",
						ManualRouting: true,
					},
				},
			},
		},
		{
			desc: "models.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"websecure": {
						HTTP: static.HTTPConfig{
							Middlewares: []string{"test"},
							TLS: &static.TLSConfig{
								Options:      "opt",
								CertResolver: "le",
								Domains: []types.Domain{
									{Main: "mainA", SANs: []string{"sanA1", "sanA2"}},
									{Main: "mainB", SANs: []string{"sanB1", "sanB2"}},
								},
							},
						},
						Observability: &static.ObservabilityConfig{
							AccessLogs: new(false),
							Tracing:    new(false),
							Metrics:    new(false),
						},
					},
				},
			},
		},
		{
			desc: "redirection.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {
						Address: ":80",
						HTTP: static.HTTPConfig{
							Redirections: &static.Redirections{
								EntryPoint: &static.RedirectEntryPoint{
									To:        "websecure",
									Scheme:    "https",
									Permanent: true,
								},
							},
						},
					},
					"websecure": {
						Address: ":443",
					},
				},
			},
		},
		{
			desc: "redirection_port.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {
						Address: ":80",
						HTTP: static.HTTPConfig{
							Redirections: &static.Redirections{
								EntryPoint: &static.RedirectEntryPoint{
									To:        ":443",
									Scheme:    "https",
									Permanent: true,
								},
							},
						},
					},
					"websecure": {
						Address: ":443",
					},
				},
			},
		},
		{
			desc: "servers_transport.json",
			staticCfg: static.Configuration{
				ServersTransport: &static.ServersTransport{
					CipherSuites:     []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
					MinVersion:       "VersionTLS12",
					MaxVersion:       "VersionTLS13",
					CurvePreferences: []string{"X25519MLKEM768"},
				},
				TCPServersTransport: &static.TCPServersTransport{
					TLS: &static.TLSClientConfig{
						CipherSuites:     []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
						MinVersion:       "VersionTLS12",
						MaxVersion:       "VersionTLS13",
						CurvePreferences: []string{"X25519MLKEM768"},
					},
				},
			},
		},
		{
			desc: "redirection_with_protocol.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {
						Address: ":80",
						HTTP: static.HTTPConfig{
							Redirections: &static.Redirections{
								EntryPoint: &static.RedirectEntryPoint{
									To:        "websecure",
									Scheme:    "https",
									Permanent: true,
								},
							},
						},
					},
					"websecure": {
						Address: ":443/tcp",
					},
				},
			},
		},
		{
			desc: "redirection_with_acme_bypass.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {
						Address:         ":80",
						AllowACMEByPass: true,
						HTTP: static.HTTPConfig{
							Redirections: &static.Redirections{
								EntryPoint: &static.RedirectEntryPoint{
									To:        "websecure",
									Scheme:    "https",
									Permanent: true,
								},
							},
						},
					},
					"websecure": {
						Address: ":443",
					},
				},
			},
		},
		{
			desc: "redirection_without_acme_bypass.json",
			staticCfg: static.Configuration{
				EntryPoints: map[string]*static.EntryPoint{
					"web": {
						Address: ":80",
						HTTP: static.HTTPConfig{
							Redirections: &static.Redirections{
								EntryPoint: &static.RedirectEntryPoint{
									To:        "websecure",
									Scheme:    "https",
									Permanent: true,
								},
							},
						},
					},
					"websecure": {
						Address: ":443",
					},
				},
				CertificatesResolvers: map[string]static.CertificateResolver{
					"default": {
						ACME: &acmeprovider.Configuration{
							HTTPChallenge: &acmeprovider.HTTPChallenge{
								EntryPoint: "web",
							},
						},
					},
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			provider := Provider{staticCfg: test.staticCfg}

			cfg := provider.createConfiguration(t.Context())

			filename := filepath.Join("fixtures", test.desc)

			if *updateExpected {
				newJSON, err := json.MarshalIndent(cfg, "", "  ")
				require.NoError(t, err)

				err = os.WriteFile(filename, newJSON, 0o644)
				require.NoError(t, err)
			}

			expectedJSON, err := os.ReadFile(filename)
			require.NoError(t, err)

			actualJSON, err := json.MarshalIndent(cfg, "", "  ")
			require.NoError(t, err)

			assert.JSONEq(t, string(expectedJSON), string(actualJSON))
		})
	}
}

func Test_createConfiguration_spiffe(t *testing.T) {
	testCases := []struct {
		desc         string
		staticCfg    static.Configuration
		expectedHTTP *dynamic.Spiffe
		expectedTCP  *dynamic.Spiffe
	}{
		{
			desc: "only the HTTP servers transport defines a SPIFFE configuration",
			staticCfg: static.Configuration{
				ServersTransport: &static.ServersTransport{
					Spiffe: &static.Spiffe{
						IDs:         []string{"spiffe://trust.domain/http"},
						TrustDomain: "http.trust.domain",
					},
				},
				TCPServersTransport: &static.TCPServersTransport{
					TLS: &static.TLSClientConfig{},
				},
			},
			expectedHTTP: &dynamic.Spiffe{
				IDs:         []string{"spiffe://trust.domain/http"},
				TrustDomain: "http.trust.domain",
			},
		},
		{
			desc: "only the TCP servers transport defines a SPIFFE configuration",
			staticCfg: static.Configuration{
				ServersTransport: &static.ServersTransport{},
				TCPServersTransport: &static.TCPServersTransport{
					TLS: &static.TLSClientConfig{
						Spiffe: &static.Spiffe{
							IDs:         []string{"spiffe://trust.domain/tcp"},
							TrustDomain: "tcp.trust.domain",
						},
					},
				},
			},
			expectedTCP: &dynamic.Spiffe{
				IDs:         []string{"spiffe://trust.domain/tcp"},
				TrustDomain: "tcp.trust.domain",
			},
		},
		{
			desc: "the HTTP and the TCP servers transports define distinct SPIFFE configurations",
			staticCfg: static.Configuration{
				ServersTransport: &static.ServersTransport{
					Spiffe: &static.Spiffe{
						IDs:         []string{"spiffe://trust.domain/http"},
						TrustDomain: "http.trust.domain",
					},
				},
				TCPServersTransport: &static.TCPServersTransport{
					TLS: &static.TLSClientConfig{
						Spiffe: &static.Spiffe{
							IDs:         []string{"spiffe://trust.domain/tcp"},
							TrustDomain: "tcp.trust.domain",
						},
					},
				},
			},
			expectedHTTP: &dynamic.Spiffe{
				IDs:         []string{"spiffe://trust.domain/http"},
				TrustDomain: "http.trust.domain",
			},
			expectedTCP: &dynamic.Spiffe{
				IDs:         []string{"spiffe://trust.domain/tcp"},
				TrustDomain: "tcp.trust.domain",
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			provider := Provider{staticCfg: test.staticCfg}

			cfg := provider.createConfiguration(t.Context())

			httpServersTransport := cfg.HTTP.ServersTransports["default"]
			require.NotNil(t, httpServersTransport)
			assert.Equal(t, test.expectedHTTP, httpServersTransport.Spiffe)

			tcpServersTransport := cfg.TCP.ServersTransports["default"]
			require.NotNil(t, tcpServersTransport)
			require.NotNil(t, tcpServersTransport.TLS)
			assert.Equal(t, test.expectedTCP, tcpServersTransport.TLS.Spiffe)
		})
	}
}
