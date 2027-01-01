package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/server/service/kerberos"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
)

// localhostCert is a PEM-encoded TLS cert
// for host example.com, www.example.com
// expiring at Jan 29 16:00:00 2084 GMT.
// go run $GOROOT/src/crypto/tls/generate_cert.go  --rsa-bits 1024 --host example.com,www.example.com --ca --start-date "Jan 1 00:00:00 1970" --duration=1000000h
var localhostCert = []byte(`-----BEGIN CERTIFICATE-----
MIICDDCCAXWgAwIBAgIQH20JmcOlcRWHNuf62SYwszANBgkqhkiG9w0BAQsFADAS
MRAwDgYDVQQKEwdBY21lIENvMCAXDTcwMDEwMTAwMDAwMFoYDzIwODQwMTI5MTYw
MDAwWjASMRAwDgYDVQQKEwdBY21lIENvMIGfMA0GCSqGSIb3DQEBAQUAA4GNADCB
iQKBgQC0qINy3F4oq6viDnlpDDE5J08iSRGggg6EylJKBKZfphEG2ufgK78Dufl3
+7b0LlEY2AeZHwviHODqC9a6ihj1ZYQk0/djAh+OeOhFEWu+9T/VP8gVFarFqT8D
Opy+hrG7YJivUIzwb4fmJQRI7FajzsnGyM6LiXLU+0qzb7ZO/QIDAQABo2EwXzAO
BgNVHQ8BAf8EBAMCAqQwEwYDVR0lBAwwCgYIKwYBBQUHAwEwDwYDVR0TAQH/BAUw
AwEB/zAnBgNVHREEIDAeggtleGFtcGxlLmNvbYIPd3d3LmV4YW1wbGUuY29tMA0G
CSqGSIb3DQEBCwUAA4GBAB+eluoQYzyyMfeEEAOtlldevx5MtDENT05NB0WI+91R
we7mX8lv763u0XuCWPxbHszhclI6FFjoQef0Z1NYLRm8ZRq58QqWDFZ3E6wdDK+B
+OWvkW+hRavo6R9LzIZPfbv8yBo4M9PK/DXw8hLqH7VkkI+Gh793iH7Ugd4A7wvT
-----END CERTIFICATE-----`)

// localhostKey is the private key for localhostCert.
var localhostKey = []byte(`-----BEGIN PRIVATE KEY-----
MIICdwIBADANBgkqhkiG9w0BAQEFAASCAmEwggJdAgEAAoGBALSog3LcXiirq+IO
eWkMMTknTyJJEaCCDoTKUkoEpl+mEQba5+ArvwO5+Xf7tvQuURjYB5kfC+Ic4OoL
1rqKGPVlhCTT92MCH4546EURa771P9U/yBUVqsWpPwM6nL6GsbtgmK9QjPBvh+Yl
BEjsVqPOycbIzouJctT7SrNvtk79AgMBAAECgYB1wMT1MBgbkFIXpXGTfAP1id61
rUTVBxCpkypx3ngHLjo46qRq5Hi72BN4FlTY8fugIudI8giP2FztkMvkiLDc4m0p
Gn+QMJzjlBjjTuNLvLy4aSmNRLIC3mtbx9PdU71DQswEpJHFj/vmsxbuSrG1I1YE
r1reuSo2ow6fOAjXLQJBANpz+RkOiPSPuvl+gi1sp2pLuynUJVDVqWZi386YRpfg
DiKCLpqwqYDkOozm/fwFALvwXKGmsyyL43HO8eI+2NsCQQDTtY32V+02GPecdsyq
msK06EPVTSaYwj9Mm+q709KsmYFHLXDqXjcKV4UgKYKRPz7my1fXodMmGmfuh1a3
/HMHAkEAmOQKN0tA90mRJwUvvvMIyRBv0fq0kzq28P3KfiF9ZtZdjjFmxMVYHOmf
QPZ6VGR7+w1jB5BQXqEZcpHQIPSzeQJBAIy9tZJ/AYNlNbcegxEnsSjy/6VdlLsY
51vWi0Yym2uC4R6gZuBnoc+OP0ISVmqY0Qg9RjhjrCs4gr9f2ZaWjSECQCxqZMq1
3viJ8BGCC0m/5jv1EHur3YgwphYCkf4Li6DKwIdMLk1WXkTcPIY3V2Jqj8rPEB5V
rqPRSAtd/h6oZbs=
-----END PRIVATE KEY-----`)

//	openssl req -newkey rsa:2048 \
//	   -new -nodes -x509 \
//	   -days 3650 \
//	   -out cert.pem \
//	   -keyout key.pem \
//	   -subj "/CN=example.com"
//	   -addext "subjectAltName = DNS:example.com"
var mTLSCert = []byte(`-----BEGIN CERTIFICATE-----
MIIDJTCCAg2gAwIBAgIUYKnGcLnmMosOSKqTn4ydAMURE4gwDQYJKoZIhvcNAQEL
BQAwFjEUMBIGA1UEAwwLZXhhbXBsZS5jb20wHhcNMjAwODEzMDkyNzIwWhcNMzAw
ODExMDkyNzIwWjAWMRQwEgYDVQQDDAtleGFtcGxlLmNvbTCCASIwDQYJKoZIhvcN
AQEBBQADggEPADCCAQoCggEBAOAe+QM1c9lZ2TPRgoiuPAq2A3Pfu+i82lmqrTJ0
PR2Cx1fPbccCUTFJPlxSDiaMrwtvqw1yP9L2Pu/vJK5BY4YDVDtFGKjpRBau1otJ
iY50O5qMo3sfLqR4/1VsQGlLVZYLD3dyc4ZTmOp8+7tJ2SyGorojbIKfimZT7XD7
dzrVr4h4Gn+SzzOnoKyx29uaNRP+XuMYHmHyQcJE03pUGhkTOvMwBlF96QdQ9WG0
D+1CxRciEsZXE+imKBHoaTgrTkpnFHzsrIEw+OHQYf30zuT/k/lkgv1vqEwINHjz
W2VeTur5eqVvA7zZdoEXMRy7BUvh/nZk5AXkXAmZLn0eUg8CAwEAAaNrMGkwHQYD
VR0OBBYEFEDrbhPDt+hi3ZOzk6S/CFAVHwk0MB8GA1UdIwQYMBaAFEDrbhPDt+hi
3ZOzk6S/CFAVHwk0MA8GA1UdEwEB/wQFMAMBAf8wFgYDVR0RBA8wDYILZXhhbXBs
ZS5jb20wDQYJKoZIhvcNAQELBQADggEBAG/JRJWeUNx2mDJAk8W7Syq3gmQB7s9f
+yY/XVRJZGahOPilABqFpC6GVn2HWuvuOqy8/RGk9ja5abKVXqE6YKrljqo3XfzB
KQcOz4SFirpkHvNCiEcK3kggN3wJWqL2QyXAxWldBBBCO9yx7a3cux31C//sTUOG
xq4JZDg171U1UOpfN1t0BFMdt05XZFEM247N7Dcf7HoXwAa7eyLKgtKWqPDqGrFa
fvGDDKK9X/KVsU2x9V3pG+LsJg7ogUnSyD2r5G1F3Y8OVs2T/783PaN0M35fDL38
09VbsxA2GasOHZrghUzT4UvZWWZbWEmG975hFYvdj6DlK9K0s5TdKIs=
-----END CERTIFICATE-----`)

var mTLSKey = []byte(`-----BEGIN PRIVATE KEY-----
MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQDgHvkDNXPZWdkz
0YKIrjwKtgNz37vovNpZqq0ydD0dgsdXz23HAlExST5cUg4mjK8Lb6sNcj/S9j7v
7ySuQWOGA1Q7RRio6UQWrtaLSYmOdDuajKN7Hy6keP9VbEBpS1WWCw93cnOGU5jq
fPu7SdkshqK6I2yCn4pmU+1w+3c61a+IeBp/ks8zp6CssdvbmjUT/l7jGB5h8kHC
RNN6VBoZEzrzMAZRfekHUPVhtA/tQsUXIhLGVxPopigR6Gk4K05KZxR87KyBMPjh
0GH99M7k/5P5ZIL9b6hMCDR481tlXk7q+XqlbwO82XaBFzEcuwVL4f52ZOQF5FwJ
mS59HlIPAgMBAAECggEAAKLV3hZ2v7UrkqQTlMO50+X0WI3YAK8Yh4yedTgzPDQ0
0KD8FMaC6HrmvGhXNfDMRmIIwD8Ew1qDjzbEieIRoD2+LXTivwf6c34HidmplEfs
K2IezKin/zuArgNio2ndUlGxt4sRnN373x5/sGZjQWcYayLSmgRN5kByuhFco0Qa
oSrXcXNUlb+KgRQXPDU4+M35tPHvLdyg+tko/m/5uK9dc9MNvGZHOMBKg0VNURJb
V1l3dR+evwvpqHzBvWiqN/YOiUUvIxlFKA35hJkfCl7ivFs4CLqqFNCKDao95fWe
s0UR9iMakT48jXV76IfwZnyX10OhIWzKls5trjDL8QKBgQD3thQJ8e0FL9y1W+Ph
mCdEaoffSPkgSn64wIsQ9bMmv4y+KYBK5AhqaHgYm4LgW4x1+CURNFu+YFEyaNNA
kNCXFyRX3Em3vxcShP5jIqg+f07mtXPKntWP/zBeKQWgdHX371oFTfaAlNuKX/7S
n0jBYjr4Iof1bnquMQvUoHCYWwKBgQDnntFU9/AQGaQIvhfeU1XKFkQ/BfhIsd27
RlmiCi0ee9Ce74cMAhWr/9yg0XUxzrh+Ui1xnkMVTZ5P8tWIxROokznLUTGJA5rs
zB+ovCPFZcquTwNzn7SBnpHTR0OqJd8sd89P5ST2SqufeSF/gGi5sTs4EocOLCpZ
EPVIfm47XQKBgB4d5RHQeCDJUOw739jtxthqm1pqZN+oLwAHaOEG/mEXqOT15sM0
NlG5oeBcB+1/M/Sj1t3gn8blrvmSBR00fifgiGqmPdA5S3TU9pjW/d2bXNxv80QP
S6fWPusz0ZtQjYc3cppygCXh808/nJu/AfmBF+pTSHRumjvTery/RPFBAoGBAMi/
zCta4cTylEvHhqR5kiefePMu120aTFYeuV1KeKStJ7o5XNE5lVMIZk80e+D5jMpf
q2eIhhgWuBoPHKh4N3uqbzMbYlWgvEx09xOmTVKv0SWW8iTqzOZza2y1nZ4BSRcf
mJ1ku86EFZAYysHZp+saA3usA0ZzXRjpK87zVdM5AoGBAOSqI+t48PnPtaUDFdpd
taNNVDbcecJatm3w8VDWnarahfWe66FIqc9wUkqekqAgwZLa0AGdUalvXfGrHfNs
PtvuNc5EImfSkuPBYLBslNxtjbBvAYgacEdY+gRhn2TeIUApnND58lCWsKbNHLFZ
ajIPbTY+Fe9OTOFTN48ujXNn
-----END PRIVATE KEY-----`)

func TestKeepConnectionWhenSameConfiguration(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	connCount := new(int32(0))
	srv.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateNew {
			atomic.AddInt32(connCount, 1)
		}
	}

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()

	transportManager := NewTransportManager(nil, false)

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
		},
	}

	for range 10 {
		transportManager.Update(dynamicConf)

		tr, err := transportManager.GetRoundTripper("test")
		require.NoError(t, err)

		client := http.Client{Transport: tr}

		resp, err := client.Get(srv.URL)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}

	count := atomic.LoadInt32(connCount)
	require.EqualValues(t, 1, count)

	dynamicConf = map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "www.example.com",
			RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
		},
	}

	transportManager.Update(dynamicConf)

	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	count = atomic.LoadInt32(connCount)
	assert.EqualValues(t, 2, count)
}

func TestValidCipherSuites(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert},
		CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
	}
	srv.StartTLS()

	transportManager := NewTransportManager(nil, false)

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName:   "example.com",
			RootCAs:      []types.FileOrContent{types.FileOrContent(localhostCert)},
			CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
		},
	}

	transportManager.Update(dynamicConf)
	require.NoError(t, err)
	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)
	client := http.Client{Transport: tr}
	resp, err := client.Get(srv.URL)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestValidTLSVersions(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert},
		MaxVersion:   tls.VersionTLS12,
		MinVersion:   tls.VersionTLS11,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
	}
	srv.StartTLS()

	transportManager := NewTransportManager(nil, false)

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName:   "example.com",
			RootCAs:      []types.FileOrContent{types.FileOrContent(localhostCert)},
			MaxVersion:   "VersionTLS12",
			MinVersion:   "VersionTLS11",
			CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
		},
	}

	transportManager.Update(dynamicConf)
	require.NoError(t, err)
	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)
	client := http.Client{Transport: tr}
	resp, err := client.Get(srv.URL)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestInvalidTLSConfig(t *testing.T) {
	testCases := []struct {
		desc      string
		transport *dynamic.ServersTransport
	}{
		{
			desc: "invalid CipherSuite name",
			transport: &dynamic.ServersTransport{
				ServerName:   "example.com",
				RootCAs:      []types.FileOrContent{types.FileOrContent(localhostCert)},
				CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA385"},
			},
		},
		{
			desc: "invalid MinVersion",
			transport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
				MinVersion: "VersionTLS09",
			},
		},
		{
			desc: "invalid MaxVersion",
			transport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
				MaxVersion: "VersionTLS16",
			},
		},
		{
			desc: "invalid CurvePreferences",
			transport: &dynamic.ServersTransport{
				ServerName:       "example.com",
				RootCAs:          []types.FileOrContent{types.FileOrContent(localhostCert)},
				CurvePreferences: []string{"X25519MLKEM768", "X448"},
			},
		},
		{
			desc: "MinVersion above MaxVersion",
			transport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
				MinVersion: "VersionTLS13",
				MaxVersion: "VersionTLS12",
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			transportManager := NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{"test": test.transport})

			// A nil TLSConfig means the configuration was invalid and the transport manager correctly ignored it.
			assert.Nil(t, transportManager.tlsConfigs["test"])
		})
	}
}

func TestStrictHTTPServersTransport(t *testing.T) {
	testCases := []struct {
		desc   string
		strict bool
	}{
		{
			desc: "falls back on the default TLS configuration",
		},
		{
			desc:   "strict servers transports disable the fallback",
			strict: true,
		},
	}

	invalid := &dynamic.ServersTransport{CurvePreferences: []string{"X25519MLKEM768", "X448"}}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			transportManager := NewTransportManager(nil, test.strict)

			assertInvalid := func() {
				_, rtErr := transportManager.GetRoundTripper("test")
				tlsConfig, tlsErr := transportManager.GetTLSConfig("test")

				if test.strict {
					require.Error(t, rtErr)
					require.Error(t, tlsErr)
					return
				}

				require.NoError(t, rtErr)
				require.NoError(t, tlsErr)
				assert.Nil(t, tlsConfig)
			}

			transportManager.Update(map[string]*dynamic.ServersTransport{"test": invalid})
			assertInvalid()

			transportManager.Update(map[string]*dynamic.ServersTransport{"test": {CurvePreferences: []string{"X25519MLKEM768"}}})
			tlsConfig, err := transportManager.GetTLSConfig("test")
			require.NoError(t, err)
			require.NotNil(t, tlsConfig)

			// A valid servers transport becoming invalid must not keep its previous configuration.
			transportManager.Update(map[string]*dynamic.ServersTransport{"test": invalid})
			assertInvalid()
		})
	}
}

func TestMinVersionOnly(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert},
		MaxVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	defer srv.Close()

	transportManager := NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
			MinVersion: "VersionTLS13",
		},
	})

	tlsConfig, err := transportManager.GetTLSConfig("test")
	require.NoError(t, err)
	require.NotNil(t, tlsConfig)
	assert.Equal(t, uint16(tls.VersionTLS13), tlsConfig.MinVersion)

	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)

	// The backend only supports TLS 1.2, so the minimum version must refuse it.
	client := http.Client{Transport: tr}
	_, err = client.Get(srv.URL)
	require.Error(t, err)
}

func TestCurvePreferences(t *testing.T) {
	testCases := []struct {
		desc             string
		curvePreferences []string
		serverCurves     []tls.CurveID
		expectedCurve    tls.CurveID
		expectError      bool
	}{
		{
			desc:          "no curve preferences fall back to a classical key exchange",
			serverCurves:  []tls.CurveID{tls.X25519},
			expectedCurve: tls.X25519,
		},
		{
			desc:             "post-quantum key exchange supported by the backend",
			curvePreferences: []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024"},
			serverCurves:     []tls.CurveID{tls.SecP384r1MLKEM1024},
			expectedCurve:    tls.SecP384r1MLKEM1024,
		},
		{
			desc:             "pure post-quantum key exchange supported by the backend",
			curvePreferences: []string{"MLKEM1024"},
			serverCurves:     []tls.CurveID{tls.MLKEM1024},
			expectedCurve:    tls.MLKEM1024,
		},
		{
			desc:             "post-quantum key exchange not supported by the backend",
			curvePreferences: []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024"},
			serverCurves:     []tls.CurveID{tls.X25519},
			expectError:      true,
		},
	}

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var negotiatedCurve atomic.Uint32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				negotiatedCurve.Store(uint32(req.TLS.CurveID))
				rw.WriteHeader(http.StatusOK)
			}))

			srv.TLS = &tls.Config{
				Certificates:     []tls.Certificate{cert},
				CurvePreferences: test.serverCurves,
			}
			srv.StartTLS()
			defer srv.Close()

			transportManager := NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{
				"test": {
					ServerName:       "example.com",
					RootCAs:          []types.FileOrContent{types.FileOrContent(localhostCert)},
					CurvePreferences: test.curvePreferences,
				},
			})

			tr, err := transportManager.GetRoundTripper("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}
			resp, err := client.Get(srv.URL)
			if test.expectError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, test.expectedCurve, tls.CurveID(negotiatedCurve.Load()))
		})
	}
}

func TestSpiffeMTLSWithTLSOptions(t *testing.T) {
	trustDomain := spiffeid.RequireTrustDomainFromString("spiffe://traefik.test")

	pki, err := newFakeSpiffePKI(trustDomain)
	require.NoError(t, err)

	serverSVID, err := pki.genSVID(spiffeid.RequireFromPath(trustDomain, "/server"))
	require.NoError(t, err)

	clientSVID, err := pki.genSVID(spiffeid.RequireFromPath(trustDomain, "/client"))
	require.NoError(t, err)

	serverSource := fakeSpiffeSource{svid: serverSVID, bundle: pki.bundle}
	clientSource := fakeSpiffeSource{svid: clientSVID, bundle: pki.bundle}

	serverCert, err := tlsconfig.GetCertificate(&serverSource)(nil)
	require.NoError(t, err)

	testCases := []struct {
		desc            string
		transport       *dynamic.ServersTransport
		expectedVersion uint16
		expectedCurve   tls.CurveID
		expectError     bool
	}{
		{
			desc: "maximum version",
			transport: &dynamic.ServersTransport{
				MaxVersion: "VersionTLS12",
			},
			expectedVersion: tls.VersionTLS12,
			expectedCurve:   tls.X25519,
		},
		{
			desc: "curve preferences supported by the backend",
			transport: &dynamic.ServersTransport{
				CurvePreferences: []string{"X25519"},
			},
			expectedVersion: tls.VersionTLS13,
			expectedCurve:   tls.X25519,
		},
		{
			desc: "curve preferences not supported by the backend",
			transport: &dynamic.ServersTransport{
				CurvePreferences: []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024"},
			},
			expectError: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var negotiatedVersion, negotiatedCurve atomic.Uint32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				negotiatedVersion.Store(uint32(req.TLS.Version))
				negotiatedCurve.Store(uint32(req.TLS.CurveID))
				rw.WriteHeader(http.StatusOK)
			}))

			// The backend requires a SPIFFE client certificate, so a successful request proves SPIFFE mTLS is still in use.
			srv.TLS = tlsconfig.MTLSWebServerConfig(serverCert, &serverSource, tlsconfig.AuthorizeAny())
			srv.TLS.CurvePreferences = []tls.CurveID{tls.X25519}
			srv.StartTLS()
			defer srv.Close()

			test.transport.Spiffe = &dynamic.Spiffe{}

			transportManager := NewTransportManager(&clientSource, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{"test": test.transport})

			tlsConfig, err := transportManager.GetTLSConfig("test")
			require.NoError(t, err)
			require.NotNil(t, tlsConfig)

			tr, err := transportManager.GetRoundTripper("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}
			resp, err := client.Get(srv.URL)
			if test.expectError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, test.expectedVersion, uint16(negotiatedVersion.Load()))
			assert.Equal(t, test.expectedCurve, tls.CurveID(negotiatedCurve.Load()))
		})
	}
}

func TestSpiffeWithIdentityOptions(t *testing.T) {
	transportManager := NewTransportManager(&fakeSpiffeSource{}, false)

	_, err := transportManager.createTLSConfig(&dynamic.ServersTransport{
		ServerName: "example.com",
		Spiffe:     &dynamic.Spiffe{},
	})
	require.Error(t, err)
}

func TestCurvePreferencesOnly(t *testing.T) {
	transportManager := NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{
		"test": {
			CurvePreferences: []string{"X25519MLKEM768", "secp384r1mlkem1024"},
		},
	})

	tlsConfig, err := transportManager.GetTLSConfig("test")
	require.NoError(t, err)
	require.NotNil(t, tlsConfig)

	assert.Equal(t, []tls.CurveID{tls.X25519MLKEM768, tls.SecP384r1MLKEM1024}, tlsConfig.CurvePreferences)
}

func TestNoCipherSuitesUsesDefaults(t *testing.T) {
	// The server is pinned to TLS 1.2 and a single cipher from Go's default
	// list, so the handshake only succeeds if the client falls back to the
	// default cipher list instead of an empty one.
	testCases := []struct {
		desc         string
		transport    *dynamic.ServersTransport
		serverCipher uint16
	}{
		{
			desc: "no cipher config with ServerName and RootCAs",
			transport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
			},
			serverCipher: tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
		{
			desc: "only InsecureSkipVerify",
			transport: &dynamic.ServersTransport{
				InsecureSkipVerify: true,
			},
			serverCipher: tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		},
	}

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			}))

			srv.TLS = &tls.Config{
				Certificates: []tls.Certificate{cert},
				MinVersion:   tls.VersionTLS12,
				MaxVersion:   tls.VersionTLS12,
				CipherSuites: []uint16{test.serverCipher},
			}
			srv.StartTLS()
			defer srv.Close()

			transportManager := NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{"test": test.transport})

			tr, err := transportManager.GetRoundTripper("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}
			resp, err := client.Get(srv.URL)
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
		})
	}
}

func TestUnreadableRootCA(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	transportManager := NewTransportManager(nil, false)

	transportManager.Update(map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			// A path that exists but cannot be read as a file.
			RootCAs: []types.FileOrContent{types.FileOrContent(t.TempDir())},
		},
	})

	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	_, err = client.Get(srv.URL)
	var unknownAuthorityErr x509.UnknownAuthorityError
	assert.ErrorAs(t, err, &unknownAuthorityErr)
}

func TestMTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	clientPool := x509.NewCertPool()
	clientPool.AppendCertsFromPEM(mTLSCert)

	srv.TLS = &tls.Config{
		// For TLS
		Certificates: []tls.Certificate{cert},

		// For mTLS
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  clientPool,
	}
	srv.StartTLS()

	transportManager := NewTransportManager(nil, false)

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			// For TLS
			RootCAs: []types.FileOrContent{types.FileOrContent(localhostCert)},

			// For mTLS
			Certificates: traefiktls.Certificates{
				traefiktls.Certificate{
					CertFile: types.FileOrContent(mTLSCert),
					KeyFile:  types.FileOrContent(mTLSKey),
				},
			},
		},
	}

	transportManager.Update(dynamicConf)

	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	resp, err := client.Get(srv.URL)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestSpiffeMTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	trustDomain := spiffeid.RequireTrustDomainFromString("spiffe://traefik.test")

	pki, err := newFakeSpiffePKI(trustDomain)
	require.NoError(t, err)

	clientSVID, err := pki.genSVID(spiffeid.RequireFromPath(trustDomain, "/client"))
	require.NoError(t, err)

	serverSVID, err := pki.genSVID(spiffeid.RequireFromPath(trustDomain, "/server"))
	require.NoError(t, err)

	serverSource := fakeSpiffeSource{
		svid:   serverSVID,
		bundle: pki.bundle,
	}

	// go-spiffe's `tlsconfig.MTLSServerConfig` (that should be used here) does not set a certificate on
	// the returned `tls.Config` and relies instead on `GetCertificate` being always called.
	// But it turns out that `StartTLS` from `httptest.Server`, enforces a default certificate
	// if no certificate is previously set on the configured TLS config.
	// It makes the test server always serve the httptest default certificate, and not the SPIFFE certificate,
	// as GetCertificate is in that case never called (there's a default cert, and SNI is not used).
	// To bypass this issue, we're manually extracting the server certificate from the server SVID
	// and use another initialization method that forces serving the server SPIFFE certificate.
	serverCert, err := tlsconfig.GetCertificate(&serverSource)(nil)
	require.NoError(t, err)
	srv.TLS = tlsconfig.MTLSWebServerConfig(
		serverCert,
		&serverSource,
		tlsconfig.AuthorizeAny(),
	)
	srv.StartTLS()
	defer srv.Close()

	clientSource := fakeSpiffeSource{
		svid:   clientSVID,
		bundle: pki.bundle,
	}

	testCases := []struct {
		desc           string
		config         dynamic.Spiffe
		clientSource   SpiffeX509Source
		wantStatusCode int
		wantError      bool
	}{
		{
			desc:           "supports SPIFFE mTLS",
			config:         dynamic.Spiffe{},
			clientSource:   &clientSource,
			wantStatusCode: http.StatusOK,
		},
		{
			desc: "allows expected server SPIFFE ID",
			config: dynamic.Spiffe{
				IDs: []string{"spiffe://traefik.test/server"},
			},
			clientSource:   &clientSource,
			wantStatusCode: http.StatusOK,
		},
		{
			desc: "blocks unexpected server SPIFFE ID",
			config: dynamic.Spiffe{
				IDs: []string{"spiffe://traefik.test/not-server"},
			},
			clientSource: &clientSource,
			wantError:    true,
		},
		{
			desc: "allows expected server trust domain",
			config: dynamic.Spiffe{
				TrustDomain: "spiffe://traefik.test",
			},
			clientSource:   &clientSource,
			wantStatusCode: http.StatusOK,
		},
		{
			desc: "denies unexpected server trust domain",
			config: dynamic.Spiffe{
				TrustDomain: "spiffe://not-traefik.test",
			},
			clientSource: &clientSource,
			wantError:    true,
		},
		{
			desc: "spiffe IDs allowlist takes precedence",
			config: dynamic.Spiffe{
				IDs:         []string{"spiffe://traefik.test/not-server"},
				TrustDomain: "spiffe://not-traefik.test",
			},
			clientSource: &clientSource,
			wantError:    true,
		},
		{
			desc:         "raises an error when spiffe is enabled on the transport but no workloadapi address is given",
			config:       dynamic.Spiffe{},
			clientSource: nil,
			wantError:    true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			transportManager := NewTransportManager(test.clientSource, false)

			dynamicConf := map[string]*dynamic.ServersTransport{
				"test": {
					Spiffe: &test.config,
				},
			}

			transportManager.Update(dynamicConf)

			tr, err := transportManager.GetRoundTripper("test")
			if err != nil {
				// An invalid TLS configuration (e.g. SPIFFE enabled without a
				// workloadapi source) is rejected by the manager and the
				// transport is never installed; that itself is the expected
				// failure mode.
				require.True(t, test.wantError, "unexpected GetRoundTripper error: %v", err)
				return
			}

			client := http.Client{Transport: tr}

			resp, err := client.Get(srv.URL)
			if test.wantError {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.wantStatusCode, resp.StatusCode)
		})
	}
}

func TestDisableHTTP2(t *testing.T) {
	testCases := []struct {
		desc          string
		disableHTTP2  bool
		serverHTTP2   bool
		expectedProto string
	}{
		{
			desc:          "HTTP1 capable client with HTTP1 server",
			disableHTTP2:  true,
			expectedProto: "HTTP/1.1",
		},
		{
			desc:          "HTTP1 capable client with HTTP2 server",
			disableHTTP2:  true,
			serverHTTP2:   true,
			expectedProto: "HTTP/1.1",
		},
		{
			desc:          "HTTP2 capable client with HTTP1 server",
			expectedProto: "HTTP/1.1",
		},
		{
			desc:          "HTTP2 capable client with HTTP2 server",
			serverHTTP2:   true,
			expectedProto: "HTTP/2.0",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			}))

			srv.EnableHTTP2 = test.serverHTTP2
			srv.StartTLS()

			transportManager := NewTransportManager(nil, false)

			dynamicConf := map[string]*dynamic.ServersTransport{
				"test": {
					DisableHTTP2:       test.disableHTTP2,
					InsecureSkipVerify: true,
				},
			}

			transportManager.Update(dynamicConf)

			tr, err := transportManager.GetRoundTripper("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}

			resp, err := client.Get(srv.URL)
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, test.expectedProto, resp.Proto)
		})
	}
}

func TestKerberosRoundTripperDoesNotLeakAcrossServersTransports(t *testing.T) {
	ntlmSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.Header().Set("WWW-Authenticate", "NTLM")
		rw.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(ntlmSrv.Close)

	// The httptest certificate is not signed by the root CA pinned below.
	untrustedSrv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(untrustedSrv.Close)

	transportManager := NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{
		"insecure": {InsecureSkipVerify: true},
		"pinned": {
			ServerName: "example.com",
			RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
		},
	})

	insecureRT, err := transportManager.GetRoundTripper("insecure")
	require.NoError(t, err)

	pinnedRT, err := transportManager.GetRoundTripper("pinned")
	require.NoError(t, err)

	// Every request below carries this context, that is they all belong to the same client connection.
	ctx := kerberos.AddTransportOnContext(t.Context())

	var certErr x509.UnknownAuthorityError

	// As long as nothing is stuck on the connection, the pinned ServersTransport enforces its own root CA.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, untrustedSrv.URL, http.NoBody)
	require.NoError(t, err)

	_, err = pinnedRT.RoundTrip(req)
	require.ErrorAs(t, err, &certErr)

	// The NTLM credential sticks a dedicated round tripper for the insecure ServersTransport on this connection.
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, ntlmSrv.URL, http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Authorization", "NTLM TlRMTVNTUAAB")

	resp, err := insecureRT.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// The pinned ServersTransport must not be served by the round tripper stuck for the insecure one.
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, untrustedSrv.URL, http.NoBody)
	require.NoError(t, err)

	_, err = pinnedRT.RoundTrip(req)
	assert.ErrorAs(t, err, &certErr)
}

func TestPeerCertSANs(t *testing.T) {
	testCases := []struct {
		desc             string
		serversTransport *dynamic.ServersTransport
		wantError        bool
	}{
		{
			desc: "matches cert SAN",
			serversTransport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
				PeerCertSANs: []traefiktls.SAN{
					{
						Type:  traefiktls.SANDNSNameType,
						Value: "www.example.com",
					},
				},
			},
			wantError: false,
		},
		{
			desc: "does not match cert SAN",
			serversTransport: &dynamic.ServersTransport{
				ServerName: "example.com",
				RootCAs:    []types.FileOrContent{types.FileOrContent(localhostCert)},
				PeerCertSANs: []traefiktls.SAN{
					{
						Type:  traefiktls.SANDNSNameType,
						Value: "wrong.example.com",
					},
				},
			},
			wantError: true,
		},
		{
			desc: "does not match deprecated PeerCertURI",
			serversTransport: &dynamic.ServersTransport{
				ServerName:  "example.com",
				RootCAs:     []types.FileOrContent{types.FileOrContent(localhostCert)},
				PeerCertURI: "foo://bar",
			},
			wantError: true,
		},
	}

	// localhostCert is valid for "example.com" — this is the cert the test server serves.
	// We set ServerName to "other.example.com" to prove SNI and cert auth are decoupled.
	cert, err := tls.X509KeyPair(localhostCert, localhostKey)
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {}))
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			srv.StartTLS()
			t.Cleanup(srv.Close)

			transportManager := NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{
				"test": test.serversTransport,
			})

			tr, err := transportManager.GetRoundTripper("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}

			_, err = client.Get(srv.URL)
			if test.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestConnectionTimeouts(t *testing.T) {
	testCases := []struct {
		desc                      string
		readTimeout               ptypes.Duration
		writeTimeout              ptypes.Duration
		serverWriteDelay          time.Duration
		serverReads               bool
		expectedReadTimeoutError  bool
		expectedWriteTimeoutError bool
	}{
		{
			desc:                     "read timeout - server delays longer than client timeout",
			readTimeout:              ptypes.Duration(50 * time.Millisecond),
			serverWriteDelay:         150 * time.Millisecond,
			expectedReadTimeoutError: true,
		},
		{
			desc:             "read succeeds with sufficient timeout",
			readTimeout:      ptypes.Duration(500 * time.Millisecond),
			serverWriteDelay: 100 * time.Millisecond,
		},
		{
			desc:             "no read timeout - should succeed regardless of delay",
			serverWriteDelay: 100 * time.Millisecond,
		},
		{
			desc:                      "write timeout triggered when reader stops reading",
			writeTimeout:              ptypes.Duration(50 * time.Millisecond),
			expectedWriteTimeoutError: true,
		},
		{
			desc:         "write succeeds within timeout",
			writeTimeout: ptypes.Duration(500 * time.Millisecond),
			serverReads:  true,
		},
		{
			desc:        "no write timeout - should succeed",
			serverReads: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			// net.Pipe has no OS buffering: reads and writes block until the other side is ready,
			// which allows the read and write deadlines to be exercised deterministically.
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()

			serverDone := make(chan struct{})
			go func() {
				defer close(serverDone)
				_, _ = server.Write([]byte("HELLO1"))
				if test.serverWriteDelay > 0 {
					time.Sleep(test.serverWriteDelay)
				}
				_, _ = server.Write([]byte("HELLO2"))
				if test.serverReads {
					buf := make([]byte, 5)
					_, _ = server.Read(buf)
				}
			}()

			conn := &connWithTimeouts{
				Conn:         client,
				readTimeout:  time.Duration(test.readTimeout),
				writeTimeout: time.Duration(test.writeTimeout),
			}

			buf := make([]byte, 6)
			_, err := conn.Read(buf)
			require.NoError(t, err)
			require.Equal(t, "HELLO1", string(buf))

			_, err = conn.Read(buf)
			if test.expectedReadTimeoutError {
				var netErr net.Error
				require.ErrorAs(t, err, &netErr)
				require.True(t, netErr.Timeout())
				client.Close()
				<-serverDone
				return
			}
			require.NoError(t, err)
			require.Equal(t, "HELLO2", string(buf))

			// Without a reader on the server side, the write only returns once the write deadline fires.
			if test.serverReads || test.expectedWriteTimeoutError {
				_, err = conn.Write([]byte("HELLO"))
				if test.expectedWriteTimeoutError {
					var netErr net.Error
					require.ErrorAs(t, err, &netErr)
					require.True(t, netErr.Timeout())
				} else {
					require.NoError(t, err)
				}
			}

			client.Close()
			<-serverDone
		})
	}
}

func TestConnWithTimeoutsWriteRefreshesReadDeadline(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc         string
		readTimeout  time.Duration
		wantDeadline bool
	}{
		{
			desc:         "write restarts the read deadline",
			readTimeout:  time.Second,
			wantDeadline: true,
		},
		{
			desc:         "write does not set a read deadline without read timeout",
			readTimeout:  0,
			wantDeadline: false,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			client, server := net.Pipe()
			t.Cleanup(func() {
				_ = client.Close()
				_ = server.Close()
			})

			recorder := &deadlineRecordingConn{Conn: client}
			conn := &connWithTimeouts{
				Conn:        recorder,
				readTimeout: test.readTimeout,
			}

			// A pending Read models the HTTP transport peeking an idle pooled
			// connection, which arms the read deadline before any request is written.
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				buf := make([]byte, 5)
				_, _ = io.ReadFull(conn, buf)
			}()

			if test.readTimeout > 0 {
				require.Eventually(t, func() bool {
					return len(recorder.readDeadlineCalls()) == 1
				}, time.Second, time.Millisecond)
			}

			writeDone := make(chan error, 1)
			go func() {
				_, err := conn.Write([]byte("HELLO"))
				writeDone <- err
			}()

			request := make([]byte, 5)
			_, err := io.ReadFull(server, request)
			require.NoError(t, err)
			require.Equal(t, "HELLO", string(request))
			require.NoError(t, <-writeDone)

			deadlines := recorder.readDeadlineCalls()
			if !test.wantDeadline {
				require.Empty(t, deadlines)
				_, err = server.Write([]byte("WORLD"))
				require.NoError(t, err)
				<-readDone
				return
			}

			require.Len(t, deadlines, 2)
			require.True(t, deadlines[1].After(deadlines[0]))
			require.WithinDuration(t, time.Now().Add(test.readTimeout), deadlines[1], 500*time.Millisecond)

			_, err = server.Write([]byte("WORLD"))
			require.NoError(t, err)
			<-readDone
		})
	}
}

type deadlineRecordingConn struct {
	net.Conn

	mu            sync.Mutex
	readDeadlines []time.Time
}

func (c *deadlineRecordingConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadlines = append(c.readDeadlines, t)
	c.mu.Unlock()

	return c.Conn.SetReadDeadline(t)
}

func (c *deadlineRecordingConn) readDeadlineCalls() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]time.Time(nil), c.readDeadlines...)
}

func TestTransportReadDeadlineOnReusedConnection(t *testing.T) {
	t.Parallel()

	const (
		readTimeout   = 3 * time.Second
		idleDelay     = 2 * time.Second
		responseDelay = 2 * time.Second
	)

	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/slow" {
			time.Sleep(responseDelay)
		}
		rw.WriteHeader(http.StatusOK)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	transportManager := NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{
		"test": {
			ForwardingTimeouts: &dynamic.ForwardingTimeouts{
				ReadTimeout:     ptypes.Duration(readTimeout),
				IdleConnTimeout: ptypes.Duration(30 * time.Second),
			},
		},
	})

	tr, err := transportManager.GetRoundTripper("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	resp, err := client.Get(srv.URL + "/warm")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	// Let the transport peek the idle connection (arming the read deadline) and
	// reuse it for a request whose response outlives the deadline armed by that
	// peek, but not the deadline restarted when the request is written.
	time.Sleep(idleDelay)

	resp, err = client.Get(srv.URL + "/slow")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Equal(t, http.StatusOK, resp.StatusCode)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.Equal(t, int32(1), newConns.Load())
}

func TestConnectionTimeoutsAreDefined(t *testing.T) {
	testCases := []struct {
		desc            string
		readTimeout     ptypes.Duration
		writeTimeout    ptypes.Duration
		expectedWrapped bool
	}{
		{
			desc:            "read timeout set - should wrap connection with read timeout",
			readTimeout:     ptypes.Duration(50 * time.Millisecond),
			expectedWrapped: true,
		},
		{
			desc:            "write timeout set - should wrap connection with write timeout",
			writeTimeout:    ptypes.Duration(100 * time.Millisecond),
			expectedWrapped: true,
		},
		{
			desc:            "both timeouts set - should wrap connection with both timeouts",
			readTimeout:     ptypes.Duration(30 * time.Millisecond),
			writeTimeout:    ptypes.Duration(60 * time.Millisecond),
			expectedWrapped: true,
		},
		{
			desc: "no timeouts set - should return raw connection",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer ln.Close()

			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					conn.Close()
				}
			}()

			dialer := &net.Dialer{Timeout: time.Second}

			cfg := &dynamic.ForwardingTimeouts{
				ReadTimeout:  test.readTimeout,
				WriteTimeout: test.writeTimeout,
			}

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			conn, err := customDialContext(dialer, cfg)(ctx, "tcp", ln.Addr().String())
			require.NoError(t, err)
			require.NotNil(t, conn)
			defer conn.Close()

			if !test.expectedWrapped {
				require.IsType(t, &net.TCPConn{}, conn)
				return
			}

			require.IsType(t, &connWithTimeouts{}, conn)
			wrapped := conn.(*connWithTimeouts)
			assert.Equal(t, time.Duration(test.readTimeout), wrapped.readTimeout)
			assert.Equal(t, time.Duration(test.writeTimeout), wrapped.writeTimeout)
		})
	}
}

// fakeSpiffePKI simulates a SPIFFE aware PKI and allows generating multiple valid SVIDs.
type fakeSpiffePKI struct {
	caPrivateKey *rsa.PrivateKey

	bundle *x509bundle.Bundle
}

func newFakeSpiffePKI(trustDomain spiffeid.TrustDomain) (fakeSpiffePKI, error) {
	caPrivateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fakeSpiffePKI{}, err
	}

	caTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2000),
		Subject: pkix.Name{
			Organization: []string{"spiffe"},
		},
		URIs:         []*url.URL{spiffeid.RequireFromPath(trustDomain, "/ca").URL()},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
		SubjectKeyId: []byte("ca"),
		KeyUsage: x509.KeyUsageCertSign |
			x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		PublicKey:             caPrivateKey.Public(),
	}

	caCertDER, err := x509.CreateCertificate(
		rand.Reader,
		&caTemplate,
		&caTemplate,
		caPrivateKey.Public(),
		caPrivateKey,
	)
	if err != nil {
		return fakeSpiffePKI{}, err
	}

	bundle, err := x509bundle.ParseRaw(
		trustDomain,
		caCertDER,
	)
	if err != nil {
		return fakeSpiffePKI{}, err
	}

	return fakeSpiffePKI{
		bundle:       bundle,
		caPrivateKey: caPrivateKey,
	}, nil
}

func (f *fakeSpiffePKI) genSVID(id spiffeid.ID) (*x509svid.SVID, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(200001),
		URIs:         []*url.URL{id.URL()},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
		SubjectKeyId: []byte("svid"),
		KeyUsage: x509.KeyUsageKeyEncipherment |
			x509.KeyUsageKeyAgreement |
			x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
			x509.ExtKeyUsageClientAuth,
		},
		BasicConstraintsValid: true,
		PublicKey:             privateKey.PublicKey,
	}

	certDER, err := x509.CreateCertificate(
		rand.Reader,
		&template,
		f.bundle.X509Authorities()[0],
		privateKey.Public(),
		f.caPrivateKey,
	)
	if err != nil {
		return nil, err
	}

	keyPKCS8, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, err
	}

	return x509svid.ParseRaw(certDER, keyPKCS8)
}

// fakeSpiffeSource allows retrieving statically an SVID and its associated bundle.
type fakeSpiffeSource struct {
	bundle *x509bundle.Bundle
	svid   *x509svid.SVID
}

func (s *fakeSpiffeSource) GetX509BundleForTrustDomain(trustDomain spiffeid.TrustDomain) (*x509bundle.Bundle, error) {
	return s.bundle, nil
}

func (s *fakeSpiffeSource) GetX509SVID() (*x509svid.SVID, error) {
	return s.svid, nil
}

func TestReleaseTransportOnContext(t *testing.T) {
	testCases := []struct {
		desc         string
		disableHTTP2 bool
	}{
		{
			desc: "with HTTP/2 enabled",
		},
		{
			desc:         "with HTTP/2 disabled",
			disableHTTP2: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var backendConns atomic.Int32

			backend := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.WriteHeader(http.StatusOK)
			}))
			backend.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				switch state {
				case http.StateNew:
					backendConns.Add(1)
				case http.StateClosed, http.StateHijacked:
					backendConns.Add(-1)
				}
			}
			backend.Start()
			t.Cleanup(backend.Close)

			transportManager := NewTransportManager(nil, false)
			transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {DisableHTTP2: test.disableHTTP2}})

			roundTripper, err := transportManager.GetRoundTripper("default@internal")
			require.NoError(t, err)

			ctx := kerberos.AddTransportOnContext(t.Context())

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, backend.URL, http.NoBody)
			require.NoError(t, err)
			req.Header.Set("Authorization", "NTLM TlRMTVNTUAAB")

			resp, err := roundTripper.RoundTrip(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)

			require.EqualValues(t, 1, backendConns.Load())

			kerberos.ReleaseTransportOnContext(ctx)

			assert.Eventually(t, func() bool { return backendConns.Load() == 0 }, time.Second, 10*time.Millisecond)
		})
	}
}
