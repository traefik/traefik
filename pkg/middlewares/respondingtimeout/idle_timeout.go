package respondingtimeout

import (
	"io"
	"net/http"
	"sync"
	"time"
)

// wrapIdle bounds each read of the request body by readIdle, and each write of the response by writeIdle,
// as client_body_timeout and send_timeout do in NGINX: the time between two successive operations, not the
// whole request. Zero leaves that side alone. It returns next when both are zero.
//
// A deadline is armed only while a read or a write waits, and cleared when it returns. Over HTTP/2 a deadline
// is a timer of the stream, which resets the stream when it fires, even when nothing waits: a deadline left
// armed between two operations would cut a stream that is only quiet.
//
// Requests that switch protocols (WebSocket, ...) and CONNECT requests are left alone: the handler hijacks the
// connection, and the hijacked connection has no deadline.
func wrapIdle(next http.Handler, readIdle, writeIdle time.Duration) http.Handler {
	if readIdle <= 0 && writeIdle <= 0 {
		return next
	}

	return &idleHandler{next: next, readIdle: readIdle, writeIdle: writeIdle}
}

type idleHandler struct {
	next      http.Handler
	readIdle  time.Duration
	writeIdle time.Duration
}

func (h *idleHandler) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodConnect || isUpgradeRequest(req) {
		h.next.ServeHTTP(rw, req)
		return
	}

	state := &idleState{responseController: http.NewResponseController(rw)}
	defer state.release(req, h.writeIdle)

	if h.readIdle > 0 && req.Body != nil && req.Body != http.NoBody {
		req.Body = &idleBody{ReadCloser: req.Body, state: state, timeout: h.readIdle}
	}

	if h.writeIdle > 0 {
		rw = &idleWriter{ResponseWriter: rw, state: state, timeout: h.writeIdle}
	}

	h.next.ServeHTTP(rw, req)
}

// idleState guards the response controller: the proxy may still read the body from its own goroutine after
// the handler has returned, when the ResponseWriter must not be used anymore (it panics over HTTP/2).
type idleState struct {
	responseController *http.ResponseController

	mu       sync.Mutex
	released bool
}

func (s *idleState) setReadDeadline(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.released {
		_ = s.responseController.SetReadDeadline(t)
	}
}

func (s *idleState) setWriteDeadline(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.released {
		_ = s.responseController.SetWriteDeadline(t)
	}
}

// release ends the use of the response controller when the handler returns.
// net/http writes what is still buffered after the handler returns. Over HTTP/1 a deadline armed here bounds that
// last write, and net/http clears the write deadline once the response is finished (conn.serve, after
// finishRequest), so it is not left for the next request on the connection. Over HTTP/2 the deadline is cleared:
// left armed, it would reset the stream.
func (s *idleState) release(req *http.Request, writeIdle time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.released {
		return
	}
	s.released = true

	if writeIdle <= 0 {
		return
	}

	if req.ProtoMajor == 1 {
		_ = s.responseController.SetWriteDeadline(time.Now().Add(writeIdle))
		return
	}

	_ = s.responseController.SetWriteDeadline(time.Time{})
}

type idleBody struct {
	io.ReadCloser

	state   *idleState
	timeout time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.state.setReadDeadline(time.Now().Add(b.timeout))
	n, err := b.ReadCloser.Read(p)
	b.state.setReadDeadline(time.Time{})

	return n, err
}

type idleWriter struct {
	http.ResponseWriter

	state   *idleState
	timeout time.Duration
}

func (w *idleWriter) Write(p []byte) (int, error) {
	w.state.setWriteDeadline(time.Now().Add(w.timeout))
	n, err := w.ResponseWriter.Write(p)
	w.state.setWriteDeadline(time.Time{})

	return n, err
}

// FlushError is preferred over Flush by http.ResponseController.
func (w *idleWriter) FlushError() error {
	w.state.setWriteDeadline(time.Now().Add(w.timeout))
	err := w.state.responseController.Flush()
	w.state.setWriteDeadline(time.Time{})

	return err
}

func (w *idleWriter) Flush() {
	_ = w.FlushError()
}

func (w *idleWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
