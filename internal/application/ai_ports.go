package application

import (
	"context"
	"errors"
	"time"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

// MCPTokenStorage identifies where the MCP bearer token is stored.
type MCPTokenStorage string

const (
	MCPTokenStorageCredentials MCPTokenStorage = "credentials"
	MCPTokenStorageMemory      MCPTokenStorage = "memory"
)

// AIStatus is the immutable runtime status shown in the AI settings page.
type AIStatus struct {
	State                   string
	Running                 bool
	Endpoint                string
	Error                   string
	BindHost                string
	Port                    int
	AuthMode                string
	PolicyMode              string
	ApprovalTimeoutSecs     int
	TokenConfigured         bool
	TokenMasked             string
	TokenStorage            MCPTokenStorage
	AuditEnabled            bool
	BuiltinAssistantEnabled bool
	IPCReady                bool
}

// AssistantKeyStorage identifies where the model API key is stored. Provider
// API keys are written directly to the bbolt credentials bucket, not keyring.
type AssistantKeyStorage string

const (
	AssistantKeyStorageBolt   AssistantKeyStorage = "bbolt"
	AssistantKeyStorageMemory AssistantKeyStorage = "memory"
)

// AssistantProviderStatus is the immutable status of one model provider.
type AssistantProviderStatus struct {
	ID                string
	Name              string
	Protocol          string
	BaseURL           string
	AllowInsecureHTTP bool
	Model             string
	Streaming         bool
	TimeoutSecs       int
	MaxOutput         int
	MaxToolRounds     int
	ModelConfigured   bool
	ConfigError       string
	KeyConfigured     bool
}

// AssistantStatus is the immutable status shown for the built-in model
// assistant. API-key state is reported separately because local model servers
// may not require authentication.
type AssistantStatus struct {
	ActiveProviderID    string
	ActiveProviderName  string
	ProviderCount       int
	Providers           []AssistantProviderStatus
	ActiveConfigError   string
	ActiveKeyConfigured bool
	KeyStorage          AssistantKeyStorage
}

// AssistantToolCall is one model-requested tool invocation. Arguments is the
// raw JSON object supplied by the model and is validated by the normal tool
// execution path before any side effect.
type AssistantToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// AssistantMessage is one protocol-neutral chat message used by the model
// adapter and retained in memory for the current session.
type AssistantMessage struct {
	Role         string              `json:"role"`
	Content      string              `json:"content,omitempty"`
	ToolCalls    []AssistantToolCall `json:"tool_calls,omitempty"`
	ToolCallID   string              `json:"tool_call_id,omitempty"`
	Name         string              `json:"name,omitempty"`
	IsError      bool                `json:"is_error,omitempty"`
	ProviderID   string              `json:"provider_id,omitempty"`
	ProviderName string              `json:"provider_name,omitempty"`
	Model        string              `json:"model,omitempty"`
}

const (
	AssistantRoleSystem    = "system"
	AssistantRoleUser      = "user"
	AssistantRoleAssistant = "assistant"
	AssistantRoleTool      = "tool"

	AssistantEventDelta  = "delta"
	AssistantEventSync   = "sync"
	AssistantEventStatus = "status"
)

// AssistantModelRequest is one model-service request. APIKey is populated from
// the secret store at call time and must never be persisted or logged.
type AssistantModelRequest struct {
	ProviderID        string
	ProviderName      string
	Protocol          string
	BaseURL           string
	AllowInsecureHTTP bool
	Model             string
	APIKey            string
	Streaming         bool
	Messages          []AssistantMessage
	Tools             []ai.ToolSpec
	MaxOutput         int
}

// AssistantModelResponse is the complete model turn after streaming deltas
// have been accumulated into Message.
type AssistantModelResponse struct {
	Message      AssistantMessage
	FinishReason string
}

// AssistantModelPort is implemented by the model protocol router in
// infrastructure/modelapi (OpenAI Chat, OpenAI Responses, Anthropic, Gemini).
// onText receives incremental assistant text deltas and may be nil.
type AssistantModelPort interface {
	Chat(ctx context.Context, req AssistantModelRequest, onText func(string)) (AssistantModelResponse, error)
}

// AssistantChatContext contains only explicitly supplied session context from
// the UI. It never contains an implicit terminal buffer or hidden command log.
type AssistantChatContext struct {
	TabTitle        string
	TabKey          string
	PaneTitle       string
	PaneKey         string
	TargetHostID    string
	TargetHostLabel string
	Selection       string
	RecentCommands  []string
}

// AssistantChatRequest starts one user turn in a conversation.
type AssistantChatRequest struct {
	ConversationID string
	SessionKey     string
	Prompt         string
	Context        AssistantChatContext
}

// AssistantChatEvent is emitted to the presentation layer. Sync carries the
// complete bounded conversation snapshot; Delta carries streaming text.
type AssistantChatEvent struct {
	Type     string
	Delta    string
	Status   string
	Messages []AssistantMessage
}

// AssistantConversation is an in-memory snapshot for one pane/session. It is
// intentionally not persisted to bbolt.
type AssistantConversation struct {
	ID        string
	Messages  []AssistantMessage
	Running   bool
	UpdatedAt time.Time
}

// MCPServerConfig configures one bound Streamable HTTP listener.
type MCPServerConfig struct {
	Host          string
	Port          int
	IPCConfigPath string
}

// MCPServerStatus is reported by the protocol adapter.
type MCPServerStatus struct {
	Running  bool
	Endpoint string
	Error    string
	IPCReady bool
}

// MCPServerPort owns the local HTTP listener and protocol adapter. The
// application layer controls when it starts/stops; the composition root
// supplies the concrete presentation/mcp implementation.
type MCPServerPort interface {
	Start(ctx context.Context, cfg MCPServerConfig) (endpoint string, err error)
	Stop(ctx context.Context) error
	Status() MCPServerStatus
}

// RemoteExecRequest describes one bounded non-PTY remote command execution.
type RemoteExecRequest struct {
	Command        string
	WorkDir        string
	Timeout        time.Duration
	MaxStdoutBytes int64
	MaxStderrBytes int64
}

// RemoteExecOutput is the bounded result of one non-PTY command execution.
type RemoteExecOutput struct {
	ExitCode        int
	Stdout          []byte
	Stderr          []byte
	StdoutTruncated bool
	StderrTruncated bool
	StdoutBytes     int64
	StderrBytes     int64
	Encoding        string
	NonUTF8Replaced bool
	Duration        time.Duration
}

// RemoteExecPort executes a non-interactive command over an authenticated
// SSH transport without creating a PTY or touching a visible terminal.
type RemoteExecPort interface {
	Exec(ctx context.Context, transport SSHTransport, req RemoteExecRequest) (RemoteExecOutput, error)
}

// AIAuditRepository persists bounded, redacted AI/MCP audit rows.
type AIAuditRepository interface {
	PutAudit(record model.AIAuditRecord, retentionDays, maxEntries int, now time.Time) error
	AuditRecords(limit int) ([]model.AIAuditRecord, error)
}

// ToolClient identifies the caller of a tool/resource invocation and scopes
// in-memory session approvals to one authenticated client connection.
type ToolClient struct {
	AuthMode             string
	Client               string
	ConnectionID         string
	RequestID            string
	PluginID             string
	PluginVersion        string
	PackageDigest        string
	PublisherFingerprint string
	Source               string
	GrantedPermissions   []string
}

// PendingApproval is one queued L2/L3 request shown in the global approval UI.
type PendingApproval struct {
	ID         string
	RequestID  string
	Client     string
	AuthMode   string
	Tool       string
	Risk       ai.RiskLevel
	TargetType string
	TargetID   string
	Arguments  string
	CreatedAt  time.Time
	Deadline   time.Time
}

// OpsOutcome carries one operation's bounded data and result metadata.
type OpsOutcome struct {
	Data            any
	Truncated       bool
	HasMore         bool
	NextOffset      int
	Total           int
	OutputBytes     int64
	ExitCode        int
	StdoutTruncated bool
	StderrTruncated bool
	OutputEncoding  string
	NonUTF8Replaced bool
}

var (
	// ErrHostKeyChanged and ErrHostKeyUnknown are strict host-key failures
	// that AI operations never auto-confirm, even in YOLO mode.
	ErrHostKeyChanged = errors.New("主机密钥已变化")
	ErrHostKeyUnknown = errors.New("未知主机密钥")

	// ErrAIApprovalDenied, ErrAIApprovalTimeout and ErrAIApprovalUnavailable
	// are mapped to stable MCP error codes.
	ErrAIApprovalDenied      = errors.New("用户拒绝了审批请求")
	ErrAIApprovalTimeout     = errors.New("审批请求超时")
	ErrAIApprovalUnavailable = errors.New("审批界面不可用")
	ErrAIApprovalStopped     = errors.New("MCP 服务已停止")
)

// ToolCallError is an application-level error with a stable AI error code.
type ToolCallError struct {
	Code    ai.ErrorCode
	Message string
	Cause   error
}

func (e *ToolCallError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return string(e.Code)
}

func (e *ToolCallError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewToolCallError constructs a structured setup/execution error.
func NewToolCallError(code ai.ErrorCode, message string) error {
	return &ToolCallError{Code: code, Message: message}
}
