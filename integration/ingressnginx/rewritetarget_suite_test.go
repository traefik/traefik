//go:build ingressNginxE2E

package ingressnginx

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	rewriteIngressName        = "rewrite-test"
	rewriteCaptureIngressName = "rewrite-capture-test"
	rewriteTraefikHost        = rewriteIngressName + ".traefik.local"
	rewriteNginxHost          = rewriteIngressName + ".nginx.local"
	rewriteCaptureTraefikHost = rewriteCaptureIngressName + ".traefik.local"
	rewriteCaptureNginxHost   = rewriteCaptureIngressName + ".nginx.local"

	noRegexIngressName = "no-regex-test"
	noRegexTraefikHost = noRegexIngressName + ".traefik.local"
	noRegexNginxHost   = noRegexIngressName + ".nginx.local"

	exactPathIngressName = "exact-path-test"
	exactPathTraefikHost = exactPathIngressName + ".traefik.local"
	exactPathNginxHost   = exactPathIngressName + ".nginx.local"

	fullPathNoRegexIngressName = "full-path-test"
	fullPathNoRegexTraefikHost = fullPathNoRegexIngressName + ".traefik.local"
	fullPathNoRegexNginxHost   = fullPathNoRegexIngressName + ".nginx.local"

	fullPathWithPathRegexIngressName = "full-path-regex-test"
	fullPathWithPathRegexTraefikHost = fullPathWithPathRegexIngressName + ".traefik.local"
	fullPathWithPathRegexNginxHost   = fullPathWithPathRegexIngressName + ".nginx.local"

	relativePathWithPathRegexIngressName = "relative-path-regex-test"
	relativePathWithPathRegexTraefikHost = relativePathWithPathRegexIngressName + ".traefik.local"
	relativePathWithPathRegexNginxHost   = relativePathWithPathRegexIngressName + ".nginx.local"
)

// RewriteTargetSuite checks the path rewrite-target forwards to the backend, with and without use-regex,
// like ingress-nginx.
type RewriteTargetSuite struct {
	BaseSuite
}

func TestRewriteTargetSuite(t *testing.T) {
	suite.Run(t, new(RewriteTargetSuite))
}

func (s *RewriteTargetSuite) SetupSuite() {
	s.BaseSuite.SetupSuite()

	// Simple rewrite ingress: /app(.*) -> /$1
	// use-regex + ImplementationSpecific is required for rewrite-target on nginx-ingress.
	simpleRewriteAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "/$2",
		"nginx.ingress.kubernetes.io/use-regex":      "true",
	}

	err := s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        rewriteIngressName,
		Host:        rewriteTraefikHost,
		Annotations: simpleRewriteAnnotations,
		Path:        "/app(/|$)(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy simple rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        rewriteIngressName,
		Host:        rewriteNginxHost,
		Annotations: simpleRewriteAnnotations,
		Path:        "/app(/|$)(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy simple rewrite ingress to nginx cluster")

	// Capture group rewrite ingress: /api(/|$)(.*) -> /$2
	captureRewriteAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "/$2",
		"nginx.ingress.kubernetes.io/use-regex":      "true",
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        rewriteCaptureIngressName,
		Host:        rewriteCaptureTraefikHost,
		Annotations: captureRewriteAnnotations,
		Path:        "/api(/|$)(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy capture group rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        rewriteCaptureIngressName,
		Host:        rewriteCaptureNginxHost,
		Annotations: captureRewriteAnnotations,
		Path:        "/api(/|$)(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy capture group rewrite ingress to nginx cluster")

	// No-regex ingress: rewrite-target is set but use-regex is "false",
	// so the rewrite should NOT take effect.
	noRegexAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "/rewritten",
		"nginx.ingress.kubernetes.io/use-regex":      "false",
	}

	err = s.traefik.DeployIngress(noRegexIngressName, noRegexTraefikHost, noRegexAnnotations)
	require.NoError(s.T(), err, "deploy no-regex ingress to traefik cluster")

	err = s.nginx.DeployIngress(noRegexIngressName, noRegexNginxHost, noRegexAnnotations)
	require.NoError(s.T(), err, "deploy no-regex ingress to nginx cluster")

	// Exact path rewrite ingress: /original -> /rewritten (pathType: Exact)
	exactPathAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "/rewritten",
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        exactPathIngressName,
		Host:        exactPathTraefikHost,
		Annotations: exactPathAnnotations,
		Path:        "/original",
		PathType:    "Exact",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        exactPathIngressName,
		Host:        exactPathNginxHost,
		Annotations: exactPathAnnotations,
		Path:        "/original",
		PathType:    "Exact",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to nginx cluster")

	// Full path rewrite ingress: https://bar.example.org/$1 => https://bar.example.org (if no regex in path)
	fullPathAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "https://bar.example.org/$1",
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        fullPathNoRegexIngressName,
		Host:        fullPathNoRegexTraefikHost,
		Annotations: fullPathAnnotations,
		Path:        "/original",
		PathType:    "Prefix",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        fullPathNoRegexIngressName,
		Host:        fullPathNoRegexNginxHost,
		Annotations: fullPathAnnotations,
		Path:        "/original",
		PathType:    "Prefix",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to nginx cluster")

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        fullPathWithPathRegexIngressName,
		Host:        fullPathWithPathRegexTraefikHost,
		Annotations: fullPathAnnotations,
		Path:        "/original/(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        fullPathWithPathRegexIngressName,
		Host:        fullPathWithPathRegexNginxHost,
		Annotations: fullPathAnnotations,
		Path:        "/original/(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy exact-path rewrite ingress to nginx cluster")

	// Same regex path as above, but with a relative rewrite-target instead of an
	// absolute URL: nginx does not widen the location, so the bare prefix and the
	// prefix followed by non-slash chars fall through to the default backend.
	relativePathAnnotations := map[string]string{
		"nginx.ingress.kubernetes.io/rewrite-target": "/newpath/$1",
		"nginx.ingress.kubernetes.io/use-regex":      "true",
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        relativePathWithPathRegexIngressName,
		Host:        relativePathWithPathRegexTraefikHost,
		Annotations: relativePathAnnotations,
		Path:        "/original/(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy relative-path rewrite ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        relativePathWithPathRegexIngressName,
		Host:        relativePathWithPathRegexNginxHost,
		Annotations: relativePathAnnotations,
		Path:        "/original/(.*)",
		PathType:    "ImplementationSpecific",
	})
	require.NoError(s.T(), err, "deploy relative-path rewrite ingress to nginx cluster")

	// Wait for ingresses to be ready by polling the actual paths.
	s.waitForRewriteIngressReady(s.traefik, rewriteTraefikHost, "/app")
	s.waitForRewriteIngressReady(s.nginx, rewriteNginxHost, "/app")
	s.waitForRewriteIngressReady(s.traefik, rewriteCaptureTraefikHost, "/api/healthz")
	s.waitForRewriteIngressReady(s.nginx, rewriteCaptureNginxHost, "/api/healthz")
	s.waitForRewriteIngressReady(s.traefik, noRegexTraefikHost, "/")
	s.waitForRewriteIngressReady(s.nginx, noRegexNginxHost, "/")
	s.waitForRewriteIngressReady(s.traefik, exactPathTraefikHost, "/original")
	s.waitForRewriteIngressReady(s.nginx, exactPathNginxHost, "/original")
	s.waitForRewriteIngressReady(s.traefik, fullPathNoRegexTraefikHost, "/original")
	s.waitForRewriteIngressReady(s.nginx, fullPathNoRegexNginxHost, "/original")
	s.waitForRewriteIngressReady(s.traefik, fullPathWithPathRegexTraefikHost, "/original/health")
	s.waitForRewriteIngressReady(s.nginx, fullPathWithPathRegexNginxHost, "/original/health")
	s.waitForRewriteIngressReady(s.traefik, relativePathWithPathRegexTraefikHost, "/original/health")
	s.waitForRewriteIngressReady(s.nginx, relativePathWithPathRegexNginxHost, "/original/health")
}

// waitForRewriteIngressReady polls the given path until the ingress starts routing requests.
func (s *RewriteTargetSuite) waitForRewriteIngressReady(c *Cluster, host, path string) {
	s.T().Helper()

	for i := 0; i < 20; i++ {
		resp := c.MakeRequest(s.T(), host, http.MethodGet, path, nil, 1, 0)
		if resp != nil && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadGateway {
			return
		}
		time.Sleep(1 * time.Second)
	}
	s.T().Logf("[%s] ingress for host %s path %s not ready after 20 retries", c.Name, host, path)
}

func (s *RewriteTargetSuite) TearDownSuite() {
	_ = s.traefik.DeleteIngress(rewriteIngressName)
	_ = s.nginx.DeleteIngress(rewriteIngressName)
	_ = s.traefik.DeleteIngress(rewriteCaptureIngressName)
	_ = s.nginx.DeleteIngress(rewriteCaptureIngressName)
	_ = s.traefik.DeleteIngress(noRegexIngressName)
	_ = s.nginx.DeleteIngress(noRegexIngressName)
	_ = s.traefik.DeleteIngress(exactPathIngressName)
	_ = s.nginx.DeleteIngress(exactPathIngressName)
	_ = s.traefik.DeleteIngress(fullPathNoRegexIngressName)
	_ = s.nginx.DeleteIngress(fullPathNoRegexIngressName)
	_ = s.traefik.DeleteIngress(fullPathWithPathRegexIngressName)
	_ = s.nginx.DeleteIngress(fullPathWithPathRegexIngressName)
	_ = s.traefik.DeleteIngress(relativePathWithPathRegexIngressName)
	_ = s.nginx.DeleteIngress(relativePathWithPathRegexIngressName)
}

// requestSimple makes the same HTTP request against both clusters using the simple rewrite hosts.
func (s *RewriteTargetSuite) requestSimple(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), rewriteTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), rewriteNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

// requestCapture makes the same HTTP request against both clusters using the capture group rewrite hosts.
func (s *RewriteTargetSuite) requestCapture(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), rewriteCaptureTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), rewriteCaptureNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

func (s *RewriteTargetSuite) TestSimpleRewrite() {
	traefikResp, nginxResp := s.requestSimple(http.MethodGet, "/app", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /app")

	assert.Contains(s.T(), nginxResp.Body, "GET / HTTP/1.1", "nginx backend should see URI /")
	assert.Contains(s.T(), traefikResp.Body, "GET / HTTP/1.1", "traefik backend should see URI /")
}

func (s *RewriteTargetSuite) TestSimpleRewriteSubpath() {
	traefikResp, nginxResp := s.requestSimple(http.MethodGet, "/app/hello", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /app/hello")

	assert.Contains(s.T(), nginxResp.Body, "GET /hello HTTP/1.1", "nginx backend should see URI /hello")
	assert.Contains(s.T(), traefikResp.Body, "GET /hello HTTP/1.1", "traefik backend should see URI /hello")
}

func (s *RewriteTargetSuite) TestCaptureGroupRewrite() {
	traefikResp, nginxResp := s.requestCapture(http.MethodGet, "/api/users", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /api/users")

	assert.Contains(s.T(), nginxResp.Body, "GET /users HTTP/1.1", "nginx backend should see URI /users")
	assert.Contains(s.T(), traefikResp.Body, "GET /users HTTP/1.1", "traefik backend should see URI /users")
}

func (s *RewriteTargetSuite) TestCaptureGroupRewriteRoot() {
	traefikResp, nginxResp := s.requestCapture(http.MethodGet, "/api/", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /api/")

	assert.Contains(s.T(), nginxResp.Body, "GET / HTTP/1.1", "nginx backend should see URI /")
	assert.Contains(s.T(), traefikResp.Body, "GET / HTTP/1.1", "traefik backend should see URI /")
}

func (s *RewriteTargetSuite) TestCaptureGroupRewriteDeepPath() {
	traefikResp, nginxResp := s.requestCapture(http.MethodGet, "/api/v1/users/123", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /api/v1/users/123")

	assert.Contains(s.T(), nginxResp.Body, "GET /v1/users/123 HTTP/1.1", "nginx backend should see URI /v1/users/123")
	assert.Contains(s.T(), traefikResp.Body, "GET /v1/users/123 HTTP/1.1", "traefik backend should see URI /v1/users/123")
}

// requestNoRegex makes the same HTTP request against both clusters using the no-regex ingress hosts.
func (s *RewriteTargetSuite) requestNoRegex(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), noRegexTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), noRegexNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

func (s *RewriteTargetSuite) TestNoRegexRewriteBehavior() {
	// With use-regex: "false", nginx-ingress still applies rewrite-target
	// (use-regex only controls path matching mode, not whether rewrite fires).
	// Verify both controllers behave the same way.
	traefikResp, nginxResp := s.requestNoRegex(http.MethodGet, "/", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /")

	// Both should rewrite to /rewritten since rewrite-target applies regardless of use-regex.
	assert.Contains(s.T(), nginxResp.Body, "GET /rewritten HTTP/1.1", "nginx backend should see rewritten URI")
	assert.Contains(s.T(), traefikResp.Body, "GET /rewritten HTTP/1.1", "traefik backend should see rewritten URI")
}

// requestExactPath makes the same HTTP request against both clusters using the exact-path rewrite hosts.
func (s *RewriteTargetSuite) requestExactPath(method, path string, headers map[string]string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), exactPathTraefikHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), exactPathNginxHost, method, path, headers, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

func (s *RewriteTargetSuite) TestExactPathRewrite() {
	traefikResp, nginxResp := s.requestExactPath(http.MethodGet, "/original", nil)

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /original")

	assert.Contains(s.T(), nginxResp.Body, "GET /rewritten HTTP/1.1", "nginx backend should see URI /rewritten")
	assert.Contains(s.T(), traefikResp.Body, "GET /rewritten HTTP/1.1", "traefik backend should see URI /rewritten")
}

func (s *RewriteTargetSuite) TestFullPathRewriteNoRegexPath() {
	traefikResp := s.traefik.MakeRequest(s.T(), fullPathNoRegexTraefikHost, http.MethodGet, "/original", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp := s.nginx.MakeRequest(s.T(), fullPathNoRegexNginxHost, http.MethodGet, "/original", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")

	traefikResp = s.traefik.MakeRequest(s.T(), fullPathNoRegexTraefikHost, http.MethodGet, "/original/other", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), fullPathNoRegexNginxHost, http.MethodGet, "/original/other", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")

	traefikResp = s.traefik.MakeRequest(s.T(), fullPathNoRegexTraefikHost, http.MethodGet, "/original/a/b/c", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), fullPathNoRegexNginxHost, http.MethodGet, "/original/a/b/c", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")
}

func (s *RewriteTargetSuite) TestFullPathRewriteWithRegexPath() {
	traefikResp := s.traefik.MakeRequest(s.T(), fullPathWithPathRegexTraefikHost, http.MethodGet, "/original", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp := s.nginx.MakeRequest(s.T(), fullPathWithPathRegexNginxHost, http.MethodGet, "/original", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")

	traefikResp = s.traefik.MakeRequest(s.T(), fullPathWithPathRegexTraefikHost, http.MethodGet, "/original/other", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), fullPathWithPathRegexNginxHost, http.MethodGet, "/original/other", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/other", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/other", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")

	traefikResp = s.traefik.MakeRequest(s.T(), fullPathWithPathRegexTraefikHost, http.MethodGet, "/original/a/b/c", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), fullPathWithPathRegexNginxHost, http.MethodGet, "/original/a/b/c", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/a/b/c", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/a/b/c", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")

	// The prefix immediately followed by non-slash chars must not leak the
	// suffix into the redirect URL.
	traefikResp = s.traefik.MakeRequest(s.T(), fullPathWithPathRegexTraefikHost, http.MethodGet, "/originalfoo", nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), fullPathWithPathRegexNginxHost, http.MethodGet, "/originalfoo", nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusFound, traefikResp.StatusCode, "expected 302")

	assert.Equal(s.T(), "https://bar.example.org/", nginxResp.ResponseHeaders.Get("Location"), "nginx backend should redirect to rewrite target full URL")
	assert.Equal(s.T(), "https://bar.example.org/", traefikResp.ResponseHeaders.Get("Location"), "traefik backend should redirect to rewrite target full URL")
}

// requestRelativePathRegex makes the same HTTP request against both clusters using the
// relative rewrite-target hosts backed by a regex path.
func (s *RewriteTargetSuite) requestRelativePathRegex(method, path string) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), relativePathWithPathRegexTraefikHost, method, path, nil, 3, 1*time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")

	nginxResp = s.nginx.MakeRequest(s.T(), relativePathWithPathRegexNginxHost, method, path, nil, 3, 1*time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	return traefikResp, nginxResp
}

// TestRelativePathRewriteWithRegexPath covers the same /original/(.*) path as
// TestFullPathRewriteWithRegexPath, but with a relative rewrite-target. Unlike the
// absolute-URL case, nginx does not serve the paths that fall outside the regex:
// they hit the default backend and get a 404.
func (s *RewriteTargetSuite) TestRelativePathRewriteWithRegexPath() {
	traefikResp, nginxResp := s.requestRelativePathRegex(http.MethodGet, "/original/other")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /original/other")

	assert.Contains(s.T(), nginxResp.Body, "GET /newpath/other HTTP/1.1", "nginx backend should see URI /newpath/other")
	assert.Contains(s.T(), traefikResp.Body, "GET /newpath/other HTTP/1.1", "traefik backend should see URI /newpath/other")

	traefikResp, nginxResp = s.requestRelativePathRegex(http.MethodGet, "/original/a/b/c")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode, "expected 200 for /original/a/b/c")

	assert.Contains(s.T(), nginxResp.Body, "GET /newpath/a/b/c HTTP/1.1", "nginx backend should see URI /newpath/a/b/c")
	assert.Contains(s.T(), traefikResp.Body, "GET /newpath/a/b/c HTTP/1.1", "traefik backend should see URI /newpath/a/b/c")

	// The bare prefix does not match ^/original/(.*): with a relative rewrite-target
	// nginx falls back to the default backend instead of widening the location, which
	// is what the absolute-URL case does.
	traefikResp, nginxResp = s.requestRelativePathRegex(http.MethodGet, "/original")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusNotFound, traefikResp.StatusCode, "expected 404 for /original")

	// The prefix immediately followed by non-slash chars must not leak the suffix
	// into the rewritten path: it does not match the regex path at all.
	traefikResp, nginxResp = s.requestRelativePathRegex(http.MethodGet, "/originalfoo")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusNotFound, traefikResp.StatusCode, "expected 404 for /originalfoo")
	assert.NotContains(s.T(), traefikResp.Body, "/newpath/", "traefik must not proxy a rewritten path for /originalfoo")
}

// deployRewritePair deploys the same rewrite configuration to both controllers.
// Readiness uses /api, which rewrites successfully even on releases preserving an unmatched suffix.
func (s *RewriteTargetSuite) deployRewritePair(name, path, pathType, target, prefix string) {
	s.T().Helper()

	annotations := map[string]string{"nginx.ingress.kubernetes.io/rewrite-target": target}
	if pathType == "ImplementationSpecific" {
		annotations["nginx.ingress.kubernetes.io/use-regex"] = "true"
	}
	if prefix != "" {
		annotations["nginx.ingress.kubernetes.io/x-forwarded-prefix"] = prefix
	}

	for _, c := range []*Cluster{s.traefik, s.nginx} {
		err := c.DeployIngressWith(ingressTemplateData{
			Name:        name,
			Host:        name + "." + c.Name + ".local",
			Path:        path,
			PathType:    pathType,
			Annotations: annotations,
		})
		require.NoError(s.T(), err, "deploy %s ingress to %s cluster", name, c.Name)
		s.T().Cleanup(func() { _ = c.DeleteIngress(name) })

		require.Eventually(s.T(), func() bool {
			resp := c.MakeRequest(s.T(), name+"."+c.Name+".local", http.MethodGet, "/api", nil, 1, 0)
			return resp != nil && resp.StatusCode == http.StatusOK && strings.Contains(resp.Body, "Hostname:")
		}, 30*time.Second, time.Second, "[%s] rewrite ingress %s did not start routing to the backend", c.Name, name)
	}
}

// rewriteExpectation is what a controller answers to a rewrite request.
type rewriteExpectation struct {
	statusCode int
	// body is a substring of the response body, the request line seen by the backend when the request reaches it.
	body string
}

// requestRewritePair sends the same request to both controllers and checks each answer against its own expectation.
func (s *RewriteTargetSuite) requestRewritePair(name, path string, nginx, traefik rewriteExpectation) (traefikResp, nginxResp *Response) {
	s.T().Helper()

	traefikResp = s.traefik.MakeRequest(s.T(), name+".traefik.local", http.MethodGet, path, nil, 3, time.Second)
	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	nginxResp = s.nginx.MakeRequest(s.T(), name+".nginx.local", http.MethodGet, path, nil, 3, time.Second)
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginx.statusCode, nginxResp.StatusCode, "nginx status code for %s", path)
	assert.Contains(s.T(), nginxResp.Body, nginx.body, "nginx response for %s", path)
	assert.Equal(s.T(), traefik.statusCode, traefikResp.StatusCode, "traefik status code for %s", path)
	assert.Contains(s.T(), traefikResp.Body, traefik.body, "traefik response for %s", path)

	return traefikResp, nginxResp
}

// TestRewriteReplacesWholePath checks that an unmatched suffix is discarded, not appended to the target.
// See https://github.com/traefik/traefik/issues/14062.
func (s *RewriteTargetSuite) TestRewriteReplacesWholePath() {
	testCases := []struct {
		desc   string
		target string
		path   string
		nginx  rewriteExpectation
		// TODO: discard the unmatched suffix like ingress-nginx (https://github.com/traefik/traefik/issues/14062, fixed by https://github.com/traefik/traefik/pull/14526).
		// Traefik appends the part of the path following the match to the target.
		traefik rewriteExpectation
	}{
		{
			desc:   "root",
			target: "/",
			path:   "/api/v1",
			nginx:  rewriteExpectation{statusCode: http.StatusOK, body: "GET / HTTP/1.1"},
			// The rewritten path //v1 is rejected before reaching the backend.
			traefik: rewriteExpectation{statusCode: http.StatusBadRequest, body: "Bad Request"},
		},
		{
			desc:    "nested-path",
			target:  "/new",
			path:    "/api/v1/users",
			nginx:   rewriteExpectation{statusCode: http.StatusOK, body: "GET /new HTTP/1.1"},
			traefik: rewriteExpectation{statusCode: http.StatusOK, body: "GET /new/v1/users HTTP/1.1"},
		},
		{
			desc:    "repeated-match",
			target:  "/new",
			path:    "/api/api",
			nginx:   rewriteExpectation{statusCode: http.StatusOK, body: "GET /new HTTP/1.1"},
			traefik: rewriteExpectation{statusCode: http.StatusOK, body: "GET /new/new HTTP/1.1"},
		},
		{
			desc:    "query-string",
			target:  "/new",
			path:    "/api/v1?q=one",
			nginx:   rewriteExpectation{statusCode: http.StatusOK, body: "GET /new?q=one HTTP/1.1"},
			traefik: rewriteExpectation{statusCode: http.StatusOK, body: "GET /new/v1?q=one HTTP/1.1"},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.desc, func() {
			name := "rewrite-whole-path-" + tc.desc
			s.deployRewritePair(name, "/api", "Prefix", tc.target, "")
			s.requestRewritePair(name, tc.path, tc.nginx, tc.traefik)
		})
	}
}

// TestRewriteForwardedPrefix checks that neither a literal nor an expanded prefix retains the unmatched suffix.
func (s *RewriteTargetSuite) TestRewriteForwardedPrefix() {
	testCases := []struct {
		desc        string
		path        string
		pathType    string
		prefix      string
		nginxPrefix string
		// TODO: discard the unmatched suffix like ingress-nginx (https://github.com/traefik/traefik/issues/14062, fixed by https://github.com/traefik/traefik/pull/14526).
		// Traefik keeps the part of the path following the match, both in the rewritten path and in X-Forwarded-Prefix.
		traefikPrefix string
	}{
		{desc: "literal", path: "/api", pathType: "Prefix", prefix: "/edge", nginxPrefix: "/edge", traefikPrefix: "/edge/v1"},
		{desc: "capture", path: "/(api)", pathType: "ImplementationSpecific", prefix: "/$1", nginxPrefix: "/api", traefikPrefix: "/api/v1"},
	}

	for _, tc := range testCases {
		s.Run(tc.desc, func() {
			name := "rewrite-forwarded-prefix-" + tc.desc
			s.deployRewritePair(name, tc.path, tc.pathType, "/new", tc.prefix)
			traefikResp, nginxResp := s.requestRewritePair(name, "/api/v1",
				rewriteExpectation{statusCode: http.StatusOK, body: "GET /new HTTP/1.1"},
				// TODO: rewrite to /new like ingress-nginx, see the TODO on traefikPrefix.
				rewriteExpectation{statusCode: http.StatusOK, body: "GET /new/v1 HTTP/1.1"},
			)

			assert.Equal(s.T(), tc.nginxPrefix, nginxResp.RequestHeaders["X-Forwarded-Prefix"], "nginx X-Forwarded-Prefix")
			assert.Equal(s.T(), tc.traefikPrefix, traefikResp.RequestHeaders["X-Forwarded-Prefix"], "traefik X-Forwarded-Prefix")
		})
	}
}
