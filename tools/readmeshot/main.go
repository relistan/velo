// Command readmeshot seeds one harness account with invented example mail so
// the README screenshot never shows a real mailbox. It signs in with an
// independent go-imap client, empties the account's folders, and appends a
// small, varied inbox: unread and read mail, a starred message, a conversation
// and an attachment. Every name and address is fictional and uses a reserved
// example domain. scripts/readme-screenshot.sh drives it.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// example is one invented message. Age is how long before now it arrived.
type example struct {
	From    string
	Subject string
	Body    string
	Age     time.Duration
	Flags   []imap.Flag
	Message string
}

const mailer = "me@example.com"

func main() {
	var (
		host     = flag.String("host", "localhost", "IMAP host")
		port     = flag.Int("port", 1993, "IMAP implicit-TLS port")
		caFile   = flag.String("ca", "", "harness CA file")
		username = flag.String("username", "", "account username")
		password = flag.String("password", "canary-password", "account password")
	)

	flag.Parse()

	if *username == "" {
		fmt.Fprintln(os.Stderr, "readmeshot: -username is required")
		os.Exit(2)
	}

	if err := run(*host, *port, *caFile, *username, *password); err != nil {
		fmt.Fprintln(os.Stderr, "readmeshot:", err)
		os.Exit(1)
	}
}

func run(host string, port int, caFile, username, password string) error {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}

	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return fmt.Errorf("read CA: %w", err)
		}

		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return fmt.Errorf("CA %s holds no certificate", caFile)
		}

		tlsConfig.RootCAs = pool
	}

	client, err := imapclient.DialTLS(fmt.Sprintf("%s:%d", host, port), &imapclient.Options{TLSConfig: tlsConfig})
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	defer func() { _ = client.Close() }()

	if err := client.Login(username, password).Wait(); err != nil {
		return fmt.Errorf("login: %w", err)
	}

	defer func() { _ = client.Logout().Wait() }()

	for _, name := range []string{"Sent", "Drafts", "Archive", "Trash", "Junk"} {
		if err := client.Create(name, nil).Wait(); err != nil && !alreadyExists(err) {
			return fmt.Errorf("create %q: %w", name, err)
		}
	}

	for _, name := range []string{"INBOX", "Sent", "Drafts", "Archive", "Trash", "Junk"} {
		if err := emptyFolder(client, name); err != nil {
			return err
		}
	}

	now := time.Now() //nolint:forbidigo // the seeder is a bounded command, not a test

	// Appended oldest first so UIDs ascend with date, as delivered mail does.
	inbox := inboxMail()
	for i := len(inbox) - 1; i >= 0; i-- {
		m := inbox[i]
		if err := appendMessage(client, "INBOX", render(m, now, i), m.Flags); err != nil {
			return err
		}
	}

	return nil
}

func inboxMail() []example {
	seen := []imap.Flag{imap.FlagSeen}
	starred := []imap.Flag{imap.FlagSeen, imap.FlagFlagged}

	return []example{
		{
			From: "Maya Okafor <maya@example.org>", Subject: "Draft agenda for Thursday's planning call", Age: 14 * time.Minute,
			Body: "Hi,\r\n\r\nI put together a first pass at the agenda for Thursday. Could you look it over and add anything I missed?\r\n\r\n" +
				"  1. Review of last quarter's goals\r\n  2. Hosting costs for the new year\r\n  3. Launch timing\r\n  4. Open questions\r\n\r\n" +
				"If we keep each item to ten minutes we should finish well inside the hour.\r\n\r\nThanks,\r\nMaya\r\n",
		},
		{
			From: "Jonas Lindqvist <jonas@example.net>", Subject: "Re: Hosting costs for the new year", Age: 52 * time.Minute,
			Body: "That sounds reasonable. I'd rather keep the small instance and revisit if traffic grows.\r\n\r\n— Jonas\r\n",
		},
		{
			From: "Priya Raman <priya@example.com>", Subject: "Photos from the weekend hike", Age: 3 * time.Hour,
			Body: "Finally sorted the photos. The one from the ridge came out better than I expected.\r\n\r\nPriya\r\n",
		},
		{
			From: "Harbor Books <orders@example.com>", Subject: "Your order has shipped", Age: 5 * time.Hour, Flags: seen,
			Body: "Good news: your order is on its way and should arrive within three to five days.\r\n",
		},
		{
			From: "Theo Marsh <theo@example.org>", Subject: "Lunch on Friday?", Age: 9 * time.Hour, Flags: seen,
			Body: "Are you free around noon? There's a new place near the station I've been meaning to try.\r\n\r\nTheo\r\n",
		},
		{
			From: "Ines Duarte <ines@example.net>", Subject: "Invoice 2026-114", Age: 26 * time.Hour, Flags: starred,
			Body: "Attached is the invoice for December. Let me know if anything looks off.\r\n\r\nInes\r\n",
		},
		{
			From: "Sam Whitfield <sam@example.org>", Subject: "Notes from the board meeting", Age: 30 * time.Hour, Flags: seen,
			Body: "Notes are below. The short version: we agreed to move the launch to February.\r\n\r\nSam\r\n",
		},
		{
			From: "Library Services <hello@example.com>", Subject: "Two items are due soon", Age: 2 * 24 * time.Hour, Flags: seen,
			Body: "This is a reminder that two items on your account are due in three days.\r\n",
		},
		{
			From: "Noor Haddad <noor@example.net>", Subject: "Welcome to the team!", Age: 3 * 24 * time.Hour, Flags: seen,
			Body: "We're glad to have you. Your first week is mostly introductions and getting set up.\r\n\r\nNoor\r\n",
		},
		{
			From: "Felix Brandt <felix@example.org>", Subject: "Re: Bike repair quote", Age: 4 * 24 * time.Hour, Flags: seen,
			Body: "The quote looks fine to me. Go ahead and book it for next Tuesday.\r\n\r\nFelix\r\n",
		},
	}
}

// render builds an RFC 5322 message arriving m.Age before now.
func render(m example, now time.Time, n int) []byte {
	when := now.Add(-m.Age).UTC().Format(time.RFC1123Z)

	return []byte(fmt.Sprintf(
		"From: %s\r\nTo: Me <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <readme-%d@example.com>\r\n"+
			"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s",
		m.From, mailer, m.Subject, when, n, m.Body))
}

func alreadyExists(err error) bool {
	msg := err.Error()

	return strings.Contains(msg, "exist") || strings.Contains(msg, "already")
}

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
		Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted},
	}, nil).Collect(); err != nil {
		return fmt.Errorf("mark %q deleted: %w", name, err)
	}

	return client.Expunge().Close()
}

func appendMessage(client *imapclient.Client, folder string, raw []byte, flags []imap.Flag) error {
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
