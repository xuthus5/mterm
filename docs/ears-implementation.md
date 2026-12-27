# mterm EARS 实现清单

版本：`1.0`
状态：实现闭环核验（Linux amd64 可运行、可真实连接；状态以代码路径和测试/构建证据为准）  
范围：Linux 桌面优先，MyGo 原生 UI，无 WebView；真实 SSH + 远端 PTY；MyGo `terminal.View` 负责 VT 解析和绘制。

> 执行版实现规格与逐条工作包见 [`ears-implementation-plan.md`](ears-implementation-plan.md)。

当前状态：分层与 bbolt 存储重写已完成 **38/38**，详见 [`ears-storage-refactor.md`](ears-storage-refactor.md) 与 [`storage-bbolt.md`](storage-bbolt.md)。本文保留产品 EARS 验收基线；未闭环项仍以实施计划第 5 节为准。

---

## 0. 文档约定

### 0.1 优先级

| 标记 | 含义 |
|---|---|
| P0 | 第一版可用产品必需，未完成不得宣称“基本可用” |
| P1 | 第一版之后紧接着做的重要体验与安全能力 |
| P2 | 后续产品增强 |
| P3 | 当前明确不做 |

### 0.2 EARS 句式

- 通用：系统必须……
- 事件驱动：当……时，系统必须……
- 状态驱动：在……状态下，系统必须……
- 异常：如果……，系统必须……
- 可选：如果启用……，系统必须……

### 0.3 现状标记

- `done`：已有实现，且已有代码路径或测试/真实验证。
- `partial`：主路径已存在，但验收条件只满足一部分。
- `todo`：尚未实现。
- `n/a`：当前版本明确不做。

### 0.4 第一版事实基线

- `internal/presentation/app` 使用 `mygo.Window`、MyGo `ui` 和 `terminal.View` 组成原生桌面界面；`cmd/mterm/main.go` 是唯一 composition root。
- SSH 已使用 `golang.org/x/crypto/ssh` 建立真实 TCP + SSH 会话，不再启动本地 `bash` 冒充远端。
- 认证已覆盖密码、OpenSSH 私钥、OpenSSH 用户证书、ssh-agent 和 keyboard-interactive。
- 标签支持原生左右分屏；两个窗格各自持有终端、连接尝试和自动重连状态。
- 终端通过 `terminal.Options.Conn` 接收 SSH 会话；`libghostty-vt` 负责 ANSI/VT 解析和绘制。
- 主机、分组、密钥索引、设置、会话、宏、历史、凭据、窗口状态和隧道配置统一保存在应用数据目录的 `mterm.db`（bbolt，schema version 2）；不再读取、迁移或创建旧 JSON 文件。
- 当前过渡实现：主机密码和私钥口令保存在 bbolt 独立 `credentials` bucket（键为 `hostID#password` / `hostID#passphrase`），同时保留系统钥匙串读取/回填尝试；后续安全阶段迁移到加密存储或系统钥匙串。
- 主机密钥使用应用私有 `known_hosts`，首次连接需确认，指纹变化会阻断连接；校验同时兼容读取 `~/.ssh/known_hosts`，但新增信任始终写入应用私有文件。
- 已真实验证：本机 OpenSSH、私钥登录、主机密钥确认、终端显示和远端 PTY 尺寸同步。

### 0.5 原生库事实

`libghostty-vt` 不是静态链接进 Go 可执行文件。MyGo 的终端插件通过运行时动态库 `libghostty-vt.so` 调用 Ghostty VT；`mygo build` 负责把匹配目标架构的动态库放入应用资源并随包分发。应用启动时调用 `terminal.Load()`，缺失或不兼容时显示启动错误。

---

## 1. 产品边界与架构决策

### 1.1 第一版目标

做一个以终端为中心的原生 Linux SSH 工作台：保存主机和分组，使用密码、私钥或 ssh-agent 建立真实 SSH 会话，在 MyGo 原生终端中交互，支持标签、搜索、复制粘贴、主题、侧栏和可靠的连接关闭/取消。

### 1.2 第一版非目标

- 不引入 WebView、浏览器内核或前端运行时承载主界面。
- 不自研 ANSI/VT 解析器。
- P2 的 SFTP、端口转发和本地 Shell 已有实现；串口当前仅保留内部库，UI 入口暂缓；真实 SFTP subsystem 的验收仍单列。
- 不承诺 Windows/macOS 首发。
- 后续安全阶段不把密码、私钥材料或口令明文写入普通配置文件；当前过渡阶段仅允许 `credentials` bucket 的明文凭据，且不提供导出/备份入口。

### 1.3 已采用的架构决策

| 编号 | 决策 | 当前状态 |
|---|---|---|
| ADR-001 | UI 使用 MyGo `ui`，终端使用 `terminal.View` | 已采用 |
| ADR-002 | SSH 使用 `golang.org/x/crypto/ssh` | 已采用 |
| ADR-003 | SSH 会话实现 `io.ReadWriteCloser + Resize`，直接传给 `terminal.Options.Conn` | 已采用，见 `internal/infrastructure/ssh` |
| ADR-004 | `libghostty-vt.so` 是运行时动态库，随应用分发 | 已采用 |
| ADR-005 | 持久化使用 bbolt 单库 `mterm.db`，按 bucket 与事务组织 | 已采用，见 `internal/infrastructure/store/bbolt` |
| ADR-006 | 秘密优先读系统钥匙串；当前过渡阶段在 bbolt `credentials` bucket 明文保存，后续安全阶段替换 | 过渡实现，见 `CredentialService` 与 `internal/infrastructure/store/bbolt` |
| ADR-007 | 主机密钥 fail-closed，未知主机确认，指纹变化阻断 | 已采用，见 `internal/infrastructure/hostkey` |
| ADR-008 | 每个标签持有独立连接尝试和可取消 context | 已采用，见 `internal/application/connection_manager.go` |
| ADR-009 | 采用 `cmd -> presentation -> application -> domain` 分层，基础设施经端口注入 | 已采用；旧 JSON 存储和根包 UI 已删除 |

### 1.4 当前包结构

```text
cmd/mterm/main.go              # 唯一 composition root：数据库、日志、适配器装配和退出关闭
internal/domain/               # 纯 Go 模型与规则（model/history/macro/security/session/sessionimport/sshconfig/transfer）
internal/application/          # 用例服务与端口（host/group/identity/settings/history/macro/credential/session/sftp/tunnel/import）
internal/infrastructure/       # SSH/SFTP/传输/隧道/主机密钥/钥匙串/本地 Shell/终端/日志/bbolt 适配器
  store/bbolt/                 # 唯一 import go.etcd.io/bbolt 的包
internal/presentation/         # 原生 MyGo UI（app/components/pages/theme/i18n）
internal/platform/pane/        # 窗格 key 工具
```
```

### 1.5 当前核心接口

```go
type Conn struct { /* ... */ }

func Dial(ctx context.Context, o DialOptions) (*Conn, error)
func (c *Conn) Read(p []byte) (int, error)
func (c *Conn) Write(p []byte) (int, error)
func (c *Conn) Resize(cols, rows int) error
func (c *Conn) Close() error
```

`terminal.Options.Conn` 接收该对象。`Resize` 忽略零尺寸和重复尺寸，并调用 SSH `WindowChange`；`Close` 使用 `sync.Once` 幂等关闭 stdin、session、pipe 和底层 SSH client。

### 1.6 当前连接生命周期

```text
idle
  -> connecting
  -> connected
  -> disconnected
  -> failed
```

实现约束：

- 每个标签的 `connectAttempt` 独立保存 `context.Context` 和取消函数。
- 关闭标签、关闭其他标签、关闭窗口时取消对应连接尝试。
- 取消会关闭正在握手的 TCP socket，使 DNS/TCP/SSH 握手可中断。
- 连接成功后如果标签已经关闭，不再把会话挂回 UI，而是立即关闭。
- UI 信号通过 `mygo.RunOnMain` 更新；后台 goroutine 不直接修改 UI。
- 密码、私钥口令和主机密钥确认对话框通过 `dialogGate` 串行化，避免并发弹窗互相覆盖。

---

## 2. P0：第一版可用 SSH 终端

### 2.1 应用壳与布局

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| SHELL-001 | P0 | 系统必须使用 MyGo 原生 `ui` 创建主窗口，终端区域必须使用 `terminal.View`，不得加载 WebView 或浏览器内核。 | done | 代码审查 |
| SHELL-002 | P0 | 当主窗口显示时，全局工具与标签栏必须合并在同一顶部区域；会话级工具必须位于当前终端标签上方并随活动标签切换，不得混入全局标题栏。 | done | `topBar` 只保留全局入口，`terminalWorkspace` 渲染 `sessionToolbar`；`TestSessionToolbarFollowsActiveSession`、`TestGlobalTopbarIconsShareHorizontalCenterline`、`TestSessionToolbarIconsShareHorizontalCenterline`、`TestCaptureLayoutBaselines` |
| SHELL-003 | P0 | 当用户拖动左侧栏分隔条时，侧栏宽度必须在 `200–360 DIP` 内可调，默认 `240 DIP`。 | done | 手工 + 持久化 |
| SHELL-004 | P0 | 当用户收起左侧栏时，工作区必须扩展到剩余宽度，并且仍能通过顶部按钮重新展开。 | done | 手工 |
| SHELL-005 | P0 | 当前版本不得显示右侧辅助栏和底部状态栏；终端画布必须占用工作区剩余空间。 | done | 截图验收 |
| SHELL-006 | P0 | 当用户拖动顶部空白区域时，系统必须移动无边框窗口；双击空白区域必须切换最大化。 | done | `topBar` 空白区使用 `DragWindow`；MyGo `DragWindow` 双击走 `titleBarDoubleClicked` |
| SHELL-007 | P0 | 当窗口或侧栏宽度变化时，终端必须按实际列数和行数布局，不得固定使用 `80×24`。 | done | 远端 `stty size` 实测 `48 74` |
| SHELL-008 | P0 | 当用户切换深色/浅色主题时，应用壳和所有已打开终端必须同步切换。 | done | 手工 + 截图 |
| SHELL-009 | P0 | 当没有打开标签时，系统必须显示可操作的空白状态，不得显示伪终端输出。 | done | 手工 |
| SHELL-010 | P1 | 当应用重启时，系统必须恢复侧栏宽度、折叠状态、主题和导航页；窗口位置仅在可见屏幕内恢复。 | done | bbolt `window_state` bucket + `SetWindowStateStore` + `StateKey: mterm.main`；`TestWindowStatesPersistAllFields` |
| SHELL-011 | P1 | 当用户在“总览 / 会话 / 宏”之间切换时，导航选中态和工作区内容必须一致。 | done | 手工 |
| SHELL-012 | P2 | 当应用被重复启动时，系统必须聚焦已有窗口，不得创建第二个实例。 | done | `RequestSingleInstanceLock` + `OnSecondInstance` 还原/显示/聚焦窗口并处理主机参数 |

### 2.2 主机与分组

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| HOST-001 | P0 | 当用户新建主机时，系统必须接收名称、主机名或 IP、端口、用户名和认证方式，并在保存前校验必填项与端口范围 `1–65535`。 | done | 表单校验 |
| HOST-002 | P0 | 当用户编辑主机时，系统必须保留未修改字段和 `CreatedAt`，不得用默认值覆盖已保存配置。 | done | 代码审查 |
| HOST-003 | P0 | 当用户删除主机时，如果存在打开中的会话或关联资源，系统必须在确认前展示影响范围。 | done | `deleteHostDialog` 统计并展示打开标签数；`closeTab` 同时停止该会话的隧道/SFTP |
| HOST-004 | P0 | 当用户连接主机时，系统必须按主机记录的用户名、端口和认证配置建立真实 SSH 连接，不得回退到本地 shell。 | done | 集成测试 + 真实 OpenSSH |
| HOST-005 | P0 | 系统必须首次初始化即预置 ID 为 `default`、名称为“默认分组”的初始默认分组，并支持创建、重命名、删除、切换默认和主机移动；只有当前被标记为默认的分组不得删除，切换默认后原分组恢复可删除且重启后不得被重新预置；删除非空分组时不得静默丢弃会话，必须选择迁移到默认分组或连同会话一起删除。 | done | `model.DefaultGroupID` / `DefaultGroupName`、bbolt `ensureDefaultGroupTx` 一次性标记、`GroupService.SetDefault` / `RemoveWithDefault` / `RemoveWithDelete`；`TestPreseededDefaultGroupIsAvailableOnFirstLaunch`、`TestGroupDefaultProtectionAndDeletionModes`、`TestDeletedDefaultGroupIsNotResurrectedAfterReopen`、`TestDefaultGroupPersistenceAndCascadeDeletion`、`TestGroupManagementMarksDefaultAndDeletesWithChoice` |
| HOST-006 | P0 | 当用户输入搜索词时，系统必须按主机名、地址、用户名、分组名、环境、项目、备注和标签进行大小写不敏感匹配，并即时更新树。 | done | `tree()` 全文匹配；`TestSessionSearchMatchesAssetFields` |
| HOST-007 | P0 | 紧凑会话树不得显示伪造的连接状态或延迟；真实连接状态必须由会话工作区表达。 | done | 侧栏不渲染状态点与延迟；真实状态来自标签状态 |
| HOST-008 | P0 | 当用户按 Enter 或双击主机时，系统必须打开或聚焦对应标签。 | done | `Tree.OnActivate` 统一调用 `openHost`；单击仅选中，双击/Enter 打开或聚焦标签；`TestSessionSidebarSingleClickSelectsAndDoubleClickOpens`、`TestKeyboardOnlySearchTabsAndNewSession` |
| HOST-009 | P1 | 系统必须支持主机复制、快速连接、标签、环境、项目和备注字段。 | done | 主机表单字段、树右键“复制主机”、`quickConnectDialog`/`config.QuickConnect` 已接入 |
| HOST-010 | P1 | 当用户拖动排序时，系统必须持久化分组和主机顺序。 | done | `Tree.Drag/OnDrop` -> `reorderHost` -> `SortHosts`；`TestGroupMoveAndSorting` |
| HOST-011 | P1 | 当导入 OpenSSH 配置时，系统必须支持 `Host`、`HostName`、`User`、`Port`、`IdentityFile`、`ProxyJump` 的常用子集，并对不支持项给出诊断。 | done | `internal/domain/sshconfig.Parse` 支持六项字段；`importDiagnostics` 展示通配符/Match/Include/无效 Port 诊断；`sshconfig_test.go` |
| HOST-012 | P1 | 当导入存在重复主机时，系统必须允许跳过或覆盖，且确认前不得写入数据。 | done | `importConfigDialog` 预览 + `importOverwrite` 开关；确认后才 `commitImportConfig` 写入 |
| HOST-013 | P1 | 总览会话管理必须采用“会话 / 分组”双页签和统一“创建”菜单；分组页签展示包括空分组在内的分组与会话数，支持设为默认、重命名、删除、点击筛选会话；有未分组会话时必须保留只读虚拟“未分组”行用于筛选；新建会话分组使用下拉框并在未选择时使用默认分组，筛选态预填所选分组。 | done | `session_management.go` 页签/创建菜单/分组表单/筛选面包屑；`TestOverviewCreateMenuCreatesGroupAndRejectsInvalidNames`、`TestGroupTabFiltersSessionsAndPrefillsNewSession`、`TestNewSessionGroupDropdownDefaultsToMarkedGroup`、`TestGroupListKeepsVirtualUngroupedBucket`、`TestGroupTableLongNameDoesNotOverlapActions` |

### 2.3 认证、密钥与敏感信息

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| CRED-001 | P0 | 系统必须支持 ssh-agent、私钥文件和密码三类认证，并允许按主机选择。 | done | SSH 集成测试 |
| CRED-002 | P0 | 当使用私钥认证时，系统必须支持 OpenSSH 私钥和带口令私钥；口令错误必须可重试且不得写入日志。 | done | 私钥集成测试 |
| CRED-003 | P0 | 当使用密码认证时，系统必须记住用户输入的密码，使后续连接和重启后无需重复输入；当前过渡阶段允许本地明文凭据，后续迁移到安全存储。 | partial | bbolt `credentials` bucket + 内存缓存；`TestHostFormSavesAndReloadsPassword`、`TestSessionCredentialUsesPersistedPassword`、`TestPromptedPasswordIsPersistedForPasswordHosts`、`TestCredentialsPersistDeleteAndEmptyValue`；安全存储迁移待后续完成 |
| CRED-004 | P0 | 当密码、私钥口令或认证失败进入日志时，系统必须脱敏。 | done | 代码审查，错误文本不含秘密 |
| CRED-005 | P0 | 当私钥被引用时，系统必须校验文件存在、格式有效和权限是否过宽。 | done | `credential.CheckKey` + 主机表单警告；`TestCheckKeyWarnsOnOpenPermissions`、`TestCheckKeyRejectsMissingAndBad` |
| CRED-006 | P1 | 系统必须支持生成 Ed25519 密钥并展示公钥。 | done | `credential.GenerateEd25519` + `ui_credentials.go`；`TestGenerateEd25519AndCheck`、`TestGenerateRefusesExisting` |
| CRED-012 | P1 | 密钥管理页必须扫描 `~/.ssh` 中的私钥并展示名称、路径、指纹和来源状态。 | done | `credential.ScanDir` + `keyManagementPage`；`TestScanDirFindsPrivateKeysOnly`、`TestKeyManagementScansRegistersAndDeletesSSHKeys` |
| CRED-013 | P1 | 用户必须能在密钥管理页生成新密钥，并删除 `~/.ssh` 中的本机私钥。 | done | 生成写入 `~/.ssh` 后自动刷新；删除仅限扫描目录并二次确认，同时删除 `.pub` 和密钥库记录；交互测试覆盖 |
| CRED-007 | P1 | 当启用 ssh-agent 时，系统必须在认证期间保持 agent socket 可用，连接关闭后释放。 | done | `sshx.Conn.agentConn` 持有 socket，`Close` 关闭；`TestDialAgentForwardingRequested` 覆盖 agent 连接 |
| CRED-008 | P1 | agent forwarding 必须默认关闭，开启时显示风险。 | done | `DefaultSettings.AgentForwarding=false`；设置页风险说明；`sshx.Dial` 仅开启时请求转发，`TestDialAgentForwardingRequested` |
| CRED-009 | P1 | 当服务器只支持 keyboard-interactive 时，系统必须支持单轮/多轮提示并允许取消。 | done | 表单已可选，提示与取消路径已实现 |
| CRED-010 | P2 | 系统必须支持 OpenSSH 用户证书认证，并与私钥正确配对。 | done | `DialOptions.Certificate` + `ssh.NewCertSigner`；显式 `CertPath` 与 `私钥 + -cert.pub` 约定；仅在私钥认证时加载证书；`TestDialCertificate`、`TestDialCertificateRejectsExpiredOrMismatchedCert`、`TestCertificateForFollowsOpenSSHConvention`、`TestCertificateForConnectIgnoresNonKeyAuth`；config `CertificateFile` 导入 |
| CRED-011 | P2 | 系统必须能够通过 ssh-agent 使用 FIDO2/硬件密钥；真实设备验收需在硬件环境完成。 | partial | agent signer 认证路径已由 `TestDialAgentForwardingRequested` 使用真实 unix agent fixture 覆盖；本机无 FIDO2 设备，未宣称硬件验收闭环 |

### 2.4 SSH 连接生命周期

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| CONN-001 | P0 | 当用户打开主机时，系统必须通过真实 TCP + SSH 握手建立连接，不得启动本地 `bash`。 | done | 集成测试 + 真实 OpenSSH |
| CONN-002 | P0 | 系统必须支持 IPv4、IPv6 和域名地址；IPv6 必须使用合法括号格式，默认端口 `22`。 | done | `net.JoinHostPort` + 单测 |
| CONN-003 | P0 | 系统必须为 TCP、握手和认证设置可配置超时；超时或取消后必须进入可诊断失败状态。 | done | 设置 `connectSecs` + 取消测试 |
| CONN-004 | P0 | 当认证成功时，系统必须请求交互式 PTY，终端类型 `xterm-256color`，并上报真实行列。 | done | 集成测试 |
| CONN-005 | P0 | 当终端尺寸变化时，系统必须调用 `WindowChange`，并忽略零尺寸和重复尺寸。 | done | 集成测试 + 真实 `stty size` |
| CONN-006 | P0 | 当远端有输出时，系统必须把 stdout 与 stderr 以不丢数据、不阻塞 UI 的方式送入终端连接。 | done | 合并 writer 集成测试 |
| CONN-007 | P0 | 当用户输入、粘贴或终端编码按键时，系统必须写入 SSH stdin，不得本地解释为本地命令。 | done | 终端写入测试 |
| CONN-008 | P0 | 当远端 shell 退出时，系统必须关闭通道并显示一次明确的断开信息。 | done | `Conn.ExitStatus` + `exitMessage` 显示退出码；`TestExitStatusAfterRemoteShellEnds` |
| CONN-009 | P0 | 当用户关闭标签或窗口时，系统必须幂等关闭 stdin、session、channel 和 TCP，不留下 goroutine。 | done | `sync.Once` + `-race` |
| CONN-010 | P0 | 当多个标签同时连接时，系统必须维护独立会话；关闭一个标签不得影响其他标签。 | done | 每标签独立 map/attempt |
| CONN-011 | P1 | 系统必须支持 keepalive；连续失败达到阈值后才判定断线。 | done | `keepalive(every, fails)` 连续失败计数；`TestKeepaliveClosesAfterConsecutiveFailures`、`TestKeepaliveSuccessResetsConsecutiveFailures` |
| CONN-012 | P1 | 异常断开且开启自动重连时，系统必须按有上限的指数退避重连，并允许取消。 | done | `ConnectionManager.ScheduleReconnect` 指数退避；`internal/domain/session` 上限与取消；`TestReconnectStopsAtLimit`、`TestCancelStopsRetry` |
| CONN-013 | P1 | 手动重连必须复用原标签和终端视图，清理旧通道后再建立新会话。 | done | 失败页“重试”复用标签 |
| CONN-014 | P1 | 系统必须支持可选登录后启动命令，并区分交互 shell 和命令模式。 | done | 有启动命令时 `session.Start`，否则 `session.Shell` |
| CONN-015 | P1 | 使用 `ProxyJump` 时必须建立跳板链路，并明确报告失败阶段。 | done | `TestProxyJumpBuildsRealTwoHopChain` 覆盖两个进程内 SSH 服务端；`TestProxyJumpReportsTargetDialStage` 验证失败阶段 |
| CONN-016 | P0 | 系统必须提供取消连接操作；取消后不得继续后台认证。 | done | 连接页“取消连接”+关闭标签/窗口 |

### 2.5 主机密钥校验

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| HOSTKEY-001 | P0 | 首次遇到未知主机密钥时，系统必须在认证前弹框显示主机信息、算法和 SHA-256 指纹，并要求明确接受/拒绝。 | done | `TestDialUsesPersistentHostKeyStore`、`TestSplitPaneShowsHostKeyConfirmation` |
| HOSTKEY-002 | P0 | 主机密钥与记录不匹配时，系统必须阻断连接并弹框展示已保存指纹与本次指纹；只有用户明确确认后才替换 known_hosts，MCP/AI 严格校验始终拒绝。 | done | `TestDialPromptsAndReplacesChangedHostKey`、`TestDialRejectsChangedHostKeyWithoutTouchingKnownHosts`、`TestChangedHostKeyDialogShowsOldAndNewFingerprints`、`TestYOLOHardBoundariesAndAudit` |
| HOSTKEY-003 | P0 | known_hosts 路径为空或不可用时必须 fail-closed，禁止 `InsecureIgnoreHostKey`。 | done | 负向单测 |
| HOSTKEY-004 | P0 | 接受新密钥后必须写入 OpenSSH 兼容格式，文件权限 `0600`。 | done | 文件断言 |
| HOSTKEY-005 | P0 | 用户拒绝主机密钥时，系统必须关闭连接并在标签中保留可重试失败状态。 | done | 集成截图 + 单测 |
| HOSTKEY-006 | P1 | 多个会话同时请求确认主机密钥时，系统必须按顺序逐条弹框处理，任一请求的确认/取消/关闭只影响对应会话，不得串扰；确认等待时间不得被 TCP 连接超时提前截断。 | done | `TestHostKeyRequestsAreIsolatedPerTab`、`TestHostKeyPromptsAreQueuedAcrossSessions`、`TestChangedHostKeyDialogCancelAndEscape`、`TestDialHostKeyConfirmationOutlivesConnectTimeout` |
| HOSTKEY-007 | P1 | 系统必须提供已信任主机列表，支持查看、删除和变更对比。 | done | `hostkey.List/RemoveHost` + 总览右侧 `trustedHostsPage`（搜索、关联会话/分组、算法、指纹、刷新和确认删除）；`TestListAndRemoveHost`、`TestTrustedHostsPageGroupsMatchesSearchesAndDeletes`、`TestTrustedHostsColumnsUseRightPaneWithoutOverlap`、`TestTrustedHostsLongHostDoesNotOverlapSessionColumn` 及 `trusted-light/dark` 截图基线；指纹变化错误保留旧/新指纹 |

补充：`openKnownHosts` 会容忍新版 OpenSSH 的未知算法行，跳过该行但继续严格校验受支持条目，避免一条未知算法导致所有主机不可用。

### 2.6 终端交互

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| TERM-001 | P0 | 系统必须在窗口创建前调用 `terminal.Load()`；动态库缺失或不兼容时必须显示可诊断错误，不得崩溃。 | done | 窗口创建前 `terminal.Load()`；`TestTerminalLoadRejectsWrongABILibrary` 验证不兼容库明确失败 |
| TERM-002 | P0 | 系统必须把 SSH 会话作为 `terminal.Options.Conn` 传入，由 Ghostty VT 解析并原生绘制。 | done | 集成测试 |
| TERM-003 | P0 | 系统必须支持 ANSI 16 色、256 色、真彩色、光标、滚动缓冲、宽字符和常见终端模式。 | done | 复用 libghostty-vt 能力 |
| TERM-004 | P0 | 当用户输入按键、粘贴或使用输入法时，系统必须按终端模式编码并写入远端，不得吞掉 Ctrl/Alt/Meta。 | done | `TestKeyboardCtrlAltAndPasteAreWritten`、`TestTerminalIMECommitWritesText` 验证 Ctrl/Alt、粘贴和 IME 输入写入远端 |
| TERM-005 | P0 | 复制选区或粘贴时，系统必须使用终端剪贴板通道，并遵守 bracketed paste 和程序剪贴板策略。 | done | `terminal.Selection()` + `ui.Clipboard` 复制、`Paste()` 粘贴；`copyTerminalSelection`/`pasteIntoTerminal` 已接入工具栏和快捷键 |
| TERM-006 | P0 | 系统必须提供复制、粘贴、清屏、搜索的可见入口和快捷键。 | done | 顶部按钮和 `ui_shortcuts.go` 覆盖复制/粘贴/清屏/搜索；更多操作菜单同入口 |
| TERM-007 | P0 | 窗口或侧栏变化时，终端必须重新计算行列并同步 SSH，不得出现本地换行和远端 PTY 不一致。 | done | 真实远端 `stty size` |
| TERM-008 | P0 | 标签切到后台时必须保留终端状态和滚动缓冲，切回不得重建终端。 | done | 终端对象按标签保存 |
| TERM-009 | P1 | 系统必须支持终端搜索：文本、下一个/上一个、高亮、关闭并恢复输入焦点。 | done | `runSearch/searchNext/searchPrevious/closeSearch`；`closeSearch` 调用 `t.Focus()` |
| TERM-010 | P1 | 终端输出链接必须可点击，外部 URL 限制 `http`/`https` 并请求确认。 | done | `security.HTTPURL` + `requestLink` + `linkDialog`；`TestOpenLinkRejectsUnsafeSchemes` |
| TERM-011 | P1 | 系统必须支持字体族、字号、光标、闪烁、滚动回看和主题设置，并在新终端生效。 | done | `terminalx.Options` 映射全部字段；设置页可编辑；`TestOptionsMapping` |
| TERM-012 | P1 | 程序通过 OSC 设置标题时，系统必须保持会话标签使用会话名称，不得被远端标题覆盖；手动重命名优先。 | done | `terminalTitleChanged` 忽略远端标题、`ManualTitle` 保留手动名称；`TestTerminalProgramTitleDoesNotReplaceSessionTitle`、`TestSanitizeTerminalTitle` |
| TERM-013 | P1 | 系统必须支持选择即复制（默认开启）、可配置鼠标右键行为（默认展示菜单，可选右键即粘贴）和可配置内边距，且不破坏程序鼠标模式。 | done | `CopyOnSelect`、`RightClickAction` 与 Padding 已接入终端设置页并实时应用到已有终端；`TestOptionsMapSafeDefaults`、`TestTerminalSetRightClickPasteAppliesLive`、`TestSettingsTerminalMouseAndCopyOnSelect`；`TestTerminalRightClickReachesTrackingProgram` 验证程序鼠标模式的 SGR 序列 |
| TERM-014 | P1 | 终端设置必须提供本地终端选择：应用必须按当前操作系统主动探测可用 shell（Unix 的 `$SHELL`、`PATH`、`/etc/shells`、bash/zsh/fish 等，Windows 的 PowerShell、Windows PowerShell、cmd、Git Bash），支持手动填写可执行文件路径；本地终端标签必须使用该配置，留空使用系统默认。 | done | `TestDetectUnixProbesEnvironmentPathAndShells`、`TestDetectWindowsFindsPowerShellCmdAndGitBash`、`TestLocalShellSettingsDetectionAndSelection`、`TestLocalShellSettingsManualPathAndValidation`、`TestConnectionManagerConnectedTerminalAndLocalShell` |
| TERM-014 | P1 | 滚动缓冲达到上限时必须淘汰最旧内容，不得无限增长。 | done | `Settings.Scrollback` 已传入终端 |

### 2.7 标签与会话

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| TAB-001 | P0 | 打开主机时必须创建或聚焦标签，标题默认使用会话名称；同一会话的多个终端必须按打开顺序显示为 `名称`、`名称 #2`、`名称 #3`，关闭标签或重命名会话后必须重新计算自动标题，手动重命名优先。 | done | `sessionTitleWithOrdinal`、`normalizeSessionTitles`、`refreshSessionTitles`；`TestDuplicateSessionTabsUseNumberedSessionNames`、`TestLocalShellTabsUseNumberedSessionNames`、`TestRestoredTitlesUseSessionNamesAndPreserveManualNames`、`TestSessionTitlePersistenceIsCoalesced` |
| TAB-002 | P0 | 单击标签时必须切换终端，不得销毁其他标签会话。 | done | 手工 |
| TAB-003 | P0 | 标签溢出时必须提供横向滚动、左右按钮和全部标签菜单。 | done | 截图 + 手工 |
| TAB-004 | P0 | 关闭标签时必须关闭对应会话，并按相邻规则选择活动标签。 | done | 代码审查 |
| TAB-005 | P0 | 点击“新建”时必须打开主机选择或新建流程，不得连接固定主机。 | done | 新建表单 |
| TAB-006 | P0 | 标签右键菜单必须支持复制终端、重命名、关闭、关闭其他、关闭全部；危险操作需确认。 | done | `duplicateTab`、`beginRename/submitRename`、`closeAllDialog` 已接入；关闭全部走确认 |
| TAB-007 | P1 | 系统必须支持 `Ctrl+Tab`、`Ctrl+Shift+Tab`、`Ctrl+1..9` 标签快捷键。 | done | `ui_shortcuts.go` 注册切换和数字定位，越界安全 |
| TAB-008 | P1 | 应用重启后必须恢复标签列表和活动标签；正常退出时不自动重连，异常退出时必须自动重连上次仍处于活动状态的会话。 | done | `session-running` 标记区分正常/异常退出；`persistSessions` 保存 `Active`，`resumeRecoveredSessions` 在终端加载后重连；`TestSessionRunMarkerLifecycle`、`TestPersistSessionsTracksActiveConnections`、`TestResumeRecoveredSessionsStartsConnectionAttempt` |
| TAB-009 | P2 | 标签内部必须支持分屏和窗格独立重连。 | done | 每窗格独立 key、`terminal.Terminal`、连接、attempt、重试状态；`ui.SplitPercent` 原生分屏；`internal/platform/pane/pane_test.go`、`split_ui_test.go` 覆盖创建/渲染/关闭/独立状态；`internal/infrastructure/ssh/parallel_test.go` 覆盖两个 shell 独立结束 |

### 2.8 设置与持久化

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| SET-001 | P0 | 系统必须持久化主题、侧栏宽度、字体、字号、滚动回看、光标、keepalive、重连和连接超时。 | done | `model.Settings` + `settingsDialog` + `saveSettingsForm` 覆盖全部字段 |
| SET-002 | P0 | 设置值非法时必须使用安全默认值，不得导致启动失败。 | done | `normalizeSettings` + 启动警告；`TestNormalizeSettingsWarnings` |
| SET-003 | P0 | 系统必须使用应用数据目录保存配置和 known_hosts；目录 `0700`，敏感文件 `0600`。 | done | 存储单测 |
| SET-004 | P0 | schema 版本不兼容时必须拒绝破坏性覆盖且不得修改数据库。 | done | bbolt 未来版本返回 `ErrFutureSchema` 且文件字节不变；`TestFutureSchemaRejectedWithoutModification`、`TestInvalidSchemaVersionRejectedWithoutModification` |
| SET-005 | P1 | 系统必须支持设置重置和数据目录查看，且数据页只保留数据目录、密钥管理与恢复默认。 | done | `settingsDataPage` 三项入口；`TestSettingsDataPageOnlyKeepsDataKeyAndReset`、`TestSettingsWindowLifecycle`；导出/备份入口已移除 |
| SET-006 | P1 | 系统必须提供快捷键自定义与冲突检测。 | done | `TestShortcutRecorderUpdatesSettingAndPersists`、`TestSaveSettingsRejectsDuplicateShortcutAndFallsBack`、`TestSettingsJSONCarriesShortcutOverrides` |
| SET-007 | P1 | 用户必须可以在通用设置中选择关闭主窗口时直接退出应用或最小化到托盘；托盘菜单必须支持显示主窗口与退出应用；托盘不可用时必须回退为正常退出而不是隐藏窗口。 | done | `TestSettingsGeneralCloseBehavior`、`TestCloseToTrayInterceptsAndTrayMenuQuits`、`TestCloseToTrayFallsBackWhenTrayUnavailable`、`TestCloseBehaviorDirectAndQuittingDoNotIntercept` |

---

## 3. P1：资产管理、可恢复性与操作效率

### 3.1 主机资产增强

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| ASSET-001 | P1 | 主机必须提供标签、环境、项目、备注和最后连接时间字段。 | done | `model.Host` 字段齐全；主机表单和列表已接入 |
| ASSET-002 | P1 | 环境、项目、备注和标签必须作为主机字段参与会话树全文搜索；侧栏不得再显示独立的下拉筛选控件。 | done | `tree()` 全文匹配；紧凑侧栏测试与 `TestSearch1000HostsP95Under50ms` |
| ASSET-003 | P1 | 系统必须支持单主机编辑、移动分组和删除。 | done | 主机表单、分组对话框及删除确认；`PutHost`、`RemoveHost` |
| ASSET-004 | P1 | 删除非空分组时必须选择迁移到默认分组，或明确连同分组的会话一起删除。 | done | `deleteGroupDialog` 处理方式选择；`GroupService.RemoveWithDefault` / `RemoveWithDelete`；`TestGroupManagementMarksDefaultAndDeletesWithChoice` |
> 说明：资产导出、导出含密钥、配置备份与恢复相关 EARS 已在 bbolt 重构中明确移除，不再作为产品能力保留。

### 3.2 总览与会话管理

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| OVERVIEW-001 | P1 | 总览默认会话页面必须仅展示会话管理相关内容，不得渲染顶部统计卡片、最近连接区或底部快捷入口。 | done | `overviewPage()` 仅组合标题、管理操作和会话列表；`TestOverviewSessionPageOnlyShowsSessionManagement` |
| OVERVIEW-002 | P1 | 会话管理列表必须提供连接、编辑、复制和删除操作，并在连接状态变化时实时刷新状态标记。 | done | `sessionManagementList()`、`openManagedHost()`、`duplicateHost()`；`TestSessionManagementRowsOpenEditAndDuplicateHosts` |
| OVERVIEW-003 | P1 | 会话管理必须提供 CSV 导入入口；导入对话框必须支持 MSSH、PuTTY、SecureCRT、MobaXterm、mterm 和自定义 CSV，自动识别 Provider 并给出可编辑字段映射与默认值。 | done | `openSessionCSVImport()`、`sessionCSVImportDialog()`、`sessionimport.DetectProvider()`、`BuildMapping()`；`TestSessionCSVImportDialogMapsAndImportsHost`、`TestDetectProvider`、`TestBuildMappingProviders` |
| OVERVIEW-004 | P1 | 导入前必须展示最多 20 行预览和总行数，并对密码、口令、私钥及 identity file 等敏感列遮罩；确认前不得写入会话数据。 | done | `PreviewCSV()`、`sessionCSVImportDialog()`；`TestPreviewLimitsRowsAndMasksSensitiveColumns`、`TestSessionCSVImportDialogMapsAndImportsHost` |
| OVERVIEW-005 | P1 | CSV 导入必须拒绝超过 10 MiB 或 10,000 行的文件，校验必填字段和逐行字段；无效行必须独立报告且不得阻断其他有效行。 | done | `internal/domain/sessionimport` 大小/行数限制、`ValidateMapping()`、`ParseFile()`；`TestPreviewRejectsInvalidAndOversizedCSV`、`TestMissingRequired`、`TestParseFileIsolatesInvalidRows` |
| OVERVIEW-006 | P1 | 导入重复会话时必须支持跳过或覆盖策略；覆盖时保留原会话的 ID、创建时间、最后连接时间、排序、证书、启动命令和 agent forwarding 设置。 | done | `applySessionCSVImport()`、`TestApplySessionCSVImportDuplicatePolicies` |
| OVERVIEW-007 | P1 | 导入的密码必须保存到当前凭据存储（过渡阶段为本地 `credentials`，后续迁移到安全存储）；私钥认证必须按公钥、密钥名称或路径解析现有密钥，歧义或缺失时拒绝该行。 | partial | `setSecret()`/本地凭据/钥匙串回退、`resolveSessionCSVKey()`；`TestSessionCSVImportDialogMapsAndImportsHost`、`TestResolveSessionCSVKeyUsesPublicKeyNameAndRejectsAmbiguity`、`TestParseFileMapsFieldsAndPreservesPasswordWhitespace`；安全存储迁移待后续完成 |

### 3.3 会话导入解析

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| IMPORT-001 | P1 | 当 CSV 使用 UTF-8 BOM、不同大小写或归一化后的表头别名时，系统必须正确识别表头和重复映射，并拒绝未知目标字段。 | done | `NormalizeHeader()`、别名表、`ValidateMapping()`；`TestNormalizeHeaderAndBOM`、`TestValidateMappingRejectsUnknownValues` |
| IMPORT-002 | P1 | 当分组路径或标签使用 JSON 数组或分隔符形式时，系统必须将其规范化为分组和标签，同时保留列表中的空项用于合法性校验。 | done | `ParseFile()`、`ensureSessionCSVGroup()`；`TestParseFileAcceptsDelimitedListsAndDefaults`、`TestSessionCSVImportDialogMapsAndImportsHost` |
| IMPORT-003 | P1 | 导入完成时必须展示逐行结果及导入、更新、跳过、失败汇总；本地凭据保存失败时必须给出提示。 | partial | `applySessionCSVImport()`、`sessionCSVImportSummary()`；`TestSessionCSVImportDialogMapsAndImportsHost`；当前密码默认保存到本地 `credentials`，安全存储迁移待后续完成 |

### 3.3 命令历史与宏

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| HIST-001 | P1 | 启用命令历史后，系统必须记录 SSH Bash 会话最终执行的完整命令行、主机、时间和来源；Tab 补全、行编辑和历史召回后的内容必须准确，注释行、未执行输入和敏感命令不得记录。 | done | SSH 会话按随机令牌注入临时 Bash PS0/Readline 集成，经私有 OSC 6973 回传并解码；`TestOpenSSHEndToEndShellResizeAndClose`、`TestCommandCaptureReadsAuthenticatedBashReports`、`TestBashBootstrapSyntaxAndToken`、`TestHistoryServiceDeduplicatesTrimsAndQueues` |
| HIST-002 | P1 | 系统必须支持按主机和前缀搜索历史；同一主机执行相同命令时必须移到最前而不新增重复项；历史上限必须可配置，默认 1000、范围 1–10000；历史必须集成到当前会话的右侧工具坞。 | done | `HistoryService` 有界异步队列；bbolt 在同一写事务内按 `hostId + command` 去重、追加和按配置上限裁剪，索引首次按需加载；`historyPanel` 作为会话工具坞标签并通过搜索/刷新/发送操作使用；`TestHistoryDeduplicatesByHostAndMovesToNewest`、`TestHistoryCustomLimitAndLegacyDuplicateSearch`、`TestSettingsHistoryLimitPersistsAndTrims`、`TestHistoryLongCommandStaysWithinRow`、`TestHistoryDockTogglesAndSendsCommand` |
| MACRO-001 | P1 | 系统必须支持宏的创建、编辑、删除，字段包含名称、命令、快捷键和作用范围。 | done | `macro.Manager` CRUD + `macro_ui.go`；`TestMacroValidationConflictsAndDanger`；存储持久化 |
| MACRO-002 | P1 | 在宏侧栏点击宏条目时，系统必须把展开后的命令写入当前终端，不得伪造执行成功；宏模式右侧必须继续显示终端会话，不得展示独立宏列表或批量执行页面。 | done | `sidebar()` 保留宏列表；`workspace()` 在宏模式显示 `terminalWorkspace()`；`TestMacroModeKeepsTerminalWorkspaceWithoutBatchPage` |
| MACRO-003 | P1 | 宏匹配高危命令时必须在执行前确认。 | done | `macro.Dangerous` + `confirmMacroRun`；`TestMacroValidationConflictsAndDanger` |
| MACRO-004 | P1 | 重复快捷键必须提示冲突并阻止保存。 | done | `Manager.Put` 同作用域快捷键冲突；`TestMacroValidationConflictsAndDanger` |
| MACRO-005 | P1 | 当焦点位于会话终端时，宏快捷键必须在终端 keybind 和远端程序之前执行；非终端页面不触发宏快捷键。 | done | 终端 `OnKey` 优先路由 `handleMacroTerminalKey`；`TestMacroShortcutRunsInTerminalBeforeTerminalInput`、`TestMacroShortcutBindingRefreshesAfterSaveAndUpdate`、`TestNativePortForwardsOnKeyToTerminalOptions` |

### 3.4 日志与可观测性

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| LOG-001 | P1 | 关键连接失败日志必须包含稳定主机 ID、会话 ID、阶段和错误类别，且不含秘密。 | done | `event=connect.fail host_id=... session_id=... stage=dial category=...`；`TestErrorCategory` |

### 3.5 断线恢复与资源治理

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| RECOV-001 | P1 | 短暂断网时必须保留标签和终端缓冲，重连成功后恢复输入焦点。 | done | `terminalEnded` 在自动重连期间保留终端快照；`TestTransientDisconnectKeepsTerminalBufferDuringReconnect`、`TestRestoreSessionsKeepsTabsAndFocusAfterRestart` 验证缓冲、标签、焦点和重试入口 |
| RECOV-002 | P1 | 自动重连达到上限时必须停止并显示“手动重连”，不得无限循环。 | done | `scheduleReconnect` 上限后设置手动重连提示；`TestReconnectStopsAtLimit`、`TestCancelStopsRetry` |
| RECOV-003 | P1 | 连接失败、标签关闭或应用退出时必须释放 SSH client、channel、PTY 和定时器。 | done | `Close` 路径 + `-race` |
| RECOV-004 | P1 | 应用关闭时必须停止接受新连接、取消拨号、关闭会话并幂等退出。 | done | `OnClosed` 全局清理 |
| RECOV-005 | P1 | 大量标签时必须设置资源上限或降级策略，不得耗尽文件描述符。 | done | `maxOpenTabs=64`；`TestMaxOpenTabsRejectsSixtyFifth`、`TestSixtyFourSessionObjectsDoNotLeakGoroutines` 验证上限、FD 和 goroutine 不增长 |

---

## 4. P2：文件、隧道与高级工作流

### 4.1 SFTP 文件管理

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| SFTP-001 | P2 | 打开文件面板时必须基于同一 SSH 连接建立 SFTP 子系统。 | done | `sftpx.New(conn.Client())` 复用当前 SSH client；`TestSFTPSubsystemListsUploadsAndDownloads` 使用进程内 SSH + SFTP subsystem 验证打开、列目录、上传和下载 |
| SFTP-002 | P2 | 支持目录导航、面包屑、隐藏文件开关、刷新和排序。 | done | 路径输入/上级/刷新/隐藏文件/排序已完成；`TestRemoteBreadcrumbs`、`TestFilterAndSortRemoteEntries`、`TestSFTPPanelRendersBreadcrumbsAndRows` |
| SFTP-003 | P2 | 上传/下载必须显示进度，并支持取消和重试。 | done | `sftpProgress`/取消/重试 UI；`TestDownloadRetriesThenSucceeds`、`TestManualRetryAfterFailure`、`TestCancelDuringTransferCleansTemporaryFile` |
| SFTP-004 | P2 | 下载中断时不得破坏原目标文件，必须临时文件 + 原子替换。 | done | `TestDownloadUsesTemporaryFileAndAtomicallyReplacesTarget`、`TestDownloadFailureKeepsExistingTargetAndCleansTemporaryFile` |
| SFTP-005 | P2 | 支持新建、重命名、删除；删除确认，不自动跟随符号链接。 | done | `TestDeleteRequiresConfirmationAndDoesNotFollowSymlink`、`TestMkdirAndRenameValidatePaths`、`TestUploadUsesRemoteTemporaryAndRejectsSymlink` |
| SFTP-006 | P2 | 本地路径必须规范化，避免远端文件名造成路径穿越。 | done | `TestLocalPathRejectsTraversalAndControlCharacters`；`security.LocalPath` |
| SFTP-007 | P2 | 传输中断时必须标记失败/可恢复并清理临时资源。 | done | 任务状态 `failed/canceled/retryable`；`TestCancelDuringTransferCleansTemporaryFile`、`TestConcurrentTransfersHaveIndependentState` |
| SFTP-008 | P2 | 每个会话分屏必须独立持有右侧文件面板；面板随活动分屏切换，关闭面板时释放 SFTP 连接与传输。 | done | `filePanels` 按 pane key 隔离；`TestFilePanelFollowsActiveTabAndPane`、`TestFilePanelCloseAndHideLifecycle` |
| SFTP-009 | P2 | 文件面板必须提供紧凑停靠布局、固定列、窄宽度横向滚动、面包屑、多选、隐藏文件、排序与更多操作菜单；表头与数据列必须对齐且不得重叠。 | done | 280px 窄布局隐藏标题和标签文案且不溢出；文件列表在面板小于 560px 时保持固定列宽并用 `ScrollBoth` 横向滚动查看完整列；`TestFilePanelRendersDockedControlsAndRows`、`TestFilePanelNarrowHeaderHidesLabelsWithoutOverflow`、`TestFilePanelListScrollsHorizontallyWithoutOverlap` |
| SFTP-010 | P2 | 支持多文件/文件夹上传、拖拽上传、递归下载、自定义下载目录、冲突确认与符号链接拒绝。 | done | `uploadFolderDialog`、`downloadNamesToDialog`、递归计划；`TestFilePanelRecursiveUploadAndDownloadPlans`、`TestFilePanelChmodAndDragDropIsolation` |
| SFTP-011 | P2 | 传输队列必须显示进度、速度与 ETA，并支持取消、重试、移除、清空和完成后定位下载文件。 | done | `transferMetrics`/`formatTransferMetrics`；`TestTransferMetrics`、`TestDownloadRetriesThenSucceeds`、`TestManualRetryAfterFailure` |
| SFTP-012 | P2 | 文件面板在启用跟随时必须自动同步终端通过 OSC 7 报告的当前目录；不合法路径不得改变面板目录。 | done | 上游 terminal 暴露 `OnDirChange`；`TestTerminalOSC7ReportsWorkingDirectory`、`TestNormalizeTerminalDirectory`、`TestFilePanelFollowsTerminalDirectory` |
| SFTP-013 | P2 | 文件传输不得设置固定总时长超时；仅在连续无实际字节进展达到配置阈值时中止，阈值设为 0 时必须关闭无进展检测；超时或取消必须中止阻塞中的远端请求并保留可恢复状态。 | done | `Options.NoProgressTimeout`/`armProgressWatchdog`；`TestNoProgressWatchdogDisabledKeepsTransferAlive`、`TestNoProgressAbortsBlockedRemoteOpen`、`TestFileTransferDisabledStallWatchdogKeepsTransferAlive` |
| SFTP-014 | P2 | 单文件必须在受控并发窗口内使用 SFTP 读写流水线；整个应用必须共享全局在途请求与内存预算上限，并限制同时运行的文件数；底层库不得绕过预算隐藏拆包并发。 | done | `pipelineRead`/`pipelineWrite`、`adaptiveGate`、`Limiter`、`scheduleFileTransfers`、`sftp.UseConcurrentReads/Writes(false)`；`TestPipelineDownloadUsesBoundedConcurrentReads`、`TestGlobalLimiterBoundsRequestsAcrossTasks`、`TestSFTPSequentialOperationsDoNotFanOutHiddenRequests`、`TestFileTransferSchedulerLimitsConcurrentFiles` |
| SFTP-015 | P2 | 上传和下载中断后必须保留已确认的连续前缀并支持续传；下载使用本地临时文件原子替换，上传使用远端临时文件提交；重试前必须校验源签名与临时文件安全性；临时文件保留策略必须支持立即删除、按天清理和永久保留。 | done | `download`/`upload` 临时文件与签名校验、`cleanupStaleLocalTemps`/`cleanupStaleRemoteTemps`；`TestPipelineDownloadResumePreservesContiguousPrefix`、`TestUploadResumeTruncatesUnsafeTailAndContinues`、`TestCanceledUploadPreservesResumeStateWithoutRemoteStat`、`TestStaleTemporaryCleanupSkipsFreshAndSymlinks` |
| SFTP-016 | P2 | 持久化策略必须支持性能优先（对齐 scp/sftp，跳过同步）和严格持久化（提交前同步文件）；服务端不支持同步时严格模式必须给出可诊断提示而不得误报失败。 | done | `PersistenceMode`、下载 `tmp.Sync`、上传 `dst.Sync` 与能力提示；`TestStrictPersistenceSyncsUploadedFile`、`TestStrictPersistenceReportsMissingSyncCapability`、设置页持久化选项测试 |
| SFTP-017 | P2 | 兼容模式必须支持自动回退和强制兼容；自动模式在协议/服务端能力错误时回退到 32 KiB 顺序传输并重建子系统，强制模式始终关闭流水线；单任务回退状态必须在后续重试中保持。 | done | `canCompatibilityFallback`、`ForceCompatible`、`applyCompatibilityMode`；`TestCompatibilityFallbackPersistsAcrossRetries`、`TestLazyTaskRemoteForceCompatibleRebuildsAt32KiB`、`TestTransferSettingsSaveNormalizesLimitsAndCompatibility` |
| SFTP-018 | P2 | 传输连接必须支持复用会话连接和独立传输连接；独立模式每个传输计划最多建立一个 SSH 连接供多任务复用，并处理并发拨号取消、连接失效重建和计划释放。 | done | `transferRemotePool`、`lazyTaskRemote`；`TestTransferRemotePoolDedicatedDialOnceAndPlanRelease`、`TestTransferRemotePoolCancelsDialOnlyWhenLastWaiterLeaves`、`TestLazyTaskRemoteInvalidatesDedicatedTransportOnConnectionLoss` |
| SFTP-019 | P2 | 设置窗口必须提供“文件传输”页面，完整配置无进展超时、重试、续传、临时文件保留、持久化、文件/请求并发、内存预算、连接方式、包大小、本地缓冲和兼容模式；保存时必须规范化并持久化，支持草稿重置，运行中任务继续使用创建时的配置快照。 | done | `model.TransferSettings`、`store.normalizeSettings`、`settingsTransferPage`/`saveSettingsForm`；`TestSettingsTransferPageRendersAllConfigurableFields`、`TestTransferSettingsFormLoadsSavesAllFields`、`TestStorePersistsAllTransferSettingsAndDisabledStall`、`TestTransferSettingsResetRestoresDefaultsInDraft` |

### 4.2 端口转发

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| TUNNEL-001 | P2 | 支持本地、远程和 SOCKS5 动态转发。 | done | `internal/infrastructure/tunnel` 实现 Local/Remote/SOCKS5；`TestLocalForwardLifecycleAndIdempotentStop`、`TestRemoteForwardAndManagerClose`、`TestSOCKS5Connect` |
| TUNNEL-002 | P2 | 监听地址非 loopback 时必须警告并显式确认。 | done | `Config.Validate` 返回 `Warning`，`Start` 要求 `ConfirmExposed`；`TestExposedListenerRequiresConfirmation` |
| TUNNEL-003 | P2 | 关联会话关闭或应用退出时必须停止监听并关闭转发连接。 | done | `closeTab`/退出路径停止 tunnel manager；`TestStopClosesActiveForwardConnections`、`TestContextCancellationStopsTunnel` |
| TUNNEL-004 | P2 | 必须校验端口、目标地址和监听地址。 | done | `TestConfigValidate`、`TestStartFailureIsVisibleAndStopIsIdempotent` |
| TUNNEL-005 | P2 | 必须展示隧道状态、错误和幂等停止操作。 | done | 总览“隧道配置”页与会话右侧端口转发页签均以带列头的列表展示运行中隧道、已保存配置和错误状态，行内提供显式“停止”及“全部停止”；`TestManagerRejectsRunnerAndClosed`、`TestStartFailureIsVisibleAndStopIsIdempotent`、`TestTunnelConfigPageListsRunningTunnelsAndStopsThem`、`TestTunnelSessionStartsStopsAndConfirmsExposedProfiles` |
| TUNNEL-006 | P2 | 总览必须提供隧道配置管理页，以左侧列表和右侧编辑面板完成新建、编辑、复制、删除与搜索；配置持久化到 bbolt `tunnels` bucket，窄窗口改为上下布局且列表不得重叠。 | done | `tunnelConfigPage` + `TunnelProfileService` + bbolt `tunnels`；`TestTunnelProfileServiceCRUDAndValidation`、`TestTunnelConfigNavigationAndCRUD`、`TestTunnelConfigListAvoidsOverlapAndStacksWhenNarrow` |
| TUNNEL-007 | P2 | 会话页的文件管理与端口转发必须共享右侧 dock 页签；运行中的转发按窗格会话隔离并绑定当前 SSH transport，传输断开或重建时必须关闭旧监听并刷新状态，首版本不随连接自动启动。 | done | `sessionDockMode`/`tunnelDockOpen`、`ConnectionManager` 按连接缓存稳定 transport 身份、`tunnel.Adapter` 缓存包装对象、`TunnelService` transport 校验；`TestTunnelServicePerTunnelStopAndTransportInvalidation`、`TestTunnelSessionDockSharesRightPaneWithFiles`、`TestTunnelDockClearsSnapshotsAndDisablesStartAfterDisconnect` |
| TUNNEL-008 | P2 | 删除主机前必须提示将删除的隧道配置数量，确认后在同一存储事务中级联删除该主机隧道配置。 | done | `deleteHostDialog` 响应式提示 + bbolt `RemoveHost`/`RemoveHosts` 级联；`TestTunnelProfilesCRUDOrderAndHostCleanup`、`TestTunnelDeleteHostConfirmationIncludesAndCascadesProfiles` |
| TUNNEL-009 | P2 | 同一会话内重复启动相同配置或占用相同监听地址必须失败并保留已运行隧道；刷新快照不得把真实连接误判为失效。 | done | `TunnelService.rejectDuplicateTunnel`、稳定 transport 身份；`TestAdapterCachesStableTransportIdentity`、`TestConnectionManagerStabilizesTransportIdentityAcrossTunnelRefreshes`、`TestTunnelServiceRealForwardSelfCheck`、`TestTunnelSessionStartsStopsAndConfirmsExposedProfiles` |

### 4.3 批量执行（界面入口已移除）

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| BATCH-001 | P2 | 界面不得提供多主机批量执行入口。 | done | 已移除 `batch_ui.go` 与右侧批量执行页面；宏导航仅保留左侧宏侧栏和右侧终端 |
| BATCH-002 | P2 | 宏模式不得展示批量任务选择、执行结果或批量操作区域。 | done | `TestMacroModeKeepsTerminalWorkspaceWithoutBatchPage` |

### 4.4 串口（UI 暂缓）与本地 Shell

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| SERIAL-001 | P2 | 打开串口时必须校验设备、波特率、数据位、校验位、停止位并独占。 | n/a | 当前版本不提供串口 UI；`internal/infrastructure/serial` 保留校验、flock、`TIOCEXCL` 和 Linux PTY 测试，后续恢复入口时纳入验收 |
| SERIAL-002 | P2 | 关闭串口时必须释放设备锁和读协程。 | n/a | 当前版本不提供串口 UI；内部库保留 `TestCloseStopsReadLoopAndIsIdempotent`、`TestConcurrentCloseIsIdempotent` |
| LOCAL-001 | P2 | 本地 Shell 必须使用独立进程组，关闭时终止整个进程组。 | done | `TestStartUsesIndependentProcessGroup`、`TestCloseTerminatesEntireProcessGroup`、`TestCloseEscalatesToSIGKILL` |
| LOCAL-002 | P2 | 本地 Shell 必须直接复用会话标签通过 MyGo 原生终端和真实 PTY 启动 `$SHELL`，不弹框、不要求二次启动，并支持输入输出。 | done | `openLocalShellTab` 直接创建终端标签并启动 `startLocalShell`；`TestLocalShellButtonOpensTerminalTabDirectly`、`TestLocalShellRunsInNativePTYFromTab` 验证无弹框、标签内渲染和真实 PTY 输入输出 |

本地 Shell 直接作为普通会话标签打开，不弹框，也不提供额外“启动”步骤；点击按钮即创建标签并启动 `$SHELL`。本地 Shell 复用会话标签的切换、关闭、复制/粘贴、搜索和标题更新流程，多次点击会创建独立终端；本地 Shell 标签不参与会话持久化和自动重连，且不支持分屏。串口 UI 当前暂缓。

---

## 5. 横切要求

### 5.1 安全与隐私

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| SEC-001 | P0 | 日志、崩溃信息和诊断包不得包含密码、私钥、口令、token 或剪贴板内容。 | done | 当前日志不含秘密 |
| SEC-002 | P0 | 不得提供跳过主机密钥校验的全局开关；测试绕过仅限测试代码。 | done | 代码审查 |
| SEC-003 | P0 | OSC 52 写剪贴板必须按配置允许/拒绝，默认安全。 | done | `Settings.OSC52Write` 默认 `deny`；`terminalx.Options` 映射 `NoClipboardWrite`；`TestOptionsMapping` |
| SEC-004 | P0 | OSC 52 读剪贴板必须默认拒绝或询问。 | done | `Settings.OSC52Read` 默认 `deny`；`ask` 弹确认；`TestOptionsMapSafeDefaults`、`clipboardDialog` |
| SEC-005 | P0 | 打开外部链接/文件必须限制 scheme 和路径，不得执行终端输出。 | done | `security.HTTPURL` + `LocalPath`；`TestHTTPURL`、`TestLocalPath`、`TestOpenLinkRejectsUnsafeSchemes` |
| SEC-006 | P0 | 启动时必须检查数据目录、配置和 known_hosts 权限，过宽权限修正或拒绝。 | done | store/known_hosts `EnsurePrivateFile`；`TestOpenNormalizesSettingsAndFixesMode`、`TestListAndRemoveHost` |
| SEC-007 | P1 | 保存秘密时优先系统钥匙串；不可用时明确提示降级，不得静默写明文。 | partial | 当前按用户要求过渡为 bbolt 独立 `credentials` bucket 明文凭据并保留钥匙串读取/回填；后续安全阶段恢复“仅钥匙串/加密存储”策略 |
| SEC-008 | P1 | 查看私钥或敏感设置时必须默认掩码，并提供显式显示。 | done | 密钥管理页只展示路径与公钥指纹，不展示私钥内容；`TestKeyVaultRevealIsExplicitAndClearsOnHide`、`TestReadBoundedFileRejectsNonRegularAndOversize` |

### 5.2 性能与可靠性

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| PERF-001 | P0 | 启动到可交互窗口不超过 3 秒，热启动不超过 1.5 秒。 | done | `MTERM_STARTUP_REPORT` 实测隔离 HOME 冷启动 ready-to-show 为 `2834–2858ms`，热启动为 `163–168ms`；`TestStartupBudgetFromProcessStart`、`TestWarmStartupBudget` 验证预算 |
| PERF-002 | P0 | 1,000 台主机时搜索 P95 不超过 50 ms。 | done | `TestSearch1000HostsP95Under50ms` + `BenchmarkSearch1000Hosts` |
| PERF-003 | P0 | 终端持续输出时 UI 不得长时间阻塞。 | done | `TestTenMiBurstOutputDoesNotBlockInputP95`：10 MiB 持续输出下输入延迟 P95 <= 50ms |
| PERF-004 | P0 | 标签切换必须保留内容和滚动位置，P95 不超过 50 ms。 | done | `TestSelectTabP95Under50msWithTwentyTabs`、`BenchmarkSelectTab20Tabs`；终端对象按标签保留 |
| PERF-005 | P0 | 空闲连接不得因轮询持续占用 CPU。 | done | `TestKeepaliveDoesNotPollBeforeTick`、`TestKeepaliveSendsOneRequestPerTick`、`TestKeepaliveIdleConnectionUsesNegligibleCPU`；5 分钟空闲采样通过，无忙轮询 |
| REL-001 | P0 | 配置、known_hosts 或导入文件损坏时必须显示可恢复错误，不得 panic 或静默重置。 | done | `ErrCorrupt`/损坏 bbolt/损坏值/缺失 bucket 测试 + 启动错误对话框 |
| REL-002 | P0 | 连接、关闭、窗口退出并发时必须状态一致且操作幂等。 | done | `-race` + `sync.Once` + attempt 所有权检查 |
| REL-003 | P1 | 崩溃后重启不得因半写入配置无法启动。 | done | bbolt 单事务提交与回滚；`TestFailedSettingsSaveKeepsPreviousGroups`、`TestFailedSessionAndMacroSavesKeepPreviousData` |

### 5.3 可访问性与交互一致性

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| A11Y-001 | P1 | 仅用键盘必须能完成新建主机、搜索、打开会话、切换/关闭标签和主要终端操作。 | done | `TestKeyboardOnlySearchTabsAndNewSession` 覆盖搜索、树行 Enter 打开、标签切换/关闭和新建会话；`TestKeyboardCtrlAltAndPasteAreWritten` 覆盖终端输入 |
| A11Y-002 | P1 | 控件获得焦点时必须可见；图标按钮必须有可读标签/提示。 | done | `TestFocusRingChangesPixelsAndControlsAreNamed` 验证焦点变化改变像素，且所有按钮都有可读名称；图标按钮统一 `Label`/`Tooltip` |
| A11Y-003 | P1 | 深色/浅色主题的正文、次要文本和边框需满足 WCAG AA。 | done | `TestThemeContrastAA` 覆盖正文/次要文本 >= 4.5、边框 >= 3；深色正文/次要/边框 `13.23/5.95/4.86`，浅色 `15.96/5.06/3.83` |
| A11Y-004 | P1 | 启用减少动态效果时，非必要动画必须降级。 | done | `applyTheme` 将设置映射到 `ui.MotionReduced`；`TestReduceMotionSettingMapsToMyGoMotion`、`TestReduceMotionOffFollowsDesktopPreference` |
| I18N-001 | P2 | UI 文案应集中管理，首版可只提供中文。 | done | 顶层 UI 中文文案已迁入 `ui_text.go`；`TestUICopyIsCentralized` 用 Go AST 扫描生产文件，禁止再次内嵌中文文案 |
| UI-LIST-001 | P1 | 所有列表的弹性列、固定列与行容器必须使用统一裁剪样式，长文本不得覆盖相邻列，固定列不得被压缩。 | done | `ui_list.go` 提供 `listCellStyle`/`listGrowCellStyle`/`listFixedCellStyle`/`listRowStyle`；覆盖会话树、会话管理、已信任主机、文件管理、命令历史、密钥卡片、隧道快照、导入预览与分组列表；`TestListCellStylesPreventColumnOverlap`、`TestListRowStyleClipsWideChild` 验证不重叠与裁剪 |
| UI-LIST-002 | P1 | 列表文本禁止以 `NoWrap(true)` 覆盖 `SingleLine(true)`；统一 helper 必须强制 `NoWrap(false)+SingleLine(true)+Overflow(ClipX)`。 | done | `listCellStyle` 追加顺序保证覆盖调用方 `NoWrap(true)`；`TestListCellStylesPreventColumnOverlap/caller-nowrap-overridden` 验证 |
| UI-LIST-003 | P1 | 右侧窄侧栏列表宽度不足时必须保持列宽并支持横向滚动查看完整列，表头与数据行必须同步滚动且对齐。 | done | 文件列表使用 `ScrollBoth` 与响应式内容宽度 `filePanelListContentWidth`；`TestFilePanelListScrollsHorizontallyWithoutOverlap` 验证 280px 横向滚动后权限/属主/时间列可见，560px 下五列表头与数据对齐且不溢出 |
| UI-LIST-004 | P1 | 长文本列表项必须提供完整内容 tooltip，并保留不重叠回归测试；规范必须写入工程记忆。 | done | `AGENTS.md` 记录全局列表规范；列表长文本均接入 `Tooltip`/`TooltipTruncated`；`TestSidebarLongSessionNameStaysWithinSidebar`、`TestHistoryLongCommandStaysWithinRow`、`TestSessionManagementColumnsDoNotOverlap`、`TestTrustedHostsLongHostDoesNotOverlapSessionColumn` 验证 |

### 5.4 构建、分发与原生库

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| BUILD-001 | P0 | `mygo build` 必须生成可运行 Linux 应用，并在产物中包含匹配架构的 `libghostty-vt.so`。 | done | `mygo build -platform linux/amd64` 产物含动态库 |
| BUILD-002 | P0 | 打包应用必须从应用资源加载动态库；缺失时提示重新构建，不得静默下载。 | done | 打包产物在隔离 HOME 中启动并截图 |
| BUILD-003 | P0 | 构建产物不得依赖 WebView、CEF 或浏览器运行时。 | done | 依赖与代码审查 |
| BUILD-004 | P0 | Linux `amd64` 必须通过构建和运行验收；Linux `arm64` 必须通过构建验收。 | done | `mygo build -platform linux/amd64` 成功；隔离 HOME 启动打包产物；CI 六端矩阵覆盖 `linux/arm64` 构建 |
| BUILD-005 | P0 | 应用必须包含名称、图标、版本、桌面条目和 Linux 安装包元数据，版本与 `mygo.json` 一致。 | done | `mterm.desktop`、PNG 图标、deb/rpm/tar.gz、版本 `0.1.0` 与 `mygo.json` 一致 |
| BUILD-006 | P1 | 动态库版本或 ABI 不匹配时必须在加载阶段失败并给出明确错误。 | done | `TestTerminalLoadRejectsWrongABILibrary` 以子进程注入无符号 ELF，`terminal.Load()` 明确拒绝；`TestTerminalUnavailableMessageHasRebuildHint` 验证重建提示 |
| BUILD-007 | P1 | CI 必须运行 `go vet`、单测、race、构建和至少一组真实 SSH 集成测试。 | partial | `.github/workflows/ci.yml` 已运行模块整洁性、格式、vet、单测、race、构建、六端 `go tool mygo` 打包、发布校验和及真实 sshd fixture；`scripts/ci-local.sh` 可本机一键复现 Linux 门禁；尚无远程 CI 全绿记录 |
| BUILD-008 | P2 | 发布产物必须提供 SHA-256 和依赖清单。 | done | 各平台 job 生成 `-SHA256SUMS`；`cmd/release-notes manifest` 生成释放级 `mterm-manifest.json` 与聚合 `mterm-<version>-SHA256SUMS`；`scripts/release-manifest.sh` 保留平台构建目录清单 |
| BUILD-009 | P1 | GitHub Actions 必须同时构建 Linux、Windows、macOS 的 `amd64` 与 `arm64` 六端产物；`main` 推送生成滚动 nightly prerelease，`v*` 标签发布正式版本并生成聚合校验和与 GitHub Release。 | done | `.github/workflows/ci.yml` 分支/PR 六端构建矩阵；`.github/workflows/nightly.yml` 强制更新 `nightly` 标签并调用 `scripts/ci/finalize-release.sh` 每次删除旧记录、重建 prerelease；`.github/workflows/release.yml` 标签构建 draft/finalize 正式发布、结构化 release note、清单与 build provenance attestation；`scripts/ci/resolve-version.sh` 统一版本；Windows/macOS 编译由 `internal/infrastructure/localshell/process_*.go` 与 `internal/infrastructure/fileperm/owner_*.go` 平台隔离支撑 |

---

## 6. 数据模型与持久化细节

### 6.1 当前实体

| 实体 | 当前字段 |
|---|---|
| `Host` | `ID`、`GroupID`、`Name`、`Addr`、`Port`、`User`、`Auth`、`IdentityID`、`KeyPath`、`Startup`、`Tags`、`Notes`、`Environment`、`Project`、`LastConnectedAt`、`Sort`、`ProxyJump`、`AgentForwarding`、`CreatedAt`、`UpdatedAt` |
| `Group` | `ID`、`Name`、`Sort`、`Expanded`、`IsDefault` |
| `Identity` | `ID`、`Name`、`Path`、`PublicKey`、`CreatedAt` |
| `Settings` | `ThemePreset`、`Dark`、`SideWidth`、`FilePanelWidth`、`Collapsed`、`Nav`、`FontFamily`、`FontSize`、`Scrollback`、`KeepaliveSecs`、`Reconnect`、`ConnectSecs`、`CursorStyle`、`CursorBlink`、`PaddingX/Y`、`CopyOnSelect`、`RightClickAction`、`TerminalConfigVersion`、`OSC52Write/Read`、`ConfirmCloseAll`、`ReconnectMax/BaseSecs`、`KeepaliveFails`、`AgentForwarding`、`HistoryEnabled`、`HistoryMaxEntries`、`ReduceMotion`、`Shortcuts`、`Transfer` |
| `SessionRecord` | `ID`、`HostID`、`Title`、`Status`、`ExitCode`、`OpenedAt`、`ClosedAt`、`ManualTitle` |
| `Macro` | `ID`、`Name`、`Command`、`Shortcut`、`Scope`、`Dangerous` |
| `HistoryEntry` | `ID`、`HostID`、`Command`、`Source`、`At` |
| `WindowState` | 窗口位置/尺寸、最大化、全屏与 Windows 像素字段 |
| `known_hosts` | 单独文件，OpenSSH 兼容行格式 |

### 6.2 存储行为

- 路径：MyGo `PathUserData` 下的 `mterm.db` 和 `known_hosts`；主机校验只读兼容 `~/.ssh/known_hosts`。
- 目录权限：`0700`；数据库和敏感文件权限：`0600`。
- 写入：bbolt 单写事务原子提交，失败整体回滚；历史追加、同主机同命令去重与按设置上限（默认 1000，硬上限 10000）裁剪同事务。
- 读取：短生命周期读事务返回独立领域值，不暴露 bbolt 字节切片。
- 损坏/非法 schema/未来版本：返回 typed error 并显示启动错误对话框，不静默重置。
- 设置：按 `ui/terminal/connection/security/transfer/shortcuts` 分组存储并在读取时归一化；越界值回退默认值并记录 warning。
- 窗口状态：`window_state` bucket 通过 `mygo.WindowStateStore` 读写，保留像素字段。
- 秘密：密码和口令保存在独立 `credentials` bucket（过渡明文）；内存 → bbolt → 系统钥匙串读取；认证失败和删除主机清理凭据。
- 隧道配置：持久化定义保存在 `tunnels` bucket（schema version 2）；运行时监听器与状态只存内存，删除主机同事务级联删除其配置。
- 分组默认标记：首次初始化预置 ID `default`、名称“默认分组”的初始分组（已有自定义默认时不覆盖其选择），并通过 `meta/default_group_seeded` 记录只预置一次；`Group.IsDefault` 持久化在 `groups` JSON 中，同一时刻最多一个当前默认分组；只有当前默认分组拒绝删除，切换默认后原“默认分组”可按普通分组删除且重启不会复活；连同会话删除分组时在同一事务内级联删除会话、凭据与隧道配置。

### 6.3 存储 EARS

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| STORE-001 | P0 | 系统必须通过 MyGo 应用数据目录保存配置，不得写入安装目录。 | done | 路径审查 |
| STORE-002 | P0 | 跨实体操作必须原子提交，失败时整体回滚。 | done | bbolt 单事务；`TestHostsGroupsCredentialsAndOrdering`、`TestApplyImportUpsertsAndPreservesUnrelatedRecords`、`TestTunnelProfilesCRUDOrderAndHostCleanup`、`TestFailedSettingsSaveKeepsPreviousGroups` |
| STORE-003 | P0 | 数据文件只能保存秘密引用，不得保存明文密码、私钥或口令。 | partial | 当前过渡方案按用户要求允许独立 `credentials` bucket 明文保存主机密码/口令；私钥内容不进入 bbolt；后续安全阶段移除明文存储 |
| STORE-004 | P0 | 数据文件和 known_hosts 必须 `0600`，目录 `0700`。 | done | `TestOpenCreatesPrivateDatabaseAndBuckets`、known_hosts 权限测试 |
| STORE-005 | P0 | schema 不兼容时必须保留旧数据并拒绝启动，不得自动清空。 | done | `TestFutureSchemaRejectedWithoutModification`、`TestInvalidSchemaVersionRejectedWithoutModification`、`TestSchemaVersionZeroMigrates` |
| STORE-006 | P1 | 保留的 OpenSSH config/CSV 导入必须经应用服务校验并原子提交，失败不留下半写入数据。 | done | `ImportService` + `ApplyImport` 单事务；`TestImportServices`、`TestApplySessionCSVImportDuplicatePolicies` |
| STORE-007 | P1 | 数据库/配置值损坏时必须返回可诊断错误，不得直接覆盖。 | done | `TestCorruptDatabaseAndValueErrors`、`TestMissingBucketReturnsCorruptError` |
| STORE-008 | P1 | 历史和日志必须有体积上限。 | done | 历史默认 1000 条、硬上限 10000，追加/去重/裁剪同事务；诊断日志写入 `logx.Writer`，1 MiB × 3 轮转；`TestHistoryLimitOrderingAndSearch`、`TestHistoryDeduplicatesByHostAndMovesToNewest`、`TestHistoryCustomLimitAndLegacyDuplicateSearch`、`TestRotatesAndBounds` |

---

## 7. 测试与验收

### 7.1 自动化测试门禁

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| TEST-001 | P0 | 连接生命周期必须有单测，覆盖成功、超时、取消、认证失败、主机密钥拒绝和断开。 | done | `TestDialPasswordPTYAndResize`、`TestDialTimeout`、`TestDialCancelStopsHandshake`、`TestWrongPasswordFails`、`TestDialRejectsUnknownHostKey`、`TestDialRemoteDisconnectClosesDone` |
| TEST-002 | P0 | 进程内 SSH 服务器必须覆盖密码、私钥、PTY、窗口变化、stdout/stderr 和退出。 | done | `TestDialPasswordPTYAndResize`、`TestDialPrivateKey`、`TestMyGoTerminalShowsSSHOutput`、`TestExitStatusAfterRemoteShellEnds`、`TestDialAgentForwardingRequested` |
| TEST-003 | P0 | 必须覆盖未知主机密钥、接受后持久化、指纹变化阻断和 known_hosts 不可用。 | done | `hostkey` 测试 |
| TEST-004 | P0 | `go test -race` 必须覆盖关闭和并发路径。 | done | 已通过 |
| TEST-005 | P0 | 关闭 100 次连接后不得泄漏 goroutine、FD 或终端实例。 | done | `TestHundredConnectionsDoNotLeak` |
| TEST-006 | P1 | 必须提供 OpenSSH 端到端 fixture，验证真实 shell、resize 和断开。 | done | `TestOpenSSHEndToEndShellResizeAndClose` 自动启动临时 `sshd`，覆盖私钥登录、resize、输出和关闭；无 sshd 时 skip |
| TEST-007 | P1 | 主布局必须做截图基线，覆盖深色/浅色、空状态、单标签、多标签和折叠。 | done | `TestCaptureLayoutBaselines` 固定 1280×800，8 张 PNG 基线位于 `docs/baselines/` |
| TEST-008 | P1 | 必须在干净 Linux 环境验证打包动态库并可直接启动。 | done | 隔离 HOME 启动打包产物并截图 |
| TEST-009 | P1 | 必须对搜索、连接状态、持久化和设置做回归测试。 | done | `docs/regression-matrix.md` 将 SEARCH/CONN/STORE/SET/TERM/RECOV/A11Y 等测试名与命令对应 |
| TEST-010 | P2 | SFTP、隧道和串口必须有故障注入测试。 | done | SFTP 断流/取消/重试、隧道端口占用/取消，以及保留的内部串口库锁竞争和幂等关闭均有测试 |

### 7.2 已执行的验证记录

```bash
export PATH=/home/x/.local/go-toolchain/bin:/home/x/go/bin:$PATH
gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print)
go vet ./...
go test ./...
go test -race ./...
go build ./...
mygo build -platform linux/amd64
sh scripts/release-manifest.sh dist/linux-amd64
(cd dist/linux-amd64 && sha256sum -c SHA256SUMS)
```

结果：`gofmt` 无输出，`go vet`、全量单测、race、`go build` 和 `mygo build` 全部通过。新增并复核 `TestCommandCapture*`、`TestTerminalIMECommitWritesText`、`TestTerminalRightClickReachesTrackingProgram`、`TestTransientDisconnectKeepsTerminalBufferDuringReconnect`、`TestSixtyFourSessionObjectsDoNotLeakGoroutines`、`TestCaptureLayoutBaselines`、`TestTerminalLoadRejectsWrongABILibrary`、`TestSFTPPanelRendersBreadcrumbsAndRows` 等测试。真实 OpenSSH fixture 使用临时 `sshd`、当前用户和临时 Ed25519 私钥，完成私钥登录、resize、shell 输出和关闭检查。

```bash
mygo build -platform linux/amd64
```

结果：生成 `dist/linux-amd64/mterm`、`libghostty-vt.so`、`.desktop`、PNG 图标、`.deb`、`.rpm`、`.tar.gz`、`PKGBUILD` 和 `install.sh`。`scripts/release-manifest.sh` 生成 `SHA256SUMS` 和 `release-manifest.json`，`sha256sum -c` 全部通过。隔离 HOME 冷启动实测 ready-to-show `2842ms`，启动截图在 `/tmp/mterm-smoke.YWQseW.png`。

### 7.3 P0 验收场景

1. **真实连接**：连接 SSH 服务，执行 `hostname`，输出必须是远端主机名。
2. **认证组合**：分别用密码、私钥和 ssh-agent 连接；错误密码不得进入日志或持久化文件。
3. **主机密钥**：首次连接弹出 SHA-256 指纹；拒绝后失败；接受后重启不再提示；服务端换钥必须阻断。
4. **终端尺寸**：调整窗口和侧栏后执行 `stty size`，结果与终端实际行列一致。
5. **多标签隔离**：A 标签执行 `sleep 30`，关闭 B 不影响 A。
6. **取消连接**：连接不可达主机过程中关闭标签，后台握手必须在超时前停止。
7. **资源释放**：连续打开/关闭会话后仍可连接，进程无持续增长的 goroutine 和 FD。
8. **打包运行**：在干净目录启动 `mygo build` 产物，终端正常显示，证明动态库已随包分发。

---

## 8. 实施清单

### 阶段 A：工程骨架

- [x] A1. 建立 `internal/domain`、`internal/application`、`internal/infrastructure`、`internal/presentation` 分层。
- [x] A2. 采用 bbolt `mterm.db`，建立 bucket、事务、schema 与窗口状态存储。
- [x] A3. 建立应用数据目录、文件权限和启动错误边界。
- [x] A4. 移除硬编码主机、本地伪 SSH、伪造在线状态和伪造延迟。
- [x] A5. 建立每标签连接尝试、取消 context 和幂等关闭路径。
- [x] A6. 完成 UI 与 composition root 拆分；`cmd/mterm/main.go` 作为唯一装配入口。

### 阶段 B：真实 SSH 终端

- [x] B1. 主机新建/编辑/删除、分组归属和真实会话树搜索。
- [x] B2. 密码、私钥、ssh-agent 和 keyboard-interactive 认证。
- [x] B3. known_hosts、首次确认和指纹变化阻断。
- [x] B4. SSH PTY、`terminal.Options.Conn`、stdout/stderr、`WindowChange`。
- [x] B5. 标签创建、切换、关闭和真实会话绑定。
- [x] B6. 连接超时、取消、keepalive 和幂等关闭。
- [x] B7. 终端粘贴、清屏、搜索、主题和侧栏布局。
- [x] B8. 复制入口直接复制选区；搜索关闭后恢复终端焦点。
- [x] B9. 连接页取消、失败后清除内存口令、Esc 关闭搜索、设置字体与滚动回看接入终端。
- [x] B10. 保存真实退出状态；keepalive 连续失败阈值。
- [x] B11. 完成 100 次连接泄漏测试。

### 阶段 C：资产与可恢复性

- [x] C1. OpenSSH config 常用字段自动导入和去重。
- [x] C2. 导入预览、诊断、覆盖选择；密钥生成；已信任主机管理。
- [x] C3. 自动重连、断线保留缓冲、标签恢复；断网与重连上限已有故障注入测试。
- [x] C4. 最近连接时间、真实密钥数、总览事件；密钥数取自密钥库，最近连接按 `LastConnectedAt` 排序。
- [x] C5. 宏 CRUD、高危确认；命令历史存储、提交命令捕获与搜索。
- [x] C6. 完整设置页和敏感输入脱敏。
- [x] C7. bbolt schema 迁移、损坏/未来版本拒绝、事务回滚与旧 JSON 忽略测试；导出/备份已移除。

### 阶段 D：高级能力

- [x] D1. SFTP 文件浏览与传输；真实 subsystem fixture 覆盖打开、列目录、上传和下载。
- [x] D2. 本地/远程/SOCKS5 隧道；总览隧道配置持久化、会话共享 dock 与会话关闭/主机删除清理已闭环。
- [x] D3. 已移除多主机批量执行 UI；宏仅通过侧栏向当前终端发送命令。
- [x] D4. 分屏和本地 Shell；串口 UI 当前暂缓，独立内部库暂时保留。
- [x] D5. amd64 发布校验和与依赖清单；CI 六端构建矩阵覆盖 Linux/Windows/macOS 的 amd64/arm64。

---

## 9. 已定决策与后续待确认

### 9.1 已定决策

1. **持久化**：使用 bbolt 单库 `mterm.db`；按 bucket 分组、单事务原子提交，不兼容旧 JSON，不提供导出/备份。
2. **秘密**：当前过渡阶段按用户要求将主机密码/私钥口令保存在独立 `credentials` bucket，并保留系统钥匙串读取/回填；后续安全阶段必须迁移到加密存储或系统钥匙串。
3. **主机密钥**：mterm 默认读写应用私有 `known_hosts`，并只读兼容 `~/.ssh/known_hosts`；合并校验已知记录，新增信任只写入私有文件，既便于隔离和清理，也能复用系统已有信任。
4. **认证范围**：第一版覆盖密码、私钥、OpenSSH 用户证书、ssh-agent、keyboard-interactive 和 ProxyJump；FIDO2 真机验收见 `CRED-011`。
5. **高级能力**：SFTP、隧道、本地 Shell 和标签内左右分屏均已实现；串口 UI 当前暂缓；宏仅作为终端页左侧快捷侧栏，不提供批量执行 UI。
6. **主机密钥管理**：已提供已信任主机列表、查看、删除和指纹变化对比。
7. **标签恢复**：正常退出后恢复标签列表和活动标签，需用户手动重连；异常退出时自动重连上次仍处于连接或连接中状态的会话。
8. **平台**：Linux 首发；当前仅对 amd64 完成构建和运行验收，arm64 未宣称完成。

### 9.2 后续需要确认

1. **arm64 发布**：是否需要把 arm64 纳入首发构建与隔离启动验收？
2. **发布格式**：当前已生成 deb、rpm、tar.gz 和 PKGBUILD；是否还需要增加 AppImage？
3. **CI**：是否接入具备真实 sshd/SFTP fixture 的 CI，而不是仅保留本机门禁记录？
4. **硬件验收**：是否能提供 FIDO2/证书设备用于 P2 验收；串口设备待串口 UI 恢复后验收？
5. **分屏范围**：已实现窗格独立连接与重连；是否需要窗格级标签恢复作为下一阶段增强？

---

## 10. 第一版完成定义（DoD）

一个 EARS 条目只有同时满足以下条件才能标记为 `done`：

- 有对应代码路径，不存在占位 Toast、硬编码假数据或本地 `bash` 冒充。
- 有单元测试或集成测试；安全条目必须有负向测试。
- 错误路径可诊断，不泄露秘密，不 panic。
- 资源生命周期可关闭、可取消、可重复调用。
- 不破坏 MyGo 原生 UI 和 `libghostty-vt` 动态库分发约束。
- 在 Linux 参考环境完成手工验收，并保留截图或测试证据。

第一版“基本可用”的最低发布线：

- 真实 SSH 连接、PTY、终端输入输出和尺寸同步通过验收。
- 密码、私钥和 ssh-agent 至少各有一条成功路径。
- 主机密钥确认和指纹变化阻断通过验收。
- 主机 CRUD、标签切换/关闭、侧栏和搜索可用。
- 连接取消、标签关闭和窗口退出不留下明显资源泄漏。
- `go build`、`go vet`、`go test -race` 通过，并完成一次打包产物冒烟。
