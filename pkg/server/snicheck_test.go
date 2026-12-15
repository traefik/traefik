package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/server/service"
	"github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
	"github.com/traefik/traefik/v3/pkg/types"
)

// TestSNICheck_differentTLSOptionsNames sends real TLS requests through the entry point,
// where the TLS options used for the handshake are not the ones of the router matching the Host header.
func TestSNICheck_differentTLSOptionsNames(t *testing.T) {
	certPEM, _, err := generate.KeyPair("client.example.com", time.Time{})
	require.NoError(t, err)

	withDefaults := func(opts traefiktls.Options) traefiktls.Options {
		opts.SetDefaults()
		return opts
	}

	caPEM, clientCert := newClientCA(t)
	otherCAPEM, otherClientCert := newClientCA(t)

	mTLS := func(caPEM []byte) traefiktls.Options {
		return withDefaults(traefiktls.Options{ClientAuth: traefiktls.ClientAuth{
			CAFiles:        []types.FileOrContent{types.FileOrContent(caPEM)},
			ClientAuthType: traefiktls.RequireAndVerifyClientCert,
		}})
	}

	testCases := []struct {
		desc           string
		options        map[string]traefiktls.Options
		serverName     string
		clientMaxTLS   uint16
		clientCiphers  []uint16
		clientCert     *tls.Certificate
		expectedStatus int
	}{
		{
			desc: "no SNI, host options with defaults",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{}),
			},
			expectedStatus: http.StatusOK,
		},
		{
			desc: "SNI of another host with identical options",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{}),
				"beta":    withDefaults(traefiktls.Options{}),
			},
			serverName:     "beta.example.com",
			expectedStatus: http.StatusOK,
		},
		{
			desc: "no SNI, default options stricter than host options",
			options: map[string]traefiktls.Options{
				"default": withDefaults(traefiktls.Options{MinVersion: "VersionTLS13"}),
				"alpha":   withDefaults(traefiktls.Options{}),
			},
			expectedStatus: http.StatusOK,
		},
		{
			desc: "no SNI, TLS 1.2 connection to a TLS 1.3 only host",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{MinVersion: "VersionTLS13"}),
			},
			clientMaxTLS:   tls.VersionTLS12,
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "no SNI, cipher suite not allowed by the host",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha": {
					ALPNProtocols: traefiktls.DefaultTLSOptions.ALPNProtocols,
					CipherSuites:  []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
				},
			},
			clientMaxTLS:   tls.VersionTLS12,
			clientCiphers:  []uint16{tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256},
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "no SNI, host requires a client certificate",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha": withDefaults(traefiktls.Options{ClientAuth: traefiktls.ClientAuth{
					CAFiles:        []types.FileOrContent{types.FileOrContent(certPEM)},
					ClientAuthType: traefiktls.RequireAndVerifyClientCert,
				}}),
			},
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "no SNI, host with strict SNI",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{SniStrict: true}),
			},
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "unknown SNI, host with strict SNI",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{SniStrict: true}),
			},
			serverName:     "unknown.example.com",
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "SNI of another host with the same client auth",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   mTLS(caPEM),
				"beta":    mTLS(caPEM),
			},
			serverName:     "beta.example.com",
			clientCert:     &clientCert,
			expectedStatus: http.StatusOK,
		},
		{
			desc: "SNI of another host with other CAs",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   mTLS(caPEM),
				"beta":    mTLS(otherCAPEM),
			},
			serverName:     "beta.example.com",
			clientCert:     &otherClientCert,
			expectedStatus: http.StatusMisdirectedRequest,
		},
		{
			desc: "no SNI, default options with the client auth of the host",
			options: map[string]traefiktls.Options{
				"default": mTLS(caPEM),
				"alpha":   mTLS(caPEM),
			},
			clientCert:     &clientCert,
			expectedStatus: http.StatusOK,
		},
		{
			desc: "SNI of the host",
			options: map[string]traefiktls.Options{
				"default": traefiktls.DefaultTLSOptions,
				"alpha":   withDefaults(traefiktls.Options{MinVersion: "VersionTLS13"}),
			},
			serverName:     "alpha.example.com",
			expectedStatus: http.StatusOK,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			addr := startSNICheckEntryPoint(t, test.options)

			req, err := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
			require.NoError(t, err)
			req.Host = "alpha.example.com"

			clientTLSConfig := &tls.Config{
				InsecureSkipVerify: true,
				ServerName:         test.serverName,
				MaxVersion:         test.clientMaxTLS,
				CipherSuites:       test.clientCiphers,
			}
			if test.clientCert != nil {
				clientTLSConfig.Certificates = []tls.Certificate{*test.clientCert}
			}

			client := &http.Client{
				Transport: &http.Transport{
					ForceAttemptHTTP2: true,
					TLSClientConfig:   clientTLSConfig,
				},
				Timeout: 5 * time.Second,
			}
			t.Cleanup(client.CloseIdleConnections)

			resp, err := client.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			assert.Equal(t, test.serverName, resp.TLS.ServerName)
			assert.Equal(t, test.expectedStatus, resp.StatusCode)
		})
	}
}

// newClientCA returns the PEM of a CA, and a client certificate it signed.
func newClientCA(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "client CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)

	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	clientTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caTemplate, &clientKey.PublicKey, caKey)
	require.NoError(t, err)

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return caPEM, tls.Certificate{Certificate: [][]byte{clientDER}, PrivateKey: clientKey}
}

func startSNICheckEntryPoint(t *testing.T, options map[string]traefiktls.Options) string {
	t.Helper()

	routers := map[string]*dynamic.Router{}
	for name := range options {
		if name == traefiktls.DefaultTLSConfigName {
			continue
		}

		routers[name] = &dynamic.Router{
			EntryPoints: []string{"websecure"},
			Service:     "backend",
			Rule:        "Host(`" + name + ".example.com`)",
			TLS:         &dynamic.RouterTLSConfig{Options: name, ResolvedOptions: name},
		}
	}

	rtConf := runtime.NewConfig(dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers: routers,
			Services: map[string]*dynamic.Service{
				"backend": {LoadBalancer: &dynamic.ServersLoadBalancer{
					Servers: []dynamic.Server{{URL: "http://127.0.0.1"}},
				}},
			},
		},
	})

	staticConfig := static.Configuration{
		EntryPoints: map[string]*static.EntryPoint{"websecure": {}},
	}

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	managerFactory := service.NewManagerFactory(staticConfig, nil, nil, transportManager, proxyBuilderMock{}, nil, nil)

	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, options, nil)

	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})

	factory, err := NewRouterFactory(staticConfig, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	routersTCP, _ := factory.CreateRouters(rtConf)
	for name, router := range rtConf.Routers {
		require.Empty(t, router.Err, name)
	}

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()
	epConfig.LifeCycle.GraceTimeOut = ptypes.Duration(time.Second)

	entryPoint, err := NewTCPEntryPoint(t.Context(), "websecure", &static.EntryPoint{
		Address:          "127.0.0.1:0",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
	}, nil, nil)
	require.NoError(t, err)

	conn, err := startEntrypoint(t, entryPoint, routersTCP["websecure"])
	require.NoError(t, err)
	_ = conn.Close()
	t.Cleanup(func() { entryPoint.Shutdown(t.Context()) })

	return entryPoint.listener.Addr().String()
}
