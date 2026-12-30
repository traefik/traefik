package tcpaccesslog

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

// The fields are named after the OpenTelemetry semantic conventions attributes,
// and after the TCP routers metrics labels for the Traefik specific ones.
const (
	entryPointNameField     = "traefik.entrypoint.name"
	routerNameField         = "traefik.router.name"
	serviceNameField        = "traefik.service.name"
	tlsModeField            = "traefik.tls.mode"
	receivedBytesField      = "traefik.connection.received_bytes"
	sentBytesField          = "traefik.connection.sent_bytes"
	durationField           = "traefik.connection.duration"
	clientAddressField      = "client.address"
	clientPortField         = "client.port"
	serverAddressField      = "server.address"
	tlsProtocolVersionField = "tls.protocol.version"
	tlsCipherField          = "tls.cipher"
	tlsCurveField           = "tls.curve"
	tlsClientSubjectField   = "tls.client.subject"
	tlsClientHashField      = "tls.client.hash.sha256"
	errorTypeField          = "error.type"
)

// The values of the TLS mode field.
const (
	// TLSModeNone is used for the routers without TLS.
	TLSModeNone = "none"
	// TLSModeTerminated is used for the routers terminating the TLS connections.
	TLSModeTerminated = "terminated"
	// TLSModePassthrough is used for the routers forwarding the TLS connections as is.
	TLSModePassthrough = "passthrough"
)

// The values of the error type field, for the connections closed without a router handling them.
const (
	// ErrorTypeTimeout is used when the client did not send its first bytes in time.
	ErrorTypeTimeout = "timeout"
	// ErrorTypeConnectionClosed is used when the client closed the connection before sending its first bytes.
	ErrorTypeConnectionClosed = "connection_closed"
	// ErrorTypeInvalidClientHello is used when the TLS ClientHello could not be read.
	ErrorTypeInvalidClientHello = "invalid_client_hello"
	// ErrorTypeInvalidConnectionData is used when the connection data used for routing could not be read.
	ErrorTypeInvalidConnectionData = "invalid_connection_data"
	// ErrorTypeNoMatchingRouter is used when no router matches the connection.
	ErrorTypeNoMatchingRouter = "no_matching_router"
	// ErrorTypePostgres is used when the Postgres STARTTLS negotiation failed.
	ErrorTypePostgres = "postgres_error"
	// ErrorTypeInvalidTLSOptions is used when the TLS options of the matching router are invalid.
	ErrorTypeInvalidTLSOptions = "invalid_tls_options"
	// ErrorTypeTLSHandshake is used when the TLS handshake of a connection forwarded to the HTTPS server failed.
	ErrorTypeTLSHandshake = "tls_handshake_error"
	// ErrorTypeNoHTTPRequest is used when a connection forwarded to an HTTP server was closed without serving any request.
	ErrorTypeNoHTTPRequest = "no_http_request"
)

// Entry holds what the caller knows about a logged connection.
// The empty values are not logged.
type Entry struct {
	EntryPointName string
	RouterName     string
	ServiceName    string
	TLSMode        string

	// ErrorType is only set for the connections closed without a router handling them.
	// It is replaced when Err shows that the client closed the connection, or did not send its first bytes in time.
	ErrorType string
	Err       error

	// Stats is nil for the connections closed without a router handling them,
	// as these values would only cover the routing, the error type telling more about it.
	Stats *ConnStats
}

// ConnStats holds the bytes exchanged with the client.
// The duration of the connection is not part of it,
// as it is logged for every connection, from the time the entry point accepted it.
type ConnStats struct {
	ReceivedBytes int64
	SentBytes     int64
}

// connectionStater is implemented by the connections whose TLS is terminated by Traefik,
// i.e. the *tls.Conn, and the connections wrapping it, such as the metrics middleware ones.
type connectionStater interface {
	ConnectionState() tls.ConnectionState
}

// serverNamer is implemented by the connections whose ClientHello was read by the TCP router,
// e.g. the TLS passthrough ones, whose handshake is not done by Traefik.
type serverNamer interface {
	ServerName() string
}

// startTimer is implemented by the connections accepted by the entry points.
type startTimer interface {
	StartTime() time.Time
}

// netConner is implemented by the *tls.Conn, and the connections embedding it.
type netConner interface {
	NetConn() net.Conn
}

// unwrapper is implemented by the connections wrapping another one,
// so that the TCP access logs reach the methods the wrapper does not expose.
type unwrapper interface {
	Unwrap() net.Conn
}

// LogConnection logs the given connection.
// It does nothing when the TCP access logs are disabled, i.e. when the logger is nil.
func (l *Logger) LogConnection(conn net.Conn, entry Entry) {
	if l == nil {
		return
	}

	fields := logrus.Fields{
		entryPointNameField: entry.EntryPointName,
	}

	addField(fields, routerNameField, entry.RouterName)
	addField(fields, serviceNameField, entry.ServiceName)
	addField(fields, tlsModeField, entry.TLSMode)

	if entry.Stats != nil {
		fields[receivedBytesField] = entry.Stats.ReceivedBytes
		fields[sentBytesField] = entry.Stats.SentBytes
	}

	if timer, ok := find[startTimer](conn); ok {
		fields[durationField] = time.Since(timer.StartTime()).Seconds()
	}

	addField(fields, errorTypeField, errorType(entry.ErrorType, entry.Err))

	// The listening address is not logged, as the entry point identifies it.
	addClientFields(fields, conn.RemoteAddr())

	// The handshake is not forced, as it has to stay driven by the handlers,
	// so the TLS parameters are only known once the connection has been served.
	var state tls.ConnectionState
	if stater, ok := find[connectionStater](conn); ok {
		state = stater.ConnectionState()
	}

	switch {
	case state.HandshakeComplete:
		addTLSFields(fields, state)
	case state.ServerName != "":
		// The server name is known as soon as the ClientHello is read, even when the handshake then fails.
		fields[serverAddressField] = state.ServerName
	default:
		if namer, ok := find[serverNamer](conn); ok {
			addField(fields, serverAddressField, namer.ServerName())
		}
	}

	l.log(fields)
}

// find returns the first connection implementing T, from the given one down to the ones it wraps.
// The wrappers embedding an interface, such as tcp.WriteCloser, only expose the methods of that interface,
// hence the chain is walked rather than asserting T on the given connection only.
func find[T any](conn net.Conn) (T, bool) {
	for conn != nil {
		if found, ok := conn.(T); ok {
			return found, true
		}

		switch c := conn.(type) {
		case netConner:
			conn = c.NetConn()
		case unwrapper:
			conn = c.Unwrap()
		default:
			conn = nil
		}
	}

	var zero T
	return zero, false
}

func addField(fields logrus.Fields, field, value string) {
	if value != "" {
		fields[field] = value
	}
}

// errorType returns the given error type,
// unless the error shows that the client closed the connection, or did not send its first bytes in time.
func errorType(errorType string, err error) string {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrorTypeConnectionClosed
	}

	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return ErrorTypeTimeout
	}

	return errorType
}

// addClientFields adds the address and the port of the given client network address.
// The whole address is used when it cannot be split, e.g. for a Unix socket.
func addClientFields(fields logrus.Fields, addr net.Addr) {
	if addr == nil {
		return
	}

	if tcpAddr, ok := addr.(*net.TCPAddr); ok {
		fields[clientAddressField] = tcpAddr.IP.String()
		fields[clientPortField] = tcpAddr.Port
		return
	}

	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		fields[clientAddressField] = addr.String()
		return
	}

	fields[clientAddressField] = host
	if p, err := strconv.Atoi(port); err == nil {
		fields[clientPortField] = p
	}
}

func addTLSFields(fields logrus.Fields, state tls.ConnectionState) {
	addField(fields, serverAddressField, state.ServerName)
	fields[tlsProtocolVersionField] = traefiktls.GetVersion(&state)
	fields[tlsCipherField] = traefiktls.GetCipherName(&state)

	// In TLS 1.3, the cipher suite does not tell the key exchange,
	// which is needed e.g. to know which clients negotiate a post-quantum one.
	// There is none for a TLS 1.2 RSA key exchange.
	if state.CurveID != 0 {
		fields[tlsCurveField] = state.CurveID.String()
	}

	if len(state.PeerCertificates) == 0 {
		return
	}

	// As for the HTTP access logs, the subject of the client certificate is logged.
	// It is not unique, e.g. for a renewed certificate,
	// so the certificate is also identified by its SHA-256 fingerprint,
	// formatted as an uppercase hash, as the semantic conventions require.
	cert := state.PeerCertificates[0]
	hash := sha256.Sum256(cert.Raw)

	fields[tlsClientSubjectField] = cert.Subject.String()
	fields[tlsClientHashField] = strings.ToUpper(hex.EncodeToString(hash[:]))
}
