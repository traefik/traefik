package tls

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/types"
)

func TestRequirements_Check(t *testing.T) {
	otherCA := types.FileOrContent(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: newTestPKI(t).caCert.Raw}))

	tls12 := tls.ConnectionState{
		Version:            tls.VersionTLS12,
		CipherSuite:        tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		CurveID:            tls.X25519,
		NegotiatedProtocol: "h2",
	}

	tls13 := tls.ConnectionState{
		Version:            tls.VersionTLS13,
		CipherSuite:        tls.TLS_AES_128_GCM_SHA256,
		CurveID:            tls.X25519MLKEM768,
		NegotiatedProtocol: "h2",
	}

	withState := func(state tls.ConnectionState, update func(*tls.ConnectionState)) tls.ConnectionState {
		update(&state)
		return state
	}

	mTLS := func(clientAuthType string, caFiles ...types.FileOrContent) Options {
		return Options{ClientAuth: ClientAuth{ClientAuthType: clientAuthType, CAFiles: caFiles}}
	}

	testCases := []struct {
		desc              string
		options           Options
		connectionOptions Options
		connectionState   tls.ConnectionState
		expectedErr       bool
	}{
		{
			desc:            "crypto/tls defaults",
			connectionState: tls12,
		},
		{
			desc:            "TLS version below the minimum",
			options:         Options{MinVersion: "VersionTLS13"},
			connectionState: tls12,
			expectedErr:     true,
		},
		{
			desc:            "TLS version below the default minimum",
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.Version = tls.VersionTLS11 }),
			expectedErr:     true,
		},
		{
			desc:            "TLS version above the maximum",
			options:         Options{MaxVersion: "VersionTLS12"},
			connectionState: tls13,
			expectedErr:     true,
		},
		{
			desc:            "cipher suite allowed",
			options:         Options{CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}},
			connectionState: tls12,
		},
		{
			desc:            "cipher suite not allowed",
			options:         Options{CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"}},
			connectionState: tls12,
			expectedErr:     true,
		},
		{
			desc:            "insecure cipher suite with default cipher suites",
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.CipherSuite = tls.TLS_RSA_WITH_RC4_128_SHA }),
			expectedErr:     true,
		},
		{
			desc:            "cipher suites ignored with TLS 1.3",
			options:         Options{CipherSuites: []string{"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384"}},
			connectionState: tls13,
		},
		{
			desc:            "curve allowed",
			options:         Options{CurvePreferences: []string{"X25519MLKEM768"}},
			connectionState: tls13,
		},
		{
			desc:            "curve not allowed",
			options:         Options{CurvePreferences: []string{"X25519MLKEM768"}},
			connectionState: tls12,
			expectedErr:     true,
		},
		{
			desc:            "RSA key exchange with curve preferences",
			options:         Options{CurvePreferences: []string{"X25519"}},
			connectionState: withState(tls12, func(s *tls.ConnectionState) { s.CurveID = 0 }),
		},
		{
			desc:            "ALPN protocol not allowed",
			options:         Options{ALPNProtocols: []string{"http/1.1"}},
			connectionState: tls13,
			expectedErr:     true,
		},
		{
			desc:            "HTTP/3 ALPN protocol",
			options:         Options{ALPNProtocols: []string{"h2", "http/1.1"}},
			connectionState: withState(tls13, func(s *tls.ConnectionState) { s.NegotiatedProtocol = "h3" }),
		},
		{
			desc:            "no ALPN protocol negotiated",
			options:         Options{ALPNProtocols: []string{"http/1.1"}},
			connectionState: withState(tls13, func(s *tls.ConnectionState) { s.NegotiatedProtocol = "" }),
		},
		{
			desc:              "client auth of the connection only",
			connectionOptions: mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionState:   tls13,
		},
		{
			desc:              "same client auth",
			options:           mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionOptions: mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionState:   tls13,
		},
		{
			desc:            "client auth without client auth on the connection",
			options:         mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionState: tls13,
			expectedErr:     true,
		},
		{
			desc:              "client auth with other CAs",
			options:           mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionOptions: mTLS("RequireAndVerifyClientCert", otherCA),
			connectionState:   tls13,
			expectedErr:       true,
		},
		{
			desc:              "client auth with more CAs",
			options:           mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionOptions: mTLS("RequireAndVerifyClientCert", localhostCert, otherCA),
			connectionState:   tls13,
			expectedErr:       true,
		},
		{
			desc:              "client auth with another client auth type",
			options:           mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionOptions: mTLS("VerifyClientCertIfGiven", localhostCert),
			connectionState:   tls13,
			expectedErr:       true,
		},
		{
			desc:              "client auth type defaulted from the CAs",
			options:           mTLS("", localhostCert),
			connectionOptions: mTLS("RequireAndVerifyClientCert", localhostCert),
			connectionState:   tls13,
		},
		{
			desc:              "same strict SNI",
			options:           Options{SniStrict: true},
			connectionOptions: Options{SniStrict: true},
			connectionState:   tls13,
		},
		{
			desc:            "strict SNI without strict SNI on the connection",
			options:         Options{SniStrict: true},
			connectionState: tls13,
			expectedErr:     true,
		},
		{
			desc:              "strict SNI with client auth on the connection",
			options:           Options{SniStrict: true},
			connectionOptions: Options{SniStrict: true, ClientAuth: ClientAuth{ClientAuthType: "RequestClientCert"}},
			connectionState:   tls13,
			expectedErr:       true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			manager := NewManager(nil)
			manager.UpdateConfigs(t.Context(), nil, map[string]Options{
				"router":     test.options,
				"connection": test.connectionOptions,
			}, nil)

			requirements := manager.GetRequirements("router")
			require.NotNil(t, requirements)

			connectionRequirements := manager.GetRequirements("connection")
			require.NotNil(t, connectionRequirements)

			err := requirements.Check(&test.connectionState, connectionRequirements.Fingerprint())
			if test.expectedErr {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)
		})
	}
}

func TestRequirements_Check_unresolved(t *testing.T) {
	var requirements *Requirements

	assert.Error(t, requirements.Check(&tls.ConnectionState{Version: tls.VersionTLS13}, 0))
}

func TestManager_fingerprints(t *testing.T) {
	mTLS := Options{ClientAuth: ClientAuth{CAFiles: []types.FileOrContent{localhostCert}}}

	manager := NewManager(nil)
	manager.UpdateConfigs(t.Context(), nil, map[string]Options{
		"default": {},
		"alpha":   mTLS,
		"beta":    mTLS,
	}, nil)

	defaultFingerprint := manager.GetRequirements("default").Fingerprint()
	alphaFingerprint := manager.GetRequirements("alpha").Fingerprint()
	assert.NotZero(t, defaultFingerprint)
	assert.NotEqual(t, defaultFingerprint, alphaFingerprint)
	assert.Equal(t, alphaFingerprint, manager.GetRequirements("beta").Fingerprint())

	// A connection established before the reload keeps the fingerprint of its settings,
	// which other settings must not get.
	manager.UpdateConfigs(t.Context(), nil, map[string]Options{
		"default": mTLS,
		"alpha":   {SniStrict: true},
	}, nil)

	assert.Equal(t, alphaFingerprint, manager.GetRequirements("default").Fingerprint())
	assert.NotEqual(t, defaultFingerprint, manager.GetRequirements("alpha").Fingerprint())
	assert.NotEqual(t, alphaFingerprint, manager.GetRequirements("alpha").Fingerprint())
}

// TestManager_caFileChangedAfterReload checks that the handshake verifies the CAs the fingerprint describes,
// when a CA file changes on disk between the reload and the build of the routers.
func TestManager_caFileChangedAfterReload(t *testing.T) {
	pkiA, pkiB := newTestPKI(t), newTestPKI(t)
	caA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pkiA.caCert.Raw})
	caB := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pkiB.caCert.Raw})

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caPath, caA, 0o600))

	manager := NewManager(nil)
	manager.UpdateConfigs(t.Context(), nil, map[string]Options{
		"default": {},
		"alpha":   {ClientAuth: ClientAuth{CAFiles: []types.FileOrContent{types.FileOrContent(caPath)}}},
		"beta":    {ClientAuth: ClientAuth{CAFiles: []types.FileOrContent{types.FileOrContent(caA)}}},
	}, nil)

	require.NoError(t, os.WriteFile(caPath, caB, 0o600))

	alphaConfig, err := manager.Get(DefaultTLSStoreName, "alpha")
	require.NoError(t, err)

	leafB, err := x509.ParseCertificate(pkiB.newLeafCertDER(t, []string{"client"}, nil))
	require.NoError(t, err)

	_, err = leafB.Verify(x509.VerifyOptions{Roots: alphaConfig.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	assert.Error(t, err)
	assert.Equal(t, manager.GetRequirements("beta").Fingerprint(), manager.GetRequirements("alpha").Fingerprint())
}

// TestRequirements_optionsFields fails when the TLS options gain a field,
// which the requirements must then handle, or explicitly ignore, before a connection established with other TLS options reaches a router.
func TestRequirements_optionsFields(t *testing.T) {
	handled := map[reflect.Type][]string{
		reflect.TypeFor[Options](): {
			"MinVersion",
			"MaxVersion",
			"CipherSuites",
			"CurvePreferences",
			"ClientAuth",
			"SniStrict",
			"ALPNProtocols",
			// The session tickets only change how a connection is resumed, not what a resumed connection meets.
			"DisableSessionTickets",
			// Ineffective since Go 1.17.
			"PreferServerCipherSuites",
		},
		reflect.TypeFor[ClientAuth](): {
			"CAFiles",
			"ClientAuthType",
		},
	}

	for typ, fields := range handled {
		t.Run(typ.Name(), func(t *testing.T) {
			var actual []string
			for field := range typ.Fields() {
				actual = append(actual, field.Name)
			}

			slices.Sort(actual)
			slices.Sort(fields)
			assert.Equal(t, fields, actual)
		})
	}
}
