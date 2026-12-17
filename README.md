# Velo

Velo is a small, self-hosted web mail client for one to five people. A Go
server keeps a disposable local cache and search index, serves a Preact SPA
embedded in the same binary, and talks to your existing IMAP and SMTP servers.
The mail server remains the source of truth; Velo still speaks plain HTTP to an
HTTPS reverse proxy by default.

## Quickstart

The fastest path is a container. You need a copy of this repository, Docker, and
the IMAP and SMTP host names for your mail provider.

```sh
make docker
cp velo.toml.example velo.toml
# Edit velo.toml: imap.host, smtp.host and public_url. Leave
# data_dir = "/var/lib/velo"; that is where the volume below is mounted.
mkdir -p data
sudo chown -R 65532:65532 data

docker run -d --name velo \
  --network host \
  -v "$PWD/velo.toml:/etc/velo/velo.toml:ro" \
  -v "$PWD/data:/var/lib/velo" \
  velo:latest

curl -fsS http://127.0.0.1:8080/healthz
```

Host networking means the container reaches the host's `127.0.0.1` directly, so
the example's `listen = "127.0.0.1:8080"` and `trusted_proxies = ["127.0.0.1"]`
stay valid and a same-host proxy is seen as `127.0.0.1`. Per-IP sign-in limits
therefore stay per user. This arrangement holds on a Linux host. If you must
publish a port mapping instead (`-p ...`), the peer Velo sees is the runtime's
port-forwarding address, which differs between Docker, Podman and Docker
Desktop; discover it from the request log and list it in
`http.trusted_proxies` as `docs/operator.md` §3 describes. Open
`http://127.0.0.1:8080` through the proxy you use in front of it, or point
`public_url` at `http://127.0.0.1:8080` while trying it locally. See
[docs/operator.md](docs/operator.md) for the reverse-proxy arrangement, built-in
TLS, configuration reference, backups, upgrades and the binary install path.

## Build from source

Go 1.26 or newer and Node.js 24 or newer are required.

```sh
make build
cp velo.toml.example velo.toml
# Edit the two mail servers. For a local, unprivileged run, override the
# container paths from the example: ./data is writable and public_url
# matches the plain-HTTP address you browse to.
VELO_DATA_DIR=./data VELO_PUBLIC_URL=http://127.0.0.1:8080 ./bin/velo -config velo.toml
```

The example's `data_dir = "/var/lib/velo"` and HTTPS `public_url` are the
production and container defaults. The overrides above keep a source build
working without root or a proxy; drop them once you run it as a service with
that directory and an HTTPS origin (see the operator guide).

`make test` runs the offline unit tier. `make lint` checks both backing code and
the web app, and `make test-integration` exercises the built binary as a real
process.

## Documentation

- [Operator guide](docs/operator.md): install, configure, proxy, back up, upgrade.
- [SPEC.md](SPEC.md): product and protocol behavior, including the configuration
  rationale in §4 and operations in §17.
- [TESTING.md](TESTING.md): test tiers and the budgets every change must keep.
