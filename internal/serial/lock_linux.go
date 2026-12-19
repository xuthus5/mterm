//go:build linux

package serial

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var (
	defaultLockerOnce sync.Once
	defaultLocker     Locker
)

// DefaultLocker returns the process-wide Linux lock implementation used by
// the desktop app. The lock files live in the user's runtime directory, or a
// private directory under the system temp directory when that is unavailable.
// This makes exclusivity survive a second mterm process and still leaves the
// kernel TIOCEXCL check in OpenLinux as a second line of defence.
func DefaultLocker() Locker {
	defaultLockerOnce.Do(func() {
		defaultLocker = newFileLocker(serialLockDir())
	})
	return defaultLocker
}

type fileLocker struct {
	dir string
}

func newFileLocker(dir string) *fileLocker {
	return &fileLocker{dir: dir}
}

func serialLockDir() string {
	uid := os.Getuid()
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "mterm-locks")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("mterm-locks-%d", uid))
}

func (l *fileLocker) TryLock(device string) (Unlocker, error) {
	if l == nil || l.dir == "" {
		return nil, errors.New("串口锁目录为空")
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建串口锁目录: %w", err)
	}
	if err := os.Chmod(l.dir, 0o700); err != nil {
		return nil, fmt.Errorf("设置串口锁目录权限: %w", err)
	}
	key := sha256.Sum256([]byte(filepath.Clean(device)))
	name := filepath.Join(l.dir, hex.EncodeToString(key[:])+".lock")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开串口锁文件: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrPortBusy
		}
		return nil, fmt.Errorf("锁定串口: %w", err)
	}
	return &fileUnlock{file: f}, nil
}

func (l *fileLocker) Lock(ctx context.Context, device string, timeout time.Duration) (Unlocker, error) {
	deadline := time.Now().Add(timeout)
	for {
		u, err := l.TryLock(device)
		if err == nil {
			return u, nil
		}
		if timeout <= 0 || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type fileUnlock struct {
	file *os.File
	once sync.Once
	err  error
}

func (u *fileUnlock) Unlock() error {
	if u == nil {
		return nil
	}
	u.once.Do(func() {
		if u.file == nil {
			return
		}
		if err := unix.Flock(int(u.file.Fd()), unix.LOCK_UN); err != nil {
			u.err = err
		}
		if err := u.file.Close(); u.err == nil {
			u.err = err
		}
	})
	return u.err
}
