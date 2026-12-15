---
title: "Traefik REST Documentation"
description: "Update Traefik Proxy's dynamic configuration over its REST API. Read the technical documentation."
---

# Traefik & REST

Update Traefik's [routing configuration](../../../routing-configuration/overview.md) by sending a JSON dynamic configuration over HTTP, instead of using a file or a service registry.

## Configuration Example

Enable the REST provider as detailed below:

```yaml tab="File (YAML)"
providers:
  rest: {}
```

```toml tab="File (TOML)"
[providers.rest]
```

```bash tab="CLI"
--providers.rest=true
```

!!! info "Insecure Mode"

    Set `providers.rest.insecure=true` to serve the REST endpoint directly on the entry point named `traefik`, without authentication. Only enable this on a trusted network.

## Configuration Options

| Field | Description | Default | Required |
|:------|:------------|:--------|:---------|
| <a id="opt-providers-rest" href="#opt-providers-rest" title="#opt-providers-rest">`providers.rest`</a> | Enables the REST provider. | false | No |
| <a id="opt-providers-rest-insecure" href="#opt-providers-rest-insecure" title="#opt-providers-rest-insecure">`providers.rest.insecure`</a> | Activates the REST provider directly on the entry point named `traefik`, without authentication. | false | No |

## Updating the Configuration

Send the dynamic configuration as JSON with a `PUT` request to `/api/providers/rest`:

```bash
curl -X PUT -H "Content-Type: application/json" \
  --data-binary @dynamic-config.json \
  http://localhost:8080/api/providers/rest
```

Requests larger than **10 MiB** are rejected with a `413 Request Entity Too Large` response, and the configuration they carry is discarded.
