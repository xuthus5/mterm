package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

type fakeClient struct {
	target string

	mu       sync.Mutex
	listener net.Listener
	dialed   []string
}

func (c *fakeClient) Dial(network, addr string) (net.Conn, error) {
	c.mu.Lock()
	c.dialed = append(c.dialed, addr)
	target := c.target
	c.mu.Unlock()
	if target == "" {
		target = addr
	}
	return net.Dial(network, target)
}

func (c *fakeClient) Listen(network, addr string) (net.Listener, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listener != nil {
		return c.listener, nil
	}
	ln, err := net.Listen(network, "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	c.listener = ln
	return ln, nil
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		warning bool
		err     bool
	}{
		{"local", Config{ID: "a", Protocol: Local, ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "db", TargetPort: 5432}, false, false},
		{"default loopback", Config{ID: "a", Protocol: SOCKS5, ListenPort: 1080}, false, false},
		{"exposed", Config{ID: "a", Protocol: Local, ListenHost: "192.0.2.10", ListenPort: 8080, TargetHost: "db", TargetPort: 5432}, true, false},
		{"wildcard exposed", Config{ID: "a", Protocol: Local, ListenHost: "0.0.0.0", ListenPort: 8080, TargetHost: "db", TargetPort: 5432}, true, false},
		{"bad protocol", Config{ID: "a", Protocol: "udp", ListenPort: 1, TargetHost: "x", TargetPort: 1}, false, true},
		{"bad listen port", Config{ID: "a", Protocol: Local, ListenPort: 0, TargetHost: "x", TargetPort: 1}, false, true},
		{"bad target port", Config{ID: "a", Protocol: Local, ListenPort: 1, TargetHost: "x", TargetPort: 65536}, false, true},
		{"empty target", Config{ID: "a", Protocol: Local, ListenPort: 1, TargetPort: 1}, false, true},
		{"control host", Config{ID: "a", Protocol: Local, ListenHost: "127.0.0.1\n", ListenPort: 1, TargetHost: "x", TargetPort: 1}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, err := tt.cfg.Validate()
			if (err != nil) != tt.err {
				t.Fatalf("err=%v, wantErr=%v", err, tt.err)
			}
			if (w != nil) != tt.warning {
				t.Fatalf("warning=%v, want=%v", w, tt.warning)
			}
		})
	}
}

func TestExposedListenerRequiresConfirmation(t *testing.T) {
	m := NewManager(&fakeClient{}, nil)
	defer m.Close()
	_, err := m.Start(context.Background(), Config{ID: "x", Protocol: Local, ListenHost: "0.0.0.0", ListenPort: freePort(t), TargetHost: "127.0.0.1", TargetPort: freePort(t)})
	if !errors.Is(err, ErrExposureConfirmation) {
		t.Fatalf("err=%v", err)
	}
}

func TestLocalForwardLifecycleAndIdempotentStop(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	port := freePort(t)
	client := &fakeClient{target: echoAddr}
	m := NewManager(client, nil)
	tun, err := m.Start(context.Background(), Config{ID: "local", Protocol: Local, ListenPort: port, TargetHost: "ignored", TargetPort: 22})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo=%q err=%v", buf, err)
	}
	if snap := tun.Snapshot(); snap.State != StateRunning || snap.ID != "local" {
		t.Fatalf("snapshot=%+v", snap)
	}
	if err := tun.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := tun.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
	if snap := tun.Snapshot(); snap.State != StateStopped || snap.Conns != 0 {
		t.Fatalf("snapshot=%+v", snap)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listener not released: %v", err)
	}
	_ = ln.Close()
}

func TestRemoteForwardAndManagerClose(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	client := &fakeClient{}
	m := NewManager(client, nil)
	cfg := Config{ID: "remote", Protocol: Remote, ListenHost: "127.0.0.1", ListenPort: 12345, TargetHost: hostOf(t, echoAddr), TargetPort: portOf(t, echoAddr), ConfirmExposed: true}
	if _, err := m.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	ln := client.listener
	client.mu.Unlock()
	if ln == nil {
		t.Fatal("remote listener was not created")
	}
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = conn.Write([]byte("remote"))
	buf := make([]byte, 6)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "remote" {
		t.Fatalf("echo=%q err=%v", buf, err)
	}
	_ = conn.Close()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	snaps := m.Snapshots()
	if len(snaps) != 1 || snaps[0].State != StateStopped {
		t.Fatalf("snapshots=%+v", snaps)
	}
}

func TestSOCKS5Connect(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	port := freePort(t)
	client := &fakeClient{target: echoAddr}
	m := NewManager(client, nil)
	tun, err := m.Start(context.Background(), Config{ID: "socks", Protocol: SOCKS5, ListenPort: port})
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Stop()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil || greeting != [2]byte{5, 0} {
		t.Fatalf("greeting=%v err=%v", greeting, err)
	}
	req := []byte{5, 1, 0, 3, byte(len("example.test"))}
	req = append(req, []byte("example.test")...)
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], 22)
	req = append(req, p[:]...)
	if _, err := conn.Write(req); err != nil {
		t.Fatal(err)
	}
	var reply [10]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("reply=%v", reply)
	}
	_, _ = conn.Write([]byte("socks"))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "socks" {
		t.Fatalf("echo=%q err=%v", buf, err)
	}
}

func TestStopClosesActiveForwardConnections(t *testing.T) {
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer targetLn.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := targetLn.Accept()
		accepted <- c
	}()
	port := freePort(t)
	m := NewManager(&fakeClient{target: targetLn.Addr().String()}, nil)
	tun, err := m.Start(context.Background(), Config{ID: "stop", Protocol: Local, ListenPort: port, TargetHost: "x", TargetPort: 1})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var target net.Conn
	select {
	case target = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("target was not dialed")
	}
	if err := tun.Stop(); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("client connection still open after Stop")
	}
	_ = target.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := target.Read(buf); err == nil {
		t.Fatal("target connection still open after Stop")
	}
	_ = target.Close()
}

func TestManagerRejectsRunnerAndClosed(t *testing.T) {
	m := NewManager(&fakeClient{}, nil)
	cfg := Config{ID: "x", Protocol: SOCKS5, ListenPort: freePort(t)}
	if _, err := m.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), cfg); err == nil {
		t.Fatal("expected duplicate ID error")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.ID = "y"
	if _, err := m.Start(context.Background(), cfg); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("err=%v", err)
	}
}

func TestStartFailureIsVisibleAndStopIsIdempotent(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	m := NewManager(&fakeClient{target: "127.0.0.1:1"}, nil)
	tun, err := m.Start(context.Background(), Config{ID: "bad", Protocol: Local, ListenPort: port, TargetHost: "127.0.0.1", TargetPort: 1})
	if err == nil {
		t.Fatal("expected bind failure")
	}
	snap := tun.Snapshot()
	if snap.State != StateError || snap.Error == "" {
		t.Fatalf("snapshot=%+v", snap)
	}
	if err := tun.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := tun.Stop(); err != nil {
		t.Fatal(err)
	}
	if snap := tun.Snapshot(); snap.State != StateStopped {
		t.Fatalf("snapshot=%+v", snap)
	}
}

func TestManagerRejectsMissingClient(t *testing.T) {
	m := NewManager(nil, nil)
	if _, err := m.Start(context.Background(), Config{ID: "x", Protocol: SOCKS5, ListenPort: freePort(t)}); err == nil {
		t.Fatal("expected missing-client error")
	}
}

func TestContextCancellationStopsTunnel(t *testing.T) {
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	m := NewManager(&fakeClient{target: "127.0.0.1:1"}, nil)
	tun, err := m.Start(ctx, Config{ID: "ctx", Protocol: SOCKS5, ListenPort: port})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tun.Snapshot().State == StateStopped {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap := tun.Snapshot(); snap.State != StateStopped {
		t.Fatalf("snapshot=%+v", snap)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listener not released: %v", err)
	}
	_ = ln.Close()
}

func echoServer(t *testing.T) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String(), func() {
		close(done)
		_ = ln.Close()
		wg.Wait()
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func hostOf(t *testing.T, addr string) string {
	t.Helper()
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return host
}

func portOf(t *testing.T, addr string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
