package headers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/label"
	traefikv1alpha1 "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/traefikio/v1alpha1"
)

func TestNew_headerSetIfAbsent(t *testing.T) {
	var middleware traefikv1alpha1.Middleware
	err := json.Unmarshal([]byte(`{
		"spec": {
			"headers": {
				"customRequestHeaders": {"X-Legacy": "request"},
				"requestHeader": {
					"setIfAbsent": {
						"X-Default": "request-default",
						"X-Existing": "request-overwritten",
						"X-Empty": "request-overwritten"
					}
				},
				"responseHeader": {
					"setIfAbsent": {
						"Content-Security-Policy": "default-src 'self'",
						"X-Default": "response-default",
						"X-Existing": "response-overwritten",
						"X-Empty": "response-overwritten"
					}
				}
			}
		}
	}`), &middleware)
	require.NoError(t, err)

	cfg := (&dynamic.Middleware{Headers: middleware.Spec.Headers}).DeepCopy()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "request", r.Header.Get("X-Legacy"))
		assert.Equal(t, "request-existing", r.Header.Get("X-Existing"))
		assert.Equal(t, "request-default", r.Header.Get("X-Default"))
		assert.Equal(t, []string{""}, r.Header.Values("X-Empty"))

		w.Header().Set("Content-Security-Policy", "tenant-policy")
		w.Header().Set("X-Existing", "response-existing")
		w.Header()["X-Empty"] = []string{""}
		w.WriteHeader(http.StatusNoContent)
	})

	mid, err := New(t.Context(), next, *cfg.Headers, "testing")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	req.Header.Set("X-Existing", "request-existing")
	req.Header["X-Empty"] = []string{""}
	rw := httptest.NewRecorder()

	mid.ServeHTTP(rw, req)

	res := rw.Result()
	defer res.Body.Close()

	assert.Equal(t, http.StatusNoContent, res.StatusCode)
	assert.Equal(t, "tenant-policy", res.Header.Get("Content-Security-Policy"))
	assert.Equal(t, "response-existing", res.Header.Get("X-Existing"))
	assert.Equal(t, "response-default", res.Header.Get("X-Default"))
	assert.Equal(t, []string{""}, res.Header.Values("X-Empty"))
}

func TestNew_headerSetIfAbsentFromLabels(t *testing.T) {
	cfg, err := label.DecodeConfiguration(map[string]string{
		"traefik.http.middlewares.test.headers.customrequestheaders.X-Legacy":        "request",
		"traefik.http.middlewares.test.headers.requestheader.setifabsent.X-Default":  "request-default",
		"traefik.http.middlewares.test.headers.responseheader.setifabsent.X-Default": "response-default",
	})
	require.NoError(t, err)

	copied := cfg.DeepCopy()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "request", r.Header.Get("X-Legacy"))
		assert.Equal(t, "request-default", r.Header.Get("X-Default"))

		w.WriteHeader(http.StatusNoContent)
	})

	mid, err := New(t.Context(), next, *copied.HTTP.Middlewares["test"].Headers, "test")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	rw := httptest.NewRecorder()

	mid.ServeHTTP(rw, req)

	res := rw.Result()
	defer res.Body.Close()

	assert.Equal(t, http.StatusNoContent, res.StatusCode)
	assert.Equal(t, "response-default", res.Header.Get("X-Default"))
}
