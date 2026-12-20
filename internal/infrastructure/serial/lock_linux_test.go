//go:build linux

package serial

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFileLockerIsExclusiveAcrossInstances(t *testing.T) {
	dir := t.TempDir()
	first := newFileLocker(dir)
	second := newFileLocker(dir)
	u, err := first.TryLock("/dev/ttyUSB9")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.TryLock("/dev/ttyUSB9"); !errors.Is(err, ErrPortBusy) {
		t.Fatalf("second lock error = %v, want ErrPortBusy", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := second.Lock(ctx, "/dev/ttyUSB9", time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting lock error = %v, want context deadline", err)
	}
	if err := u.Unlock(); err != nil {
		t.Fatal(err)
	}
	u2, err := second.TryLock("/dev/ttyUSB9")
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	if err := u2.Unlock(); err != nil {
		t.Fatal(err)
	}
}
