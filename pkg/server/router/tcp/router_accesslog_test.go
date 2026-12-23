package tcp

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/tcp/accesslog"
	metricsMiddle "github.com/traefik/traefik/v3/pkg/middlewares/tcp/metrics"
	"github.com/traefik/traefik/v3/pkg/observability/metrics"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"github.com/traefik/traefik/v3/pkg/server/tcpaccesslog"
	traefiktcp "github.com/traefik/traefik/v3/pkg/tcp"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
)

func TestRouter_ServeTCP_unhandledAccessLog(t *testing.T) {
	testCases := []struct {
		desc string
		// setup configures the router, and the server side of the connection.
		setup  func(t *testing.T, router *Router, serverConn net.Conn)
		client func(clientConn net.Conn)
		// remoteAddr replaces the TCP remote address of the connection.
		remoteAddr net.Addr

		expectedErrorType  string
		expectedRouterName string
		expectedServerName string
		expectedTLSMode    string
	}{
		{
			desc: "client closing the connection before sending data",
			client: func(clientConn net.Conn) {
				_ = clientConn.Close()
			},
			expectedErrorType: "connection_closed",
		},
		{
			desc: "client not sending data in time",
			setup: func(t *testing.T, _ *Router, serverConn net.Conn) {
				t.Helper()
				require.NoError(t, serverConn.SetReadDeadline(time.Now().Add(10*time.Millisecond)))
			},
			client:            func(net.Conn) {},
			expectedErrorType: "timeout",
		},
		{
			desc: "no matching router for a non-TLS connection",
			client: func(clientConn net.Conn) {
				_, _ = clientConn.Write([]byte("hello traefik\n"))
				_, _ = io.Copy(io.Discard, clientConn)
			},
			expectedErrorType: "no_matching_router",
			expectedTLSMode:   "none",
		},
		{
			desc: "invalid TLS ClientHello",
			client: func(clientConn net.Conn) {
				// A TLS handshake record header, followed by bytes which are not a ClientHello.
				_, _ = clientConn.Write([]byte{0x16, 0x03, 0x01, 0x00, 0x05, 0xff, 0xff, 0xff, 0xff, 0xff})
				_, _ = io.Copy(io.Discard, clientConn)
			},
			expectedErrorType: "invalid_client_hello",
		},
		{
			desc: "remote address which cannot be split into a host and a port",
			client: func(clientConn net.Conn) {
				_, _ = clientConn.Write([]byte("hello traefik\n"))
				_, _ = io.Copy(io.Discard, clientConn)
			},
			remoteAddr:        &net.UnixAddr{Name: "/run/traefik.sock", Net: "unix"},
			expectedErrorType: "invalid_connection_data",
		},
		{
			desc: "Postgres STARTTLS negotiation without a TLS ClientHello",
			client: func(clientConn net.Conn) {
				_, _ = clientConn.Write(PostgresStartTLSMsg)
				_, _ = io.ReadFull(clientConn, make([]byte, len(PostgresStartTLSReply)))
				_, _ = clientConn.Write([]byte("hello traefik\n"))
				_, _ = io.Copy(io.Discard, clientConn)
			},
			expectedErrorType: "postgres_error",
		},
		{
			desc: "no matching router for a TLS connection",
			client: func(clientConn net.Conn) {
				_ = tls.Client(clientConn, &tls.Config{ServerName: "foo.localhost", InsecureSkipVerify: true}).Handshake()
			},
			expectedErrorType:  "no_matching_router",
			expectedServerName: "foo.localhost",
		},
		{
			desc: "router with invalid TLS options",
			setup: func(t *testing.T, router *Router, _ net.Conn) {
				t.Helper()

				brokenRouter := &brokenTLSRouter{accessLogger: router.accessLogger, entryPointName: "web", tcpRouterName: "router@file"}
				require.NoError(t, router.muxerTCPTLS.AddRoute("HostSNI(`foo.localhost`)", "", 1, "file", brokenRouter))
			},
			client: func(clientConn net.Conn) {
				_ = tls.Client(clientConn, &tls.Config{ServerName: "foo.localhost", InsecureSkipVerify: true}).Handshake()
			},
			expectedErrorType:  "invalid_tls_options",
			expectedRouterName: "router@file",
			expectedServerName: "foo.localhost",
			expectedTLSMode:    "terminated",
		},
		{
			desc: "ACME-TLS/1 challenge without a default TLS config",
			client: func(clientConn net.Conn) {
				_ = tls.Client(clientConn, &tls.Config{
					ServerName:         "foo.localhost",
					NextProtos:         []string{tlsalpn01.ACMETLS1Protocol},
					InsecureSkipVerify: true,
				}).Handshake()
			},
			expectedErrorType:  "invalid_tls_options",
			expectedServerName: "foo.localhost",
			expectedTLSMode:    "terminated",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			router, logFile := newAccessLoggedRouter(t)

			serverConn, clientConn := net.Pipe()
			t.Cleanup(func() {
				_ = serverConn.Close()
				_ = clientConn.Close()
			})

			if test.setup != nil {
				test.setup(t, router, serverConn)
			}

			go test.client(clientConn)

			router.ServeTCP(pipeWriteCloser{Conn: serverConn, start: time.Now(), remoteAddr: test.remoteAddr})

			entries := readAccessLogEntries(t, logFile)
			require.Len(t, entries, 1)

			entry := entries[0]
			assert.Equal(t, "web", entry["traefik.entrypoint.name"])
			assert.Equal(t, test.expectedErrorType, entry["error.type"])

			if test.remoteAddr != nil {
				assert.Equal(t, test.remoteAddr.String(), entry["client.address"])
				assert.NotContains(t, entry, "client.port")
			} else {
				assert.Equal(t, "10.0.0.1", entry["client.address"])
				assert.InDelta(t, 4242, entry["client.port"], 0)
			}
			assert.NotContains(t, entry, "traefik.service.name")
			assert.NotContains(t, entry, "traefik.connection.received_bytes")
			assert.NotContains(t, entry, "traefik.connection.sent_bytes")
			assert.Contains(t, entry, "traefik.connection.duration")

			if test.expectedTLSMode == "" {
				assert.NotContains(t, entry, "traefik.tls.mode")
			} else {
				assert.Equal(t, test.expectedTLSMode, entry["traefik.tls.mode"])
			}

			if test.expectedRouterName == "" {
				assert.NotContains(t, entry, "traefik.router.name")
			} else {
				assert.Equal(t, test.expectedRouterName, entry["traefik.router.name"])
			}

			if test.expectedServerName == "" {
				assert.NotContains(t, entry, "server.address")
			} else {
				assert.Equal(t, test.expectedServerName, entry["server.address"])
			}
		})
	}
}

func TestRouter_ServeTCP_handledConnectionNotLoggedByEntryPoint(t *testing.T) {
	router, logFile := newAccessLoggedRouter(t)

	handler := traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
		_ = conn.Close()
	})
	require.NoError(t, router.muxerTCP.AddRoute("HostSNI(`*`)", "", 1, "file", handler))

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	router.ServeTCP(pipeWriteCloser{Conn: serverConn})

	// The connections handled by a router are logged by the access log middleware of the router.
	assert.Empty(t, readAccessLogEntries(t, logFile))
}

func TestRouter_ServeTCP_passthroughAccessLog(t *testing.T) {
	router, logFile := newAccessLoggedRouter(t)

	handler, err := accesslog.WrapHandler(t.Context(), router.accessLogger, "web", "router@file", "service@file", tcpaccesslog.TLSModePassthrough)(
		traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
			_ = conn.Close()
		}),
	)
	require.NoError(t, err)
	require.NoError(t, router.muxerTCPTLS.AddRoute("HostSNI(`foo.localhost`)", "", 1, "file", handler))

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	go func() {
		_ = tls.Client(clientConn, &tls.Config{ServerName: "foo.localhost", InsecureSkipVerify: true}).Handshake()
	}()

	router.ServeTCP(pipeWriteCloser{Conn: serverConn, start: time.Now()})

	entries := readAccessLogEntries(t, logFile)
	require.Len(t, entries, 1)

	// The TLS handshake is not done by Traefik, so the server name is the one the router read from the ClientHello.
	assert.Equal(t, "router@file", entries[0]["traefik.router.name"])
	assert.Equal(t, "passthrough", entries[0]["traefik.tls.mode"])
	assert.Equal(t, "foo.localhost", entries[0]["server.address"])
	assert.Contains(t, entries[0], "traefik.connection.duration")
}

func TestRouter_ServeTCP_accessLogWithMetrics(t *testing.T) {
	cert, err := generate.DefaultCertificate()
	require.NoError(t, err)

	clientTLSConfig := &tls.Config{ServerName: "foo.localhost", InsecureSkipVerify: true}
	serverTLSConfig := &tls.Config{Certificates: []tls.Certificate{*cert}}

	testCases := []struct {
		desc             string
		tls              *dynamic.RouterTCPTLSConfig
		handshakeTimeout time.Duration

		expectedServerName string
	}{
		{
			desc: "without TLS",
		},
		{
			desc:               "TLS passthrough",
			tls:                &dynamic.RouterTCPTLSConfig{Passthrough: true},
			expectedServerName: "foo.localhost",
		},
		{
			desc:               "TLS terminated",
			tls:                &dynamic.RouterTCPTLSConfig{},
			expectedServerName: "foo.localhost",
		},
		{
			desc:               "TLS terminated with a handshake timeout",
			tls:                &dynamic.RouterTCPTLSConfig{},
			handshakeTimeout:   5 * time.Second,
			expectedServerName: "foo.localhost",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			router, logFile := newAccessLoggedRouter(t)

			next := traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
				_, err := io.ReadFull(conn, make([]byte, 4))
				assert.NoError(t, err)
			})

			// The middlewares are chained in the same order as in the manager.
			registry := tcpRouterMetricsRegistry{Registry: metrics.NewVoidRegistry()}
			handler, err := traefiktcp.NewChain(
				metricsMiddle.RouterMetricsHandler(t.Context(), registry, "web", "router@file", "service@file", test.tls),
				accesslog.WrapHandler(t.Context(), router.accessLogger, "web", "router@file", "service@file", tlsMode(test.tls)),
			).Then(next)
			require.NoError(t, err)

			terminated := test.tls != nil && !test.tls.Passthrough
			if terminated {
				handler = &traefiktcp.TLSHandler{Next: handler, Config: serverTLSConfig, HandshakeTimeout: test.handshakeTimeout}
			}

			muxer := &router.muxerTCP
			if test.tls != nil {
				muxer = &router.muxerTCPTLS
			}
			require.NoError(t, muxer.AddRoute("HostSNI(`*`)", "", 1, "file", handler))

			serverConn, clientConn := net.Pipe()
			t.Cleanup(func() {
				_ = serverConn.Close()
				_ = clientConn.Close()
			})

			go func() {
				if test.tls != nil {
					_, _ = tls.Client(clientConn, clientTLSConfig).Write([]byte("ping"))
					return
				}

				_, _ = clientConn.Write([]byte("ping"))
			}()

			router.ServeTCP(pipeWriteCloser{Conn: serverConn, start: time.Now().Add(-2 * time.Second)})

			entries := readAccessLogEntries(t, logFile)
			require.Len(t, entries, 1)

			entry := entries[0]
			assert.Equal(t, tlsMode(test.tls), entry["traefik.tls.mode"])
			assert.InDelta(t, 2, entry["traefik.connection.duration"], 1)

			if test.expectedServerName == "" {
				assert.NotContains(t, entry, "server.address")
			} else {
				assert.Equal(t, test.expectedServerName, entry["server.address"])
			}

			if terminated {
				assert.Equal(t, "1.3", entry["tls.protocol.version"])
				assert.Contains(t, entry, "tls.cipher")
				assert.Contains(t, entry, "tls.curve")
			} else {
				assert.NotContains(t, entry, "tls.protocol.version")
			}
		})
	}
}

func TestTLSMode(t *testing.T) {
	testCases := []struct {
		desc     string
		tls      *dynamic.RouterTCPTLSConfig
		expected string
	}{
		{
			desc:     "without TLS",
			expected: tcpaccesslog.TLSModeNone,
		},
		{
			desc:     "TLS terminated",
			tls:      &dynamic.RouterTCPTLSConfig{},
			expected: tcpaccesslog.TLSModeTerminated,
		},
		{
			desc:     "TLS passthrough",
			tls:      &dynamic.RouterTCPTLSConfig{Passthrough: true},
			expected: tcpaccesslog.TLSModePassthrough,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.expected, tlsMode(test.tls))
		})
	}
}

func newAccessLoggedRouter(t *testing.T) (*Router, string) {
	t.Helper()

	logFile := filepath.Join(t.TempDir(), "tcp-access.log")

	logger, err := tcpaccesslog.NewLogger(t.Context(), &otypes.TCPAccessLog{FilePath: logFile})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logger.Close()) })

	router, err := NewRouter(nil, "web", logger)
	require.NoError(t, err)

	return router, logFile
}

func readAccessLogEntries(t *testing.T, logFile string) []map[string]any {
	t.Helper()

	file, err := os.Open(logFile)
	require.NoError(t, err)
	defer file.Close()

	var entries []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		entry := make(map[string]any)
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &entry))

		entries = append(entries, entry)
	}
	require.NoError(t, scanner.Err())

	return entries
}

// tcpRouterMetricsRegistry is a registry with the TCP routers metrics enabled.
type tcpRouterMetricsRegistry struct {
	metrics.Registry
}

func (r tcpRouterMetricsRegistry) IsTCPRouterEnabled() bool {
	return true
}

// pipeWriteCloser adds the CloseWrite method required by tcp.WriteCloser to a net.Pipe connection,
// gives it a remote address, as the routing reads the client IP from it,
// and the start time the entry point records when it accepts a connection.
type pipeWriteCloser struct {
	net.Conn

	start time.Time
	// remoteAddr replaces the default TCP remote address when it is set.
	remoteAddr net.Addr
}

func (p pipeWriteCloser) StartTime() time.Time {
	return p.start
}

func (p pipeWriteCloser) CloseWrite() error {
	return p.Close()
}

func (p pipeWriteCloser) RemoteAddr() net.Addr {
	if p.remoteAddr != nil {
		return p.remoteAddr
	}

	return &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 4242}
}
