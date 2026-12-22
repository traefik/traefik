package ingressnginx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/middlewares/requestdecorator"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
	netv1 "k8s.io/api/networking/v1"
)

func TestTranslate_exactHostPrecedence(t *testing.T) {
	newLocation := func(name, path string, aliases ...string) *location {
		return &location{
			Namespace:   "default",
			IngressName: name,
			BackendName: name,
			Path:        path,
			PathType:    new(netv1.PathTypePrefix),
			Aliases:     aliases,
		}
	}

	testCases := []struct {
		desc            string
		exactPath       string
		exactAliases    []string
		wildcardAliases []string
		authTLSError    string
		url             string
		expected        string
	}{
		{
			desc:      "exact host wins over a wildcard host with a longer path",
			exactPath: "/",
			url:       "http://app.example.com/api/v1/users",
			expected:  "exact",
		},
		{
			desc:      "wildcard host serves the other hosts",
			exactPath: "/",
			url:       "http://other.example.com/api/v1/users",
			expected:  "wildcard",
		},
		{
			desc:      "wildcard host does not serve the paths missing on the exact host",
			exactPath: "/web",
			url:       "http://app.example.com/api/v1/users",
			expected:  "",
		},
		{
			desc:         "alias of an exact host wins over the wildcard host",
			exactPath:    "/",
			exactAliases: []string{"alias.example.com"},
			url:          "http://alias.example.com/api/v1/users",
			expected:     "exact",
		},
		{
			desc:            "wildcard host keeps serving its own alias",
			exactPath:       "/",
			wildcardAliases: []string{"alias.example.com"},
			url:             "http://alias.example.com/api/v1/users",
			expected:        "wildcard",
		},
		{
			desc:         "auth-tls error of a wildcard host does not affect the exact host",
			exactPath:    "/",
			authTLSError: "secret not found",
			url:          "http://app.example.com/",
			expected:     "exact",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			p := &Provider{NonTLSEntryPoints: []string{"http"}, TLSEntryPoints: []string{"https"}}
			conf := p.translate(t.Context(), &model{
				Backends: map[string]*backend{
					"exact":    {Name: "exact"},
					"wildcard": {Name: "wildcard"},
				},
				Servers: map[string]*server{
					"app.example.com": {
						Hostname:  "app.example.com",
						Locations: []*location{newLocation("exact", test.exactPath, test.exactAliases...)},
					},
					"*.example.com": {
						Hostname:     "*.example.com",
						AuthTLSError: test.authTLSError,
						Locations:    []*location{newLocation("wildcard", "/api/v1/users", test.wildcardAliases...)},
					},
				},
			})

			parser, err := httpmuxer.NewSyntaxParser()
			require.NoError(t, err)
			muxer := httpmuxer.NewMuxer(parser, nil)

			var served string
			for _, router := range conf.HTTP.Routers {
				if router.TLS != nil {
					continue
				}

				// The router manager uses the rule length when a router has no priority.
				priority := router.Priority
				if priority == 0 {
					priority = httpmuxer.GetRulePriority(router.Rule)
				}

				handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = router.Service })
				require.NoError(t, muxer.AddRoute(router.Rule, router.RuleSyntax, priority, "", handler))
			}

			req := testhelpers.MustNewRequest(http.MethodGet, test.url, http.NoBody)
			requestdecorator.New(nil).ServeHTTP(httptest.NewRecorder(), req, muxer.ServeHTTP)

			assert.Equal(t, test.expected, served)
		})
	}
}
