package grpcweb

import (
	"context"
	"net/http"

	"github.com/traefik/grpc-web/go/grpcweb"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares"
)

const typeName = "GRPCWeb"

// New builds a new gRPC web request converter.
func New(ctx context.Context, next http.Handler, config dynamic.GrpcWeb, name string) http.Handler {
	middlewares.GetLogger(ctx, name, typeName).Debug().Msg("Creating middleware")

	wrapped := grpcweb.WrapHandler(next, grpcweb.WithCorsForRegisteredEndpointsOnly(false), grpcweb.WithOriginFunc(func(origin string) bool {
		for _, originCfg := range config.AllowOrigins {
			if originCfg == "*" || originCfg == origin {
				return true
			}
		}
		return false
	}))

	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if wrapped.IsGrpcWebRequest(req) {
			req.Header.Set("TE", "trailers")
		}
		wrapped.ServeHTTP(rw, req)
	})
}
