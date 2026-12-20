package sshx

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/hostkey"
)

type testHostKeyConfirmer struct {
	asked int
}

func (c *testHostKeyConfirmer) ConfirmHostKey(context.Context, application.HostKeyPrompt) (bool, error) {
	c.asked++
	return true, nil
}

func TestDialUsesPersistentHostKeyStore(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	addr := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
	path := filepath.Join(t.TempDir(), "known_hosts")
	confirmer := &testHostKeyConfirmer{}
	hostKeys := application.NewHostKeyService(hostkey.NewStore(path, nil), confirmer)
	verifier := hostKeys.Verifier("session-1")

	host := model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword}
	conn, err := Dial(context.Background(), DialOptions{
		Host:     host,
		Password: "secret",
		HostKey:  HostKeyCallback(context.Background(), verifier),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("first Dial through hostkey store = %v", err)
	}
	_ = conn.Close()
	if confirmer.asked != 1 {
		t.Fatalf("host key confirmations = %d, want 1", confirmer.asked)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := knownHostLine(addr, server.key.Type())
	if !strings.Contains(string(raw), want) {
		t.Fatalf("known_hosts = %q, want line containing %q", string(raw), want)
	}

	conn, err = Dial(context.Background(), DialOptions{
		Host:     host,
		Password: "secret",
		HostKey:  HostKeyCallback(context.Background(), verifier),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("second Dial through persisted host key = %v", err)
	}
	_ = conn.Close()
	if confirmer.asked != 1 {
		t.Fatalf("persisted host key asked again: %d confirmations", confirmer.asked)
	}
}

func knownHostLine(addr, keyType string) string {
	host := addr
	if h, p, err := net.SplitHostPort(addr); err == nil {
		if p == "22" {
			host = h
		} else {
			host = "[" + h + "]:" + p
		}
	}
	return host + " " + keyType + " "
}
