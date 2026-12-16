package snicheck

import (
	"net/http"

	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/tcp"
	traefiktls "github.com/traefik/traefik/v3/pkg/tls"
)

// SNICheck is an HTTP handler that checks whether the TLS connection, established for the server name,
// satisfies the TLS configuration for the host header.
type SNICheck struct {
	next           http.Handler
	routerName     string
	tlsOptionsName string
	// requirements is nil when the TLS options of the router are not resolved.
	requirements *traefiktls.Requirements
}

// New creates a new SNICheck.
// The requirements describe the TLS options of the router,
// nil requirements only allow connections established with these TLS options.
func New(routerName, tlsOptionsName string, requirements *traefiktls.Requirements, next http.Handler) *SNICheck {
	return &SNICheck{
		next:           next,
		routerName:     routerName,
		tlsOptionsName: tlsOptionsName,
		requirements:   requirements,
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
	if err := s.requirements.Check(req.TLS, tcp.GetTLSOptionsFingerprint(req.Context())); err != nil {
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
