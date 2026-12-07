package service

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v2/pkg/config/dynamic"
	traefiktls "github.com/traefik/traefik/v2/pkg/tls"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// LocalhostCert is a PEM-encoded TLS cert
// for host example.com, www.example.com
// expiring at Jan 29 16:00:00 2084 GMT.
// go run $GOROOT/src/crypto/tls/generate_cert.go  --rsa-bits 1024 --host example.com,www.example.com --ca --start-date "Jan 1 00:00:00 1970" --duration=1000000h
var LocalhostCert = []byte(`-----BEGIN CERTIFICATE-----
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

// LocalhostKey is the private key for localhostCert.
var LocalhostKey = []byte(`-----BEGIN PRIVATE KEY-----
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

	cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()

	rtManager := NewRoundTripperManager()

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			RootCAs:    []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)},
		},
	}

	for range 10 {
		rtManager.Update(dynamicConf)

		tr, err := rtManager.Get("test")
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
			RootCAs:    []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)},
		},
	}

	rtManager.Update(dynamicConf)

	tr, err := rtManager.Get("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	count = atomic.LoadInt32(connCount)
	assert.EqualValues(t, 2, count)
}

func TestUnreadableRootCA(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}))

	cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
	require.NoError(t, err)

	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	rtManager := NewRoundTripperManager()

	rtManager.Update(map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			// A path that exists but cannot be read as a file.
			RootCAs: []traefiktls.FileOrContent{traefiktls.FileOrContent(t.TempDir())},
		},
	})

	tr, err := rtManager.Get("test")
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

	cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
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

	rtManager := NewRoundTripperManager()

	dynamicConf := map[string]*dynamic.ServersTransport{
		"test": {
			ServerName: "example.com",
			// For TLS
			RootCAs: []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)},

			// For mTLS
			Certificates: traefiktls.Certificates{
				traefiktls.Certificate{
					CertFile: traefiktls.FileOrContent(mTLSCert),
					KeyFile:  traefiktls.FileOrContent(mTLSKey),
				},
			},
		},
	}

	rtManager.Update(dynamicConf)

	tr, err := rtManager.Get("test")
	require.NoError(t, err)

	client := http.Client{Transport: tr}

	resp, err := client.Get(srv.URL)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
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

	cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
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

			rtManager := NewRoundTripperManager()
			rtManager.Update(map[string]*dynamic.ServersTransport{
				"test": {
					ServerName:       "example.com",
					RootCAs:          []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)},
					CurvePreferences: test.curvePreferences,
				},
			})

			tr, err := rtManager.Get("test")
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

func TestTLSVersionsAndCipherSuites(t *testing.T) {
	testCases := []struct {
		desc            string
		transport       dynamic.ServersTransport
		serverConfig    *tls.Config
		expectedVersion uint16
		expectedCipher  uint16
		expectError     bool
	}{
		{
			desc: "cipher suite supported by the backend",
			transport: dynamic.ServersTransport{
				CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
			},
			serverConfig:    &tls.Config{MaxVersion: tls.VersionTLS12},
			expectedVersion: tls.VersionTLS12,
			expectedCipher:  tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
		{
			desc: "cipher suite not supported by the backend",
			transport: dynamic.ServersTransport{
				CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"},
			},
			serverConfig: &tls.Config{
				MaxVersion:   tls.VersionTLS12,
				CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256},
			},
			expectError: true,
		},
		{
			desc:            "maximum version",
			transport:       dynamic.ServersTransport{MaxVersion: "VersionTLS12"},
			serverConfig:    &tls.Config{CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}},
			expectedVersion: tls.VersionTLS12,
			expectedCipher:  tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		},
		{
			desc:         "minimum version not supported by the backend",
			transport:    dynamic.ServersTransport{MinVersion: "VersionTLS13"},
			serverConfig: &tls.Config{MaxVersion: tls.VersionTLS12},
			expectError:  true,
		},
	}

	cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var negotiatedVersion, negotiatedCipher atomic.Uint32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				negotiatedVersion.Store(uint32(req.TLS.Version))
				negotiatedCipher.Store(uint32(req.TLS.CipherSuite))
			}))

			srv.TLS = test.serverConfig
			srv.TLS.Certificates = []tls.Certificate{cert}
			srv.StartTLS()
			defer srv.Close()

			test.transport.ServerName = "example.com"
			test.transport.RootCAs = []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)}

			rtManager := NewRoundTripperManager()
			rtManager.Update(map[string]*dynamic.ServersTransport{"test": &test.transport})

			tr, err := rtManager.Get("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}
			resp, err := client.Get(srv.URL)
			if test.expectError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, uint32(test.expectedVersion), negotiatedVersion.Load())
			assert.Equal(t, uint32(test.expectedCipher), negotiatedCipher.Load())
		})
	}
}

func TestInvalidServersTransport(t *testing.T) {
	testCases := []struct {
		desc      string
		transport dynamic.ServersTransport
	}{
		{
			desc:      "unknown cipher suite",
			transport: dynamic.ServersTransport{CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA385"}},
		},
		{
			desc:      "unknown minimum version",
			transport: dynamic.ServersTransport{MinVersion: "VersionTLS09"},
		},
		{
			desc:      "unknown maximum version",
			transport: dynamic.ServersTransport{MaxVersion: "VersionTLS16"},
		},
		{
			desc:      "minimum version above the maximum version",
			transport: dynamic.ServersTransport{MinVersion: "VersionTLS13", MaxVersion: "VersionTLS12"},
		},
		{
			desc:      "unknown curve",
			transport: dynamic.ServersTransport{CurvePreferences: []string{"X25519MLKEM768", "X448"}},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rtManager := NewRoundTripperManager()

			rtManager.Update(map[string]*dynamic.ServersTransport{"test": &test.transport})
			_, err := rtManager.Get("test")
			require.Error(t, err)

			rtManager.Update(map[string]*dynamic.ServersTransport{"test": {}})
			_, err = rtManager.Get("test")
			require.NoError(t, err)

			// A valid servers transport becoming invalid must not keep its previous round tripper.
			rtManager.Update(map[string]*dynamic.ServersTransport{"test": &test.transport})
			_, err = rtManager.Get("test")
			require.Error(t, err)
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
			defer srv.Close()

			srv.EnableHTTP2 = test.serverHTTP2
			srv.StartTLS()

			rtManager := NewRoundTripperManager()

			dynamicConf := map[string]*dynamic.ServersTransport{
				"test": {
					DisableHTTP2:       test.disableHTTP2,
					InsecureSkipVerify: true,
				},
			}

			rtManager.Update(dynamicConf)

			tr, err := rtManager.Get("test")
			require.NoError(t, err)

			client := http.Client{Transport: tr}

			resp, err := client.Get(srv.URL)
			require.NoError(t, err)

			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, test.expectedProto, resp.Proto)
		})
	}
}

func TestHTTP2HealthCheckTimeouts(t *testing.T) {
	rt, err := createRoundTripper(&dynamic.ServersTransport{
		ForwardingTimeouts: &dynamic.ForwardingTimeouts{
			ReadIdleTimeout: ptypes.Duration(10 * time.Second),
			PingTimeout:     ptypes.Duration(15 * time.Second),
		},
	})
	require.NoError(t, err)

	krt, ok := rt.(*KerberosRoundTripper)
	require.True(t, ok)

	srt, ok := krt.OriginalRoundTripper.(*smartRoundTripper)
	require.True(t, ok)

	expected := &http.HTTP2Config{
		SendPingTimeout: 10 * time.Second,
		PingTimeout:     15 * time.Second,
	}
	assert.Equal(t, expected, srt.http.HTTP2)
	assert.Equal(t, expected, srt.http2.HTTP2)
	assert.Equal(t, expected, srt.h2c.HTTP2)
}

func TestProxyHTTP2BackendScheme(t *testing.T) {
	testCases := []struct {
		desc           string
		tls            bool
		expectedScheme string
	}{
		{
			desc:           "h2c backend",
			expectedScheme: "http",
		},
		{
			desc:           "https backend",
			tls:            true,
			expectedScheme: "https",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			backendURL, schemes := startHTTP2FramerBackend(t, test.tls)

			rtManager := NewRoundTripperManager()
			rtManager.Update(map[string]*dynamic.ServersTransport{
				"test": {
					InsecureSkipVerify: true,
				},
			})

			rt, err := rtManager.Get("test")
			require.NoError(t, err)

			proxy, err := buildProxy(new(true), nil, rt, newBufferPool())
			require.NoError(t, err)

			// The load balancer sets the backend server on the request URL before the proxy runs.
			handler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				req.URL.Scheme = backendURL.Scheme
				req.URL.Host = backendURL.Host
				proxy.ServeHTTP(rw, req)
			})

			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			t.Cleanup(func() { _ = res.Body.Close() })

			assert.Equal(t, http.StatusOK, res.StatusCode)

			select {
			case scheme := <-schemes:
				assert.Equal(t, test.expectedScheme, scheme)
			default:
				t.Error("backend did not receive an HTTP/2 request")
			}
		})
	}
}

// startHTTP2FramerBackend starts a backend speaking raw HTTP/2 frames,
// as the standard library server does not expose the :scheme pseudo-header.
func startHTTP2FramerBackend(t *testing.T, useTLS bool) (*url.URL, <-chan string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	scheme := "h2c"
	if useTLS {
		cert, err := tls.X509KeyPair(LocalhostCert, LocalhostKey)
		require.NoError(t, err)

		ln = tls.NewListener(ln, &tls.Config{
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h2"},
		})
		scheme = "https"
	}
	t.Cleanup(func() { _ = ln.Close() })

	schemes := make(chan string, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go serveHTTP2Frames(conn, schemes)
		}
	}()

	return &url.URL{Scheme: scheme, Host: ln.Addr().String()}, schemes
}

func serveHTTP2Frames(conn net.Conn, schemes chan<- string) {
	defer func() { _ = conn.Close() }()

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	preface := make([]byte, len(http2.ClientPreface))
	if _, err := io.ReadFull(conn, preface); err != nil || string(preface) != http2.ClientPreface {
		return
	}

	framer := http2.NewFramer(conn, conn)
	framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)

	if err := framer.WriteSettings(); err != nil {
		return
	}

	for {
		frame, err := framer.ReadFrame()
		if err != nil {
			return
		}

		switch f := frame.(type) {
		case *http2.SettingsFrame:
			if f.IsAck() {
				continue
			}

			if err := framer.WriteSettingsAck(); err != nil {
				return
			}

		case *http2.MetaHeadersFrame:
			select {
			case schemes <- f.PseudoValue("scheme"):
			default:
			}

			var headers bytes.Buffer
			if err := hpack.NewEncoder(&headers).WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
				return
			}

			err := framer.WriteHeaders(http2.HeadersFrameParam{
				StreamID:      f.StreamID,
				BlockFragment: headers.Bytes(),
				EndHeaders:    true,
				EndStream:     true,
			})
			if err != nil {
				return
			}
		}
	}
}

type roundTripperFn func(req *http.Request) (*http.Response, error)

func (r roundTripperFn) RoundTrip(request *http.Request) (*http.Response, error) {
	return r(request)
}

func TestKerberosRoundTripper(t *testing.T) {
	testCases := []struct {
		desc                   string
		header                 string
		authorizations         []string
		expectedStatusCode     []int
		expectedDedicatedCount int
		expectedOriginalCount  int
	}{
		{
			desc:                  "without Authorization header",
			authorizations:        []string{"", "", ""},
			expectedStatusCode:    []int{http.StatusUnauthorized, http.StatusUnauthorized, http.StatusUnauthorized},
			expectedOriginalCount: 3,
		},
		{
			desc:                   "with a preauthenticated Negotiate (Kerberos) credential on the first request",
			header:                 "Authorization",
			authorizations:         []string{"Negotiate dj1jdA==", "", ""},
			expectedStatusCode:     []int{http.StatusOK, http.StatusOK, http.StatusOK},
			expectedDedicatedCount: 3,
		},
		{
			desc:                   "with a preauthenticated NTLM credential on the first request",
			header:                 "Authorization",
			authorizations:         []string{"NTLM TlRMTVNTUAAB", "", ""},
			expectedStatusCode:     []int{http.StatusOK, http.StatusOK, http.StatusOK},
			expectedDedicatedCount: 3,
		},
		{
			desc:                   "with a preauthenticated NTLM credential in Proxy-Authorization",
			header:                 "Proxy-Authorization",
			authorizations:         []string{"NTLM TlRMTVNTUAAB", "", ""},
			expectedStatusCode:     []int{http.StatusOK, http.StatusOK, http.StatusOK},
			expectedDedicatedCount: 3,
		},
		{
			desc:                   "with a challenge-first Negotiate flow in Proxy-Authorization",
			header:                 "Proxy-Authorization",
			authorizations:         []string{"", "Negotiate dj1jdA==", ""},
			expectedStatusCode:     []int{http.StatusUnauthorized, http.StatusOK, http.StatusOK},
			expectedOriginalCount:  1,
			expectedDedicatedCount: 2,
		},
		{
			desc:                   "with a challenge-first Negotiate flow",
			header:                 "Authorization",
			authorizations:         []string{"", "Negotiate dj1jdA==", ""},
			expectedStatusCode:     []int{http.StatusUnauthorized, http.StatusOK, http.StatusOK},
			expectedOriginalCount:  1,
			expectedDedicatedCount: 2,
		},
		{
			desc:                   "with a lowercase negotiate scheme",
			header:                 "Authorization",
			authorizations:         []string{"negotiate dj1jdA==", "", ""},
			expectedStatusCode:     []int{http.StatusOK, http.StatusOK, http.StatusOK},
			expectedDedicatedCount: 3,
		},
		{
			desc:                   "with a lowercase ntlm scheme",
			header:                 "Authorization",
			authorizations:         []string{"ntlm TlRMTVNTUAAB", "", ""},
			expectedStatusCode:     []int{http.StatusOK, http.StatusOK, http.StatusOK},
			expectedDedicatedCount: 3,
		},
		{
			desc:                  "with a scheme that only starts like NTLM",
			header:                "Authorization",
			authorizations:        []string{"NTLMish dj1jdA==", "", ""},
			expectedStatusCode:    []int{http.StatusUnauthorized, http.StatusUnauthorized, http.StatusUnauthorized},
			expectedOriginalCount: 3,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			origCount := 0
			dedicatedCount := 0
			rt := KerberosRoundTripper{
				new: func() http.RoundTripper {
					return roundTripperFn(func(req *http.Request) (*http.Response, error) {
						dedicatedCount++
						return &http.Response{StatusCode: http.StatusOK}, nil
					})
				},
				OriginalRoundTripper: roundTripperFn(func(req *http.Request) (*http.Response, error) {
					origCount++
					return &http.Response{StatusCode: http.StatusUnauthorized}, nil
				}),
			}

			ctx := AddTransportOnContext(t.Context())
			for i, expected := range test.expectedStatusCode {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1", http.NoBody)
				require.NoError(t, err)
				if test.authorizations[i] != "" {
					req.Header.Set(test.header, test.authorizations[i])
				}
				resp, err := rt.RoundTrip(req)
				require.NoError(t, err)
				require.Equal(t, expected, resp.StatusCode)
			}

			require.Equal(t, test.expectedOriginalCount, origCount)
			require.Equal(t, test.expectedDedicatedCount, dedicatedCount)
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

	rtManager := NewRoundTripperManager()
	rtManager.Update(map[string]*dynamic.ServersTransport{
		"insecure": {InsecureSkipVerify: true},
		"pinned": {
			ServerName: "example.com",
			RootCAs:    []traefiktls.FileOrContent{traefiktls.FileOrContent(LocalhostCert)},
		},
	})

	insecureRT, err := rtManager.Get("insecure")
	require.NoError(t, err)

	pinnedRT, err := rtManager.Get("pinned")
	require.NoError(t, err)

	// Every request below carries this context, that is they all belong to the same client connection.
	ctx := AddTransportOnContext(t.Context())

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

func TestStickyRoundTrippersStickOnlyOnce(t *testing.T) {
	var newCalls int

	owner := &KerberosRoundTripper{
		new: func() http.RoundTripper {
			newCalls++

			return http.DefaultTransport
		},
	}

	connRoundTrippers := &stickyRoundTrippers{}
	first := connRoundTrippers.stick(owner)
	second := connRoundTrippers.stick(owner)

	assert.Equal(t, 1, newCalls)
	assert.NotNil(t, first)
	assert.Same(t, first, second)
	assert.Same(t, first, connRoundTrippers.get(owner))
}

func TestKerberosRoundTripperSticksOnceOnConcurrentRequests(t *testing.T) {
	var newCalls atomic.Int32

	rt := KerberosRoundTripper{
		new: func() http.RoundTripper {
			newCalls.Add(1)

			return roundTripperFn(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK}, nil
			})
		},
		OriginalRoundTripper: roundTripperFn(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
			}, nil
		}),
	}

	ctx := AddTransportOnContext(t.Context())

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1", http.NoBody)
			assert.NoError(t, err)
			req.Header.Set("Authorization", "NTLM TlRMTVNTUAAB")

			_, err = rt.RoundTrip(req)
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	assert.EqualValues(t, 1, newCalls.Load())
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

			rtManager := NewRoundTripperManager()
			rtManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {DisableHTTP2: test.disableHTTP2}})

			roundTripper, err := rtManager.Get("default@internal")
			require.NoError(t, err)

			ctx := AddTransportOnContext(t.Context())

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, backend.URL, http.NoBody)
			require.NoError(t, err)
			req.Header.Set("Authorization", "NTLM TlRMTVNTUAAB")

			resp, err := roundTripper.RoundTrip(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)

			require.EqualValues(t, 1, backendConns.Load())

			ReleaseTransportOnContext(ctx)

			assert.Eventually(t, func() bool { return backendConns.Load() == 0 }, time.Second, 10*time.Millisecond)
		})
	}
}

func TestReleaseTransportOnContextWithoutTransport(t *testing.T) {
	assert.NotPanics(t, func() {
		ReleaseTransportOnContext(t.Context())
		ReleaseTransportOnContext(AddTransportOnContext(t.Context()))
	})
}
