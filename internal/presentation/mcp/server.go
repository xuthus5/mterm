// Package mcp implements mterm's in-process MCP Streamable HTTP adapter. It
// only talks to application use cases and never opens bbolt, SSH or SFTP
// directly.
package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	"mterm/internal/localipc"
)

const (
	defaultMaxRequestBody  = 1 << 20
	defaultMaxConcurrent   = 16
	defaultRatePerSecond   = 60
	defaultRateBurst       = 120
	defaultSessionTimeout  = 30 * time.Minute
	defaultStreamKeepAlive = 15 * time.Second
)

// Options configures the MCP HTTP adapter. Zero values use conservative
// production defaults.
type Options struct {
	Version               string
	IPCConfigPath         string
	MaxRequestBodyBytes   int64
	MaxConcurrentRequests int
	RateLimitPerSecond    float64
	RateLimitBurst        int
	SessionTimeout        time.Duration
	Logger                *slog.Logger
}

// Option mutates Options in New.
type Option func(*Options)

func WithVersion(version string) Option {
	return func(o *Options) {
		if strings.TrimSpace(version) != "" {
			o.Version = strings.TrimSpace(version)
		}
	}
}

func WithIPCConfigPath(path string) Option {
	return func(o *Options) { o.IPCConfigPath = strings.TrimSpace(path) }
}

func WithLimits(ratePerSecond float64, burst, concurrent int, maxBody int64) Option {
	return func(o *Options) {
		if ratePerSecond > 0 {
			o.RateLimitPerSecond = ratePerSecond
		}
		if burst > 0 {
			o.RateLimitBurst = burst
		}
		if concurrent > 0 {
			o.MaxConcurrentRequests = concurrent
		}
		if maxBody > 0 {
			o.MaxRequestBodyBytes = maxBody
		}
	}
}

func WithSessionTimeout(timeout time.Duration) Option {
	return func(o *Options) {
		if timeout > 0 {
			o.SessionTimeout = timeout
		}
	}
}

func WithLogger(logger *slog.Logger) Option {
	return func(o *Options) { o.Logger = logger }
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

// Server owns the loopback listener, authentication boundary, rate limits,
// session tracking and protocol adapter.
type Server struct {
	ai              *application.AIService
	opts            Options
	sdkServer       *sdk.Server
	streamable      *sdk.StreamableHTTPHandler
	bearerMW        func(http.Handler) http.Handler
	ipcBearerMW     func(http.Handler) http.Handler
	initialized     atomic.Int64
	sem             chan struct{}
	rateMu          sync.Mutex
	rateBuckets     map[string]*rateBucket
	sessionsMu      sync.Mutex
	trackedSessions map[string]struct{}

	mu            sync.Mutex
	running       bool
	endpoint      string
	ipcEndpoint   string
	ipcToken      string
	ipcReady      bool
	activeIPCPath string
	lastError     string
	listener      net.Listener
	httpServer    *http.Server
	serveDone     chan struct{}
	serveGen      uint64
	boundHost     string
	boundPort     int
}

var _ application.MCPServerPort = (*Server)(nil)

func normalizeOptions(in Options) Options {
	if strings.TrimSpace(in.Version) == "" {
		in.Version = "dev"
	}
	if in.MaxRequestBodyBytes <= 0 {
		in.MaxRequestBodyBytes = defaultMaxRequestBody
	}
	if in.MaxRequestBodyBytes > 16<<20 {
		in.MaxRequestBodyBytes = 16 << 20
	}
	if in.MaxConcurrentRequests <= 0 {
		in.MaxConcurrentRequests = defaultMaxConcurrent
	}
	if in.RateLimitPerSecond <= 0 {
		in.RateLimitPerSecond = defaultRatePerSecond
	}
	if in.RateLimitBurst <= 0 {
		in.RateLimitBurst = defaultRateBurst
	}
	if in.SessionTimeout <= 0 {
		in.SessionTimeout = defaultSessionTimeout
	}
	in.Logger = quietLogger(in.Logger)
	return in
}

// New constructs the protocol adapter around the application AI service.
func New(aiService *application.AIService, options ...Option) *Server {
	opts := Options{}
	for _, apply := range options {
		if apply != nil {
			apply(&opts)
		}
	}
	opts = normalizeOptions(opts)
	s := &Server{
		ai: aiService, opts: opts, sem: make(chan struct{}, opts.MaxConcurrentRequests),
		rateBuckets: map[string]*rateBucket{}, trackedSessions: map[string]struct{}{},
	}
	s.sdkServer = s.buildSDKServer()
	s.streamable = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return s.sdkServer
	}, &sdk.StreamableHTTPOptions{
		JSONResponse:        true,
		Logger:              opts.Logger,
		SessionTimeout:      opts.SessionTimeout,
		MaxRequestBodyBytes: opts.MaxRequestBodyBytes,
		StreamKeepAlive:     defaultStreamKeepAlive,
	})
	var bearerOpts auth.RequireBearerTokenOptions
	bearerOpts.AllowMissingExpiration = true
	s.bearerMW = auth.RequireBearerToken(s.verifyHTTPBearer, &bearerOpts)
	s.ipcBearerMW = auth.RequireBearerToken(s.verifyIPCBearer, &bearerOpts)
	return s
}

// InitializedCount reports how many notifications/initialized messages the
// protocol server has handled (used by conformance tests).
func (s *Server) InitializedCount() int64 {
	if s == nil {
		return 0
	}
	return s.initialized.Load()
}

// TrackedSessionCount reports how many MCP sessions are currently tracked.
func (s *Server) TrackedSessionCount() int {
	if s == nil {
		return 0
	}
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	return len(s.trackedSessions)
}

func (s *Server) verifyHTTPBearer(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	if s == nil || s.ai == nil {
		return nil, auth.ErrInvalidToken
	}
	clientID, ok := s.ai.AuthenticateBearer(token)
	if !ok {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{
		UserID: clientID,
		Extra:  map[string]any{"auth_mode": model.AIAuthBearer},
	}, nil
}

func constantTimeCompare(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	l := sha256.Sum256([]byte(left))
	r := sha256.Sum256([]byte(right))
	return subtle.ConstantTimeCompare(l[:], r[:]) == 1
}

func (s *Server) currentIPCToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ipcToken
}

func (s *Server) verifyIPCBearer(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	current := s.currentIPCToken()
	if current == "" || !constantTimeCompare(token, current) {
		return nil, auth.ErrInvalidToken
	}
	sum := sha256.Sum256([]byte(current))
	return &auth.TokenInfo{
		UserID: "ipc:" + hex.EncodeToString(sum[:8]),
		Extra:  map[string]any{"auth_mode": "ipc"},
	}, nil
}

// Start binds the configured loopback listener and serves the MCP endpoint.
func (s *Server) Start(ctx context.Context, cfg application.MCPServerConfig) (string, error) {
	if s == nil || s.ai == nil {
		return "", errors.New("MCP 适配器未配置")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", context.Cause(ctx)
	}
	if err := application.ValidateLoopbackBindHost(cfg.Host); err != nil {
		s.setError(err)
		return "", err
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		err := fmt.Errorf("MCP 端口无效: %d", cfg.Port)
		s.setError(err)
		return "", err
	}
	if s.Status().Running {
		if err := s.Stop(ctx); err != nil {
			return "", err
		}
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		s.setError(err)
		return "", fmt.Errorf("监听 MCP 端点 %s: %w", addr, err)
	}
	port := cfg.Port
	if tcp, ok := listener.Addr().(*net.TCPAddr); ok && tcp.Port > 0 {
		port = tcp.Port
	}
	endpoint := "http://" + net.JoinHostPort(cfg.Host, strconv.Itoa(port)) + "/mcp"
	ipcEndpoint := "http://" + net.JoinHostPort(cfg.Host, strconv.Itoa(port)) + localipc.IPCPath
	ipcToken, err := localipc.GenerateToken()
	if err != nil {
		_ = listener.Close()
		s.setError(err)
		return "", err
	}
	if cfg.IPCConfigPath != "" {
		if err := localipc.WriteFile(cfg.IPCConfigPath, localipc.Config{
			Version: localipc.Version, Endpoint: ipcEndpoint, Token: ipcToken,
			PID: os.Getpid(), UpdatedAt: time.Now().UTC(),
		}); err != nil {
			_ = listener.Close()
			s.setError(err)
			return "", err
		}
	}
	s.mu.Lock()
	s.serveGen++
	gen := s.serveGen
	s.running = true
	s.endpoint = endpoint
	s.ipcEndpoint = ipcEndpoint
	s.ipcToken = ipcToken
	s.ipcReady = cfg.IPCConfigPath != ""
	s.activeIPCPath = cfg.IPCConfigPath
	s.lastError = ""
	s.boundHost = cfg.Host
	s.boundPort = port
	s.listener = listener
	serveDone := make(chan struct{})
	s.serveDone = serveDone
	httpServer := &http.Server{
		Handler:           s.buildHTTPHandler(port),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.httpServer = httpServer
	s.mu.Unlock()
	s.sessionsMu.Lock()
	s.trackedSessions = map[string]struct{}{}
	s.sessionsMu.Unlock()
	s.rateMu.Lock()
	s.rateBuckets = map[string]*rateBucket{}
	s.rateMu.Unlock()

	go func() {
		defer close(serveDone)
		serveErr := httpServer.Serve(listener)
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.mu.Lock()
			if s.serveGen == gen {
				s.running = false
				s.lastError = serveErr.Error()
				s.endpoint = ""
				s.ipcReady = false
				ipcPath := s.activeIPCPath
				s.activeIPCPath = ""
				s.ipcEndpoint = ""
				s.ipcToken = ""
				if ipcPath != "" {
					_ = localipc.RemoveFile(ipcPath)
				}
			}
			s.mu.Unlock()
		}
	}()
	return endpoint, nil
}

func (s *Server) setError(err error) {
	s.mu.Lock()
	s.running = false
	s.endpoint = ""
	s.ipcReady = false
	if err != nil {
		s.lastError = ai.SafeErrorMessage(err)
	}
	s.mu.Unlock()
}

// Stop closes the listener, drops in-flight connections, terminates tracked
// MCP sessions and removes the protected IPC descriptor.
func (s *Server) Stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	httpServer := s.httpServer
	done := s.serveDone
	wasRunning := s.running || httpServer != nil
	s.running = false
	s.endpoint = ""
	s.ipcEndpoint = ""
	s.ipcToken = ""
	s.ipcReady = false
	ipcPath := s.activeIPCPath
	s.activeIPCPath = ""
	s.httpServer = nil
	s.listener = nil
	s.serveGen++
	s.mu.Unlock()
	if !wasRunning {
		return nil
	}
	if ipcPath != "" {
		_ = localipc.RemoveFile(ipcPath)
	}
	if httpServer != nil {
		_ = httpServer.Close()
	}
	ids := s.takeTrackedSessions()
	if len(ids) > 0 {
		cleanupDone := make(chan struct{})
		go func() {
			defer close(cleanupDone)
			for _, id := range ids {
				req, err := http.NewRequest(http.MethodDelete, "http://127.0.0.1/mcp", nil)
				if err != nil {
					continue
				}
				req.Header.Set("Mcp-Session-Id", id)
				s.streamable.ServeHTTP(&discardResponseWriter{}, req)
			}
		}()
		select {
		case <-cleanupDone:
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

// Status reports the current listener state.
func (s *Server) Status() application.MCPServerStatus {
	if s == nil {
		return application.MCPServerStatus{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return application.MCPServerStatus{
		Running: s.running, Endpoint: s.endpoint, Error: s.lastError, IPCReady: s.ipcReady,
	}
}

func (s *Server) trackSession(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	s.sessionsMu.Lock()
	if s.trackedSessions == nil {
		s.trackedSessions = map[string]struct{}{}
	}
	s.trackedSessions[id] = struct{}{}
	s.sessionsMu.Unlock()
}

func (s *Server) untrackSession(id string) {
	if id == "" {
		return
	}
	s.sessionsMu.Lock()
	delete(s.trackedSessions, id)
	s.sessionsMu.Unlock()
}

func (s *Server) takeTrackedSessions() []string {
	s.sessionsMu.Lock()
	ids := make([]string, 0, len(s.trackedSessions))
	for id := range s.trackedSessions {
		ids = append(ids, id)
	}
	s.trackedSessions = map[string]struct{}{}
	s.sessionsMu.Unlock()
	return ids
}

func (s *Server) buildHTTPHandler(port int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" && r.URL.Path != localipc.IPCPath {
			http.NotFound(w, r)
			return
		}
		if !validLocalRequest(r, port) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.ContentLength > s.opts.MaxRequestBodyBytes {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if !s.allowRate(r, time.Now()) {
			writeRateLimited(w)
			return
		}

		handler := s.withConcurrency(s.bodyAndProtocolGate(http.HandlerFunc(s.serveStreamable)))
		if r.URL.Path == localipc.IPCPath {
			s.dispatchIPCAuth(w, r, handler)
			return
		}
		s.dispatchHTTPAuth(w, r, handler)
	})
}

func (s *Server) withConcurrency(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
			next.ServeHTTP(w, r)
		default:
			writeRateLimited(w)
		}
	})
}

func writeRateLimited(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "1")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"rate_limited","message":"request rate or concurrency limit exceeded"}}`))
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusCaptureWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *statusCaptureWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}
func (w *statusCaptureWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

type sessionCaptureWriter struct {
	http.ResponseWriter
	track func(string)
}

func (w *sessionCaptureWriter) capture() {
	if id := strings.TrimSpace(w.Header().Get("Mcp-Session-Id")); id != "" && w.track != nil {
		w.track(id)
	}
}
func (w *sessionCaptureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *sessionCaptureWriter) WriteHeader(code int) {
	w.capture()
	w.ResponseWriter.WriteHeader(code)
}
func (w *sessionCaptureWriter) Write(p []byte) (int, error) {
	w.capture()
	return w.ResponseWriter.Write(p)
}
func (w *sessionCaptureWriter) Flush() {
	w.capture()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

type discardResponseWriter struct {
	header http.Header
	status int
}

func (w *discardResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *discardResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *discardResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(p), nil
}

func (w *discardResponseWriter) Flush() {}

func (s *Server) serveStreamable(w http.ResponseWriter, r *http.Request) {
	capture := &sessionCaptureWriter{ResponseWriter: w, track: s.trackSession}
	s.streamable.ServeHTTP(capture, r)
	if r.Method == http.MethodDelete {
		if id := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); id != "" {
			s.untrackSession(id)
			if s.ai != nil && s.ai.Policy() != nil {
				s.ai.Policy().ClearConnection(id)
			}
		}
	}
}

func (s *Server) dispatchHTTPAuth(w http.ResponseWriter, r *http.Request, next http.Handler) {
	cfg := s.ai.CurrentConfig()
	switch strings.ToLower(strings.TrimSpace(cfg.AuthMode)) {
	case model.AIAuthBearer:
		handler := s.bearerMW(next)
		capture := &statusCaptureWriter{ResponseWriter: w}
		handler.ServeHTTP(capture, r)
		if capture.status == http.StatusUnauthorized && s.ai != nil {
			s.ai.RecordAuthFailure(application.ToolClient{Client: "unknown", AuthMode: model.AIAuthBearer},
				r.URL.Path, string(ai.ErrCodeAuthRequired))
		}
		return
	case model.AIAuthAnonymous:
		// In anonymous mode we intentionally ignore Authorization and rely on
		// loopback listener/RemoteAddr validation plus policy, approval and audit.
		next.ServeHTTP(w, r)
		return
	default:
		http.Error(w, "MCP authentication mode is invalid", http.StatusInternalServerError)
		return
	}
}

func (s *Server) dispatchIPCAuth(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		if token := strings.TrimSpace(r.Header.Get(localipc.TokenHeader)); token != "" {
			clone := r.Clone(r.Context())
			clone.Header = r.Header.Clone()
			clone.Header.Set("Authorization", "Bearer "+token)
			r = clone
		}
	}
	capture := &statusCaptureWriter{ResponseWriter: w}
	handler := s.ipcBearerMW(next)
	handler.ServeHTTP(capture, r)
	if capture.status == http.StatusUnauthorized && s.ai != nil {
		s.ai.RecordAuthFailure(application.ToolClient{Client: "ipc-unknown", AuthMode: "ipc"},
			r.URL.Path, string(ai.ErrCodeAuthRequired))
	}
}

func validLocalRequest(r *http.Request, boundPort int) bool {
	if r == nil {
		return false
	}
	if !validLoopbackAuthority(r.Host, boundPort) {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			return false
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") ||
			u.RawQuery != "" || u.Fragment != "" {
			return false
		}
		if !validLoopbackAuthority(u.Host, boundPort) {
			return false
		}
	}
	if remote := strings.TrimSpace(r.RemoteAddr); remote != "" {
		host, _, err := net.SplitHostPort(remote)
		if err != nil {
			host = remote
		}
		if !isLoopbackHost(host) {
			return false
		}
	}
	return true
}

func validLoopbackAuthority(authority string, boundPort int) bool {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return false
	}
	host := authority
	portText := ""
	if h, p, err := net.SplitHostPort(authority); err == nil {
		host, portText = h, p
	} else {
		host = strings.Trim(authority, "[]")
	}
	if !isLoopbackHost(host) {
		return false
	}
	if portText == "" {
		return boundPort == 80
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return false
	}
	return port == boundPort
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if zone := strings.LastIndex(host, "%"); zone >= 0 {
		host = host[:zone]
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) allowRate(r *http.Request, now time.Time) bool {
	key := "local"
	if remote := strings.TrimSpace(r.RemoteAddr); remote != "" {
		if host, _, err := net.SplitHostPort(remote); err == nil {
			key = host
		} else {
			key = remote
		}
	}
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	bucket := s.rateBuckets[key]
	if bucket == nil {
		bucket = &rateBucket{tokens: float64(s.opts.RateLimitBurst), last: now}
		s.rateBuckets[key] = bucket
	}
	elapsed := now.Sub(bucket.last).Seconds()
	if elapsed > 0 {
		bucket.tokens += elapsed * s.opts.RateLimitPerSecond
		if bucket.tokens > float64(s.opts.RateLimitBurst) {
			bucket.tokens = float64(s.opts.RateLimitBurst)
		}
		bucket.last = now
	}
	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	if len(s.rateBuckets) > 1024 {
		for candidate, value := range s.rateBuckets {
			if candidate != key && now.Sub(value.last) > 10*time.Minute {
				delete(s.rateBuckets, candidate)
			}
		}
	}
	return true
}

var knownRPCMethods = map[string]bool{
	"initialize":                       true,
	"ping":                             true,
	"tools/list":                       true,
	"tools/call":                       true,
	"resources/list":                   true,
	"resources/read":                   true,
	"resources/templates/list":         true,
	"resources/subscribe":              true,
	"resources/unsubscribe":            true,
	"prompts/list":                     true,
	"prompts/get":                      true,
	"logging/setLevel":                 true,
	"completion/complete":              true,
	"subscriptions/listen":             true,
	"server/discover":                  true,
	"notifications/initialized":        true,
	"notifications/cancelled":          true,
	"notifications/progress":           true,
	"notifications/roots/list_changed": true,
}

func protocolVersionSupported(version string) bool {
	for _, candidate := range supportedLegacyProtocolVersions {
		if candidate == version {
			return true
		}
	}
	return false
}

type jsonRPCErrorEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   jsonRPCError    `json:"error"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string, data any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(jsonRPCErrorEnvelope{
		JSONRPC: "2.0", ID: id, Error: jsonRPCError{Code: code, Message: message, Data: data},
	})
}

type parsedRPCRequest struct {
	method string
	id     json.RawMessage
	hasID  bool
}

var errInvalidRPCRequest = errors.New("invalid JSON-RPC request")

func inspectRPCBody(body []byte) (parsedRPCRequest, bool, error) {
	var decoded json.RawMessage
	if err := json.Unmarshal(body, &decoded); err != nil {
		return parsedRPCRequest{}, false, err
	}
	trimmed := bytes.TrimSpace(decoded)
	if len(trimmed) == 0 {
		return parsedRPCRequest{}, false, errors.New("empty body")
	}
	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return parsedRPCRequest{}, false, err
		}
		if len(batch) == 0 {
			return parsedRPCRequest{}, false, errInvalidRPCRequest
		}
		for _, item := range batch {
			item = bytes.TrimSpace(item)
			if len(item) == 0 || item[0] != '{' {
				return parsedRPCRequest{}, false, errInvalidRPCRequest
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal(item, &object); err != nil {
				return parsedRPCRequest{}, false, err
			}
			rawVersion, ok := object["jsonrpc"]
			if !ok {
				return parsedRPCRequest{}, false, errInvalidRPCRequest
			}
			var version string
			if err := json.Unmarshal(rawVersion, &version); err != nil || version != "2.0" {
				return parsedRPCRequest{}, false, errInvalidRPCRequest
			}
			if rawMethod, ok := object["method"]; ok {
				var method string
				if err := json.Unmarshal(rawMethod, &method); err != nil {
					return parsedRPCRequest{}, false, errInvalidRPCRequest
				}
			}
		}
		// Valid batches are delegated to the SDK for legacy protocol versions.
		return parsedRPCRequest{}, true, nil
	}
	if trimmed[0] != '{' {
		return parsedRPCRequest{}, false, errInvalidRPCRequest
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return parsedRPCRequest{}, false, err
	}
	request := parsedRPCRequest{}
	if rawID, ok := object["id"]; ok {
		request.id = append(json.RawMessage(nil), rawID...)
		request.hasID = true
	}
	rawVersion, ok := object["jsonrpc"]
	if !ok {
		return request, false, errInvalidRPCRequest
	}
	var version string
	if err := json.Unmarshal(rawVersion, &version); err != nil || version != "2.0" {
		return request, false, errInvalidRPCRequest
	}
	var method string
	if rawMethod, ok := object["method"]; ok {
		if err := json.Unmarshal(rawMethod, &method); err != nil {
			return request, false, errInvalidRPCRequest
		}
	}
	request.method = method
	return request, false, nil
}

func (s *Server) bodyAndProtocolGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protocolVersion := strings.TrimSpace(r.Header.Get("Mcp-Protocol-Version"))
		var body []byte
		var rpc parsedRPCRequest
		var isBatch bool
		if r.Method == http.MethodPost {
			limited := http.MaxBytesReader(w, r.Body, s.opts.MaxRequestBodyBytes)
			data, err := io.ReadAll(limited)
			_ = limited.Close()
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
					return
				}
				writeRPCError(w, http.StatusBadRequest, nil, -32700, "Parse error", nil)
				return
			}
			body = data
			inspected, batch, inspectErr := inspectRPCBody(body)
			isBatch = batch
			if inspectErr != nil {
				if protocolVersion != "" && !protocolVersionSupported(protocolVersion) {
					writeRPCError(w, http.StatusBadRequest, nil, sdk.CodeUnsupportedProtocolVersion,
						"unsupported protocol version", map[string]any{
							"requested": protocolVersion, "supported": supportedLegacyProtocolVersions,
						})
					return
				}
				if errors.Is(inspectErr, errInvalidRPCRequest) {
					writeRPCError(w, http.StatusBadRequest, inspected.id, -32600, "Invalid Request", nil)
					return
				}
				writeRPCError(w, http.StatusBadRequest, nil, -32700, "Parse error", nil)
				return
			}
			rpc = inspected
			if isBatch && protocolVersion != "" && !protocolVersionSupported(protocolVersion) {
				writeRPCError(w, http.StatusBadRequest, nil, sdk.CodeUnsupportedProtocolVersion,
					"unsupported protocol version", map[string]any{
						"requested": protocolVersion, "supported": supportedLegacyProtocolVersions,
					})
				return
			}
			if !isBatch {
				id := rpc.id
				if protocolVersion != "" && !protocolVersionSupported(protocolVersion) {
					writeRPCError(w, http.StatusBadRequest, id, sdk.CodeUnsupportedProtocolVersion,
						"unsupported protocol version", map[string]any{
							"requested": protocolVersion, "supported": supportedLegacyProtocolVersions,
						})
					return
				}
				if rpc.method == "" {
					writeRPCError(w, http.StatusBadRequest, id, -32600, "Invalid Request", nil)
					return
				}
				if !knownRPCMethods[rpc.method] {
					if !rpc.hasID {
						w.WriteHeader(http.StatusAccepted)
						return
					}
					writeRPCError(w, http.StatusBadRequest, id, -32601, "Method not found", nil)
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		} else if protocolVersion != "" && !protocolVersionSupported(protocolVersion) {
			writeRPCError(w, http.StatusBadRequest, nil, sdk.CodeUnsupportedProtocolVersion,
				"unsupported protocol version", map[string]any{
					"requested": protocolVersion, "supported": supportedLegacyProtocolVersions,
				})
			return
		}
		if r.Method == http.MethodPost && !isBatch && rpc.method == "notifications/initialized" {
			capture := &statusCaptureWriter{ResponseWriter: w}
			next.ServeHTTP(capture, r)
			if capture.status == http.StatusAccepted {
				s.initialized.Add(1)
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}
