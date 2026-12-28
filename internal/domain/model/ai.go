package model

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	AIAuthBearer    = "bearer"
	AIAuthAnonymous = "anonymous"

	AIPolicyReadOnly = "readonly"
	AIPolicyApproval = "approval"
	AIPolicyYOLO     = "yolo"

	DefaultAIBindHost             = "127.0.0.1"
	DefaultAIPort                 = 8765
	DefaultAIApprovalTimeoutSecs  = 120
	MinAIApprovalTimeoutSecs      = 15
	MaxAIApprovalTimeoutSecs      = 600
	DefaultAIAuditRetentionDays   = 30
	MinAIAuditRetentionDays       = 1
	MaxAIAuditRetentionDays       = 365
	DefaultAIPageSize             = 50
	MaxAIPageSize                 = 200
	MaxAIAuditEntries             = 10000
	DefaultAIApprovalTimeoutLabel = 120

	AssistantProtocolOpenAIChat      = "openai-chat"
	AssistantProtocolOpenAIResponses = "openai-responses"
	AssistantProtocolAnthropic       = "anthropic"
	AssistantProtocolGemini          = "gemini"

	DefaultAssistantProtocol             = AssistantProtocolOpenAIChat
	DefaultAssistantBaseURLOpenAI        = "https://api.openai.com/v1"
	DefaultAssistantBaseURLAnthropic     = "https://api.anthropic.com"
	DefaultAssistantBaseURLGemini        = "https://generativelanguage.googleapis.com/v1beta"
	DefaultAssistantTimeoutSecs          = 60
	MinAssistantTimeoutSecs              = 5
	MaxAssistantTimeoutSecs              = 600
	DefaultAssistantMaxOutput            = 2048
	MinAssistantMaxOutput                = 64
	MaxAssistantMaxOutput                = 32768
	DefaultAssistantMaxToolRounds        = 6
	MinAssistantMaxToolRounds            = 1
	MaxAssistantMaxToolRounds            = 16
	MaxAssistantProviders                = 32
	DefaultAssistantProviderNameFallback = "模型提供商"
)

const (
	AuditStatusExecuting = "executing"
	AuditStatusSuccess   = "success"
	AuditStatusError     = "error"
	AuditStatusDenied    = "denied"
	AuditStatusCancelled = "cancelled"
	AuditStatusTimeout   = "timeout"
)

// AISettings controls the application-level MCP server, policy and audit.
// The MCP bearer token is deliberately absent: it lives in the dedicated
// bbolt credentials bucket, never in the settings JSON.
type AISettings struct {
	Enabled             bool   `json:"enabled"`
	BindHost            string `json:"bindHost"`
	Port                int    `json:"port"`
	AuthMode            string `json:"authMode"`
	PolicyMode          string `json:"policyMode"`
	ApprovalTimeoutSecs int    `json:"approvalTimeoutSecs"`
	AuditEnabled        bool   `json:"auditEnabled"`
	AuditRetentionDays  int    `json:"auditRetentionDays"`
}

// AssistantSettings configures the built-in session assistant and its model
// service providers. API keys are stored separately in the credentials bucket.
type AssistantSettings struct {
	BuiltinAssistantEnabled bool                       `json:"builtinAssistantEnabled,omitempty"`
	ActiveProviderID        string                     `json:"activeProviderId,omitempty"`
	Providers               []AssistantProviderProfile `json:"providers,omitempty"`
}

// AssistantProviderProfile is one independently configurable model service.
// Streaming is a pointer so an omitted old value defaults to true while an
// explicit false is preserved.
type AssistantProviderProfile struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Protocol          string `json:"protocol"`
	BaseURL           string `json:"baseUrl"`
	AllowInsecureHTTP bool   `json:"allowInsecureHttp,omitempty"`
	Model             string `json:"model"`
	Streaming         *bool  `json:"streaming,omitempty"`
	TimeoutSecs       int    `json:"timeoutSecs"`
	MaxOutput         int    `json:"maxOutput"`
	MaxToolRounds     int    `json:"maxToolRounds"`
}

func DefaultAssistantSettings() AssistantSettings {
	return AssistantSettings{}
}

func DefaultAssistantProviderProfile(protocol string) AssistantProviderProfile {
	protocol = normalizeAssistantProtocol(protocol)
	streaming := true
	return AssistantProviderProfile{
		Protocol: protocol, BaseURL: defaultAssistantBaseURL(protocol), Streaming: &streaming,
		TimeoutSecs: DefaultAssistantTimeoutSecs, MaxOutput: DefaultAssistantMaxOutput,
		MaxToolRounds: DefaultAssistantMaxToolRounds,
	}
}

// AssistantStreamingEnabled resolves the tri-state streaming setting.
func AssistantStreamingEnabled(v AssistantProviderProfile) bool {
	return v.Streaming == nil || *v.Streaming
}

// AssistantBoolPtr returns a pointer suitable for storing an explicit streaming
// choice in AssistantProviderProfile.
func AssistantBoolPtr(v bool) *bool { return &v }

// DefaultAISettings returns the conservative installation defaults: server
// off, loopback only, bearer authentication, approval policy and audit on.
func DefaultAISettings() AISettings {
	return AISettings{
		Enabled:             false,
		BindHost:            DefaultAIBindHost,
		Port:                DefaultAIPort,
		AuthMode:            AIAuthBearer,
		PolicyMode:          AIPolicyApproval,
		ApprovalTimeoutSecs: DefaultAIApprovalTimeoutSecs,
		AuditEnabled:        true,
		AuditRetentionDays:  DefaultAIAuditRetentionDays,
	}
}

// NormalizeAISettings repairs invalid or missing fields without switching an
// intentionally configured non-loopback bind address: startup must reject
// that address with a visible error instead of silently changing it.
func NormalizeAISettings(v AISettings) (AISettings, []string) {
	def := DefaultAISettings()
	var warnings []string
	warn := func(label string) { warnings = append(warnings, label) }

	v.BindHost = strings.TrimSpace(strings.Trim(v.BindHost, "[]"))
	if v.BindHost == "" {
		v.BindHost = def.BindHost
		warn("MCP 绑定地址")
	}
	if v.Port == 0 {
		v.Port = def.Port
	} else if v.Port < 1 || v.Port > 65535 {
		v.Port = def.Port
		warn("MCP 端口")
	}
	v.AuthMode = strings.ToLower(strings.TrimSpace(v.AuthMode))
	switch v.AuthMode {
	case "":
		v.AuthMode = def.AuthMode
		warn("MCP 认证方式")
	case AIAuthBearer, AIAuthAnonymous:
	default:
		v.AuthMode = def.AuthMode
		warn("MCP 认证方式")
	}
	v.PolicyMode = strings.ToLower(strings.TrimSpace(v.PolicyMode))
	switch v.PolicyMode {
	case "":
		v.PolicyMode = def.PolicyMode
		warn("AI 安全策略")
	case AIPolicyReadOnly, AIPolicyApproval, AIPolicyYOLO:
	default:
		v.PolicyMode = def.PolicyMode
		warn("AI 安全策略")
	}
	if v.ApprovalTimeoutSecs == 0 {
		v.ApprovalTimeoutSecs = def.ApprovalTimeoutSecs
	} else if v.ApprovalTimeoutSecs < MinAIApprovalTimeoutSecs || v.ApprovalTimeoutSecs > MaxAIApprovalTimeoutSecs {
		v.ApprovalTimeoutSecs = def.ApprovalTimeoutSecs
		warn("审批超时")
	}
	if v.AuditRetentionDays == 0 {
		v.AuditRetentionDays = def.AuditRetentionDays
	} else if v.AuditRetentionDays < MinAIAuditRetentionDays || v.AuditRetentionDays > MaxAIAuditRetentionDays {
		v.AuditRetentionDays = def.AuditRetentionDays
		warn("审计保留天数")
	}
	return v, warnings
}

// NormalizeAssistantSettings repairs missing/invalid provider profiles while
// preserving explicit streaming=false choices and provider order.
func NormalizeAssistantSettings(v AssistantSettings) (AssistantSettings, []string) {
	var warnings []string
	warn := func(label string) { warnings = append(warnings, label) }
	if len(v.Providers) > MaxAssistantProviders {
		v.Providers = v.Providers[:MaxAssistantProviders]
		warn("模型提供商数量")
	}
	usedIDs := map[string]bool{}
	for i := range v.Providers {
		p := &v.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		if !validAssistantProviderID(p.ID) {
			for n := i + 1; ; n++ {
				candidate := fmt.Sprintf("provider-%d", n)
				if !usedIDs[candidate] {
					p.ID = candidate
					break
				}
			}
			warn("模型提供商 ID")
		}
		if usedIDs[p.ID] {
			original := p.ID
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s-%d", original, n)
				if !usedIDs[candidate] {
					p.ID = candidate
					break
				}
			}
			warn("模型提供商 ID")
		}
		usedIDs[p.ID] = true
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			p.Name = DefaultAssistantProviderNameFallback + " " + p.ID
		} else if len(p.Name) > maxAssistantProviderNameBytes || strings.ContainsFunc(p.Name, unicode.IsControl) {
			p.Name = DefaultAssistantProviderNameFallback + " " + p.ID
			warn("模型提供商名称")
		}
		rawProtocol := strings.ToLower(strings.TrimSpace(p.Protocol))
		if rawProtocol != "" && !validAssistantProtocol(rawProtocol) {
			warn("模型服务协议")
		}
		p.Protocol = normalizeAssistantProtocol(rawProtocol)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		if p.BaseURL == "" {
			p.BaseURL = defaultAssistantBaseURL(p.Protocol)
		} else if ValidateAssistantModelBaseURL(p.BaseURL, p.AllowInsecureHTTP) != nil {
			p.BaseURL = defaultAssistantBaseURL(p.Protocol)
			warn("模型服务地址")
		}
		p.Model = strings.TrimSpace(p.Model)
		if len(p.Model) > maxAssistantModelNameBytes || strings.ContainsFunc(p.Model, unicode.IsControl) {
			p.Model = ""
			warn("模型名称")
		}
		if p.TimeoutSecs == 0 {
			p.TimeoutSecs = DefaultAssistantTimeoutSecs
		} else if p.TimeoutSecs < MinAssistantTimeoutSecs || p.TimeoutSecs > MaxAssistantTimeoutSecs {
			p.TimeoutSecs = DefaultAssistantTimeoutSecs
			warn("模型请求超时")
		}
		if p.MaxOutput == 0 {
			p.MaxOutput = DefaultAssistantMaxOutput
		} else if p.MaxOutput < MinAssistantMaxOutput || p.MaxOutput > MaxAssistantMaxOutput {
			p.MaxOutput = DefaultAssistantMaxOutput
			warn("模型输出上限")
		}
		if p.MaxToolRounds == 0 {
			p.MaxToolRounds = DefaultAssistantMaxToolRounds
		} else if p.MaxToolRounds < MinAssistantMaxToolRounds || p.MaxToolRounds > MaxAssistantMaxToolRounds {
			p.MaxToolRounds = DefaultAssistantMaxToolRounds
			warn("模型工具轮数")
		}
	}
	v.ActiveProviderID = strings.TrimSpace(v.ActiveProviderID)
	found := false
	for _, provider := range v.Providers {
		if provider.ID == v.ActiveProviderID {
			found = true
			break
		}
	}
	if !found {
		if v.ActiveProviderID != "" {
			warn("当前模型提供商")
		}
		v.ActiveProviderID = ""
		if len(v.Providers) > 0 {
			v.ActiveProviderID = v.Providers[0].ID
		}
	}
	return v, warnings
}

const (
	maxAssistantProviderIDBytes   = 64
	maxAssistantProviderNameBytes = 128
	maxAssistantModelNameBytes    = 256
	maxAssistantBaseURLBytes      = 2048
)

func validAssistantProviderID(id string) bool {
	if id == "" || len(id) > maxAssistantProviderIDBytes {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// ValidateAssistantProviderProfile validates one provider before use.
func ValidateAssistantProviderProfile(v AssistantProviderProfile) error {
	if !validAssistantProviderID(strings.TrimSpace(v.ID)) {
		return errors.New("模型提供商 ID 只能包含字母、数字、点、下划线和连字符，且不超过 64 个字符")
	}
	name := strings.TrimSpace(v.Name)
	if name == "" {
		return errors.New("模型提供商名称不能为空")
	}
	if len(name) > maxAssistantProviderNameBytes || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("模型提供商名称过长或包含控制字符")
	}
	if !validAssistantProtocol(v.Protocol) {
		return fmt.Errorf("不支持的模型服务协议: %s", v.Protocol)
	}
	if len(strings.TrimSpace(v.BaseURL)) > maxAssistantBaseURLBytes {
		return errors.New("模型服务地址过长")
	}
	if err := ValidateAssistantModelBaseURL(v.BaseURL, v.AllowInsecureHTTP); err != nil {
		return err
	}
	modelName := strings.TrimSpace(v.Model)
	if modelName == "" {
		return errors.New("模型名称不能为空")
	}
	if len(modelName) > maxAssistantModelNameBytes || strings.ContainsFunc(modelName, unicode.IsControl) {
		return errors.New("模型名称过长或包含控制字符")
	}
	if v.TimeoutSecs < MinAssistantTimeoutSecs || v.TimeoutSecs > MaxAssistantTimeoutSecs {
		return fmt.Errorf("模型请求超时必须在 %d-%d 秒之间", MinAssistantTimeoutSecs, MaxAssistantTimeoutSecs)
	}
	if v.MaxOutput < MinAssistantMaxOutput || v.MaxOutput > MaxAssistantMaxOutput {
		return fmt.Errorf("模型输出上限必须在 %d-%d 之间", MinAssistantMaxOutput, MaxAssistantMaxOutput)
	}
	if v.MaxToolRounds < MinAssistantMaxToolRounds || v.MaxToolRounds > MaxAssistantMaxToolRounds {
		return fmt.Errorf("模型工具轮数必须在 %d-%d 之间", MinAssistantMaxToolRounds, MaxAssistantMaxToolRounds)
	}
	return nil
}

func validAssistantProtocol(protocol string) bool {
	switch protocol {
	case AssistantProtocolOpenAIChat, AssistantProtocolOpenAIResponses, AssistantProtocolAnthropic, AssistantProtocolGemini:
		return true
	default:
		return false
	}
}

func normalizeAssistantProtocol(protocol string) string {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if validAssistantProtocol(protocol) {
		return protocol
	}
	return DefaultAssistantProtocol
}

func defaultAssistantBaseURL(protocol string) string {
	switch normalizeAssistantProtocol(protocol) {
	case AssistantProtocolOpenAIResponses, AssistantProtocolOpenAIChat:
		return DefaultAssistantBaseURLOpenAI
	case AssistantProtocolAnthropic:
		return DefaultAssistantBaseURLAnthropic
	case AssistantProtocolGemini:
		return DefaultAssistantBaseURLGemini
	default:
		return DefaultAssistantBaseURLOpenAI
	}
}

// ValidateAssistantModelBaseURL permits HTTPS, or HTTP when either the host is
// loopback or the provider explicitly allows insecure HTTP connections. Query
// strings, fragments and userinfo are rejected so credentials cannot leak into
// URLs. This policy does not weaken TLS certificate verification for HTTPS.
func ValidateAssistantModelBaseURL(raw string, allowInsecureHTTP bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) {
		return errors.New("模型服务地址为空或包含控制字符")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("模型服务地址格式无效")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("模型服务地址仅支持 http 或 https")
	}
	if scheme == "http" && !allowInsecureHTTP && !isModelLoopbackHost(u.Hostname()) {
		return errors.New("非 HTTPS 的模型服务地址仅允许 loopback 地址")
	}
	return nil
}

func isModelLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackBindHost reports whether host is an IP loopback literal. Host
// names are rejected for listeners so DNS/hosts-file changes cannot expose
// the MCP server beyond the machine.
func IsLoopbackBindHost(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// AIEndpointURL formats the HTTP MCP endpoint for a validated bind address.
func AIEndpointURL(bindHost string, port int) string {
	host := strings.TrimSpace(strings.Trim(bindHost, "[]"))
	if host == "" {
		host = DefaultAIBindHost
	}
	if port <= 0 {
		port = DefaultAIPort
	}
	return fmt.Sprintf("http://%s/mcp", net.JoinHostPort(host, fmt.Sprint(port)))
}

// AIAuditRecord is the complete persisted audit row for one AI/MCP action or
// rejected request. It never contains credentials, tokens or remote output.
type AIAuditRecord struct {
	ID                         string    `json:"id"`
	At                         time.Time `json:"at"`
	Client                     string    `json:"client"`
	AuthMode                   string    `json:"authMode"`
	Tool                       string    `json:"tool"`
	Risk                       string    `json:"risk"`
	TargetType                 string    `json:"targetType,omitempty"`
	TargetID                   string    `json:"targetId,omitempty"`
	ArgumentsSummary           string    `json:"argumentsSummary,omitempty"`
	ArgumentsTruncated         bool      `json:"argumentsTruncated,omitempty"`
	Decision                   string    `json:"decision,omitempty"`
	ApprovalMode               string    `json:"approvalMode,omitempty"`
	Status                     string    `json:"status,omitempty"`
	ErrorCode                  string    `json:"errorCode,omitempty"`
	ExitCode                   int       `json:"exitCode,omitempty"`
	DurationMS                 int64     `json:"durationMs,omitempty"`
	OutputBytes                int64     `json:"outputBytes,omitempty"`
	Truncated                  bool      `json:"truncated,omitempty"`
	PluginID                   string    `json:"pluginId,omitempty"`
	PluginVersion              string    `json:"pluginVersion,omitempty"`
	PackageDigest              string    `json:"packageDigest,omitempty"`
	PluginPublisherFingerprint string    `json:"pluginPublisherFingerprint,omitempty"`
	PluginSource               string    `json:"pluginSource,omitempty"`
	GrantedPermissions         []string  `json:"grantedPermissions,omitempty"`
	PolicyResult               string    `json:"policyResult,omitempty"`
}
