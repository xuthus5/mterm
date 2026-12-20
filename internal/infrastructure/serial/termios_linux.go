//go:build linux

package serial

import (
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// OpenLinux opens and configures a Linux serial device in raw mode. The
// caller still owns exclusive-access arbitration through Open.
func OpenLinux(ctx context.Context, cfg Config) (io.ReadWriteCloser, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(cfg.Device, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fd := int(f.Fd())
	// TIOCEXCL complements the cross-process lock-file arbitration: it makes
	// the kernel reject further opens of this terminal until this file is
	// closed, including opens from programs that do not use mterm's locker.
	if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
		f.Close()
		return nil, fmt.Errorf("设置串口独占模式: %w", err)
	}
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("读取串口参数: %w", err)
	}
	speed, ok := baudConst(cfg.Baud)
	if !ok {
		f.Close()
		return nil, fmt.Errorf("%w: 不支持的波特率 %d", ErrInvalidConfig, cfg.Baud)
	}
	term.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	term.Oflag &^= unix.OPOST
	term.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	term.Cflag &^= unix.CSIZE | unix.PARENB | unix.CSTOPB
	term.Cflag |= unix.CREAD | unix.CLOCAL | dataBitsConst(cfg.DataBits)
	switch cfg.Parity {
	case ParityOdd:
		term.Cflag |= unix.PARENB | unix.PARODD
	case ParityEven:
		term.Cflag |= unix.PARENB
	}
	if cfg.StopBits == 2 {
		term.Cflag |= unix.CSTOPB
	}
	term.Ispeed = speed
	term.Ospeed = speed
	term.Cc[unix.VMIN] = 1
	term.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, term); err != nil {
		f.Close()
		return nil, fmt.Errorf("设置串口参数: %w", err)
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		f.Close()
		return nil, fmt.Errorf("设置阻塞模式: %w", err)
	}
	return f, nil
}

func dataBitsConst(bits int) uint32 {
	switch bits {
	case 5:
		return unix.CS5
	case 6:
		return unix.CS6
	case 7:
		return unix.CS7
	default:
		return unix.CS8
	}
}

func baudConst(baud int) (uint32, bool) {
	switch baud {
	case 300:
		return unix.B300, true
	case 600:
		return unix.B600, true
	case 1200:
		return unix.B1200, true
	case 2400:
		return unix.B2400, true
	case 4800:
		return unix.B4800, true
	case 9600:
		return unix.B9600, true
	case 19200:
		return unix.B19200, true
	case 38400:
		return unix.B38400, true
	case 57600:
		return unix.B57600, true
	case 115200:
		return unix.B115200, true
	case 230400:
		return unix.B230400, true
	case 460800:
		return unix.B460800, true
	case 921600:
		return unix.B921600, true
	default:
		return 0, false
	}
}
