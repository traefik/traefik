package httputil

import (
	"bufio"
	"crypto/tls"
	"net"
	"net/http"

	"golang.org/x/net/http/httpguts"
)

// h2cUpgradeHandler removes a client-initiated h2c upgrade before the request reaches the reverse proxy.
// Since go1.24, unencrypted HTTP/2 is served through http.Server#Protocols, which supports prior knowledge only and
// not the deprecated "Upgrade: h2c" mechanism (https://go.dev/doc/go1.24#nethttppkgnethttp).
// As Traefik no longer honors an h2c upgrade, the token has no reason to reach a backend.
//
// This is a temporary workaround for httputil.ReverseProxy, which forwards the token, see https://go.dev/issue/80416.
// It has to be removed once the go directive in go.mod requires a Go release carrying that fix.
type h2cUpgradeHandler struct {
	next http.Handler
}

// newH2CUpgradeHandler wraps next with the h2c upgrade removal behavior.
func newH2CUpgradeHandler(next http.Handler) http.Handler {
	return &h2cUpgradeHandler{next: next}
}

func (h *h2cUpgradeHandler) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if httpguts.HeaderValuesContainsToken(req.Header["Connection"], "Upgrade") &&
		httpguts.HeaderValuesContainsToken([]string{req.Header.Get("Upgrade")}, "h2c") {
		// Removing the Upgrade header is enough: the reverse proxy then computes an empty upgrade type, removes
		// Connection as a hop-by-hop header, and adds neither of them back.
		delete(req.Header, "Upgrade")
	}

	// HTTP2-Settings is connection-specific (RFC 7540 section 3.2.1), so it is not forwarded either.
	delete(req.Header, "Http2-Settings")

	h.next.ServeHTTP(rw, req)
}

// tlsUpgradeHandler makes an upgraded TLS connection close as soon as the backend closes its side.
// Since go1.25, once the backend side of an upgraded connection reaches EOF, httputil.ReverseProxy calls CloseWrite on
// the client connection and waits for the client to close its side (https://go.dev/issue/35892).
// On a *tls.Conn, CloseWrite only sends a close_notify alert and leaves the TCP connection open, which most clients
// (e.g. WebSocket clients) do not act on, so they never learn that the backend is gone
// (https://github.com/traefik/traefik/issues/13999).
type tlsUpgradeHandler struct {
	next http.Handler
}

// newTLSUpgradeHandler wraps next with the upgraded TLS connection closing behavior.
func newTLSUpgradeHandler(next http.Handler) http.Handler {
	return &tlsUpgradeHandler{next: next}
}

func (h *tlsUpgradeHandler) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if httpguts.HeaderValuesContainsToken(req.Header["Connection"], "Upgrade") {
		rw = &tlsUpgradeResponseWriter{ResponseWriter: rw}
	}

	h.next.ServeHTTP(rw, req)
}

// tlsUpgradeResponseWriter hides the CloseWrite method of a hijacked TLS connection,
// so the reverse proxy closes the whole connection instead of only sending a close_notify alert.
// The TCP half-close of other connections is kept.
type tlsUpgradeResponseWriter struct {
	http.ResponseWriter
}

func (w *tlsUpgradeResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *tlsUpgradeResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}

	if _, ok := conn.(*tls.Conn); ok {
		return noCloseWriteConn{Conn: conn}, brw, nil
	}

	return conn, brw, nil
}

// noCloseWriteConn is a net.Conn which does not expose the CloseWrite method of the wrapped connection.
type noCloseWriteConn struct {
	net.Conn
}
