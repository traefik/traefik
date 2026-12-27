//go:build ingressNginxE2E

package ingressnginx

import (
	"encoding/base64"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	// Several Ingresses share a host: a public one declares "/", and each other one declares a path
	// whose configuration cannot be applied (missing auth secret, invalid allowlist, ...).
	locationDeniedSharedHost          = "denied-shared"
	locationDeniedSharedPublicIngress = "denied-shared-public"

	// An Ingress declares a rule path and a spec.defaultBackend, with an auth secret that does not exist.
	// The default backend serves the paths of its host that no rule path matches.
	locationDeniedPerHostHost    = "denied-per-host"
	locationDeniedPerHostIngress = "denied-per-host"

	// Same as above, with a proxy-ssl-secret that does not exist.
	locationDeniedPerHostProxySSLHost    = "denied-per-host-proxy-ssl"
	locationDeniedPerHostProxySSLIngress = "denied-per-host-proxy-ssl"

	// The production Ingress declares an auth secret that does not exist, the canary Ingress declares no authentication.
	locationDeniedCanaryHost          = "denied-canary"
	locationDeniedCanaryProdIngress   = "denied-canary-prod"
	locationDeniedCanaryCanaryIngress = "denied-canary-canary"

	// The production Ingress is public, the canary Ingress declares an auth secret that does not exist.
	locationDeniedCanaryAuthHost          = "denied-canary-auth"
	locationDeniedCanaryAuthProdIngress   = "denied-canary-auth-prod"
	locationDeniedCanaryAuthCanaryIngress = "denied-canary-auth-canary"

	// No Secret with this name exists.
	locationDeniedMissingSecretName = "denied-missing-secret"
	// This Secret exists, but has no "auth" key.
	locationDeniedNoAuthKeySecretName = "denied-no-auth-key"
)

// locationDeniedSharedPaths lists, for each path of the shared host, the annotations of the Ingress declaring it.
// Each configuration cannot be applied, and ingress-nginx denies the location with a 503.
var locationDeniedSharedPaths = map[string]map[string]string{
	"/basic-missing-secret": {
		"nginx.ingress.kubernetes.io/auth-type":   "basic",
		"nginx.ingress.kubernetes.io/auth-secret": locationDeniedMissingSecretName,
	},
	"/basic-no-auth-key": {
		"nginx.ingress.kubernetes.io/auth-type":   "basic",
		"nginx.ingress.kubernetes.io/auth-secret": locationDeniedNoAuthKeySecretName,
	},
	"/digest-missing-secret": {
		"nginx.ingress.kubernetes.io/auth-type":   "digest",
		"nginx.ingress.kubernetes.io/auth-secret": locationDeniedMissingSecretName,
	},
	"/proxy-ssl-missing-secret": {
		"nginx.ingress.kubernetes.io/backend-protocol": "HTTPS",
		"nginx.ingress.kubernetes.io/proxy-ssl-secret": "default/" + locationDeniedMissingSecretName,
	},
	"/allowlist-invalid": {
		"nginx.ingress.kubernetes.io/allowlist-source-range": "not-a-cidr",
	},
	// The valid entry allows every client: only the invalid one can deny the location.
	"/whitelist-invalid": {
		"nginx.ingress.kubernetes.io/whitelist-source-range": "0.0.0.0/0,not-a-cidr",
	},
}

// locationDeniedSharedAuthURLPaths lists, like locationDeniedSharedPaths, paths whose external authentication cannot be applied.
var locationDeniedSharedAuthURLPaths = map[string]map[string]string{
	"/auth-url-invalid": {
		"nginx.ingress.kubernetes.io/auth-url": "not-a-url",
	},
	"/auth-method-invalid": {
		"nginx.ingress.kubernetes.io/auth-url":    "http://auth-server.default.svc.cluster.local/",
		"nginx.ingress.kubernetes.io/auth-method": "NOT A METHOD",
	},
}

// LocationDeniedSuite checks that a location whose configuration cannot be applied answers 503, as ingress-nginx does,
// instead of being dropped: a dropped location lets a broader location of the same host serve its path,
// without the authentication or the allowlist it declares.
type LocationDeniedSuite struct {
	BaseSuite
}

func TestLocationDeniedSuite(t *testing.T) {
	suite.Run(t, new(LocationDeniedSuite))
}

func (s *LocationDeniedSuite) SetupSuite() {
	s.BaseSuite.SetupSuite()

	s.T().Cleanup(s.cleanup)

	// Both controllers watch the same namespace: shared resources are deployed once.
	err := s.traefik.DeploySecret(secretTemplateData{
		Name: locationDeniedNoAuthKeySecretName,
		Data: map[string]string{
			"other": base64.StdEncoding.EncodeToString([]byte(htpasswdSHA("user", "pass"))),
		},
	})
	require.NoError(s.T(), err, "deploy secret without auth key")

	err = s.traefik.ApplyFixture("canary-backend.yaml")
	require.NoError(s.T(), err, "deploy canary-backend fixture")
	err = waitForDeployment(s.traefik, testNamespace, "canary-backend")
	require.NoError(s.T(), err, "canary-backend deployment not ready")

	missingAuth := map[string]string{
		"nginx.ingress.kubernetes.io/auth-type":   "basic",
		"nginx.ingress.kubernetes.io/auth-secret": locationDeniedMissingSecretName,
	}

	for _, c := range []*Cluster{s.traefik, s.nginx} {
		s.deploy(c, ingressTemplateData{
			Name: locationDeniedSharedPublicIngress,
			Host: s.host(c, locationDeniedSharedHost),
		})
		for path, annotations := range locationDeniedSharedAllPaths() {
			s.deploy(c, ingressTemplateData{
				Name:        locationDeniedSharedIngress(path),
				Host:        s.host(c, locationDeniedSharedHost),
				Path:        path,
				Annotations: annotations,
			})
		}

		s.deploy(c, ingressTemplateData{
			Name:           locationDeniedPerHostIngress,
			Host:           s.host(c, locationDeniedPerHostHost),
			Path:           "/rule",
			DefaultBackend: &ingressDefaultBackend{ServiceName: "backend", ServicePort: 80},
			Annotations:    missingAuth,
		})
		s.deploy(c, ingressTemplateData{
			Name:           locationDeniedPerHostProxySSLIngress,
			Host:           s.host(c, locationDeniedPerHostProxySSLHost),
			Path:           "/rule",
			DefaultBackend: &ingressDefaultBackend{ServiceName: "backend", ServicePort: 80},
			Annotations:    locationDeniedSharedPaths["/proxy-ssl-missing-secret"],
		})

		s.deploy(c, ingressTemplateData{
			Name:        locationDeniedCanaryProdIngress,
			Host:        s.host(c, locationDeniedCanaryHost),
			Annotations: missingAuth,
		})
		s.deploy(c, ingressTemplateData{
			Name:        locationDeniedCanaryCanaryIngress,
			Host:        s.host(c, locationDeniedCanaryHost),
			ServiceName: "canary-backend",
			Annotations: map[string]string{
				"nginx.ingress.kubernetes.io/canary":           "true",
				"nginx.ingress.kubernetes.io/canary-by-header": "X-Canary",
			},
		})

		s.deploy(c, ingressTemplateData{
			Name: locationDeniedCanaryAuthProdIngress,
			Host: s.host(c, locationDeniedCanaryAuthHost),
		})
		s.deploy(c, ingressTemplateData{
			Name:        locationDeniedCanaryAuthCanaryIngress,
			Host:        s.host(c, locationDeniedCanaryAuthHost),
			ServiceName: "canary-backend",
			Annotations: map[string]string{
				"nginx.ingress.kubernetes.io/canary":           "true",
				"nginx.ingress.kubernetes.io/canary-by-header": "X-Canary",
				"nginx.ingress.kubernetes.io/auth-type":        "basic",
				"nginx.ingress.kubernetes.io/auth-secret":      locationDeniedMissingSecretName,
			},
		})
	}

	// The hosts with a public Ingress are ready once it is loaded, on both controllers.
	// The public Ingress of the shared host must be loaded, otherwise a dropped location would answer 404 and not reveal the fall-through.
	for _, c := range []*Cluster{s.traefik, s.nginx} {
		c.WaitForIngressReady(s.T(), s.host(c, locationDeniedSharedHost), 30, time.Second)
		c.WaitForIngressReady(s.T(), s.host(c, locationDeniedCanaryAuthHost), 30, time.Second)
	}

	// The other hosts only have denied locations, which answer 503 on ingress-nginx and count as ready.
	// Traefik skips these Ingresses today and never routes their hosts, so they are not waited for on Traefik.
	// They were deployed before the canary-auth Ingresses, so Traefik has loaded them once the canary-auth host is ready.
	// TODO: wait for these hosts on Traefik too once traefik/traefik#14439 is merged.
	for _, host := range []string{locationDeniedPerHostHost, locationDeniedPerHostProxySSLHost, locationDeniedCanaryHost} {
		s.nginx.WaitForIngressReady(s.T(), s.host(s.nginx, host), 30, time.Second)
	}

	// Give the controllers time to load every Ingress of the shared host, as the readiness check only covers "/".
	time.Sleep(5 * time.Second)
}

// waitForRouting waits until the controller routes the given host, like WaitForIngressReady, but does not fail the test when it never does.
func waitForRouting(t *testing.T, c *Cluster, host string) {
	t.Helper()

	for range 30 {
		resp := c.MakeRequest(t, host, http.MethodGet, "/", nil, 1, time.Second)
		if resp != nil && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadGateway {
			return
		}
		time.Sleep(time.Second)
	}

	t.Logf("[%s] host %s not routed after 30 retries", c.Name, host)
}

func (s *LocationDeniedSuite) TearDownSuite() {
	if s.T().Failed() {
		s.T().Log(s.traefik.GetIngressControllerLogs(500))
		s.T().Log(s.nginx.GetIngressControllerLogs(500))
	}
}

func (s *LocationDeniedSuite) cleanup() {
	for _, c := range []*Cluster{s.traefik, s.nginx} {
		_ = c.DeleteIngress(locationDeniedSharedPublicIngress)
		for path := range locationDeniedSharedAllPaths() {
			_ = c.DeleteIngress(locationDeniedSharedIngress(path))
		}
		_ = c.DeleteIngress(locationDeniedPerHostIngress)
		_ = c.DeleteIngress(locationDeniedPerHostProxySSLIngress)
		_ = c.DeleteIngress(locationDeniedCanaryProdIngress)
		_ = c.DeleteIngress(locationDeniedCanaryCanaryIngress)
		_ = c.DeleteIngress(locationDeniedCanaryAuthProdIngress)
		_ = c.DeleteIngress(locationDeniedCanaryAuthCanaryIngress)
	}
	_ = s.traefik.DeleteSecret(locationDeniedNoAuthKeySecretName)
}

func (s *LocationDeniedSuite) deploy(c *Cluster, data ingressTemplateData) {
	s.T().Helper()

	require.NoError(s.T(), c.DeployIngressWith(data), "deploy %s ingress to %s cluster", data.Name, c.Name)
}

// locationDeniedSharedAllPaths returns every path of the shared host but "/".
func locationDeniedSharedAllPaths() map[string]map[string]string {
	paths := maps.Clone(locationDeniedSharedPaths)
	maps.Copy(paths, locationDeniedSharedAuthURLPaths)

	return paths
}

// locationDeniedSharedIngress returns the name of the Ingress declaring the given path on the shared host.
func locationDeniedSharedIngress(path string) string {
	return locationDeniedSharedHost + "-" + sanitizeName(path)
}

func (s *LocationDeniedSuite) host(c *Cluster, name string) string {
	return name + "." + c.Name + ".local"
}

// deniedResponse is the response a controller is expected to answer, over HTTP and HTTPS.
type deniedResponse struct {
	status int
	// backend, when set, is the prefix of the name of the backend pod expected to serve the response.
	backend string
}

// assertStatus sends the same request to both controllers, over HTTP and HTTPS,
// and asserts that ingress-nginx answers the expected status code, and Traefik the same.
func (s *LocationDeniedSuite) assertStatus(host, path string, headers map[string]string, expected int) {
	s.T().Helper()

	s.assertResponses(host, path, headers, deniedResponse{status: expected}, deniedResponse{status: expected})
}

// assertResponses sends the same request to both controllers, over HTTP and HTTPS,
// and asserts that each controller answers its own expected response.
func (s *LocationDeniedSuite) assertResponses(host, path string, headers map[string]string, nginx, traefik deniedResponse) {
	s.T().Helper()

	for _, c := range []*Cluster{s.nginx, s.traefik} {
		expected := nginx
		if c == s.traefik {
			expected = traefik
		}

		httpResp := c.MakeRequest(s.T(), s.host(c, host), http.MethodGet, path, headers, 3, time.Second)
		httpsResp := c.MakeTLSRequest(s.T(), s.host(c, host), http.MethodGet, path, headers, nil, 3, time.Second)

		s.T().Logf("%s: %s%s (headers %v): HTTP=%d HTTPS=%d backend=%q", c.Name, host, path, headers,
			statusOf(httpResp), statusOf(httpsResp), backendOf(httpResp))

		assert.Equal(s.T(), expected.status, statusOf(httpResp), "%s: HTTP %s%s (headers %v)", c.Name, host, path, headers)
		assert.Equal(s.T(), expected.status, statusOf(httpsResp), "%s: HTTPS %s%s (headers %v)", c.Name, host, path, headers)

		if expected.backend != "" {
			assert.True(s.T(), strings.HasPrefix(backendOf(httpResp), expected.backend), "%s: HTTP %s%s (headers %v): backend %q", c.Name, host, path, headers, backendOf(httpResp))
			assert.True(s.T(), strings.HasPrefix(backendOf(httpsResp), expected.backend), "%s: HTTPS %s%s (headers %v): backend %q", c.Name, host, path, headers, backendOf(httpsResp))
		}
	}
}

// backendOf returns the name of the backend pod that served the response, if any.
func backendOf(resp *Response) string {
	if resp == nil {
		return ""
	}

	return resp.RequestHeaders["Hostname"]
}

// TestSharedHostPublicPathServed checks that the public Ingress of the shared host is served, so that a dropped location would fall through to it.
func (s *LocationDeniedSuite) TestSharedHostPublicPathServed() {
	s.assertStatus(locationDeniedSharedHost, "/", nil, http.StatusOK)
}

// TestSharedHostDeniedLocations checks that each location whose configuration cannot be applied answers 503,
// and is not served by the public "/" location of the same host.
func (s *LocationDeniedSuite) TestSharedHostDeniedLocations() {
	nginx := deniedResponse{status: http.StatusServiceUnavailable}
	// TODO: answer 503 like ingress-nginx once traefik/traefik#14439 is merged.
	// Traefik skips the Ingress of the denied location today,
	// so the public "/" Ingress serves its path from the "backend" pods,
	// without the authentication or the allowlist the location declares.
	// Both Ingresses use the "backend" Service: the backend only shows that the request reached it unprotected.
	traefik := deniedResponse{status: http.StatusOK, backend: "backend-"}

	for path := range locationDeniedSharedPaths {
		s.Run(path, func() {
			s.assertResponses(locationDeniedSharedHost, path, nil, nginx, traefik)
			s.assertResponses(locationDeniedSharedHost, path+"/sub", nil, nginx, traefik)
			s.assertResponses(locationDeniedSharedHost, path, basicAuthHeader("user", "pass"), nginx, traefik)
		})
	}
}

// TestKnownDifference_DeniedExternalAuthAnswers500 checks that a location whose external authentication cannot be applied
// is not served by the public "/" location of the same host.
// ingress-nginx denies the location with a 503, while Traefik keeps the router and its forward auth middleware fails every request with a 500.
func (s *LocationDeniedSuite) TestKnownDifference_DeniedExternalAuthAnswers500() {
	for path := range locationDeniedSharedAuthURLPaths {
		s.Run(path, func() {
			for _, p := range []string{path, path + "/sub"} {
				for _, c := range []*Cluster{s.nginx, s.traefik} {
					expected := http.StatusServiceUnavailable
					if c == s.traefik {
						expected = http.StatusInternalServerError
					}

					httpResp := c.MakeRequest(s.T(), s.host(c, locationDeniedSharedHost), http.MethodGet, p, nil, 3, time.Second)
					httpsResp := c.MakeTLSRequest(s.T(), s.host(c, locationDeniedSharedHost), http.MethodGet, p, nil, nil, 3, time.Second)

					assert.Equal(s.T(), expected, statusOf(httpResp), "%s: HTTP %s", c.Name, p)
					assert.Equal(s.T(), expected, statusOf(httpsResp), "%s: HTTPS %s", c.Name, p)
				}
			}
		})
	}
}

// TestPerHostDefaultBackendMissingAuthSecret checks that both the rule path and the per-host default backend
// of an Ingress whose auth secret does not exist answer 503.
func (s *LocationDeniedSuite) TestPerHostDefaultBackendMissingAuthSecret() {
	nginx := deniedResponse{status: http.StatusServiceUnavailable}
	// TODO: answer 503 like ingress-nginx once traefik/traefik#14439 is merged.
	// Traefik skips the Ingress today, so its host is not routed at all.
	traefik := deniedResponse{status: http.StatusNotFound}

	s.assertResponses(locationDeniedPerHostHost, "/rule", nil, nginx, traefik)
	s.assertResponses(locationDeniedPerHostHost, "/", nil, nginx, traefik)
	s.assertResponses(locationDeniedPerHostHost, "/other", nil, nginx, traefik)
}

// TestPerHostDefaultBackendMissingProxySSLSecret checks that both the rule path and the per-host default backend
// of an Ingress whose proxy-ssl-secret does not exist answer 503.
func (s *LocationDeniedSuite) TestPerHostDefaultBackendMissingProxySSLSecret() {
	nginx := deniedResponse{status: http.StatusServiceUnavailable}
	// TODO: answer 503 like ingress-nginx once traefik/traefik#14439 is merged.
	// Traefik skips the Ingress today, so its host is not routed at all.
	traefik := deniedResponse{status: http.StatusNotFound}

	s.assertResponses(locationDeniedPerHostProxySSLHost, "/rule", nil, nginx, traefik)
	s.assertResponses(locationDeniedPerHostProxySSLHost, "/", nil, nginx, traefik)
	s.assertResponses(locationDeniedPerHostProxySSLHost, "/other", nil, nginx, traefik)
}

// TestCanaryOfDeniedLocation checks that a canary Ingress does not take any part of the traffic of a denied production location:
// the request answers 503 whether it selects the canary or not.
func (s *LocationDeniedSuite) TestCanaryOfDeniedLocation() {
	nginx := deniedResponse{status: http.StatusServiceUnavailable}
	// TODO: answer 503 like ingress-nginx once traefik/traefik#14439 is merged.
	// Traefik skips the production Ingress today, and its canary with it,
	// so the host is not routed at all and the canary backend is never reached.
	traefik := deniedResponse{status: http.StatusNotFound}

	s.assertResponses(locationDeniedCanaryHost, "/", nil, nginx, traefik)
	s.assertResponses(locationDeniedCanaryHost, "/", map[string]string{"X-Canary": "always"}, nginx, traefik)
	s.assertResponses(locationDeniedCanaryHost, "/", map[string]string{"X-Canary": "never"}, nginx, traefik)
}

// TestCanaryWithMissingAuthSecret checks how a canary Ingress declaring an auth secret that does not exist
// affects a public production location.
func (s *LocationDeniedSuite) TestCanaryWithMissingAuthSecret() {
	for _, headers := range []map[string]string{nil, {"X-Canary": "always"}, {"X-Canary": "never"}} {
		nginxResp := s.nginx.MakeRequest(s.T(), s.host(s.nginx, locationDeniedCanaryAuthHost), http.MethodGet, "/", headers, 3, time.Second)
		traefikResp := s.traefik.MakeRequest(s.T(), s.host(s.traefik, locationDeniedCanaryAuthHost), http.MethodGet, "/", headers, 3, time.Second)

		s.T().Logf("headers %v: nginx=%d (backend %q) traefik=%d (backend %q)", headers,
			statusOf(nginxResp), backendOf(nginxResp), statusOf(traefikResp), backendOf(traefikResp))

		require.NotNil(s.T(), nginxResp, "nginx: headers %v", headers)
		require.NotNil(s.T(), traefikResp, "traefik: headers %v", headers)
		assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code: headers %v", headers)
		assert.Equal(s.T(), isCanaryBackend(nginxResp), isCanaryBackend(traefikResp), "canary backend: headers %v", headers)
	}
}
