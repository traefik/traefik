package ingressnginx

import (
	"time"

	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

// defaultClientBodyTimeout and defaultSendTimeout are the NGINX defaults of client_body_timeout and send_timeout,
// which ingress-nginx keeps (client-body-timeout in its ConfigMap; send_timeout only in a snippet).
const (
	defaultClientBodyTimeout = 60 * time.Second
	defaultSendTimeout       = 60 * time.Second
)

// liftRespondingTimeouts gives every root router of the configuration the timeouts of ingress-nginx in place of
// the entrypoint readTimeout and writeTimeout: no deadline for the whole request, and the idle timeouts of NGINX
// on the client side.
//
// ingress-nginx bounds a request only by idle timeouts: client_body_timeout and send_timeout on the client side,
// and proxy-read-timeout and proxy-send-timeout (also grpc_read_timeout and grpc_send_timeout) on the backend side.
// It has no deadline for the whole request. The entrypoint readTimeout and writeTimeout are such deadlines, and
// they would cut a response, an upload or a gRPC stream that ingress-nginx serves, even when the Ingress asks for a
// longer proxy-read-timeout. So the router gets readTimeout and writeTimeout of zero, which lift them, and
// readIdleTimeout and writeIdleTimeout from the clientBodyTimeout and sendTimeout options (60s by default): a single
// read of the request body, or a single write of the response, that waits longer ends the request, as in NGINX.
// An option of zero means no idle limit on that side. The backend side is already bounded per Ingress, by
// the forwarding timeouts of the servers transport (see buildServersTransport).
//
// The entrypoint readTimeout still bounds the TLS handshake and the request headers, which the router never sees.
// A router that already has responding timeouts, or that has a parent router, is left as it is: the router
// manager refuses responding timeouts on two levels of the same tree.
func liftRespondingTimeouts(conf *dynamic.Configuration, clientBodyTimeout, sendTimeout ptypes.Duration) {
	if conf == nil || conf.HTTP == nil {
		return
	}

	for _, rt := range conf.HTTP.Routers {
		if rt == nil || rt.RespondingTimeouts != nil || len(rt.ParentRefs) > 0 {
			continue
		}

		rt.RespondingTimeouts = &dynamic.RouterRespondingTimeouts{
			ReadTimeout:      new(ptypes.Duration(0)),
			WriteTimeout:     new(ptypes.Duration(0)),
			ReadIdleTimeout:  max(clientBodyTimeout, 0),
			WriteIdleTimeout: max(sendTimeout, 0),
		}
	}
}
