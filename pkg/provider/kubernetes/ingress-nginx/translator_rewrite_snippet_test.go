package ingressnginx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

func TestApplyMiddlewaresRewriteTargetBeforeSnippet(t *testing.T) {
	conf := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers:     make(map[string]*dynamic.Router),
			Middlewares: make(map[string]*dynamic.Middleware),
		},
	}

	loc := &location{
		RewriteTarget: &dynamic.RewriteTarget{
			Regex:       `^/prefix(/|$)(.*)`,
			Replacement: "/$2",
		},
		SnippetAuth: &dynamic.Snippet{
			ConfigurationSnippet: `more_set_input_headers "X-Original-Uri: $request_uri";`,
		},
	}
	rt := &dynamic.Router{
		EntryPoints: []string{"web"},
		Service:     "backend",
	}

	p := &Provider{}
	p.applyMiddlewares(nil, loc, "router", rt, conf)

	rewriteIdx := -1
	snippetIdx := -1
	for i, name := range rt.Middlewares {
		switch name {
		case "router-rewrite-target":
			rewriteIdx = i
		case "router-snippet":
			snippetIdx = i
		}
	}

	require.NotEqual(t, -1, rewriteIdx)
	require.NotEqual(t, -1, snippetIdx)
	assert.Less(t, rewriteIdx, snippetIdx)
}
