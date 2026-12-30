package ingressnginx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestBuildIPAllowList(t *testing.T) {
	testCases := []struct {
		desc          string
		sourceRange   string
		expected      []string
		expectedError bool
	}{
		{
			desc:        "IPs and CIDRs",
			sourceRange: "192.168.1.0/24, 10.0.0.1, 2001:db8::/32",
			expected:    []string{"192.168.1.0/24", "10.0.0.1", "2001:db8::/32"},
		},
		{
			desc:          "invalid CIDR prefix length",
			sourceRange:   "10.0.0.0/33",
			expectedError: true,
		},
		{
			desc:          "hostname",
			sourceRange:   "10.0.0.0/8, example.com",
			expectedError: true,
		},
		{
			desc:          "space-separated ranges",
			sourceRange:   "10.0.0.0/8 192.168.0.0/16",
			expectedError: true,
		},
		{
			desc:          "trailing comma",
			sourceRange:   "10.0.0.0/8,",
			expectedError: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var ing netv1.Ingress
			ing.SetAnnotations(map[string]string{"nginx.ingress.kubernetes.io/allowlist-source-range": test.sourceRange})

			loc := &location{Config: parseIngressConfig(&ing)}

			var p Provider
			p.buildIPAllowList(t.Context(), loc)

			assert.Equal(t, test.expectedError, loc.Error)
			if test.expectedError {
				assert.Nil(t, loc.IPAllowList)
				return
			}

			require.NotNil(t, loc.IPAllowList)
			assert.Equal(t, test.expected, loc.IPAllowList.SourceRange)
		})
	}
}
