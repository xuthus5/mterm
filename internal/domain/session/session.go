// Package session owns the lifecycle of one tab's SSH session: its
// observable state, the dial attempt, and bounded automatic reconnects.
// It contains no UI and no MyGo types so that the policy is testable.
package session

import (
	"context"
	"errors"
	"sync"
	"time"
)

// State is the state of a session tab.
type State string

const (
	Idle          State = "idle"
	Connecting    State = "connecting"
	Connected     State = "connected"
	Disconnecting State = "disconnecting"
	Disconnected  State = "disconnected"
	Failed        State = "failed"
)

// Snapshot is an immutable view of a session for the UI.
type Snapshot struct {
	Key       string
	State     State
	Err       error
	ExitCode  int
	Latency   time.Duration
	Attempt   int
	RetryWait time.Duration
}

// Opener establishes one connection. The returned Closer must stop the
// underlying resources and is called when the session is closed or a
// reconnect replaces it.
type Opener func(ctx context.Context) (Closer, time.Duration, error)

// Closer releases the resources of one connection.
type Closer interface {
	Close() error
}

// Options configures automatic reconnect policy.
type Options struct {
	Reconnect bool
	Max       int
	Base      time.Duration
	MaxDelay  time.Duration
	// OnChange is called outside the manager lock after every observable
	// change. It may be called from any goroutine.
	OnChange func(Snapshot)
}

// Session is one tab's connection state.
type Session struct {
	key string
	opt Options

	mu      sync.Mutex
	state   State
	err     error
	exit    int
	latency time.Duration
	attempt int
	retry   time.Duration
	conn    Closer
	cancel  context.CancelFunc
	closed  bool
	gen     int
}

// New returns an idle session.
func New(key string, opt Options) *Session {
	if opt.Max <= 0 {
		opt.Max = 5
	}
	if opt.Base <= 0 {
		opt.Base = time.Second
	}
	if opt.MaxDelay <= 0 {
		opt.MaxDelay = 30 * time.Second
	}
	return &Session{key: key, opt: opt, state: Idle}
}

// Snapshot returns the current state.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Session) snapshotLocked() Snapshot {
	return Snapshot{Key: s.key, State: s.state, Err: s.err, ExitCode: s.exit, Latency: s.latency,
		Attempt: s.attempt, RetryWait: s.retry}
}

func (s *Session) changed() {
	s.mu.Lock()
	snap := s.snapshotLocked()
	fn := s.opt.OnChange
	s.mu.Unlock()
	if fn != nil {
		fn(snap)
	}
}

// Open starts a dial attempt, or is a no-op while connecting/connected.
func (s *Session) Open(ctx context.Context, open Opener) {
	s.mu.Lock()
	if s.state == Connecting || s.state == Connected || s.closed {
		s.mu.Unlock()
		return
	}
	s.gen++
	gen := s.gen
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.state = Connecting
	s.err = nil
	s.exit = 0
	s.retry = 0
	s.attempt = 0
	s.mu.Unlock()
	s.changed()
	go s.run(runCtx, gen, open)
}

func (s *Session) run(ctx context.Context, gen int, open Opener) {
	for {
		conn, latency, err := open(ctx)
		if err != nil {
			s.mu.Lock()
			if s.gen != gen || s.closed {
				s.mu.Unlock()
				return
			}
			s.err = err
			s.state = Failed
			reconnect := s.opt.Reconnect && ctx.Err() == nil
			s.mu.Unlock()
			s.changed()
			if reconnect && !s.schedule(ctx, gen, open) {
				return
			}
			return
		}
		s.mu.Lock()
		if s.gen != gen || s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conn = conn
		s.state = Connected
		s.err = nil
		s.latency = latency
		s.retry = 0
		s.mu.Unlock()
		s.changed()
		return
	}
}

// schedule waits with bounded exponential backoff, then retries. It
// returns false when the session was closed or canceled.
func (s *Session) schedule(ctx context.Context, gen int, open Opener) bool {
	s.mu.Lock()
	if s.gen != gen || s.closed || !s.opt.Reconnect {
		s.mu.Unlock()
		return false
	}
	if s.attempt >= s.opt.Max {
		s.state = Failed
		s.err = errors.New("自动重连已达上限，请手动重连")
		s.mu.Unlock()
		s.changed()
		return false
	}
	s.attempt++
	delay := s.opt.Base << (s.attempt - 1)
	if delay > s.opt.MaxDelay || delay <= 0 {
		delay = s.opt.MaxDelay
	}
	s.retry = delay
	s.state = Connecting
	s.mu.Unlock()
	s.changed()

	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	}
	s.mu.Lock()
	if s.gen != gen || s.closed {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	go s.run(ctx, gen, open)
	return true
}

// SetConnected records a connection the caller established itself.
func (s *Session) SetConnected(conn Closer, latency time.Duration) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	old := s.conn
	s.conn = conn
	s.state = Connected
	s.err = nil
	s.exit = 0
	s.latency = latency
	s.retry = 0
	s.mu.Unlock()
	if old != nil && old != conn {
		_ = old.Close()
	}
	s.changed()
}

// Ended records a remote end and optionally schedules a reconnect.
func (s *Session) Ended(code int, err error, go2 func(Opener), open Opener) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	old := s.conn
	s.conn = nil
	s.exit = code
	if err != nil {
		s.err = err
	} else {
		s.err = nil
	}
	s.state = Disconnected
	reconnect := s.opt.Reconnect
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.changed()
	if reconnect {
		s.mu.Lock()
		gen := s.gen
		s.mu.Unlock()
		_ = gen
		if go2 != nil {
			go2(open)
		}
	}
}

// Fail records a failure.
func (s *Session) Fail(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	old := s.conn
	s.conn = nil
	s.state = Failed
	s.err = err
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.changed()
}

// Cancel stops a dial or an active session and marks it disconnected.
func (s *Session) Cancel(reason error) {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	old := s.conn
	s.conn = nil
	s.state = Disconnected
	if reason != nil {
		s.err = reason
	}
	s.gen++
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.changed()
}

// Close ends the session and makes later calls no-ops.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	old := s.conn
	s.conn = nil
	s.state = Disconnected
	s.gen++
	s.mu.Unlock()
	var err error
	if old != nil {
		err = old.Close()
	}
	s.changed()
	return err
}
