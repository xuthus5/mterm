// Package tunnel manages local, remote and SOCKS5 port forwards over an
// injected SSH-like client. It owns listeners and every connection created by
// a forward so Stop can release all resources deterministically.
package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidConfig means a protocol, address or port is invalid.
	ErrInvalidConfig = errors.New("隧道配置无效")
	// ErrExposureConfirmation means a non-loopback listener was not explicitly
	// confirmed.
	ErrExposureConfirmation = errors.New("监听非 loopback 地址需要显式确认")
	// ErrUnsupportedProtocol is returned for an unknown forward type.
	ErrUnsupportedProtocol = errors.New("不支持的隧道协议")
	// ErrAlreadyStarted means Start was called more than once.
	ErrAlreadyStarted = errors.New("隧道已经启动")
	// ErrManagerClosed means Start was called after Manager.Close.
	ErrManagerClosed = errors.New("隧道管理器已关闭")
	// ErrRemoteUnsupported means the injected client cannot create a remote
	// listener.
	ErrRemoteUnsupported = errors.New("SSH 客户端不支持远程监听")
)

// Protocol selects the forwarding mode.
type Protocol string

const (
	// Local is ssh -L: listen locally and dial the target through the client.
	Local Protocol = "local"
	// Remote is ssh -R: listen on the client side and dial a local target.
	Remote Protocol = "remote"
	// SOCKS5 is ssh -D: expose a local SOCKS5 CONNECT proxy through the client.
	SOCKS5 Protocol = "socks5"
)

// State is the externally visible tunnel state.
type State string

const (
	// StateStopped means no listener or active connection remains.
	StateStopped State = "stopped"
	// StateRunning means the listener is accepting connections.
	StateRunning State = "running"
	// StateError means startup or the accept loop failed.
	StateError State = "error"
)

// Client is the SSH transport used for local and SOCKS5 forwards. Dial must
// return a new independent stream for each call.
type Client interface {
	Dial(network, addr string) (net.Conn, error)
}

// RemoteClient additionally exposes ssh.Client.Listen for remote forwards.
type RemoteClient interface {
	Client
	Listen(network, addr string) (net.Listener, error)
}

// LocalDialer dials targets used by remote forwards. It defaults to net.Dialer.
type LocalDialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Config describes one forward. ListenHost defaults to 127.0.0.1. Ports are
// always explicit for local/remote; Target may be host:port for SOCKS5 mode.
type Config struct {
	ID             string
	ProfileID      string
	Name           string
	Protocol       Protocol
	ListenHost     string
	ListenPort     int
	TargetHost     string
	TargetPort     int
	ConfirmExposed bool
}

// Warning is returned by Validate for a non-loopback listener. Start refuses
// the configuration unless ConfirmExposed is true.
type Warning struct {
	ListenAddress string
}

func (w Warning) Error() string {
	return fmt.Sprintf("隧道将监听非 loopback 地址 %s，网络上的其他主机可能访问该端口", w.ListenAddress)
}

// Snapshot is an immutable observation for UI rendering.
type Snapshot struct {
	ID        string
	ProfileID string
	Name      string
	Protocol  Protocol
	State     State
	Listen    string
	Target    string
	Error     string
	Conns     int
}

// Validate checks all addresses and ports. It returns Warning when a listener
// would be exposed beyond loopback; callers should show it and ask the user to
// set ConfirmExposed.
func (c Config) Validate() (warning *Warning, err error) {
	if c.ID == "" {
		return nil, fmt.Errorf("%w: 隧道 ID 为空", ErrInvalidConfig)
	}
	if !validPort(c.ListenPort) {
		return nil, fmt.Errorf("%w: 监听端口 %d 超出 1-65535", ErrInvalidConfig, c.ListenPort)
	}
	host := c.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	if err := validateHost(host); err != nil {
		return nil, err
	}
	switch c.Protocol {
	case Local, Remote, SOCKS5:
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedProtocol, c.Protocol)
	}
	if c.Protocol != SOCKS5 {
		if err := validateHost(c.TargetHost); err != nil {
			return nil, err
		}
		if !validPort(c.TargetPort) {
			return nil, fmt.Errorf("%w: 目标端口 %d 超出 1-65535", ErrInvalidConfig, c.TargetPort)
		}
	}
	if !isLoopback(host) {
		warning = &Warning{ListenAddress: net.JoinHostPort(host, strconv.Itoa(c.ListenPort))}
	}
	return warning, nil
}

// Manager owns any number of tunnels that share one client. It does not spawn
// background work until Start is called.
type Manager struct {
	client Client
	local  LocalDialer

	mu      sync.Mutex
	tunnels map[string]*Tunnel
	closed  bool
}

// NewManager returns a manager for client. A nil local dialer uses net.Dialer.
func NewManager(client Client, local LocalDialer) *Manager {
	if local == nil {
		local = &net.Dialer{Timeout: 15 * time.Second}
	}
	return &Manager{client: client, local: local, tunnels: map[string]*Tunnel{}}
}

// Start validates cfg, starts its listener and registers it. IDs must be
// unique. On listener error a stopped Tunnel with the error is returned so the
// UI can show the failure.
func (m *Manager) Start(ctx context.Context, cfg Config) (*Tunnel, error) {
	if m == nil {
		return nil, errors.New("隧道管理器为空")
	}
	if m.client == nil {
		return nil, errors.New("缺少 SSH 客户端")
	}
	warning, err := cfg.Validate()
	if err != nil {
		return nil, err
	}
	if warning != nil && !cfg.ConfirmExposed {
		return nil, fmt.Errorf("%w: %v", ErrExposureConfirmation, warning)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if _, exists := m.tunnels[cfg.ID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("隧道 ID %q 已存在", cfg.ID)
	}
	t := newTunnel(cfg, m.client, m.local)
	m.tunnels[cfg.ID] = t
	m.mu.Unlock()
	if err := t.Start(ctx); err != nil {
		return t, err
	}
	return t, nil
}

// Get returns a registered tunnel by ID.
func (m *Manager) Get(id string) (*Tunnel, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tunnels[id]
	return t, ok
}

// Stop stops a tunnel by ID. Unknown or already-stopped IDs are a successful
// no-op, which makes repeated UI stop actions idempotent.
func (m *Manager) Stop(id string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	t := m.tunnels[id]
	m.mu.Unlock()
	if t == nil {
		return nil
	}
	return t.Stop()
}

// Remove stops a tunnel and forgets it, allowing the same ID to be started
// again later.
func (m *Manager) Remove(id string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	t := m.tunnels[id]
	if t != nil {
		delete(m.tunnels, id)
	}
	m.mu.Unlock()
	if t == nil {
		return nil
	}
	return t.Stop()
}

// Snapshots returns every registered tunnel in stable ID order.
func (m *Manager) Snapshots() []Snapshot {
	m.mu.Lock()
	out := make([]Snapshot, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		out = append(out, t.Snapshot())
	}
	m.mu.Unlock()
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Close stops every tunnel. It is idempotent and safe to call concurrently.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	tunnels := make([]*Tunnel, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		tunnels = append(tunnels, t)
	}
	m.mu.Unlock()
	var errs []error
	for _, t := range tunnels {
		if err := t.Stop(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Tunnel is one running or failed forward.
type Tunnel struct {
	cfg    Config
	client Client
	local  LocalDialer

	mu       sync.Mutex
	state    State
	err      error
	listener net.Listener
	conns    map[net.Conn]struct{}
	started  bool
	stopping bool
	wg       sync.WaitGroup
	stopOnce sync.Once
	stopDone chan struct{}
}

func newTunnel(cfg Config, client Client, local LocalDialer) *Tunnel {
	return &Tunnel{cfg: cfg, client: client, local: local, state: StateStopped,
		conns: map[net.Conn]struct{}{}, stopDone: make(chan struct{})}
}

// Start opens the listener and begins accepting. It is not idempotent.
func (t *Tunnel) Start(ctx context.Context) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return ErrAlreadyStarted
	}
	t.started = true
	t.state = StateRunning
	t.err = nil
	t.mu.Unlock()
	var (
		ln  net.Listener
		err error
	)
	switch t.cfg.Protocol {
	case Local, SOCKS5:
		ln, err = net.Listen("tcp", t.listenAddress())
	case Remote:
		rc, ok := t.client.(RemoteClient)
		if !ok {
			err = ErrRemoteUnsupported
		} else {
			ln, err = rc.Listen("tcp", t.listenAddress())
		}
	default:
		err = ErrUnsupportedProtocol
	}
	if err != nil {
		t.fail(fmt.Errorf("启动隧道监听: %w", err))
		return t.Error()
	}
	t.mu.Lock()
	if t.stopping {
		t.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	t.listener = ln
	t.wg.Add(1)
	t.mu.Unlock()
	go t.acceptLoop(ctx, ln)
	go func() {
		select {
		case <-ctx.Done():
			_ = t.Stop()
		case <-t.stopDone:
		}
	}()
	return nil
}

func (t *Tunnel) listenAddress() string {
	host := t.cfg.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	return net.JoinHostPort(host, strconv.Itoa(t.cfg.ListenPort))
}

func (t *Tunnel) targetAddress() string {
	host := strings.TrimPrefix(strings.TrimSuffix(t.cfg.TargetHost, "]"), "[")
	return net.JoinHostPort(host, strconv.Itoa(t.cfg.TargetPort))
}

func (t *Tunnel) acceptLoop(ctx context.Context, ln net.Listener) {
	defer t.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			t.mu.Lock()
			stopping := t.stopping
			t.mu.Unlock()
			if !stopping {
				t.fail(fmt.Errorf("接受隧道连接: %w", err))
			}
			return
		}
		if !t.registerConn(c) {
			return
		}
		switch t.cfg.Protocol {
		case Local:
			t.wg.Add(1)
			go t.handleLocal(ctx, ln, c)
		case Remote:
			t.wg.Add(1)
			go t.handleRemote(ctx, c)
		case SOCKS5:
			t.wg.Add(1)
			go t.handleSOCKS5(ctx, c)
		default:
			t.closeConn(c)
		}
	}
}

func (t *Tunnel) handleLocal(ctx context.Context, ln net.Listener, in net.Conn) {
	defer t.wg.Done()
	defer t.closeConn(in)
	out, err := t.client.Dial("tcp", t.targetAddress())
	if err != nil {
		return
	}
	if !t.registerConn(out) {
		return
	}
	defer t.closeConn(out)
	pipe(ctx, in, out)
}

func (t *Tunnel) handleRemote(ctx context.Context, in net.Conn) {
	defer t.wg.Done()
	defer t.closeConn(in)
	out, err := t.local.DialContext(ctx, "tcp", t.targetAddress())
	if err != nil {
		return
	}
	if !t.registerConn(out) {
		return
	}
	defer t.closeConn(out)
	pipe(ctx, in, out)
}

func (t *Tunnel) handleSOCKS5(ctx context.Context, in net.Conn) {
	defer t.wg.Done()
	defer t.closeConn(in)
	_ = in.SetDeadline(time.Now().Add(15 * time.Second))
	target, err := socks5Handshake(in)
	if err != nil {
		return
	}
	out, err := t.client.Dial("tcp", target)
	if err != nil {
		_ = writeSOCKSReply(in, 0x05)
		return
	}
	if !t.registerConn(out) {
		return
	}
	defer t.closeConn(out)
	if err := writeSOCKSReply(in, 0x00); err != nil {
		return
	}
	_ = in.SetDeadline(time.Time{})
	pipe(ctx, in, out)
}

func socks5Handshake(rw io.ReadWriter) (string, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(rw, hdr[:]); err != nil {
		return "", err
	}
	if hdr[0] != 5 {
		return "", errors.New("SOCKS 版本不是 5")
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(rw, methods); err != nil {
		return "", err
	}
	supported := false
	for _, m := range methods {
		if m == 0 {
			supported = true
		}
	}
	if !supported {
		_, _ = rw.Write([]byte{5, 0xff})
		return "", errors.New("SOCKS 客户端未提供无认证方式")
	}
	if _, err := rw.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	var req [4]byte
	if _, err := io.ReadFull(rw, req[:]); err != nil {
		return "", err
	}
	if req[0] != 5 || req[2] != 0 {
		return "", errors.New("SOCKS 请求格式错误")
	}
	if req[1] != 1 {
		_ = writeSOCKSReply(rw, 0x07)
		return "", errors.New("SOCKS 仅支持 CONNECT")
	}
	var host string
	switch req[3] {
	case 1:
		var b [4]byte
		if _, err := io.ReadFull(rw, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(rw, l[:]); err != nil {
			return "", err
		}
		if l[0] == 0 {
			return "", errors.New("SOCKS 域名为空")
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(rw, b); err != nil {
			return "", err
		}
		host = string(b)
	case 4:
		var b [16]byte
		if _, err := io.ReadFull(rw, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	default:
		return "", errors.New("SOCKS 地址类型不受支持")
	}
	var port [2]byte
	if _, err := io.ReadFull(rw, port[:]); err != nil {
		return "", err
	}
	if host == "" || binary.BigEndian.Uint16(port[:]) == 0 {
		return "", errors.New("SOCKS 目标为空或端口为 0")
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), nil
}

func writeSOCKSReply(w io.Writer, code byte) error {
	_, err := w.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

func pipe(ctx context.Context, a, b net.Conn) {
	done := make(chan struct{}, 2)
	copyOne := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go copyOne(a, b)
	go copyOne(b, a)
	select {
	case <-ctx.Done():
	case <-done:
	}
	_ = a.Close()
	_ = b.Close()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (t *Tunnel) track(c net.Conn, add bool) {
	t.mu.Lock()
	if t.conns == nil {
		t.conns = map[net.Conn]struct{}{}
	}
	if add {
		t.conns[c] = struct{}{}
	} else {
		delete(t.conns, c)
	}
	t.mu.Unlock()
}

func (t *Tunnel) registerConn(c net.Conn) bool {
	t.mu.Lock()
	if t.stopping {
		t.mu.Unlock()
		_ = c.Close()
		return false
	}
	if t.conns == nil {
		t.conns = map[net.Conn]struct{}{}
	}
	t.conns[c] = struct{}{}
	t.mu.Unlock()
	return true
}

func (t *Tunnel) closeConn(c net.Conn) {
	if c == nil {
		return
	}
	t.track(c, false)
	_ = c.Close()
}

func (t *Tunnel) fail(err error) {
	t.mu.Lock()
	if t.state != StateStopped {
		t.state = StateError
		t.err = err
	}
	t.mu.Unlock()
}

// Stop closes the listener and all active connections, then waits for accept
// and copy goroutines to finish. It is idempotent.
func (t *Tunnel) Stop() error {
	if t == nil {
		return nil
	}
	t.stopOnce.Do(func() {
		t.mu.Lock()
		t.stopping = true
		ln := t.listener
		t.listener = nil
		conns := make([]net.Conn, 0, len(t.conns))
		for c := range t.conns {
			conns = append(conns, c)
		}
		t.conns = map[net.Conn]struct{}{}
		t.state = StateStopped
		t.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		for _, c := range conns {
			_ = c.Close()
		}
		t.wg.Wait()
		close(t.stopDone)
	})
	<-t.stopDone
	return nil
}

// Snapshot observes the tunnel without blocking the forwarding goroutines.
func (t *Tunnel) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Snapshot{ID: t.cfg.ID, ProfileID: t.cfg.ProfileID, Name: t.cfg.Name, Protocol: t.cfg.Protocol, State: t.state,
		Listen: t.listenAddress(), Conns: len(t.conns)}
	if t.listener != nil {
		s.Listen = t.listener.Addr().String()
	}
	if t.cfg.Protocol == SOCKS5 {
		s.Target = "dynamic"
	} else {
		s.Target = t.targetAddress()
	}
	if t.err != nil {
		s.Error = t.err.Error()
	}
	return s
}

// Error returns the last startup/accept error.
func (t *Tunnel) Error() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func validPort(p int) bool { return p > 0 && p <= 65535 }

func validateHost(host string) error {
	if host == "" || strings.ContainsAny(host, "\x00\r\n\t /") {
		return fmt.Errorf("%w: 主机地址为空或含非法字符", ErrInvalidConfig)
	}
	if strings.Contains(host, ":") && net.ParseIP(strings.Trim(host, "[]")) == nil {
		return fmt.Errorf("%w: 非法 IPv6 地址 %q", ErrInvalidConfig, host)
	}
	return nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
