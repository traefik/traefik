---
title: "Traefik GrpcWeb Documentation"
description: "In Traefik Proxy's HTTP middleware, GrpcWeb converts a gRPC Web requests to HTTP/2 gRPC requests. Read the technical documentation."
---

The `grpcWeb` middleware converts gRPC Web requests to HTTP/2 gRPC requests before forwarding them to the backends.

!!! tip

    Please note, that Traefik needs to communicate using gRPC with the backends (h2c or HTTP/2 over TLS).
    Check out [Exposing gRPC Services](../../../../expose/overview.md#exposing-grpc-services) for more details.

## Configuration Examples

```yaml tab="Structured (YAML)"
http:
  middlewares:
    test-grpcweb:
      grpcWeb:
        allowOrigins:
          - "https://app.example.com"
```

```toml tab="Structured (TOML)"
[http.middlewares]
  [http.middlewares.test-grpcweb.grpcWeb]
    allowOrigins = ["https://app.example.com"]
```

```yaml tab="Labels"
labels:
  - "traefik.http.middlewares.test-grpcweb.grpcweb.allowOrigins=https://app.example.com"
```

```json tab="Tags"
{
  //...
  "Tags" : [
    "traefik.http.middlewares.test-grpcweb.grpcWeb.allowOrigins=https://app.example.com"
  ]
}
```

```yaml tab="Kubernetes"
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata:
  name: test-grpcweb
spec:
  grpcWeb:
    allowOrigins:
      - "https://app.example.com"
```

## Configuration Options

| Field                        | Description         | Default | Required |
|:-----------------------------|:------------------------------------------|:--------|:---------|
| <a id="opt-allowOrigins" href="#opt-allowOrigins" title="#opt-allowOrigins">`allowOrigins`</a> | List of allowed origins. <br /> A wildcard origin `*` can also be configured to match all requests.<br /> More information [here](#alloworigins). | [] | No |

### allowOrigins

The middleware answers the CORS preflight requests of the gRPC Web calls, and adds the CORS headers to the responses to these calls.
An allowed origin is returned in the `Access-Control-Allow-Origin` header, always with `Access-Control-Allow-Credentials: true`.
Any other origin gets none of these headers.

!!! warning "Wildcard origin"

    With the wildcard `*`, the middleware does not send `Access-Control-Allow-Origin: *`:
    it returns the origin of each request, with `Access-Control-Allow-Credentials: true`.
    Browsers then accept gRPC Web calls made with credentials (cookies or HTTP authentication) from every origin.
    List the origins of the gRPC Web clients instead when the backend, or a middleware placed after `grpcWeb`, relies on cookies or HTTP authentication.

More information including how to use the settings can be found at:

- [Mozilla.org](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Access-Control-Allow-Origin)
- [w3](https://fetch.spec.whatwg.org/#http-access-control-allow-origin)
- [IETF](https://tools.ietf.org/html/rfc6454#section-7.1)
