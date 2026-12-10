package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/observability"
	"github.com/traefik/traefik/v3/pkg/observability/tracing"
	"github.com/traefik/traefik/v3/pkg/proxy/httputil"
	"github.com/traefik/traefik/v3/pkg/server/service/kerberos"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
	"github.com/vulcand/oxy/v2/forward"
	"go.opentelemetry.io/contrib/propagators/autoprop"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"
)

func TestForwardAuthFail(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "traefik")
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(forward.ProxyAuthenticate, "test")
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	t.Cleanup(server.Close)

	middleware, err := NewForward(t.Context(), next, dynamic.ForwardAuth{
		Address: server.URL,
	}, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, res.StatusCode)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	err = res.Body.Close()
	require.NoError(t, err)

	assert.Equal(t, "test", res.Header.Get(forward.ProxyAuthenticate))
	assert.Equal(t, "Forbidden\n", string(body))
}

func TestForwardAuthSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Auth-User", "user@example.com")
		w.Header().Set("X-Auth-Secret", "secret")
		w.Header().Add("X-Auth-Group", "group1")
		w.Header().Add("X-Auth-Group", "group2")
		w.Header().Add("Foo-Bar", "auth-value")
		w.Header().Add("Set-Cookie", "authCookie=Auth")
		w.Header().Add("Set-Cookie", "authCookieNotAdded=Auth")
		fmt.Fprintln(w, "Success")
	}))
	t.Cleanup(server.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "user@example.com", r.Header.Get("X-Auth-User"))
		assert.Empty(t, r.Header.Get("X-Auth-Secret"))
		assert.Equal(t, []string{"group1", "group2"}, r.Header["X-Auth-Group"])
		assert.Equal(t, "auth-value", r.Header.Get("Foo-Bar"))
		assert.Empty(t, r.Header.Get("Foo-Baz"))
		w.Header().Add("Set-Cookie", "authCookie=Backend")
		w.Header().Add("Set-Cookie", "backendCookie=Backend")
		w.Header().Add("Other-Header", "BackendHeaderValue")
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{
		Address:                  server.URL,
		AuthResponseHeaders:      []string{"X-Auth-User", "X-Auth-Group"},
		AuthResponseHeadersRegex: "^Foo-",
		AddAuthCookiesToResponse: []string{"authCookie"},
	}
	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	req.Header.Set("X-Auth-Group", "admin_group")
	req.Header.Set("Foo-Bar", "client-value")
	req.Header.Set("Foo-Baz", "client-value")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, []string{"backendCookie=Backend", "authCookie=Auth"}, res.Header["Set-Cookie"])
	assert.Equal(t, []string{"BackendHeaderValue"}, res.Header["Other-Header"])

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	err = res.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, "traefik\n", string(body))
}

func TestForwardAuthForwardBody(t *testing.T) {
	data := []byte("forwardBodyTest")

	var serverCallCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		serverCallCount++

		forwardedData, err := io.ReadAll(req.Body)
		require.NoError(t, err)

		assert.Equal(t, data, forwardedData)
	}))
	t.Cleanup(server.Close)

	var nextCallCount int
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		nextCallCount++
	})

	maxBodySize := int64(len(data))
	auth := dynamic.ForwardAuth{Address: server.URL, ForwardBody: true, MaxBodySize: &maxBodySize}

	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, bytes.NewReader(data))

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, 1, serverCallCount)
	assert.Equal(t, 1, nextCallCount)
}

func TestForwardAuthDoesNotForwardCONNECTBody(t *testing.T) {
	testCases := []struct {
		desc          string
		contentLength int64
		enableHTTP2   bool
		expectedBody  string
	}{
		{
			desc:          "HTTP/1.1 CONNECT with a chunked body",
			contentLength: -1,
		},
		{
			desc:          "HTTP/2 CONNECT with a chunked body",
			enableHTTP2:   true,
			contentLength: -1,
		},
		{
			desc:          "HTTP/1.1 CONNECT with a fixed content-length body",
			contentLength: 3,
			expectedBody:  "foo",
		},
		{
			desc:          "HTTP/2 CONNECT with a fixed content-length body",
			enableHTTP2:   true,
			contentLength: 3,
			expectedBody:  "foo",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			var serverCallCount int
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				serverCallCount++

				forwardedData, err := io.ReadAll(req.Body)
				require.NoError(t, err)

				assert.Equal(t, test.expectedBody, string(forwardedData))
			}))
			t.Cleanup(server.Close)

			var nextCallCount int
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) { nextCallCount++ })

			auth := dynamic.ForwardAuth{
				ForwardBody:           true,
				PreserveRequestMethod: true,
				Address:               server.URL,
			}
			middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
			require.NoError(t, err)

			ts := httptest.NewUnstartedServer(middleware)
			if test.enableHTTP2 {
				ts.EnableHTTP2 = true
				ts.StartTLS()
			} else {
				ts.Start()
			}
			t.Cleanup(ts.Close)

			// Explicitly set ContentLength so we can cover both fixed-length and unknown-length bodies.
			// For unknown length (ContentLength = -1), the HTTP/1.1 client will use chunked encoding.
			req := testhelpers.MustNewRequest(http.MethodConnect, ts.URL, bytes.NewReader([]byte("foo")))
			req.ContentLength = test.contentLength

			res, err := ts.Client().Do(req)
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.Equal(t, 1, serverCallCount)
			assert.Equal(t, 1, nextCallCount)
		})
	}
}

func TestForwardAuthForwardBodyEmptyBody(t *testing.T) {
	var serverCallCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		serverCallCount++

		forwardedData, err := io.ReadAll(req.Body)
		require.NoError(t, err)

		assert.Empty(t, forwardedData)
	}))
	t.Cleanup(server.Close)

	var nextCallCount int
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		nextCallCount++
	})

	auth := dynamic.ForwardAuth{Address: server.URL, ForwardBody: true}

	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, http.NoBody)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, 1, serverCallCount)
	assert.Equal(t, 1, nextCallCount)
}

func TestForwardAuthForwardBodySizeLimit(t *testing.T) {
	data := []byte("forwardBodyTest")

	var serverCallCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		serverCallCount++

		forwardedData, err := io.ReadAll(req.Body)
		require.NoError(t, err)

		assert.Equal(t, data, forwardedData)
	}))
	t.Cleanup(server.Close)

	var nextCallCount int
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		nextCallCount++
	})

	maxBodySize := int64(len(data)) - 1
	auth := dynamic.ForwardAuth{Address: server.URL, ForwardBody: true, MaxBodySize: &maxBodySize}

	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, bytes.NewReader(data))

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	assert.Equal(t, 0, serverCallCount)
	assert.Equal(t, 0, nextCallCount)
}

func TestForwardAuthNotForwardBody(t *testing.T) {
	data := []byte("forwardBodyTest")

	var serverCallCount int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		serverCallCount++

		forwardedData, err := io.ReadAll(req.Body)
		require.NoError(t, err)

		assert.Empty(t, forwardedData)
	}))
	t.Cleanup(server.Close)

	var nextCallCount int
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		nextCallCount++
	})

	auth := dynamic.ForwardAuth{Address: server.URL}

	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, bytes.NewReader(data))

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, 1, serverCallCount)
	assert.Equal(t, 1, nextCallCount)
}

func TestForwardAuthConnectionBoundAuthentication(t *testing.T) {
	testCases := []struct {
		desc   string
		tls    bool
		header string
	}{
		{
			desc:   "HTTP auth server",
			header: "Authorization",
		},
		{
			desc:   "HTTPS auth server",
			tls:    true,
			header: "Authorization",
		},
		{
			desc:   "credential in Proxy-Authorization",
			header: "Proxy-Authorization",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			type authConnKey struct{}
			type authConn struct{ user string }

			// The auth server mimics IIS Windows Authentication: an NTLM credential authenticates the connection it
			// is sent on, and later requests without credential on that connection are authenticated as the same user.
			authServer := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				conn := req.Context().Value(authConnKey{}).(*authConn)
				if scheme, user, ok := strings.Cut(req.Header.Get(test.header), " "); ok && scheme == "NTLM" {
					conn.user = user
				}

				if conn.user == "" {
					rw.Header().Set("WWW-Authenticate", "NTLM")
					rw.WriteHeader(http.StatusUnauthorized)
					return
				}

				rw.Header().Set("X-Auth-User", conn.user)
			}))
			authServer.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
				return context.WithValue(ctx, authConnKey{}, &authConn{})
			}

			auth := dynamic.ForwardAuth{
				AuthResponseHeaders: []string{"X-Auth-User"},
			}
			if test.tls {
				authServer.StartTLS()
				auth.TLS = &dynamic.ClientTLS{InsecureSkipVerify: true}
			} else {
				authServer.Start()
			}
			t.Cleanup(authServer.Close)
			auth.Address = authServer.URL

			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				_, _ = fmt.Fprint(rw, req.Header.Get("X-Auth-User"))
			})

			middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
			require.NoError(t, err)

			ts := httptest.NewUnstartedServer(middleware)
			ts.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
				return kerberos.AddTransportOnContext(ctx)
			}
			ts.Start()
			t.Cleanup(ts.Close)

			// Each client has its own transport, hence its own connection to Traefik.
			send := func(client *http.Client, credential string) (int, string) {
				t.Helper()

				req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
				if credential != "" {
					req.Header.Set(test.header, credential)
				}

				res, err := client.Do(req)
				require.NoError(t, err)
				t.Cleanup(func() { _ = res.Body.Close() })

				body, err := io.ReadAll(res.Body)
				require.NoError(t, err)

				return res.StatusCode, string(body)
			}

			alice := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(alice.CloseIdleConnections)
			bob := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(bob.CloseIdleConnections)

			status, user := send(alice, "NTLM alice")
			assert.Equal(t, http.StatusOK, status)
			assert.Equal(t, "alice", user)

			status, user = send(bob, "")
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.Empty(t, user)

			status, user = send(alice, "")
			assert.Equal(t, http.StatusOK, status)
			assert.Equal(t, "alice", user)
		})
	}
}

func TestForwardAuthRedirect(t *testing.T) {
	authTs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/redirect-test", http.StatusFound)
	}))
	t.Cleanup(authTs.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{Address: authTs.URL}

	authMiddleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(authMiddleware)
	t.Cleanup(ts.Close)

	client := &http.Client{
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)

	res, err := client.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusFound, res.StatusCode)

	location, err := res.Location()
	require.NoError(t, err)
	assert.Equal(t, "http://example.com/redirect-test", location.String())

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	err = res.Body.Close()
	require.NoError(t, err)
	assert.NotEmpty(t, string(body))
}

func TestForwardAuthRemoveHopByHopHeaders(t *testing.T) {
	authTs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := w.Header()
		for _, header := range hopHeaders {
			if header == forward.TransferEncoding {
				headers.Set(header, "chunked")
			} else {
				headers.Add(header, "test")
			}
		}

		http.Redirect(w, r, "http://example.com/redirect-test", http.StatusFound)
	}))
	t.Cleanup(authTs.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{Address: authTs.URL}

	authMiddleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(authMiddleware)
	t.Cleanup(ts.Close)

	client := &http.Client{
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := client.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusFound, res.StatusCode, "they should be equal")

	for _, header := range forward.HopHeaders {
		assert.Empty(t, res.Header.Get(header), "hop-by-hop header '%s' mustn't be set", header)
	}

	location, err := res.Location()
	require.NoError(t, err)
	assert.Equal(t, "http://example.com/redirect-test", location.String(), "they should be equal")

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.NotEmpty(t, string(body), "there should be something in the body")
}

func TestForwardAuthFailResponseHeaders(t *testing.T) {
	authTs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie := &http.Cookie{Name: "example", Value: "testing", Path: "/"}
		http.SetCookie(w, cookie)
		w.Header().Add("X-Foo", "bar")
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	t.Cleanup(authTs.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{
		Address: authTs.URL,
	}
	authMiddleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(authMiddleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, res.StatusCode)

	require.Len(t, res.Cookies(), 1)
	for _, cookie := range res.Cookies() {
		assert.Equal(t, "testing", cookie.Value)
	}

	expectedHeaders := http.Header{
		"Content-Length":         []string{"10"},
		"Content-Type":           []string{"text/plain; charset=utf-8"},
		"X-Foo":                  []string{"bar"},
		"Set-Cookie":             []string{"example=testing; Path=/"},
		"X-Content-Type-Options": []string{"nosniff"},
	}

	assert.Len(t, res.Header, 6)
	for key, value := range expectedHeaders {
		assert.Equal(t, value, res.Header[key])
	}

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	err = res.Body.Close()
	require.NoError(t, err)

	assert.Equal(t, "Forbidden\n", string(body))
}

func TestForwardAuthClientClosedRequest(t *testing.T) {
	requestStarted := make(chan struct{})
	responseComplete := make(chan struct{})

	authTs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		// Wait for the client to give up on the request, so the auth server never answers before the cancellation is observed.
		<-r.Context().Done()
	}))
	t.Cleanup(authTs.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// next should not be called.
		t.Fail()
	})

	auth := dynamic.ForwardAuth{
		Address: authTs.URL,
	}
	authMiddleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, "GET", "http://foo", http.NoBody)

	recorder := httptest.NewRecorder()
	go func() {
		authMiddleware.ServeHTTP(recorder, req)
		close(responseComplete)
	}()

	<-requestStarted

	cancel()

	<-responseComplete

	assert.Equal(t, httputil.StatusClientClosedRequest, recorder.Result().StatusCode)
}

func TestForwardAuthForwardError(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// next should not be called.
		t.Fail()
	})

	auth := dynamic.ForwardAuth{
		Address: "http://non-existing-server",
	}
	authMiddleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Microsecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://foo", nil)

	recorder := httptest.NewRecorder()
	responseComplete := make(chan struct{})
	go func() {
		authMiddleware.ServeHTTP(recorder, req)
		close(responseComplete)
	}()

	<-responseComplete

	assert.Equal(t, http.StatusInternalServerError, recorder.Result().StatusCode)
}

func TestForwardAuth_writeHeader(t *testing.T) {
	testCases := []struct {
		desc                      string
		headers                   map[string]string
		authRequestHeaders        []string
		trustForwardHeader        bool
		emptyHost                 bool
		expectedHeaders           map[string]string
		checkForUnexpectedHeaders bool
	}{
		{
			desc: "trust forward header",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			trustForwardHeader: true,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
		},
		{
			desc: "not trust forward header",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "foo.bar",
			},
		},
		{
			desc: "trust forward header with empty Host",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			trustForwardHeader: true,
			emptyHost:          true,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
		},
		{
			desc: "not trust forward header with empty Host",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			trustForwardHeader: false,
			emptyHost:          true,
			expectedHeaders: map[string]string{
				"Accept": "application/json",
			},
		},
		{
			desc: "trust forward header with forwarded URI",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
				"X-Forwarded-Uri":  "/forward?q=1",
			},
			trustForwardHeader: true,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
				"X-Forwarded-Uri":  "/forward?q=1",
			},
		},
		{
			desc: "not trust forward header with forward requested URI",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
				"X-Forwarded-Uri":  "/forward?q=1",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "foo.bar",
				"X-Forwarded-Uri":  "/path?q=1",
			},
		},
		{
			desc: "trust forward header with forwarded request Method",
			headers: map[string]string{
				"X-Forwarded-Method": "OPTIONS",
			},
			trustForwardHeader: true,
			expectedHeaders: map[string]string{
				"X-Forwarded-Method": "OPTIONS",
			},
		},
		{
			desc: "not trust forward header with forward request Method",
			headers: map[string]string{
				"X-Forwarded-Method": "OPTIONS",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"X-Forwarded-Method": "GET",
			},
		},
		{
			desc: "remove hop-by-hop headers",
			headers: map[string]string{
				forward.Connection:         "Connection",
				forward.KeepAlive:          "KeepAlive",
				forward.ProxyAuthenticate:  "ProxyAuthenticate",
				forward.ProxyAuthorization: "ProxyAuthorization",
				forward.Te:                 "Te",
				forward.Trailers:           "Trailers",
				forward.TransferEncoding:   "TransferEncoding",
				forward.Upgrade:            "Upgrade",
				"X-CustomHeader":           "CustomHeader",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"X-CustomHeader":           "CustomHeader",
				"X-Forwarded-Proto":        "http",
				"X-Forwarded-Host":         "foo.bar",
				"X-Forwarded-Uri":          "/path?q=1",
				"X-Forwarded-Method":       "GET",
				"X-Forwarded-Port":         "80",
				forward.ProxyAuthenticate:  "ProxyAuthenticate",
				forward.ProxyAuthorization: "ProxyAuthorization",
				"User-Agent":               "",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "filter forward request headers",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Content-Type":   "multipart/form-data; boundary=---123456",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"x-customHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "filter forward request headers doesn't add new headers",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Content-Type":   "multipart/form-data; boundary=---123456",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
				"X-Non-Exists-Header",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "set empty User-Agent header if header is allowed but missing",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Accept":         "application/json",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
				"Accept",
				"User-Agent",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"Accept":             "application/json",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
				"User-Agent":         "",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "ignore User-Agent header if header is not allowed and missing",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Accept":         "application/json",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
				"Accept",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"Accept":             "application/json",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "set empty User-Agent header if header is missing",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Accept":         "application/json",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"Accept":             "application/json",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
				"User-Agent":         "",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "authRequestHeaders and XForwarded are kept if trusted",
			headers: map[string]string{
				"X-CustomHeader":  "CustomHeader",
				"X-Forwarded-Uri": "/path?q=2",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
			},
			trustForwardHeader: true,
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=2",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "X-Forwarded and X_forwarded headers are removed when not trusted",
			headers: map[string]string{
				"X-CustomHeader":    "CustomHeader",
				"X_forwarded_for":   "127.0.0.1",
				"X-Forwarded-Proto": "xxx",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
		},
		{
			desc: "X-Forwarded-Proto is not used to calculate X-Forwarded-Port if trustForwardHeader=false",
			headers: map[string]string{
				"X-CustomHeader":    "CustomHeader",
				"X-Forwarded-Proto": "https",
			},
			trustForwardHeader: false,
			expectedHeaders: map[string]string{
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Port":   "80",
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			cfg := dynamic.ForwardAuth{
				TrustForwardHeader: &test.trustForwardHeader,
				AuthRequestHeaders: test.authRequestHeaders,
			}
			hdl, err := NewForward(t.Context(), nil, cfg, nil, "test")
			require.NoError(t, err)

			fwdAuth, ok := hdl.(*forwardAuth)
			require.True(t, ok)

			req := testhelpers.MustNewRequest(http.MethodGet, "http://foo.bar/path?q=1", nil)
			for key, value := range test.headers {
				req.Header.Set(key, value)
			}

			if test.emptyHost {
				req.Host = ""
			}

			forwardReq := testhelpers.MustNewRequest(http.MethodGet, "http://foo.bar/path?q=1", nil)

			writeHeader(req, forwardReq, *fwdAuth.trustForwardHeader, fwdAuth.authRequestHeaders)

			actualHeaders := forwardReq.Header

			expectedHeaders := test.expectedHeaders
			for key, value := range expectedHeaders {
				_, headerExists := actualHeaders[http.CanonicalHeaderKey(key)]

				assert.True(t, headerExists, "Expected header %s not found", key)
				assert.Equal(t, value, forwardReq.Header.Get(key))

				forwardReq.Header.Del(key)
			}

			if test.checkForUnexpectedHeaders {
				for key := range forwardReq.Header {
					assert.Fail(t, "Unexpected header found", key)
				}
			}
		})
	}
}

func TestForwardAuth_oldWriteHeader(t *testing.T) {
	testCases := []struct {
		desc                      string
		headers                   map[string]string
		authRequestHeaders        []string
		emptyHost                 bool
		expectedHeaders           map[string]string
		checkForUnexpectedHeaders bool
	}{
		{
			desc: "not trust forward header",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "foo.bar",
			},
		},
		{
			desc: "not trust forward header with empty Host",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
			},
			emptyHost: true,
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "",
			},
		},
		{
			desc: "not trust forward header with forward requested URI",
			headers: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "fii.bir",
				"X-Forwarded-Uri":  "/forward?q=1",
			},
			expectedHeaders: map[string]string{
				"Accept":           "application/json",
				"X-Forwarded-Host": "foo.bar",
				"X-Forwarded-Uri":  "/path?q=1",
			},
		},
		{
			desc: "not trust forward header with forward request Method",
			headers: map[string]string{
				"X-Forwarded-Method": "OPTIONS",
			},
			expectedHeaders: map[string]string{
				"X-Forwarded-Method": "GET",
			},
		},
		{
			desc: "remove hop-by-hop headers",
			headers: map[string]string{
				forward.Connection:         "Connection",
				forward.KeepAlive:          "KeepAlive",
				forward.ProxyAuthenticate:  "ProxyAuthenticate",
				forward.ProxyAuthorization: "ProxyAuthorization",
				forward.Te:                 "Te",
				forward.Trailers:           "Trailers",
				forward.TransferEncoding:   "TransferEncoding",
				forward.Upgrade:            "Upgrade",
				"X-CustomHeader":           "CustomHeader",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":           "CustomHeader",
				"X-Forwarded-Proto":        "http",
				"X-Forwarded-Host":         "foo.bar",
				"X-Forwarded-Uri":          "/path?q=1",
				"X-Forwarded-Method":       "GET",
				forward.ProxyAuthenticate:  "ProxyAuthenticate",
				forward.ProxyAuthorization: "ProxyAuthorization",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "filter forward request headers",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Content-Type":   "multipart/form-data; boundary=---123456",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
			},
			expectedHeaders: map[string]string{
				"x-customHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
			},
			checkForUnexpectedHeaders: true,
		},
		{
			desc: "filter forward request headers doesn't add new headers",
			headers: map[string]string{
				"X-CustomHeader": "CustomHeader",
				"Content-Type":   "multipart/form-data; boundary=---123456",
			},
			authRequestHeaders: []string{
				"X-CustomHeader",
				"X-Non-Exists-Header",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
			},
			checkForUnexpectedHeaders: true,
		},

		{
			desc: "X-Forwarded-Prefix is kept for non-breaking behavior",
			headers: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Prefix": "foo.bar",
			},
			expectedHeaders: map[string]string{
				"X-CustomHeader":     "CustomHeader",
				"X-Forwarded-Proto":  "http",
				"X-Forwarded-Host":   "foo.bar",
				"X-Forwarded-Uri":    "/path?q=1",
				"X-Forwarded-Method": "GET",
				"X-Forwarded-Prefix": "foo.bar",
			},
			checkForUnexpectedHeaders: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			hdl, err := NewForward(t.Context(), nil, dynamic.ForwardAuth{AuthRequestHeaders: test.authRequestHeaders}, nil, "test")
			require.NoError(t, err)

			fwdAuth, ok := hdl.(*forwardAuth)
			require.True(t, ok)

			req := testhelpers.MustNewRequest(http.MethodGet, "http://foo.bar/path?q=1", nil)
			for key, value := range test.headers {
				req.Header.Set(key, value)
			}

			if test.emptyHost {
				req.Host = ""
			}

			forwardReq := testhelpers.MustNewRequest(http.MethodGet, "http://foo.bar/path?q=1", nil)

			oldWriteHeader(req, forwardReq, fwdAuth.authRequestHeaders)

			expectedHeaders := test.expectedHeaders
			for key, value := range expectedHeaders {
				assert.Equal(t, value, forwardReq.Header.Get(key))
				forwardReq.Header.Del(key)
			}
			if test.checkForUnexpectedHeaders {
				for key := range forwardReq.Header {
					assert.Fail(t, "Unexpected header found", key)
				}
			}
		})
	}
}

func TestForwardAuthTracing(t *testing.T) {
	type expected struct {
		name       string
		attributes []attribute.KeyValue
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Traceparent") == "" {
			t.Errorf("expected Traceparent header to be present in request")
		}

		w.Header().Set("X-Bar", "foo")
		w.Header().Add("X-Bar", "bar")
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	parse, err := url.Parse(server.URL)
	require.NoError(t, err)

	_, serverPort, err := net.SplitHostPort(parse.Host)
	require.NoError(t, err)

	serverPortInt, err := strconv.Atoi(serverPort)
	require.NoError(t, err)

	testCases := []struct {
		desc     string
		expected []expected
	}{
		{
			desc: "basic test",
			expected: []expected{
				{
					name: "initial",
					attributes: []attribute.KeyValue{
						attribute.String("span.kind", "unspecified"),
					},
				},
				{
					name: "AuthRequest",
					attributes: []attribute.KeyValue{
						attribute.String("span.kind", "client"),
						attribute.String("http.request.method", "GET"),
						attribute.String("network.protocol.version", "1.1"),
						attribute.String("url.full", server.URL),
						attribute.String("url.scheme", "http"),
						attribute.String("user_agent.original", ""),
						attribute.String("network.peer.address", "127.0.0.1"),
						attribute.Int64("network.peer.port", int64(serverPortInt)),
						attribute.String("server.address", "127.0.0.1"),
						attribute.Int64("server.port", int64(serverPortInt)),
						attribute.StringSlice("http.request.header.x-foo", []string{"foo", "bar"}),
						attribute.Int64("http.response.status_code", int64(404)),
						attribute.StringSlice("http.response.header.x-bar", []string{"foo", "bar"}),
					},
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			next := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

			auth := dynamic.ForwardAuth{
				Address:            server.URL,
				AuthRequestHeaders: []string{"X-Foo"},
			}
			next, err := NewForward(t.Context(), next, auth, nil, "authTest")
			require.NoError(t, err)

			next = observability.WithObservabilityHandler(next, observability.Observability{
				TracingEnabled: true,
			})

			req := httptest.NewRequest(http.MethodGet, "http://www.test.com/search?q=Opentelemetry", nil)
			req.RemoteAddr = "10.0.0.1:1234"
			req.Header.Set("User-Agent", "forward-test")
			req.Header.Set("X-Forwarded-Proto", "http")
			req.Header.Set("X-Foo", "foo")
			req.Header.Add("X-Foo", "bar")

			otel.SetTextMapPropagator(autoprop.NewTextMapPropagator())

			mockTracer := &mockTracer{}
			tracer := tracing.NewTracer(mockTracer, []string{"X-Foo"}, []string{"X-Bar"}, []string{"q"})
			initialCtx, initialSpan := tracer.Start(req.Context(), "initial")
			defer initialSpan.End()
			req = req.WithContext(initialCtx)

			recorder := httptest.NewRecorder()
			next.ServeHTTP(recorder, req)

			for i, span := range mockTracer.spans {
				assert.Equal(t, test.expected[i].name, span.name)
				assert.Equal(t, test.expected[i].attributes, span.attributes)
			}
		})
	}
}

func TestForwardAuthPreserveLocationHeader(t *testing.T) {
	relativeURL := "/index.html"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", relativeURL)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	auth := dynamic.ForwardAuth{
		Address:                server.URL,
		PreserveLocationHeader: true,
	}
	middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	assert.Equal(t, relativeURL, res.Header.Get("Location"))
}

func TestForwardAuthPreserveRequestMethod(t *testing.T) {
	testCases := []struct {
		name                          string
		preserveRequestMethod         bool
		originalReqMethod             string
		expectedReqMethodInAuthServer string
	}{
		{
			name:                          "preserve request method",
			preserveRequestMethod:         true,
			originalReqMethod:             http.MethodPost,
			expectedReqMethodInAuthServer: http.MethodPost,
		},
		{
			name:                          "do not preserve request method",
			preserveRequestMethod:         false,
			originalReqMethod:             http.MethodPost,
			expectedReqMethodInAuthServer: http.MethodGet,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			reqReachesAuthServer := false
			authServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				reqReachesAuthServer = true
				assert.Equal(t, test.expectedReqMethodInAuthServer, req.Method)
			}))
			t.Cleanup(authServer.Close)

			reqReachesNextServer := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqReachesNextServer = true
				assert.Equal(t, test.originalReqMethod, r.Method)
			})

			auth := dynamic.ForwardAuth{
				Address:               authServer.URL,
				PreserveRequestMethod: test.preserveRequestMethod,
			}

			middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
			require.NoError(t, err)

			ts := httptest.NewServer(middleware)
			t.Cleanup(ts.Close)

			req := testhelpers.MustNewRequest(test.originalReqMethod, ts.URL, nil)
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, res.StatusCode)
			assert.True(t, reqReachesAuthServer)
			assert.True(t, reqReachesNextServer)
		})
	}
}

func TestForwardAuthMaxResponseBodySize(t *testing.T) {
	testCases := []struct {
		desc                string
		maxResponseBodySize int64
		status              int
		body                string
		expectedStatus      int
		expectedBody        string
	}{
		{
			desc:                "auth failure, unlimited response body",
			maxResponseBodySize: -1,
			status:              http.StatusForbidden,
			body:                "Forbidden",
			expectedStatus:      http.StatusForbidden,
			expectedBody:        "Forbidden",
		},
		{
			desc:                "auth failure, response body exceeds the limit",
			maxResponseBodySize: 1,
			status:              http.StatusForbidden,
			body:                "Forbidden",
			expectedStatus:      http.StatusUnauthorized,
			expectedBody:        "",
		},
		{
			desc:                "auth success within limit",
			maxResponseBodySize: 100,
			status:              http.StatusOK,
			body:                "ok",
			expectedStatus:      http.StatusOK,
			expectedBody:        "traefik\n",
		},
		{
			desc:                "auth success body exceeds limit",
			maxResponseBodySize: 1,
			status:              http.StatusOK,
			body:                "large auth response",
			expectedStatus:      http.StatusUnauthorized,
			expectedBody:        "",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			t.Cleanup(server.Close)

			next := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintln(w, "traefik")
			}))

			maxResponseBodySize := test.maxResponseBodySize
			auth := dynamic.ForwardAuth{
				Address:             server.URL,
				MaxResponseBodySize: &maxResponseBodySize,
			}

			middleware, err := NewForward(t.Context(), next, auth, nil, "maxResponseBodySizeTest")
			require.NoError(t, err)

			ts := httptest.NewServer(middleware)
			t.Cleanup(ts.Close)

			req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)

			assert.Equal(t, test.expectedStatus, res.StatusCode)

			body, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			err = res.Body.Close()
			require.NoError(t, err)

			assert.Equal(t, test.expectedBody, string(body))
		})
	}
}

func TestForwardAuthAuthSigninURL(t *testing.T) {
	testCases := []struct {
		desc               string
		authSigninURL      string
		authServerStatus   int
		expectedStatus     int
		expectedLocation   string
		nextShouldBeCalled bool
	}{
		{
			desc:               "redirects to signin URL on 401",
			authSigninURL:      "https://auth.example.com/login",
			authServerStatus:   http.StatusUnauthorized,
			expectedStatus:     http.StatusFound,
			expectedLocation:   "https://auth.example.com/login",
			nextShouldBeCalled: false,
		},
		{
			desc:               "no redirect on 401 without signin URL",
			authServerStatus:   http.StatusUnauthorized,
			expectedStatus:     http.StatusUnauthorized,
			nextShouldBeCalled: false,
		},
		{
			desc:               "no redirect on other error statuses with signin URL",
			authSigninURL:      "https://auth.example.com/login",
			authServerStatus:   http.StatusForbidden,
			expectedStatus:     http.StatusForbidden,
			nextShouldBeCalled: false,
		},
		{
			desc:               "no redirect on OK status with signin URL",
			authSigninURL:      "https://auth.example.com/login",
			authServerStatus:   http.StatusOK,
			expectedStatus:     http.StatusOK,
			nextShouldBeCalled: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			authServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, http.StatusText(test.authServerStatus), test.authServerStatus)
			}))
			t.Cleanup(authServer.Close)

			nextCalled := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalled = true
			})

			auth := dynamic.ForwardAuth{
				Address:       authServer.URL,
				AuthSigninURL: test.authSigninURL,
			}
			middleware, err := NewForward(t.Context(), next, auth, nil, "authTest")
			require.NoError(t, err)

			ts := httptest.NewServer(middleware)
			t.Cleanup(ts.Close)

			client := &http.Client{
				CheckRedirect: func(r *http.Request, via []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}

			req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
			res, err := client.Do(req)
			require.NoError(t, err)

			assert.Equal(t, test.expectedStatus, res.StatusCode)
			assert.Equal(t, test.nextShouldBeCalled, nextCalled)

			if test.expectedLocation != "" {
				location, err := res.Location()
				require.NoError(t, err)
				assert.Equal(t, test.expectedLocation, location.String())
			} else {
				assert.Empty(t, res.Header.Get("Location"))
			}
		})
	}
}

type mockTracer struct {
	embedded.Tracer

	spans []*mockSpan
}

var _ trace.Tracer = &mockTracer{}

func (t *mockTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	config := trace.NewSpanStartConfig(opts...)
	span := &mockSpan{}
	span.SetName(name)
	span.SetAttributes(attribute.String("span.kind", config.SpanKind().String()))
	span.SetAttributes(config.Attributes()...)
	t.spans = append(t.spans, span)
	return trace.ContextWithSpan(ctx, span), span
}

// mockSpan is an implementation of Span that preforms no operations.
type mockSpan struct {
	embedded.Span

	name       string
	attributes []attribute.KeyValue
}

var _ trace.Span = &mockSpan{}

func (*mockSpan) SpanContext() trace.SpanContext {
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}})
}
func (*mockSpan) IsRecording() bool                  { return false }
func (s *mockSpan) SetStatus(_ codes.Code, _ string) {}
func (s *mockSpan) SetAttributes(kv ...attribute.KeyValue) {
	s.attributes = append(s.attributes, kv...)
}
func (s *mockSpan) End(...trace.SpanEndOption)                  {}
func (s *mockSpan) RecordError(_ error, _ ...trace.EventOption) {}
func (s *mockSpan) AddEvent(_ string, _ ...trace.EventOption)   {}
func (s *mockSpan) AddLink(_ trace.Link)                        {}

func (s *mockSpan) SetName(name string) { s.name = name }

func (s *mockSpan) TracerProvider() trace.TracerProvider {
	return nil
}

type mockServiceBuilder struct {
	handler http.Handler
	err     error
}

func (m mockServiceBuilder) BuildHTTP(_ context.Context, _ string) (http.Handler, error) {
	return m.handler, m.err
}

func TestForwardAuthServiceSuccess(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/verify", r.URL.Path)
		assert.Equal(t, "example.com", r.Host)
		w.Header().Set("X-Auth-User", "user@example.com")
		w.Header().Add("Set-Cookie", "authCookie=Auth")
		fmt.Fprintln(w, "Success")
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "user@example.com", r.Header.Get("X-Auth-User"))
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{
		Service:             "auth@file",
		Path:                "/verify",
		AuthResponseHeaders: []string{"X-Auth-User"},
	}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	req.Host = "example.com"
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, res.StatusCode)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	assert.Equal(t, "traefik\n", string(body))
}

func TestForwardAuthServiceForbidden(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/", r.URL.Path)
		w.Header().Set(forward.ProxyAuthenticate, "test")
		http.Error(w, "Forbidden", http.StatusForbidden)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler should not be called")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file"}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	assert.Equal(t, http.StatusForbidden, res.StatusCode)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	assert.Equal(t, "test", res.Header.Get(forward.ProxyAuthenticate))
	assert.Equal(t, "Forbidden\n", string(body))
}

func TestForwardAuthServiceRedirect(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://auth.example.com/login", http.StatusFound)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler should not be called")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file"}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.Equal(t, "https://auth.example.com/login", res.Header.Get("Location"))
}

func TestForwardAuthServiceTLSMutuallyExclusive(t *testing.T) {
	auth := dynamic.ForwardAuth{
		Service: "auth@file",
		TLS:     &dynamic.ClientTLS{},
	}

	_, err := NewForward(t.Context(), nil, auth, mockServiceBuilder{handler: http.NotFoundHandler()}, "authTest")
	require.Error(t, err)
}

func TestForwardAuthServiceAddressMutuallyExclusive(t *testing.T) {
	auth := dynamic.ForwardAuth{
		Address: "http://auth.example.com/verify",
		Service: "auth@file",
	}

	_, err := NewForward(t.Context(), nil, auth, mockServiceBuilder{handler: http.NotFoundHandler()}, "authTest")
	require.Error(t, err)
}

func TestForwardAuthPathRequiresService(t *testing.T) {
	auth := dynamic.ForwardAuth{
		Address: "http://auth.example.com",
		Path:    "/verify",
	}

	_, err := NewForward(t.Context(), nil, auth, nil, "authTest")
	require.Error(t, err)
}

func TestForwardAuthServiceBuilderError(t *testing.T) {
	auth := dynamic.ForwardAuth{Service: "auth@file"}

	_, err := NewForward(t.Context(), nil, auth, mockServiceBuilder{err: errors.New("boom")}, "authTest")
	require.Error(t, err)
}

func TestForwardAuthServiceMaxResponseBodySize(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "this body is definitely too large")
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler should not be called")
	})

	maxResponseBodySize := int64(4)
	auth := dynamic.ForwardAuth{
		Service:             "auth@file",
		MaxResponseBodySize: &maxResponseBodySize,
	}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
}

func TestForwardAuthServiceRelativeRedirect(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/login?rd=%2Fdashboard")
		w.WriteHeader(http.StatusFound)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler should not be called")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file"}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.Equal(t, "/login?rd=%2Fdashboard", res.Header.Get("Location"))
}

// TestForwardAuthServiceRelativeRedirectTLS ensures a relative Location is not resolved against the
// http placeholder URL, which would downgrade an HTTPS request to plaintext.
func TestForwardAuthServiceRelativeRedirectTLS(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/login")
		w.WriteHeader(http.StatusFound)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler should not be called")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file"}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewTLSServer(middleware)
	t.Cleanup(ts.Close)

	client := ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusFound, res.StatusCode)

	location := res.Header.Get("Location")
	assert.Equal(t, "/login", location)
	assert.NotContains(t, location, "http://")
}

// TestForwardAuthServiceRequestShape ensures the authentication request handed to the service is
// shaped like a server-side request: the service handler is a handler, not an http.Client.
func TestForwardAuthServiceRequestShape(t *testing.T) {
	var gotBodyNil bool
	var gotRequestURI string

	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBodyNil = r.Body == nil
		gotRequestURI = r.RequestURI
		w.WriteHeader(http.StatusOK)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file", Path: "/verify?a=b"}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.False(t, gotBodyNil)
	assert.Equal(t, "/verify?a=b", gotRequestURI)
}

func TestForwardAuthServiceResponseWriterInterfaces(t *testing.T) {
	authService := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, isFlusher := w.(http.Flusher)
		_, isHijacker := w.(http.Hijacker)
		assert.True(t, isFlusher, "recorder must implement http.Flusher")
		assert.True(t, isHijacker, "recorder must implement http.Hijacker")

		w.Header().Set("X-Auth-User", "user@example.com")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "chunk-1")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "chunk-2")

		_, _, err := w.(http.Hijacker).Hijack()
		require.Error(t, err)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "user@example.com", r.Header.Get("X-Auth-User"))
		fmt.Fprintln(w, "traefik")
	})

	auth := dynamic.ForwardAuth{Service: "auth@file", AuthResponseHeaders: []string{"X-Auth-User"}}

	middleware, err := NewForward(t.Context(), next, auth, mockServiceBuilder{handler: authService}, "authTest")
	require.NoError(t, err)

	ts := httptest.NewServer(middleware)
	t.Cleanup(ts.Close)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "traefik\n", string(body))
}
