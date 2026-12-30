# Searching Mail

Velo's search bar understands Gmail-style search syntax and includes an
**Advanced search** dropdown for building queries visually.

## Using the search bar and search form

- Press `/` (or click **Search mail**) to focus the search bar.
- Click the **Search options** dropdown arrow (`▾`) at the right end of the
  search bar to open the form (**From**, **To**, **Subject**, **Has the words**,
  **Doesn't have**, **Size**, **Date within**, **Search in**, and **Has
  attachment**).
- Submitting the form fills the equivalent query into the search bar so you can
  tweak or combine operators directly.

### Default scope

By default, searches look across **All Mail** — every folder **except Spam and
Trash**. Use `in:spam`, `in:trash`, or `in:anywhere` to include them.

---

## Search operators

Adjacent terms are combined with an implicit `AND`. Unknown operators (or
malformed values) are treated as plain text rather than causing errors.

| Operator | Example | Matches |
|---|---|---|
| Plain words | `quarterly report` | Subject, participants, or body text |
| `"exact phrase"` | `"invoice 402"` | Exact phrase (use `""` for a literal quote inside quotes) |
| `from:` | `from:ann@example.com` or `from:"Ann Lee"` | Sender name or address |
| `to:` | `to:team@example.com` | `To` recipient name or address |
| `cc:` | `cc:alex` | `Cc` recipient name or address |
| `bcc:` | `bcc:audit@example.com` | `Bcc` recipient name or address |
| `subject:` | `subject:"Q3 plan"` | Subject line |
| `has:attachment` | `has:attachment` | Messages with at least one attachment |
| `filename:` | `filename:pdf` or `filename:budget.xlsx` | Attachment filename |
| `is:unread` | `is:unread` | Unread messages |
| `is:read` | `is:read` | Read messages |
| `is:starred` | `is:starred` | Starred messages |
| `in:inbox` | `in:inbox` | Messages in Inbox |
| `in:sent` | `in:sent` | Messages in Sent |
| `in:drafts` | `in:drafts` | Messages in Drafts |
| `in:spam` (or `in:junk`) | `in:spam` | Messages in Spam / Junk |
| `in:trash` | `in:trash` | Messages in Trash |
| `in:anywhere` | `in:anywhere budget` | Every folder, including Spam and Trash |
| `in:<folder>` / `label:<folder>` | `label:Projects` or `in:"Work/Invoices"` | Messages in the named folder |
| `before:` / `after:` | `after:2026/01/15` or `before:2026-03-01` | Date (`YYYY/MM/DD` or `YYYY-MM-DD`) |
| `older_than:` / `newer_than:` | `newer_than:7d`, `older_than:2m` | Relative age (`d` = days, `w` = weeks, `m` = 30-day months, `y` = 365-day years) |
| `larger:` / `smaller:` | `larger:5M`, `smaller:200K` | Message size (binary units: `K`/`KB` = 1024, `M`/`MB`, `G`/`GB`, or bytes) |
| `rfc822msgid:` | `rfc822msgid:<id@example.com>` | Exact `Message-ID` header |

### Boolean operators and grouping

| Syntax | Example | Meaning |
|---|---|---|
| `OR` (uppercase) | `from:alice OR from:bob` | Matches either branch (`or` in lowercase is searched as a word) |
| `-term` | `invoice -paid -in:sent` | Excludes messages matching that term |
| `( )` | `(from:alice OR from:bob) has:attachment` | Groups sub-expressions (`OR` binds looser than space-separated `AND`) |

---

## "Searching older mail…"

Velo caches message headers for your whole mailbox. It keeps the bodies of
recent messages you have opened or had on screen, up to your operator's limits
(`limits.body_days`, 90 days by default, and `limits.body_disk_mb`, 512 MiB by
default), and does not download the rest in order to search it: your mail
server searches message text.

- When you run a search, Velo searches its local index and shows results
  immediately.
- If the cached headers cannot settle your query (a plain word or phrase, for
  instance), Velo queries your IMAP server in the background and displays
  **`Searching older mail…`**.
- The server's matches are merged into the visible results without duplicates,
  and the notice disappears when the check finishes.
