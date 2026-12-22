package imapc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2/imapclient"
)

// scriptedBodyServer answers the greeting, LOGIN, SELECT and one FETCH with the
// given BODYSTRUCTURE. It is the wire-level fixture for velo-4og: a real server
// sends the offending shape, and the real go-imap parser must reject it.
func scriptedBodyServer(t *testing.T, bodystructure string) net.Conn {
	t.Helper()

	clientConn, serverConn := net.Pipe()

	go func() {
		defer func() { _ = serverConn.Close() }()

		r := bufio.NewReader(serverConn)
		_, _ = io.WriteString(serverConn, "* OK ready\r\n")

		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}

			line = strings.TrimRight(line, "\r\n")
			tag := strings.SplitN(line, " ", 2)[0]
			up := strings.ToUpper(line)

			switch {
			case strings.Contains(up, "LOGIN"):
				_, _ = fmt.Fprintf(serverConn, "%s OK\r\n", tag)
			case strings.Contains(up, "CAPABILITY"):
				_, _ = fmt.Fprintf(serverConn, "* CAPABILITY IMAP4rev1\r\n%s OK\r\n", tag)
			case strings.Contains(up, "SELECT"):
				_, _ = fmt.Fprintf(serverConn, "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n%s OK\r\n", tag)
			case strings.Contains(up, "FETCH"):
				_, _ = fmt.Fprintf(serverConn, "* 1 FETCH (UID 1 BODYSTRUCTURE %s)\r\n%s OK\r\n", bodystructure, tag)
			default:
				_, _ = fmt.Fprintf(serverConn, "%s OK\r\n", tag)
			}
		}
	}()

	t.Cleanup(func() { _ = clientConn.Close() })

	return clientConn
}

// TestFetchMalformedBodyStructureIsClassified drives the real go-imap client
// against a message/rfc822 part whose envelope the server sent as NIL. That is
// the shape that produced `in body-type-mpart: in body-type-1part: imapwire:
// expected '(', got "N"` (velo-4og). Fetch must surface ErrMalformedResponse so
// the worker can fall back instead of failing every sync.
func TestFetchMalformedBodyStructureIsClassified(t *testing.T) {
	t.Parallel()

	const offending = `(("message" "rfc822" NIL NIL NIL "7bit" 100 NIL ("text" "plain" ("charset" "utf-8") NIL NIL "7bit" 10 1) 10) "mixed" ("boundary" "b") NIL NIL NIL)`

	client := imapclient.New(scriptedBodyServer(t, offending), nil)
	t.Cleanup(func() { _ = client.Close() })

	if err := client.WaitGreeting(); err != nil {
		t.Fatalf("WaitGreeting: %v", err)
	}

	if err := client.Login("u", "p").Wait(); err != nil {
		t.Fatalf("Login: %v", err)
	}

	if _, err := client.Select("INBOX", nil).Wait(); err != nil {
		t.Fatalf("Select: %v", err)
	}

	c := &conn{client: client}

	_, err := c.Fetch(context.Background(), UIDs(1), &FetchOptions{BodyStructure: true})
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("Fetch(malformed BODYSTRUCTURE) = %v, want ErrMalformedResponse", err)
	}
}
