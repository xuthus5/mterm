package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/security"
)

const (
	defaultMaxInflight = 8
	defaultQueueDepth  = 64
	defaultLogRate     = 200
	maxLogLineBytes    = 4096
	defaultRequestWait = 30 * time.Second
)

type HostHandler func(context.Context, string, json.RawMessage) (any, error)

type hostInteractiveKey struct{}

func WithHostInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, hostInteractiveKey{}, true)
}

func HostInteractive(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(hostInteractiveKey{}).(bool)
	return v
}

type ProcessConfig struct {
	ID             string
	Version        string
	Target         string
	HostVersion    string
	Locale         string
	Executable     string
	DataDir        string
	Permissions    []string
	Config         json.RawMessage
	Entries        []pluginapi.Entry
	HostMethods    []string
	HealthTimeout  time.Duration
	RequestTimeout time.Duration
	MaxInflight    int
	MaxQueue       int
	MaxLogBytes    int
	Lifecycle      context.Context
	HostHandler    HostHandler
	OnLog          func(string)
	OnExit         func(error)
	OnEvent        func(pluginapi.UIEvent)
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

type hostRequestState struct {
	cancel context.CancelFunc
}

type PluginProcess struct {
	cfg         ProcessConfig
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdoutFile  *os.File
	stderrFile  *os.File
	writeCh     chan []byte
	writeMu     sync.Mutex
	pending     map[string]chan rpcReply
	mu          sync.Mutex
	nextID      atomic.Uint64
	inflight    chan struct{}
	queue       chan struct{}
	cancel      context.CancelFunc
	done        chan struct{}
	once        sync.Once
	logMu       sync.Mutex
	logs        []string
	logBytes    int
	logWindow   time.Time
	logCount    int
	logDrops    int
	pid         int
	init        pluginapi.InitializeResult
	started     time.Time
	stopping    atomic.Bool
	interactive atomic.Int32
	hostPending map[string]*hostRequestState
	hostSem     chan struct{}
	treeCloser  func()
	ioWG        sync.WaitGroup
	hostWG      sync.WaitGroup
}

func StartProcess(ctx context.Context, cfg ProcessConfig) (*PluginProcess, error) {
	if cfg.ID == "" || cfg.Executable == "" {
		return nil, errors.New("插件进程配置不完整")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.HealthTimeout <= 0 {
		cfg.HealthTimeout = 3 * time.Second
	}
	if cfg.HealthTimeout > 60*time.Second {
		cfg.HealthTimeout = 60 * time.Second
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestWait
	}
	if cfg.MaxInflight <= 0 {
		cfg.MaxInflight = defaultMaxInflight
	}
	if cfg.MaxInflight > 64 {
		cfg.MaxInflight = 64
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = max(defaultQueueDepth, cfg.MaxInflight*8)
	}
	if cfg.MaxQueue > 1024 {
		cfg.MaxQueue = 1024
	}
	if cfg.MaxLogBytes <= 0 || cfg.MaxLogBytes > 4<<20 {
		cfg.MaxLogBytes = pluginapi.PluginLogMaxBytes
	}
	if err := ensurePrivateDir(cfg.DataDir); err != nil {
		return nil, fmt.Errorf("创建插件数据目录: %w", err)
	}
	lifecycle := cfg.Lifecycle
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	runCtx, cancel := context.WithCancel(lifecycle)
	cmd := exec.Command(cfg.Executable)
	cmd.Dir = cfg.DataDir
	cmd.Env = safePluginEnv()
	configureProcessGroup(cmd)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		cancel()
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		cancel()
		return nil, err
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		cancel()
		return nil, fmt.Errorf("启动插件 %s: %w", cfg.ID, err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()
	treeCloser, treeErr := attachProcessTree(cmd)
	p := &PluginProcess{
		cfg: cfg, cmd: cmd, stdin: stdinW, stdoutFile: stdoutR, stderrFile: stderrR, pending: map[string]chan rpcReply{},
		inflight: make(chan struct{}, cfg.MaxInflight),
		queue:    make(chan struct{}, cfg.MaxQueue),
		writeCh:  make(chan []byte, 32),
		cancel:   cancel, done: make(chan struct{}), pid: cmd.Process.Pid, started: time.Now(),
		hostPending: map[string]*hostRequestState{}, hostSem: make(chan struct{}, cfg.MaxInflight), treeCloser: treeCloser,
	}
	if treeErr != nil {
		p.recordLog("创建插件进程树隔离失败: "+treeErr.Error(), true)
	}
	go p.writeLoop()
	p.ioWG.Add(2)
	go func() {
		defer p.ioWG.Done()
		p.readStdout(stdoutR)
	}()
	go func() {
		defer p.ioWG.Done()
		p.readStderr(stderrR)
	}()
	go p.wait()
	go func() {
		select {
		case <-runCtx.Done():
			if !p.stopping.Load() {
				p.recordLog("插件生命周期结束", true)
			}
			_ = p.Kill()
		case <-p.done:
		}
	}()

	initCtx, initCancel := context.WithTimeout(ctx, cfg.HealthTimeout)
	defer initCancel()
	raw, err := p.Call(initCtx, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		APIVersion: pluginapi.Version, HostVersion: cfg.HostVersion,
		PluginID: cfg.ID, PluginVersion: cfg.Version, Target: cfg.Target,
		Locale: cfg.Locale, Permissions: append([]string(nil), cfg.Permissions...),
		Config:          append(json.RawMessage(nil), cfg.Config...),
		DeclaredEntries: append([]pluginapi.Entry(nil), cfg.Entries...),
		HostMethods:     append([]string(nil), cfg.HostMethods...),
		ProtocolLimits: pluginapi.ProtocolLimits{
			MaxFrameBytes: pluginapi.MaxFrameBytes, MaxUIViewNodes: pluginapi.MaxUIViewNodes,
			MaxUITextBytes: pluginapi.MaxUITextBytes,
		},
	})
	if err != nil {
		_ = p.Stop(context.Background())
		return nil, fmt.Errorf("插件握手失败: %w", err)
	}
	var result pluginapi.InitializeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		_ = p.Stop(context.Background())
		return nil, fmt.Errorf("解析插件握手: %w", err)
	}
	if result.APIVersion != pluginapi.Version || result.PluginID != cfg.ID || result.PluginVersion != cfg.Version {
		_ = p.Stop(context.Background())
		return nil, errors.New("插件握手身份或协议版本不匹配")
	}
	if !result.Healthy {
		_ = p.Stop(context.Background())
		return nil, errors.New("插件初始化报告不健康")
	}
	if !entriesDeclared(cfg.Entries, result.Entries) {
		_ = p.Stop(context.Background())
		return nil, errors.New("插件注册的入口与 Manifest 声明不一致")
	}
	if err := validateCapabilities(result.Capabilities); err != nil {
		_ = p.Stop(context.Background())
		return nil, err
	}
	p.init = result
	if err := p.notify(pluginapi.MethodInitialized, map[string]any{}); err != nil {
		_ = p.Stop(context.Background())
		return nil, fmt.Errorf("发送插件初始化通知失败: %w", err)
	}
	return p, nil
}

func validateCapabilities(caps []string) error {
	allowed := map[string]bool{"ui": true, "tool": true, "command": true, "update": true, "events": true, "background": true}
	if len(caps) > 16 {
		return errors.New("插件声明的能力数量超过上限")
	}
	for _, cap := range caps {
		if !allowed[cap] {
			return fmt.Errorf("插件声明了不支持的能力: %s", cap)
		}
	}
	return nil
}

func entriesDeclared(declared, reported []pluginapi.Entry) bool {
	if len(declared) != len(reported) {
		return false
	}
	byID := make(map[string]pluginapi.Entry, len(declared))
	for _, e := range declared {
		byID[e.ID] = e
	}
	seen := make(map[string]bool, len(reported))
	for _, e := range reported {
		d, ok := byID[e.ID]
		if !ok || seen[e.ID] || d.Location != e.Location || d.Surface != e.Surface || d.Scope != e.Scope ||
			d.Label != e.Label || d.Icon != e.Icon || d.Priority != e.Priority {
			return false
		}
		seen[e.ID] = true
	}
	return len(seen) == len(declared)
}

func (p *PluginProcess) InitializeResult() pluginapi.InitializeResult { return p.init }
func (p *PluginProcess) PID() int                                     { return p.pid }
func (p *PluginProcess) StartedAt() time.Time                         { return p.started }
func (p *PluginProcess) Done() <-chan struct{}                        { return p.done }
func (p *PluginProcess) Stopping() bool                               { return p.stopping.Load() }

// BeginInteractive marks the lifetime of one user-initiated UI call. Host
// operations such as clipboard writes and notification creation require this
// marker in addition to the manifest permission.
func (p *PluginProcess) BeginInteractive() func() {
	if p == nil {
		return func() {}
	}
	p.interactive.Add(1)
	var once sync.Once
	return func() { once.Do(func() { p.interactive.Add(-1) }) }
}

func (p *PluginProcess) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if p == nil {
		return nil, errors.New("插件进程未启动")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := p.cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestWait
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline || time.Until(deadline) > timeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if method == "" || len(method) > 128 || !utf8.ValidString(method) {
		return nil, errors.New("插件 RPC 方法无效")
	}
	select {
	case p.queue <- struct{}{}:
		defer func() { <-p.queue }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("插件进程已退出")
	}
	select {
	case p.inflight <- struct{}{}:
		defer func() { <-p.inflight }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("插件进程已退出")
	}
	id := p.nextID.Add(1)
	key := fmt.Sprintf("%d", id)
	replyCh := make(chan rpcReply, 1)
	p.mu.Lock()
	select {
	case <-p.done:
		p.mu.Unlock()
		return nil, errors.New("插件进程已退出")
	default:
		p.pending[key] = replyCh
	}
	p.mu.Unlock()
	rawParams := mustJSON(params)
	if len(rawParams) > pluginapi.MaxFrameBytes {
		p.removePending(key)
		return nil, errors.New("插件 RPC 请求体超过上限")
	}
	body, err := json.Marshal(pluginapi.RPCRequest{JSONRPC: pluginapi.JSONRPCVersion, ID: json.RawMessage(key), Method: method, Params: rawParams})
	if err != nil {
		p.removePending(key)
		return nil, err
	}
	if len(body) > pluginapi.MaxFrameBytes {
		p.removePending(key)
		return nil, errors.New("插件 RPC 帧超过上限")
	}
	if err := p.writeFrame(ctx, body); err != nil {
		p.removePending(key)
		return nil, err
	}
	select {
	case reply := <-replyCh:
		return reply.result, reply.err
	case <-ctx.Done():
		p.removePending(key)
		_ = p.tryNotify(pluginapi.MethodCancel, map[string]any{"id": id, "method": method})
		return nil, ctx.Err()
	case <-p.done:
		select {
		case reply := <-replyCh:
			return reply.result, reply.err
		default:
		}
		return nil, errors.New("插件进程已退出")
	}
}

func (p *PluginProcess) notify(method string, params any) error {
	body, err := json.Marshal(pluginapi.RPCNotification{JSONRPC: pluginapi.JSONRPCVersion, Method: method, Params: mustJSON(params)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	return p.writeFrame(ctx, body)
}

func (p *PluginProcess) tryNotify(method string, params any) error {
	if p == nil {
		return nil
	}
	body, err := json.Marshal(pluginapi.RPCNotification{JSONRPC: pluginapi.JSONRPCVersion, Method: method, Params: mustJSON(params)})
	if err != nil {
		return err
	}
	if p.writeCh == nil {
		return p.writeFrame(context.Background(), body)
	}
	select {
	case p.writeCh <- append([]byte(nil), body...):
		return nil
	case <-p.done:
		return errors.New("插件进程已退出")
	default:
		return errors.New("插件写入队列已满")
	}
}

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw
	}
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return data
}

func (p *PluginProcess) writeFrame(ctx context.Context, body []byte) error {
	if p == nil {
		return errors.New("插件进程未启动")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(body) == 0 || len(body) > pluginapi.MaxFrameBytes || !utf8.Valid(body) || bytes.ContainsAny(body, "\r\n") {
		return errors.New("插件协议帧无效或超过上限")
	}
	if p.writeCh == nil {
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		select {
		case <-p.done:
			return errors.New("插件进程已退出")
		default:
		}
		if p.stdin == nil {
			return errors.New("插件 stdin 不可用")
		}
		_, err := p.stdin.Write(append(append([]byte(nil), body...), '\n'))
		return err
	}
	select {
	case p.writeCh <- append([]byte(nil), body...):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return errors.New("插件进程已退出")
	}
}

func (p *PluginProcess) writeLoop() {
	for {
		select {
		case body := <-p.writeCh:
			if _, err := p.stdin.Write(append(body, '\n')); err != nil {
				select {
				case <-p.done:
					return
				default:
					p.recordLog("写入插件 stdin 失败", true)
					_ = p.Kill()
					return
				}
			}
		case <-p.done:
			return
		}
	}
}

func (p *PluginProcess) readStdout(r io.Reader) {
	reader := bufio.NewReaderSize(r, 64<<10)
	for {
		line, tooLong, err := readProtocolLine(reader, pluginapi.MaxFrameBytes)
		if tooLong {
			p.recordLog("插件 stdout 帧超过上限", true)
			_ = p.Kill()
			return
		}
		if len(line) > 0 {
			if !utf8.Valid(line) {
				p.recordLog("插件 stdout 包含非法 UTF-8", true)
				_ = p.Kill()
				return
			}
			p.handleStdoutLine(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				p.recordLog("读取插件 stdout: "+err.Error(), true)
			}
			return
		}
	}
}

func readProtocolLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	var out []byte
	for {
		part, prefix, readErr := r.ReadLine()
		if len(out)+len(part) > max {
			return nil, true, nil
		}
		out = append(out, part...)
		if !prefix {
			return bytes.TrimSpace(out), false, readErr
		}
		if readErr != nil {
			return nil, false, readErr
		}
	}
}

func (p *PluginProcess) handleStdoutLine(line []byte) {
	if len(line) > pluginapi.MaxFrameBytes {
		p.recordLog("插件 stdout 帧超过上限", true)
		_ = p.Kill()
		return
	}
	var envelope struct {
		JSONRPC string              `json:"jsonrpc"`
		ID      json.RawMessage     `json:"id"`
		Method  string              `json:"method"`
		Params  json.RawMessage     `json:"params"`
		Result  json.RawMessage     `json:"result"`
		Error   *pluginapi.RPCError `json:"error"`
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	if err := decoder.Decode(&envelope); err != nil || envelope.JSONRPC != pluginapi.JSONRPCVersion {
		p.recordLog("插件 stdout 不是合法 JSON-RPC 2.0 帧", true)
		_ = p.Kill()
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		p.recordLog("插件 stdout 包含多个 JSON 值", true)
		_ = p.Kill()
		return
	}
	if envelope.Method != "" {
		if len(envelope.ID) > 0 {
			p.acceptHostRequest(envelope.ID, envelope.Method, envelope.Params)
			return
		}
		p.handleNotification(envelope.Method, envelope.Params)
		return
	}
	if len(envelope.ID) == 0 || len(envelope.ID) > 128 {
		p.recordLog("插件返回了无效的响应 ID", true)
		return
	}
	key := strings.TrimSpace(string(envelope.ID))
	p.mu.Lock()
	ch := p.pending[key]
	delete(p.pending, key)
	p.mu.Unlock()
	if ch == nil {
		p.recordLog("插件返回了未知或重复的响应 ID", true)
		return
	}
	if envelope.Error != nil {
		if envelope.Error.Message == "" {
			envelope.Error.Message = "插件返回未说明错误"
		}
		msg := security.Redact(envelope.Error.Message)
		if len(msg) > 1024 {
			msg = truncateTextBytes(msg, 1024, "…")
		}
		ch <- rpcReply{err: fmt.Errorf("插件错误 %d: %s", envelope.Error.Code, msg)}
		return
	}
	if len(envelope.Result) > pluginapi.MaxFrameBytes {
		ch <- rpcReply{err: errors.New("插件响应体超过上限")}
		return
	}
	ch <- rpcReply{result: append(json.RawMessage(nil), envelope.Result...)}
}

func (p *PluginProcess) acceptHostRequest(id json.RawMessage, method string, params json.RawMessage) {
	key := strings.TrimSpace(string(id))
	if key == "" || key == "null" || len(key) > 128 || method == "" || len(method) > 128 || len(params) > pluginapi.MaxFrameBytes {
		p.recordLog("插件发起了无效宿主请求", true)
		return
	}
	p.mu.Lock()
	if _, exists := p.hostPending[key]; exists {
		p.mu.Unlock()
		resp := pluginapi.RPCResponse{JSONRPC: pluginapi.JSONRPCVersion, ID: id, Error: &pluginapi.RPCError{Code: -32600, Message: "重复的宿主请求 ID"}}
		body, _ := json.Marshal(resp)
		_ = p.writeFrameBounded(body, time.Second)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if p.interactive.Load() > 0 {
		ctx = WithHostInteractive(ctx)
	}
	p.hostPending[key] = &hostRequestState{cancel: cancel}
	p.mu.Unlock()
	select {
	case p.hostSem <- struct{}{}:
		p.hostWG.Add(1)
		go func() {
			defer p.hostWG.Done()
			defer func() { <-p.hostSem }()
			p.handleHostRequest(ctx, id, key, method, params)
		}()
	default:
		p.removeHostRequest(key, cancel)
		resp := pluginapi.RPCResponse{JSONRPC: pluginapi.JSONRPCVersion, ID: id, Error: &pluginapi.RPCError{Code: -32001, Message: "宿主请求并发数已达上限"}}
		body, _ := json.Marshal(resp)
		_ = p.writeFrameBounded(body, time.Second)
	}
}

func (p *PluginProcess) handleHostRequest(ctx context.Context, id json.RawMessage, key, method string, params json.RawMessage) {
	var result any
	var err error
	if p.cfg.HostHandler == nil {
		err = errors.New("宿主 API 未配置")
	} else {
		result, err = p.cfg.HostHandler(ctx, method, params)
	}
	p.removeHostRequest(key, nil)
	resp := pluginapi.RPCResponse{JSONRPC: pluginapi.JSONRPCVersion, ID: id}
	if err != nil {
		code := -32000
		if status, ok := HostErrorStatus(err); ok {
			code = status
		}
		resp.Error = &pluginapi.RPCError{Code: code, Message: sanitizeProtocolError(err.Error())}
		var hostErr *HostError
		if errors.As(err, &hostErr) && hostErr.Reason != "" {
			if raw, marshalErr := json.Marshal(map[string]string{"reason": hostErr.Reason}); marshalErr == nil {
				resp.Error.Data = raw
			}
		}
	} else {
		resp.Result = mustJSON(result)
		if len(resp.Result) > pluginapi.MaxFrameBytes {
			resp.Result = nil
			resp.Error = &pluginapi.RPCError{Code: -32000, Message: "宿主响应超过上限"}
		}
	}
	body, _ := json.Marshal(resp)
	_ = p.writeFrameBounded(body, time.Second)
}

func (p *PluginProcess) writeFrameBounded(body []byte, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return p.writeFrame(ctx, body)
}

type HostError struct {
	Code    int
	Reason  string
	Message string
}

func (e *HostError) Error() string { return e.Message }

func HostErrorStatus(err error) (int, bool) {
	var hostErr *HostError
	if errors.As(err, &hostErr) && hostErr.Code != 0 {
		return hostErr.Code, true
	}
	return 0, false
}

func sanitizeProtocolError(text string) string {
	text = security.Redact(strings.TrimSpace(text))
	return truncateTextBytes(text, 1024, "…")
}

func (p *PluginProcess) removeHostRequest(key string, cancel context.CancelFunc) {
	p.mu.Lock()
	state := p.hostPending[key]
	delete(p.hostPending, key)
	p.mu.Unlock()
	if state != nil && state.cancel != nil {
		state.cancel()
	} else if cancel != nil {
		cancel()
	}
}

func (p *PluginProcess) handleNotification(method string, params json.RawMessage) {
	switch method {
	case pluginapi.MethodCancel:
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(params, &req) == nil && len(req.ID) > 0 {
			key := strings.TrimSpace(string(req.ID))
			p.mu.Lock()
			state := p.hostPending[key]
			p.mu.Unlock()
			if state != nil && state.cancel != nil {
				state.cancel()
			}
		}
	case pluginapi.HostEventUI:
		if p.cfg.OnEvent != nil {
			var event pluginapi.UIEvent
			if json.Unmarshal(params, &event) == nil && event.Kind != "" {
				p.cfg.OnEvent(event)
			}
		}
	}
}

func (p *PluginProcess) readStderr(r io.Reader) {
	reader := bufio.NewReaderSize(r, 16<<10)
	for {
		line, tooLong, err := readProtocolLine(reader, 16<<10)
		if tooLong {
			p.recordLog("插件 stderr 行超过上限，已截断", true)
		} else if len(line) > 0 {
			p.recordLog(string(line), true)
		}
		if err != nil {
			return
		}
	}
}

func (p *PluginProcess) recordLog(line string, redact bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if !utf8.ValidString(line) {
		line = strings.ToValidUTF8(line, "�")
	}
	if redact {
		line = security.Redact(line)
	}
	line = truncateTextBytes(line, maxLogLineBytes, "…")
	now := time.Now()
	p.logMu.Lock()
	if p.logWindow.IsZero() || now.Sub(p.logWindow) >= time.Second {
		p.logWindow = now
		p.logCount = 0
	}
	p.logCount++
	if p.logCount > defaultLogRate {
		p.logDrops++
		p.logMu.Unlock()
		return
	}
	p.logs = append(p.logs, line)
	p.logBytes += len(line)
	for p.logBytes > p.cfg.MaxLogBytes && len(p.logs) > 1 {
		p.logBytes -= len(p.logs[0])
		p.logs = p.logs[1:]
	}
	p.logMu.Unlock()
	if p.cfg.OnLog != nil {
		p.cfg.OnLog(line)
	}
}

func (p *PluginProcess) Logs() []string {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	return append([]string(nil), p.logs...)
}

func (p *PluginProcess) removePending(key string) {
	p.mu.Lock()
	delete(p.pending, key)
	p.mu.Unlock()
}

func (p *PluginProcess) wait() {
	err := p.cmd.Wait()
	if p.treeCloser != nil {
		p.treeCloser()
	}
	cleanupProcessTreeAfterExit(p.cmd)
	p.mu.Lock()
	for key, ch := range p.pending {
		select {
		case ch <- rpcReply{err: errors.New("插件进程已退出")}:
		default:
		}
		delete(p.pending, key)
	}
	for key, state := range p.hostPending {
		if state.cancel != nil {
			state.cancel()
		}
		delete(p.hostPending, key)
	}
	p.mu.Unlock()
	if err != nil && !p.stopping.Load() {
		p.recordLog("插件进程退出: "+err.Error(), true)
	}
	p.once.Do(func() {
		if p.cancel != nil {
			p.cancel()
		}
		_ = p.stdin.Close()
		readersDone := make(chan struct{})
		go func() {
			p.ioWG.Wait()
			close(readersDone)
		}()
		select {
		case <-readersDone:
		case <-time.After(2 * time.Second):
			_ = p.stdoutFile.Close()
			_ = p.stderrFile.Close()
			<-readersDone
		}
		_ = p.stdoutFile.Close()
		_ = p.stderrFile.Close()
		p.hostWG.Wait()
		if p.cfg.OnExit != nil {
			p.cfg.OnExit(err)
		}
		close(p.done)
	})
}

func (p *PluginProcess) Health(ctx context.Context) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	raw, err := p.Call(ctx, pluginapi.MethodHealth, map[string]any{})
	if err != nil {
		return false, "", err
	}
	var out struct {
		Healthy bool   `json:"healthy"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, "", err
	}
	out.Message = truncateTextBytes(out.Message, 1024, "…")
	return out.Healthy, sanitizeProtocolError(out.Message), nil
}

func (p *PluginProcess) Stop(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.stopping.Store(true)
	select {
	case <-p.done:
		return nil
	default:
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, time.Second)
	_, _ = p.Call(shutdownCtx, pluginapi.MethodShutdown, map[string]any{})
	cancel()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
	}
	killErr := p.Kill()
	select {
	case <-p.done:
		return nil
	case <-time.After(time.Second):
	}
	if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		return fmt.Errorf("终止插件进程失败: %w", killErr)
	}
	return errors.New("等待插件进程退出超时")
}

func (p *PluginProcess) Kill() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	p.stopping.Store(true)
	select {
	case <-p.done:
		return nil
	default:
	}
	err := killProcessTree(p.cmd)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func safePluginEnv() []string {
	allow := map[string]bool{
		"PATH": true, "HOME": true, "USERPROFILE": true, "SystemRoot": true,
		"SYSTEMDRIVE": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true,
		"DISPLAY": true, "WAYLAND_DISPLAY": true, "XDG_RUNTIME_DIR": true,
	}
	var out []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if envKeyAllowed(allow, key) {
			out = append(out, item)
		}
	}
	return out
}

func envKeyAllowed(allow map[string]bool, key string) bool {
	if allow[key] {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	for allowed := range allow {
		if strings.EqualFold(allowed, key) {
			return true
		}
	}
	return false
}
