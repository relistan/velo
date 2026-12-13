// Package thread assigns messages to conversations, following Gmail's rules
// closely enough that conversations group as Gmail users expect (SPEC §10,
// INTENT "Conversation").
//
// It is pure by design (SPEC §2): standard library only, no clock and no
// store. The caller supplies one message's threading headers, a read-only
// view of known conversations and the current time, and receives a decision to
// join, create or merge. Persistence — writing threads, thread_refs and
// messages.thread_id — belongs to the ingest worker.
//
// # The algorithm
//
// For one message the reference set is its own Message-ID, its In-Reply-To and
// the last 20 entries of References. A message without a Message-ID gets a
// deterministic synthetic one hashed from date, sender and subject. The
// normalized subject strips reply/forward prefixes from the fixed list below,
// leading bracketed list tags, and whitespace, and folds case.
//
//  1. Join the conversation of any referenced id whose normalized subject
//     matches. A reply with a changed subject starts a new conversation.
//  2. If references match two conversations with the same subject, merge them
//     into the older one (the smaller thread id).
//  3. A message with no references but a reply prefix joins the newest
//     conversation with the same normalized subject, a shared participant, and
//     activity within the last 14 days.
//  4. A conversation holds at most 100 messages; the next one starts a new
//     conversation. A merge, which is identity repair rather than new mail, may
//     carry a thread past the cap.
//  5. Every referenced id is recorded, first seen wins: a later message never
//     steals an id an earlier message already owns. A duplicate copy of one
//     Message-ID (the same message in a second folder) is therefore the same
//     message: it joins the thread its id already maps to unconditionally —
//     whatever its subject and even when that thread is at the cap — and is not
//     counted again. The cap is for new mail only.
//
// # The prefix list
//
// The closed list is Re:, Fwd:, Fw:, Aw:, Wg:, Sv:, Vs:, Antw:, Réf: and 回复:.
// It is deliberately closed: adding a language is a decision, not a drip of
// pull requests, and an unknown prefix simply fails to match, so the message
// starts a conversation of its own.
//
// Only reply prefixes (Re:, Aw:, Wg:, Sv:, Vs:, Antw:, Réf:, 回复:) make a
// reference-less message eligible for the subject-and-participant join.
// Forward-only prefixes (Fwd:, Fw:) strip for normalization but never trigger
// rule 3, matching Gmail's habit of starting a new conversation for an
// unthreaded forward (plan 2.5, review note 1).
//
// # Decisions the spec leaves open
//
//   - Grouping is user-wide, not folder-wide: a conversation spans Inbox and
//     Sent.
//   - "Older" for a merge is the smaller thread id, which is creation order
//     because inserts always take max(live)+1 (review note 4).
//   - A subject mismatch beats references: a referenced thread with a
//     different normalized subject is ignored and the message starts anew.
//   - The cap precedes a join but not a merge. Duplicate copies are exempt from
//     the cap: a copy is the same message in another folder, not the 101st.
//   - Rule 3's newest-thread tie-break is the larger id (the thread created
//     later when two share a last date).
//   - The thread key is computed only on the create path, so a merge or a late
//     older parent never changes an existing key.
//
// Exotic cases beyond the fixture corpus are documented rather than chased.
package thread
