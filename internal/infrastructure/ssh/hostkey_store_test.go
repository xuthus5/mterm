package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/hostkey"
)

type testHostKeyConfirmer struct {
	asked   int
	deny    bool
	delay   time.Duration
	prompts []application.HostKeyPrompt
}

func (c *testHostKeyConfirmer) ConfirmHostKey(ctx context.Context, prompt application.HostKeyPrompt) (bool, error) {
	c.asked++
	c.prompts = append(c.prompts, prompt)
	if c.delay > 0 {
		select {
		case <-time.After(c.delay):
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return !c.deny, nil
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

func writeOldHostKey(t *testing.T, path, addr string) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, signer.PublicKey()) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return signer.PublicKey()
}

func TestDialPromptsAndReplacesChangedHostKey(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	addr := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
	path := filepath.Join(t.TempDir(), "known_hosts")
	oldKey := writeOldHostKey(t, path, addr)
	confirmer := &testHostKeyConfirmer{}
	hostKeys := application.NewHostKeyService(hostkey.NewStore(path, nil), confirmer)
	verifier := hostKeys.Verifier("session-changed")
	host := model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword}

	dial := func() (*Conn, error) {
		return Dial(context.Background(), DialOptions{
			Host: host, Password: "secret", HostKey: HostKeyCallback(context.Background(), verifier), Timeout: 5 * time.Second,
		})
	}
	conn, err := dial()
	if err != nil {
		t.Fatalf("changed-key dial with confirmation = %v", err)
	}
	_ = conn.Close()
	if confirmer.asked != 1 {
		t.Fatalf("changed-key confirmations = %d, want 1", confirmer.asked)
	}
	prompt := confirmer.prompts[0]
	if prompt.Status != model.HostKeyChanged || len(prompt.Known) != 1 ||
		prompt.Known[0].Fingerprint != ssh.FingerprintSHA256(oldKey) ||
		prompt.Fingerprint != ssh.FingerprintSHA256(server.key) {
		t.Fatalf("changed-key prompt = %+v", prompt)
	}
	entries, err := hostkey.List(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Fingerprint != ssh.FingerprintSHA256(server.key) {
		t.Fatalf("known_hosts after replacement = %+v", entries)
	}

	conn, err = dial()
	if err != nil {
		t.Fatalf("second dial after replacement = %v", err)
	}
	_ = conn.Close()
	if confirmer.asked != 1 {
		t.Fatalf("replacement key prompted again: %d confirmations", confirmer.asked)
	}
}

func TestDialRejectsChangedHostKeyWithoutTouchingKnownHosts(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	addr := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
	path := filepath.Join(t.TempDir(), "known_hosts")
	oldKey := writeOldHostKey(t, path, addr)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	confirmer := &testHostKeyConfirmer{deny: true}
	hostKeys := application.NewHostKeyService(hostkey.NewStore(path, nil), confirmer)
	verifier := hostKeys.Verifier("session-rejected")
	host := model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword}
	conn, err := Dial(context.Background(), DialOptions{
		Host: host, Password: "secret", HostKey: HostKeyCallback(context.Background(), verifier), Timeout: 5 * time.Second,
	})
	if err == nil {
		_ = conn.Close()
		t.Fatal("rejected changed host key still connected")
	}
	if !strings.Contains(err.Error(), "主机密钥") {
		t.Fatalf("rejected changed key error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("known_hosts changed after rejection: %q", after)
	}
	entries, err := hostkey.List(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Fingerprint != ssh.FingerprintSHA256(oldKey) {
		t.Fatalf("old known_hosts entry changed: %+v", entries)
	}
}

func TestDialHostKeyConfirmationOutlivesConnectTimeout(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "known_hosts")
	confirmer := &testHostKeyConfirmer{delay: 250 * time.Millisecond}
	hostKeys := application.NewHostKeyService(hostkey.NewStore(path, nil), confirmer)
	verifier := hostKeys.Verifier("session-slow-confirm")
	host := model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword}
	conn, err := Dial(context.Background(), DialOptions{
		Host: host, Password: "secret", HostKey: HostKeyCallback(context.Background(), verifier), Timeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("slow host-key confirmation failed with 80ms connect timeout: %v", err)
	}
	_ = conn.Close()
	if confirmer.asked != 1 {
		t.Fatalf("confirmations = %d, want 1", confirmer.asked)
	}
}
