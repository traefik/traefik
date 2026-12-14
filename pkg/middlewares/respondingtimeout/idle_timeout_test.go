package respondingtimeout

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

const testIdle = 200 * time.Millisecond

// idleServer serves handler behind router timeouts of zero and idle timeouts of testIdle, as the ingress-nginx
// provider sets them, on a server with the given entrypoint timeouts.
func idleServer(t *testing.T, http2 bool, entrypoint time.Duration, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	h, err := WrapHandler(dynamic.RouterRespondingTimeouts{
		ReadTimeout:      new(ptypes.Duration(0)),
		WriteTimeout:     new(ptypes.Duration(0)),
		ReadIdleTimeout:  ptypes.Duration(testIdle),
		WriteIdleTimeout: ptypes.Duration(testIdle),
	})(handler)
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout = entrypoint
	srv.Config.WriteTimeout = entrypoint
	srv.EnableHTTP2 = http2
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

func protocolName(http2 bool) string {
	if http2 {
		return "HTTP/2"
	}

	return "HTTP/1.1"
}

// echo answers with the request body, or 400 with the read error.
func echo(rw http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(rw, "read: "+err.Error(), http.StatusBadRequest)
		return
	}

	_, _ = rw.Write([]byte("ok:" + string(body)))
}

// trickle sends parts, waiting gap before each part after the first.
func trickle(gap time.Duration, parts ...string) io.Reader {
	pr, pw := io.Pipe()
	go func() {
		for i, p := range parts {
			if i > 0 {
				time.Sleep(gap)
			}
			if _, err := pw.Write([]byte(p)); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()

	return pr
}

func post(t *testing.T, srv *httptest.Server, body io.Reader) (string, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, body)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	got, err := io.ReadAll(resp.Body)

	return string(got), err
}

// A body that keeps arriving is read for as long as it takes: the idle timeout is not a deadline for the whole body.
func TestIdleReadServesASlowBodyThatKeepsArriving(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(protocolName(http2), func(t *testing.T) {
			srv := idleServer(t, http2, 0, echo)

			parts := strings.Split("abcdefgh", "")
			got, err := post(t, srv, trickle(testIdle/2, parts...))
			require.NoError(t, err)
			assert.Equal(t, "ok:abcdefgh", got)
		})
	}
}

// A read of the body that waits longer than the idle timeout ends the request, as client_body_timeout does.
func TestIdleReadEndsABodyThatStops(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(protocolName(http2), func(t *testing.T) {
			srv := idleServer(t, http2, 0, echo)

			got, err := post(t, srv, trickle(4*testIdle, "a", "b"))
			if err == nil {
				assert.NotEqual(t, "ok:ab", got, "a body quiet for longer than the idle timeout must not be read")
				assert.True(t, strings.HasPrefix(got, "read: "), got)
			}
		})
	}
}

// A response that is quiet between two writes is not cut: the deadline is armed only while a write waits.
// Over HTTP/2 a deadline left armed would reset the stream while it is quiet.
func TestIdleWriteKeepsAQuietStream(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(protocolName(http2), func(t *testing.T) {
			srv := idleServer(t, http2, 0, func(rw http.ResponseWriter, _ *http.Request) {
				for _, part := range []string{"a", "b", "c"} {
					_, _ = rw.Write([]byte(part))
					require.NoError(t, http.NewResponseController(rw).Flush())
					time.Sleep(3 * testIdle)
				}
			})

			resp, err := srv.Client().Get(srv.URL)
			require.NoError(t, err)
			defer resp.Body.Close()

			got, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, "abc", string(got))
		})
	}
}

// A write that waits longer than the idle timeout, because the client does not read, fails, as send_timeout does.
func TestIdleWriteEndsAClientThatStopsReading(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		t.Run(protocolName(http2), func(t *testing.T) {
			var writeErr atomic.Value
			done := make(chan struct{})

			srv := idleServer(t, http2, 0, func(rw http.ResponseWriter, _ *http.Request) {
				defer close(done)

				chunk := bytes.Repeat([]byte("x"), 64<<10)
				for range 1 << 12 { // up to 256 MiB, far more than the buffers on the way
					if _, err := rw.Write(chunk); err != nil {
						writeErr.Store(err)
						return
					}
					if err := http.NewResponseController(rw).Flush(); err != nil {
						writeErr.Store(err)
						return
					}
				}
			})

			resp, err := srv.Client().Get(srv.URL)
			require.NoError(t, err)
			defer resp.Body.Close()
			// The client reads nothing more.

			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the handler is still writing to a client that does not read")
			}

			err, _ = writeErr.Load().(error)
			require.Error(t, err, "a write to a client that does not read must fail")
		})
	}
}

// Over HTTP/1 the idle deadline armed for the last write of a response must not be left for the next request of the
// connection, which another router (an IngressRoute, say) may serve without any deadline of its own. net/http
// sets a write deadline for each request only when the server has a WriteTimeout, so both cases are checked.
func TestIdleWriteLeavesNoDeadlineForTheNextRequest(t *testing.T) {
	for _, entrypoint := range []time.Duration{0, time.Minute} {
		t.Run("entrypoint writeTimeout "+entrypoint.String(), func(t *testing.T) {
			ok := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write([]byte("ok")) })

			lifted, err := WrapHandler(dynamic.RouterRespondingTimeouts{
				ReadTimeout:      new(ptypes.Duration(0)),
				WriteTimeout:     new(ptypes.Duration(0)),
				ReadIdleTimeout:  ptypes.Duration(testIdle),
				WriteIdleTimeout: ptypes.Duration(testIdle),
			})(ok)
			require.NoError(t, err)

			mux := http.NewServeMux()
			mux.Handle("/lifted", lifted)
			mux.Handle("/plain", ok)

			srv := httptest.NewUnstartedServer(mux)
			srv.Config.WriteTimeout = entrypoint
			srv.StartTLS()
			t.Cleanup(srv.Close)

			client := srv.Client()
			for i, path := range []string{"/lifted", "/plain"} {
				if i > 0 {
					time.Sleep(3 * testIdle)
				}

				var reused bool
				ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
					GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused },
				})
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
				require.NoError(t, err)

				resp, err := client.Do(req)
				require.NoError(t, err, path)
				got, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				require.NoError(t, err, path)
				assert.Equal(t, "ok", string(got), path)
				if i > 0 {
					assert.True(t, reused, "the second request must reuse the connection, or it proves nothing")
				}
			}
		})
	}
}

// CONNECT and protocol switches are left alone: the handler hijacks the connection.
func TestIdleLeavesHijackingRequestsAlone(t *testing.T) {
	var wrapped atomic.Bool
	h := wrapIdle(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, ok := rw.(*idleWriter)
		wrapped.Store(ok)
	}), testIdle, testIdle)

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodConnect, "https://example.com:443", nil),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "https://example.com/ws", nil)
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			return r
		}(),
	} {
		h.ServeHTTP(httptest.NewRecorder(), req)
		assert.False(t, wrapped.Load(), req.Method+" "+req.URL.String())
	}

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "https://example.com/", nil))
	assert.True(t, wrapped.Load(), "an ordinary request is wrapped")
}

func TestIdleZeroChangesNothing(t *testing.T) {
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

	h, err := WrapHandler(dynamic.RouterRespondingTimeouts{})(next)
	require.NoError(t, err)
	_, isIdle := h.(*idleHandler)
	assert.False(t, isIdle, "no timeout of any kind wraps nothing")

	_, isIdle = wrapIdle(next, 0, 0).(*idleHandler)
	assert.False(t, isIdle)
}
