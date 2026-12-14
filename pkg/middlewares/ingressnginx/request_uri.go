package ingressnginx

import (
	"context"
	"net/http"
)

// originalRequestURIKey is the context key holding the request URI as the client sent it.
type originalRequestURIKey struct{}

// WithOriginalRequestURI returns a request carrying the client request URI unless a
// previous middleware already recorded it. NGINX keeps $request_uri unchanged across
// rewrites, so the first middleware about to rewrite the path records the original value.
func WithOriginalRequestURI(req *http.Request, requestURI string) *http.Request {
	if _, ok := originalRequestURI(req); ok {
		return req
	}

	return req.WithContext(context.WithValue(req.Context(), originalRequestURIKey{}, requestURI))
}

// originalRequestURI returns the client request URI recorded before a rewrite, if any.
func originalRequestURI(req *http.Request) (string, bool) {
	requestURI, ok := req.Context().Value(originalRequestURIKey{}).(string)
	return requestURI, ok
}
