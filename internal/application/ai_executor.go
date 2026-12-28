package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func opaqueID(prefix string) string {
	raw := strings.TrimPrefix(model.NewID("x"), "x-")
	return prefix + "_" + raw
}

func mergeExecContext(parent, root context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	merged, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(root, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func approvalTimeout(cfg model.AISettings) time.Duration {
	secs := cfg.ApprovalTimeoutSecs
	if secs < model.MinAIApprovalTimeoutSecs || secs > model.MaxAIApprovalTimeoutSecs {
		secs = model.DefaultAIApprovalTimeoutSecs
	}
	return time.Duration(secs) * time.Second
}

func effectiveRetention(cfg model.AISettings) int {
	if cfg.AuditRetentionDays < model.MinAIAuditRetentionDays || cfg.AuditRetentionDays > model.MaxAIAuditRetentionDays {
		return model.DefaultAIAuditRetentionDays
	}
	return cfg.AuditRetentionDays
}

func normalizeClient(client ToolClient) ToolClient {
	if client.RequestID == "" {
		client.RequestID = opaqueID("req")
	}
	if client.AuthMode == "" {
		client.AuthMode = model.AIAuthAnonymous
	}
	if client.Client == "" {
		if client.AuthMode == model.AIAuthAnonymous {
			client.Client = "anonymous"
		} else {
			client.Client = client.AuthMode
		}
	}
	return client
}

func stampPluginAudit(record *model.AIAuditRecord, client ToolClient) {
	if record == nil || client.PluginID == "" {
		return
	}
	record.PluginID = client.PluginID
	record.PluginVersion = client.PluginVersion
	record.PackageDigest = client.PackageDigest
	record.PluginPublisherFingerprint = client.PublisherFingerprint
	record.PluginSource = client.Source
	record.GrantedPermissions = append([]string(nil), client.GrantedPermissions...)
}

func (s *AIService) writeAudit(record model.AIAuditRecord, enabled bool, retention int) error {
	if !enabled {
		return nil
	}
	if s == nil || s.audit == nil || !s.audit.configured() {
		return ErrAuditUnavailable
	}
	return s.audit.Put(record, retention)
}

func statusForErrorCode(code ai.ErrorCode) string {
	switch code {
	case ai.ErrCodeCancelled:
		return model.AuditStatusCancelled
	case ai.ErrCodeRemoteTimeout, ai.ErrCodeApprovalTimeout:
		return model.AuditStatusTimeout
	case ai.ErrCodePolicyDenied, ai.ErrCodeApprovalDenied, ai.ErrCodeAuthRequired,
		ai.ErrCodeRateLimited, ai.ErrCodeInteractiveRequired:
		return model.AuditStatusDenied
	default:
		return model.AuditStatusError
	}
}

func classifyToolError(err error, ctx context.Context) (ai.ErrorCode, string) {
	if err == nil {
		return ai.ErrCodeInternalError, "内部错误"
	}
	var callErr *ToolCallError
	if errors.As(err, &callErr) && callErr.Code != "" {
		message := callErr.Message
		if message == "" {
			message = ai.SafeErrorMessage(err)
		}
		return callErr.Code, message
	}
	if ctx != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ai.ErrCodeRemoteTimeout, "请求超时"
		}
		return ai.ErrCodeCancelled, "请求已取消"
	}
	mapped := mapOpsError(err)
	if errors.As(mapped, &callErr) && callErr.Code != "" {
		message := callErr.Message
		if message == "" {
			message = ai.SafeErrorMessage(err)
		}
		return callErr.Code, message
	}
	return ai.ErrCodeInternalError, ai.SafeErrorMessage(err)
}

func codeFromApprovalError(err error) ai.ErrorCode {
	switch {
	case errors.Is(err, ErrAIApprovalTimeout):
		return ai.ErrCodeApprovalTimeout
	case errors.Is(err, context.DeadlineExceeded):
		return ai.ErrCodeRemoteTimeout
	case errors.Is(err, context.Canceled):
		return ai.ErrCodeCancelled
	case errors.Is(err, ErrAIApprovalUnavailable), errors.Is(err, ErrAIApprovalStopped), errors.Is(err, ErrAIApprovalDenied):
		return ai.ErrCodeApprovalDenied
	default:
		return ai.ErrCodeApprovalDenied
	}
}

func approvalErrorMessage(code ai.ErrorCode) string {
	switch code {
	case ai.ErrCodeApprovalTimeout:
		return "审批请求超时，未执行操作"
	case ai.ErrCodeCancelled:
		return "审批请求已取消，未执行操作"
	case ai.ErrCodeRemoteTimeout:
		return "审批等待超时，未执行操作"
	default:
		return "审批未通过或审批界面不可用，未执行操作"
	}
}

func (s *AIService) rejectedCall(
	client ToolClient, cfg model.AISettings, tool string, risk ai.RiskLevel,
	targetType, targetID, argsSummary string, argsTruncated bool,
	decision, approvalMode string, code ai.ErrorCode, message string, start time.Time,
) ai.ToolResult {
	meta := ai.ResultMeta{DurationMS: time.Since(start).Milliseconds(), Approval: approvalMode}
	record := model.AIAuditRecord{
		ID: model.NewID("aud"), At: time.Now().UTC(),
		Client: client.Client, AuthMode: client.AuthMode, Tool: tool, Risk: string(risk),
		TargetType: targetType, TargetID: targetID,
		ArgumentsSummary: argsSummary, ArgumentsTruncated: argsTruncated,
		Decision: decision, ApprovalMode: approvalMode,
		Status: statusForErrorCode(code), ErrorCode: string(code),
		DurationMS: meta.DurationMS,
	}
	stampPluginAudit(&record, client)
	if err := s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg)); err != nil && cfg.AuditEnabled {
		code = ai.ErrCodeAuditUnavailable
		message = "审计写入失败，已阻止执行"
	}
	return ai.ErrorResult(client.RequestID, code, message, meta)
}

// ExecuteTool is the single policy/approval/audit entry point for every MCP
// tool invocation. It never retries mutating operations.
func (s *AIService) ExecuteTool(ctx context.Context, rawClient ToolClient, name string, rawArgs json.RawMessage) ai.ToolResult {
	start := time.Now()
	client := normalizeClient(rawClient)
	if s == nil {
		return ai.ErrorResult(client.RequestID, ai.ErrCodeInternalError, "AI 服务未配置",
			ai.ResultMeta{DurationMS: time.Since(start).Milliseconds()})
	}
	if s.isClosed() {
		return ai.ErrorResult(client.RequestID, ai.ErrCodeCancelled, "AI 服务已关闭",
			ai.ResultMeta{DurationMS: time.Since(start).Milliseconds()})
	}
	cfg := s.CurrentConfig()
	root := s.execRootContext()
	execCtx, cancel := mergeExecContext(ctx, root)
	defer cancel()
	if err := execCtx.Err(); err != nil {
		code := ai.ErrCodeCancelled
		message := "请求已取消"
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			code = ai.ErrCodeRemoteTimeout
			message = "请求超时"
		}
		return s.rejectedCall(client, cfg, name, "-", "", "", "{}", false,
			"deny", "", code, message, start)
	}

	prepared, err := prepareToolCall(name, rawArgs)
	if err != nil {
		code, message := classifyToolError(err, execCtx)
		return s.rejectedCall(client, cfg, name, "-", "", "", "{}", false,
			"deny", "", code, message, start)
	}
	spec := prepared.Spec
	targetKey := prepared.TargetType + ":" + prepared.TargetID

	select {
	case s.toolSem <- struct{}{}:
		defer func() { <-s.toolSem }()
	default:
		return s.rejectedCall(client, cfg, name, spec.Risk, prepared.TargetType, prepared.TargetID,
			prepared.AuditArguments, prepared.AuditArgumentsTruncated,
			"deny", "", ai.ErrCodeRateLimited, "并发工具调用数已达上限", start)
	}

	policyOutcome := s.policy.Decide(cfg.PolicyMode, name, spec.Risk)
	if policyOutcome == ai.PolicyDeny {
		message := "当前安全策略拒绝执行该工具"
		if strings.EqualFold(cfg.PolicyMode, model.AIPolicyReadOnly) && ai.IsMutating(spec.Risk) {
			message = "只读策略拒绝执行状态变更或命令类工具"
		}
		return s.rejectedCall(client, cfg, name, spec.Risk, prepared.TargetType, prepared.TargetID,
			prepared.AuditArguments, prepared.AuditArgumentsTruncated,
			"deny", "", ai.ErrCodePolicyDenied, message, start)
	}

	approvalMode := ai.ApprovalAuto
	if strings.EqualFold(cfg.PolicyMode, model.AIPolicyYOLO) {
		approvalMode = ai.ApprovalYOLO
	}
	if policyOutcome == ai.PolicyApproval {
		if s.policy.HasSessionGrant(client.Client, client.ConnectionID, name, targetKey, prepared.Canonical) {
			approvalMode = ai.ApprovalApprovedSession
		} else {
			timeout := approvalTimeout(cfg)
			pending := PendingApproval{
				ID: opaqueID("apr"), RequestID: client.RequestID,
				Client: client.Client, AuthMode: client.AuthMode, Tool: name, Risk: spec.Risk,
				TargetType: prepared.TargetType, TargetID: prepared.TargetID,
				Arguments: prepared.DisplayArguments, CreatedAt: time.Now(),
				Deadline: time.Now().Add(timeout),
			}
			decision, approvalErr := s.approval.Request(execCtx, pending, timeout)
			if approvalErr != nil {
				code := codeFromApprovalError(approvalErr)
				message := approvalErrorMessage(code)
				durationMS := time.Since(start).Milliseconds()
				record := model.AIAuditRecord{
					ID: model.NewID("aud"), At: time.Now().UTC(),
					Client: client.Client, AuthMode: client.AuthMode, Tool: name, Risk: string(spec.Risk),
					TargetType: prepared.TargetType, TargetID: prepared.TargetID,
					ArgumentsSummary: prepared.AuditArguments, ArgumentsTruncated: prepared.AuditArgumentsTruncated,
					Decision: ai.PolicyName(policyOutcome), Status: statusForErrorCode(code), ErrorCode: string(code),
					DurationMS: durationMS,
				}
				stampPluginAudit(&record, client)
				if auditErr := s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg)); auditErr != nil && cfg.AuditEnabled {
					code = ai.ErrCodeAuditUnavailable
					message = "审计写入失败，已阻止执行"
				}
				return ai.ErrorResult(client.RequestID, code, message,
					ai.ResultMeta{DurationMS: durationMS})
			}
			switch decision {
			case ai.ApprovalAllowOnce:
				approvalMode = ai.ApprovalApprovedOnce
			case ai.ApprovalAllowSession:
				approvalMode = ai.ApprovalApprovedSession
				s.policy.AllowSession(client.Client, client.ConnectionID, name, targetKey, prepared.Canonical)
			default:
				durationMS := time.Since(start).Milliseconds()
				record := model.AIAuditRecord{
					ID: model.NewID("aud"), At: time.Now().UTC(),
					Client: client.Client, AuthMode: client.AuthMode, Tool: name, Risk: string(spec.Risk),
					TargetType: prepared.TargetType, TargetID: prepared.TargetID,
					ArgumentsSummary: prepared.AuditArguments, ArgumentsTruncated: prepared.AuditArgumentsTruncated,
					Decision: ai.PolicyName(policyOutcome), Status: model.AuditStatusDenied,
					ErrorCode:  string(ai.ErrCodeApprovalDenied),
					DurationMS: durationMS,
				}
				stampPluginAudit(&record, client)
				_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
				return ai.ErrorResult(client.RequestID, ai.ErrCodeApprovalDenied, "审批未通过，未执行操作",
					ai.ResultMeta{DurationMS: durationMS})
			}
		}
	}

	if err := execCtx.Err(); err != nil {
		code := ai.ErrCodeCancelled
		message := "请求已取消，未执行操作"
		if errors.Is(err, context.DeadlineExceeded) {
			code = ai.ErrCodeRemoteTimeout
			message = "请求超时，未执行操作"
		}
		durationMS := time.Since(start).Milliseconds()
		record := model.AIAuditRecord{
			ID: model.NewID("aud"), At: time.Now().UTC(),
			Client: client.Client, AuthMode: client.AuthMode, Tool: name, Risk: string(spec.Risk),
			TargetType: prepared.TargetType, TargetID: prepared.TargetID,
			ArgumentsSummary: prepared.AuditArguments, ArgumentsTruncated: prepared.AuditArgumentsTruncated,
			Decision: ai.PolicyName(policyOutcome), ApprovalMode: approvalMode,
			Status: statusForErrorCode(code), ErrorCode: string(code),
			DurationMS: durationMS,
		}
		stampPluginAudit(&record, client)
		_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
		return ai.ErrorResult(client.RequestID, code, message,
			ai.ResultMeta{DurationMS: durationMS, Approval: approvalMode})
	}

	// Pre-execution fail-closed audit. The same row is completed below.
	record := model.AIAuditRecord{
		ID: model.NewID("aud"), At: time.Now().UTC(),
		Client: client.Client, AuthMode: client.AuthMode, Tool: name, Risk: string(spec.Risk),
		TargetType: prepared.TargetType, TargetID: prepared.TargetID,
		ArgumentsSummary: prepared.AuditArguments, ArgumentsTruncated: prepared.AuditArgumentsTruncated,
		Decision: ai.PolicyName(policyOutcome), ApprovalMode: approvalMode,
		Status: model.AuditStatusExecuting,
	}
	stampPluginAudit(&record, client)
	if err := s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg)); err != nil && cfg.AuditEnabled {
		return ai.ErrorResult(client.RequestID, ai.ErrCodeAuditUnavailable, "审计写入失败，已阻止执行",
			ai.ResultMeta{DurationMS: time.Since(start).Milliseconds(), Approval: approvalMode})
	}

	outcome, execErr := prepared.Execute(execCtx, s.ops)
	duration := time.Since(start)
	meta := ai.ResultMeta{
		Truncated:       outcome.Truncated || outcome.HasMore,
		DurationMS:      duration.Milliseconds(),
		Approval:        approvalMode,
		HasMore:         outcome.HasMore,
		NextOffset:      outcome.NextOffset,
		Total:           outcome.Total,
		StdoutTruncated: outcome.StdoutTruncated,
		StderrTruncated: outcome.StderrTruncated,
		OutputEncoding:  outcome.OutputEncoding,
		NonUTF8Replaced: outcome.NonUTF8Replaced,
		OutputBytes:     outcome.OutputBytes,
	}
	record.DurationMS = duration.Milliseconds()
	record.OutputBytes = outcome.OutputBytes
	record.Truncated = outcome.Truncated
	record.ExitCode = outcome.ExitCode
	if execErr != nil {
		code, message := classifyToolError(execErr, execCtx)
		record.Status = statusForErrorCode(code)
		record.ErrorCode = string(code)
		// Completion is best-effort: never turn an already executed mutating
		// call into an error that could trigger a duplicate client retry.
		_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
		return ai.ErrorResult(client.RequestID, code, message, meta)
	}
	record.Status = model.AuditStatusSuccess
	record.ErrorCode = ""
	_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
	return ai.SuccessResult(client.RequestID, outcome.Data, meta)
}

func queryInt(values url.Values, key string, fallback, minimum, maximum int) int {
	raw := strings.TrimSpace(values.Get(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if n < minimum {
		return minimum
	}
	if n > maximum {
		return maximum
	}
	return n
}

// ReadResource serves the stable read-only mterm:// resource set with the
// same policy and audit guarantees as tools.
func (s *AIService) ReadResource(ctx context.Context, rawClient ToolClient, uri string) ai.ToolResult {
	start := time.Now()
	client := normalizeClient(rawClient)
	if s == nil || s.isClosed() {
		return ai.ErrorResult(client.RequestID, ai.ErrCodeCancelled, "AI 服务已关闭",
			ai.ResultMeta{DurationMS: time.Since(start).Milliseconds()})
	}
	cfg := s.CurrentConfig()
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "mterm" {
		return s.rejectedCall(client, cfg, "resource:"+uri, ai.RiskL0, "resource", uri,
			"{}", false, "deny", "", ai.ErrCodeInvalidArgument, "无效的资源 URI", start)
	}
	base := parsed.Host
	if parsed.Path != "" && parsed.Path != "/" {
		base += strings.TrimRight(parsed.Path, "/")
	}
	base = strings.ToLower(strings.TrimSuffix(base, "/"))
	query := parsed.Query()
	limit := queryInt(query, "limit", model.DefaultAIPageSize, 1, model.MaxAIPageSize)
	offset := queryInt(query, "offset", 0, 0, 1_000_000)

	var execute func(context.Context, *OpsService) (OpsOutcome, error)
	targetType := "resource"
	switch base {
	case "hosts":
		args := ListHostsArgs{
			Query: strings.TrimSpace(query.Get("query")), GroupID: strings.TrimSpace(query.Get("group_id")),
			Limit: limit, Offset: offset,
		}
		execute = func(ctx context.Context, ops *OpsService) (OpsOutcome, error) { return ops.ListHosts(ctx, args) }
	case "groups":
		args := ListGroupsArgs{Limit: limit, Offset: offset}
		execute = func(ctx context.Context, ops *OpsService) (OpsOutcome, error) { return ops.ListGroups(ctx, args) }
	case "sessions":
		args := ListSessionsArgs{Limit: limit, Offset: offset}
		execute = func(ctx context.Context, ops *OpsService) (OpsOutcome, error) { return ops.ListSessions(ctx, args) }
	case "tunnels":
		args := ListTunnelsArgs{
			HostID: strings.TrimSpace(query.Get("host_id")), Limit: limit, Offset: offset,
		}
		execute = func(ctx context.Context, ops *OpsService) (OpsOutcome, error) { return ops.ListTunnels(ctx, args) }
	case "history/recent":
		args := SearchHistoryArgs{
			HostID: strings.TrimSpace(query.Get("host_id")), Prefix: strings.TrimSpace(query.Get("prefix")),
			Limit: limit, Offset: offset,
		}
		execute = func(ctx context.Context, ops *OpsService) (OpsOutcome, error) { return ops.SearchHistory(ctx, args) }
	case "audit/recent":
		execute = func(ctx context.Context, _ *OpsService) (OpsOutcome, error) {
			if s.audit == nil || !s.audit.configured() {
				return OpsOutcome{}, ErrAuditUnavailable
			}
			fetchLimit := offset + limit + 1
			if fetchLimit > 1000 {
				fetchLimit = 1000
			}
			records, err := s.audit.Recent(fetchLimit)
			if err != nil {
				return OpsOutcome{}, err
			}
			if offset > len(records) {
				offset = len(records)
			}
			end := offset + limit
			hasMore := end < len(records)
			if end > len(records) {
				end = len(records)
			}
			page := append([]model.AIAuditRecord(nil), records[offset:end]...)
			next := 0
			if hasMore {
				next = end
			}
			return OpsOutcome{
				Data: map[string]any{"audit": page}, Truncated: hasMore, HasMore: hasMore,
				NextOffset: next, Total: len(records),
			}, nil
		}
	default:
		return s.rejectedCall(client, cfg, "resource:"+uri, ai.RiskL0, "resource", base,
			"{}", false, "deny", "", ai.ErrCodeNotFound, "未知资源: "+base, start)
	}

	querySummary := map[string]string{}
	for key, values := range query {
		if len(values) > 0 {
			querySummary[key] = values[len(values)-1]
		}
	}
	auditArgs, auditTruncated := ai.RedactArgumentsObject(querySummary)

	root := s.execRootContext()
	execCtx, cancel := mergeExecContext(ctx, root)
	defer cancel()

	select {
	case s.toolSem <- struct{}{}:
		defer func() { <-s.toolSem }()
	default:
		return s.rejectedCall(client, cfg, "resource:"+base, ai.RiskL0, targetType, base,
			auditArgs, auditTruncated, "deny", "", ai.ErrCodeRateLimited, "并发请求已达上限", start)
	}
	outcome := ai.Decide(cfg.PolicyMode, ai.RiskL0)
	if outcome == ai.PolicyDeny {
		return s.rejectedCall(client, cfg, "resource:"+base, ai.RiskL0, targetType, base,
			auditArgs, auditTruncated, "deny", "", ai.ErrCodePolicyDenied, "当前安全策略拒绝读取资源", start)
	}
	record := model.AIAuditRecord{
		ID: model.NewID("aud"), At: time.Now().UTC(),
		Client: client.Client, AuthMode: client.AuthMode, Tool: "resource:" + base,
		Risk: string(ai.RiskL0), TargetType: targetType, TargetID: base,
		ArgumentsSummary: auditArgs, ArgumentsTruncated: auditTruncated,
		Decision: ai.PolicyName(outcome), ApprovalMode: ai.ApprovalAuto,
		Status: model.AuditStatusExecuting,
	}
	stampPluginAudit(&record, client)
	if err := s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg)); err != nil && cfg.AuditEnabled {
		return ai.ErrorResult(client.RequestID, ai.ErrCodeAuditUnavailable, "审计写入失败，已阻止执行",
			ai.ResultMeta{DurationMS: time.Since(start).Milliseconds(), Approval: ai.ApprovalAuto})
	}
	opsOutcome, execErr := execute(execCtx, s.ops)
	meta := ai.ResultMeta{
		Truncated:  opsOutcome.Truncated || opsOutcome.HasMore,
		DurationMS: time.Since(start).Milliseconds(),
		Approval:   ai.ApprovalAuto,
		HasMore:    opsOutcome.HasMore,
		NextOffset: opsOutcome.NextOffset,
		Total:      opsOutcome.Total,
	}
	record.DurationMS = meta.DurationMS
	record.OutputBytes = opsOutcome.OutputBytes
	record.Truncated = opsOutcome.Truncated
	if execErr != nil {
		code, message := classifyToolError(execErr, execCtx)
		record.Status = statusForErrorCode(code)
		record.ErrorCode = string(code)
		_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
		return ai.ErrorResult(client.RequestID, code, message, meta)
	}
	record.Status = model.AuditStatusSuccess
	_ = s.writeAudit(record, cfg.AuditEnabled, effectiveRetention(cfg))
	return ai.SuccessResult(client.RequestID, opsOutcome.Data, meta)
}
