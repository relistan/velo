// Command e2eseed seeds one e2e account with fixture mail (TESTING §2.4,
// SPEC §19). It signs in with an independent go-imap client — never Velo's
// imapc — appends into named folders, and prints one JSON line describing what
// it seeded. The Playwright harness runs it once per test before the SPA
// signs in, so the browser only ever sees server-held mail.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"velo/internal/render/rendertest"
)

// seedRequest is the e2e harness's standard fixture: one inbox conversation, a
// sent reply, a draft, and hostile mail in a dedicated folder. The subject
// strings are the UI's handles, never fixed UIDs.
type seedRequest struct {
	Host     string
	Port     int
	CAFile   string
	Username string
	Password string
	Inbox    string
	Sent     string
	Drafts   string
	Hostile  string
	Bulk     string
}

// seedResult is the one JSON line the harness reads back.
type seedResult struct {
	Username string         `json:"username"`
	Inbox    []seededFolder `json:"inbox"`
	Sent     []seededFolder `json:"sent"`
	Drafts   []seededFolder `json:"drafts"`
	Hostile  []seededFolder `json:"hostile"`
	Bulk     []seededFolder `json:"bulk"`
}

// seededFolder names one folder and the subjects it received.
type seededFolder struct {
	Folder   string   `json:"folder"`
	Subjects []string `json:"subjects"`
}

func main() {
	req := seedRequest{}

	flag.StringVar(&req.Host, "host", "localhost", "IMAP host")
	flag.IntVar(&req.Port, "port", 1993, "IMAP implicit-TLS port")
	flag.StringVar(&req.CAFile, "ca", "", "harness CA file")
	flag.StringVar(&req.Username, "username", "", "account username")
	flag.StringVar(&req.Password, "password", "canary-password", "account password")
	flag.StringVar(&req.Inbox, "inbox", "INBOX", "inbox folder")
	flag.StringVar(&req.Sent, "sent", "Sent", "sent folder")
	flag.StringVar(&req.Drafts, "drafts", "Drafts", "drafts folder")
	flag.StringVar(&req.Hostile, "hostile", "Hostile", "hostile-mail folder")
	flag.StringVar(&req.Bulk, "bulk", "Bulk", "multi-page folder")
	flag.Parse()

	if req.Username == "" {
		fmt.Fprintln(os.Stderr, "e2eseed: -username is required")
		os.Exit(2)
	}

	if err := run(req); err != nil {
		fmt.Fprintln(os.Stderr, "e2eseed:", err)
		os.Exit(1)
	}
}

// run seeds one account and prints its result as JSON.
func run(req seedRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second) //nolint:forbidigo // the seeder is a bounded command, not a test
	defer cancel()

	now := time.Now() //nolint:forbidigo // the seeder is a bounded command, not a test

	client, err := dial(ctx, req)
	if err != nil {
		return err
	}

	defer func() { _ = client.Close() }()

	if err := client.Login(req.Username, req.Password).Wait(); err != nil {
		return fmt.Errorf("login: %w", err)
	}

	defer func() { _ = client.Logout().Wait() }()

	// Create the folders the SPA navigates to. An already-existing folder is
	// fine, so a re-seed into a reused account is idempotent.
	for _, name := range []string{req.Sent, req.Drafts, req.Hostile, req.Bulk, "Archive", "Trash", "Junk"} {
		if err := ensureFolder(client, name); err != nil {
			return err
		}
	}

	// Empty the fixture folders first so a re-seed into a reused account is
	// deterministic: the e2e suite asserts relationships, and leftover flags or
	// messages from an earlier run would make a star/delete journey flaky. The
	// hostile and draft folders are cleared too, so their contents are exactly
	// what this run appends.
	for _, name := range []string{req.Inbox, req.Sent, req.Drafts, req.Hostile, req.Bulk, "Archive", "Trash", "Junk"} {
		if err := emptyFolder(client, name); err != nil {
			return err
		}
	}

	result := seedResult{Username: req.Username}

	inbox := []string{"Welcome to Velo", "Project kickoff", "Lunch on Friday"}
	// Appended oldest first, so UIDs ascend with date as delivered mail does. Sync
	// ingests the highest UID first, which keeps the newest message on the first
	// row even when the SPA reads the list mid-sync.
	for i, subject := range slices.Backward(inbox) {
		// The first welcome message carries quoted history and a PDF, so the e2e
		// browser tier can exercise quote folding and the PDF preview (038).
		var raw []byte
		if i == 0 {
			raw = quotedPDFMessage(subject, fmt.Sprintf("<welcome-%d@velo.invalid>", i+1), now.Add(-time.Duration(i)*time.Hour))
		} else {
			raw = fixtureMessage(subject, fmt.Sprintf("<fixture-%d@velo.invalid>", i+1), "[REDACTED_EMAIL]",
				"Hi there,\r\n\r\nThis is "+subject+".\r\n\r\n— Ann\r\n", now.Add(-time.Duration(i)*time.Hour))
		}

		if err := appendMessage(ctx, client, req.Inbox, raw, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}
	}

	result.Inbox = []seededFolder{{Folder: req.Inbox, Subjects: inbox}}

	sent := []string{"Re: Welcome to Velo"}
	for i, subject := range sent {
		raw := fixtureMessage(subject, fmt.Sprintf("<sent-%d@e2e.test>", i+1), "me@example.test",
			"Thanks, Ann.\r\n\r\n— Me\r\n", now.Add(-30*time.Minute))
		if err := appendMessage(ctx, client, req.Sent, raw, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}
	}

	result.Sent = []seededFolder{{Folder: req.Sent, Subjects: sent}}

	draft := "Draft to finish"
	rawDraft := fixtureMessage(draft, "<draft-1@e2e.test>", "me@example.test", "Draft body\r\n", now)
	if err := appendMessage(ctx, client, req.Drafts, rawDraft, []imap.Flag{imap.FlagDraft, imap.FlagSeen}); err != nil {
		return err
	}

	result.Drafts = []seededFolder{{Folder: req.Drafts, Subjects: []string{draft}}}

	bulkSubjects := make([]string, 0, 30)
	for i := 1; i <= 30; i++ {
		subject := fmt.Sprintf("Bulk message %02d", i)
		raw := fixtureMessage(subject, fmt.Sprintf("<bulk-%d@interop.test>", i), "[REDACTED_EMAIL]",
			"Bulk body "+subject+".\r\n", now.Add(-time.Duration(i)*time.Minute))
		if err := appendMessage(ctx, client, req.Bulk, raw, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}

		bulkSubjects = append(bulkSubjects, subject)
	}

	result.Bulk = []seededFolder{{Folder: req.Bulk, Subjects: bulkSubjects}}

	cases, err := rendertest.MailCases()
	if err != nil {
		return fmt.Errorf("load hostile corpus: %w", err)
	}

	hostileSubjects := make([]string, 0, len(cases))
	for _, c := range cases {
		subject := "Hostile: " + c.Name
		raw := wrapHostile(subject, c.Raw, now.Add(time.Duration(len(hostileSubjects))*time.Minute))
		if err := appendMessage(ctx, client, req.Hostile, raw, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}

		hostileSubjects = append(hostileSubjects, subject)
	}

	result.Hostile = []seededFolder{{Folder: req.Hostile, Subjects: hostileSubjects}}

	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)

	return encoder.Encode(result)
}

// dial opens one implicit-TLS session that trusts the harness CA.
func dial(_ context.Context, req seedRequest) (*imapclient.Client, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: req.Host}
	if req.CAFile != "" {
		pemBytes, err := os.ReadFile(req.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read CA: %w", err)
		}

		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("CA %s holds no certificate", req.CAFile)
		}

		tlsConfig.RootCAs = pool
	}

	addr := fmt.Sprintf("%s:%d", req.Host, req.Port)

	client, err := imapclient.DialTLS(addr, &imapclient.Options{TLSConfig: tlsConfig})
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}

	return client, nil
}

// emptyFolder removes every message in name so a reused account starts clean.
// It selects the folder read-write, marks all mail \Deleted and expunges.
func emptyFolder(client *imapclient.Client, name string) error {
	sel, err := client.Select(name, nil).Wait()
	if err != nil {
		return fmt.Errorf("select %q: %w", name, err)
	}

	if sel.NumMessages == 0 {
		return nil
	}

	seqSet := imap.SeqSetNum(1)
	seqSet.AddRange(1, sel.NumMessages)

	if _, err := client.Store(seqSet, &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Silent: true,
		Flags:  []imap.Flag{imap.FlagDeleted},
	}, nil).Collect(); err != nil {
		return fmt.Errorf("mark %q deleted: %w", name, err)
	}

	if err := client.Expunge().Close(); err != nil {
		return fmt.Errorf("expunge %q: %w", name, err)
	}

	return nil
}

// ensureFolder creates name, tolerating an existing mailbox.
func ensureFolder(client *imapclient.Client, name string) error {
	if err := client.Create(name, nil).Wait(); err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "exist") || strings.Contains(lower, "already") {
			return nil
		}

		return fmt.Errorf("create %q: %w", name, err)
	}

	return nil
}

// appendMessage writes raw into folder with the given flags.
func appendMessage(ctx context.Context, client *imapclient.Client, folder string, raw []byte, flags []imap.Flag) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	cmd := client.Append(folder, int64(len(raw)), &imap.AppendOptions{Flags: flags})
	if _, err := cmd.Write(raw); err != nil {
		_ = cmd.Close()

		return fmt.Errorf("append %s: write: %w", folder, err)
	}

	if err := cmd.Close(); err != nil {
		return fmt.Errorf("append %s: close: %w", folder, err)
	}

	if _, err := cmd.Wait(); err != nil {
		return fmt.Errorf("append %s: %w", folder, err)
	}

	return nil
}

// fixtureMessage builds a simple RFC 5322 message. The address and subject are
// fixed data, so the SPA's assertions are on text, never generated ids.
func fixtureMessage(subject, messageID, from, body string, when time.Time) []byte {
	return []byte(fmt.Sprintf(
		"From: Ann Lee <%s>\r\nTo: Me <me@example.test>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s",
		from, subject, when.UTC().Format(time.RFC1123Z), messageID, body))
}

// quotedPDFMessage is the welcome fixture: a reply whose newest text is visible,
// older history under a gmail_quote (so the renderer wraps it in velo-quote),
// and a small PDF part (038, SPEC §13.2, §13.5).
func quotedPDFMessage(subject, messageID string, when time.Time) []byte {
	pdf := base64.StdEncoding.EncodeToString([]byte(minimalPDF))

	return []byte(fmt.Sprintf(
		"From: Ann Lee <%s>\r\nTo: Me <[REDACTED_EMAIL]>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: %s\r\n"+
			"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"velo-mixed\"\r\n\r\n"+
			"--velo-mixed\r\nContent-Type: multipart/alternative; boundary=\"velo-alt\"\r\n\r\n"+
			"--velo-alt\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n"+
			"Hi there,\r\n\r\nThis is %s.\r\n\r\nOn Tue, Ann wrote:\r\n> Quoted original history\r\n"+
			"--velo-alt\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n"+
			"<p>This is %s.</p>"+
			"<div class=\"gmail_quote\"><blockquote>Quoted original history</blockquote></div>"+
			"--velo-alt--\r\n"+
			"--velo-mixed\r\nContent-Type: application/pdf; name=\"welcome.pdf\"\r\n"+
			"Content-Disposition: attachment; filename=\"welcome.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n"+
			"%s\r\n"+
			"--velo-mixed--\r\n",
		"[REDACTED_EMAIL]", subject, when.UTC().Format(time.RFC1123Z), messageID, subject, subject, pdf))
}

// minimalPDF is a tiny but structurally valid PDF for the preview fixture.
const minimalPDF = "%PDF-1.4\n" +
	"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
	"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n" +
	"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n" +
	"trailer\n<< /Root 1 0 R >>\n%%EOF\n"

// wrapHostile keeps the corpus message's headers and attack markers but
// replaces its subject, so one message is easy to find by UI text.
func wrapHostile(subject string, raw []byte, when time.Time) []byte {
	body := string(raw)
	if idx := strings.Index(body, "\r\n\r\n"); idx >= 0 {
		body = body[idx+4:]
	}

	messageID := fmt.Sprintf("<seed-hostile-%d@e2e.test>", when.UnixNano())

	return []byte(fmt.Sprintf(
		"From: Attacker <attacker@example.test>\r\nTo: Me <me@example.test>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s",
		subject, when.UTC().Format(time.RFC1123Z), messageID, body))
}
