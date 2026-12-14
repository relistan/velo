// UI strings live in one message catalogue from day one (SPEC.md §15.1). Every
// user-facing string the app shows comes from here, so tests query by the same
// text a screen reader sees and a copy change touches one file.
//
// Server-authored messages (the §14.1 `message` field) are shown verbatim and
// are not repeated here: only client-invented wording lives in this catalogue.
export const strings = {
  appName: "Velo",

  toast: {
    undo: "Undo",
    dismiss: "Dismiss notification",
  },

  actions: {
    failed: "Couldn't complete that action. Please try again.",
    undoFailed: "Couldn't undo that action.",
    archived: "Conversation archived.",
    deleted: "Conversation moved to Trash.",
    deletedForever: "Message deleted forever.",
    emptied: "Emptied.",
    reportedSpam: "Conversation marked as spam.",
    notSpam: "Conversation moved to Inbox.",
    starred: "Conversation starred.",
    unstarred: "Conversation unstarred.",
    markedRead: "Marked as read.",
    markedUnread: "Marked as unread.",
    moved: "Conversation moved.",
    // Toolbar / conversation labels.
    archive: "Archive",
    delete: "Delete",
    deleteForever: "Delete forever",
    markRead: "Mark as read",
    markUnread: "Mark as unread",
    star: "Star",
    unstar: "Unstar",
    reportSpamLabel: "Report spam",
    notSpamLabel: "Not spam",
    moveTo: "Move to",
    emptyTrash: "Empty Trash now",
    emptySpam: "Empty Spam now",
    confirmDelete: "This cannot be undone. Delete permanently?",
    toolbarLabel: "Conversation actions",
  },

  shell: {
    menuButton: "Main menu",
    navLabel: "Mailbox navigation",
    listLabel: "Messages",
    loading: "Loading…",
    empty: "Nothing here.",
    retry: "Try again",
    prevPage: "Previous page",
    nextPage: "Next page",
    of: "of",
    rangeDash: "–",
    me: "me",
    attachmentLabel: "Has attachment",
    unreadLabel: "Unread",
    folderMarker: "In folder",
    views: {
      inbox: "Inbox",
      starred: "Starred",
      sent: "Sent",
      drafts: "Drafts",
      all: "All Mail",
      spam: "Spam",
      trash: "Trash",
    },
    foldersHeading: "Folders",
    syncingProgress: "Syncing mail… {done} of {total}",
  },

  conversation: {
    back: "Back",
    olderMessages: "older messages",
    oneOlderMessage: "older message",
    from: "From",
    to: "To",
    cc: "Cc",
    replyTo: "Reply-To",
    date: "Date",
    noSubject: "(no subject)",
    loading: "Loading conversation…",
    error: "Couldn't load this conversation.",
    empty: "This conversation is empty.",
    folderMarker: "In folder",
  },

  message: {
    iframeTitle: "Message body",
    imagesHidden: "Images in this message are hidden.",
    displayImages: "Display images below",
    alwaysFrom: "Always display images from",
    showImagesError: "Couldn't load this message.",
    attachmentsHeading: "Attachments",
    openImage: "Preview image",
    downloadAttachment: "Download",
    showOriginal: "Show original",
    downloadMessage: "Download message",
    closeLightbox: "Close preview",
    lightboxLabel: "Image preview",
  },

  signIn: {
    title: "Sign in to Velo",
    usernameLabel: "Email address",
    passwordLabel: "Password",
    rememberLabel: "Stay signed in",
    submit: "Sign in",
    submitting: "Signing in…",
    advancedSummary: "Advanced",
    advancedHint: "If your mail server isn't found automatically, enter its details.",

    imapHostLabel: "IMAP server",
    imapPortLabel: "IMAP port",
    imapSecurityLabel: "IMAP security",
    smtpHostLabel: "SMTP server",
    smtpPortLabel: "SMTP port",
    smtpSecurityLabel: "SMTP security",
    smtpPasswordLabel: "Separate sending password",
    smtpPasswordHint: "Leave blank to use your IMAP password for sending.",

    securityTLS: "TLS",
    securityStartTLS: "STARTTLS",

    // The one client-invented message: shown only when the request never
    // reached Velo, so no server wrote a §14.1 message for it (plan-review 4).
    unreachable: "Can't reach Velo. Check your connection and try again.",

    // Validation before any request is sent.
    missingUsername: "Enter your email address.",
    missingPassword: "Enter your password.",

    // Fieldset grouping names.
    imapGroup: "Incoming mail (IMAP)",
    smtpGroup: "Outgoing mail (SMTP)",
  },
} as const;
