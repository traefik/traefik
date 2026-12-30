package tcp

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
)

func TestTLSHandler_HandshakeTimeout(t *testing.T) {
	t.Parallel()

	nextCalled := make(chan struct{})
	handler := newTestTLSHandler(t, func(_ context.Context, conn WriteCloser) {
		close(nextCalled)

		// Reads from the connection, as the TCP proxy does.
		_, _ = io.Copy(io.Discard, conn)
		_ = conn.Close()
	})

	conn, err := net.Dial("tcp", serveTestTLSHandler(t, handler))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	// This is a minimal truncated Client Hello message
	// to simulate a hanging connection during TLS handshake.
	_, err = conn.Write([]byte{
		0x16,       // Content Type: Handshake
		0x03, 0x01, // Version: TLS 1.0 (for compatibility)
		0x00, 0x50, // Length: 80 bytes
	})
	require.NoError(t, err)

	errCh := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, conn)
		errCh <- err
	}()

	select {
	case err := <-errCh:
		assert.NoError(t, err)

	case <-time.After(3 * time.Second):
		t.Fatal("Error: Timeout waiting for the TLS handshake to be aborted")
	}

	// The handshake still happens after the next handler (e.g. TCP middlewares) is called.
	select {
	case <-nextCalled:
	default:
		t.Fatal("Error: the next handler was not called before the TLS handshake")
	}
}

func TestTLSHandler_HandshakeTimeout_completedHandshake(t *testing.T) {
	t.Parallel()

	handler := newTestTLSHandler(t, func(_ context.Context, conn WriteCloser) {
		defer conn.Close()

		// Echoes the data sent by the client.
		_, _ = io.Copy(conn, conn)
	})

	conn, err := tls.Dial("tcp", serveTestTLSHandler(t, handler), &tls.Config{
		ServerName:         "foo.bar",
		InsecureSkipVerify: true, //nolint:gosec
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	// The timeout does not apply once the handshake is complete.
	time.Sleep(2 * handler.HandshakeTimeout)

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))

	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(buf))
}

func newTestTLSHandler(t *testing.T, next HandlerFunc) *TLSHandler {
	t.Helper()

	certPEM, keyPEM, err := generate.KeyPair("foo.bar", time.Time{})
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	return &TLSHandler{
		Next:             next,
		Config:           &tls.Config{Certificates: []tls.Certificate{cert}},
		HandshakeTimeout: 500 * time.Millisecond,
	}
}

// serveTestTLSHandler serves the first connection with the handler, and returns the listener address.
func serveTestTLSHandler(t *testing.T, handler *TLSHandler) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		handler.ServeTCP(t.Context(), conn.(*net.TCPConn))
	}()

	return listener.Addr().String()
}
