---
title: "Traefik Logs Documentation"
description: "Logs are a key part of observability in Traefik Proxy. Read the technical documentation to learn their configurations, rotations, and time zones."
---

## Logs

Logs concern everything that happens to Traefik itself (startup, configuration, events, shutdown, and so on).

### Configuration Example

```yaml tab="File (YAML)"
log:
  filePath: "/path/to/log-file.log"
  format: json
  level: INFO
```

```toml tab="File (TOML)"
[log]
  filePath = "/path/to/log-file.log"
  format = "json"
  level = "INFO"
```

```sh tab="CLI"
--log.filePath=/path/to/log-file.log
--log.format=json
--log.level=INFO
```

### Configuration Options

The section below describe how to configure Traefik logs using the static configuration.

| Field      | Description  | Default | Required |
|:-----------|:----------------------------|:--------|:---------|
| <a id="opt-log-filePath" href="#opt-log-filePath" title="#opt-log-filePath">`log.filePath`</a> | By default, the logs are written to the standard output.<br />You can configure a file path instead using the `filePath` option. When `filePath` is specified, Traefik will write logs only to that file (not to standard output).| - | No      |
| <a id="opt-log-format" href="#opt-log-format" title="#opt-log-format">`log.format`</a> | Log format (`common`or `json`).<br /> The fields displayed with the format `common` cannot be customized. | "common" | No      |
| <a id="opt-log-level" href="#opt-log-level" title="#opt-log-level">`log.level`</a> | Log level (`TRACE`, `DEBUG`, `INFO`, `WARN`, `ERROR`, `FATAL`, and `PANIC`)| ERROR | No      |
| <a id="opt-log-noColor" href="#opt-log-noColor" title="#opt-log-noColor">`log.noColor`</a> | When using the format `common`, disables the colorized output. | false      | No      |
| <a id="opt-log-maxSize" href="#opt-log-maxSize" title="#opt-log-maxSize">`log.maxSize`</a> | Maximum size in megabytes of the log file before it gets rotated. | 100MB      | No      |
| <a id="opt-log-maxAge" href="#opt-log-maxAge" title="#opt-log-maxAge">`log.maxAge`</a> | Maximum number of days to retain old log files based on the timestamp encoded in their filename.<br /> A day is defined as 24 hours and may not exactly correspond to calendar days due to daylight savings, leap seconds, etc.<br />By default files are not removed based on their age.  |   0   | No      |
| <a id="opt-log-maxBackups" href="#opt-log-maxBackups" title="#opt-log-maxBackups">`log.maxBackups`</a> | Maximum number of old log files to retain.<br />The default is to retain all old log files. |  0  | No      |
| <a id="opt-log-compress" href="#opt-log-compress" title="#opt-log-compress">`log.compress`</a> | Compress log files in gzip after rotation. Compression is always enabled when log rotation is active; this field has no effect. | false | No      |

### OpenTelemetry

Traefik supports OpenTelemetry for logging. To enable OpenTelemetry, you need to set the following in the static configuration:

```yaml tab="File (YAML)"
experimental:
  otlpLogs: true
```

```toml tab="File (TOML)"
[experimental]
  otlpLogs = true
```

```sh tab="CLI"
--experimental.otlpLogs=true
```

!!! warning
    This is an experimental feature.

!!! note "Stdio logs remain available"
    When OTLP logging is enabled, standard output (stdio) logs are still available and will continue to be written alongside OTLP exports.

#### Configuration Example

```yaml tab="File (YAML)"
experimental:
  otlpLogs: true

log:
  otlp:
    http:
      endpoint: https://collector:4318/v1/logs
      headers:
        Authorization: Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL
```

```toml tab="File (TOML)"
[experimental]
  otlpLogs = true

[log.otlp]
  http.endpoint = "https://collector:4318/v1/logs"
  http.headers.Authorization = "Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL"
```

```sh tab="CLI"
--experimental.otlpLogs=true
--log.otlp.http.endpoint=https://collector:4318/v1/logs
--log.otlp.http.headers.Authorization=Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL
```

#### Configuration Options

| Field                                  | Description                                                                                                                            | Default                          | Required |
|:---------------------------------------|:---------------------------------------------------------------------------------------------------------------------------------------|:---------------------------------|:---------|
| <a id="opt-log-otlp-serviceName" href="#opt-log-otlp-serviceName" title="#opt-log-otlp-serviceName">`log.otlp.serviceName`</a> | Service name used in selected backend.                                                                                                 | "traefik"                        | No       |
| <a id="opt-log-otlp-resourceAttributes" href="#opt-log-otlp-resourceAttributes" title="#opt-log-otlp-resourceAttributes">`log.otlp.resourceAttributes`</a> | Defines additional resource attributes to be sent to the collector.  See [resourceAttributes](#resourceattributes) for details.                                                                    | []                               | No       |
| <a id="opt-log-otlp-http" href="#opt-log-otlp-http" title="#opt-log-otlp-http">`log.otlp.http`</a> | This instructs the exporter to send logs to the OpenTelemetry Collector using HTTP.                                                    |                                  | No       |
| <a id="opt-log-otlp-http-endpoint" href="#opt-log-otlp-http-endpoint" title="#opt-log-otlp-http-endpoint">`log.otlp.http.endpoint`</a> | The endpoint of the OpenTelemetry Collector. (format=`<scheme>://<host>:<port><path>`)                                                 | `https://localhost:4318` | No       |
| <a id="opt-log-otlp-http-headers" href="#opt-log-otlp-http-headers" title="#opt-log-otlp-http-headers">`log.otlp.http.headers`</a> | Additional headers sent with logs by the exporter to the OpenTelemetry Collector.                                                      | [ ]                              | No       |
| <a id="opt-log-otlp-http-tls" href="#opt-log-otlp-http-tls" title="#opt-log-otlp-http-tls">`log.otlp.http.tls`</a> | Defines the Client TLS configuration used by the exporter to send logs to the OpenTelemetry Collector.                                 |                                  | No       |
| <a id="opt-log-otlp-http-tls-ca" href="#opt-log-otlp-http-tls-ca" title="#opt-log-otlp-http-tls-ca">`log.otlp.http.tls.ca`</a> | The path to the certificate authority used for the secure connection to the OpenTelemetry Collector, it defaults to the system bundle. |                                  | No       |
| <a id="opt-log-otlp-http-tls-cert" href="#opt-log-otlp-http-tls-cert" title="#opt-log-otlp-http-tls-cert">`log.otlp.http.tls.cert`</a> | The path to the certificate to use for the OpenTelemetry Collector.                                                                    |                                  | No       |
| <a id="opt-log-otlp-http-tls-key" href="#opt-log-otlp-http-tls-key" title="#opt-log-otlp-http-tls-key">`log.otlp.http.tls.key`</a> | The path to the key to use for the OpenTelemetry Collector.                                                                            |                                  | No       |
| <a id="opt-log-otlp-http-tls-insecureSkipVerify" href="#opt-log-otlp-http-tls-insecureSkipVerify" title="#opt-log-otlp-http-tls-insecureSkipVerify">`log.otlp.http.tls.insecureSkipVerify`</a> | Instructs the OpenTelemetry Collector to accept any certificate presented by the server regardless of the hostname in the certificate. | false                            | No       |
| <a id="opt-log-otlp-grpc" href="#opt-log-otlp-grpc" title="#opt-log-otlp-grpc">`log.otlp.grpc`</a> | This instructs the exporter to send logs to the OpenTelemetry Collector using gRPC.                                                    |                                  | No       |
| <a id="opt-log-otlp-grpc-endpoint" href="#opt-log-otlp-grpc-endpoint" title="#opt-log-otlp-grpc-endpoint">`log.otlp.grpc.endpoint`</a> | The endpoint of the OpenTelemetry Collector. (format=`<host>:<port>`)                                                                  | `localhost:4317`                 | No       |
| <a id="opt-log-otlp-grpc-headers" href="#opt-log-otlp-grpc-headers" title="#opt-log-otlp-grpc-headers">`log.otlp.grpc.headers`</a> | Additional headers sent with logs by the exporter to the OpenTelemetry Collector.                                                      | [ ]                              | No       |
| <a id="opt-log-otlp-grpc-insecure" href="#opt-log-otlp-grpc-insecure" title="#opt-log-otlp-grpc-insecure">`log.otlp.grpc.insecure`</a> | Instructs the exporter to send logs to the OpenTelemetry Collector using an insecure protocol.                                         | false                            | No       |
| <a id="opt-log-otlp-grpc-tls" href="#opt-log-otlp-grpc-tls" title="#opt-log-otlp-grpc-tls">`log.otlp.grpc.tls`</a> | Defines the Client TLS configuration used by the exporter to send logs to the OpenTelemetry Collector.                                 |                                  | No       |
| <a id="opt-log-otlp-grpc-tls-ca" href="#opt-log-otlp-grpc-tls-ca" title="#opt-log-otlp-grpc-tls-ca">`log.otlp.grpc.tls.ca`</a> | The path to the certificate authority used for the secure connection to the OpenTelemetry Collector, it defaults to the system bundle. |                                  | No       |
| <a id="opt-log-otlp-grpc-tls-cert" href="#opt-log-otlp-grpc-tls-cert" title="#opt-log-otlp-grpc-tls-cert">`log.otlp.grpc.tls.cert`</a> | The path to the certificate to use for the OpenTelemetry Collector.                                                                    |                                  | No       |
| <a id="opt-log-otlp-grpc-tls-key" href="#opt-log-otlp-grpc-tls-key" title="#opt-log-otlp-grpc-tls-key">`log.otlp.grpc.tls.key`</a> | The path to the key to use for the OpenTelemetry Collector.                                                                            |                                  | No       |
| <a id="opt-log-otlp-grpc-tls-insecureSkipVerify" href="#opt-log-otlp-grpc-tls-insecureSkipVerify" title="#opt-log-otlp-grpc-tls-insecureSkipVerify">`log.otlp.grpc.tls.insecureSkipVerify`</a> | Instructs the OpenTelemetry Collector to accept any certificate presented by the server regardless of the hostname in the certificate. | false                            | No       |

#### resourceAttributes

The `resourceAttributes` option allows setting the resource attributes sent along the traces.
Traefik also supports the `OTEL_RESOURCE_ATTRIBUTES` env variable to set up the resource attributes.

!!! info "Kubernetes Resource Attributes Detection"

    Additionally, Traefik automatically discovers the following [Kubernetes resource attributes](https://opentelemetry.io/docs/specs/semconv/non-normative/k8s-attributes/) when running in a Kubernetes cluster:
    
    - `k8s.namespace.name`
    - `k8s.pod.uid`
    - `k8s.pod.name`
    
    Note that this automatic detection can fail, like if the Traefik pod is running in host network mode.
    In this case, you should provide the attributes with the option or the env variable.

## AccessLogs

Access logs concern everything that happens to the requests handled by Traefik.

!!! note "Stdio logs are not enabled by default alongside OTLP exports"
    If you would like Stdio access logs to be available, use [accessLog.dualOutput](#opt-accesslog-dualOutput) option.

### Configuration Example

```yaml tab="File (YAML)"
accessLog:
  # JSON format
  format: json
  # Filter on status codes, retry attempts and minimal duration
  filters:
    statusCodes:
      - "200"
      - "300-302"
    retryAttempts: true
    minDuration: "10ms"
  fields:
    # Keep all the fields by default
    defaultMode: keep
    names:
      # Drop the Field ClientUserName
      ClientUsername: drop
    headers:
      # Keep all the headers by default
      defaultMode: keep
      names:
        # Redact the User-Agent header value
        User-Agent: redact
        # Drop the Authorization header value
        Authorization: drop
    originHeaders:
      # Drop origin response headers by default
      defaultMode: drop
      names:
        # Keep the Location header from the origin
        Location: keep
    downstreamHeaders:
      # Drop downstream response headers by default
      defaultMode: drop
      names:
        # Keep the X-Custom header sent to the client
        X-Custom: keep
    queryParameters:
      # Drop all query parameters
      defaultMode: drop
```

```toml tab="File (TOML)"
[accessLog]
  format = "json"

  [accessLog.filters]
    statusCodes = [ "200", "300-302" ]
    retryAttempts = true
    minDuration = "10ms"

  [accessLog.fields]
    defaultMode = "keep"

    [accessLog.fields.names]
      ClientUsername = "drop"

    [accessLog.fields.headers]
      defaultMode = "keep"

      [accessLog.fields.headers.names]
        User-Agent = "redact"
        Authorization = "drop"

    [accessLog.fields.originHeaders]
      defaultMode = "drop"

      [accessLog.fields.originHeaders.names]
        Location = "keep"

    [accessLog.fields.downstreamHeaders]
      defaultMode = "drop"

      [accessLog.fields.downstreamHeaders.names]
        X-Custom = "keep"

    [accessLog.fields.queryParameters]
      defaultMode = "drop"
```

```sh tab="CLI"
--accesslog=true
--accesslog.dualoutput=true
--accesslog.format=json
--accesslog.filters.statuscodes=200,300-302
--accesslog.filters.retryattempts
--accesslog.filters.minduration=10ms
--accesslog.fields.defaultmode=keep
--accesslog.fields.names.ClientUsername=drop
--accesslog.fields.headers.defaultmode=keep
--accesslog.fields.headers.names.User-Agent=redact
--accesslog.fields.headers.names.Authorization=drop
--accesslog.fields.originHeaders.defaultMode=drop
--accesslog.fields.originHeaders.names.Location=keep
--accesslog.fields.downstreamHeaders.defaultMode=drop
--accesslog.fields.downstreamHeaders.names.X-Custom=keep
--accesslog.fields.queryparameters.defaultmode=drop
```

### Configuration Options

The section below describes how to configure Traefik access logs using the static configuration.

| Field      | Description    | Default | Required |
|:-----------|:--------------------------|:--------|:---------|
| <a id="opt-accesslog-filePath" href="#opt-accesslog-filePath" title="#opt-accesslog-filePath">`accesslog.filePath`</a> | By default, the access logs are written to the standard output.<br />You can configure a file path instead using the `filePath` option.|  | No      |
| <a id="opt-accesslog-dualOutput" href="#opt-accesslog-dualOutput" title="#opt-accesslog-dualOutput">`accesslog.dualOutput`</a> | Force Stdio logging, even if OTLP is configured. By default, Stdio logging is disabled when OTLP is enabled for performance reasons. | false      | No      |
| <a id="opt-accesslog-format" href="#opt-accesslog-format" title="#opt-accesslog-format">`accesslog.format`</a> | By default, logs are written using the Traefik Common Log Format (CLF).<br />Available formats: [`common`](#traefik-clf-format-fields) (Traefik extended CLF), [`genericCLF`](#generic-clf-format-fields) (standard CLF compatible with analyzers), or [`json`](#json-format-fields).<br />If the given format is unsupported, the default (`common`) is used instead. | "common" | No      |
| <a id="opt-accesslog-bufferingSize" href="#opt-accesslog-bufferingSize" title="#opt-accesslog-bufferingSize">`accesslog.bufferingSize`</a> | To process access logs asynchronously, set `bufferingSize` to a value greater than zero.<br />The value specifies the capacity, in log lines, of the in-memory queue.<br />Traefik writes queued log lines continuously and does not wait for the queue to become full.<br />A larger queue reduces the chance that access logging blocks requests under load. | 0 | No      |
| <a id="opt-accesslog-addInternals" href="#opt-accesslog-addInternals" title="#opt-accesslog-addInternals">`accesslog.addInternals`</a> | Enables access logs for internal resources (e.g.: `ping@internal`). | false  | No      |
| <a id="opt-accesslog-filters-statusCodes" href="#opt-accesslog-filters-statusCodes" title="#opt-accesslog-filters-statusCodes">`accesslog.filters.statusCodes`</a> | Limit the access logs to requests with a status codes in the specified range. | [ ]      | No      |
| <a id="opt-accesslog-filters-retryAttempts" href="#opt-accesslog-filters-retryAttempts" title="#opt-accesslog-filters-retryAttempts">`accesslog.filters.retryAttempts`</a> | Keep the access logs when at least one retry has happened. | false      | No      |
| <a id="opt-accesslog-filters-minDuration" href="#opt-accesslog-filters-minDuration" title="#opt-accesslog-filters-minDuration">`accesslog.filters.minDuration`</a> | Keep access logs when requests take longer than the specified duration (provided in seconds or as a valid duration format, see [time.ParseDuration](https://golang.org/pkg/time/#ParseDuration)).  |  0   | No      |
| <a id="opt-accesslog-fields-defaultMode" href="#opt-accesslog-fields-defaultMode" title="#opt-accesslog-fields-defaultMode">`accesslog.fields.defaultMode`</a> | Mode to apply by default to the access logs fields (`keep` or `drop`). | keep | No      |
| <a id="opt-accesslog-fields-names" href="#opt-accesslog-fields-names" title="#opt-accesslog-fields-names">`accesslog.fields.names`</a> | Set the fields list to display in the access logs (format `name:mode`).<br /> Available fields list [here](#json-format-fields). |  [ ]    | No      |
| <a id="opt-accesslog-fields-headers-defaultMode" href="#opt-accesslog-fields-headers-defaultMode" title="#opt-accesslog-fields-headers-defaultMode">`accesslog.fields.headers.defaultMode`</a> | Mode to apply by default to the access logs headers (`keep`, `redact` or `drop`).  | drop | No      |
| <a id="opt-accesslog-fields-headers-names" href="#opt-accesslog-fields-headers-names" title="#opt-accesslog-fields-headers-names">`accesslog.fields.headers.names`</a> | Set the headers list to display in the access logs (format `name:mode`). |   [ ]   | No      |
| <a id="opt-accesslog-fields-originHeaders-defaultMode" href="#opt-accesslog-fields-originHeaders-defaultMode" title="#opt-accesslog-fields-originHeaders-defaultMode">`accesslog.fields.originHeaders.defaultMode`</a> | Mode to apply by default to the origin response headers (`keep`, `redact` or `drop`). | drop | No      |
| <a id="opt-accesslog-fields-originHeaders-names" href="#opt-accesslog-fields-originHeaders-names" title="#opt-accesslog-fields-originHeaders-names">`accesslog.fields.originHeaders.names`</a> | Set the origin response headers list to display in the access logs (format `name:mode`). |   [ ]   | No      |
| <a id="opt-accesslog-fields-downstreamHeaders-defaultMode" href="#opt-accesslog-fields-downstreamHeaders-defaultMode" title="#opt-accesslog-fields-downstreamHeaders-defaultMode">`accesslog.fields.downstreamHeaders.defaultMode`</a> | Mode to apply by default to the downstream response headers (`keep`, `redact` or `drop`). | drop | No      |
| <a id="opt-accesslog-fields-downstreamHeaders-names" href="#opt-accesslog-fields-downstreamHeaders-names" title="#opt-accesslog-fields-downstreamHeaders-names">`accesslog.fields.downstreamHeaders.names`</a> | Set the downstream response headers list to display in the access logs (format `name:mode`). |   [ ]   | No      |
| <a id="opt-accesslog-fields-queryParameters-defaultMode" href="#opt-accesslog-fields-queryParameters-defaultMode" title="#opt-accesslog-fields-queryParameters-defaultMode">`accesslog.fields.queryParameters.defaultMode`</a> | Mode to apply by default to the access logs query parameters (`keep` or `drop`) | keep | No      |

### OpenTelemetry

Traefik supports OpenTelemetry for access logs. To enable OpenTelemetry, you need to set the following in the static configuration:

```yaml tab="File (YAML)"
experimental:
  otlpLogs: true
```

```toml tab="File (TOML)"
[experimental]
  otlpLogs = true
```

```sh tab="CLI"
--experimental.otlpLogs=true
```

!!! warning
    This is an experimental feature.

#### Configuration Example

```yaml tab="File (YAML)"
experimental:
  otlpLogs: true

accesslog:
  # Keep Stdio logs alongside OTEL logging
  dualOutput: true
  otlp:
    http:
      endpoint: https://collector:4318/v1/logs
      headers:
        Authorization: Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL
```

```toml tab="File (TOML)"
[experimental]
  otlpLogs = true

[accessLog]
  dualOutput = true

[accesslog.otlp]
  http.endpoint = "https://collector:4318/v1/logs"
  http.headers.Authorization = "Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL"
```

```yaml tab="CLI"
--experimental.otlpLogs=true
--accesslog.otlp.http.endpoint=https://collector:4318/v1/logs
--accesslog.otlp.http.headers.Authorization=Bearer auth_asKXRhIMplM7El1JENjrotGouS1LYRdL
```

#### Configuration Options

| Field                                        | Description                                                                                                                            | Default                          | Required |
|:---------------------------------------------|:---------------------------------------------------------------------------------------------------------------------------------------|:---------------------------------|:---------|
| <a id="opt-accesslog-otlp-serviceName" href="#opt-accesslog-otlp-serviceName" title="#opt-accesslog-otlp-serviceName">`accesslog.otlp.serviceName`</a> | Defines the service name resource attribute.                                                                                           | "traefik"                        | No       |
| <a id="opt-accesslog-otlp-resourceAttributes" href="#opt-accesslog-otlp-resourceAttributes" title="#opt-accesslog-otlp-resourceAttributes">`accesslog.otlp.resourceAttributes`</a> | Defines additional resource attributes to be sent to the collector. See [resourceAttributes](#resourceattributes_1) for details.       | []                               | No       |
| <a id="opt-accesslog-otlp-http" href="#opt-accesslog-otlp-http" title="#opt-accesslog-otlp-http">`accesslog.otlp.http`</a> | This instructs the exporter to send access logs to the OpenTelemetry Collector using HTTP.                                             |                                  | No       |
| <a id="opt-accesslog-otlp-http-endpoint" href="#opt-accesslog-otlp-http-endpoint" title="#opt-accesslog-otlp-http-endpoint">`accesslog.otlp.http.endpoint`</a> | The endpoint of the OpenTelemetry Collector. (format=`<scheme>://<host>:<port><path>`)                                                 | `https://localhost:4318` | No       |
| <a id="opt-accesslog-otlp-http-headers" href="#opt-accesslog-otlp-http-headers" title="#opt-accesslog-otlp-http-headers">`accesslog.otlp.http.headers`</a> | Additional headers sent with access logs by the exporter to the OpenTelemetry Collector.                                               | [ ]                              | No       |
| <a id="opt-accesslog-otlp-http-tls" href="#opt-accesslog-otlp-http-tls" title="#opt-accesslog-otlp-http-tls">`accesslog.otlp.http.tls`</a> | Defines the Client TLS configuration used by the exporter to send access logs to the OpenTelemetry Collector.                          |                                  | No       |
| <a id="opt-accesslog-otlp-http-tls-ca" href="#opt-accesslog-otlp-http-tls-ca" title="#opt-accesslog-otlp-http-tls-ca">`accesslog.otlp.http.tls.ca`</a> | The path to the certificate authority used for the secure connection to the OpenTelemetry Collector, it defaults to the system bundle. |                                  | No       |
| <a id="opt-accesslog-otlp-http-tls-cert" href="#opt-accesslog-otlp-http-tls-cert" title="#opt-accesslog-otlp-http-tls-cert">`accesslog.otlp.http.tls.cert`</a> | The path to the certificate to use for the OpenTelemetry Collector.                                                                    |                                  | No       |
| <a id="opt-accesslog-otlp-http-tls-key" href="#opt-accesslog-otlp-http-tls-key" title="#opt-accesslog-otlp-http-tls-key">`accesslog.otlp.http.tls.key`</a> | The path to the key to use for the OpenTelemetry Collector.                                                                            |                                  | No       |
| <a id="opt-accesslog-otlp-http-tls-insecureSkipVerify" href="#opt-accesslog-otlp-http-tls-insecureSkipVerify" title="#opt-accesslog-otlp-http-tls-insecureSkipVerify">`accesslog.otlp.http.tls.insecureSkipVerify`</a> | Instructs the OpenTelemetry Collector to accept any certificate presented by the server regardless of the hostname in the certificate. | false                            | No       |
| <a id="opt-accesslog-otlp-grpc" href="#opt-accesslog-otlp-grpc" title="#opt-accesslog-otlp-grpc">`accesslog.otlp.grpc`</a> | This instructs the exporter to send access logs to the OpenTelemetry Collector using gRPC.                                             |                                  | No       |
| <a id="opt-accesslog-otlp-grpc-endpoint" href="#opt-accesslog-otlp-grpc-endpoint" title="#opt-accesslog-otlp-grpc-endpoint">`accesslog.otlp.grpc.endpoint`</a> | The endpoint of the OpenTelemetry Collector. (format=`<host>:<port>`)                                                                  | `localhost:4317`                 | No       |
| <a id="opt-accesslog-otlp-grpc-headers" href="#opt-accesslog-otlp-grpc-headers" title="#opt-accesslog-otlp-grpc-headers">`accesslog.otlp.grpc.headers`</a> | Additional headers sent with access logs by the exporter to the OpenTelemetry Collector.                                               | [ ]                              | No       |
| <a id="opt-accesslog-otlp-grpc-insecure" href="#opt-accesslog-otlp-grpc-insecure" title="#opt-accesslog-otlp-grpc-insecure">`accesslog.otlp.grpc.insecure`</a> | Instructs the exporter to send access logs to the OpenTelemetry Collector using an insecure protocol.                                  | false                            | No       |
| <a id="opt-accesslog-otlp-grpc-tls" href="#opt-accesslog-otlp-grpc-tls" title="#opt-accesslog-otlp-grpc-tls">`accesslog.otlp.grpc.tls`</a> | Defines the Client TLS configuration used by the exporter to send access logs to the OpenTelemetry Collector.                          |                                  | No       |
| <a id="opt-accesslog-otlp-grpc-tls-ca" href="#opt-accesslog-otlp-grpc-tls-ca" title="#opt-accesslog-otlp-grpc-tls-ca">`accesslog.otlp.grpc.tls.ca`</a> | The path to the certificate authority used for the secure connection to the OpenTelemetry Collector, it defaults to the system bundle. |                                  | No       |
| <a id="opt-accesslog-otlp-grpc-tls-cert" href="#opt-accesslog-otlp-grpc-tls-cert" title="#opt-accesslog-otlp-grpc-tls-cert">`accesslog.otlp.grpc.tls.cert`</a> | The path to the certificate to use for the OpenTelemetry Collector.                                                                    |                                  | No       |
| <a id="opt-accesslog-otlp-grpc-tls-key" href="#opt-accesslog-otlp-grpc-tls-key" title="#opt-accesslog-otlp-grpc-tls-key">`accesslog.otlp.grpc.tls.key`</a> | The path to the key to use for the OpenTelemetry Collector.                                                                            |                                  | No       |
| <a id="opt-accesslog-otlp-grpc-tls-insecureSkipVerify" href="#opt-accesslog-otlp-grpc-tls-insecureSkipVerify" title="#opt-accesslog-otlp-grpc-tls-insecureSkipVerify">`accesslog.otlp.grpc.tls.insecureSkipVerify`</a> | Instructs the OpenTelemetry Collector to accept any certificate presented by the server regardless of the hostname in the certificate. | false                            | No       |

#### resourceAttributes

The `resourceAttributes` option allows setting the resource attributes sent along the traces.
Traefik also supports the `OTEL_RESOURCE_ATTRIBUTES` env variable to set up the resource attributes.

!!! info "Kubernetes Resource Attributes Detection"

    Additionally, Traefik automatically discovers the following [Kubernetes resource attributes](https://opentelemetry.io/docs/specs/semconv/non-normative/k8s-attributes/) when running in a Kubernetes cluster:
    
    - `k8s.namespace.name`
    - `k8s.pod.uid`
    - `k8s.pod.name`
    
    Note that this automatic detection can fail, like if the Traefik pod is running in host network mode.
    In this case, you should provide the attributes with the option or the env variable.

### Traefik CLF format fields

It's the default format provided by Traefik.
Below the fields displayed with the Traefik CLF format:

```html
<remote_IP_address> - <client_user_name_if_available> [<timestamp>] 
"<request_method> <request_path> <request_protocol>" <HTTP_status> <content-length> 
"<request_referrer>" "<request_user_agent>" <number_of_requests_received_since_Traefik_started>
"<Traefik_router_name>" "<Traefik_server_URL>" <request_duration_in_ms>ms
```

!!! info "`<HTTP_status>` is the downstream status"

    In both CLF formats, `<HTTP_status>` is the `DownstreamStatus`, the status sent to the client.
    The backend status (`OriginStatus`) is only available with the `json` format.

!!! info "`<remote_IP_address>` is the `ClientHost` field"

    In both CLF formats, `<remote_IP_address>` is the [`ClientHost`](#opt-ClientHost) field.
    When the entry point keeps an incoming `X-Forwarded-For` header, `<remote_IP_address>` is the value of that header and can be a comma-separated list of addresses.

### Generic CLF format fields

Below the fields displayed with the generic CLF format:

```html
<remote_IP_address> - <client_user_name_if_available> [<timestamp>] 
"<request_method> <request_path> <request_protocol>" <HTTP_status> <content-length> 
"<request_referrer>" "<request_user_agent>"
```

### JSON format fields

| Field                   | Description                                                                                                                                                                                                                                                                                                                                                                           |
|-------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| <a id="opt-StartUTC" href="#opt-StartUTC" title="#opt-StartUTC">`StartUTC`</a> | The time at which request processing started.                                                                                                                                                                                                                                                                                                                                         |
| <a id="opt-StartLocal" href="#opt-StartLocal" title="#opt-StartLocal">`StartLocal`</a> | The local time at which request processing started.                                                                                                                                                                                                                                                                                                                                   |
| <a id="opt-Duration" href="#opt-Duration" title="#opt-Duration">`Duration`</a> | The total time taken (in nanoseconds) by processing the response, including the origin server's time but not the log writing time.                                                                                                                                                                                                                                                    |
| <a id="opt-entryPointName" href="#opt-entryPointName" title="#opt-entryPointName">`entryPointName`</a> | The name of the EntryPoint that received the request. |
| <a id="opt-RouterName" href="#opt-RouterName" title="#opt-RouterName">`RouterName`</a> | The name of the Traefik  router.                                                                                                                                                                                                                                                                                                                                                      |
| <a id="opt-ServiceName" href="#opt-ServiceName" title="#opt-ServiceName">`ServiceName`</a> | The name of the Traefik backend.                                                                                                                                                                                                                                                                                                                                                      |
| <a id="opt-ServiceURL" href="#opt-ServiceURL" title="#opt-ServiceURL">`ServiceURL`</a> | The URL of the Traefik backend.                                                                                                                                                                                                                                                                                                                                                       |
| <a id="opt-ServiceAddr" href="#opt-ServiceAddr" title="#opt-ServiceAddr">`ServiceAddr`</a> | The IP:port of the Traefik backend (extracted from `ServiceURL`).                                                                                                                                                                                                                                                                                                                     |
| <a id="opt-ClientAddr" href="#opt-ClientAddr" title="#opt-ClientAddr">`ClientAddr`</a> | The remote address in its original form (usually IP:port).                                                                                                                                                                                                                                                                                                                            |
| <a id="opt-ClientHost" href="#opt-ClientHost" title="#opt-ClientHost">`ClientHost`</a> | The value of the `X-Forwarded-For` header if present, which can be a comma-separated list of addresses (see [`forwardedHeaders`](../entrypoints.md#opt-forwardedHeaders-trustedIPs) for when Traefik keeps it), otherwise the remote IP address from which the client request was received. Traefik doesn't check these addresses. |
| <a id="opt-ClientPort" href="#opt-ClientPort" title="#opt-ClientPort">`ClientPort`</a> | The remote TCP port from which the client request was received.                                                                                                                                                                                                                                                                                                                       |
| <a id="opt-ClientUsername" href="#opt-ClientUsername" title="#opt-ClientUsername">`ClientUsername`</a> | The username provided in the URL, if present.                                                                                                                                                                                                                                                                                                                                         |
| <a id="opt-RequestAddr" href="#opt-RequestAddr" title="#opt-RequestAddr">`RequestAddr`</a> | The HTTP Host header (usually IP:port). This is treated as not a header by the Go API.                                                                                                                                                                                                                                                                                                |
| <a id="opt-RequestHost" href="#opt-RequestHost" title="#opt-RequestHost">`RequestHost`</a> | The HTTP Host server name (not including port).                                                                                                                                                                                                                                                                                                                                       |
| <a id="opt-RequestPort" href="#opt-RequestPort" title="#opt-RequestPort">`RequestPort`</a> | The TCP port from the HTTP Host.                                                                                                                                                                                                                                                                                                                                                      |
| <a id="opt-RequestMethod" href="#opt-RequestMethod" title="#opt-RequestMethod">`RequestMethod`</a> | The HTTP method.                                                                                                                                                                                                                                                                                                                                                                      |
| <a id="opt-RequestPath" href="#opt-RequestPath" title="#opt-RequestPath">`RequestPath`</a> | The HTTP request URI, not including the scheme, host or port.                                                                                                                                                                                                                                                                                                                         |
| <a id="opt-RequestProtocol" href="#opt-RequestProtocol" title="#opt-RequestProtocol">`RequestProtocol`</a> | The version of HTTP requested.                                                                                                                                                                                                                                                                                                                                                        |
| <a id="opt-RequestScheme" href="#opt-RequestScheme" title="#opt-RequestScheme">`RequestScheme`</a> | The HTTP scheme requested `http` or `https`.                                                                                                                                                                                                                                                                                                                                          |
| <a id="opt-RequestContentSize" href="#opt-RequestContentSize" title="#opt-RequestContentSize">`RequestContentSize`</a> | The number of bytes in the request entity (a.k.a. body) sent by the client.                                                                                                                                                                                                                                                                                                           |
| <a id="opt-OriginDuration" href="#opt-OriginDuration" title="#opt-OriginDuration">`OriginDuration`</a> | The time taken (in nanoseconds) by the origin server ('upstream') to return its response.                                                                                                                                                                                                                                                                                             |
| <a id="opt-OriginContentSize" href="#opt-OriginContentSize" title="#opt-OriginContentSize">`OriginContentSize`</a> | The content length specified by the origin server, or 0 if unspecified.                                                                                                                                                                                                                                                                                                               |
| <a id="opt-OriginStatus" href="#opt-OriginStatus" title="#opt-OriginStatus">`OriginStatus`</a> | The HTTP status code resulting from proxying the request to a backend: either the one returned by that backend, or the one computed when the server could not be reached (`502`, `504`, ...). See [Origin vs. Downstream Status](../../../observe/logs-and-access-logs.md#origin-vs-downstream-status). |
| <a id="opt-DownstreamStatus" href="#opt-DownstreamStatus" title="#opt-DownstreamStatus">`DownstreamStatus`</a> | The HTTP status code sent **to the client**, after the middleware chain has run. See [Origin vs. Downstream Status](../../../observe/logs-and-access-logs.md#origin-vs-downstream-status).                                                                                                                                                                         |
| <a id="opt-DownstreamContentSize" href="#opt-DownstreamContentSize" title="#opt-DownstreamContentSize">`DownstreamContentSize`</a> | The number of bytes in the response entity returned to the client. This is in addition to the "Content-Length" header, which may be present in the origin response.                                                                                                                                                                                                                   |
| <a id="opt-RequestCount" href="#opt-RequestCount" title="#opt-RequestCount">`RequestCount`</a> | The number of requests received since the Traefik instance started.                                                                                                                                                                                                                                                                                                                   |
| <a id="opt-GzipRatio" href="#opt-GzipRatio" title="#opt-GzipRatio">`GzipRatio`</a> | The response body compression ratio achieved.                                                                                                                                                                                                                                                                                                                                         |
| <a id="opt-Overhead" href="#opt-Overhead" title="#opt-Overhead">`Overhead`</a> | The processing time overhead (in nanoseconds) caused by Traefik.                                                                                                                                                                                                                                                                                                                      |
| <a id="opt-RetryAttempts" href="#opt-RetryAttempts" title="#opt-RetryAttempts">`RetryAttempts`</a> | The amount of attempts the request was retried.                                                                                                                                                                                                                                                                                                                                       |
| <a id="opt-TLSVersion" href="#opt-TLSVersion" title="#opt-TLSVersion">`TLSVersion`</a> | The TLS version used by the connection (e.g. `1.2`) (if connection is TLS).                                                                                                                                                                                                                                                                                                           |
| <a id="opt-TLSCipher" href="#opt-TLSCipher" title="#opt-TLSCipher">`TLSCipher`</a> | The TLS cipher used by the connection (e.g. `TLS_ECDHE_RSA_WITH_3DES_EDE_CBC_SHA`) (if connection is TLS).                                                                                                                                                                                                                                                                            |
| <a id="opt-TLSCurve" href="#opt-TLSCurve" title="#opt-TLSCurve">`TLSCurve`</a> | The TLS key exchange group used by the connection, named as in Go's [`CurveID`](https://pkg.go.dev/crypto/tls#CurveID) (e.g. `X25519MLKEM768` for a post-quantum one) (if connection is TLS). It is absent for a TLS 1.2 RSA key exchange.                                                                                                                                                                                                   |
| <a id="opt-TLSClientSubject" href="#opt-TLSClientSubject" title="#opt-TLSClientSubject">`TLSClientSubject`</a> | The string representation of the TLS client certificate's Subject (e.g. `CN=username,O=organization`).                                                                                                                                                                                                                                                                                |
| <a id="opt-trace-id" href="#opt-trace-id" title="#opt-trace-id">`trace_id`</a> | The trace identifier, formatted as a 32-hex digit string. It identifies the request across services, including upstream ones managed by Traefik. Emitted only when [tracing](./tracing.md) is enabled for the request, through the router [`observability.tracing`](../../routing-configuration/http/routing/observability.md#opt-tracing) option or, by default, the EntryPoint [`observability.tracing`](../entrypoints.md#opt-observability-tracing) option. |
| <a id="opt-span-id" href="#opt-span-id" title="#opt-span-id">`span_id`</a> | The identifier of the Traefik root span (EntryPoint) within the request trace, formatted as a 16-hex digit string. Emitted only when [tracing](./tracing.md) is enabled for the request, through the router [`observability.tracing`](../../routing-configuration/http/routing/observability.md#opt-tracing) option or, by default, the EntryPoint [`observability.tracing`](../entrypoints.md#opt-observability-tracing) option. |
| <a id="opt-KubernetesIngressNamespace" href="#opt-KubernetesIngressNamespace" title="#opt-KubernetesIngressNamespace">`KubernetesIngressNamespace`</a> | The namespace of the Kubernetes Ingress resource the router handles. Emitted when the router originates from the Kubernetes Ingress or Kubernetes Ingress Nginx provider. |
| <a id="opt-KubernetesIngressName" href="#opt-KubernetesIngressName" title="#opt-KubernetesIngressName">`KubernetesIngressName`</a> | The name of the Kubernetes Ingress resource the router handles. Emitted when the router originates from the Kubernetes Ingress or Kubernetes Ingress Nginx provider. |
| <a id="opt-KubernetesIngressRouteNamespace" href="#opt-KubernetesIngressRouteNamespace" title="#opt-KubernetesIngressRouteNamespace">`KubernetesIngressRouteNamespace`</a> | The namespace of the Kubernetes IngressRoute (CRD) the router handles. Emitted when the router originates from the Kubernetes CRD provider. |
| <a id="opt-KubernetesIngressRouteName" href="#opt-KubernetesIngressRouteName" title="#opt-KubernetesIngressRouteName">`KubernetesIngressRouteName`</a> | The name of the Kubernetes IngressRoute (CRD) the router handles. Emitted when the router originates from the Kubernetes CRD provider. |
| <a id="opt-KubernetesServiceNamespace" href="#opt-KubernetesServiceNamespace" title="#opt-KubernetesServiceNamespace">`KubernetesServiceNamespace`</a> | The namespace of the Kubernetes Service that handled the request. Available with all Kubernetes providers. Stamped per request from the actual backend chosen by the load balancing strategy, so it reflects the real target even under multi-service routes, TraefikService weighted/mirroring, or cross-namespace references. |
| <a id="opt-KubernetesServiceName" href="#opt-KubernetesServiceName" title="#opt-KubernetesServiceName">`KubernetesServiceName`</a> | The name of the Kubernetes Service that handled the request. See `KubernetesServiceNamespace` for the per-request semantics. |
| <a id="opt-KubernetesServicePort" href="#opt-KubernetesServicePort" title="#opt-KubernetesServicePort">`KubernetesServicePort`</a> | The port of the Kubernetes Service that handled the request. See `KubernetesServiceNamespace` for the per-request semantics. |

### Log Rotation

Traefik does not rotate the access log file.
When Traefik receives a USR1 signal, it closes and opens again the access log file.
This lets an external program, such as `logrotate`, rotate the access log file.

The USR1 signal has no effect on the Traefik log file.
Traefik rotates the Traefik log file with the options [`log.maxSize`](#opt-log-maxSize), [`log.maxAge`](#opt-log-maxAge), and [`log.maxBackups`](#opt-log-maxBackups).

!!! warning
    This does not work on Windows due to the lack of USR signals.

### Time Zones

Traefik will timestamp each log line in UTC time by default.

It is possible to configure the Traefik to timestamp in a specific timezone by ensuring the following configuration has been made in your environment:

1. Provide time zone data to `/etc/localtime` or `/usr/share/zoneinfo` (based on your distribution) or set the environment variable TZ to the desired timezone.
2. Specify the field `StartLocal` by dropping the field named `StartUTC` (available on the default Common Log Format (CLF) as well as JSON): `accesslog.fields.names.StartUTC=drop`.

Example utilizing Docker Compose:

```yaml
services:
  traefik:
    image: traefik:v3.8
    environment:
      - TZ=US/Alaska
    command:
      - --accesslog.fields.names.StartUTC=drop
      - --providers.docker
    ports:
      - 80:80
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
```

## TCP Access Logs

TCP access logs concern the connections handled by the TCP routers.
They are configured independently from the HTTP [access logs](#accesslogs):
enabling one does not enable the other.
The `observability` options of the EntryPoints and routers do not apply to them.

Traefik writes one log line per connection, in the JSON format, once the connection is closed.
The fields are named after the [OpenTelemetry semantic conventions](https://opentelemetry.io/docs/specs/semconv/) attributes,
and use the `traefik.` prefix when no attribute exists.

### Configuration Example

```yaml tab="File (YAML)"
tcpAccessLog:
  filePath: "/var/log/traefik/tcp-access.log"
```

```toml tab="File (TOML)"
[tcpAccessLog]
  filePath = "/var/log/traefik/tcp-access.log"
```

```sh tab="CLI"
--tcpaccesslog=true
--tcpaccesslog.filepath=/var/log/traefik/tcp-access.log
```

### Configuration Options

| Field      | Description    | Default | Required |
|:-----------|:--------------------------|:--------|:---------|
| <a id="opt-tcpAccessLog-filePath" href="#opt-tcpAccessLog-filePath" title="#opt-tcpAccessLog-filePath">`tcpAccessLog.filePath`</a> | By default, the TCP access logs are written to the standard output.<br />You can configure a file path instead using the `filePath` option. |  | No      |
| <a id="opt-tcpAccessLog-dualOutput" href="#opt-tcpAccessLog-dualOutput" title="#opt-tcpAccessLog-dualOutput">`tcpAccessLog.dualOutput`</a> | Force Stdio logging, even if OTLP is configured. By default, Stdio logging is disabled when OTLP is enabled for performance reasons. | false      | No      |
| <a id="opt-tcpAccessLog-bufferingSize" href="#opt-tcpAccessLog-bufferingSize" title="#opt-tcpAccessLog-bufferingSize">`tcpAccessLog.bufferingSize`</a> | To write the TCP access logs asynchronously, set `bufferingSize` to a value greater than zero.<br />The value specifies the capacity, in log lines, of the in-memory queue.<br />Each log line keeps the time the connection was closed, even when it is written later on. | 0 | No      |

### Log Rotation

As for the HTTP access logs, when Traefik receives a USR1 signal, it closes and opens again the TCP access log file.
This lets an external program, such as `logrotate`, rotate the TCP access log file.
See [Log Rotation](#log-rotation) for more details.

### OpenTelemetry

Traefik supports OpenTelemetry for TCP access logs.
As for the HTTP access logs, it requires the [`experimental.otlpLogs`](#opentelemetry_1) option to be enabled.

!!! warning
    This is an experimental feature.

The `tcpAccessLog.otlp` options are the same as the [`accessLog.otlp`](#opt-accesslog-otlp-serviceName) ones.
Each field is sent as an attribute of the OpenTelemetry log record.

```yaml tab="File (YAML)"
experimental:
  otlpLogs: true

tcpAccessLog:
  # Keep Stdio logs alongside OTEL logging
  dualOutput: true
  otlp:
    http:
      endpoint: https://collector:4318/v1/logs
```

```toml tab="File (TOML)"
[experimental]
  otlpLogs = true

[tcpAccessLog]
  dualOutput = true

[tcpAccessLog.otlp]
  http.endpoint = "https://collector:4318/v1/logs"
```

```sh tab="CLI"
--experimental.otlpLogs=true
--tcpaccesslog.dualoutput=true
--tcpaccesslog.otlp.http.endpoint=https://collector:4318/v1/logs
```

### Fields

| Field             | Description |
|-------------------|-------------|
| <a id="opt-time" href="#opt-time" title="#opt-time">`time`</a> | The time the connection was closed, in the RFC 3339 format. |
| <a id="opt-traefik-entrypoint-name" href="#opt-traefik-entrypoint-name" title="#opt-traefik-entrypoint-name">`traefik.entrypoint.name`</a> | The name of the EntryPoint that accepted the connection. |
| <a id="opt-traefik-router-name" href="#opt-traefik-router-name" title="#opt-traefik-router-name">`traefik.router.name`</a> | The name of the TCP router that handled the connection. |
| <a id="opt-traefik-service-name" href="#opt-traefik-service-name" title="#opt-traefik-service-name">`traefik.service.name`</a> | The name of the TCP service the connection was forwarded to. |
| <a id="opt-traefik-tls-mode" href="#opt-traefik-tls-mode" title="#opt-traefik-tls-mode">`traefik.tls.mode`</a> | How the router handles TLS: `none`, `terminated` or `passthrough`.<br />It can be absent for the [connections not handled by a router](#connections-not-handled-by-a-router). |
| <a id="opt-traefik-connection-received-bytes" href="#opt-traefik-connection-received-bytes" title="#opt-traefik-connection-received-bytes">`traefik.connection.received_bytes`</a> | The number of bytes received from the client. With TLS termination, the decrypted bytes are counted. |
| <a id="opt-traefik-connection-sent-bytes" href="#opt-traefik-connection-sent-bytes" title="#opt-traefik-connection-sent-bytes">`traefik.connection.sent_bytes`</a> | The number of bytes sent to the client. With TLS termination, the decrypted bytes are counted. |
| <a id="opt-traefik-connection-duration" href="#opt-traefik-connection-duration" title="#opt-traefik-connection-duration">`traefik.connection.duration`</a> | The duration of the connection, in seconds, from the time the EntryPoint accepted it.<br />It includes the time spent reading the first bytes used for routing, e.g. the TLS ClientHello, and the TLS handshake. |
| <a id="opt-client-address" href="#opt-client-address" title="#opt-client-address">`client.address`</a> | The IP address of the client. |
| <a id="opt-client-port" href="#opt-client-port" title="#opt-client-port">`client.port`</a> | The port of the client. |
| <a id="opt-server-address" href="#opt-server-address" title="#opt-server-address">`server.address`</a> | The server name sent by the client (SNI), for the TLS connections, including the passthrough ones. |
| <a id="opt-tls-protocol-version" href="#opt-tls-protocol-version" title="#opt-tls-protocol-version">`tls.protocol.version`</a> | The TLS version, when the TLS is terminated by Traefik. |
| <a id="opt-tls-cipher" href="#opt-tls-cipher" title="#opt-tls-cipher">`tls.cipher`</a> | The TLS cipher suite, when the TLS is terminated by Traefik. |
| <a id="opt-tls-curve" href="#opt-tls-curve" title="#opt-tls-curve">`tls.curve`</a> | The key exchange group, e.g. `X25519MLKEM768` for a post-quantum one, when the TLS is terminated by Traefik.<br />It is absent for a TLS 1.2 RSA key exchange. |
| <a id="opt-tls-client-subject" href="#opt-tls-client-subject" title="#opt-tls-client-subject">`tls.client.subject`</a> | The subject of the client certificate, when the TLS is terminated by Traefik and the client provides one. |
| <a id="opt-tls-client-hash-sha256" href="#opt-tls-client-hash-sha256" title="#opt-tls-client-hash-sha256">`tls.client.hash.sha256`</a> | The SHA-256 fingerprint of the client certificate, as an uppercase hexadecimal string, when the TLS is terminated by Traefik and the client provides one.<br />Unlike the subject, it identifies the certificate uniquely, e.g. when a certificate is renewed with the same subject. |
| <a id="opt-error-type" href="#opt-error-type" title="#opt-error-type">`error.type`</a> | Why the EntryPoint closed the connection before a router handled it (see [below](#connections-not-handled-by-a-router)). |

### Connections Not Handled by a Router

Traefik also logs the connections an EntryPoint closes before a router handles them.
Their `error.type` field tells why.
They have no service and no byte counts,
and the other fields are only present when Traefik knows them,
e.g. the `server.address` once the TLS ClientHello is read.

| Error type | Description |
|------------|-------------|
| <a id="opt-connection-closed" href="#opt-connection-closed" title="#opt-connection-closed">`connection_closed`</a> | The client closed the connection before sending enough data to route it. |
| <a id="opt-timeout" href="#opt-timeout" title="#opt-timeout">`timeout`</a> | The client did not send enough data to route the connection in time. |
| <a id="opt-invalid-client-hello" href="#opt-invalid-client-hello" title="#opt-invalid-client-hello">`invalid_client_hello`</a> | The TLS ClientHello could not be read. |
| <a id="opt-invalid-connection-data" href="#opt-invalid-connection-data" title="#opt-invalid-connection-data">`invalid_connection_data`</a> | The connection data used for routing could not be read. |
| <a id="opt-no-matching-router" href="#opt-no-matching-router" title="#opt-no-matching-router">`no_matching_router`</a> | No TCP router matches the Postgres STARTTLS connection.<br />The other connections no TCP router matches are forwarded to the HTTP routers. |
| <a id="opt-postgres-error" href="#opt-postgres-error" title="#opt-postgres-error">`postgres_error`</a> | The Postgres STARTTLS negotiation failed. |
| <a id="opt-invalid-tls-options" href="#opt-invalid-tls-options" title="#opt-invalid-tls-options">`invalid_tls_options`</a> | The TLS options of the router matching the connection are invalid.<br />The log line has the router name for a TCP router. |
| <a id="opt-tls-handshake-error" href="#opt-tls-handshake-error" title="#opt-tls-handshake-error">`tls_handshake_error`</a> | The TLS handshake of the connection forwarded to the HTTPS routers failed. |
| <a id="opt-no-http-request" href="#opt-no-http-request" title="#opt-no-http-request">`no_http_request`</a> | The connection forwarded to the HTTP routers was closed without serving any request, e.g. because its bytes are not an HTTP request. |

The connections forwarded to the HTTP routers are only part of the TCP access logs when they serve no request,
as the HTTP access logs log their requests.

{% include-markdown "includes/traefik-for-business-applications.md" %}
