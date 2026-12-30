package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	"mterm/internal/domain/plugin"
	"mterm/internal/domain/security"
)

// HostBridge connects plugin host calls to mterm's existing AI Ops service.
// Every mutating operation therefore passes through the same policy, approval,
// and audit path as an MCP tool call, with plugin provenance recorded.
type HostBridge struct {
	ai             *application.AIService
	sessionRead    application.SessionReadPort
	terminalInsert application.SessionTerminalPort
}

func NewHostBridge(ai *application.AIService, sessionRead application.SessionReadPort, terminalInsert application.SessionTerminalPort) *HostBridge {
	return &HostBridge{ai: ai, sessionRead: sessionRead, terminalInsert: terminalInsert}
}

type hostOperationSpec struct {
	Tool       string
	Permission string
}

var hostOperationSpecs = map[string]hostOperationSpec{
	"hosts.list":              {ai.ToolListHosts, plugin.PermissionHostsRead},
	"ssh.execute":             {ai.ToolRunRemoteCommand, plugin.PermissionSSHExecute},
	"sftp.read":               {ai.ToolReadRemoteText, plugin.PermissionSFTPRead},
	"sftp.write":              {ai.ToolWriteRemoteText, plugin.PermissionSFTPWrite},
	"tunnels.list":            {ai.ToolListTunnels, plugin.PermissionTunnelsManage},
	"tunnels.start":           {ai.ToolStartTunnel, plugin.PermissionTunnelsManage},
	"tunnels.stop":            {ai.ToolStopTunnel, plugin.PermissionTunnelsManage},
	"session.system.snapshot": {"", plugin.PermissionSessionSystemRead},
	"session.kubectl":         {"", plugin.PermissionSessionK8sRead},
	"session.terminal.insert": {"", plugin.PermissionSessionTerminalInsert},
}

func (b *HostBridge) Invoke(ctx context.Context, caller application.PluginHostCaller, operation string, params json.RawMessage) (any, error) {
	if b == nil {
		return nil, hostFailure(hostErrUnavailable, "核心操作服务不可用")
	}
	spec, ok := hostOperationSpecs[operation]
	if !ok {
		return nil, hostFailure(hostErrMethodNotFound, "method_not_found: 不支持的宿主操作")
	}
	if !containsString(caller.GrantedPermissions, spec.Permission) {
		return nil, permissionDenied(spec.Permission)
	}
	switch operation {
	case "session.system.snapshot":
		if !containsString(caller.GrantedPermissions, plugin.PermissionSessionContext) {
			return nil, permissionDenied(plugin.PermissionSessionContext)
		}
		return b.sessionSystemSnapshot(ctx, params)
	case "session.kubectl":
		if !containsString(caller.GrantedPermissions, plugin.PermissionSessionContext) {
			return nil, permissionDenied(plugin.PermissionSessionContext)
		}
		return b.sessionKubectl(ctx, params)
	case "session.terminal.insert":
		if !containsString(caller.GrantedPermissions, plugin.PermissionSessionContext) {
			return nil, permissionDenied(plugin.PermissionSessionContext)
		}
		return b.sessionTerminalInsert(ctx, params)
	}
	if b.ai == nil {
		return nil, hostFailure(hostErrUnavailable, "核心操作服务不可用")
	}
	args, err := normalizeHostToolArgs(params)
	if err != nil {
		return nil, hostFailure(hostErrInvalidParams, "宿主操作参数无效")
	}
	client := application.ToolClient{
		AuthMode: "plugin", Client: "plugin:" + caller.PluginID, ConnectionID: "plugin:" + caller.PluginID,
		RequestID: "plg_" + randomID(8), PluginID: caller.PluginID, PluginVersion: caller.PluginVersion,
		PackageDigest: caller.PackageDigest, PublisherFingerprint: caller.PublisherFingerprint, Source: caller.Source,
		GrantedPermissions: append([]string(nil), caller.GrantedPermissions...),
	}
	result := b.ai.ExecuteTool(ctx, client, spec.Tool, args)
	if !result.OK || result.Error != nil {
		return nil, hostErrorFromTool(result)
	}
	return result.Data, nil
}

type hostSessionReadTarget struct {
	HostID  string `json:"host_id"`
	PaneKey string `json:"pane_key"`
}

type hostSessionKubectlParams struct {
	HostID            string `json:"host_id"`
	PaneKey           string `json:"pane_key"`
	Operation         string `json:"operation"`
	Resource          string `json:"resource,omitempty"`
	Namespace         string `json:"namespace,omitempty"`
	Name              string `json:"name,omitempty"`
	Context           string `json:"context,omitempty"`
	Container         string `json:"container,omitempty"`
	RelatedObjectKind string `json:"relatedObjectKind,omitempty"`
	RelatedObjectName string `json:"relatedObjectName,omitempty"`
	LabelSelector     string `json:"labelSelector,omitempty"`
	FieldSelector     string `json:"fieldSelector,omitempty"`
}

type hostSessionTerminalInsertParams struct {
	HostID  string `json:"host_id,omitempty"`
	PaneKey string `json:"pane_key"`
	Remote  bool   `json:"remote,omitempty"`
	Text    string `json:"text"`
}

func (b *HostBridge) sessionSystemSnapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	if b == nil || b.sessionRead == nil {
		return nil, hostFailure(hostErrUnavailable, "远端会话只读服务不可用")
	}
	var target hostSessionReadTarget
	if err := json.Unmarshal(raw, &target); err != nil || strings.TrimSpace(target.HostID) == "" || strings.TrimSpace(target.PaneKey) == "" {
		return nil, hostFailure(hostErrInvalidParams, "远端会话目标无效")
	}
	result, err := b.sessionRead.SystemSnapshot(ctx, target.HostID, target.PaneKey)
	if err != nil {
		return nil, hostErrorFromSessionRead(err)
	}
	return result, nil
}

func (b *HostBridge) sessionKubectl(ctx context.Context, raw json.RawMessage) (any, error) {
	if b == nil || b.sessionRead == nil {
		return nil, hostFailure(hostErrUnavailable, "远端会话只读服务不可用")
	}
	var params hostSessionKubectlParams
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.HostID) == "" || strings.TrimSpace(params.PaneKey) == "" {
		return nil, hostFailure(hostErrInvalidParams, "远端 Kubernetes 查询目标无效")
	}
	result, err := b.sessionRead.Kubectl(ctx, params.HostID, params.PaneKey, pluginapi.SessionKubectlRequest{
		Operation: params.Operation, Resource: params.Resource, Namespace: params.Namespace,
		Name: params.Name, Context: params.Context, Container: params.Container,
		RelatedObjectKind: params.RelatedObjectKind, RelatedObjectName: params.RelatedObjectName,
	})
	if err != nil {
		return nil, hostErrorFromSessionRead(err)
	}
	return result, nil
}

func (b *HostBridge) sessionTerminalInsert(ctx context.Context, raw json.RawMessage) (any, error) {
	if b == nil || b.terminalInsert == nil {
		return nil, hostFailure(hostErrUnavailable, "terminal insertion service is unavailable")
	}
	var params hostSessionTerminalInsertParams
	if err := json.Unmarshal(raw, &params); err != nil || strings.TrimSpace(params.PaneKey) == "" {
		return nil, hostFailure(hostErrInvalidParams, "terminal insertion target is invalid")
	}
	if params.Remote && strings.TrimSpace(params.HostID) == "" {
		return nil, hostFailure(hostErrInvalidParams, "terminal insertion host is invalid")
	}
	if err := b.terminalInsert.Insert(ctx, params.HostID, params.PaneKey, params.Remote, params.Text); err != nil {
		return nil, hostErrorFromTerminalInsert(err)
	}
	return pluginapi.SessionTerminalInsertResult{Inserted: true, Length: len(params.Text)}, nil
}

func hostErrorFromTerminalInsert(err error) error {
	if err == nil {
		return nil
	}
	var terminalErr *application.SessionTerminalError
	if errors.As(err, &terminalErr) {
		message := security.Redact(boundedText(terminalErr.Message, 512))
		switch terminalErr.Reason {
		case application.SessionTerminalReasonUnavailable:
			return hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonTerminalUnavailable, message)
		case application.SessionTerminalReasonBusy:
			return hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonTerminalBusy, message)
		case application.SessionTerminalReasonSessionMismatch:
			return hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionMismatch, message)
		case application.SessionTerminalReasonSessionDisconnected:
			return hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionDisconnected, message)
		case application.SessionTerminalReasonInvalidText:
			return hostFailureReason(hostErrInvalid, pluginapi.HostErrorReasonInvalidText, message)
		}
	}
	if errors.Is(err, context.Canceled) {
		return hostFailure(hostErrCancelled, "terminal insertion cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return hostFailure(hostErrUnavailable, "terminal insertion timed out")
	}
	return hostFailure(hostErrInternal, security.Redact(boundedText(err.Error(), 512)))
}

func hostErrorFromSessionRead(err error) error {
	if err == nil {
		return nil
	}
	var readErr *application.SessionReadError
	if errors.As(err, &readErr) {
		message := security.Redact(boundedText(readErr.Message, 512))
		reason := boundedText(readErr.Reason, 64)
		code := hostErrInternal
		switch readErr.Reason {
		case application.SessionReadReasonSessionUnavailable, application.SessionReadReasonSessionDisconnected,
			application.SessionReadReasonSessionMismatch, application.SessionReadReasonRemoteUnsupported,
			application.SessionReadReasonRemoteReadFailed, application.SessionReadReasonRemoteTimeout,
			application.SessionReadReasonKubectlMissing, application.SessionReadReasonKubectlUnreachable,
			application.SessionReadReasonKubectlTimeout:
			code = hostErrUnavailable
		case application.SessionReadReasonKubectlForbidden, application.SessionReadReasonKubectlUnauthorized:
			code = hostErrDenied
		case application.SessionReadReasonKubectlContext, application.SessionReadReasonKubectlNotFound:
			code = hostErrNotFound
		case application.SessionReadReasonInvalidRequest:
			code = hostErrInvalid
		default:
			code = hostErrInternal
		}
		return hostFailureReason(code, reason, message)
	}
	if errors.Is(err, context.Canceled) {
		return hostFailure(hostErrCancelled, "远端只读查询已取消")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return hostFailureReason(hostErrUnavailable, application.SessionReadReasonRemoteTimeout, "远端只读查询超时")
	}
	return hostFailure(hostErrInternal, security.Redact(boundedText(err.Error(), 512)))
}

func hostErrorFromTool(result ai.ToolResult) error {
	if result.Error == nil {
		return hostFailure(hostErrInternal, "插件操作失败")
	}
	message := security.Redact(boundedText(result.Error.Message, 512))
	switch result.Error.Code {
	case ai.ErrCodePolicyDenied, ai.ErrCodeApprovalDenied, ai.ErrCodeApprovalTimeout, ai.ErrCodeAuthRequired, ai.ErrCodeExposureConfirmNeeded:
		return hostFailure(hostErrDenied, "operation_denied: "+message)
	case ai.ErrCodeRateLimited:
		return hostFailure(hostErrRateLimited, message)
	case ai.ErrCodeInvalidArgument, ai.ErrCodeInteractiveRequired:
		return hostFailure(hostErrInvalid, message)
	case ai.ErrCodeNotFound, ai.ErrCodeHostNotFound:
		return hostFailure(hostErrNotFound, message)
	case ai.ErrCodeCancelled, ai.ErrCodeRemoteTimeout:
		return hostFailure(hostErrCancelled, message)
	case ai.ErrCodeAuditUnavailable:
		return hostFailure(hostErrUnavailable, message)
	default:
		return hostFailure(hostErrInternal, message)
	}
}

func normalizeHostToolArgs(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || strings.TrimSpace(string(raw)) == "null" {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(raw) {
		return nil, errors.New("参数不是合法 JSON")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, errors.New("参数必须是 JSON 对象")
	}
	aliases := map[string]string{
		"hostId": "host_id", "profileId": "profile_id", "tunnelId": "tunnel_id",
		"confirmExposed": "confirm_exposed", "timeoutSecs": "timeout_secs",
		"maxBytes": "max_bytes", "workDir": "workdir", "groupId": "group_id",
	}
	for from, to := range aliases {
		if value, ok := object[from]; ok {
			if _, exists := object[to]; !exists {
				object[to] = value
			}
			delete(object, from)
		}
	}
	delete(object, "userInitiated")
	return json.Marshal(object)
}

func (b *HostBridge) RequestAction(ctx context.Context, caller application.PluginHostCaller, req pluginapi.ActionRequest) (pluginapi.ActionLease, error) {
	if b == nil || b.ai == nil {
		return pluginapi.ActionLease{}, hostFailure(hostErrUnavailable, "核心审批服务不可用")
	}
	cfg := b.ai.CurrentConfig()
	start := time.Now()
	summaryLine := singleLinePluginText(security.Redact(boundedText(req.Summary, 500)))
	description := singleLinePluginText(security.Redact(boundedText(req.Description, 1000)))
	parameters := auditHostArguments(req.Parameters)
	approvalArguments := summaryLine
	if description != "" {
		approvalArguments += "\n" + description
	}
	if parameters != "" {
		approvalArguments += "\nParams: " + parameters
	}
	approvalArguments = boundedText(approvalArguments, 1024)
	actionName := singleLinePluginText(boundedText(req.Action, 128))
	if strings.EqualFold(cfg.PolicyMode, model.AIPolicyReadOnly) {
		_ = b.auditAction(caller, req, "deny", "policy_denied", "readonly policy denies external action", start, cfg)
		return pluginapi.ActionLease{}, hostFailure(hostErrDenied, "policy_denied: 只读策略拒绝插件外部动作")
	}
	approval := b.ai.Approval()
	if approval == nil {
		_ = b.auditAction(caller, req, "deny", "approval_unavailable", "approval service unavailable", start, cfg)
		return pluginapi.ActionLease{}, hostFailure(hostErrUnavailable, "审批服务不可用")
	}
	timeoutSecs := cfg.ApprovalTimeoutSecs
	if timeoutSecs < model.MinAIApprovalTimeoutSecs || timeoutSecs > model.MaxAIApprovalTimeoutSecs {
		timeoutSecs = model.DefaultAIApprovalTimeoutSecs
	}
	now := time.Now().UTC()
	pending := application.PendingApproval{
		ID: "plg_" + randomID(8), RequestID: "plg_" + randomID(8), Client: "plugin:" + caller.PluginID,
		AuthMode: "plugin", Tool: "plugin." + caller.PluginID + ".external_action", Risk: ai.RiskL3,
		TargetType: "plugin-action", TargetID: boundedText(actionName+":"+caller.PluginID, 160),
		Arguments: approvalArguments, CreatedAt: now, Deadline: now.Add(time.Duration(timeoutSecs) * time.Second),
	}
	decision, err := approval.Request(ctx, pending, time.Duration(timeoutSecs)*time.Second)
	if err != nil || (decision != ai.ApprovalAllowOnce && decision != ai.ApprovalAllowSession) {
		code := "approval_denied"
		if errors.Is(err, application.ErrAIApprovalTimeout) || errors.Is(err, context.DeadlineExceeded) {
			code = "approval_timeout"
		}
		_ = b.auditAction(caller, req, "deny", code, err.Error(), start, cfg)
		return pluginapi.ActionLease{}, hostFailure(hostErrDenied, "action_denied: 用户未批准外部动作")
	}
	lease := pluginapi.ActionLease{ID: "lease_" + randomID(12), ExpiresAt: time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)}
	if err := b.auditAction(caller, req, "approval", "", "approved "+string(decision), start, cfg); err != nil {
		return pluginapi.ActionLease{}, hostFailure(hostErrUnavailable, "审计写入失败，已拒绝发放动作 lease")
	}
	return lease, nil
}

func singleLinePluginText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func (b *HostBridge) auditAction(caller application.PluginHostCaller, req pluginapi.ActionRequest, decision, code, detail string, start time.Time, cfg model.AISettings) error {
	status := model.AuditStatusSuccess
	if decision == "deny" {
		status = model.AuditStatusDenied
	}
	retention := cfg.AuditRetentionDays
	if retention < model.MinAIAuditRetentionDays || retention > model.MaxAIAuditRetentionDays {
		retention = model.DefaultAIAuditRetentionDays
	}
	actionName := singleLinePluginText(boundedText(req.Action, 128))
	record := model.AIAuditRecord{
		ID: model.NewID("aud"), At: time.Now().UTC(), Client: "plugin:" + caller.PluginID, AuthMode: "plugin",
		Tool: "plugin.external_action." + boundedText(actionName, 64), Risk: string(ai.RiskL3),
		TargetType: "plugin-action", TargetID: boundedText(actionName+":"+caller.PluginID, 160),
		ArgumentsSummary: security.Redact(boundedText(singleLinePluginText(req.Summary+" "+auditHostArguments(req.Parameters)), 512)),
		Decision:         decision, ApprovalMode: detail, Status: status, ErrorCode: code,
		DurationMS: time.Since(start).Milliseconds(), PluginID: caller.PluginID,
		PluginVersion: caller.PluginVersion, PackageDigest: caller.PackageDigest,
		PluginPublisherFingerprint: caller.PublisherFingerprint, PluginSource: caller.Source,
		GrantedPermissions: append([]string(nil), caller.GrantedPermissions...), PolicyResult: "host_enforced",
	}
	if b == nil || b.ai == nil || b.ai.Audit() == nil {
		return application.ErrAuditUnavailable
	}
	return b.ai.Audit().Put(record, retention)
}

func (b *HostBridge) Audit(ctx context.Context, event application.PluginAuditEvent) {
	if b == nil || b.ai == nil || b.ai.Audit() == nil {
		return
	}
	status := model.AuditStatusSuccess
	switch event.Status {
	case "denied":
		status = model.AuditStatusDenied
	case "cancelled":
		status = model.AuditStatusCancelled
	case "timeout":
		status = model.AuditStatusTimeout
	case "error", "failed":
		status = model.AuditStatusError
	}
	tool := "plugin." + boundedText(event.Operation, 64)
	if event.Action != "" {
		tool += "." + boundedText(event.Action, 128)
	}
	targetType := "plugin"
	targetID := event.PluginID
	if event.TargetHost != "" {
		targetType = "host"
		targetID = event.TargetHost
	}
	record := model.AIAuditRecord{
		ID: model.NewID("aud"), At: time.Now().UTC(), Client: "plugin:" + event.PluginID, AuthMode: "plugin",
		Tool: boundedText(tool, 256), Risk: event.Risk, TargetType: targetType, TargetID: targetID,
		ArgumentsSummary: security.Redact(boundedText(event.ArgumentsSummary, 512)),
		Decision:         event.PolicyResult, ApprovalMode: event.ApprovalResult, Status: status,
		ErrorCode: event.ErrorCode, DurationMS: event.DurationMS,
		PluginID: event.PluginID, PluginVersion: event.PluginVersion, PackageDigest: event.PackageDigest,
		PluginPublisherFingerprint: event.PublisherFingerprint, PluginSource: event.Source,
		GrantedPermissions: append([]string(nil), event.GrantedPermissions...), PolicyResult: event.PolicyResult,
	}
	retention := model.DefaultAIAuditRetentionDays
	if cfg := b.ai.CurrentConfig(); cfg.AuditRetentionDays >= model.MinAIAuditRetentionDays && cfg.AuditRetentionDays <= model.MaxAIAuditRetentionDays {
		retention = cfg.AuditRetentionDays
	}
	_ = b.ai.Audit().Put(record, retention)
}
