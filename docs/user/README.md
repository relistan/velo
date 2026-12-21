# Velo User Guide

Velo is a fast, keyboard-friendly webmail client built for people who already
know Gmail, connected to your own standard IMAP and SMTP mail servers.

Your mail server remains the source of truth. Every change you make in Velo —
reading, starring, archiving, moving, deleting, saving drafts, and sending —
happens on your mail server so Apple Mail, Thunderbird, or your phone's mail app
stay in sync.

For quick references, see:

- [Searching mail](search.md) — search operators, Advanced Search, and searching older uncached mail
- [Keyboard shortcuts](shortcuts.md) — full shortcut reference and navigation tips

---

## 1. Signing in

Sign in with your email address (or IMAP username) and your mail password. Velo
does not have separate Velo passwords; if your provider uses two-factor
authentication or OAuth, use an app password.

- **Stay signed in:** keeps you signed in across browser restarts (for the
  operator-configured window, 30 days by default). Leave it unchecked on a
  shared computer to sign out automatically after inactivity (12 hours by
  default).
- **Advanced options (when enabled by your operator):** if your operator allows
  custom servers, opening **Advanced** lets you enter your IMAP and SMTP server
  hosts, ports, and security mode (`TLS` or `STARTTLS`). When you enter an email
  address first, Velo looks up standard SRV records (`RFC 6186`) to prefill
  those fields without overwriting anything you already typed.
- **Separate sending credentials:** if your mail setup uses a different
  username or password for outgoing SMTP than for incoming IMAP, you can enter
  them under **Advanced** at sign-in (when custom servers are enabled) or set
  them afterward in **Settings → Accounts**. Credentials saved in Settings
  follow you to every browser you sign in from. Velo keeps the key for them in a
  `Velo` folder in your mailbox, so please don't delete it. If your account
  can't store it, Settings tells you the credentials apply to this browser only.
  Sign-in checks IMAP only, so an outgoing credential issue never locks you out
  of reading mail.

### First sign-in and syncing

On your first sign-in, Velo fetches the newest 50 Inbox conversations first so
your inbox opens right away, then syncs your remaining folders and older
history in the background (`Syncing <folder>: <done> of <total> messages`
appears while initial sync is running). New mail arrives automatically without
reloading the page.

---

## 2. How Velo differs from Gmail

Velo mirrors Gmail's layout, actions, and keyboard habits, except where standard
IMAP mail servers work differently:

- **Folders, not labels:** On an IMAP server, a message lives in one folder at
  a time (not multiple labels simultaneously). Velo shows your server's folders
  as folders so other mail clients see the exact same structure.
  - Both `v` and `l` open **Move to** to move conversations into a folder.
  - The `label:` search operator searches by folder name.
- **Deleting a folder deletes its mail:** Removing a folder permanently removes
  the folder and its messages on the server. Velo tells you how many messages
  are inside and asks for confirmation first. Folders with subfolders must have
  their subfolders moved or deleted first.
- **Archive and All Mail:** **Archive** moves Inbox messages into your server's
  Archive folder (or `All Mail` on Gmail). **All Mail** shows everything across
  your mailbox except Spam and Trash.
- **Nothing happens while you are away:** Velo only acts while you are signed
  in, so features like snooze, scheduled send, or server-side filtering rules
  are not included.

---

## 3. Reading and managing mail

### Conversations and messages

By default, replies are grouped into **conversations** with messages ordered
oldest to newest. Older read messages collapse into a summary row (or an
`N older messages` divider), while the newest and any unread messages stay open.
Opening a conversation marks it read.

- Use the **from / to / cc / date** disclosure in an expanded message header to
  inspect full addresses and timestamps.
- Use the **more menu** on any individual message to **Reply all**, **Forward**,
  **Delete this message**, **Mark unread** from that point, **Show original**,
  or **Download message** (`.eml`).
- Prefer individual messages? Turn off **Conversation view** in **Settings →
  General**.

### Selecting and acting on mail

You can act on an open conversation, a single message inside a conversation,
the active row, or a multi-row selection:

- **Checkboxes and `x`:** toggle selection on a row and set the range anchor.
- **Shift-click:** click a row (or its checkbox) with `Shift` held to select or
  deselect every row between the anchor and that row on the current page.
- **Select menu (`*` shortcuts):** select **All** (`* a`), **None** (`* n`),
  **Read** (`* r`), **Unread** (`* u`), **Starred** (`* s`), or **Unstarred**
  (`* t`).
- **Hover actions:** hovering over a row reveals quick **Archive**, **Delete**,
  and **Mark as read / unread** buttons.
- **Drag and drop:** drag a conversation row onto any folder in the left
  navigation to move it there.

Available actions:

- **Archive** (`e` or `y`) — removes from Inbox while keeping the mail in
  Archive / All Mail.
- **Delete** (`#`) — moves to Trash.
- **Delete forever / Empty Trash now / Empty Spam now** — permanently removes
  messages from Trash or Spam after confirmation (no Undo).
- **Not spam** (in Spam) — moves a conversation back to Inbox.
- **Star / Unstar** (`s`) — stars the newest message (or clears all stars in the
  conversation when unstarring).
- **Mark as read / unread** (`Shift+i` / `Shift+u`).
- **Move to** (`v` or `l`) — moves to an existing folder or lets you create a
  new folder on the spot.

Every action except permanent deletion (**Delete forever**, **Empty Trash now**,
and **Empty Spam now**) updates the screen immediately and gives you a
**30-second Undo window** (click **Undo** on the toast or press `z`).

### Folders

In the left sidebar under **Folders**, click **`+`** to create a new folder, or
use the folder actions menu to rename or delete folders.

### Remote images, privacy, and attachments

- **Remote images are hidden by default:** Velo does not load external images
  until you choose **Display images below** for that message or **Always display
  images from \<sender\>** for that sender.
- **Image proxy:** when you do display remote images, Velo fetches them through
  the server rather than directly from your browser, so senders cannot see your
  IP address.
- **Quoted text:** quoted reply history is folded behind a toggle (`•••` /
  **Show quoted text**).
- **Inline and attached files:** inline (`cid:`) images appear inside the
  message automatically. Attached images open in an in-page lightbox preview,
  PDFs open in an embedded preview with a download fallback, and all other
  attachment types download directly.

### Printing a single message

Each expanded message header has a **Print** button (enabled once the message
body finishes loading). Printing outputs **only that message** — clean black ink
on white paper, with header fields (`From`, `To`, `Cc`, `Date`, `Subject`), body,
and attachment names/sizes — without navigation, other messages, or reloading
hidden remote images.

> **Tip:** Velo leaves `⌘/Ctrl+P` as your browser's own page-print command, and
> `p` is the shortcut for **Previous message**. Use the **Print** button in the
> message header to print an individual message.

---

## 4. Writing and sending mail

Click **Compose** (or press `c`) to open a docked compose window in the bottom
right, or click **Reply**, **Reply all**, or **Forward** at the bottom of a
conversation to reply inline.

- **Multiple windows and resizing:** you can open multiple compose windows side
  by side, drag to resize them, minimize or expand them to full screen, and click
  **Pop out** on an inline reply to move it into a docked window.
- **Formatting and plain text:** toggle formatting tools (bold, italic,
  underline, font size, text colour, lists, indent, quote, links, clear
  formatting), or switch to **Plain text mode** from the compose more menu.
- **Attachments:** click the attach button, drag and drop files anywhere onto
  the compose window, or paste images directly into the editor (pasted images
  are sent as attachments, not external links).
- **Autocomplete:** recipient fields suggest contacts ranked from your recent
  sent and received correspondence.

### Draft autosave and large attachments

Velo saves drafts to your server's **Drafts** folder 2 seconds after you stop
typing, and whenever you close, minimize, change attachments, or send.

- **Size gate:** if a draft plus its attachments exceeds the autosave threshold
  (1 MiB by default), background autosaves update the message text on the server
  without re-uploading the attachments on every pause, and show a reminder badge
  (`Attachments not yet on the server`). Attachments are bundled into the
  server-side draft as soon as you close, minimize, or send.
- **Edited elsewhere:** if another mail client edits or deletes the same draft
  while you are writing, Velo preserves both copies (`Draft was changed
  elsewhere; a copy was kept`) instead of overwriting someone else's edit.

### Sending and Undo Send

Press **Send** (or `⌘/Ctrl+Enter`). Velo saves the final draft first, then
waits for your **Undo Send** period (5 seconds by default; configurable to 5,
10, 20, or 30 seconds in Settings):

- Click **Undo** on the toast (or press `z`) before the timer expires to cancel
  sending and reopen the draft.
- Once sent, the toast offers **View message**, and Velo files the sent copy in
  **Sent** (unless your mail server already files sent mail automatically).
- If sending fails, nothing you wrote is lost: your message stays in **Drafts**,
  and the toast tells you what went wrong and offers **Open draft** (or **Update
  credentials** if your outgoing login was rejected).

---

## 5. Settings and account maintenance

Open **Settings** from the gear icon in the top bar.

### General tab

- **Sender name:** display name shown in your `From` header (e.g., `Ann Lee`).
- **Signature:** appended below composed messages (after `-- `) and above
  quoted text in replies.
- **Conversation view:** group replies into threads or show individual
  messages.
- **Keyboard shortcuts:** enable or disable single-key shortcuts.
- **Density:** `Default`, `Comfortable`, or `Compact` row spacing.
- **Messages per page:** `25`, `50`, or `100`.
- **Undo Send period:** `5`, `10`, `20`, or `30` seconds.
- **Remote images:** `Ask before showing` (default) or `Always show`.
- **Theme:** `System`, `Light`, or `Dark` (message bodies always render on a
  white paper background for readability).

### Accounts tab

- **Sending login (`Separate sending username` / `Separate sending password`):**
  set outgoing SMTP credentials separately from your IMAP sign-in credentials for
  the current session. When a separate password is saved, Velo hides it behind a
  locked mask (`••••••••`) with **Change**, **Remove** (drops only the
  password), and **Clear sending login** (reverts both fields to your IMAP
  credentials).
- **Sending address:** sets the email address used for `From`, SMTP `MAIL FROM`,
  and `Message-ID` domain when your relay requires a specific verified sender
  address (such as Amazon SES with an IAM access key as the login). Leave blank
  to send from your sign-in username. Unlike the sending login, this setting
  persists across future sign-ins.
- **Sign out everywhere else:** invalidates all other active sessions while
  keeping your current browser signed in.
- **Clear Vélo's copy of my mail:** deletes Velo's local search/cache database
  for your account and re-downloads your mailbox from the mail server. Your
  settings, sending address, and mail on the server are unaffected.
