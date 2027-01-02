//go:build ingressNginxE2E

package ingressnginx

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
)

const (
	// An Ingress without rules declares a spec.defaultBackend, which serves every request whose host matches no other server.
	// Both controllers watch every Ingress of the shared cluster, so it is deployed once and applies to both.
	locationDeniedDefaultServerIngress = "denied-default-server"

	// No Ingress declares this host, so its requests are served by the default server.
	locationDeniedDefaultServerUnknownHost = "denied-default-server-unknown"
)

// LocationDeniedDefaultServerSuite checks that the default backend of an Ingress without rules answers 503
// when its configuration cannot be applied, as ingress-nginx does, instead of serving the backend without it.
// While the Ingress exists, every request to an unknown host is routed to it, which would break the other suites:
// each test removes it, and waits for its effect to clear.
type LocationDeniedDefaultServerSuite struct {
	BaseSuite
}

func TestLocationDeniedDefaultServerSuite(t *testing.T) {
	suite.Run(t, new(LocationDeniedDefaultServerSuite))
}

func (s *LocationDeniedDefaultServerSuite) TearDownSuite() {
	if s.T().Failed() {
		s.T().Log(s.traefik.GetIngressControllerLogs(500))
		s.T().Log(s.nginx.GetIngressControllerLogs(500))
	}
}

func (s *LocationDeniedDefaultServerSuite) TestMissingAuthSecret() {
	s.assertDenied(map[string]string{
		"nginx.ingress.kubernetes.io/auth-type":   "basic",
		"nginx.ingress.kubernetes.io/auth-secret": locationDeniedMissingSecretName,
	})
}

func (s *LocationDeniedDefaultServerSuite) TestMissingProxySSLSecret() {
	s.assertDenied(map[string]string{
		"nginx.ingress.kubernetes.io/backend-protocol": "HTTPS",
		"nginx.ingress.kubernetes.io/proxy-ssl-secret": "default/" + locationDeniedMissingSecretName,
	})
}

func (s *LocationDeniedDefaultServerSuite) TestInvalidAllowlist() {
	s.assertDenied(map[string]string{
		"nginx.ingress.kubernetes.io/allowlist-source-range": "0.0.0.0/0,not-a-cidr",
	})
}

// assertDenied deploys the Ingress without rules with the given annotations,
// and asserts how each controller answers a request to an unknown host, over HTTP and HTTPS.
// ingress-nginx answers 503.
// Traefik skips the Ingress today, so unknown hosts are not routed and answer 404.
func (s *LocationDeniedDefaultServerSuite) assertDenied(annotations map[string]string) {
	s.T().Cleanup(s.cleanup)

	err := s.traefik.DeployIngressWith(ingressTemplateData{
		Name:           locationDeniedDefaultServerIngress,
		NoRules:        true,
		DefaultBackend: &ingressDefaultBackend{ServiceName: "backend", ServicePort: 80},
		Annotations:    annotations,
	})
	s.Require().NoError(err, "deploy Ingress without rules")

	// Traefik dropping the Ingress never routes unknown hosts: it is waited for without failing, and the assertions report it.
	// The wait runs out on Traefik today, but it gives Traefik time to load the Ingress before asserting the 404.
	s.nginx.WaitForIngressReady(s.T(), s.host(s.nginx), 30, time.Second)
	waitForRouting(s.T(), s.traefik, s.host(s.traefik))

	for _, c := range []*Cluster{s.nginx, s.traefik} {
		expected := http.StatusServiceUnavailable
		if c == s.traefik {
			// TODO: answer 503 like ingress-nginx once traefik/traefik#14439 is merged.
			expected = http.StatusNotFound
		}

		httpResp := c.MakeRequest(s.T(), s.host(c), http.MethodGet, "/", nil, 3, time.Second)
		httpsResp := c.MakeTLSRequest(s.T(), s.host(c), http.MethodGet, "/", nil, nil, 3, time.Second)

		s.T().Logf("%s: HTTP=%d HTTPS=%d backend=%q", c.Name, statusOf(httpResp), statusOf(httpsResp), backendOf(httpResp))

		assert.Equal(s.T(), expected, statusOf(httpResp), "%s: HTTP", c.Name)
		assert.Equal(s.T(), expected, statusOf(httpsResp), "%s: HTTPS", c.Name)
	}
}

// cleanup removes the Ingress without rules, and waits until no controller routes unknown hosts to it anymore.
func (s *LocationDeniedDefaultServerSuite) cleanup() {
	_ = s.traefik.DeleteIngress(locationDeniedDefaultServerIngress)

	for _, c := range []*Cluster{s.traefik, s.nginx} {
		if !waitForDefaultServerReset(s.T(), c, s.host(c)) {
			s.T().Errorf("[%s] unknown hosts still served by the Ingress without rules after its deletion", c.Name)
		}
	}
}

func (s *LocationDeniedDefaultServerSuite) host(c *Cluster) string {
	return locationDeniedDefaultServerUnknownHost + "." + c.Name + ".local"
}
