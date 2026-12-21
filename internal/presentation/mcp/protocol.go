package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

var supportedLegacyProtocolVersions = []string{
	"2025-11-25",
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

const serverInstructions = `mterm MCP 服务器提供本机 mterm 中已保存的主机、分组、会话、隧道、命令历史和受控运维能力。

使用规则：
1. 所有主机/隧道类工具必须显式传入 host_id 或 profile_id，不能依赖当前 UI 标签页。
2. 所有调用受当前安全策略（只读/审批/YOLO）、审批队列和审计约束。默认策略为审批。
3. MCP 永远不会返回密码、私钥口令、私钥内容或 Bearer Token。不要尝试读取或写入凭据。
4. 未知或已变化的主机密钥必须由用户在 mterm 终端中手动确认；MCP 不会自动信任。
5. run_remote_command 只执行非交互式命令，不请求 PTY。交互式/TTY 命令会被拒绝，请引导用户在 mterm 终端中手动运行。
6. 写文件、删除路径、启动/停止隧道以及主机/分组管理属于高风险操作，应使用明确的目标参数并在需要时设置 confirm=true。
7. 输出和列表都受上限约束；检查返回的 truncated、has_more 和 next_offset 字段。`

func quietLogger(configured *slog.Logger) *slog.Logger {
	if configured != nil {
		return configured
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// buildSDKServer constructs the protocol server and registers exactly the
// classified, hard-boundary-safe tool/resource catalog.
func (s *Server) buildSDKServer() *sdk.Server {
	opts := &sdk.ServerOptions{
		Instructions:              serverInstructions,
		Logger:                    s.opts.Logger,
		SupportedProtocolVersions: append([]string(nil), supportedLegacyProtocolVersions...),
	}
	server := sdk.NewServer(&sdk.Implementation{
		Name:    "mterm",
		Title:   "mterm",
		Version: s.opts.Version,
	}, opts)

	for _, spec := range ai.Tools() {
		spec := spec
		destructive := spec.Destructive
		openWorld := spec.OpenWorld
		server.AddTool(&sdk.Tool{
			Name:        spec.Name,
			Title:       spec.Title,
			Description: spec.Description,
			InputSchema: spec.InputSchema,
			Annotations: &sdk.ToolAnnotations{
				Title:           spec.Title,
				ReadOnlyHint:    spec.ReadOnly,
				DestructiveHint: &destructive,
				IdempotentHint:  spec.Idempotent,
				OpenWorldHint:   &openWorld,
			},
		}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			client := clientFromRequest(req.Session, req.Extra)
			result := s.ai.ExecuteTool(ctx, client, spec.Name, req.Params.Arguments)
			return toolResultToSDK(result), nil
		})
	}

	type resourceDef struct {
		uri         string
		template    string
		name        string
		title       string
		description string
	}
	resources := []resourceDef{
		{
			uri: "mterm://hosts", template: "mterm://hosts{?query,group_id,limit,offset}",
			name: "hosts", title: "已保存主机摘要",
			description: "只读、脱敏、分页的主机摘要，不包含凭据、私钥内容或 Token。",
		},
		{
			uri: "mterm://groups", template: "mterm://groups{?limit,offset}",
			name: "groups", title: "主机分组",
			description: "只读、分页的主机分组、默认分组标记和主机数量。",
		},
		{
			uri: "mterm://sessions", template: "mterm://sessions{?limit,offset}",
			name: "sessions", title: "会话连接状态",
			description: "只读、分页的当前标签和窗格连接状态摘要。",
		},
		{
			uri: "mterm://tunnels", template: "mterm://tunnels{?host_id,limit,offset}",
			name: "tunnels", title: "隧道配置与运行快照",
			description: "只读、分页的隧道配置、监听地址和运行状态。",
		},
		{
			uri: "mterm://history/recent", template: "mterm://history/recent{?host_id,prefix,limit,offset}",
			name: "history-recent", title: "最近命令历史",
			description: "只读、脱敏、最新的命令历史摘要，受数量上限约束。",
		},
		{
			uri: "mterm://audit/recent", template: "mterm://audit/recent{?limit,offset}",
			name: "audit-recent", title: "最近审计摘要",
			description: "只读、脱敏、分页的 AI/MCP 审计记录摘要。",
		},
	}
	for _, def := range resources {
		def := def
		handler := func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
			client := clientFromRequest(req.Session, req.Extra)
			result := s.ai.ReadResource(ctx, client, req.Params.URI)
			encoded, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{
				URI: req.Params.URI, MIMEType: "application/json", Text: string(encoded),
			}}}, nil
		}
		server.AddResource(&sdk.Resource{
			URI: def.uri, Name: def.name, Title: def.title, Description: def.description,
			MIMEType: "application/json",
		}, handler)
		server.AddResourceTemplate(&sdk.ResourceTemplate{
			URITemplate: def.template, Name: def.name + "_paged", Title: def.title,
			Description: def.description, MIMEType: "application/json",
		}, handler)
	}
	return server
}

func clientFromRequest(session *sdk.ServerSession, extra *sdk.RequestExtra) application.ToolClient {
	client := application.ToolClient{AuthMode: model.AIAuthAnonymous, Client: "anonymous"}
	if extra != nil && extra.TokenInfo != nil {
		client.Client = extra.TokenInfo.UserID
		client.AuthMode = model.AIAuthBearer
		if extra.TokenInfo.Extra != nil {
			if mode, ok := extra.TokenInfo.Extra["auth_mode"].(string); ok && mode != "" {
				client.AuthMode = mode
			}
		}
		if client.Client == "" {
			client.Client = client.AuthMode
		}
	}
	if session != nil {
		client.ConnectionID = session.ID()
	}
	return client
}

func toolResultToSDK(result ai.ToolResult) *sdk.CallToolResult {
	encoded, err := json.Marshal(result)
	if err != nil {
		fallback := ai.ErrorResult(result.RequestID, ai.ErrCodeInternalError, "结果编码失败",
			ai.ResultMeta{DurationMS: result.Meta.DurationMS})
		encoded, _ = json.Marshal(fallback)
		result = fallback
	}
	return &sdk.CallToolResult{
		Content:           []sdk.Content{&sdk.TextContent{Text: string(encoded)}},
		StructuredContent: result,
		IsError:           !result.OK,
	}
}
