package ingressnginx

import (
	"context"
	"net/http"
)

type requestURIKey struct{}

// WithRequestURI returns the request with its current request URI kept as the NGINX $request_uri.
// It must be called before the request URI is rewritten:
// in NGINX, $request_uri is the URI sent by the client, and a rewrite does not change it.
// The first kept value wins, so it is safe to call it more than once.
func WithRequestURI(req *http.Request) *http.Request {
	if _, ok := req.Context().Value(requestURIKey{}).(string); ok {
		return req
	}

	return req.WithContext(context.WithValue(req.Context(), requestURIKey{}, req.URL.RequestURI()))
}

// RequestURI returns the NGINX $request_uri of the request:
// the request URI kept by WithRequestURI, or else the current request URI.
func RequestURI(req *http.Request) string {
	if requestURI, ok := req.Context().Value(requestURIKey{}).(string); ok {
		return requestURI
	}

	return req.URL.RequestURI()
}
