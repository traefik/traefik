---
title: "Setup Traefik Proxy on Linux with systemd"
description: "Learn how to install Traefik Proxy on a Linux server and run it as a systemd service with routing configuration from the file provider."
---

# Setup Traefik Proxy on Linux with systemd

This guide shows how to run Traefik Proxy directly on a Linux server without a container orchestrator.
You install the Traefik binary, run it as a systemd service, and configure routing with the [file provider](../reference/install-configuration/providers/others/file.md).

## Prerequisites

- A Linux server with systemd.
- A user account with `sudo` access.
- `curl` and `tar`.
- A backend service for Traefik to route traffic to. The example uses `http://127.0.0.1:8081`.

## Install the Traefik Binary

Download the release archive for your Linux architecture from the [Traefik releases page](https://github.com/traefik/traefik/releases), then extract and install the binary. Replace `<version>` and the architecture in the archive name with the values for the release you downloaded.

```bash
tar -xzf traefik_<version>_linux_amd64.tar.gz
sudo install -m 0755 traefik /usr/local/bin/traefik
traefik version
```

The `traefik version` command prints the installed version.

## Create the Service User and Directories

Create a dedicated system user for Traefik and the configuration directories:

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin traefik
sudo mkdir -p /etc/traefik/dynamic
sudo chown -R root:traefik /etc/traefik
sudo chmod 750 /etc/traefik /etc/traefik/dynamic
```

## Create the Configuration Files

The file `/etc/traefik/traefik.yaml` holds the install configuration.
It defines the entry point and enables the file provider, which reads routing configuration from `/etc/traefik/dynamic`.

Create `/etc/traefik/traefik.yaml`:

```yaml
entryPoints:
  web:
    address: ":80"

providers:
  file:
    directory: "/etc/traefik/dynamic"
```

Do not put `http.routers`, `http.services`, or `http.middlewares` in `/etc/traefik/traefik.yaml`.
The file provider reads routers, services, and middlewares from the files in `/etc/traefik/dynamic`.

Create `/etc/traefik/dynamic/routes.yaml` to route requests for `app.example.com` to the backend service:

```yaml
http:
  routers:
    app:
      rule: "Host(`app.example.com`)"
      entryPoints:
        - web
      service: app

  services:
    app:
      loadBalancer:
        servers:
          - url: "http://127.0.0.1:8081"
```

Set ownership and permissions so the `traefik` user can read the files:

```bash
sudo chown root:traefik /etc/traefik/traefik.yaml /etc/traefik/dynamic/routes.yaml
sudo chmod 640 /etc/traefik/traefik.yaml /etc/traefik/dynamic/routes.yaml
```

## Create the systemd Service

The repository includes an example systemd unit in [`contrib/systemd/traefik.service`](https://github.com/traefik/traefik/blob/v3.8/contrib/systemd/traefik.service) with additional hardening options.
Create `/etc/systemd/system/traefik.service` with the following minimal configuration:

```ini
[Unit]
Description=Traefik
Documentation=https://doc.traefik.io/traefik/
After=network-online.target
Wants=network-online.target

[Service]
User=traefik
AmbientCapabilities=CAP_NET_BIND_SERVICE
Type=notify
ExecStart=/usr/local/bin/traefik --configFile=/etc/traefik/traefik.yaml
Restart=always
WatchdogSec=1s

[Install]
WantedBy=multi-user.target
```

The `AmbientCapabilities=CAP_NET_BIND_SERVICE` option lets the `traefik` user bind to port 80.
If you enable ACME, make sure the `traefik` user can write to the certificate storage file, for example `/etc/traefik/acme.json`.
If you add the hardening options from `contrib/systemd/traefik.service`, also set `ReadWritePaths` to that file.

## Start the Service

Reload systemd, start Traefik, and check its status:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now traefik.service
sudo systemctl status traefik.service
```

Traefik now serves requests on port 80 and routes requests for `app.example.com` to `http://127.0.0.1:8081`.

## Verify the Setup

Send a request with the host name configured in the router:

```bash
curl -H 'Host: app.example.com' http://127.0.0.1/
```

You receive the response from your backend service.
To follow the Traefik logs, run:

```bash
journalctl -u traefik.service -f
```

{% include-markdown "includes/traefik-for-business-applications.md" %}
