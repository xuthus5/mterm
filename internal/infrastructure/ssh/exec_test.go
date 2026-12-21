package sshx

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func dialExecTestClient(t *testing.T, server *testServer) *Client {
	t.Helper()
	port := server.ln.Addr().(*net.TCPAddr).Port
	client, err := DialClient(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestExecDrainsLargeOutputAndTruncates(t *testing.T) {
	server := newTestServer(t)
	stdoutChunk := bytes.Repeat([]byte("O"), 32<<10)
	stderrChunk := bytes.Repeat([]byte("E"), 32<<10)
	server.execHandler = func(ch ssh.Channel, command string, signals <-chan string) int {
		done := make(chan struct{})
		go func() {
			for i := 0; i < 64; i++ {
				if _, err := ch.Write(stdoutChunk); err != nil {
					break
				}
			}
			close(done)
		}()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 32; i++ {
				if _, err := ch.Stderr().Write(stderrChunk); err != nil {
					break
				}
			}
		}()
		<-done
		wg.Wait()
		return 0
	}
	client := dialExecTestClient(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := execOnClient(ctx, client.Client(), application.RemoteExecRequest{
		Command: "big-output", MaxStdoutBytes: 64 << 10, MaxStderrBytes: 64 << 10,
	})
	if err != nil {
		t.Fatalf("exec large output: %v", err)
	}
	if out.ExitCode != 0 || !out.StdoutTruncated || !out.StderrTruncated {
		t.Fatalf("large output result = %+v", out)
	}
	if len(out.Stdout) != 64<<10 || len(out.Stderr) != 64<<10 {
		t.Fatalf("bounded output lengths = %d/%d", len(out.Stdout), len(out.Stderr))
	}
	if out.StdoutBytes != 2<<20 || out.StderrBytes != 1<<20 {
		t.Fatalf("reported output totals = %d/%d", out.StdoutBytes, out.StderrBytes)
	}
}

func TestExecNonUTF8ReplacementAndWorkDir(t *testing.T) {
	server := newTestServer(t)
	server.execHandler = func(ch ssh.Channel, command string, signals <-chan string) int {
		_, _ = ch.Write([]byte{0xff, 0xfe, 'o', 'k'})
		_, _ = ch.Stderr().Write([]byte{0x80, 'e', 'r', 'r'})
		return 3
	}
	client := dialExecTestClient(t, server)
	out, err := execOnClient(context.Background(), client.Client(), application.RemoteExecRequest{
		Command: "echo ok", WorkDir: "/srv/app", Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("exec non-UTF8: %v", err)
	}
	if out.ExitCode != 3 || !out.NonUTF8Replaced || out.Encoding != "utf-8-replaced" {
		t.Fatalf("non-UTF8 metadata = %+v", out)
	}
	if !utf8.Valid(out.Stdout) || !utf8.Valid(out.Stderr) ||
		!strings.Contains(string(out.Stdout), "\uFFFD") || !strings.Contains(string(out.Stderr), "\uFFFD") {
		t.Fatalf("non-UTF8 output was not sanitized: %q / %q", out.Stdout, out.Stderr)
	}
	server.mu.Lock()
	command := server.execCommand
	shells := server.shells
	cols, rows, term := server.cols, server.rows, server.term
	server.mu.Unlock()
	if command != "cd -- '/srv/app' && echo ok" {
		t.Fatalf("exec workdir command = %q", command)
	}
	if shells != 0 || cols != 0 || rows != 0 || term != "" {
		t.Fatalf("remote exec requested a PTY or shell: shells=%d cols=%d rows=%d term=%q", shells, cols, rows, term)
	}
}

func TestExecCancellationTerminatesRemoteSession(t *testing.T) {
	server := newTestServer(t)
	started := make(chan struct{}, 1)
	server.execHandler = func(ch ssh.Channel, command string, signals <-chan string) int {
		started <- struct{}{}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-signals:
				return 130
			case <-ticker.C:
				if _, err := ch.Write([]byte("still-running\n")); err != nil {
					return 1
				}
			}
		}
	}
	client := dialExecTestClient(t, server)
	ctx, cancel := context.WithCancel(context.Background())
	resultCh := make(chan error, 1)
	go func() {
		_, err := execOnClient(ctx, client.Client(), application.RemoteExecRequest{
			Command: "sleep 1000", MaxStdoutBytes: 64 << 10, MaxStderrBytes: 64 << 10,
		})
		resultCh <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("remote exec did not start")
	}
	cancel()
	select {
	case err := <-resultCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("exec did not return after cancellation; possible goroutine/session leak")
	}
}
