---
id: 04-sync-and-prefetch
title: Fix IMAP sync parsing, show sync status, prefetch messages
why: Sync fails repeatedly on some mailboxes, the only sign of sync is an unexplained text at the bottom of the screen, and opening a message is slow because nothing is fetched ahead of time.
beads: velo-4og velo-r7h velo-c25 velo-qin
visual: true
integration: true
---

Phase 4, sync and prefetch (mostly Go). Code: `internal/imapc/` (IMAP client
and body structure conversion), `internal/worker/` (sync, body fetch, lifecycle),
`internal/store/cache.go` (message body cache), `internal/api/threaddetail.go`
(the existing hover prefetch, `?prefetch=1`), and on the web
`web/src/app/shell/store.ts`, `MessageList.tsx`, `ShellBody.tsx`. This phase may
run the integration tier (`make test-integration`); the gate runs it. Read each
issue with `bd show <id>`.

## velo-4og: sync fails: `expected '(' got "N"` in body-type-mpart (P1)

The log line is:
`worker: sync failed ... in response-data: in body-type-mpart: in body-type-1part:
imapwire: expected '(', got "N"`. It comes from the IMAP library
(`github.com/emersion/go-imap/v2`, pinned in `go.mod`) parsing a BODYSTRUCTURE
that the server sent, where a parenthesised list was expected and `NIL` appeared.

- Already established by earlier attempts (do not re-derive it; check
  `.backlog/items/04-sync-and-prefetch/changes.md` for the current state of the
  fix): `go-imap/v2@v2.0.0-beta.10` is the newest release, so there is no
  upgrade. Its `readBodyType1part` parses a `message/rfc822` part as
  `(envelope body lines)` and `readEnvelope` requires `(`, so a server that
  sends `NIL` for that envelope fails with `expected '(', got "N"`. The
  client's read goroutine closes the connection on any decode error, so one odd
  message fails the whole FETCH and the sync retries forever. Fix it by
  falling back when a bulk fetch hits a malformed response (option b below).
- First reproduce it in a unit test: find which field of a body structure the
  parser reads as a list but real servers send as NIL (a single-part inside a
  multipart, for example message/rfc822 parts with a NIL envelope, or a NIL
  parameter list or body-fld-lang), by reading the library source under
  `$(go env GOMODCACHE)/github.com/emersion/go-imap/v2@v2.0.0-beta.10/`. Build a
  failing response string/fixture before changing anything.
- Fix it so one odd message can never fail the whole sync. Preferred order: (a)
  upgrade the library if a newer release fixes it and the upgrade is small, with
  `go mod tidy` and a green suite; (b) otherwise avoid the failing construct
  (fetch BODYSTRUCTURE separately per message, or fall back to the raw RFC822
  header/body when BODYSTRUCTURE cannot be parsed); never vendor-patch silently.
  Whatever you choose, a message whose structure cannot be parsed must be logged
  once (UID, folder, parse error; no addresses or subjects, INTENT P2/P3) and
  skipped or ingested with a minimal structure, and sync must continue.
- Add a regression test with the real offending shape. If you cannot determine
  the shape from the library alone, say so in `changes.md` and implement the
  resilient fallback with a test that injects a parse failure.

## velo-r7h: the stray "syncing" text (P2)

`ShellBody.tsx` renders `strings.shell.syncingProgress` ("Syncing mail… {done} of
{total}") at the bottom of the main screen. It breaks the layout, is not part of
the designed UI, and is unclear.

- Replace it with a designed, unobtrusive sync indicator that does not affect
  layout (positioned in the existing chrome, for example a small status in the
  top bar or navigation footer, or a thin progress line), with `role="status"`,
  `aria-live="polite"`, clear wording ("Syncing Inbox: 120 of 5,400 messages"),
  and hidden when nothing is syncing. It must never shift the list or the sheet
  height; verify in the screenshots at every width.
- Operator logging: the worker logs sync start, per-folder progress (throttled:
  at most one line per folder per several seconds, never one per message), sync
  completion with counts and duration, and failures with the folder and error.
  Use the structured logger and field conventions already used by the worker
  (`user_hash`, never raw addresses or credentials). Document the new log lines
  in `docs/operator.md`.
- Update tests (`store.test.ts`, `events.test.ts`, shell tests) and strings.

## velo-c25: prefetch the Drafts folder when it is opened (P2)

When the user opens Drafts, the messages in it should already be downloaded so
opening one is immediate. On opening the folder view, the server fetches and
caches the drafts' bodies in the background (bounded: the first page or the most
recent N drafts, concurrency-limited, cancelled when the user leaves, and never
blocking the list response). Reuse the cache and the body-fetch path (P1: the
server is the source of truth; a cached copy that is stale or missing falls back
to a fetch). Test with the fake IMAP mailbox: opening Drafts triggers body
fetches for the visible drafts only, and a second open does not refetch.

## velo-qin: prefetch unread messages on the current screen (P2)

Opening messages is slow. Prefetch at least the unread messages visible on the
current list page. The mechanism may be a client hint (the list view sends the
visible unread ids, or reuses `?prefetch=1`) or a server-side behaviour on list
load; pick the one that fits the existing hover-prefetch design in
`threaddetail.go` and the store's `prefetch`/`cancelPrefetch`. Constraints:
bounded concurrency and total, lowest priority, cancelled on navigation, never
marks anything read (opening does that, see phase 1), no prefetch of messages
already cached, and a setting-aware approach is not required. Share one prefetch
queue with velo-c25 rather than building two. Add unit tests for the queue
(ordering, bound, dedupe, cancel) and a Go test that a list load schedules
fetches for the unread visible messages.

## Judged by

- All four issues done, with regression tests. The gate (`bash .backlog/check.sh`)
  includes the integration tier for this step and must be green. Tests obey
  TESTING.md (unit tier under budget, no network, injected clock and logger).
- Run `bash .meadow/shots.sh` and LOOK at the bottom of the main screen in the
  inbox shots: no stray text, no layout shift.
- `changes.md` states the root cause of the parse failure and the prefetch bounds.
