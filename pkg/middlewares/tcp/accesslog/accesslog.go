package accesslog

import (
	"context"
	"sync/atomic"

	"github.com/traefik/traefik/v3/pkg/middlewares"
	"github.com/traefik/traefik/v3/pkg/server/tcpaccesslog"
	"github.com/traefik/traefik/v3/pkg/tcp"
)

const (
	typeName = "AccessLogTCP"
	name     = "tcpaccesslog"
)

type accessLogMiddleware struct {
	next           tcp.Handler
	logger         *tcpaccesslog.Logger
	entryPointName string
	routerName     string
	serviceName    string
	tlsMode        string
}

// WrapHandler returns the constructor of the TCP access log middleware.
// It is a no-op when the TCP access logs are disabled, i.e. when the given logger is nil.
func WrapHandler(ctx context.Context, logger *tcpaccesslog.Logger, entryPointName, routerName, serviceName, tlsMode string) tcp.Constructor {
	return func(next tcp.Handler) (tcp.Handler, error) {
		if logger == nil {
			return next, nil
		}

		middlewares.GetLogger(ctx, name, typeName).Debug().Msg("Creating middleware")

		return &accessLogMiddleware{
			next:           next,
			logger:         logger,
			entryPointName: entryPointName,
			routerName:     routerName,
			serviceName:    serviceName,
			tlsMode:        tlsMode,
		}, nil
	}
}

// ServeTCP logs the given connection once it has been served.
func (a *accessLogMiddleware) ServeTCP(ctx context.Context, conn tcp.WriteCloser) {
	cConn := &countingConn{WriteCloser: conn}
	a.next.ServeTCP(ctx, cConn)

	a.logger.LogConnection(conn, tcpaccesslog.Entry{
		EntryPointName: a.entryPointName,
		RouterName:     a.routerName,
		ServiceName:    a.serviceName,
		TLSMode:        a.tlsMode,
		Stats: &tcpaccesslog.ConnStats{
			ReceivedBytes: cConn.bytesRead.Load(),
			SentBytes:     cConn.bytesWritten.Load(),
		},
	})
}

// countingConn counts the bytes received from and sent to the client.
// The counters are atomic, as the next handlers may read or write from several goroutines,
// and may even still use the connection when it is logged.
type countingConn struct {
	tcp.WriteCloser

	bytesRead    atomic.Int64
	bytesWritten atomic.Int64
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.WriteCloser.Read(b)
	c.bytesRead.Add(int64(n))

	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.WriteCloser.Write(b)
	c.bytesWritten.Add(int64(n))

	return n, err
}
