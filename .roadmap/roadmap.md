# Velo implementation roadmap

Batches follow the build order in SPEC.md §21; each batch is one milestone
with its fidelity bar, and nothing outside the milestone's scope slips in.
Items run in file order; each is a coherent slice — a package or a feature
end to end, spanning several files — and **includes the tests that prove
it**: unit-tier tests always (TESTING.md is binding), plus the contract or
integration tests for any real boundary the item owns. Fakes land with the
item whose interface they fake; contract suites with the item that owns
the boundary. Ids are stable and filesystem-safe. The vendored hostile
corpora (`testdata/sanitize/hostile/upstream/`, already present) are wired
in by the sanitizer items, not re-vendored.

## batch-01 · Skeleton — config, sign-in, sessions, vault, connection security, network guard
- [ ] 001-scaffold-config — Go scaffold, test tooling, and the config package (module, deps, Makefile, lint, budget checker, testsupport; TOML defaults, VELO_ overrides, validation, masked startup dump)
- [ ] 002-store-velodb — velo.db store: users, sessions, settings, secrets, migrations, user-hash paths
- [ ] 003-netguard — Connection security and the network guard (TLS/STARTTLS, verified certificates, private-network refusal, vetted-address dialing; test-CA integration tests)
- [ ] 004-vault-sessions — Credential vault, cookie sessions, sliding expiry, brute-force limits
- [ ] 005-auth-signin — Sign-in API and capability gate, with FakeMailServer/FakeSMTP and their contract suites
- [ ] 006-signin-web — Web scaffold and the sign-in page (Vite/Vitest, budget reporter, FakeApi, design tokens, sign-in form with Advanced servers)
- [ ] 007-main-serve — cmd/velo: Deps wiring, security headers and body caps, healthz, graceful shutdown, built-in HTTPS

## batch-02 · Inbox — folder and header sync, folder tree, conversation list, SPA shell
- [ ] 008-ipc-imapc — imapc wrapper, connection budget, and the IMAP contract suite (fake in unit tier, go-imap memory server in integration)
- [ ] 009-cache-store — cache.db schema, FTS index, prepared schema, user migration, disposable-rebuild rule, cache sweeps
- [ ] 010-thread-assign — Conversation threading, pure, with its capped fixture corpus and stable thread keys
- [ ] 011-worker-folders — Account worker lifecycle and folder sync, with special-use role assignment
- [ ] 012-sync-ingest — Header sync, message ingest and threading hookup, backfill, sync triggers, inbox-first ordering
- [ ] 013-list-api — Folder management endpoints (count-in-confirmation deletes) and the thread-list API, with golden files
- [ ] 014-spa-shell — SPA shell: router, top bar, navigation, message list, pagination, in-memory client cache

## batch-03 · Reading — conversation view, rendering and sanitizing, attachments
- [ ] 015-render-sanitize — MIME parsing and part choice, HTML sanitizing, CSS pass, URL rewriting, quote wrapping; hostile corpus wired in with goldens
- [ ] 016-message-html — Message body endpoint, sandboxed script-less iframe with strict CSP, hidden-images policy, sender image allowlist
- [ ] 017-attachments-proxy — Attachment parts, safe downloads, image lightbox, cid: inline images, and the guarded image proxy
- [ ] 018-conversation-view — Conversation view: message collapsing, folder chips, own replies from Sent, copy dedup, mark-read-on-open

## batch-04 · Acting — actions, optimism, undo, event stream, IDLE
- [ ] 019-action-planner — Pure action planner: every action × view × capability set, undo inverses, no-undo actions
- [ ] 020-events-sse — Event hub, SSE stream and keep-alives, SPA event handling, toasts with Undo, signed_out events
- [ ] 021-optimistic-actions — Optimistic actions and undo: pending marks, action_failed restore, undo window
- [ ] 022-idle-resync — IDLE push, polls, per-folder queue, and cache resync across CONDSTORE/QRESYNC/plain servers

## batch-05 · Writing — compose, drafts, sending, Undo Send, autocomplete
- [ ] 023-compose-mime — MIME building: structure, headers, editor HTML to text/plain, reply and forward quoting, size checks
- [ ] 024-drafts-server — Server-side drafts: autosave and full save, the size gate, two-client conflict handling, uploads and their sweep
- [ ] 025-smtp-outbox — SMTP submission, lazy SMTP auth with the updatable-credentials path, outbox with Undo Send, sent filing and replied flags
- [ ] 026-compose-window — Compose window UI: docked window, TipTap editor, formatting bar, attachments, recipient chips, autocomplete
- [ ] 027-draft-ux — Draft autosave UX (2 s debounce, attachment badge), send toasts, Undo Send UI, send-failure recovery

## batch-06 · Finding — search and the search form, server-side merge
- [ ] 028-search-parser — Gmail query parser to expression tree, with SQL and IMAP translations (only IMAP-expressible terms go server-side)
- [ ] 029-search-execution — Search execution: FTS+SQL, conversation grouping, server-side pass for uncached bodies, search_more merge, thread-key redirect
- [ ] 030-search-ui — Search bar, advanced search form building queries, "Searching older mail" merge, search routes

## batch-07 · Polish — keyboard, settings, themes, accessibility, small screens
- [ ] 031-settings — Settings API and UI: signature, sender name, conversation view, density, page size, Undo Send delay, images, theme; sign out everywhere; clear-my-cache
- [ ] 032-keyboard — Keyboard shortcuts: dispatcher, Gmail shortcut set, roving focus, help dialog, settings toggle
- [ ] 033-theme-a11y — Design tokens, dark mode, density modes, accessibility pass, small-screen breakpoints
- [ ] 034-list-interactions — Hover actions, drag-and-drop onto folders, select menu, hover prefetch
- [ ] 035-isolation-limits — Per-session API rate limits, cross-user isolation sweep, image-proxy user scoping, hashed-user logging

## batch-08 · Shipping — slow tiers, deferred UI, container, docs
- [ ] 036-interop-perf — Interop containers (Dovecot full/minimal, SMTP sink), source-of-truth suites, perf generator and §15.10 budgets
- [ ] 037-e2e-playwright — Playwright harness (e2etest clock control, canaries) and the spec §19 journey suites with axe-core checks
- [ ] 038-deferred-ui — Deferred UI catch-up: quote collapsing, PDF preview, popout replies, multiple compose windows
- [ ] 039-ship — Container image, operator documentation, deployment check, final budget check
