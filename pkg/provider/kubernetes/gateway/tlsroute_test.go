package gateway

import (
	cryptotls "crypto/tls"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	tcpmiddleware "github.com/traefik/traefik/v3/pkg/server/middleware/tcp"
	tcpRouter "github.com/traefik/traefik/v3/pkg/server/router/tcp"
	tcpService "github.com/traefik/traefik/v3/pkg/server/service/tcp"
	traefiktcp "github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
	"github.com/traefik/traefik/v3/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_hostSNIRule(t *testing.T) {
	testCases := []struct {
		desc             string
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectError      bool
	}{
		{
			desc:             "Empty",
			expectedRule:     `HostSNI("*")`,
			expectedPriority: 0,
		},
		{
			desc:             "Empty hostname",
			hostnames:        []gatev1.Hostname{""},
			expectedRule:     `HostSNI("*")`,
			expectedPriority: 0,
		},
		{
			desc:             "Supported wildcard",
			hostnames:        []gatev1.Hostname{"*.foo"},
			expectedRule:     `HostSNI("**.foo")`,
			expectedPriority: 4,
		},
		{
			desc:             "Some empty hostnames",
			hostnames:        []gatev1.Hostname{"foo", "", "bar"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar")`,
			expectedPriority: 3,
		},
		{
			desc:             "Valid hostname",
			hostnames:        []gatev1.Hostname{"foo"},
			expectedRule:     `HostSNI("foo")`,
			expectedPriority: 3,
		},
		{
			desc:             "Multiple valid hostnames",
			hostnames:        []gatev1.Hostname{"foo", "bar"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar")`,
			expectedPriority: 3,
		},
		{
			desc:             "Multiple valid hostnames with wildcard",
			hostnames:        []gatev1.Hostname{"bar.foo", "foo.foo", "*.foo"},
			expectedRule:     `HostSNI("bar.foo") || HostSNI("foo.foo") || HostSNI("**.foo")`,
			expectedPriority: 7,
		},
		{
			desc:             "Multiple overlapping hostnames",
			hostnames:        []gatev1.Hostname{"foo", "bar", "foo", "baz"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar") || HostSNI("baz")`,
			expectedPriority: 3,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := hostSNIRule(test.hostnames)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func TestLoadMixedRoutes_HTTPSWildcardWithTLSPassthrough(t *testing.T) {
	t.Parallel()

	k8sObjects, gwObjects := readResources(t, []string{"services.yml", "mixed/https_wildcard_with_tls_passthrough.yml"})

	kubeClient := kubefake.NewClientset(k8sObjects...)
	gwClient := newGatewaySimpleClientSet(t, gwObjects...)

	p := &Provider{
		EntryPoints: map[string]Entrypoint{
			"websecure": {Address: ":9443"},
		},
	}
	client := NewClient(p, kubeClient, gwClient)
	p.k8sClient = client

	eventCh, err := client.WatchAll(t.Context(), nil, make(chan struct{}))
	require.NoError(t, err)
	<-eventCh

	dynConf, _, err := p.BuildConfiguration(t.Context())
	require.NoError(t, err)

	// Verify Gateway API generated the wildcard HTTPS listener parent router and the three passthrough TLSRoute routers.
	var foundWildcardListener bool
	for _, r := range dynConf.HTTP.Routers {
		if len(r.ParentRefs) == 0 && r.Rule == `Host("**.example.com")` && r.TLS != nil {
			foundWildcardListener = true
			break
		}
	}
	require.True(t, foundWildcardListener, "expected wildcard HTTPS listener parent router for *.example.com")

	tcpRules := map[string]bool{}
	for name, r := range dynConf.TCP.Routers {
		if name == "deny-unknown-host" {
			continue
		}
		require.NotNil(t, r.TLS)
		assert.True(t, r.TLS.Passthrough)
		assert.Equal(t, []string{"websecure"}, r.EntryPoints)
		tcpRules[r.Rule] = true
	}
	assert.True(t, tcpRules[`HostSNI("agent.example.com")`], "expected exact TLSRoute rule for agent.example.com")
	assert.True(t, tcpRules[`HostSNI("something.example.com")`], "expected exact TLSRoute rule for something.example.com")
	assert.True(t, tcpRules[`HostSNI("**.sub.example.com")`], "expected double-wildcard TLSRoute rule for *.sub.example.com")

	// Wire the exact dynamic configuration emitted by the Gateway API provider into a real TCP/HTTPS router
	// and verify that TLSRoute passthrough connections are not shadowed by the wildcard HTTPS listener.
	wildcardCertPEM, wildcardKeyPEM, err := generate.KeyPair("*.example.com", time.Time{})
	require.NoError(t, err)

	backendCertPEM, backendKeyPEM, err := generate.KeyPair("backend.example.com", time.Time{})
	require.NoError(t, err)

	backendCert, err := cryptotls.X509KeyPair(backendCertPEM, backendKeyPEM)
	require.NoError(t, err)

	backendListener, err := cryptotls.Listen("tcp", "127.0.0.1:0", &cryptotls.Config{
		Certificates: []cryptotls.Certificate{backendCert},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = backendListener.Close() })

	go func() {
		for {
			conn, err := backendListener.Accept()
			if err != nil {
				return
			}

			go func(c net.Conn) {
				defer c.Close()
				if tlsConn, ok := c.(*cryptotls.Conn); ok {
					if err := tlsConn.Handshake(); err != nil {
						return
					}
				}
				_, _ = fmt.Fprint(c, "PASSTHROUGH")
			}(conn)
		}
	}()

	// Point generated TCP backend load balancers at the local TLS passthrough backend listener.
	for _, svc := range dynConf.TCP.Services {
		if svc.LoadBalancer != nil && len(svc.LoadBalancer.Servers) > 0 {
			svc.LoadBalancer.Servers = []dynamic.TCPServer{{Address: backendListener.Addr().String()}}
		}
	}

	// Simulate Traefik's aggregator resolving TLS options on root HTTPS routers.
	for _, r := range dynConf.HTTP.Routers {
		if r.TLS != nil && r.TLS.ResolvedOptions == "" {
			r.TLS.ResolvedOptions = r.TLS.Options
			if r.TLS.ResolvedOptions == "" {
				r.TLS.ResolvedOptions = traefiktls.DefaultTLSConfigName
			}
		}
	}

	rtConf := runtime.NewConfig(*dynConf)

	dialerManager := traefiktcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
	serviceManager := tcpService.NewManager(rtConf, dialerManager)

	tlsOptions := map[string]traefiktls.Options{
		traefiktls.DefaultTLSConfigName: {},
	}
	for name, opts := range dynConf.TLS.Options {
		tlsOptions[name] = opts
	}

	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(
		t.Context(),
		map[string]traefiktls.Store{
			traefiktls.DefaultTLSStoreName: {},
		},
		tlsOptions,
		[]*traefiktls.CertAndStores{{
			CertFile: types.FileOrContent(wildcardCertPEM),
			KeyFile:  types.FileOrContent(wildcardKeyPEM),
			Stores:   []string{traefiktls.DefaultTLSStoreName},
		}},
	)

	middlewaresBuilder := tcpmiddleware.NewBuilder(rtConf.TCPMiddlewares)
	routerManager := tcpRouter.NewManager(rtConf, serviceManager, middlewaresBuilder, nil, nil, tlsManager, nil, nil)

	handlers := routerManager.BuildHandlers(t.Context(), []string{"websecure"})
	router, ok := handlers["websecure"]
	require.True(t, ok, "expected websecure entryPoint router")

	router.SetHTTPSForwarder(traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
		defer conn.Close()
		_, _ = fmt.Fprint(conn, "HTTPS")
	}))

	epListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = epListener.Close() })

	go func() {
		for {
			conn, err := epListener.Accept()
			if err != nil {
				return
			}
			go router.ServeTCP(conn.(*net.TCPConn))
		}
	}()

	probes := []struct {
		desc        string
		serverName  string
		alpn        []string
		wantTarget  string
		wantDNSName string
	}{
		{
			desc:        "exact TLS listener + TLSRoute passthrough reaches backend with h2 ALPN",
			serverName:  "agent.example.com",
			alpn:        []string{"h2"},
			wantTarget:  "PASSTHROUGH",
			wantDNSName: "backend.example.com",
		},
		{
			desc:        "catch-all TLS listener + exact TLSRoute passthrough reaches backend",
			serverName:  "something.example.com",
			alpn:        []string{"h2"},
			wantTarget:  "PASSTHROUGH",
			wantDNSName: "backend.example.com",
		},
		{
			desc:        "catch-all TLS listener + narrower wildcard TLSRoute passthrough reaches backend",
			serverName:  "a.sub.example.com",
			wantTarget:  "PASSTHROUGH",
			wantDNSName: "backend.example.com",
		},
		{
			desc:        "HTTPRoute host on wildcard HTTPS listener terminates with wildcard cert (with ALPN)",
			serverName:  "app.example.com",
			alpn:        []string{"h2"},
			wantTarget:  "HTTPS",
			wantDNSName: "*.example.com",
		},
		{
			desc:        "HTTPRoute host on wildcard HTTPS listener terminates with wildcard cert (without ALPN)",
			serverName:  "app.example.com",
			wantTarget:  "HTTPS",
			wantDNSName: "*.example.com",
		},
		{
			desc:        "unmatched wildcard subdomain without ALPN still reaches HTTPS listener instead of deny-unknown-host",
			serverName:  "unknown.example.com",
			wantTarget:  "HTTPS",
			wantDNSName: "*.example.com",
		},
	}

	for _, probe := range probes {
		t.Run(probe.desc, func(t *testing.T) {
			tlsConn, err := cryptotls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", epListener.Addr().String(), &cryptotls.Config{
				InsecureSkipVerify: true, //nolint:gosec
				ServerName:         probe.serverName,
				NextProtos:         probe.alpn,
			})
			require.NoError(t, err)
			defer tlsConn.Close()

			require.NotEmpty(t, tlsConn.ConnectionState().PeerCertificates)
			assert.Equal(t, []string{probe.wantDNSName}, tlsConn.ConnectionState().PeerCertificates[0].DNSNames)

			require.NoError(t, tlsConn.SetReadDeadline(time.Now().Add(2*time.Second)))
			body, err := io.ReadAll(tlsConn)
			require.NoError(t, err)
			assert.Equal(t, probe.wantTarget, string(body))
		})
	}
}
