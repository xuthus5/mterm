// Package mcpbridge implements the stdio bridge for external MCP clients.
// It only talks to a running mterm over the protected loopback IPC endpoint;
// it never opens the database, credentials, SSH or SFTP.
package mcpbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"mterm/internal/localipc"
)

const (
	maxStdioFrameBytes = 4 << 20
	maxProxyResponse   = 8 << 20
)

// Config configures a Bridge.
type Config struct {
	IPCFile    string
	HTTPClient *http.Client
	Stderr     io.Writer
}

type sessionState struct {
	mu              sync.Mutex
	sessionID       string
	protocolVersion string
	initStarted     bool
	initDone        chan struct{}
}

func (s *sessionState) beginInitialize() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.initDone == nil {
		s.initDone = make(chan struct{})
	}
	s.initStarted = true
	return s.initDone
}

func (s *sessionState) finishInitialize() {
	s.mu.Lock()
	done := s.initDone
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		default:
			close(done)
		}
	}
}

func (s *sessionState) waitingInitialize() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.initStarted {
		return nil
	}
	return s.initDone
}

func (s *sessionState) updateFromResponse(header http.Header, frame []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id := strings.TrimSpace(header.Get("Mcp-Session-Id")); id != "" {
		s.sessionID = id
	}
	if s.protocolVersion != "" {
		return
	}
	var envelope struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(frame, &envelope); err == nil && envelope.Result.ProtocolVersion != "" {
		s.protocolVersion = envelope.Result.ProtocolVersion
	}
}

func (s *sessionState) apply(req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", s.sessionID)
	}
	if s.protocolVersion != "" {
		req.Header.Set("Mcp-Protocol-Version", s.protocolVersion)
	}
}

func (s *sessionState) snapshot() (sessionID, protocolVersion string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID, s.protocolVersion
}

// Bridge forwards newline-delimited JSON-RPC frames between stdio and the
// running mterm IPC endpoint.
type Bridge struct {
	cfg Config
}

func New(cfg Config) *Bridge {
	if strings.TrimSpace(cfg.IPCFile) == "" {
		if path, err := localipc.DefaultPath(); err == nil {
			cfg.IPCFile = path
		}
	}
	if cfg.Stderr == nil {
		cfg.Stderr = io.Discard
	}
	if cfg.HTTPClient == nil {
		transport := &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          4,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: 0,
			DisableCompression:    true,
		}
		cfg.HTTPClient = &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &Bridge{cfg: cfg}
}

func (b *Bridge) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	if b == nil {
		return errors.New("MCP bridge 未配置")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(b.cfg.IPCFile) == "" {
		return errors.New("未找到 mterm IPC 配置文件；请先启动 mterm 并启用 MCP 服务")
	}
	ipcCfg, err := localipc.ReadFile(b.cfg.IPCFile)
	if err != nil {
		return err
	}
	state := &sessionState{}
	var writeMu sync.Mutex
	writeFrame := func(data []byte) error {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return nil
		}
		if len(trimmed) > maxProxyResponse {
			return errors.New("MCP 响应超过 bridge 上限")
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := out.Write(trimmed); err != nil {
			return err
		}
		_, err := out.Write([]byte("\n"))
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		errMu.Unlock()
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64<<10), maxStdioFrameBytes)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		frame := append([]byte(nil), scanner.Bytes()...)
		if len(bytes.TrimSpace(frame)) == 0 {
			continue
		}
		method := frameMethod(frame)
		if method == "initialize" {
			done := state.beginInitialize()
			workers.Add(1)
			go func(frame []byte, done <-chan struct{}) {
				defer workers.Done()
				defer state.finishInitialize()
				if err := b.forward(runCtx, ipcCfg, state, frame, writeFrame); err != nil {
					setErr(err)
				}
				_ = done
			}(frame, done)
			continue
		}
		if wait := state.waitingInitialize(); wait != nil {
			select {
			case <-wait:
			case <-runCtx.Done():
				break
			}
		}
		if runCtx.Err() != nil {
			break
		}
		workers.Add(1)
		go func(frame []byte) {
			defer workers.Done()
			if err := b.forward(runCtx, ipcCfg, state, frame, writeFrame); err != nil {
				setErr(err)
			}
		}(frame)
	}
	if scanErr := scanner.Err(); scanErr != nil {
		setErr(fmt.Errorf("读取 stdio 输入: %w", scanErr))
	}
	cancel()
	workers.Wait()
	b.closeSession(ipcCfg, state)
	errMu.Lock()
	defer errMu.Unlock()
	return firstErr
}

func frameMethod(frame []byte) string {
	var envelope struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(frame, &envelope); err != nil {
		return ""
	}
	return envelope.Method
}

func (b *Bridge) forward(
	ctx context.Context,
	ipcCfg localipc.Config,
	state *sessionState,
	frame []byte,
	writeFrame func([]byte) error,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ipcCfg.Endpoint, bytes.NewReader(frame))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(localipc.TokenHeader, ipcCfg.Token)
	state.apply(req)

	resp, err := b.cfg.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("连接 mterm IPC: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProxyResponse+1))
	if readErr != nil {
		return fmt.Errorf("读取 mterm IPC 响应: %w", readErr)
	}
	if len(body) > maxProxyResponse {
		return errors.New("mterm IPC 响应超过上限")
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: mterm IPC 返回 HTTP %d", localipc.ErrStale, resp.StatusCode)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		for _, event := range parseSSEData(body) {
			state.updateFromResponse(resp.Header, event)
			if err := writeFrame(event); err != nil {
				return err
			}
		}
		return nil
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	state.updateFromResponse(resp.Header, trimmed)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return writeFrame(trimmed)
	}
	if json.Valid(trimmed) {
		return writeFrame(trimmed)
	}
	return fmt.Errorf("mterm IPC 返回 HTTP %d: %.200s", resp.StatusCode, strings.TrimSpace(string(trimmed)))
}

func parseSSEData(body []byte) [][]byte {
	var events [][]byte
	var current bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 4096), maxProxyResponse)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if current.Len() > 0 {
				events = append(events, append([]byte(nil), bytes.TrimSpace(current.Bytes())...))
				current.Reset()
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			if current.Len() > 0 {
				current.WriteByte('\n')
			}
			current.WriteString(value)
		}
	}
	if current.Len() > 0 {
		events = append(events, append([]byte(nil), bytes.TrimSpace(current.Bytes())...))
	}
	return events
}

func (b *Bridge) closeSession(ipcCfg localipc.Config, state *sessionState) {
	sessionID, protocolVersion := state.snapshot()
	if sessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, ipcCfg.Endpoint, nil)
	if err != nil {
		return
	}
	req.Header.Set(localipc.TokenHeader, ipcCfg.Token)
	req.Header.Set("Mcp-Session-Id", sessionID)
	if protocolVersion != "" {
		req.Header.Set("Mcp-Protocol-Version", protocolVersion)
	}
	resp, err := b.cfg.HTTPClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}
