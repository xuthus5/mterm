# mterm AI / MCP EARS 任务清单

版本：`0.2`  
状态：已完成（全部项均有生产代码与自动化验证）  
日期：`2026-12-21`  
设计依据：[`ai-mcp-design.md`](ai-mcp-design.md)

## 0. 约定

### 0.1 优先级

| 标记 | 含义 |
|---|---|
| P0 | 本轮商用闭环必需 |
| P1 | 重要增强能力 |
| P2 | 后续可选能力 |

### 0.2 状态

- `done`：已有生产代码和验证证据。
- `doing` / `todo`：仅保留给后续新增项；本轮清单无此状态。

### 0.3 第一版硬约束

- MCP 服务默认关闭，默认绑定回环地址 `127.0.0.1`，不直接访问 bbolt/SSH/SFTP。
- 设置导航拆分为“设置 → MCP”和“设置 → AI 助手”；MCP 服务不新增顶部导航或会话工具栏入口。
- 认证支持 Bearer Token 与匿名；匿名仅限回环并要求确认；Token 不进入设置 JSON、日志、审计或 URL。
- MCP Token 与模型 API Key 直接保存在 bbolt `credentials` bucket，不使用系统钥匙串。
- 安全策略支持只读、审批、YOLO；默认审批；YOLO 需显式确认。
- 任何模式都不得暴露凭据/私钥、自动信任主机密钥、修改 AI 安全策略或执行本地 shell。
- 内置 AI 助手只通过用户配置的 HTTP API 访问模型，不读取也不调用本机 AI CLI 工具。

## 1. 配置、设置页与持久化

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-CFG-001 | 0 | P0 | 设置窗口导航顺序必须为“通用、终端、传输、安全、MCP、AI 助手、数据、快捷键、关于”，MCP 页集中提供 MCP 服务、认证、共享安全策略、审计和客户端配置，AI 助手页独立提供内置开关、模型提供商和 API Key，关于页只读展示项目、仓库、版本与构建信息；不得在顶部导航或会话工具栏增加 MCP 服务入口。 | done | `TestAISettingsPageLayoutAndAccessibility`、`TestSettingsWindowUsesMSSHLayoutAndNavigation`、`TestAboutPageLayoutAndAccessibility` |
| AI-CFG-002 | 0 | P0 | 保存设置时，`AISettings` 必须持久化到 `settings/mcp`，`AssistantSettings` 持久化到 `settings/ai-assistant`；默认 `Enabled=false`、`BindHost=127.0.0.1`、`Port=8765`、`AuthMode=bearer`、`PolicyMode=approval`、`ApprovalTimeoutSecs=120`、`AuditEnabled=true`、`AuditRetentionDays=30`、内置助手关闭且无预置提供商，并归一化非法值；旧 `settings/ai` 必须迁移并删除；Token/API Key 不得写入普通设置 JSON。 | done | `TestAISettingsRoundTripAndNormalize`、`TestLegacyAISettingsMigratesToMCPAndAssistantGroups` |
| AI-CFG-003 | 0 | P0 | 当用户启用或停用 MCP 服务时，系统必须校验监听端口并启动/停止本地监听器；端口被占用或地址非回环时必须保持停止状态并在 AI 设置页显示明确错误，不得静默切换端口。 | done | `TestMCPServerStartStopAndPortConflict`、`TestAIServerStatusView` |
| AI-CFG-004 | 0 | P0 | 当用户选择 Bearer Token 或匿名认证时，系统必须保存认证模式；Bearer Token 支持生成、复制、重新生成，轮换后旧 Token 立即失效；匿名模式必须要求确认且仅允许回环地址。 | done | `TestMCPAuthModeAndTokenRotation`、`TestAnonymousRequiresLoopback`、`TestAIHighRiskConfirmations` |
| AI-CFG-005 | 0 | P0 | 当用户切换安全策略或审批超时时，系统必须保存并立即应用到后续 MCP 与内置助手工具调用；从其他模式切换到 YOLO 时必须弹出显式确认，未确认则保持原策略，并在 MCP 设置页和内置助手工具坞持续显示 YOLO 风险提示。 | done | `TestAIPolicyApplyAndYOLOConfirmation`、`TestAIHighRiskConfirmations` |
| AI-CFG-006 | 1 | P1 | 当用户点击复制 MCP 客户端配置时，系统必须生成当前端点、认证方式和当前 Token 的客户端配置片段；Token 只进入用户主动触发的剪贴板操作，不进入日志、审计或设置 JSON。 | done | `TestCopyMCPClientConfigDoesNotLogToken` |
| AI-CFG-007 | 1 | P1 | 当 MCP 页和 AI 助手页展示状态、Token、策略说明、审计摘要和提供商列表时，控件必须使用统一可访问标签；所有列表必须使用统一 helper、固定列宽和 Tooltip，长文本不得覆盖相邻列或越出视口。 | done | `TestAIListLayoutNoOverlap`、`TestAIProviderListNoOverlap`、`TestAISettingsPageLayoutAndAccessibility` |
| AI-CFG-008 | 0 | P0 | 当应用启动且已保存的 AI 设置为 `Enabled=true` 时，系统必须在 UI 和核心服务就绪后自动启动 MCP Server；监听地址/端口变化时重建 listener，认证/策略/审批超时/审计参数可热更新，启动失败时保持停止并显示错误。 | done | `TestMCPAutoStartAndLiveReload` |
| AI-CFG-009 | 0 | P0 | 当启用 Bearer 认证且当前没有 Token 时，系统必须自动生成至少 256 bit 的随机 Token 并直接写入 bbolt `credentials` 的 `mcp#server_token`；不得写入或回退系统钥匙串，Token 不得出现在普通设置 JSON、日志或审计中。 | done | `TestMCPAuthModeAndTokenRotation`、`TestMCPTokenAutoProvisionStoresOnlyInBbolt`、`TestMCPBboltEndToEndPersistenceAndSecurity` |

## 2. MCP 协议、传输与认证

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-MCP-001 | 0 | P0 | 当 MCP 服务启用时，系统必须在 mterm 进程内启动 Streamable HTTP MCP 端点 `http://127.0.0.1:<port>/mcp`，不得启动第二个 bbolt 写入进程，并能在停用或应用退出时取消请求、关闭监听并完成清理。 | done | `TestEmbeddedMCPServerLifecycle`、`TestMCPStopCancelsInFlight` |
| AI-MCP-002 | 0 | P0 | 当 MCP 客户端完成初始化后，系统必须提供 `tools/list`、`tools/call`、`resources/list`、`resources/read`，工具包含 input schema 与 MCP annotations，结果使用统一的结构化成功/错误结构。 | done | `TestMCPClientToolsResourcesAndErrors` |
| AI-MCP-003 | 0 | P0 | 当 HTTP 认证模式为 Bearer 时，每个 MCP HTTP 请求必须携带正确 `Authorization: Bearer`；缺少或错误 Token 必须返回 401；比较必须使用常量时间且 Token 不得出现在 URL、日志或响应中。 | done | `TestMCPBearerAuthentication` |
| AI-MCP-004 | 0 | P0 | 当认证模式为匿名时，系统必须只允许回环地址请求，不要求 Bearer；每次请求仍必须经过策略、审批、硬安全边界和审计，并以 `anonymous` 标记客户端。 | done | `TestMCPAnonymousAuthentication`、`TestAnonymousAudit` |
| AI-MCP-005 | 1 | P1 | 当 MCP 服务处理跨源请求或异常 Host 时，系统必须按本地端点规则校验 Host/Origin 并拒绝未授权来源；并发请求、请求体大小和调用频率必须受上限约束。 | done | `TestMCPOriginRejectionAndRateLimit` |
| AI-MCP-006 | 1 | P2 | 当用户启动 `mterm-mcp` stdio bridge 时，bridge 必须通过受保护的本地 IPC 连接运行中的 mterm，不得打开 `mterm.db` 或自行执行 SSH，并将认证、策略、审批和审计统一保留在 mterm 进程内。 | done | `TestMCPStdioBridge`、`TestMCPStdioBridgeHasNoDatabaseOrSSHImports`、`TestIPCConfigWriteReadAndPermissions` |
| AI-MCP-007 | 0 | P0 | 当 MCP 请求被客户端取消或超时时，系统必须将取消传播到应用服务与远端执行，释放等待审批与网络资源，并返回结构化 `cancelled` 或 `remote_timeout` 错误。 | done | `TestMCPCallCancellation`、`TestMCPRemoteExecTimeoutCancelAndConcurrency`、`TestExecCancellationTerminatesRemoteSession` |
| AI-MCP-008 | 0 | P0 | 当工具结果超过配置上限时，系统必须截断 stdout/stderr 或分页结果并设置 `truncated: true`，不得返回无界输出、无界主机列表或无界历史记录。 | done | `TestMCPOutputAndListLimits` |
| AI-MCP-009 | 0 | P0 | 当 MCP 客户端执行协议生命周期时，系统必须完成协议版本协商、返回 server capabilities/instructions、处理 `notifications/initialized`、`ping`、Streamable HTTP 会话标识、未知方法、畸形 JSON-RPC、超大请求体和不支持版本，并返回符合协议的错误。 | done | `TestMCPProtocolLifecycleAndCompliance`、`TestMCPProtocolRejectsMalformedJSONRPC` |
| AI-MCP-010 | 1 | P1 | 当执行命令或改变状态的工具调用失败、超时或响应丢失时，服务器不得自动重试；客户端重试必须作为新调用重新经过策略与审批，除非命中已存在的严格会话授权。 | done | `TestMCPMutatingCallsAreNotRetried` |

## 3. 只读上下文与运维工具

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-OPS-001 | 0 | P0 | 当 MCP 客户端列出或调用只读工具时，系统必须提供 `list_hosts`、`get_host`、`list_groups`、`list_identities`、`list_sessions`、`get_connection_state`、`list_tunnels`、`search_history`、`list_trusted_hosts`，并标记为 `readOnlyHint`；结果不得包含密码、口令、私钥内容或 Token。 | done | `TestMCPReadOnlyTools`、秘密字段序列化检查 |
| AI-OPS-002 | 0 | P0 | 当 MCP 客户端读取资源 `mterm://hosts`、`mterm://groups`、`mterm://sessions`、`mterm://tunnels`、`mterm://history/recent` 时，系统必须返回只读、脱敏、受数量上限约束的摘要，不包含凭据。 | done | `TestMCPResourcesRead` |
| AI-OPS-003 | 1 | P0 | 当 MCP 客户端调用 `run_remote_command` 时，系统必须通过新的非 PTY SSH 执行端口复用主机配置、凭据解析和 HostKey 校验，返回退出码、stdout、stderr、耗时与截断标记；不得向可见终端注入按键或读取终端缓冲区。 | done | `TestRunRemoteCommandNonPTY` |
| AI-OPS-004 | 1 | P0 | 当 `run_remote_command` 超时、被取消或并发超过上限时，系统必须关闭远端会话、尽量终止远端进程、释放资源并返回结构化错误，不得遗留连接或 goroutine。 | done | `TestMCPRemoteExecTimeoutCancelAndConcurrency`、`TestExecCancellationTerminatesRemoteSession`、`-race` |
| AI-OPS-005 | 1 | P1 | 当 MCP 客户端调用 `list_remote_dir`、`stat_remote_path`、`read_remote_text` 时，系统必须只通过 SFTP 读取、限制文件读取字节数并校验路径安全，结果标记为 `readOnlyHint`。 | done | `TestMCPRemoteReadOnlyTools`、路径穿越测试 |
| AI-OPS-006 | 1 | P1 | 当 MCP 客户端调用 `start_tunnel_profile` 或 `stop_tunnel` 时，系统必须使用现有隧道配置校验和运行服务，返回快照/状态；涉及外部监听暴露时按审批策略和既有安全确认语义处理。 | done | `TestMCPTunnelStartStop` |
| AI-OPS-007 | 2 | P1 | 当后续阶段开放 `write_remote_text`、`delete_remote_path` 或主机/分组管理工具时，系统必须对写入、删除和管理操作标记 `destructiveHint`/风险等级，并继续禁止凭据、私钥、主机密钥自动信任和本地 shell 工具。 | done | `TestMCPDestructiveToolsPolicy`、硬禁止工具清单测试 |
| AI-OPS-008 | 0 | P0 | 当扫描或调用 MCP 工具目录时，系统必须不存在读取/写入主机凭据、读取私钥内容、自动接受未知或变化主机密钥、修改 AI/认证/审计设置、重置数据或执行本地 shell 的工具。 | done | `TestMCPHardDeniedToolsAbsent` |
| AI-OPS-009 | 1 | P1 | 当远端命令需要 TTY 或交互式输入时，系统必须拒绝自动执行并返回可操作提示，引导用户在 mterm 中打开真实终端处理。 | done | `TestMCPInteractiveCommandGuidance` |
| AI-OPS-010 | 1 | P0 | 当远端命令输出超过限制时，系统必须并发读取并排空 stdout/stderr，避免管道阻塞；限制内存中的返回数据，对非 UTF-8 字节采用确定性替换策略并设置截断/编码元数据。 | done | `TestExecDrainsLargeOutputAndTruncates`、`TestExecNonUTF8ReplacementAndWorkDir`、`TestMCPOutputAndListLimits` |
| AI-OPS-011 | 1 | P1 | 当 SFTP 或隧道操作没有可复用终端连接时，系统必须按主机建立独立后台传输/会话池，支持空闲关闭，并在主机删除、服务停止和应用退出时清理，不得强制打开终端标签页。 | done | `TestOpsBackgroundSessionPool`、`TestOpsBackgroundSessionPoolGroupCascade` |

## 4. 策略、审批与 YOLO

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-POL-001 | 0 | P0 | 当工具被调用时，系统必须根据风险等级和当前策略判定结果：只读模式允许 L0/L1、拒绝 L2/L3；审批模式允许 L0/L1、对 L2/L3 请求审批；YOLO 允许所有已暴露工具；未分类工具必须拒绝。 | done | `TestAIPolicyMatrix`、`TestPolicyServiceRejectsUnknownAndHardDeniedTools` |
| AI-POL-002 | 0 | P0 | 当策略为审批且 L2/L3 工具被调用时，系统必须创建带请求 ID 的审批请求并等待 UI 主线程处理；用户选择“本次允许”后仅执行当前参数，拒绝或超时不得执行。 | done | `TestMCPApprovalAllowDenyTimeout` |
| AI-POL-003 | 0 | P0 | 当用户选择“本次运行期间允许同一操作”时，授权必须只对同一客户端、同一工具、同一目标和规范化参数在内存中生效，应用退出或服务重启后失效，不得持久化到 bbolt/设置。 | done | `TestAISessionApprovalScopeAndExpiry` |
| AI-POL-004 | 0 | P0 | 当审批窗口关闭、UI 不可用、审批超时或服务停止时，系统必须按默认拒绝处理，MCP 返回 `approval_denied` 或 `approval_timeout`。 | done | `TestMCPApprovalFailsClosed` |
| AI-POL-005 | 0 | P0 | 当策略为 YOLO 时，系统必须跳过正常工具的审批但继续执行硬安全边界：未知/变化主机密钥 fail-closed，凭据/私钥不可读，AI 认证/策略/审计设置不可由工具修改，本地 shell 不可执行；每次 YOLO 调用必须写入审计并标记策略。 | done | `TestYOLOHardBoundariesAndAudit` |
| AI-POL-006 | 1 | P1 | 当启用匿名或 YOLO，或从匿名切换为 YOLO 时，系统必须要求对应级别的显式确认，并在 AI 设置页及内置 AI 会话坞持续显示风险状态。 | done | `TestAIHighRiskConfirmations`、`TestAIAssistantToolbarAndDock` |
| AI-POL-007 | 1 | P1 | 当多个 MCP 调用同时请求审批时，系统必须维护可追踪的待审批队列，按请求 ID 展示并允许分别拒绝、允许或超时，审批结果不得串用到其他请求。 | done | `TestMCPConcurrentApprovals` |
| AI-POL-008 | 1 | P0 | 当 Token 轮换、认证模式变化、安全策略变化、服务停止或客户端连接断开时，系统必须清空对应的内存会话授权；后续调用必须重新按当前策略处理。 | done | `TestSessionApprovalInvalidation`、`TestMCPSessionDisconnectClearsGrants` |

## 4A. 内置 AI 会话助手与模型服务接入

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-ASSIST-001 | 2 | P0 | 当用户在“设置 → AI 助手”管理模型提供商时，系统必须支持添加、编辑、复制、删除多个提供商并选择当前提供商；提供商配置持久化到 `settings/ai-assistant`，删除提供商必须二次确认并同步清除其 bbolt API Key。 | done | `TestAssistantMultiProviderStorageAndSwitching`、`TestAIAssistantSettingsProviderCRUDAndKeyStorage` |
| AI-ASSIST-002 | 2 | P0 | 当内置助手调用模型服务时，系统必须支持 `openai-chat`、`openai-responses`、`anthropic`、`gemini` 四类协议，每类协议均支持流式与非流式响应、文本增量和工具调用/结果映射，并能正确解析 SSE 与 JSON。 | done | `TestOpenAIChatStreamingAndNonStreaming`、`TestOpenAIResponsesProtocol`、`TestAnthropicProtocol`、`TestGeminiProtocol`、`TestModelAPINonStreamingFallsBackWhenServerReturnsSSE` |
| AI-ASSIST-003 | 2 | P0 | 模型访问必须只通过用户配置的 HTTP API 完成，不读取、不调用任何本机 AI CLI 工具；Base URL 默认只允许 HTTPS 或 loopback HTTP，只有用户为提供商显式开启不安全 HTTP 开关后才允许非 loopback HTTP，且不得放宽 HTTPS 证书校验；HTTP 客户端不得跟随重定向，取消/超时必须传播并释放请求。 | done | `TestAssistantProviderValidationAndCorruptionStatus`、`TestAssistantProviderAllowsExplicitInsecureHTTP`、`TestModelAPIHTTPValidationHonorsProviderOptIn`、`TestAIAssistantSettingsInsecureHTTPToggleAndPersistence` |
| AI-ASSIST-004 | 2 | P0 | 模型 API Key 必须直接写入 bbolt `credentials` bucket（`assistant#provider#<id>#api_key`），不得写入系统钥匙串、普通设置 JSON、日志或审计；设置页只显示已配置/未配置且密钥输入必须为密码字段；保存/清除/删除提供商必须同步更新密钥。 | done | `TestAssistantMultiProviderStorageAndSwitching`、`TestAIAssistantSettingsProviderCRUDAndKeyStorage`、`TestAIAssistantSettingsPageLayoutAndAccessibility` |
| AI-ASSIST-005 | 2 | P0 | 会话工具坞必须提供多轮聊天界面：显示用户/助手/工具消息和提供商标识，支持流式增量显示、非流式显示、`Ctrl/Cmd+Enter` 或按钮发送、停止当前请求并保留部分回复、清空会话以及错误横幅。 | done | `TestAIAssistantChatDockStreamingStopResetAndErrors`、`TestAIAssistantChatKeyboardSend` |
| AI-ASSIST-006 | 2 | P0 | 会话工具坞顶部必须显示当前“提供商 / 模型”并支持快速切换；切换在下一条消息生效，运行中禁用切换且当前回合继续使用开始时捕获的提供商；切换不丢失协议中立的历史消息。 | done | `TestAssistantMultiProviderStorageAndSwitching`、`TestAIAssistantDockToolCallsAndQuickProviderSwitch` |
| AI-ASSIST-007 | 2 | P0 | 模型发起的每次工具调用必须通过 `AIService.ExecuteTool` 执行，复用只读/审批/YOLO 策略、全局审批、硬安全边界和审计；只读策略必须从模型工具目录移除变更工具；审批拒绝不得执行工具并把结构化错误返回模型。 | done | `TestAssistantChatExecutesToolAndStreams`、`TestAssistantUsesGlobalApprovalAndPolicy`、`TestAIAssistantDockToolCallsAndQuickProviderSwitch` |
| AI-ASSIST-008 | 2 | P0 | 终端选区、滚动缓冲区和命令历史默认不得发送给模型；必须由用户显式采集/引用后才进入请求，工具坞必须显示目标主机选择、上下文摘要、隐私提示和复制显式上下文档入口。 | done | `TestAIAssistantContextAndPrivacy`、`TestAIAssistantChatDockStreamingStopResetAndErrors` |
| AI-ASSIST-009 | 2 | P1 | 会话历史必须协议中立并设有上限（单次工具调用、工具轮数、模型历史消息、会话消息和工具结果大小）；跨提供商切换后历史可继续用于新协议；重置会话必须取消运行中请求并清空会话授权。 | done | `TestAssistantStreamingToggleAndToolRoundLimit`、`TestAssistantCancelResetDisableAndErrors`、`TestAssistantPartialStreamPreservedOnStopButNotAfterReset` |
| AI-ASSIST-010 | 2 | P1 | 模型协议适配器必须将 401/403、429、5xx、畸形响应、流式错误和传输错误映射为稳定错误码，并在所有错误信息中脱敏 API Key；模型请求与工具执行必须写入不含密钥的审计记录。 | done | `TestModelAPIHTTPErrorMappingAndRedaction`、`TestAssistantChatExecutesToolAndStreams` |

## 5. 审批 UI 与应用级/会话级界面

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-UI-001 | 0 | P0 | 当 MCP 服务状态变化时，MCP 设置页必须显示已停止、运行中或错误状态、当前端点与最近错误；禁用服务时不得显示为运行中。 | done | `TestAIServerStatusView` |
| AI-UI-002 | 0 | P0 | 当审批请求到达时，系统必须在应用级模态层显示客户端、工具、风险等级、目标主机、完整命令/路径、超时倒计时和“拒绝/本次允许/本次运行期间允许”操作；不得要求用户先打开 AI 设置页。 | done | `TestGlobalAIApprovalDialog` |
| AI-UI-003 | 1 | P1 | 当用户选择匿名、YOLO 或匿名+YOLO 时，系统必须显示明确风险说明并记录确认结果；取消确认不得改变原设置。 | done | `TestAIHighRiskConfirmations` |
| AI-UI-004 | 2 | P0 | 当内置 AI 会话助手启用时，系统必须在会话工具栏“文件管理/隧道”之后提供 AI 入口，并在右侧会话工具坞以独立 AI 标签打开/关闭，不改变终端、文件管理和隧道现有行为。 | done | `TestAIAssistantToolbarAndDock` |
| AI-UI-005 | 2 | P0 | 当内置 AI 会话助手打开时，工具坞必须显示当前标签/窗格/主机上下文、提供商快捷切换器、多轮消息、流式状态、停止/清空和输入框；终端缓冲区、选择文本和命令历史默认不得自动发送，必须由用户显式操作。 | done | `TestAIAssistantContextAndPrivacy`、`TestAIAssistantChatDockStreamingStopResetAndErrors`、`TestAIAssistantChatLayoutAtNarrowWidth` |
| AI-UI-006 | 1 | P1 | 当 AI 设置页展示最近审计记录时，列表必须复用统一 list helper、固定列宽和 Tooltip；长请求、主机名或命令不得覆盖相邻列或越出视口。 | done | `TestAIAuditListLayout`、`TestAIListLayoutNoOverlap` |
| AI-UI-007 | 2 | P1 | 当 AI 工具坞显示模型回复时，必须只跟随“通用 → 应用字体”设置并保持标题、正文、控件与辅助信息的统一层级，不得受“终端 → 终端字体”影响；回复必须按 GitHub 风格 Markdown 实时渲染而非显示源代码，完整回复右上角必须提供复制按钮且始终复制原始 Markdown。 | done | `TestAIAssistantDockTypographyUsesConfiguredFamilyAndUINormalizedSizes`、`TestAIAssistantRendersMarkdownAndCopiesOriginalSource`、`TestAIAssistantStreamingMarkdownRendersAsItArrives` |

## 6. 审计与持久化

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-AUD-001 | 1 | P0 | 当实现 AI 持久化时，系统必须在 bbolt 增加 `audit` bucket 并将 schema 从 2 迁移到 3；迁移必须保留全部旧 bucket 和设置，重复打开幂等。 | done | `TestAISchemaMigrationV2ToV3`、 reopen 测试 |
| AI-AUD-002 | 1 | P0 | 当 MCP 调用、策略判定、审批、执行或认证失败发生时，系统必须写入审计记录，至少包含时间、客户端/认证模式、工具、风险、脱敏参数、目标、策略/审批结果、状态、错误码、耗时和输出大小。 | done | `TestAIAuditCoverage` |
| AI-AUD-003 | 1 | P0 | 当记录审计时，系统必须通过脱敏规则移除密码、口令、Token、私钥和常见秘密赋值；不得记录完整远端 stdout/stderr，且 Token 不得出现在任何审计字段。 | done | `TestAIAuditRedaction`、日志/序列化泄露测试 |
| AI-AUD-004 | 1 | P1 | 当审计记录超过保留天数或配置上限时，系统必须在同一写事务中裁剪旧记录，且读取/裁剪不影响当前 MCP 请求。 | done | `TestAIAuditRetentionAndConcurrency`、`-race` |
| AI-AUD-005 | 1 | P0 | 当审计启用且审计写入失败时，系统必须在执行工具前 fail-closed，不得继续执行操作，并返回结构化 `audit_unavailable` 错误。 | done | `TestAIAuditFailureFailsClosed` |
| AI-AUD-006 | 1 | P1 | 当用户变更 MCP 启用状态、认证模式、Token、策略、YOLO 确认、审批超时或审计设置时，系统必须记录脱敏的配置变更审计，但不得记录 Token 明文。 | done | `TestAISettingsChangeAudit` |

## 7. 性能、并发与端到端验证

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| AI-TEST-001 | 0 | P0 | 当运行单元测试时，系统必须覆盖设置默认/归一化、Token 生成与轮换、匿名/Bearer 认证、策略矩阵、风险等级、脱敏和硬禁止工具清单。 | done | `go test ./internal/domain/... ./internal/application/... -count=1` |
| AI-TEST-002 | 0 | P0 | 当运行 MCP 协议集成测试时，必须使用真实 MCP 客户端完成初始化、工具/资源列表、只读调用、Bearer 401、匿名请求、取消和结构化错误。 | done | `TestMCPClientToolsResourcesAndErrors`、`TestMCPBearerAuthentication`、`TestMCPAnonymousAuthentication`、`TestMCPCallCancellation` |
| AI-TEST-003 | 1 | P0 | 当运行端到端测试时，必须覆盖从 AI 设置启用服务、匿名/Bearer 请求、审批允许/拒绝/超时、YOLO 硬边界、远端命令取消/截断、HostKey 变化失败、审计落库和重启后 Token/配置持久化。 | done | `TestMCPBboltEndToEndPersistenceAndSecurity`、`-race` |
| AI-TEST-004 | 1 | P0 | 当并发请求、服务启停、Token 轮换、审批队列或应用退出同时发生时，系统不得出现数据竞争、goroutine 泄漏、挂起请求或重复执行。 | done | `TestAIConcurrentLifecycle`、`go test -race ./... -count=1` |
| AI-TEST-005 | 1 | P1 | 当 MCP 设置、AI 助手设置、审批、审计和会话助手 UI 变更时，必须补充可访问性、键盘操作和不重叠布局回归测试；涉及视觉预期变化时才更新基线。 | done | `TestAISettingsPageLayoutAndAccessibility`、`TestAIProviderListNoOverlap`、`TestAIAssistantChatKeyboardSend`、`TestAIAssistantChatLayoutAtNarrowWidth`、`TestCaptureLayoutBaselines` |
| AI-TEST-006 | 1 | P0 | 当运行端到端生命周期测试时，必须覆盖启用后重启自动启动、Token 在 bbolt 中自动生成与复用、设置热更新、会话授权失效、后台连接池清理和审计写入失败 fail-closed。 | done | `TestMCPBboltEndToEndPersistenceAndSecurity`、`TestMCPTokenAutoProvisionStoresOnlyInBbolt`、`TestAIConcurrentLifecycle`、`TestOpsBackgroundSessionPool`、`TestAIAuditFailureFailsClosed` |
| AI-TEST-007 | 0 | P0 | 当运行 MCP 协议符合性测试时，必须覆盖 initialize/版本协商/instructions、`notifications/initialized`、`ping`、会话标识、畸形 JSON-RPC、不支持版本、超大请求体和不自动重试。 | done | `TestMCPProtocolLifecycleAndCompliance`、`TestMCPProtocolRejectsMalformedJSONRPC`、`TestMCPMutatingCallsAreNotRetried` |

## 8. 完成定义

- 所有 P0 项有生产代码、自动化测试和本清单验证证据。
- MCP 服务、策略、审批和审计全部经由应用层端口执行，`scripts/check-architecture.sh` 通过。
- 模型服务适配器只依赖 HTTP API，支持四类协议、流式/非流式与工具调用；模型访问不读取或调用任何本机 AI CLI。
- 内置 AI 会话助手复用 MCP 的策略、审批、硬安全边界、运维端口和审计；会话历史仅在内存中，支持多提供商与快速切换。
- MCP Token 与模型 API Key 只写入 bbolt `credentials` bucket，不写入系统钥匙串或普通设置 JSON。
- 默认配置满足：服务关闭、仅回环、Bearer 认证、审批策略、审计开启、无凭据暴露。
- 任何模式下都不能通过 MCP 读取秘密、自动信任主机密钥、修改 AI 安全策略、执行本地 shell 或绕过审批；审计启用时写入失败必须阻止执行。
- `go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...`、`go build ./...` 和跨平台构建矩阵保持通过。

## 9. 验证记录

- 2026-12-21：`go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...`、`go build ./...`、`sh scripts/check-architecture.sh` 全部通过。
- 2026-12-21：`linux|windows|darwin` × `amd64|arm64` 六组合 `CGO_ENABLED=0 go build ./...` 全部通过。
- 2026-12-21：`TestCaptureLayoutBaselines` 更新 `settings-light.png`、`settings-dark.png` 及新增 `about-light.png`、`about-dark.png`，对应设置导航新增“关于”项的预期布局变化；设置页、提供商列表、聊天面板和关于页另有可访问性与不重叠回归测试。
- 关键验证覆盖：真实 MCP 客户端协议握手、Bearer/匿名认证、审批允许/拒绝/超时与并发、YOLO 硬边界、远端命令非 PTY/超时/取消/截断、HostKey fail-closed、SFTP 只读与路径安全、后台连接池清理、bbolt v2→v3 迁移与审计裁剪、MCP Token 与模型 API Key 仅存 bbolt、四协议流式/非流式与工具调用、多提供商切换与聊天 UI、stdio bridge 无数据库/SSH 依赖。
