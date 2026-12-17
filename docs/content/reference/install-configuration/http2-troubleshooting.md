---
title: "ERR_HTTP2_PROTOCOL_ERROR with SETTINGS_NO_RFC7540_PRIORITIES"
description: "Diagnose net::ERR_HTTP2_PROTOCOL_ERROR when a TLS-terminating intermediary forwards SETTINGS_NO_RFC7540_PRIORITIES after the first HTTP/2 SETTINGS frame."
---

# ERR_HTTP2_PROTOCOL_ERROR with SETTINGS_NO_RFC7540_PRIORITIES

Use this page when Chromium reports `net::ERR_HTTP2_PROTOCOL_ERROR` before a request reaches a Traefik Proxy router and the access log has no entry for the request.

## Symptom

The browser closes the HTTP/2 session before Traefik Proxy receives the request headers, so the router and the access log do not record the request.
A direct connection to Traefik Proxy succeeds, while the connection through a TLS-terminating intermediary fails.

In Chromium NetLog or in the browser's HTTP/2 debug output, the close reason reports `net_error = -337` and:

```text
spdy::SETTINGS_DEPRECATE_HTTP2_PRIORITIES value changed after first SETTINGS frame.
```

## Cause

Traefik Proxy serves HTTP/2 through Go's `net/http` server, which sends `SETTINGS_NO_RFC7540_PRIORITIES` (setting `0x9`) with a value of `1` in its first SETTINGS frame.
[RFC 9218, Section 2.1](https://www.rfc-editor.org/rfc/rfc9218.html#section-2.1) defines this setting and requires it to stay unchanged after the first SETTINGS frame.

The failure comes from an intermediary that terminates TLS and copies connection-specific settings between two HTTP/2 connections.
When the intermediary sends its own first SETTINGS frame to the browser without setting `0x9`, the browser observes the initial value `0`.
If the intermediary then forwards Traefik Proxy's setting `0x9 = 1` in a later SETTINGS frame on that same browser connection, the browser treats the change as a protocol error and closes the session.
Chromium checks for this change in [`spdy_session.cc`](https://github.com/chromium/chromium/blob/main/net/spdy/spdy_session.cc#L2330-L2342).
The same ordering problem is discussed in [golang/go#77947](https://github.com/golang/go/issues/77947).

## Check the Intermediary

1. Send the request directly to Traefik Proxy from the same client.
   If the direct request succeeds, the intermediary is part of the failing path.
2. Capture the browser's NetLog or the first two SETTINGS frames received from the intermediary.
   The first frame omits setting `0x9`, and the second frame introduces setting `0x9 = 1`.
3. Check whether the intermediary terminates TLS and copies settings from the connection to the server onto the connection to the browser.
   The durable fix is for the intermediary to negotiate HTTP/2 priority settings independently on each connection.

## Mitigation

Traefik Proxy has no entry point option that suppresses only `SETTINGS_NO_RFC7540_PRIORITIES` while retaining HTTP/2, and it keeps the current default of advertising the setting.
Suppressing only this advertisement requires an upstream change in Go.
The `DisableClientPriority` field on Go's `http.Server` controls how the server schedules streams and does not suppress the setting.

If the intermediary is outside your control, configure the affected hostname to negotiate HTTP/1.1 while the intermediary issue is investigated.
You can restrict the ALPN protocols with the [`alpnProtocols`](../routing-configuration/http/tls/tls-options.md#alpn-protocols) TLS option.
This page covers one HTTP/2 interoperability issue between a browser and an intermediary.
If the symptoms differ, use client-side diagnostics to identify the cause of `net::ERR_HTTP2_PROTOCOL_ERROR`.
