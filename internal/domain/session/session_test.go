package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeCloser struct{ closed atomic.Bool }

func (c *fakeCloser) Close() error { c.closed.Store(true); return nil }

func TestOpenConnectsAndCloses(t *testing.T) {
	s := New("h1", Options{})
	conn := &fakeCloser{}
	var changed []Snapshot
	var changesMu sync.Mutex
	s.opt.OnChange = func(sn Snapshot) {
		changesMu.Lock()
		changed = append(changed, sn)
		changesMu.Unlock()
	}
	s.Open(context.Background(), func(context.Context) (Closer, time.Duration, error) {
		return conn, 12 * time.Millisecond, nil
	})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && s.Snapshot().State != Connected {
		time.Sleep(time.Millisecond)
	}
	if got := s.Snapshot(); got.State != Connected || got.Latency != 12*time.Millisecond {
		t.Fatalf("snapshot = %+v", got)
	}
	changesMu.Lock()
	changes := len(changed)
	changesMu.Unlock()
	if changes < 2 {
		t.Fatalf("changes = %d", changes)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !conn.closed.Load() {
		t.Fatal("connection was not closed")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
}

func TestReconnectStopsAtLimit(t *testing.T) {
	s := New("h1", Options{Reconnect: true, Max: 3, Base: 2 * time.Millisecond, MaxDelay: 5 * time.Millisecond})
	var opens atomic.Int32
	s.Open(context.Background(), func(context.Context) (Closer, time.Duration, error) {
		opens.Add(1)
		return nil, 0, errors.New("dial failed")
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sn := s.Snapshot()
		if sn.State == Failed && sn.Err != nil && opens.Load() >= 4 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	sn := s.Snapshot()
	if sn.State != Failed || sn.Err == nil {
		t.Fatalf("snapshot = %+v", sn)
	}
	if got := opens.Load(); got != 4 {
		t.Fatalf("opens = %d, want 4 (initial + 3 reconnects)", got)
	}
}

func TestCancelStopsRetry(t *testing.T) {
	s := New("h1", Options{Reconnect: true, Max: 100, Base: 50 * time.Millisecond, MaxDelay: 50 * time.Millisecond})
	var opens atomic.Int32
	s.Open(context.Background(), func(context.Context) (Closer, time.Duration, error) {
		opens.Add(1)
		return nil, 0, errors.New("dial failed")
	})
	deadline := time.Now().Add(time.Second)
	for opens.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	s.Cancel(errors.New("user canceled"))
	n := opens.Load()
	time.Sleep(120 * time.Millisecond)
	if got := opens.Load(); got != n {
		t.Fatalf("opens after cancel = %d, want %d", got, n)
	}
	if sn := s.Snapshot(); sn.State != Disconnected {
		t.Fatalf("state = %s", sn.State)
	}
}

func TestSetConnectedReplacesOldConnection(t *testing.T) {
	s := New("h1", Options{})
	first := &fakeCloser{}
	second := &fakeCloser{}
	s.SetConnected(first, time.Second)
	s.SetConnected(second, 2*time.Second)
	if !first.closed.Load() {
		t.Fatal("old connection not closed")
	}
	if second.closed.Load() {
		t.Fatal("new connection closed")
	}
	_ = s.Close()
	if !second.closed.Load() {
		t.Fatal("new connection not closed")
	}
}

func TestConcurrentOpenIsIdempotent(t *testing.T) {
	s := New("h1", Options{})
	release := make(chan struct{})
	var opens atomic.Int32
	open := func(context.Context) (Closer, time.Duration, error) {
		opens.Add(1)
		<-release
		return &fakeCloser{}, 0, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.Open(context.Background(), open) }()
	}
	wg.Wait()
	close(release)
	deadline := time.Now().Add(time.Second)
	for s.Snapshot().State != Connected && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := opens.Load(); got != 1 {
		t.Fatalf("opens = %d, want 1", got)
	}
}
