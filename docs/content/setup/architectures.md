---
title: "Supported Hardware Architectures"
description: "Learn which operating systems and CPU architectures Traefik Proxy provides prebuilt binaries and container images for."
---

# Supported Hardware Architectures

Traefik Proxy is distributed as prebuilt binaries and container images for multiple operating systems and CPU architectures.

## Prebuilt Binaries

Each release provides binaries for the following platforms:

| Operating System | Architectures |
|------------------|---------------|
| Linux | `386`, `amd64`, `arm` (`v6` and `v7`), `arm64`, `ppc64le`, `s390x`, `riscv64` |
| macOS (Darwin) | `amd64`, `arm64` |
| Windows | `386`, `amd64`, `arm64` |
| FreeBSD | `386`, `amd64` |
| OpenBSD | `386`, `amd64`, `riscv64` |

Download the archive matching your operating system and architecture from the [releases page](https://github.com/traefik/traefik/releases).

The container images built from this repository provide the `linux/amd64` and `linux/arm64` platforms by default.

## Other Architectures

If your platform does not have a prebuilt binary, you can build Traefik Proxy from source with Go.
Prebuilt binaries are built with `CGO_ENABLED=0`, so no C toolchain is required.
For build instructions, see [Building and Testing](../contributing/building-testing.md).

{% include-markdown "includes/traefik-for-business-applications.md" %}
