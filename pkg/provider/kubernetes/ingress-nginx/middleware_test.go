package ingressnginx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/redirect"
	netv1 "k8s.io/api/networking/v1"
)

func TestBuildFromToWwwRedirect(t *testing.T) {
	testCases := []struct {
		desc     string
		hostname string
		enabled  bool
		allHosts map[string]bool
		expected *middlewareFromToWwwRedirect
	}{
		{
			desc:     "annotation not set",
			hostname: "example.com",
		},
		{
			desc:     "default backend has no hostname",
			hostname: "",
			enabled:  true,
		},
		{
			desc:     "non-www host redirects to www",
			hostname: "example.com",
			enabled:  true,
			expected: &middlewareFromToWwwRedirect{
				ExtraRouterRule: `Host("www.example.com")`,
				TargetHostname:  "example.com",
			},
		},
		{
			desc:     "www host redirects to www",
			hostname: "www.example.com",
			enabled:  true,
			expected: &middlewareFromToWwwRedirect{
				ExtraRouterRule: `Host("example.com")`,
				TargetHostname:  "www.example.com",
			},
		},
		{
			desc:     "www counterpart already served",
			hostname: "example.com",
			enabled:  true,
			allHosts: map[string]bool{"www.example.com": true},
		},
		{
			desc:     "non-www counterpart already served",
			hostname: "www.example.com",
			enabled:  true,
			allHosts: map[string]bool{"example.com": true},
		},
		{
			desc:     "wildcard host",
			hostname: "*.example.com",
			enabled:  true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			loc := &location{Config: IngressConfig{}}
			if test.enabled {
				loc.Config.FromToWwwRedirect = new(true)
			}

			p := &Provider{}
			p.buildFromToWwwRedirect(loc, test.hostname, test.allHosts)

			assert.Equal(t, test.expected, loc.FromToWwwRedirect)
		})
	}
}

func TestBuildCORS(t *testing.T) {
	testCases := []struct {
		desc              string
		allowOrigin       string
		expectedList      []string
		expectedRegexList []string
	}{
		{
			desc:         "no annotation defaults to any origin",
			expectedList: []string{"*"},
		},
		{
			desc:         "any origin",
			allowOrigin:  "*",
			expectedList: []string{"*"},
		},
		{
			desc:         "exact origin",
			allowOrigin:  "https://example.com",
			expectedList: []string{"https://example.com"},
		},
		{
			desc:              "single-level wildcard origin",
			allowOrigin:       "https://*.example.com",
			expectedRegexList: []string{`^(?i)https://[A-Za-z0-9-]+\.example\.com$`},
		},
		{
			desc:              "single-level wildcard origin with a port",
			allowOrigin:       "https://*.example.com:8443",
			expectedRegexList: []string{`^(?i)https://[A-Za-z0-9-]+\.example\.com:8443$`},
		},
		{
			desc:              "single-level wildcard origin on a subdomain",
			allowOrigin:       "https://*.foo.example.com",
			expectedRegexList: []string{`^(?i)https://[A-Za-z0-9-]+\.foo\.example\.com$`},
		},
		{
			desc:              "exact and wildcard origins",
			allowOrigin:       "https://*.example.com, https://exact.example.org",
			expectedList:      []string{"https://exact.example.org"},
			expectedRegexList: []string{`^(?i)https://[A-Za-z0-9-]+\.example\.com$`},
		},
		{
			desc:        "unsupported wildcard not followed by a label separator",
			allowOrigin: "https://*example.com",
		},
		{
			desc:        "unsupported wildcard in the middle of the host",
			allowOrigin: "https://foo.*.example.com",
		},
		{
			desc:        "unsupported multiple wildcards",
			allowOrigin: "https://*.*.example.com",
		},
		{
			desc:        "unsupported wildcard without a scheme",
			allowOrigin: "*.example.com",
		},
		{
			desc:        "unsupported wildcard with an uppercase scheme",
			allowOrigin: "HTTPS://*.example.com",
		},
		{
			desc:        "unsupported wildcard with a path",
			allowOrigin: "https://*.example.com/foo",
		},
		{
			desc:         "unsupported wildcard alongside an exact origin",
			allowOrigin:  "https://*example.com, https://exact.example.org",
			expectedList: []string{"https://exact.example.org"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			annotations := map[string]string{"nginx.ingress.kubernetes.io/enable-cors": "true"}
			if test.allowOrigin != "" {
				annotations["nginx.ingress.kubernetes.io/cors-allow-origin"] = test.allowOrigin
			}

			var ing netv1.Ingress
			ing.SetAnnotations(annotations)

			loc := &location{Config: parseIngressConfig(&ing)}

			var p Provider
			p.buildCORS(loc)

			require.NotNil(t, loc.CORS)
			assert.Equal(t, test.expectedList, loc.CORS.AccessControlAllowOriginList)
			assert.Equal(t, test.expectedRegexList, loc.CORS.AccessControlAllowOriginListRegex)
		})
	}
}

func TestBuildLimitAllowlist(t *testing.T) {
	tests := []struct {
		desc     string
		config   IngressConfig
		expected []string
	}{
		{
			desc:   "no annotation",
			config: IngressConfig{},
		},
		{
			desc:     "canonical annotation",
			config:   IngressConfig{LimitAllowlist: new([]string{"10.0.0.0/24", "192.168.1.1"})},
			expected: []string{"10.0.0.0/24", "192.168.1.1"},
		},
		{
			desc:     "legacy alias",
			config:   IngressConfig{LimitWhitelist: new([]string{"10.0.0.0/24"})},
			expected: []string{"10.0.0.0/24"},
		},
		{
			desc: "canonical annotation takes precedence over the alias",
			config: IngressConfig{
				LimitAllowlist: new([]string{"10.0.0.0/24"}),
				LimitWhitelist: new([]string{"192.168.1.1"}),
			},
			expected: []string{"10.0.0.0/24"},
		},
		{
			desc:     "empty values are dropped",
			config:   IngressConfig{LimitAllowlist: new([]string{"10.0.0.0/24", "", "192.168.1.1"})},
			expected: []string{"10.0.0.0/24", "192.168.1.1"},
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var p Provider
			loc := &location{Config: test.config}
			p.buildLimitAllowlist(loc)

			assert.Equal(t, test.expected, loc.LimitAllowlist)
		})
	}
}

func TestBuildRedirect(t *testing.T) {
	tests := []struct {
		desc     string
		config   IngressConfig
		path     string
		useRegex bool
		expected *dynamic.RedirectRegex
	}{
		{
			desc:   "no redirect annotation",
			config: IngressConfig{},
			path:   "/",
		},
		{
			desc:   "temporal redirect without use-regex",
			config: IngressConfig{TemporalRedirect: new("https://redirect.example.com")},
			path:   "/foo",
			expected: &dynamic.RedirectRegex{
				Regex:       ".*",
				Replacement: "https://redirect.example.com",
				StatusCode:  new(http.StatusFound),
			},
		},
		{
			desc:     "temporal redirect with use-regex is case insensitive",
			config:   IngressConfig{TemporalRedirect: new("https://hostname.domain.com/dev/int")},
			path:     "/(dev/?)?$",
			useRegex: true,
			expected: &dynamic.RedirectRegex{
				Regex:       `(?i)^https?://[^/]+/(dev/?)?$`,
				Replacement: "https://hostname.domain.com/dev/int",
				StatusCode:  new(http.StatusFound),
			},
		},
		{
			desc:     "permanent redirect with use-regex is case insensitive",
			config:   IngressConfig{PermanentRedirect: new("https://redirect.example.com/$1$2")},
			path:     "/(example)(/.*)",
			useRegex: true,
			expected: &dynamic.RedirectRegex{
				Regex:       `(?i)^https?://[^/]+/(example)(/.*)`,
				Replacement: "https://redirect.example.com/$1$2",
				StatusCode:  new(http.StatusMovedPermanently),
			},
		},
		{
			desc: "temporal redirect takes precedence over permanent redirect",
			config: IngressConfig{
				PermanentRedirect: new("https://perm.example.com"),
				TemporalRedirect:  new("https://temp.example.com"),
			},
			path:     "/(dev/?)?$",
			useRegex: true,
			expected: &dynamic.RedirectRegex{
				Regex:       `(?i)^https?://[^/]+/(dev/?)?$`,
				Replacement: "https://temp.example.com",
				StatusCode:  new(http.StatusFound),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var p Provider
			loc := &location{
				Config:   test.config,
				Path:     test.path,
				UseRegex: test.useRegex,
			}
			p.buildRedirect(loc)

			assert.Equal(t, test.expected, loc.Redirect)
		})
	}

	redirectExecTests := []struct {
		desc           string
		config         IngressConfig
		path           string
		requestURL     string
		expectedCode   int
		expectedTarget string
	}{
		{
			desc:           "temporal redirect matches uppercase path",
			config:         IngressConfig{TemporalRedirect: new("https://hostname.domain.com/dev/int")},
			path:           "/(dev/?)?$",
			requestURL:     "https://hostname.domain.com/DEV",
			expectedCode:   http.StatusFound,
			expectedTarget: "https://hostname.domain.com/dev/int",
		},
		{
			desc:           "temporal redirect matches mixed-case path with trailing slash",
			config:         IngressConfig{TemporalRedirect: new("https://hostname.domain.com/dev/int")},
			path:           "/(dev/?)?$",
			requestURL:     "https://hostname.domain.com/Dev/",
			expectedCode:   http.StatusFound,
			expectedTarget: "https://hostname.domain.com/dev/int",
		},
		{
			desc:           "temporal redirect matches root path",
			config:         IngressConfig{TemporalRedirect: new("https://hostname.domain.com/dev/int")},
			path:           "/(dev/?)?$",
			requestURL:     "https://hostname.domain.com/",
			expectedCode:   http.StatusFound,
			expectedTarget: "https://hostname.domain.com/dev/int",
		},
		{
			desc:         "temporal redirect skips non-matching subpath",
			config:       IngressConfig{TemporalRedirect: new("https://hostname.domain.com/dev/int")},
			path:         "/(dev/?)?$",
			requestURL:   "https://hostname.domain.com/dev/int",
			expectedCode: http.StatusOK,
		},
		{
			desc:           "permanent redirect preserves capture groups with case-insensitive match",
			config:         IngressConfig{PermanentRedirect: new("https://redirect.example.com/$1$2")},
			path:           "/(example)(/.*)",
			requestURL:     "https://redirect-regex.localhost/EXAMPLE/foo",
			expectedCode:   http.StatusMovedPermanently,
			expectedTarget: "https://redirect.example.com/EXAMPLE/foo",
		},
	}

	for _, test := range redirectExecTests {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var p Provider
			loc := &location{
				Config:   test.config,
				Path:     test.path,
				UseRegex: true,
			}
			p.buildRedirect(loc)
			require.NotNil(t, loc.Redirect)

			next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			})
			h, err := redirect.NewRedirectRegex(context.Background(), next, *loc.Redirect, "test-redirect")
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, test.requestURL, http.NoBody)
			rw := httptest.NewRecorder()
			h.ServeHTTP(rw, req)

			assert.Equal(t, test.expectedCode, rw.Code)
			if test.expectedTarget != "" {
				assert.Equal(t, test.expectedTarget, rw.Header().Get("Location"))
			}
		})
	}
}
