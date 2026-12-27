# mterm AI / MCP 接入设计

版本：`0.2`  
状态：已实现（验证证据见 [`ears-ai-mcp.md`](ears-ai-mcp.md)）  
日期：`2026-12-21`  
范围：Linux/Windows/macOS 桌面应用，MyGo 原生 UI，无 WebView  
关联文档：[`ears-ai-mcp.md`](ears-ai-mcp.md)、[`ears-implementation-plan.md`](ears-implementation-plan.md)

## 1. 目标与边界

### 1.1 目标

- 通过 MCP（Model Context Protocol）让外部 AI 客户端安全地读取 mterm 的主机、分组、会话、隧道和历史上下文。
- 在用户授权下执行受控运维动作，包括非交互式远端命令、SFTP 读写与删除、隧道启动/停止，以及主机/分组管理。
- 提供内置 AI 会话助手：在会话工具坞中与模型多轮对话，并通过同一套 MCP 工具安全读取上下文和执行受控运维。
- 模型服务支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 和 Gemini 四类协议，均支持流式与非流式响应。
- 支持配置多个模型提供商、独立保存各提供商 API Key，并在会话工具坞中快速切换当前提供商。
- 所有能力都由 mterm 本地执行、由 mterm 本地策略判定、由用户审批并留下审计记录。
- AI 能力不会绕过现有应用服务、主机密钥校验、凭据服务和 bbolt 事务。

### 1.2 非目标

- 不读取、不调用、不依赖本机 AI CLI 工具（如 Codex、Claude Code、Gemini CLI 等）；模型访问只走用户配置的 HTTP API。
- 不在 mterm 内嵌本地模型推理引擎；内置助手只作为多协议 API 客户端。
- 不把模型 API Key 写入普通设置 JSON 或系统钥匙串；AI/MCP 密钥只保存在 bbolt `credentials` bucket。
- 不向 MCP 暴露主机密码、私钥口令、私钥内容或原始凭据读写能力。
- 第一版不开放公网/局域网 MCP 监听，只提供本机回环访问。
- 不让 AI 直接打开 `mterm.db`、直接调用 SSH/SFTP 适配器或直接写入 UI 状态。
- 不把终端屏幕输出作为 AI 的执行通道；交互式命令交回用户手动终端处理。
- 第一版不提供本地 shell 任意命令执行；AI 运维执行仅针对已保存主机。

### 1.3 关键决策

| 问题 | 设计结论 |
|---|---|
| 是否采用 MCP | 采用。mterm 作为本地 MCP Server，外部 AI 客户端作为 MCP Host。 |
| MCP 服务属于应用还是会话 | **应用级**。服务、认证、策略、审批、审计独立于当前标签页。 |
| AI 是否放到工具栏 | **MCP 服务不放到会话工具栏**；内置 AI 会话助手放入会话级工具坞，且仅在启用后显示。 |
| 设置页如何区分 | 设置导航拆分为 `MCP` 与 `AI 助手`：MCP 管理服务、认证、共享安全策略、审计和客户端接入；AI 助手管理内置开关、提供商与 API Key，并只读展示共享策略摘要。 |
| 模型服务范围 | 四类协议（OpenAI Chat、OpenAI Responses、Anthropic、Gemini），均支持流式/非流式与工具调用；只依赖 HTTP API。 |
| 多提供商与切换 | 每个提供商独立保存协议、Base URL、允许不安全 HTTP 开关、模型、流式开关、超时、输出上限和工具轮数；API Key 独立存 bbolt；会话工具坞可快速切换，切换在下一条消息生效。 |
| 进程形态 | 首选在 mterm 进程内嵌 MCP Server；后续提供 `mterm-mcp` stdio bridge，不直接打开数据库。 |
| 认证模式 | 支持 `Bearer Token` 与 `匿名`；默认 `Bearer Token`，匿名仅限回环地址并要求显式确认。 |
| 安全策略 | 支持 `只读`、`审批`、`YOLO`；默认 `审批`，YOLO 必须显式确认；硬安全边界在任何模式都不放开。 |
| 默认状态 | MCP 服务默认关闭，内置 AI 会话助手默认关闭且无预置提供商；用户需分别在“设置 → MCP”和“设置 → AI 助手”主动启用。 |

## 2. 总体架构

```text
External AI Client (Claude / Cursor / Codex / ChatGPT / ...)
        │
        ├── MCP Streamable HTTP: http://127.0.0.1:<port>/mcp
        └── optional mterm-mcp stdio bridge
                │  (local IPC, never opens mterm.db)
                ▼
internal/presentation/mcp
  - MCP tool/resource schema and transport
  - Bearer / anonymous authentication
  - JSON-RPC error mapping
        │
        ▼
application services
  - AssistantService: 多轮会话、工具循环、模型请求编排、提供商切换
  - OpsService: remote exec / file / tunnel / inventory orchestration
  - PolicyService: readonly / approval / yolo decision
  - ApprovalService: pending requests and UI waiters
  - AuditService: redacted audit records
        │
        ├── existing Hosts / Groups / Connections / TunnelProfiles / Tunnels / History
        └── ports: RemoteExecPort, AIAuditRepository, AssistantModelPort, MCPTokenStore
                │
                ├── infrastructure/ssh: non-PTY remote exec
                ├── infrastructure/modelapi: OpenAI Chat / Responses / Anthropic / Gemini
                └── infrastructure/store/bbolt: audit bucket, settings/mcp, settings/ai-assistant, credentials
```

### 2.1 分层约束

- `internal/domain` 只定义纯规则和模型：`PolicyMode`、风险等级、审批状态、审计事件、AI 配置值对象。
- `internal/application` 定义 `AssistantService`、`OpsService`、`PolicyService`、`ApprovalService`、`AuditService`、端口和用例；不导入 MyGo、bbolt、SSH、HTTP 模型协议或 MCP SDK。
- `internal/presentation/mcp` 是 MCP 协议适配器，只依赖 application 用例，不直接访问数据库、SSH 或 SFTP。
- `internal/infrastructure/modelapi` 实现 `AssistantModelPort`，只通过 HTTP API 访问模型服务，不读取本机 AI CLI，也不直接访问 SSH/策略/审批。
- `internal/infrastructure/ssh` 实现非 PTY 的 `RemoteExecPort`；`internal/infrastructure/store/bbolt` 实现 AI 配置和审计仓储。
- composition root 继续是 `cmd/mterm/main.go`，负责创建服务、启动/停止 MCP 适配器和应用退出清理。

### 2.2 线程与生命周期

- MCP HTTP handler 在自己的 goroutine 中执行，不得直接读写 MyGo `Signal` 或 UI 组件。
- 审批请求和需要展示的 UI 变更通过现有主线程调度机制切到 UI 线程。
- MCP Server 由 AI 设置控制启停：启用时校验端口并开始监听；关闭时停止新请求、取消未完成请求并拒绝挂起审批。
- 应用退出时关闭监听、取消执行中的 `context`、等待调用退出、关闭审计事务后再关闭 bbolt。
- 应用启动时若保存的 `Enabled=true`，必须在 UI 和应用服务就绪后自动启动 MCP Server；只有监听地址/端口变化时需要重建 listener，认证模式、策略、审批超时和审计参数可在运行时热更新。
- 端口被占用、监听失败或设置无效时，服务保持停止状态并在 AI 设置页显示错误，不静默换端口。

## 3. 设置模型与设置页（MCP / AI 助手）

### 3.1 持久化结构

`settings` bucket 使用两个独立逻辑分组，避免 MCP 服务配置与模型服务接入配置混在一起：

- `settings/mcp`：`model.AISettings`，控制 MCP 服务、认证、共享安全策略、审批超时和审计。
- `settings/ai-assistant`：`model.AssistantSettings`，控制内置助手开关、当前提供商和提供商列表。
- 旧版本 `settings/ai` 在打开数据库时迁移到上述两个分组（`AISettings` 进入 `mcp`，`BuiltinAssistantEnabled` 进入 `ai-assistant`），迁移完成后删除旧键；重复打开幂等。
- MCP Token 与模型 API Key 均不写入普通设置 JSON。

```go
type AISettings struct {
    Enabled              bool   // 默认 false
    BindHost             string // 默认 "127.0.0.1"，第一版只允许回环
    Port                 int    // 默认 8765
    AuthMode             string // "bearer" | "anonymous"
    PolicyMode           string // "readonly" | "approval" | "yolo"
    ApprovalTimeoutSecs  int    // 默认 120，范围 15..600
    AuditEnabled         bool   // 默认 true
    AuditRetentionDays   int    // 默认 30，范围 1..365
}
```

默认值：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `Enabled` | `false` | 安装后不自动开放 MCP |
| `BindHost` | `127.0.0.1` | 第一版只接受回环地址 |
| `Port` | `8765` | UI 可修改；冲突时显示错误 |
| `AuthMode` | `bearer` | 启用服务时自动准备 Token |
| `PolicyMode` | `approval` | 只读自动允许，写操作和命令逐次审批 |
| `ApprovalTimeoutSecs` | `120` | 超时自动拒绝 |
| `AuditEnabled` | `true` | 默认记录脱敏审计 |
| `AuditRetentionDays` | `30` | 自动清理过期记录 |

内置助手与模型提供商配置：

```go
type AssistantSettings struct {
    BuiltinAssistantEnabled bool                       // 默认 false
    ActiveProviderID        string                     // 当前提供商；空时自动选择第一个
    Providers               []AssistantProviderProfile // 最多 32 个
}

type AssistantProviderProfile struct {
    ID                string // 仅允许字母、数字、点、下划线和连字符，最长 64
    Name              string // 默认 "模型提供商 <id>"
    Protocol          string // openai-chat | openai-responses | anthropic | gemini
    BaseURL           string // 默认按协议推导；默认仅 HTTPS 或 loopback HTTP
    AllowInsecureHTTP bool   // 默认 false；显式开启后才允许非 loopback HTTP
    Model             string
    Streaming         *bool  // nil/true 为流式，显式 false 为非流式
    TimeoutSecs       int    // 默认 60，范围 5..600
    MaxOutput         int    // 默认 2048，范围 64..32768
    MaxToolRounds     int    // 默认 6，范围 1..16
}
```

各协议默认 Base URL：

| 协议 | 默认 Base URL | 端点拼接 |
|---|---|---|
| `openai-chat` | `https://api.openai.com/v1` | `/chat/completions` |
| `openai-responses` | `https://api.openai.com/v1` | `/responses` |
| `anthropic` | `https://api.anthropic.com` | `/v1/messages` |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta` | `/models/<model>:generateContent` 或 `:streamGenerateContent?alt=sse` |

模型服务地址校验默认拒绝非 HTTPS 的非 loopback 地址，并始终拒绝 URL 用户信息、查询串和片段；默认允许 `http://127.0.0.1`、`http://localhost`、`http://[::1]` 用于本地模型服务。设置页为每个提供商提供默认关闭的“允许不安全的 HTTP 连接”开关；显式开启后允许非 loopback HTTP 地址，但不会关闭或放宽 HTTPS 证书校验。

Token 存储：

- MCP Token 直接写入 bbolt `credentials` bucket，账号为 `mcp#server_token`；不使用系统钥匙串，也不存在钥匙串回退或降级状态。
- 每个模型提供商的 API Key 直接写入 bbolt `credentials` bucket，账号为 `assistant#provider#<profileID>#api_key`；不使用系统钥匙串。
- 当用户启用 Bearer 认证且当前没有 Token 时，系统必须自动生成至少 256 bit 的随机 Token 并写入 bbolt。
- 删除模型提供商时同步清除其 `credentials` 条目；删除主机时不得误删 MCP Token 或模型提供商密钥（即使主机 ID 恰好为 `mcp` 或 `assistant`）。
- `settings/mcp`、`settings/ai-assistant` JSON、日志、审计和 MCP 资源中不得出现 Token 或 API Key 明文。
- 提供“复制 Token”“重新生成 Token”；重新生成后旧 Token 立即失效。

### 3.2 设置页导航与布局

设置窗口左侧导航顺序为：`通用、终端、传输、安全、MCP、AI 助手、数据、快捷键、关于`。MCP 与 AI 助手均不新增顶级导航页，也不放入顶部窗口工具栏。

`MCP` 页采用现有 `settingsPageHeader` + `settingsSection` 风格，管理应用级 MCP 服务和共享安全配置：

```text
设置 / MCP 服务

[MCP 服务]
  启用 MCP 服务                         [开关]
  服务状态                              [已停止 / 运行中 / 错误]
  MCP 端点                              http://127.0.0.1:8765/mcp
  监听端口                              [8765]
  复制 MCP 客户端配置                    [复制]

[访问认证]
  认证方式                              [Bearer Token ▼ / 匿名 ▼]
  Bearer Token                          ••••••••••••  [复制] [重新生成]
  匿名访问提示                          仅允许本机回环地址；启动前需确认

[安全策略]                                 ← 同时约束 MCP 与内置 AI 助手
  策略模式                              [只读 ▼ / 审批 ▼ / YOLO ▼]
  审批超时                              [120 秒]
  策略说明与风险提示                    [随模式动态显示]

[审计]                                     ← 同时约束 MCP 与内置 AI 助手
  记录 AI 调用                           [开关]
  保留天数                              [30 天]
  最近记录                              [最近 10 条 / 查看全部]

[客户端接入]
  HTTP 配置片段                         [复制 JSON]
  stdio bridge 状态                     [未启用 / 可用]
```

`AI 助手` 页管理内置助手开关、多个模型提供商和 API Key：

```text
设置 / AI 助手设置

[内置助手]
  启用内置 AI 会话助手                   [开关]

[共享安全策略]                             ← 只读摘要
  当前生效设置                          当前策略：审批 · 审批超时：120 秒 · 审计：开启

[模型服务提供商]
  当前提供商                            [Primary / gpt-5 ▼]

提供商列表
  当前  名称                 协议               模型             流式  密钥   操作
  ●     Primary              openai-responses   gpt-5            开启  已配置 [编辑]
        Anthropic Backup     anthropic          claude-test      关闭  未配置 [编辑]

[编辑提供商 / 新建提供商]
  提供商名称 / 协议 / 服务地址 / 模型名称
  流式响应 / 请求超时 / 最大输出 Token / 最大工具轮数
  API Key（密码输入）                    [保存 API Key] [清除 API Key]
  [保存提供商] [设为当前] [复制] [删除] [取消编辑]
```

行为要求：

- 选择“匿名”时必须确认对话框；如果绑定地址不是回环地址，设置校验直接拒绝。
- 选择“YOLO”时必须确认对话框，说明会跳过所有操作审批；启用后在 MCP 设置页和内置 AI 会话坞中持续显示高风险标记。
- 在匿名模式下切换到 YOLO 必须再次确认，并明确标出“匿名 + YOLO”组合风险。
- 保存设置后立即应用：启用/停用服务、认证模式、策略和审计参数；重新生成 Token 立即生效。
- 提供商增删改、设为当前和 API Key 保存/清除即时落库并刷新状态；删除提供商必须二次确认并同步清除其 bbolt 密钥。
- API Key 输入必须是密码字段；页面只显示“已配置/未配置”，不回显或日志输出密钥。
- 设置页中的状态、错误、认证模式和策略说明使用现有 UI Token 与统一列表 helper；提供商列表不得覆盖相邻列或越出视口。

## 4. 应用级与会话级 AI 界面

### 4.1 应用级能力

以下能力属于整个 mterm 应用，不属于某个终端标签页：

- MCP Server 开关、端点、认证模式和 Token。
- 安全策略（只读/审批/YOLO）、审批超时和审计。
- 全局审批队列和审批对话框。
- MCP 客户端配置、连接状态和错误提示。
- 后续多客户端/权限范围管理。

外部 MCP 客户端可以操作任意被授权的已保存主机，因此工具调用必须显式携带 `host_id`、`profile_id` 等目标参数，不能隐式依赖当前 UI 标签页。

### 4.2 会话级能力

内置 AI 会话助手属于会话级工具，已完整接入模型服务：

- 在 `sessionToolbar` 的“文件管理 / 隧道”之后增加 AI 图标，只有启用内置助手时才显示。
- 点击后打开当前窗格的右侧 `sessionDock`，与“文件管理 / 隧道”一样成为工具坞标签；关闭后不影响终端。
- 工具坞顶部提供模型提供商快捷切换器，显示当前 `提供商 / 模型`；切换只影响下一条消息，运行中的回合继续使用开始时捕获的提供商；运行期间禁用切换。
- 对话区保留多轮消息，支持流式增量显示、非流式完整显示、停止当前请求、清空对话、错误横幅和工具调用/结果卡片；模型回复按 GitHub 风格 Markdown 实时渲染标题、列表、表格、链接和代码块，完整回复右上角提供复制按钮，始终复制渲染前的 Markdown 原文。
- AI 工具坞只跟随“通用 → 应用字体”配置，并按应用基础字号派生标题、正文、控件与辅助信息层级；终端字体完全独立，Markdown 代码块继续使用等宽字体。
- 输入框支持多行输入，`Ctrl/Cmd+Enter` 发送；发送后清空输入，停止时保留已生成的部分回复并标记为中断。
- 工具坞显示当前标签、窗格和目标主机上下文，允许切换目标主机；终端选区、滚动缓冲区和命令历史不会自动发送给模型，必须由用户通过“采集当前终端选区”“引用最近命令历史”显式附加；同时提供复制上下文档（仅显式采集内容）与清除附件。
- 会话级助手的所有工具调用统一通过 `AIService.ExecuteTool` 执行，复用同一套只读/审批/YOLO 策略、全局审批队列、硬安全边界、审计和运维执行端口，不另建直接 SSH 通道。
- 会话级助手的对话状态与当前标签/窗格绑定，仅保存在内存中，不写入 bbolt；应用退出、重置会话或关闭助手时清理/取消。
- 共享安全策略、审批超时和审计在 MCP 设置页配置；AI 助手页只读展示当前生效摘要。

### 4.3 工具栏结论

- **MCP 服务不进入顶部导航或会话工具栏**。它没有“当前会话”语义，入口固定为“设置 → MCP”。
- **全局审批对话框**由 AI 设置/应用级服务驱动，可覆盖在任何页面之上；不要求用户先打开 AI 设置才能处理审批。
- **只有内置 AI 会话助手**使用 `sessionToolbar` + `sessionDock` 入口；它和文件管理、隧道一样属于主动打开的会话工具，配置入口为“设置 → AI 助手”。

### 4.4 模型服务接入设计

模型访问封装在 `internal/infrastructure/modelapi`，实现应用层 `AssistantModelPort`。应用层只构造协议无关的 `AssistantModelRequest`（提供商、协议、Base URL、模型、API Key、流式开关、消息、工具和输出上限），不感知具体 HTTP 协议细节。

| 协议 | 实现要点 | 工具调用映射 |
|---|---|---|
| `openai-chat` | `POST <base>/chat/completions`；`Authorization: Bearer <key>`；`stream:true/false`；兼容 JSON 回退与 SSE `data:` | `tool_calls` / `role=tool` + `tool_call_id` |
| `openai-responses` | `POST <base>/responses`；`instructions`、`input`、`max_output_tokens`、`store:false`；SSE `response.output_text.delta` / `response.output_item.done` / `response.completed` | `function_call` / `function_call_output` |
| `anthropic` | `POST <base>/v1/messages`；`x-api-key` + `anthropic-version`；`system` 独立；SSE `content_block_delta` 与 `input_json_delta` | `tool_use` / `tool_result` 内容块 |
| `gemini` | `POST <base>/models/<model>:generateContent` 或 `:streamGenerateContent?alt=sse`；`x-goog-api-key`；`systemInstruction`、`generationConfig` | `functionCall` / `functionResponse`；JSON Schema 转为 Gemini OpenAPI 子集 |

共同约束：

- 统一支持流式与非流式；当提供商忽略 `stream=true` 返回 JSON 时按 JSON 解析，避免兼容服务器失败。
- 所有 HTTP 响应大小有上限，SSE 单行大小有上限；错误响应正文截断后脱敏，绝不包含 API Key。
- 401/403 → `model_auth_failed`；429 → `model_rate_limited`；5xx 或网络失败 → `model_unavailable`；畸形响应 → `model_bad_response`。
- HTTP 客户端拒绝自动跟随重定向，防止密钥或请求体被转发到未配置目标；Base URL 默认只允许 HTTPS 或 loopback HTTP，非 loopback HTTP 必须由提供商显式开启不安全 HTTP 开关。
- 请求超时由提供商配置控制；取消/超时通过 `context` 传播到 HTTP 请求与流式读取，应用层映射为 `cancelled` / `remote_timeout`。
- 单次请求的工具调用数、单轮工具轮数、历史消息数、会话消息数和工具结果大小均有上限；工具结果回传给模型前做结构化截断。
- 模型轮次与工具调用写入审计（`assistant.model` 及对应工具记录），摘要包含提供商、协议、模型和消息/工具数量，不包含 API Key。

## 5. 认证与网络边界

### 5.1 传输

- 第一版提供 MCP Streamable HTTP，端点默认为 `http://127.0.0.1:8765/mcp`。
- 只允许回环地址 `127.0.0.1` 或 `::1`；拒绝 `0.0.0.0`、局域网地址和公网地址。
- 校验 `Host` 和 `Origin`：跨源浏览器请求必须拒绝；非浏览器 MCP 客户端没有 `Origin` 时按 Token/匿名规则处理。
- 第一版不提供 TLS；因为只监听回环，若未来增加远程模式则必须引入 TLS 与 OAuth 2.1/mTLS。

### 5.2 Bearer Token 模式

- 所有 HTTP MCP 请求必须携带 `Authorization: Bearer <token>`。
- 缺少或错误 Token 返回 HTTP 401，响应不泄露 Token 是否接近正确。
- 使用高熵随机 Token（至少 256 bit），采用常量时间比较。
- Token 不出现在 URL、日志、审计正文、工具结果或错误信息中。
- UI 只显示掩码，复制和重新生成由用户显式触发。
- Token 轮换后，旧 Token 的下一次请求必须返回 401。

### 5.3 匿名模式

- 匿名模式只在回环地址下允许，开启前必须确认。
- 匿名请求仍然经过策略、审批、硬安全边界和审计；审计客户端标记为 `anonymous`。
- 匿名模式不改变“MCP 服务默认关闭”“YOLO 显式确认”等约束。
- 如未来允许远程监听，匿名模式必须被强制禁用。

### 5.4 stdio bridge

- `mterm-mcp` 只作为外部 AI 客户端与运行中的 mterm 之间的本地 stdio IPC 桥接器。
- bridge 不打开 `mterm.db`，不读取主机凭据，不自行执行 SSH。
- bridge 通过本地受保护的 IPC 连接 mterm，IPC 认证独立于 HTTP 的匿名/Bearer 选择，避免本机任意进程绕过认证。
- MCP 的认证、策略、审批和审计统一在 mterm 进程中执行。

## 6. 安全策略、审批与 YOLO

### 6.1 风险等级

| 等级 | 含义 | 示例 |
|---|---|---|
| `L0` | 本地只读 | 查询主机、分组、会话、隧道快照、历史 |
| `L1` | 远端只读 | 列远端目录、读取文件元数据、有限读取文本 |
| `L2` | 状态变更/执行 | `run_remote_command`、启动/停止隧道、文件写入 |
| `L3` | 管理/破坏性操作 | 删除主机/分组、批量导入、危险宏 |

工具在注册时声明风险等级和 MCP annotations：

- `readOnlyHint`：是否只读。
- `destructiveHint`：是否可能删除或覆盖数据。
- `idempotentHint`：重复调用是否等价。
- `openWorldHint`：是否访问远端/外部系统。

未分类的工具默认拒绝，不能因为新增工具时漏配策略而被自动放行。

### 6.2 策略矩阵

| 策略 | L0 本地只读 | L1 远端只读 | L2 执行/状态变更 | L3 管理/破坏性 |
|---|---|---|---|---|
| `只读` | 允许 | 允许 | 拒绝 | 拒绝 |
| `审批`（默认） | 允许 | 允许 | 每次审批 | 每次审批 |
| `YOLO` | 允许 | 允许 | 自动允许 | 自动允许 |

在“审批”模式下，工具的读取类部分仍可自动执行；任何带副作用的调用都必须产生审批请求。审批请求展示：

- 请求 ID、客户端类型/Token ID 或 `anonymous`。
- 工具名称、风险等级、目标主机/分组/隧道。
- 规范化后的完整参数；远端命令不得在审批框中截断，长文本可滚动查看。
- 超时倒计时和默认拒绝提示。
- 操作按钮：`拒绝`、`本次允许`、`本次运行期间允许同一操作`。

“本次运行期间允许”只对相同客户端、相同工具、相同目标和规范化参数生效，仅保存在内存中，应用退出或服务重启即失效，不写入设置或数据库。

当 Token 轮换、认证模式变化、安全策略变化、MCP 服务停止或客户端连接断开时，系统必须清空对应的内存会话授权；后续调用必须重新按当前策略处理。

### 6.3 YOLO 与硬安全边界

“YOLO 全放通”只表示跳过**已暴露工具**的审批，不代表取消 mterm 的基础安全不变量。以下能力和行为在所有模式（包括 YOLO）都必须拒绝或不可用：

- 读取、导出主机密码、私钥口令、私钥内容、模型 API Key、MCP Token 或本地凭据仓储中的其他秘密。
- 自动接受未知主机密钥、自动覆盖已变化的主机密钥。
- 修改 MCP 认证、策略、Token、审计开关或安全设置。
- 通过 MCP 关闭应用、删除应用数据或重置设置。
- 执行本地操作系统 shell 命令。
- 将工具返回的非结构化远端文本当作新的策略、工具指令或审批结果。

YOLO 模式必须满足：

- 从其他策略切换时必须弹出显式确认对话框。
- 启用后在 AI 设置页持续显示高风险横幅，并在审计记录中标记 `policy=yolo`。
- 匿名 + YOLO 组合必须再次确认，显示最高风险提示。
- 即使处于 YOLO，未知主机密钥仍返回失败并提示用户在 mterm 中手动确认。

交互式人工连接（终端、人工发起的 SFTP/隧道）遇到未知或变化的主机密钥时，会在主窗口弹框展示主机信息、已保存指纹与本次指纹，用户明确确认后才更新 mterm 的 `known_hosts`（变化密钥会先清理旧记录再写入新记录）；拒绝或关闭弹框立即失败。该人工确认流程仅用于交互式会话，MCP/AI 工具调用始终使用严格校验器，不弹框、不自动信任。

### 6.4 审批失败语义

| 情况 | 结果 |
|---|---|
| 用户拒绝 | MCP 返回 `approval_denied`，不执行操作 |
| 审批超时 | MCP 返回 `approval_timeout`，不执行操作 |
| 窗口关闭/UI 不可用 | 默认拒绝，不执行操作 |
| 服务关闭/应用退出 | 取消所有等待审批和正在执行的调用 |
| 参数变化 | 旧审批不匹配，必须重新审批 |

## 7. MCP 暴露面设计

### 7.1 Resources

只读资源用于让 AI 获取稳定上下文：

- `mterm://hosts`：主机摘要，不包含密码、私钥和凭据引用。
- `mterm://groups`：分组和默认分组信息。
- `mterm://sessions`：当前标签/窗格的连接状态摘要。
- `mterm://tunnels`：隧道配置和运行状态快照。
- `mterm://history/recent`：脱敏后的最近命令历史。
- `mterm://audit/recent`：最近审计摘要（仅只读、按策略控制）。

资源读取必须支持分页/数量上限，并返回稳定的 `request_id` 和 `truncated` 标志。

### 7.2 工具目录

第一版只暴露经过明确建模的运维工具，不提供通用“任意 RPC”或直接 SQL/DB 工具。

| 工具 | 风险 | 输入要点 | 输出要点 |
|---|---|---|---|
| `list_hosts` | L0 | 查询、分组 ID、分页 | 主机摘要、地址、用户名、分组、标签 |
| `get_host` | L0 | `host_id` | 主机配置元数据，不含凭据 |
| `list_groups` | L0 | 无 | 分组、默认分组、主机数 |
| `list_identities` | L0 | 无 | 密钥名称、路径状态等元数据，不含密钥内容 |
| `list_sessions` | L0 | 无 | 标签/窗格、主机、连接状态 |
| `get_connection_state` | L0 | `session_key` 或 `host_id` | 状态、错误、耗时 |
| `list_tunnels` | L0 | 主机 ID 可选 | 配置、监听、状态、错误 |
| `search_history` | L0 | 主机、前缀、限制 | 脱敏命令、时间、来源 |
| `list_trusted_hosts` | L0 | 查询 | 主机、算法、指纹 |
| `list_remote_dir` | L1 | `host_id`、路径 | 目录项名称/类型/大小/时间 |
| `stat_remote_path` | L1 | `host_id`、路径 | 类型、大小、权限、时间 |
| `read_remote_text` | L1 | `host_id`、路径、最大字节数 | 限定大小文本、是否截断 |
| `run_remote_command` | L2 | `host_id`、命令、超时、可选工作目录 | 退出码、stdout、stderr、耗时、截断标记 |
| `start_tunnel_profile` | L2 | `profile_id`、目标主机/会话信息 | 隧道快照、监听地址、状态 |
| `stop_tunnel` | L2 | 运行快照 ID 或配置 ID | 停止结果 |
| `write_remote_text` | L2 | `host_id`、路径、内容、编码、覆盖标记 | 有界写入结果 |
| `delete_remote_path` | L3 | `host_id`、路径、递归标记、确认标记 | 删除结果 |
| `save_host` | L3 | 主机非敏感字段或 `host_id` | 主机元数据 |
| `delete_host` | L3 | `host_id`、确认标记 | 级联清理结果 |
| `save_group` | L3 | 分组名称、默认标记或 `group_id` | 分组元数据 |
| `delete_group` | L3 | `group_id`、迁移目标、级联删除与确认标记 | 迁移/删除结果 |

工具返回统一结构：

```json
{
  "ok": true,
  "request_id": "req_...",
  "data": {},
  "meta": {
    "truncated": false,
    "duration_ms": 123,
    "approval": "auto|approved_once|approved_session|yolo"
  },
  "error": null
}
```

错误使用稳定代码：`auth_required`、`policy_denied`、`approval_required`、`approval_denied`、`approval_timeout`、`invalid_argument`、`host_not_found`、`host_key_changed`、`remote_timeout`、`cancelled`、`rate_limited`、`internal_error`。

MCP 协议生命周期必须覆盖：`initialize` 的协议版本协商、server capabilities 与 instructions 返回、`notifications/initialized`、`ping`、Streamable HTTP 会话标识、畸形 JSON-RPC/未知方法、超大请求体和不支持的协议版本。即使使用官方 Go SDK，也必须通过真实客户端和原始 HTTP 测试验证这些行为。

### 7.3 执行语义

- `run_remote_command` 使用独立的非 PTY SSH exec 通道，复用主机配置、凭据解析和主机密钥校验，不向可见终端注入按键，也不读取终端缓冲区。
- 默认超时 30 秒，最大 300 秒；stdout/stderr 各自限制 64 KiB，超出时设置 `truncated: true`，不返回无界输出。
- stdout 与 stderr 必须并发读取；达到输出上限后继续排空/丢弃剩余数据直到命令结束或取消，避免远端管道阻塞。非 UTF-8 字节使用确定性的替换策略，并在输出元数据中标记。
- MCP 请求取消必须取消 `context`、关闭远端会话并尽量终止远端进程。
- 并发调用有上限；同一主机的高风险调用避免无限并发。
- 服务器不得自动重试会执行命令或改变状态的工具调用；客户端重试视为新的调用，必须重新经过策略与审批（已有会话授权仅按原匹配规则生效）。
- 交互式命令、需要 TTY 的命令不通过 MCP 执行，返回明确提示，引导用户在 mterm 中打开终端。
- 远端文件读取有字节上限；路径使用现有安全规则校验，禁止路径穿越和控制字符。
- 当 SFTP 或隧道操作没有可复用的终端连接时，`OpsService` 必须使用独立后台传输/会话池按主机建立并按空闲策略关闭；不强制打开终端标签，主机删除、服务停止和应用退出时必须清理。

## 8. 审计、配置与数据存储

### 8.1 bbolt 变更

- `settings` bucket 使用 `mcp` 与 `ai-assistant` 两个 JSON 分组；打开数据库时将旧 `ai` 分组迁移到两者并删除旧键。
- `credentials` bucket 保存 `mcp#server_token` 与 `assistant#provider#<profileID>#api_key`；不使用系统钥匙串。删除主机凭据时跳过这些应用级密钥条目。
- 增加 `audit` bucket，记录 AI/MCP 调用和审批；若按“新增 bucket 必须更新 schema”执行，则 `SchemaVersion` 从 `2` 升至 `3`，迁移只创建 `audit` bucket 并保留全部旧数据。
- 审计记录建议字段：

```text
ID, At, Client, AuthMode, Tool, Risk, TargetType, TargetID,
ArgumentsSummary(脱敏), Decision, ApprovalMode, Status,
ErrorCode, ExitCode, DurationMS, OutputBytes, Truncated
```

- 审计不保存完整远端 stdout/stderr，不保存 Token、密码、口令、私钥内容；敏感字段使用现有 `security.Redact` 规则处理。
- 保留天数可配置，写入和裁剪在同一事务中完成；写满时按配置保留最新记录。
- 当审计启用且审计写入失败时，系统必须 fail-closed：不得执行工具调用，返回 `audit_unavailable`；不得以“先执行再补记”方式继续。
- 设置变更（启用/停用 MCP、认证模式、Token 轮换、策略切换、YOLO 确认、审批超时和审计设置）必须写入审计摘要，但不得记录 Token 或模型 API Key 明文。
- 模型请求审计记录 `assistant.model`（提供商/协议/模型/消息数/工具数/耗时/输出字节/错误码），不记录提示词、完整模型输出、远程输出或 API Key。

### 8.2 客户端配置

AI 设置页提供“复制 MCP 客户端配置”：

- HTTP 配置片段包含端点、认证方式和 Token 占位/当前 Token（仅在用户显式点击复制时读取）。
- 配置片段不自动写入系统日志或审计正文。
- 后续 stdio bridge 配置包含可执行路径和本地 IPC 配置，不包含 bbolt 路径或凭据。

## 9. 实施阶段

### 阶段 0：MCP 基础与只读接入

- AI 设置模型、设置页 AI 区块、默认值和归一化。
- 内嵌 MCP HTTP Server、服务启停、端口/状态、Bearer/匿名认证。
- 只读工具/资源、统一结果与错误、审计骨架。
- 策略框架（默认审批，支持只读/审批/YOLO 配置）和 YOLO 确认提示。
- 真实 MCP 客户端协议测试和设置页测试。

### 阶段 1：受控运维执行

- `RemoteExecPort`、`OpsService` 和非 PTY 远端命令执行。
- 应用级审批对话框、超时、本次允许/运行期间允许/拒绝、取消。
- SFTP 只读工具、隧道配置启停工具。
- bbolt 审计持久化、脱敏、保留策略和 UI 最近记录。
- 端到端安全测试：匿名、Bearer、只读、审批、YOLO、主机密钥变化、超时和取消。

### 阶段 2：扩展能力与内置助手

- SFTP 写入/删除、主机/分组管理等 L2/L3 工具。
- `mterm-mcp` stdio bridge。
- 内置 AI 会话助手：会话工具栏入口、右侧 AI 工具坞、多轮聊天、流式显示、停止/清空、提供商快捷切换、显式上下文选择器和工具调用卡片。
- 模型服务适配器：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages、Gemini；均支持流式/非流式、工具调用、错误映射和密钥脱敏。
- 多提供商设置页：独立于 MCP 页的 AI 助手页，支持提供商增删改/复制/切换、流式开关、超时/输出/工具轮数配置与 bbolt API Key 管理。
- 多客户端 Token/权限范围和远程访问评估（远程访问必须另行设计 TLS/OAuth 2.1/mTLS）。

## 10. 默认行为摘要

- 安装后 MCP 服务关闭，内置 AI 助手关闭且无预置模型提供商；用户需分别在“设置 → MCP”和“设置 → AI 助手”主动启用。
- 默认监听 `127.0.0.1:8765`，不接受非回环绑定。
- 默认认证为 Bearer Token；匿名需要确认。
- 默认策略为“审批”；只读可不审批，写操作和命令逐次审批；YOLO 需要显式确认。
- 默认不暴露凭据、私钥、主机密钥自动信任、本地 shell、策略修改和数据删除。
- MCP Token 与模型 API Key 只保存在 bbolt `credentials` bucket，不写入普通设置 JSON 或系统钥匙串。
- 模型访问只通过用户配置的 HTTP API；不读取、不调用本机 AI CLI 工具。
- 应用级能力集中在“设置 → MCP”与全局审批；内置 AI 会话助手进入会话工具栏和工具坞，配置集中在“设置 → AI 助手”。
