package metrics

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-kit/kit/metrics"
	"github.com/traefik/traefik/v3/pkg/safe"
)

// statefulGauge keeps the value of a gauge in memory,
// and sets the whole value on the wrapped gauge on every Add or Set.
// The StatsD and InfluxDB stores of go-kit reset their gauges at every push,
// so an Add on their gauges only sums the deltas of the current push interval,
// and pushes that partial sum as the value of the gauge.
type statefulGauge struct {
	state       *gaugeState
	gauge       metrics.Gauge
	labelValues []string
}

type gaugeState struct {
	dropLabels bool

	mu     sync.Mutex
	values map[string]float64
}

// newStatefulGauge wraps a gauge of a store which resets its gauges at every push.
// dropLabels must be true when the store ignores the labels (StatsD):
// all the label sets then share a single value.
func newStatefulGauge(gauge metrics.Gauge, dropLabels bool) metrics.Gauge {
	return &statefulGauge{
		state: &gaugeState{
			dropLabels: dropLabels,
			values:     make(map[string]float64),
		},
		gauge: gauge,
	}
}

func (g *statefulGauge) With(labelValues ...string) metrics.Gauge {
	if g.state.dropLabels {
		return g
	}

	return &statefulGauge{
		state:       g.state,
		gauge:       g.gauge.With(labelValues...),
		labelValues: append(slices.Clone(g.labelValues), labelValues...),
	}
}

func (g *statefulGauge) Set(value float64) {
	g.update(func(float64) float64 { return value })
}

func (g *statefulGauge) Add(delta float64) {
	g.update(func(value float64) float64 { return value + delta })
}

func (g *statefulGauge) update(fn func(float64) float64) {
	// The wrapped gauge is set under the lock,
	// so that concurrent updates reach it in the same order as the stored values.
	g.state.mu.Lock()
	defer g.state.mu.Unlock()

	key := strings.Join(g.labelValues, "\x00")
	value := fn(g.state.values[key])
	g.state.values[key] = value

	g.gauge.Set(value)
}

// bufferedCounter keeps the sum of the additions to a counter in memory, as a Prometheus counter does,
// and adds it to the wrapped counter only before the metrics are pushed.
// The StatsD, DogStatsD and InfluxDB stores of go-kit keep every addition until the next push,
// under a lock shared by all their counters,
// which is too costly for the counters added to on every read and write of a TCP connection.
//
// It is a handle on one label set of a metric: With returns a new handle,
// and all the handles given the same labels add to the same sum.
type bufferedCounter struct {
	metric      *counterMetric
	value       *counterValue
	labelValues []string
}

// counterMetric is one counter metric of a store, e.g. the TCP received bytes,
// with the sums of all the label sets it has been given.
type counterMetric struct {
	counter metrics.Counter

	// The label sets are keyed by their joined label values.
	// They are never removed, as the connections still open may hold them.
	// A label set is stored once and then loaded by every connection given its labels,
	// which a sync.Map does without the connections contending on a lock.
	values sync.Map
}

// counterValue is the sum of the additions to one label set of a metric since the last flush.
type counterValue struct {
	// counterWithLabels is the wrapped counter, given the labels of the label set once,
	// so that the flush does not give them again at every push.
	counterWithLabels metrics.Counter
	// sum is an integer, so that it can be added to atomically.
	sum atomic.Uint64
}

// newBufferedCounter wraps a counter of a store which keeps every addition until the next push.
// The sums are added to the store by the given flusher.
func newBufferedCounter(counter metrics.Counter, flusher *bufferedCounterFlusher) metrics.Counter {
	metric := &counterMetric{counter: counter}
	flusher.register(metric)

	return &bufferedCounter{
		metric: metric,
		value:  metric.valueFor(nil),
	}
}

func (c *bufferedCounter) With(labelValues ...string) metrics.Counter {
	lvs := append(slices.Clone(c.labelValues), labelValues...)

	// A new handle is returned, as the receiver is shared by all the connections
	// and must keep its own labels, as go-kit counters do.
	return &bufferedCounter{
		metric:      c.metric,
		value:       c.metric.valueFor(lvs),
		labelValues: lvs,
	}
}

func (c *bufferedCounter) Add(delta float64) {
	// The deltas which cannot be summed as integers are rare enough to be added to the store as they are.
	if delta < 0 || delta != math.Trunc(delta) {
		c.value.counterWithLabels.Add(delta)
		return
	}

	c.value.sum.Add(uint64(delta))
}

// valueFor returns the sum of the given label set, which is created on its first use.
func (m *counterMetric) valueFor(labelValues []string) *counterValue {
	key := strings.Join(labelValues, "\x00")

	if value, ok := m.values.Load(key); ok {
		return value.(*counterValue)
	}

	// When a label set is first used by several connections at once, only one of the values is stored,
	// and the others are dropped, which is harmless as giving labels to a go-kit counter has no side effect.
	value, _ := m.values.LoadOrStore(key, &counterValue{counterWithLabels: m.counter.With(labelValues...)})

	return value.(*counterValue)
}

func (m *counterMetric) flush() {
	m.values.Range(func(_, value any) bool {
		v := value.(*counterValue)

		// Swap reads and resets the sum at once, so that an addition made meanwhile is kept for the next flush.
		if sum := v.sum.Swap(0); sum > 0 {
			v.counterWithLabels.Add(float64(sum))
		}

		return true
	})
}

// bufferedCounterFlusher adds the sums of the buffered counters of a store to the store.
type bufferedCounterFlusher struct {
	metricsMu sync.RWMutex
	metrics   []*counterMetric
}

func (f *bufferedCounterFlusher) register(metric *counterMetric) {
	f.metricsMu.Lock()
	defer f.metricsMu.Unlock()

	f.metrics = append(f.metrics, metric)
}

func (f *bufferedCounterFlusher) flush() {
	f.metricsMu.RLock()
	defer f.metricsMu.RUnlock()

	for _, metric := range f.metrics {
		metric.flush()
	}
}

// flushOnTick returns a channel receiving the ticks of the given one,
// each once the sums have been added to the store, so that the push following the tick includes them.
func (f *bufferedCounterFlusher) flushOnTick(ctx context.Context, tick <-chan time.Time) <-chan time.Time {
	flushed := make(chan time.Time)

	safe.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case t := <-tick:
				f.flush()

				select {
				case flushed <- t:
				case <-ctx.Done():
					return
				}
			}
		}
	})

	return flushed
}
