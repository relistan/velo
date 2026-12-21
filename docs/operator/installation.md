# Installation

Velo can be run as a distroless container (recommended) or as a single native
binary under a service manager such as systemd.

---

## Container (Docker / Podman)

The repository includes a multi-stage `deploy/Dockerfile` that compiles the web
UI and Go binary into a minimal `gcr.io/distroless/static-debian12:nonroot`
image running as non-root UID/GID `65532`.

> **Note:** `deploy/docker-compose.yml` in this repository is for the
> automated Dovecot/SMTP interop and E2E test suites (`make test-interop`,
> `make e2e`), **not** for production deployment. See
> [deploy/README.md](../../deploy/README.md).

### 1. Build the image

```sh
make docker                 # tags velo:latest
```

### 2. Prepare configuration and data directory

```sh
cp velo.toml.example velo.toml
# Edit velo.toml: set imap.host, smtp.host, and public_url.
# Leave data_dir = "/var/lib/velo" to match the container volume mount.
mkdir -p data
sudo chown -R 65532:65532 data
```

A Docker named volume inherits `/var/lib/velo`'s `65532:65532` ownership
automatically; a host bind mount such as `./data` needs the `chown` above.
Mount `velo.toml` read-only at `/etc/velo/velo.toml` (the default `-config` path
in the image). The image also includes `/etc/velo/velo.toml.example` for
reference.

### 3. Run with host networking (Linux, recommended)

```sh
docker run -d --name velo \
  --restart unless-stopped \
  --network host \
  -v "$PWD/velo.toml:/etc/velo/velo.toml:ro" \
  -v "$PWD/data:/var/lib/velo" \
  velo:latest
```

With `--network host` on Linux, the container reaches the host's loopback
directly, so the example config's `listen = "127.0.0.1:8080"` and
`http.trusted_proxies = ["127.0.0.1"]` work unchanged: a same-host reverse proxy
reaches Velo from `127.0.0.1`, `X-Forwarded-For` is honoured, and per-IP
sign-in limits stay per user.

### Alternative: port mapping (`-p`) or Docker Compose

On Docker Desktop, Podman's VM, or bridged Compose networks, `--network host`
does not share the host's loopback. If you publish a port mapping instead
(`-p 127.0.0.1:8080:8080`):

1. Set `listen = "0.0.0.0:8080"` (or pass `-e VELO_LISTEN=0.0.0.0:8080`) so the
   forwarded connection reaches Velo inside the container.
2. Discover the actual peer IP Velo sees — it is the runtime's port-forwarding
   address, which varies between Docker, Podman, and Docker Desktop (do not
   guess a fixed bridge IP; Velo never logs client IPs). On Linux/macOS you can
   capture one request:
   ```sh
   curl -fsS http://127.0.0.1:8080/healthz &
   sudo tcpdump -n -c 1 -i any 'tcp port 8080 and tcp[tcpflags] & tcp-syn != 0'
   ```
   Or if your reverse proxy runs in another container on the same user-defined
   Docker network, inspect that network with `docker network inspect <network>`
   to get the proxy container's stable IP.
3. Add that peer IP (or subnet CIDR) to `http.trusted_proxies` and restart Velo.

Example `compose.yaml` for a production host-networked setup:

```yaml
services:
  velo:
    image: velo:latest
    restart: unless-stopped
    network_mode: host
    volumes:
      - ./velo.toml:/etc/velo/velo.toml:ro
      - ./data:/var/lib/velo
```

---

## Native Binary

Go 1.26+ and Node.js 24+ are required on the build machine, **not** on the
target server.

```sh
make build
sudo install -m 0755 bin/velo /usr/local/bin/velo
sudo useradd --system --home-dir /var/lib/velo --shell /usr/sbin/nologin velo
sudo mkdir -p /etc/velo
sudo install -d -m 0700 -o velo -g velo /var/lib/velo
sudo install -m 0600 -o velo -g velo velo.toml.example /etc/velo/velo.toml
```

Edit `/etc/velo/velo.toml` (`imap.host`, `smtp.host`, `public_url`, and
`data_dir = "/var/lib/velo"`), then test-run it as the `velo` user:

```sh
sudo -u velo /usr/local/bin/velo -config /etc/velo/velo.toml
```

On first start, Velo creates `velo.db`, `users/`, and the image-proxy signing
secret inside `data_dir`, prints the effective configuration to stdout (secrets
masked), and begins listening.

### Example systemd unit

Create `/etc/systemd/system/velo.service`:

```ini
[Unit]
Description=Velo Webmail
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=velo
Group=velo
ExecStart=/usr/local/bin/velo -config /etc/velo/velo.toml
Restart=on-failure
RestartSec=5
TimeoutStopSec=35

NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/velo

[Install]
WantedBy=multi-user.target
```

`TimeoutStopSec=35` gives Velo's 30-second graceful shutdown drain enough room
to submit pending Undo-Send messages and close IMAP connections cleanly before
systemd sends `SIGKILL`.

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now velo
```

---

## Health check

The distroless container has no shell or `curl`, so probe `/healthz` from the
host, reverse proxy, or monitoring system:

```sh
curl -fsS http://127.0.0.1:8080/healthz
```

`/healthz` returns `200 OK` with body `ok` once the HTTP server is listening. It
is a liveness/readiness check for the web process and does not dial IMAP/SMTP.
