package snicheck

import (
	"cmp"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/quic-go/quic-go/http3"
	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/tcp"
)

// SNICheck is an HTTP handler that checks whether the TLS connection, established for the server name,
// satisfies the TLS configuration for the host header.
type SNICheck struct {
	next           http.Handler
	routerName     string
	tlsOptionsName string
	// requirements is nil when the TLS options of the router are not resolved.
	requirements *requirements
}

// New creates a new SNICheck.
// The tlsConfig and sniStrict describe the TLS options of the router,
// a nil tlsConfig only allows connections established with these TLS options.
func New(routerName, tlsOptionsName string, tlsConfig *tls.Config, sniStrict bool, next http.Handler) *SNICheck {
	return &SNICheck{
		next:           next,
		routerName:     routerName,
		tlsOptionsName: tlsOptionsName,
		requirements:   newRequirements(tlsConfig, sniStrict),
	}
}

func (s SNICheck) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if req.TLS == nil {
		s.next.ServeHTTP(rw, req)
		return
	}

	tlsOptionsNameUsed := tcp.GetTLSOptionsName(req.Context())
	if s.tlsOptionsName == tlsOptionsNameUsed { // same TLS options, no requirements to check.
		s.next.ServeHTTP(rw, req) // passes without looking at the requirements.
		return
	}

	// A connection established with other TLS options, for example without SNI, can still satisfy the TLS options of the router.
	if err := s.requirements.check(req.TLS); err != nil {
		log.Debug().
			Str("routerName", s.routerName).
			Str("req.Host", req.Host).
			Str("req.TLS.ServerName", req.TLS.ServerName).
			Str("reason", err.Error()).
			Msgf("TLS options difference: SNI:%s, Header:%s", tlsOptionsNameUsed, s.tlsOptionsName)
		http.Error(rw, http.StatusText(http.StatusMisdirectedRequest), http.StatusMisdirectedRequest)
		return
	}

	s.next.ServeHTTP(rw, req)
}

// requirements are what a connection established with other TLS options must satisfy to reach the router.
type requirements struct {
	minVersion uint16
	maxVersion uint16
	// cipherSuites are only checked for TLS 1.2 and below, as crypto/tls ignores them for TLS 1.3.
	cipherSuites []uint16
	// curves is nil when any key exchange is allowed.
	curves []tls.CurveID
	// nextProtos is nil when any application protocol is allowed.
	nextProtos []string
	sniStrict  bool
	clientAuth tls.ClientAuthType
}

func newRequirements(tlsConfig *tls.Config, sniStrict bool) *requirements {
	if tlsConfig == nil {
		return nil
	}

	cipherSuites := tlsConfig.CipherSuites
	if len(cipherSuites) == 0 {
		// crypto/tls does not expose its default cipher suites, the secure ones are the closest superset.
		for _, suite := range tls.CipherSuites() {
			cipherSuites = append(cipherSuites, suite.ID)
		}
	}

	return &requirements{
		// Zero versions are the crypto/tls server defaults.
		minVersion:   cmp.Or(tlsConfig.MinVersion, tls.VersionTLS12),
		maxVersion:   cmp.Or(tlsConfig.MaxVersion, tls.VersionTLS13),
		cipherSuites: cipherSuites,
		curves:       tlsConfig.CurvePreferences,
		nextProtos:   tlsConfig.NextProtos,
		sniStrict:    sniStrict,
		clientAuth:   tlsConfig.ClientAuth,
	}
}

func (r *requirements) check(state *tls.ConnectionState) error {
	if r == nil {
		return errors.New("router TLS options not resolved")
	}

	// Re-verifying the client certificate presented, or not, under other TLS options is not supported.
	if r.clientAuth != tls.NoClientCert {
		return fmt.Errorf("router requires client authentication %s", r.clientAuth)
	}

	// Strict SNI refuses a server name without a matching certificate,
	// while other TLS options may have served the default certificate for it.
	if r.sniStrict {
		return errors.New("router requires strict SNI")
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
