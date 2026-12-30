# mterm 插件系统设计

版本：`0.1`  
状态：已实施（任务闭环见 [`ears-plugin-system.md`](ears-plugin-system.md)）  
日期：`2026-12-27`  
范围：Linux / Windows / macOS 原生桌面应用  
关联清单：[`ears-plugin-system.md`](ears-plugin-system.md)  
官方示例：[`plugin-official-k8s-design.md`](plugin-official-k8s-design.md)、[`plugin-official-system-monitor-design.md`](plugin-official-system-monitor-design.md)

## 1. 目标与边界

### 1.1 目标

- 提供真正运行时可插拔的插件系统：插件安装、启用、停用、更新和卸载都不需要重新编译或重启主程序。
- 插件以独立进程和版本化协议运行，不把第三方 Go 代码直接链接进 mterm。
- 主界面右上角提供“插件中心”，统一管理发现、安装、权限、启停、更新、日志和卸载。
- 插件可按 Manifest 声明会话工具入口；启用后立即在会话工具栏显示，点击后复用现有会话工具坞。
- 插件可提供无界面后台能力、命令/工具、配置表单、声明式页面和会话面板。
- 插件可通过统一更新协议接入 HTTPS JSON、GitHub Release 或自定义回调更新源。
- 插件包使用独立签名密钥，主程序统一校验签名、权限、兼容性并执行原子替换。
- 可把低频、高依赖的可选能力迁移成官方插件，降低主程序可执行文件体积；核心 SSH、终端和连接管理保持内置。

### 1.2 非目标

- 不把 Go 标准库 `plugin` 包作为跨平台 ABI。
- 不把 MyGo 编译期 `mygo.Plugin` 当作运行时插件加载器；它只继续用于 updater 等随主程序编译的官方模块。
- 不允许插件直接打开 `mterm.db`、调用 SSH/SFTP 实现、读取主机原始凭据或修改主程序安全策略。
- 不允许第三方插件把任意 MyGo UI 代码注入主进程；复杂自定义 UI 只能运行在独立插件窗口。
- 第一版不支持插件之间的依赖解析、插件反向更新主程序或插件修改主程序更新配置。
- 第一版不承诺强 OS 沙箱；独立进程提供故障隔离，并保证宿主能力必须经权限代理。强隔离留给后续 OS sandbox 或 WASM。
- 不要求把所有现有功能一次性外置；插件系统先建立稳定协议，再按体积和边界收益迁移。

### 1.3 关键决策

| 问题 | 设计结论 |
|---|---|
| 插件运行形态 | 独立可执行进程，子进程生命周期由主程序监督。 |
| 插件通信 | stdin/stdout 上的换行分隔 JSON-RPC 2.0；stderr 仅作有界日志。 |
| 插件管理入口 | 主界面右上角“插件中心”，不是设置子页。 |
| 插件市场 | 插件中心中的发现/安装页；插件中心同时承载已安装、更新、权限和运行状态。 |
| 会话工具入口 | Manifest 显式声明；只对声明 `session.toolbar` 的插件显示。 |
| 会话交互 | 点击插件图标复用现有右侧会话工具坞，每个插件最多一个图标。 |
| 插件 UI | 主程序渲染声明式语义组件；自定义窗口属于后续能力。 |
| 更新来源 | 宿主实现 `PluginUpdateProvider`；插件声明配置，自定义来源实现标准回调。 |
| 信任根 | 官方插件由主程序内置官方插件公钥验证；第三方插件首次安装时由用户确认并固定发布者公钥，更新源不能替换信任根。 |
| 签名密钥 | 官方与第三方插件都使用独立于主程序的插件发布者密钥，绝不复用 `MYGO_UPDATER_PRIVATE_KEY`。 |
| 官方示例插件 | 源码和独立模块位于仓库 `plugins/`，构建成独立插件包随应用发行包分发、默认禁用；不静态链接进主程序。 |
| 持久化 | bbolt schema 从 4 升级到 5，新增插件状态 bucket；二进制和资产放在用户数据目录。 |
| 主程序减重 | 先把官方 K8s 和系统资源示例插件作为独立包分发，证明主程序不链接 K8s/指标库；核心 SSH、连接、终端、SFTP 和隧道保持内置。 |

## 2. 现有系统基础

当前架构适合新增插件系统：

- `cmd/mterm/main.go` 是唯一 composition root，插件基础设施可在那里装配。
- `internal/domain`、`internal/application` 和 `internal/infrastructure` 已按端口边界拆分。
- `internal/application/ports.go` 已定义主机、SSH、SFTP、终端、模型和 MCP 等能力端口。
- 会话工具栏与会话工具坞由 `internal/presentation/app` 统一管理，当前已有文件、历史、隧道和 AI 四个工具入口。
- `internal/mcpbridge` 已证明 stdio JSON-RPC 桥接和受保护本地 IPC 可行。
- MyGo updater 已提供 Ed25519 签名更新、增量升级、暂存和回滚经验。

需要新建的能力：

- 插件 Manifest、包格式、发布者信任和权限模型。
- 插件文件安装、版本目录、原子启用和清理。
- 子进程监督、握手、RPC、超时、取消、健康检查与崩溃隔离。
- 插件中心、声明式 UI 渲染器和会话工具栏贡献注册。
- 插件更新提供者、统一调度、权限变更确认与独立更新包。
- 面向第三方的公开 SDK 和兼容性保证。

MyGo 的 `mygo.Plugin` 是编译期注册的宿主模块，不能实现安装后动态加载；本设计新增的插件系统与它不使用同一生命周期。

## 3. 总体架构

```text
Top bar / Plugin Center / Session toolbar
                    │
                    ▼
internal/presentation/app
  - PluginCenter: market / installed / updates / logs
  - PluginDock: declarative UI renderer in the shared session dock
  - Session toolbar contribution service
                    │
                    ▼
internal/application
  - PluginService: catalog, install, enable, disable, update, uninstall
  - PluginRuntimePort / PluginRepository / PluginPackageSource / PluginUpdateProvider
  - PermissionService integration with PolicyService / ApprovalService / AuditService
                    │
        ┌───────────┴────────────┐
        ▼                        ▼
internal/domain/plugin       public pkg/pluginapi/v1
  manifest / permission       protocol DTOs / JSON-RPC method names
  lifecycle / update state    no UI or storage dependencies
        │
        ▼
internal/infrastructure/plugins
  - package store and safe archive extraction
  - signature verification and publisher key pinning
  - process supervisor and stdio transport
  - update providers and scheduler
  - official/community catalog clients
        │
        ▼
external plugin process
  - headless: stdlib/minimal runtime
  - optional custom window in a separate process
```

### 3.1 分层约束

- `internal/domain/plugin` 只包含 Manifest、权限、版本、状态和纯规则，不依赖 MyGo、bbolt、HTTP、进程或 UI。
- `internal/application` 只编排用例和端口，不直接启动进程、解压 ZIP、访问文件系统或发送 HTTP。
- `internal/infrastructure/plugins` 实现包、签名、目录、进程和更新端口，不依赖 presentation。
- `internal/presentation/app` 只调用插件应用服务；不在工具栏代码中直接管理插件进程。
- 第三方插件只能导入公开的 `pkg/pluginapi/v1`，不得导入 `internal` 包。
- 插件进程不能访问 bbolt；插件状态和凭据全部通过受权限控制的宿主 API 读写。
- `cmd/mterm` 创建插件服务、进程监督器、更新调度器和 UI 状态，并在退出时先停止插件，再关闭服务和数据库。

### 3.2 插件状态机

```text
available
  → downloading
  → installed_disabled
  → enabled_inactive ──首次需要──→ starting → running
          ▲                         │          │
          └──────── 停用 ───────────┘          ├─ error → backoff → starting
                                                └─ crash loop → quarantined

running → updating → verification_pending → staged → activating → running
                                                   └──────────→ previous version
```

- 安装和启用是两个动作；安装完成默认禁用。
- 启用成功后才注册工具、命令、页面和会话入口。
- `activation=lazy` 的会话插件启用后立即显示图标，首次打开面板时才启动进程。
- `activation=background` 的插件启用后立即启动，但没有会话图标。
- 停用、卸载或主程序退出必须先取消调用、关闭流并终止整个进程树。

## 4. Manifest、包格式与签名

### 4.1 Manifest

每个插件包根目录必须包含 `manifest.json`。核心字段：

```json
{
  "schemaVersion": 1,
  "apiVersion": "mterm.plugin/v1",
  "id": "com.example.docker",
  "name": "Docker",
  "version": "1.4.0",
  "description": "Manage Docker containers from an SSH session.",
  "publisher": "Example Studio",
  "license": "MIT",
  "homepage": "https://example.com/docker",
  "minHostVersion": "0.1.0",
  "target": "linux-amd64",
  "runtime": {
    "binary": "bin/mterm-plugin-docker",
    "activation": "lazy",
    "healthTimeoutMs": 3000
  },
  "permissions": ["hosts:read", "ssh:execute"],
  "entries": [
    {
      "id": "containers",
      "location": "session.toolbar",
      "label": "Docker",
      "icon": "assets/icon.svg",
      "surface": "session.dock",
      "scope": "current-session"
    }
  ],
  "config": {
    "schema": "config.schema.json"
  },
  "update": {
    "apiVersion": "mterm.plugin-update/v1",
    "provider": "https-json",
    "url": "https://plugins.example.com/docker/index.json",
    "channel": "stable",
    "automaticChecks": true
  }
}
```

规则：

- `id` 使用反向域名或稳定的命名空间格式，只允许小写字母、数字、点和连字符，最长 96 字节。
- `version` 必须是 SemVer 2.0；更新比较不使用字符串字典序。
- `apiVersion` 必须精确匹配主程序支持的协议主版本；未知主版本拒绝启用。
- `target` 必须与当前 `GOOS-GOARCH` 匹配；市场按平台提供不同包。
- `permissions` 必须全部来自已知权限枚举；未知权限不允许安装。
- 生产包必须声明合法的 `update` 契约；本地开发也必须使用 `local-directory` provider，不能省略后静默关闭更新。
- 插件名称、描述、发布者、许可和链接有长度及控制字符限制；外部链接必须通过 `security.HTTPURL` 验证。
- 图标支持受大小限制的 SVG 或 PNG；解析失败时使用插件名称首字符占位，不阻塞启用。
- `entries` 只允许受支持的位置和 surface；主程序不根据插件 ID 写特殊判断。
- `scope=current-session` 的 dock 始终绑定打开它的窗格（SSH 或本地 Shell）：刷新、重连和恢复使用该窗格会话；SSH 从 connected 断开时立即停止该 dock 的轮询并刷新为断开视图，重连时取消旧刷新并重新读取当前会话；`scope=application` 不接收 `hostId`/`hostName`，且不会被标记为远端会话。

### 4.2 包目录

市场下载包是当前目标平台的独立压缩包：

```text
manifest.json
config.schema.json
bin/mterm-plugin-docker[.exe]
assets/icon.svg
README.md
LICENSE
```

- 不把多个平台可执行文件放进同一个市场包，避免下载冗余内容。
- 离线包可以使用私有元数据扩展，但不得覆盖 `manifest.json` 中的身份、版本和权限。
- 文档和许可证只能作为资源和 UI 展示，主程序不执行其中任何脚本。

### 4.3 签名与首次信任

- 每个插件发布者使用独立 Ed25519 密钥对；任何插件都不能使用 MyGo 主程序更新私钥。官方插件也使用单独的官方插件发布者密钥。
- 固定签名字节覆盖：协议版本、插件 ID、插件版本、目标平台、包 SHA-256、Manifest SHA-256 和发布者公钥指纹。
- 官方插件：主程序内置官方插件发布者公钥。包签名匹配内置公钥时显示“官方”，并直接完成签名校验；权限仍由用户确认。官方市场索引签名与官方插件包签名使用不同密钥用途。
- 第三方插件：首次安装时，用户确认发布者名称、来源和公钥指纹，主程序把该公钥固定到插件安装记录。市场“已验证发布者”只证明目录侧身份核验，不替代本地固定公钥。
- 第三方插件更新默认只接受同一固定公钥签名；自建 JSON/HTTP API、callback 或第三方市场均不能自行改变信任根。
- 当候选包的来源或发布者公钥与本地固定信任根不一致，但包摘要、Manifest 摘要和主签名本身均有效时，系统默认拒绝安装/更新并保留旧版本，同时在 UI 返回明确的 mismatch 原因（期望值/实际值/公钥指纹）。只有用户在当前安装或更新确认框主动勾选显式强制确认后，才允许覆盖来源或固定公钥并继续；成功后将信任元数据更新为实际值、保留旧值记录并写入 `trust_override` 审计。强制确认永远不能绕过包摘要、Manifest 摘要、主签名或轮换签名校验，也不能绕过市场索引签名与来源 ID 校验。
- 密钥轮换包必须同时由旧密钥和至少一个新密钥签名，新公钥经旧密钥批准后固定；缺少旧密钥批准的包默认拒绝，仅能由用户在确认框中显式强制确认覆盖固定公钥（同样记录旧值、降级为第三方信任并审计）。
- 官方插件密钥泄露或轮换时也使用旧密钥批准新密钥的流程；主程序版本升级携带内置公钥变更时，必须记录迁移审计。

### 4.4 安全解包

- 在验证包哈希和签名之前不得读取或执行包内文件。
- 解压必须拒绝绝对路径、`..`、盘符、UNC、符号链接、硬链接、设备节点和跨出目标目录的路径。
- 限制压缩包字节数、解压总大小、单文件数、单文件大小、文件深度和 Manifest/JSON 大小。
- 可执行文件只允许位于 Manifest 声明的 `bin/` 文件；设置为可执行权限前再次验证摘要。
- Windows、macOS 和 Linux 都必须用同一组恶意压缩包测试，不依赖平台解压工具默认行为。

## 5. 存储与文件系统

### 5.1 bbolt schema v5

- 将 `internal/infrastructure/store/bbolt` 的 schema 从 4 升级到 5。
- 新增 `plugins` bucket：保存安装记录、启用状态、固定发布者公钥、已授予权限、渠道、自动更新策略、最后检查时间、错误和活动版本。
- 新增 `plugin_state` bucket：保存插件通过宿主 API 写入的非敏感配置和状态，键为 `<pluginID>#<key>`，单值大小有上限。
- 插件自己的密钥/Token 写入现有 `credentials` bucket，使用专用前缀 `plugin#<pluginID>#<key>`；插件不能检索其他前缀。
- 数据库迁移只创建新 bucket，不修改现有主机、设置、凭据或审计记录。
- 删除插件时在同一事务中移除安装记录；是否同时删除 `plugin_state` 和 `plugin#` 凭据由用户选择，默认删除凭据。

### 5.2 用户数据目录

```text
<UserData>/plugins/
  .staging/<pluginID>/<version>/      下载与验签暂存
  <pluginID>/<version>/               已验证版本
  .trash/                             待安全删除的旧版本
  logs/<pluginID>.log                 有界日志
```

- 插件目录使用仅当前用户可读写权限；Windows 复用用户 ACL 语义。
- 启用版本从 bbolt 安装记录解析，不信任可被用户修改的“active”文本文件。
- 旧版本在更新成功后至少保留到新版本成功启动并完成握手；回滚成功后再回收。
- 卸载先停进程并关闭打开文件，再删除版本目录；无法删除的文件进入 `.trash` 并记录告警。
- 主程序不能把插件可执行文件放在 `resources` 或只读应用目录中执行。

## 6. 运行时与进程协议

### 6.1 进程监督

- `PluginSupervisor` 为每个启用插件维护至多一个子进程，跨所有会话复用；不同插件相互隔离。
- 子进程工作目录设为该插件的私有数据目录，不设为安装目录或用户主目录。
- 默认只传安全的基础环境变量、语言和插件路径；必须移除 `MYGO_UPDATER_PRIVATE_KEY`、GitHub Token、SSH agent 和任意宿主秘密。
- 以独立进程组或平台等价机制运行；停止时先优雅关闭，再终止整个进程树。
- Windows 子进程必须使用 `CREATE_NO_WINDOW` 与 `HideWindow` 后台启动，`taskkill` 清理同样隐藏窗口；点击插件图标不得弹出本地控制台窗口。
- 每个插件限制同时调用数、单次请求大小、响应大小、总内存/index 传输、日志速率和重试频率。
- 连续崩溃采用指数退避；短时间多次崩溃后进入 `quarantined`，只能手动重启或更新。
- 进程监督不把插件 stderr 直接接入宿主日志文件，而是写入有界、脱敏的插件日志环形缓存。

### 6.2 JSON-RPC 传输

- 使用 stdin/stdout 换行分隔 JSON-RPC 2.0；每条帧不超过 4 MiB，大结果必须分页或分块。
- stdout 只允许协议帧；任何非协议输出判为错误，防止日志污染帧边界。
- 支持并发请求 ID 多路复用、取消通知、服务端事件和流式块。
- 同一 stdin/stdout 双向复用：插件处理 UI 请求时可向宿主发起 `host.*` 请求，宿主响应与插件响应都按 JSON-RPC ID 区分，所有写帧必须串行化，禁止交错。
- stderr 单独捕获并限速，不参与协议解析。
- 所有调用携带请求 ID、超时和 `context` 取消语义；超时后向插件发送 cancel，并释放等待方。
- 插件退出或管道关闭时，所有未完成请求立即以结构化错误失败，不无限等待。

### 6.3 握手

```text
host → plugin  initialize
plugin → host  result { apiVersion, capabilities, health }
host → plugin  initialized
```

`initialize` 包含：

- 主程序版本、插件 API 版本、插件 ID/版本、平台、locale 和当前授予权限。
- 可用宿主 API 列表和协议限制；不包含任何凭据。
- 插件声明的贡献必须与其已安装 Manifest 一致；额外或越权贡献不注册并进入错误状态。

### 6.4 插件贡献

- `tools`：注册到内置 AI 和 MCP 的统一工具目录；核心分配策略与审批，不信任插件自报零风险。
- `commands`：可绑定到插件菜单、快捷键或命令面板；高风险命令仍需要确认。
- `session.toolbar`：最多一个会话图标和对应 dock 面板/菜单。
- `pages`：注册声明式页面；可出现在插件详情或会话 dock。
- `background`：无 UI，按 Manifest 在启用后启动。
- `modelProviders`：后续通过应用层端口扩展，模型请求仍由核心统一审计和限权。

### 6.5 宿主 API 与权限

宿主 API 必须按请求逐项检查权限，不因为插件进程已启动就默认信任：

| 能力 | 权限 | 语义 |
|---|---|---|
| 主机摘要读取 | `hosts:read` | 只返回脱敏字段；不返回密码、口令或私钥。 |
| 当前会话上下文 | `session:context` | 只返回插件入口显式传入的当前主机/会话元数据，不自动发送终端缓冲区。 |
| 当前远端会话系统指标 | `session:system-read` | 仅绑定当前已连接 SSH 窗格的既有传输，由主程序执行固定只读 Linux 探针采集 CPU、内存、磁盘、网络与进程摘要；不执行插件提供的命令，失败不回退本机。 |
| 当前远端会话 Kubernetes 资源 | `session:k8s-read` | 仅绑定当前已连接 SSH 窗格，由主程序按固定只读白名单调用远端 `kubectl` 查询 context、资源、详情与有界 Pod 日志；不访问 Secret，不写集群，不执行任意命令。 |
| 向当前会话终端填入建议命令 | `session:terminal-insert` | 仅在用户点击插件按钮时，把经校验、无换行/控制字符的建议命令（≤1024 字节）通过 bracket paste 填入当前插件绑定会话的终端并聚焦；不自动回车、不执行命令、不读取终端内容；全屏程序、断开或跨会话目标拒绝。 |
| 远程命令 | `ssh:execute` | 通过核心 Ops/Policy/Approval/Audit 执行，不直接提供 SSH 连接。 |
| SFTP 读写 | `sftp:read` / `sftp:write` | 通过核心 SFTP 服务执行，并对路径和风险审批。 |
| 隧道管理 | `tunnels:manage` | 复用现有安全确认、监听暴露提示与审计。 |
| 插件私有存储 | `storage:self` | 只能读写本插件的 `plugin_state` 命名空间。 |
| 插件私有密钥 | `secrets:self` | 只能读写 `plugin#<id>#` 前缀，不能读取主机或全局密钥。 |
| 通知 | `notifications` | 只能显示带插件来源的普通通知；不能伪造系统确认框。 |
| 剪贴板 | `clipboard:write` | 只在用户触发插件动作后允许，不后台静默写入。 |
| 外部链接 | `links:open` | 仅允许经过核心验证的 http/https 链接。 |
| 用户选择的本地文件 | `files:selected-read` | 只读取用户通过文件选择器明确授权的路径，不允许遍历目录。 |
| 本机系统指标 | `system:read` | 披露插件会读取本机资源；当前进程模型下属于 OS 权限披露，不是强沙箱。 |
| 外部网络 | `network` | 资产/API 访问披露；该权限不由宿主 API 强制，后续 OS sandbox 才能强约束。 |
| 外部动作审批 | `external-action:request` | 插件提交动作计划，核心审批并审计后发放一次性 lease；插件不能绕过审批执行写操作。 |

网络访问和用户文件系统访问属于进程自身的 OS 权限，无法仅靠 Manifest 阻止。第一版必须在安装时明确这一边界；需要强制网络/文件限制时使用后续 OS sandbox 或 WASM 插件运行时。

## 7. 声明式 UI 与会话工具坞

### 7.1 插件中心

- 主界面顶部栏右侧新增一个 28×28 图标按钮，accessible label 和 Tooltip 为“插件中心”；位置在设置按钮之前或相邻。
- 点击打开独立原生窗口或独立页面，不修改现有设置页导航顺序。
- 顶部提供“市场 / 已安装 / 更新 / 设置”导航；详情页提供权限、配置、日志和版本信息。
- 主程序可在图标上显示更新或错误 badge；badge 只表达状态，点击进入插件中心。
- 插件中心始终是核心功能，不通过插件实现。

### 7.2 插件中心布局

- 市场页：搜索、分类、官方/第三方来源、插件卡片和详情。
- 已安装页：启停状态、活动版本、会话入口、权限、配置、日志、重启、更新和卸载。
- 更新页：可用更新、版本差异、大小、发布说明、发布者、签名状态和新增权限。
- 设置页：插件中心全局配置；首项为代理配置，支持保存、修改和清除代理地址，展示脱敏后的当前状态与校验错误。
- 安装确认：显示插件 ID、发布者指纹、平台、包大小、SHA-256、权限和持久化范围。
- 启用确认：显示后台启动、会话工具入口和宿主能力；默认关闭的权限保持关闭。
- 第三方插件必须显示“未启用强 OS 沙箱”的风险说明；官方插件也遵循相同签名和权限规则。
- 更新发现时只在插件中心和顶部入口显示状态，不自动打开会打断会话的弹窗；自动下载/安装策略由用户配置。

### 7.3 会话工具栏与工具坞

- 会话工具栏继续按现有顺序显示内置工具；插件入口在内置工具之后、分隔符之后显示。
- 只有 Manifest 声明 `session.toolbar` 且插件已启用时才显示插件图标；后台/全局插件不显示。
- 每个插件最多贡献一个会话图标，图标使用插件 Manifest 的 SVG/PNG；没有有效图标时使用名称首字符。
- 图标保持 28×28、accessible label、Tooltip 和 active 状态；错误或更新状态用小点 badge 表示，不改变布局。
- 可见插件数超过可用宽度时，固定保留内置工具并显示“更多插件”按钮；插件顺序按用户固定顺序，其次按 Manifest 优先级和名称稳定排序。
- 点击 `session.dock` 插件图标，把当前窗格 `sessionDockMode` 设置为 `plugin:<pluginID>` 并复用现有右侧工具坞。
- 点击 `menu` 类型图标打开插件动作菜单；点击 `window` 类型只允许后续阶段启动独立窗口。
- 停用、卸载、版本不兼容或进程隔离时立即关闭该插件的工具坞并移除入口；若当前 dock 是插件则回退到最近可用的内置工具。
- 插件工具坞不改变窗格大小计算；继续使用现有 `filePanelW` 与 `sessionDockOpenForKey` 规则。
- 插件工具坞的标题栏与滚动容器常驻，数据刷新使用 MyGo 细粒度响应式绑定原地更新文本、按钮、进度条和表格单元格；结构签名变化时只重建内容区，不重建整个 dock。每个插件 dock 持有独立 `ScrollState`，定时刷新、结构变化和切换工具坞后返回都保持用户滚动位置。
- 插件面板的状态按 `(pluginID, sessionKey)` 保存，关闭再打开时恢复；插件停用后清理对应 UI 状态。

### 7.4 声明式组件协议

插件发送版本化视图树，主程序负责测量、布局、绘制、主题和无障碍：

- 基础容器：`page`、`section`、`row`、`stack`、`grid`、`card`。
- 文本：`text`、`markdown`、`code`、`log`。
- 数据：`list`、`table`、`stat`、`chart`、`tabs`、`status`、`progress`、`badge`；列表项支持最多 4 个右侧 `actions` 按钮列。
- 输入：`form`、`text_input`、`textarea`、`select`、`switch`、`number`。
- 动作：`button`、`toolbar`、`confirm`。
- 状态：`empty`、`banner`、`error`。

规则：

- 插件不能提供任意颜色、字体、绝对像素布局或原生控件类型；组件使用应用字体、主题、焦点环和可访问性。
- 主程序限制视图树节点数、嵌套深度、总文本大小、日志行数和更新频率。
- 插件只能通过标准 RPC 响应按钮/表单事件；不能注册宿主 Go 回调或函数指针。
- Markdown 使用现有安全解析器；链接只能通过 `links:open` 权限打开。
- 表单 Schema 负责校验类型、必填、范围和选项；主程序再次校验，插件不能依赖客户端校验。
- 自定义互动窗口属于 P2：插件可启动独立进程窗口，但主窗口只提供明确的“打开插件窗口”入口，不嵌入第三方 UI。

## 8. 插件更新系统

### 8.1 统一接口

所有生产插件必须声明 `update` 契约。宿主内部统一接口：

```go
type PluginUpdateProvider interface {
    Check(ctx context.Context, req PluginUpdateRequest) (PluginUpdateResult, error)
    Fetch(ctx context.Context, release PluginRelease, target string, dst io.Writer, progress func(downloaded, total int64)) error
}
```

标准 provider 由主程序实现：

- `https-json`：静态或动态 HTTPS JSON 索引。
- `github-release`：GitHub Releases 的标签、平台资产和发布说明。
- `plugin-callback`：调用插件实现的 `plugin.update/check`、`fetch`、`cancel`，适配任意 API。
- `local-directory`：离线目录、内网源和开发包。

### 8.2 标准 JSON API

```json
{
  "schemaVersion": 1,
  "pluginId": "com.example.docker",
  "releases": [
    {
      "version": "1.4.0",
      "channel": "stable",
      "publishedAt": "2026-12-27T00:00:00Z",
      "minHostVersion": "0.1.0",
      "notes": "修复容器列表刷新问题。",
      "artifacts": [
        {
          "target": "linux-amd64",
          "url": "https://plugins.example.com/docker/1.4.0/linux-amd64.zip",
          "size": 4219832,
          "sha256": "sha256:...",
          "signature": "..."
        }
      ]
    }
  ]
}
```

- 请求必须使用 HTTPS；拒绝 URL 用户信息、query/fragment 注入和重定向到非 HTTPS。
- JSON API 可返回 ETag/Last-Modified，缓存但不得把过期缓存当作新的校验依据。
- 索引数据本身不获得信任；主程序仍校验下载包、固定公钥和 Manifest。
- 自定义 HTTP API 可通过标准 provider 适配器或插件 callback 实现，主程序只接受标准候选结构。

### 8.3 Callback 接口

插件可实现版本化 RPC：

```text
plugin.update/check   → PluginUpdateResult
plugin.update/fetch   → 有界二进制流 + progress 事件
plugin.update/cancel  → 取消当前检查或下载
```

`check` 与 `fetch` 请求携带唯一 `operationId`，取消时使用同一 ID 调用 `plugin.update/cancel`；插件应把取消传播到下载或网络请求。

回调返回的 URL、版本、签名和版本说明都视为不可信输入；主程序仍执行所有校验、权限变更确认和原子安装。插件进程不得直接写入正式插件版本目录，也不得直接执行下载的可执行文件。

### 8.4 检查与安装规则

- 主程序按插件配置的 provider 和渠道检查更新，默认全局每日检查、随机抖动、指数退避；插件不能绕过调度器自行高频请求。
- `automaticChecks` 是插件建议值，最终受全局设置和用户单插件开关控制；默认不对第三方新权限静默安装。
- 候选版本必须高于当前活动版本、支持当前平台、满足 `minHostVersion` 和 API 主版本。
- 下载到 `.staging`，限制大小，计算 SHA-256，验证签名、ID、版本、目标和 Manifest。
- 权限相同或减少且用户允许自动更新时才可静默安装；新增权限必须显示 diff 并要求确认。
- 检测到来源或固定发布者公钥不一致、新增权限或新增后台能力时，更新进入需要用户显式确认的状态；后台自动更新与调度器不得自动强制确认或静默安装，拒绝确认时旧版本保持不变。
- 更新只在插件进程空闲或用户确认后切换；先停旧进程，原子移动版本目录，更新 bbolt 活动版本，再启动新版本和握手。
- 新版本启动/握手失败时自动恢复旧版本；连续失败标记 `rolled_back`，不得反复尝试同一版本。
- 插件更新不重启主程序，不影响其他插件、终端会话或主程序 updater。
- 插件更新和主程序更新相互独立；主程序更新只改变核心，不会自动授予插件新权限。

### 8.5 发布者密钥轮换与显式强制确认

- 新版本必须携带旧密钥签名和新密钥签名；旧密钥仍用于验证新信任链。
- 主程序保存 fixed publisher key，不从更新响应直接替换；仅在用户显式强制确认来源/公钥不一致后，才更新固定公钥或来源，并保留旧公钥/旧指纹、审计记录及降级后的信任标签。
- 包内容篡改、Manifest 摘要不符、主签名无效或轮换签名无效属于完整性/签名失败，不是可确认的信任根不一致，即使传入强制确认也必须拒绝。
- 市场索引签名验证失败或索引 `sourceId` 与已配置来源不一致属于市场源完整性边界，不能通过单个插件包的强制确认绕过；强制确认第三方来源的发布者密钥变化不会保留官方或“已验证”标签。
- 删除或轮换密钥必须在插件更新记录中保留审计，并提示用户下一次启动前确认。

## 9. 插件市场与分发

### 9.1 索引和源

- 插件市场首版使用静态签名索引，不要求新增服务端；索引和包可托管在 HTTPS、S3 或公开 GitHub Release。
- 每个索引包含 schema 版本、来源 ID、插件摘要、稳定/预览渠道、平台和包资产；索引必须签名。
- 主程序内置官方源，第三方源必须由用户显式添加并确认来源 URL；不得自动从插件回调写入源。
- 远程下载优先使用插件中心设置的自定义代理；未配置时遵循系统代理环境变量。所有市场索引、插件安装包、更新检查、GitHub 资产与更新包下载共用同一 HTTP 传输，支持 `http`、`https`、`socks5`、`socks5h`，并保持 HTTPS、连接/响应/空闲超时、大小上限和重定向数量上限。代理配置保存后立即生效，无需重启；代理密码等敏感凭据不得写入日志或错误信息，状态仅显示脱敏地址。
- 私有仓库或无公开索引时不展示市场结果；客户端不能把 GitHub Token 或个人凭据写入插件清单、日志、URL 或本地缓存。
- 市场搜索、分类和排序首版在客户端完成，索引大小有硬上限；服务端 API 只需返回同一 schema。
- 市场索引签名校验、索引 `sourceId` 与已配置来源一致性属于市场源完整性边界；索引或条目校验失败时不得展示为可安装，单个插件包的显式强制确认不能绕过这些校验。

### 9.2 安装包

- 市场按 `os-arch` 提供单独包；没有当前目标包的插件显示不可用，而不是下载其他平台二进制。
- 官方插件和第三方插件使用同一验证路径；官方身份只是展示和默认信任策略，不放宽签名/解包规则。
- 离线安装从用户选择的安全文件读取；必须完成相同签名、权限和压缩包检查。
- 下载、安装、启用、更新、回滚和卸载都写本地日志；不记录明文凭据、插件密钥、完整敏感配置或任意 stderr 内容。

### 9.3 官方内置示例插件的定义与打包

本设计中的“内置官方插件”表示：源码在当前仓库 `plugins/` 中、由项目维护、随 mterm 发行包一起提供、默认处于禁用状态，并在插件中心显示为官方来源。它**不表示**把插件 Go 包静态链接进主程序可执行文件。

推荐仓库结构：

```text
plugins/
  README.md
  k8s/
    go.mod
    cmd/mterm-plugin-k8s/main.go
    internal/...
    manifest.json
  system-monitor/
    go.mod
    cmd/mterm-plugin-system-monitor/main.go
    internal/...
    manifest.json
```

- 每个官方插件是独立 Go module，只依赖公开 `pkg/pluginapi/v1`；Kubernetes client-go 和系统指标库只能出现在插件自己的 `go.mod` 中，不得污染主程序依赖图。
- 官方插件使用单独的官方插件发布者密钥签名，构建产物为当前平台 `.mterm-plugin` 包；主程序不导入 `plugins/*`。
- 发行构建把官方插件包作为签名资源存放在应用资源的 `plugins/official/<os>-<arch>/` 中。安装包包含这些文件，但主程序可执行文件不链接其代码。
- 插件中心在首次启动时读取内置包清单，显示“内置官方、未安装/未启用”，用户完成签名和权限确认后才解包到用户插件目录。
- 用户卸载内置插件后保留“可重新安装的内置包”记录，不在下次启动时自动恢复；更高版本应用只能提示候选，不得自动启用。
- 官方插件另设更新源。内置包是离线基线；更高版本内置包可作为更新候选，但新增权限必须展示差异并等待用户明确确认，不得自动授予，也不得静默启用；主程序升级不得把用户已更新的插件降级回内置版本。
- 官方插件升级必须通过同一签名、权限、兼容性、原子切换和回滚流程，不能因为是内置包而跳过。

### 9.4 官方 Kubernetes 插件方案

首个运维示例是 `io.github.xuthus5.mterm.plugins.k8s`，详细设计见 [`plugin-official-k8s-design.md`](plugin-official-k8s-design.md)。

- 运行形态：独立无界面/声明式 UI 后端进程，`activation=lazy`，在启用后显示会话工具栏 K8s 图标，点击打开右侧 dock。
- 数据来源：`scope=current-session`；在当前 SSH 会话中由主程序按固定只读白名单通过该窗格的既有 SSH 传输调用远端 `kubectl`，使用远端用户的 kubeconfig；只有本地 Shell 会话才由插件使用 `client-go` 读取显式选择的本地 kubeconfig。
- 远端只读边界：仅允许 contexts、list、get、有限 logs；资源白名单不含 Secret，不接受任意 raw/exec/write 参数；远端错误显示原因且绝不静默回退本地 kubeconfig。
- P0 只读：context、namespace、nodes、deployments、statefulsets、daemonsets、jobs、cronjobs、pods、services、ingresses、events 和资源摘要。
- 不读取 Kubernetes `Secret` 内容、不显示 ServiceAccount Token、不把 kubeconfig 私钥或客户端证书写入日志/state。
- 资源变更（scale/restart/cordon/delete）属于 P1：必须先通过宿主外部动作审批/审计接口，再由插件调用集群 API；P0 不暴露写操作。
- 主程序只保留声明式表格、状态卡片、刷新、过滤、详情和审批容器；K8s 类型和 client-go 不进入主程序。

### 9.5 官方系统资源插件方案

第二个示例是 `io.github.xuthus5.mterm.plugins.system-monitor`，详细设计见 [`plugin-official-system-monitor-design.md`](plugin-official-system-monitor-design.md)。

- 运行形态：独立进程，`activation=lazy`，`scope=current-session`；每个 SSH 会话在右侧 dock 显示该远端主机的资源，本地 Shell 会话才显示本机资源。
- 数据来源：SSH 会话由主程序使用固定只读 Linux 探针采集 CPU、内存/交换区、load/uptime、磁盘、网络和进程摘要，插件通过 `host.session.system.snapshot` 绑定该窗格；本地 Shell 使用插件内跨平台纯 Go 采集器，不调用插件提供的远程命令。
- P0 只读：总览、CPU/内存/磁盘/网络卡片、可搜索排序的进程表；无提权、无进程终止。
- 采样只在面板可见时按配置间隔运行，面板隐藏后暂停；插件进程只保留短窗口历史用于 sparkline，历史长度有上限。
- SSH 会话断开或缺少权限时显示明确状态并停止轮询，绝不把本机指标冒充远端数据；重连后通过当前窗格会话刷新。
- 权限受限或平台没有对应指标时显示“当前权限不可用”，不得弹出管理员授权或阻塞其他指标。
- 主程序只提供声明式 UI 组件，不导入系统指标依赖。

### 9.6 进一步核心减重的候选

核心包固定包含 MyGo 主窗口、工具栏、设置页、会话工具坞、插件中心、bbolt、凭据服务、主机/分组/会话、SSH、终端、SFTP、传输、隧道和主机密钥校验。K8s 与系统资源插件先证明插件分发和 UI 路径，以下能力在插件协议稳定后按收益迁移：

- 模型协议提供商的后端调用（`AssistantModelPort`），保留 AI 助手 UI 在核心。
- MCP Server 适配器的独立 worker；主程序只保留工具/策略/审批端口。
- 外部集成、云存储、密钥库、导入器和低频工具后端。
- 大型第三方 UI 功能只提供独立插件窗口，不作为主程序内置界面代码。

不拆分：

- SSH 连接管理、终端网格、会话切换、SFTP/传输实时流和隧道生命周期。
- 任何会改变主程序认证、审计或更新信任根的核心安全逻辑。

每个候选拆出前先记录主程序大小、包大小、启动内存和协议成本；如果拆出导致的重复运行时成本大于主程序节省量，则保留核心。
## 10. 兼容、失败与安全模型

### 10.1 版本兼容

- 插件 API 使用 `mterm.plugin/v1`；主程序对未知主版本显示明确不兼容错误，不尝试最佳努力加载。
- Manifest schema、RPC envelope、UI 组件和 update schema 分别版本化。
- Host 提供向后兼容的 v1 字段；新增字段必须可忽略，删除或语义变化才升级主版本。
- 插件推荐最低主机版本，但主程序仍以自身 API 兼容性和权限校验为准。

### 10.2 权限与审计

- 权限默认拒绝，新增权限需要用户明确确认；插件更新期间权限集合只能由核心修改。
- 插件的工具调用必须进入现有 `PolicyService`、`ApprovalService`、`AuditService`；审计至少包含插件 ID、版本、包摘要、工具名、脱敏参数、目标、策略结果、状态和耗时。
- 插件不能读取其他插件的配置或凭据；不能修改主程序 updater、插件源、主程序策略或插件权限。
- 远端会话只读能力由宿主固定探针和参数白名单执行，不经由任意远端命令接口；仍要求 `session:context` 与对应只读权限，绑定插件当前已连接的窗格，并受限流审计。权限拒绝始终记录，成功与普通错误按插件/方法/目标/状态每分钟去重摘要。
- 插件进程崩溃不能导致主窗口崩溃；插件协议异常、超大帧、异常 UTF-8、非法 token、恶意压缩包和路径攻击都必须变成可恢复错误。
- 主程序日志不拼接插件 stderr 的原始秘密；错误正文先经过 `security.Redact` 并截断。

### 10.3 用户可见状态

- 插件中心区分：已安装未启用、启动中、运行中、已停止、更新可用、待确认权限、正在更新、启动失败、隔离、已回滚、不兼容。
- 会话图标只显示启用且可交互的插件入口；失败或隔离插件不显示可点击入口，插件中心保留诊断。
- 更新失败不改变当前运行版本；用户可以选择重试、查看日志、禁用或回滚。
- 插件操作取消后不得继续执行远端命令；已经提交的远端副作用必须在事件日志中明确状态。

## 11. 实施阶段

### 阶段 0：协议与基础

- 写出 Manifest/package/signature/update schema 的版本化文件。
- 定义 `internal/domain/plugin`、application 端口和 bbolt schema 5。
- 建立安全解包、签名、版本比较、状态机和单元测试。

### 阶段 1：最小可用插件中心

- 插件中心顶部入口、市场/已安装页、权限确认、启用/停用/卸载。
- 子进程监督、JSON-RPC 握手、健康检查、取消和崩溃隔离。
- 声明式会话面板和会话工具栏图标；离线安装本地官方插件包。
- 同步实现官方系统资源插件作为首个内置示例：它依赖最少，用独立模块验证打包、启停、dock、lazy 采集和本机权限说明。

### 阶段 2：K8s 示例与更新分发

- 实现官方 Kubernetes 插件，验证 kubeconfig 配置、集群上下文、声明式资源列表/详情、分页、错误映射和只读权限边界。
- `PluginUpdateProvider`、HTTPS JSON、GitHub Release、callback、本地目录。
- 全局/单插件检查策略、更新确认、权限 diff、暂存、回滚和更新状态 UI。
- 签名市场索引和多来源管理；CI 生成并签名插件包。

### 阶段 3：核心减重

- 先把一个边界清晰的可选后端（优先 AI model provider 或 MCP Server）迁移成官方插件。
- 对比拆分前后主程序、插件包、安装包大小和启动内存。
- 在体积收益明确后再迁移下一个模块；核心连接、终端和传输不拆。

### 阶段 4：增强隔离

- 自定义插件窗口、插件注册表服务、商业许可和 OCI/企业源。
- 需要不可信第三方强隔离时，增加 WASM 纯计算运行时或各平台 OS sandbox；在此之前不宣称插件具有强沙箱。

## 12. 默认行为摘要

- 新安装 mterm 的插件中心入口始终存在；随发行包提供官方 K8s 与系统资源示例插件包，但默认禁用；第三方插件默认未安装。
- 插件安装后默认禁用；启用后才会注册工具、页面和会话入口。
- 会话插件图标只在提供 `session.toolbar` 的插件启用后出现，并占用工具坞；后台插件无图标。
- 插件默认没有权限；敏感权限逐项展示并授权，权限变化需要再次确认。
- 插件不能读取主机原始凭据或直接访问数据库；所有能力通过带权限的核心端口代理。
- 插件更新默认检查、手动确认安装；不自动安装新增权限，不让插件修改主程序更新。
- 插件记录和密钥分别保存在 bbolt `plugins`、`plugin_state`、`credentials`；插件二进制只放在用户数据目录。

## 13. 待确认事项

以下决策影响第一阶段实现范围；第 2、4 项已由产品确认，其余以推荐默认值写入方案：

1. 第一版只支持声明式 UI；自定义原生窗口放到阶段 4。
2. **已确认**：官方和第三方插件使用独立于主程序的插件发布者密钥，绝不复用主程序更新私钥；第三方首次安装采用用户确认并固定发布者公钥的 TOFU 信任模型。
3. 市场首版使用签名静态索引，不新建服务器；当前私有 GitHub 仓库不能作为匿名更新源。
4. **已确认**：官方插件在仓库 `plugins/` 中作为独立模块构建并随发行包分发，但默认禁用且不静态链接进主程序；系统资源插件作为阶段 1 示例，K8s 插件作为阶段 2 示例。
5. 第三方插件默认只提示更新，不自动安装；用户可在插件中心显式开启自动更新。
