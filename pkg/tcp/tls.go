package tcp

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// TLSConn is a TLS connection that also carries the name of the TLS config used.
type TLSConn struct {
	WriteCloser

	TLSOptionsName string
}

// Unwrap returns the wrapped connection.
func (t TLSConn) Unwrap() net.Conn {
	return t.WriteCloser
}

// TLSHandler handles TLS connections.
type TLSHandler struct {
	Next           Handler
	Config         *tls.Config
	TLSOptionsName string

	// HandshakeTimeout bounds the duration of the TLS handshake, which happens on the first Read or Write on the connection.
	// When set, Next gets a wrapper of the *tls.Conn instead of the *tls.Conn itself.
	// It must therefore not be set for the HTTPS forwarder:
	// the HTTP server only calls the TLSNextProto handlers (e.g. registered by http2.ConfigureServer) with a *tls.Conn,
	// and the Traefik HTTP server code expects a *tls.Conn too.
	// Zero means no timeout.
	HandshakeTimeout time.Duration
}

// ServeTCP terminates the TLS connection.
func (t *TLSHandler) ServeTCP(ctx context.Context, conn WriteCloser) {
	tlsConn := tls.Server(TLSConn{WriteCloser: conn, TLSOptionsName: t.TLSOptionsName}, t.Config)
	if t.HandshakeTimeout <= 0 {
		t.Next.ServeTCP(ctx, tlsConn)
		return
	}

	t.Next.ServeTCP(ctx, &handshakeConn{Conn: tlsConn, timeout: t.HandshakeTimeout})
}

// handshakeConn is a TLS connection that performs its handshake, bounded by a timeout,
// on the first Read or Write.
type handshakeConn struct {
	*tls.Conn

	timeout time.Duration
	once    sync.Once
	err     error
}

func (c *handshakeConn) Read(p []byte) (int, error) {
	if err := c.handshake(); err != nil {
		return 0, err
	}

	return c.Conn.Read(p)
}

func (c *handshakeConn) Write(p []byte) (int, error) {
	if err := c.handshake(); err != nil {
		return 0, err
	}

	return c.Conn.Write(p)
}

func (c *handshakeConn) handshake() error {
	c.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
		defer cancel()

		c.err = c.Conn.HandshakeContext(ctx)
	})

	return c.err
}

type tlsOptionsNameKey struct{}

func AddTLSOptionsNameInContext(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, tlsOptionsNameKey{}, name)
}

func GetTLSOptionsName(ctx context.Context) string {
	if name, ok := ctx.Value(tlsOptionsNameKey{}).(string); ok {
		return name
	}

	return ""
}
