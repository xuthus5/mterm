//go:build linux

package localshell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStartUsesIndependentProcessGroup(t *testing.T) {
	var out safeBuffer
	s, err := Start(context.Background(), Options{Shell: "/bin/sh", Args: []string{"-c", "echo $$; sleep 30"}, Stdout: &out, Stderr: &out, GracePeriod: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pid := waitForPID(t, &out)
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid != pid {
		t.Fatalf("pgid=%d pid=%d", pgid, pid)
	}
	if pgid == syscall.Getpgrp() {
		t.Fatal("shell inherited mterm's process group")
	}
}

func TestCloseTerminatesEntireProcessGroup(t *testing.T) {
	var out safeBuffer
	s, err := Start(context.Background(), Options{Shell: "/bin/sh", Args: []string{"-c", "sleep 30 & echo $!; wait"}, Stdout: &out, Stderr: &out, GracePeriod: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	child := waitForPID(t, &out)
	started := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("Close took %v", elapsed)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if err := s.Wait(); err == nil {
		t.Fatal("expected signaled exit status")
	}
	waitGone(t, child)
	waitGroupGone(t, s.PID())
}

func TestCloseEscalatesToSIGKILL(t *testing.T) {
	s, err := Start(context.Background(), Options{Shell: "/bin/sh", Args: []string{"-c", "trap '' TERM; while :; do sleep 1; done"}, GracePeriod: 120 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("SIGKILL escalation took %v", elapsed)
	}
	waitGroupGone(t, s.PID())
}

func TestContextCancellationClosesGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Start(ctx, Options{Shell: "/bin/sh", Args: []string{"-c", "sleep 30"}, GracePeriod: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("context cancellation did not terminate shell")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledContextDoesNotStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Start(ctx, Options{Shell: "/bin/sh"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func waitForPID(t *testing.T, out *safeBuffer) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s := strings.TrimSpace(out.String())
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = strings.TrimSpace(s[:i])
		}
		if s != "" {
			pid, err := strconv.Atoi(s)
			if err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid not printed: %q", out.String())
	return 0
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !processRunning(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("child process %d still running", pid)
}

func waitGroupGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !groupAlive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process group %d still alive", pid)
}

func processRunning(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat))
	return len(fields) < 3 || fields[2] != "Z"
}
