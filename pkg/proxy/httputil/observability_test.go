package httputil

import (
	"compress/gzip"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/middlewares/observability"
	"github.com/traefik/traefik/v3/pkg/observability/metrics"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/metric/metricdata/metricdatatest"
)

func TestObservabilityRoundTripper_metrics(t *testing.T) {
	tests := []struct {
		desc           string
		serverURL      string
		statusCode     int
		wantAttributes attribute.Set
	}{
		{
			desc:       "not found status",
			serverURL:  "http://www.test.com",
			statusCode: http.StatusNotFound,
			wantAttributes: attribute.NewSet(
				attribute.Key("error.type").String("404"),
				attribute.Key("http.request.method").String("GET"),
				attribute.Key("http.response.status_code").Int(404),
				attribute.Key("network.protocol.name").String("http/1.1"),
				attribute.Key("network.protocol.version").String("1.1"),
				attribute.Key("server.address").String("www.test.com"),
				attribute.Key("server.port").Int(80),
				attribute.Key("url.scheme").String("http"),
			),
		},
		{
			desc:       "created status",
			serverURL:  "https://www.test.com",
			statusCode: http.StatusCreated,
			wantAttributes: attribute.NewSet(
				attribute.Key("http.request.method").String("GET"),
				attribute.Key("http.response.status_code").Int(201),
				attribute.Key("network.protocol.name").String("http/1.1"),
				attribute.Key("network.protocol.version").String("1.1"),
				attribute.Key("server.address").String("www.test.com"),
				attribute.Key("server.port").Int(443),
				attribute.Key("url.scheme").String("http"),
			),
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			var cfg otypes.OTLP
			(&cfg).SetDefaults()
			cfg.AddRoutersLabels = true
			cfg.PushInterval = ptypes.Duration(10 * time.Millisecond)
			rdr := sdkmetric.NewManualReader()

			meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(rdr))
			// force the meter provider with manual reader to collect metrics for the test.
			metrics.SetMeterProvider(meterProvider)

			semConvMetricRegistry, err := metrics.NewSemConvMetricRegistry(t.Context(), &cfg)
			require.NoError(t, err)
			require.NotNil(t, semConvMetricRegistry)

			req := httptest.NewRequest(http.MethodGet, test.serverURL+"/search?q=Opentelemetry", nil)
			req.RemoteAddr = "10.0.0.1:1234"
			req.Header.Set("User-Agent", "rt-test")
			req.Header.Set("X-Forwarded-Proto", "http")

			// Injection of the observability variables in the request context.
			req = req.WithContext(observability.WithObservability(req.Context(), observability.Observability{
				SemConvMetricsEnabled: true,
			}))

			ort := newObservabilityRoundTripper(semConvMetricRegistry, mockRoundTripper{statusCode: test.statusCode})
			_, err = ort.RoundTrip(req)
			require.NoError(t, err)

			got := metricdata.ResourceMetrics{}
			err = rdr.Collect(t.Context(), &got)
			require.NoError(t, err)

			require.Len(t, got.ScopeMetrics, 1)

			expected := metricdata.Metrics{
				Name:        "http.client.request.duration",
				Description: "Duration of HTTP client requests.",
				Unit:        "s",
				Data: metricdata.Histogram[float64]{
					DataPoints: []metricdata.HistogramDataPoint[float64]{
						{
							Attributes:   test.wantAttributes,
							Count:        1,
							Bounds:       []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10},
							BucketCounts: []uint64{0x1, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0},
							Min:          metricdata.NewExtrema[float64](1),
							Max:          metricdata.NewExtrema[float64](1),
							Sum:          1,
						},
					},
					Temporality: metricdata.CumulativeTemporality,
				},
			}

			metricdatatest.AssertEqual[metricdata.Metrics](t, expected, got.ScopeMetrics[0].Metrics[0], metricdatatest.IgnoreTimestamp(), metricdatatest.IgnoreValue())
		})
	}
}

func TestObservabilityRoundTripper_metrics_invalidUTF8(t *testing.T) {
	tests := []struct {
		desc      string
		update    func(req *http.Request)
		attribute string
		want      string
	}{
		{
			desc:      "invalid method",
			update:    func(req *http.Request) { req.Method = "G\xffT" },
			attribute: "http.request.method",
			want:      "G\uFFFDT",
		},
		{
			desc:      "invalid X-Forwarded-Proto",
			update:    func(req *http.Request) { req.Header.Set("X-Forwarded-Proto", "http\xff") },
			attribute: "url.scheme",
			want:      "http\uFFFD",
		},
		{
			desc:      "invalid URL host",
			update:    func(req *http.Request) { req.URL.Host = "example\xff.com" },
			attribute: "server.address",
			want:      "example\uFFFD.com",
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			collectorURL, metricsCh := newMetricsCollector(t)

			// The meter provider is global, and the other tests leave their own.
			metrics.StopOpenTelemetry()
			t.Cleanup(metrics.StopOpenTelemetry)

			var cfg otypes.OTLP
			(&cfg).SetDefaults()
			cfg.HTTP = &otypes.OTelHTTP{Endpoint: collectorURL}
			cfg.PushInterval = ptypes.Duration(10 * time.Millisecond)

			semConvMetricRegistry, err := metrics.NewSemConvMetricRegistry(t.Context(), &cfg)
			require.NoError(t, err)
			require.NotNil(t, semConvMetricRegistry)

			newRequest := func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
				req.Header.Set("X-Forwarded-Proto", "http")

				// Injection of the observability variables in the request context.
				return req.WithContext(observability.WithObservability(req.Context(), observability.Observability{
					SemConvMetricsEnabled: true,
				}))
			}

			invalidReq := newRequest()
			test.update(invalidReq)

			ort := newObservabilityRoundTripper(semConvMetricRegistry, mockRoundTripper{statusCode: http.StatusOK})
			for _, req := range []*http.Request{newRequest(), invalidReq, newRequest()} {
				_, err = ort.RoundTrip(req)
				require.NoError(t, err)
			}

			validAttributes := map[string]any{
				"http.request.method":       "GET",
				"http.response.status_code": int64(200),
				"network.protocol.name":     "http/1.1",
				"network.protocol.version":  "1.1",
				"server.address":            "example.com",
				"server.port":               int64(80),
				"url.scheme":                "http",
			}
			wantAttributes := maps.Clone(validAttributes)
			wantAttributes[test.attribute] = test.want

			// The series are cumulative: an invalid value would break every export, not only the first one.
			timeout := time.After(5 * time.Second)
			for exports := 0; exports < 3; {
				select {
				case md := <-metricsCh:
					got := histogramAttributes(md, "http.client.request.duration")
					// The periodic reader can run before all the requests are recorded.
					if len(got) < 2 {
						continue
					}

					assert.ElementsMatch(t, []map[string]any{validAttributes, wantAttributes}, got)
					exports++

				case <-timeout:
					require.Fail(t, "Metrics not exported")
				}
			}
		})
	}
}

// newMetricsCollector starts an OTLP collector which decodes the metrics it receives.
// It is needed because, unlike the OTLP exporters, the in-memory readers accept invalid UTF-8.
func newMetricsCollector(t *testing.T) (string, <-chan pmetric.Metrics) {
	t.Helper()

	metricsCh := make(chan pmetric.Metrics, 100)
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gzr, err := gzip.NewReader(r.Body)
		if !assert.NoError(t, err) {
			return
		}

		body, err := io.ReadAll(gzr)
		if !assert.NoError(t, err) {
			return
		}

		req := pmetricotlp.NewExportRequest()
		if !assert.NoError(t, req.UnmarshalProto(body)) {
			return
		}

		// The handler must not block, otherwise the shutdown of the meter provider would wait for it.
		select {
		case metricsCh <- req.Metrics():
		default:
		}
	}))
	t.Cleanup(collector.Close)

	return collector.URL, metricsCh
}

// histogramAttributes returns the attributes of each data point of the given histogram.
func histogramAttributes(md pmetric.Metrics, name string) []map[string]any {
	var attrs []map[string]any
	for _, resourceMetrics := range md.ResourceMetrics().All() {
		for _, scopeMetrics := range resourceMetrics.ScopeMetrics().All() {
			for _, metric := range scopeMetrics.Metrics().All() {
				if metric.Name() != name {
					continue
				}

				for _, dataPoint := range metric.Histogram().DataPoints().All() {
					attrs = append(attrs, dataPoint.Attributes().AsRaw())
				}
			}
		}
	}

	return attrs
}

type mockRoundTripper struct {
	statusCode int
}

func (m mockRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: m.statusCode}, nil
}
