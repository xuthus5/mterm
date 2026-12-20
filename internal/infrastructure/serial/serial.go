// Package serial validates serial-port settings and coordinates exclusive
// access and a single read loop. Device I/O is injected so the lifecycle can
// be tested without hardware and so the UI can adapt platform-specific
// termios code without changing the ownership rules.
package serial

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	// ErrInvalidConfig is returned for an unsupported serial parameter.
	ErrInvalidConfig = errors.New("串口参数无效")
	// ErrPortBusy means another owner holds the device lock.
	ErrPortBusy = errors.New("串口已被占用")
	// ErrClosed means an operation was attempted after Close.
	ErrClosed = errors.New("串口已关闭")
	// ErrNoPort means the opener did not return a device.
	ErrNoPort = errors.New("串口打开器未返回设备")
)

// Parity is a serial parity mode.
type Parity string

const (
	// ParityNone disables parity.
	ParityNone Parity = "none"
	// ParityOdd uses odd parity.
	ParityOdd Parity = "odd"
	// ParityEven uses even parity.
	ParityEven Parity = "even"
)

// Config describes a device and its line parameters.
type Config struct {
	Device   string
	Baud     int
	DataBits int
	Parity   Parity
	StopBits int
	// LockTimeout bounds acquisition of the exclusive device lock. Zero means
	// try once without waiting.
	LockTimeout time.Duration
}

// Validate checks every parameter before any device is opened. Supported
// combinations are conservative and intentionally explicit.
func (c Config) Validate() error {
	if c.Device == "" || strings.ContainsRune(c.Device, 0) || strings.ContainsFunc(c.Device, unicode.IsControl) {
		return fmt.Errorf("%w: 设备路径为空或含控制字符", ErrInvalidConfig)
	}
	if !strings.HasPrefix(c.Device, "/dev/") {
		return fmt.Errorf("%w: 设备必须是 /dev/ 下的路径", ErrInvalidConfig)
	}
	switch c.Baud {
	case 300, 600, 1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200, 230400, 460800, 921600:
	default:
		return fmt.Errorf("%w: 不支持的波特率 %d", ErrInvalidConfig, c.Baud)
	}
	switch c.DataBits {
	case 5, 6, 7, 8:
	default:
		return fmt.Errorf("%w: 数据位必须是 5-8，收到 %d", ErrInvalidConfig, c.DataBits)
	}
	switch c.Parity {
	case ParityNone, ParityOdd, ParityEven:
	default:
		return fmt.Errorf("%w: 校验位必须是 none/odd/even，收到 %q", ErrInvalidConfig, c.Parity)
	}
	if c.StopBits != 1 && c.StopBits != 2 {
		return fmt.Errorf("%w: 停止位必须是 1 或 2，收到 %d", ErrInvalidConfig, c.StopBits)
	}
	if c.LockTimeout < 0 {
		return fmt.Errorf("%w: 锁超时不能为负数", ErrInvalidConfig)
	}
	return nil
}

// Locker acquires exclusive ownership of a device path. TryLock must not block;
// Lock may wait until timeout or ctx cancellation. Unlock must be idempotent.
type Locker interface {
	TryLock(path string) (Unlocker, error)
	Lock(ctx context.Context, path string, timeout time.Duration) (Unlocker, error)
}

// Unlocker releases one acquired device lock.
type Unlocker interface {
	Unlock() error
}

// Opener opens the device after the lock was acquired.
type Opener func(ctx context.Context, cfg Config) (io.ReadWriteCloser, error)

// ReadFunc receives bytes from the single device read loop. It must return
// promptly; a slow callback delays subsequent reads.
type ReadFunc func([]byte)

// Port owns the lock, device and read goroutine.
type Port struct {
	cfg    Config
	dev    io.ReadWriteCloser
	unlock Unlocker

	mu        sync.Mutex
	writeMu   sync.Mutex
	closed    bool
	cancel    context.CancelFunc
	readDone  chan struct{}
	readErr   error
	closeErr  error
	closeOnce sync.Once
	closeDone chan struct{}
}

// Open validates cfg, acquires its exclusive lock and opens the device. It
// does not start reading until StartRead. If the opener fails, the lock is
// released before returning.
func Open(ctx context.Context, cfg Config, locker Locker, open Opener) (*Port, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if locker == nil {
		return nil, errors.New("缺少串口独占锁")
	}
	if open == nil {
		return nil, errors.New("缺少串口打开器")
	}
	var (
		u   Unlocker
		err error
	)
	if cfg.LockTimeout > 0 {
		u, err = locker.Lock(ctx, cfg.Device, cfg.LockTimeout)
	} else {
		u, err = locker.TryLock(cfg.Device)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("等待串口独占锁: %w", err)
		}
		return nil, fmt.Errorf("%w: %s: %w", ErrPortBusy, cfg.Device, err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: 锁实现返回空句柄", ErrPortBusy)
	}
	dev, err := open(ctx, cfg)
	if err != nil {
		_ = u.Unlock()
		return nil, fmt.Errorf("打开串口 %s: %w", cfg.Device, err)
	}
	if dev == nil {
		_ = u.Unlock()
		return nil, ErrNoPort
	}
	return &Port{cfg: cfg, dev: dev, unlock: u, readDone: make(chan struct{}), closeDone: make(chan struct{})}, nil
}

// StartRead launches exactly one read goroutine. Close terminates it by
// closing the injected device. Calling StartRead more than once is an error.
func (p *Port) StartRead(emit ReadFunc) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrClosed
	}
	if p.cancel != nil {
		return errors.New("串口读协程已经启动")
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go p.readLoop(ctx, emit)
	return nil
}

func (p *Port) readLoop(ctx context.Context, emit ReadFunc) {
	defer close(p.readDone)
	buf := make([]byte, 4096)
	for {
		n, err := p.dev.Read(buf)
		if n > 0 && emit != nil {
			chunk := append([]byte(nil), buf[:n]...)
			emit(chunk)
		}
		if err != nil {
			p.mu.Lock()
			if !p.closed {
				p.readErr = err
			}
			p.mu.Unlock()
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
	}
}

// Write writes one buffer to the device. Serial writes are serialized.
func (p *Port) Write(b []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrClosed
	}
	p.mu.Unlock()
	return p.dev.Write(b)
}

// Config returns the validated parameters.
func (p *Port) Config() Config { return p.cfg }

// ReadError returns the read-loop failure, excluding the normal close path.
func (p *Port) ReadError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readErr
}

// Close closes the device, waits for the read goroutine and releases the
// exclusive lock. It is idempotent and returns the first cleanup error.
func (p *Port) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		cancel := p.cancel
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		var errs []error
		if err := p.dev.Close(); err != nil {
			errs = append(errs, fmt.Errorf("关闭串口设备: %w", err))
		}
		if cancel != nil {
			<-p.readDone
		}
		if err := p.unlock.Unlock(); err != nil {
			errs = append(errs, fmt.Errorf("释放串口锁: %w", err))
		}
		p.mu.Lock()
		p.closeErr = errors.Join(errs...)
		p.mu.Unlock()
		close(p.closeDone)
	})
	<-p.closeDone
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closeErr
}

// MemoryLocker is a concurrency-safe path lock useful in tests and for
// process-wide protection around an OS lock implementation.
type MemoryLocker struct {
	mu    sync.Mutex
	paths map[string]bool
}

// NewMemoryLocker returns an empty locker.
func NewMemoryLocker() *MemoryLocker { return &MemoryLocker{paths: map[string]bool{}} }

func (l *MemoryLocker) TryLock(path string) (Unlocker, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paths[path] {
		return nil, ErrPortBusy
	}
	l.paths[path] = true
	return &memoryUnlock{locker: l, path: path}, nil
}

func (l *MemoryLocker) Lock(ctx context.Context, path string, timeout time.Duration) (Unlocker, error) {
	deadline := time.Now().Add(timeout)
	for {
		u, err := l.TryLock(path)
		if err == nil {
			return u, nil
		}
		if timeout <= 0 || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

type memoryUnlock struct {
	locker *MemoryLocker
	path   string
	once   sync.Once
}

func (u *memoryUnlock) Unlock() error {
	u.once.Do(func() {
		u.locker.mu.Lock()
		delete(u.locker.paths, u.path)
		u.locker.mu.Unlock()
	})
	return nil
}
