//go:build ingressNginxE2E

package ingressnginx

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	customErrorsIngressName = "custom-errors-test"
	customErrorsTraefikHost = customErrorsIngressName + ".traefik.local"
	customErrorsNginxHost   = customErrorsIngressName + ".nginx.local"

	customErrorsNoBackendIngressName = "custom-errors-no-backend-test"
	customErrorsNoBackendTraefikHost = customErrorsNoBackendIngressName + ".traefik.local"
	customErrorsNoBackendNginxHost   = customErrorsNoBackendIngressName + ".nginx.local"
)

// CustomErrorsSuite checks that custom-http-errors serves the listed error statuses from the default-backend service,
// keeping the status code, and lets the other responses through, like ingress-nginx.
type CustomErrorsSuite struct {
	BaseSuite
}

func TestCustomErrorsSuite(t *testing.T) {
	suite.Run(t, new(CustomErrorsSuite))
}

func (s *CustomErrorsSuite) SetupSuite() {
	s.BaseSuite.SetupSuite()

	// Deploy status-backend and error-backend to both clusters.
	for _, cluster := range []*Cluster{s.traefik, s.nginx} {
		err := cluster.ApplyFixture("status-backend.yaml")
		require.NoError(s.T(), err, "deploy status-backend to %s cluster", cluster.Name)

		err = cluster.ApplyFixture("error-backend.yaml")
		require.NoError(s.T(), err, "deploy error-backend to %s cluster", cluster.Name)
	}

	// Wait for backends to be ready.
	for _, cluster := range []*Cluster{s.traefik, s.nginx} {
		err := waitForDeployment(cluster, cluster.TestNamespace, "status-backend")
		require.NoError(s.T(), err, "status-backend not ready in %s cluster", cluster.Name)

		err = waitForDeployment(cluster, cluster.TestNamespace, "error-backend")
		require.NoError(s.T(), err, "error-backend not ready in %s cluster", cluster.Name)
	}

	// 1. Ingress with custom-http-errors and explicit default-backend.
	customErrorsAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/custom-http-errors": "404,503",
		"nginx.ingress.kubernetes.io/default-backend":    "error-backend",
	}

	err := s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        customErrorsIngressName,
		Host:        customErrorsTraefikHost,
		Annotations: customErrorsAnnotations,
		ServiceName: "status-backend",
	})
	require.NoError(s.T(), err, "deploy custom-errors ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        customErrorsIngressName,
		Host:        customErrorsNginxHost,
		Annotations: customErrorsAnnotations,
		ServiceName: "status-backend",
	})
	require.NoError(s.T(), err, "deploy custom-errors ingress to nginx cluster")

	// 2. Ingress with custom-http-errors but no explicit default-backend.
	noBackendAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/custom-http-errors": "404,503",
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        customErrorsNoBackendIngressName,
		Host:        customErrorsNoBackendTraefikHost,
		Annotations: noBackendAnnotations,
		ServiceName: "status-backend",
	})
	require.NoError(s.T(), err, "deploy custom-errors-no-backend ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        customErrorsNoBackendIngressName,
		Host:        customErrorsNoBackendNginxHost,
		Annotations: noBackendAnnotations,
		ServiceName: "status-backend",
	})
	require.NoError(s.T(), err, "deploy custom-errors-no-backend ingress to nginx cluster")

	s.traefik.WaitForIngressReady(s.T(), customErrorsTraefikHost, 30, 1*time.Second)
	s.nginx.WaitForIngressReady(s.T(), customErrorsNginxHost, 30, 1*time.Second)
	s.traefik.WaitForIngressReady(s.T(), customErrorsNoBackendTraefikHost, 30, 1*time.Second)
	s.nginx.WaitForIngressReady(s.T(), customErrorsNoBackendNginxHost, 30, 1*time.Second)
}

func (s *CustomErrorsSuite) TearDownSuite() {
	_ = s.traefik.DeleteIngress(customErrorsIngressName)
	_ = s.nginx.DeleteIngress(customErrorsIngressName)
	_ = s.traefik.DeleteIngress(customErrorsNoBackendIngressName)
	_ = s.nginx.DeleteIngress(customErrorsNoBackendIngressName)

	for _, cluster := range []*Cluster{s.traefik, s.nginx} {
		_ = cluster.Kubectl("delete", "-f", fmt.Sprintf("%s/status-backend.yaml", fixturesDir), "-n", cluster.TestNamespace, "--ignore-not-found")
		_ = cluster.Kubectl("delete", "-f", fmt.Sprintf("%s/error-backend.yaml", fixturesDir), "-n", cluster.TestNamespace, "--ignore-not-found")
	}
}

func (s *CustomErrorsSuite) request(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), customErrorsTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), customErrorsNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

func (s *CustomErrorsSuite) requestNoBackend(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), customErrorsNoBackendTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), customErrorsNoBackendNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

func (s *CustomErrorsSuite) TestNonErrorStatusPassesThrough() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"expected 200 when upstream returns 200 (not in custom-http-errors list)")
}

func (s *CustomErrorsSuite) TestNonErrorBodyPassesThrough() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/", nil)

	assert.Contains(s.T(), traefikResp.Body, "status backend OK",
		"traefik should pass through upstream body on non-error status")
	assert.Contains(s.T(), nginxResp.Body, "status backend OK",
		"nginx should pass through upstream body on non-error status")
}

func (s *CustomErrorsSuite) Test404TriggersCustomErrorPage() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/not-found", nil)

	assert.Contains(s.T(), traefikResp.Body, "custom error page",
		"traefik should serve custom error page on 404")
	assert.Contains(s.T(), nginxResp.Body, "custom error page",
		"nginx should serve custom error page on 404")
}

func (s *CustomErrorsSuite) Test503TriggersCustomErrorPage() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/unavailable", nil)

	assert.Contains(s.T(), traefikResp.Body, "custom error page",
		"traefik should serve custom error page on 503")
	assert.Contains(s.T(), nginxResp.Body, "custom error page",
		"nginx should serve custom error page on 503")
}

func (s *CustomErrorsSuite) Test404StatusCodePreserved() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/not-found", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode,
		"status code mismatch between traefik and nginx on 404")
}

func (s *CustomErrorsSuite) Test503StatusCodePreserved() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/unavailable", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode,
		"status code mismatch between traefik and nginx on 503")
}

func (s *CustomErrorsSuite) TestUnlistedErrorCodeNotIntercepted() {
	traefikResp, nginxResp := s.request(http.MethodGet, "/", nil)

	assert.NotContains(s.T(), traefikResp.Body, "custom error page",
		"traefik should not serve custom error page for 200 response")
	assert.NotContains(s.T(), nginxResp.Body, "custom error page",
		"nginx should not serve custom error page for 200 response")
}

func (s *CustomErrorsSuite) TestNoBackend404() {
	traefikResp, nginxResp := s.requestNoBackend(http.MethodGet, "/not-found", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode,
		"status code mismatch between traefik and nginx on 404 without explicit default-backend")
}

func (s *CustomErrorsSuite) TestNoBackendNonError() {
	traefikResp, nginxResp := s.requestNoBackend(http.MethodGet, "/", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 when upstream returns 200")
	assert.Contains(s.T(), traefikResp.Body, "status backend OK",
		"traefik should pass through upstream body on non-error status")
	assert.Contains(s.T(), nginxResp.Body, "status backend OK",
		"nginx should pass through upstream body on non-error status")
}

func (s *CustomErrorsSuite) Test404WithDifferentMethods() {
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
		s.T().Run(method, func(t *testing.T) {
			traefikResp := s.traefik.MakeRequest(t, customErrorsTraefikHost, method, "/not-found", nil, 3, 1*time.Second)
			require.NotNil(t, traefikResp, "traefik response should not be nil")

			nginxResp := s.nginx.MakeRequest(t, customErrorsNginxHost, method, "/not-found", nil, 3, 1*time.Second)
			require.NotNil(t, nginxResp, "nginx response should not be nil")

			assert.Equal(t, nginxResp.StatusCode, traefikResp.StatusCode,
				"status code mismatch for method %s", method)
			assert.Contains(t, traefikResp.Body, "custom error page",
				"traefik should serve custom error page on 404 for method %s", method)
			assert.Contains(t, nginxResp.Body, "custom error page",
				"nginx should serve custom error page on 404 for method %s", method)
		})
	}
}

// TestOriginalURI verifies that the X-Original-Uri header sent to the error backend
// is the URI sent by the client ($request_uri in ingress-nginx), even when rewrite-target changes it.
// The error backend echoes the header in its body.
func (s *CustomErrorsSuite) TestOriginalURI() {
	const rewriteIngressName = "custom-errors-rewrite-test"

	// use-regex + ImplementationSpecific is required for rewrite-target on nginx-ingress.
	// The rewritten path makes status-backend return 404, which custom-http-errors intercepts.
	rewriteAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/custom-http-errors": "404,503",
		"nginx.ingress.kubernetes.io/default-backend":    "error-backend",
		"nginx.ingress.kubernetes.io/rewrite-target":     "/not-found",
		"nginx.ingress.kubernetes.io/use-regex":          "true",
	}

	for _, d := range []struct {
		cluster *Cluster
		host    string
	}{
		{s.traefik, rewriteIngressName + ".traefik.local"},
		{s.nginx, rewriteIngressName + ".nginx.local"},
	} {
		err := d.cluster.DeployIngressWith(ingressTemplateData{
			Name:        rewriteIngressName,
			Host:        d.host,
			Path:        "/protected(/|$)(.*)",
			PathType:    "ImplementationSpecific",
			Annotations: rewriteAnnotations,
			ServiceName: "status-backend",
		})
		require.NoError(s.T(), err, "deploy custom-errors rewrite ingress to %s cluster", d.cluster.Name)
	}

	s.T().Cleanup(func() {
		_ = s.traefik.DeleteIngress(rewriteIngressName)
		_ = s.nginx.DeleteIngress(rewriteIngressName)
	})

	// The Ingress only declares /protected(/|$)(.*), so readiness is polled on that path,
	// the rewritten request being answered by the custom error page.
	for _, c := range []*Cluster{s.traefik, s.nginx} {
		require.Eventually(s.T(), func() bool {
			resp := c.MakeRequest(s.T(), rewriteIngressName+"."+c.Name+".local", http.MethodGet, "/protected", nil, 1, 0)
			return resp != nil && strings.Contains(resp.Body, "custom error page")
		}, 30*time.Second, time.Second, "[%s] custom-errors rewrite ingress did not start routing", c.Name)
	}

	testCases := []struct {
		desc        string
		ingressName string
		path        string
	}{
		{
			desc:        "without rewrite",
			ingressName: customErrorsIngressName,
			path:        "/not-found?foo=bar",
		},
		{
			desc:        "rewrite-target keeps the client URI",
			ingressName: rewriteIngressName,
			path:        "/protected?foo=bar",
		},
	}

	for _, test := range testCases {
		s.Run(test.desc, func() {
			traefikResp := s.traefik.MakeRequest(s.T(), test.ingressName+".traefik.local", http.MethodGet, test.path, nil, 3, 1*time.Second)
			require.NotNil(s.T(), traefikResp)

			nginxResp := s.nginx.MakeRequest(s.T(), test.ingressName+".nginx.local", http.MethodGet, test.path, nil, 3, 1*time.Second)
			require.NotNil(s.T(), nginxResp)

			assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode)

			for _, resp := range []struct {
				name string
				body string
			}{
				{name: "traefik", body: traefikResp.Body},
				{name: "nginx", body: nginxResp.Body},
			} {
				require.Contains(s.T(), resp.body, "custom error page", resp.name)
				assert.Contains(s.T(), resp.body, "original-uri: "+test.path+"\n", resp.name)
			}
		})
	}
}
