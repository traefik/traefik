package fast

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/armon/go-socks5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/middlewares/capture"
	proxyhttputil "github.com/traefik/traefik/v3/pkg/proxy/httputil"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
)

const (
	proxyHTTP   = "http"
	proxyHTTPS  = "https"
	proxySocks5 = "socks"
)

type authCreds struct {
	user     string
	password string
}

func TestProxyFromEnvironment(t *testing.T) {
	testCases := []struct {
		desc      string
		proxyType string
		tls       bool
		auth      *authCreds
	}{
		{
			desc:      "Proxy HTTP with HTTP Backend",
			proxyType: proxyHTTP,
		},
		{
			desc:      "Proxy HTTP with HTTP backend and proxy auth",
			proxyType: proxyHTTP,
			tls:       false,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
		{
			desc:      "Proxy HTTP with HTTPS backend",
			proxyType: proxyHTTP,
			tls:       true,
		},
		{
			desc:      "Proxy HTTP with HTTPS backend and proxy auth",
			proxyType: proxyHTTP,
			tls:       true,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
		{
			desc:      "Proxy HTTPS with HTTP backend",
			proxyType: proxyHTTPS,
		},
		{
			desc:      "Proxy HTTPS with HTTP backend and proxy auth",
			proxyType: proxyHTTPS,
			tls:       false,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
		{
			desc:      "Proxy HTTPS with HTTPS backend",
			proxyType: proxyHTTPS,
			tls:       true,
		},
		{
			desc:      "Proxy HTTPS with HTTPS backend and proxy auth",
			proxyType: proxyHTTPS,
			tls:       true,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
		{
			desc:      "Proxy Socks5 with HTTP backend",
			proxyType: proxySocks5,
		},
		{
			desc:      "Proxy Socks5 with HTTP backend and proxy auth",
			proxyType: proxySocks5,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
		{
			desc:      "Proxy Socks5 with HTTPS backend",
			proxyType: proxySocks5,
			tls:       true,
		},
		{
			desc:      "Proxy Socks5 with HTTPS backend and proxy auth",
			proxyType: proxySocks5,
			tls:       true,
			auth: &authCreds{
				user:     "user",
				password: "password",
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			var backendServer *httptest.Server
			if test.tls {
				backendServer = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
					_, _ = rw.Write([]byte("backendTLS"))
				}))
			} else {
				backendServer = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
					_, _ = rw.Write([]byte("backend"))
				}))
			}
			t.Cleanup(backendServer.Close)

			var proxyCalled bool
			proxyHandler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				proxyCalled = true

				if test.auth != nil {
					proxyAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(test.auth.user+":"+test.auth.password))
					require.Equal(t, proxyAuth, req.Header.Get("Proxy-Authorization"))
				}

				if req.Method != http.MethodConnect {
					proxy := httputil.NewSingleHostReverseProxy(testhelpers.MustParseURL("http://" + req.Host))
					proxy.ServeHTTP(rw, req)
					return
				}

				// CONNECT method
				conn, err := net.Dial("tcp", req.Host)
				require.NoError(t, err)

				hj, ok := rw.(http.Hijacker)
				require.True(t, ok)

				rw.WriteHeader(http.StatusOK)
				connHj, _, err := hj.Hijack()
				require.NoError(t, err)

				defer func() {
					_ = connHj.Close()
					_ = conn.Close()
				}()

				errCh := make(chan error, 1)
				go func() {
					_, err = io.Copy(connHj, conn)
					errCh <- err
				}()
				go func() {
					_, err = io.Copy(conn, connHj)
					errCh <- err
				}()
				<-errCh //nolint:errcheck // Waits for one of the copies to end, its error is not relevant.
			})

			var proxyURL string
			var proxyCert *x509.Certificate

			switch test.proxyType {
			case proxySocks5:
				ln, err := net.Listen("tcp", ":0")
				require.NoError(t, err)

				proxyURL = fmt.Sprintf("socks5://%s", ln.Addr())

				go func() {
					conn, err := ln.Accept()
					require.NoError(t, err)

					proxyCalled = true

					conf := &socks5.Config{}
					if test.auth != nil {
						conf.Credentials = socks5.StaticCredentials{test.auth.user: test.auth.password}
					}

					server, err := socks5.New(conf)
					require.NoError(t, err)

					// We are not checking the error, because ServeConn is blocked until the client or the backend
					// connection is closed which, in some cases, raises a connection reset by peer error.
					_ = server.ServeConn(conn)

					err = ln.Close()
					require.NoError(t, err)
				}()

			case proxyHTTP:
				proxyServer := httptest.NewServer(proxyHandler)
				t.Cleanup(proxyServer.Close)

				proxyURL = proxyServer.URL

			case proxyHTTPS:
				proxyServer := httptest.NewTLSServer(proxyHandler)
				t.Cleanup(proxyServer.Close)

				proxyURL = proxyServer.URL
				proxyCert = proxyServer.Certificate()
			}

			certPool := x509.NewCertPool()
			if proxyCert != nil {
				certPool.AddCert(proxyCert)
			}
			if backendServer.Certificate() != nil {
				certPool.AddCert(backendServer.Certificate())
			}

			builder := NewProxyBuilder(&transportManagerMock{tlsConfig: &tls.Config{RootCAs: certPool}}, static.FastProxyConfig{})
			builder.proxy = func(req *http.Request) (*url.URL, error) {
				u, err := url.Parse(proxyURL)
				if err != nil {
					return nil, err
				}

				if test.auth != nil {
					u.User = url.UserPassword(test.auth.user, test.auth.password)
				}

				return u, nil
			}

			reverseProxy, err := builder.Build("foo", testhelpers.MustParseURL(backendServer.URL), false, false)
			require.NoError(t, err)

			reverseProxyServer := httptest.NewServer(reverseProxy)
			t.Cleanup(reverseProxyServer.Close)

			client := http.Client{Timeout: 5 * time.Second}

			resp, err := client.Get(reverseProxyServer.URL)
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			if test.tls {
				assert.Equal(t, "backendTLS", string(body))
			} else {
				assert.Equal(t, "backend", string(body))
			}
			assert.True(t, proxyCalled)
		})
	}
}

func TestPreservePath(t *testing.T) {
	var callCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++
		assert.Equal(t, "/base/foo/bar", req.URL.Path)
		assert.Equal(t, "/base/foo%2Fbar", req.URL.RawPath)
	}))
	t.Cleanup(server.Close)

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	serverURL, err := url.JoinPath(server.URL, "base")
	require.NoError(t, err)

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(serverURL), true, true)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/foo%2Fbar", http.NoBody)
	res := httptest.NewRecorder()

	proxyHandler.ServeHTTP(res, req)

	assert.Equal(t, 1, callCount)
	assert.Equal(t, http.StatusOK, res.Code)
}

func TestOpaqueRequestURL(t *testing.T) {
	var callCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++
		assert.Equal(t, "/", req.RequestURI)
	}))
	t.Cleanup(server.Close)

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(server.URL), true, false)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "http:evil.example.com/admin", http.NoBody)
	res := httptest.NewRecorder()

	proxyHandler.ServeHTTP(res, req)

	assert.Equal(t, 1, callCount)
	assert.Equal(t, http.StatusOK, res.Code)
}

// TestRequestHeaderSanitization checks that CR and LF in request header values do not reach the upstream.
// fasthttp replaces them with a space since v1.73.0 (see https://github.com/traefik/traefik/issues/13624).
func TestRequestHeaderSanitization(t *testing.T) {
	testCases := []struct {
		desc     string
		values   []string
		expected []string
	}{
		{
			desc:     "carriage return and line feed",
			values:   []string{"benign\r\nX-Injected: admin"},
			expected: []string{"benign  X-Injected: admin"},
		},
		{
			desc:     "carriage return",
			values:   []string{"before\rafter"},
			expected: []string{"before after"},
		},
		{
			desc:     "line feed",
			values:   []string{"before\nafter"},
			expected: []string{"before after"},
		},
		{
			desc:     "multiple values",
			values:   []string{"first\r\nX-Injected: admin", "second"},
			expected: []string{"first  X-Injected: admin", "second"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var (
				receivedValues []string
				injectedValue  string
			)
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				receivedValues = req.Header.Values("X-Tenant-Note")
				injectedValue = req.Header.Get("X-Injected")
			}))
			t.Cleanup(server.Close)

			builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

			proxyHandler, err := builder.Build("", testhelpers.MustParseURL(server.URL), true, true)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Header["X-Tenant-Note"] = test.values
			res := httptest.NewRecorder()

			proxyHandler.ServeHTTP(res, req)

			assert.Equal(t, http.StatusOK, res.Code)
			assert.Equal(t, test.expected, receivedValues)
			assert.Empty(t, injectedValue)
		})
	}
}

func TestHeadRequest(t *testing.T) {
	var callCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++

		assert.Equal(t, http.MethodHead, req.Method)

		rw.Header().Set("Content-Length", "42")
	}))
	t.Cleanup(server.Close)

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	serverURL, err := url.JoinPath(server.URL)
	require.NoError(t, err)

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(serverURL), true, true)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodHead, "/", http.NoBody)
	res := httptest.NewRecorder()

	proxyHandler.ServeHTTP(res, req)

	assert.Equal(t, 1, callCount)
	assert.Equal(t, http.StatusOK, res.Code)
}

func TestInvalidStatusCode(t *testing.T) {
	testCases := []struct {
		desc          string
		rawStatusLine string
	}{
		{
			desc:          "status code above 999",
			rawStatusLine: "HTTP/1.1 99999 X",
		},
		{
			desc:          "status code below 100",
			rawStatusLine: "HTTP/1.1 50 X",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			backendListener, err := net.Listen("tcp", ":0")
			require.NoError(t, err)

			t.Cleanup(func() {
				_ = backendListener.Close()
			})

			go func() {
				conn, err := backendListener.Accept()
				if err != nil {
					return
				}

				_, _ = conn.Write([]byte(test.rawStatusLine + "\r\n\r\n"))
			}()

			builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

			serverURL := "http://" + backendListener.Addr().String()

			proxyHandler, err := builder.Build("", testhelpers.MustParseURL(serverURL), true, true)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			res := httptest.NewRecorder()

			proxyHandler.ServeHTTP(res, req)

			assert.Equal(t, http.StatusInternalServerError, res.Code)
		})
	}
}

func TestNoContentLength(t *testing.T) {
	backendListener, err := net.Listen("tcp", ":0")
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = backendListener.Close()
	})

	go func() {
		t.Helper()

		conn, err := backendListener.Accept()
		require.NoError(t, err)

		_, err = conn.Write([]byte("HTTP/1.1 200 OK\r\n\r\nfoo"))
		require.NoError(t, err)

		// CloseWrite the connection to signal the end of the response.
		if v, ok := conn.(interface{ CloseWrite() error }); ok {
			err = v.CloseWrite()
			require.NoError(t, err)
		}
	}()

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	serverURL := "http://" + backendListener.Addr().String()

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(serverURL), true, true)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	res := httptest.NewRecorder()

	proxyHandler.ServeHTTP(res, req)

	assert.Equal(t, http.StatusOK, res.Code)
	assert.Equal(t, "foo", res.Body.String())
}

func TestTransferEncodingChunked(t *testing.T) {
	backendServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		flusher, ok := rw.(http.Flusher)
		require.True(t, ok)

		for i := range 3 {
			_, err := fmt.Fprintf(rw, "chunk %d\n", i)
			require.NoError(t, err)

			flusher.Flush()
		}
	}))
	t.Cleanup(backendServer.Close)

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(backendServer.URL), true, true)
	require.NoError(t, err)

	proxyServer := httptest.NewServer(proxyHandler)
	t.Cleanup(proxyServer.Close)

	req, err := http.NewRequest(http.MethodGet, proxyServer.URL, http.NoBody)
	require.NoError(t, err)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	t.Cleanup(func() { _ = res.Body.Close() })

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, []string{"chunked"}, res.TransferEncoding)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	assert.Equal(t, "chunk 0\nchunk 1\nchunk 2\n", string(body))
}

func TestClientStreamReset(t *testing.T) {
	testCases := []struct {
		desc           string
		header         http.Header
		beforeResponse bool
	}{
		{
			desc:   "chunked response",
			header: http.Header{"Transfer-Encoding": {"chunked"}},
		},
		{
			desc:           "chunked response, reset before the response",
			header:         http.Header{"Transfer-Encoding": {"chunked"}},
			beforeResponse: true,
		},
		{
			desc:   "response with a Content-Length",
			header: http.Header{"Content-Length": {strconv.Itoa(4 * bufferSize)}},
		},
		{
			desc:   "response ended by the connection close",
			header: http.Header{"Transfer-Encoding": {"identity"}},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			received := make(chan struct{})
			reset := make(chan struct{})
			backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				close(received)
				if test.beforeResponse {
					<-reset
				}

				maps.Copy(rw.Header(), test.header)
				_, _ = rw.Write(make([]byte, 2*bufferSize))
				_ = http.NewResponseController(rw).Flush()

				<-reset
				_, _ = rw.Write(make([]byte, 2*bufferSize))
			}))
			t.Cleanup(backend.Close)

			proxy, err := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{}).Build("", testhelpers.MustParseURL(backend.URL), true, false)
			require.NoError(t, err)

			status := make(chan int, 1)
			handler, err := capture.Wrap(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				context.AfterFunc(req.Context(), func() { close(reset) })

				proxy.ServeHTTP(rw, req)

				capt, err := capture.FromContext(req.Context())
				assert.NoError(t, err)
				status <- capt.StatusCode()
			}))
			require.NoError(t, err)

			server := httptest.NewUnstartedServer(handler)
			server.EnableHTTP2 = true
			server.StartTLS()
			t.Cleanup(server.Close)

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, http.NoBody)
			require.NoError(t, err)

			if test.beforeResponse {
				go func() {
					<-received
					cancel()
				}()
			}

			res, err := server.Client().Do(req)
			if test.beforeResponse {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
				t.Cleanup(func() { _ = res.Body.Close() })

				assert.Equal(t, "HTTP/2.0", res.Proto)
				assert.Equal(t, http.StatusOK, res.StatusCode)

				// Canceling the request resets the stream.
				cancel()
			}

			select {
			case got := <-status:
				assert.Equal(t, proxyhttputil.StatusClientClosedRequest, got)
			case <-time.After(10 * time.Second):
				t.Fatal("request not ended after the stream reset")
			}
		})
	}
}

func TestClientWriteError(t *testing.T) {
	testCases := []struct {
		desc         string
		header       http.Header
		writeTimeout time.Duration
		expected     int
	}{
		{
			desc:         "write timeout, chunked response",
			header:       http.Header{"Transfer-Encoding": {"chunked"}},
			writeTimeout: 200 * time.Millisecond,
			expected:     http.StatusGatewayTimeout,
		},
		{
			desc:         "write timeout, response with a Content-Length",
			header:       http.Header{"Content-Length": {strconv.Itoa(1 << 30)}},
			writeTimeout: 200 * time.Millisecond,
			expected:     http.StatusGatewayTimeout,
		},
		{
			desc:         "write timeout, response ended by the connection close",
			header:       http.Header{"Transfer-Encoding": {"identity"}},
			writeTimeout: 200 * time.Millisecond,
			expected:     http.StatusGatewayTimeout,
		},
		{
			desc:     "connection closed by the client",
			header:   http.Header{"Transfer-Encoding": {"chunked"}},
			expected: proxyhttputil.StatusClientClosedRequest,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				maps.Copy(rw.Header(), test.header)

				var err error
				for err == nil {
					_, err = rw.Write(make([]byte, bufferSize))
				}
			}))
			t.Cleanup(backend.Close)

			proxy, err := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{}).Build("", testhelpers.MustParseURL(backend.URL), true, false)
			require.NoError(t, err)

			status := make(chan int, 1)
			handler, err := capture.Wrap(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				proxy.ServeHTTP(rw, req)

				capt, err := capture.FromContext(req.Context())
				assert.NoError(t, err)
				status <- capt.StatusCode()
			}))
			require.NoError(t, err)

			server := httptest.NewUnstartedServer(handler)
			server.Config.WriteTimeout = test.writeTimeout
			server.Start()
			t.Cleanup(server.Close)

			res, err := server.Client().Get(server.URL)
			require.NoError(t, err)
			t.Cleanup(func() { _ = res.Body.Close() })

			assert.Equal(t, "HTTP/1.1", res.Proto)

			// With a write timeout, the client stays connected without reading the body.
			if test.writeTimeout == 0 {
				_ = res.Body.Close()
			}

			select {
			case got := <-status:
				assert.Equal(t, test.expected, got)
			case <-time.After(10 * time.Second):
				t.Fatal("request not ended after the write error")
			}
		})
	}
}

func TestConnectRequest(t *testing.T) {
	var callCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++
	}))
	t.Cleanup(server.Close)

	builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

	serverURL, err := url.JoinPath(server.URL)
	require.NoError(t, err)

	proxyHandler, err := builder.Build("", testhelpers.MustParseURL(serverURL), true, true)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodConnect, "/", http.NoBody)
	res := httptest.NewRecorder()

	proxyHandler.ServeHTTP(res, req)

	assert.Equal(t, 0, callCount)
	assert.Equal(t, http.StatusNotImplemented, res.Code)
}

func TestXForwardedFor(t *testing.T) {
	testCases := []struct {
		desc                  string
		notAppendXFF          bool
		incomingXFF           string
		expectedXFF           string
		expectedXFFNotPresent bool
	}{
		{
			desc:         "appends RemoteAddr when notAppendXFF is false",
			notAppendXFF: false,
			incomingXFF:  "",
			expectedXFF:  "192.0.2.1",
		},
		{
			desc:         "appends RemoteAddr to existing XFF when notAppendXFF is false",
			notAppendXFF: false,
			incomingXFF:  "203.0.113.1",
			expectedXFF:  "203.0.113.1, 192.0.2.1",
		},
		{
			desc:                  "does not append RemoteAddr when notAppendXFF is true and no incoming XFF",
			notAppendXFF:          true,
			incomingXFF:           "",
			expectedXFFNotPresent: true,
		},
		{
			desc:         "preserves existing XFF when notAppendXFF is true",
			notAppendXFF: true,
			incomingXFF:  "203.0.113.1",
			expectedXFF:  "203.0.113.1",
		},
		{
			desc:         "preserves multiple XFF values when notAppendXFF is true",
			notAppendXFF: true,
			incomingXFF:  "203.0.113.1, 198.51.100.1",
			expectedXFF:  "203.0.113.1, 198.51.100.1",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			var receivedXFF string
			var xffPresent bool

			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				receivedXFF = req.Header.Get("X-Forwarded-For")
				xffPresent = req.Header.Get("X-Forwarded-For") != "" || len(req.Header["X-Forwarded-For"]) > 0
				rw.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)

			builder := NewProxyBuilder(&transportManagerMock{}, static.FastProxyConfig{})

			proxyHandler, err := builder.Build("", testhelpers.MustParseURL(server.URL), true, false)
			require.NoError(t, err)

			ctx := t.Context()
			if test.notAppendXFF {
				ctx = proxyhttputil.SetNotAppendXFF(ctx)
			}

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req = req.WithContext(ctx)
			req.RemoteAddr = "192.0.2.1:12345"

			if test.incomingXFF != "" {
				req.Header.Set("X-Forwarded-For", test.incomingXFF)
			}

			res := httptest.NewRecorder()
			proxyHandler.ServeHTTP(res, req)

			assert.Equal(t, http.StatusOK, res.Code)

			if test.expectedXFFNotPresent {
				assert.False(t, xffPresent, "X-Forwarded-For header should not be present")
			} else {
				assert.Equal(t, test.expectedXFF, receivedXFF)
			}
		})
	}
}

// TestStickyConnPool ensures that a connection-bound NTLM/Negotiate authentication is isolated to the frontend
// connection that carried the credential, and never leaks the authenticated backend connection to another one.
func TestStickyConnPool(t *testing.T) {
	const backendConnHeader = "X-Backend-Conn"

	// RemoteAddr identifies the backend connection, so the test can observe which backend connection serves a request.
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.Header().Set(backendConnHeader, req.RemoteAddr)
	}))
	t.Cleanup(backend.Close)

	// Requests are issued serially, so at most one connection is ever in flight and a pool never holds more than
	// one idle connection: a single idle slot makes the reused backend connection deterministic to compare.
	builder := NewProxyBuilder(&transportManagerMock{serversTransport: &dynamic.ServersTransport{MaxIdleConnsPerHost: 1}}, static.FastProxyConfig{})

	proxyHandler, err := builder.Build("default@internal", testhelpers.MustParseURL(backend.URL), false, false)
	require.NoError(t, err)

	// Each context stands for a distinct frontend connection, as the entrypoint would set it up.
	backendConnFor := func(ctx context.Context, header, credential string) string {
		t.Helper()

		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody).WithContext(ctx)
		if credential != "" {
			req.Header.Set(header, credential)
		}

		res := httptest.NewRecorder()
		proxyHandler.ServeHTTP(res, req)
		require.Equal(t, http.StatusOK, res.Code)

		return res.Header().Get(backendConnHeader)
	}

	firstConn := AddConnPoolsOnContext(context.Background())
	secondConn := AddConnPoolsOnContext(context.Background())
	thirdConn := AddConnPoolsOnContext(context.Background())

	// Credential-less requests are served from the shared pool, so they reuse the same backend connection.
	sharedConn := backendConnFor(firstConn, "", "")
	assert.Equal(t, sharedConn, backendConnFor(secondConn, "", ""))

	// A request carrying an NTLM credential is moved onto a pool dedicated to its frontend connection.
	firstStickyConn := backendConnFor(firstConn, "Authorization", "NTLM TlRMTVNTUAAB")
	assert.NotEqual(t, sharedConn, firstStickyConn)
	// That dedicated connection is then reused even by a later credential-less request, which is what a
	// connection-bound authentication relies on.
	assert.Equal(t, firstStickyConn, backendConnFor(firstConn, "", ""))

	// A client must never be served by the connection another one authenticated on.
	assert.NotEqual(t, firstStickyConn, backendConnFor(secondConn, "", ""))
	// Authenticated clients each get their own dedicated connection, never shared with one another.
	assert.NotEqual(t, firstStickyConn, backendConnFor(secondConn, "Authorization", "NTLM TlRMTVNTUAAB"))

	// A credential carried in Proxy-Authorization binds the connection the same way.
	thirdStickyConn := backendConnFor(thirdConn, "Proxy-Authorization", "NTLM TlRMTVNTUAAB")
	assert.NotEqual(t, sharedConn, thirdStickyConn)
	assert.Equal(t, thirdStickyConn, backendConnFor(thirdConn, "", ""))
}

func TestReleaseConnPoolsOnContext(t *testing.T) {
	var backendConns atomic.Int32

	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	backend.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			backendConns.Add(1)
		case http.StateClosed, http.StateHijacked:
			backendConns.Add(-1)
		}
	}
	backend.Start()
	t.Cleanup(backend.Close)

	builder := NewProxyBuilder(&transportManagerMock{serversTransport: &dynamic.ServersTransport{MaxIdleConnsPerHost: 1}}, static.FastProxyConfig{})

	proxyHandler, err := builder.Build("default@internal", testhelpers.MustParseURL(backend.URL), false, false)
	require.NoError(t, err)

	ctx := AddConnPoolsOnContext(t.Context())

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody).WithContext(ctx)
	req.Header.Set("Authorization", "NTLM TlRMTVNTUAAB")

	res := httptest.NewRecorder()
	proxyHandler.ServeHTTP(res, req)
	require.Equal(t, http.StatusOK, res.Code)

	require.EqualValues(t, 1, backendConns.Load())

	ReleaseConnPoolsOnContext(ctx)

	assert.Eventually(t, func() bool { return backendConns.Load() == 0 }, time.Second, 10*time.Millisecond)
}

func TestReleaseConnPoolsOnContextWithoutConnPools(t *testing.T) {
	assert.NotPanics(t, func() {
		ReleaseConnPoolsOnContext(t.Context())
		ReleaseConnPoolsOnContext(AddConnPoolsOnContext(t.Context()))
	})
}

type transportManagerMock struct {
	tlsConfig        *tls.Config
	serversTransport *dynamic.ServersTransport
}

func (r *transportManagerMock) GetTLSConfig(_ string) (*tls.Config, error) {
	return r.tlsConfig, nil
}

func (r *transportManagerMock) Get(_ string) (*dynamic.ServersTransport, error) {
	if r.serversTransport != nil {
		return r.serversTransport, nil
	}
	return &dynamic.ServersTransport{}, nil
}
