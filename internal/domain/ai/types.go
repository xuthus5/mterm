// Package ai contains pure AI/MCP policy, risk, tool-catalog and result
// rules. It has no storage, transport or UI dependencies.
package ai

// RiskLevel is the stable risk classification attached to every exposed tool.
type RiskLevel string

const (
	RiskL0 RiskLevel = "L0"
	RiskL1 RiskLevel = "L1"
	RiskL2 RiskLevel = "L2"
	RiskL3 RiskLevel = "L3"
)

// ValidRisk reports whether v is one of the four modelled risk levels.
func ValidRisk(v RiskLevel) bool {
	switch v {
	case RiskL0, RiskL1, RiskL2, RiskL3:
		return true
	default:
		return false
	}
}

// PolicyOutcome is the result of evaluating a policy for one risk level.
type PolicyOutcome string

const (
	PolicyAllow    PolicyOutcome = "allow"
	PolicyDeny     PolicyOutcome = "deny"
	PolicyApproval PolicyOutcome = "approval"
)

// ApprovalMode describes how a call was authorized.
const (
	ApprovalAuto            = "auto"
	ApprovalApprovedOnce    = "approved_once"
	ApprovalApprovedSession = "approved_session"
	ApprovalYOLO            = "yolo"
)

// ApprovalDecision is a user's answer to one pending approval request.
type ApprovalDecision string

const (
	ApprovalDeny         ApprovalDecision = "deny"
	ApprovalAllowOnce    ApprovalDecision = "allow_once"
	ApprovalAllowSession ApprovalDecision = "allow_session"
)

// ErrorCode is the stable machine-readable code used in tool and audit errors.
type ErrorCode string

const (
	ErrCodeAuthRequired          ErrorCode = "auth_required"
	ErrCodePolicyDenied          ErrorCode = "policy_denied"
	ErrCodeApprovalRequired      ErrorCode = "approval_required"
	ErrCodeApprovalDenied        ErrorCode = "approval_denied"
	ErrCodeApprovalTimeout       ErrorCode = "approval_timeout"
	ErrCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrCodeHostNotFound          ErrorCode = "host_not_found"
	ErrCodeNotFound              ErrorCode = "not_found"
	ErrCodeHostKeyChanged        ErrorCode = "host_key_changed"
	ErrCodeHostKeyUnknown        ErrorCode = "host_key_unknown"
	ErrCodeRemoteTimeout         ErrorCode = "remote_timeout"
	ErrCodeCancelled             ErrorCode = "cancelled"
	ErrCodeRateLimited           ErrorCode = "rate_limited"
	ErrCodeInternalError         ErrorCode = "internal_error"
	ErrCodeAuditUnavailable      ErrorCode = "audit_unavailable"
	ErrCodeInteractiveRequired   ErrorCode = "interactive_required"
	ErrCodeExposureConfirmNeeded ErrorCode = "exposure_confirmation_required"
	ErrCodeAssistantDisabled     ErrorCode = "assistant_disabled"
	ErrCodeAssistantBusy         ErrorCode = "assistant_busy"
	ErrCodeModelUnavailable      ErrorCode = "model_unavailable"
	ErrCodeModelAuthFailed       ErrorCode = "model_auth_failed"
	ErrCodeModelRateLimited      ErrorCode = "model_rate_limited"
	ErrCodeModelBadResponse      ErrorCode = "model_bad_response"
)

// ToolError is the stable error object returned by tools and resources.
type ToolError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// ResultMeta carries common metadata for every tool/resource result.
type ResultMeta struct {
	Truncated       bool   `json:"truncated"`
	DurationMS      int64  `json:"duration_ms"`
	Approval        string `json:"approval,omitempty"`
	HasMore         bool   `json:"has_more,omitempty"`
	NextOffset      int    `json:"next_offset,omitempty"`
	Total           int    `json:"total,omitempty"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
	OutputEncoding  string `json:"output_encoding,omitempty"`
	NonUTF8Replaced bool   `json:"non_utf8_replaced,omitempty"`
	OutputBytes     int64  `json:"output_bytes,omitempty"`
}

// ToolResult is the uniform success/error envelope for MCP tools and
// resources. Data is nil on error and Error is nil on success.
type ToolResult struct {
	OK        bool       `json:"ok"`
	RequestID string     `json:"request_id"`
	Data      any        `json:"data"`
	Meta      ResultMeta `json:"meta"`
	Error     *ToolError `json:"error"`
}

// SuccessResult builds a successful envelope.
func SuccessResult(requestID string, data any, meta ResultMeta) ToolResult {
	return ToolResult{OK: true, RequestID: requestID, Data: data, Meta: meta}
}

// ErrorResult builds a structured error envelope.
func ErrorResult(requestID string, code ErrorCode, message string, meta ResultMeta) ToolResult {
	return ToolResult{
		OK: false, RequestID: requestID, Meta: meta,
		Error: &ToolError{Code: code, Message: message},
	}
}

// ToolSpec is the complete protocol-neutral description of an exposed tool.
type ToolSpec struct {
	Name        string
	Title       string
	Description string
	Risk        RiskLevel
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
	InputSchema map[string]any
}

// PolicyName returns the model policy string for a tool evaluation.
func PolicyName(outcome PolicyOutcome) string {
	switch outcome {
	case PolicyAllow:
		return "allow"
	case PolicyApproval:
		return "approval"
	default:
		return string(PolicyDeny)
	}
}

// IsMutating reports whether the risk level changes remote or local state.
func IsMutating(risk RiskLevel) bool {
	return risk == RiskL2 || risk == RiskL3
}
