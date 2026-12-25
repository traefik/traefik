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
			// During the race window the flag may be true or false;
			// the important property is that Load/Store never race.
			if rec.Code != http.StatusOK && rec.Code != http.StatusServiceUnavailable {
				t.Errorf("unexpected status code, got %d", rec.Code)
			}
		}()
	}
	wg.Wait()

	// Once all readers are done, the background Store(true) must have
	// executed, so ServeHTTP must report terminating. Poll briefly to
	// let the WithContext goroutine run rather than asserting timing.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
		if rec.Code == http.StatusServiceUnavailable {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("handler never reported terminating after context cancel")
}
