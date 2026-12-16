package grpcweb

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

func TestTETrailers(t *testing.T) {
	testCases := []struct {
		name        string
		contentType string
		want        string
	}{
		{name: "gRPC-Web", contentType: "application/grpc-web+proto", want: "trailers"},
		{name: "gRPC-Web text", contentType: "application/grpc-web-text+proto", want: "trailers"},
		{name: "native gRPC", contentType: "application/grpc"},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			handler := New(t.Context(), http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				assert.Equal(t, test.want, req.Header.Get("Te"))
				rw.WriteHeader(http.StatusNoContent)
			}), dynamic.GrpcWeb{}, "test-grpcweb")

			req := httptest.NewRequest(http.MethodPost, "/test.Service/Call", http.NoBody)
			req.Header.Set("Content-Type", test.contentType)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNoContent, rec.Code)
		})
	}
}
