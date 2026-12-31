package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/static"
	tcprouter "github.com/traefik/traefik/v3/pkg/server/router/tcp"
	"github.com/traefik/traefik/v3/pkg/server/service"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
)

// LocalhostCert is a PEM-encoded TLS cert with SAN IPs
// "127.0.0.1" and "[::1]", expiring at Jan 29 16:00:00 2084 GMT.
// generated from src/crypto/tls:
// go run generate_cert.go  --rsa-bits 2048 --host 127.0.0.1,::1,example.com --ca --start-date "Jan 1 00:00:00 1970" --duration=1000000h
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

func TestHTTP3AdvertisedPort(t *testing.T) {
	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:0",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
		HTTP3: &static.HTTP3Config{
			AdvertisedPort: 8080,
		},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	router.AddHTTPTLSConfig("*", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	conn, err := tls.Dial("tcp", entryPoint.listener.Addr().String(), &tls.Config{
		InsecureSkipVerify: true,
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = conn.Close()
		entryPoint.Shutdown(ctx)
	})

	// We are racing with the http3Server readiness happening in the goroutine starting the entrypoint
	time.Sleep(time.Second)

	request, err := http.NewRequest(http.MethodGet, "https://127.0.0.1:8090", nil)
	require.NoError(t, err)

	err = request.Write(conn)
	require.NoError(t, err)

	r, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)

	assert.NotContains(t, r.Header.Get("Alt-Svc"), ":8090")
	assert.Contains(t, r.Header.Get("Alt-Svc"), ":8080")
}

func TestHTTP30RTT(t *testing.T) {
	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:8090",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
		HTTP3:            &static.HTTP3Config{},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	router.AddHTTPTLSConfig("example.com", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	// We are racing with the http3Server readiness happening in the goroutine starting the entrypoint.
	time.Sleep(time.Second)

	certPool := x509.NewCertPool()
	certPool.AppendCertsFromPEM(certContent)

	tlsConf := &tls.Config{
		RootCAs:    certPool,
		ServerName: "example.com",
		NextProtos: []string{"h3"},
	}

	// Define custom cache.
	gets := make(chan string, 100)
	puts := make(chan string, 100)
	cache := newClientSessionCache(tls.NewLRUClientSessionCache(10), gets, puts)
	tlsConf.ClientSessionCache = cache

	// This first DialAddrEarly connection is here to populate the cache.
	earlyConnection, err := quic.DialAddrEarly(t.Context(), "127.0.0.1:8090", tlsConf, &quic.Config{})
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = earlyConnection.CloseWithError(0, "")
		entryPoint.Shutdown(ctx)
	})

	// wait for the handshake complete.
	<-earlyConnection.HandshakeComplete()

	// 0RTT is always false on the first connection.
	require.False(t, earlyConnection.ConnectionState().Used0RTT)

	earlyConnection, err = quic.DialAddrEarly(t.Context(), "127.0.0.1:8090", tlsConf, &quic.Config{})
	require.NoError(t, err)

	<-earlyConnection.HandshakeComplete()

	// 0RTT need to be false.
	assert.False(t, earlyConnection.ConnectionState().Used0RTT)
}

func TestHTTP3ReadTimeout(t *testing.T) {
	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()
	epConfig.RespondingTimeouts.ReadTimeout = ptypes.Duration(300 * time.Millisecond)

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:8091",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
		HTTP3:            &static.HTTP3Config{},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	bodyReadErr := make(chan error, 1)
	router.AddHTTPTLSConfig("example.com", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		_, err := io.ReadAll(req.Body)
		bodyReadErr <- err
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	t.Cleanup(func() { entryPoint.Shutdown(ctx) })

	// We are racing with the http3Server readiness happening in the goroutine starting the entrypoint.
	time.Sleep(time.Second)

	certPool := x509.NewCertPool()
	certPool.AppendCertsFromPEM(certContent)

	transport := &http3.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    certPool,
			ServerName: "example.com",
		},
		// Force the dial to our local test server regardless of the request URL's host.
		Dial: func(ctx context.Context, _ string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
			return quic.DialAddr(ctx, "127.0.0.1:8091", tlsCfg, cfg)
		},
	}
	t.Cleanup(func() { _ = transport.Close() })

	// A body that trickles one byte every 100ms — 2s total, well past the 300ms readTimeout above.
	pr, pw := io.Pipe()
	go func() {
		for range 20 {
			if _, err := pw.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		_ = pw.Close()
	}()

	req, err := http.NewRequest(http.MethodPost, "https://example.com:8091/", pr)
	require.NoError(t, err)
	req.ContentLength = -1

	start := time.Now()
	_, roundTripErr := transport.RoundTrip(req)
	elapsed := time.Since(start)

	t.Logf("RoundTrip returned after %s, err=%v", elapsed, roundTripErr)

	assert.Less(t, elapsed, time.Second)

	select {
	case err := <-bodyReadErr:
		t.Logf("server body read returned: %v", err)
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
	case <-time.After(time.Second):
		t.Fatal("server handler never observed the body read being cut off")
	}
}

func TestHTTP3StickyBackendTransport(t *testing.T) {
	const backendConnHeader = "X-Backend-Conn"

	// RemoteAddr identifies the backend connection, so the test can observe Traefik sticking a client
	// carrying an NTLM credential to a dedicated connection.
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.Header().Set(backendConnHeader, req.RemoteAddr)
	}))
	t.Cleanup(backend.Close)

	backendURL, err := url.Parse(backend.URL)
	require.NoError(t, err)

	transportManager := service.NewTransportManager(nil, false)
	transportManager.Update(map[string]*dynamic.ServersTransport{"default@internal": {}})

	roundTripper, err := transportManager.GetRoundTripper("default@internal")
	require.NoError(t, err)

	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:0",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
		HTTP3:            &static.HTTP3Config{},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	router.AddHTTPTLSConfig("example.com", &tls.Config{Certificates: []tls.Certificate{tlsCert}}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Reverse proxy the received request to the backend, keeping its Authorization header so the
		// round tripper sticks the connection as it would for a real NTLM/Kerberos backend.
		req.URL.Scheme = backendURL.Scheme
		req.URL.Host = backendURL.Host
		req.RequestURI = ""

		resp, err := roundTripper.RoundTrip(req)
		if err != nil {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		rw.Header().Set(backendConnHeader, resp.Header.Get(backendConnHeader))
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	t.Cleanup(func() { entryPoint.Shutdown(ctx) })

	// We are racing with the http3Server readiness happening in the goroutine starting the entrypoint.
	time.Sleep(time.Second)

	certPool := x509.NewCertPool()
	certPool.AppendCertsFromPEM(certContent)

	http3Addr := entryPoint.http3Server.http3conn.LocalAddr().String()

	// Each transport holds its own QUIC connection to the entrypoint.
	newClient := func() *http3.Transport {
		transport := &http3.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    certPool,
				ServerName: "example.com",
			},
			Dial: func(ctx context.Context, _ string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
				return quic.DialAddr(ctx, http3Addr, tlsCfg, cfg)
			},
		}
		t.Cleanup(func() { _ = transport.Close() })

		return transport
	}

	backendConnFor := func(transport *http3.Transport, withCredential bool) string {
		t.Helper()

		req, err := http.NewRequest(http.MethodGet, "https://example.com", http.NoBody)
		require.NoError(t, err)

		// A request carrying an NTLM/Negotiate credential is what makes the round tripper stick the connection.
		if withCredential {
			req.Header.Set("Authorization", "NTLM TlRMTVNTUA==")
		}

		resp, err := transport.RoundTrip(req)
		require.NoError(t, err)

		t.Cleanup(func() { _ = resp.Body.Close() })
		require.Equal(t, http.StatusOK, resp.StatusCode)

		return resp.Header.Get(backendConnHeader)
	}

	firstClient, secondClient, thirdClient := newClient(), newClient(), newClient()

	firstConn := backendConnFor(firstClient, false)
	firstStickyConn := backendConnFor(firstClient, true)
	firstReusedConn := backendConnFor(firstClient, false)
	secondConn := backendConnFor(secondClient, false)
	secondStickyConn := backendConnFor(secondClient, true)
	thirdStickyConn := backendConnFor(thirdClient, true)

	// The credential-carrying call moves the client onto a connection dedicated to it.
	assert.NotEqual(t, firstConn, firstStickyConn)
	// That dedicated connection is then reused even by a later credential-less call, which is what a
	// connection-bound authentication relies on.
	assert.Equal(t, firstStickyConn, firstReusedConn)
	// A client must never be served by the connection another one is stuck to.
	assert.NotEqual(t, firstStickyConn, secondConn)
	// Authenticated clients each get their own dedicated connection, never shared with one another.
	assert.NotEqual(t, firstStickyConn, secondStickyConn)
	assert.NotEqual(t, firstStickyConn, thirdStickyConn)
	assert.NotEqual(t, secondStickyConn, thirdStickyConn)
}

func TestNewHTTP3ServerTimeouts(t *testing.T) {
	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()
	epConfig.RespondingTimeouts.IdleTimeout = ptypes.Duration(42 * time.Second)

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:0",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP:             static.HTTPConfig{MaxHeaderBytes: 12345},
		HTTP2:            &static.HTTP2Config{},
		HTTP3:            &static.HTTP3Config{},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	router.AddHTTPTLSConfig("*", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	t.Cleanup(func() { entryPoint.Shutdown(ctx) })

	// We are racing with the http3Server readiness happening in the goroutine starting the entrypoint.
	time.Sleep(time.Second)

	assert.Equal(t, 42*time.Second, entryPoint.http3Server.Server.IdleTimeout)
	assert.Equal(t, 12345, entryPoint.http3Server.Server.MaxHeaderBytes)
	assert.NotNil(t, entryPoint.http3Server.Server.Handler)
}

func TestHTTP3QUICLBConnectionIDs(t *testing.T) {
	serverID := []byte{0xDE, 0xAD, 0xBE, 0xEF, 0xCA, 0xFE, 0xBA, 0xBE}
	t.Setenv("AWS_LBC_QUIC_SERVER_ID", base64.StdEncoding.EncodeToString(serverID))

	certContent, err := localhostCert.Read()
	require.NoError(t, err)

	keyContent, err := localhostKey.Read()
	require.NoError(t, err)

	tlsCert, err := tls.X509KeyPair(certContent, keyContent)
	require.NoError(t, err)

	epConfig := &static.EntryPointsTransport{}
	epConfig.SetDefaults()

	entryPoint, err := NewTCPEntryPoint(t.Context(), "foo", &static.EntryPoint{
		Address:          "127.0.0.1:0",
		Transport:        epConfig,
		ForwardedHeaders: &static.ForwardedHeaders{},
		HTTP2:            &static.HTTP2Config{},
		HTTP3:            &static.HTTP3Config{},
	}, nil, nil)
	require.NoError(t, err)

	router, err := tcprouter.NewRouter(nil)
	require.NoError(t, err)

	router.AddHTTPTLSConfig("*", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}, traefiktls.DefaultTLSConfigName)
	router.SetHTTPSHandler(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusOK)
	}), nil)

	ctx := t.Context()
	go entryPoint.Start(ctx)
	entryPoint.SwitchRouter(router)

	h3Addr := entryPoint.http3Server.http3conn.LocalAddr()

	clientConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)

	recorder := &connIDRecorder{PacketConn: clientConn}
	clientTransport := &quic.Transport{Conn: recorder}
	t.Cleanup(func() {
		_ = clientTransport.Close()
		_ = clientConn.Close()
	})

	certPool := x509.NewCertPool()
	certPool.AppendCertsFromPEM(certContent)
	tlsConf := &tls.Config{RootCAs: certPool, NextProtos: []string{http3.NextProtoH3}}

	h3Transport := &http3.Transport{
		TLSClientConfig: tlsConf,
		Dial: func(ctx context.Context, _ string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
			return clientTransport.DialEarly(ctx, h3Addr, tlsCfg, cfg)
		},
	}
	t.Cleanup(func() { _ = h3Transport.Close() })

	resp, err := (&http.Client{Transport: h3Transport}).Get("https://" + h3Addr.String())
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// The request may be coalesced with a long header packet, which the recorder skips,
	// but the client acknowledges the response in a short header packet.
	require.Eventually(t, func() bool {
		_, clientDCIDs := recorder.connIDs()
		return len(clientDCIDs) > 0
	}, 2*time.Second, 10*time.Millisecond)

	serverSCIDs, clientDCIDs := recorder.connIDs()

	require.NotEmpty(t, serverSCIDs)
	for _, scid := range serverSCIDs {
		require.Len(t, scid, quicLBConnIDLen)
		assert.Equal(t, byte(0x0F), scid[0])
		assert.Equal(t, serverID, scid[1:9])
	}

	for _, dcid := range clientDCIDs {
		assert.Equal(t, serverID, dcid[1:9])
	}

	tlsConn, err := tls.Dial("tcp", entryPoint.listener.Addr().String(), &tls.Config{RootCAs: certPool})
	require.NoError(t, err)

	request, err := http.NewRequest(http.MethodGet, "https://127.0.0.1", nil)
	require.NoError(t, err)
	require.NoError(t, request.Write(tlsConn))

	r, err := http.ReadResponse(bufio.NewReader(tlsConn), nil)
	require.NoError(t, err)
	_ = r.Body.Close()
	_ = tlsConn.Close()

	assert.Contains(t, r.Header.Get("Alt-Svc"), fmt.Sprintf(`":%d"`, h3Addr.(*net.UDPAddr).Port))

	entryPoint.Shutdown(ctx)

	// The UDP connection stays open after shutdown, so a server still handshaking would answer.
	dialCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()

	_, err = clientTransport.Dial(dialCtx, h3Addr, tlsConf, &quic.Config{})
	assert.Error(t, err)
}

func TestNewHTTP3ServerInvalidQUICLBServerID(t *testing.T) {
	t.Setenv("AWS_LBC_QUIC_SERVER_ID", "invalid")

	_, err := newHTTP3Server(t.Context(), "foo", &static.EntryPoint{
		Address: "127.0.0.1:0",
		HTTP3:   &static.HTTP3Config{},
	}, nil)
	require.ErrorContains(t, err, "invalid AWS_LBC_QUIC_SERVER_ID")
}

const quicLBConnIDLen = 17

// connIDRecorder records the connection IDs seen on the wire, which quic-go does not expose.
type connIDRecorder struct {
	net.PacketConn

	mu          sync.Mutex
	serverSCIDs [][]byte
	clientDCIDs [][]byte
}

func (c *connIDRecorder) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)

	// A long header holds the first byte, the version (4 bytes), then the length-prefixed DCID and SCID.
	if n > 6 && p[0]&0x80 != 0 {
		scidLenOffset := 6 + int(p[5])
		if scidLenOffset < n && scidLenOffset+1+int(p[scidLenOffset]) <= n {
			c.mu.Lock()
			c.serverSCIDs = append(c.serverSCIDs, bytes.Clone(p[scidLenOffset+1:scidLenOffset+1+int(p[scidLenOffset])]))
			c.mu.Unlock()
		}
	}

	return n, addr, err
}

func (c *connIDRecorder) WriteTo(p []byte, addr net.Addr) (int, error) {
	// A short header holds the DCID right after the first byte, without its length.
	if len(p) > 1+quicLBConnIDLen && p[0]&0x80 == 0 {
		c.mu.Lock()
		c.clientDCIDs = append(c.clientDCIDs, bytes.Clone(p[1:1+quicLBConnIDLen]))
		c.mu.Unlock()
	}

	return c.PacketConn.WriteTo(p, addr)
}

func (c *connIDRecorder) connIDs() (serverSCIDs, clientDCIDs [][]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.serverSCIDs), slices.Clone(c.clientDCIDs)
}

type clientSessionCache struct {
	cache tls.ClientSessionCache

	gets chan<- string
	puts chan<- string
}

func newClientSessionCache(cache tls.ClientSessionCache, gets, puts chan<- string) *clientSessionCache {
	return &clientSessionCache{
		cache: cache,
		gets:  gets,
		puts:  puts,
	}
}

var _ tls.ClientSessionCache = &clientSessionCache{}

func (c *clientSessionCache) Get(sessionKey string) (*tls.ClientSessionState, bool) {
	session, ok := c.cache.Get(sessionKey)
	c.gets <- sessionKey
	return session, ok
}

func (c *clientSessionCache) Put(sessionKey string, cs *tls.ClientSessionState) {
	c.cache.Put(sessionKey, cs)
	c.puts <- sessionKey
}
