package serial

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pipeDevice struct {
	read  *io.PipeReader
	write *io.PipeWriter
	once  sync.Once
}

func newPipeDevice() *pipeDevice {
	r, w := io.Pipe()
	return &pipeDevice{read: r, write: w}
}
func (d *pipeDevice) Read(p []byte) (int, error)  { return d.read.Read(p) }
func (d *pipeDevice) Write(p []byte) (int, error) { return d.write.Write(p) }
func (d *pipeDevice) Close() error {
	var err error
	d.once.Do(func() {
		_ = d.write.Close()
		err = d.read.Close()
	})
	return err
}

func validConfig() Config {
	return Config{Device: "/dev/ttyUSB0", Baud: 115200, DataBits: 8, Parity: ParityNone, StopBits: 1}
}

func TestConfigValidation(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Config)
	}{
		{"empty device", func(c *Config) { c.Device = "" }},
		{"relative device", func(c *Config) { c.Device = "ttyUSB0" }},
		{"control device", func(c *Config) { c.Device = "/dev/ttyUSB0\n" }},
		{"bad baud", func(c *Config) { c.Baud = 12345 }},
		{"bad data bits", func(c *Config) { c.DataBits = 9 }},
		{"bad parity", func(c *Config) { c.Parity = "mark" }},
		{"bad stop bits", func(c *Config) { c.StopBits = 0 }},
		{"negative timeout", func(c *Config) { c.LockTimeout = -time.Second }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.edit(&cfg)
			if err := cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	if err := validConfig().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRejectsBusyPortAndReleasesOnFailure(t *testing.T) {
	locker := NewMemoryLocker()
	dev := newPipeDevice()
	cfg := validConfig()
	p, err := Open(context.Background(), cfg, locker, func(context.Context, Config) (io.ReadWriteCloser, error) { return dev, nil })
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(context.Background(), cfg, locker, func(context.Context, Config) (io.ReadWriteCloser, error) {
		t.Fatal("opener must not run while port is busy")
		return nil, nil
	})
	if !errors.Is(err, ErrPortBusy) {
		t.Fatalf("err=%v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	dev2 := newPipeDevice()
	p2, err := Open(context.Background(), cfg, locker, func(context.Context, Config) (io.ReadWriteCloser, error) { return dev2, nil })
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	_ = p2.Close()

	_, err = Open(context.Background(), cfg, locker, func(context.Context, Config) (io.ReadWriteCloser, error) { return nil, errors.New("no device") })
	if err == nil {
		t.Fatal("expected open error")
	}
	p3, err := Open(context.Background(), cfg, locker, func(context.Context, Config) (io.ReadWriteCloser, error) { return newPipeDevice(), nil })
	if err != nil {
		t.Fatalf("lock not released after open failure: %v", err)
	}
	_ = p3.Close()
}

func TestCloseStopsReadLoopAndIsIdempotent(t *testing.T) {
	locker := NewMemoryLocker()
	dev := newPipeDevice()
	p, err := Open(context.Background(), validConfig(), locker, func(context.Context, Config) (io.ReadWriteCloser, error) { return dev, nil })
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int64
	done := make(chan struct{})
	if err := p.StartRead(func(b []byte) {
		reads.Add(int64(len(b)))
		close(done)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dev.write.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("read callback did not run")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if reads.Load() != 4 {
		t.Fatalf("reads=%d", reads.Load())
	}
	if err := p.StartRead(nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("start after close: %v", err)
	}
	if _, err := p.Write([]byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
	if _, err := Open(context.Background(), validConfig(), locker, func(context.Context, Config) (io.ReadWriteCloser, error) {
		return newPipeDevice(), nil
	}); err != nil {
		t.Fatalf("lock not released: %v", err)
	}
}

func TestLockTimeoutHonorsContext(t *testing.T) {
	locker := NewMemoryLocker()
	u, err := locker.TryLock("/dev/ttyS0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = locker.Lock(ctx, "/dev/ttyS0", time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}

func TestConcurrentCloseIsIdempotent(t *testing.T) {
	dev := newPipeDevice()
	p, err := Open(context.Background(), validConfig(), NewMemoryLocker(), func(context.Context, Config) (io.ReadWriteCloser, error) { return dev, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := p.StartRead(nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- p.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

type serializedDevice struct {
	mu      sync.Mutex
	current int
	max     int
}

func (d *serializedDevice) Read([]byte) (int, error) { return 0, io.EOF }
func (d *serializedDevice) Close() error             { return nil }
func (d *serializedDevice) Write(p []byte) (int, error) {
	d.mu.Lock()
	d.current++
	if d.current > d.max {
		d.max = d.current
	}
	d.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	d.mu.Lock()
	d.current--
	d.mu.Unlock()
	return len(p), nil
}

func TestWritesAreSerialized(t *testing.T) {
	dev := &serializedDevice{}
	p, err := Open(context.Background(), validConfig(), NewMemoryLocker(), func(context.Context, Config) (io.ReadWriteCloser, error) { return dev, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Write([]byte("x")); err != nil {
				t.Errorf("write: %v", err)
			}
		}()
	}
	wg.Wait()
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if dev.max != 1 {
		t.Fatalf("max concurrent writes=%d", dev.max)
	}
}
