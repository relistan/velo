# Reverse Proxy & TLS

The recommended and tested deployment is **plain HTTP on loopback behind an HTTPS
reverse proxy** (nginx, Caddy, Apache, or similar). Built-in HTTPS (`[tls]`) is
also supported when you want to run Velo directly without a proxy.

Built-in TLS and a fronting reverse proxy are **alternatives** — do not enable
`[tls]` when terminating TLS at a proxy.

---

## How Velo interacts with a proxy

In `velo.toml`:

```toml
listen     = "127.0.0.1:8080"
public_url = "https://mail.example.com"

[http]
trusted_proxies = ["127.0.0.1"]
```

- **`public_url`** tells Velo the external origin users type in the browser. It
  controls cookie `Secure` flags, CSRF `Origin` validation on state-changing
  requests, and `Strict-Transport-Security` (HSTS). Velo logs a startup warning
  if `public_url` is not `https://`.
- **`http.trusted_proxies`** lists the IP addresses or CIDRs of proxies allowed
  to supply `X-Forwarded-For`. Velo parses `X-Forwarded-For` right-to-left,
  skipping trusted proxies. If your proxy's peer IP is missing from this list,
  every user shares one rate-limit bucket and one attacker can throttle sign-ins
  for everyone.
- **SSE streaming (`/api/events`):** Velo keeps a Server-Sent Events stream open
  per signed-in tab and sends a keepalive comment every 25 seconds. Disable
  response buffering in your proxy and allow long read timeouts so live updates
  are delivered immediately.

---

## nginx

```nginx
server {
    listen 443 ssl;
    server_name mail.example.com;

    ssl_certificate     /etc/letsencrypt/live/mail.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/mail.example.com/privkey.pem;

    # Match limits.attachment_mb (plus multipart/MIME overhead).
    client_max_body_size 32m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # /api/events is Server-Sent Events; do not buffer it.
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
```

If nginx runs on the same host (or with the container's `--network host`),
`http.trusted_proxies = ["127.0.0.1"]` matches the connection peer.

---

## Caddy

```caddyfile
mail.example.com {
    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
    }
}
```

Caddy sets `X-Forwarded-For` and `X-Forwarded-Proto` automatically, and
`flush_interval -1` ensures `/api/events` SSE frames flush immediately without
buffering. Keep `http.trusted_proxies = ["127.0.0.1"]` when Caddy runs on the
same host.

---

## Built-in HTTPS (no proxy)

If you prefer Velo to terminate TLS itself (TLS 1.2 minimum), omit
`[http].trusted_proxies` (or keep it empty) and configure `[tls]` instead.

### With an existing certificate and key

```toml
listen     = ":443"
public_url = "https://mail.example.com"

[tls]
cert = "/etc/velo/cert.pem"
key  = "/etc/velo/key.pem"
```

### With automatic ACME (Let's Encrypt)

```toml
listen     = ":443"
public_url = "https://mail.example.com"

[tls]
acme_domain = "mail.example.com"
```

Requirements for built-in HTTPS:

- `public_url` must use `https://`.
- `listen`'s port must match `public_url`'s port (`443` unless `public_url`
  names another port).
- For `acme_domain`, Velo caches certificates under `<data_dir>/acme` and
  attempts to bind port `80` for HTTP-01 challenges (falling back to TLS-ALPN-01
  with a warning if port `80` is unavailable).
- Remember that an unprivileged user (`65532` or `velo`) cannot bind privileged
  ports (`80`/`443`) unless granted `CAP_NET_BIND_SERVICE` (e.g., via
  `AmbientCapabilities=CAP_NET_BIND_SERVICE` in systemd or container
  capabilities).
