package metrics

import (
	"context"
	"crypto/tls"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	gokitmetrics "github.com/go-kit/kit/metrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/observability/metrics"
	"github.com/traefik/traefik/v3/pkg/tcp"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
)

func TestRouterMetricsHandler(t *testing.T) {
	testCases := []struct {
		desc     string
		registry metrics.Registry
		wrapped  bool
	}{
		{
			desc: "no registry",
		},
		{
			desc:     "TCP routers metrics disabled",
			registry: newRegistryMock(false),
		},
		{
			desc:     "TCP routers metrics enabled",
			registry: newRegistryMock(true),
			wrapped:  true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			next := tcp.HandlerFunc(func(_ context.Context, conn tcp.WriteCloser) {})

			handler, err := RouterMetricsHandler(t.Context(), test.registry, "web", "router@file", "service@file", nil)(next)
			require.NoError(t, err)

			_, wrapped := handler.(*metricsMiddleware)
			assert.Equal(t, test.wrapped, wrapped)
		})
	}
}

func TestMetricsMiddleware_ServeTCP(t *testing.T) {
	registry := newRegistryMock(true)

	var openConnections map[string]float64
	next := tcp.HandlerFunc(func(_ context.Context, conn tcp.WriteCloser) {
		openConnections = maps.Clone(registry.gauge.values)

		_, err := conn.Read(make([]byte, 8))
		assert.NoError(t, err)

		_, err = conn.Write([]byte("hello"))
		assert.NoError(t, err)
	})

	handler := NewRouterMiddleware(t.Context(), next, registry, "web", "router@file", "service@file", &dynamic.RouterTCPTLSConfig{Passthrough: true})

	handler.ServeTCP(t.Context(), connMock{localAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}})

	labels := "traefik.entrypoint.name=web,traefik.router.name=router@file,traefik.service.name=service@file,traefik.tls.mode=passthrough,network.type=ipv4"

	// The connection is counted while it is served, and released afterwards.
	assert.Equal(t, map[string]float64{labels: 1}, openConnections)
	assert.Equal(t, map[string]float64{labels: 0}, registry.gauge.values)
	assert.Equal(t, map[string]float64{labels: 1}, registry.counter.values)
	assert.Equal(t, map[string]float64{labels: 4}, registry.receivedBytes.values)
	assert.Equal(t, map[string]float64{labels: 5}, registry.sentBytes.values)
	assert.Equal(t, map[string]int{labels: 1}, registry.connectionDuration.observations)
	assert.Empty(t, registry.tlsGauge.values)
	assert.Empty(t, registry.tlsCounter.values)
	assert.Empty(t, registry.tlsReceivedBytes.values)
	assert.Empty(t, registry.tlsSentBytes.values)
	assert.Empty(t, registry.tlsConnectionDuration.observations)
}

func TestMetricsMiddleware_ServeTCP_tls(t *testing.T) {
	cert, err := generate.DefaultCertificate()
	require.NoError(t, err)

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	go func() {
		client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true})
		_, _ = client.Write([]byte("ping"))
		_, _ = io.ReadFull(client, make([]byte, 5))
	}()

	registry := newRegistryMock(true)

	var beforeHandshake, afterHandshake, countedBeforeHandshake map[string]float64
	next := tcp.HandlerFunc(func(_ context.Context, conn tcp.WriteCloser) {
		beforeHandshake = maps.Clone(registry.tlsGauge.values)
		countedBeforeHandshake = maps.Clone(registry.tlsCounter.values)

		_, err := io.ReadFull(conn, make([]byte, 4))
		assert.NoError(t, err)

		afterHandshake = maps.Clone(registry.tlsGauge.values)

		_, err = conn.Write([]byte("hello"))
		assert.NoError(t, err)
	})

	handler := NewRouterMiddleware(t.Context(), next, registry, "websecure", "router@file", "service@file", &dynamic.RouterTCPTLSConfig{})

	handler.ServeTCP(t.Context(), tls.Server(serverConn, &tls.Config{
		Certificates: []tls.Certificate{*cert},
		MaxVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256},
	}))

	// The network label is empty because the local address of a pipe is not a TCP one.
	labels := "traefik.entrypoint.name=websecure,traefik.router.name=router@file,traefik.service.name=service@file,network.type=,tls.protocol.version=1.2,tls.cipher=TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"

	terminatedLabels := "traefik.entrypoint.name=websecure,traefik.router.name=router@file,traefik.service.name=service@file,traefik.tls.mode=terminated,network.type="

	assert.Contains(t, registry.gauge.values, terminatedLabels)
	assert.Equal(t, map[string]float64{terminatedLabels: 1}, registry.counter.values)

	// Only the application bytes are counted, the handshake ones are not.
	assert.Equal(t, map[string]float64{terminatedLabels: 4}, registry.receivedBytes.values)
	assert.Equal(t, map[string]float64{terminatedLabels: 5}, registry.sentBytes.values)
	assert.Equal(t, map[string]float64{labels: 4}, registry.tlsReceivedBytes.values)
	assert.Equal(t, map[string]float64{labels: 5}, registry.tlsSentBytes.values)

	// The TLS connection is counted once the handshake is done, and released afterwards.
	assert.Empty(t, beforeHandshake)
	assert.Empty(t, countedBeforeHandshake)
	assert.Equal(t, map[string]float64{labels: 1}, afterHandshake)
	assert.Equal(t, map[string]float64{labels: 0}, registry.tlsGauge.values)
	assert.Equal(t, map[string]float64{labels: 1}, registry.tlsCounter.values)

	assert.Equal(t, map[string]int{terminatedLabels: 1}, registry.connectionDuration.observations)
	assert.Equal(t, map[string]int{labels: 1}, registry.tlsConnectionDuration.observations)
}

func TestMetricsMiddleware_ServeTCP_tlsWithoutData(t *testing.T) {
	cert, err := generate.DefaultCertificate()
	require.NoError(t, err)

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	go func() {
		client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true})
		_ = client.Handshake()
		_ = client.Close()
	}()

	registry := newRegistryMock(true)

	var afterHandshake map[string]float64
	next := tcp.HandlerFunc(func(_ context.Context, conn tcp.WriteCloser) {
		_, err := conn.Read(make([]byte, 4))
		assert.ErrorIs(t, err, io.EOF)

		afterHandshake = maps.Clone(registry.tlsGauge.values)
	})

	handler := NewRouterMiddleware(t.Context(), next, registry, "websecure", "router@file", "service@file", &dynamic.RouterTCPTLSConfig{})

	handler.ServeTCP(t.Context(), tls.Server(serverConn, &tls.Config{
		Certificates: []tls.Certificate{*cert},
		MaxVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256},
	}))

	labels := "traefik.entrypoint.name=websecure,traefik.router.name=router@file,traefik.service.name=service@file,network.type=,tls.protocol.version=1.2,tls.cipher=TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"

	terminatedLabels := "traefik.entrypoint.name=websecure,traefik.router.name=router@file,traefik.service.name=service@file,traefik.tls.mode=terminated,network.type="

	// The TLS connection is counted although its first read fails, as the handshake is done.
	assert.Equal(t, map[string]float64{labels: 1}, afterHandshake)
	assert.Equal(t, map[string]float64{labels: 0}, registry.tlsGauge.values)
	assert.Equal(t, map[string]float64{labels: 1}, registry.tlsCounter.values)
	assert.Equal(t, map[string]int{labels: 1}, registry.tlsConnectionDuration.observations)
	assert.Equal(t, map[string]float64{terminatedLabels: 1}, registry.counter.values)
	assert.Equal(t, map[string]int{terminatedLabels: 1}, registry.connectionDuration.observations)

	// No application data was transferred.
	assert.Empty(t, registry.receivedBytes.values)
	assert.Empty(t, registry.sentBytes.values)
	assert.Empty(t, registry.tlsReceivedBytes.values)
	assert.Empty(t, registry.tlsSentBytes.values)
}

// The TLS handler gives the next handler a wrapper of the *tls.Conn when the handshake is bounded by a timeout.
func TestMetricsMiddleware_ServeTCP_tlsHandshakeTimeout(t *testing.T) {
	cert, err := generate.DefaultCertificate()
	require.NoError(t, err)

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})

	go func() {
		client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true})
		_, _ = client.Write([]byte("ping"))
		_, _ = io.ReadFull(client, make([]byte, 5))
	}()

	registry := newRegistryMock(true)

	next := tcp.HandlerFunc(func(_ context.Context, conn tcp.WriteCloser) {
		_, err := io.ReadFull(conn, make([]byte, 4))
		assert.NoError(t, err)

		_, err = conn.Write([]byte("hello"))
		assert.NoError(t, err)
	})

	handler := &tcp.TLSHandler{
		Next: NewRouterMiddleware(t.Context(), next, registry, "websecure", "router@file", "service@file", &dynamic.RouterTCPTLSConfig{}),
		Config: &tls.Config{
			Certificates: []tls.Certificate{*cert},
			MaxVersion:   tls.VersionTLS12,
			CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256},
		},
		HandshakeTimeout: 5 * time.Second,
	}

	handler.ServeTCP(t.Context(), pipeConn{Conn: serverConn})

	labels := "traefik.entrypoint.name=websecure,traefik.router.name=router@file,traefik.service.name=service@file,network.type=,tls.protocol.version=1.2,tls.cipher=TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"

	assert.Equal(t, map[string]float64{labels: 1}, registry.tlsCounter.values)
	assert.Equal(t, map[string]float64{labels: 0}, registry.tlsGauge.values)
	assert.Equal(t, map[string]float64{labels: 4}, registry.tlsReceivedBytes.values)
	assert.Equal(t, map[string]float64{labels: 5}, registry.tlsSentBytes.values)
	assert.Equal(t, map[string]int{labels: 1}, registry.tlsConnectionDuration.observations)
}

type pipeConn struct {
	net.Conn
}

func (c pipeConn) CloseWrite() error {
	return c.Close()
}

type connMock struct {
	tcp.WriteCloser

	localAddr net.Addr
}

func (c connMock) LocalAddr() net.Addr {
	return c.localAddr
}

func (c connMock) Read(b []byte) (int, error) {
	return copy(b, "ping"), nil
}

func (c connMock) Write(b []byte) (int, error) {
	return len(b), nil
}

type registryMock struct {
	metrics.Registry

	routerEnabled    bool
	counter          *counterMock
	tlsCounter       *counterMock
	gauge            *gaugeMock
	tlsGauge         *gaugeMock
	receivedBytes    *counterMock
	tlsReceivedBytes *counterMock
	sentBytes        *counterMock
	tlsSentBytes     *counterMock

	connectionDuration    *histogramMock
	tlsConnectionDuration *histogramMock
}

func newRegistryMock(routerEnabled bool) *registryMock {
	return &registryMock{
		routerEnabled:    routerEnabled,
		counter:          &counterMock{values: make(map[string]float64)},
		tlsCounter:       &counterMock{values: make(map[string]float64)},
		gauge:            &gaugeMock{values: make(map[string]float64)},
		tlsGauge:         &gaugeMock{values: make(map[string]float64)},
		receivedBytes:    &counterMock{values: make(map[string]float64)},
		tlsReceivedBytes: &counterMock{values: make(map[string]float64)},
		sentBytes:        &counterMock{values: make(map[string]float64)},
		tlsSentBytes:     &counterMock{values: make(map[string]float64)},

		connectionDuration:    &histogramMock{observations: make(map[string]int)},
		tlsConnectionDuration: &histogramMock{observations: make(map[string]int)},
	}
}

func (r *registryMock) IsTCPRouterEnabled() bool {
	return r.routerEnabled
}

func (r *registryMock) RouterTCPConnectionsCounter() gokitmetrics.Counter {
	return r.counter
}

func (r *registryMock) RouterTCPTLSConnectionsCounter() gokitmetrics.Counter {
	return r.tlsCounter
}

func (r *registryMock) RouterTCPOpenConnectionsGauge() gokitmetrics.Gauge {
	return r.gauge
}

func (r *registryMock) RouterTCPTLSOpenConnectionsGauge() gokitmetrics.Gauge {
	return r.tlsGauge
}

func (r *registryMock) RouterTCPReceivedBytesCounter() gokitmetrics.Counter {
	return r.receivedBytes
}

func (r *registryMock) RouterTCPTLSReceivedBytesCounter() gokitmetrics.Counter {
	return r.tlsReceivedBytes
}

func (r *registryMock) RouterTCPSentBytesCounter() gokitmetrics.Counter {
	return r.sentBytes
}

func (r *registryMock) RouterTCPTLSSentBytesCounter() gokitmetrics.Counter {
	return r.tlsSentBytes
}

func (r *registryMock) RouterTCPConnectionDurationHistogram() metrics.ScalableHistogram {
	return r.connectionDuration
}

func (r *registryMock) RouterTCPTLSConnectionDurationHistogram() metrics.ScalableHistogram {
	return r.tlsConnectionDuration
}

// gaugeMock holds the values of a gauge by labels.
type gaugeMock struct {
	values map[string]float64
	labels []string
}

func (g *gaugeMock) With(labelValues ...string) gokitmetrics.Gauge {
	labels := slices.Clone(g.labels)
	for i := 0; i < len(labelValues); i += 2 {
		labels = append(labels, labelValues[i]+"="+labelValues[i+1])
	}

	return &gaugeMock{values: g.values, labels: labels}
}

func (g *gaugeMock) Set(value float64) {
	g.values[strings.Join(g.labels, ",")] = value
}

func (g *gaugeMock) Add(delta float64) {
	g.values[strings.Join(g.labels, ",")] += delta
}

// counterMock holds the values of a counter by labels.
type counterMock struct {
	values map[string]float64
	labels []string
}

func (c *counterMock) With(labelValues ...string) gokitmetrics.Counter {
	labels := slices.Clone(c.labels)
	for i := 0; i < len(labelValues); i += 2 {
		labels = append(labels, labelValues[i]+"="+labelValues[i+1])
	}

	return &counterMock{values: c.values, labels: labels}
}

func (c *counterMock) Add(delta float64) {
	c.values[strings.Join(c.labels, ",")] += delta
}

// histogramMock holds the number of observations of a histogram by labels.
type histogramMock struct {
	observations map[string]int
	labels       []string
}

func (h *histogramMock) With(labelValues ...string) metrics.ScalableHistogram {
	labels := slices.Clone(h.labels)
	for i := 0; i < len(labelValues); i += 2 {
		labels = append(labels, labelValues[i]+"="+labelValues[i+1])
	}

	return &histogramMock{observations: h.observations, labels: labels}
}

func (h *histogramMock) ObserveFromStart(time.Time) {
	h.Observe(0)
}

func (h *histogramMock) Observe(float64) {
	h.observations[strings.Join(h.labels, ",")]++
}
