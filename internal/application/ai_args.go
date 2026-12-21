package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

const (
	maxRemoteReadBytes  = 256 << 10
	defaultRemoteRead   = 64 << 10
	maxRemoteWriteBytes = 1 << 20
	maxWorkdirLen       = 4096
)

type preparedCall struct {
	Spec                    ai.ToolSpec
	Normalized              any
	Canonical               string
	DisplayArguments        string
	AuditArguments          string
	AuditArgumentsTruncated bool
	TargetType              string
	TargetID                string
	Execute                 func(context.Context, *OpsService) (OpsOutcome, error)
}

type ListHostsArgs struct {
	Query   string `json:"query,omitempty"`
	GroupID string `json:"group_id,omitempty"`
	Limit   int    `json:"limit"`
	Offset  int    `json:"offset"`
}

type GetHostArgs struct {
	HostID string `json:"host_id"`
}

type ListGroupsArgs struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type ListIdentitiesArgs struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type ListSessionsArgs struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type GetConnectionStateArgs struct {
	SessionKey string `json:"session_key,omitempty"`
	HostID     string `json:"host_id,omitempty"`
}

type ListTunnelsArgs struct {
	HostID string `json:"host_id,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

type SearchHistoryArgs struct {
	HostID string `json:"host_id,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

type ListTrustedHostsArgs struct {
	Query  string `json:"query,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

type ListRemoteDirArgs struct {
	HostID string `json:"host_id"`
	Path   string `json:"path"`
	Limit  int    `json:"limit"`
}

type StatRemotePathArgs struct {
	HostID string `json:"host_id"`
	Path   string `json:"path"`
}

type ReadRemoteTextArgs struct {
	HostID   string `json:"host_id"`
	Path     string `json:"path"`
	MaxBytes int    `json:"max_bytes"`
}

type RunRemoteCommandArgs struct {
	HostID      string `json:"host_id"`
	Command     string `json:"command"`
	WorkDir     string `json:"workdir,omitempty"`
	TimeoutSecs int    `json:"timeout_secs"`
}

type StartTunnelProfileArgs struct {
	ProfileID      string `json:"profile_id"`
	ConfirmExposed bool   `json:"confirm_exposed"`
}

type StopTunnelArgs struct {
	TunnelID  string `json:"tunnel_id,omitempty"`
	ProfileID string `json:"profile_id,omitempty"`
}

type WriteRemoteTextArgs struct {
	HostID    string `json:"host_id"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Encoding  string `json:"encoding"`
	Overwrite bool   `json:"overwrite"`
}

type DeleteRemotePathArgs struct {
	HostID    string `json:"host_id"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
	Confirm   bool   `json:"confirm"`
}

type SaveHostArgs struct {
	HostID          string   `json:"host_id,omitempty"`
	Name            *string  `json:"name,omitempty"`
	Addr            *string  `json:"addr,omitempty"`
	Port            *int     `json:"port,omitempty"`
	User            *string  `json:"user,omitempty"`
	Auth            *string  `json:"auth,omitempty"`
	GroupID         *string  `json:"group_id,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	Notes           *string  `json:"notes,omitempty"`
	Environment     *string  `json:"environment,omitempty"`
	Project         *string  `json:"project,omitempty"`
	ProxyJump       *string  `json:"proxy_jump,omitempty"`
	AgentForwarding *bool    `json:"agent_forwarding,omitempty"`
}

type DeleteHostArgs struct {
	HostID  string `json:"host_id"`
	Confirm bool   `json:"confirm"`
}

type SaveGroupArgs struct {
	GroupID string `json:"group_id,omitempty"`
	Name    string `json:"name"`
	Default *bool  `json:"default,omitempty"`
}

type DeleteGroupArgs struct {
	GroupID       string `json:"group_id"`
	TargetGroupID string `json:"target_group_id,omitempty"`
	DeleteHosts   bool   `json:"delete_hosts,omitempty"`
	Confirm       bool   `json:"confirm,omitempty"`
}

func decodeArguments(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return NewToolCallError(ai.ErrCodeInvalidArgument, "工具参数必须是 JSON 对象")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return NewToolCallError(ai.ErrCodeInvalidArgument, "工具参数无效: "+ai.SafeErrorMessage(err))
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return NewToolCallError(ai.ErrCodeInvalidArgument, "工具参数包含多余内容")
	}
	return nil
}

func normalizePage(limit, offset, defaultLimit, maxLimit int) (int, int) {
	if defaultLimit <= 0 {
		defaultLimit = model.DefaultAIPageSize
	}
	if maxLimit <= 0 {
		maxLimit = model.MaxAIPageSize
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if offset < 0 {
		offset = 0
	}
	if offset > 1_000_000 {
		offset = 1_000_000
	}
	return limit, offset
}

func normalizeSaveHostArgs(v *SaveHostArgs) error {
	v.HostID = strings.TrimSpace(v.HostID)
	trimPtr := func(p *string) {
		if p != nil {
			*p = strings.TrimSpace(*p)
		}
	}
	trimPtr(v.Name)
	trimPtr(v.Addr)
	trimPtr(v.User)
	trimPtr(v.Auth)
	trimPtr(v.GroupID)
	trimPtr(v.Notes)
	trimPtr(v.Environment)
	trimPtr(v.Project)
	trimPtr(v.ProxyJump)
	if v.Port != nil && (*v.Port < 1 || *v.Port > 65535) {
		return NewToolCallError(ai.ErrCodeInvalidArgument, "SSH 端口必须在 1-65535 之间")
	}
	if v.Auth != nil {
		switch model.AuthMode(strings.ToLower(*v.Auth)) {
		case model.AuthAgent, model.AuthKey, model.AuthPassword, model.AuthKeyboardExec:
			*v.Auth = strings.ToLower(*v.Auth)
		default:
			return NewToolCallError(ai.ErrCodeInvalidArgument, "不支持的 SSH 认证方式")
		}
	}
	if v.ProxyJump != nil && *v.ProxyJump != "" {
		if err := ValidateProxyJump(*v.ProxyJump); err != nil {
			return NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
	}
	if len(v.Tags) > 0 {
		seen := make(map[string]bool, len(v.Tags))
		clean := make([]string, 0, len(v.Tags))
		for _, tag := range v.Tags {
			tag = strings.TrimSpace(tag)
			if tag == "" || seen[strings.ToLower(tag)] {
				continue
			}
			seen[strings.ToLower(tag)] = true
			clean = append(clean, tag)
		}
		v.Tags = clean
	}
	return nil
}

func prettyArguments(v any) string {
	encoded, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func makePrepared(spec ai.ToolSpec, normalized any, targetType, targetID string, execute func(context.Context, *OpsService) (OpsOutcome, error)) (*preparedCall, error) {
	canonicalBytes, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("编码工具参数: %w", err)
	}
	auditArgs, auditTruncated := ai.RedactArgumentsObject(normalized)
	display := normalized
	if write, ok := normalized.(WriteRemoteTextArgs); ok {
		copyValue := write
		copyValue.Content = fmt.Sprintf("[%d bytes]", len(write.Content))
		display = copyValue
	}
	return &preparedCall{
		Spec:                    spec,
		Normalized:              normalized,
		Canonical:               string(canonicalBytes),
		DisplayArguments:        prettyArguments(display),
		AuditArguments:          auditArgs,
		AuditArgumentsTruncated: auditTruncated,
		TargetType:              targetType,
		TargetID:                targetID,
		Execute:                 execute,
	}, nil
}

// prepareToolCall decodes, validates and normalizes one MCP tool call. All
// checks that reject a call without side effects happen here, before policy,
// approval or audit execution.
func prepareToolCall(name string, raw json.RawMessage) (*preparedCall, error) {
	spec, ok := ai.Lookup(name)
	if !ok {
		return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "未知或未授权的工具")
	}
	switch name {
	case ai.ToolListHosts:
		args := ListHostsArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.Query = strings.TrimSpace(args.Query)
		args.GroupID = strings.TrimSpace(args.GroupID)
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		target := args.GroupID
		if target == "" {
			target = "*"
		}
		return makePrepared(spec, args, "host", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListHosts(ctx, args)
		})
	case ai.ToolGetHost:
		args := GetHostArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.GetHost(ctx, args)
		})
	case ai.ToolListGroups:
		args := ListGroupsArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		return makePrepared(spec, args, "group", "*", func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListGroups(ctx, args)
		})
	case ai.ToolListIdentities:
		args := ListIdentitiesArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		return makePrepared(spec, args, "identity", "*", func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListIdentities(ctx, args)
		})
	case ai.ToolListSessions:
		args := ListSessionsArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		return makePrepared(spec, args, "session", "*", func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListSessions(ctx, args)
		})
	case ai.ToolGetConnectionState:
		args := GetConnectionStateArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.SessionKey = strings.TrimSpace(args.SessionKey)
		args.HostID = strings.TrimSpace(args.HostID)
		if args.SessionKey == "" && args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "session_key 与 host_id 至少提供一个")
		}
		target := args.SessionKey
		if target == "" {
			target = args.HostID
		}
		return makePrepared(spec, args, "session", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.GetConnectionState(ctx, args)
		})
	case ai.ToolListTunnels:
		args := ListTunnelsArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		target := args.HostID
		if target == "" {
			target = "*"
		}
		return makePrepared(spec, args, "tunnel", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListTunnels(ctx, args)
		})
	case ai.ToolSearchHistory:
		args := SearchHistoryArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		args.Prefix = strings.TrimSpace(args.Prefix)
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		target := args.HostID
		if target == "" {
			target = "*"
		}
		return makePrepared(spec, args, "history", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.SearchHistory(ctx, args)
		})
	case ai.ToolListTrustedHosts:
		args := ListTrustedHostsArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.Query = strings.TrimSpace(args.Query)
		args.Limit, args.Offset = normalizePage(args.Limit, args.Offset, model.DefaultAIPageSize, model.MaxAIPageSize)
		target := args.Query
		if target == "" {
			target = "*"
		}
		return makePrepared(spec, args, "trusted_host", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListTrustedHosts(ctx, args)
		})
	case ai.ToolListRemoteDir:
		args := ListRemoteDirArgs{Limit: 200}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		cleaned, err := ai.ValidateRemotePath(args.Path, true)
		if err != nil {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
		args.Path = cleaned
		if args.Limit <= 0 {
			args.Limit = 200
		}
		if args.Limit > 500 {
			args.Limit = 500
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ListRemoteDir(ctx, args)
		})
	case ai.ToolStatRemotePath:
		args := StatRemotePathArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		cleaned, err := ai.ValidateRemotePath(args.Path, false)
		if err != nil {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
		args.Path = cleaned
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.StatRemotePath(ctx, args)
		})
	case ai.ToolReadRemoteText:
		args := ReadRemoteTextArgs{MaxBytes: defaultRemoteRead}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		cleaned, err := ai.ValidateRemotePath(args.Path, false)
		if err != nil {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
		args.Path = cleaned
		if args.MaxBytes <= 0 {
			args.MaxBytes = defaultRemoteRead
		}
		if args.MaxBytes > maxRemoteReadBytes {
			args.MaxBytes = maxRemoteReadBytes
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.ReadRemoteText(ctx, args)
		})
	case ai.ToolRunRemoteCommand:
		args := RunRemoteCommandArgs{TimeoutSecs: 30}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		if strings.TrimSpace(args.Command) == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "command 不能为空")
		}
		if reason, interactive := ai.InteractiveCommandReason(args.Command); interactive {
			return nil, NewToolCallError(ai.ErrCodeInteractiveRequired,
				reason+"。MCP 不会自动执行交互式命令，请在 mterm 中打开主机终端手动运行。")
		}
		if strings.TrimSpace(args.WorkDir) != "" {
			if len(args.WorkDir) > maxWorkdirLen {
				return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "workdir 过长")
			}
			cleaned, err := ai.ValidateRemotePath(args.WorkDir, false)
			if err != nil {
				return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "workdir: "+err.Error())
			}
			args.WorkDir = cleaned
		}
		if args.TimeoutSecs <= 0 {
			args.TimeoutSecs = 30
		}
		if args.TimeoutSecs > 300 {
			args.TimeoutSecs = 300
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.RunRemoteCommand(ctx, args)
		})
	case ai.ToolStartTunnel:
		args := StartTunnelProfileArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.ProfileID = strings.TrimSpace(args.ProfileID)
		if args.ProfileID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "profile_id 不能为空")
		}
		return makePrepared(spec, args, "tunnel", args.ProfileID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.StartTunnelProfile(ctx, args)
		})
	case ai.ToolStopTunnel:
		args := StopTunnelArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.TunnelID = strings.TrimSpace(args.TunnelID)
		args.ProfileID = strings.TrimSpace(args.ProfileID)
		if args.TunnelID == "" && args.ProfileID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "tunnel_id 与 profile_id 至少提供一个")
		}
		target := args.TunnelID
		if target == "" {
			target = args.ProfileID
		}
		return makePrepared(spec, args, "tunnel", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.StopTunnel(ctx, args)
		})
	case ai.ToolWriteRemoteText:
		args := WriteRemoteTextArgs{Encoding: "utf-8", Overwrite: true}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		cleaned, err := ai.ValidateRemotePath(args.Path, false)
		if err != nil {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
		args.Path = cleaned
		args.Encoding = strings.ToLower(strings.TrimSpace(args.Encoding))
		switch args.Encoding {
		case "", "utf8", "utf-8":
			args.Encoding = "utf-8"
			if len(args.Content) > maxRemoteWriteBytes {
				return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "写入内容超过 1 MiB 上限")
			}
		case "base64":
			decoded, err := base64.StdEncoding.DecodeString(args.Content)
			if err != nil {
				return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "base64 内容无效")
			}
			if len(decoded) > maxRemoteWriteBytes {
				return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "写入内容超过 1 MiB 上限")
			}
		default:
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "encoding 仅支持 utf-8 或 base64")
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.WriteRemoteText(ctx, args)
		})
	case ai.ToolDeleteRemotePath:
		args := DeleteRemotePathArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		cleaned, err := ai.ValidateRemoteDeletePath(args.Path)
		if err != nil {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
		}
		args.Path = cleaned
		if !args.Confirm {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "破坏性删除必须显式 confirm=true")
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.DeleteRemotePath(ctx, args)
		})
	case ai.ToolSaveHost:
		args := SaveHostArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if err := normalizeSaveHostArgs(&args); err != nil {
			return nil, err
		}
		target := args.HostID
		if target == "" && args.Addr != nil {
			target = *args.Addr
		}
		if target == "" && args.Name != nil {
			target = *args.Name
		}
		if target == "" {
			target = "new"
		}
		return makePrepared(spec, args, "host", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.SaveHost(ctx, args)
		})
	case ai.ToolDeleteHost:
		args := DeleteHostArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.HostID = strings.TrimSpace(args.HostID)
		if args.HostID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
		}
		if !args.Confirm {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "删除主机必须显式 confirm=true")
		}
		return makePrepared(spec, args, "host", args.HostID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.DeleteHost(ctx, args)
		})
	case ai.ToolSaveGroup:
		args := SaveGroupArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.GroupID = strings.TrimSpace(args.GroupID)
		args.Name = strings.TrimSpace(args.Name)
		if args.Name == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "分组名称不能为空")
		}
		target := args.GroupID
		if target == "" {
			target = args.Name
		}
		return makePrepared(spec, args, "group", target, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.SaveGroup(ctx, args)
		})
	case ai.ToolDeleteGroup:
		args := DeleteGroupArgs{}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		args.GroupID = strings.TrimSpace(args.GroupID)
		args.TargetGroupID = strings.TrimSpace(args.TargetGroupID)
		if args.GroupID == "" {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "group_id 不能为空")
		}
		if args.DeleteHosts && !args.Confirm {
			return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "连同主机删除分组时必须显式 confirm=true")
		}
		return makePrepared(spec, args, "group", args.GroupID, func(ctx context.Context, ops *OpsService) (OpsOutcome, error) {
			return ops.DeleteGroup(ctx, args)
		})
	default:
		return nil, NewToolCallError(ai.ErrCodeInvalidArgument, "未分类工具")
	}
}

func sortStringsStable(in []string) []string {
	out := append([]string(nil), in...)
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}
