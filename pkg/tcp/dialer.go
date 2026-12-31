package tcp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"reflect"
	"sync"
	"time"

	"github.com/pires/go-proxyproto"
	"github.com/rs/zerolog/log"
	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
	"github.com/traefik/traefik/v3/pkg/types"
)

// ClientConn is the interface that provides information about the client connection.
type ClientConn interface {
	// LocalAddr returns the local network address, if known.
	LocalAddr() net.Addr

	// RemoteAddr returns the remote network address, if known.
	RemoteAddr() net.Addr
}

// Dialer is an interface to dial a network connection, with support for PROXY protocol and termination delay.
type Dialer interface {
	Dial(network, addr string, clientConn ClientConn) (c net.Conn, err error)
	DialContext(ctx context.Context, network, addr string, clientConn ClientConn) (c net.Conn, err error)
	TerminationDelay() time.Duration
}

type tcpDialer struct {
	dialer           *net.Dialer
	terminationDelay time.Duration
	proxyProtocol    *dynamic.ProxyProtocol
}

// TerminationDelay returns the termination delay duration.
func (d tcpDialer) TerminationDelay() time.Duration {
	return d.terminationDelay
}

// Dial dials a network connection and optionally sends a PROXY protocol header.
func (d tcpDialer) Dial(network, addr string, clientConn ClientConn) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr, clientConn)
}

// DialContext dials a network connection and optionally sends a PROXY protocol header, with context.
func (d tcpDialer) DialContext(ctx context.Context, network, addr string, clientConn ClientConn) (net.Conn, error) {
	conn, err := d.dialer.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}

	if d.proxyProtocol != nil && !d.proxyProtocol.AfterTLSHandshake {
		if err := d.writeProxyProtocolHeader(conn, clientConn); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	return conn, nil
}

func (d tcpDialer) writeProxyProtocolHeader(conn net.Conn, clientConn ClientConn) error {
	if d.proxyProtocol == nil || clientConn == nil || d.proxyProtocol.Version < 1 || d.proxyProtocol.Version > 2 {
		return nil
	}

	header := proxyproto.HeaderProxyFromAddrs(byte(d.proxyProtocol.Version), clientConn.RemoteAddr(), clientConn.LocalAddr())
	if _, err := header.WriteTo(conn); err != nil {
		return fmt.Errorf("writing PROXY Protocol header: %w", err)
	}

	return nil
}

type tcpTLSDialer struct {
	tcpDialer

	tlsConfig *tls.Config
}

// Dial dials a network connection with the wrapped tcpDialer and performs a TLS handshake.
func (d tcpTLSDialer) Dial(network, addr string, clientConn ClientConn) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr, clientConn)
}

// DialContext dials a network connection with the wrapped tcpDialer and performs a TLS handshake, with context.
func (d tcpTLSDialer) DialContext(ctx context.Context, network, addr string, clientConn ClientConn) (net.Conn, error) {
	conn, err := d.tcpDialer.DialContext(ctx, network, addr, clientConn)
	if err != nil {
		return nil, err
	}

	// Now perform TLS handshake on the connection
	tlsConn := tls.Client(conn, d.tlsConfig)
	if err := tlsConn.Handshake(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("TLS handshake failed: %w", err)
	}

	if d.proxyProtocol != nil && d.proxyProtocol.AfterTLSHandshake {
		if err := d.writeProxyProtocolHeader(tlsConn, clientConn); err != nil {
			_ = tlsConn.Close()
			return nil, err
		}
	}

	return tlsConn, nil
}

// SpiffeX509Source allows retrieving a x509 SVID and bundle.
type SpiffeX509Source interface {
	x509svid.Source
	x509bundle.Source
}

// DialerManager handles dialer for the reverse proxy.
type DialerManager struct {
	serversTransportsMu sync.RWMutex
	serversTransports   map[string]*dynamic.TCPServersTransport
	spiffeX509Source    SpiffeX509Source
}

// NewDialerManager creates a new DialerManager.
func NewDialerManager(spiffeX509Source SpiffeX509Source) *DialerManager {
	return &DialerManager{
		serversTransports: make(map[string]*dynamic.TCPServersTransport),
		spiffeX509Source:  spiffeX509Source,
	}
}

// Update updates the TCP serversTransport configurations.
func (d *DialerManager) Update(configs map[string]*dynamic.TCPServersTransport) {
	d.serversTransportsMu.Lock()
	defer d.serversTransportsMu.Unlock()

	for name, config := range configs {
		// Without a TLS configuration, the servers transport does not connect to the servers over TLS.
		if config == nil || config.TLS == nil || reflect.DeepEqual(d.serversTransports[name], config) {
			continue
		}

		if !traefiktls.IsPostQuantumOnly(config.TLS.MinVersion, config.TLS.CurvePreferences) {
			log.Warn().Msgf("TCP servers transport %q: the connections can use a key exchange that is not post-quantum, "+
				"and is exposed to \"harvest now, decrypt later\" attacks. "+
				"To only allow post-quantum key exchanges, set minVersion to VersionTLS13, "+
				"and only use X25519MLKEM768, SecP256r1MLKEM768, SecP384r1MLKEM1024 or MLKEM1024 in curvePreferences.", name)
		}
	}

	d.serversTransports = configs
}

// Build builds a dialer by name.
func (d *DialerManager) Build(config *dynamic.TCPServersLoadBalancer, isTLS bool) (Dialer, error) {
	name := "default@internal"
	if config.ServersTransport != "" {
		name = config.ServersTransport
	}

	var st *dynamic.TCPServersTransport
	d.serversTransportsMu.RLock()
	st, ok := d.serversTransports[name]
	d.serversTransportsMu.RUnlock()
	if !ok || st == nil {
		return nil, fmt.Errorf("no transport configuration found for %q", name)
	}

	// Handle TerminationDelay and ProxyProtocol deprecated options.
	var terminationDelay ptypes.Duration
	if config.TerminationDelay != nil {
		terminationDelay = ptypes.Duration(*config.TerminationDelay)
	}
	proxyProtocol := config.ProxyProtocol

	if config.ServersTransport != "" {
		terminationDelay = st.TerminationDelay
		proxyProtocol = st.ProxyProtocol
	}

	if proxyProtocol != nil && (proxyProtocol.Version < 1 || proxyProtocol.Version > 2) {
		return nil, fmt.Errorf("unknown proxyProtocol version: %d", proxyProtocol.Version)
	}

	var tlsConfig *tls.Config
	if st.TLS != nil {
		var err error
		tlsConfig, err = d.createTLSConfig(st.TLS)
		if err != nil {
			return nil, err
		}
	}

	dialer := tcpDialer{
		dialer: &net.Dialer{
			Timeout:   time.Duration(st.DialTimeout),
			KeepAlive: time.Duration(st.DialKeepAlive),
		},
		terminationDelay: time.Duration(terminationDelay),
		proxyProtocol:    proxyProtocol,
	}

	if !isTLS {
		return dialer, nil
	}
	return tcpTLSDialer{dialer, tlsConfig}, nil
}

func (d *DialerManager) createTLSConfig(cfg *dynamic.TLSClientConfig) (*tls.Config, error) {
	// The identity options verify the backend and authenticate Traefik.
	hasIdentityOptions := cfg.InsecureSkipVerify || len(cfg.RootCAs) > 0 || len(cfg.ServerName) > 0 || len(cfg.Certificates) > 0 || cfg.PeerCertURI != "" || len(cfg.PeerCertSANs) > 0
	// The protocol options select the TLS versions and algorithms, with or without SPIFFE.
	hasProtocolOptions := len(cfg.CipherSuites) > 0 || cfg.MinVersion != "" || cfg.MaxVersion != "" || len(cfg.CurvePreferences) > 0

	if cfg.Spiffe == nil && !hasIdentityOptions && !hasProtocolOptions {
		// Nothing to configure: the transport uses the Go defaults.
		return nil, nil
	}

	if cfg.Spiffe != nil && hasIdentityOptions {
		// SPIFFE already handles the identity of both peers.
		return nil, errors.New("TLS and SPIFFE configuration cannot be defined at the same time")
	}

	// crypto/tls treats a nil CipherSuites as "use the defaults",
	// so this must stay nil until at least one valid cipher is appended.
	var cipherSuites []uint16
	for _, cipher := range cfg.CipherSuites {
		cipherID, exists := traefiktls.CipherSuites[cipher]
		if !exists {
			return nil, fmt.Errorf("invalid CipherSuite: %s", cipher)
		}
		cipherSuites = append(cipherSuites, cipherID)
	}

	var minVersion uint16
	if cfg.MinVersion != "" {
		value, exists := traefiktls.MinVersion[cfg.MinVersion]
		if !exists {
			return nil, fmt.Errorf("invalid TLS minimum version: %s", cfg.MinVersion)
		}
		minVersion = value
	}

	var maxVersion uint16
	if cfg.MaxVersion != "" {
		value, exists := traefiktls.MaxVersion[cfg.MaxVersion]
		if !exists {
			return nil, fmt.Errorf("invalid TLS maximum version: %s", cfg.MaxVersion)
		}
		maxVersion = value
	}

	if maxVersion != 0 && minVersion > maxVersion {
		return nil, fmt.Errorf("TLS minimum version %s is above the maximum version %s", cfg.MinVersion, cfg.MaxVersion)
	}

	var curvePreferences []tls.CurveID
	for _, curve := range cfg.CurvePreferences {
		curveID, exists := traefiktls.CurveIDs[curve]
		if !exists {
			return nil, fmt.Errorf("invalid CurveID in curvePreferences: %s", curve)
		}
		curvePreferences = append(curvePreferences, curveID)
	}

	tlsConfig := &tls.Config{
		CipherSuites:     cipherSuites,
		MinVersion:       minVersion,
		MaxVersion:       maxVersion,
		CurvePreferences: curvePreferences,
	}

	if cfg.Spiffe != nil {
		if d.spiffeX509Source == nil {
			return nil, errors.New("SPIFFE is enabled for this transport, but not configured")
		}

		authorizer, err := buildSpiffeAuthorizer(cfg.Spiffe)
		if err != nil {
			return nil, fmt.Errorf("unable to build SPIFFE authorizer: %w", err)
		}

		tlsconfig.HookMTLSClientConfig(tlsConfig, d.spiffeX509Source, d.spiffeX509Source, authorizer)

		return tlsConfig, nil
	}

	tlsConfig.ServerName = cfg.ServerName
	tlsConfig.InsecureSkipVerify = cfg.InsecureSkipVerify
	tlsConfig.RootCAs = createRootCACertPool(cfg.RootCAs)
	tlsConfig.Certificates = cfg.Certificates.GetCertificates()

	peerCertSANs := make([]traefiktls.SAN, len(cfg.PeerCertSANs))
	copy(peerCertSANs, cfg.PeerCertSANs)

	if cfg.PeerCertURI != "" {
		log.Warn().Msg("PeerCertURI option is deprecated, please use PeerCertSANs instead")
		peerCertSANs = append(peerCertSANs, traefiktls.SAN{
			Type:  traefiktls.SANURIType,
			Value: cfg.PeerCertURI,
		})
	}

	if len(peerCertSANs) > 0 {
		tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return traefiktls.VerifyPeerCertificate(peerCertSANs, tlsConfig.RootCAs, rawCerts)
		}
	}

	return tlsConfig, nil
}

func createRootCACertPool(rootCAs []types.FileOrContent) *x509.CertPool {
	if len(rootCAs) == 0 {
		return nil
	}

	roots := x509.NewCertPool()

	for _, cert := range rootCAs {
		certContent, err := cert.Read()
		if err != nil {
			log.Err(err).Msg("Error while read RootCAs")
			continue
		}

		roots.AppendCertsFromPEM(certContent)
	}

	return roots
}

func buildSpiffeAuthorizer(cfg *dynamic.Spiffe) (tlsconfig.Authorizer, error) {
	switch {
	case len(cfg.IDs) > 0:
		spiffeIDs := make([]spiffeid.ID, 0, len(cfg.IDs))
		for _, rawID := range cfg.IDs {
			id, err := spiffeid.FromString(rawID)
			if err != nil {
				return nil, fmt.Errorf("invalid SPIFFE ID: %w", err)
			}

			spiffeIDs = append(spiffeIDs, id)
		}

		return tlsconfig.AuthorizeOneOf(spiffeIDs...), nil

	case cfg.TrustDomain != "":
		trustDomain, err := spiffeid.TrustDomainFromString(cfg.TrustDomain)
		if err != nil {
			return nil, fmt.Errorf("invalid SPIFFE trust domain: %w", err)
		}

		return tlsconfig.AuthorizeMemberOf(trustDomain), nil

	default:
		return tlsconfig.AuthorizeAny(), nil
	}
}
