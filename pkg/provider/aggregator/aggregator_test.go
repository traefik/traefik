package aggregator

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/provider"
	"github.com/traefik/traefik/v3/pkg/safe"
)

func TestProviderAggregator_Provide(t *testing.T) {
	aggregator := ProviderAggregator{
		internalProvider: &providerMock{"internal"},
		fileProvider:     &providerMock{"file"},
		providers: []provider.Provider{
			&providerMock{"salad"},
			&providerMock{"tomato"},
			&providerMock{"onion"},
		},
	}

	cfgCh := make(chan dynamic.Message)
	errCh := make(chan error)
	pool := safe.NewPool(t.Context())

	t.Cleanup(pool.Stop)

	go func() {
		errCh <- aggregator.Provide(cfgCh, pool)
	}()

	// Make sure the file provider is always called first.
	requireReceivedMessageFromProviders(t, cfgCh, []string{"file"})

	// Check if all providers have been called, the order doesn't matter.
	requireReceivedMessageFromProviders(t, cfgCh, []string{"salad", "tomato", "onion", "internal"})

	require.NoError(t, <-errCh)
}

func TestProviderAggregator_Provide_ThrottledFileBeforeInternal(t *testing.T) {
	for range 20 {
		aggregator := ProviderAggregator{
			internalProvider:          &zeroThrottleProviderMock{Name: "internal"},
			fileProvider:              &providerMock{"file"},
			providersThrottleDuration: 50 * time.Millisecond,
		}

		cfgCh := make(chan dynamic.Message, 2)
		pool := safe.NewPool(t.Context())

		require.NoError(t, aggregator.Provide(cfgCh, pool))

		// Even with throttling enabled, the file provider's initial configuration
		// must arrive before the unthrottled internal provider.
		first := <-cfgCh
		second := <-cfgCh
		pool.Stop()

		assert.Equal(t, "file", first.ProviderName)
		assert.Equal(t, "internal", second.ProviderName)
	}
}

func TestProviderAggregator_Provide_ThrottledFileNoInitialMessage(t *testing.T) {
	aggregator := ProviderAggregator{
		internalProvider:          &zeroThrottleProviderMock{Name: "internal"},
		fileProvider:              &noopProviderMock{},
		providersThrottleDuration: 50 * time.Millisecond,
	}

	cfgCh := make(chan dynamic.Message, 1)
	pool := safe.NewPool(t.Context())
	t.Cleanup(pool.Stop)

	require.NoError(t, aggregator.Provide(cfgCh, pool))

	select {
	case msg := <-cfgCh:
		assert.Equal(t, "internal", msg.ProviderName)
	case <-time.After(time.Second):
		require.Fail(t, "Timeout waiting for internal configuration when file provider sends nothing.")
	}
}

func TestProviderAggregator_Provide_ThrottledFileReloadsStillThrottled(t *testing.T) {
	throttle := 150 * time.Millisecond
	filePvd := &reloadableProviderMock{Name: "file", Reload: make(chan struct{}, 2)}
	aggregator := ProviderAggregator{
		fileProvider:              filePvd,
		providersThrottleDuration: throttle,
	}

	cfgCh := make(chan dynamic.Message, 4)
	pool := safe.NewPool(t.Context())
	t.Cleanup(pool.Stop)

	require.NoError(t, aggregator.Provide(cfgCh, pool))

	// Initial message arrives immediately.
	msg := <-cfgCh
	assert.Equal(t, "file", msg.ProviderName)
	sentAt := time.Now()

	// Trigger two rapid reloads; the first reload waits for the throttle window.
	filePvd.Reload <- struct{}{}
	filePvd.Reload <- struct{}{}

	select {
	case msg = <-cfgCh:
		assert.Equal(t, "file", msg.ProviderName)
		assert.GreaterOrEqual(t, time.Since(sentAt), throttle-30*time.Millisecond)
	case <-time.After(time.Second):
		require.Fail(t, "Timeout waiting for throttled reload.")
	}
}

func TestProviderAggregator_Provide_ThrottledFileShutdownDuringSend(t *testing.T) {
	filePvd := &reloadableProviderMock{Name: "file", Reload: make(chan struct{}, 4)}
	aggregator := ProviderAggregator{
		fileProvider:              filePvd,
		providersThrottleDuration: time.Second,
	}

	cfgCh := make(chan dynamic.Message, 1)
	pool := safe.NewPool(t.Context())

	require.NoError(t, aggregator.Provide(cfgCh, pool))
	assert.Equal(t, "file", (<-cfgCh).ProviderName)

	// Send reloads concurrently with Stop; ringChannel must keep draining so Stop cannot hang.
	filePvd.Reload <- struct{}{}
	filePvd.Reload <- struct{}{}

	done := make(chan struct{})
	go func() {
		pool.Stop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		require.Fail(t, "pool.Stop hung while file provider sent reloads during shutdown.")
	}
}

func TestLaunchNamespacedProvider(t *testing.T) {
	// Capture log output
	var buf bytes.Buffer

	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.InfoLevel)

	providerWithNamespace := &mockNamespacedProvider{namespace: "test-namespace"}

	aggregator := ProviderAggregator{
		internalProvider: providerWithNamespace,
	}

	cfgCh := make(chan dynamic.Message)
	pool := safe.NewPool(t.Context())

	t.Cleanup(func() {
		pool.Stop()
		log.Logger = originalLogger
	})

	err := aggregator.Provide(cfgCh, pool)
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Starting provider *aggregator.mockNamespacedProvider (namespace: test-namespace)")
}

// requireReceivedMessageFromProviders makes sure the given providers have emitted a message on the given message channel.
// Providers order is not enforced.
func requireReceivedMessageFromProviders(t *testing.T, cfgCh <-chan dynamic.Message, names []string) {
	t.Helper()

	var msg dynamic.Message
	var receivedMessagesFrom []string

	for range names {
		select {
		case <-time.After(100 * time.Millisecond):
			require.Fail(t, "Timeout while waiting for configuration.")
		case msg = <-cfgCh:
			receivedMessagesFrom = append(receivedMessagesFrom, msg.ProviderName)
		}
	}

	require.ElementsMatch(t, names, receivedMessagesFrom)
}

type providerMock struct {
	Name string
}

func (p *providerMock) Init() error {
	return nil
}

func (p *providerMock) Provide(configurationChan chan<- dynamic.Message, pool *safe.Pool) error {
	configurationChan <- dynamic.Message{
		ProviderName:  p.Name,
		Configuration: &dynamic.Configuration{},
	}

	return nil
}

// mockNamespacedProvider is a mock implementation of NamespacedProvider for testing.
type mockNamespacedProvider struct {
	namespace string
}

func (m *mockNamespacedProvider) Namespace() string {
	return m.namespace
}

func (m *mockNamespacedProvider) Provide(_ chan<- dynamic.Message, _ *safe.Pool) error {
	return nil
}

func (m *mockNamespacedProvider) Init() error {
	return nil
}

type zeroThrottleProviderMock struct {
	Name string
}

func (p *zeroThrottleProviderMock) Init() error {
	return nil
}

func (p *zeroThrottleProviderMock) Provide(configurationChan chan<- dynamic.Message, _ *safe.Pool) error {
	configurationChan <- dynamic.Message{
		ProviderName:  p.Name,
		Configuration: &dynamic.Configuration{},
	}

	return nil
}

func (p *zeroThrottleProviderMock) ThrottleDuration() time.Duration {
	return 0
}

type noopProviderMock struct{}

func (p *noopProviderMock) Provide(_ chan<- dynamic.Message, _ *safe.Pool) error {
	return nil
}

func (p *noopProviderMock) Init() error {
	return nil
}

type reloadableProviderMock struct {
	Name   string
	Reload chan struct{}
}

func (p *reloadableProviderMock) Init() error {
	return nil
}

func (p *reloadableProviderMock) Provide(configurationChan chan<- dynamic.Message, pool *safe.Pool) error {
	configurationChan <- dynamic.Message{
		ProviderName:  p.Name,
		Configuration: &dynamic.Configuration{},
	}

	pool.GoCtx(func(ctx context.Context) {
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.Reload:
				configurationChan <- dynamic.Message{
					ProviderName:  p.Name,
					Configuration: &dynamic.Configuration{},
				}
			}
		}
	})

	return nil
}
