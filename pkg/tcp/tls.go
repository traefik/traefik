package tcp

import (
	"context"
	"crypto/tls"

	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

// TLSConn is a TLS connection that also carries the name and the fingerprint of the TLS config used.
type TLSConn struct {
	WriteCloser

	TLSOptionsName        string
	TLSOptionsFingerprint traefiktls.Fingerprint
}

// TLSHandler handles TLS connections.
type TLSHandler struct {
	Next                  Handler
	Config                *tls.Config
	TLSOptionsName        string
	TLSOptionsFingerprint traefiktls.Fingerprint
}

// ServeTCP terminates the TLS connection.
func (t *TLSHandler) ServeTCP(conn WriteCloser) {
	t.Next.ServeTCP(tls.Server(TLSConn{
		WriteCloser:           conn,
		TLSOptionsName:        t.TLSOptionsName,
		TLSOptionsFingerprint: t.TLSOptionsFingerprint,
	}, t.Config))
}

type tlsOptionsKey struct{}

type tlsOptions struct {
	name        string
	fingerprint traefiktls.Fingerprint
}

// AddTLSOptionsInContext adds the name and the fingerprint of the TLS options the connection was established with.
func AddTLSOptionsInContext(ctx context.Context, name string, fingerprint traefiktls.Fingerprint) context.Context {
	return context.WithValue(ctx, tlsOptionsKey{}, tlsOptions{name: name, fingerprint: fingerprint})
}

// GetTLSOptionsName returns the name of the TLS options the connection was established with.
func GetTLSOptionsName(ctx context.Context) string {
	options, _ := ctx.Value(tlsOptionsKey{}).(tlsOptions)
	return options.name
}

// GetTLSOptionsFingerprint returns the fingerprint of the TLS options the connection was established with.
func GetTLSOptionsFingerprint(ctx context.Context) traefiktls.Fingerprint {
	options, _ := ctx.Value(tlsOptionsKey{}).(tlsOptions)
	return options.fingerprint
}
