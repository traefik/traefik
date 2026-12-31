---
title: "Setup Traefik Proxy with Podman Quadlet"
description: "Learn how to run Traefik Proxy as a rootless Podman container managed by systemd with Quadlet and socket activation."
---

# Setup Traefik Proxy with Podman Quadlet

This guide shows how to run Traefik Proxy with rootless Podman as a systemd user service using [Quadlet](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html) files.
The example uses socket activation for ports 80 and 443 and exposes a whoami service through the Docker provider.

## Prerequisites

- Podman 4.4 or later with the Quadlet generator.
- A systemd user session.
- `ip_unprivileged_port_start` set to 80 or lower so the user service can listen on ports 80 and 443. Check the value with `cat /proc/sys/net/ipv4/ip_unprivileged_port_start`.

Enable user lingering to keep the service running after you log out:

```bash
loginctl enable-linger "$USER"
```

## Create the Directories

Create the directories for the Quadlet files and the systemd socket units:

```bash
mkdir -p ~/.config/containers/systemd ~/.config/systemd/user
```

## Create the Network

Create the `~/.config/containers/systemd/traefik.network` file to attach Traefik and the demo service to the same Podman network:

```ini
[Network]
```

## Create the Socket Units

Create the `~/.config/systemd/user/traefik-http.socket` file for the `web` entry point:

```ini
[Socket]
ListenStream=80
FileDescriptorName=web
Service=traefik.service

[Install]
WantedBy=sockets.target
```

Create the `~/.config/systemd/user/traefik-https.socket` file for the `websecure` entry point:

```ini
[Socket]
ListenStream=443
FileDescriptorName=websecure
Service=traefik.service

[Install]
WantedBy=sockets.target
```

The `FileDescriptorName` values match the Traefik entry point names, so Traefik uses the sockets provided by systemd.
For more details, see [Systemd Socket Activation](../reference/install-configuration/entrypoints.md#systemd-socket-activation).

## Create the Traefik Container Unit

Create the `~/.config/containers/systemd/traefik.container` file:

```ini
[Unit]
After=traefik-http.socket traefik-https.socket
Requires=traefik-http.socket traefik-https.socket

[Service]
Sockets=traefik-http.socket traefik-https.socket

[Container]
ContainerName=traefik
Image=docker.io/library/traefik:v3.8
Exec=--entrypoints.web --entrypoints.websecure --providers.docker --providers.docker.exposedbydefault=false
Network=traefik.network
Volume=%t/podman/podman.sock:/var/run/docker.sock
SecurityLabelDisable=true

[Install]
WantedBy=default.target
```

The `Volume` directive mounts the rootless Podman socket so the Docker provider can discover containers.
Set `SecurityLabelDisable=true` only on systems with SELinux enabled, where it lets the container access the Podman socket. It disables SELinux label separation for the Traefik container, so remove the line when SELinux is not enabled.

!!! warning "Podman Socket Access"

    A container that mounts the Podman socket can manage every container of the user running it. Use this setup only when you trust the Traefik image and its configuration.

## Create the Demo Service

Create the `~/.config/containers/systemd/whoami.container` file:

```ini
[Container]
ContainerName=whoami
Image=docker.io/traefik/whoami
Network=traefik.network
Label="traefik.enable=true"
Label="traefik.http.routers.whoami.rule=Host(`whoami.example.com`)"
Label="traefik.http.services.whoami.loadbalancer.server.port=80"
```

## Start the Services

Reload the systemd user manager to generate the service units from the Quadlet files, then start the Podman socket, the demo service, the socket units, and Traefik:

```bash
systemctl --user daemon-reload
systemctl --user start podman.socket
systemctl --user start whoami.service
systemctl --user start traefik-http.socket traefik-https.socket
systemctl --user start traefik.service
```

Check that the services are running:

```bash
systemctl --user status traefik.service whoami.service
```

## Verify the Setup

Send a request to the whoami service through Traefik:

```bash
curl -H 'Host: whoami.example.com' http://127.0.0.1/
```

The whoami service responds with information about the request.
To follow the Traefik logs, run:

```bash
journalctl --user -u traefik.service -f
```

Traefik now runs as a rootless Podman container managed by systemd, listens on ports 80 and 443 through socket activation, and routes requests to the whoami service. To learn more, see the [Docker provider](../reference/install-configuration/providers/docker.md) and [Systemd Socket Activation](../reference/install-configuration/entrypoints.md#systemd-socket-activation) references.

{% include-markdown "includes/traefik-for-business-applications.md" %}
