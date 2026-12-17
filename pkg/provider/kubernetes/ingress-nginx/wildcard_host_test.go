package ingressnginx

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/middlewares/requestdecorator"
	httpmuxer "github.com/traefik/traefik/v3/pkg/muxer/http"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestTranslate_ExactHostWinsOverWildcardHost(t *testing.T) {
	k8sObjects := readResources(t, []string{
		"services.yml",
		"ingressclasses.yml",
		"ingresses/ingress-with-wildcard-and-exact-host.yml",
	})
	kubeClient := kubefake.NewClientset(k8sObjects...)
	client := NewClient(kubeClient)

	eventCh, err := client.WatchAll(t.Context(), "", "")
	require.NoError(t, err)
	<-eventCh

	p := Provider{
		k8sClient:         client,
		NonTLSEntryPoints: []string{"http"},
		TLSEntryPoints:    []string{"https"},
	}
	p.SetDefaults()

	conf := p.BuildConfiguration(t.Context())

	parser, err := httpmuxer.NewSyntaxParser()
	require.NoError(t, err)
	muxer := httpmuxer.NewMuxer(parser, nil)

	var exactService, wildcardService, served string
	for _, rt := range conf.HTTP.Routers {
		if !slices.Contains(rt.EntryPoints, "http") {
			continue
		}

		switch {
		case strings.Contains(rt.Rule, `Host("app.example.com")`):
			exactService = rt.Service
		case strings.Contains(rt.Rule, `Host("*.example.com")`):
			wildcardService = rt.Service
		default:
			continue
		}

		// The router manager uses the rule length when a router has no priority.
		priority := rt.Priority
		if priority == 0 {
			priority = httpmuxer.GetRulePriority(rt.Rule)
		}

		service := rt.Service
		require.NoError(t, muxer.AddRoute(rt.Rule, rt.RuleSyntax, priority, "", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			served = service
		})))
	}

	require.NotEmpty(t, exactService)
	require.NotEmpty(t, wildcardService)
	require.NotEqual(t, exactService, wildcardService)

	testCases := []struct {
		desc     string
		host     string
		expected string
	}{
		{
			desc:     "exact host wins over the wildcard host covering it",
			host:     "app.example.com",
			expected: exactService,
		},
		{
			desc:     "wildcard host still serves the hosts without an exact host",
			host:     "other.example.com",
			expected: wildcardService,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			served = ""

			req := testhelpers.MustNewRequest(http.MethodGet, "http://"+test.host+"/api/users", http.NoBody)
			requestdecorator.New(nil).ServeHTTP(httptest.NewRecorder(), req, muxer.ServeHTTP)

			assert.Equal(t, test.expected, served)
		})
	}
}
