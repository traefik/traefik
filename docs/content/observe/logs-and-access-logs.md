---
title: "Logs and Access Logs"
description: "Logs and Access Logs in Traefik Proxy provide real-time insight into the health of your system. They enable swift error detection and intervention through alerts. By centralizing logs, you can streamline the debugging process during incident resolution."
---

## Logs

Logs concern everything that happens to Traefik itself (startup, configuration, events, shutdown, and so on).

### Configuration Example

To enable and configure logs in Traefik Proxy, you can use the static configuration file or Helm values if you are using the [Helm chart](https://github.com/traefik/traefik-helm-chart).

```yaml tab="Structured (YAML)"
log:
  filePath: "/path/to/log-file.log"
  format: json
  level: INFO
```

```toml tab="Structured (TOML)"
[log]
  filePath = "/path/to/log-file.log"
  format = "json"
  level = "INFO"
```

```yaml tab="Helm Chart Values"
log:
  filePath: "/path/to/log-file.log"
  format: json
  level: INFO
```

## Access Logs

Access logs concern everything that happens to the requests handled by Traefik.

### Configuration Example

To enable and configure access logs in Traefik Proxy, you can use the static configuration file or Helm values if you are using the [Helm chart](https://github.com/traefik/traefik-helm-chart).

The following example enables access logs in JSON format, filters them to only include specific status codes, and customizes the fields that are kept or dropped.

```yaml tab="Structured (YAML)"
accessLog:
  format: json
  filters:
    statusCodes:
      - "200"
      - "400-404"
      - "500-503"
  fields:
    names:
      ClientUsername: drop
    headers:
      defaultMode: keep
      names:
        User-Agent: redact
        Content-Type: keep
    originHeaders:
      defaultMode: drop
      names:
        Location: keep
    downstreamHeaders:
      defaultMode: drop
      names:
        X-Custom: keep
```

```toml tab="Structured (TOML)"
[accessLog]
  format = "json"
  [accessLog.filters]
    statusCodes = ["200", "400-404", "500-503"]
  [accessLog.fields]
    [accessLog.fields.names]
      ClientUsername = "drop"
    [accessLog.fields.headers]
      defaultMode = "keep"
      [accessLog.fields.headers.names]
        "User-Agent" = "redact"
        "Content-Type" = "keep"
    [accessLog.fields.originHeaders]
      defaultMode = "drop"
      [accessLog.fields.originHeaders.names]
        "Location" = "keep"
    [accessLog.fields.downstreamHeaders]
      defaultMode = "drop"
      [accessLog.fields.downstreamHeaders.names]
        "X-Custom" = "keep"
```

```yaml tab="Helm Chart Values"
# values.yaml
accessLog:
  enabled: true
  format: json
  filters:
    statusCodes:
      - "200"
      - "400-404"
      - "500-503"
  fields:
    names:
      ClientUsername: drop
    headers:
      defaultMode: keep
      names:
        User-Agent: redact
        Content-Type: keep
    originHeaders:
      defaultMode: drop
      names:
        Location: keep
    downstreamHeaders:
      defaultMode: drop
      names:
        X-Custom: keep
```

## Per-Router Access Logs

You can enable or disable access logs for a specific router. This is useful for turning off logging for noisy routes while keeping it on globally.

Here's an example of disabling access logs on a specific router:

```yaml tab="Structured (YAML)"
http:
  routers:
    my-router:
      rule: "Host(`example.com`)"
      service: my-service
      observability:
        accessLogs: false
```

```toml tab="Structured (TOML)"
[http.routers.my-router.observability]
  accessLogs = false
```

```yaml tab="Kubernetes"
# ingressroute.yaml
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata:
  name: my-router
spec:
  routes:
    - kind: Rule
      match: Host(`example.com`)
      services:
        - name: my-service
          port: 80
      observability:
        accessLogs: false
```

```bash tab="Labels"
labels:
  - "traefik.http.routers.my-router.observability.accesslogs=false"
```

```json tab="Tags"
{
  // ...
  "Tags": [
    "traefik.http.routers.my-router.observability.accesslogs=false"
  ]
}
```

When the `observability` options are not defined on a router, it inherits the behavior from the [entrypoint's observability configuration](./overview.md), or the global one.

## Log Formats

Traefik Proxy supports the following log formats:

- `common` - Traefik's extended CLF format (default)
- `genericCLF` - Generic CLF format compatible with standard log analyzers
- `json` - JSON format for structured logging

## Origin vs. Downstream Status

Access logs report two status codes, named relative to Traefik:

```text
Client <---- DownstreamStatus ---- Traefik <---- OriginStatus ---- Backend
```

- `OriginStatus` is the outcome of proxying the request to a backend. It is either the status returned by that backend or the computed status code, when the backend could not be reached or did not answer properly (`502`, `504`, ...).
- `DownstreamStatus` is what Traefik returned to the client, after the middleware chain has run.

Both are equal when the request is proxied unchanged.
When both are set but differ, a middleware rewrote the response.
When `OriginStatus` is empty (logged as `0`), the request was never proxied to a backend: the response comes from routing (no matching router) or from a middleware (authentication, rate limiting, redirection).

!!! info

    Both fields are only available with the `json` format. 
    The `common` and `genericCLF` formats, and the `statusCodes` filter, use the `DownstreamStatus` value.

## Access Log Filters

You can configure Traefik Proxy to only record access logs for requests that match certain criteria. This is useful for reducing the volume of logs and focusing on specific events.

The available filters are:

- **Status Codes:** Keep logs only for requests with specific HTTP status codes or ranges (e.g., `200`, `400-404`).
- **Retry Attempts:** Keep logs only when a request retry has occurred.
- **Minimum Duration:** Keep logs only for requests that take longer than a specified duration.

## Log Fields Customization

When using the `json` format, you can customize which fields are included in your access logs.

- **Request Fields:** You can choose to `keep`, `drop`, or `redact` any of the standard request fields. A complete list of available fields like `ClientHost`, `RequestMethod`, and `Duration` can be found in the [reference documentation](../reference/install-configuration/observability/logs-and-accesslogs.md#json-format-fields).
- **Request Headers:** You can also specify which request headers should be included in the logs, and whether their values should be `kept`, `dropped`, or `redacted`.
- **Request Query Parameters:** You can choose to `keep` or `drop` the query parameters for a request.

!!! info

    For detailed configuration options, refer to the [reference documentation](../reference/install-configuration/observability/logs-and-accesslogs.md).

## TCP Access Logs

TCP access logs concern the connections handled by the TCP routers.
They are enabled independently from the HTTP access logs:
enabling one does not enable the other.

Traefik writes one line per connection, in the JSON format, once the connection is closed.
Each line tells which EntryPoint, router and service handled the connection,
who the client is, how the TLS was handled, how many bytes were exchanged, and how long the connection lasted.

TCP access logs also cover the connections an EntryPoint closes before any router handles them,
such as a client never sending data, a TLS connection for a server name no router matches,
or a connection forwarded to the HTTP routers that is closed without serving any request, e.g. after a failed TLS handshake.
The HTTP access logs never see these connections.
The connections serving HTTP requests are only logged in the HTTP access logs.

### Configuration Example

```yaml tab="Structured (YAML)"
tcpAccessLog:
  filePath: "/path/to/tcp-access.log"
```

```toml tab="Structured (TOML)"
[tcpAccessLog]
  filePath = "/path/to/tcp-access.log"
```

```yaml tab="Helm Chart Values"
additionalArguments:
  - "--tcpaccesslog.filepath=/path/to/tcp-access.log"
```

The HTTP access log formats, filters and fields customization do not apply to the TCP access logs,
nor do the `observability` options of the entrypoints and routers.

!!! info

    For the list of fields, the error types of the connections not handled by a router, and the OpenTelemetry export,
    refer to the [reference documentation](../reference/install-configuration/observability/logs-and-accesslogs.md#tcp-access-logs).
