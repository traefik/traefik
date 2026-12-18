package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/proxy/httputil"
	"github.com/traefik/traefik/v3/pkg/server/service"
	"github.com/traefik/traefik/v3/pkg/tcp"
	th "github.com/traefik/traefik/v3/pkg/testhelpers"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"golang.org/x/net/http2"
)

const (
	// sentBody is the body the client actually sends.
	sentBody = "[]"
	// declaredBody is the Content-Length the client announces, as curl does with
	// --data '[]' -H 'Content-Length: 5'.
	declaredBody = 5

	backendBody = "oops something went wrong"
)

// backendRecord is what the proxied service saw for the last request it handled.
type backendRecord struct {
	mu sync.Mutex

	reached       bool
	contentLength int64
	body          string
	bodyReadErr   string
}

func (b *backendRecord) set(reached bool, contentLength int64, body, bodyReadErr string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.reached = reached
	b.contentLength = contentLength
	b.body = body
	b.bodyReadErr = bodyReadErr
}

func (b *backendRecord) snapshot() (bool, int64, string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.reached, b.contentLength, b.body, b.bodyReadErr
}

// newBackend is the faulty service of the bug report: it always answers 400, whatever the request,
// and records how much of the declared body it could read.
func newBackend(t *testing.T) (*httptest.Server, *backendRecord) {
	t.Helper()

	record := &backendRecord{}

	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)

		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		record.set(true, req.ContentLength, string(body), errMsg)

		rw.WriteHeader(http.StatusBadRequest)
		_, _ = rw.Write([]byte(backendBody))
	}))
	backend.Start()
	t.Cleanup(func() {
		backend.CloseClientConnections()
		backend.Close()
	})

	return backend, record
}

// startProxiedEntrypoint wires the routing chain the way a user configuration does — an entry
// point, a router, a load-balanced service — and starts it in the order Traefik starts it.
func startProxiedEntrypoint(t *testing.T, backendURL string, withTLS bool) *TCPEntryPoint {
	t.Helper()

	staticConfiguration := static.Configuration{
		EntryPoints: map[string]*static.EntryPoint{"web": {Address: "127.0.0.1:0"}},
	}
	staticConfiguration.EntryPoints["web"].SetDefaults()
	staticConfiguration.EntryPoints["web"].Transport.LifeCycle.GraceTimeOut = ptypes.Duration(100 * time.Millisecond)

	dynamicConfiguration := th.BuildConfiguration(
		th.WithRouters(
			th.WithRouter("foo",
				th.WithEntryPoints("web"),
				th.WithServiceName("bar"),
				th.WithRule("Host(`localhost`) && Path(`/badrequest`)")),
		),
		th.WithServices(
			th.WithService("bar", th.WithServiceServersLoadBalancer(th.WithServers(th.WithServer(backendURL)))),
		),
	)
	if withTLS {
		dynamicConfiguration.Routers["foo"].TLS = &dynamic.RouterTLSConfig{}
	}

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	proxyBuilder := httputil.NewProxyBuilder(transportManager, nil)

	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, map[string]traefiktls.Options{"default": traefiktls.DefaultTLSOptions}, nil)

	managerFactory := service.NewManagerFactory(staticConfiguration, nil, nil, transportManager, proxyBuilder, nil, tlsManager)

	dialerManager := tcp.NewDialerManager(nil)
	dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})

	routerFactory, err := NewRouterFactory(staticConfiguration, managerFactory, tlsManager, nil, nil, dialerManager)
	require.NoError(t, err)

	// The routing configuration goes through the same processing as the one the configuration
	// watcher does before handing it over to the router factory.
	conf := mergeConfiguration(dynamic.Configurations{"file": {HTTP: dynamicConfiguration}}, nil)
	conf = applyModel(conf)
	if conf.HTTP != nil {
		conf.HTTP.Routers = resolveHTTPTLSOptions(conf.HTTP.Routers, false)
	}

	routers, _ := routerFactory.CreateRouters(runtime.NewConfig(conf))

	entryPoint, err := NewTCPEntryPoint(t.Context(), "web", staticConfiguration.EntryPoints["web"], nil, nil)
	require.NoError(t, err)

	go entryPoint.Start(t.Context())
	entryPoint.SwitchRouter(routers["web"])

	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", entryPoint.listener.Addr().String())
		if err != nil {
			return false
		}
		return conn.Close() == nil
	}, 10*time.Second, 20*time.Millisecond, "entry point never started")

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		entryPoint.Shutdown(ctx)
	})

	return entryPoint
}

// entryPointHost maps the randomly bound listener on a stable, SNI friendly authority.
func entryPointHost(entryPoint *TCPEntryPoint) string {
	_, port, err := net.SplitHostPort(entryPoint.listener.Addr().String())
	if err != nil {
		panic(err)
	}

	return net.JoinHostPort("localhost", port)
}

// h2Client is an HTTP/2 client able to talk h2c, or h2 over TLS through ALPN.
func h2Client(withTLS bool) *http.Client {
	return &http.Client{
		Transport: &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				if withTLS {
					dialer := &tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}}}
					return dialer.DialContext(ctx, network, addr)
				}

				var d net.Dialer
				return d.DialContext(ctx, network, addr)
			},
		},
	}
}

// putWithWrongContentLength sends an HTTP/2 PUT which announces declaredBody bytes but sends two,
// the request curl makes with --http2 --data '[]' -H 'Content-Length: 5'.
func putWithWrongContentLength(t *testing.T, entryPoint *TCPEntryPoint, withTLS bool) (*http.Response, error) {
	t.Helper()

	client := h2Client(withTLS)
	t.Cleanup(client.CloseIdleConnections)

	scheme := "http"
	if withTLS {
		scheme = "https"
	}

	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("%s://%s/badrequest", scheme, entryPointHost(entryPoint)), io.NopCloser(strings.NewReader(sentBody)))
	if err != nil {
		return nil, err
	}
	req.ContentLength = declaredBody

	return client.Do(req.WithContext(t.Context()))
}

func readResponse(resp *http.Response) (int, string, error) {
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, "", err
	}

	return resp.StatusCode, string(body), nil
}

// TestHTTP2WrongContentLengthH2C sends an HTTP/2 request declaring more bytes than it sends to a
// plain HTTP/2 entry point, and expects Traefik's own 400: the request is malformed, so the
// response of the proxied service is not relayed.
func TestHTTP2WrongContentLengthH2C(t *testing.T) {
	t.Parallel()

	backend, record := newBackend(t)
	entryPoint := startProxiedEntrypoint(t, backend.URL, false)

	resp, err := putWithWrongContentLength(t, entryPoint, false)
	require.NoError(t, err)

	statusCode, body, err := readResponse(resp)
	require.NoError(t, err)

	reached, contentLength, gotBody, readErr := record.snapshot()
	t.Logf("backend reached=%v content-length=%d body=%q read-error=%q", reached, contentLength, gotBody, readErr)

	assert.Equal(t, http.StatusBadRequest, statusCode)
	assert.Equal(t, http.StatusText(http.StatusBadRequest), body)
}

// TestHTTP2WrongContentLengthTLS sends the same request as TestHTTP2WrongContentLengthH2C over a
// TLS connection which negotiates h2 through ALPN, the setup of the bug report.
func TestHTTP2WrongContentLengthTLS(t *testing.T) {
	t.Parallel()

	backend, record := newBackend(t)
	entryPoint := startProxiedEntrypoint(t, backend.URL, true)

	resp, err := putWithWrongContentLength(t, entryPoint, true)
	require.NoError(t, err)

	statusCode, body, err := readResponse(resp)
	require.NoError(t, err)

	reached, contentLength, gotBody, readErr := record.snapshot()
	t.Logf("backend reached=%v content-length=%d body=%q read-error=%q", reached, contentLength, gotBody, readErr)

	assert.Equal(t, http.StatusBadRequest, statusCode)
	assert.Equal(t, http.StatusText(http.StatusBadRequest), body)
}

// TestHTTP2MatchingContentLengthReachesBackend is the control of the reproductions: when the body
// matches the declared content-length, the very same wiring forwards the response of the service.
func TestHTTP2MatchingContentLengthReachesBackend(t *testing.T) {
	t.Parallel()

	backend, record := newBackend(t)
	entryPoint := startProxiedEntrypoint(t, backend.URL, false)

	client := h2Client(false)
	t.Cleanup(client.CloseIdleConnections)

	req, err := http.NewRequest(http.MethodPut, "http://"+entryPointHost(entryPoint)+"/badrequest", strings.NewReader(sentBody))
	require.NoError(t, err)

	resp, err := client.Do(req.WithContext(t.Context()))
	require.NoError(t, err)

	statusCode, body, err := readResponse(resp)
	require.NoError(t, err)

	assert.Equal(t, http.StatusBadRequest, statusCode)
	assert.Equal(t, backendBody, body)

	reached, contentLength, gotBody, readErr := record.snapshot()
	assert.True(t, reached)
	assert.EqualValues(t, len(sentBody), contentLength)
	assert.Equal(t, sentBody, gotBody)
	assert.Empty(t, readErr)
}

// TestHTTP1WrongContentLengthIsNotAnswered covers the other half of the bug report: over HTTP/1.1
// the same request must keep hanging instead of being answered by Traefik.
func TestHTTP1WrongContentLengthIsNotAnswered(t *testing.T) {
	t.Parallel()

	backend, _ := newBackend(t)
	entryPoint := startProxiedEntrypoint(t, backend.URL, false)

	conn, err := net.Dial("tcp", entryPoint.listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()

	request := "PUT /badrequest HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Content-Type: application/x-www-form-urlencoded\r\n" +
		fmt.Sprintf("Content-Length: %d\r\n", declaredBody) +
		"\r\n" +
		sentBody

	_, err = conn.Write([]byte(request))
	require.NoError(t, err)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))

	out := make([]byte, 1)
	_, err = conn.Read(out)

	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	assert.True(t, netErr.Timeout(), "traefik answered %q", string(out))

	// The entry point has to be alive: the hang comes from the missing body bytes, not from a dead server.
	client := h2Client(false)
	t.Cleanup(client.CloseIdleConnections)

	valid, err := http.NewRequest(http.MethodPut, "http://"+entryPointHost(entryPoint)+"/badrequest", strings.NewReader(sentBody))
	require.NoError(t, err)

	resp, err := client.Do(valid.WithContext(t.Context()))
	require.NoError(t, err)

	statusCode, _, err := readResponse(resp)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, statusCode)
}

// TestHTTP2UnreachableBackendStillBadGateway pins the status code a genuine gateway failure keeps
// on returning over HTTP/2, so that a fix on the declared content-length path stays targeted.
func TestHTTP2UnreachableBackendStillBadGateway(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := listener.Addr().String()
	require.NoError(t, listener.Close())

	entryPoint := startProxiedEntrypoint(t, "http://"+deadAddr, false)

	client := h2Client(false)
	t.Cleanup(client.CloseIdleConnections)

	req, err := http.NewRequest(http.MethodGet, "http://"+entryPointHost(entryPoint)+"/badrequest", http.NoBody)
	require.NoError(t, err)

	resp, err := client.Do(req.WithContext(t.Context()))
	require.NoError(t, err)

	statusCode, body, err := readResponse(resp)
	require.NoError(t, err)

	assert.Equal(t, http.StatusBadGateway, statusCode)
	assert.Equal(t, "Bad Gateway", body)
}
