package consulcatalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hashicorp/consul/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

func TestProvider_loadConfiguration_instanceTags(t *testing.T) {
	testCases := []struct {
		desc             string
		exposedByDefault bool
		constraints      string
		instances        map[string][]string
		expected         []string
	}{
		{
			desc:             "exposed by default with a disabled instance",
			exposedByDefault: true,
			instances: map[string][]string{
				"10.0.0.1": nil,
				"10.0.0.2": {"traefik.enable=false"},
			},
			expected: []string{"http://10.0.0.1:80"},
		},
		{
			desc:             "exposed by default with an enabled instance and a disabled instance",
			exposedByDefault: true,
			instances: map[string][]string{
				"10.0.0.1": {"traefik.enable=true"},
				"10.0.0.2": {"traefik.enable=false"},
			},
			expected: []string{"http://10.0.0.1:80"},
		},
		{
			desc:             "exposed by default with disabled instances only",
			exposedByDefault: true,
			instances: map[string][]string{
				"10.0.0.1": {"traefik.enable=false"},
				"10.0.0.2": {"traefik.enable=false"},
			},
		},
		{
			desc: "not exposed by default with an enabled instance and a disabled instance",
			instances: map[string][]string{
				"10.0.0.1": {"traefik.enable=true"},
				"10.0.0.2": {"traefik.enable=false"},
				"10.0.0.3": nil,
			},
			expected: []string{"http://10.0.0.1:80"},
		},
		{
			desc: "not exposed by default without enabled instance",
			instances: map[string][]string{
				"10.0.0.1": {"foo"},
				"10.0.0.2": {"traefik.enable=false"},
			},
		},
		{
			desc:             "instance excluded by the constraints",
			exposedByDefault: true,
			constraints:      "Tag(`public`) && !Tag(`canary`)",
			instances: map[string][]string{
				"10.0.0.1": {"public"},
				"10.0.0.2": {"public", "canary"},
			},
			expected: []string{"http://10.0.0.1:80"},
		},
		{
			desc:             "instances excluded by the constraints",
			exposedByDefault: true,
			constraints:      "Tag(`public`) && !Tag(`canary`)",
			instances: map[string][]string{
				"10.0.0.1": {"canary"},
				"10.0.0.2": {"public", "canary"},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var tags []string
			for _, instanceTags := range test.instances {
				for _, tag := range instanceTags {
					if !slices.Contains(tags, tag) {
						tags = append(tags, tag)
					}
				}
			}
			slices.Sort(tags)

			mux := http.NewServeMux()
			mux.HandleFunc("/v1/catalog/services", func(rw http.ResponseWriter, _ *http.Request) {
				assert.NoError(t, json.NewEncoder(rw).Encode(map[string][]string{"web": tags}))
			})
			mux.HandleFunc("/v1/health/service/web", func(rw http.ResponseWriter, req *http.Request) {
				var entries []api.ServiceEntry
				for address, instanceTags := range test.instances {
					if tag := req.URL.Query().Get("tag"); tag != "" && !slices.Contains(instanceTags, tag) {
						continue
					}

					entries = append(entries, api.ServiceEntry{
						Node:    &api.Node{Node: address},
						Service: &api.AgentService{ID: address, Service: "web", Address: address, Port: 80, Tags: instanceTags},
						Checks:  api.HealthChecks{{Status: api.HealthPassing}},
					})
				}
				assert.NoError(t, json.NewEncoder(rw).Encode(entries))
			})

			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)

			p := &Provider{}
			p.SetDefaults()
			p.Endpoint.Address = server.URL
			p.ExposedByDefault = test.exposedByDefault
			p.Constraints = test.constraints
			require.NoError(t, p.Init())

			var err error
			p.client, err = createClient(p.namespace, p.Endpoint)
			require.NoError(t, err)

			configurationChan := make(chan dynamic.Message, 1)
			require.NoError(t, p.loadConfiguration(t.Context(), nil, configurationChan))

			configuration := (<-configurationChan).Configuration.HTTP

			if len(test.expected) == 0 {
				assert.Empty(t, configuration.Routers)
				assert.Empty(t, configuration.Services)
				return
			}

			assert.Contains(t, configuration.Routers, "web")
			require.Contains(t, configuration.Services, "web")

			var urls []string
			for _, server := range configuration.Services["web"].LoadBalancer.Servers {
				urls = append(urls, server.URL)
			}
			assert.ElementsMatch(t, test.expected, urls)
		})
	}
}
