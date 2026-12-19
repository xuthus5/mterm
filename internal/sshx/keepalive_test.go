package sshx

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// scriptedSSHConn lets the keepalive loop consume a deterministic error
// sequence without depending on a live transport. ssh.Client embeds its
// Conn, so SendRequest and Close are dispatched directly here.
type scriptedSSHConn struct {
	calls     atomic.Int32
	closed    atomic.Bool
	closeOnce sync.Once
	onRequest func(call int) error
}

func (c *scriptedSSHConn) User() string          { return "test" }
func (c *scriptedSSHConn) SessionID() []byte     { return nil }
func (c *scriptedSSHConn) ClientVersion() []byte { return nil }
func (c *scriptedSSHConn) ServerVersion() []byte { return nil }
func (c *scriptedSSHConn) RemoteAddr() net.Addr  { return nil }
func (c *scriptedSSHConn) LocalAddr() net.Addr   { return nil }

func (c *scriptedSSHConn) SendRequest(name string, wantReply bool, payload []byte) (bool, []byte, error) {
	if name != "keepalive@openssh.com" {
		return false, nil, errors.New("unexpected request " + name)
	}
	n := int(c.calls.Add(1))
	if c.onRequest != nil {
		if err := c.onRequest(n); err != nil {
			return false, nil, err
		}
	}
	return true, nil, nil
}

func (c *scriptedSSHConn) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	return nil, nil, errors.New("unexpected channel open")
}

func (c *scriptedSSHConn) Close() error {
	c.closed.Store(true)
	c.closeOnce.Do(func() {})
	return nil
}

func (c *scriptedSSHConn) Wait() error {
	for !c.closed.Load() {
		time.Sleep(time.Millisecond)
	}
	return io.EOF
}

func newKeepaliveTestConn(fake *scriptedSSHConn) *Conn {
	return &Conn{
		client: &ssh.Client{Conn: fake},
		closed: make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func TestKeepaliveClosesAfterConsecutiveFailures(t *testing.T) {
	fake := &scriptedSSHConn{onRequest: func(int) error { return io.ErrUnexpectedEOF }}
	conn := newKeepaliveTestConn(fake)
	go conn.keepalive(2*time.Millisecond, 3)

	select {
	case <-conn.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive did not close after reaching the failure threshold")
	}
	if got := fake.calls.Load(); got != 3 {
		t.Fatalf("keepalive requests = %d, want 3", got)
	}
	conn.exitMu.Lock()
	err := conn.exitErr
	conn.exitMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "连续失败 3 次") {
		t.Fatalf("exit error = %v, want consecutive failure threshold", err)
	}
}

func TestKeepaliveSuccessResetsConsecutiveFailures(t *testing.T) {
	fake := &scriptedSSHConn{}
	reachedTwo := make(chan struct{}, 1)
	release := make(chan struct{})
	fake.onRequest = func(call int) error {
		switch call {
		case 1, 2:
			return io.ErrUnexpectedEOF
		case 3:
			return nil // A success must reset the counter after calls 1 and 2.
		case 4:
			return io.ErrUnexpectedEOF
		case 5:
			reachedTwo <- struct{}{}
			<-release
			return io.ErrUnexpectedEOF
		default:
			return io.ErrUnexpectedEOF
		}
	}
	conn := newKeepaliveTestConn(fake)
	go conn.keepalive(2*time.Millisecond, 3)

	select {
	case <-reachedTwo:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive did not reach the second pair of failures")
	}
	select {
	case <-conn.closed:
		t.Fatal("keepalive closed before the third consecutive failure")
	default:
	}
	close(release)

	select {
	case <-conn.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive did not close after three consecutive failures post-success")
	}
	if got := fake.calls.Load(); got != 6 {
		t.Fatalf("keepalive requests = %d, want 6", got)
	}
	conn.exitMu.Lock()
	err := conn.exitErr
	conn.exitMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "连续失败 3 次") {
		t.Fatalf("exit error = %v, want threshold after reset", err)
	}
}

func TestKeepaliveDoesNotPollBeforeTick(t *testing.T) {
	fake := &scriptedSSHConn{}
	conn := newKeepaliveTestConn(fake)
	go conn.keepalive(time.Hour, 3)
	time.Sleep(50 * time.Millisecond)
	if got := fake.calls.Load(); got != 0 {
		t.Fatalf("keepalive requests before the first tick = %d, want 0", got)
	}
	_ = conn.Close()
}

func TestKeepaliveSendsOneRequestPerTick(t *testing.T) {
	fake := &scriptedSSHConn{}
	conn := newKeepaliveTestConn(fake)
	go conn.keepalive(40*time.Millisecond, 3)
	deadline := time.Now().Add(time.Second)
	for fake.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := fake.calls.Load(); got < 2 {
		t.Fatalf("keepalive requests = %d, want at least 2", got)
	}
	time.Sleep(100 * time.Millisecond)
	if got := fake.calls.Load(); got > 4 {
		t.Fatalf("keepalive busy-polled: %d requests in ~140ms", got)
	}
	_ = conn.Close()
}
