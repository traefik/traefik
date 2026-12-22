package metrics

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/go-kit/kit/metrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/middlewares/capture"
	"github.com/traefik/traefik/v3/pkg/middlewares/observability"
	observabilitymetrics "github.com/traefik/traefik/v3/pkg/observability/metrics"
	"google.golang.org/grpc/codes"
)

// CollectingCounter is a metrics.Counter implementation that enables access to the CounterValue and LastLabelValues.
type CollectingCounter struct {
	CounterValue    float64
	LastLabelValues []string
}

// With is there to satisfy the metrics.Counter interface.
func (c *CollectingCounter) With(labelValues ...string) metrics.Counter {
	c.LastLabelValues = labelValues
	return c
}

// Add is there to satisfy the metrics.Counter interface.
func (c *CollectingCounter) Add(delta float64) {
	c.CounterValue += delta
}

func TestMetricsRetryListener(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	retryMetrics := newCollectingRetryMetrics()
	retryListener := NewRetryListener(retryMetrics, "serviceName")
	retryListener.Retried(req, 1)
	retryListener.Retried(req, 2)

	wantCounterValue := float64(2)
	if retryMetrics.retriesCounter.CounterValue != wantCounterValue {
		t.Errorf("got counter value of %f, want %f", retryMetrics.retriesCounter.CounterValue, wantCounterValue)
	}

	wantLabelValues := []string{"service", "serviceName"}
	if !reflect.DeepEqual(retryMetrics.retriesCounter.LastLabelValues, wantLabelValues) {
		t.Errorf("wrong label values %v used, want %v", retryMetrics.retriesCounter.LastLabelValues, wantLabelValues)
	}
}

// collectingRetryMetrics is an implementation of the retryMetrics interface that can be used inside tests to collect the times Add() was called.
type collectingRetryMetrics struct {
	retriesCounter *CollectingCounter
}

func newCollectingRetryMetrics() *collectingRetryMetrics {
	return &collectingRetryMetrics{retriesCounter: &CollectingCounter{}}
}

func (m *collectingRetryMetrics) ServiceRetriesCounter() metrics.Counter {
	return m.retriesCounter
}

func Test_getMethod(t *testing.T) {
	testCases := []struct {
		method   string
		expected string
	}{
		{
			method:   http.MethodGet,
			expected: http.MethodGet,
		},
		{
			method:   strings.ToLower(http.MethodGet),
			expected: "EXTENSION_METHOD",
		},
		{
			method:   "THIS_IS_NOT_A_VALID_METHOD",
			expected: "EXTENSION_METHOD",
		},
	}

	for _, test := range testCases {
		t.Run(test.method, func(t *testing.T) {
			t.Parallel()

			request := httptest.NewRequest(test.method, "http://example.com", nil)
			assert.Equal(t, test.expected, getMethod(request))
		})
	}
}

func Test_getRequestProtocol(t *testing.T) {
	testCases := []struct {
		desc     string
		headers  http.Header
		expected string
	}{
		{
			desc:     "default",
			expected: protoHTTP,
		},
		{
			desc: "websocket",
			headers: http.Header{
				"Connection": []string{"upgrade"},
				"Upgrade":    []string{"websocket"},
			},
			expected: protoWebsocket,
		},
		{
			desc: "SSE",
			headers: http.Header{
				"Accept": []string{"text/event-stream"},
			},
			expected: protoSSE,
		},
		{
			desc: "grpc web",
			headers: http.Header{
				"Content-Type": []string{"application/grpc-web-text"},
			},
			expected: protoGRPCWeb,
		},
		{
			desc: "grpc",
			headers: http.Header{
				"Content-Type": []string{"application/grpc-text"},
			},
			expected: protoGRPC,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "https://localhost", http.NoBody)
			req.Header = test.headers

			protocol := getRequestProtocol(req)

			assert.Equal(t, test.expected, protocol)
		})
	}
}

func Test_grpcStatusCode(t *testing.T) {
	testCases := []struct {
		desc     string
		headers  http.Header
		expected codes.Code
	}{
		{
			desc:     "missing header and trailer",
			headers:  http.Header{},
			expected: codes.Unknown,
		},
		{
			desc: "invalid number",
			headers: http.Header{
				"Grpc-Status": []string{"foo"},
			},
			expected: codes.Unknown,
		},
		{
			desc: "number",
			headers: http.Header{
				"Grpc-Status": []string{"1"},
			},
			expected: codes.Canceled,
		},
		{
			desc: "invalid string",
			headers: http.Header{
				"Grpc-Status": []string{`"foo"`},
			},
			expected: codes.Unknown,
		},
		{
			desc: "string",
			headers: http.Header{
				"Grpc-Status": []string{`"OK"`},
			},
			expected: codes.OK,
		},
		{
			desc: "unannounced trailer OK",
			headers: http.Header{
				http.CanonicalHeaderKey(http.TrailerPrefix + "Grpc-Status"): []string{"0"},
			},
			expected: codes.OK,
		},
		{
			desc: "unannounced trailer error code",
			headers: http.Header{
				http.CanonicalHeaderKey(http.TrailerPrefix + "Grpc-Status"): []string{"12"},
			},
			expected: codes.Unimplemented,
		},
		{
			desc: "unannounced trailer invalid",
			headers: http.Header{
				http.CanonicalHeaderKey(http.TrailerPrefix + "Grpc-Status"): []string{"foo"},
			},
			expected: codes.Unknown,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rw := httptest.NewRecorder()
			maps.Copy(rw.Header(), test.headers)

			code := grpcStatusCode(rw)

			assert.EqualValues(t, test.expected, code)
		})
	}
}

type collectingCounterWithHeaders struct {
	calls           int
	lastLabelValues []string
}

func (c *collectingCounterWithHeaders) With(_ http.Header, labelValues ...string) observabilitymetrics.CounterWithHeaders {
	c.lastLabelValues = labelValues
	return c
}

func (c *collectingCounterWithHeaders) Add(_ float64) {
	c.calls++
}

type collectingServiceRegistry struct {
	observabilitymetrics.Registry

	reqsCounter *collectingCounterWithHeaders
}

func (r *collectingServiceRegistry) ServiceReqsCounter() observabilitymetrics.CounterWithHeaders {
	return r.reqsCounter
}

func TestMetricsMiddleware_GRPCStatusFromReverseProxy(t *testing.T) {
	testCases := []struct {
		desc         string
		handler      http.HandlerFunc
		expectedCode string
	}{
		{
			desc: "trailers-only header response",
			handler: func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/grpc")
				rw.Header().Set("Grpc-Status", "3")
				rw.WriteHeader(http.StatusOK)
			},
			expectedCode: "3",
		},
		{
			desc: "announced trailer response",
			handler: func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/grpc")
				rw.Header().Set("Trailer", "Grpc-Status")
				rw.WriteHeader(http.StatusOK)
				_, _ = rw.Write([]byte("payload"))
				rw.Header().Set("Grpc-Status", "0")
			},
			expectedCode: "0",
		},
		{
			desc: "unannounced trailer OK response",
			handler: func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/grpc")
				rw.WriteHeader(http.StatusOK)
				_, _ = rw.Write([]byte("payload"))
				rw.Header().Set(http.TrailerPrefix+"Grpc-Status", "0")
			},
			expectedCode: "0",
		},
		{
			desc: "unannounced trailer error response",
			handler: func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/grpc")
				rw.WriteHeader(http.StatusOK)
				_, _ = rw.Write([]byte("payload"))
				rw.Header().Set(http.TrailerPrefix+"Grpc-Status", "7")
			},
			expectedCode: "7",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			backendProtocols := new(http.Protocols)
			backendProtocols.SetUnencryptedHTTP2(true)

			backend := httptest.NewUnstartedServer(test.handler)
			backend.Config.Protocols = backendProtocols
			backend.Start()
			t.Cleanup(backend.Close)

			backendURL, err := url.Parse(backend.URL)
			require.NoError(t, err)

			upstreamProtocols := new(http.Protocols)
			upstreamProtocols.SetUnencryptedHTTP2(true)
			upstreamTransport := &http.Transport{Protocols: upstreamProtocols}
			t.Cleanup(upstreamTransport.CloseIdleConnections)

			proxy := httputil.NewSingleHostReverseProxy(backendURL)
			proxy.Transport = upstreamTransport
			proxy.FlushInterval = -1

			reqsCounter := &collectingCounterWithHeaders{}
			registry := &collectingServiceRegistry{
				Registry:    observabilitymetrics.NewVoidRegistry(),
				reqsCounter: reqsCounter,
			}

			metricsHandler := NewServiceMiddleware(t.Context(), proxy, registry, "grpc-svc")
			capturedHandler, err := capture.Wrap(metricsHandler)
			require.NoError(t, err)

			obsHandler := observability.WithObservabilityHandler(capturedHandler, observability.Observability{
				MetricsEnabled: true,
			})

			req := httptest.NewRequest(http.MethodPost, "http://localhost/pkg.Service/Call", http.NoBody)
			req.Header.Set("Content-Type", "application/grpc")

			rw := httptest.NewRecorder()
			obsHandler.ServeHTTP(rw, req)

			assert.Equal(t, http.StatusOK, rw.Code)
			assert.Equal(t, 1, reqsCounter.calls)
			assert.Equal(t, []string{"service", "grpc-svc", "method", http.MethodPost, "protocol", protoGRPC, "code", test.expectedCode}, reqsCounter.lastLabelValues)
		})
	}
}
