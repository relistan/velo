# Velo — Intent

This document describes **why** we want Velo, a webmail client, and
**what** it must do. It deliberately avoids prescribing implementation.
Where a mechanism is mentioned, it is only to make an idea concrete.

This is the overarching authority for the project. [SPEC.md](SPEC.md)
describes how it is built; where the two disagree, this document wins.

## Why

Gmail taught a generation of people how to use email. Its layout, its
vocabulary (archive, star, conversation, label) and its keyboard shortcuts
are, for most people, simply what email *is*. But Gmail only works with
Gmail. People whose mail lives anywhere else (a company mail server, a
small provider, a self-hosted Dovecot box) are left with webmail clients
that feel like a step back in time: cluttered, slow, folder-shaped, and
unfamiliar.

We want a webmail client that works with any standard mail server and
that anyone who knows Gmail can use without being taught. You sign in
with the username and password you already have, and you are looking at
something that looks and behaves like the inbox you already know. It
should be clean, calm, fast and well designed: something people choose to
use, not something they put up with.

We want this to be easy to run. One organization, family or individual
should be able to host it for all of their users without becoming email
experts or operating a fleet of services.

## Guiding principles

When two principles pull in different directions, the one listed first
wins.

1. **The mail server is the source of truth.** Velo is a window onto a
   mailbox, not a mailbox. Every change a user makes (read, star, archive,
   delete, move, send) is made on their mail server, so every other client
   they use sees the same state. Anything Velo keeps for itself is a copy
   kept for speed, and can be thrown away at any time without losing a
   single message.

2. **Credentials are sacred.** A mail password unlocks someone's whole
   digital life. It never crosses a network in the clear, never sits on
   disk in a readable form, and never appears in a log. Velo always checks
   that it is talking to the real mail server before it sends a password.

3. **Mail is hostile.** Every message is content written by a stranger.
   Nothing in a message can run code, read another message, reach into
   the Velo page around it, or quietly tell the sender that it was opened,
   unless the user chooses to allow it.

4. **Users never see each other.** Several people share one Velo. Nothing
   about one user (their mail, their settings, their contacts, even the
   fact that they use Velo) is ever visible to another.

5. **If you know Gmail, you already know Velo.** The layout, the words,
   the actions, the keyboard shortcuts and the small habits (where the
   undo appears, what archive does, how a conversation unfolds) match
   Gmail closely enough that a Gmail user never has to stop and think.
   Where standard mail servers cannot do what Gmail does, Velo does the
   closest honest thing rather than faking it.

6. **Instant, not eventually.** Moving around the mailbox should feel
   immediate: opening the inbox, switching folders, opening a conversation,
   searching. Actions take effect on screen at once and can be undone.
   Waiting on the mail server is Velo's problem, not the user's.

7. **Calm and clean.** The design is quiet: typography first, generous
   space, one accent colour, nothing decorative. It is consistent, works
   in light and dark, and can be used entirely from the keyboard or with a
   screen reader.

8. **Simple to run.** One program, one configuration file, one data
   directory. An operator who can run a web service can run Velo. Prefer
   an approach that a reader can understand over a cleverer one that they
   cannot.

## Vocabulary

- **User** — a person who signs in to Velo with their mail account.
- **Operator** — the person or organization who runs a Velo instance.
- **Mail server** — the user's IMAP server (for reading) and SMTP server
  (for sending). Velo connects to both on the user's behalf.
- **Conversation** — a message and all of its replies, shown together, as
  in Gmail.
- **Folder** — where a message lives on the user's mail server. Gmail
  calls these labels; Velo calls them folders, because that is what
  they are, and because Velo is not the only client looking at the
  mailbox.
- **Cache** — Velo's own copy of a user's mail, kept so that the mailbox
  feels instant and can be searched quickly. Always disposable.
- **Session** — a signed-in browser.

## What users can do

### 1. Sign in

- A user signs in with a username (usually their email address) and their
  mail password. That is the only account they have; Velo has no
  passwords of its own.
- The operator sets the default mail servers. If the operator allows it,
  a user can instead enter their own IMAP and SMTP server details, so one
  Velo can serve people on different providers.
- Velo connects securely in whichever way the server expects: a TLS
  connection from the start, or a plain connection upgraded with STARTTLS
  before anything private is said. If a secure connection cannot be made,
  sign-in fails with a clear explanation; it never falls back to sending
  the password in the clear.
- A user can choose to stay signed in on a browser they trust. They can
  sign out, and sign out of every other browser.
- If the mail password changes or stops working, the user is asked to sign
  in again; nothing else breaks. (If they use separate credentials for
  sending, they are asked for those again too.)

### 2. Read mail

- After signing in, the user sees the Gmail layout: a search bar across
  the top, a navigation column on the left (Compose, Inbox, Starred, Sent,
  Drafts, All Mail, Spam, Trash, then their own folders), and the message
  list filling the rest.
- The list shows conversations, newest first, with sender names, subject,
  a snippet of the latest message, attachment and folder markers, and the
  date. Unread conversations stand out. The list pages through mail as
  Gmail does.
- Opening a conversation shows every message in it in order, including
  the user's own replies from Sent. Older messages are collapsed; the
  newest, and any unread, are open.
- Messages look as their senders intended, as far as that is safe.
  Pictures from the internet are not loaded until the user asks, either
  for one message or always for that sender.
- Attachments can be downloaded, and common types (images, PDFs) can be
  previewed without leaving Velo.
- New mail appears by itself without refreshing the page, and the unread
  count in the navigation and the browser tab stays current.
- The user can turn conversation view off and see individual messages
  instead, as in Gmail.

### 3. Act on mail

Every action works on one conversation, on a selection of many, or on a
single message inside a conversation:

- **Archive** — out of the Inbox, still in All Mail and still searchable.
- **Delete** — to Trash. From Trash, **delete forever**; Trash can be
  emptied.
- **Report spam** and **Not spam**.
- **Star** and **unstar**.
- **Mark as read** and **mark as unread**.
- **Move to** a folder, and create a new folder while doing it.

Actions take effect on screen immediately, and Velo offers **Undo** the
way Gmail does. If the mail server refuses an action, the user is told and
the screen goes back to the truth.

Users can create, rename, nest and delete their own folders.
Deleting a folder deletes the mail in it; Velo says so and asks
before it happens.

### 4. Write mail

- **Compose** opens a window in the corner of the screen, as in Gmail. It
  can be minimized, expanded, or opened alongside other compose windows.
  (Velo ships with one compose window at first and adds the rest later;
  the goal is as Gmail's.)
- **Reply**, **Reply all** and **Forward** work from any message, and a
  reply can be written inline at the bottom of the conversation.
- Recipients autocomplete from people the user has written to or heard
  from.
- The body supports the formatting Gmail offers for everyday writing
  (bold, italic, underline, lists, links, quotes) and can be sent as plain
  text instead.
- Files can be attached by picking them or dropping them on the window.
- Drafts save themselves as the user types, into the Drafts folder on the
  mail server, so a draft started in Velo can be finished anywhere.
  A draft with large attachments is only copied in full once it is
  closed or sent.
- After pressing Send, the user has a few seconds to **Undo**, as in
  Gmail. Sent mail is filed in Sent.
- A user can set a signature and the name their mail is sent from.
- If a message cannot be sent, the user is told why, and nothing they
  wrote is lost.

### 5. Search

- The search bar searches all of the user's mail: sender, recipients,
  subject and text.
- It understands the Gmail search words people already use, such as
  `from:`, `to:`, `subject:`, `has:attachment`, `is:unread`,
  `is:starred`, `in:`, `label:`, `before:` and `after:`.
- A small form under the search bar builds these for people who don't
  know them, as Gmail's does.
- Results appear nearly as quickly as the inbox does.

### 6. Use the keyboard

- Gmail's keyboard shortcuts work as Gmail users expect: moving through
  the list, opening, archiving, deleting, replying, starring, selecting,
  jumping between folders, focusing search, and `?` to list them all.
- Shortcuts can be turned off in settings.

### 7. Make it theirs

Settings cover what a Gmail user would look for: signature and sender
name, conversation view on or off, display density, how many
conversations per page, how long Undo Send waits, whether to show pictures
automatically, keyboard shortcuts, and light, dark or system theme.

## What operators can do

- Run Velo as one program with one configuration file and one data
  directory.
- Set the default IMAP and SMTP servers and how to connect to them.
- Decide whether users may connect to other mail servers, and if so which
  ones. A Velo that lets users name any server must not become a way to
  reach machines on the operator's private network.
- Serve Velo behind their own HTTPS proxy, such as nginx. Velo itself
  speaks plain HTTP to that proxy.
- Limit attachment size and how long sessions and caches last.
- Know that a stolen copy of the data directory does not contain anyone's
  mail password, and that removing a user's cache loses nothing.

## Where Gmail and standard mail servers differ

Gmail has features that ordinary IMAP servers have no way to express.
Velo does not pretend otherwise (principle 5):

- **No labels.** In Gmail a conversation can carry many labels at
  once. A standard mail server has no such thing, and Velo is not the
  mailbox's only client: any label-like invention of Velo's would be
  invisible in Apple Mail or Thunderbird, and would confuse more than
  it helps. So Velo shows the server's folders as folders: a message
  lives in one folder, and "Move to" is how mail is filed. Gmail's
  search word `label:` still works, and means a folder.
- **Archive needs somewhere to go.** Velo archives into the server's
  archive folder, creating one if the server has none. **All Mail** shows
  everything except Spam and Trash, whether or not the server has an
  "all mail" folder of its own.
- **Nothing happens while you are away.** Velo acts only for signed-in
  users, so features that need it to act on its own later (snooze,
  scheduled send) are not offered.

## Non-goals

- Velo accounts separate from mail accounts, or administration of the
  mail server itself.
- Sign-in methods other than username and password (OAuth, passkeys,
  client certificates, two-factor). Providers that require these for IMAP
  can be used with an app password.
- More than one mail account in a session, or sending as multiple
  addresses.
- Gmail-style labels (one message in several places at once), Gmail's
  inbox categories (Primary, Social, Promotions), importance markers,
  and priority inbox.
- Snooze, scheduled send, and anything else that needs Velo to act while
  the user is away.
- Server-side filters and vacation replies (Sieve), contacts management
  beyond autocomplete, calendar, chat and video.
- Encrypted or signed mail (PGP, S/MIME).
- POP3, Exchange, JMAP or any protocol other than IMAP and SMTP.
- A native mobile app or offline use. Velo works on a phone-sized screen,
  but is designed for desktop browsers first.
- Copying Gmail's branding. Velo is familiar in how it works, not in
  whose logo it wears.

## Decisions

- **Deployment.** Self-hosted, small: roughly one to five users on one
  instance (a family or a small team). Not tuned for hundreds.
- **Mail servers.** The operator sets defaults; the operator can allow
  users to enter their own.
- **Connection security.** IMAP and SMTP over TLS or STARTTLS, with the
  server's certificate always verified. Plaintext is never offered to
  users.
- **Local copy.** Velo keeps a per-user cache and search index on the
  operator's machine. The mail server remains the truth; the cache can be
  deleted at any time.
- **Architecture.** A Go server provides a JSON API to a single-page web
  application, and ships as one program with the web application inside
  it.
- **Folders.** The server's folders are shown as folders, one message
  per folder. Velo adds no label-like abstraction of its own, so every
  other client of the mailbox sees exactly what Velo sees.
- **Pictures in mail.** Not loaded until the user asks, by default. Users
  who want Gmail's behaviour can turn on "always show".
- **Keyboard shortcuts.** On by default, unlike Gmail, because Velo's
  users are likely to want them; they can be turned off.

## What success looks like

- A Gmail user, sat in front of Velo with no explanation, can read,
  search, archive, reply and compose within a minute, and reaches for the
  same buttons and shortcuts they always do.
- Changes made in Velo show up in Thunderbird, Apple Mail or a phone's
  mail app on the same account, and the other way round.
- Opening the inbox, switching folders, opening a conversation and
  searching feel instant on a mailbox of a hundred thousand messages.
- A message designed to track, phish or attack its reader can do none of
  those things by being opened.
- Deleting Velo's data directory, then signing in again, loses nothing
  but time.
- An operator can go from download to a working instance for their users
  in under half an hour.
- People who use it describe it as clean and pleasant, not merely as
  "like Gmail".
