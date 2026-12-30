package imapctest

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/testsupport"
)

// MailboxServer is the surface RunMailboxContract drives (TESTING.md §5.3). It
// extends the auth ContractServer with the mailbox operations a shared model
// needs, and it carries its own Opener because ContractServer.Factory (Dial→Conn)
// cannot yield a Session. The fake implements it directly; the integration
// harness wraps the go-imap memory server.
type MailboxServer interface {
	ContractServer
	// Opener opens an unauthenticated Session for the contract.
	Opener() imapc.Opener
	// SeedFolder creates a folder with attributes and returns its UIDVALIDITY.
	SeedFolder(name string, attrs ...string) uint32
	// Append stores raw in folder and returns its new UID.
	Append(folder string, raw []byte, flags ...string) imapc.UID
	// SecondClient opens an independent, logged-in connection, same mailbox.
	SecondClient() (imapc.Session, error)
}

// contractCaps describes what a server can prove, so capability-gated rows skip
// intentionally instead of failing (plan §3). The memory server advertises no
// MODSEQ/CONDSTORE and cannot set special-use attributes; those rows are
// fake-only here and run against Dovecot in the interop tier (036).
type ContractCaps struct {
	// MODSEQ reports whether CHANGEDSINCE/MODSEQ assertions can run.
	MODSEQ bool
	// SpecialUse reports whether LIST special-use attributes can be asserted.
	SpecialUse bool
	// Move reports whether the native MOVE path is available. When false the
	// UIDPLUS COPY+STORE+EXPUNGE fallback is exercised instead.
	Move bool
}

// contractCaps is satisfied by servers that report their capabilities.
type capabilityReporter interface {
	ContractCaps() ContractCaps
}

// contractCapsFor defaults to the advertised imapc capabilities when the server
// does not implement capabilityReporter.
func contractCapsFor(srv MailboxServer) ContractCaps {
	if r, ok := srv.(capabilityReporter); ok {
		return r.ContractCaps()
	}

	caps := srv.Capabilities()

	return ContractCaps{MODSEQ: caps.Condstore, SpecialUse: caps.SpecialUse, Move: caps.Move}
}

// RunMailboxContract is the shared behavioural suite for the IMAP mailbox
// boundary (TESTING.md §5.3): folders, UIDs, flags, MODSEQ, scripted refusals,
// disconnects, both move paths, UID EXPUNGE exactness and the second-client
// IDLE view. It runs against FakeMailServer in the unit tier and the go-imap
// memory server in test/integration; capability-gated rows skip where the
// server cannot prove them.
func RunMailboxContract(t *testing.T, newServer func(*testing.T) MailboxServer) {
	t.Helper()

	const folder = "INBOX"
	const archive = "Archive"

	// open returns a logged-in session for srv.
	open := func(t *testing.T, srv MailboxServer) imapc.Session {
		t.Helper()

		sess, err := srv.Opener().Open(context.Background(), srv.Endpoint())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		user, pass := srv.Credentials()
		if err := sess.Login(context.Background(), user, pass); err != nil {
			t.Fatalf("Login: %v", err)
		}

		t.Cleanup(func() { _ = sess.Close() })

		return sess
	}

	t.Run("list reports folders with delimiter and attributes", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		srv.SeedFolder(archive, "\\Archive")
		sess := open(t, srv)

		folders, err := sess.List(context.Background(), &imapc.ListOptions{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}

		if !hasFolder(folders, folder) || !hasFolder(folders, archive) {
			t.Fatalf("List = %+v, want %q and %q", folders, folder, archive)
		}

		for _, f := range folders {
			if f.Delimiter == 0 {
				t.Fatalf("folder %q has no delimiter", f.Name)
			}
		}

		if contractCapsFor(srv).SpecialUse {
			if !folderHasAttr(folders, archive, "\\Archive") {
				t.Fatalf("folder %q missing \\Archive attribute: %+v", archive, folders)
			}
		}
	})

	t.Run("select reports uidvalidity, uidnext and exists", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		srv.Append(folder, testMessage("<m1@test>", "first"))
		sess := open(t, srv)

		data, err := sess.Select(context.Background(), folder, nil)
		if err != nil {
			t.Fatalf("Select: %v", err)
		}

		if data.UIDValidity == 0 {
			t.Fatalf("UIDValidity = 0, want non-zero")
		}

		if data.NumMessages != 1 {
			t.Fatalf("NumMessages = %d, want 1", data.NumMessages)
		}

		if data.UIDNext < 2 {
			t.Fatalf("UIDNext = %d, want >= 2 after one append", data.UIDNext)
		}
	})

	t.Run("status reports counts without selecting", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		srv.Append(folder, testMessage("<st1@test>", "one"))
		srv.Append(folder, testMessage("<st2@test>", "two"), "\\Seen")
		sess := open(t, srv)

		data, err := sess.Status(context.Background(), folder)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}

		if data.NumMessages == nil || *data.NumMessages != 2 {
			t.Fatalf("NumMessages = %v, want 2", data.NumMessages)
		}

		if data.NumUnseen == nil || *data.NumUnseen != 1 {
			t.Fatalf("NumUnseen = %v, want 1", data.NumUnseen)
		}

		if data.UIDValidity == 0 {
			t.Fatalf("UIDValidity = 0, want non-zero")
		}
	})

	t.Run("uidvalidity changes when a folder is deleted and recreated", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		first := srv.SeedFolder("Temp")
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), "Temp", nil); err != nil {
			t.Fatalf("Select(Temp): %v", err)
		}

		// Delete and recreate via the server's seeding surface; the fake exposes
		// DeleteFolder, the memory server wrapper does the equivalent.
		if del, ok := srv.(interface{ DeleteFolder(string) }); ok {
			del.DeleteFolder("Temp")
		} else {
			t.Skip("server has no DeleteFolder; UIDVALIDITY-bump row is fake-only here")
		}

		second := srv.SeedFolder("Temp")
		if second == first {
			t.Fatalf("UIDVALIDITY unchanged after delete+recreate: %d == %d", second, first)
		}

		data, err := sess.Select(context.Background(), "Temp", nil)
		if err != nil {
			t.Fatalf("Select(Temp) after recreate: %v", err)
		}

		if data.UIDValidity != second {
			t.Fatalf("Select UIDValidity = %d, want %d", data.UIDValidity, second)
		}
	})

	t.Run("fetch returns headers, flags and modseq", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		uid := srv.Append(folder, testMessage("<m2@test>", "hello body"), "\\Seen")
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{
			Flags:         true,
			Envelope:      true,
			InternalDate:  true,
			Size:          true,
			BodyStructure: true,
			ModSeq:        contractCapsFor(srv).MODSEQ,
		})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("Fetch = %d messages, want 1", len(msgs))
		}

		msg := msgs[0]
		if msg.UID != uid {
			t.Fatalf("UID = %d, want %d", msg.UID, uid)
		}

		if msg.Envelope == nil || msg.Envelope.Subject != "hello body" {
			t.Fatalf("envelope = %+v, want subject %q", msg.Envelope, "hello body")
		}

		if !hasFlag(msg.Flags, imapc.FlagSeen) {
			t.Fatalf("flags = %v, want \\Seen", msg.Flags)
		}

		if msg.Size == 0 {
			t.Fatalf("Size = 0, want non-zero")
		}

		if msg.Body == nil || msg.Body.MediaType == "" {
			t.Fatalf("body structure = %+v, want a media type", msg.Body)
		}

		if contractCapsFor(srv).MODSEQ && msg.ModSeq == 0 {
			t.Fatalf("ModSeq = 0, want non-zero")
		}
	})

	t.Run("fetch part returns exactly that part", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		raw := []byte("From: Sender <[REDACTED_EMAIL]>\r\n" +
			"To: Reader <[REDACTED_EMAIL]>\r\n" +
			"Subject: two parts\r\n" +
			"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
			"Message-ID: <part@test>\r\n" +
			"MIME-Version: 1.0\r\n" +
			"Content-Type: multipart/mixed; boundary=B\r\n" +
			"\r\n" +
			"--B\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n" +
			"\r\n" +
			"body text\r\n" +
			"--B\r\n" +
			"Content-Type: application/octet-stream; name=\"a.bin\"\r\n" +
			"Content-Disposition: attachment; filename=\"a.bin\"\r\n" +
			"Content-Transfer-Encoding: base64\r\n" +
			"\r\n" +
			"aGVsbG8=\r\n" +
			"--B--\r\n")
		uid := srv.Append(folder, raw)
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Part: []int{2}})
		if err != nil {
			t.Fatalf("Fetch(part): %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("Fetch(part) = %d messages, want 1", len(msgs))
		}

		if !bytes.Contains(msgs[0].PartMIME, []byte("Content-Disposition: attachment")) {
			t.Fatalf("part MIME = %q, want the attachment entity", msgs[0].PartMIME)
		}

		if string(msgs[0].PartBytes) != "hello" {
			t.Fatalf("part bytes = %q, want decoded hello", msgs[0].PartBytes)
		}

		head, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Header: true})
		if err != nil || len(head) != 1 || !bytes.Contains(head[0].HeaderBytes, []byte("Subject: two parts")) {
			t.Fatalf("Fetch(header) = %v / %v, want the header block", err, head)
		}
	})

	t.Run("fetch prefix returns the start of an encoded part without marking it read", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		nested := srv.Append(folder, []byte("Subject: nested\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: multipart/mixed; boundary=M\r\n\r\n"+
			"--M\r\n"+
			"Content-Type: multipart/alternative; boundary=A\r\n\r\n"+
			"--A\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\n"+
			"Content-Transfer-Encoding: quoted-printable\r\n\r\n"+
			"caf=C3=A9 and more text\r\n"+
			"--A\r\n"+
			"Content-Type: text/html\r\n\r\n"+
			"<p>cafe</p>\r\n"+
			"--A--\r\n"+
			"--M--\r\n"))
		single := srv.Append(folder, []byte("Subject: single\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\n"+
			"Content-Transfer-Encoding: base64\r\n\r\n"+
			"aGVsbG8gd29ybGQ=\r\n"))
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		for _, tc := range []struct {
			uid            imapc.UID
			path           []int
			limit          int64
			want, encoding string
		}{
			{nested, []int{1, 1}, 9, "caf=C3=A9", "quoted-printable"},
			{single, []int{1}, 8, "aGVsbG8g", "base64"},
			{single, []int{1}, 4096, "aGVsbG8gd29ybGQ=", "base64"},
		} {
			msgs, err := sess.Fetch(context.Background(), imapc.UIDs(tc.uid),
				&imapc.FetchOptions{BodyStructure: true, PrefixPart: tc.path, PrefixBytes: tc.limit})
			if err != nil || len(msgs) != 1 {
				t.Fatalf("Fetch(prefix %v) = %d messages, %v", tc.path, len(msgs), err)
			}

			if got := strings.TrimRight(string(msgs[0].Prefix), "\r\n"); got != tc.want {
				t.Fatalf("prefix %v<0.%d> = %q, want %q", tc.path, tc.limit, got, tc.want)
			}

			var encoding string

			for _, p := range msgs[0].Body.Parts {
				if slices.Equal(p.Path, tc.path) {
					encoding = p.Encoding
				}
			}

			if !strings.EqualFold(encoding, tc.encoding) {
				t.Fatalf("part %v encoding = %q, want %q", tc.path, encoding, tc.encoding)
			}
		}

		if flags := fetchFlags(t, sess, single); hasFlag(flags, imapc.FlagSeen) {
			t.Fatalf("flags after a prefix fetch = %v, want unread", flags)
		}
	})

	t.Run("fetch body returns raw bytes", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		raw := testMessage("<m3@test>", "the raw body")
		uid := srv.Append(folder, raw)
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Body: true})
		if err != nil {
			t.Fatalf("Fetch(body): %v", err)
		}

		if len(msgs) != 1 || !bytes.Contains(msgs[0].BodyBytes, []byte("the raw body")) {
			t.Fatalf("body bytes = %q, want to contain %q", bodyOf(msgs), "the raw body")
		}
	})

	t.Run("fetch returns the references header", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		raw := []byte("From: Sender <[REDACTED_EMAIL]>\r\n" +
			"To: Reader <[REDACTED_EMAIL]>\r\n" +
			"Subject: Re: thread\r\n" +
			"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
			"Message-ID: <reply@test>\r\n" +
			"In-Reply-To: <root@test>\r\n" +
			"References: <root@test>\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n" +
			"\r\n" +
			"reply body\r\n")
		uid := srv.Append(folder, raw)
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{References: true})
		if err != nil {
			t.Fatalf("Fetch(references): %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("Fetch(references) = %d messages, want 1", len(msgs))
		}

		if !containsReference(msgs[0].References, "root@test") {
			t.Fatalf("references = %v, want to contain root@test", msgs[0].References)
		}
	})

	t.Run("fetch tolerates an absent references header", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		uid := srv.Append(folder, testMessage("<noref@test>", "no references"))
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{References: true})
		if err != nil {
			t.Fatalf("Fetch(references absent): %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("Fetch = %d messages, want 1", len(msgs))
		}

		if len(msgs[0].References) != 0 {
			t.Fatalf("references = %v, want none", msgs[0].References)
		}
	})

	t.Run("store sets and removes flags", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		uid := srv.Append(folder, testMessage("<m4@test>", "body"))
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		if err := sess.Store(context.Background(), imapc.UIDs(uid), imapc.FlagOpAdd, []imapc.Flag{imapc.FlagFlagged}); err != nil {
			t.Fatalf("Store add: %v", err)
		}

		if flags := fetchFlags(t, sess, uid); !hasFlag(flags, imapc.FlagFlagged) {
			t.Fatalf("flags after add = %v, want \\Flagged", flags)
		}

		if err := sess.Store(context.Background(), imapc.UIDs(uid), imapc.FlagOpDel, []imapc.Flag{imapc.FlagFlagged}); err != nil {
			t.Fatalf("Store del: %v", err)
		}

		if flags := fetchFlags(t, sess, uid); hasFlag(flags, imapc.FlagFlagged) {
			t.Fatalf("flags after del = %v, want no \\Flagged", flags)
		}
	})

	t.Run("move leaves unrelated deleted mail untouched", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		srv.SeedFolder(archive)

		moveUID := srv.Append(folder, testMessage("<move@test>", "move me"))
		deletedUID := srv.Append(folder, testMessage("<stay@test>", "leave me"), "\\Deleted")
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		result, err := sess.Move(context.Background(), imapc.UIDs(moveUID), archive)
		if err != nil {
			t.Fatalf("Move: %v", err)
		}

		if contractCapsFor(srv).Move && result.DestUIDs.IsEmpty() {
			t.Fatalf("Move COPYUID mapping empty, want a destination UID")
		}

		// The moved message left INBOX; the unrelated \Deleted one stayed.
		remaining, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}

		if containsUID(remaining, moveUID) {
			t.Fatalf("moved UID %d still in INBOX", moveUID)
		}

		if !containsUID(remaining, deletedUID) {
			t.Fatalf("unrelated \\Deleted UID %d was moved or expunged", deletedUID)
		}

		// The moved message is in Archive.
		if _, err := sess.Select(context.Background(), archive, nil); err != nil {
			t.Fatalf("Select(Archive): %v", err)
		}

		archived, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
		if err != nil {
			t.Fatalf("Search(Archive): %v", err)
		}

		if archived.IsEmpty() {
			t.Fatalf("Archive is empty after move")
		}
	})

	t.Run("uid expunge affects exactly the given uids", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)

		first := srv.Append(folder, testMessage("<e1@test>", "one"), "\\Deleted")
		second := srv.Append(folder, testMessage("<e2@test>", "two"), "\\Deleted")
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		if err := sess.Expunge(context.Background(), imapc.UIDs(first)); err != nil {
			t.Fatalf("Expunge(first): %v", err)
		}

		remaining, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}

		if containsUID(remaining, first) {
			t.Fatalf("UID %d should have been expunged", first)
		}

		if !containsUID(remaining, second) {
			t.Fatalf("unrelated \\Deleted UID %d was expunged", second)
		}
	})

	t.Run("search finds messages by flag", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)

		seen := srv.Append(folder, testMessage("<s1@test>", "seen"), "\\Seen")
		unseen := srv.Append(folder, testMessage("<s2@test>", "unseen"))
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		found, err := sess.Search(context.Background(), &imapc.SearchCriteria{Flags: []imapc.Flag{imapc.FlagSeen}})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}

		if !containsUID(found, seen) || containsUID(found, unseen) {
			t.Fatalf("Search(\\Seen) = %v, want only %d", found, seen)
		}
	})

	t.Run("search distinguishes TEXT from BODY", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)

		// subjectword appears in the Subject header and in the body; bodyword
		// appears only in the body. TEXT covers header and body, BODY only body
		// (RFC 3501) — 029's server pass relies on this to find text a cached
		// header cannot prove (029 plan §3).
		both := srv.Append(folder, []byte("From: Sender <[REDACTED_EMAIL]>\r\n"+
			"Subject: subjectword\r\n"+
			"Message-ID: <t1@test>\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\n"+
			"\r\n"+
			"bodyword here\r\n"))
		headerOnly := srv.Append(folder, []byte("From: Sender <[REDACTED_EMAIL]>\r\n"+
			"Subject: subjectword\r\n"+
			"Message-ID: <t2@test>\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\n"+
			"\r\n"+
			"nothing else\r\n"))

		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		tByText, err := sess.Search(context.Background(), &imapc.SearchCriteria{Text: []string{"subjectword"}})
		if err != nil {
			t.Fatalf("Search(TEXT): %v", err)
		}

		if !containsUID(tByText, both) || !containsUID(tByText, headerOnly) {
			t.Fatalf("Search(TEXT subjectword) = %v, want both %d and %d", tByText, both, headerOnly)
		}

		byBody, err := sess.Search(context.Background(), &imapc.SearchCriteria{Body: []string{"bodyword"}})
		if err != nil {
			t.Fatalf("Search(BODY): %v", err)
		}

		if !containsUID(byBody, both) || containsUID(byBody, headerOnly) {
			t.Fatalf("Search(BODY bodyword) = %v, want only %d", byBody, both)
		}

		// A TEXT value present nowhere matches nothing, so a text pass against a
		// fake that ignored TEXT would fail this row rather than 'match everything'.
		none, err := sess.Search(context.Background(), &imapc.SearchCriteria{Text: []string{"absentword"}})
		if err != nil {
			t.Fatalf("Search(TEXT absent): %v", err)
		}

		if !none.IsEmpty() {
			t.Fatalf("Search(TEXT absentword) = %v, want empty", none)
		}
	})

	t.Run("append returns a uid", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		sess := open(t, srv)

		result, err := sess.Append(context.Background(), folder, testMessage("<a1@test>", "appended"), nil, time.Time{})
		if err != nil {
			t.Fatalf("Append: %v", err)
		}

		if result.UID == 0 {
			t.Fatalf("Append UID = 0, want non-zero")
		}
	})

	t.Run("scripted NO becomes ErrServerRefused", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)

		scripted, ok := srv.(interface{ ScriptServerRefused() })
		if !ok {
			t.Skip("server has no scripted refusal; only the fake supports it")
		}

		scripted.ScriptServerRefused()
		sess := open(t, srv)

		_, err := sess.Select(context.Background(), folder, nil)
		if !errors.Is(err, imapc.ErrServerRefused) {
			t.Fatalf("Select after scripted NO = %v, want ErrServerRefused", err)
		}
	})

	t.Run("mid-command disconnect is a transport error", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)

		scripted, ok := srv.(interface{ ScriptDisconnect() })
		if !ok {
			t.Skip("server has no scripted disconnect; only the fake supports it")
		}

		scripted.ScriptDisconnect()
		sess := open(t, srv)

		_, err := sess.List(context.Background(), &imapc.ListOptions{})
		if err == nil {
			t.Fatalf("List after scripted disconnect = nil, want a transport error")
		}

		if errors.Is(err, imapc.ErrServerRefused) {
			t.Fatalf("disconnect mapped to ErrServerRefused, want the transport error unchanged")
		}
	})

	t.Run("idle reports a message appended by another client", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder(folder)
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		updates := make(chan imapc.Update, 8)
		handle, err := sess.Idle(context.Background(), func(u imapc.Update) {
			if u.Kind != imapc.UpdateExists {
				return
			}

			select {
			case updates <- u:
			default:
			}
		})
		if err != nil {
			t.Fatalf("Idle: %v", err)
		}

		t.Cleanup(func() { _ = handle.Stop() })

		second, err := srv.SecondClient()
		if err != nil {
			t.Fatalf("SecondClient: %v", err)
		}

		t.Cleanup(func() { _ = second.Close() })

		if _, err := second.Append(context.Background(), folder, testMessage("<idle@test>", "pushed"), nil, time.Time{}); err != nil {
			t.Fatalf("second Append: %v", err)
		}

		// Never sleep to observe the update: wait on the channel the handler
		// feeds (plan §3).
		_ = testsupport.Await(t, updates, testsupport.DefaultTimeout)
	})

	t.Run("changedsince returns exactly the changed flags", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		if !contractCapsFor(srv).MODSEQ {
			t.Skip("server does not support CONDSTORE/MODSEQ; row is interop-only (036)")
		}

		srv.SeedFolder(folder)
		stable := srv.Append(folder, testMessage("<c1@test>", "stable"))
		changed := srv.Append(folder, testMessage("<c2@test>", "changed"))
		sess := open(t, srv)

		if _, err := sess.Select(context.Background(), folder, nil); err != nil {
			t.Fatalf("Select: %v", err)
		}

		// Record the current modseq, then change only one message.
		base, err := sess.Fetch(context.Background(), imapc.UIDs(stable, changed), &imapc.FetchOptions{ModSeq: true})
		if err != nil {
			t.Fatalf("Fetch(modseq): %v", err)
		}

		var since uint64
		for _, m := range base {
			if m.ModSeq > since {
				since = m.ModSeq
			}
		}

		if err := sess.Store(context.Background(), imapc.UIDs(changed), imapc.FlagOpAdd, []imapc.Flag{imapc.FlagFlagged}); err != nil {
			t.Fatalf("Store: %v", err)
		}

		delta, err := sess.Fetch(context.Background(), imapc.RangeUIDs(1, 0), &imapc.FetchOptions{ModSeq: true, Flags: true, ChangedSince: since})
		if err != nil {
			t.Fatalf("Fetch(CHANGEDSINCE): %v", err)
		}

		if len(delta) != 1 || delta[0].UID != changed {
			t.Fatalf("CHANGEDSINCE = %+v, want exactly UID %d", delta, changed)
		}
	})

	t.Run("create then list shows the new mailbox", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := open(t, srv)

		if err := sess.Create(context.Background(), "Projects", nil); err != nil {
			t.Fatalf("Create: %v", err)
		}

		folders, err := sess.List(context.Background(), &imapc.ListOptions{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}

		if !hasFolder(folders, "Projects") {
			t.Fatalf("Projects missing after CREATE: %+v", folders)
		}
	})

	t.Run("duplicate create is ErrFolderExists", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder("Projects")
		sess := open(t, srv)

		err := sess.Create(context.Background(), "Projects", nil)
		if !errors.Is(err, imapc.ErrFolderExists) {
			t.Fatalf("Create(duplicate) = %v, want ErrFolderExists", err)
		}
	})

	t.Run("rename succeeds and moves the name", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder("Old")
		sess := open(t, srv)

		if err := sess.Rename(context.Background(), "Old", "New"); err != nil {
			t.Fatalf("Rename: %v", err)
		}

		folders, err := sess.List(context.Background(), &imapc.ListOptions{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}

		if hasFolder(folders, "Old") {
			t.Fatalf("Old still listed after RENAME: %+v", folders)
		}

		if !hasFolder(folders, "New") {
			t.Fatalf("New missing after RENAME: %+v", folders)
		}
	})

	t.Run("rename of a missing source is ErrFolderNotFound", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := open(t, srv)

		err := sess.Rename(context.Background(), "Ghost", "Other")
		if !errors.Is(err, imapc.ErrFolderNotFound) {
			t.Fatalf("Rename(missing) = %v, want ErrFolderNotFound", err)
		}
	})

	t.Run("delete removes the mailbox", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		srv.SeedFolder("Gone")
		sess := open(t, srv)

		if err := sess.Delete(context.Background(), "Gone"); err != nil {
			t.Fatalf("Delete: %v", err)
		}

		folders, err := sess.List(context.Background(), &imapc.ListOptions{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}

		if hasFolder(folders, "Gone") {
			t.Fatalf("Gone still listed after DELETE: %+v", folders)
		}
	})

	t.Run("delete of a missing mailbox is ErrFolderNotFound", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := open(t, srv)

		err := sess.Delete(context.Background(), "Ghost")
		if !errors.Is(err, imapc.ErrFolderNotFound) {
			t.Fatalf("Delete(missing) = %v, want ErrFolderNotFound", err)
		}
	})

	t.Run("noop succeeds", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := open(t, srv)

		if err := sess.Noop(context.Background()); err != nil {
			t.Fatalf("Noop: %v", err)
		}
	})
}

// hasFolder reports whether folders contains name.
func hasFolder(folders []imapc.Folder, name string) bool {
	for _, f := range folders {
		if f.Name == name {
			return true
		}
	}

	return false
}

// folderHasAttr reports whether folders contains name with attr.
func folderHasAttr(folders []imapc.Folder, name, attr string) bool {
	for _, f := range folders {
		if f.Name == name && f.HasAttribute(attr) {
			return true
		}
	}

	return false
}

// hasFlag reports whether flags contains want (case-insensitive).
func hasFlag(flags []imapc.Flag, want imapc.Flag) bool {
	for _, f := range flags {
		if equalFold(string(f), string(want)) {
			return true
		}
	}

	return false
}

// equalFold is a small case-insensitive compare.
func equalFold(a, b string) bool {
	return bytes.EqualFold([]byte(a), []byte(b))
}

// containsUID reports whether set contains uid.
func containsUID(set imapc.UIDSet, uid imapc.UID) bool { return set.Contains(uid) }

// containsReference reports whether any raw References value contains id.
func containsReference(values []string, id string) bool {
	for _, v := range values {
		if strings.Contains(v, id) {
			return true
		}
	}

	return false
}

// fetchFlags fetches one message's flags.
func fetchFlags(t *testing.T, sess imapc.Session, uid imapc.UID) []imapc.Flag {
	t.Helper()

	msgs, err := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Flags: true})
	if err != nil {
		t.Fatalf("Fetch(flags): %v", err)
	}

	if len(msgs) != 1 {
		t.Fatalf("Fetch(flags) = %d messages, want 1", len(msgs))
	}

	return msgs[0].Flags
}

// bodyOf returns the first message's body bytes for a failure message.
func bodyOf(msgs []imapc.Message) []byte {
	if len(msgs) == 0 {
		return nil
	}

	return msgs[0].BodyBytes
}

// testMessage builds a small RFC 5322 message with threading headers.
func testMessage(messageID, subject string) []byte {
	return []byte("From: Sender <sender@example.test>\r\n" +
		"To: Reader <reader@example.test>\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: " + messageID + "\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Body of " + subject + "\r\n")
}
