package tls

import (
	"cmp"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/quic-go/quic-go/http3"
)

// Fingerprint identifies the client authentication and strict SNI settings of TLS options.
// The TLS manager gives the same fingerprint to the same settings, compared byte for byte,
// as the CAs of an option can come from a less trusted party, such as a tenant secret, who must not be able to match the fingerprint of other settings.
// The zero value matches no settings.
type Fingerprint uint64

// Requirements are what a connection established with other TLS options must meet to reach a router with these TLS options.
type Requirements struct {
	minVersion uint16
	maxVersion uint16
	// cipherSuites are only checked below TLS 1.3, as crypto/tls ignores them for TLS 1.3.
	cipherSuites []uint16
	// curves is nil when any key exchange is allowed.
	curves []tls.CurveID
	// nextProtos is nil when any application protocol is allowed.
	nextProtos []string
	// verifiesClient is true when the TLS options check the client certificate or the server name during the handshake,
	// which a connection established with other TLS options only met if their fingerprints are the same.
	verifiesClient bool
	// settings are the client authentication and strict SNI settings, from which the TLS manager derives the fingerprint.
	settings    string
	fingerprint Fingerprint
}

// buildOptions builds the TLS config and the requirements of the TLS options from a single read of their CA files,
// so that the fingerprint describes the CAs the handshake verifies, even when a CA file changes on disk.
func buildOptions(options Options) (*tls.Config, *Requirements, error) {
	caFiles := make([][]byte, 0, len(options.ClientAuth.CAFiles))
	for _, caFile := range options.ClientAuth.CAFiles {
		data, err := caFile.Read()
		if err != nil {
			return nil, nil, err
		}

		caFiles = append(caFiles, data)
	}

	conf, err := buildTLSConfig(options, caFiles)
	if err != nil {
		return nil, nil, err
	}

	cipherSuites := conf.CipherSuites
	if len(cipherSuites) == 0 {
		// crypto/tls does not expose its default cipher suites, the secure ones are the closest superset.
		for _, suite := range tls.CipherSuites() {
			cipherSuites = append(cipherSuites, suite.ID)
		}
	}

	return conf, &Requirements{
		// Zero versions are the crypto/tls server defaults.
		minVersion:     cmp.Or(conf.MinVersion, tls.VersionTLS12),
		maxVersion:     cmp.Or(conf.MaxVersion, tls.VersionTLS13),
		cipherSuites:   cipherSuites,
		curves:         conf.CurvePreferences,
		nextProtos:     conf.NextProtos,
		verifiesClient: conf.ClientAuth != tls.NoClientCert || options.SniStrict,
		settings:       clientSettings(options.SniStrict, conf.ClientAuth, caFiles),
	}, nil
}

func clientSettings(sniStrict bool, clientAuth tls.ClientAuthType, caFiles [][]byte) string {
	settings := []byte{byte(clientAuth), 0}
	if sniStrict {
		settings[1] = 1
	}

	for _, data := range caFiles {
		// The length prefix keeps the boundaries between CAs.
		settings = binary.BigEndian.AppendUint64(settings, uint64(len(data)))
		settings = append(settings, data...)
	}

	return string(settings)
}

// Fingerprint returns the fingerprint of the client authentication and strict SNI settings.
func (r *Requirements) Fingerprint() Fingerprint {
	if r == nil {
		return 0
	}

	return r.fingerprint
}

// Check returns an error when the connection, established with the TLS options of the given fingerprint, does not meet the requirements.
func (r *Requirements) Check(state *tls.ConnectionState, fingerprint Fingerprint) error {
	if r == nil {
		return errors.New("router TLS options not resolved")
	}

	if r.verifiesClient && fingerprint != r.fingerprint {
		return errors.New("connection established with other client authentication or strict SNI settings")
	}

	if state.Version < r.minVersion || state.Version > r.maxVersion {
		return fmt.Errorf("TLS version %s not allowed", tls.VersionName(state.Version))
	}

	if state.Version < tls.VersionTLS13 && !slices.Contains(r.cipherSuites, state.CipherSuite) {
		return fmt.Errorf("cipher suite %s not allowed", tls.CipherSuiteName(state.CipherSuite))
	}

	// RSA key exchange negotiates no curve.
	if len(r.curves) > 0 && state.CurveID != 0 && !slices.Contains(r.curves, state.CurveID) {
		return fmt.Errorf("curve %s not allowed", state.CurveID)
	}

	// The HTTP/3 server negotiates h3 whatever the ALPN protocols of the TLS options.
	if len(r.nextProtos) > 0 && state.NegotiatedProtocol != "" && state.NegotiatedProtocol != http3.NextProtoH3 &&
		!slices.Contains(r.nextProtos, state.NegotiatedProtocol) {
		return fmt.Errorf("ALPN protocol %q not allowed", state.NegotiatedProtocol)
	}

	return nil
}
