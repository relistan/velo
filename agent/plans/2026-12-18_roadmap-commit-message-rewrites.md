# Proposed roadmap commit-message rewrites

Review-only proposal for `silkroad/run-df713fd2d543c76e`. No history was rewritten and no commits were created.

## How this is organized

The branch has 39 roadmap items. Each item is bracketed by its `silkroad snapshot: post:commit:a1` endpoint, and its implementation appears as one or more tree-changing `silkroad snapshot: post:implement:a1` commits, sometimes with `supervisor-guard` or review fixups. The table below treats each item as one logical commit and proposes the subject and summary that would describe the net change. `Range` starts at the first commit after the previous item’s post-commit snapshot; `Implementation` lists the content-bearing commits; `Post-commit` is the snapshot that ends the item.

## Proposed replacements

| # | Roadmap item | Range | Implementation commits | Proposed subject |
|---:|---|---|---|---|
| 1 | `001-scaffold-config` | `9fa9f2f..acd40d6` | `c4e3f12`, `4e75b3f` | Build the Go scaffold, config loader, and test-budget tooling |
| 2 | `002-store-velodb` | `2d92457..5561a85` | `cfd906f` | Add the velo.db store, migrations, and per-user persistence |
| 3 | `003-netguard` | `47c81fe..2f477cb` | `7559a51`, `b10f7e9` | Add the connection security and network guard |
| 4 | `004-vault-sessions` | `2be6f1a..1f1e32e` | `b80e15f` | Add the credential vault, cookie sessions, and sign-in rate limits |
| 5 | `005-auth-signin` | `8e4ea89..6520aca` | `349cdfb`, `e3d12f9` | Add the sign-in API, IMAP capability gate, and mail-server fakes |
| 6 | `006-signin-web` | `10eb488..463f110` | `753d773` | Build the web scaffold and sign-in flow with server discovery |
| 7 | `007-main-serve` | `5449c94..ef5d378` | `abc0e3c` | Wire cmd/velo to serve HTTP and HTTPS with security middleware |
| 8 | `008-ipc-imapc` | `6d6b3f0..b80d677` | `6da4a8f` | Add the imapc wrapper, connection lanes, and IMAP contract suite |
| 9 | `009-cache-store` | `d5acb6f..9286c15` | `6e91560`, `6cc82e0` | Add the disposable cache.db schema, FTS index, migration, and sweeps |
| 10 | `010-thread-assign` | `c6b33c2..573e758` | `32949c4`, `f5e238e` | Implement conversation threading with stable thread keys and fixtures |
| 11 | `011-worker-folders` | `e6f3b37..75dbc30` | `4637483`, `6ac8242`, `3936753` | Add account workers, folder sync, and special-use role assignment |
| 12 | `012-sync-ingest` | `405b615..c643bea` | `1e28ed2`, `c184a00`, `2a204ac`, `2130b23` | Implement header sync, message ingest, backfill, and thread hookup |
| 13 | `013-list-api` | `90b3dde..3d8c2e1` | `1c99c89`, `fefb850`, `5c06c48` | Add folder management and thread-list APIs with golden responses |
| 14 | `014-spa-shell` | `2be94f8..74b84d0` | `6857e66`, `8f35acf` | Build the SPA shell, routing, navigation, and list UI |
| 15 | `015-render-sanitize` | `dc6a446..3007d1d` | `b351859`, `d16dad4`, `31c6829`, `10729c1`, `862c837` | Implement MIME parsing, HTML sanitization, CSS filtering, and quote handling |
| 16 | `016-message-html` | `7f2396e..0553012` | `f4a1016`, `dfb662b`, `54b704f` | Add the sandboxed message HTML endpoint and image policy |
| 17 | `017-attachments-proxy` | `17042bc..749453c` | `2e5cf62` | Add attachment downloads, inline parts, and the guarded image proxy |
| 18 | `018-conversation-view` | `81839b0..9ea3df8` | `68f859a` | Add the conversation detail API and threaded reading view |
| 19 | `019-action-planner` | `977223e..0004e97` | `7a93cd2`, `2f65ae5` | Add the pure action planner and undo inverse rules |
| 20 | `020-events-sse` | `3c6efc6..07c3ee5` | `3dc704e`, `f3eb8e4`, `10fb99c` | Add the SSE event hub and SPA event/toast handling |
| 21 | `021-optimistic-actions` | `f239a86..53053f4` | `b14eb92`, `b2ebe2a`, `a544daa` | Add optimistic actions, undo windows, and action failure recovery |
| 22 | `022-idle-resync` | `0c0bb64..88936cf` | `d96c308` | Implement IDLE push, polling, and cache resync |
| 23 | `023-compose-mime` | `74f223c..e12b726` | `1728426`, `22cde9d` | Implement compose MIME building and reply/forward quoting |
| 24 | `024-drafts-server` | `7663691..4815eea` | `c53d314`, `238fb82`, `a15dac9`, `a9698b8` | Add server-side drafts, uploads, autosave, and conflict handling |
| 25 | `025-smtp-outbox` | `f8fdede..0244b10` | `ec5395c`, `13878da`, `2736d06` | Add SMTP submission, the outbox, Undo Send, and credential updates |
| 26 | `026-compose-window` | `dd3b3a4..ed816a5` | `d8be112` | Build the docked compose window and contact autocomplete |
| 27 | `027-draft-ux` | `13ed921..4f074c5` | `d66e394`, `8661b8a`, `17014c6` | Add draft autosave UX, send toasts, Undo Send, and failure recovery |
| 28 | `028-search-parser` | `4423715..b5325ce` | `6080e80`, `44d5de1`, `251985e`, `859370c` | Implement the Gmail-style search parser and SQL/IMAP translation |
| 29 | `029-search-execution` | `d69116d..3f23709` | `217b2b6`, `ea67c9e`, `aa20d3a`, `48d25f7`, `1442349` | Execute search across SQL and the server-side IMAP pass |
| 30 | `030-search-ui` | `3abda8b..2b1e8ab` | `c3b2d08`, `6d0d723` | Add the search bar, routes, result merging, and Advanced form |
| 31 | `031-settings` | `0b4e247..d62597b` | `54cd4ff`, `25ba1c7` | Add the settings API, settings screen, sign-out, and cache clearing |
| 32 | `032-keyboard` | `84f7532..8663cdb` | `9ba0544` | Implement the keyboard shortcut dispatcher and accessible controls |
| 33 | `033-theme-a11y` | `790c0e8..818b423` | `d941231`, `1609e6f`, `bda3932`, `4cf71c9` | Unify design tokens, density, dark mode, responsive layout, and accessibility |
| 34 | `034-list-interactions` | `7dac6f3..83d7fdc` | `e67994c`, `95503cc`, `fed3f39`, `770743d`, `f33f872`, `cc8de78` | Add list hover actions, selection, drag-and-drop, and prefetch |
| 35 | `035-isolation-limits` | `5060436..e80d638` | `24184cb`, `934b542` | Add per-session API rate limits and isolation checks |
| 36 | `036-interop-perf` | `48bafb7..dbae087` | `4af43d6`, `32d0013` | Add interop containers, server-of-record tests, and performance budgets |
| 37 | `037-e2e-playwright` | `2e2fe1b..30a4dbc` | `9814896`, `80ba677`, `9b5ee8c`, `a31ee11`, `29683e5`, `7d2230f` | Add the Playwright harness and spec §19 journey suites |
| 38 | `038-deferred-ui` | `03f047f..1682ff4` | `acd179d`, `c834756`, `096411e` | Add quote collapsing, PDF preview, popout replies, and multiple compose windows |
| 39 | `039-ship` | `3c9eb04..4fd4488` | `8d78fca`, `9bfa8b4`, `587161d`, `b6882aa`, `59f3020` | Ship the container image, operator docs, and deployment checks |

### 01. `001-scaffold-config`

- **Roadmap title:** Go scaffold, test tooling, and the config package (module, deps, Makefile, lint, budget checker, testsupport; TOML defaults, VELO_ overrides, validation, masked startup dump)
- **Range:** `9fa9f2f..acd40d6` (`post:commit:a1`: `acd40d6`)
- **Implementation snapshot(s):** `c4e3f12`, `4e75b3f`
- **Net diff:** 35 files changed, 4934 insertions(+)

**Proposed subject**

```text
Build the Go scaffold, config loader, and test-budget tooling
```

**Proposed summary**

Add the module, Makefile, golangci configuration, shared test-support package, and the test-budget reporter. Implement the configuration package with TOML defaults, VELO_ environment overrides, validation, and a masked startup dump, with tests covering defaults, rejected values, and credential redaction.

### 02. `002-store-velodb`

- **Roadmap title:** velo.db store: users, sessions, settings, secrets, migrations, user-hash paths
- **Range:** `2d92457..5561a85` (`post:commit:a1`: `5561a85`)
- **Implementation snapshot(s):** `cfd906f`
- **Net diff:** 24 files changed, 2826 insertions(+)

**Proposed subject**

```text
Add the velo.db store, migrations, and per-user persistence
```

**Proposed summary**

Implement SQLite schema management and migrations for users, sessions, settings, sender identities, and server secrets. Hash user identities into safe on-disk paths, establish per-user isolation and rollback behavior, and test migrations, concurrent startup, and log redaction.

### 03. `003-netguard`

- **Roadmap title:** Connection security and the network guard (TLS/STARTTLS, verified certificates, private-network refusal, vetted-address dialing; test-CA integration tests)
- **Range:** `47c81fe..2f477cb` (`post:commit:a1`: `2f477cb`)
- **Implementation snapshot(s):** `7559a51`, `b10f7e9`
- **Other tree-changing snapshots:** `ccf4fc9` (`post:plan_verify:a1`), `94664d4` (`supervisor-guard`)
- **Net diff:** 22 files changed, 2258 insertions(+), 9 deletions(-)

**Proposed subject**

```text
Add the connection security and network guard
```

**Proposed summary**

Introduce the netguard package for verified TLS and STARTTLS connections, certificate trust including test CAs, private-network refusal, and vetted-address dialing. Add unit and integration coverage for refusal uniformity, dial behavior, and connection security, and update the project graph accordingly.

### 04. `004-vault-sessions`

- **Roadmap title:** Credential vault, cookie sessions, sliding expiry, brute-force limits
- **Range:** `2be6f1a..1f1e32e` (`post:commit:a1`: `1f1e32e`)
- **Implementation snapshot(s):** `b80e15f`
- **Net diff:** 17 files changed, 2499 insertions(+), 3 deletions(-)

**Proposed subject**

```text
Add the credential vault, cookie sessions, and sign-in rate limits
```

**Proposed summary**

Seal stored credentials to the browser session cookie, implement sliding cookie sessions for remember and non-remember modes, and add per-account, per-IP, and request-window brute-force limits. Derive client IPs from trusted proxies, support sign-out of one or all sessions, and cover cross-user and ciphertext-boundary behavior with tests.

### 05. `005-auth-signin`

- **Roadmap title:** Sign-in API and capability gate, with FakeMailServer/FakeSMTP and their contract suites
- **Range:** `8e4ea89..6520aca` (`post:commit:a1`: `6520aca`)
- **Implementation snapshot(s):** `349cdfb`, `e3d12f9`
- **Other tree-changing snapshots:** `9ca228c` (`supervisor-guard`)
- **Net diff:** 34 files changed, 3730 insertions(+), 18 deletions(-)

**Proposed subject**

```text
Add the sign-in API, IMAP capability gate, and mail-server fakes
```

**Proposed summary**

Implement sign-in through IMAP with a uniform credential refusal, specific connection/security/capability errors, capability checks for IMAP4rev1/rev2 and MOVE or UIDPLUS, and the 15-second connection budget. Add rate-limiting, golden API responses, FakeMailServer/FakeSMTP contract coverage, and tests proving no authentication occurs before TLS or leaks credentials.

### 06. `006-signin-web`

- **Roadmap title:** Web scaffold and the sign-in page (Vite/Vitest, budget reporter, FakeApi, design tokens, sign-in form with Advanced servers)
- **Range:** `10eb488..463f110` (`post:commit:a1`: `463f110`)
- **Implementation snapshot(s):** `753d773`
- **Other tree-changing snapshots:** `16493be` (`supervisor-guard`), `93c5963` (`supervisor-guard-after`)
- **Net diff:** 59 files changed, 7457 insertions(+), 41 deletions(-)

**Proposed subject**

```text
Build the web scaffold and sign-in flow with server discovery
```

**Proposed summary**

Add the Vite/Vitest web app, design tokens, FakeApi and FakeClock test harnesses, bundle-size and test-budget reporters, and the sign-in form with Advanced server fields. Implement server discovery with SRV preference and safe downgrade handling, and cover form errors, SRV prefill, network isolation, and password non-leakage.

### 07. `007-main-serve`

- **Roadmap title:** cmd/velo: Deps wiring, security headers and body caps, healthz, graceful shutdown, built-in HTTPS
- **Range:** `5449c94..ef5d378` (`post:commit:a1`: `ef5d378`)
- **Implementation snapshot(s):** `abc0e3c`
- **Other tree-changing snapshots:** `843c90f` (`supervisor-guard`), `af7ec82` (`supervisor-guard`)
- **Net diff:** 32 files changed, 2490 insertions(+), 21 deletions(-)

**Proposed subject**

```text
Wire cmd/velo to serve HTTP and HTTPS with security middleware
```

**Proposed summary**

Assemble the command’s dependencies and startup/shutdown lifecycle, including config loading, store and worker wiring, readiness, graceful shutdown, built-in HTTPS, and port-zero handling. Add security headers, CSRF protection, body caps, JSON API errors, SPA fallback behavior, and integration coverage for serving the built binary.

### 08. `008-ipc-imapc`

- **Roadmap title:** imapc wrapper, connection budget, and the IMAP contract suite (fake in unit tier, go-imap memory server in integration)
- **Range:** `6d6b3f0..b80d677` (`post:commit:a1`: `b80d677`)
- **Implementation snapshot(s):** `6da4a8f`
- **Net diff:** 17 files changed, 4021 insertions(+), 96 deletions(-)

**Proposed subject**

```text
Add the imapc wrapper, connection lanes, and IMAP contract suite
```

**Proposed summary**

Implement the IMAP client wrapper with fixed per-user connection lanes, reconnects after dropped connections, capability gating, and graceful close behavior. Add folder, fetch, store, search, append, expunge, move/fallback, CHANGEDSINCE, and IDLE operations with sentinel error mapping, then hold both the fake and integration server to one mailbox contract suite.

### 09. `009-cache-store`

- **Roadmap title:** cache.db schema, FTS index, prepared schema, user migration, disposable-rebuild rule, cache sweeps
- **Range:** `d5acb6f..9286c15` (`post:commit:a1`: `9286c15`)
- **Implementation snapshot(s):** `6e91560`, `6cc82e0`
- **Net diff:** 18 files changed, 3777 insertions(+), 5 deletions(-)

**Proposed subject**

```text
Add the disposable cache.db schema, FTS index, migration, and sweeps
```

**Proposed summary**

Build the per-user cache schema for folders, messages, bodies, parts, and FTS with diacritic-aware indexing, cascading deletes, and oldest-first body eviction. Add disposable-corruption rebuild handling, idle-cache sweeping, user-migration adoption of settings, and cache-focused tests for rebuild, concurrency, eviction, and cleanup.

### 10. `010-thread-assign`

- **Roadmap title:** Conversation threading, pure, with its capped fixture corpus and stable thread keys
- **Range:** `c6b33c2..573e758` (`post:commit:a1`: `573e758`)
- **Implementation snapshot(s):** `32949c4`, `f5e238e`
- **Other tree-changing snapshots:** `ef7eddb` (`supervisor-guard`), `20bec9c` (`supervisor-guard`), `2b0d8d2` (`post:review:a1`)
- **Net diff:** 18 files changed, 5851 insertions(+)

**Proposed subject**

```text
Implement conversation threading with stable thread keys and fixtures
```

**Proposed summary**

Add pure threading logic for subject normalization, reference merging, participant/date fallback, the 100-message cap, duplicate-copy joins, and first-seen reference recording. Make conversation keys stable across merges and late parents, then exercise the behavior through unit, property, corpus, and store-backed tests.

### 11. `011-worker-folders`

- **Roadmap title:** Account worker lifecycle and folder sync, with special-use role assignment
- **Range:** `e6f3b37..75dbc30` (`post:commit:a1`: `75dbc30`)
- **Implementation snapshot(s):** `4637483`, `6ac8242`, `3936753`
- **Other tree-changing snapshots:** `46c4cc9` (`supervisor-guard`), `d33e8f7` (`supervisor-guard`), `8344048` (`supervisor-guard-after`)
- **Net diff:** 20 files changed, 2784 insertions(+), 5 deletions(-)

**Proposed subject**

```text
Add account workers, folder sync, and special-use role assignment
```

**Proposed summary**

Create one lifecycle-managed worker per user that owns the cache writer and IMAP pool, coalesces duplicate starts, idles out after ten minutes, and classifies retryable versus fatal failures. Implement folder LIST/STATUS synchronization, delimiter-based hierarchy repair, special-use and name-based role assignment, vanished-folder cleanup, and worker lifecycle tests.

### 12. `012-sync-ingest`

- **Roadmap title:** Header sync, message ingest and threading hookup, backfill, sync triggers, inbox-first ordering
- **Range:** `405b615..c643bea` (`post:commit:a1`: `c643bea`)
- **Implementation snapshot(s):** `1e28ed2`, `c184a00`, `2a204ac`, `2130b23`
- **Other tree-changing snapshots:** `57a719e` (`supervisor-guard`), `830a60d` (`supervisor-guard`), `c991764` (`pipeline: run plan_verify and review on deepseek-v4.1-flash-1017`), `39693f9` (`supervisor-guard`), `31a53ab` (`supervisor-guard`), `883d42d` (`supervisor-guard`), `7537cd8` (`supervisor-guard-after`), `bab4a75` (`supervisor-guard`), `f7c579a` (`supervisor-guard`)
- **Net diff:** 27 files changed, 4577 insertions(+), 64 deletions(-)

**Proposed subject**

```text
Implement header sync, message ingest, backfill, and thread hookup
```

**Proposed summary**

Add newest-first header fetching and atomic message ingestion with parts, flags, references, address counters, and store-backed threading. Support inbox-first initial ordering, backfill, UIDVALIDITY drops with counter reversal, duplicate-message joins, cursor-based incremental sync, and per-folder failure tolerance, with corpus and sync tests covering repeatability.

### 13. `013-list-api`

- **Roadmap title:** Folder management endpoints (count-in-confirmation deletes) and the thread-list API, with golden files
- **Range:** `90b3dde..3d8c2e1` (`post:commit:a1`: `3d8c2e1`)
- **Implementation snapshot(s):** `1c99c89`, `fefb850`, `5c06c48`
- **Other tree-changing snapshots:** `7016b27` (`supervisor-guard`), `e8d0e91` (`supervisor-guard-after`)
- **Net diff:** 42 files changed, 5354 insertions(+), 38 deletions(-)

**Proposed subject**

```text
Add folder management and thread-list APIs with golden responses
```

**Proposed summary**

Implement authenticated folder listing, create, rename/move, and delete with non-empty and child-folder safeguards, plus cache-backed thread and message-list views with pagination and aggregate counts. Persist the user’s IMAP connection mode, expose closed error codes and CSRF-protected mutations, and pin the API and FakeApi behavior with golden files.

### 14. `014-spa-shell`

- **Roadmap title:** SPA shell: router, top bar, navigation, message list, pagination, in-memory client cache
- **Range:** `2be94f8..74b84d0` (`post:commit:a1`: `74b84d0`)
- **Implementation snapshot(s):** `6857e66`, `8f35acf`
- **Net diff:** 39 files changed, 3211 insertions(+), 53 deletions(-)

**Proposed subject**

```text
Build the SPA shell, routing, navigation, and list UI
```

**Proposed summary**

Add the session bootstrap and `/api/session` contract, route parsing for role, folder, page, and thread views, and the signed-in shell with navigation counts and folder tree. Render conversation/message rows from session settings, implement pagination and in-memory caching, and handle signed-out, syncing, missing-folder, and stale-response states.

### 15. `015-render-sanitize`

- **Roadmap title:** MIME parsing and part choice, HTML sanitizing, CSS pass, URL rewriting, quote wrapping; hostile corpus wired in with goldens
- **Range:** `dc6a446..3007d1d` (`post:commit:a1`: `3007d1d`)
- **Implementation snapshot(s):** `b351859`, `d16dad4`, `31c6829`, `10729c1`, `862c837`
- **Other tree-changing snapshots:** `ffc29fd` (`supervisor-guard`), `55832b0` (`supervisor-guard`), `f10b041` (`supervisor-guard`), `51bcdc5` (`supervisor-guard`), `0bf125c` (`supervisor-guard-after`), `01f5662` (`supervisor-guard-after`), `0050dea` (`supervisor-guard-after`), `bb178a4` (`render: remove a leaked throwaway probe test from the run branch`), `294e4a0` (`supervisor-guard`)
- **Net diff:** 41 files changed, 5967 insertions(+), 2 deletions(-)

**Proposed subject**

```text
Implement MIME parsing, HTML sanitization, CSS filtering, and quote handling
```

**Proposed summary**

Parse raw messages and choose the HTML or text part, decode charsets, sanitize HTML to a mail-safe allowlist, and filter CSS including obfuscated URLs and custom-property abuse. Rewrite or proxy resources, wrap quoted history, and add hostile-corpus, golden, and layout-survival tests.

### 16. `016-message-html`

- **Roadmap title:** Message body endpoint, sandboxed script-less iframe with strict CSP, hidden-images policy, sender image allowlist
- **Range:** `7f2396e..0553012` (`post:commit:a1`: `0553012`)
- **Implementation snapshot(s):** `f4a1016`, `dfb662b`, `54b704f`
- **Other tree-changing snapshots:** `182f4f0` (`supervisor-guard`)
- **Net diff:** 30 files changed, 3040 insertions(+), 33 deletions(-)

**Proposed subject**

```text
Add the sandboxed message HTML endpoint and image policy
```

**Proposed summary**

Add the message HTML API with a strict frame CSP and stable error contract, foreground body fetching, and deflated raw-body caching. Keep remote images hidden by default, support CID parts, signed image-proxy URLs, and sender image allowlists, and wire the script-less sandboxed iframe and image banner into the SPA.

### 17. `017-attachments-proxy`

- **Roadmap title:** Attachment parts, safe downloads, image lightbox, cid: inline images, and the guarded image proxy
- **Range:** `17042bc..749453c` (`post:commit:a1`: `749453c`)
- **Implementation snapshot(s):** `2e5cf62`
- **Net diff:** 33 files changed, 2569 insertions(+), 21 deletions(-)

**Proposed subject**

```text
Add attachment downloads, inline parts, and the guarded image proxy
```

**Proposed summary**

Implement safe attachment and raw-message downloads, exact-part fetching, large-message text-only reduction, and CID inline part resolution. Add the signed image proxy with user-scoped verification, single-address network-guard dialing, redirect refusal, image sniffing, and strict CSP/nosniff responses, plus the SPA lightbox and URL helpers.

### 18. `018-conversation-view`

- **Roadmap title:** Conversation view: message collapsing, folder chips, own replies from Sent, copy dedup, mark-read-on-open
- **Range:** `81839b0..9ea3df8` (`post:commit:a1`: `9ea3df8`)
- **Implementation snapshot(s):** `68f859a`
- **Net diff:** 25 files changed, 2407 insertions(+), 9 deletions(-)

**Proposed subject**

```text
Add the conversation detail API and threaded reading view
```

**Proposed summary**

Return one conversation oldest-first with deduplicated copies, unioned flags and folders, parts, and view-aware junk/trash handling. Mark unread messages seen on open without failing the read, and build the SPA conversation view with message collapsing, folder chips, attachment/body rendering, and cached navigation back to the list.

### 19. `019-action-planner`

- **Roadmap title:** Pure action planner: every action × view × capability set, undo inverses, no-undo actions
- **Range:** `977223e..0004e97` (`post:commit:a1`: `0004e97`)
- **Implementation snapshot(s):** `7a93cd2`, `2f65ae5`
- **Net diff:** 4 files changed, 1293 insertions(+)

**Proposed subject**

```text
Add the pure action planner and undo inverse rules
```

**Proposed summary**

Implement the mailbox action planner across every action, view, and capability combination, producing deterministic logical operations and per-message undo inverses. Mark irreversible actions explicitly and cover ordering, no-undo cases, and capability-dependent plans with tests.

### 20. `020-events-sse`

- **Roadmap title:** Event hub, SSE stream and keep-alives, SPA event handling, toasts with Undo, signed_out events
- **Range:** `3c6efc6..07c3ee5` (`post:commit:a1`: `07c3ee5`)
- **Implementation snapshot(s):** `3dc704e`, `f3eb8e4`, `10fb99c`
- **Net diff:** 35 files changed, 2493 insertions(+), 15 deletions(-)

**Proposed subject**

```text
Add the SSE event hub and SPA event/toast handling
```

**Proposed summary**

Publish per-user SSE streams with keep-alives and ordered counts, changed, sync, action_failed, send-failed, and signed_out hints. Keep slow browsers from blocking workers, close streams cleanly on shutdown, and make the SPA open one stream, update navigation and views, and present timed Undo toasts.

### 21. `021-optimistic-actions`

- **Roadmap title:** Optimistic actions and undo: pending marks, action_failed restore, undo window
- **Range:** `f239a86..53053f4` (`post:commit:a1`: `53053f4`)
- **Implementation snapshot(s):** `b14eb92`, `b2ebe2a`, `a544daa`
- **Other tree-changing snapshots:** `558673e` (`supervisor-guard`), `6858977` (`supervisor-guard-after`), `af7a38a` (`supervisor-guard`), `ce087fa` (`post:plan_verify:a1`), `c6fb227` (`supervisor-guard-after`)
- **Net diff:** 31 files changed, 4037 insertions(+), 38 deletions(-)

**Proposed subject**

```text
Add optimistic actions, undo windows, and action failure recovery
```

**Proposed summary**

Optimistically apply move, archive, delete, spam, star, read, and empty actions in the SPA while the worker runs cache and IMAP operations on the foreground lane. Mint single-use action IDs, support 30-second undo with COPYUID/Message-ID fallback, restore state on action_failed, and cover view-scoped action planning and API contracts.

### 22. `022-idle-resync`

- **Roadmap title:** IDLE push, polls, per-folder queue, and cache resync across CONDSTORE/QRESYNC/plain servers
- **Range:** `0c0bb64..88936cf` (`post:commit:a1`: `88936cf`)
- **Implementation snapshot(s):** `d96c308`
- **Net diff:** 10 files changed, 1698 insertions(+), 13 deletions(-)

**Proposed subject**

```text
Implement IDLE push, polling, and cache resync
```

**Proposed summary**

Add per-folder resync for CONDSTORE and non-CONDSTORE servers, detecting flag changes and expunges while reconciling thread counts and address counters. Run the per-folder queue so in-flight actions are not undone, poll on IDLE/non-IDLE schedules, reissue IDLE periodically, and test reconnect and close behavior.

### 23. `023-compose-mime`

- **Roadmap title:** MIME building: structure, headers, editor HTML to text/plain, reply and forward quoting, size checks
- **Range:** `74f223c..e12b726` (`post:commit:a1`: `e12b726`)
- **Implementation snapshot(s):** `1728426`, `22cde9d`
- **Other tree-changing snapshots:** `65d1552` (`supervisor-guard`), `25a9fd1` (`supervisor-guard`)
- **Net diff:** 28 files changed, 3423 insertions(+), 5 deletions(-)

**Proposed subject**

```text
Implement compose MIME building and reply/forward quoting
```

**Proposed summary**

Build RFC 5322 messages as alternative or mixed MIME based on attachments, including headers, stable Message-IDs, RFC 2047 subjects, and plain-text generation from editor HTML. Add reply and forward quote generation, attachment and size-limit checks, deterministic clock/ID behavior, and unit tests for every body and header case.

### 24. `024-drafts-server`

- **Roadmap title:** Server-side drafts: autosave and full save, the size gate, two-client conflict handling, uploads and their sweep
- **Range:** `7663691..4815eea` (`post:commit:a1`: `4815eea`)
- **Implementation snapshot(s):** `c53d314`, `238fb82`, `a15dac9`, `a9698b8`
- **Other tree-changing snapshots:** `5cf3279` (`supervisor-guard`), `db9cf42` (`supervisor-guard-after`), `c07234d` (`supervisor-guard`), `e9072fe` (`supervisor-guard-after`), `acd8ac8` (`supervisor-guard`), `f20a32d` (`supervisor-guard`)
- **Net diff:** 27 files changed, 5837 insertions(+), 16 deletions(-)

**Proposed subject**

```text
Add server-side drafts, uploads, autosave, and conflict handling
```

**Proposed summary**

Implement draft creation and updates in the Drafts folder with stable Message-IDs and verified deletion of replaced copies, including uploads and attachment references. Enforce autosave and full-save size gates, preserve duplicate copies when another client changes a draft, create a drafts folder when needed, and support re-opening stored drafts.

### 25. `025-smtp-outbox`

- **Roadmap title:** SMTP submission, lazy SMTP auth with the updatable-credentials path, outbox with Undo Send, sent filing and replied flags
- **Range:** `f8fdede..0244b10` (`post:commit:a1`: `0244b10`)
- **Implementation snapshot(s):** `ec5395c`, `13878da`, `2736d06`
- **Other tree-changing snapshots:** `41f6672` (`supervisor-guard`), `6c2dd0c` (`supervisor-guard-after`), `41c1812` (`supervisor-guard-after`), `c62b024` (`supervisor-guard`), `d29009e` (`supervisor-guard-after`), `a60749f` (`supervisor-guard`), `95d028b` (`supervisor-guard`), `934360b` (`supervisor-guard-after`), `d900e14` (`supervisor-guard-after`)
- **Net diff:** 68 files changed, 5719 insertions(+), 160 deletions(-)

**Proposed subject**

```text
Add SMTP submission, the outbox, Undo Send, and credential updates
```

**Proposed summary**

Queue sends with a user-configurable Undo Send deadline, submit only the no-Bcc wire message at the deadline, and file the Bcc-bearing copy to Sent with replied/forwarded flags. Add lazy SMTP authentication, live credential update/delete, durable SMTP endpoint storage, network-guard dialing, secure auto-save and draft deletion, and integration tests against a real SMTP server.

### 26. `026-compose-window`

- **Roadmap title:** Compose window UI: docked window, TipTap editor, formatting bar, attachments, recipient chips, autocomplete
- **Range:** `dd3b3a4..ed816a5` (`post:commit:a1`: `ed816a5`)
- **Implementation snapshot(s):** `d8be112`
- **Other tree-changing snapshots:** `bf57955` (`supervisor-guard`)
- **Net diff:** 46 files changed, 4456 insertions(+), 21 deletions(-)

**Proposed subject**

```text
Build the docked compose window and contact autocomplete
```

**Proposed summary**

Add recipient autocomplete over the user’s address history, expose thread headers for replies/forwards, and build the docked TipTap compose window with recipient chips, formatting, attachments, minimize/fullscreen/close behavior, and keyboard send. Cover compose state, quoting, contacts, bundle impact, and SPA integration tests.

### 27. `027-draft-ux`

- **Roadmap title:** Draft autosave UX (2 s debounce, attachment badge), send toasts, Undo Send UI, send-failure recovery
- **Range:** `13ed921..4f074c5` (`post:commit:a1`: `4f074c5`)
- **Implementation snapshot(s):** `d66e394`, `8661b8a`, `17014c6`
- **Other tree-changing snapshots:** `21d469e` (`supervisor-guard`), `3192a03` (`supervisor-guard-after`)
- **Net diff:** 22 files changed, 1417 insertions(+), 51 deletions(-)

**Proposed subject**

```text
Add draft autosave UX, send toasts, Undo Send, and failure recovery
```

**Proposed summary**

Autosave draft edits after a two-second debounce and cancel pending saves before full saves, showing attachment-gate and duplicate-copy notices. Add sent toasts with Undo and View message, reopen drafts after Undo or refusal, route send-failure events by code, and cover recovery and toast behavior in tests.

### 28. `028-search-parser`

- **Roadmap title:** Gmail query parser to expression tree, with SQL and IMAP translations (only IMAP-expressible terms go server-side)
- **Range:** `4423715..b5325ce` (`post:commit:a1`: `b5325ce`)
- **Implementation snapshot(s):** `6080e80`, `44d5de1`, `251985e`, `859370c`
- **Other tree-changing snapshots:** `65507c8` (`supervisor-guard`), `ea010fa` (`supervisor-guard-after`)
- **Net diff:** 69 files changed, 3353 insertions(+)

**Proposed subject**

```text
Implement the Gmail-style search parser and SQL/IMAP translation
```

**Proposed summary**

Parse Gmail search operators, quotes, negation, OR, and grouping into a total expression tree, preserving unknown or malformed terms as literal text. Compile the tree into parameterized cache SQL and an IMAP-expressible server plan, and test round-tripping, hostile input, scope rules, and unsupported-expression refusal.

### 29. `029-search-execution`

- **Roadmap title:** Search execution: FTS+SQL, conversation grouping, server-side pass for uncached bodies, search_more merge, thread-key redirect
- **Range:** `d69116d..3f23709` (`post:commit:a1`: `3f23709`)
- **Implementation snapshot(s):** `217b2b6`, `ea67c9e`, `aa20d3a`, `48d25f7`, `1442349`
- **Other tree-changing snapshots:** `e14cb09` (`supervisor-guard`), `aa70f38` (`supervisor-guard`), `dbd8902` (`supervisor-guard-after`), `9a90908` (`supervisor-guard`), `0101eec` (`supervisor-guard-after`), `d05afbb` (`supervisor-guard-after`)
- **Net diff:** 28 files changed, 4670 insertions(+), 46 deletions(-)

**Proposed subject**

```text
Execute search across SQL and the server-side IMAP pass
```

**Proposed summary**

Run compiled search predicates through the list, count, and pagination paths with cross-folder deduplication and conversation grouping. Add the foreground IMAP search pass for uncached mail, ingest search hits without losing bodies, merge `search_more` results and canonical thread keys, and enforce view/action visibility and result caps.

### 30. `030-search-ui`

- **Roadmap title:** Search bar, advanced search form building queries, "Searching older mail" merge, search routes
- **Range:** `3abda8b..2b1e8ab` (`post:commit:a1`: `2b1e8ab`)
- **Implementation snapshot(s):** `c3b2d08`, `6d0d723`
- **Net diff:** 21 files changed, 1446 insertions(+), 32 deletions(-)

**Proposed subject**

```text
Add the search bar, routes, result merging, and Advanced form
```

**Proposed summary**

Add the top-bar search field and `/search/<query>` routing with pagination and canonical-key redirects. Reuse the list for search results, show and clear the “Searching older mail…” state from `search_more`, build the Advanced search form into Gmail syntax, and pin the API and FakeApi contracts with golden tests.

### 31. `031-settings`

- **Roadmap title:** Settings API and UI: signature, sender name, conversation view, density, page size, Undo Send delay, images, theme; sign out everywhere; clear-my-cache
- **Range:** `0b4e247..d62597b` (`post:commit:a1`: `d62597b`)
- **Implementation snapshot(s):** `54cd4ff`, `25ba1c7`
- **Net diff:** 42 files changed, 2442 insertions(+), 46 deletions(-)

**Proposed subject**

```text
Add the settings API, settings screen, sign-out, and cache clearing
```

**Proposed summary**

Implement partial settings updates with normalization and validation, sign-out of one or all other sessions, and per-user cache clearing that leaves velo.db and uploads untouched. Build the settings tabs for general/account and SMTP credentials, wire theme/density and account menu actions, and add golden API and UI tests.

### 32. `032-keyboard`

- **Roadmap title:** Keyboard shortcuts: dispatcher, Gmail shortcut set, roving focus, help dialog, settings toggle
- **Range:** `84f7532..8663cdb` (`post:commit:a1`: `8663cdb`)
- **Implementation snapshot(s):** `9ba0544`
- **Other tree-changing snapshots:** `32ab2e5` (`supervisor-guard`), `a6a54af` (`supervisor-guard`)
- **Net diff:** 29 files changed, 3120 insertions(+), 80 deletions(-)

**Proposed subject**

```text
Implement the keyboard shortcut dispatcher and accessible controls
```

**Proposed summary**

Add the full shortcut table as one shared key map, with a pure dispatcher for prefixes, typing suppression, platform modifiers, and modal handling. Add roving list focus, keyboard-driven actions and undo, the shortcut help dialog, folder picker, and focus restoration, with tests for the dispatcher and SPA interactions.

### 33. `033-theme-a11y`

- **Roadmap title:** Design tokens, dark mode, density modes, accessibility pass, small-screen breakpoints
- **Range:** `790c0e8..818b423` (`post:commit:a1`: `818b423`)
- **Implementation snapshot(s):** `d941231`, `1609e6f`, `bda3932`, `4cf71c9`
- **Other tree-changing snapshots:** `c31dc05` (`supervisor-guard`), `f46f089` (`supervisor-guard-after`), `8dfb891` (`supervisor-guard`), `20a2fe9` (`post:review:a1`), `f1a5277` (`supervisor-guard-after`), `55764fa` (`supervisor-guard`), `ce7a369` (`supervisor-guard`), `b2937a6` (`supervisor-guard`), `4c6f226` (`supervisor-guard-after`)
- **Net diff:** 42 files changed, 2279 insertions(+), 220 deletions(-)

**Proposed subject**

```text
Unify design tokens, density, dark mode, responsive layout, and accessibility
```

**Proposed summary**

Consolidate colors, spacing, radii, motion, and density into one light/dark token system with contrast tests. Implement density-aware rows, icon-rail and drawer navigation, small-screen layouts, focus management, skip links, live regions, and dialog traps, and cover these behaviors with UI and accessibility tests.

### 34. `034-list-interactions`

- **Roadmap title:** Hover actions, drag-and-drop onto folders, select menu, hover prefetch
- **Range:** `7dac6f3..83d7fdc` (`post:commit:a1`: `83d7fdc`)
- **Implementation snapshot(s):** `e67994c`, `95503cc`, `fed3f39`, `770743d`, `f33f872`, `cc8de78`
- **Net diff:** 16 files changed, 1976 insertions(+), 50 deletions(-)

**Proposed subject**

```text
Add list hover actions, selection, drag-and-drop, and prefetch
```

**Proposed summary**

Add row checkboxes and hover/focus actions for archive, delete, and read/unread, plus a single selection model shared by the toolbar menu and keyboard selection. Implement view-scoped actions, confirmation for permanent deletes, drag-and-drop moves with target refusal rules, selection menus, and hover prefetch with tests.

### 35. `035-isolation-limits`

- **Roadmap title:** Per-session API rate limits, cross-user isolation sweep, image-proxy user scoping, hashed-user logging
- **Range:** `5060436..e80d638` (`post:commit:a1`: `e80d638`)
- **Implementation snapshot(s):** `24184cb`, `934b542`
- **Other tree-changing snapshots:** `a673d0c` (`supervisor-guard`), `7391fd5` (`supervisor-guard-after`)
- **Net diff:** 19 files changed, 1645 insertions(+), 13 deletions(-)

**Proposed subject**

```text
Add per-session API rate limits and isolation checks
```

**Proposed summary**

Apply the session rate limiter to API requests before any worker starts, return a bounded refusal response, and preserve cross-user isolation for caches, uploads, image proxies, and settings. Add logs that carry only user hashes and a sweep of isolation and rate-limit invariants across the API.

### 36. `036-interop-perf`

- **Roadmap title:** Interop containers (Dovecot full/minimal, SMTP sink), source-of-truth suites, perf generator and §15.10 budgets
- **Range:** `48bafb7..dbae087` (`post:commit:a1`: `dbae087`)
- **Implementation snapshot(s):** `4af43d6`, `32d0013`
- **Other tree-changing snapshots:** `2f619fc` (`supervisor-guard`), `d10bf59` (`supervisor-guard`), `29aa0a0` (`supervisor-guard`), `5c688d2` (`supervisor-guard`)
- **Net diff:** 39 files changed, 3463 insertions(+), 141 deletions(-)

**Proposed subject**

```text
Add interop containers, server-of-record tests, and performance budgets
```

**Proposed summary**

Add Dovecot full and minimal profiles, an SMTP sink, and shared harness tooling for implicit TLS and STARTTLS. Prove server-of-record behavior with an independent IMAP client, add a seeded 100k-message cache generator and performance tests for list, conversation, search, and sync budgets, and document the profiles.

### 37. `037-e2e-playwright`

- **Roadmap title:** Playwright harness (e2etest clock control, canaries) and the spec §19 journey suites with axe-core checks
- **Range:** `2e2fe1b..30a4dbc` (`post:commit:a1`: `30a4dbc`)
- **Implementation snapshot(s):** `9814896`, `80ba677`, `9b5ee8c`, `a31ee11`, `29683e5`, `7d2230f`
- **Other tree-changing snapshots:** `5d3aa8d` (`supervisor-guard`), `c66d104` (`supervisor-guard-after`), `eb635f0` (`supervisor-guard`), `a53cca6` (`supervisor-guard`), `9f4ff3a` (`supervisor-guard`), `e237839` (`supervisor-guard-after`), `840ee93` (`supervisor-guard`), `0674cfc` (`supervisor-guard-after`), `43fb0ea` (`supervisor-guard`), `b0c8b5f` (`supervisor-guard-after`), `ecb4ec3` (`supervisor-guard`), `e40bf28` (`supervisor-guard-after`), `2fc9c96` (`supervisor-guard`), `15dedf3` (`supervisor-guard`), `b58c28a` (`supervisor-guard-after`), `240bf57` (`supervisor-guard`), `c141c21` (`supervisor-guard`)
- **Net diff:** 71 files changed, 4102 insertions(+), 79 deletions(-)

**Proposed subject**

```text
Add the Playwright harness and spec §19 journey suites
```

**Proposed summary**

Build the real-binary Playwright harness with per-test accounts, seeded mailboxes, a controllable clock, and a release-build marker check. Add journey suites for sign-in, list, actions, folders, compose, search, keyboard, hostile rendering, responsive layouts, and axe scans, and cover the draft reopen and account-allocation behaviors they exercise.

### 38. `038-deferred-ui`

- **Roadmap title:** Deferred UI catch-up: quote collapsing, PDF preview, popout replies, multiple compose windows
- **Range:** `03f047f..1682ff4` (`post:commit:a1`: `1682ff4`)
- **Implementation snapshot(s):** `acd179d`, `c834756`, `096411e`
- **Other tree-changing snapshots:** `751cba1` (`supervisor-guard`), `cf80e2a` (`supervisor-guard`)
- **Net diff:** 24 files changed, 1157 insertions(+), 88 deletions(-)

**Proposed subject**

```text
Add quote collapsing, PDF preview, popout replies, and multiple compose windows
```

**Proposed summary**

Add long-quote collapsing and toggle controls in the conversation view, PDF preview handling for attachment rendering, and compose-window support for multiple windows and popout replies. Extend the e2e seed and journey specs, and add deferred-UI unit coverage alongside the existing attachment and compose behavior.

### 39. `039-ship`

- **Roadmap title:** Container image, operator documentation, deployment check, final budget check
- **Range:** `3c9eb04..4fd4488` (`post:commit:a1`: `4fd4488`)
- **Implementation snapshot(s):** `8d78fca`, `9bfa8b4`, `587161d`, `b6882aa`, `59f3020`
- **Net diff:** 10 files changed, 917 insertions(+), 6 deletions(-)

**Proposed subject**

```text
Ship the container image, operator docs, and deployment checks
```

**Proposed summary**

Add the distroless non-root Dockerfile that builds the SPA before the Go binary, plus Docker ignore rules and `make docker`. Finalize the example config, README, operator guide, traceability, and deployment/serve integration tests so a fresh install validates config, serves `/healthz` and the SPA, creates state directories, and exits cleanly on SIGTERM.

## Notes

- Every item was one logical change range. The snapshot commits themselves are pipeline bookkeeping and should not be presented as separate product changes.
- Some ranges contain `supervisor-guard` or `post:review` commits; those are included in the net item if they changed the tree, and the proposed summary describes the final state.
- The actual current branch also includes later follow-up commits on `relistan/restyle-ui-and-fd3-fix` (for example the folder-skip and image-proxy logging fixes); those are outside `silkroad/run-df713fd2d543c76e` and are not included here.
