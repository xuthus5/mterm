package sshx

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

func dialTestShell(t *testing.T, server *testServer) *Conn {
	t.Helper()
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	buf := make([]byte, 64)
	if _, err := conn.Read(buf); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestTwoShellsOnOneServerEndIndependently(t *testing.T) {
	server := newTestServer(t)
	first := dialTestShell(t, server)
	second := dialTestShell(t, server)
	if first == second {
		t.Fatal("the same connection was reused for two panes")
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-second.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("second pane did not end after its connection closed")
	}
	select {
	case <-first.Done():
		t.Fatal("closing the second pane ended the first pane")
	default:
	}
	if _, err := first.Write([]byte("ok")); err != nil {
		t.Fatalf("first pane stopped accepting input: %v", err)
	}
}
