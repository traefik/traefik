package gateway

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_buildHostRule(t *testing.T) {
	testCases := []struct {
		desc             string
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectErr        bool
	}{
		{
			desc:         "Empty (should not happen)",
			expectedRule: "",
		},
		{
			desc: "One Host",
			hostnames: []gatev1.Hostname{
				"Foo",
			},
			expectedRule:     `Host("Foo")`,
			expectedPriority: 3,
		},
		{
			desc: "Multiple Hosts",
			hostnames: []gatev1.Hostname{
				"Foo",
				"Bar",
				"Bir",
			},
			expectedRule:     `(Host("Foo") || Host("Bar") || Host("Bir"))`,
			expectedPriority: 3,
		},
		{
			desc: "Several Host and wildcard",
			hostnames: []gatev1.Hostname{
				"*.bar.foo",
				"bar.foo",
				"foo.foo",
			},
			expectedRule:     `(Host("**.bar.foo") || Host("bar.foo") || Host("foo.foo"))`,
			expectedPriority: 9,
		},
		{
			desc: "Host with wildcard",
			hostnames: []gatev1.Hostname{
				"*.bar.foo",
			},
			expectedRule:     `Host("**.bar.foo")`,
			expectedPriority: 9,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := buildHostRule(test.hostnames)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func Test_buildMatchRule(t *testing.T) {
	testCases := []struct {
		desc             string
		match            gatev1.HTTPRouteMatch
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectedError    bool
	}{
		{
			desc:             "Empty rule and matches",
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc:             "One Host rule without match",
			hostnames:        []gatev1.Hostname{"foo.com"},
			expectedRule:     `Host("foo.com") && PathPrefix("/")`,
			expectedPriority: 8,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPHeaderMatch",
			match: gatev1.HTTPRouteMatch{
				Path: new(gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchPathPrefix),
					Value: new("/"),
				}),
				Headers: nil,
			},
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPHeaderMatch Type",
			match: gatev1.HTTPRouteMatch{
				Path: new(gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchPathPrefix),
					Value: new("/"),
				}),
				Headers: []gatev1.HTTPHeaderMatch{
					{Name: "foo", Value: "bar"},
				},
			},
			expectedRule:     `PathPrefix("/") && Header("foo","bar")`,
			expectedPriority: 20001,
		},
		{
			desc:             "One HTTPRouteMatch with nil HTTPPathMatch",
			match:            gatev1.HTTPRouteMatch{Path: nil},
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPPathMatch Type",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  nil,
					Value: new("/foo/"),
				},
			},
			expectedRule:     `(Path("/foo") || PathPrefix("/foo/"))`,
			expectedPriority: 5000000,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPPathMatch Values",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: nil,
				},
			},
			expectedRule:     `Path("/")`,
			expectedPriority: 2000000000,
		},
		{
			desc: "One Path",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
			},
			expectedRule:     `Path("/foo/")`,
			expectedPriority: 2000000000,
		},
		{
			desc: "Path && Header",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
				Headers: []gatev1.HTTPHeaderMatch{
					{
						Type:  new(gatev1.HeaderMatchExact),
						Name:  "my-header",
						Value: "foo",
					},
				},
			},
			expectedRule:     `Path("/foo/") && Header("my-header","foo")`,
			expectedPriority: 2000020000,
		},
		{
			desc:      "Host && Path && Header",
			hostnames: []gatev1.Hostname{"foo.com"},
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
				Headers: []gatev1.HTTPHeaderMatch{
					{
						Type:  new(gatev1.HeaderMatchExact),
						Name:  "my-header",
						Value: "foo",
					},
				},
			},
			expectedRule:     `Host("foo.com") && Path("/foo/") && Header("my-header","foo")`,
			expectedPriority: 2000020007,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := buildMatchRule(test.hostnames, test.match)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func Test_createCORS(t *testing.T) {
	testCases := []struct {
		desc     string
		filter   *gatev1.HTTPCORSFilter
		expected *dynamic.Middleware
	}{
		{
			desc:   "Empty filter",
			filter: &gatev1.HTTPCORSFilter{},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlMaxAge: new(int64(0)),
				},
			},
		},
		{
			desc: "Plain origins",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://foo.example.com", "https://bar.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginList: []string{"https://foo.example.com", "https://bar.example.com"},
					AccessControlMaxAge:          new(int64(0)),
				},
			},
		},
		{
			desc: "Wildcard origin becomes catch-all regex",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"*"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`.*`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Origin with bare wildcard host",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://*"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`^https://.*$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Origin with wildcard subdomain becomes regex",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://*.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`^https://.*\.example\.com$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Mixed plain and wildcard origins",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://foo.example.com", "https://*.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginList:      []string{"https://foo.example.com"},
					AccessControlAllowOriginListRegex: []string{`^https://.*\.example\.com$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "All fields set",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins:     []gatev1.CORSOrigin{"https://foo.example.com"},
				AllowCredentials: new(true),
				AllowMethods:     []gatev1.HTTPMethodWithWildcard{"GET", "POST"},
				AllowHeaders:     []gatev1.HTTPHeaderName{"X-Foo", "X-Bar"},
				ExposeHeaders:    []gatev1.HTTPHeaderName{"X-Baz"},
				MaxAge:           600,
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowCredentials: true,
					AccessControlAllowOriginList:  []string{"https://foo.example.com"},
					AccessControlAllowMethods:     []string{"GET", "POST"},
					AccessControlAllowHeaders:     []string{"X-Foo", "X-Bar"},
					AccessControlExposeHeaders:    []string{"X-Baz"},
					AccessControlMaxAge:           new(int64(600)),
				},
			},
		},
		{
			desc: "AllowCredentials explicitly false",
			filter: &gatev1.HTTPCORSFilter{
				AllowCredentials: new(false),
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowCredentials: false,
					AccessControlMaxAge:           new(int64(0)),
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			filterSource := dynamic.KubernetesRef{Kind: "HTTPRoute", Name: "route", Path: "/spec/rules/0/filters/0"}
			test.expected.Metadata = k8s.NewMetadata(filterSource)

			assert.Equal(t, test.expected, createCORS(test.filter, filterSource))
		})
	}
}

func Test_loadRequestMirror(t *testing.T) {
	testCases := []struct {
		desc                string
		filter              gatev1.HTTPRequestMirrorFilter
		expectedNumerator   int64
		expectedDenominator int64
	}{
		{
			desc:                "no percent nor fraction",
			expectedNumerator:   1,
			expectedDenominator: 1,
		},
		{
			desc:                "percent",
			filter:              gatev1.HTTPRequestMirrorFilter{Percent: new(int32(20))},
			expectedNumerator:   20,
			expectedDenominator: 100,
		},
		{
			desc:                "fraction",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 25, Denominator: new(int32(50))}},
			expectedNumerator:   25,
			expectedDenominator: 50,
		},
		{
			desc:                "fraction with default denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 42}},
			expectedNumerator:   42,
			expectedDenominator: 100,
		},
		{
			desc:                "fraction below one percent",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 5, Denominator: new(int32(1000))}},
			expectedNumerator:   5,
			expectedDenominator: 1000,
		},
		{
			desc:                "numerator greater than denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 3, Denominator: new(int32(2))}},
			expectedNumerator:   2,
			expectedDenominator: 2,
		},
		{
			desc:                "invalid denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 1, Denominator: new(int32(0))}},
			expectedNumerator:   0,
			expectedDenominator: 1,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			// A cross-provider backend reference is loaded without any Kubernetes resource.
			test.filter.BackendRef = gatev1.BackendObjectReference{
				Group: new(gatev1.Group("traefik.io")),
				Kind:  new(gatev1.Kind("TraefikService")),
				Name:  "mirror@file",
			}
			route := &gatev1.HTTPRoute{Namespace: "default"}
			conf := &dynamic.Configuration{HTTP: &dynamic.HTTPConfiguration{
				Middlewares: map[string]*dynamic.Middleware{},
				Services:    map[string]*dynamic.Service{},
			}}

			filterSource := dynamic.KubernetesRef{Kind: "HTTPRoute", Name: "route", Path: "/spec/rules/0/filters/0"}

			var p Provider
			middleware, err := p.loadRequestMirror(t.Context(), "gateway", "default", gatewayListener{}, conf, "mirror", route, filterSource, &test.filter, nil, nil)
			require.NoError(t, err)

			expected := &dynamic.Middleware{
				RequestMirror: &dynamic.RequestMirror{
					Service:     "mirror@file",
					Numerator:   test.expectedNumerator,
					Denominator: test.expectedDenominator,
				},
				Metadata: k8s.NewMetadata(filterSource),
			}
			assert.Equal(t, expected, middleware)
		})
	}
}

func TestHTTPRoutePrecedence(t *testing.T) {
	prefix := func(v string) *gatev1.HTTPPathMatch {
		return &gatev1.HTTPPathMatch{Type: new(gatev1.PathMatchPathPrefix), Value: new(v)}
	}
	exact := func(v string) *gatev1.HTTPPathMatch {
		return &gatev1.HTTPPathMatch{Type: new(gatev1.PathMatchExact), Value: new(v)}
	}
	makeHeaders := func(n int) []gatev1.HTTPHeaderMatch {
		hdrs := make([]gatev1.HTTPHeaderMatch, 0, n)
		for i := range n {
			hdrs = append(hdrs, gatev1.HTTPHeaderMatch{
				Name:  gatev1.HTTPHeaderName(fmt.Sprintf("X-Hdr-%02d", i)),
				Value: "1",
			})
		}
		return hdrs
	}
	makeQueries := func(n int) []gatev1.HTTPQueryParamMatch {
		qps := make([]gatev1.HTTPQueryParamMatch, 0, n)
		for i := range n {
			qps = append(qps, gatev1.HTTPQueryParamMatch{
				Name:  gatev1.HTTPHeaderName(fmt.Sprintf("q%02d", i)),
				Value: "1",
			})
		}
		return qps
	}
	setReqHeaders := func(req *http.Request, n int) {
		for i := range n {
			req.Header.Set(fmt.Sprintf("X-Hdr-%02d", i), "1")
		}
	}
	buildQuerySuffix := func(n int) string {
		if n == 0 {
			return ""
		}
		parts := make([]string, 0, n)
		for i := range n {
			parts = append(parts, fmt.Sprintf("q%02d=1", i))
		}
		return "?" + strings.Join(parts, "&")
	}

	newMux := func(t *testing.T, specs []struct {
		name      string
		hostnames []gatev1.Hostname
		match     gatev1.HTTPRouteMatch
		ruleBonus int
	}) http.Handler {
		t.Helper()
		parser, err := httpmuxer.NewSyntaxParser()
		require.NoError(t, err)
		mux := httpmuxer.NewMuxer(parser, nil)
		for _, s := range specs {
			rule, priority := buildMatchRule(s.hostnames, s.match)
			priority += s.ruleBonus
			name := s.name
			require.NoError(t, mux.AddRoute(rule, "default", priority, "", http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				_, _ = rw.Write([]byte(name))
			})))
		}
		return mux
	}

	assertRoute := func(t *testing.T, h http.Handler, req *http.Request, want string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Body.String())
	}

	t.Run("longer PathPrefix beats shorter PathPrefix with method, headers, and queries", func(t *testing.T) {
		h := newMux(t, []struct {
			name      string
			hostnames []gatev1.Hostname
			match     gatev1.HTTPRouteMatch
			ruleBonus int
		}{
			{
				name:      "api-get",
				match:     gatev1.HTTPRouteMatch{Path: prefix("/api"), Method: new(gatev1.HTTPMethodGet)},
				ruleBonus: 16,
			},
			{
				name:  "api-v1",
				match: gatev1.HTTPRouteMatch{Path: prefix("/api/v1")},
			},
			{
				name: "app-max-lower-tiers",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix("/app"),
					Method:      new(gatev1.HTTPMethodGet),
					Headers:     makeHeaders(16),
					QueryParams: makeQueries(16),
				},
				ruleBonus: 16,
			},
			{
				name:  "app-v2",
				match: gatev1.HTTPRouteMatch{Path: prefix("/app/v2")},
			},
		})

		assertRoute(t, h, httptest.NewRequest(http.MethodGet, "/api/v1/users", nil), "api-v1")

		req := httptest.NewRequest(http.MethodGet, "/app/v2/items"+buildQuerySuffix(16), nil)
		setReqHeaders(req, 16)
		assertRoute(t, h, req, "app-v2")
	})

	t.Run("Exact path beats very long PathPrefix with max lower tiers", func(t *testing.T) {
		longPrefix := "/" + strings.Repeat("a/", 510) + "target"
		veryLongPrefix := "/" + strings.Repeat("b", 2047)
		h := newMux(t, []struct {
			name      string
			hostnames []gatev1.Hostname
			match     gatev1.HTTPRouteMatch
			ruleBonus int
		}{
			{
				name: "long-prefix",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix(longPrefix),
					Method:      new(gatev1.HTTPMethodGet),
					Headers:     makeHeaders(24),
					QueryParams: makeQueries(19),
				},
				ruleBonus: 16,
			},
			{
				name:  "exact",
				match: gatev1.HTTPRouteMatch{Path: exact(longPrefix)},
			},
		})

		req := httptest.NewRequest(http.MethodGet, longPrefix+buildQuerySuffix(19), nil)
		setReqHeaders(req, 24)
		assertRoute(t, h, req, "exact")

		_, exactPriority := buildMatchRule(nil, gatev1.HTTPRouteMatch{Path: exact("/x")})
		_, cappedPrefixPriority := buildMatchRule(nil, gatev1.HTTPRouteMatch{
			Path:        prefix(veryLongPrefix),
			Method:      new(gatev1.HTTPMethodGet),
			Headers:     makeHeaders(30),
			QueryParams: makeQueries(30),
		})
		assert.Greater(t, exactPriority, cappedPrefixPriority+16)
	})

	t.Run("non-root PathPrefix beats catch-all root PathPrefix with max lower tiers", func(t *testing.T) {
		h := newMux(t, []struct {
			name      string
			hostnames []gatev1.Hostname
			match     gatev1.HTTPRouteMatch
			ruleBonus int
		}{
			{
				name: "root-loaded",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix("/"),
					Method:      new(gatev1.HTTPMethodGet),
					Headers:     makeHeaders(16),
					QueryParams: makeQueries(16),
				},
				ruleBonus: 16,
			},
			{
				name:  "short-prefix",
				match: gatev1.HTTPRouteMatch{Path: prefix("/a")},
			},
		})

		req := httptest.NewRequest(http.MethodGet, "/a"+buildQuerySuffix(16), nil)
		setReqHeaders(req, 16)
		assertRoute(t, h, req, "short-prefix")
	})

	t.Run("same prefix: Method beats max Headers+Queries, Header beats max Queries, Query beats empty with rule tie-breaker", func(t *testing.T) {
		h := newMux(t, []struct {
			name      string
			hostnames []gatev1.Hostname
			match     gatev1.HTTPRouteMatch
			ruleBonus int
		}{
			{
				name: "headers-and-queries",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix("/svc"),
					Headers:     makeHeaders(16),
					QueryParams: makeQueries(16),
				},
				ruleBonus: 16,
			},
			{
				name:  "method-only",
				match: gatev1.HTTPRouteMatch{Path: prefix("/svc"), Method: new(gatev1.HTTPMethodGet)},
			},
			{
				name: "post-queries-only",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix("/svc"),
					Method:      new(gatev1.HTTPMethodPost),
					QueryParams: makeQueries(16),
				},
				ruleBonus: 16,
			},
			{
				name: "post-one-header",
				match: gatev1.HTTPRouteMatch{
					Path:    prefix("/svc"),
					Method:  new(gatev1.HTTPMethodPost),
					Headers: makeHeaders(1),
				},
			},
			{
				name:      "put-no-query",
				match:     gatev1.HTTPRouteMatch{Path: prefix("/svc"), Method: new(gatev1.HTTPMethodPut)},
				ruleBonus: 16,
			},
			{
				name: "put-one-query",
				match: gatev1.HTTPRouteMatch{
					Path:        prefix("/svc"),
					Method:      new(gatev1.HTTPMethodPut),
					QueryParams: makeQueries(1),
				},
				ruleBonus: 1,
			},
		})

		reqGet := httptest.NewRequest(http.MethodGet, "/svc/x"+buildQuerySuffix(16), nil)
		setReqHeaders(reqGet, 16)
		assertRoute(t, h, reqGet, "method-only")

		reqPost := httptest.NewRequest(http.MethodPost, "/svc/x"+buildQuerySuffix(16), nil)
		setReqHeaders(reqPost, 1)
		assertRoute(t, h, reqPost, "post-one-header")

		reqPut := httptest.NewRequest(http.MethodPut, "/svc/x?q00=1", nil)
		assertRoute(t, h, reqPut, "put-one-query")
	})

	t.Run("maximum priority stays below 32-bit maxUserPriority", func(t *testing.T) {
		maxHost := gatev1.Hostname(strings.Repeat("a", 253))
		_, priority := buildMatchRule([]gatev1.Hostname{maxHost}, gatev1.HTTPRouteMatch{
			Path:        exact("/" + strings.Repeat("p", 1024)),
			Method:      new(gatev1.HTTPMethodGet),
			Headers:     makeHeaders(30),
			QueryParams: makeQueries(30),
		})
		assert.Less(t, priority+16, math.MaxInt32-1000)
	})
}
