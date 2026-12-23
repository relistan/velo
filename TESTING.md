# Velo Testing Rules

Rules for the Velo test suite. They apply to the Go server and the TypeScript web
application described in [SPEC.md](./SPEC.md), at every step of its build order (spec §21).
The [intent](./INTENT.md) is the authority over both documents; spec §19 lists _what_ is
tested, and this document sets _how_. The testability requirements these rules place on the
code itself are in Section 4.5.

The rules are written as MUST / MUST NOT / SHOULD. A test or change that breaks a MUST rule
is not merged, however good its coverage.

---

## 1. Principles

1. **Speed is a feature of the suite, weighted equally with coverage.** A test suite that is
   slow to run gets run less, and a suite that is run less catches less. Adding a test that
   makes the main suite meaningfully slower is a cost that must be justified, in the same way
   a gap in coverage is.
2. **The main suite is what a developer runs after every change.** It covers both the Go
   server and the web application, must be fast enough to run without thinking about it,
   and trustworthy enough that a green run means something.
3. **Everything slow is opt-in.** Slow tests exist and matter (real mail servers, real
   browsers, a 100,000-message mailbox), but they are invoked on purpose, never as a side
   effect of running the main suite.
4. **Tests are deterministic.** A test's result depends only on the code under test, never on
   timing, ordering, other tests, the machine, the time zone, or the network. A flaky test is
   a bug.
5. **Testability drives design.** If code cannot be tested quickly and deterministically, the
   code changes. Time, randomness, IDs, DNS, dialing, trusted certificates, the data
   directory, the environment, and logging are all injected (Section 4.5), so tests never
   need to work around them.
6. **The intent's first principles are tested on purpose, not by accident.** The mail server
   is the source of truth (P1), credentials are sacred (P2), mail is hostile (P3), and users
   never see each other (P4). Each has standing tests that exist only to defend it
   (Section 8.2), and those tests are never weakened to make a change pass.

---

## 2. Test tiers

| Tier          | Command                 | Runs by default | Time budget | What it may touch |
|---------------|-------------------------|-----------------|-------------|-------------------|
| `unit`        | `make test`             | Yes             | Whole tier < 60s; each test < 100ms | Memory; a per-test temporary directory; in-process SQLite |
| `integration` | `make test-integration` | No              | Whole tier < 3m; each test < 5s | Real protocol libraries in-process (`go-imap` memory server, `go-smtp`), real TLS, loopback HTTP/SSE, the `velo` binary as a subprocess |
| `interop`     | `make test-interop`     | No              | Whole tier < 10m | Dovecot and an SMTP sink in containers (`deploy/`) |
| `e2e`         | `make e2e`              | No              | Whole tier < 10m | A built `velo` binary, the interop containers, real browsers (Playwright) |
| `perf`        | `make test-perf`        | No              | Whole tier < 15m | A generated 100k-message mailbox; measures the budgets in spec §15.10 |
| `all`         | `make test-all`         | No              | Sum of the above | Everything above |

The `make` targets are the stable entry points. Go tiers are separated with build tags, so
plain `go test ./...` runs exactly the Go half of the `unit` tier (Section 11). The web
half of the `unit` tier is `vitest run` in `web/` (Section 12).

### 2.1 Unit tier (the main suite)

- MUST run in under **60 seconds** in total on a typical developer laptop, Go and web
  together, with tests running in parallel. This is a hard budget, not a target.
- Each test SHOULD complete in under **100ms**. A test over 100ms is reported (Section 7); a
  test over **1s** fails the suite.
- MUST NOT access the network, including loopback and DNS.
- MUST NOT spawn subprocesses or start containers.
- MUST NOT read wall-clock time or use real timers, in Go or in the browser code (Section 3).
- MAY write files, but only inside its own temporary directory (Section 4).
- MAY use real SQLite (`modernc.org/sqlite`, in-process) on a database in its own temporary
  directory. SQLite is fast and deterministic, so the store, the FTS index, and search SQL are
  tested against the real thing, not a fake.
- Uses fakes at every boundary listed in Section 5.
- Covers the pure packages exhaustively: the action planner, threading, the search parser and
  its translations, the sanitizer, MIME building, the vault, and the network guard (spec §2,
  §19). These are the packages the spec made pure so that this tier can test them.

### 2.2 Integration tier

- Exists to test what the unit tier cannot: real boundaries, still inside one machine and
  without containers. Each integration test MUST exercise at least one real boundary (the
  IMAP or SMTP protocol on a socket, a TLS handshake, the HTTP server, the SSE stream, an OS
  signal, the `velo` binary as a process) and SHOULD say which in its name or a one-line
  comment.
- Includes the **contract tests** that run each real boundary implementation against the
  same contract its fake is held to (Section 5.3), using the in-process `go-imap` memory
  server and `go-smtp` test server.
- Includes connection security against a per-test certificate authority: TLS and STARTTLS
  succeed; a server that does not advertise STARTTLS, a certificate from an unknown CA, and a
  certificate for the wrong host name are refused, and no authentication command is ever
  written to the socket in those cases (P2).
- Includes the user-isolation sweep (spec §19): two users on one instance, every endpoint
  called with the other user's ids, every call answered `404` (P4).
- Includes whole-process behavior: graceful shutdown on `SIGTERM` submits pending sends
  (spec §12.3, §17); `kill -9` during the Undo Send window loses the outbox but leaves the
  draft on the server and sends nothing.
- Follows every determinism and isolation rule of the unit tier; being slower is not a
  licence to sleep or share state.
- SHOULD stay small. Before adding an integration test, check whether the behavior can be
  covered by a unit test with a fake plus one existing contract test.

### 2.3 Interop tier

- Runs Velo against the mail servers people really use: Dovecot in the two profiles from
  spec §19, *full* (`QRESYNC`, `CONDSTORE`, `SPECIAL-USE`, `MOVE`, `IDLE`) and *minimal*
  (`UIDPLUS` only), each over TLS and STARTTLS with the test CA.
- Runs the same contract suites as the integration tier, against Dovecot.
- Runs the **source-of-truth checks** (P1): after each action, an independent IMAP client
  (not Velo's `imapc`) checks the server state; changes made by that independent client
  appear in Velo's cache after sync.
- Each test creates its own mail account(s) on the containers with generated names
  (Section 4.2) and never relies on mail left by another test.
- MUST NOT depend on any external mail provider. Provider quirks that Dovecot does not show
  (Gmail's `X-GM-EXT-1`, Exchange's folder names, servers without `SPECIAL-USE`) are
  covered in the unit tier by the capability sets of `FakeMailServer` (Section 5.1), which
  are written from the spec's rules, not from recordings of real providers. They are
  therefore not evidence that Velo works with those providers.

### 2.4 End-to-end tier

- Drives the real web application in real browsers with Playwright (`e2e/`), against a
  built `velo` binary and the interop containers. Covers the journeys in spec §19: sign-in,
  reading, actions and undo, compose and Undo Send, search, the keyboard-only run, hostile
  messages, and `axe-core` checks in light and dark themes.
- Asserts what only a browser can show: that message iframes are sandboxed and cannot reach
  the page around them, that hidden images make no network request, that keyboard focus
  moves where spec §15.8 says, and that layouts hold at the breakpoints in spec §15.9.
- SHOULD NOT re-test logic that the unit tier covers. An e2e test proves that the pieces are
  wired together and that the browser enforces what Velo asks of it, not every branch of the
  planner.

### 2.5 Performance tier

- Checks the budgets in spec §15.10 against a generated, seeded 100k-message mailbox
  (Section 6.3): list and conversation server time, local search time, first inbox page, and
  the app-shell bundle size.
- This is the only tier where tests measure elapsed time, and they measure the code under
  test, never wait on it. Each budget is asserted with a stated margin, on a dedicated
  runner, and results are recorded per run so that trends are visible before a budget is
  breached.
- A budget-only breach exits `2`; a real assertion, setup, or build failure exits `1`. CI
  may allow exit `2`, but never exit `1` or an invalid run (Section 11.3).
- The bundle-size budget is cheap and deterministic, so it is also checked by `make lint`
  (Section 10).

### 2.6 Where the tiers run

| Trigger              | Tiers |
|----------------------|-------|
| Developer, after every change | `unit` |
| Pre-merge (CI on a pull request) | `unit`, `integration`, `interop`, `e2e` |
| Nightly, and on demand before a release | All, including `perf` |

---

## 3. No sleeping: time and synchronization

Tests MUST NOT sleep. That includes `time.Sleep`, `setTimeout` used as a delay,
`page.waitForTimeout`, waiting a fixed duration "for things to settle", and polling loops with
a delay between checks. Tests wait for **events**, not for **time**.

### 3.1 Time is injected

Velo has a great deal of behavior that depends on time. All of it goes through an injected
`Clock`, on both sides:

- **Server:** the Undo Send outbox deadline, the 30-second action-undo window, worker stop
  after ten idle minutes, reconnect backoff, `IDLE` re-issue every 25 minutes, the 2-minute
  folder poll and the 30-second no-`IDLE` poll, the 15-second sign-in timeout, sliding
  session expiry and its once-a-day refresh, brute-force windows, the 24-hour upload sweep,
  the daily cache sweep, the 25-second SSE keep-alive, the image proxy timeout, the 14-day
  threading window, `body_days`, and every `Date` header Velo writes.
- **Browser:** the 10-second toast, the 2-second draft autosave debounce, the 150ms hover
  prefetch, `older_than:` and `newer_than:` in the search form, and relative and list dates
  ("2:14 PM", "Mar 4", "3/4/25").

How tests use it:

- Unit tests use a `FakeClock` and move time forward explicitly with `Advance(duration)`.
  Advancing the clock runs every timer that falls due, in deadline order, synchronously,
  before `Advance` returns.
- A test of Undo Send advances the fake clock to one tick before the deadline, asserts that
  nothing reached the fake SMTP server, undoes, advances past the deadline, and asserts that
  still nothing was sent. It never waits five real seconds.
- A test of worker shutdown advances the fake clock by ten minutes. It takes microseconds.
- The browser's date formatting takes the clock, the locale, and the time zone as inputs.
  Tests pass them explicitly; they never depend on the machine's `TZ` or language.
- In the `e2e` tier, browser time is controlled with Playwright's clock API, and server time
  through the test-only clock control described in Section 12.6.

### 3.2 Concurrency is synchronized, not timed

When a test needs one thing to happen before another, it uses a real synchronization
mechanism:

- **In-process (Go):** channels, `sync.WaitGroup`, or Velo's own event hub. For example, a
  test waits for the `changed` event after an action instead of sleeping and hoping the
  worker has finished.
- **In-process (browser code):** promises, and the application's own signals. A test awaits
  the promise returned by the fake API, or awaits a signal reaching a value, instead of
  waiting a tick count.
- **Fakes expose hooks.** The fake mail server can hold a command until the test releases it,
  and signals when a command arrives, so a test can show the optimistic state while the
  server is still "working" and then make the server refuse. The fake SMTP server can hold
  `DATA`. The web `FakeApi` can hold any request, and the `FakeEventSource` delivers events
  only when the test pushes them.
- **Across processes:** pipes, sockets, or signals. A `velo` child process reports readiness
  and its listening port by writing to an inherited pipe; the test reads from it. A shutdown
  test waits for the child to report a pending send before sending `SIGTERM`, then waits on
  the fake SMTP server receiving the message and on process exit.
- **Files:** where the only signal is a file appearing, have the code under test signal
  through a pipe or channel as well. Do not poll for the file.

### 3.3 Watchdogs are allowed, sleeps are not

Every wait in a test MUST have a deadline so that a bug produces a failure rather than a
hung suite. A deadline is a failure guard, not a delay: the test proceeds the moment the
awaited event happens and fails only if the deadline passes first. Deadlines SHOULD be
generous (seconds, not milliseconds) because they should never be reached in a passing run.
When a deadline fires, the test MUST dump diagnostic state (recent events, the fake server's
command log, pending actions and sends) before failing.

### 3.4 Randomness is seeded

Velo uses randomness for session ids and keys, `Message-ID`s, draft keys, action, send and
upload ids, the image-proxy secret, and backoff jitter. All of it comes from an injected
random source. Production code uses `crypto/rand` through that source; tests use a seeded,
per-test source. A failing test prints its seed so it can be reproduced.

---

## 4. Isolation: no shared state, no fixed IDs, no globals

### 4.1 Tests do not share state

- Every test creates everything it needs: its own config, data directory, stores, account
  worker, fake mail server, fakes, and clock; in the browser code, its own app state, fake
  API, and rendered tree. Nothing is reused between tests except immutable fixtures
  (Section 6).
- Tests MUST pass when run alone, in any order, and in parallel. Every test runner in the
  project randomizes order and runs tests in parallel by default, so dependencies between
  tests are found immediately.
- No test may depend on files, mailboxes, mail accounts, processes, or ports left behind by
  another.

### 4.2 Tests do not write fixed IDs

- Session ids, action ids, send ids, upload ids, draft keys, thread keys, user hashes, UIDs,
  `UIDVALIDITY` values, and `Message-ID`s come from the system under test, the fake mail
  server, or per-test generators. Tests do not invent them as constants.
- Tests assert on relationships rather than literal values: "undo is accepted for the
  `action_id` the action returned", "the reply's `In-Reply-To` equals the parent's
  `Message-ID`", not "equals `<abc@example.com>`".
- Where a test needs stable IDs (for example, golden files), it injects deterministic
  per-test generators and the golden file normalizes IDs to placeholders (Section 6.2). It
  does not hard-code IDs in the code under test.
- Mail accounts in the `interop` and `e2e` tiers have generated names, so tests running in
  parallel never share a mailbox.
- Header values in MIME fixtures (Section 6.1) are part of the input, not generated state,
  and are fine.

### 4.3 Tests do not use global state

- Tests MUST NOT mutate process-wide state. In Go: environment variables (including the
  `VELO_*` overrides and `VELO_DEV`), the working directory, `slog`'s default logger,
  `http.DefaultClient`, `net.DefaultResolver`, package-level variables, and signal handlers.
  In the browser code: `window.location`, `document.cookie`, `fetch`, `EventSource`, `Date`,
  timers, and module-level state.
- Configuration tests pass the environment to the config loader as a map. They never set
  real environment variables.
- Integration tests that start the `velo` binary pass its environment, arguments, and data
  directory explicitly to the child process instead of changing the parent's.
- Tests MUST NOT touch a real `velo.toml`, a real `data_dir`, or a real mail account.

### 4.4 The code changes when tests need it

If a rule in this section cannot be followed because the code reads a global, generates its
own IDs, reads the clock directly, or reaches for a singleton, the fix is to change the code
to take that dependency as an injected parameter. Workarounds in tests are not acceptable
substitutes: monkey-patching globals, resetting singletons between tests, module mocking
(`vi.mock`), or serializing tests that share state.

### 4.5 Testability requirements on the code

The rules above require that the code take these dependencies as parameters. On the server
they are gathered in one `Deps` value built in `cmd/velo` and passed down; in the web
application they are passed to the app at its root and reached through context.

| Dependency | Server | Browser |
|------------|--------|---------|
| Time | `Clock` (now, timers, tickers, deadlines) | `Clock` (now, timeouts) |
| Randomness | Random source (`io.Reader`) | Random source (for draft keys and temporary ids) |
| Network | `Resolver` and `Dialer`, used by `internal/netguard`; the image-proxy fetcher | API client and event-source factory |
| Trust | Root certificate pool (system roots plus `tls_trust.ca_file`) | -- |
| Environment | Environment as a map; `VELO_DEV` read once, in `cmd/velo` | Locale and time zone |
| Printing | -- | `print` seam, the one owner of `window.print` (`FakePrint` records calls and can inspect the page at the moment of printing) |
| Storage | `data_dir` path | -- |
| Logging | `slog.Handler` | -- |

No package below `cmd/velo` reads the environment, the clock, the system resolver, or the
system certificate pool directly. No module in `web/src` calls `fetch`, constructs an
`EventSource`, or reads `Date.now()` directly.

---

## 5. Mocks, stubs, and fakes

### 5.1 Fake at the boundaries

Unit tests replace every external boundary with a fast, in-memory fake.

**Server:**

| Boundary (spec) | Unit-tier fake | Real implementation tested in |
|-----------------|----------------|--------------------------------|
| IMAP connection, via `internal/imapc` (§3, §6.4) | `FakeMailServer`: folders with roles and delimiters, UIDs, `UIDVALIDITY`, `MODSEQ`, flags and keywords, `PERMANENTFLAGS`; selectable capability sets (*full*, *minimal*, *Gmail-like*, none of `MOVE`/`UIDPLUS`); scripted `NO`/`BAD` responses and disconnects; blocking hooks; a command log; a second, independent client view for P1 checks | `integration` (`go-imap` memory server), `interop` (Dovecot) |
| SMTP submission (§12.3) | `FakeSMTP`: recorded envelopes and `DATA`, scripted refusals per recipient, `SIZE` limits, auth failures, a scripted failure at any stage of the dialogue (`FailAt`: dial, tls, greeting, starttls, auth, mail_from, rcpt_to, data), blocking hooks; its failures are `*smtpc.Error`s naming their stage, like the real boundary's. `smtpc`'s own tests drive the real `go-smtp` client against a scripted SMTP server over `net.Pipe` to prove each stage's classification | `integration` (`go-smtp`), `interop` (SMTP sink) |
| DNS and dialing, via `internal/netguard` (§6.3) | `FakeResolver` (including mixed public and private answers, IPv4-mapped IPv6) and `FakeDialer` that records the address dialed | `integration` (loopback, test CA) |
| SRV discovery (§5.1) | `FakeResolver` SRV answers | `integration` |
| Image-proxy fetcher (§13.3) | `FakeFetcher`: scripted responses, content types, sizes, redirects | `integration` (loopback server) |
| Certificate trust (§6.2) | Per-test CA from `testsupport/testca` | `integration`, `interop` |
| `Clock` | `FakeClock` | `integration` |
| Random source, ID generators | Seeded per-test sources | -- |
| Logging | `RecordingHandler` for `slog`, so tests can assert on what was and was not logged | -- |
| HTTP API (§14) | Call handlers directly with `httptest.NewRecorder()` | `integration` (real server on port 0) |
| Event stream (§14.3) | Subscribe to the event hub directly | `integration` (real SSE over HTTP) |
| `velo.db`, `cache.db` (§9) | Not faked: real SQLite in the test's temporary directory | -- |

**Browser:**

| Boundary (spec) | Unit-tier fake | Real implementation tested in |
|-----------------|----------------|--------------------------------|
| HTTP API client (§14.2) | `FakeApi`: an in-memory mailbox implementing the API's behavior, including `401 signed_out`, error bodies, and blocking hooks on any request | `e2e` |
| Event stream (§14.3) | `FakeEventSource`: the test pushes events and simulates disconnects | `e2e` |
| `Clock`, locale, time zone | `FakeClock`, explicit `en-US` and `UTC` | `e2e` |
| Compose editor (TipTap) | Not faked: the real editor in the DOM test environment | `e2e` |
| Message iframes (§13.4) | Not testable in a DOM emulator: the SPA's frame-sizing code is unit-tested with a stub document; sandboxing is tested in `e2e` | `e2e` |

### 5.2 How to fake

- **Fake at interfaces the code owns, not deep inside it.** Replace a whole boundary with a
  fake that implements its interface; do not patch individual private functions, intercept
  library calls, or mock modules. If a test needs to fake something that is not behind an
  interface, add the interface. `go-imap` is reached only through `internal/imapc` (spec
  §3), and the fake implements `imapc`'s interface, not `go-imap`'s.
- **Prefer fakes to call-recording mocks.** A fake with real (in-memory) behavior catches
  more bugs and produces less brittle tests than a mock that asserts which methods were
  called. Use call-recording only when the call itself is the behavior under test (for
  example, "delete forever expunges exactly these UIDs and no others", which the fake mail
  server's command log shows).
- **Fakes are scriptable from the test.** A test reads as a story: build the mailbox, sign
  in, act, assert on the server state and the events.
- **Fakes live in the codebase, not in individual tests,** and are maintained like
  production code.

### 5.3 Contract tests keep fakes honest

Every fake that stands in for a real implementation has a **contract test suite**: a single
set of behavioral tests written against the interface, run against the fake in the `unit`
tier and against the real implementation in a slower tier. For example, the mail server
contract (a move with `MOVE` and a move with `UIDPLUS` leave other `\Deleted` messages
untouched; `COPYUID` gives the new UID; `UIDVALIDITY` changes drop cached UIDs; `CHANGEDSINCE`
returns exactly the changed flags; `IDLE` reports a message appended by another client) runs
against `FakeMailServer` in the unit tier, against the `go-imap` memory server in the
integration tier, and against both Dovecot profiles in the interop tier. A fake that passes
its contract can be trusted in unit tests; a behavior not covered by the contract is a gap to
close in the contract, not something to rely on.

The web `FakeApi` is held to the server by **API golden files** (Section 6.2). Go handler
tests write request and response pairs for named scenarios to `testdata/api/`; the
`FakeApi`'s contract test replays the same requests and asserts the same responses, after
normalization. When the API changes, the golden files change in the same commit, and the
web fake fails until it follows.

---

## 6. Test data and fixtures

### 6.1 Messages and mailboxes

- Small messages are written inline in the test, as raw RFC 5322 text, so the test can be
  read without opening another file.
- Larger messages (broken charsets, deep `multipart` nesting, mailing-list headers) live in
  `testdata/mime/` as `.eml` files. They are written for the test that needs them. There is
  no corpus of real-world mail: none with a license that permits it was found, and mail from
  real inboxes carries other people's data.
- A mailbox builder (`mailtest.Mailbox()`) constructs folders, threads, flags, and dates
  programmatically for tests that need many variations, and loads the same state into
  `FakeMailServer`, the `go-imap` memory server, or a Dovecot account.
- The web application has a matching builder for `FakeApi` state.

### 6.2 Golden files

- Used for outputs whose exact shape matters: sanitizer output for hand-written
  HTML mail, built MIME messages, plain text generated from the editor's HTML, reply and
  forward quoting, search translations to SQL and to IMAP `SEARCH`, and API responses.
- Golden comparisons normalize anything run-specific (IDs, `Message-ID`s, boundaries,
  dates, temporary paths) to stable placeholders before comparing.
- Golden files are regenerated only by an explicit flag (`UPDATE_GOLDEN=1 make test` for Go,
  `vitest run -u` for the web application), and regenerated files are reviewed like code.
- The browser code does not snapshot rendered DOM trees. Components are tested through what a
  user (or a screen reader) can perceive: roles, names, and text. This is less brittle and
  checks accessibility (spec §15.8) as a side effect.

### 6.3 The large mailbox

The 100k-message mailbox for the `perf` tier is generated from a fixed seed by a versioned
generator, never checked in. It is built once per generator version and cached by CI; tests
treat it as immutable.

### 6.4 The hostile corpus

`testdata/sanitize/hostile/` holds the messages that must not hurt the reader (spec §19). It
has two parts:

- **`upstream/`** is third-party attack material, vendored unmodified and pinned to a commit,
  with each license kept beside it. `upstream/SOURCES.md` lists what is there and where it
  came from:
  - [H5SC](https://github.com/cure53/H5SC), the HTML5 Security Cheatsheet vectors (MPL-2.0)
  - [HTTPLeaks](https://github.com/cure53/HTTPLeaks), every construct that makes a browser
    request a URL, which is the tracking-pixel and remote-load list (BSD-2-Clause)
  - [DOMPurify's test suite](https://github.com/cure53/DOMPurify/blob/main/test/test-suite.js),
    payload and expected-output pairs (Apache-2.0)

  [PortSwigger's XSS cheat sheet data](https://github.com/PortSwigger/xss-cheatsheet-data)
  is not vendored: it has no license and its owners ask that it not be reused. The
  [OWASP XSS Filter Evasion Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/XSS_Filter_Evasion_Cheat_Sheet.html)
  is CC-BY-SA-4.0 prose and is a reading list, not a file to vendor.
- **`mail/`** is `.eml` files written for Velo, covering what the upstream sets are not
  shaped for: CSS exfiltration through `<style>` and `style=`, `url()` and `@import`,
  `cid:` abuse, `data:` URLs, and broken charsets. Each file has a header comment saying
  what it attacks and what the safe outcome is. It only grows: every security bug found adds
  the message that showed it.

Upstream payloads are HTML fragments, not messages. A small, tested loader wraps each one in
a message so the same corpus feeds the Go sanitizer tests and the `e2e` canary tests.
Updating `upstream/` is a manual, reviewed change; a test run never fetches anything.

The spec's second corpus, real newsletters checked for layout survival (spec §19), does not
exist, so layout survival is covered only by the hand-written HTML mail in the golden tests
(Section 6.2).

---

## 7. Measuring and enforcing speed

- The unit tier reports its total time and its **10 slowest tests** on every run, separately
  for Go and for the web application.
- A unit test over **100ms** is listed as slow in that report; over **1s** it fails.
- CI records total unit-tier time per run. If it rises above **45 seconds**, that is treated
  as a bug to fix before the 60-second budget is reached: speed up the slowest tests, move
  tests that need real boundaries to the integration tier, or remove redundant tests.
- When a test is moved to a slower tier for being slow, the unit tier SHOULD keep a fast test
  of the same behavior with fakes, so the main suite does not lose the coverage.
- Test infrastructure is optimized like production code: fakes are in-memory, fixtures are
  built once and shared immutably, SQLite databases are created from a prepared schema
  rather than by running migrations per test, and nothing re-parses large inputs per test
  without reason.

---

## 8. Coverage

### 8.1 Traceability and core logic

- **Intent and spec traceability.** Every capability under "What users can do" and "What
  operators can do" in the intent, every row of "What success looks like" that a test can
  check, and every item of spec §19 maps to at least one test. The mapping is kept in
  `docs/traceability.md` and grows with each step of the build order.
- **Core logic is covered by unit tests.** On the server: the action planner (every action ×
  view × capability set, with inverse operations), threading, the search parser and both
  translations, the sanitizer and URL rewriting, MIME building and quoting, the vault, the
  network guard, brute-force limits, config defaults and overrides, special-folder role
  assignment, and autocomplete ranking. In the browser: optimistic state and undo, the
  keyboard shortcut dispatcher, the router, the search form's query building, compose state
  and draft saving, and date formatting. These SHOULD reach at least 90% branch coverage in
  the unit tier alone.
- **Coverage is measured on the unit tier and the unit + integration tiers separately**, so
  that it is visible when coverage depends on slow tests.
- Coverage numbers are a guide, not a goal. A test written to raise a number without checking
  a behavior is not wanted.

### 8.2 Standing tests for the first principles

These exist in addition to ordinary behavior tests, and a change that weakens one of them is
not merged.

- **P1, the mail server is the source of truth.** Every action's effect is asserted on the
  mail server, not only in the cache. A refused action restores the cache from the server and
  sends `action_failed`. Deleting the cache and syncing again reproduces the same views.
  Delete forever never expunges a UID it was not given.
- **P2, credentials are sacred.** Each test that signs in uses a password containing a unique
  canary string. The `RecordingHandler`, the SQLite files in the data directory, and every
  HTTP response body are checked for that canary, and finding it fails the test. The vault
  rejects a wrong key and a ciphertext moved to another row. No authentication command is
  sent before TLS is established, and no test path disables certificate verification.
- **P3, mail is hostile.** Every message in the hostile corpus is sanitized in the unit tier
  and rendered in the `e2e` tier, where none sets a canary global, loads a remote URL while
  images are hidden, or escapes its frame. Response headers (CSP, `nosniff`, `sandbox`,
  `Content-Disposition`) are asserted on every body, part, raw, and proxy endpoint.
- **P4, users never see each other.** The isolation sweep (Section 2.2) calls every endpoint
  with another user's ids. Image-proxy signatures made for one user are refused for another.
  Logs carry only the user-key hash.

---

## 9. Flaky tests

- A test that fails intermittently is a bug in the test or in the code, never "just flaky".
- When a test is found to be flaky, it is fixed immediately, or removed from its tier
  immediately with a tracking issue that names the missing synchronization or shared state.
  A flaky test is not left in the main suite with retries.
- Test runners MUST NOT be configured to retry failed tests automatically. This includes
  Playwright's `retries` and Vitest's `retry`, which are set to `0`.

---

## 10. Enforcement

Rules that can be checked mechanically are checked in CI:

- **No sleeps in tests:** lint rules reject sleep calls and fixed-delay waits in Go, web, and
  Playwright test code. The only exception is a `FakeClock` implementation itself, if its
  language requires one.
- **No real time in production code:** lint rules reject direct wall-clock and timer calls
  outside the real `Clock` implementations, on both sides.
- **No network in the unit tier:** Go unit tests fail on any dial (Section 11.5); the web
  test setup replaces `fetch`, `XMLHttpRequest`, `WebSocket`, and `EventSource` with
  functions that fail the test.
- **No subprocesses in the unit tier:** process spawning is rejected by lint in production
  code and in unit tests.
- **No global mutation:** lint rules reject environment writes, `chdir`, default-logger and
  default-client replacement, module mocking, and mutation of package- or module-level state
  in test code.
- **Parallel and random order** are every test runner's defaults, so isolation bugs surface
  on their own.
- **Speed budgets** are enforced as described in Section 7.
- **Bundle size:** the app-shell JavaScript budget (spec §15.10) is checked on every build.

`make lint` runs these checks, together with `golangci-lint`, ESLint, and `tsc --noEmit`.
Sections 11.5 and 12.5 list the rules for each language.

---

## 11. Go specifics

The server is in Go 1.26 or newer (spec §3). This section maps the rules above onto the Go
toolchain.

### 11.1 Tiers and layout

- **Unit tests** are ordinary `_test.go` files next to the code they test, with no build tag.
  `go test ./...` runs them and nothing else.
- **Integration tests** carry `//go:build integration` and live in `test/integration/`.
  **Interop tests** carry `//go:build interop` and live in `test/interop/`. **Perf tests**
  carry `//go:build perf` and live in `test/perf/`. Because each tier has its own
  directory, a tag adds only that tier's tests.
- **Fakes and contract suites** live in `<pkg>test` packages, not in individual tests: for
  example `internal/imapc/imapctest` holds `FakeMailServer` and
  `imapctest.RunContract(t, newConn)`. The fake's unit test calls the contract with the fake;
  the integration and interop tests call it with real connections. Shared helpers (`Clock`
  fakes, `Await`, the test CA, seeded sources, `RecordingHandler`, the mailbox builder) live
  in `internal/testsupport`.

| Make target | Command |
|-------------|---------|
| `make test` | `make test-go` and `make test-web`, concurrently |
| `make test-go` | `go test -race -shuffle=on ./...` piped through the budget checker (11.3) |
| `make test-integration` | `go test -race -shuffle=on -tags integration ./test/integration/...` |
| `make test-interop` | Starts the containers in `deploy/`, then `go test -race -shuffle=on -tags interop ./test/interop/...` |
| `make test-perf` | `go test -tags perf -timeout 15m ./test/perf/...` |
| `make test-all` | All of the above and `make e2e`, in order |

### 11.2 Parallel, shuffled, race-checked

- Every test and subtest calls `t.Parallel()` as its first statement. The `paralleltest` and
  `tparallel` linters enforce this.
- Tests always run with `-shuffle=on`. Go prints the seed; `-shuffle=<seed>` reproduces an
  order.
- Tests always run with `-race`. A data race is a test failure. The account worker, its
  IMAP connections, the outbox, and concurrent SQLite readers make this matter.
- Each package's `TestMain` calls `goleak.VerifyTestMain(m)`, so a goroutine left running
  after the package's tests fails the run. This catches account workers, `IDLE` loops, and
  SSE writers whose owner forgot to stop them.
- `t.TempDir()` provides the per-test data directory and cleans it up. SQLite databases are
  opened inside it and closed in `t.Cleanup`.
- `t.Setenv` and `t.Chdir` are not used: they mutate process state and are incompatible with
  `t.Parallel()`.
- The Go test cache is fine for local runs because tests are deterministic. CI runs with
  `-count=1`.

### 11.3 Speed budgets

`go test` has no per-test time limit, so `make test-go` runs with `-json` and pipes the output
through a small checker in `tools/testbudget`. It reports the total time and the 10 slowest
tests, flags unit tests over 100ms, and fails the run if any unit test takes over 1s or if
the tier exceeds its budget. The whole tier also runs with `-timeout 90s` as a backstop
against hangs. The checker is itself unit-tested.

The checker exits `1` for a real test or build failure, `2` only for a performance-budget
breach, and `3` when it saw no test results. CI may allow exit `2`; real failures and
invalid runs always fail.

### 11.4 Synchronization in Go

- In-process waits use channels, `sync.WaitGroup`, or the event hub. The helper
  `testsupport.Await(t, ch, deadline)` is the standard way to wait with a watchdog
  (Section 3.3); its deadline timer is the only real-time call permitted in test code.
- `testing/synctest` MAY be used where it helps: `synctest.Wait()` waits until every
  goroutine in the test's bubble is durably blocked, which is a real synchronization point
  and a clean way to assert that the worker has nothing left to do. The injected `FakeClock`
  remains the primary way to control time.
- HTTP handlers are unit-tested by calling them with `httptest.NewRecorder()`, which does
  not use the network. `httptest.NewServer` opens a loopback listener and belongs in the
  integration tier.
- Integration tests that start `velo` pass a pipe through `exec.Cmd.ExtraFiles` and read
  readiness messages and the chosen port from it. Servers listen on `127.0.0.1:0`.

### 11.5 Lint rules

`make lint` runs `golangci-lint` with these rules (`forbidigo`, `depguard`,
`gochecknoglobals`, `paralleltest`, `tparallel`), each with an allowlist naming the places
where a pattern is legitimately used:

| Rule | Rejected in | Patterns | Allowed in |
|------|-------------|----------|------------|
| No sleeps | all test code | `time.Sleep`, `time.After` used as a delay, polling loops with `time.Tick` | -- |
| No real time | production code, unit tests | `time.Now`, `time.Since`, `time.Until`, `time.After`, `time.NewTimer`, `time.NewTicker`, `time.AfterFunc`, `context.WithTimeout`, `context.WithDeadline` | the real `Clock`, `testsupport.Await`, `tools/testbudget`, `test/perf` |
| No direct randomness | production code, unit tests | `crypto/rand`, `math/rand`, `math/rand/v2` | the real random source |
| No subprocesses | production code, unit tests | imports of `os/exec`; `syscall.ForkExec` | integration tests |
| No network | production code, unit tests | imports of `net` outside the allowed packages; `http.Get`, `http.Post`, `http.DefaultClient`, `net.DefaultResolver`; `httptest.NewServer` | `internal/netguard`, `internal/imapc`, `internal/api`, `cmd/velo`, integration and interop tests |
| No ambient configuration | production code | `os.Getenv`, `os.LookupEnv`, `os.Environ`, `x509.SystemCertPool` | `cmd/velo` `main` only |
| No global mutation | all code | `os.Setenv`, `os.Unsetenv`, `os.Chdir`, `t.Setenv`, `t.Chdir`, `slog.SetDefault`; package-level `var`s other than sentinel errors and constant-like tables | `cmd/velo` `main` only |
| Parallel tests | all test code | tests or subtests without `t.Parallel()` | -- |

The unit tier also runs with a guard dialer: `internal/netguard` refuses to dial when built
for tests without the `integration` or `interop` tag, so an unfaked connection attempt fails
the test with a clear message instead of reaching the network.

---

## 12. JavaScript and TypeScript specifics

The web application is Preact, `@preact/signals`, and TypeScript, built with Vite (spec §15).
This section maps the rules above onto its toolchain.

### 12.1 Tiers and layout

- **Unit tests** are `*.test.ts` and `*.test.tsx` files next to the code they test in
  `web/src/`, run by Vitest in a DOM environment (`happy-dom`), and use
  `@testing-library/preact`.
- **Fakes and helpers** (`FakeApi`, `FakeEventSource`, `FakeClock`, the mailbox builder, a
  `renderApp` helper that wires them in) live in `web/src/testing/` and are maintained like
  production code.
- **End-to-end tests** are Playwright tests in `e2e/`.

| Make target | Command |
|-------------|---------|
| `make test-web` | `vitest run` in `web/`, with the budget reporter (12.3) |
| `make e2e` | Builds `velo` with the `e2etest` tag (12.6), starts the interop containers, runs `playwright test` |

### 12.2 Parallel, shuffled, isolated

- Vitest runs test files in parallel workers with `sequence.shuffle: true`, and tests within
  a file concurrently where they do not share a rendered tree. The seed is printed;
  `--sequence.seed=<seed>` reproduces an order.
- `retry` is `0`. `testTimeout` is `1000`, which enforces the 1s per-test failure.
- Each test renders its own app with its own `FakeApi`, `FakeEventSource`, and `FakeClock`,
  and unmounts it in cleanup. No test relies on state left in the DOM by another.
- Signals and stores are created per app instance, never at module level, so two tests in one
  worker cannot share them.
- Components are queried by role and accessible name (`getByRole('button', { name: 'Archive'
  })`), not by CSS class or test id, unless no accessible handle exists, in which case that
  is an accessibility bug to fix.
- Keyboard behavior is tested with `@testing-library/user-event`, so shortcuts are exercised
  as key events, including the rule that single-key shortcuts are ignored while typing in a
  field (spec §15.6).

### 12.3 Speed budgets

A small Vitest reporter in `web/tools/test-budget` reports the total time and the 10 slowest
tests, flags tests over 100ms, and sets exit code `2` when the web half of the unit tier
exceeds its share of the budget. A failing test, unhandled error, or interrupted run leaves
Vitest's own failure exit (`1`), so CI can allow `2` without hiding a real failure. Heavy
modules (TipTap) are loaded only by the tests that need them, mirroring their lazy loading
in the application (spec §15.1).

### 12.4 Synchronization in the browser code

- Tests await promises and signals, never ticks. `FakeApi` returns promises the test can
  hold and release; `FakeEventSource.push(event)` returns once the application has handled
  the event.
- Time-dependent behavior (toasts, autosave, hover prefetch) is driven by the injected
  `FakeClock`. Vitest's `vi.useFakeTimers()` is not used: it replaces globals, and the
  application does not read them.
- `waitFor` from Testing Library is permitted only with a deadline and only to observe a
  re-render that follows an event the test has already caused. It is never used to wait for
  time to pass.

### 12.5 Lint rules

`make lint` runs ESLint (with `no-restricted-globals`, `no-restricted-properties`,
`no-restricted-syntax`, and `no-restricted-imports`) and `tsc --noEmit` with `strict` on:

| Rule | Rejected in | Patterns | Allowed in |
|------|-------------|----------|------------|
| No sleeps | all test code | `setTimeout`/`setInterval` in tests, `new Promise(r => setTimeout(r, …))`, `page.waitForTimeout` | -- |
| No real time | `web/src` | `Date.now()`, `new Date()` with no arguments, `performance.now()`, `setTimeout`, `setInterval`, `requestIdleCallback` | the real `Clock` |
| No direct randomness | `web/src` | `Math.random`, `crypto.getRandomValues`, `crypto.randomUUID` | the real random source |
| No direct network | `web/src` | `fetch`, `XMLHttpRequest`, `EventSource`, `WebSocket`, `navigator.sendBeacon` | the real API client and event-source factory |
| No global mutation | all test code | `vi.mock`, `vi.stubGlobal`, `vi.useFakeTimers`, assignment to `window.*`, `document.cookie`, `location`, `process.env` | the shared test setup file's network guard |
| No ambient locale | `web/src` | `Intl.*` constructors without an explicit locale, `toLocaleString` without arguments | the date and number formatting module |
| No third-party requests | `web/src`, `index.html` | absolute URLs to any origin but Velo's own (spec §15.1, P4) | -- |

### 12.6 Playwright specifics

- `fullyParallel: true` and `retries: 0`. Each test gets its own browser context and its
  own generated mail account(s), so tests never share a mailbox or a session.
- Waits use Playwright's auto-waiting locators and web-first assertions
  (`await expect(locator).toBeVisible()`), which proceed the moment the condition holds and
  fail at a deadline. `page.waitForTimeout` is rejected by lint.
- Browser time is controlled with `page.clock`. Server time is controlled through a clock
  control socket that exists only in binaries built with the `e2etest` tag: the tag swaps the
  real `Clock` for a controllable one and opens a control listener on a pipe given by the
  test harness, never on the public listener. Release builds do not contain this code, which
  a build check asserts. With both clocks controlled, an Undo Send test advances time past
  the deadline instead of waiting for it.
- The hostile-message checks use the corpus in Section 6.4. Each page installs a canary
  global and a route handler that fails the test on any request to an origin other than
  Velo's own while images are hidden.
- `axe-core` runs on every main screen in light and dark themes and at the breakpoints in
  spec §15.9. A violation fails the test.
