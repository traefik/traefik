package retry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	proxyhttputil "github.com/traefik/traefik/v3/pkg/proxy/httputil"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
)

func TestRetry(t *testing.T) {
	testCases := []struct {
		desc                  string
		config                dynamic.Retry
		wantRetryAttempts     int
		wantResponseStatus    int
		amountFaultyEndpoints int
	}{
		{
			desc:                  "no retry on success",
			config:                dynamic.Retry{Attempts: 5},
			wantRetryAttempts:     0,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 0,
		},
		{
			desc:                  "no retry on success with backoff",
			config:                dynamic.Retry{Attempts: 5, InitialInterval: ptypes.Duration(time.Microsecond * 50)},
			wantRetryAttempts:     0,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 0,
		},
		{
			desc:                  "no retry when max request attempts is one",
			config:                dynamic.Retry{Attempts: 1},
			wantRetryAttempts:     0,
			wantResponseStatus:    http.StatusBadGateway,
			amountFaultyEndpoints: 1,
		},
		{
			desc:                  "no retry when max request attempts is one with backoff",
			config:                dynamic.Retry{Attempts: 1, InitialInterval: ptypes.Duration(time.Microsecond * 50)},
			wantRetryAttempts:     0,
			wantResponseStatus:    http.StatusBadGateway,
			amountFaultyEndpoints: 1,
		},
		{
			desc:                  "one retry when one server is faulty",
			config:                dynamic.Retry{Attempts: 2},
			wantRetryAttempts:     1,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 1,
		},
		{
			desc:                  "one retry when one server is faulty with backoff",
			config:                dynamic.Retry{Attempts: 2, InitialInterval: ptypes.Duration(time.Microsecond * 50)},
			wantRetryAttempts:     1,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 1,
		},
		{
			desc:                  "two retries when two servers are faulty",
			config:                dynamic.Retry{Attempts: 3},
			wantRetryAttempts:     2,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 2,
		},
		{
			desc:                  "two retries when two servers are faulty with backoff",
			config:                dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Microsecond * 50)},
			wantRetryAttempts:     2,
			wantResponseStatus:    http.StatusOK,
			amountFaultyEndpoints: 2,
		},
		{
			desc:                  "max attempts exhausted delivers the 5xx response",
			config:                dynamic.Retry{Attempts: 3},
			wantRetryAttempts:     2,
			wantResponseStatus:    http.StatusBadGateway,
			amountFaultyEndpoints: 3,
		},
		{
			desc:                  "max attempts exhausted delivers the 5xx response with backoff",
			config:                dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Microsecond * 50)},
			wantRetryAttempts:     2,
			wantResponseStatus:    http.StatusBadGateway,
			amountFaultyEndpoints: 3,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			retryAttempts := 0
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				retryAttempts++

				if retryAttempts > test.amountFaultyEndpoints {
					// This signals that request headers have been sent to the backend.
					if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
						trace.WroteHeaders()
					}

					rw.WriteHeader(http.StatusOK)
					return
				}

				rw.WriteHeader(http.StatusBadGateway)
			})

			retryListener := &countingRetryListener{}
			retryHandler, err := New(t.Context(), WrapHandler(next), test.config, retryListener, "traefikTest")
			require.NoError(t, err)

			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://localhost:3000/ok", nil)

			retryHandler.ServeHTTP(recorder, req)

			assert.Equal(t, test.wantResponseStatus, recorder.Code)
			assert.Equal(t, test.wantRetryAttempts, retryListener.timesCalled)
		})
	}
}

func TestRetryEmptyServerList(t *testing.T) {
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// This signals that request headers have been sent to the backend.
		if trace := httptrace.ContextClientTrace(r.Context()); trace != nil {
			trace.WroteHeaders()
		}

		rw.WriteHeader(http.StatusServiceUnavailable)
	})

	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), WrapHandler(next), dynamic.Retry{Attempts: 3}, retryListener, "traefikTest")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost:3000/ok", nil)

	retry.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Equal(t, 0, retryListener.timesCalled)
}

func TestMultipleRetriesShouldNotLooseHeaders(t *testing.T) {
	attempt := 0
	expectedHeaderValue := "bar"

	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		headerName := fmt.Sprintf("X-Foo-Test-%d", attempt)
		rw.Header().Add(headerName, expectedHeaderValue)
		if attempt < 2 {
			attempt++
			return
		}

		// This signals that request headers have been sent to the backend.
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
			trace.WroteHeaders()
		}

		// And we decide to answer to client.
		rw.WriteHeader(http.StatusNoContent)
	})

	retry, err := New(t.Context(), WrapHandler(next), dynamic.Retry{Attempts: 3}, &countingRetryListener{}, "traefikTest")
	require.NoError(t, err)

	res := httptest.NewRecorder()
	retry.ServeHTTP(res, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody))

	// The third header attempt is kept.
	headerValue := res.Header().Get("X-Foo-Test-2")
	assert.Equal(t, expectedHeaderValue, headerValue)

	// Validate that we don't have headers from previous attempts
	for i := range attempt {
		headerName := fmt.Sprintf("X-Foo-Test-%d", i)
		headerValue = res.Header().Get(headerName)
		if headerValue != "" {
			t.Errorf("Expected no value for header %s, got %s", headerName, headerValue)
		}
	}
}

func TestRetryShouldNotLooseHeadersOnWrite(t *testing.T) {
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.Header().Add("X-Foo-Test", "bar")

		// This signals that request headers have been sent to the backend.
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
			trace.WroteHeaders()
		}

		// And we decide to answer to client without calling WriteHeader.
		_, err := rw.Write([]byte("bar"))
		require.NoError(t, err)
	})

	retry, err := New(t.Context(), WrapHandler(next), dynamic.Retry{Attempts: 3}, &countingRetryListener{}, "traefikTest")
	require.NoError(t, err)

	res := httptest.NewRecorder()
	retry.ServeHTTP(res, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody))

	headerValue := res.Header().Get("X-Foo-Test")
	assert.Equal(t, "bar", headerValue)
}

func TestRetryShouldNotRetryWhenProxyNotReached(t *testing.T) {
	// Simulates a middleware (e.g. BasicAuth) short-circuiting the chain with a 401
	// before the request reaches the backend proxy: such a response is not a network
	// error and must not trigger the network-error retry.
	callCount := 0
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++
		rw.WriteHeader(http.StatusUnauthorized)
	})

	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), next, dynamic.Retry{Attempts: 3}, retryListener, "traefikTest")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	retry.ServeHTTP(recorder, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody))

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Equal(t, 1, callCount)
	assert.Equal(t, 0, retryListener.timesCalled)
}

func TestRetryOnStatusWhenProxyNotReached(t *testing.T) {
	// A middleware emitting a retriable status code short-circuits the chain before
	// reaching the backend proxy. Unlike the network-error retry, the status-code retry
	// must still trigger regardless of who produced the response.
	callCount := 0
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		callCount++
		if callCount == 1 {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		rw.WriteHeader(http.StatusOK)
	})

	config := dynamic.Retry{Attempts: 3, Status: []string{"503"}, MaxRequestBodyBytes: new(int64(1024))}
	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), next, config, retryListener, "traefikTest")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	retry.ServeHTTP(recorder, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody))

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 2, callCount)
	assert.Equal(t, 1, retryListener.timesCalled)
}

func TestRetryContextDone(t *testing.T) {
	testCases := []struct {
		desc           string
		config         dynamic.Retry
		deadline       bool
		cancelInNext   bool
		wantStatusCode int
	}{
		{
			desc:           "canceled before the first attempt",
			config:         dynamic.Retry{Attempts: 3},
			wantStatusCode: proxyhttputil.StatusClientClosedRequest,
		},
		{
			desc:           "canceled before the first attempt with back-off",
			config:         dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Hour)},
			wantStatusCode: proxyhttputil.StatusClientClosedRequest,
		},
		{
			desc:           "canceled during the first attempt",
			config:         dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Hour)},
			cancelInNext:   true,
			wantStatusCode: proxyhttputil.StatusClientClosedRequest,
		},
		{
			desc:           "canceled with a retriable status code",
			config:         dynamic.Retry{Attempts: 3, Status: []string{"499"}},
			wantStatusCode: proxyhttputil.StatusClientClosedRequest,
		},
		{
			desc:           "deadline exceeded",
			config:         dynamic.Retry{Attempts: 3},
			deadline:       true,
			wantStatusCode: http.StatusGatewayTimeout,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var ctx context.Context
			var cancel context.CancelFunc
			if test.deadline {
				ctx, cancel = context.WithDeadline(t.Context(), time.Now())
			} else {
				ctx, cancel = context.WithCancel(t.Context())
			}
			t.Cleanup(cancel)

			if !test.cancelInNext {
				cancel()
			}

			var callCount int
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				callCount++

				if test.cancelInNext {
					cancel()
				}

				// Answers as the proxy does when the request context is done.
				proxyhttputil.ErrorHandler(rw, req, req.Context().Err())
			})

			retryListener := &countingRetryListener{}
			retry, err := New(t.Context(), WrapHandler(next), test.config, retryListener, "traefikTest")
			require.NoError(t, err)

			recorder := httptest.NewRecorder()
			retry.ServeHTTP(recorder, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody).WithContext(ctx))

			assert.Equal(t, test.wantStatusCode, recorder.Code)
			assert.Equal(t, 1, callCount)
			assert.Equal(t, 0, retryListener.timesCalled)
		})
	}
}

func TestRetryContextCanceledDuringBackoff(t *testing.T) {
	testCases := []struct {
		desc            string
		config          dynamic.Retry
		writeStatusCode int
		wantStatusCode  int
	}{
		{
			desc:            "canceled after a retriable status code was suppressed",
			config:          dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Hour), Status: []string{"503"}},
			writeStatusCode: http.StatusServiceUnavailable,
			wantStatusCode:  http.StatusServiceUnavailable,
		},
		{
			desc:           "canceled after the next handler returned without writing",
			config:         dynamic.Retry{Attempts: 3, InitialInterval: ptypes.Duration(time.Hour)},
			wantStatusCode: http.StatusBadGateway,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			var callCount int
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				callCount++

				if test.writeStatusCode != 0 {
					// The context is still live here, so this response is
					// suppressed in favor of a retry.
					rw.WriteHeader(test.writeStatusCode)
				}

				// Canceling now stops the back-off before another attempt
				// can write a response.
				cancel()
			})

			retryListener := &countingRetryListener{}
			retry, err := New(t.Context(), WrapHandler(next), test.config, retryListener, "traefikTest")
			require.NoError(t, err)

			recorder := httptest.NewRecorder()
			retry.ServeHTTP(recorder, testhelpers.MustNewRequest(http.MethodGet, "http://test", http.NoBody).WithContext(ctx))

			assert.Equal(t, test.wantStatusCode, recorder.Code)
			assert.Equal(t, http.StatusText(test.wantStatusCode)+"\n", recorder.Body.String())
			assert.Equal(t, 1, callCount)
			assert.Equal(t, 0, retryListener.timesCalled)
		})
	}
}

func TestRetryWithFlush(t *testing.T) {
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
		_, err := rw.Write([]byte("FULL "))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
		}
		rw.(http.Flusher).Flush()
		_, err = rw.Write([]byte("DATA"))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
		}
	})

	retry, err := New(t.Context(), next, dynamic.Retry{Attempts: 1}, &countingRetryListener{}, "traefikTest")
	require.NoError(t, err)

	responseRecorder := httptest.NewRecorder()

	retry.ServeHTTP(responseRecorder, &http.Request{})

	assert.Equal(t, "FULL DATA", responseRecorder.Body.String())
}

func TestRetryWebsocket(t *testing.T) {
	testCases := []struct {
		desc                   string
		maxRequestAttempts     int
		expectedRetryAttempts  int
		expectedResponseStatus int
		expectedError          bool
		amountFaultyEndpoints  int
	}{
		{
			desc:                   "Switching ok after 2 retries",
			maxRequestAttempts:     3,
			expectedRetryAttempts:  2,
			amountFaultyEndpoints:  2,
			expectedResponseStatus: http.StatusSwitchingProtocols,
		},
		{
			desc:                   "Switching ok on the first attempt is not retried",
			maxRequestAttempts:     3,
			expectedRetryAttempts:  0,
			amountFaultyEndpoints:  0,
			expectedResponseStatus: http.StatusSwitchingProtocols,
		},
		{
			desc:                   "Switching ok on an intermediate attempt is not retried",
			maxRequestAttempts:     3,
			expectedRetryAttempts:  1,
			amountFaultyEndpoints:  1,
			expectedResponseStatus: http.StatusSwitchingProtocols,
		},
		{
			desc:                   "Switching failed",
			maxRequestAttempts:     2,
			expectedRetryAttempts:  1,
			amountFaultyEndpoints:  2,
			expectedResponseStatus: http.StatusBadGateway,
			expectedError:          true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			retryAttempts := 0
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				retryAttempts++

				if retryAttempts > test.amountFaultyEndpoints {
					// This signals that request headers have been sent to the backend.
					if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
						trace.WroteHeaders()
					}

					upgrader := websocket.Upgrader{}
					_, err := upgrader.Upgrade(rw, req, nil)
					if err != nil {
						http.Error(rw, err.Error(), http.StatusInternalServerError)
					}
					return
				}

				rw.WriteHeader(http.StatusBadGateway)
			})

			retryListener := &countingRetryListener{}
			retryH, err := New(t.Context(), WrapHandler(next), dynamic.Retry{Attempts: test.maxRequestAttempts}, retryListener, "traefikTest")
			require.NoError(t, err)

			retryServer := httptest.NewServer(retryH)

			url := strings.Replace(retryServer.URL, "http", "ws", 1)
			_, response, err := websocket.DefaultDialer.Dial(url, nil)

			if !test.expectedError {
				require.NoError(t, err)
			}

			assert.Equal(t, test.expectedResponseStatus, response.StatusCode)
			assert.Equal(t, test.expectedRetryAttempts, retryListener.timesCalled)
		})
	}
}

// This test is an adapted version of net/http/httputil.Test1xxResponses test.
func Test1xxResponses(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Link", "</style.css>; rel=preload; as=style")
		h.Add("Link", "</script.js>; rel=preload; as=script")
		w.WriteHeader(http.StatusEarlyHints)

		h.Add("Link", "</foo.js>; rel=preload; as=script")
		w.WriteHeader(http.StatusProcessing)

		_, _ = w.Write([]byte("Hello"))
	})

	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), next, dynamic.Retry{Attempts: 1}, retryListener, "traefikTest")
	require.NoError(t, err)

	server := httptest.NewServer(retry)
	t.Cleanup(server.Close)
	frontendClient := server.Client()

	checkLinkHeaders := func(t *testing.T, expected, got []string) {
		t.Helper()

		if len(expected) != len(got) {
			t.Errorf("Expected %d link headers; got %d", len(expected), len(got))
		}

		for i := range expected {
			if i >= len(got) {
				t.Errorf("Expected %q link header; got nothing", expected[i])

				continue
			}

			if expected[i] != got[i] {
				t.Errorf("Expected %q link header; got %q", expected[i], got[i])
			}
		}
	}

	var respCounter uint8
	trace := &httptrace.ClientTrace{
		Got1xxResponse: func(code int, header textproto.MIMEHeader) error {
			switch code {
			case http.StatusEarlyHints:
				checkLinkHeaders(t, []string{"</style.css>; rel=preload; as=style", "</script.js>; rel=preload; as=script"}, header["Link"])
			case http.StatusProcessing:
				checkLinkHeaders(t, []string{"</style.css>; rel=preload; as=style", "</script.js>; rel=preload; as=script", "</foo.js>; rel=preload; as=script"}, header["Link"])
			default:
				t.Error("Unexpected 1xx response")
			}

			respCounter++

			return nil
		},
	}
	req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), trace), http.MethodGet, server.URL, nil)

	res, err := frontendClient.Do(req)
	assert.NoError(t, err)

	defer res.Body.Close()

	if respCounter != 2 {
		t.Errorf("Expected 2 1xx responses; got %d", respCounter)
	}
	checkLinkHeaders(t, []string{"</style.css>; rel=preload; as=style", "</script.js>; rel=preload; as=script", "</foo.js>; rel=preload; as=script"}, res.Header["Link"])

	body, _ := io.ReadAll(res.Body)
	if string(body) != "Hello" {
		t.Errorf("Read body %q; want Hello", body)
	}

	assert.Equal(t, 0, retryListener.timesCalled)
}

// countingRetryListener is a Listener implementation to count the times the Retried fn is called.
type countingRetryListener struct {
	timesCalled int
}

func (l *countingRetryListener) Retried(req *http.Request, attempt int) {
	l.timesCalled++
}

func TestRetryHTTPStatusCodes(t *testing.T) {
	testCases := []struct {
		desc                string
		config              dynamic.Retry
		responseStatusCodes []int
		requestMethod       string
		requestBody         string
		responseDelay       time.Duration
		amountOfTCPFailures int
		flush               bool
		wantRetryAttempts   int
		wantResponseStatus  int
	}{
		{
			desc: "retry on single 503 status code",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"503"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusOK},
			requestBody:         "test request body",
			wantRetryAttempts:   1,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "retry on range of 5xx status codes",
			config: dynamic.Retry{
				Attempts:            4,
				Status:              []string{"500-599"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusOK},
			requestBody:         "test request body",
			wantRetryAttempts:   3,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "retry on 503 status code with flush",
			config: dynamic.Retry{
				Attempts: 3,
				Status:   []string{"503"},
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusNotFound},
			flush:               true,
			wantRetryAttempts:   1,
			wantResponseStatus:  http.StatusNotFound,
		},
		{
			desc: "retry on multiple specific status codes",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"502", "503", "504"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusBadGateway, http.StatusOK},
			requestBody:         "test request body",
			wantRetryAttempts:   1,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "no retry on non-matching status code",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"503"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusInternalServerError},
			wantRetryAttempts:   0,
			wantResponseStatus:  http.StatusInternalServerError,
		},
		{
			desc: "exhaust all attempts with matching status codes",
			config: dynamic.Retry{
				Attempts: 3,
				Status:   []string{"503"},
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
			wantRetryAttempts:   2,
			wantResponseStatus:  http.StatusServiceUnavailable,
		},
		{
			desc: "retry with body lower than maxRequestBodyBytes",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"502"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusBadGateway, http.StatusOK},
			requestBody:         "test request body",
			wantRetryAttempts:   1,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "retry with body greater than maxRequestBodyBytes",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"502"},
				MaxRequestBodyBytes: new(int64(8)),
			},
			responseStatusCodes: []int{http.StatusBadGateway, http.StatusOK},
			requestBody:         "test request body",
			wantRetryAttempts:   0, // Should not retry because body is too large to buffer
			wantResponseStatus:  http.StatusBadGateway,
		},
		{
			desc: "retry with timeout stops retries early",
			config: dynamic.Retry{
				Attempts: 5,
				Status:   []string{"503"},
				Timeout:  ptypes.Duration(time.Millisecond * 50),
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
			responseDelay:       time.Millisecond * 50,
			wantRetryAttempts:   0, // Should stop due to timeout before exhausting attempts
			wantResponseStatus:  http.StatusServiceUnavailable,
		},
		{
			desc: "retry with timeout stops TCP retries early",
			config: dynamic.Retry{
				Attempts: 5,
				Status:   []string{"503"},
				Timeout:  ptypes.Duration(time.Millisecond * 50),
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
			responseDelay:       time.Millisecond * 50,
			amountOfTCPFailures: 5,
			wantRetryAttempts:   0, // Should stop due to timeout before exhausting attempts
			wantResponseStatus:  http.StatusGatewayTimeout,
		},
		{
			desc: "retry on TCP failure and 503 status code",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"503"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusOK},
			amountOfTCPFailures: 1,
			requestBody:         "test request body",
			wantRetryAttempts:   2,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "retry failure on 503 status code with method POST",
			config: dynamic.Retry{
				Attempts:            3,
				Status:              []string{"503"},
				MaxRequestBodyBytes: new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusOK},
			requestMethod:       http.MethodPost,
			requestBody:         "test request body",
			wantResponseStatus:  http.StatusServiceUnavailable,
		},
		{
			desc: "retry success on 503 status code with method POST",
			config: dynamic.Retry{
				Attempts:                 3,
				Status:                   []string{"503"},
				RetryNonIdempotentMethod: true,
				MaxRequestBodyBytes:      new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusServiceUnavailable, http.StatusOK},
			requestMethod:       http.MethodPost,
			requestBody:         "test request body",
			wantRetryAttempts:   1,
			wantResponseStatus:  http.StatusOK,
		},
		{
			desc: "no retry on TCP failure when disableRetryOnNetworkError is set",
			config: dynamic.Retry{
				Attempts:                   3,
				Status:                     []string{"503"},
				DisableRetryOnNetworkError: true,
				MaxRequestBodyBytes:        new(int64(1024)),
			},
			responseStatusCodes: []int{http.StatusOK, http.StatusOK},
			amountOfTCPFailures: 1,
			wantRetryAttempts:   0, // Network error retry is disabled, so the TCP failure must not be retried.
			wantResponseStatus:  http.StatusGatewayTimeout,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			callCount := 0
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				time.Sleep(test.responseDelay)

				if callCount < test.amountOfTCPFailures {
					callCount++
					rw.WriteHeader(http.StatusGatewayTimeout)
					return
				}

				// This signals that request headers have been sent to the backend.
				if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
					trace.WroteHeaders()
				}

				// Verify the body is readable on each attempt.
				if test.requestBody != "" {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					assert.Equal(t, test.requestBody, string(body))
				}

				// Add headers to track attempts, these should be discarded by retry middleware except for the final successful response.
				headerName := fmt.Sprintf("X-Attempt-%d", callCount)
				rw.Header().Set(headerName, "value")

				// Return the appropriate status code for this attempt.
				var statusCode int
				if callCount < len(test.responseStatusCodes) {
					statusCode = test.responseStatusCodes[callCount]
				} else {
					// Should not happen, but default to a retryable status if we run out of provided codes.
					statusCode = http.StatusForbidden
				}

				if statusCode == http.StatusOK {
					// Successful response, add success header
					rw.Header().Set("X-Final", "success")
				}

				callCount++
				rw.WriteHeader(statusCode)

				if test.flush {
					require.NoError(t, http.NewResponseController(rw).Flush())
				}
			})

			retryListener := &countingRetryListener{}
			retry, err := New(t.Context(), WrapHandler(next), test.config, retryListener, "traefikTest")
			require.NoError(t, err)

			recorder := httptest.NewRecorder()

			var body io.Reader
			if test.requestBody != "" {
				body = strings.NewReader(test.requestBody)
			}

			method := http.MethodGet
			if test.requestMethod != "" {
				method = test.requestMethod
			}
			req := httptest.NewRequest(method, "http://localhost:3000/ok", body)

			retry.ServeHTTP(recorder, req)

			assert.Equal(t, test.wantResponseStatus, recorder.Code)
			assert.Equal(t, test.wantRetryAttempts, retryListener.timesCalled)

			// Verify headers behavior - should only have headers from the final attempt
			if test.wantResponseStatus == http.StatusOK {
				assert.Equal(t, "success", recorder.Header().Get("X-Final"))
				// Should have header from successful attempt
				expectedHeader := fmt.Sprintf("X-Attempt-%d", test.wantRetryAttempts)
				assert.Equal(t, "value", recorder.Header().Get(expectedHeader))

				// Should not have headers from failed attempts
				for i := 1; i < test.wantRetryAttempts; i++ {
					failedHeader := fmt.Sprintf("X-Attempt-%d", i)
					assert.Empty(t, recorder.Header().Get(failedHeader))
				}
			}
		})
	}
}

func TestRetryHTTPStatusCodesConfigValidation(t *testing.T) {
	testCases := []struct {
		desc        string
		config      dynamic.Retry
		expectError bool
		errorMsg    string
	}{
		{
			desc: "valid single status code",
			config: dynamic.Retry{
				Attempts: 2,
				Status:   []string{"503"},
			},
			expectError: false,
		},
		{
			desc: "valid status code range",
			config: dynamic.Retry{
				Attempts: 2,
				Status:   []string{"500-599"},
			},
			expectError: false,
		},
		{
			desc: "invalid status code",
			config: dynamic.Retry{
				Attempts: 2,
				Status:   []string{"abc"},
			},
			expectError: true,
			errorMsg:    "creating HTTP code ranges",
		},
		{
			desc: "empty status and disableRetryOnNetworkError true should fail",
			config: dynamic.Retry{
				Attempts:                   2,
				Status:                     []string{},
				DisableRetryOnNetworkError: true,
			},
			expectError: true,
			errorMsg:    "retry middleware requires at least HTTP status codes or retry on TCP",
		},
		{
			desc: "zero attempts should fail",
			config: dynamic.Retry{
				Attempts: 0,
				Status:   []string{"503"},
			},
			expectError: true,
			errorMsg:    "incorrect (or empty) value for attempt",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			})

			_, err := New(t.Context(), next, test.config, &countingRetryListener{}, "traefikTest")

			if test.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.errorMsg)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRetryHTTPStatusCodesLargeBodyError(t *testing.T) {
	largeBody := strings.Repeat("a", 1000)

	config := dynamic.Retry{
		Attempts:            3,
		Status:              []string{"503"},
		MaxRequestBodyBytes: new(int64(100)), // Smaller than body
	}

	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// This signals that request headers have been sent to the backend.
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
			trace.WroteHeaders()
		}

		rw.WriteHeader(http.StatusServiceUnavailable)
	})

	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), WrapHandler(next), config, retryListener, "traefikTest")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/ok", strings.NewReader(largeBody))

	retry.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Equal(t, 0, retryListener.timesCalled)
}

// errReader fails on the first read, simulating a request body that cannot be buffered.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

// TestRetryDoesNotBufferBodyForNonIdempotentMethod ensures the HTTP status retry body
// buffering is gated on the effective retriable status codes, which are nil for a
// non-idempotent method when RetryNonIdempotentMethod is disabled. Buffering the body
// anyway would surface a body read error as a spurious 500 instead of letting the
// request flow through to the backend.
func TestRetryDoesNotBufferBodyForNonIdempotentMethod(t *testing.T) {
	config := dynamic.Retry{
		Attempts:            3,
		Status:              []string{"503"},
		MaxRequestBodyBytes: new(int64(1024)),
	}

	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// This signals that request headers have been sent to the backend.
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil {
			trace.WroteHeaders()
		}

		rw.WriteHeader(http.StatusOK)
	})

	retryListener := &countingRetryListener{}
	retry, err := New(t.Context(), WrapHandler(next), config, retryListener, "traefikTest")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	// POST is non-idempotent and RetryNonIdempotentMethod is unset,
	// so no status code is retriable and the body must not be buffered.
	req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/ok", io.NopCloser(errReader{}))

	retry.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 0, retryListener.timesCalled)
}

// TestRetryWebsocketDelayedFlush reproduces https://github.com/traefik/traefik/issues/13513.
//
// httputil.ReverseProxy serves a protocol upgrade by hijacking the connection and writing the 101 response directly to
// it, so WriteHeader is never called on the retry responseWriter and written stays false.
// When the client goes away, the retry middleware therefore replays the request, this time getting a regular
// Content-Length response, which makes copyResponse arm the maxLatencyWriter flush timer.
// The delayed flush then flushes an http.Response whose buffered writer has been released by Hijack.
//
// Until the retry middleware stops replaying hijacked requests, this does not report a test failure:
// it panics in a timer goroutine, which takes the whole test binary down with a SIGSEGV.
func TestRetryWebsocketDelayedFlush(t *testing.T) {
	var backendCallCount atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if backendCallCount.Add(1) == 1 {
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(rw, req, nil)
			require.NoError(t, err)

			defer conn.Close()

			// Hold the stream until the client goes away.
			_, _, _ = conn.ReadMessage()

			return
		}

		// The replayed request no longer matches a live stream, and the backend answers with a regular response.
		// A known Content-Length is what makes ReverseProxy arm the flush timer instead of flushing inline.
		rw.Header().Set("Content-Length", "10")
		rw.WriteHeader(http.StatusOK)
		rw.(http.Flusher).Flush()

		// Give the flush timer time to fire before the body completes the copy.
		time.Sleep(time.Second)

		_, _ = rw.Write([]byte("0123456789"))
	}))
	t.Cleanup(backend.Close)

	backendURL, err := url.Parse(backend.URL)
	require.NoError(t, err)

	proxy := &httputil.ReverseProxy{
		FlushInterval: 100 * time.Millisecond,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Host = backendURL.Host
			pr.Out.URL.Scheme = backendURL.Scheme
		},
	}

	handler, err := New(t.Context(), WrapHandler(proxy), dynamic.Retry{Attempts: 3}, &countingRetryListener{}, "traefikTest")
	require.NoError(t, err)

	retryServer := httptest.NewServer(handler)
	t.Cleanup(retryServer.Close)

	conn, response, err := websocket.DefaultDialer.Dial(strings.Replace(retryServer.URL, "http", "ws", 1), nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)

	// The client goes away: handleUpgradeResponse returns, and the retry middleware replays the request.
	require.NoError(t, conn.Close())

	// Leave the replayed attempt time to arm and fire the delayed flush.
	time.Sleep(time.Second)

	assert.Equal(t, int32(1), backendCallCount.Load(), "an upgraded request must not be replayed")
}
