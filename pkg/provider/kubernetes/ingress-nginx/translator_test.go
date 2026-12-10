package ingressnginx

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/redirect"
	traefikhttp "github.com/traefik/traefik/v3/pkg/muxer/http"
)

func TestApplyFromToWwwRedirect(t *testing.T) {
	conf := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers:     make(map[string]*dynamic.Router),
			Middlewares: make(map[string]*dynamic.Middleware),
		},
	}

	loc := &location{
		FromToWwwRedirect: &middlewareFromToWwwRedirect{
			ExtraRouterRule: `Host("www.example.com")`,
			TargetHostname:  "example.com",
		},
	}
	rt := &dynamic.Router{
		EntryPoints: []string{"web"},
		Service:     "backend",
		Middlewares: []string{"router-basic-auth"},
	}

	applyFromToWwwRedirect(loc, "router", rt, conf)

	router := conf.HTTP.Routers["router-from-to-www-redirect"]
	require.NotNil(t, router)

	assert.Equal(t, unavailableServiceName, router.Service)
	assert.Equal(t, []string{"router-from-to-www-redirect"}, router.Middlewares)

	middleware := conf.HTTP.Middlewares["router-from-to-www-redirect"]
	require.NotNil(t, middleware.RedirectRegex)

	next := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusTeapot)
	})

	handler, err := redirect.NewRedirectRegex(t.Context(), next, *middleware.RedirectRegex, "test")
	require.NoError(t, err)

	testCases := []struct {
		desc         string
		host         string
		target       string
		expectedCode int
		expectedLoc  string
	}{
		{
			desc:         "no port",
			host:         "www.example.com",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo",
		},
		{
			desc:         "numeric port",
			host:         "www.example.com:8080",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com:8080/foo",
		},
		{
			desc:         "non-numeric port",
			host:         "www.example.com:x",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo",
		},
		{
			desc:         "empty port",
			host:         "www.example.com:",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo",
		},
		{
			desc:         "multiple ports",
			host:         "www.example.com:8080:90",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com:8080/foo",
		},
		{
			desc:         "port followed by a delimiter",
			host:         "www.example.com:8080;x",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com:8080/foo",
		},
		{
			desc:         "IPv6 literal",
			host:         "[::1]:8080",
			target:       "/foo",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com:8080/foo",
		},
		{
			desc:         "empty authority",
			host:         "",
			target:       "/foo",
			expectedCode: http.StatusTeapot,
		},
		{
			desc:         "root path",
			host:         "www.example.com",
			target:       "/",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/",
		},
		{
			desc:         "trailing slash",
			host:         "www.example.com",
			target:       "/foo/",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo",
		},
		{
			desc:         "trailing slash followed by a query string",
			host:         "www.example.com",
			target:       "/foo/?bar=baz",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo/?bar=baz",
		},
		{
			desc:         "double trailing slash",
			host:         "www.example.com",
			target:       "/foo//",
			expectedCode: http.StatusPermanentRedirect,
			expectedLoc:  "http://example.com/foo/",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, test.target, nil)
			req.Host = test.host

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			assert.Equal(t, test.expectedCode, recorder.Code)
			assert.Equal(t, test.expectedLoc, recorder.Header().Get("Location"))
		})
	}
}

func TestMakeTrailingGroupOptional(t *testing.T) {
	testCases := []struct {
		desc     string
		path     string
		expected string
	}{
		{
			desc:     "trailing capture group",
			path:     "/original/(.*)",
			expected: "/original(?:/(.*))?",
		},
		{
			desc:     "multiple groups wraps only the last one",
			path:     "/foo/(bar)/(.*)",
			expected: "/foo/(bar)(?:/(.*))?",
		},
		{
			desc:     "path starting with a capture group is left unchanged",
			path:     "/(.*)",
			expected: "/(.*)",
		},
		{
			desc:     "path starting with a capture group followed by another group is left unchanged",
			path:     "/(something)(/.+)",
			expected: "/(something)(/.+)",
		},
		{
			desc:     "documented ingress-nginx rewrite pattern is left unchanged",
			path:     "/something(/|$)(.*)",
			expected: "/something(/|$)(.*)",
		},
		{
			desc:     "literal after the group is left unchanged",
			path:     "/foo/(.*)/bar",
			expected: "/foo/(.*)/bar",
		},
		{
			desc:     "escaped literal after the group is left unchanged",
			path:     `/foo/(.*)\.json`,
			expected: `/foo/(.*)\.json`,
		},
		{
			desc:     "anchor after the group is left unchanged",
			path:     "/foo/(.*)$",
			expected: "/foo/(.*)$",
		},
		{
			desc:     "nested groups closing at the end",
			path:     "/foo/((a|b)/.*)",
			expected: "/foo(?:/((a|b)/.*))?",
		},
		{
			desc:     "unbalanced group is left unchanged",
			path:     "/foo/((.*)",
			expected: "/foo/((.*)",
		},
		{
			desc:     "path without capture group",
			path:     "/foo",
			expected: "/foo",
		},
		{
			desc:     "path with trailing slash",
			path:     "/foo/",
			expected: "/foo/",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			assert.Equal(t, test.expected, makeTrailingGroupOptional(test.path))
		})
	}
}

func TestApplyMiddlewaresUpstreamVhostAfterAuth(t *testing.T) {
	conf := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers:     make(map[string]*dynamic.Router),
			Middlewares: make(map[string]*dynamic.Middleware),
		},
	}

	loc := &location{
		UpstreamVhost: &dynamic.UpstreamVHost{VHost: "svc.ns.svc.cluster.local:8084"},
		SnippetAuth: &dynamic.Snippet{
			Auth: &dynamic.Auth{
				Address:       "http://oauth.ns.svc.cluster.local:4180/oauth2/auth",
				AuthSigninURL: "https://$host/oauth2/start?rd=$escaped_request_uri",
			},
		},
	}
	rt := &dynamic.Router{EntryPoints: []string{"web"}, Service: "backend"}

	p := &Provider{}
	p.applyMiddlewares(&model{}, loc, "router", rt, conf)

	require.Contains(t, rt.Middlewares, "router-snippet")
	require.Contains(t, rt.Middlewares, "router-vhost")

	assert.Less(t,
		slices.Index(rt.Middlewares, "router-snippet"),
		slices.Index(rt.Middlewares, "router-vhost"))
}

func TestAppendLimitAllowlistRule(t *testing.T) {
	testCases := []struct {
		desc       string
		allowlist  []string
		remoteAddr string
		match      bool
	}{
		{
			desc:       "single entry, allowed",
			allowlist:  []string{"10.0.0.0/24"},
			remoteAddr: "10.0.0.5:1234",
			match:      true,
		},
		{
			desc:       "single entry, not allowed",
			allowlist:  []string{"10.0.0.0/24"},
			remoteAddr: "10.0.1.5:1234",
		},
		{
			desc:       "multiple entries, first allowed",
			allowlist:  []string{"10.0.0.0/24", "192.168.1.1"},
			remoteAddr: "10.0.0.5:1234",
			match:      true,
		},
		{
			desc:       "multiple entries, second allowed",
			allowlist:  []string{"10.0.0.0/24", "192.168.1.1"},
			remoteAddr: "192.168.1.1:1234",
			match:      true,
		},
		{
			desc:       "multiple entries, not allowed",
			allowlist:  []string{"10.0.0.0/24", "192.168.1.1"},
			remoteAddr: "192.168.1.2:1234",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			parser, err := traefikhttp.NewSyntaxParser()
			require.NoError(t, err)

			muxer := traefikhttp.NewMuxer(parser, nil)

			rule := appendLimitAllowlistRule(`PathPrefix("/")`, test.allowlist)
			handler := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				rw.WriteHeader(http.StatusOK)
			})
			require.NoError(t, muxer.AddRoute(rule, "", 0, "", handler))

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = test.remoteAddr
			rw := httptest.NewRecorder()
			muxer.ServeHTTP(rw, req)

			if test.match {
				assert.Equal(t, http.StatusOK, rw.Code)
			} else {
				assert.Equal(t, http.StatusNotFound, rw.Code)
			}
		})
	}
}
