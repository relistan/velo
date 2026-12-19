---
id: 03-compose-and-delete
title: Make the compose window resizable and deletes asynchronous
why: A fixed-size compose window is cramped for long messages, and waiting on the server for every delete makes the whole UI feel slow. Both are about the app responding to the user rather than the other way round.
beads: velo-ql7 velo-e1m
visual: true
integration: false
---

Phase 3, compose and delete. Compose: `web/src/compose/` (`ComposeWindow.tsx`,
`compose.css`). Delete: the web action path (`web/src/app/shell/actions.ts`,
`actionRequest.ts`, `store.ts`, `ActionToolbar.tsx`, `ListToolbar.tsx`) and the
server path (`internal/api/actions.go`, `internal/api/drafts.go`,
`internal/worker/actions.go`, `internal/mailbox/actions.go`). Read each issue
with `bd show <id>`.

## velo-ql7: resizable compose dialog (P2)

- The compose window (docked and popped-out windows, and multiple compose
  windows) can be resized by the user by dragging an edge/corner handle, with a
  sensible minimum (the toolbar and recipient rows must stay usable) and a
  maximum (inside the viewport). Resizing must work with the keyboard too (for
  example arrow keys on a focused resize handle with `role="separator"` or a
  documented alternative) and with touch/pointer events, via pointer events, not
  mouse-only.
- The size is kept per compose window for its lifetime and remembered as the
  default for new compose windows within the session (UI state; do not persist
  on the server). Opening one at a viewport smaller than the remembered size
  clamps it.
- The editor area grows with the window; nothing overflows. The existing
  minimise/pop-out/multiple-window behaviour keeps working. No new dependencies.
- Unit tests for the resize logic as a pure function (clamp, min/max), and
  component tests for the handle.

## velo-e1m: all delete actions are asynchronous (P2)

Deleting (any message or conversation in any folder, including "Delete draft" and
permanent delete from Trash) is slow because the UI waits for the server. Make
the UI respond immediately:

- Web: apply the delete optimistically (remove the rows or return from the open
  conversation to the list immediately), issue the request without blocking, and
  handle failure by restoring the item and showing an error toast. Rapid repeated
  deletes (a held key, a bulk selection) must not serialise on the network. The
  existing undo behaviour (if any) keeps working.
- Server: the delete endpoints must return as soon as the intent is durably
  recorded (the pending-action queue the worker already drains, if that is how
  other actions work) and the IMAP work (flag, move or expunge) happens in the
  worker. Follow the pattern the other async actions already use; do not invent a
  second mechanism. For deletes, the worker's in-memory queue is acceptable as
  "durably recorded"; do not add persistence for it. INTENT P1 still holds: the server is the source of truth,
  so the local view must reconcile with it after the worker finishes or fails.
  Draft deletion also removes the draft from the Drafts folder on the server.
- Report in `changes.md` where the time was going (client wait, API handler, IMAP
  round trips) and what changed.
- Tests: web tests with FakeApi for optimistic removal, failure rollback, and
  rapid deletes; Go tests for the handler returning before IMAP completes and the
  worker applying it.

## Judged by

- Both issues done as described, `bash .backlog/check.sh` green.
- Run `bash .meadow/shots.sh` and LOOK at any compose screenshots (light and
  dark) to confirm the handle is visible but unobtrusive and layout is intact.
- Delete feels immediate in the fakes (no awaiting the network in the click
  handler) and a failed delete is reported and rolled back.
