# Interop containers (`make test-interop`)

> **Note for operators:** This directory's `docker-compose.yml`, `dovecot/`, and
> `smtpsink/` are for **automated integration and E2E testing only** (`make
> test-interop` and `make e2e`). To deploy Velo itself in a container using
> `deploy/Dockerfile`, follow [docs/operator/installation.md](../docs/operator/installation.md).

`deploy/docker-compose.yml` starts the interop tier's dependencies (TESTING §2.3,
SPEC §19):

| Service            | Profile(s)        | What it proves                                  |
|--------------------|-------------------|-------------------------------------------------|
| `dovecot-full`     | full              | QRESYNC, CONDSTORE, SPECIAL-USE, MOVE, IDLE     |
| `dovecot-minimal`  | minimal           | IMAP4rev1 + UIDPLUS only (COPY+STORE+EXPUNGE)   |
| `smtpsink`         | full, minimal     | SMTP submission over TLS and STARTTLS           |

Both Dovecot profiles offer **implicit TLS (993)** and **STARTTLS (143)** with a
single harness CA. `make test-interop` mints that CA (and both leaf
certificates) into `deploy/.certs/` *before* `compose up`, so the containers and
the Go tests share one trust anchor (TESTING §11.1). `.certs/` is generated, not
checked in.

## Accounts

Both Dovecot profiles use a `passwd-file` passdb/userdb mounted from
`deploy/.accounts/`, which `make test-interop` generates with
`tools/interopaccts`. The file holds a fixed pool of known accounts
(`acct-0001@interop.test` … `acct-0512@interop.test`), each with the shared
password `canary-password` and its own maildir under `/srv/vmail/<user>`.

The Go harness allocates one account per contract row (TESTING §2.3, §4.2), so
each row starts against a fresh, empty mailbox and never sees another row's
mail. A username outside the file — including the auth contract's `nobody` —
is refused, which a `static` passdb could not do (036 B1/B2).

The SMTP sink keeps the shared canary login, since its contract floor is a
per-account accepted-message directory rather than a full user database.

## Minimal profile

The minimal profile advertises only `IMAP4rev1` and `UIDPLUS` via
`imap_capability`, so the capability-gated contract rows run their documented
fallbacks (COPY+STORE+EXPUNGE for move; no MODSEQ; no special-use attributes).
The server *supports* more than it advertises — that is the point: a client that
trusts advertised capabilities must fall back correctly.

## Ports

The stack binds loopback only. The Go tests discover endpoints from
`INTEROP_*` environment variables exported by the Makefile; the defaults match
the compose file:

| Variable                | Default          |
|-------------------------|------------------|
| `INTEROP_FULL_HOST`     | `localhost`      |
| `INTEROP_FULL_IMAPS`    | `1993`           |
| `INTEROP_FULL_STARTTLS` | `1143`           |
| `INTEROP_MIN_HOST`      | `localhost`      |
| `INTEROP_MIN_IMAPS`     | `2993`           |
| `INTEROP_MIN_STARTTLS`  | `2143`           |
| `INTEROP_SMTP_STARTTLS` | `2587`           |
| `INTEROP_SMTP_TLS`      | `2465`           |
| `INTEROP_CA_FILE`       | `deploy/.certs/ca.pem` |

The certificate SANs are `imap.full.test`, `imap.minimal.test` and
`smtp.test`; the tests resolve those names to `127.0.0.1` through an injected
resolver and dial the vetted address, so the network guard is exercised too.

| Variable                  | Default                          |
|---------------------------|----------------------------------|
| `INTEROP_ACCOUNTS_FILE`   | `deploy/.accounts/accounts.txt`  |
