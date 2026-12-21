package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

const mcpTokenAccount = "mcp#server_token"

// AIServiceDeps is the complete dependency set for the application-level AI
// coordinator.
type AIServiceDeps struct {
	Settings       *SettingsService
	Credentials    *CredentialService
	Hosts          *HostService
	Groups         *GroupService
	Identities     *IdentityService
	Sessions       *ConnectionManager
	History        *HistoryService
	HostKeys       *HostKeyService
	TunnelProfiles *TunnelProfileService
	Tunnels        *TunnelService
	AuditRepo      AIAuditRepository
	SSH            SSHPort
	SFTP           SFTPPort
	Tunnel         TunnelPort
	RemoteExec     RemoteExecPort
	IdleTimeout    time.Duration
}

// AIService coordinates AI settings, MCP token storage, server lifecycle,
// policy, approvals, audit and operations. Tool execution itself lives in
// ai_executor.go.
type AIService struct {
	settings    *SettingsService
	credentials *CredentialService

	policy   *PolicyService
	approval *ApprovalService
	audit    *AuditService
	ops      *OpsService

	lifecycleMu sync.Mutex
	runtimeMu   sync.RWMutex
	runtime     MCPServerPort
	ipcPath     string
	running     bool
	endpoint    string
	serverError string
	activeHost  string
	activePort  int
	generation  uint64
	closed      bool

	tokenMu      sync.Mutex
	token        string
	tokenLoaded  bool
	tokenStorage MCPTokenStorage

	statusMu   sync.Mutex
	statusSubs map[uint64]func(AIStatus)
	nextSub    uint64

	execMu     sync.Mutex
	execCtx    context.Context
	execCancel context.CancelFunc

	toolSem chan struct{}
}

func NewAIService(deps AIServiceDeps) *AIService {
	policy := NewPolicyService()
	approval := NewApprovalService()
	audit := NewAuditService(deps.AuditRepo)
	ops := NewOpsService(OpsServiceDeps{
		Hosts: deps.Hosts, Groups: deps.Groups, Identities: deps.Identities,
		Sessions: deps.Sessions, History: deps.History, HostKeys: deps.HostKeys,
		TunnelProfiles: deps.TunnelProfiles, Tunnels: deps.Tunnels,
		Credentials: deps.Credentials, Settings: deps.Settings,
		SSH: deps.SSH, SFTP: deps.SFTP, Tunnel: deps.Tunnel,
		RemoteExec: deps.RemoteExec, IdleTimeout: deps.IdleTimeout,
	})
	execCtx, execCancel := context.WithCancel(context.Background())
	return &AIService{
		settings: deps.Settings, credentials: deps.Credentials,
		policy: policy, approval: approval, audit: audit, ops: ops,
		statusSubs: map[uint64]func(AIStatus){}, toolSem: make(chan struct{}, 12),
		execCtx: execCtx, execCancel: execCancel,
	}
}

// Policy, Approval, Audit and Ops expose the application services for tests
// and application wiring.
func (s *AIService) Policy() *PolicyService        { return s.policy }
func (s *AIService) Approval() *ApprovalService    { return s.approval }
func (s *AIService) Audit() *AuditService          { return s.audit }
func (s *AIService) Ops() *OpsService              { return s.ops }
func (s *AIService) SetUIAvailable(available bool) { s.approval.SetAvailable(available) }
func (s *AIService) SetIPCConfigPath(path string) {
	s.runtimeMu.Lock()
	s.ipcPath = path
	s.runtimeMu.Unlock()
}
func (s *AIService) SetMCPServerRuntime(port MCPServerPort) {
	if s == nil {
		return
	}
	s.runtimeMu.Lock()
	s.runtime = port
	s.runtimeMu.Unlock()
}

// SubscribeStatus registers a status-change observer and returns an
// unsubscribe function. Observers are called outside all service locks.
func (s *AIService) SubscribeStatus(fn func(AIStatus)) func() {
	if s == nil || fn == nil {
		return func() {}
	}
	s.statusMu.Lock()
	s.nextSub++
	id := s.nextSub
	s.statusSubs[id] = fn
	s.statusMu.Unlock()
	return func() {
		s.statusMu.Lock()
		delete(s.statusSubs, id)
		s.statusMu.Unlock()
	}
}

func (s *AIService) notifyStatus() {
	if s == nil {
		return
	}
	s.statusMu.Lock()
	listeners := make([]func(AIStatus), 0, len(s.statusSubs))
	for _, fn := range s.statusSubs {
		listeners = append(listeners, fn)
	}
	s.statusMu.Unlock()
	if len(listeners) == 0 {
		return
	}
	status := s.Status()
	for _, fn := range listeners {
		fn(status)
	}
}

// CurrentConfig reads the persisted AI settings.
func (s *AIService) CurrentConfig() model.AISettings {
	if s == nil || s.settings == nil {
		return model.DefaultAISettings()
	}
	cfg, err := s.settings.Get()
	if err != nil {
		return model.DefaultAISettings()
	}
	normalized, _ := model.NormalizeAISettings(cfg.AI)
	return normalized
}

func randomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成随机 Token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func tokenFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:12])
}

func constantTimeTokenEqual(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftHash := sha256.Sum256([]byte(left))
	rightHash := sha256.Sum256([]byte(right))
	return subtle.ConstantTimeCompare(leftHash[:], rightHash[:]) == 1
}

func (s *AIService) loadTokenLocked() {
	if s.tokenLoaded {
		return
	}
	s.tokenLoaded = true
	s.tokenStorage = MCPTokenStorageMemory
	if s.credentials != nil {
		s.tokenStorage = MCPTokenStorageCredentials
		if value, err := s.credentials.Get(mcpTokenAccount); err == nil && value != "" {
			s.token = value
		}
	}
}

func (s *AIService) storeTokenLocked(value string) error {
	if s.credentials == nil {
		return errors.New("本地凭据仓储不可用，无法保存 MCP Token")
	}
	if err := s.credentials.Set(mcpTokenAccount, value); err != nil {
		return fmt.Errorf("保存 MCP Token: %w", err)
	}
	s.tokenStorage = MCPTokenStorageCredentials
	return nil
}

// EnsureToken returns the current MCP bearer token, automatically generating
// at least 256 bits of randomness when none exists. The token is stored
// directly in the bbolt credentials bucket and never in the OS keyring.
func (s *AIService) EnsureToken() (string, error) {
	if s == nil {
		return "", errors.New("AI 服务未配置")
	}
	if s.isClosed() {
		return "", errors.New("AI 服务已关闭")
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	s.loadTokenLocked()
	if s.token != "" {
		return s.token, nil
	}
	value, err := randomToken()
	if err != nil {
		return "", err
	}
	if err := s.storeTokenLocked(value); err != nil {
		return "", err
	}
	s.token = value
	return value, nil
}

// RotateToken generates and persists a fresh token, immediately invalidating
// the old token and clearing every in-memory session approval.
func (s *AIService) RotateToken() error {
	if s == nil {
		return errors.New("AI 服务未配置")
	}
	if s.isClosed() {
		return errors.New("AI 服务已关闭")
	}
	value, err := randomToken()
	if err != nil {
		return err
	}
	s.tokenMu.Lock()
	if err := s.storeTokenLocked(value); err != nil {
		s.tokenMu.Unlock()
		return err
	}
	s.token = value
	s.tokenLoaded = true
	s.tokenMu.Unlock()

	s.invalidateGeneration()
	s.policy.ClearAll()
	s.approval.DenyAll(errors.New("MCP Token 已轮换"))
	cfg := s.CurrentConfig()
	s.recordConfigAudit(cfg, cfg, true)
	s.notifyStatus()
	return nil
}

// TokenForClipboard returns the raw token to an explicit user clipboard
// action. Callers must never log or audit the returned value.
func (s *AIService) TokenForClipboard() (string, error) {
	return s.EnsureToken()
}

type tokenSnapshot struct {
	configured bool
	storage    MCPTokenStorage
}

func (s *AIService) tokenStatus() tokenSnapshot {
	if s == nil {
		return tokenSnapshot{}
	}
	if s.isClosed() {
		return tokenSnapshot{}
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	s.loadTokenLocked()
	return tokenSnapshot{
		configured: s.token != "", storage: s.tokenStorage,
	}
}

// AuthenticateBearer performs a constant-time comparison against the current
// token and returns a non-secret client identifier.
func (s *AIService) AuthenticateBearer(presented string) (string, bool) {
	if s == nil || s.isClosed() || presented == "" {
		return "", false
	}
	s.tokenMu.Lock()
	s.loadTokenLocked()
	current := s.token
	s.tokenMu.Unlock()
	if current == "" || !constantTimeTokenEqual(presented, current) {
		return "", false
	}
	return "bearer:" + tokenFingerprint(current), true
}

// ValidateLoopbackBindHost is shared by runtime validation and tests.
func ValidateLoopbackBindHost(host string) error {
	if !model.IsLoopbackBindHost(host) {
		return fmt.Errorf("MCP 仅允许绑定回环地址 127.0.0.1 或 ::1，拒绝 %q", host)
	}
	return nil
}

func (s *AIService) resetExecContextLocked() {
	if s.execCtx == nil || s.execCtx.Err() != nil {
		s.execCtx, s.execCancel = context.WithCancel(context.Background())
	}
}

func (s *AIService) cancelExecContext() {
	s.execMu.Lock()
	if s.execCancel != nil {
		s.execCancel()
	}
	s.execMu.Unlock()
}

func (s *AIService) execRootContext() context.Context {
	s.execMu.Lock()
	defer s.execMu.Unlock()
	if s.execCtx == nil || s.execCtx.Err() != nil {
		s.execCtx, s.execCancel = context.WithCancel(context.Background())
	}
	return s.execCtx
}

func (s *AIService) invalidateGeneration() {
	s.runtimeMu.Lock()
	s.generation++
	s.runtimeMu.Unlock()
}

func (s *AIService) stopServerError(reason error) error {
	s.cancelExecContext()
	s.policy.ClearAll()
	s.approval.DenyAll(reason)
	if s.ops != nil {
		s.ops.CloseAll()
	}
	s.runtimeMu.Lock()
	runtime := s.runtime
	wasRunning := s.running
	s.running = false
	s.endpoint = ""
	s.generation++
	s.runtimeMu.Unlock()
	if runtime != nil && wasRunning {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := runtime.Stop(ctx); err != nil {
			s.runtimeMu.Lock()
			s.serverError = ai.SafeErrorMessage(err)
			s.runtimeMu.Unlock()
			return err
		}
	}
	return nil
}

func (s *AIService) applyRuntime(cfg model.AISettings) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	if s.isClosed() {
		return errors.New("AI 服务已关闭")
	}
	if !cfg.Enabled {
		if err := s.stopServerError(errors.New("MCP 服务已停用")); err != nil {
			return err
		}
		s.runtimeMu.Lock()
		s.serverError = ""
		s.activeHost = ""
		s.activePort = 0
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return nil
	}
	if err := ValidateLoopbackBindHost(cfg.BindHost); err != nil {
		_ = s.stopServerError(errors.New("MCP 监听地址无效"))
		s.runtimeMu.Lock()
		s.serverError = err.Error()
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return err
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		err := fmt.Errorf("MCP 端口无效: %d", cfg.Port)
		_ = s.stopServerError(err)
		s.runtimeMu.Lock()
		s.serverError = err.Error()
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return err
	}
	if cfg.AuthMode == model.AIAuthAnonymous && !model.IsLoopbackBindHost(cfg.BindHost) {
		err := errors.New("匿名模式仅允许回环地址")
		_ = s.stopServerError(err)
		s.runtimeMu.Lock()
		s.serverError = err.Error()
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return err
	}
	if cfg.AuthMode == model.AIAuthBearer {
		if _, err := s.EnsureToken(); err != nil {
			_ = s.stopServerError(err)
			s.runtimeMu.Lock()
			s.serverError = ai.SafeErrorMessage(err)
			s.runtimeMu.Unlock()
			s.notifyStatus()
			return err
		}
	}

	s.runtimeMu.Lock()
	runtime := s.runtime
	running := s.running
	activeHost := s.activeHost
	activePort := s.activePort
	ipcPath := s.ipcPath
	s.runtimeMu.Unlock()
	if runtime == nil {
		err := errors.New("MCP 服务运行时未配置")
		s.runtimeMu.Lock()
		s.running = false
		s.serverError = err.Error()
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return err
	}
	if running {
		status := runtime.Status()
		if !status.Running {
			running = false
		}
	}
	if running && activeHost == cfg.BindHost && activePort == cfg.Port {
		s.runtimeMu.Lock()
		s.serverError = ""
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return nil
	}
	if running {
		if err := s.stopServerError(errors.New("MCP 监听地址已变化")); err != nil {
			return err
		}
	}

	s.execMu.Lock()
	s.resetExecContextLocked()
	s.execMu.Unlock()
	endpoint, err := runtime.Start(context.Background(), MCPServerConfig{
		Host: cfg.BindHost, Port: cfg.Port, IPCConfigPath: ipcPath,
	})
	s.runtimeMu.Lock()
	if err != nil {
		s.running = false
		s.endpoint = ""
		s.serverError = ai.SafeErrorMessage(err)
		s.activeHost = ""
		s.activePort = 0
		s.generation++
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return err
	}
	s.running = true
	s.endpoint = endpoint
	s.serverError = ""
	s.activeHost = cfg.BindHost
	s.activePort = cfg.Port
	s.generation++
	s.runtimeMu.Unlock()
	s.notifyStatus()
	return nil
}

func (s *AIService) isClosed() bool {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return s.closed
}

// AutoStart starts the MCP server if the persisted setting is enabled. It is
// called by the application after the UI and core services are ready.
func (s *AIService) AutoStart(ctx context.Context) error {
	if ctx != nil {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		default:
		}
	}
	cfg := s.CurrentConfig()
	if !cfg.Enabled {
		s.runtimeMu.Lock()
		if !s.closed {
			s.running = false
			s.endpoint = ""
			s.serverError = ""
		}
		s.runtimeMu.Unlock()
		s.notifyStatus()
		return nil
	}
	return s.applyRuntime(cfg)
}

// HandleSettingsSaved is invoked synchronously after any settings save. It
// hot-applies AI configuration, server lifecycle and session invalidation,
// then records a redacted configuration-change audit.
func (s *AIService) HandleSettingsSaved(old, new model.Settings) {
	if s == nil {
		return
	}
	if old.AI == new.AI {
		s.notifyStatus()
		return
	}
	oldAI, newAI := old.AI, new.AI
	if oldAI.AuthMode != newAI.AuthMode || oldAI.PolicyMode != newAI.PolicyMode ||
		oldAI.Enabled != newAI.Enabled || !newAI.Enabled {
		s.policy.ClearAll()
		s.approval.DenyAll(errors.New("AI 安全设置已变更"))
		s.invalidateGeneration()
	}
	if err := s.applyRuntime(newAI); err != nil {
		log.Printf("event=ai.server.apply err=%v", err)
	}
	s.recordConfigAudit(oldAI, newAI, false)
	s.notifyStatus()
}

func (s *AIService) recordConfigAudit(old, new model.AISettings, tokenRotated bool) {
	if s == nil || s.audit == nil {
		return
	}
	retention := new.AuditRetentionDays
	if retention < model.MinAIAuditRetentionDays || retention > model.MaxAIAuditRetentionDays {
		retention = old.AuditRetentionDays
	}
	if retention < model.MinAIAuditRetentionDays || retention > model.MaxAIAuditRetentionDays {
		retention = model.DefaultAIAuditRetentionDays
	}
	tokens := s.tokenStatus()
	summary := fmt.Sprintf(
		"enabled=%t,auth_mode=%s,policy_mode=%s,approval_timeout=%d,audit_enabled=%t,audit_retention=%d,bind=%s:%d,token_rotated=%t,token_storage=%s",
		new.Enabled, new.AuthMode, new.PolicyMode, new.ApprovalTimeoutSecs,
		new.AuditEnabled, new.AuditRetentionDays, new.BindHost, new.Port,
		tokenRotated, tokens.storage,
	)
	record := model.AIAuditRecord{
		ID:               model.NewID("aud"),
		At:               time.Now().UTC(),
		Client:           "local-ui",
		AuthMode:         "local",
		Tool:             "settings.ai",
		Risk:             string(ai.RiskL3),
		TargetType:       "settings",
		TargetID:         "ai",
		ArgumentsSummary: ai.RedactSafe(summary),
		Decision:         "config",
		Status:           model.AuditStatusSuccess,
	}
	if err := s.audit.Put(record, retention); err != nil && !errors.Is(err, ErrAuditUnavailable) {
		log.Printf("event=ai.audit.config err=%v", err)
	}
}

// ClientConfig builds the MCP client snippet for an explicit copy action. It
// is never written to settings, logs or audit rows.
func (s *AIService) ClientConfig() (string, error) {
	cfg := s.CurrentConfig()
	endpoint := model.AIEndpointURL(cfg.BindHost, cfg.Port)
	status := s.Status()
	if status.Running && status.Endpoint != "" {
		endpoint = status.Endpoint
	}
	server := map[string]any{"type": "http", "url": endpoint}
	if cfg.AuthMode == model.AIAuthBearer {
		token, err := s.EnsureToken()
		if err != nil {
			return "", err
		}
		server["headers"] = map[string]string{"Authorization": "Bearer " + token}
	} else {
		server["auth"] = "anonymous"
	}
	snippet := map[string]any{
		"mcpServers": map[string]any{"mterm": server},
	}
	encoded, err := json.MarshalIndent(snippet, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// AuditRecords returns recent redacted audit rows for the AI settings page.
func (s *AIService) AuditRecords(limit int) ([]model.AIAuditRecord, error) {
	if s == nil || s.audit == nil {
		return nil, ErrAuditUnavailable
	}
	return s.audit.Recent(limit)
}

// RecordHighRiskConfirmation persists an explicit risk confirmation result.
func (s *AIService) RecordHighRiskConfirmation(kind string, confirmed bool) {
	if s == nil || s.audit == nil {
		return
	}
	cfg := s.CurrentConfig()
	_ = s.audit.RecordHighRiskConfirmation(kind, confirmed, cfg.AuditRetentionDays)
}

// RecordAuthFailure records a redacted authentication denial when audit is on.
func (s *AIService) RecordAuthFailure(client ToolClient, path, code string) {
	if s == nil || s.audit == nil {
		return
	}
	cfg := s.CurrentConfig()
	s.audit.RecordAuthFailure(client, path, code, cfg.AuditEnabled, cfg.AuditRetentionDays)
}

// Status returns a lock-safe immutable view for UI and tests.
func (s *AIService) Status() AIStatus {
	cfg := s.CurrentConfig()
	tokens := s.tokenStatus()
	assistantEnabled := false
	if s.settings != nil {
		if full, err := s.settings.Get(); err == nil {
			assistantEnabled = full.Assistant.BuiltinAssistantEnabled
		}
	}
	status := AIStatus{
		BindHost: cfg.BindHost, Port: cfg.Port, AuthMode: cfg.AuthMode, PolicyMode: cfg.PolicyMode,
		ApprovalTimeoutSecs: cfg.ApprovalTimeoutSecs,
		AuditEnabled:        cfg.AuditEnabled, BuiltinAssistantEnabled: assistantEnabled,
		TokenConfigured: tokens.configured, TokenStorage: tokens.storage,
	}
	if tokens.configured {
		status.TokenMasked = "••••••••••••"
	}
	s.runtimeMu.RLock()
	runtime := s.runtime
	running := s.running
	endpoint := s.endpoint
	serverErr := s.serverError
	closed := s.closed
	s.runtimeMu.RUnlock()
	if !cfg.Enabled || closed {
		status.State = "stopped"
		return status
	}
	ipcReady := false
	if runtime != nil {
		rt := runtime.Status()
		ipcReady = rt.IPCReady
		if !rt.Running && running {
			running = false
		}
		if rt.Error != "" && serverErr == "" {
			serverErr = rt.Error
		}
	}
	status.IPCReady = ipcReady && running
	if running {
		status.State = "running"
		status.Running = true
		status.Endpoint = endpoint
		return status
	}
	if serverErr != "" {
		status.State = "error"
		status.Error = serverErr
		return status
	}
	status.State = "stopped"
	return status
}

// StopServer disables the running listener while preserving persisted
// settings; pending approvals and in-flight operations fail closed.
func (s *AIService) StopServer() {
	if s == nil {
		return
	}
	s.lifecycleMu.Lock()
	if !s.isClosed() {
		_ = s.stopServerError(ErrAIApprovalStopped)
	}
	s.lifecycleMu.Unlock()
	s.notifyStatus()
}

// Close permanently stops the MCP server and releases all AI-owned resources.
func (s *AIService) Close() {
	if s == nil {
		return
	}
	s.lifecycleMu.Lock()
	s.runtimeMu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	s.runtimeMu.Unlock()
	if !alreadyClosed {
		_ = s.stopServerError(ErrAIApprovalStopped)
		if s.ops != nil {
			s.ops.Shutdown()
		}
		s.approval.SetAvailable(false)
	}
	s.lifecycleMu.Unlock()
	s.tokenMu.Lock()
	s.token = ""
	s.tokenLoaded = false
	s.tokenMu.Unlock()
	s.notifyStatus()
}

// ActiveGeneration changes on token rotation, auth/policy changes and server
// lifecycle transitions; it scopes in-memory grants defensively.
func (s *AIService) ActiveGeneration() uint64 {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return s.generation
}
