package ping

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestTerminatingIsRaceFree(t *testing.T) {
	t.Parallel()

	h := &Handler{TerminatingStatusCode: http.StatusServiceUnavailable}

	// Simulate context cancellation marking the handler as terminating.
	ctx, cancel := context.WithCancel(context.Background())
	h.WithContext(ctx)
	cancel()

	var wg sync.WaitGroup
	// Concurrent readers of h.terminating (Load) vs the writer (Store in WithContext).
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("expected terminating status code, got %d", rec.Code)
			}
		}()
	}
	wg.Wait()

	// Give the background goroutine from WithContext time to finish.
	time.Sleep(100 * time.Millisecond)
}
