package metrics

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/go-kit/kit/metrics/influx"
	"github.com/go-kit/kit/metrics/statsd"
	"github.com/go-kit/log"
	influxdb "github.com/influxdata/influxdb1-client/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAggregatedCounter_statsd(t *testing.T) {
	store := statsd.New("", log.NewNopLogger())
	flusher := &counterFlusher{}
	counter := newAggregatedCounter(store.NewCounter("counter", 1.0), flusher)

	push := func() string {
		t.Helper()

		var buf bytes.Buffer
		_, err := store.WriteTo(&buf)
		require.NoError(t, err)

		return buf.String()
	}

	counter.With("entrypoint", "a").Add(1)
	counter.With("entrypoint", "a").Add(2)
	counter.With("entrypoint", "b").Add(3)
	assert.Empty(t, push())

	flusher.flush()
	assert.Equal(t, "counter:6.000000|c\n", push())

	flusher.flush()
	assert.Empty(t, push())

	counter.With("entrypoint", "a").Add(0.5)
	assert.Equal(t, "counter:0.500000|c\n", push())
}

func TestAggregatedCounter_labels(t *testing.T) {
	store := influx.New(nil, influxdb.BatchPointsConfig{}, log.NewNopLogger())
	flusher := &counterFlusher{}
	counter := newAggregatedCounter(store.NewCounter("counter"), flusher)

	push := func() []string {
		t.Helper()

		w := &countsWriter{}
		require.NoError(t, store.WriteTo(w))

		slices.Sort(w.points)
		return w.points
	}

	a := counter.With("entrypoint", "a")
	a.Add(1)
	a.Add(2)
	counter.With("entrypoint", "b").Add(3)
	flusher.flush()
	assert.Equal(t, []string{"counter,entrypoint=a count=3", "counter,entrypoint=b count=3"}, push())

	a.Add(4)
	flusher.flush()
	assert.Equal(t, []string{"counter,entrypoint=a count=4"}, push())
}

func TestCounterFlusher_flushOnTick(t *testing.T) {
	store := statsd.New("", log.NewNopLogger())
	flusher := &counterFlusher{}
	counter := newAggregatedCounter(store.NewCounter("counter", 1.0), flusher)

	tick := make(chan time.Time)
	flushed := flusher.flushOnTick(t.Context(), tick)

	counter.With("entrypoint", "a").Add(5)

	tick <- time.Now()
	<-flushed

	var buf bytes.Buffer
	_, err := store.WriteTo(&buf)
	require.NoError(t, err)
	assert.Equal(t, "counter:5.000000|c\n", buf.String())
}

type countsWriter struct {
	points []string
}

func (w *countsWriter) Write(bp influxdb.BatchPoints) error {
	for _, p := range bp.Points() {
		fields, err := p.Fields()
		if err != nil {
			return err
		}

		w.points = append(w.points, fmt.Sprintf("%s,entrypoint=%s count=%v", p.Name(), p.Tags()["entrypoint"], fields["count"]))
	}
	return nil
}
