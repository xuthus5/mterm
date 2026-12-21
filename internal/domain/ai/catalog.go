package ai

// Exposed tool names. They are part of the stable MCP contract.
const (
	ToolListHosts          = "list_hosts"
	ToolGetHost            = "get_host"
	ToolListGroups         = "list_groups"
	ToolListIdentities     = "list_identities"
	ToolListSessions       = "list_sessions"
	ToolGetConnectionState = "get_connection_state"
	ToolListTunnels        = "list_tunnels"
	ToolSearchHistory      = "search_history"
	ToolListTrustedHosts   = "list_trusted_hosts"

	ToolListRemoteDir  = "list_remote_dir"
	ToolStatRemotePath = "stat_remote_path"
	ToolReadRemoteText = "read_remote_text"

	ToolRunRemoteCommand = "run_remote_command"
	ToolStartTunnel      = "start_tunnel_profile"
	ToolStopTunnel       = "stop_tunnel"
	ToolWriteRemoteText  = "write_remote_text"
	ToolDeleteRemotePath = "delete_remote_path"
	ToolSaveHost         = "save_host"
	ToolDeleteHost       = "delete_host"
	ToolSaveGroup        = "save_group"
	ToolDeleteGroup      = "delete_group"
)

// hardDeniedNames enumerate capabilities that must never be exposed by MCP.
// The list is used by tests and by policy evaluation as a defence in depth.
var hardDeniedNames = []string{
	"get_credential",
	"read_credential",
	"write_credential",
	"delete_credential",
	"export_credential",
	"get_password",
	"get_passphrase",
	"get_host_password",
	"get_host_credentials",
	"read_host_credentials",
	"write_host_credentials",
	"read_private_key",
	"export_private_key",
	"read_keyring",
	"trust_host_key",
	"accept_host_key",
	"accept_unknown_host_key",
	"overwrite_host_key",
	"set_ai_settings",
	"set_mcp_settings",
	"reset_ai_settings",
	"rotate_ai_token",
	"set_policy",
	"set_security_policy",
	"set_audit_settings",
	"disable_audit",
	"reset_settings",
	"delete_all_data",
	"export_data",
	"broken_backup",
	"execute_local_shell",
	"execute_shell",
	"shell_exec",
	"run_local_command",
	"local_exec",
	"local_shell",
	"exec_local",
	"open_database",
	"sql_query",
	"raw_sql",
	"query_database",
	"generic_rpc",
	"arbitrary_rpc",
}

var toolSpecs = []ToolSpec{
	{
		Name: ToolListHosts, Title: "列出主机", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出已保存主机的非敏感摘要，可按分组和关键词过滤并分页。",
		InputSchema: objectSchema(map[string]any{
			"query":    stringProp("按名称、地址、用户名、标签或项目过滤。"),
			"group_id": stringProp("只返回指定分组的主机。"),
			"limit":    intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset":   intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolGetHost, Title: "读取主机", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "按 host_id 读取一台主机的非敏感配置元数据，不包含凭据、私钥或启动命令。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("已保存主机的 ID。"),
		}, "host_id"),
	},
	{
		Name: ToolListGroups, Title: "列出分组", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出主机分组、默认分组标记和主机数量。",
		InputSchema: objectSchema(map[string]any{
			"limit":  intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset": intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolListIdentities, Title: "列出密钥元数据", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出本地密钥的元数据与公钥，不返回私钥内容或口令。",
		InputSchema: objectSchema(map[string]any{
			"limit":  intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset": intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolListSessions, Title: "列出会话", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出当前标签和窗格的连接状态摘要。",
		InputSchema: objectSchema(map[string]any{
			"limit":  intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset": intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolGetConnectionState, Title: "查询连接状态", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "按 session_key 或 host_id 查询当前连接状态、错误和连接耗时。",
		InputSchema: objectSchema(map[string]any{
			"session_key": stringProp("标签或窗格的会话键。"),
			"host_id":     stringProp("已保存主机的 ID；返回该主机的连接状态。"),
		}),
	},
	{
		Name: ToolListTunnels, Title: "列出隧道", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出已保存隧道配置及当前运行快照，可按主机过滤。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("可选的主机 ID 过滤。"),
			"limit":   intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset":  intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolSearchHistory, Title: "搜索命令历史", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "搜索已记录的命令历史；返回前会脱敏，默认最新优先。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("可选的主机 ID 过滤。"),
			"prefix":  stringProp("命令前缀（不区分大小写）。"),
			"limit":   intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset":  intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolListTrustedHosts, Title: "列出已信任主机密钥", Risk: RiskL0, ReadOnly: true, Idempotent: true,
		Description: "列出 known_hosts 中的主机、算法与指纹。",
		InputSchema: objectSchema(map[string]any{
			"query":  stringProp("按主机、算法或指纹过滤。"),
			"limit":  intProp("本次返回数量，默认 50，最大 200。", 1, modelMaxPageSize),
			"offset": intProp("跳过的条目数。", 0, modelMaxPageSize*500),
		}),
	},
	{
		Name: ToolListRemoteDir, Title: "列出远端目录", Risk: RiskL1, ReadOnly: true, Idempotent: true, OpenWorld: true,
		Description: "通过 SFTP 列出已保存主机上的目录项，不读取文件内容。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("已保存主机的 ID。"),
			"path":    stringProp("远端目录路径；默认为远端主目录。"),
			"limit":   intProp("最多返回条目数，默认 200，最大 500。", 1, 500),
		}, "host_id"),
	},
	{
		Name: ToolStatRemotePath, Title: "读取远端路径元数据", Risk: RiskL1, ReadOnly: true, Idempotent: true, OpenWorld: true,
		Description: "通过 SFTP Lstat 返回远端路径类型、大小、权限和修改时间，不跟随符号链接。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("已保存主机的 ID。"),
			"path":    stringProp("远端路径。"),
		}, "host_id", "path"),
	},
	{
		Name: ToolReadRemoteText, Title: "读取远端文本", Risk: RiskL1, ReadOnly: true, Idempotent: true, OpenWorld: true,
		Description: "通过 SFTP 读取有上限的远端文本；非 UTF-8 字节确定性替换，并返回截断与编码元数据。",
		InputSchema: objectSchema(map[string]any{
			"host_id":   stringProp("已保存主机的 ID。"),
			"path":      stringProp("远端文件路径。"),
			"max_bytes": intProp("最多读取的字节数，默认 65536，最大 262144。", 1, 262144),
		}, "host_id", "path"),
	},
	{
		Name: ToolRunRemoteCommand, Title: "执行远端命令", Risk: RiskL2, Destructive: true, OpenWorld: true,
		Description: "在独立非 PTY SSH 通道上执行一条非交互命令，输出有界。交互式/TTY 命令会被拒绝并提示在 mterm 终端手动执行。",
		InputSchema: objectSchema(map[string]any{
			"host_id":      stringProp("已保存主机的 ID。"),
			"command":      stringProp("要执行的远端命令；必须是非交互式命令。"),
			"workdir":      stringProp("可选的工作目录（POSIX 路径）。"),
			"timeout_secs": intProp("命令超时秒数，默认 30，最大 300。", 1, 300),
		}, "host_id", "command"),
	},
	{
		Name: ToolStartTunnel, Title: "启动隧道配置", Risk: RiskL2, Destructive: true, Idempotent: true, OpenWorld: true,
		Description: "按已保存的隧道配置在后台 SSH 连接上启动转发。非 loopback 监听必须显式 confirm_exposed=true。",
		InputSchema: objectSchema(map[string]any{
			"profile_id":      stringProp("已保存隧道配置的 ID。"),
			"confirm_exposed": boolProp("确认允许监听非 loopback 地址。", false),
		}, "profile_id"),
	},
	{
		Name: ToolStopTunnel, Title: "停止隧道", Risk: RiskL2, Destructive: true, Idempotent: true, OpenWorld: true,
		Description: "停止由配置 ID 或运行隧道 ID 标识的转发；不存在的运行实例按已停止返回。",
		InputSchema: objectSchema(map[string]any{
			"tunnel_id":  stringProp("运行中的隧道 ID。"),
			"profile_id": stringProp("已保存隧道配置的 ID。"),
		}),
	},
	{
		Name: ToolWriteRemoteText, Title: "写入远端文本", Risk: RiskL2, Destructive: true, Idempotent: true, OpenWorld: true,
		Description: "通过 SFTP 写入有上限的文本内容（utf-8 或 base64），覆盖已有文件属于破坏性操作。",
		InputSchema: objectSchema(map[string]any{
			"host_id":   stringProp("已保存主机的 ID。"),
			"path":      stringProp("远端文件路径。"),
			"content":   stringProp("要写入的内容；按 encoding 解码，最大 1 MiB。"),
			"encoding":  stringProp("内容编码：utf-8（默认）或 base64。"),
			"overwrite": boolProp("目标已存在时是否覆盖，默认 true。", true),
		}, "host_id", "path", "content"),
	},
	{
		Name: ToolDeleteRemotePath, Title: "删除远端路径", Risk: RiskL3, Destructive: true, OpenWorld: true,
		Description: "通过 SFTP 删除远端文件、符号链接或（recursive=true 时）目录。必须显式 confirm=true，禁止删除根目录或主目录。",
		InputSchema: objectSchema(map[string]any{
			"host_id":   stringProp("已保存主机的 ID。"),
			"path":      stringProp("要删除的远端路径。"),
			"recursive": boolProp("允许递归删除目录。", false),
			"confirm":   boolProp("确认执行破坏性删除。", false),
		}, "host_id", "path", "confirm"),
	},
	{
		Name: ToolSaveHost, Title: "保存主机", Risk: RiskL3, Destructive: true, Idempotent: true,
		Description: "创建或更新已保存主机的非敏感配置。绝不接受、读取或写入密码、口令、私钥内容或主机密钥信任。",
		InputSchema: objectSchema(map[string]any{
			"host_id":          stringProp("更新已有主机时提供的 ID；留空表示创建。"),
			"name":             stringProp("显示名称。"),
			"addr":             stringProp("主机名或 IP。"),
			"port":             intProp("SSH 端口，默认 22。", 1, 65535),
			"user":             stringProp("SSH 用户名。"),
			"auth":             stringProp("认证方式：agent、key、password 或 keyboard-interactive；不包含密码。"),
			"group_id":         stringProp("分组 ID；空字符串表示未分组。"),
			"tags":             stringArrayProp("标签列表。"),
			"notes":            stringProp("备注。"),
			"environment":      stringProp("环境名称。"),
			"project":          stringProp("项目名称。"),
			"proxy_jump":       stringProp("ProxyJump，格式 user@host[:port]。"),
			"agent_forwarding": boolProp("是否允许 agent forwarding。", false),
		}),
	},
	{
		Name: ToolDeleteHost, Title: "删除主机", Risk: RiskL3, Destructive: true,
		Description: "删除一台已保存主机，并级联删除其本地凭据、隧道配置和后台连接。必须显式 confirm=true。",
		InputSchema: objectSchema(map[string]any{
			"host_id": stringProp("要删除的主机 ID。"),
			"confirm": boolProp("确认执行破坏性删除。", false),
		}, "host_id", "confirm"),
	},
	{
		Name: ToolSaveGroup, Title: "保存分组", Risk: RiskL3, Destructive: true, Idempotent: true,
		Description: "创建、重命名或设置默认主机分组。",
		InputSchema: objectSchema(map[string]any{
			"group_id": stringProp("更新已有分组时提供的 ID；留空表示创建。"),
			"name":     stringProp("分组名称。"),
			"default":  boolProp("是否设为默认分组。", false),
		}, "name"),
	},
	{
		Name: ToolDeleteGroup, Title: "删除分组", Risk: RiskL3, Destructive: true,
		Description: "删除非默认分组，可迁移主机到目标分组或显式确认连同主机一起删除。",
		InputSchema: objectSchema(map[string]any{
			"group_id":        stringProp("要删除的分组 ID。"),
			"target_group_id": stringProp("迁移主机到的目标分组 ID；为空表示未分组。"),
			"delete_hosts":    boolProp("是否连同组内主机一起删除。", false),
			"confirm":         boolProp("delete_hosts=true 时必须显式确认。", false),
		}, "group_id"),
	},
}

const modelMaxPageSize = 200

func stringProp(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func intProp(description string, minimum, maximum int) map[string]any {
	return map[string]any{
		"type": "integer", "description": description,
		"minimum": minimum, "maximum": maximum,
	}
}

func boolProp(description string, defaultValue bool) map[string]any {
	return map[string]any{"type": "boolean", "description": description, "default": defaultValue}
}

func stringArrayProp(description string) map[string]any {
	return map[string]any{
		"type": "array", "description": description,
		"items": map[string]any{"type": "string"},
	}
}

func objectSchema(properties map[string]any, required ...string) map[string]any {
	out := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// Tools returns all exposed tools in stable registration order.
func Tools() []ToolSpec {
	out := make([]ToolSpec, len(toolSpecs))
	copy(out, toolSpecs)
	return out
}

// Lookup finds a classified, exposed tool. Unknown or hard-denied names fail.
func Lookup(name string) (ToolSpec, bool) {
	if IsHardDenied(name) {
		return ToolSpec{}, false
	}
	for _, spec := range toolSpecs {
		if spec.Name == name {
			return spec, ValidRisk(spec.Risk)
		}
	}
	return ToolSpec{}, false
}

// IsHardDenied reports whether name belongs to the permanent deny list.
func IsHardDenied(name string) bool {
	for _, denied := range hardDeniedNames {
		if denied == name {
			return true
		}
	}
	return false
}

// HardDeniedTools returns a copy of the permanent deny list.
func HardDeniedTools() []string {
	return append([]string(nil), hardDeniedNames...)
}

// ExposedToolNames returns the exact MCP tool names in registration order.
func ExposedToolNames() []string {
	out := make([]string, 0, len(toolSpecs))
	for _, spec := range toolSpecs {
		out = append(out, spec.Name)
	}
	return out
}
