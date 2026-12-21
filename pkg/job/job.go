package job

import (
	"time"

	"github.com/cenkalti/backoff/v7"
)

var _ backoff.BackOff = (*BackOff)(nil)

const (
	defaultMinJobInterval = 30 * time.Second
)

// BackOff is an exponential backoff implementation for long running jobs.
// In long running jobs, an operation() that fails after a long Duration should not increments the backoff period.
// If operation() takes more than MinJobInterval, Reset() is called in NextBackOff().
type BackOff struct {
	*backoff.ExponentialBackOff

	MinJobInterval time.Duration

	startTime time.Time
}

// NewBackOff creates an instance of BackOff using default values.
func NewBackOff(backOff *backoff.ExponentialBackOff) *BackOff {
	return &BackOff{
		ExponentialBackOff: backOff,
		MinJobInterval:     defaultMinJobInterval,
		startTime:          time.Now(),
	}
}

// Reset resets the backoff interval and the elapsed time.
func (b *BackOff) Reset() {
	b.ExponentialBackOff.Reset()
	b.startTime = time.Now()
}

// NextBackOff calculates the next backoff interval.
func (b *BackOff) NextBackOff() time.Duration {
	if time.Since(b.startTime) >= b.MinJobInterval {
		b.Reset()
	}
	return b.ExponentialBackOff.NextBackOff()
}
