package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mterm/internal/domain/model"
)

// ConnectionState is the live status of one terminal pane.
type ConnectionState struct {
	Key       string
	TabKey    string
	Status    string
	Err       string
	Latency   int
	ExitCode  int
	Attempt   int
	RetryWait time.Duration
}

// SessionSnapshot is a read-only summary used by AI/MCP inventory tools.
type SessionSnapshot struct {
	Key       string
	TabKey    string
	HostID    string
	HostLabel string
	Status    string
	Error     string
	LatencyMS int
	Local     bool
}

// SessionSnapshots returns a deterministic snapshot of known sessions.
func (m *ConnectionManager) SessionSnapshots() []SessionSnapshot {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	seen := map[string]bool{}
	for key := range m.states {
		seen[key] = true
	}
	for key := range m.attempts {
		seen[key] = true
	}
	for key := range m.conns {
		seen[key] = true
	}
	for key := range m.terms {
		seen[key] = true
	}
	out := make([]SessionSnapshot, 0, len(seen))
	for key := range seen {
		state := m.states[key]
		status := state.Status
		if status == "" {
			if m.conns[key] != nil || m.terms[key] != nil {
				status = "connected"
			} else if m.attempts[key] != nil {
				status = "connecting"
			}
		}
		host := m.hostsByKey[key]
		hostLabel := host.Label()
		if host.ID == "" {
			hostLabel = ""
		}
		out = append(out, SessionSnapshot{
			Key: key, TabKey: m.tabKeys[key], HostID: host.ID, HostLabel: hostLabel,
			Status: status, Error: state.Err, LatencyMS: state.Latency, Local: m.locals[key],
		})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// HostForKey returns the host currently bound to a pane key.
func (m *ConnectionManager) HostForKey(key string) (model.Host, bool) {
	if m == nil {
		return model.Host{}, false
	}
	m.mu.Lock()
	host, ok := m.hostsByKey[key]
	m.mu.Unlock()
	return host, ok
}

// ConnectionHooks connects the application connection manager to the
// presentation shell. All UI-facing hooks may be invoked from any goroutine;
// the presentation adapter is responsible for marshalling when required.
type ConnectionHooks struct {
	RunOnMain       func(func())
	OnState         func(ConnectionState)
	OnTerminal      func(key string, host model.Host, term Terminal)
	OnTerminalGone  func(key string, host model.Host, term Terminal)
	OnHostConnected func(key string, host model.Host)

	OnTitle          func(key, title string)
	OnDirChange      func(key, dir string)
	OnFocus          func(key string)
	OnCopyProgram    func()
	OpenLink         func(link string) bool
	OnSearch         func(key string, status TerminalSearchStatus)
	OnOSC52Read      func(key string, req OSC52Request)
	OnTerminalKey    func(TerminalKeyEvent) bool
	OnCommand        func(key, command string)
	TerminalSize     func() (cols, rows int)
	FormatError      func(error) string
	ExitMessage      func(code int) string
	LocalExitMessage func(code int) string
	PasswordPrompt   func(host model.Host) string
	ReconnectWait    func(delay time.Duration, attempt int) string
	ReconnectStopped func() string
}

// ConnectionManagerDeps is the dependency set for ConnectionManager.
type ConnectionManagerDeps struct {
	SSH            SSHPort
	Terminals      TerminalPort
	Credentials    *CredentialService
	Settings       *SettingsService
	HostKeys       *HostKeyService
	Hosts          *HostService
	Identities     *IdentityService
	Prompter       SecretPrompter
	Shell          ShellPort
	CommandCapture func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser
	Hooks          ConnectionHooks
}

type dialAttempt struct {
	ctx       context.Context
	cancel    context.CancelFunc
	tabKey    string
	host      model.Host
	transient bool
}

type terminalWatch struct {
	done    chan struct{}
	closing atomic.Bool
}

// ConnectionManager owns SSH dials, live transports, terminals, reconnect
// timers and their observable state.
type ConnectionManager struct {
	ssh            SSHPort
	terminals      TerminalPort
	credentials    *CredentialService
	settings       *SettingsService
	hostKeys       *HostKeyService
	hosts          *HostService
	identities     *IdentityService
	prompter       SecretPrompter
	shell          ShellPort
	commandCapture func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser
	hooks          ConnectionHooks

	mu          sync.Mutex
	attempts    map[string]*dialAttempt
	conns       map[string]SSHConn
	transports  map[string]SSHTransport
	terms       map[string]Terminal
	states      map[string]ConnectionState
	hostsByKey  map[string]model.Host
	tabKeys     map[string]string
	transients  map[string]bool
	locals      map[string]bool
	retryCount  map[string]int
	retryTimers map[string]*time.Timer
	retryGen    map[string]int
	snapshots   map[string][]byte
	workers     sync.WaitGroup
	watchers    map[string]*terminalWatch
}

func NewConnectionManager(deps ConnectionManagerDeps) *ConnectionManager {
	return &ConnectionManager{
		ssh:            deps.SSH,
		terminals:      deps.Terminals,
		credentials:    deps.Credentials,
		settings:       deps.Settings,
		hostKeys:       deps.HostKeys,
		hosts:          deps.Hosts,
		identities:     deps.Identities,
		prompter:       deps.Prompter,
		shell:          deps.Shell,
		commandCapture: deps.CommandCapture,
		hooks:          deps.Hooks,
		attempts:       map[string]*dialAttempt{},
		conns:          map[string]SSHConn{},
		transports:     map[string]SSHTransport{},
		terms:          map[string]Terminal{},
		states:         map[string]ConnectionState{},
		hostsByKey:     map[string]model.Host{},
		tabKeys:        map[string]string{},
		transients:     map[string]bool{},
		locals:         map[string]bool{},
		retryCount:     map[string]int{},
		retryTimers:    map[string]*time.Timer{},
		retryGen:       map[string]int{},
		snapshots:      map[string][]byte{},
		watchers:       map[string]*terminalWatch{},
	}
}

func (m *ConnectionManager) SetHooks(hooks ConnectionHooks) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.hooks = hooks
	m.mu.Unlock()
}

// SetPrompter replaces the interactive secret prompter.
func (m *ConnectionManager) SetPrompter(prompter SecretPrompter) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.prompter = prompter
	m.mu.Unlock()
}

// SetTerminalPort replaces the native terminal adapter before connections
// start.
func (m *ConnectionManager) SetTerminalPort(port TerminalPort) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.terminals = port
	m.mu.Unlock()
}

// SetCommandCapture replaces the command-capture wrapper.
func (m *ConnectionManager) SetCommandCapture(capture func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.commandCapture = capture
	m.mu.Unlock()
}

func (m *ConnectionManager) runOnMain(fn func()) {
	if m == nil {
		return
	}
	m.mu.Lock()
	run := m.hooks.RunOnMain
	m.mu.Unlock()
	if run != nil {
		run(fn)
		return
	}
	fn()
}

func (m *ConnectionManager) snapshotHooks() ConnectionHooks {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hooks
}

func newShellHistoryToken() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(raw[:])
}

func (m *ConnectionManager) settingsValue() model.Settings {
	if m.settings != nil {
		if cfg, err := m.settings.Get(); err == nil {
			return cfg
		}
	}
	return model.DefaultSettings()
}

// State returns the current state for key.
func (m *ConnectionManager) State(key string) ConnectionState {
	if m == nil {
		return ConnectionState{Key: key}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.states[key]
	if !ok {
		state = ConnectionState{Key: key, TabKey: m.tabKeys[key]}
	}
	if state.Key == "" {
		state.Key = key
	}
	if state.TabKey == "" {
		state.TabKey = m.tabKeys[key]
	}
	return state
}

// Terminal returns the live terminal handle for key, if any.
func (m *ConnectionManager) Terminal(key string) Terminal {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[key]
}

// Terminals returns all live terminals for settings/theme application.
func (m *ConnectionManager) Terminals() []Terminal {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Terminal, 0, len(m.terms))
	for _, term := range m.terms {
		out = append(out, term)
	}
	return out
}

// Attempting reports whether key currently has an in-flight dial.
func (m *ConnectionManager) Attempting(key string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts[key] != nil
}

// Transport returns the SSH transport for an established pane.
func (m *ConnectionManager) Transport(key string) SSHTransport {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if transport := m.transports[key]; transport != nil {
		return transport
	}
	if conn := m.conns[key]; conn != nil {
		transport := conn.Transport()
		if transport != nil {
			m.transports[key] = transport
		}
		return transport
	}
	return nil
}

// HasTransport reports whether key has an authenticated transport.
func (m *ConnectionManager) HasTransport(key string) bool {
	return m.Transport(key) != nil
}

func (m *ConnectionManager) setState(key string, mutate func(*ConnectionState)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	state := m.states[key]
	state.Key = key
	if state.TabKey == "" {
		state.TabKey = m.tabKeys[key]
	}
	mutate(&state)
	m.states[key] = state
	hook := m.hooks.OnState
	m.mu.Unlock()
	if hook != nil {
		hook(state)
	}
}

// SetStatus sets a pane status directly (for UI retry/cancel flows).
func (m *ConnectionManager) SetStatus(key, status, errText string) {
	m.setState(key, func(state *ConnectionState) {
		state.Status = status
		state.Err = errText
		if status == "connecting" || status == "connected" {
			state.ExitCode = 0
		}
		if status == "connected" {
			state.Latency = 0
		}
	})
}

// Open starts a connection for a saved or transient host. Repeated calls
// while an attempt or terminal is active are idempotent.
func (m *ConnectionManager) Open(key, tabKey string, host model.Host, transient bool) {
	if m == nil || key == "" {
		return
	}
	m.mu.Lock()
	if term := m.terms[key]; term != nil {
		select {
		case <-term.Done():
		default:
			m.mu.Unlock()
			return
		}
	}
	if m.attempts[key] != nil {
		m.mu.Unlock()
		return
	}
	m.hostsByKey[key] = host
	m.tabKeys[key] = tabKey
	m.transients[key] = transient
	m.locals[key] = false
	attempt := m.newAttemptLocked(key, tabKey, host, transient)
	m.mu.Unlock()
	state := ConnectionState{Key: key, TabKey: tabKey, Status: "connecting"}
	m.emitState(state)
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		m.dial(key, attempt)
	}()
}

func (m *ConnectionManager) newAttemptLocked(key, tabKey string, host model.Host, transient bool) *dialAttempt {
	ctx, cancel := context.WithCancel(context.Background())
	attempt := &dialAttempt{ctx: ctx, cancel: cancel, tabKey: tabKey, host: host, transient: transient}
	m.attempts[key] = attempt
	return attempt
}

func (m *ConnectionManager) emitState(state ConnectionState) {
	m.mu.Lock()
	if state.TabKey == "" {
		state.TabKey = m.tabKeys[state.Key]
	}
	m.states[state.Key] = state
	hook := m.hooks.OnState
	m.mu.Unlock()
	if hook != nil {
		hook(state)
	}
}

func (m *ConnectionManager) promptSecret(ctx context.Context, key string, host model.Host, kind, message string) (string, error) {
	m.mu.Lock()
	prompter := m.prompter
	m.mu.Unlock()
	if prompter == nil {
		return "", errors.New("缺少交互式密钥输入适配器")
	}
	value, err := prompter.PromptSecret(ctx, key, kind, message)
	if err != nil {
		return "", err
	}
	if m.credentials != nil {
		if kind == "passphrase" {
			m.credentials.MemorySet(key+"#passphrase", value)
		} else {
			m.credentials.MemorySet(key, value)
		}
		m.credentials.RememberPrompted(host, kind, message, value)
	}
	return value, nil
}

func (m *ConnectionManager) dial(key string, attempt *dialAttempt) {
	host := attempt.host
	cfg := m.settingsValue()
	if cfg.ConnectSecs < 3 || cfg.ConnectSecs > 120 {
		cfg.ConnectSecs = model.DefaultSettings().ConnectSecs
	}
	if cfg.KeepaliveSecs < 0 || cfg.KeepaliveSecs > 600 {
		cfg.KeepaliveSecs = model.DefaultSettings().KeepaliveSecs
	}
	historyToken := ""
	if cfg.HistoryEnabled && host.Startup == "" {
		historyToken = newShellHistoryToken()
	}
	prompt := func(kind, message string) (string, error) {
		return m.promptSecret(attempt.ctx, key, host, kind, message)
	}
	var certificate string
	var err error
	if m.identities != nil && host.Auth == model.AuthKey {
		certificate, err = m.identities.CertificateFor(host)
		if err != nil {
			m.failDial(key, attempt, err)
			return
		}
	}
	identity := ""
	if m.identities != nil {
		identity = m.identities.IdentityFor(host)
	}
	credentialID := host.ID
	if credentialID == "" {
		credentialID = attempt.tabKey
	}
	password := ""
	if m.credentials != nil {
		password = m.credentials.Resolve(key, credentialID, "", "#password")
	}
	passphraseSuffix := ""
	if host.Auth == model.AuthKey {
		passphraseSuffix = "#passphrase"
	}
	passphrase := ""
	if m.credentials != nil {
		passphrase = m.credentials.Resolve(key, credentialID, "#passphrase", passphraseSuffix)
	}
	if host.Auth == model.AuthPassword && password == "" {
		message := fmt.Sprintf("%s@%s 的密码", host.User, host.Addr)
		if hook := m.snapshotHooks().PasswordPrompt; hook != nil {
			message = hook(host)
		}
		password, err = prompt("password", message)
		if err != nil {
			m.failDial(key, attempt, err)
			return
		}
	}
	cols, rows := 80, 24
	if hook := m.snapshotHooks().TerminalSize; hook != nil {
		if c, r := hook(); c > 0 && r > 0 {
			cols, rows = c, r
		}
	}
	var verifier HostKeyVerifier
	if m.hostKeys != nil {
		verifier = m.hostKeys.Verifier(key)
	}
	timeout := time.Duration(cfg.ConnectSecs) * time.Second
	start := time.Now()
	conn, err := m.ssh.Dial(attempt.ctx, SSHRequest{
		Host:              host,
		Password:          password,
		Passphrase:        passphrase,
		Identity:          identity,
		Certificate:       certificate,
		HostKey:           verifier,
		Prompt:            prompt,
		Agent:             true,
		AgentForwarding:   host.AgentForwarding || cfg.AgentForwarding,
		Timeout:           timeout,
		Keepalive:         time.Duration(cfg.KeepaliveSecs) * time.Second,
		KeepaliveFails:    cfg.KeepaliveFails,
		Cols:              cols,
		Rows:              rows,
		ShellHistoryToken: historyToken,
	})
	if err != nil {
		if m.credentials != nil {
			m.credentials.MemorySet(key, "")
			m.credentials.MemorySet(key+"#passphrase", "")
			if isAuthError(err) && host.ID != "" {
				switch host.Auth {
				case model.AuthPassword:
					m.credentials.DeleteHostSuffix(host.ID, "#password")
				case model.AuthKey:
					m.credentials.DeleteHostSuffix(host.ID, "#passphrase")
				}
			}
		}
		log.Printf("event=connect.fail host_id=%s session_id=%s stage=dial category=%s address=%s err=%v",
			host.ID, key, ClassifySSHError(err), host.Address(), err)
		m.failDial(key, attempt, err)
		return
	}
	latency := int(time.Since(start).Milliseconds())
	if !m.ownsAttempt(key, attempt) {
		_ = conn.Close()
		return
	}
	m.mu.Lock()
	m.conns[key] = conn
	if transport := conn.Transport(); transport != nil {
		m.transports[key] = transport
	} else {
		delete(m.transports, key)
	}
	m.mu.Unlock()
	m.noteConnected(key)
	term, err := m.createTerminal(key, host, conn, cfg, false, "", historyToken)
	if err != nil {
		m.mu.Lock()
		if m.conns[key] == conn {
			delete(m.conns, key)
			delete(m.transports, key)
		}
		m.mu.Unlock()
		_ = conn.Close()
		m.failDial(key, attempt, err)
		return
	}
	watch := &terminalWatch{done: make(chan struct{})}
	m.mu.Lock()
	if m.attempts[key] != attempt {
		m.mu.Unlock()
		_ = term.Close()
		_ = conn.Close()
		return
	}
	old := m.terms[key]
	saved := append([]byte(nil), m.snapshots[key]...)
	m.mu.Unlock()

	if cfg.ReconnectContent == model.ReconnectContentPreserve {
		snapshot := saved
		if old != nil && old != term {
			if current := old.Snapshot(); len(current) > 0 {
				snapshot = append([]byte(nil), current...)
			}
		}
		if len(snapshot) > 0 {
			term.Feed(snapshot)
		}
	}

	m.mu.Lock()
	if m.attempts[key] != attempt {
		if m.conns[key] == conn {
			delete(m.conns, key)
			delete(m.transports, key)
		}
		m.mu.Unlock()
		_ = term.Close()
		_ = conn.Close()
		return
	}
	m.terms[key] = term
	m.watchers[key] = watch
	delete(m.attempts, key)
	delete(m.snapshots, key)
	m.mu.Unlock()
	if watch.closing.Load() {
		return
	}
	if old != nil && old != term {
		_ = old.Close()
	}
	state := ConnectionState{Key: key, TabKey: attempt.tabKey, Status: "connected", Latency: latency}
	m.emitState(state)
	if hook := m.snapshotHooks().OnTerminal; hook != nil {
		hook(key, host, term)
	}
	if !attempt.transient && m.hosts != nil && host.ID != "" {
		_ = m.hosts.TouchLastConnected(host.ID)
	}
	if hook := m.snapshotHooks().OnHostConnected; hook != nil {
		hook(key, host)
	}
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer close(watch.done)
		<-term.Done()
		if watch.closing.Load() {
			return
		}
		m.runOnMain(func() { m.terminalEnded(key, term, watch) })
	}()
}

func (m *ConnectionManager) createTerminal(key string, host model.Host, conn io.ReadWriteCloser, cfg model.Settings, local bool, command, historyToken string) (Terminal, error) {
	m.mu.Lock()
	terminals := m.terminals
	commandCapture := m.commandCapture
	m.mu.Unlock()
	if terminals == nil {
		return nil, errors.New("终端适配器未配置")
	}
	hooks := m.snapshotHooks()
	captured := conn
	if !local && conn != nil && commandCapture != nil && historyToken != "" {
		captured = commandCapture(conn, historyToken, func(commandText string) {
			if hook := hooks.OnCommand; hook != nil {
				hook(key, commandText)
			}
		})
	}
	spec := TerminalSpec{
		Key:           key,
		Host:          host,
		Conn:          captured,
		Settings:      cfg,
		NoExitMessage: true,
		OnTitle: func(title string) {
			if hook := hooks.OnTitle; hook != nil {
				hook(key, title)
			}
		},
		OnDirChange: func(dir string) {
			if hook := hooks.OnDirChange; hook != nil {
				hook(key, dir)
			}
		},
		OnFocus: func(on bool) {
			if on {
				if hook := hooks.OnFocus; hook != nil {
					hook(key)
				}
			}
		},
		OnCopy: func(program bool) {
			if program {
				if hook := hooks.OnCopyProgram; hook != nil {
					hook()
				}
			}
		},
		OpenLink: hooks.OpenLink,
		OnSearch: func(status TerminalSearchStatus) {
			if hook := hooks.OnSearch; hook != nil {
				hook(key, status)
			}
		},
		OnOSC52Read: func(req OSC52Request) {
			if hook := hooks.OnOSC52Read; hook != nil {
				hook(key, req)
			}
		},
		OnKey: hooks.OnTerminalKey,
	}
	if local {
		spec.Command = []string{command}
	}
	var term Terminal
	var err error
	m.runOnMain(func() {
		term, err = terminals.Create(spec)
	})
	if err != nil && captured != conn && captured != nil {
		_ = captured.Close()
	}
	return term, err
}

func (m *ConnectionManager) failDial(key string, attempt *dialAttempt, err error) {
	if !m.ownsAttempt(key, attempt) {
		return
	}
	m.mu.Lock()
	if m.attempts[key] == attempt {
		delete(m.attempts, key)
	}
	state := m.states[key]
	state.Key, state.TabKey = key, attempt.tabKey
	hook := m.hooks.OnState
	m.mu.Unlock()
	attempt.cancel()
	message := err.Error()
	if hookFmt := m.snapshotHooks().FormatError; hookFmt != nil {
		message = hookFmt(err)
	}
	state.Status = "failed"
	state.Err = message
	m.emitState(state)
	_ = hook
}

func (m *ConnectionManager) ownsAttempt(key string, attempt *dialAttempt) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts[key] == attempt
}

func (m *ConnectionManager) terminalEnded(key string, term Terminal, watch *terminalWatch) {
	if watch != nil && watch.closing.Load() {
		return
	}
	m.mu.Lock()
	if watch != nil {
		if current := m.watchers[key]; current != nil && current != watch {
			m.mu.Unlock()
			return
		}
		if m.watchers[key] == watch {
			delete(m.watchers, key)
		}
	}
	conn := m.conns[key]
	delete(m.conns, key)
	delete(m.transports, key)
	transient := m.transients[key]
	local := m.locals[key]
	current := m.terms[key]
	host := m.hostsByKey[key]
	tabKey := m.tabKeys[key]
	m.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	code := 0
	if term != nil {
		code = term.ExitCode()
	}
	message := ""
	if hook := m.snapshotHooks().ExitMessage; hook != nil {
		message = hook(code)
	}
	if local {
		if hook := m.snapshotHooks().LocalExitMessage; hook != nil {
			message = hook(code)
		}
	}
	m.emitState(ConnectionState{Key: key, TabKey: tabKey, Status: "disconnected", Err: message, ExitCode: code})
	cfg := m.settingsValue()
	if !local && cfg.ReconnectContent == model.ReconnectContentPreserve && term != nil {
		if snapshot := term.Snapshot(); len(snapshot) > 0 {
			m.mu.Lock()
			m.snapshots[key] = append([]byte(nil), snapshot...)
			m.mu.Unlock()
		}
	} else {
		m.mu.Lock()
		delete(m.snapshots, key)
		m.mu.Unlock()
	}
	reconnect := !local && cfg.Reconnect && !transient
	if current == term && !reconnect {
		m.mu.Lock()
		if m.terms[key] == term {
			delete(m.terms, key)
		}
		m.mu.Unlock()
		if hook := m.snapshotHooks().OnTerminalGone; hook != nil {
			hook(key, host, term)
		}
	}
	if reconnect {
		m.ScheduleReconnect(key)
	}
}

// NotifyTerminalEnded lets the presentation layer report a terminal that
// ended outside the manager's watcher (primarily deterministic tests).
func (m *ConnectionManager) NotifyTerminalEnded(key string, term Terminal) {
	if m == nil {
		return
	}
	m.terminalEnded(key, term, nil)
}

// ScheduleReconnect arms bounded exponential reconnect for key.
func (m *ConnectionManager) ScheduleReconnect(key string) {
	if m == nil {
		return
	}
	hooks := m.snapshotHooks()
	cfg := m.settingsValue()
	m.mu.Lock()
	transient := m.transients[key]
	if !cfg.Reconnect || transient {
		m.mu.Unlock()
		return
	}
	tries := m.retryCount[key]
	maxAttempts := cfg.ReconnectMax
	if maxAttempts < 0 || maxAttempts > 100 {
		maxAttempts = model.DefaultSettings().ReconnectMax
	}
	if tries >= maxAttempts {
		if term := m.terms[key]; term != nil {
			select {
			case <-term.Done():
				delete(m.terms, key)
			default:
			}
		}
		m.mu.Unlock()
		message := "自动重连已达上限，请手动重连"
		if hook := hooks.ReconnectStopped; hook != nil {
			message = hook()
		}
		m.setState(key, func(state *ConnectionState) {
			state.Status = "failed"
			state.Err = message
		})
		return
	}
	tries++
	m.retryCount[key] = tries
	gen := m.retryGen[key] + 1
	m.retryGen[key] = gen
	if timer := m.retryTimers[key]; timer != nil {
		timer.Stop()
	}
	base := cfg.ReconnectBaseSecs
	if base < 1 || base > 60 {
		base = model.DefaultSettings().ReconnectBaseSecs
	}
	delay := time.Duration(base) * time.Second
	for i := 1; i < tries && delay < 30*time.Second; i++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	waitMessage := fmt.Sprintf("将在 %s 后进行第 %d 次重连", delay.Round(time.Second), tries)
	if hook := hooks.ReconnectWait; hook != nil {
		waitMessage = hook(delay, tries)
	}
	m.retryTimers[key] = time.AfterFunc(delay, func() {
		m.mu.Lock()
		current := m.retryGen[key] == gen
		if current {
			delete(m.retryTimers, key)
		}
		m.mu.Unlock()
		if !current {
			return
		}
		m.mu.Lock()
		host, ok := m.hostsByKey[key]
		tabKey := m.tabKeys[key]
		transient := m.transients[key]
		busy := m.attempts[key] != nil
		m.mu.Unlock()
		if !ok || busy {
			return
		}
		m.emitState(ConnectionState{Key: key, TabKey: tabKey, Status: "connecting", Attempt: tries})
		m.startFromStored(key, tabKey, host, transient)
	})
	m.mu.Unlock()
	m.setState(key, func(state *ConnectionState) {
		state.Status = "connecting"
		state.Err = waitMessage
		state.Attempt = tries
		state.RetryWait = delay
	})
}

func (m *ConnectionManager) startFromStored(key, tabKey string, host model.Host, transient bool) {
	m.mu.Lock()
	if m.attempts[key] != nil {
		m.mu.Unlock()
		return
	}
	attempt := m.newAttemptLocked(key, tabKey, host, transient)
	m.mu.Unlock()
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		m.dial(key, attempt)
	}()
}

func (m *ConnectionManager) noteConnected(key string) {
	m.mu.Lock()
	m.retryCount[key] = 0
	m.retryGen[key]++
	if timer := m.retryTimers[key]; timer != nil {
		timer.Stop()
		delete(m.retryTimers, key)
	}
	m.mu.Unlock()
}

// StopReconnect cancels the reconnect timer and resets its attempt count.
func (m *ConnectionManager) StopReconnect(key string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if timer := m.retryTimers[key]; timer != nil {
		timer.Stop()
		delete(m.retryTimers, key)
	}
	m.retryGen[key]++
	delete(m.retryCount, key)
	m.mu.Unlock()
}

// CancelAttempt cancels an in-flight dial and stops reconnect timers.
func (m *ConnectionManager) CancelAttempt(key string) {
	if m == nil {
		return
	}
	m.StopReconnect(key)
	m.mu.Lock()
	attempt := m.attempts[key]
	if attempt != nil {
		delete(m.attempts, key)
	}
	m.mu.Unlock()
	if attempt != nil {
		attempt.cancel()
	}
}

// Close releases all live resources for key.
func (m *ConnectionManager) Close(key string) {
	if m == nil {
		return
	}
	m.CancelAttempt(key)
	m.mu.Lock()
	conn := m.conns[key]
	term := m.terms[key]
	host := m.hostsByKey[key]
	if watch := m.watchers[key]; watch != nil {
		watch.closing.Store(true)
	}
	delete(m.conns, key)
	delete(m.transports, key)
	delete(m.terms, key)
	delete(m.states, key)
	delete(m.hostsByKey, key)
	delete(m.tabKeys, key)
	delete(m.transients, key)
	delete(m.locals, key)
	delete(m.watchers, key)
	delete(m.snapshots, key)
	m.mu.Unlock()
	if term != nil {
		_ = term.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if term != nil {
		if hook := m.snapshotHooks().OnTerminalGone; hook != nil {
			hook(key, host, term)
		}
	}
	if m.credentials != nil {
		m.credentials.ClearSession(key)
	}
}

// CloseAll releases every pane.
func (m *ConnectionManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	keys := make([]string, 0, len(m.states)+len(m.attempts)+len(m.terms)+len(m.conns)+len(m.retryTimers))
	seen := map[string]bool{}
	collect := func(iter func(func(string))) {
		iter(func(key string) {
			if key == "" || seen[key] {
				return
			}
			seen[key] = true
			keys = append(keys, key)
		})
	}
	collect(func(visit func(string)) {
		for key := range m.states {
			visit(key)
		}
		for key := range m.attempts {
			visit(key)
		}
		for key := range m.terms {
			visit(key)
		}
		for key := range m.conns {
			visit(key)
		}
		for key := range m.transients {
			visit(key)
		}
		for key := range m.locals {
			visit(key)
		}
		for key := range m.retryTimers {
			visit(key)
		}
		for key := range m.watchers {
			visit(key)
		}
		for key := range m.hostsByKey {
			visit(key)
		}
		for key := range m.snapshots {
			visit(key)
		}
	})
	m.mu.Unlock()
	for _, key := range keys {
		m.Close(key)
	}
}

// OpenLocalShell starts a native terminal running the user's local shell.
func (m *ConnectionManager) OpenLocalShell(key, tabKey string) error {
	if m == nil || key == "" {
		return errors.New("本地会话键为空")
	}
	cfg := m.settingsValue()
	shellPath := "/bin/sh"
	if m.shell != nil {
		shellPath = m.shell.DefaultShell()
	}
	if configured := strings.TrimSpace(cfg.LocalShell); configured != "" {
		shellPath = configured
	}
	m.mu.Lock()
	if term := m.terms[key]; term != nil {
		select {
		case <-term.Done():
		default:
			m.mu.Unlock()
			return nil
		}
	}
	m.hostsByKey[key] = model.Host{}
	m.tabKeys[key] = tabKey
	m.transients[key] = true
	m.locals[key] = true
	delete(m.snapshots, key)
	m.mu.Unlock()
	term, err := m.createTerminal(key, model.Host{}, nil, cfg, true, shellPath, "")
	if err != nil {
		m.emitState(ConnectionState{Key: key, TabKey: tabKey, Status: "failed", Err: err.Error()})
		return err
	}
	watch := &terminalWatch{done: make(chan struct{})}
	m.mu.Lock()
	if !m.locals[key] {
		m.mu.Unlock()
		_ = term.Close()
		return nil
	}
	old := m.terms[key]
	m.terms[key] = term
	m.watchers[key] = watch
	m.mu.Unlock()
	if watch.closing.Load() {
		return nil
	}
	if old != nil && old != term {
		_ = old.Close()
	}
	m.emitState(ConnectionState{Key: key, TabKey: tabKey, Status: "connected"})
	if hook := m.snapshotHooks().OnTerminal; hook != nil {
		hook(key, model.Host{}, term)
	}
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer close(watch.done)
		<-term.Done()
		if watch.closing.Load() {
			return
		}
		m.runOnMain(func() { m.terminalEnded(key, term, watch) })
	}()
	return nil
}

// Wait blocks until active dial and terminal-watcher goroutines return.
func (m *ConnectionManager) Wait() {
	if m != nil {
		m.workers.Wait()
	}
}

// SetTerminal attaches a terminal created by a test or restore path.
func (m *ConnectionManager) SetTerminal(key string, term Terminal) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.terms[key] = term
	delete(m.snapshots, key)
	m.mu.Unlock()
}

// DiscardReconnectContent drops saved terminal content so a later reconnect
// for key starts with a blank terminal.
func (m *ConnectionManager) DiscardReconnectContent(key string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	delete(m.snapshots, key)
	m.mu.Unlock()
}

// ClearReconnectContent drops every saved terminal snapshot.
func (m *ConnectionManager) ClearReconnectContent() {
	if m == nil {
		return
	}
	m.mu.Lock()
	clear(m.snapshots)
	m.mu.Unlock()
}

// ForgetSessionMemory clears only the in-memory credential cache for key.
func (m *ConnectionManager) ForgetSessionMemory(key string) {
	if m.credentials != nil {
		m.credentials.ClearSession(key)
	}
}

// ClassifySSHError maps connection errors to stable diagnostic categories.
func ClassifySSHError(err error) string {
	if err == nil {
		return "none"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	case errors.Is(err, ErrHostKeyChanged), errors.Is(err, ErrHostKeyUnknown):
		return "hostkey"
	case strings.Contains(msg, "auth"):
		return "auth"
	case strings.Contains(msg, "host key"):
		return "hostkey"
	case strings.Contains(msg, "connection refused"):
		return "refused"
	case strings.Contains(msg, "no such host"):
		return "dns"
	default:
		return "network"
	}
}

func isAuthError(err error) bool { return ClassifySSHError(err) == "auth" }
