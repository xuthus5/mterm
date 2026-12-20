package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"mterm/internal/domain/model"
)

func TestDialTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				<-stop
			}()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	start := time.Now()
	_, err = Dial(context.Background(), DialOptions{
		Host:    model.Host{Addr: "127.0.0.1", Port: port, User: "deploy"},
		HostKey: ssh.FixedHostKey(signer.PublicKey()),
		Timeout: 80 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("Dial succeeded against a server that never speaks SSH")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s, want bounded by DialOptions.Timeout", elapsed)
	}
}

func TestDialRejectsUnknownHostKey(t *testing.T) {
	server := newTestServer(t)
	_, otherPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherSigner, err := ssh.NewSignerFromKey(otherPrivate)
	if err != nil {
		t.Fatal(err)
	}
	port := server.ln.Addr().(*net.TCPAddr).Port
	_, err = Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(otherSigner.PublicKey()),
		Timeout:  time.Second,
	})
	if err == nil {
		t.Fatal("Dial accepted a mismatched host key")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "host key") {
		t.Fatalf("error = %v, want host key rejection", err)
	}
}

func TestDialRemoteDisconnectClosesDone(t *testing.T) {
	server := newTestServer(t)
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
	defer conn.Close()
	server.closeConnections()
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Done stayed open after the remote transport disconnected")
	}
}

func TestDialAgentForwardingRequested(t *testing.T) {
	server := newTestServer(t)
	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix agent socket unavailable: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	keyring := agent.NewKeyring()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer nc.Close()
				_ = agent.ServeAgent(keyring, nc)
			}()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)

	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:            model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthAgent},
		HostKey:         ssh.FixedHostKey(server.key),
		Agent:           true,
		AgentForwarding: true,
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for server.agentRequestCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := server.agentRequestCount(); got != 1 {
		t.Fatalf("agent forwarding requests = %d, want 1", got)
	}
}

func TestHundredConnectionsDoNotLeak(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FD accounting uses /proc/self/fd")
	}
	server := newTestServer(t)
	opts := DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: server.ln.Addr().(*net.TCPAddr).Port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	}

	// Warm up lazy runtime/network descriptors before taking the baseline.
	warm, err := Dial(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := warm.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	baselineG := runtime.NumGoroutine()
	baselineFD, err := countFDs()
	if err != nil {
		t.Skipf("cannot count FDs: %v", err)
	}

	for i := 0; i < 100; i++ {
		conn, err := Dial(context.Background(), opts)
		if err != nil {
			t.Fatalf("Dial %d: %v", i, err)
		}
		if err := conn.Close(); err != nil {
			t.Fatalf("Close %d: %v", i, err)
		}
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		fds, err := countFDs()
		if err != nil {
			t.Fatal(err)
		}
		if runtime.NumGoroutine() <= baselineG+8 && fds <= baselineFD+8 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	gotG := runtime.NumGoroutine()
	gotFD, _ := countFDs()
	t.Fatalf("after 100 connections: goroutines %d -> %d, fds %d -> %d", baselineG, gotG, baselineFD, gotFD)
}

func countFDs() (int, error) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, err
	}
	return len(entries), nil
}
