package metrics

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-kit/kit/metrics"
	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/observability"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"github.com/traefik/traefik/v3/pkg/version"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/semconv/v1.37.0/httpconv"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding/gzip"
)

// The OpenTelemetry metrics have their own names,
// for them not to depend on the ones of the Prometheus metrics.
// The historical ones are named as the Prometheus metrics,
// the TCP router ones follow the OpenTelemetry naming conventions.
const (
	// server meta information.
	otelConfigReloadsTotalName      = "traefik_config_reloads_total"
	otelConfigLastReloadSuccessName = "traefik_config_last_reload_success"
	otelOpenConnectionsName         = "traefik_open_connections"

	// TLS.
	otelTLSCertsNotAfterTimestampName = "traefik_tls_certs_not_after"

	// entry point.
	otelEntryPointReqsTotalName       = "traefik_entrypoint_requests_total"
	otelEntryPointReqsTLSTotalName    = "traefik_entrypoint_requests_tls_total"
	otelEntryPointReqDurationName     = "traefik_entrypoint_request_duration_seconds"
	otelEntryPointReqsBytesTotalName  = "traefik_entrypoint_requests_bytes_total"
	otelEntryPointRespsBytesTotalName = "traefik_entrypoint_responses_bytes_total"

	// router level.
	otelRouterReqsTotalName       = "traefik_router_requests_total"
	otelRouterReqsTLSTotalName    = "traefik_router_requests_tls_total"
	otelRouterReqDurationName     = "traefik_router_request_duration_seconds"
	otelRouterReqsBytesTotalName  = "traefik_router_requests_bytes_total"
	otelRouterRespsBytesTotalName = "traefik_router_responses_bytes_total"

	// service level.
	otelServiceReqsTotalName       = "traefik_service_requests_total"
	otelServiceReqsTLSTotalName    = "traefik_service_requests_tls_total"
	otelServiceReqDurationName     = "traefik_service_request_duration_seconds"
	otelServiceRetriesTotalName    = "traefik_service_retries_total"
	otelServiceServerUpName        = "traefik_service_server_up"
	otelServiceReqsBytesTotalName  = "traefik_service_requests_bytes_total"
	otelServiceRespsBytesTotalName = "traefik_service_responses_bytes_total"

	// TCP router level.
	otelRouterTCPConnectionsName           = "traefik.router.tcp.connections"
	otelRouterTCPTLSConnectionsName        = "traefik.router.tcp.tls.connections"
	otelRouterTCPOpenConnectionsName       = "traefik.router.tcp.open_connections"
	otelRouterTCPTLSOpenConnectionsName    = "traefik.router.tcp.tls.open_connections"
	otelRouterTCPReceivedBytesName         = "traefik.router.tcp.received_bytes"
	otelRouterTCPTLSReceivedBytesName      = "traefik.router.tcp.tls.received_bytes"
	otelRouterTCPSentBytesName             = "traefik.router.tcp.sent_bytes"
	otelRouterTCPTLSSentBytesName          = "traefik.router.tcp.tls.sent_bytes"
	otelRouterTCPConnectionDurationName    = "traefik.router.tcp.connection.duration"
	otelRouterTCPTLSConnectionDurationName = "traefik.router.tcp.tls.connection.duration"
)

var (
	openTelemetryMeterProvider  *sdkmetric.MeterProvider
	openTelemetryGaugeCollector *gaugeCollector
)

// SetMeterProvider sets the meter provider for the tests.
func SetMeterProvider(meterProvider *sdkmetric.MeterProvider) {
	openTelemetryMeterProvider = meterProvider
	otel.SetMeterProvider(meterProvider)
}

// SemConvMetricsRegistry holds stables semantic conventions metric instruments.
type SemConvMetricsRegistry struct {
	// server metrics
	httpServerRequestDuration httpconv.ServerRequestDuration
	// client metrics
	httpClientRequestDuration httpconv.ClientRequestDuration
}

// NewSemConvMetricRegistry registers all stables semantic conventions metrics.
func NewSemConvMetricRegistry(ctx context.Context, config *otypes.OTLP) (*SemConvMetricsRegistry, error) {
	if err := observability.EnsureUserEnvVar(); err != nil {
		return nil, err
	}

	if openTelemetryMeterProvider == nil {
		var err error
		if openTelemetryMeterProvider, err = newOpenTelemetryMeterProvider(ctx, config); err != nil {
			log.Ctx(ctx).Err(err).Msg("Unable to create OpenTelemetry meter provider")

			return nil, nil
		}
	}

	meter := otel.Meter("github.com/traefik/traefik",
		metric.WithInstrumentationVersion(version.Version))

	httpServerRequestDuration, err := httpconv.NewServerRequestDuration(meter,
		metric.WithExplicitBucketBoundaries(config.ExplicitBoundaries...))
	if err != nil {
		return nil, fmt.Errorf("can't build httpServerRequestDuration histogram: %w", err)
	}

	httpClientRequestDuration, err := httpconv.NewClientRequestDuration(meter,
		metric.WithExplicitBucketBoundaries(config.ExplicitBoundaries...))
	if err != nil {
		return nil, fmt.Errorf("can't build httpClientRequestDuration histogram: %w", err)
	}

	return &SemConvMetricsRegistry{
		httpServerRequestDuration: httpServerRequestDuration,
		httpClientRequestDuration: httpClientRequestDuration,
	}, nil
}

// HTTPServerRequestDuration returns the HTTP server request duration histogram.
func (s *SemConvMetricsRegistry) HTTPServerRequestDuration() httpconv.ServerRequestDuration {
	if s == nil {
		return httpconv.ServerRequestDuration{}
	}

	return s.httpServerRequestDuration
}

// HTTPClientRequestDuration returns the HTTP client request duration histogram.
func (s *SemConvMetricsRegistry) HTTPClientRequestDuration() httpconv.ClientRequestDuration {
	if s == nil {
		return httpconv.ClientRequestDuration{}
	}

	return s.httpClientRequestDuration
}

// RegisterOpenTelemetry registers all OpenTelemetry metrics.
func RegisterOpenTelemetry(ctx context.Context, config *otypes.OTLP) Registry {
	if openTelemetryMeterProvider == nil {
		var err error
		if openTelemetryMeterProvider, err = newOpenTelemetryMeterProvider(ctx, config); err != nil {
			log.Ctx(ctx).Err(err).Msg("Unable to create OpenTelemetry meter provider")

			return nil
		}
	}
	if openTelemetryGaugeCollector == nil {
		openTelemetryGaugeCollector = newOpenTelemetryGaugeCollector()
	}

	meter := otel.Meter("github.com/traefik/traefik",
		metric.WithInstrumentationVersion(version.Version))

	reg := &standardRegistry{
		epEnabled:                      config.AddEntryPointsLabels,
		routerEnabled:                  config.AddRoutersLabels,
		svcEnabled:                     config.AddServicesLabels,
		configReloadsCounter:           newOTLPCounterFrom(meter, otelConfigReloadsTotalName, "Config reloads", "1"),
		lastConfigReloadSuccessGauge:   newOTLPGaugeFrom(meter, otelConfigLastReloadSuccessName, "Last config reload success", "s"),
		openConnectionsGauge:           newOTLPGaugeFrom(meter, otelOpenConnectionsName, "How many open connections exist, by entryPoint and protocol", "1"),
		tlsCertsNotAfterTimestampGauge: newOTLPGaugeFrom(meter, otelTLSCertsNotAfterTimestampName, "Certificate expiration timestamp", "s"),
	}

	if config.AddEntryPointsLabels {
		reg.entryPointReqsCounter = NewCounterWithNoopHeaders(newOTLPCounterFrom(meter, otelEntryPointReqsTotalName,
			"How many HTTP requests processed on an entrypoint, partitioned by status code, protocol, and method.", "1"))
		reg.entryPointReqsTLSCounter = newOTLPCounterFrom(meter, otelEntryPointReqsTLSTotalName,
			"How many HTTP requests with TLS processed on an entrypoint, partitioned by TLS Version and TLS cipher Used.", "1")
		reg.entryPointReqDurationHistogram, _ = NewHistogramWithScale(newOTLPHistogramFrom(meter, otelEntryPointReqDurationName,
			"How long it took to process the request on an entrypoint, partitioned by status code, protocol, and method."), time.Second)
		reg.entryPointReqsBytesCounter = newOTLPCounterFrom(meter, otelEntryPointReqsBytesTotalName,
			"The total size of requests in bytes handled by an entrypoint, partitioned by status code, protocol, and method.", "By")
		reg.entryPointRespsBytesCounter = newOTLPCounterFrom(meter, otelEntryPointRespsBytesTotalName,
			"The total size of responses in bytes handled by an entrypoint, partitioned by status code, protocol, and method.", "By")
	}

	if config.AddRoutersLabels {
		reg.routerReqsCounter = NewCounterWithNoopHeaders(newOTLPCounterFrom(meter, otelRouterReqsTotalName,
			"How many HTTP requests are processed on a router, partitioned by service, status code, protocol, and method.", "1"))
		reg.routerReqsTLSCounter = newOTLPCounterFrom(meter, otelRouterReqsTLSTotalName,
			"How many HTTP requests with TLS are processed on a router, partitioned by service, TLS Version, and TLS cipher Used.", "1")
		reg.routerReqDurationHistogram, _ = NewHistogramWithScale(newOTLPHistogramFrom(meter, otelRouterReqDurationName,
			"How long it took to process the request on a router, partitioned by service, status code, protocol, and method."), time.Second)
		reg.routerReqsBytesCounter = newOTLPCounterFrom(meter, otelRouterReqsBytesTotalName,
			"The total size of requests in bytes handled by a router, partitioned by status code, protocol, and method.", "By")
		reg.routerRespsBytesCounter = newOTLPCounterFrom(meter, otelRouterRespsBytesTotalName,
			"The total size of responses in bytes handled by a router, partitioned by status code, protocol, and method.", "By")
	}

	if config.AddServicesLabels {
		reg.serviceReqsCounter = NewCounterWithNoopHeaders(newOTLPCounterFrom(meter, otelServiceReqsTotalName,
			"How many HTTP requests processed on a service, partitioned by status code, protocol, and method.", "1"))
		reg.serviceReqsTLSCounter = newOTLPCounterFrom(meter, otelServiceReqsTLSTotalName,
			"How many HTTP requests with TLS processed on a service, partitioned by TLS version and TLS cipher.", "1")
		reg.serviceReqDurationHistogram, _ = NewHistogramWithScale(newOTLPHistogramFrom(meter, otelServiceReqDurationName,
			"How long it took to process the request on a service, partitioned by status code, protocol, and method."), time.Second)
		reg.serviceRetriesCounter = newOTLPCounterFrom(meter, otelServiceRetriesTotalName,
			"How many request retries happened on a service.", "1")
		reg.serviceServerUpGauge = newOTLPGaugeFrom(meter, otelServiceServerUpName,
			"service server is up, described by gauge value of 0 or 1.",
			"1")
		reg.serviceReqsBytesCounter = newOTLPCounterFrom(meter, otelServiceReqsBytesTotalName,
			"The total size of requests in bytes received by a service, partitioned by status code, protocol, and method.", "By")
		reg.serviceRespsBytesCounter = newOTLPCounterFrom(meter, otelServiceRespsBytesTotalName,
			"The total size of responses in bytes returned by a service, partitioned by status code, protocol, and method.", "By")
	}

	if config.EnableTCPRouterMetrics {
		reg.tcpRouterEnabled = config.EnableTCPRouterMetrics
		reg.routerTCPConnectionsCounter = newOTLPCounterFrom(meter, otelRouterTCPConnectionsName,
			"How many connections were handled by a TCP router, partitioned by entrypoint, service, TLS mode, and network type.", "{connection}")
		reg.routerTCPTLSConnectionsCounter = newOTLPCounterFrom(meter, otelRouterTCPTLSConnectionsName,
			"How many TLS connections, terminated by Traefik, were handled by a TCP router, partitioned by entrypoint, service, network type, TLS version, and TLS cipher.", "{connection}")
		reg.routerTCPOpenConnectionsGauge = newOTLPUpDownCounterFrom(meter, otelRouterTCPOpenConnectionsName,
			"How many open connections exist on a TCP router, partitioned by entrypoint, service, TLS mode, and network type.",
			"{connection}")
		reg.routerTCPTLSOpenConnectionsGauge = newOTLPUpDownCounterFrom(meter, otelRouterTCPTLSOpenConnectionsName,
			"How many open TLS connections, terminated by Traefik, exist on a TCP router, partitioned by entrypoint, service, network type, TLS version, and TLS cipher.",
			"{connection}")
		reg.routerTCPReceivedBytesCounter = newOTLPCounterFrom(meter, otelRouterTCPReceivedBytesName,
			"The total size in bytes of the data received by a TCP router from its clients, partitioned by entrypoint, service, TLS mode, and network type.", "By")
		reg.routerTCPTLSReceivedBytesCounter = newOTLPCounterFrom(meter, otelRouterTCPTLSReceivedBytesName,
			"The total size in bytes of the data received by a TCP router from its clients over TLS connections terminated by Traefik, partitioned by entrypoint, service, network type, TLS version, and TLS cipher.", "By")
		reg.routerTCPSentBytesCounter = newOTLPCounterFrom(meter, otelRouterTCPSentBytesName,
			"The total size in bytes of the data sent by a TCP router to its clients, partitioned by entrypoint, service, TLS mode, and network type.", "By")
		reg.routerTCPTLSSentBytesCounter = newOTLPCounterFrom(meter, otelRouterTCPTLSSentBytesName,
			"The total size in bytes of the data sent by a TCP router to its clients over TLS connections terminated by Traefik, partitioned by entrypoint, service, network type, TLS version, and TLS cipher.", "By")
		reg.routerTCPConnectionDurationHistogram, _ = NewHistogramWithScale(newOTLPHistogramFrom(meter, otelRouterTCPConnectionDurationName,
			"How long the connections handled by a TCP router stayed open, partitioned by entrypoint, service, TLS mode, and network type."), time.Second)
		reg.routerTCPTLSConnectionDurationHistogram, _ = NewHistogramWithScale(newOTLPHistogramFrom(meter, otelRouterTCPTLSConnectionDurationName,
			"How long the TLS connections, terminated by Traefik, handled by a TCP router stayed open, partitioned by entrypoint, service, network type, TLS version, and TLS cipher."), time.Second)
	}

	return reg
}

// StopOpenTelemetry stops and resets Open-Telemetry client.
func StopOpenTelemetry() {
	if openTelemetryMeterProvider == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := openTelemetryMeterProvider.Shutdown(ctx); err != nil {
		log.Err(err).Msg("Unable to shutdown OpenTelemetry meter provider")
	}

	openTelemetryMeterProvider = nil
}

// newOpenTelemetryMeterProvider creates a new controller.Controller.
func newOpenTelemetryMeterProvider(ctx context.Context, config *otypes.OTLP) (*sdkmetric.MeterProvider, error) {
	var (
		exporter sdkmetric.Exporter
		err      error
	)
	if config.GRPC != nil {
		exporter, err = newGRPCExporter(ctx, config.GRPC)
	} else {
		exporter, err = newHTTPExporter(ctx, config.HTTP)
	}
	if err != nil {
		return nil, fmt.Errorf("creating exporter: %w", err)
	}

	res, err := observability.NewOTelResource(ctx, config.ServiceName, config.ResourceAttributes)
	if err != nil {
		return nil, err
	}

	opts := []sdkmetric.PeriodicReaderOption{
		sdkmetric.WithInterval(time.Duration(config.PushInterval)),
	}

	meterProviderOpts := []sdkmetric.Option{
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter, opts...)),
	}

	// The views apply the configured explicit boundaries to the Traefik histograms.
	// As a view takes precedence over the exporter's aggregation,
	// they are only added when the exporter uses explicit bucket histograms (the default).
	// This lets OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION=base2_exponential_bucket_histogram
	// switch these histograms to exponential bucket histograms.
	if _, ok := exporter.Aggregation(sdkmetric.InstrumentKindHistogram).(sdkmetric.AggregationExplicitBucketHistogram); ok {
		explicitBoundaries := sdkmetric.Stream{Aggregation: sdkmetric.AggregationExplicitBucketHistogram{
			Boundaries: config.ExplicitBoundaries,
		}}

		meterProviderOpts = append(meterProviderOpts, sdkmetric.WithView(
			sdkmetric.NewView(sdkmetric.Instrument{Name: "traefik_*_request_duration_seconds"}, explicitBoundaries),
			sdkmetric.NewView(sdkmetric.Instrument{Name: otelRouterTCPConnectionDurationName}, explicitBoundaries),
			sdkmetric.NewView(sdkmetric.Instrument{Name: otelRouterTCPTLSConnectionDurationName}, explicitBoundaries),
		))
	}

	meterProvider := sdkmetric.NewMeterProvider(meterProviderOpts...)

	otel.SetMeterProvider(meterProvider)

	// Register Go runtime instrumentation so that the go.* metrics (memory
	// used, allocations, GC heap goal, goroutine count, etc.) are exported via
	// OTLP alongside the Traefik application meter. Failure here is non-fatal:
	// a missing runtime gauge should not prevent Traefik from starting.
	if err := runtime.Start(runtime.WithMeterProvider(meterProvider)); err != nil {
		log.Ctx(ctx).Err(err).Msg("Unable to start Go runtime instrumentation for OTLP metrics")
	}

	return meterProvider, nil
}

func newHTTPExporter(ctx context.Context, config *otypes.OTelHTTP) (sdkmetric.Exporter, error) {
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid collector endpoint %q: %w", config.Endpoint, err)
	}

	opts := []otlpmetrichttp.Option{
		otlpmetrichttp.WithEndpoint(endpoint.Host),
		otlpmetrichttp.WithHeaders(config.Headers),
		otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression),
	}

	if endpoint.Scheme == "http" {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}

	if endpoint.Path != "" {
		opts = append(opts, otlpmetrichttp.WithURLPath(endpoint.Path))
	}

	if config.TLS != nil {
		tlsConfig, err := config.TLS.CreateTLSConfig(ctx)
		if err != nil {
			return nil, fmt.Errorf("creating TLS client config: %w", err)
		}

		opts = append(opts, otlpmetrichttp.WithTLSClientConfig(tlsConfig))
	}

	return otlpmetrichttp.New(ctx, opts...)
}

func newGRPCExporter(ctx context.Context, config *otypes.OTelGRPC) (sdkmetric.Exporter, error) {
	host, port, err := net.SplitHostPort(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid collector endpoint %q: %w", config.Endpoint, err)
	}

	opts := []otlpmetricgrpc.Option{
		otlpmetricgrpc.WithEndpoint(fmt.Sprintf("%s:%s", host, port)),
		otlpmetricgrpc.WithHeaders(config.Headers),
		otlpmetricgrpc.WithCompressor(gzip.Name),
	}

	if config.Insecure {
		opts = append(opts, otlpmetricgrpc.WithInsecure())
	}

	if config.TLS != nil {
		tlsConfig, err := config.TLS.CreateTLSConfig(ctx)
		if err != nil {
			return nil, fmt.Errorf("creating TLS client config: %w", err)
		}

		opts = append(opts, otlpmetricgrpc.WithTLSCredentials(credentials.NewTLS(tlsConfig)))
	}

	return otlpmetricgrpc.New(ctx, opts...)
}

func newOTLPCounterFrom(meter metric.Meter, name, desc string, unit string) *otelCounter {
	c, _ := meter.Float64Counter(name,
		metric.WithDescription(desc),
		metric.WithUnit(unit),
	)

	return &otelCounter{
		ip: c,
	}
}

type otelCounter struct {
	labelNamesValues otelLabelNamesValues
	ip               metric.Float64Counter
}

func (c *otelCounter) With(labelValues ...string) metrics.Counter {
	return &otelCounter{
		labelNamesValues: c.labelNamesValues.With(labelValues...),
		ip:               c.ip,
	}
}

func (c *otelCounter) Add(delta float64) {
	c.ip.Add(context.Background(), delta, metric.WithAttributes(c.labelNamesValues.ToLabels()...))
}

type gaugeValue struct {
	attributes otelLabelNamesValues
	value      float64
}

type gaugeCollector struct {
	mu     sync.Mutex
	values map[string]map[string]gaugeValue
}

func newOpenTelemetryGaugeCollector() *gaugeCollector {
	return &gaugeCollector{
		values: make(map[string]map[string]gaugeValue),
	}
}

func (c *gaugeCollector) add(name string, delta float64, attributes otelLabelNamesValues) {
	c.mu.Lock()
	defer c.mu.Unlock()

	str := strings.Join(attributes, "")

	if _, exists := c.values[name]; !exists {
		c.values[name] = map[string]gaugeValue{
			str: {
				attributes: attributes,
				value:      delta,
			},
		}
		return
	}

	v, exists := c.values[name][str]
	if !exists {
		c.values[name][str] = gaugeValue{
			attributes: attributes,
			value:      delta,
		}
		return
	}

	c.values[name][str] = gaugeValue{
		attributes: attributes,
		value:      v.value + delta,
	}
}

func (c *gaugeCollector) set(name string, value float64, attributes otelLabelNamesValues) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.values[name]; !exists {
		c.values[name] = make(map[string]gaugeValue)
	}

	c.values[name][strings.Join(attributes, "")] = gaugeValue{
		attributes: attributes,
		value:      value,
	}
}

func newOTLPGaugeFrom(meter metric.Meter, name, desc string, unit string) *otelGauge {
	openTelemetryGaugeCollector.values[name] = make(map[string]gaugeValue)

	c, _ := meter.Float64ObservableGauge(name,
		metric.WithDescription(desc),
		metric.WithUnit(unit),
	)

	_, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		openTelemetryGaugeCollector.mu.Lock()
		defer openTelemetryGaugeCollector.mu.Unlock()

		values, exists := openTelemetryGaugeCollector.values[name]
		if !exists {
			return nil
		}

		for _, value := range values {
			observer.ObserveFloat64(c, value.value, metric.WithAttributes(value.attributes.ToLabels()...))
		}

		return nil
	}, c)
	if err != nil {
		log.Err(err).Msg("Unable to register OpenTelemetry meter callback")
	}

	return &otelGauge{
		ip:   c,
		name: name,
	}
}

type otelGauge struct {
	labelNamesValues otelLabelNamesValues
	ip               metric.Float64ObservableGauge
	name             string
}

func (g *otelGauge) With(labelValues ...string) metrics.Gauge {
	return &otelGauge{
		labelNamesValues: g.labelNamesValues.With(labelValues...),
		ip:               g.ip,
		name:             g.name,
	}
}

func (g *otelGauge) Add(delta float64) {
	openTelemetryGaugeCollector.add(g.name, delta, g.labelNamesValues)
}

func (g *otelGauge) Set(value float64) {
	openTelemetryGaugeCollector.set(g.name, value, g.labelNamesValues)
}

func newOTLPUpDownCounterFrom(meter metric.Meter, name, desc string, unit string) *otelUpDownCounter {
	c, _ := meter.Float64UpDownCounter(name,
		metric.WithDescription(desc),
		metric.WithUnit(unit),
	)

	return &otelUpDownCounter{
		ip: c,
	}
}

// otelUpDownCounter is a gauge whose value is only changed by increments and decrements,
// and can be summed across its labels, like a count of open connections.
// The OpenTelemetry instrument for such a value is the UpDownCounter.
type otelUpDownCounter struct {
	labelNamesValues otelLabelNamesValues
	ip               metric.Float64UpDownCounter
}

func (c *otelUpDownCounter) With(labelValues ...string) metrics.Gauge {
	return &otelUpDownCounter{
		labelNamesValues: c.labelNamesValues.With(labelValues...),
		ip:               c.ip,
	}
}

func (c *otelUpDownCounter) Add(delta float64) {
	c.ip.Add(context.Background(), delta, metric.WithAttributes(c.labelNamesValues.ToLabels()...))
}

// Set does nothing, as the value of an UpDownCounter cannot be set.
func (c *otelUpDownCounter) Set(_ float64) {}

// newOTLPHistogramFrom creates a histogram recording durations,
// which are always observed in seconds through NewHistogramWithScale.
func newOTLPHistogramFrom(meter metric.Meter, name, desc string) *otelHistogram {
	c, _ := meter.Float64Histogram(name,
		metric.WithDescription(desc),
		metric.WithUnit("s"),
	)

	return &otelHistogram{
		ip: c,
	}
}

type otelHistogram struct {
	labelNamesValues otelLabelNamesValues
	ip               metric.Float64Histogram
}

func (h *otelHistogram) With(labelValues ...string) metrics.Histogram {
	return &otelHistogram{
		labelNamesValues: h.labelNamesValues.With(labelValues...),
		ip:               h.ip,
	}
}

func (h *otelHistogram) Observe(incr float64) {
	h.ip.Record(context.Background(), incr, metric.WithAttributes(h.labelNamesValues.ToLabels()...))
}

// otelLabelNamesValues is the equivalent of prometheus' labelNamesValues
// but adapted to OpenTelemetry.
// otelLabelNamesValues is a type alias that provides validation on its With
// method.
// Metrics may include it as a member to help them satisfy With semantics and
// save some code duplication.
type otelLabelNamesValues []string

// With validates the input, and returns a new aggregate otelLabelNamesValues.
func (lvs otelLabelNamesValues) With(labelValues ...string) otelLabelNamesValues {
	if len(labelValues)%2 != 0 {
		labelValues = append(labelValues, "unknown")
	}
	return append(lvs, labelValues...)
}

// ToLabels is a convenience method to convert a otelLabelNamesValues
// to the native attribute.KeyValue.
func (lvs otelLabelNamesValues) ToLabels() []attribute.KeyValue {
	labels := make([]attribute.KeyValue, len(lvs)/2)
	for i := range labels {
		labels[i] = attribute.String(lvs[2*i], lvs[2*i+1])
	}
	return labels
}
