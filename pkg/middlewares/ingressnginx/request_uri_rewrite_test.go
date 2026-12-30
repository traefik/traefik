package ingressnginx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/ingressnginx/rewritetarget"
	"github.com/traefik/traefik/v3/pkg/middlewares/ingressnginx/snippet"
)

// Regression test for https://github.com/traefik/traefik/issues/14535:
// $request_uri in configuration-snippet must keep the client URI when rewrite-target runs first.
func TestRequestURIWithRewriteTargetAndConfigurationSnippet(t *testing.T) {
	t.Parallel()

	var originalURIHeader string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originalURIHeader = r.Header.Get("X-Original-Uri")
		w.WriteHeader(http.StatusOK)
	})

	snippetCfg := &dynamic.Snippet{
		ConfigurationSnippet: `more_set_input_headers "X-Original-Uri: $request_uri";`,
	}
	snippetHandler, err := snippet.New(context.Background(), next, snippetCfg, "snippet")
	require.NoError(t, err)

	rewriteCfg := dynamic.RewriteTarget{
		Regex:       `^/prefix(/|$)(.*)`,
		Replacement: "/$2",
	}
	handler, err := rewritetarget.New(context.Background(), snippetHandler, rewriteCfg, "rewrite-target")
	require.NoError(t, err)

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	resp, err := http.Get(server.URL + "/prefix/v1/resource?a=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/prefix/v1/resource?a=1", originalURIHeader)
}
