package snicheck

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

func TestSNICheck(t *testing.T) {
	tlsManager := traefiktls.NewManager(nil)
	tlsManager.UpdateConfigs(t.Context(), nil, map[string]traefiktls.Options{
		"default": {},
		"alpha":   {MinVersion: "VersionTLS13"},
		"strict":  {SniStrict: true},
	}, nil)

	testCases := []struct {
		desc                 string
		routerOptions        string
		connectionOptions    string
		connectionVersion    uint16
		resolvedRequirements bool
		expectedStatus       int
	}{
		{
			desc:                 "same TLS options",
			routerOptions:        "alpha",
			connectionOptions:    "alpha",
			connectionVersion:    tls.VersionTLS12,
			resolvedRequirements: false,
			expectedStatus:       http.StatusOK,
		},
		{
			desc:                 "unresolved TLS options",
			routerOptions:        "alpha",
			connectionOptions:    "default",
			connectionVersion:    tls.VersionTLS13,
			resolvedRequirements: false,
			expectedStatus:       http.StatusMisdirectedRequest,
		},
		{
			desc:                 "other TLS options met",
			routerOptions:        "alpha",
			connectionOptions:    "default",
			connectionVersion:    tls.VersionTLS13,
			resolvedRequirements: true,
			expectedStatus:       http.StatusOK,
		},
		{
			desc:                 "other TLS options not met",
			routerOptions:        "alpha",
			connectionOptions:    "default",
			connectionVersion:    tls.VersionTLS12,
			resolvedRequirements: true,
			expectedStatus:       http.StatusMisdirectedRequest,
		},
		{
			desc:                 "other TLS options with other strict SNI",
			routerOptions:        "strict",
			connectionOptions:    "default",
			connectionVersion:    tls.VersionTLS13,
			resolvedRequirements: true,
			expectedStatus:       http.StatusMisdirectedRequest,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var requirements *traefiktls.Requirements
			if test.resolvedRequirements {
				requirements = tlsManager.GetRequirements(test.routerOptions)
				require.NotNil(t, requirements)
			}

			next := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {})
			handler := New("router", test.routerOptions, requirements, next)

			req := httptest.NewRequest(http.MethodGet, "https://alpha.example.com", nil)
			req.TLS = &tls.ConnectionState{
				Version:            test.connectionVersion,
				CipherSuite:        tls.TLS_AES_128_GCM_SHA256,
				NegotiatedProtocol: "h2",
			}
			fingerprint := tlsManager.GetRequirements(test.connectionOptions).Fingerprint()
			req = req.WithContext(tcp.AddTLSOptionsInContext(req.Context(), test.connectionOptions, fingerprint))

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			assert.Equal(t, test.expectedStatus, recorder.Code)
		})
	}
}
