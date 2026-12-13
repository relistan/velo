// Package worker is Velo's account worker (SPEC §7): one goroutine per
// signed-in user that owns that user's cache writer, its three-lane IMAP
// connection pool and (from 012) the sync loop.
//
// 011 lands the lifecycle and the first slice of sync:
//
//   - Manager registers one worker per user, coalesces duplicate starts, stops
//     a worker ten minutes after its last activity and joins every worker on
//     Close.
//   - The §7 error policy: a transport failure (and a server NO) retries with
//     backoff 1 s doubling to 60 s, reset on success; an auth refusal
//     (imapc.ErrAuthFailed) is the only fatal class — it reports once, ends all
//     of the user's sessions (§5.5) and stops the worker.
//   - §9.3 step 1 only: LIST (with SPECIAL-USE where advertised) and per-folder
//     STATUS into cache.folders, the parent hierarchy from the server
//     delimiter, role assignment (SPEC §8.1) and the removal of folders that
//     vanished from a *successful* listing.
//
// Deliberately later: header/message fetch, ingest and threading hookup,
// UIDVALIDITY-change reconciliation and backfill (012); IDLE and the 2-minute
// poll (022); actions and outbox (019/021/025); the event hub and signed_out
// event (020); folder-management endpoints and cache-reading API (013).
//
// # Purity and determinism
//
// The package reads no wall-clock time: every timer, backoff and idle deadline
// comes from the injected Clock (TESTING §3.1, §4.5). It logs only the
// user-key hash prefix, never a username, folder subject or password (SPEC §16,
// P2/P4). The plaintext IMAP password lives in memory only, inside the pool, and
// is fetched once through StartParams.Password at the top of the worker loop
// (before the first dial), so Ensure itself never decrypts it.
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
