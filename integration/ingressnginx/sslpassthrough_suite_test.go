//go:build ingressNginxE2E

package ingressnginx

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	sslPassthroughIngressName = "ssl-passthrough-test"
	sslPassthroughTraefikHost = sslPassthroughIngressName + ".traefik.local"
	sslPassthroughNginxHost   = sslPassthroughIngressName + ".nginx.local"

	sslPassthroughCertIngressName = "ssl-passthrough-cert-test"
	sslPassthroughCertTraefikHost = sslPassthroughCertIngressName + ".traefik.local"
	sslPassthroughCertNginxHost   = sslPassthroughCertIngressName + ".nginx.local"

	sslPassthroughAuthIngressName = "ssl-passthrough-auth-test"
	sslPassthroughAuthTraefikHost = sslPassthroughAuthIngressName + ".traefik.local"
	sslPassthroughAuthNginxHost   = sslPassthroughAuthIngressName + ".nginx.local"

	sslPassthroughAuthUser  = "passthroughuser"
	sslPassthroughAuthPass  = "passthroughpass"
	sslPassthroughAuthRealm = "Passthrough Realm"

	sslPassthroughAllowListIngressName = "ssl-passthrough-allowlist-test"
	sslPassthroughAllowListTraefikHost = sslPassthroughAllowListIngressName + ".traefik.local"
	sslPassthroughAllowListNginxHost   = sslPassthroughAllowListIngressName + ".nginx.local"

	sslPassthroughAllowedRange = "10.0.0.0/24"

	sslPassthroughRedirectAuthIngressName = "ssl-passthrough-redirect-auth-test"
	sslPassthroughRedirectAuthTraefikHost = sslPassthroughRedirectAuthIngressName + ".traefik.local"
	sslPassthroughRedirectAuthNginxHost   = sslPassthroughRedirectAuthIngressName + ".nginx.local"

	sslPassthroughDefaultBackendIngressName = "ssl-passthrough-default-backend-test"
	sslPassthroughDefaultBackendTraefikHost = sslPassthroughDefaultBackendIngressName + ".traefik.local"
	sslPassthroughDefaultBackendNginxHost   = sslPassthroughDefaultBackendIngressName + ".nginx.local"

	// Two ingresses sharing a host, only one of them carrying ssl-passthrough.
	sslPassthroughSharedHostIngressName      = "ssl-passthrough-shared-host-test"
	sslPassthroughSharedHostPlainIngressName = "ssl-passthrough-shared-host-plain-test"
	sslPassthroughSharedHostTraefikHost      = sslPassthroughSharedHostIngressName + ".traefik.local"
	sslPassthroughSharedHostNginxHost        = sslPassthroughSharedHostIngressName + ".nginx.local"

	// Same, the root path being declared by the ingress without ssl-passthrough.
	sslPassthroughForeignRootIngressName      = "ssl-passthrough-foreign-root-test"
	sslPassthroughForeignRootPlainIngressName = "ssl-passthrough-foreign-root-plain-test"
	sslPassthroughForeignRootTraefikHost      = sslPassthroughForeignRootIngressName + ".traefik.local"
	sslPassthroughForeignRootNginxHost        = sslPassthroughForeignRootIngressName + ".nginx.local"

	sslPassthroughAliasIngressName = "ssl-passthrough-alias-test"
	sslPassthroughAliasTraefikHost = sslPassthroughAliasIngressName + ".traefik.local"
	sslPassthroughAliasNginxHost   = sslPassthroughAliasIngressName + ".nginx.local"
	sslPassthroughAliasTraefikName = "alias-" + sslPassthroughAliasTraefikHost
	sslPassthroughAliasNginxName   = "alias-" + sslPassthroughAliasNginxHost

	sslPassthroughWildcardIngressName = "ssl-passthrough-wildcard-test"
	sslPassthroughWildcardTraefikHost = sslPassthroughWildcardIngressName + ".traefik.local"
	sslPassthroughWildcardNginxHost   = sslPassthroughWildcardIngressName + ".nginx.local"

	passthroughBackendName          = "passthrough-backend"
	passthroughBackendConfigMapName = "passthrough-backend-config"
	passthroughBackendTLSSecretName = "passthrough-backend-tls"

	// The CN baked into the passthrough backend's certificate.
	// Tests verify they see this CN, proving TLS was NOT terminated by the controller.
	passthroughBackendCN = "passthrough-backend-cert"

	// The CN of the certificate Traefik serves when it terminates TLS without a matching certificate.
	traefikDefaultCertCN = "TRAEFIK DEFAULT CERT"
)

// sslPassthroughCerts holds all generated certificates for the ssl-passthrough test suite.
type sslPassthroughCerts struct {
	serverCertPEM []byte
	serverKeyPEM  []byte
}

// SSLPassthroughSuite checks that ssl-passthrough forwards the TLS connection to the backend without terminating it,
// and how it combines with the other annotations and Ingresses of the host, like ingress-nginx.
type SSLPassthroughSuite struct {
	BaseSuite

	certs        sslPassthroughCerts
	traefikHTTPS string
	nginxHTTPS   string
}

func TestSSLPassthroughSuite(t *testing.T) {
	suite.Run(t, new(SSLPassthroughSuite))
}

func (s *SSLPassthroughSuite) SetupSuite() {
	s.BaseSuite.SetupSuite()

	s.traefikHTTPS = fmt.Sprintf("%s:%s", s.traefik.Host, s.traefik.PortHTTPS)
	s.nginxHTTPS = fmt.Sprintf("%s:%s", s.nginx.Host, s.nginx.PortHTTPS)

	// Generate backend server cert with known CN and SANs.
	certs, err := generatePassthroughCerts()
	require.NoError(s.T(), err, "generate passthrough certificates")
	s.certs = certs

	// Deploy the TLS backend.
	s.deployPassthroughBackend()

	// Deploy ssl-passthrough ingresses.
	// The ingress just needs the annotation and a host; no TLS section (the controller doesn't terminate TLS).
	annotations := map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough": "true",
	}

	// 1. ssl-passthrough test
	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughIngressName,
		Host:        sslPassthroughTraefikHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughIngressName,
		Host:        sslPassthroughNginxHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough ingress to nginx cluster")

	// 2. ssl-passthrough cert issue
	annotations = map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough":    "true",
		"nginx.ingress.kubernetes.io/force-ssl-redirect": "true",
		"nginx.ingress.kubernetes.io/backend-protocol":   "HTTPS",
	}
	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughCertIngressName,
		Host:        sslPassthroughCertTraefikHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughCertIngressName,
		Host:        sslPassthroughCertNginxHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough ingress to nginx cluster")

	// 3. ssl-passthrough combined with access control annotations. ingress-nginx keeps
	// serving the host on the HTTP port from the regular location, so auth_basic and
	// the allow-list apply there even though they cannot apply to the passthrough
	// traffic itself.
	passthroughAuthSecret := secretTemplateData{
		Name: "ssl-passthrough-basic-auth",
		Data: map[string]string{
			"auth": base64.StdEncoding.EncodeToString([]byte(htpasswdSHA(sslPassthroughAuthUser, sslPassthroughAuthPass))),
		},
	}

	err = s.traefik.DeploySecret(passthroughAuthSecret)
	require.NoError(s.T(), err, "create ssl-passthrough basic-auth secret in traefik cluster")

	err = s.nginx.DeploySecret(passthroughAuthSecret)
	require.NoError(s.T(), err, "create ssl-passthrough basic-auth secret in nginx cluster")

	// Auth and the allow-list live on two separate ingresses: nginx evaluates
	// allow/deny in the access phase before auth_basic, so an ingress carrying both
	// would answer 403 where Traefik answers 401, for reasons unrelated to what
	// these tests cover.
	annotations = map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough": "true",
		"nginx.ingress.kubernetes.io/auth-type":       "basic",
		"nginx.ingress.kubernetes.io/auth-secret":     "ssl-passthrough-basic-auth",
		"nginx.ingress.kubernetes.io/auth-realm":      sslPassthroughAuthRealm,
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughAuthIngressName,
		Host:        sslPassthroughAuthTraefikHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough auth ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughAuthIngressName,
		Host:        sslPassthroughAuthNginxHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough auth ingress to nginx cluster")

	// 4. ssl-passthrough combined with an allow-list the client does not belong to.
	annotations = map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough":        "true",
		"nginx.ingress.kubernetes.io/whitelist-source-range": sslPassthroughAllowedRange,
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughAllowListIngressName,
		Host:        sslPassthroughAllowListTraefikHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough allow-list ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughAllowListIngressName,
		Host:        sslPassthroughAllowListNginxHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough allow-list ingress to nginx cluster")

	// 5. ssl-passthrough with force-ssl-redirect and auth. The redirect does not fire
	// on a request already carrying X-Forwarded-Proto: https, which reaches the
	// backend instead, so the auth annotations have to apply on that path too.
	annotations = map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough":    "true",
		"nginx.ingress.kubernetes.io/force-ssl-redirect": "true",
		"nginx.ingress.kubernetes.io/backend-protocol":   "HTTPS",
		"nginx.ingress.kubernetes.io/auth-type":          "basic",
		"nginx.ingress.kubernetes.io/auth-secret":        "ssl-passthrough-basic-auth",
		"nginx.ingress.kubernetes.io/auth-realm":         sslPassthroughAuthRealm,
	}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughRedirectAuthIngressName,
		Host:        sslPassthroughRedirectAuthTraefikHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough redirect auth ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:        sslPassthroughRedirectAuthIngressName,
		Host:        sslPassthroughRedirectAuthNginxHost,
		Annotations: annotations,
		ServiceName: passthroughBackendName,
		ServicePort: 443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough redirect auth ingress to nginx cluster")

	// 6. ssl-passthrough on an ingress also declaring spec.defaultBackend.
	// ingress-nginx uses the defaultBackend as the fallback location of the host
	// server block, which must not make the controller terminate TLS for that host.
	annotations = map[string]string{
		"nginx.ingress.kubernetes.io/ssl-passthrough": "true",
	}
	defaultBackend := &ingressDefaultBackend{ServiceName: "backend", ServicePort: 80}

	err = s.traefik.DeployIngressWith(ingressTemplateData{
		Name:           sslPassthroughDefaultBackendIngressName,
		Host:           sslPassthroughDefaultBackendTraefikHost,
		Annotations:    annotations,
		DefaultBackend: defaultBackend,
		ServiceName:    passthroughBackendName,
		ServicePort:    443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough default backend ingress to traefik cluster")

	err = s.nginx.DeployIngressWith(ingressTemplateData{
		Name:           sslPassthroughDefaultBackendIngressName,
		Host:           sslPassthroughDefaultBackendNginxHost,
		Annotations:    annotations,
		DefaultBackend: defaultBackend,
		ServiceName:    passthroughBackendName,
		ServicePort:    443,
	})
	require.NoError(s.T(), err, "deploy ssl-passthrough default backend ingress to nginx cluster")

	// 7. ssl-passthrough host also served by an ingress without the annotation.
	// ingress-nginx enables passthrough on the whole host as soon as one of its
	// ingresses carries the annotation.
	for _, d := range []struct {
		cluster *Cluster
		host    string
	}{{s.traefik, sslPassthroughSharedHostTraefikHost}, {s.nginx, sslPassthroughSharedHostNginxHost}} {
		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name:        sslPassthroughSharedHostIngressName,
			Host:        d.host,
			Annotations: map[string]string{"nginx.ingress.kubernetes.io/ssl-passthrough": "true"},
			ServiceName: passthroughBackendName,
			ServicePort: 443,
		})
		require.NoError(s.T(), err, "deploy ssl-passthrough shared host ingress to %s cluster", d.cluster.Name)

		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name: sslPassthroughSharedHostPlainIngressName,
			Host: d.host,
			Path: "/api",
		})
		require.NoError(s.T(), err, "deploy plain shared host ingress to %s cluster", d.cluster.Name)
	}

	// 8. ssl-passthrough ingress without a root path, the root path of the host
	// being declared by an ingress without the annotation.
	// ingress-nginx passes the connection through to the backend of that root path.
	for _, d := range []struct {
		cluster *Cluster
		host    string
	}{{s.traefik, sslPassthroughForeignRootTraefikHost}, {s.nginx, sslPassthroughForeignRootNginxHost}} {
		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name:        sslPassthroughForeignRootIngressName,
			Host:        d.host,
			Path:        "/foo",
			Annotations: map[string]string{"nginx.ingress.kubernetes.io/ssl-passthrough": "true"},
		})
		require.NoError(s.T(), err, "deploy ssl-passthrough foreign root ingress to %s cluster", d.cluster.Name)

		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name:        sslPassthroughForeignRootPlainIngressName,
			Host:        d.host,
			ServiceName: passthroughBackendName,
			ServicePort: 443,
		})
		require.NoError(s.T(), err, "deploy plain foreign root ingress to %s cluster", d.cluster.Name)
	}

	// 9. ssl-passthrough with a server-alias, and 10. ssl-passthrough on a wildcard host.
	// ingress-nginx matches the SNI against the exact host of the server only.
	for _, d := range []struct {
		cluster  *Cluster
		host     string
		alias    string
		wildcard string
	}{
		{s.traefik, sslPassthroughAliasTraefikHost, sslPassthroughAliasTraefikName, sslPassthroughWildcardTraefikHost},
		{s.nginx, sslPassthroughAliasNginxHost, sslPassthroughAliasNginxName, sslPassthroughWildcardNginxHost},
	} {
		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name: sslPassthroughAliasIngressName,
			Host: d.host,
			Annotations: map[string]string{
				"nginx.ingress.kubernetes.io/ssl-passthrough": "true",
				"nginx.ingress.kubernetes.io/server-alias":    d.alias,
			},
			ServiceName: passthroughBackendName,
			ServicePort: 443,
		})
		require.NoError(s.T(), err, "deploy ssl-passthrough alias ingress to %s cluster", d.cluster.Name)

		err = d.cluster.DeployIngressWith(ingressTemplateData{
			Name:        sslPassthroughWildcardIngressName,
			Host:        "*." + d.wildcard,
			Annotations: map[string]string{"nginx.ingress.kubernetes.io/ssl-passthrough": "true"},
			ServiceName: passthroughBackendName,
			ServicePort: 443,
		})
		require.NoError(s.T(), err, "deploy ssl-passthrough wildcard ingress to %s cluster", d.cluster.Name)
	}

	// Give the controllers time to pick up the passthrough config.
	// ssl-passthrough is handled differently (TCP-level), so WaitForIngressReady (HTTP probe) won't work.
	time.Sleep(10 * time.Second)
}

func (s *SSLPassthroughSuite) TearDownSuite() {
	_ = s.traefik.DeleteIngress(sslPassthroughIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughIngressName)
	_ = s.traefik.DeleteIngress(sslPassthroughCertIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughCertIngressName)
	_ = s.traefik.DeleteIngress(sslPassthroughAuthIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughAuthIngressName)
	_ = s.traefik.DeleteIngress(sslPassthroughAllowListIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughAllowListIngressName)
	_ = s.traefik.DeleteIngress(sslPassthroughRedirectAuthIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughRedirectAuthIngressName)
	_ = s.traefik.DeleteIngress(sslPassthroughDefaultBackendIngressName)
	_ = s.nginx.DeleteIngress(sslPassthroughDefaultBackendIngressName)
	for _, name := range []string{
		sslPassthroughSharedHostIngressName,
		sslPassthroughSharedHostPlainIngressName,
		sslPassthroughForeignRootIngressName,
		sslPassthroughForeignRootPlainIngressName,
		sslPassthroughAliasIngressName,
		sslPassthroughWildcardIngressName,
	} {
		_ = s.traefik.DeleteIngress(name)
		_ = s.nginx.DeleteIngress(name)
	}

	_ = s.traefik.DeleteSecret(passthroughBackendTLSSecretName)
	_ = s.traefik.DeleteConfigMap(passthroughBackendConfigMapName)

	_ = s.traefik.Kubectl("delete", "deployment", passthroughBackendName, "-n", testNamespace, "--ignore-not-found")
	_ = s.traefik.Kubectl("delete", "service", passthroughBackendName, "-n", testNamespace, "--ignore-not-found")
}

// deployPassthroughBackend deploys an nginx-based TLS backend for ssl-passthrough tests.
func (s *SSLPassthroughSuite) deployPassthroughBackend() {
	s.T().Helper()

	// Deploy the server TLS secret.
	serverTLSSecret := secretTemplateData{
		Name: passthroughBackendTLSSecretName,
		Type: "kubernetes.io/tls",
		Data: map[string]string{
			"tls.crt": base64.StdEncoding.EncodeToString(s.certs.serverCertPEM),
			"tls.key": base64.StdEncoding.EncodeToString(s.certs.serverKeyPEM),
		},
	}
	err := s.traefik.DeploySecret(serverTLSSecret)
	require.NoError(s.T(), err, "deploy passthrough backend TLS secret")

	// Deploy the nginx config.
	configMap := configMapTemplateData{
		Name: passthroughBackendConfigMapName,
		Data: map[string]string{
			"default.conf": `server {
    listen 443 ssl;
    ssl_certificate /etc/nginx/certs/tls.crt;
    ssl_certificate_key /etc/nginx/certs/tls.key;

    location / {
        return 200 "passthrough-backend-ok\n";
        add_header Content-Type text/plain;
    }
}`,
		},
	}
	err = s.traefik.DeployConfigMap(configMap)
	require.NoError(s.T(), err, "deploy passthrough backend config")

	// Deploy the backend (deployment + service).
	err = s.traefik.DeployNginxBackend(nginxBackendTemplateData{
		Name:          passthroughBackendName,
		ConfigMapName: passthroughBackendConfigMapName,
		TLSSecretName: passthroughBackendTLSSecretName,
	})
	require.NoError(s.T(), err, "deploy passthrough backend")

	err = waitForDeployment(s.traefik, testNamespace, passthroughBackendName)
	require.NoError(s.T(), err, "passthrough backend not ready")
}

// makePassthroughTLSRequest connects via TLS to the given endpoint and returns
// the response along with the peer certificate CN.
func makePassthroughTLSRequest(t *testing.T, hostPort, sniHost string, maxRetries int, delay time.Duration) (resp *Response, peerCN string) {
	t.Helper()

	return makePassthroughTLSRequestWithPath(t, hostPort, sniHost, "/", maxRetries, delay)
}

// makePassthroughTLSRequestWithPath is makePassthroughTLSRequest for the given request path.
func makePassthroughTLSRequestWithPath(t *testing.T, hostPort, sniHost, path string, maxRetries int, delay time.Duration) (resp *Response, peerCN string) {
	t.Helper()

	url := fmt.Sprintf("https://%s%s", hostPort, path)

	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         sniHost,
	}

	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig: tlsConfig,
		},
	}

	var lastErr error
	for range maxRetries {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			lastErr = err
			time.Sleep(delay)
			continue
		}
		req.Host = sniHost

		httpResp, err := client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(delay)
			continue
		}

		body, err := io.ReadAll(httpResp.Body)
		httpResp.Body.Close()
		if err != nil {
			lastErr = err
			time.Sleep(delay)
			continue
		}

		r := &Response{
			StatusCode:      httpResp.StatusCode,
			Body:            string(body),
			ResponseHeaders: httpResp.Header,
		}

		// Extract the peer certificate CN.
		cn := ""
		if httpResp.TLS != nil && len(httpResp.TLS.PeerCertificates) > 0 {
			cn = httpResp.TLS.PeerCertificates[0].Subject.CommonName
		}

		return r, cn
	}

	t.Logf("passthrough TLS request to %s (sni=%s) failed after %d retries: %v", hostPort, sniHost, maxRetries, lastErr)
	return nil, ""
}

// --- Certificate generation ---

func generatePassthroughCerts() (sslPassthroughCerts, error) {
	// Self-signed server certificate with a known CN.
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return sslPassthroughCerts{}, fmt.Errorf("generating server key: %w", err)
	}

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return sslPassthroughCerts{}, fmt.Errorf("generating serial number: %w", err)
	}

	serverTemplate := &x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      pkix.Name{CommonName: passthroughBackendCN},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{
			sslPassthroughTraefikHost,
			sslPassthroughNginxHost,
			"passthrough-backend",
			"passthrough-backend.default.svc.cluster.local",
		},
	}

	// Self-signed.
	serverCertDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, serverTemplate, &serverKey.PublicKey, serverKey)
	if err != nil {
		return sslPassthroughCerts{}, fmt.Errorf("creating server cert: %w", err)
	}

	serverCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCertDER})
	serverKeyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		return sslPassthroughCerts{}, fmt.Errorf("marshaling server key: %w", err)
	}
	serverKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: serverKeyDER})

	return sslPassthroughCerts{
		serverCertPEM: serverCertPEM,
		serverKeyPEM:  serverKeyPEM,
	}, nil
}

// --- Tests ---

func (s *SSLPassthroughSuite) TestSSLPassthroughCertificateIsFromBackend() {
	// The key assertion: the TLS certificate CN should be from the backend,
	// not the ingress controller. This proves the TLS was NOT terminated by the controller.
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughTraefikHost, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), passthroughBackendCN, traefikCN,
		"traefik: TLS certificate CN should be from the backend (passthrough)")
	assert.Equal(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS certificate CN should be from the backend (passthrough)")
}

func (s *SSLPassthroughSuite) TestSSLPassthroughReturnsOK() {
	traefikResp, _ := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughTraefikHost, 10, 2*time.Second)
	nginxResp, _ := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"expected 200 with ssl-passthrough")
}

func (s *SSLPassthroughSuite) TestSSLPassthroughResponseBody() {
	traefikResp, _ := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughTraefikHost, 10, 2*time.Second)
	nginxResp, _ := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	// The response body comes directly from the backend.
	assert.Contains(s.T(), traefikResp.Body, "passthrough-backend-ok",
		"traefik: response body should come from the passthrough backend")
	assert.Contains(s.T(), nginxResp.Body, "passthrough-backend-ok",
		"nginx: response body should come from the passthrough backend")
}

// TestSSLPassthroughHTTPWithoutRedirect verifies the behavior of a plain HTTP
// request to an ssl-passthrough host that has no force-ssl-redirect annotation.
func (s *SSLPassthroughSuite) TestSSLPassthroughHTTPWithoutRedirect() {
	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughTraefikHost, http.MethodGet, "/", nil, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughNginxHost, http.MethodGet, "/", nil, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	// Both controllers keep an HTTP server for passthrough hosts and proxy the
	// plain HTTP request to the TLS backend, which rejects it with
	// "400 The plain HTTP request was sent to HTTPS port".
	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusBadRequest, traefikResp.StatusCode,
		"plain HTTP proxied to the TLS backend is rejected by the backend")
}

// TestSSLPassthroughAuthWithoutCredentials verifies that the access control
// annotations of an ssl-passthrough Ingress apply to the HTTP route both
// controllers keep for the host.
//
// ingress-nginx renders auth_basic in the regular location of that port 80
// server block, so an unauthenticated request never reaches the backend. A
// Traefik release where the passthrough HTTP router carries no middleware
// proxies the request instead, and the backend answers 400 (plain HTTP sent to
// an HTTPS port), which is how this test distinguishes the two.
func (s *SSLPassthroughSuite) TestSSLPassthroughAuthWithoutCredentials() {
	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughAuthTraefikHost, http.MethodGet, "/", nil, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughAuthNginxHost, http.MethodGet, "/", nil, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusUnauthorized, traefikResp.StatusCode,
		"ssl-passthrough must not make the auth annotations unenforced on the HTTP route")
}

// TestSSLPassthroughAuthWithCredentials verifies that valid credentials get past
// the auth middleware on both controllers, the request then being proxied to the
// backend exactly like on an ssl-passthrough host carrying no annotation.
func (s *SSLPassthroughSuite) TestSSLPassthroughAuthWithCredentials() {
	headers := basicAuthHeader(sslPassthroughAuthUser, sslPassthroughAuthPass)

	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughAuthTraefikHost, http.MethodGet, "/", headers, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughAuthNginxHost, http.MethodGet, "/", headers, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusBadRequest, traefikResp.StatusCode,
		"valid credentials reach the backend, which rejects the plain HTTP request")
}

// TestSSLPassthroughAllowListRejectsForeignSource verifies that
// whitelist-source-range applies to the HTTP route of an ssl-passthrough host.
// The client address does not belong to the configured range, so both
// controllers reject the request before the backend is reached.
func (s *SSLPassthroughSuite) TestSSLPassthroughAllowListRejectsForeignSource() {
	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughAllowListTraefikHost, http.MethodGet, "/", nil, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughAllowListNginxHost, http.MethodGet, "/", nil, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusForbidden, traefikResp.StatusCode,
		"ssl-passthrough must not make whitelist-source-range unenforced on the HTTP route")
}

// TestSSLPassthroughRedirectAuthRedirectsPlainHTTP verifies that the SSL redirect
// still takes precedence over the auth annotations on an ssl-passthrough host.
// Both controllers answer the redirect before evaluating credentials, nginx
// returning it from the rewrite phase, which runs before the access phase where
// auth_basic lives.
func (s *SSLPassthroughSuite) TestSSLPassthroughRedirectAuthRedirectsPlainHTTP() {
	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughRedirectAuthTraefikHost, http.MethodGet, "/", nil, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughRedirectAuthNginxHost, http.MethodGet, "/", nil, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusPermanentRedirect, traefikResp.StatusCode,
		"the SSL redirect is evaluated before the auth annotations")
}

// TestSSLPassthroughRedirectAuthBypassedByXForwardedProto covers the path that
// force-ssl-redirect leaves open: a request carrying X-Forwarded-Proto: https is
// not redirected and reaches the backend, so the auth annotations must apply to
// it. A Traefik release where the passthrough HTTP router carries no middleware
// proxies the request unauthenticated instead.
func (s *SSLPassthroughSuite) TestSSLPassthroughRedirectAuthBypassedByXForwardedProto() {
	headers := map[string]string{"X-Forwarded-Proto": "https"}

	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughRedirectAuthTraefikHost, http.MethodGet, "/", headers, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughRedirectAuthNginxHost, http.MethodGet, "/", headers, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusUnauthorized, traefikResp.StatusCode,
		"bypassing the SSL redirect must not bypass the auth annotations")
}

// TestSSLPassthroughRedirectAuthWithCredentials verifies that the bypassed path
// reaches the backend once the credentials are valid, backend-protocol HTTPS
// making the backend answer the request.
func (s *SSLPassthroughSuite) TestSSLPassthroughRedirectAuthWithCredentials() {
	headers := basicAuthHeader(sslPassthroughAuthUser, sslPassthroughAuthPass)
	headers["X-Forwarded-Proto"] = "https"

	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughRedirectAuthTraefikHost, http.MethodGet, "/", headers, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughRedirectAuthNginxHost, http.MethodGet, "/", headers, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"valid credentials reach the backend on the bypassed path")
	assert.Contains(s.T(), traefikResp.Body, "passthrough-backend-ok",
		"traefik: response body should come from the passthrough backend")
}

// TestSSLPassthroughRedirectBypassedByXForwardedProto verifies the behavior when
// X-Forwarded-Proto: https is set on a plain HTTP request to an ssl-passthrough
// host with force-ssl-redirect (LB-terminated TLS scenario).
func (s *SSLPassthroughSuite) TestSSLPassthroughRedirectBypassedByXForwardedProto() {
	headers := map[string]string{"X-Forwarded-Proto": "https"}

	traefikResp := s.traefik.MakeRequest(s.T(), sslPassthroughCertTraefikHost, http.MethodGet, "/", headers, 10, 2*time.Second)
	nginxResp := s.nginx.MakeRequest(s.T(), sslPassthroughCertNginxHost, http.MethodGet, "/", headers, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	// Both controllers skip the redirect (X-Forwarded-Proto: https with
	// use-forwarded-headers: true) and proxy the request to the backend over
	// HTTPS (backend-protocol: HTTPS).
	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"X-Forwarded-Proto https bypasses the redirect and reaches the backend")
	assert.Contains(s.T(), traefikResp.Body, "passthrough-backend-ok",
		"traefik: response body should come from the passthrough backend")
}

// TestSSLPassthroughWithDefaultBackend verifies that declaring spec.defaultBackend
// on an ssl-passthrough Ingress does not make the controller terminate TLS for
// the host. A Traefik release creating an HTTPS router for the per-host default
// backend serves its own certificate there, that router taking precedence over
// the passthrough TCP router.
func (s *SSLPassthroughSuite) TestSSLPassthroughWithDefaultBackend() {
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughDefaultBackendTraefikHost, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughDefaultBackendNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), passthroughBackendCN, traefikCN,
		"traefik: TLS certificate CN should be from the backend (passthrough)")
	assert.Equal(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS certificate CN should be from the backend (passthrough)")

	assert.Equal(s.T(), nginxResp.StatusCode, traefikResp.StatusCode, "status code mismatch")
	assert.Contains(s.T(), traefikResp.Body, "passthrough-backend-ok",
		"traefik: response body should come from the passthrough backend")
	assert.Contains(s.T(), nginxResp.Body, "passthrough-backend-ok",
		"nginx: response body should come from the passthrough backend")
}

// TestSSLPassthroughHostSharedWithPlainIngress verifies that ssl-passthrough
// applies to the whole host when another ingress without the annotation serves
// a path of that host.
// ingress-nginx passes every TLS connection for the host through, the /api path
// of the other ingress included.
func (s *SSLPassthroughSuite) TestSSLPassthroughHostSharedWithPlainIngress() {
	traefikResp, traefikCN := makePassthroughTLSRequestWithPath(s.T(), s.traefikHTTPS, sslPassthroughSharedHostTraefikHost, "/api", 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequestWithPath(s.T(), s.nginxHTTPS, sslPassthroughSharedHostNginxHost, "/api", 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS certificate CN should be from the backend (passthrough)")

	// TODO: pass the connection through like ingress-nginx.
	// ssl-passthrough applies only to the Ingress carrying the annotation, not to the whole host like ingress-nginx.
	// Traefik terminates TLS and serves /api from the backend of the Ingress without the annotation.
	assert.Equal(s.T(), traefikDefaultCertCN, traefikCN,
		"traefik: TLS is terminated by Traefik")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"traefik: /api is served by the Ingress without the annotation")
	assert.Contains(s.T(), traefikResp.Body, `"url":"/api"`,
		"traefik: response body should come from the backend of the Ingress without the annotation")
}

// TestSSLPassthroughRootPathFromPlainIngress verifies the passthrough backend
// when the ssl-passthrough ingress has no root path, the root path of the host
// being declared by another ingress without the annotation.
// ingress-nginx passes the connection through to the backend of that root path.
func (s *SSLPassthroughSuite) TestSSLPassthroughRootPathFromPlainIngress() {
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughForeignRootTraefikHost, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughForeignRootNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS certificate CN should be from the backend (passthrough)")
	assert.Equal(s.T(), http.StatusOK, nginxResp.StatusCode,
		"nginx: the passthrough backend answers the request")

	// TODO: pass the connection through like ingress-nginx.
	// ssl-passthrough applies only to the Ingress carrying the annotation, not to the whole host like ingress-nginx.
	// Traefik terminates TLS and proxies the request in plain HTTP to the TLS backend of the root path, which rejects it with a 400.
	assert.Equal(s.T(), traefikDefaultCertCN, traefikCN,
		"traefik: TLS is terminated by Traefik")
	assert.Equal(s.T(), http.StatusBadRequest, traefikResp.StatusCode,
		"traefik: plain HTTP proxied to the TLS backend is rejected by the backend")
}

// TestSSLPassthroughServerAlias verifies that ssl-passthrough does not apply to
// the server-alias of the host.
// ingress-nginx matches the SNI against the host only, so it terminates TLS for
// the alias and proxies the request in plain HTTP to the TLS backend, which
// rejects it with a 400.
func (s *SSLPassthroughSuite) TestSSLPassthroughServerAlias() {
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughAliasTraefikName, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughAliasNginxName, 10, 2*time.Second)

	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")
	assert.NotEqual(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS should be terminated by the controller for the alias")
	assert.Equal(s.T(), http.StatusBadRequest, nginxResp.StatusCode,
		"nginx: plain HTTP proxied to the TLS backend is rejected by the backend")

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	assert.NotEqual(s.T(), passthroughBackendCN, traefikCN,
		"traefik: TLS should be terminated by the controller for the alias")
	// TODO: proxy the request to the backend of the host like ingress-nginx.
	// ssl-passthrough applies only to the Ingress carrying the annotation, not to the whole host like ingress-nginx.
	// Traefik has no HTTPS router for the alias, and answers 404.
	assert.Equal(s.T(), http.StatusNotFound, traefikResp.StatusCode,
		"traefik: no route serves the alias over HTTPS")
}

// TestSSLPassthroughWildcardHost verifies that ssl-passthrough does not apply to
// a wildcard host.
// ingress-nginx matches the SNI against the exact host of the server, which
// never equals a wildcard, so it terminates TLS and proxies the request in plain
// HTTP to the TLS backend, which rejects it with a 400.
func (s *SSLPassthroughSuite) TestSSLPassthroughWildcardHost() {
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, "foo."+sslPassthroughWildcardTraefikHost, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, "foo."+sslPassthroughWildcardNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.NotEqual(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS should be terminated by the controller for a wildcard host")

	// TODO: terminate TLS for a wildcard host, as ingress-nginx never passes a wildcard host through.
	// Traefik passes the connection through to the backend.
	assert.Equal(s.T(), passthroughBackendCN, traefikCN,
		"traefik: TLS certificate CN is from the backend (passthrough)")
	assert.Equal(s.T(), http.StatusOK, traefikResp.StatusCode,
		"traefik: the passthrough backend answers the request")
	assert.Contains(s.T(), traefikResp.Body, "passthrough-backend-ok",
		"traefik: response body comes from the passthrough backend")
}

// This test reproduces a setup with these annotations.
// The TLS cert should be the backend's one, not the ingress controller's one.
//
// "nginx.ingress.kubernetes.io/ssl-passthrough":    "true",
// "nginx.ingress.kubernetes.io/force-ssl-redirect": "true",
// "nginx.ingress.kubernetes.io/backend-protocol":   "HTTPS",
func (s *SSLPassthroughSuite) TestSSLPassthroughCertificateWithAnnotations() {
	// The key assertion: the TLS certificate CN should be from the backend,
	// not the ingress controller. This proves the TLS was NOT terminated by the controller.
	traefikResp, traefikCN := makePassthroughTLSRequest(s.T(), s.traefikHTTPS, sslPassthroughCertTraefikHost, 10, 2*time.Second)
	nginxResp, nginxCN := makePassthroughTLSRequest(s.T(), s.nginxHTTPS, sslPassthroughCertNginxHost, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), passthroughBackendCN, traefikCN,
		"traefik: TLS certificate CN should be from the backend (passthrough)")
	assert.Equal(s.T(), passthroughBackendCN, nginxCN,
		"nginx: TLS certificate CN should be from the backend (passthrough)")

	traefikResp = s.traefik.MakeRequest(s.T(), sslPassthroughCertTraefikHost, http.MethodGet, "/", nil, 10, 2*time.Second)
	nginxResp = s.nginx.MakeRequest(s.T(), sslPassthroughCertNginxHost, http.MethodGet, "/", nil, 10, 2*time.Second)

	require.NotNil(s.T(), traefikResp, "traefik response should not be nil")
	require.NotNil(s.T(), nginxResp, "nginx response should not be nil")

	assert.Equal(s.T(), http.StatusPermanentRedirect, traefikResp.StatusCode, "traefik: should be redirected to HTTPS URL")
	assert.Equal(s.T(), http.StatusPermanentRedirect, nginxResp.StatusCode, "nginx: should be redirected to HTTPS URL")
}
