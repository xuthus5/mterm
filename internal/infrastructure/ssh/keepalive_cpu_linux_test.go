//go:build linux

package sshx

import (
	"os"
	"syscall"
	"testing"
	"time"
)

func processCPUTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	return time.Duration(usage.Utime.Sec+usage.Stime.Sec)*time.Second +
		time.Duration(usage.Utime.Usec+usage.Stime.Usec)*time.Microsecond
}

func TestKeepaliveIdleConnectionUsesNegligibleCPU(t *testing.T) {
	duration := 750 * time.Millisecond
	if raw := os.Getenv("MTERM_IDLE_CPU_DURATION"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			t.Fatalf("MTERM_IDLE_CPU_DURATION = %q", raw)
		}
		duration = parsed
	}
	fake := &scriptedSSHConn{}
	conn := newKeepaliveTestConn(fake)
	go conn.keepalive(time.Hour, 3)

	before := processCPUTime(t)
	time.Sleep(duration)
	after := processCPUTime(t)
	_ = conn.Close()

	used := after - before
	limit := duration / 4
	if used > limit {
		t.Fatalf("idle keepalive used %s CPU over %s, want <= %s; requests=%d", used, duration, limit, fake.calls.Load())
	}
	if got := fake.calls.Load(); got != 0 {
		t.Fatalf("keepalive polled %d times before its tick", got)
	}
}
