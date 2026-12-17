package httputil

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEarlyResponseWithStalledRequestBody ensures that an upstream response is
// forwarded to the client even when the client has not finished sending its
// request body. This is what allows a backend to reject an upload early (for
// example with a 408 Request Timeout) instead of leaving the client waiting
// until its own timeout.
func TestEarlyResponseWithStalledRequestBody(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}

		// Give up on the stalled request body, as gunicorn does, and answer early.
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		_, _ = io.Copy(io.Discard, reader)
		_, _ = io.WriteString(conn, "HTTP/1.1 408 Request Timeout\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}()

	backendURL, err := url.Parse("http://" + ln.Addr().String())
	require.NoError(t, err)

	transportManager := &transportManagerMock{
		roundTrippers: map[string]http.RoundTripper{"default": http.DefaultTransport},
	}

	handler, err := NewProxyBuilder(transportManager, nil).Build("default", backendURL, true, false, 0)
	require.NoError(t, err)

	proxy := httptest.NewServer(handler)
	t.Cleanup(proxy.Close)

	conn, err := net.Dial("tcp", strings.TrimPrefix(proxy.URL, "http://"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	// Announce 100 bytes but only send 50, then stall.
	_, err = io.WriteString(conn, "POST / HTTP/1.1\r\nHost: example.com\r\nContent-Length: 100\r\nConnection: close\r\n\r\n"+strings.Repeat("a", 50))
	require.NoError(t, err)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))

	line, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "HTTP/1.1 408 Request Timeout", strings.TrimSpace(line))
}
