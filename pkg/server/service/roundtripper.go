package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/traefik/traefik/v2/pkg/config/dynamic"
	"github.com/traefik/traefik/v2/pkg/log"
	traefiktls "github.com/traefik/traefik/v2/pkg/tls"
)

// RoundTripperManager handles roundtripper for the reverse proxy.
type RoundTripperManager struct {
	rtLock        sync.RWMutex
	roundTrippers map[string]http.RoundTripper
	configs       map[string]*dynamic.ServersTransport
}

// NewRoundTripperManager creates a new RoundTripperManager.
func NewRoundTripperManager() *RoundTripperManager {
	return &RoundTripperManager{
		roundTrippers: make(map[string]http.RoundTripper),
		configs:       make(map[string]*dynamic.ServersTransport),
	}
}

// Update updates the roundtrippers configurations.
func (r *RoundTripperManager) Update(newConfigs map[string]*dynamic.ServersTransport) {
	r.rtLock.Lock()
	defer r.rtLock.Unlock()

	for configName, config := range r.configs {
		newConfig, ok := newConfigs[configName]
		if !ok {
			delete(r.configs, configName)
			delete(r.roundTrippers, configName)
			continue
		}

		if reflect.DeepEqual(newConfig, config) {
			continue
		}

		rt, err := createRoundTripper(newConfig)
		if err != nil {
			// Without a round tripper, the routers using this servers transport are in error,
			// instead of contacting the backends without the configured TLS settings.
			log.WithoutContext().Errorf("Could not configure HTTP Transport %s: %v", configName, err)
			delete(r.roundTrippers, configName)
			continue
		}

		if !traefiktls.IsPostQuantumOnly(newConfig.MinVersion, newConfig.CurvePreferences) {
			log.WithoutContext().Warnf("Servers transport %q: the connections can use a key exchange that is not post-quantum, "+
				"and is exposed to \"harvest now, decrypt later\" attacks. "+
				"To only allow post-quantum key exchanges, set minVersion to VersionTLS13, "+
				"and only use X25519MLKEM768, SecP256r1MLKEM768, SecP384r1MLKEM1024 or MLKEM1024 in curvePreferences.", configName)
		}

		r.roundTrippers[configName] = rt
	}

	for newConfigName, newConfig := range newConfigs {
		if _, ok := r.configs[newConfigName]; ok {
			continue
		}

		rt, err := createRoundTripper(newConfig)
		if err != nil {
			log.WithoutContext().Errorf("Could not configure HTTP Transport %s: %v", newConfigName, err)
			continue
		}

		if !traefiktls.IsPostQuantumOnly(newConfig.MinVersion, newConfig.CurvePreferences) {
			log.WithoutContext().Warnf("Servers transport %q: the connections can use a key exchange that is not post-quantum, "+
				"and is exposed to \"harvest now, decrypt later\" attacks. "+
				"To only allow post-quantum key exchanges, set minVersion to VersionTLS13, "+
				"and only use X25519MLKEM768, SecP256r1MLKEM768, SecP384r1MLKEM1024 or MLKEM1024 in curvePreferences.", newConfigName)
		}

		r.roundTrippers[newConfigName] = rt
	}

	r.configs = newConfigs
}

// Get get a roundtripper by name.
func (r *RoundTripperManager) Get(name string) (http.RoundTripper, error) {
	if len(name) == 0 {
		name = "default@internal"
	}

	r.rtLock.RLock()
	defer r.rtLock.RUnlock()

	if rt, ok := r.roundTrippers[name]; ok {
		return rt, nil
	}

	return nil, fmt.Errorf("servers transport not found %s", name)
}

// createRoundTripper creates an http.RoundTripper configured with the Transport configuration settings.
// For the settings that can't be configured in Traefik it uses the default http.Transport settings.
// An exception to this is the MaxIdleConns setting as we only provide the option MaxIdleConnsPerHost in Traefik at this point in time.
// Setting this value to the default of 100 could lead to confusing behavior and backwards compatibility issues.
func createRoundTripper(cfg *dynamic.ServersTransport) (http.RoundTripper, error) {
	if cfg == nil {
		return nil, errors.New("no transport configuration given")
	}

	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	if cfg.ForwardingTimeouts != nil {
		dialer.Timeout = time.Duration(cfg.ForwardingTimeouts.DialTimeout)
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ReadBufferSize:        64 * 1024,
		WriteBufferSize:       64 * 1024,
	}

	if cfg.ForwardingTimeouts != nil {
		transport.ResponseHeaderTimeout = time.Duration(cfg.ForwardingTimeouts.ResponseHeaderTimeout)
		transport.IdleConnTimeout = time.Duration(cfg.ForwardingTimeouts.IdleConnTimeout)
		// The forwarding timeout names come from the x/net/http2.Transport fields (ReadIdleTimeout/PingTimeout),
		// which were used to configure the HTTP/2 health checks before the net/http native support (Go 1.24).
		// HTTP2Config.SendPingTimeout carries the same semantics as ReadIdleTimeout:
		// the delay without any frame received on a connection after which a ping health check is sent.
		// The field was renamed when the HTTP/2 configuration moved to net/http, see https://go.dev/issue/67813.
		// The HTTP2 config does not enable HTTP2 protocol.
		transport.HTTP2 = &http.HTTP2Config{
			SendPingTimeout: time.Duration(cfg.ForwardingTimeouts.ReadIdleTimeout),
			PingTimeout:     time.Duration(cfg.ForwardingTimeouts.PingTimeout),
		}
	}

	if cfg.InsecureSkipVerify || len(cfg.RootCAs) > 0 || len(cfg.ServerName) > 0 || len(cfg.Certificates) > 0 || cfg.PeerCertURI != "" {
		transport.TLSClientConfig = &tls.Config{
			ServerName:         cfg.ServerName,
			InsecureSkipVerify: cfg.InsecureSkipVerify,
			RootCAs:            createRootCACertPool(cfg.RootCAs),
			Certificates:       cfg.Certificates.GetCertificates(),
		}

		if cfg.PeerCertURI != "" {
			transport.TLSClientConfig.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				return traefiktls.VerifyPeerCertificate(cfg.PeerCertURI, transport.TLSClientConfig, rawCerts)
			}
		}
	}

	if len(cfg.CipherSuites) > 0 || cfg.MinVersion != "" || cfg.MaxVersion != "" || len(cfg.CurvePreferences) > 0 {
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		}

		for _, cipher := range cfg.CipherSuites {
			cipherID, exists := traefiktls.CipherSuites[cipher]
			if !exists {
				return nil, fmt.Errorf("invalid CipherSuite: %s", cipher)
			}
			transport.TLSClientConfig.CipherSuites = append(transport.TLSClientConfig.CipherSuites, cipherID)
		}

		if cfg.MinVersion != "" {
			minVersion, exists := traefiktls.MinVersion[cfg.MinVersion]
			if !exists {
				return nil, fmt.Errorf("invalid TLS minimum version: %s", cfg.MinVersion)
			}
			transport.TLSClientConfig.MinVersion = minVersion
		}

		if cfg.MaxVersion != "" {
			maxVersion, exists := traefiktls.MaxVersion[cfg.MaxVersion]
			if !exists {
				return nil, fmt.Errorf("invalid TLS maximum version: %s", cfg.MaxVersion)
			}
			transport.TLSClientConfig.MaxVersion = maxVersion
		}

		if cfg.MaxVersion != "" && transport.TLSClientConfig.MinVersion > transport.TLSClientConfig.MaxVersion {
			return nil, fmt.Errorf("TLS minimum version %s is above the maximum version %s", cfg.MinVersion, cfg.MaxVersion)
		}

		for _, curve := range cfg.CurvePreferences {
			curveID, exists := traefiktls.CurveIDs[curve]
			if !exists {
				return nil, fmt.Errorf("invalid CurveID in curvePreferences: %s", curve)
			}
			transport.TLSClientConfig.CurvePreferences = append(transport.TLSClientConfig.CurvePreferences, curveID)
		}
	}

	// Return directly HTTP/1.1 transport when HTTP/2 is disabled
	if cfg.DisableHTTP2 {
		return &KerberosRoundTripper{
			OriginalRoundTripper: transport,
			new: func() http.RoundTripper {
				return transport.Clone()
			},
		}, nil
	}

	rt := newSmartRoundTripper(transport)

	return &KerberosRoundTripper{
		OriginalRoundTripper: rt,
		new: func() http.RoundTripper {
			return rt.Clone()
		},
	}, nil
}

type KerberosRoundTripper struct {
	new                  func() http.RoundTripper
	OriginalRoundTripper http.RoundTripper
}

// NewKerberosRoundTripper creates a KerberosRoundTripper sharing original between client connections,
// and calling newRoundTripper to create the round tripper dedicated to a client connection.
func NewKerberosRoundTripper(original http.RoundTripper, newRoundTripper func() http.RoundTripper) *KerberosRoundTripper {
	return &KerberosRoundTripper{
		new:                  newRoundTripper,
		OriginalRoundTripper: original,
	}
}

// stickyRoundTrippers is keyed by owner, as there is one KerberosRoundTripper per ServersTransport and a dedicated
// round tripper carries the whole transport configuration (TLS client configuration, timeouts, connection pool) of
// the ServersTransport that created it, hence cannot be shared with another one.
// The map is lazily allocated, as most client connections never reach a Kerberos or NTLM backend.
type stickyRoundTrippers struct {
	mu            sync.Mutex
	roundTrippers map[*KerberosRoundTripper]http.RoundTripper
}

func (s *stickyRoundTrippers) get(owner *KerberosRoundTripper) http.RoundTripper {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.roundTrippers[owner]
}

// stick returns the dedicated round tripper for the given owner, creating and storing it on the first call
// and returning the existing one afterwards. It keeps the round tripper already stored, as concurrent requests
// on the same client connection (HTTP/2 streams) can race on the same owner, and replacing an in-use round
// tripper would orphan the backend connections it holds.
func (s *stickyRoundTrippers) stick(owner *KerberosRoundTripper) http.RoundTripper {
	s.mu.Lock()
	defer s.mu.Unlock()

	if roundTripper, ok := s.roundTrippers[owner]; ok {
		return roundTripper
	}

	roundTripper := owner.new()

	if s.roundTrippers == nil {
		s.roundTrippers = make(map[*KerberosRoundTripper]http.RoundTripper)
	}
	s.roundTrippers[owner] = roundTripper

	return roundTripper
}

// release closes the idle backend connections of the dedicated round trippers, as nothing else does once their
// client connection is closed: they would stay open until their idle timeout, and as each client connection has its
// own pool, maxIdleConnsPerHost does not bound them.
func (s *stickyRoundTrippers) release() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, roundTripper := range s.roundTrippers {
		if closer, ok := roundTripper.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}

	s.roundTrippers = nil
}

type transportKeyType string

var transportKey transportKeyType = "transport"

func AddTransportOnContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, transportKey, &stickyRoundTrippers{})
}

// ReleaseTransportOnContext releases the round trippers dedicated to the client connection of the given context.
// It must be called once that connection is closed.
func ReleaseTransportOnContext(ctx context.Context) {
	if connRoundTrippers, ok := ctx.Value(transportKey).(*stickyRoundTrippers); ok {
		connRoundTrippers.release()
	}
}

func (k *KerberosRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	connRoundTrippers, ok := request.Context().Value(transportKey).(*stickyRoundTrippers)
	if !ok {
		// This should never happen, as the context is set in the entrypoint handler,
		// but we fall back to the original round tripper to avoid panics.
		return k.OriginalRoundTripper.RoundTrip(request)
	}

	// Once a dedicated round tripper has been stuck for this owner, every subsequent request on the same
	// client connection reuses it, whether it is a concurrent request (HTTP/2 streams) or a later
	// credential-less request relying on the connection-bound NTLM/Kerberos authentication.
	if roundTripper := connRoundTrippers.get(k); roundTripper != nil {
		return roundTripper.RoundTrip(request)
	}

	// NTLM and Kerberos (Negotiate) are connection-bound authentication schemes: the request carrying
	// the credential authenticates the backend connection it is dispatched on, and the backend
	// keeps that connection bound to the authenticated identity for reuse.
	// Such a request must never be dispatched through the shared OriginalRoundTripper, otherwise the
	// now authenticated connection would stay in the globally shared pool where an unrelated frontend
	// connection could later be handed the same socket and inherit the identity.
	// Proxy-Authorization is checked as well, as ForwardAuth forwards it to the auth server.
	if containsNTLMorNegotiate(request.Header.Values("Authorization")) ||
		containsNTLMorNegotiate(request.Header.Values("Proxy-Authorization")) {
		roundTripper := connRoundTrippers.stick(k)
		return roundTripper.RoundTrip(request)
	}

	return k.OriginalRoundTripper.RoundTrip(request)
}

func containsNTLMorNegotiate(h []string) bool {
	return slices.ContainsFunc(h, func(s string) bool {
		// RFC 9110 section 11.1 defines the auth-scheme as case-insensitive,
		// hence a credential or challenge is matched on its scheme token whatever its case.
		scheme, _, _ := strings.Cut(s, " ")
		return strings.EqualFold(scheme, "NTLM") || strings.EqualFold(scheme, "Negotiate")
	})
}

func createRootCACertPool(rootCAs []traefiktls.FileOrContent) *x509.CertPool {
	if len(rootCAs) == 0 {
		return nil
	}

	roots := x509.NewCertPool()

	for _, cert := range rootCAs {
		certContent, err := cert.Read()
		if err != nil {
			log.WithoutContext().Error("Error while read RootCAs", err)
			continue
		}
		roots.AppendCertsFromPEM(certContent)
	}

	return roots
}
