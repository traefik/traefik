package rewritetarget

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/ingressnginx"
)

func TestRewriteTarget(t *testing.T) {
	testCases := []struct {
		desc                     string
		path                     string
		config                   dynamic.RewriteTarget
		expectedPath             string
		expectedRawPath          string
		expectedXForwardedPrefix string
		expectedStatusCode       int
		expectedRedirectURL      string
		expectsError             bool
	}{
		{
			desc: "empty replacement",
			config: dynamic.RewriteTarget{
				Replacement: "",
			},
			expectsError: true,
		},
		{
			desc: "invalid regex",
			config: dynamic.RewriteTarget{
				Regex:       `^(?err)/invalid/regexp/([^/]+)$`,
				Replacement: "/valid/$1",
			},
			expectsError: true,
		},
		{
			desc: "plain replacement",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Replacement: "/replacement",
			},
			expectedPath: "/replacement",
		},
		{
			desc: "plain replacement with escaped char in replacement",
			path: "/foo",
			config: dynamic.RewriteTarget{
				Replacement: "/foo%2Fbar",
			},
			expectedPath:    "/foo/bar",
			expectedRawPath: "/foo%2Fbar",
		},
		{
			desc: "plain replacement with x-forwarded-prefix",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Replacement:      "/replacement",
				XForwardedPrefix: "/foo",
			},
			expectedPath:             "/replacement",
			expectedXForwardedPrefix: "/foo",
		},
		{
			desc: "regex with capture group",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Regex:       `^/foo/(.*)`,
				Replacement: "/new/$1",
			},
			expectedPath: "/new/bar",
		},
		{
			desc: "regex with multiple capture groups",
			path: "/downloads/src/source.go",
			config: dynamic.RewriteTarget{
				Regex:       `^(?i)/downloads/([^/]+)/([^/]+)$`,
				Replacement: "/downloads/$1-$2",
			},
			expectedPath: "/downloads/src-source.go",
		},
		{
			desc: "regex with escaped char in replacement",
			path: "/aaa/bbb",
			config: dynamic.RewriteTarget{
				Regex:       `/aaa/bbb`,
				Replacement: "/foo%2Fbar",
			},
			expectedPath:    "/foo/bar",
			expectedRawPath: "/foo%2Fbar",
		},
		{
			desc: "regex - no match passthrough",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Regex:       `^/baz/(.*)`,
				Replacement: "/new/$1",
			},
			expectedPath:    "/foo/bar",
			expectedRawPath: "",
		},
		{
			desc: "regex with x-forwarded-prefix capture group",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Regex:            `^(/foo)/(.*)`,
				Replacement:      "/$2",
				XForwardedPrefix: "$1",
			},
			expectedPath:             "/bar",
			expectedXForwardedPrefix: "/foo",
		},
		{
			desc: "regex with x-forwarded-prefix using third capture group",
			path: "/prefix/sub/endpoint",
			config: dynamic.RewriteTarget{
				Regex:            `^/(prefix)/(sub)/(.*)`,
				Replacement:      "/$3",
				XForwardedPrefix: "/$1/$2",
			},
			expectedPath:             "/endpoint",
			expectedXForwardedPrefix: "/prefix/sub",
		},
		{
			desc: "x-forwarded-prefix not set when regex does not match",
			path: "/foo/bar",
			config: dynamic.RewriteTarget{
				Regex:            `^/baz/(.*)`,
				Replacement:      "/$1",
				XForwardedPrefix: "/baz",
			},
			expectedPath:             "/foo/bar",
			expectedRawPath:          "",
			expectedXForwardedPrefix: "",
		},
		{
			desc: "full URL replacement issues 302 redirect",
			path: "/some/path",
			config: dynamic.RewriteTarget{
				Replacement: "https://bar.example.org/some/path",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/some/path",
		},
		{
			desc: "regex with full URL replacement issues 302 redirect",
			path: "/prefix/foo",
			config: dynamic.RewriteTarget{
				Regex:       `(?i)/prefix(/|$)(.*)`,
				Replacement: "https://bar.example.org/$2",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/foo",
		},
		{
			desc: "regex with full URL replacement - multiple paths, no regex",
			path: "/foo/a/b/c",
			config: dynamic.RewriteTarget{
				Regex:       "",
				Replacement: "https://bar.example.org/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/",
		},
		{
			desc: "path with an absolute redirect URL in the capture group should not issue a 302 redirect",
			path: "/prefix/http://evil.com/malicious",
			config: dynamic.RewriteTarget{
				Regex:       `^/prefix/(.*)`,
				Replacement: "$1",
			},
			expectedStatusCode: http.StatusBadRequest,
		},
		{
			desc: "regex with full URL replacement with no capture groups",
			path: "/foo/a/b/c",
			config: dynamic.RewriteTarget{
				Regex:       "/foo",
				Replacement: "https://bar.example.org/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/",
		},
		{
			desc: "regex with optional capture group and full URL replacement does not leak suffix",
			path: "/originalfoo",
			config: dynamic.RewriteTarget{
				Regex:       `/original(?:/(.*))?`,
				Replacement: "https://bar.example.org/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/",
		},
		{
			desc: "regex with optional capture group and full URL replacement keeps capture",
			path: "/original/foo",
			config: dynamic.RewriteTarget{
				Regex:       `/original(?:/(.*))?`,
				Replacement: "https://bar.example.org/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/foo",
		},
		{
			desc: "regex with optional capture group and full URL replacement matches bare path",
			path: "/original",
			config: dynamic.RewriteTarget{
				Regex:       `/original(?:/(.*))?`,
				Replacement: "https://bar.example.org/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/",
		},
		{
			desc: "trailing group regex with path replacement keeps capture",
			path: "/original/foo",
			config: dynamic.RewriteTarget{
				Regex:       `/original/(.*)`,
				Replacement: "/newpath/$1",
			},
			expectedPath: "/newpath/foo",
		},
		{
			desc: "trailing group regex with path replacement does not match bare path",
			path: "/original",
			config: dynamic.RewriteTarget{
				Regex:       `/original/(.*)`,
				Replacement: "/newpath/$1",
			},
			expectedPath:    "/original",
			expectedRawPath: "",
		},
		{
			desc: "trailing group regex with path replacement does not match prefix without slash",
			path: "/originalfoo",
			config: dynamic.RewriteTarget{
				Regex:       `/original/(.*)`,
				Replacement: "/newpath/$1",
			},
			expectedPath:    "/originalfoo",
			expectedRawPath: "",
		},
		{
			desc: "full URL replacement preserves incoming query",
			path: "/some/path?foo=bar&baz=qux",
			config: dynamic.RewriteTarget{
				Replacement: "https://bar.example.org/some/path",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/some/path?foo=bar&baz=qux",
		},
		{
			desc: "full URL replacement keeps rewrite-supplied query over request query",
			path: "/some/path?foo=bar",
			config: dynamic.RewriteTarget{
				Replacement: "https://bar.example.org/some/path?tenant=acme",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/some/path?tenant=acme",
		},
		{
			desc: "regex with full URL replacement and capture group preserves incoming query",
			path: "/report/view/foo/bar?tenant=acme&id=42",
			config: dynamic.RewriteTarget{
				Regex:       `^/report/view/(.*)`,
				Replacement: "https://portal.example.org/site/$1",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://portal.example.org/site/foo/bar?tenant=acme&id=42",
		},
		{
			desc: "path with ..",
			path: "/foo../bar",
			config: dynamic.RewriteTarget{
				Regex:       `^/foo(.*)`,
				Replacement: "/$1",
			},
			expectedStatusCode: http.StatusBadRequest,
		},
		{
			desc: "capture group without path separator introducing dot-segment traversal",
			path: "/api../admin",
			config: dynamic.RewriteTarget{
				Regex:       `^/api(.*)`,
				Replacement: "/$1",
			},
			expectedStatusCode: http.StatusBadRequest,
		},
		{
			desc: "regex replaces whole path instead of matched prefix",
			path: "/api/v1",
			config: dynamic.RewriteTarget{
				Regex:       "/api",
				Replacement: "/",
			},
			expectedPath: "/",
		},
		{
			desc: "regex replaces whole path dropping unmatched suffix",
			path: "/api/v1/users",
			config: dynamic.RewriteTarget{
				Regex:       "/api",
				Replacement: "/new",
			},
			expectedPath: "/new",
		},
		{
			desc: "regex replaces whole path once on repeated matches",
			path: "/api/api",
			config: dynamic.RewriteTarget{
				Regex:       "/api",
				Replacement: "/new",
			},
			expectedPath: "/new",
		},
		{
			desc: "regex replaces whole path dropping leading and trailing unmatched segments",
			path: "/foo/bar/qux",
			config: dynamic.RewriteTarget{
				Regex:       "/bar",
				Replacement: "/baz",
			},
			expectedPath: "/baz",
		},
		{
			desc: "regex with capture group replaces whole path dropping unmatched suffix",
			path: "/api/v1/users",
			config: dynamic.RewriteTarget{
				Regex:       `^/api/([^/]+)`,
				Replacement: "/svc/$1",
			},
			expectedPath: "/svc/v1",
		},
		{
			desc: "regex with x-forwarded-prefix replaces whole prefix value",
			path: "/api/v1",
			config: dynamic.RewriteTarget{
				Regex:            "/api",
				Replacement:      "/new",
				XForwardedPrefix: "/prefix",
			},
			expectedPath:             "/new",
			expectedXForwardedPrefix: "/prefix",
		},
		{
			desc: "regex with x-forwarded-prefix capture group drops unmatched suffix",
			path: "/api/v1/users",
			config: dynamic.RewriteTarget{
				Regex:            `^/api/([^/]+)`,
				Replacement:      "/new",
				XForwardedPrefix: "/$1",
			},
			expectedPath:             "/new",
			expectedXForwardedPrefix: "/v1",
		},
		{
			desc: "regex alternation with full URL replacement does not leak suffix",
			path: "/a/extra",
			config: dynamic.RewriteTarget{
				Regex:       `/a|/b`,
				Replacement: "https://bar.example.org/dest",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/dest",
		},
		{
			desc: "regex expanding to empty target returns 500",
			path: "/api/v1",
			config: dynamic.RewriteTarget{
				Regex:       "/api",
				Replacement: "$1",
			},
			expectedStatusCode: http.StatusInternalServerError,
		},
		{
			desc: "root regex replaces whole multi-segment path once",
			path: "/a/b",
			config: dynamic.RewriteTarget{
				Regex:       "/",
				Replacement: "/app",
			},
			expectedPath: "/app",
		},
		{
			desc: "regex replaces whole path dropping percent-encoded suffix",
			path: "/api/foo%2Fbar",
			config: dynamic.RewriteTarget{
				Regex:       "/api",
				Replacement: "/",
			},
			expectedPath: "/",
		},
		{
			desc: "unanchored regex with full URL replacement drops leading and trailing segments",
			path: "/foo/bar/qux",
			config: dynamic.RewriteTarget{
				Regex:       "/bar",
				Replacement: "https://bar.example.org/dest",
			},
			expectedStatusCode:  http.StatusFound,
			expectedRedirectURL: "https://bar.example.org/dest",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			var actualPath, actualRawPath, actualXForwardedPrefix, requestURI, nginxRequestURI string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				actualPath = r.URL.Path
				actualRawPath = r.URL.RawPath
				actualXForwardedPrefix = r.Header.Get(xForwardedPrefix)
				requestURI = r.RequestURI
				nginxRequestURI = ingressnginx.RequestURI(r)
			})

			handler, err := New(t.Context(), next, test.config, "test-rewrite-target")
			if test.expectsError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			server := httptest.NewServer(handler)
			defer server.Close()

			client := &http.Client{
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}

			resp, err := client.Get(server.URL + test.path)
			require.NoError(t, err)

			expectedStatus := test.expectedStatusCode
			if expectedStatus == 0 {
				expectedStatus = http.StatusOK
			}
			assert.Equal(t, expectedStatus, resp.StatusCode)

			if test.expectedRedirectURL != "" {
				assert.Equal(t, test.expectedRedirectURL, resp.Header.Get("Location"), "Unexpected redirect location.")
				return
			}

			assert.Equal(t, test.expectedPath, actualPath, "Unexpected path.")
			assert.Equal(t, test.expectedRawPath, actualRawPath, "Unexpected raw path.")
			assert.Equal(t, test.expectedXForwardedPrefix, actualXForwardedPrefix, "Unexpected %s header.", xForwardedPrefix)

			if actualRawPath == "" {
				assert.Equal(t, actualPath, requestURI, "Unexpected request URI.")
			} else {
				assert.Equal(t, actualRawPath, requestURI, "Unexpected request URI.")
			}

			// $request_uri keeps the URI sent by the client.
			if expectedStatus == http.StatusOK {
				clientRequestURI := test.path
				if clientRequestURI == "" {
					clientRequestURI = "/"
				}
				assert.Equal(t, clientRequestURI, nginxRequestURI)
			}
		})
	}
}
