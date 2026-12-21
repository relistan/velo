// Package worker is Velo's account worker (SPEC §7): one goroutine per
// signed-in user that owns that user's cache writer, its three-lane IMAP
// connection pool and (from 012) the sync loop.
//
// 011 lands the lifecycle and the first slice of sync; 012 completes the pass:
//
//   - Manager registers one worker per user, coalesces duplicate starts, stops
//     a worker ten minutes after its last activity and joins every worker on
//     Close.
//   - The §7 error policy: a transport failure (and a server NO) retries with
//     backoff 1 s doubling to 60 s, reset on success; an auth refusal
//     (imapc.ErrAuthFailed) is the only fatal class — it reports once, ends all
//     of the user's sessions (§5.5) and stops the worker.
//   - §9.3 step 1: LIST (with SPECIAL-USE where advertised) and per-folder
//     STATUS into cache.folders, the parent hierarchy from the server
//     delimiter, role assignment (SPEC §8.1) and the removal of folders that
//     vanished from a *successful* listing.
//   - §9.3 step 2: a UIDVALIDITY change drops that folder's messages (keeping
//     threads and refs so keys stay stable), reverses the address counters the
//     removed copies earned, and resets its backfill cursor. A vanished folder's
//     cascade is reconciled the same way, so a reappearing folder neither
//     doubles nor negates sent_count/recv_count.
//   - §9.3 step 4: new headers above the highest cached UID are fetched
//     newest-first in 200-message windows (the first Inbox window is 50),
//     threaded with the pure §10 algorithm against a store-backed thread.Index,
//     and committed through one atomic store primitive that writes the message,
//     thread, refs, parts and address counters together. Inbox-first ordering:
//     Inbox, then other role folders, then the rest.
//   - §9.3 step 5: backfill consumes older windows newest-first within a pass
//     until each folder is complete, advancing folders.oldest_synced_uid.
//   - §9.3 step 3 (022): a folder's already-known messages are resynced each
//     pass — flags/keywords and expunges. Under CONDSTORE the flag fetch is one
//     incremental `UID FETCH 1:* (FLAGS) (CHANGEDSINCE <pre-pass HIGHESTMODSEQ>)`;
//     otherwise the newest 2,000 cached flags are re-fetched and diffed. Expunges
//     are found by `SEARCH ALL` vs the cached UID set on both paths, and applied
//     through a reconciling drop (thread counts and address counters, as a folder
//     drop does). QRESYNC-capable servers take the CONDSTORE path: the pinned
//     go-imap has no high-level VANISHED, and the final cache is identical (P1).
//   - §9.3 triggers (022): IDLE on the Inbox is armed after the first successful
//     sync and re-issued every 25 minutes; with IDLE every folder is polled every
//     2 minutes, without it every 30 seconds. An IDLE update wakes the loop like a
//     Trigger. Every timer is the injected clock. A start with no advertised
//     capabilities (a restart start) safely degrades to the 30-second poll.
//
// The loop goroutine is the per-folder queue: syncOnce, drainJobs and
// drainJobsDuringSync all write the cache there, so a move and a resync never
// interleave. No lock abstracts this; the resurrection test proves the invariant.
//
//   - Drafts (024, SPEC §12.1): saveDraft, discardDraft and readDraft run on the
//     foreground lane beside the other jobs. A save builds the message with
//     compose, applies the autosave size gate, APPENDs to Drafts with \Draft
//     \Seen and then deletes the copy it supersedes only after re-reading that
//     UID and confirming it still carries our Message-ID and UIDVALIDITY — a
//     vanished, changed or recreated copy is the two-clients conflict path (the
//     new save is kept, the old one left alone). From is filled by the API, so a
//     draft can never be saved as someone else. Draft identity lives in the SPA;
//     the reply returns the identity the next save must send.
//
//   - Sending and the outbox (025, SPEC §12.3, §12.4): sendDraft full-saves the
//     draft first (P1), builds the no-Bcc wire copy and the Bcc-bearing Sent
//     copy sharing one Message-ID, arms the deadline now+undo_send_seconds in an
//     in-memory outbox and replies {send_id, deadline} before any SMTP exchange.
//     At the deadline a sender goroutine (off the loop, so neither a slow server
//     nor a sync pass in progress can delay it: each entry's own clock timer
//     fires it, with the loop's dispatch as backstop) submits over one fresh SMTP
//     connection; the loop, at its next command boundary, files the
//     Sent copy (unless saves_sent says the server files it), flags the original
//     \Answered or $Forwarded, deletes the verified draft and counts To+Cc. A
//     refusal, SIZE overflow or auth refusal sends nothing, keeps the draft and
//     publishes a safe send{failed}; the SMTP password is in memory beside the
//     IMAP one and is replaced live by PUT /api/smtp_credentials (§5.6).
//
//   - Search's server pass (029, SPEC §11.2): runSearchPass re-parses the query
//     text the job carries (one package owns parsing), turns 028's ServerPlan
//     into UID SEARCH on the foreground lane, one folder in scope at a time, and
//     ingests the hits the cache has never seen through the one atomic ingest
//     primitive. Each hit is stored with its whole extracted text — the union of
//     every readable text part, including one bounded descent into a
//     message/rfc822 forward, so no term IMAP matched is dropped — and a snippet
//     from the part a reader sees, so the local FTS query matches it afterwards;
//     only then is `search_more` published with the query as typed and a
//     `merged` flag (false for a pass that completed its scope but had nothing
//     new to ingest, so the client can clear its notice). A refused plan
//     runs no pass, a refused folder is skipped, a transport failure still ends
//     the pass, and identical submissions in one drain coalesce to a single UID
//     SEARCH.
//
// Deliberately later: raw QRESYNC (036); body/snippet prefetch across the
// mailbox (029 plan §6 handoff); the event hub's transport (020).
//
// # Address counters (SPEC §12.4/§12.5)
//
// The store decides the counter directions from a message's *folder set*, not
// the folder of the copy being ingested, so the result does not depend on which
// folder the sync reaches first. A copy in the sent folder credits To+Cc as sent
// contacts; otherwise a copy in junk, trash or drafts suppresses both directions
// (spam must never poison autocomplete); otherwise the message counts as
// received for its From (All Mail is neutral evidence, so an archived-only
// message still counts and junk + All Mail stays uncounted). A copy of one
// Message-ID (or a re-fetch of an existing row) counts once (plan 2.3).
//
// # Purity and determinism
//
// The package reads no wall-clock time: every timer, backoff and idle deadline
// comes from the injected Clock (TESTING §3.1, §4.5). It logs only the
// user-key hash prefix, never a username, folder subject or password (SPEC §16,
// P2/P4). The plaintext IMAP password lives in memory only, inside the pool and
// is fetched once through StartParams.Password at the top of the worker loop
// (before the first dial), so Ensure itself never decrypts it. The separate SMTP
// password (when set, §5.6) is the same: fetched through StartParams.SMTPPassword
// and replaced live in memory, never written to the cache.
//
// # Error classes (the plan-review note)
//
// imapc.ErrAuthFailed is the *only* fatal class. Transport failures and
// imapc.ErrServerRefused both retry with backoff: the §2.4 "successful LIST
// only" gate keeps the cache untouched either way. A STATUS refusal on one
// folder is tolerated (zeros) without aborting the pass.
//
// # Single writer
//
// Only the worker writes the user's cache (SPEC §7). API readers open the same
// cache read-only from 013; the worker keeps meta.last_used warm on each pass so
// a later daily sweep can tell a live cache from an idle one.
package worker
