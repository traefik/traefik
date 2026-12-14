package snicheck

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/traefik/traefik/v3/pkg/tcp"
)

func TestSNICheck(t *testing.T) {
	tls12 := tls.ConnectionState{
		Version:            tls.VersionTLS12,
		CipherSuite:        tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		CurveID:            tls.X25519,
		NegotiatedProtocol: "h2",
		ServerName:         "beta.example.com",
	}

	tls13 := tls.ConnectionState{
		Version:            tls.VersionTLS13,
		CipherSuite:        tls.TLS_AES_128_GCM_SHA256,
		CurveID:            tls.X25519MLKEM768,
		NegotiatedProtocol: "h2",
		ServerName:         "beta.example.com",
	}

	withState := func(state tls.ConnectionState, update func(*tls.ConnectionState)) tls.ConnectionState {
		update(&state)
		return state
	}

	testCases := []struct {
		desc            string
		tlsConfig       *tls.Config
		sniStrict       bool
		tlsOptionsName  string
		connectionState tls.ConnectionState
		expectedStatus  int
	}{
		{
			desc:            "same TLS options name",
			tlsOptionsName:  "alpha",
			connectionState: tls12,
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "unresolved TLS config",
			connectionState: tls13,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "crypto/tls defaults",
			tlsConfig:       &tls.Config{},
			connectionState: tls12,
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "TLS version below the minimum",
			tlsConfig:       &tls.Config{MinVersion: tls.VersionTLS13},
			connectionState: tls12,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "TLS version below the default minimum",
			tlsConfig:       &tls.Config{},
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.Version = tls.VersionTLS11 }),
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "TLS version above the maximum",
			tlsConfig:       &tls.Config{MaxVersion: tls.VersionTLS12},
			connectionState: tls13,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "cipher suite allowed",
			tlsConfig:       &tls.Config{CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}},
			connectionState: tls12,
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "cipher suite not allowed",
			tlsConfig:       &tls.Config{CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384}},
			connectionState: tls12,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "insecure cipher suite with default cipher suites",
			tlsConfig:       &tls.Config{},
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.CipherSuite = tls.TLS_RSA_WITH_RC4_128_SHA }),
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "cipher suites ignored with TLS 1.3",
			tlsConfig:       &tls.Config{CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384}},
			connectionState: tls13,
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "curve allowed",
			tlsConfig:       &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}},
			connectionState: tls13,
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "curve not allowed",
			tlsConfig:       &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}},
			connectionState: tls12,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "RSA key exchange with curve preferences",
			tlsConfig:       &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}},
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.CurveID = 0 }),
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "ALPN protocol not allowed",
			tlsConfig:       &tls.Config{NextProtos: []string{"http/1.1"}},
			connectionState: tls13,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "HTTP/3 ALPN protocol",
			tlsConfig:       &tls.Config{NextProtos: []string{"h2", "http/1.1"}},
			connectionState: withState(tls13, func(s *tls.ConnectionState) { s.NegotiatedProtocol = "h3" }),
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "no ALPN protocol negotiated",
			tlsConfig:       &tls.Config{NextProtos: []string{"http/1.1"}},
			connectionState: withState(tls13, func(s *tls.ConnectionState) { s.NegotiatedProtocol = "" }),
			expectedStatus:  http.StatusOK,
		},
		{
			desc:            "client certificate requested",
			tlsConfig:       &tls.Config{ClientAuth: tls.VerifyClientCertIfGiven},
			connectionState: tls13,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "strict SNI with a server name",
			tlsConfig:       &tls.Config{},
			sniStrict:       true,
			connectionState: tls13,
			expectedStatus:  http.StatusMisdirectedRequest,
		},
		{
			desc:            "strict SNI without server name",
			tlsConfig:       &tls.Config{},
			sniStrict:       true,
			connectionState: withState(tls13, func(s *tls.ConnectionState) { s.ServerName = "" }),
			expectedStatus:  http.StatusMisdirectedRequest,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			next := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {})
			handler := New("alpha", "alpha", test.tlsConfig, test.sniStrict, next)

			req := httptest.NewRequest(http.MethodGet, "https://alpha.example.com", nil)
			req.TLS = &test.connectionState
			req = req.WithContext(tcp.AddTLSOptionsNameInContext(req.Context(), test.tlsOptionsName))

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			assert.Equal(t, test.expectedStatus, recorder.Code)
		})
	}
}
