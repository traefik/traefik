package tls

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/tls/generate"
	"github.com/traefik/traefik/v3/pkg/types"
	"golang.org/x/crypto/ocsp"
)

// LocalhostCert is a PEM-encoded TLS cert with SAN IPs
// "127.0.0.1" and "[::1]", expiring at Jan 29 16:00:00 2084 GMT.
// generated from src/crypto/tls:
// go run generate_cert.go  --rsa-bits 1024 --host 127.0.0.1,::1,example.com --ca --start-date "Jan 1 00:00:00 1970" --duration=1000000h
var (
	localhostCert = types.FileOrContent(`-----BEGIN CERTIFICATE-----
MIIDOTCCAiGgAwIBAgIQSRJrEpBGFc7tNb1fb5pKFzANBgkqhkiG9w0BAQsFADAS
MRAwDgYDVQQKEwdBY21lIENvMCAXDTcwMDEwMTAwMDAwMFoYDzIwODQwMTI5MTYw
MDAwWjASMRAwDgYDVQQKEwdBY21lIENvMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A
MIIBCgKCAQEA6Gba5tHV1dAKouAaXO3/ebDUU4rvwCUg/CNaJ2PT5xLD4N1Vcb8r
bFSW2HXKq+MPfVdwIKR/1DczEoAGf/JWQTW7EgzlXrCd3rlajEX2D73faWJekD0U
aUgz5vtrTXZ90BQL7WvRICd7FlEZ6FPOcPlumiyNmzUqtwGhO+9ad1W5BqJaRI6P
YfouNkwR6Na4TzSj5BrqUfP0FwDizKSJ0XXmh8g8G9mtwxOSN3Ru1QFc61Xyeluk
POGKBV/q6RBNklTNe0gI8usUMlYyoC7ytppNMW7X2vodAelSu25jgx2anj9fDVZu
h7AXF5+4nJS4AAt0n1lNY7nGSsdZas8PbQIDAQABo4GIMIGFMA4GA1UdDwEB/wQE
AwICpDATBgNVHSUEDDAKBggrBgEFBQcDATAPBgNVHRMBAf8EBTADAQH/MB0GA1Ud
DgQWBBStsdjh3/JCXXYlQryOrL4Sh7BW5TAuBgNVHREEJzAlggtleGFtcGxlLmNv
bYcEfwAAAYcQAAAAAAAAAAAAAAAAAAAAATANBgkqhkiG9w0BAQsFAAOCAQEAxWGI
5NhpF3nwwy/4yB4i/CwwSpLrWUa70NyhvprUBC50PxiXav1TeDzwzLx/o5HyNwsv
cxv3HdkLW59i/0SlJSrNnWdfZ19oTcS+6PtLoVyISgtyN6DpkKpdG1cOkW3Cy2P2
+tK/tKHRP1Y/Ra0RiDpOAmqn0gCOFGz8+lqDIor/T7MTpibL3IxqWfPrvfVRHL3B
grw/ZQTTIVjjh4JBSW3WyWgNo/ikC1lrVxzl4iPUGptxT36Cr7Zk2Bsg0XqwbOvK
5d+NTDREkSnUbie4GeutujmX3Dsx88UiV6UY/4lHJa6I5leHUNOHahRbpbWeOfs/
WkBKOclmOV2xlTVuPw==
-----END CERTIFICATE-----`)

	// LocalhostKey is the private key for localhostCert.
	localhostKey = types.FileOrContent(`-----BEGIN RSA PRIVATE KEY-----
MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSiAgEAAoIBAQDoZtrm0dXV0Aqi
4Bpc7f95sNRTiu/AJSD8I1onY9PnEsPg3VVxvytsVJbYdcqr4w99V3AgpH/UNzMS
gAZ/8lZBNbsSDOVesJ3euVqMRfYPvd9pYl6QPRRpSDPm+2tNdn3QFAvta9EgJ3sW
URnoU85w+W6aLI2bNSq3AaE771p3VbkGolpEjo9h+i42TBHo1rhPNKPkGupR8/QX
AOLMpInRdeaHyDwb2a3DE5I3dG7VAVzrVfJ6W6Q84YoFX+rpEE2SVM17SAjy6xQy
VjKgLvK2mk0xbtfa+h0B6VK7bmODHZqeP18NVm6HsBcXn7iclLgAC3SfWU1jucZK
x1lqzw9tAgMBAAECggEABWzxS1Y2wckblnXY57Z+sl6YdmLV+gxj2r8Qib7g4ZIk
lIlWR1OJNfw7kU4eryib4fc6nOh6O4AWZyYqAK6tqNQSS/eVG0LQTLTTEldHyVJL
dvBe+MsUQOj4nTndZW+QvFzbcm2D8lY5n2nBSxU5ypVoKZ1EqQzytFcLZpTN7d89
EPj0qDyrV4NZlWAwL1AygCwnlwhMQjXEalVF1ylXwU3QzyZ/6MgvF6d3SSUlh+sq
XefuyigXw484cQQgbzopv6niMOmGP3of+yV4JQqUSb3IDmmT68XjGd2Dkxl4iPki
6ZwXf3CCi+c+i/zVEcufgZ3SLf8D99kUGE7v7fZ6AQKBgQD1ZX3RAla9hIhxCf+O
3D+I1j2LMrdjAh0ZKKqwMR4JnHX3mjQI6LwqIctPWTU8wYFECSh9klEclSdCa64s
uI/GNpcqPXejd0cAAdqHEEeG5sHMDt0oFSurL4lyud0GtZvwlzLuwEweuDtvT9cJ
Wfvl86uyO36IW8JdvUprYDctrQKBgQDycZ697qutBieZlGkHpnYWUAeImVA878sJ
w44NuXHvMxBPz+lbJGAg8Cn8fcxNAPqHIraK+kx3po8cZGQywKHUWsxi23ozHoxo
+bGqeQb9U661TnfdDspIXia+xilZt3mm5BPzOUuRqlh4Y9SOBpSWRmEhyw76w4ZP
OPxjWYAgwQKBgA/FehSYxeJgRjSdo+MWnK66tjHgDJE8bYpUZsP0JC4R9DL5oiaA
brd2fI6Y+SbyeNBallObt8LSgzdtnEAbjIH8uDJqyOmknNePRvAvR6mP4xyuR+Bv
m+Lgp0DMWTw5J9CKpydZDItc49T/mJ5tPhdFVd+am0NAQnmr1MCZ6nHxAoGABS3Y
LkaC9FdFUUqSU8+Chkd/YbOkuyiENdkvl6t2e52jo5DVc1T7mLiIrRQi4SI8N9bN
/3oJWCT+uaSLX2ouCtNFunblzWHBrhxnZzTeqVq4SLc8aESAnbslKL4i8/+vYZlN
s8xtiNcSvL+lMsOBORSXzpj/4Ot8WwTkn1qyGgECgYBKNTypzAHeLE6yVadFp3nQ
Ckq9yzvP/ib05rvgbvrne00YeOxqJ9gtTrzgh7koqJyX1L4NwdkEza4ilDWpucn0
xiUZS4SoaJq6ZvcBYS62Yr1t8n09iG47YL8ibgtmH3L+svaotvpVxVK+d7BLevA/
ZboOWVe3icTy64BT3OQhmg==
-----END RSA PRIVATE KEY-----`)
)

func TestTLSInStore(t *testing.T) {
	dynamicConfigs := []*CertAndStores{{
		CertFile: localhostCert,
		KeyFile:  localhostKey,
	}}

	tlsManager := NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, nil, dynamicConfigs)

	certs := tlsManager.GetStore("default").DynamicCerts.Get().(map[string]*CertificateData)
	if len(certs) == 0 {
		t.Fatal("got error: default store must have TLS certificates.")
	}
}

func TestTLSInvalidStore(t *testing.T) {
	dynamicConfigs := []*CertAndStores{{
		CertFile: localhostCert,
		KeyFile:  localhostKey,
	}}

	tlsManager := NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(),
		map[string]Store{
			"default": {
				DefaultCertificate: &Certificate{
					CertFile: "/wrong",
					KeyFile:  "/wrong",
				},
			},
		}, nil, dynamicConfigs)

	certs := tlsManager.GetStore("default").DynamicCerts.Get().(map[string]*CertificateData)
	if len(certs) == 0 {
		t.Fatal("got error: default store must have TLS certificates.")
	}
}

func TestManager_Get(t *testing.T) {
	dynamicConfigs := []*CertAndStores{{
		CertFile: localhostCert,
		KeyFile:  localhostKey,
	}}

	tlsConfigs := map[string]Options{
		"foo":     {MinVersion: "VersionTLS12"},
		"bar":     {MinVersion: "VersionTLS11"},
		"invalid": {CurvePreferences: []string{"42"}},
	}

	testCases := []struct {
		desc               string
		tlsOptionsName     string
		expectedMinVersion uint16
		expectedError      bool
	}{
		{
			desc:               "Get a tls config from a valid name",
			tlsOptionsName:     "foo",
			expectedMinVersion: uint16(tls.VersionTLS12),
		},
		{
			desc:               "Get another tls config from a valid name",
			tlsOptionsName:     "bar",
			expectedMinVersion: uint16(tls.VersionTLS11),
		},
		{
			desc:           "Get a tls config from an invalid name",
			tlsOptionsName: "unknown",
			expectedError:  true,
		},
		{
			desc:           "Get a tls config from unexisting 'default' name",
			tlsOptionsName: "default",
			expectedError:  true,
		},
		{
			desc:           "Get an invalid tls config",
			tlsOptionsName: "invalid",
			expectedError:  true,
		},
	}

	tlsManager := NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, tlsConfigs, dynamicConfigs)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			config, err := tlsManager.Get("default", test.tlsOptionsName)
			if test.expectedError {
				require.Nil(t, config)
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.expectedMinVersion, config.MinVersion)
		})
	}
}

func TestManager_GetCertificateForReverseAddressSNI(t *testing.T) {
	addresses := []struct {
		desc        string
		ip          string
		reverseAddr string
	}{
		{
			desc:        "IPv4",
			ip:          "192.0.2.1",
			reverseAddr: "1.2.0.192.in-addr.arpa",
		},
		{
			desc:        "IPv6",
			ip:          "2001:db8::1",
			reverseAddr: "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa",
		},
	}

	for _, address := range addresses {
		dnsCert := new(tls.Certificate)
		ipCert := new(tls.Certificate)
		acmeCert := new(tls.Certificate)

		testCases := []struct {
			desc                string
			regularCertificates map[string]*CertificateData
			supportedProtos     []string
			expectedCertificate *tls.Certificate
		}{
			{
				desc: "regular TLS selects the exact DNS certificate",
				regularCertificates: map[string]*CertificateData{
					address.reverseAddr: {Certificate: dnsCert},
					address.ip:          {Certificate: ipCert},
				},
				supportedProtos:     []string{"h2", "http/1.1"},
				expectedCertificate: dnsCert,
			},
			{
				desc: "regular TLS does not match an IP certificate",
				regularCertificates: map[string]*CertificateData{
					address.ip: {Certificate: ipCert},
				},
				supportedProtos:     []string{"h2", "http/1.1"},
				expectedCertificate: nil,
			},
			{
				desc: "ACME selects the IP challenge certificate from its own store",
				regularCertificates: map[string]*CertificateData{
					address.ip: {Certificate: ipCert},
				},
				supportedProtos:     []string{tlsalpn01.ACMETLS1Protocol},
				expectedCertificate: acmeCert,
			},
		}

		for _, test := range testCases {
			t.Run(address.desc+"/"+test.desc, func(t *testing.T) {
				t.Parallel()

				defaultStore := NewCertificateStore(nil)
				defaultStore.DynamicCerts.Set(test.regularCertificates)

				acmeStore := NewCertificateStore(nil)
				acmeStore.DynamicCerts.Set(map[string]*CertificateData{
					address.ip: {Certificate: acmeCert},
				})
				acmeStore.matchIPReverseAddress = true

				tlsManager := NewManager(nil)
				tlsOption := DefaultTLSOptions
				tlsOption.SniStrict = true
				tlsManager.configs[DefaultTLSConfigName] = tlsOption
				tlsManager.stores = map[string]*CertificateStore{
					DefaultTLSStoreName:        defaultStore,
					tlsalpn01.ACMETLS1Protocol: acmeStore,
				}

				config, err := tlsManager.Get(DefaultTLSStoreName, DefaultTLSConfigName)
				require.NoError(t, err)

				certificate, err := config.GetCertificate(&tls.ClientHelloInfo{
					ServerName:      address.reverseAddr,
					SupportedProtos: test.supportedProtos,
				})
				require.NoError(t, err)
				if test.expectedCertificate == nil {
					assert.Nil(t, certificate)
				} else {
					assert.Same(t, test.expectedCertificate, certificate)
				}
			})
		}
	}
}

func TestManager_ACMEChallengeCertificateLifecycle(t *testing.T) {
	testCases := []struct {
		desc        string
		ip          string
		reverseAddr string
	}{
		{
			desc:        "IPv4",
			ip:          "192.0.2.1",
			reverseAddr: "1.2.0.192.in-addr.arpa",
		},
		{
			desc:        "IPv6",
			ip:          "2001:db8::1",
			reverseAddr: "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			dnsCertPEM, dnsKeyPEM, err := generate.KeyPair(test.reverseAddr, time.Time{})
			require.NoError(t, err)
			dnsCert, err := tls.X509KeyPair(dnsCertPEM, dnsKeyPEM)
			require.NoError(t, err)

			acmeCertPEM, acmeKeyPEM, err := tlsalpn01.ChallengeBlocks(test.ip, "keyAuth")
			require.NoError(t, err)
			acmeCert, err := tls.X509KeyPair(acmeCertPEM, acmeKeyPEM)
			require.NoError(t, err)

			type certificateSelection struct {
				protocol            string
				expectedCertificate *tls.Certificate
			}

			orders := []struct {
				desc  string
				steps []certificateSelection
			}{
				{
					desc: "regular TLS first",
					steps: []certificateSelection{
						{
							protocol:            "h2",
							expectedCertificate: &dnsCert,
						},
						{
							protocol:            tlsalpn01.ACMETLS1Protocol,
							expectedCertificate: &acmeCert,
						},
						{
							protocol:            "h2",
							expectedCertificate: &dnsCert,
						},
					},
				},
				{
					desc: "ACME first",
					steps: []certificateSelection{
						{
							protocol:            tlsalpn01.ACMETLS1Protocol,
							expectedCertificate: &acmeCert,
						},
						{
							protocol:            "h2",
							expectedCertificate: &dnsCert,
						},
						{
							protocol:            tlsalpn01.ACMETLS1Protocol,
							expectedCertificate: &acmeCert,
						},
					},
				},
			}

			for _, order := range orders {
				t.Run(order.desc, func(t *testing.T) {
					stores := map[string]Store{
						DefaultTLSStoreName: {
							DefaultCertificate: &Certificate{CertFile: localhostCert, KeyFile: localhostKey},
						},
					}
					tlsOption := DefaultTLSOptions
					tlsOption.SniStrict = true
					configs := map[string]Options{DefaultTLSConfigName: tlsOption}
					dnsCertConfig := &CertAndStores{
						Certificate: Certificate{CertFile: types.FileOrContent(dnsCertPEM), KeyFile: types.FileOrContent(dnsKeyPEM)},
						Stores:      []string{DefaultTLSStoreName},
					}
					acmeCertConfig := &CertAndStores{
						Certificate: Certificate{CertFile: types.FileOrContent(acmeCertPEM), KeyFile: types.FileOrContent(acmeKeyPEM)},
						Stores:      []string{tlsalpn01.ACMETLS1Protocol},
					}
					tlsManager := NewManager(nil)
					tlsManager.UpdateConfigs(t.Context(), stores, configs, []*CertAndStores{dnsCertConfig, acmeCertConfig})
					config, err := tlsManager.Get(DefaultTLSStoreName, DefaultTLSConfigName)
					require.NoError(t, err)

					for i, step := range order.steps {
						certificate, err := config.GetCertificate(&tls.ClientHelloInfo{
							ServerName:      test.reverseAddr,
							SupportedProtos: []string{step.protocol},
						})
						require.NoError(t, err)
						require.NotNil(t, certificate)

						assert.Equal(t, step.expectedCertificate.Certificate, certificate.Certificate, "step %d (%s)", i+1, step.protocol)
					}

					// New connections use the TLS configuration rebuilt after the challenge is removed.
					tlsManager.UpdateConfigs(t.Context(), stores, configs, []*CertAndStores{dnsCertConfig})
					config, err = tlsManager.Get(DefaultTLSStoreName, DefaultTLSConfigName)
					require.NoError(t, err)

					certificate, err := config.GetCertificate(&tls.ClientHelloInfo{
						ServerName:      test.reverseAddr,
						SupportedProtos: []string{tlsalpn01.ACMETLS1Protocol},
					})
					require.NoError(t, err)
					assert.Nil(t, certificate)

					certificate, err = config.GetCertificate(&tls.ClientHelloInfo{
						ServerName:      test.reverseAddr,
						SupportedProtos: []string{"h2"},
					})
					require.NoError(t, err)
					require.NotNil(t, certificate)
					assert.Equal(t, dnsCert.Certificate, certificate.Certificate)
				})
			}
		})
	}
}

func TestClientAuth(t *testing.T) {
	tlsConfigs := map[string]Options{
		"eca": {
			ClientAuth: ClientAuth{},
		},
		"ecat": {
			ClientAuth: ClientAuth{ClientAuthType: ""},
		},
		"ncc": {
			ClientAuth: ClientAuth{ClientAuthType: "NoClientCert"},
		},
		"rcc": {
			ClientAuth: ClientAuth{ClientAuthType: "RequestClientCert"},
		},
		"racc": {
			ClientAuth: ClientAuth{ClientAuthType: "RequireAnyClientCert"},
		},
		"vccig": {
			ClientAuth: ClientAuth{
				CAFiles:        []types.FileOrContent{localhostCert},
				ClientAuthType: "VerifyClientCertIfGiven",
			},
		},
		"vccigwca": {
			ClientAuth: ClientAuth{ClientAuthType: "VerifyClientCertIfGiven"},
		},
		"ravcc": {
			ClientAuth: ClientAuth{ClientAuthType: "RequireAndVerifyClientCert"},
		},
		"ravccwca": {
			ClientAuth: ClientAuth{
				CAFiles:        []types.FileOrContent{localhostCert},
				ClientAuthType: "RequireAndVerifyClientCert",
			},
		},
		"ravccwbca": {
			ClientAuth: ClientAuth{
				CAFiles:        []types.FileOrContent{"Bad content"},
				ClientAuthType: "RequireAndVerifyClientCert",
			},
		},
		"ucat": {
			ClientAuth: ClientAuth{ClientAuthType: "Unknown"},
		},
		"cadir": {
			ClientAuth: ClientAuth{
				// A path that exists but cannot be read as a file.
				CAFiles: []types.FileOrContent{types.FileOrContent(t.TempDir())},
			},
		},
	}

	block, _ := pem.Decode([]byte(localhostCert))
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	testCases := []struct {
		desc               string
		tlsOptionsName     string
		expectedClientAuth tls.ClientAuthType
		expectedRawSubject []byte
		expectedError      bool
	}{
		{
			desc:               "Empty ClientAuth option should get a tls.NoClientCert (default value)",
			tlsOptionsName:     "eca",
			expectedClientAuth: tls.NoClientCert,
		},
		{
			desc:               "Empty ClientAuthType option should get a tls.NoClientCert (default value)",
			tlsOptionsName:     "ecat",
			expectedClientAuth: tls.NoClientCert,
		},
		{
			desc:               "NoClientCert option should get a tls.NoClientCert as ClientAuthType",
			tlsOptionsName:     "ncc",
			expectedClientAuth: tls.NoClientCert,
		},
		{
			desc:               "RequestClientCert option should get a tls.RequestClientCert as ClientAuthType",
			tlsOptionsName:     "rcc",
			expectedClientAuth: tls.RequestClientCert,
		},
		{
			desc:               "RequireAnyClientCert option should get a tls.RequireAnyClientCert as ClientAuthType",
			tlsOptionsName:     "racc",
			expectedClientAuth: tls.RequireAnyClientCert,
		},
		{
			desc:               "VerifyClientCertIfGiven option should get a tls.VerifyClientCertIfGiven as ClientAuthType",
			tlsOptionsName:     "vccig",
			expectedClientAuth: tls.VerifyClientCertIfGiven,
		},
		{
			desc:               "VerifyClientCertIfGiven option without CAFiles yields a default ClientAuthType (NoClientCert)",
			tlsOptionsName:     "vccigwca",
			expectedClientAuth: tls.NoClientCert,
			expectedError:      true,
		},
		{
			desc:               "RequireAndVerifyClientCert option without CAFiles yields a default ClientAuthType (NoClientCert)",
			tlsOptionsName:     "ravcc",
			expectedClientAuth: tls.NoClientCert,
			expectedError:      true,
		},
		{
			desc:               "RequireAndVerifyClientCert option should get a tls.RequireAndVerifyClientCert as ClientAuthType with CA files",
			tlsOptionsName:     "ravccwca",
			expectedClientAuth: tls.RequireAndVerifyClientCert,
			expectedRawSubject: cert.RawSubject,
		},
		{
			desc:               "Unknown option yields a default ClientAuthType (NoClientCert)",
			tlsOptionsName:     "ucat",
			expectedClientAuth: tls.NoClientCert,
			expectedError:      true,
		},
		{
			desc:               "Bad CA certificate content yields a default ClientAuthType (NoClientCert)",
			tlsOptionsName:     "ravccwbca",
			expectedClientAuth: tls.NoClientCert,
			expectedError:      true,
		},
		{
			desc:           "Unreadable CA file without ClientAuthType yields an error",
			tlsOptionsName: "cadir",
			expectedError:  true,
		},
	}

	tlsManager := NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, tlsConfigs, nil)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			config, err := tlsManager.Get("default", test.tlsOptionsName)

			if test.expectedError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)

			if test.expectedRawSubject != nil {
				subjects := config.ClientCAs.Subjects()
				assert.Len(t, subjects, 1)
				assert.Equal(t, test.expectedRawSubject, subjects[0])
			}

			assert.Equal(t, test.expectedClientAuth, config.ClientAuth)
		})
	}
}

func TestManager_UpdateConfigs_OCSPConfig(t *testing.T) {
	leafCert, err := tls.X509KeyPair([]byte(certWithOCSPServer), []byte(certKey))
	require.NoError(t, err)

	issuerCert, err := tls.X509KeyPair([]byte(caCert), []byte(caKey))
	require.NoError(t, err)

	thisUpdate, err := time.Parse("2006-01-02", "2025-01-01")
	require.NoError(t, err)
	nextUpdate, err := time.Parse("2006-01-02", "2025-01-02")
	require.NoError(t, err)

	ocspResponseTmpl := ocsp.Response{
		SerialNumber:    leafCert.Leaf.SerialNumber,
		TBSResponseData: []byte("foo"),
		ThisUpdate:      thisUpdate,
		NextUpdate:      nextUpdate,
	}

	ocspResponse, err := ocsp.CreateResponse(leafCert.Leaf, leafCert.Leaf, ocspResponseTmpl, issuerCert.PrivateKey.(crypto.Signer))
	require.NoError(t, err)

	responderCall := make(chan struct{})

	handler := func(rw http.ResponseWriter, req *http.Request) {
		ct := req.Header.Get("Content-Type")
		assert.Equal(t, "application/ocsp-request", ct)

		reqBytes, err := io.ReadAll(req.Body)
		require.NoError(t, err)

		_, err = ocsp.ParseRequest(reqBytes)
		require.NoError(t, err)

		rw.Header().Set("Content-Type", "application/ocsp-response")

		_, err = rw.Write(ocspResponse)
		require.NoError(t, err)

		responderCall <- struct{}{}
	}

	responder := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(responder.Close)

	testContext, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	tlsManager := NewManager(&OCSPConfig{
		ResponderOverrides: map[string]string{
			"ocsp.example.com": responder.URL,
		},
	})

	go tlsManager.Run(testContext)

	tlsManager.ocspStapler.cache.Set("existing", &ocspEntry{
		leaf:       leafCert.Leaf,
		issuer:     issuerCert.Leaf,
		staple:     []byte("foo"),
		nextUpdate: time.Now().Add(time.Hour),
	}, cache.NoExpiration)
	tlsManager.ocspStapler.cache.Set("existingWithTTL", &ocspEntry{
		leaf:       leafCert.Leaf,
		issuer:     issuerCert.Leaf,
		staple:     []byte("foo"),
		nextUpdate: time.Now().Add(time.Hour),
	}, 2*defaultCacheDuration)

	tlsManager.UpdateConfigs(testContext, nil, nil, []*CertAndStores{
		{
			CertFile: certWithOCSPServer,
			KeyFile:  certKey,
		},
	})

	// Asserting that UpdateConfigs resets the expiration for existing entries.
	_, expiration, ok := tlsManager.ocspStapler.cache.GetWithExpiration("existing")
	require.True(t, ok)
	assert.Greater(t, expiration, time.Now())
	// But not for entries with TTL already set.
	_, expiration, ok = tlsManager.ocspStapler.cache.GetWithExpiration("existingWithTTL")
	require.True(t, ok)
	assert.Greater(t, expiration, time.Now().Add(defaultCacheDuration))

	select {
	case <-responderCall:
	case <-time.After(3 * time.Second):
		t.Fatal("Timeout waiting for OCSP responder call")
	}

	assert.Len(t, tlsManager.ocspStapler.cache.Items(), 3)

	certHash := hashRawCert(leafCert.Leaf.Raw)
	_, ok = tlsManager.ocspStapler.cache.Get(certHash)
	require.True(t, ok)
}

func TestManager_Get_DefaultValues(t *testing.T) {
	tlsManager := NewManager(nil)

	// Ensures we won't break things for Traefik users when updating Go
	config, _ := tlsManager.Get("default", "default")
	assert.Equal(t, uint16(tls.VersionTLS12), config.MinVersion)
	assert.Equal(t, []string{"h2", "http/1.1", "acme-tls/1"}, config.NextProtos)
	assert.False(t, config.SessionTicketsDisabled)
	assert.Equal(t, []uint16{
		tls.TLS_AES_128_GCM_SHA256,
		tls.TLS_AES_256_GCM_SHA384,
		tls.TLS_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	}, config.CipherSuites)
}

func TestIsPostQuantumOnly(t *testing.T) {
	testCases := []struct {
		desc       string
		minVersion string
		curves     []string
		want       bool
	}{
		{
			desc: "defaults",
		},
		{
			desc:       "TLS 1.3 without curves",
			minVersion: "VersionTLS13",
		},
		{
			desc:       "TLS 1.3 with classical curves",
			minVersion: "VersionTLS13",
			curves:     []string{"CurveP521", "x25519"},
		},
		{
			desc:       "TLS 1.3 with post-quantum and classical curves",
			minVersion: "VersionTLS13",
			curves:     []string{"X25519MLKEM768", "X25519"},
		},
		{
			desc:       "TLS 1.3 with an unknown curve",
			minVersion: "VersionTLS13",
			curves:     []string{"X25519MLKEM768", "foobar"},
		},
		{
			desc:   "post-quantum curves without minimum version",
			curves: []string{"X25519MLKEM768"},
		},
		{
			desc:       "post-quantum curves with TLS 1.2",
			minVersion: "VersionTLS12",
			curves:     []string{"X25519MLKEM768"},
		},
		{
			desc:       "post-quantum curves with an unknown minimum version",
			minVersion: "foobar",
			curves:     []string{"X25519MLKEM768"},
		},
		{
			desc:       "TLS 1.3 with all the post-quantum curves",
			minVersion: "VersionTLS13",
			curves:     []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024", "MLKEM1024"},
			want:       true,
		},
		{
			desc:       "TLS 1.3 with a post-quantum curve RFC name",
			minVersion: "VersionTLS13",
			curves:     []string{"secp256r1mlkem768"},
			want:       true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, IsPostQuantumOnly(test.minVersion, test.curves))
		})
	}
}

func TestManager_Get_PostQuantumCurvePreferences(t *testing.T) {
	dynamicConfigs := []*CertAndStores{{
		CertFile: localhostCert,
		KeyFile:  localhostKey,
	}}

	testCases := []struct {
		desc     string
		curve    string
		expected tls.CurveID
	}{
		{desc: "X25519MLKEM768", curve: "X25519MLKEM768", expected: tls.X25519MLKEM768},
		{desc: "SecP256r1MLKEM768", curve: "SecP256r1MLKEM768", expected: tls.SecP256r1MLKEM768},
		{desc: "SecP384r1MLKEM1024", curve: "SecP384r1MLKEM1024", expected: tls.SecP384r1MLKEM1024},
		{desc: "MLKEM1024", curve: "MLKEM1024", expected: tls.MLKEM1024},
		{desc: "mlkem1024", curve: "mlkem1024", expected: tls.MLKEM1024},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			tlsManager := NewManager(nil)
			tlsManager.UpdateConfigs(t.Context(), nil, map[string]Options{
				"default": {
					MinVersion:       "VersionTLS13",
					CurvePreferences: []string{test.curve},
				},
			}, dynamicConfigs)

			serverConfig, err := tlsManager.Get("default", "default")
			require.NoError(t, err)
			assert.Equal(t, []tls.CurveID{test.expected}, serverConfig.CurvePreferences)

			// A real handshake: a client that offers only this key exchange must agree on it.
			roots := x509.NewCertPool()
			require.True(t, roots.AppendCertsFromPEM([]byte(localhostCert)))

			clientConn, serverConn := net.Pipe()
			t.Cleanup(func() {
				_ = clientConn.Close()
				_ = serverConn.Close()
			})

			serverErr := make(chan error, 1)
			go func() {
				serverErr <- tls.Server(serverConn, serverConfig).HandshakeContext(t.Context())
			}()

			client := tls.Client(clientConn, &tls.Config{
				ServerName:       "example.com",
				RootCAs:          roots,
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{test.expected},
			})
			require.NoError(t, client.HandshakeContext(t.Context()))
			require.NoError(t, <-serverErr)
			assert.Equal(t, test.expected, client.ConnectionState().CurveID)
		})
	}
}

func TestManager_Get_CertificateKeyTypes(t *testing.T) {
	testCases := []struct {
		desc             string
		generateKey      func() (crypto.Signer, error)
		expectedTLS12Err string
	}{
		{
			desc:        "RSA",
			generateKey: func() (crypto.Signer, error) { return rsa.GenerateKey(rand.Reader, 2048) },
		},
		{
			desc:        "ECDSA",
			generateKey: func() (crypto.Signer, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) },
		},
		{
			desc: "Ed25519",
			generateKey: func() (crypto.Signer, error) {
				_, key, err := ed25519.GenerateKey(rand.Reader)
				return key, err
			},
		},
		{
			desc:             "ML-DSA-44",
			generateKey:      func() (crypto.Signer, error) { return mldsa.GenerateKey(mldsa.MLDSA44()) },
			expectedTLS12Err: "tls: ML-DSA certificates require TLS 1.3",
		},
		{
			desc:             "ML-DSA-65",
			generateKey:      func() (crypto.Signer, error) { return mldsa.GenerateKey(mldsa.MLDSA65()) },
			expectedTLS12Err: "tls: ML-DSA certificates require TLS 1.3",
		},
		{
			desc:             "ML-DSA-87",
			generateKey:      func() (crypto.Signer, error) { return mldsa.GenerateKey(mldsa.MLDSA87()) },
			expectedTLS12Err: "tls: ML-DSA certificates require TLS 1.3",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			caCert, caKey := generateCertificate(t, test.generateKey, &x509.Certificate{
				SerialNumber:          big.NewInt(1),
				Subject:               pkix.Name{CommonName: "ca"},
				NotBefore:             time.Now(),
				NotAfter:              time.Now().Add(time.Hour),
				KeyUsage:              x509.KeyUsageCertSign,
				BasicConstraintsValid: true,
				IsCA:                  true,
			}, nil, nil)
			serverCert, serverKey := generateCertificate(t, test.generateKey, &x509.Certificate{
				SerialNumber: big.NewInt(2),
				DNSNames:     []string{"example.com"},
				NotBefore:    time.Now(),
				NotAfter:     time.Now().Add(time.Hour),
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}, caCert, caKey)
			clientCert, clientKey := generateCertificate(t, test.generateKey, &x509.Certificate{
				SerialNumber: big.NewInt(3),
				Subject:      pkix.Name{CommonName: "client"},
				NotBefore:    time.Now(),
				NotAfter:     time.Now().Add(time.Hour),
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}, caCert, caKey)

			serverKeyDER, err := x509.MarshalPKCS8PrivateKey(serverKey)
			require.NoError(t, err)

			caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw})

			tlsManager := NewManager(nil)
			tlsManager.UpdateConfigs(t.Context(), nil, map[string]Options{
				"default": {
					ClientAuth: ClientAuth{
						CAFiles:        []types.FileOrContent{types.FileOrContent(caPEM)},
						ClientAuthType: "RequireAndVerifyClientCert",
					},
				},
			}, []*CertAndStores{{
				CertFile: types.FileOrContent(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCert.Raw})),
				KeyFile:  types.FileOrContent(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: serverKeyDER})),
			}})

			serverConfig, err := tlsManager.Get("default", "default")
			require.NoError(t, err)

			roots := x509.NewCertPool()
			roots.AddCert(caCert)

			for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
				t.Run(tls.VersionName(version), func(t *testing.T) {
					clientConn, serverConn := net.Pipe()
					t.Cleanup(func() {
						_ = clientConn.Close()
						_ = serverConn.Close()
					})

					server := tls.Server(serverConn, serverConfig)
					serverErr := make(chan error, 1)
					go func() {
						serverErr <- server.HandshakeContext(t.Context())
					}()

					client := tls.Client(clientConn, &tls.Config{
						ServerName:   "example.com",
						RootCAs:      roots,
						Certificates: []tls.Certificate{{Certificate: [][]byte{clientCert.Raw}, PrivateKey: clientKey}},
						MinVersion:   version,
						MaxVersion:   version,
					})
					err := client.HandshakeContext(t.Context())

					if version == tls.VersionTLS12 && test.expectedTLS12Err != "" {
						assert.ErrorContains(t, err, "tls: internal error")
						_ = clientConn.Close()
						assert.ErrorContains(t, <-serverErr, test.expectedTLS12Err)
						return
					}

					require.NoError(t, err)
					require.NoError(t, <-serverErr)
					assert.Equal(t, serverCert.Raw, client.ConnectionState().PeerCertificates[0].Raw)
					assert.Equal(t, clientCert.Raw, server.ConnectionState().PeerCertificates[0].Raw)
				})
			}
		})
	}
}

// generateCertificate generates a key and a certificate for it, signed by parent, or self-signed when parent is nil.
func generateCertificate(t *testing.T, generateKey func() (crypto.Signer, error), template, parent *x509.Certificate, parentKey crypto.Signer) (*x509.Certificate, crypto.Signer) {
	t.Helper()

	key, err := generateKey()
	require.NoError(t, err)

	if parent == nil {
		parent, parentKey = template, key
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), parentKey)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(certDER)
	require.NoError(t, err)

	return cert, key
}
