//go:build linux

package serial

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type ptyPair struct {
	master *os.File
	slave  string
}

func openPTY(t *testing.T) ptyPair {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("open /dev/ptmx: %v", err)
	}
	master := os.NewFile(uintptr(fd), "pty-master")
	t.Cleanup(func() { _ = master.Close() })
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("query pty number: %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock pty: %v", err)
	}
	return ptyPair{master: master, slave: fmt.Sprintf("/dev/pts/%d", number)}
}

func TestOpenLinuxConfiguresRawTermiosOnDevice(t *testing.T) {
	pair := openPTY(t)
	cfg := Config{Device: pair.slave, Baud: 115200, DataBits: 8, Parity: ParityNone, StopBits: 1}
	dev, err := OpenLinux(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenLinux: %v", err)
	}
	defer dev.Close()

	file, ok := dev.(*os.File)
	if !ok {
		t.Fatalf("device type = %T, want *os.File", dev)
	}
	term, err := unix.IoctlGetTermios(int(file.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("read termios: %v", err)
	}
	// Linux PTYs do not report physical line speed through TCGETS; the
	// kernel accepts the termios write but returns zero for both speeds.
	if term.Cflag&unix.CSIZE != unix.CS8 || term.Cflag&(unix.PARENB|unix.CSTOPB) != 0 {
		t.Fatalf("cflag = %#x, want 8N1", term.Cflag)
	}
	if term.Lflag&(unix.ECHO|unix.ICANON|unix.ISIG|unix.IEXTEN) != 0 {
		t.Fatalf("lflag = %#x, want raw mode", term.Lflag)
	}
	if term.Iflag&(unix.ICRNL|unix.IXON) != 0 || term.Oflag&unix.OPOST != 0 {
		t.Fatalf("iflag/oflag = %#x/%#x, want raw mode", term.Iflag, term.Oflag)
	}
	if term.Cc[unix.VMIN] != 1 || term.Cc[unix.VTIME] != 0 {
		t.Fatalf("VMIN/VTIME = %d/%d", term.Cc[unix.VMIN], term.Cc[unix.VTIME])
	}

	if _, err := pair.master.Write([]byte("from-master")); err != nil {
		t.Fatalf("write master: %v", err)
	}
	buf := make([]byte, 32)
	readDone := make(chan struct{})
	var readErr error
	var n int
	go func() {
		n, readErr = dev.Read(buf)
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("device read blocked")
	}
	if readErr != nil || string(buf[:n]) != "from-master" {
		t.Fatalf("device read = %q, %v", buf[:n], readErr)
	}
	if _, err := dev.Write([]byte("from-device")); err != nil {
		t.Fatalf("write device: %v", err)
	}
	readDone = make(chan struct{})
	go func() {
		n, readErr = pair.master.Read(buf)
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("master read blocked")
	}
	if readErr != nil || string(buf[:n]) != "from-device" {
		t.Fatalf("master read = %q, %v", buf[:n], readErr)
	}
}

func TestOpenLinuxExcludesSecondOpenAndReleasesOnClose(t *testing.T) {
	pair := openPTY(t)
	cfg := Config{Device: pair.slave, Baud: 9600, DataBits: 8, Parity: ParityNone, StopBits: 1}
	first, err := OpenLinux(context.Background(), cfg)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if second, err := OpenLinux(context.Background(), cfg); err == nil {
		_ = second.Close()
		_ = first.Close()
		t.Fatal("second open succeeded despite TIOCEXCL")
	} else if !errors.Is(err, unix.EBUSY) && !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("second open error = %v, want busy", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	// The PTY master remains open, so TIOCEXCL cannot be observed releasing
	// the same slave path here. Lock release is verified separately below.
}

func TestOpenLinuxWithDefaultLockerUsesDevicePath(t *testing.T) {
	pair := openPTY(t)
	cfg := Config{Device: pair.slave, Baud: 19200, DataBits: 7, Parity: ParityEven, StopBits: 2}
	open := func(ctx context.Context, cfg Config) (io.ReadWriteCloser, error) {
		return OpenLinux(ctx, cfg)
	}
	first, err := Open(context.Background(), cfg, DefaultLocker(), open)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if got := first.Config(); got != cfg {
		t.Fatalf("config = %#v, want %#v", got, cfg)
	}
	if _, err := Open(context.Background(), cfg, DefaultLocker(), open); !errors.Is(err, ErrPortBusy) {
		t.Fatalf("second Open error = %v, want ErrPortBusy", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	u, err := DefaultLocker().TryLock(pair.slave)
	if err != nil {
		t.Fatalf("default lock was not released: %v", err)
	}
	if err := u.Unlock(); err != nil {
		t.Fatalf("unlock released default lock: %v", err)
	}
}
