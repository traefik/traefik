package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/observability/tracing"
	"go.opentelemetry.io/contrib/propagators/autoprop"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"gopkg.in/yaml.v3"
)

func TestObservabilityMgr_BuildEPChain_TrustIncomingTraceContext(t *testing.T) {
	const (
		incomingTraceID     = "11111111111111111111111111111111"
		incomingSpanID      = "2222222222222222"
		incomingTraceparent = "00-" + incomingTraceID + "-" + incomingSpanID + "-01"
	)

	previousPropagator := otel.GetTextMapPropagator()
	t.Setenv("OTEL_PROPAGATORS", "tracecontext,baggage")
	otel.SetTextMapPropagator(autoprop.NewTextMapPropagator())
	t.Cleanup(func() {
		otel.SetTextMapPropagator(previousPropagator)
	})

	testCases := []struct {
		desc            string
		config          string
		wantIncomingCtx bool
	}{
		{
			desc: "trust incoming trace context by default",
			config: `
entryPoints:
  web:
    address: ":80"
`,
			wantIncomingCtx: true,
		},
		{
			desc: "ignore incoming trace context on untrusted entryPoint",
			config: `
entryPoints:
  web:
    address: ":80"
    observability:
      trustIncomingTraceContext: false
`,
			wantIncomingCtx: false,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			var parsed static.Configuration
			require.NoError(t, yaml.Unmarshal([]byte(test.config), &parsed))

			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() {
				_ = provider.Shutdown(context.Background())
			})

			tracer := tracing.NewTracer(provider.Tracer("github.com/traefik/traefik"), nil, nil, nil)
			config := static.Configuration{
				EntryPoints: parsed.EntryPoints,
				Tracing:     &static.Tracing{},
			}
			manager := NewObservabilityMgr(config, nil, nil, nil, nil, tracer, nil)

			var outgoingHeaders http.Header
			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				serviceTracer := tracing.TracerFromContext(req.Context())
				require.NotNil(t, serviceTracer)

				ctx, span := serviceTracer.Start(req.Context(), "ReverseProxy", trace.WithSpanKind(trace.SpanKindClient))
				defer span.End()

				req = req.WithContext(ctx)
				tracing.InjectContextIntoCarrier(req)
				outgoingHeaders = req.Header.Clone()

				rw.WriteHeader(http.StatusOK)
			})

			handler, err := manager.BuildEPChain(t.Context(), "web", false, dynamic.RouterObservabilityConfig{}, nil).Then(next)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, "http://www.test.com/", http.NoBody)
			req.Header.Set("Traceparent", incomingTraceparent)
			req.Header.Set("Tracestate", "foo=bar")
			req.Header.Set("Baggage", "userId=id")

			handler.ServeHTTP(httptest.NewRecorder(), req)

			var entryPointSpan sdktrace.ReadOnlySpan
			for _, span := range recorder.Ended() {
				if span.Name() == http.MethodGet && span.SpanKind() == trace.SpanKindServer {
					entryPointSpan = span
					break
				}
			}
			require.NotNil(t, entryPointSpan)

			spanCtx := entryPointSpan.SpanContext()
			if test.wantIncomingCtx {
				assert.Equal(t, incomingTraceID, spanCtx.TraceID().String())
				assert.Equal(t, incomingSpanID, entryPointSpan.Parent().SpanID().String())
				assert.Equal(t, "foo=bar", spanCtx.TraceState().String())
				assert.Contains(t, outgoingHeaders.Get("Traceparent"), incomingTraceID)
				assert.Equal(t, "foo=bar", outgoingHeaders.Get("Tracestate"))
				assert.Equal(t, "userId=id", outgoingHeaders.Get("Baggage"))
				return
			}

			assert.NotEqual(t, incomingTraceID, spanCtx.TraceID().String())
			assert.False(t, entryPointSpan.Parent().IsValid())
			assert.Empty(t, spanCtx.TraceState().String())
			assert.True(t, strings.HasPrefix(outgoingHeaders.Get("Traceparent"), "00-"+spanCtx.TraceID().String()+"-"))
			assert.NotContains(t, outgoingHeaders.Get("Traceparent"), incomingTraceID)
			assert.Empty(t, outgoingHeaders.Get("Tracestate"))
			assert.Empty(t, outgoingHeaders.Get("Baggage"))
		})
	}
}
