package tcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	tcpmiddleware "github.com/traefik/traefik/v3/pkg/server/middleware/tcp"
	"github.com/traefik/traefik/v3/pkg/server/service/tcp"
	traefiktcp "github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
	"github.com/traefik/traefik/v3/pkg/types"
)

// Test_Routing aims to settle the behavior between routers of different types on the same TCP entryPoint.
// It has been introduced as a regression test following a fix on the v2.7 TCP Muxer.
//
// The routing precedence is roughly as follows:
// - TCP over HTTP
// - HTTPS over TCP-TLS
//
// Discrepancies for server sending first bytes support:
// - On v2.6, it is possible as long as you have one and only one TCP Non-TLS HostSNI(`*`) router (so called CatchAllNoTLS) defined.
// - On v2.7, it is possible as long as you have zero TLS/HTTPS router defined.
//
// Discrepancies in routing precedence between TCP and HTTP routers:
// - TCP HostSNI(`*`) and HTTP Host(`foobar`)
//   - On v2.6 and v2.7, the TCP one takes precedence.
//
// - TCP ClientIP(`[::]`) and HTTP Host(`foobar`)
//   - On v2.6, ClientIP matcher doesn't exist.
//   - On v2.7, the TCP one takes precedence.
//
// Routing precedence between TCP-TLS and HTTPS routers (considering a request/connection with the servername "foobar"):
// - TCP-TLS HostSNI(`*`) and HTTPS Host(`foobar`)
//   - On v2.6 and v2.7, the HTTPS one takes precedence.
//
// - TCP-TLS HostSNI(`foobar`) and HTTPS Host(`foobar`)
//   - On v2.6 and v2.7, the HTTPS one takes precedence (overriding the TCP-TLS one in v2.6).
//
// - TCP-TLS HostSNI(`*`) and HTTPS PathPrefix(`/`)
//   - On v2.6 and v2.7, the HTTPS one takes precedence (overriding the TCP-TLS one in v2.6).
//
// - TCP-TLS HostSNI(`foobar`) and HTTPS PathPrefix(`/`)
//   - On v2.6 and v2.7, the TCP-TLS one takes precedence.
func Test_Routing(t *testing.T) {
	// This listener simulates the backend service.
	// It is capable of switching into server first communication mode,
	// if the client takes to long to send the first bytes.
	tcpBackendListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	// This allows the closing of the TCP backend listener to happen last.
	t.Cleanup(func() {
		tcpBackendListener.Close()
	})

	go func() {
		for {
			conn, err := tcpBackendListener.Accept()
			if err != nil {
				if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Temporary() {
					continue
				}

				if urlErr, ok := errors.AsType[*url.Error](err); ok && urlErr.Temporary() {
					continue
				}

				return
			}

			err = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			if err != nil {
				return
			}

			buf := make([]byte, 100)
			_, err = conn.Read(buf)

			if err == nil {
				_, err = fmt.Fprint(conn, "TCP-CLIENT-FIRST")
				require.NoError(t, err)
			} else if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Timeout() {
				_, err = fmt.Fprint(conn, "TCP-SERVER-FIRST")
				require.NoError(t, err)
			}

			err = conn.Close()
			require.NoError(t, err)
		}
	}()

	// Configuration defining the TCP backend service, used by TCP routers later.
	conf := &runtime.Configuration{
		TCPServices: map[string]*runtime.TCPServiceInfo{
			"tcp": {
				TCPService: &dynamic.TCPService{
					LoadBalancer: &dynamic.TCPServersLoadBalancer{
						Servers: []dynamic.TCPServer{
							{
								Address: tcpBackendListener.Addr().String(),
							},
						},
					},
				},
			},
		},
	}

	dialerManager := traefiktcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
	serviceManager := tcp.NewManager(conf, dialerManager)

	certPEM, keyPEM, err := generate.KeyPair("foo.bar", time.Time{})
	require.NoError(t, err)

	// Creates the tlsManager and defines the TLS 1.0 and 1.2 TLSOptions.
	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(
		t.Context(),
		map[string]traefiktls.Store{
			tlsalpn01.ACMETLS1Protocol: {},
		},
		map[string]traefiktls.Options{
			"default": {
				MinVersion: "VersionTLS10",
				MaxVersion: "VersionTLS10",
			},
			"tls10": {
				MinVersion: "VersionTLS10",
				MaxVersion: "VersionTLS10",
			},
			"tls12": {
				MinVersion: "VersionTLS12",
				MaxVersion: "VersionTLS12",
			},
		},
		[]*traefiktls.CertAndStores{{
			CertFile: types.FileOrContent(certPEM), KeyFile: types.FileOrContent(keyPEM),
			Stores: []string{tlsalpn01.ACMETLS1Protocol},
		}})

	middlewaresBuilder := tcpmiddleware.NewBuilder(conf.TCPMiddlewares)

	manager := NewManager(conf, serviceManager, middlewaresBuilder,
		nil, nil, tlsManager, nil, nil)

	type checkCase struct {
		checkRouter

		desc          string
		expectedError string
		timeout       time.Duration
	}

	testCases := []struct {
		desc                    string
		routers                 []applyRouter
		checks                  []checkCase
		allowACMETLSPassthrough bool
	}{
		{
			desc:    "No routers",
			routers: []applyRouter{},
			checks: []checkCase{
				{
					desc:        "ACME TLS Challenge",
					checkRouter: checkACMETLS,
				},
				{
					desc:          "TCP with client sending first bytes should fail",
					checkRouter:   checkTCPClientFirst,
					expectedError: "i/o timeout",
				},
				{
					desc:          "TCP with server sending first bytes should fail",
					checkRouter:   checkTCPServerFirst,
					expectedError: "i/o timeout",
				},
				{
					desc:        "HTTP request should be handled by HTTP service (404)",
					checkRouter: checkHTTP,
				},
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "i/o timeout",
				},
				{
					desc:        "TCP TLS 1.2 connection should fail",
					checkRouter: checkTCPTLS12,
					// The HTTPS forwarder catches the connection with the TLS 1.0 config,
					// because no matching routes are defined with the custom TLS Config.
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.0 request should be handled by HTTPS (HTTPS forwarder with tls 1.0 config) (404)",
					checkRouter: checkHTTPSTLS10,
				},
				{
					desc:          "HTTPS TLS 1.2 request should fail",
					checkRouter:   checkHTTPSTLS12,
					expectedError: "wrong TLS version",
				},
			},
		},
		{
			desc:    "TCP TLS passthrough does not catch ACME TLS",
			routers: []applyRouter{routerTCPTLSCatchAllPassthrough},
			checks: []checkCase{
				{
					desc:        "ACME TLS Challenge",
					checkRouter: checkACMETLS,
				},
			},
		},
		{
			desc:                    "TCP TLS passthrough catches ACME TLS",
			allowACMETLSPassthrough: true,
			routers:                 []applyRouter{routerTCPTLSCatchAllPassthrough},
			checks: []checkCase{
				{
					desc:          "ACME TLS Challenge",
					checkRouter:   checkACMETLS,
					expectedError: "tls: first record does not look like a TLS handshake",
				},
			},
		},
		{
			desc:    "Single TCP CatchAll router",
			routers: []applyRouter{routerTCPCatchAll},
			checks: []checkCase{
				{
					desc:        "TCP with client sending first bytes should be handled by TCP service",
					checkRouter: checkTCPClientFirst,
				},
				{
					desc:        "TCP with server sending first bytes should be handled by TCP service",
					checkRouter: checkTCPServerFirst,
				},
			},
		},
		{
			desc:    "Single HTTP router",
			routers: []applyRouter{routerHTTP},
			checks: []checkCase{
				{
					desc:        "HTTP request should be handled by HTTP service",
					checkRouter: checkHTTP,
				},
			},
		},
		{
			desc:    "Single TCP TLS router",
			routers: []applyRouter{routerTCPTLS},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should be handled by TCP service",
					checkRouter: checkTCPTLS12,
				},
			},
		},
		{
			desc:    "Single TCP TLS CatchAll router",
			routers: []applyRouter{routerTCPTLSCatchAll},
			checks: []checkCase{
				{
					desc:        "TCP TLS 1.0 connection should be handled by TCP service",
					checkRouter: checkTCPTLS10,
				},
				{
					desc:          "TCP TLS 1.2 connection should fail",
					checkRouter:   checkTCPTLS12,
					expectedError: "wrong TLS version",
				},
			},
		},
		{
			desc:    "Single HTTPS router",
			routers: []applyRouter{routerHTTPS},
			checks: []checkCase{
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
			},
		},
		{
			desc:    "Single HTTPS PathPrefix router",
			routers: []applyRouter{routerHTTPSPathPrefix},
			checks: []checkCase{
				{
					desc:        "HTTPS TLS 1.0 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS10,
				},
				{
					desc:          "HTTPS TLS 1.2 request should fail",
					checkRouter:   checkHTTPSTLS12,
					expectedError: "wrong TLS version",
				},
			},
		},
		{
			desc:    "TCP CatchAll router && HTTP router",
			routers: []applyRouter{routerTCPCatchAll, routerHTTP},
			checks: []checkCase{
				{
					desc:        "TCP client sending first bytes should be handled by TCP service",
					checkRouter: checkTCPClientFirst,
				},
				{
					desc:        "TCP server sending first bytes should be handled by TCP service",
					checkRouter: checkTCPServerFirst,
				},
				{
					desc:          "HTTP request should fail, because handled by TCP service",
					checkRouter:   checkHTTP,
					expectedError: "malformed HTTP response",
				},
			},
		},
		{
			desc:    "TCP TLS CatchAll router && HTTP router",
			routers: []applyRouter{routerTCPTLS, routerHTTP},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should be handled by TCP service",
					checkRouter: checkTCPTLS12,
				},
				{
					desc:        "HTTP request should be handled by HTTP service",
					checkRouter: checkHTTP,
				},
			},
		},
		{
			desc:    "TCP CatchAll router && HTTPS router",
			routers: []applyRouter{routerTCPCatchAll, routerHTTPS},
			checks: []checkCase{
				{
					desc:        "TCP client sending first bytes should be handled by TCP service",
					checkRouter: checkTCPClientFirst,
				},
				{
					desc:          "TCP server sending first bytes should timeout on clientHello",
					checkRouter:   checkTCPServerFirst,
					expectedError: "i/o timeout",
				},
				{
					desc:          "HTTP request should fail, because handled by TCP service",
					checkRouter:   checkHTTP,
					expectedError: "malformed HTTP response",
				},
				{
					desc:          "HTTPS TLS 1.0 request should be handled by HTTPS service",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
			},
		},
		{
			// We show that a not CatchAll HTTPS router takes priority over a TCP-TLS router.
			desc:    "TCP TLS router && HTTPS router",
			routers: []applyRouter{routerTCPTLS, routerHTTPS},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should fail",
					checkRouter: checkTCPTLS12,
					// The connection is handled by the HTTPS router,
					// which has the correct TLS config,
					// but the HTTP server is detecting a malformed request which ends with a timeout.
					expectedError: "i/o timeout",
				},
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
			},
		},
		{
			// We show that a not CatchAll HTTPS router takes priority over a CatchAll TCP-TLS router.
			desc:    "TCP TLS CatchAll router && HTTPS router",
			routers: []applyRouter{routerTCPCatchAll, routerHTTPS},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should fail",
					checkRouter: checkTCPTLS12,
					// The connection is handled by the HTTPS router,
					// which has the correct TLS config,
					// but the HTTP server is detecting a malformed request which ends with a timeout.
					expectedError: "i/o timeout",
				},
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
			},
		},
		{
			// We show that TCP-TLS router (not CatchAll) takes priority over non-Host rule HTTPS router (CatchAll).
			desc:    "TCP TLS router && HTTPS Path prefix router",
			routers: []applyRouter{routerTCPTLS, routerHTTPSPathPrefix},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should be handled by TCP service",
					checkRouter: checkTCPTLS12,
				},
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "malformed HTTP response",
				},
				{
					desc:          "HTTPS TLS 1.2 should fail",
					checkRouter:   checkHTTPSTLS12,
					expectedError: "malformed HTTP response",
				},
			},
		},
		{
			desc:    "TCP TLS router && TCP TLS CatchAll router",
			routers: []applyRouter{routerTCPTLS, routerTCPTLSCatchAll},
			checks: []checkCase{
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should be handled by TCP service",
					checkRouter: checkTCPTLS12,
				},
			},
		},
		{
			desc:    "HTTPS router && HTTPS CatchAll router",
			routers: []applyRouter{routerHTTPS, routerHTTPSPathPrefix},
			checks: []checkCase{
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
			},
		},
		{
			desc:    "All routers, all checks",
			routers: []applyRouter{routerTCPCatchAll, routerHTTP, routerHTTPS, routerTCPTLS, routerTCPTLSCatchAll},
			checks: []checkCase{
				{
					desc:        "TCP client sending first bytes should be handled by TCP service",
					checkRouter: checkTCPClientFirst,
				},
				{
					desc:          "TCP server sending first bytes should timeout on clientHello",
					checkRouter:   checkTCPServerFirst,
					expectedError: "i/o timeout",
				},
				{
					desc:          "HTTP request should fail, because handled by TCP service",
					checkRouter:   checkHTTP,
					expectedError: "malformed HTTP response",
				},
				{
					desc:          "HTTPS TLS 1.0 request should fail",
					checkRouter:   checkHTTPSTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "HTTPS TLS 1.2 request should be handled by HTTPS service",
					checkRouter: checkHTTPSTLS12,
				},
				{
					desc:          "TCP TLS 1.0 connection should fail",
					checkRouter:   checkTCPTLS10,
					expectedError: "wrong TLS version",
				},
				{
					desc:        "TCP TLS 1.2 connection should fail",
					checkRouter: checkTCPTLS12,
					// The connection is handled by the HTTPS router,
					// witch have the correct TLS config,
					// but the HTTP server is detecting a malformed request which ends with a timeout.
					expectedError: "i/o timeout",
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			dynConf := &runtime.Configuration{
				Routers:    map[string]*runtime.RouterInfo{},
				TCPRouters: map[string]*runtime.TCPRouterInfo{},
			}

			for _, router := range test.routers {
				router(dynConf)
			}

			router, err := manager.buildEntryPointHandler(t.Context(), "web", dynConf.TCPRouters, dynConf.Routers, nil, nil)
			require.NoError(t, err)

			if test.allowACMETLSPassthrough {
				router.EnableACMETLSPassthrough()
			}

			epListener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)

			// serverHTTP handler returns only the "HTTP" value as body for further checks.
			serverHTTP := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, err = fmt.Fprint(w, "HTTP")
					require.NoError(t, err)
				}),
			}

			stoppedHTTP := make(chan struct{})
			forwarder := newHTTPForwarder(epListener)
			go func() {
				defer close(stoppedHTTP)
				_ = serverHTTP.Serve(forwarder)
			}()

			router.SetHTTPForwarder(forwarder)

			// serverHTTPS handler returns only the "HTTPS" value as body for further checks.
			serverHTTPS := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, err = fmt.Fprint(w, "HTTPS")
					require.NoError(t, err)
				}),

				ConnContext: func(ctx context.Context, c net.Conn) context.Context {
					if tlsConn, ok := c.(*tls.Conn); ok {
						if tlsConnWithOptionsName, ok := tlsConn.NetConn().(traefiktcp.TLSConn); ok {
							return traefiktcp.AddTLSOptionsNameInContext(ctx, tlsConnWithOptionsName.TLSOptionsName)
						}
					}

					return ctx
				},
			}

			stoppedHTTPS := make(chan struct{})
			httpsForwarder := newHTTPForwarder(epListener)
			go func() {
				defer close(stoppedHTTPS)
				_ = serverHTTPS.Serve(httpsForwarder)
			}()

			// The HTTPS forwarder will be added as tcp.TLSHandler (to handle TLS).
			router.SetHTTPSForwarder(httpsForwarder)

			stoppedTCP := make(chan struct{})
			go func() {
				defer close(stoppedTCP)
				for {
					conn, err := epListener.Accept()
					if err != nil {
						return
					}

					tcpConn, ok := conn.(*net.TCPConn)
					if !ok {
						t.Error("not a write closer")
					}

					router.ServeTCP(tcpConn)
				}
			}()

			for _, check := range test.checks {
				timeout := 2 * time.Second
				if check.timeout > 0 {
					timeout = check.timeout
				}

				err := check.checkRouter(epListener.Addr().String(), timeout)

				if check.expectedError != "" {
					require.Error(t, err, check.desc)
					assert.Contains(t, err.Error(), check.expectedError, check.desc)
					continue
				}

				assert.NoError(t, err, check.desc)
			}

			epListener.Close()

			<-stoppedTCP

			serverHTTP.Close()
			serverHTTPS.Close()

			<-stoppedHTTP
			<-stoppedHTTPS
		})
	}
}

func Test_Router_acmeTLSALPNHandlerTimeout(t *testing.T) {
	router, err := NewRouter(nil)
	require.NoError(t, err)

	router.httpsTLSConfig = &tls.Config{}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	acceptCh := make(chan struct{}, 1)
	go func() {
		close(acceptCh)

		conn, err := listener.Accept()
		require.NoError(t, err)

		defer listener.Close()

		router.acmeTLSALPNHandler().
			ServeTCP(conn.(*net.TCPConn))
	}()

	<-acceptCh

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), 2*time.Second)
	require.NoError(t, err)

	// This is a minimal truncated Client Hello message
	// to simulate a hanging connection during TLS handshake.
	clientHello := []byte{
		// TLS Record Header
		0x16,       // Content Type: Handshake
		0x03, 0x01, // Version: TLS 1.0 (for compatibility)
		0x00, 0x50, // Length: 80 bytes
	}

	_, err = conn.Write(clientHello)
	require.NoError(t, err)

	errCh := make(chan error, 1)
	go func() {
		// This will return an EOF as the acmeTLSALPNHandler will close the connection
		// after a timeout during the TLS handshake.
		b := make([]byte, 256)
		_, err = conn.Read(b)

		errCh <- err
	}()

	select {
	case err := <-errCh:
		assert.ErrorIs(t, err, io.EOF)

	case <-time.After(3 * time.Second):
		t.Fatal("Error: Timeout waiting for acmeTLSALPNHandler to close the connection")
	}
}

// Test_clientHelloInfo_oversizedRecordLength verifies that clientHelloInfo
// does not block or allocate excessive memory when a client sends a TLS
// record header with a maliciously large record length (up to 0xFFFF).
//
// Without the fix, clientHelloInfo allocates a ~65KB bufio.Reader and blocks
// on Peek(65540), waiting for bytes that never arrive (until readTimeout).
// With the fix, records exceeding the TLS maximum plaintext size (16384)
// are rejected immediately.
func Test_clientHelloInfo_oversizedRecordLength(t *testing.T) {
	testCases := []struct {
		desc   string
		recLen uint16
	}{
		{
			desc:   "max uint16 record length (0xFFFF)",
			recLen: 0xFFFF,
		},
		{
			desc:   "just above TLS maximum (18433)",
			recLen: 18433,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			serverConn, clientConn := net.Pipe()
			defer serverConn.Close()
			defer clientConn.Close()

			type result struct {
				hello *clientHello
				err   error
			}
			resultCh := make(chan result, 1)

			go func() {
				pConn := &peekConn{reader: bufio.NewReader(serverConn)}
				hello, err := clientHelloInfo(pConn)
				resultCh <- result{hello, err}
			}()

			// Send a TLS record header with an oversized record length.
			// Only the 5-byte header is sent; the client then stalls.
			hdr := []byte{
				0x16,       // Content Type: Handshake
				0x03, 0x03, // Version: TLS 1.2
				byte(test.recLen >> 8),   // Length high byte
				byte(test.recLen & 0xFF), // Length low byte
			}
			_, err := clientConn.Write(hdr)
			require.NoError(t, err)

			// Without the fix, clientHelloInfo blocks on Peek(recLen+5)
			// since only 5 bytes are available. The test would time out.
			// With the fix, it returns immediately.
			select {
			case r := <-resultCh:
				require.Error(t, r.err)
			case <-time.After(5 * time.Second):
				t.Fatal("clientHelloInfo blocked on oversized TLS record length — recLen is not capped")
			}
		})
	}
}

// Test_clientHelloInfo_tlsRecordFragmentation documents a known limitation:
// clientHelloInfo only reads a single TLS record. When a ClientHello handshake
// message is split across multiple TLS records (RFC 5246 §6.2.1), the SNI cannot
// be extracted, leaving serverName empty and allowing SNI-based routing to be bypassed.
func Test_clientHelloInfo_tlsRecordFragmentation(t *testing.T) {
	serverName := "foo.example.com"
	record := buildClientHelloRecord(t, serverName)

	const hdrLen = 5
	payload := record[hdrLen:]

	ver1, ver2 := record[1], record[2]

	var recordsData bytes.Buffer
	for _, part := range [][]byte{payload[:len(serverName)/2], payload[len(serverName)/2:]} {
		recordsData.WriteByte(0x16)
		recordsData.WriteByte(ver1)
		recordsData.WriteByte(ver2)
		recordsData.WriteByte(byte(len(part) >> 8))
		recordsData.WriteByte(byte(len(part)))
		recordsData.Write(part)
	}

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	type result struct {
		hello *clientHello
		err   error
	}
	resultCh := make(chan result, 1)

	go func() {
		pConn := &peekConn{reader: bufio.NewReader(serverConn)}
		hello, err := clientHelloInfo(pConn)
		resultCh <- result{hello, err}
	}()

	_, err := clientConn.Write(recordsData.Bytes())
	require.NoError(t, err)
	_ = clientConn.Close()

	select {
	case r := <-resultCh:
		require.NoError(t, r.err)
		require.NotNil(t, r.hello)
		assert.True(t, r.hello.isTLS)
		assert.Equal(t, serverName, r.hello.serverName)
	case <-time.After(5 * time.Second):
		t.Fatal("clientHelloInfo blocked")
	}
}

func TestPostgresTLSTermination(t *testing.T) {
	certPEM, keyPEM, err := generate.KeyPair("test.localhost", time.Time{})
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	tlsConf := &tls.Config{
		Certificates: []tls.Certificate{cert},
	}

	router, err := NewRouter(nil)
	require.NoError(t, err)

	// Register a TCPTLS route (TLS termination, not passthrough) with a TLSHandler.
	// The TLSHandler wraps the actual handler, performing the TLS handshake.
	err = router.muxerTCPTLS.AddRoute("HostSNI(`test.localhost`)", "", 0, "", &traefiktcp.TLSHandler{
		Config: tlsConf,
		Next: traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
			_, _ = conn.Write([]byte("OK"))
			_ = conn.Close()
		}),
	})
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		require.NoError(t, err)

		tcpConn := conn.(*net.TCPConn)
		router.ServeTCP(tcpConn)
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = clientConn.Close() })

	// Step 1: Client sends PostgresStartTLSMsg (SSLRequest).
	_, err = clientConn.Write(PostgresStartTLSMsg)
	require.NoError(t, err)

	// Step 2: Client receives PostgresStartTLSReply ('S').
	reply := make([]byte, 1)
	_, err = io.ReadFull(clientConn, reply)
	require.NoError(t, err)
	require.Equal(t, PostgresStartTLSReply, reply)

	// Step 3: Client performs TLS handshake.
	tlsClient := tls.Client(clientConn, &tls.Config{
		ServerName:         "test.localhost",
		InsecureSkipVerify: true,
	})
	require.NoError(t, tlsClient.Handshake())
	t.Cleanup(func() { _ = tlsClient.Close() })

	// Step 4: Read the response from the handler through the TLS connection.
	buf := make([]byte, 256)
	n, err := tlsClient.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "OK", string(buf[:n]))
}

func TestPostgresTLSPassthrough(t *testing.T) {
	certPEM, keyPEM, err := generate.KeyPair("test.localhost", time.Time{})
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	tlsConf := &tls.Config{
		Certificates: []tls.Certificate{cert},
	}

	router, err := NewRouter(nil)
	require.NoError(t, err)

	// Register a TCPTLS route (TLS passthrough) with a tcp.Handler.
	err = router.muxerTCPTLS.AddRoute("HostSNI(`test.localhost`)", "", 0, "", traefiktcp.HandlerFunc(func(conn traefiktcp.WriteCloser) {
		// First we should receive the PostgresStartTLSMsg.
		buf := make([]byte, len(PostgresStartTLSMsg))
		_, err := conn.Read(buf)
		require.NoError(t, err)
		assert.Equal(t, PostgresStartTLSMsg, buf)

		// Next we should answer with the PostgresStartTLSReply.
		_, err = conn.Write(PostgresStartTLSReply)
		require.NoError(t, err)

		// Then we should do the TLS handshake.
		tlsConn := tls.Server(conn, tlsConf)
		require.NoError(t, tlsConn.Handshake())

		// Finally we write the response through the TLS connection.
		_, err = tlsConn.Write([]byte("OK"))
		require.NoError(t, err)
	}))
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		require.NoError(t, err)

		tcpConn := conn.(*net.TCPConn)
		router.ServeTCP(tcpConn)
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = clientConn.Close() })

	// Step 1: Client sends PostgresStartTLSMsg (SSLRequest).
	_, err = clientConn.Write(PostgresStartTLSMsg)
	require.NoError(t, err)

	// Step 2: Client receives PostgresStartTLSReply ('S').
	reply := make([]byte, 1)
	_, err = io.ReadFull(clientConn, reply)
	require.NoError(t, err)
	require.Equal(t, PostgresStartTLSReply, reply)

	// Step 3: Client performs TLS handshake.
	tlsClient := tls.Client(clientConn, &tls.Config{
		ServerName:         "test.localhost",
		InsecureSkipVerify: true,
	})
	require.NoError(t, tlsClient.Handshake())
	t.Cleanup(func() { _ = tlsClient.Close() })

	// Step 4: Read the response from the handler through the TLS connection.
	buf := make([]byte, 256)
	n, err := tlsClient.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "OK", string(buf[:n]))
}

func Test_Routing_WildcardHTTPSAndTCPTLS(t *testing.T) {
	t.Parallel()

	wildcardCertPEM, wildcardKeyPEM, err := generate.KeyPair("*.example.com", time.Time{})
	require.NoError(t, err)

	subWildcardCertPEM, subWildcardKeyPEM, err := generate.KeyPair("*.sub.example.com", time.Time{})
	require.NoError(t, err)

	backendCertPEM, backendKeyPEM, err := generate.KeyPair("agent.example.com", time.Time{})
	require.NoError(t, err)

	backendCert, err := tls.X509KeyPair(backendCertPEM, backendKeyPEM)
	require.NoError(t, err)

	// Passthrough TLS backend that terminates TLS itself with its own certificate and replies "PASSTHROUGH".
	backendListener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{backendCert},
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
				if tlsConn, ok := c.(*tls.Conn); ok {
					if err := tlsConn.Handshake(); err != nil {
						return
					}
				}
				_, _ = fmt.Fprint(c, "PASSTHROUGH")
			}(conn)
		}
	}()

	type probe struct {
		desc        string
		serverName  string
		alpn        []string
		wantTarget  string // "HTTPS" or "PASSTHROUGH"
		wantDNSName string
	}

	testCases := []struct {
		desc       string
		httpRule   string
		tcpRouters map[string]*runtime.TCPRouterInfo
		probes     []probe
	}{
		{
			desc:     "double wildcard HTTPS listener with exact TLSRoute passthrough and deny-unknown-host",
			httpRule: `Host("**.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-agent": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("agent.example.com")`,
						Priority:    17,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
				"deny-unknown-host": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "empty-backend",
						Rule:        "HostSNI(`*`) && !ALPN(`h2`) && !ALPN(`http/1.1`)",
						Priority:    1,
						TLS:         &dynamic.RouterTCPTLSConfig{},
					},
				},
			},
			probes: []probe{
				{
					desc:        "exact passthrough SNI with h2 ALPN reaches backend",
					serverName:  "agent.example.com",
					alpn:        []string{"h2"},
					wantTarget:  "PASSTHROUGH",
					wantDNSName: "agent.example.com",
				},
				{
					desc:        "exact passthrough SNI without ALPN reaches backend",
					serverName:  "agent.example.com",
					wantTarget:  "PASSTHROUGH",
					wantDNSName: "agent.example.com",
				},
				{
					desc:        "other wildcard subdomain with h2 ALPN reaches HTTPS",
					serverName:  "app.example.com",
					alpn:        []string{"h2"},
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
				{
					desc:        "other wildcard subdomain without ALPN still reaches HTTPS (not deny-unknown-host)",
					serverName:  "app.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
			},
		},
		{
			desc:     "single wildcard HTTPS router with exact TCP-TLS passthrough",
			httpRule: `Host("*.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-agent": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("agent.example.com")`,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
			},
			probes: []probe{
				{
					desc:        "exact passthrough SNI reaches backend",
					serverName:  "agent.example.com",
					wantTarget:  "PASSTHROUGH",
					wantDNSName: "agent.example.com",
				},
				{
					desc:        "other subdomain reaches HTTPS",
					serverName:  "app.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
			},
		},
		{
			desc:     "double wildcard HTTPS with narrower double wildcard TCP-TLS passthrough",
			httpRule: `Host("**.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-sub": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("**.sub.example.com")`,
						Priority:    16,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
			},
			probes: []probe{
				{
					desc:        "narrower wildcard SNI reaches passthrough backend",
					serverName:  "a.sub.example.com",
					wantTarget:  "PASSTHROUGH",
					wantDNSName: "agent.example.com",
				},
				{
					desc:        "broader wildcard SNI reaches HTTPS",
					serverName:  "app.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
			},
		},
		{
			desc:     "narrower double wildcard HTTPS beats broader double wildcard TCP-TLS passthrough",
			httpRule: `Host("**.sub.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-broad": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("**.example.com")`,
						Priority:    12,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
			},
			probes: []probe{
				{
					desc:        "narrower HTTPS wildcard beats broader TCP-TLS wildcard",
					serverName:  "a.sub.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.sub.example.com",
				},
				{
					desc:        "non-sub wildcard SNI reaches passthrough backend",
					serverName:  "other.example.com",
					wantTarget:  "PASSTHROUGH",
					wantDNSName: "agent.example.com",
				},
			},
		},
		{
			desc:     "same double wildcard ties in favor of HTTPS",
			httpRule: `Host("**.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-same": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("**.example.com")`,
						Priority:    12,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
			},
			probes: []probe{
				{
					desc:        "equal wildcard specificity routes to HTTPS",
					serverName:  "app.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
			},
		},
		{
			desc:     "exact HTTPS ties in favor of HTTPS over exact TCP-TLS passthrough",
			httpRule: `Host("agent.example.com")`,
			tcpRouters: map[string]*runtime.TCPRouterInfo{
				"tlsroute-agent": {
					TCPRouter: &dynamic.TCPRouter{
						EntryPoints: []string{"websecure"},
						Service:     "passthrough-backend",
						Rule:        `HostSNI("agent.example.com")`,
						Priority:    17,
						TLS:         &dynamic.RouterTCPTLSConfig{Passthrough: true},
					},
				},
			},
			probes: []probe{
				{
					desc:        "equal exact specificity routes to HTTPS",
					serverName:  "agent.example.com",
					wantTarget:  "HTTPS",
					wantDNSName: "*.example.com",
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			conf := &runtime.Configuration{
				Routers: map[string]*runtime.RouterInfo{
					"https-listener": {
						Router: &dynamic.Router{
							EntryPoints: []string{"websecure"},
							Rule:        test.httpRule,
							TLS: &dynamic.RouterTLSConfig{
								Options:         "default",
								ResolvedOptions: "default",
							},
						},
					},
				},
				TCPRouters: test.tcpRouters,
				TCPServices: map[string]*runtime.TCPServiceInfo{
					"passthrough-backend": {
						TCPService: &dynamic.TCPService{
							LoadBalancer: &dynamic.TCPServersLoadBalancer{
								Servers: []dynamic.TCPServer{{Address: backendListener.Addr().String()}},
							},
						},
					},
					"empty-backend": {
						TCPService: &dynamic.TCPService{
							LoadBalancer: &dynamic.TCPServersLoadBalancer{},
						},
					},
				},
			}

			dialerManager := traefiktcp.NewDialerManager(nil)
			dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})
			serviceManager := tcp.NewManager(conf, dialerManager)

			tlsManager := traefiktls.NewManager(nil)
			tlsManager.UpdateConfigs(
				t.Context(),
				map[string]traefiktls.Store{
					traefiktls.DefaultTLSStoreName: {},
				},
				map[string]traefiktls.Options{
					traefiktls.DefaultTLSConfigName: {},
				},
				[]*traefiktls.CertAndStores{
					{
						CertFile: types.FileOrContent(wildcardCertPEM),
						KeyFile:  types.FileOrContent(wildcardKeyPEM),
						Stores:   []string{traefiktls.DefaultTLSStoreName},
					},
					{
						CertFile: types.FileOrContent(subWildcardCertPEM),
						KeyFile:  types.FileOrContent(subWildcardKeyPEM),
						Stores:   []string{traefiktls.DefaultTLSStoreName},
					},
				},
			)

			middlewaresBuilder := tcpmiddleware.NewBuilder(conf.TCPMiddlewares)
			manager := NewManager(conf, serviceManager, middlewaresBuilder, nil, nil, tlsManager, nil, nil)

			router, err := manager.buildEntryPointHandler(t.Context(), "websecure", conf.TCPRouters, conf.Routers, nil, nil)
			require.NoError(t, err)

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

			for _, p := range test.probes {
				t.Run(p.desc, func(t *testing.T) {
					tlsConn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", epListener.Addr().String(), &tls.Config{
						InsecureSkipVerify: true, //nolint:gosec
						ServerName:         p.serverName,
						NextProtos:         p.alpn,
					})
					require.NoError(t, err)
					defer tlsConn.Close()

					require.NotEmpty(t, tlsConn.ConnectionState().PeerCertificates)
					assert.Equal(t, []string{p.wantDNSName}, tlsConn.ConnectionState().PeerCertificates[0].DNSNames)

					require.NoError(t, tlsConn.SetReadDeadline(time.Now().Add(2*time.Second)))
					body, err := io.ReadAll(tlsConn)
					require.NoError(t, err)
					assert.Equal(t, p.wantTarget, string(body))
				})
			}
		})
	}
}

// routerTCPCatchAll configures a TCP CatchAll No TLS - HostSNI(`*`) router.
func routerTCPCatchAll(conf *runtime.Configuration) {
	conf.TCPRouters["tcp-catchall"] = &runtime.TCPRouterInfo{
		TCPRouter: &dynamic.TCPRouter{
			EntryPoints: []string{"web"},
			Service:     "tcp",
			Rule:        "HostSNI(`*`)",
		},
	}
}

// routerHTTP configures an HTTP - Host(`foo.bar`) router.
func routerHTTP(conf *runtime.Configuration) {
	conf.Routers["http"] = &runtime.RouterInfo{
		Router: &dynamic.Router{
			EntryPoints: []string{"web"},
			Service:     "http",
			Rule:        "Host(`foo.bar`)",
		},
	}
}

// routerTCPTLSCatchAll a TCP TLS CatchAll - HostSNI(`*`) router with TLS 1.0 config.
func routerTCPTLSCatchAll(conf *runtime.Configuration) {
	conf.TCPRouters["tcp-tls-catchall"] = &runtime.TCPRouterInfo{
		TCPRouter: &dynamic.TCPRouter{
			EntryPoints: []string{"web"},
			Service:     "tcp",
			Rule:        "HostSNI(`*`)",
			TLS: &dynamic.RouterTCPTLSConfig{
				Options: "tls10",
			},
		},
	}
}

// routerTCPTLSCatchAllPassthrough a TCP TLS CatchAll Passthrough - HostSNI(`*`) router with TLS 1.2 config.
func routerTCPTLSCatchAllPassthrough(conf *runtime.Configuration) {
	conf.TCPRouters["tcp-tls-catchall-passthrough"] = &runtime.TCPRouterInfo{
		TCPRouter: &dynamic.TCPRouter{
			EntryPoints: []string{"web"},
			Service:     "tcp",
			Rule:        "HostSNI(`*`)",
			TLS: &dynamic.RouterTCPTLSConfig{
				Options:     "tls12",
				Passthrough: true,
			},
		},
	}
}

// routerTCPTLS configures a TCP TLS - HostSNI(`foo.bar`) router with TLS 1.2 config.
func routerTCPTLS(conf *runtime.Configuration) {
	conf.TCPRouters["tcp-tls"] = &runtime.TCPRouterInfo{
		TCPRouter: &dynamic.TCPRouter{
			EntryPoints: []string{"web"},
			Service:     "tcp",
			Rule:        "HostSNI(`foo.bar`)",
			TLS: &dynamic.RouterTCPTLSConfig{
				Options: "tls12",
			},
		},
	}
}

// routerHTTPSPathPrefix configures an HTTPS - PathPrefix(`/`) router with TLS 1.0 config.
func routerHTTPSPathPrefix(conf *runtime.Configuration) {
	conf.Routers["https"] = &runtime.RouterInfo{
		Router: &dynamic.Router{
			EntryPoints: []string{"web"},
			Service:     "http",
			Rule:        "PathPrefix(`/`)",
			TLS: &dynamic.RouterTLSConfig{
				Options:         "tls10",
				ResolvedOptions: "tls10",
			},
		},
	}
}

// routerHTTPS configures an HTTPS - Host(`foo.bar`) router with TLS 1.2 config.
func routerHTTPS(conf *runtime.Configuration) {
	conf.Routers["https-custom-tls"] = &runtime.RouterInfo{
		Router: &dynamic.Router{
			EntryPoints: []string{"web"},
			Service:     "http",
			Rule:        "Host(`foo.bar`)",
			TLS: &dynamic.RouterTLSConfig{
				Options:         "tls12",
				ResolvedOptions: "tls12",
			},
		},
	}
}

// checkACMETLS simulates a ACME TLS Challenge client connection.
// It returns an error if TLS handshake fails.
func checkACMETLS(addr string, _ time.Duration) (err error) {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         "foo.bar",
		MinVersion:         tls.VersionTLS10,
		NextProtos:         []string{tlsalpn01.ACMETLS1Protocol},
	}
	conn, err := tls.Dial("tcp", addr, tlsConfig)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := conn.Close()
		if closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	if conn.ConnectionState().Version != tls.VersionTLS10 {
		return fmt.Errorf("wrong TLS version. wanted %X, got %X", tls.VersionTLS10, conn.ConnectionState().Version)
	}

	return nil
}

// checkTCPClientFirst simulates a TCP client sending first bytes first.
// It returns an error if it doesn't receive the expected response.
func checkTCPClientFirst(addr string, timeout time.Duration) (err error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := conn.Close()
		if closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	fmt.Fprint(conn, "HELLO")

	err = conn.SetReadDeadline(time.Now().Add(timeout))
	if err != nil {
		return
	}

	var buf bytes.Buffer
	_, err = io.Copy(&buf, conn)
	if err != nil {
		return err
	}

	if !strings.HasPrefix(buf.String(), "TCP-CLIENT-FIRST") {
		return fmt.Errorf("unexpected response: %s", buf.String())
	}

	return nil
}

// checkTCPServerFirst simulates a TCP client waiting for the server first bytes.
// It returns an error if it doesn't receive the expected response.
func checkTCPServerFirst(addr string, timeout time.Duration) (err error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := conn.Close()
		if closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	err = conn.SetReadDeadline(time.Now().Add(timeout))
	if err != nil {
		return
	}

	var buf bytes.Buffer
	_, err = io.Copy(&buf, conn)
	if err != nil {
		return err
	}

	if !strings.HasPrefix(buf.String(), "TCP-SERVER-FIRST") {
		return fmt.Errorf("unexpected response: %s", buf.String())
	}

	return nil
}

// checkHTTP simulates an HTTP client.
// It returns an error if it doesn't receive the expected response.
func checkHTTP(addr string, timeout time.Duration) error {
	httpClient := &http.Client{Timeout: timeout}

	req, err := http.NewRequest(http.MethodGet, "http://"+addr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Host", "foo.bar")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}

	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if !strings.Contains(string(body), "HTTP") {
		return fmt.Errorf("unexpected response: %s", string(body))
	}

	return nil
}

// checkTCPTLS simulates a TCP client connection.
// It returns an error if it doesn't receive the expected response.
func checkTCPTLS(addr string, timeout time.Duration, tlsVersion uint16) (err error) {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         "foo.bar",
		MinVersion:         tls.VersionTLS10,
		MaxVersion:         tls.VersionTLS12,
	}
	conn, err := tls.Dial("tcp", addr, tlsConfig)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := conn.Close()
		if closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	if conn.ConnectionState().Version != tlsVersion {
		return fmt.Errorf("wrong TLS version. wanted %X, got %X", tlsVersion, conn.ConnectionState().Version)
	}

	fmt.Fprint(conn, "HELLO")

	err = conn.SetReadDeadline(time.Now().Add(timeout))
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	_, err = io.Copy(&buf, conn)
	if err != nil {
		return err
	}

	if !strings.HasPrefix(buf.String(), "TCP-CLIENT-FIRST") {
		return fmt.Errorf("unexpected response: %s", buf.String())
	}

	return nil
}

// checkTCPTLS10 simulates a TCP client connection with TLS 1.0.
// It returns an error if it doesn't receive the expected response.
func checkTCPTLS10(addr string, timeout time.Duration) error {
	return checkTCPTLS(addr, timeout, tls.VersionTLS10)
}

// checkTCPTLS12 simulates a TCP client connection with TLS 1.2.
// It returns an error if it doesn't receive the expected response.
func checkTCPTLS12(addr string, timeout time.Duration) error {
	return checkTCPTLS(addr, timeout, tls.VersionTLS12)
}

// checkHTTPS makes an HTTPS request and checks the given TLS.
// It returns an error if it doesn't receive the expected response.
func checkHTTPS(addr string, timeout time.Duration, tlsVersion uint16) error {
	req, err := http.NewRequest(http.MethodGet, "https://"+addr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Host", "foo.bar")

	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
				ServerName:         "foo.bar",
				MinVersion:         tls.VersionTLS10,
				MaxVersion:         tls.VersionTLS12,
			},
		},
		Timeout: timeout,
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}

	if resp.TLS.Version != tlsVersion {
		return fmt.Errorf("wrong TLS version. wanted %X, got %X", tlsVersion, resp.TLS.Version)
	}

	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if !strings.Contains(string(body), "HTTPS") {
		return fmt.Errorf("unexpected response: %s", string(body))
	}

	return nil
}

// checkHTTPSTLS10 makes an HTTP request with TLS version 1.0.
// It returns an error if it doesn't receive the expected response.
func checkHTTPSTLS10(addr string, timeout time.Duration) error {
	return checkHTTPS(addr, timeout, tls.VersionTLS10)
}

// checkHTTPSTLS12 makes an HTTP request with TLS version 1.2.
// It returns an error if it doesn't receive the expected response.
func checkHTTPSTLS12(addr string, timeout time.Duration) error {
	return checkHTTPS(addr, timeout, tls.VersionTLS12)
}

// buildClientHelloRecord captures a real TLS ClientHello record from Go's TLS stack
// for the given serverName.
// It returns the raw record bytes and the byte offset of the SNI value within those bytes.
func buildClientHelloRecord(t *testing.T, serverName string) []byte {
	t.Helper()

	serverConn, clientConn := net.Pipe()

	recordCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 65536)
		n, _ := serverConn.Read(buf)
		_ = serverConn.Close()
		recordCh <- buf[:n]
	}()

	go func() {
		tlsConn := tls.Client(clientConn, &tls.Config{
			ServerName:         serverName,
			InsecureSkipVerify: true, //nolint:gosec
		})
		_ = tlsConn.Handshake()
		_ = clientConn.Close()
	}()

	record := <-recordCh

	return record
}

type applyRouter func(conf *runtime.Configuration)

type checkRouter func(addr string, timeout time.Duration) error

type httpForwarder struct {
	net.Listener

	connChan chan net.Conn
	errChan  chan error
}

func newHTTPForwarder(ln net.Listener) *httpForwarder {
	return &httpForwarder{
		Listener: ln,
		connChan: make(chan net.Conn),
		errChan:  make(chan error),
	}
}

// Close closes the Listener.
func (h *httpForwarder) Close() error {
	h.errChan <- http.ErrServerClosed

	return nil
}

// ServeTCP uses the connection to serve it later in "Accept".
func (h *httpForwarder) ServeTCP(conn traefiktcp.WriteCloser) {
	h.connChan <- conn
}

// Accept retrieves a served connection in ServeTCP.
func (h *httpForwarder) Accept() (net.Conn, error) {
	select {
	case conn := <-h.connChan:
		return conn, nil
	case err := <-h.errChan:
		return nil, err
	}
}
