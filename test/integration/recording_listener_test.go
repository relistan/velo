//go:build integration

package integration

import (
	"bytes"
	"net"
	"sync"
)

// recordingListener wraps a net.Listener and tees every byte a client writes on
// each accepted plaintext connection into a shared buffer, so a test can prove
// that no authentication command (LOGIN) was written before trust was
// established (SPEC.md §6.1, plan §3). It records the client→server direction
// (the Read side of the server's connection), because once a connection upgrades
// the bytes are ciphertext and cannot be read for a LOGIN, which is itself the
// guarantee.
type recordingListener struct {
	net.Listener

	mu      sync.Mutex
	written bytes.Buffer
}

// newRecordingListener wraps ln.
func newRecordingListener(ln net.Listener) *recordingListener {
	return &recordingListener{Listener: ln}
}

// Accept wraps each accepted connection in a recordingConn.
func (l *recordingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	return &recordingConn{Conn: conn, sink: l}, nil
}

// Written returns a copy of every client byte read so far.
func (l *recordingListener) Written() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]byte(nil), l.written.Bytes()...)
}

// recordingConn tees the bytes the server reads (i.e. the client writes) into
// the listener's buffer.
type recordingConn struct {
	net.Conn
	sink *recordingListener
}

// Read records the bytes the client wrote, then forwards them.
func (c *recordingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)

	if n > 0 {
		c.sink.mu.Lock()
		_, _ = c.sink.written.Write(b[:n])
		c.sink.mu.Unlock()
	}

	return n, err
}
