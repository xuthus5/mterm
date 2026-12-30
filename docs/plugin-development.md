# mterm 运行时插件开发指南

本文描述 `mterm.plugin/v1` 的公开开发接口。协议类型定义位于 [`pkg/pluginapi/v1`](../pkg/pluginapi/v1)，官方示例位于 [`plugins/`](../plugins/)。运行时插件是独立可执行进程；不要使用 Go `plugin.Open`，也不要导入 `mterm/internal`、bbolt、MyGo UI、SSH/SFTP 适配器或主程序凭据实现。

## 1. 能力边界

主程序只向插件提供以下能力：

- 进程隔离与监督：独立进程、stdin/stdout 换行分隔 JSON-RPC 2.0、stderr 有界日志、超时/取消、崩溃退避和隔离；
- 权限代理：主机摘要、会话摘要、当前 SSH 会话的只读系统指标与 Kubernetes 查询、远程命令、SFTP、隧道、插件私有状态/密钥、通知、剪贴板、外部链接、用户选择文件和外部动作审批；
- 声明式 UI：插件返回数据视图树，宿主负责测量、布局、主题、字体、焦点环和无障碍；
- 统一更新：主程序检查候选、下载、校验签名、确认权限、原子切换和回滚，插件不得自行替换正式安装目录。

Manifest 权限是宿主能力披露和宿主 API 授权边界，不是对子进程全部文件/网络访问的强制沙箱。插件进程仍以当前用户 OS 权限运行；需要强隔离时应将不可信插件放到后续 OS sandbox 或 WASM 运行时中。

## 2. 包与 Manifest

插件发布包是当前目标平台的 ZIP（扩展名 `.mterm-plugin`），根目录必须包含：

```text
manifest.json
signature.json
config.schema.json        # Manifest.config 声明时
bin/<executable>[.exe]    # Manifest.runtime.binary
assets/<icon>.svg|png     # Manifest.entries[].icon 声明时
README.md
LICENSE
```

`manifest.json` 关键字段：

```json
{
  "schemaVersion": 1,
  "apiVersion": "mterm.plugin/v1",
  "id": "com.example.docker",
  "name": "Docker",
  "version": "1.4.0",
  "publisher": "Example Studio",
  "target": "linux-amd64",
  "minHostVersion": "0.1.0",
  "runtime": { "binary": "bin/mterm-plugin-docker", "activation": "lazy", "healthTimeoutMs": 3000 },
  "permissions": ["hosts:read", "ssh:execute"],
  "entries": [{
    "id": "containers", "location": "session.toolbar", "label": "Docker",
    "icon": "assets/icon.svg", "surface": "session.dock", "scope": "current-session", "priority": 100
  }],
  "config": { "schema": "config.schema.json" },
  "update": {
    "apiVersion": "mterm.plugin-update/v1", "provider": "https-json",
    "url": "https://plugins.example.com/docker/index.json", "channel": "stable",
    "automaticChecks": true, "automaticInstall": false
  }
}
```

规则摘要：

- `id` 使用稳定的反向域名格式，小写字母、数字、点、连字符，最长 96 字节；
- `version` 与 `minHostVersion` 使用 SemVer 2.0；更新比较不按字符串字典序；
- `apiVersion` 必须精确等于 `mterm.plugin/v1`；未知主版本直接拒绝；
- `target` 只能是 `linux|windows|darwin` × `amd64|arm64`，市场只选择当前目标；
- `activation` 只允许 `lazy` 或 `background`；`background` 插件不得声明入口；
- 每个插件最多一个 `session.toolbar` 入口；支持 `session.dock`、`menu` 和独立插件窗口；
- `scope=current-session` 将面板绑定到打开它的窗格；`scope=application` 不接收主机摘要，也不会收到 `session.remote=true`；
- `permissions` 只能使用已知权限枚举，未知权限拒绝；权限默认不授予；
- 生产 Manifest 必须声明合法 `update` 契约，不能省略 provider 静默跳过更新；
- 未知 Manifest 字段会被忽略以便 v1 向后兼容，未知枚举、越界路径和控制字符会被拒绝。

### 权限

| 权限 | 语义 | 风险 |
|---|---|---|
| `hosts:read` | 读取脱敏主机摘要 | 低 |
| `session:context` | 读取插件入口传入的当前会话元数据 | 低 |
| `session:system-read` | 由主程序固定只读探针读取当前已连接 SSH 会话的系统指标 | 中 |
| `session:k8s-read` | 由主程序固定只读白名单通过当前 SSH 会话查询 Kubernetes 资源 | 中 |
| `ssh:execute` | 通过核心 Ops/Policy/Approval/Audit 执行远端命令 | 高 |
| `sftp:read` / `sftp:write` | 通过核心 SFTP 服务读写远端文件 | 中 / 高 |
| `tunnels:manage` | 通过核心确认和审计管理隧道 | 高 |
| `storage:self` | 仅读写本插件 `plugin_state` namespace | 低 |
| `secrets:self` | 仅读写 `plugin#<id>#` 凭据命名空间 | 中 |
| `notifications` | 显示带插件来源的通知 | 低 |
| `clipboard:write` | 仅用户触发动作写入剪贴板 | 中 |
| `links:open` | 仅用户点击后打开 http/https 链接 | 中 |
| `files:selected-read` | 读取用户显式选择的本地文件 | 中 |
| `system:read` | 披露本机资源指标读取 | 中 |
| `network` | 披露外部网络访问（首版不强隔离） | 中 |
| `external-action:request` | 提交外部动作计划，由宿主审批并发放一次性 lease | 高 |
| `session:terminal-insert` | 仅将无换行/控制字符的建议命令填入当前插件会话终端，不自动回车或执行 | 中 |

风险等级由宿主定义，插件不能通过请求参数、自报字段或 `Tools` 元数据降低风险。

## 3. 进程协议

### 3.1 帧与握手

stdin/stdout 使用换行分隔 JSON-RPC 2.0，每帧不超过 4 MiB，必须是合法 UTF-8 且一行只能有一个 JSON 值。stdout 只能写协议帧；stderr 仅作为日志，由宿主脱敏、限速、截断并环形保存。

1. 宿主发送 `plugin.initialize`，参数是 `InitializeParams`（宿主版本、插件 ID/版本、平台、locale、已授予权限、配置、声明入口、宿主方法和协议限制）。
2. 插件返回 `InitializeResult`，其中 `apiVersion`、`pluginId`、`pluginVersion` 必须匹配 Manifest，`entries` 必须与 Manifest 声明完全一致，`healthy` 必须为 `true`。
3. 宿主发送 `plugin.initialized` 通知。
4. 之后支持 `plugin.health`、`plugin.ui.call`、`plugin.cancel`、`plugin.shutdown`；更新 callback 插件还支持 `plugin.update/check`、`plugin.update/fetch`、`plugin.update/cancel`。检查与分块下载请求都会携带 `operationId`，取消时主程序用同一个 `operationId` 调用 `plugin.update/cancel`。

宿主发送的请求 ID 是单调整数；插件必须原样回传。取消通知参数为 `{"id": <请求ID>, "method": "<方法>"}`。插件应把取消传播到正在进行的采样、Kubernetes API 或下载任务。

协议是双向的：插件在处理 `plugin.ui.call` 时可以同时向宿主发送 `host.*` 请求。宿主响应与宿主发来的请求共用同一条 stdout 帧流，按 JSON-RPC 帧结构区分。公开 `HostClient`（`pluginapi.NewHostClient`）负责在唯一 stdout 上串行化写帧、按 ID 多路复用等待响应，并在上下文取消时发送 `plugin.cancel` 通知；插件应使用它而不是直接并发写 stdout。

### 3.2 宿主 API

插件通过宿主请求调用以下方法（宿主逐项检查当前已授予权限）：

```text
host.hosts.list           host.session.get
host.session.system.snapshot   host.session.kubectl
host.session.terminal.insert
host.storage.get          host.storage.set          host.storage.delete      host.storage.list
host.secrets.get          host.secrets.set          host.secrets.delete
host.notify               host.clipboard.write      host.links.open
host.ssh.execute          host.sftp.read            host.sftp.write
host.tunnels.list         host.tunnels.start        host.tunnels.stop
host.action.request       host.action.complete
```

缺少权限返回 JSON-RPC 错误码 `-32003`，错误 `data.reason` 为 `permission_denied`（公开常量 `HostErrorCodePermissionDenied`、`HostErrorReasonPermissionDenied`）。插件应把该错误与上游集群 RBAC/Forbidden 区分开，显示 `Permission required`，不得改用本地数据源或本地配置。通知、剪贴板和外部链接还必须发生在宿主发起的用户可见 UI 调用期间；后台静默调用会被拒绝。插件不能访问 `host.updater.*`、`host.policy.*`、`host.credentials.*`、`host.database.*` 或其他插件状态。外部动作必须通过 `host.action.request` 获得用户审批的一次性 lease，执行完成后调用 `host.action.complete`，失败不得自动重试。

`host.session.system.snapshot` 与 `host.session.kubectl` 只服务当前已连接的 SSH 会话，必须同时拥有 `session:context` 和对应只读权限：

- 请求只携带插件入口收到的 `sessionKey`；宿主从自身保存的会话绑定中解析 `hostId` 与窗格，不信任插件提供的任意主机或命令。
- 系统快照由宿主固定只读探针采集，Kubernetes 查询只接受 `contexts`、`list`、`get`、`logs` 和固定资源白名单；Secret、raw、exec、delete、apply 等请求直接拒绝。
- 远端返回经大小上限、UTF-8、控制字符和脱敏处理；失败返回结构化 `reason`（如 `session_disconnected`、`kubectl_missing`、`kubectl_forbidden`），插件必须显示远端不可用状态，不得静默改用本地数据。
- 本地 Shell 会话没有 SSH 传输；需要本机数据的插件应检测 `SessionInfo.remote == false` 后使用自己的本机实现，而不是请求上述宿主方法。

`host.session.terminal.insert` 同时服务已绑定的本地 Shell 与远端 SSH 会话，必须同时拥有 `session:context` 与 `session:terminal-insert`。请求只包含 `sessionKey` 与建议命令文本；宿主校验当前插件确已绑定该会话窗格、远端会话仍连接、终端存在且不处于 alternate screen，文本必须为合法 UTF-8、最长 1024 字节且不含任何控制字符或换行。宿主只调用 `Terminal.Paste`（bracketed paste）并聚焦终端，绝不自动发送回车，因此命令仍需用户检查后主动执行；失败返回 `terminal_unavailable`、`terminal_busy`、`session_mismatch`、`session_disconnected` 或 `invalid_text`。宿主审计只记录文本长度与会话信息，不记录完整命令。

## 4. 声明式 UI

`plugin.ui.call` 的参数是 `UIRequest`：`action` 为 `open`、`event` 或 `config`；`entryId` 标识 Manifest 入口；`session` 只包含宿主显式传入的当前会话元数据，不包含终端缓冲区。`session.remote` 表示当前窗格是否为 SSH 会话：即使插件未获授 `session:context` 导致 `hostId`/`hostName`/`connected` 被剥离，`remote` 仍会保留，插件据此避免把远端会话误判成本机。返回值是 `UIResponse`，其中 `view` 是声明式 `View` 树。

支持的组件：`page`、`section`、`row`、`stack`、`grid`、`card`、`stat`、`chart`、`tabs`、`text`、`markdown`、`code`、`log`、`list`、`table`、`status`、`progress`、`badge`、`form`、`text_input`、`textarea`、`select`、`switch`、`number`、`button`、`toolbar`、`confirm`、`empty`、`banner`、`error`。

宿主在面板可见期间按 `RefreshMs` 发送 `event.kind="refresh"`；用户点击按钮或提交表单时发送 `event.kind="action"` 并携带 `action` 与 `value`。按钮使用 `actionId` 时，宿主会把表单值包装进 `value`；使用 `method` 时，宿主直接以 `method` 作为 action、以 `methodArgs` 作为 `value`。只有用户动作调用期间的宿主通知/剪贴板请求会被视为交互式，定时刷新不授予交互式宿主能力。

刷新返回 `View` 快照时，宿主会按结构签名对比：组件类型、层级、表单选项和表格列不变时，只在原节点上更新文本、状态、进度、按钮标签/禁用态和表格单元格，不重建整个 dock，也不会重置滚动位置。新增/移除组件或列定义变化时只重建内容区，并使用 `ScrollState` 保留滚动位置；插件应保持稳定的组件结构与列定义以减少局部重建。插件无需实现额外的增量协议。

限制：最多 1000 节点、24 层嵌套、64 KiB 文本、500 个列表项、32 列、256 个子节点、60 个趋势点、4 条图表序列、32 个页签、每个列表项最多 4 个操作按钮。组件不能指定颜色、字体、任意像素布局或原生控件；宿主统一使用应用字体、主题、焦点环、列表裁剪和 Tooltip。`grid` 默认按 138 DIP 最小列宽自适应排成多列，`gridColumns` 可显式指定 1–8 列；`stat` 绘制指标卡（`label`、`text`/`value`、`description`、`hint`、`tone`、`progress`/`total`、`values` sparkline）；`chart` 绘制多序列折线与渐变面积图，`series` 最多 4 条、每条最多 60 点，`format` 支持 `number`、`percent`、`bytes`、`rate` 并用于坐标轴与图例数值格式化，`min`/`max` 可固定纵轴范围；`tabs` 绘制横向滚动页签条，`value` 为当前页签，每个页签可带 `label`、`badge`、`tone`、`actionId` 与 `disabled`；列表项可用 `actions` 提供固定宽度右侧操作列，点击时宿主把所属 `itemId` 放进标准动作事件。`progress.values` 与 `stat.values` 会按当前主题绘制有界 sparkline。语义颜色只能通过 `tone`（`success`、`warning`、`danger`、`accent` 等）选择，不能传入任意颜色。列宽、趋势值、动作参数和禁用状态都会被宿主再次校验。动作只能通过 `ActionID`/`Method` 返回标准 `UIEvent`，未知动作会被拒绝。`RefreshMs` 在 500–600000 ms 之间；仅当面板可见时宿主才刷新，切换工具坞、切换窗格、最小化或隐藏窗口会暂停定时器、取消请求并在恢复后刷新。

配置 Schema 支持 JSON Schema 的有界子集：根必须是 `object`，`additionalProperties: false`，字段类型 `string|integer|number|boolean`，并支持 `required`、`default`、`enum`、`minimum`、`maximum`、`minLength`、`maxLength`、`pattern`、`secret`。宿主自动生成表单并再次校验；插件必须把配置看作不可信输入。

Markdown 只使用宿主安全解析器；链接只能在用户点击且插件拥有 `links:open` 时通过 http/https 打开，HTML/脚本不执行。

## 5. 更新契约

生产插件必须声明 `mterm.plugin-update/v1`。主程序按 Manifest 的 `provider` 调用内部统一接口：

- `https-json`：标准 `schemaVersion=1` 更新索引，支持 ETag/Last-Modified、HTTPS 重定向限制、超时和大小上限；
- `github-release`：按仓库、`tagPrefix`、`assetPattern` 与当前平台资产查找稳定/预发布版本；
- `plugin-callback`：通过 RPC `plugin.update/check`、`fetch`、`cancel` 获取有界分块；
- `local-directory`：离线目录中的 `index.json` 或 `.mterm-plugin` 包，用于本地开发与内网。

主程序执行的市场索引、插件包安装、`https-json`/`github-release` 更新检查、GitHub 资产及更新包下载统一使用插件中心设置的自定义代理；未配置时跟随系统代理环境变量。`plugin-callback` 的网络请求由插件进程自行发起，主程序不会把可能包含凭据的宿主代理配置注入第三方子进程；回调返回的下载内容仍由主程序重新校验签名、摘要和大小。

标准索引结构：

```json
{
  "schemaVersion": 1,
  "pluginId": "com.example.docker",
  "releases": [{
    "version": "1.5.0", "channel": "stable", "publishedAt": "2026-12-27T00:00:00Z",
    "minHostVersion": "0.1.0", "notes": "Fixes ...",
    "artifacts": [{
      "target": "linux-amd64", "url": "https://plugins.example.com/docker-1.5.0-linux-amd64.mterm-plugin",
      "size": 4219832, "sha256": "sha256:...", "signature": "embedded-package"
    }]
  }]
}
```

更新源只是候选来源：下载后主程序仍会验证大小、SHA-256、固定发布者公钥签名、插件 ID、版本、目标平台和 Manifest 摘要（索引或 callback 提供 `manifestDigest` 时强制比对）。更新默认只检查不自动安装；新增权限或新增后台能力必须展示权限 diff 并等待用户确认，拒绝时旧版本保持不变。若候选包自身签名/摘要有效但来源或固定发布者公钥与本地记录不一致，默认拒绝并在确认框展示 mismatch；后台自动更新不会自动强制确认，只有用户显式勾选强制确认后才能更新并写 `trust_override` 审计。新版本在 staging 验证后原子切换；启动/握手失败自动回滚到上一版本且只通知一次。网络错误、429/5xx 有有界退避，调度器会按退避时间真正重试，但不会无限重试。

主程序内置的官方插件包同样遵循上述规则：更高版本可以作为更新候选，但新增权限必须通过更新确认对话框逐项批准；调度器和自动安装路径在检测到权限扩张时只会等待确认，不会自动授权。

## 6. 签名、信任与发布

- 发布者使用独立 Ed25519 密钥对；主程序 updater 私钥、官方插件发布者私钥、官方市场索引私钥彼此独立。
- 第三方首次安装显示发布者名称、公钥指纹并要求用户确认，随后将公钥固定到安装记录；更新默认必须由同一固定公钥签名。
- 官方插件由主程序内置官方发布者公钥验证；市场索引由独立官方市场公钥签名。市场“已验证”徽章不替代本地固定公钥。
- 签名覆盖协议版本、插件 ID/版本、目标平台、Manifest 摘要、内容摘要与发布者公钥；包摘要和大小由市场/更新索引与安装流程再次核对。
- 密钥轮换包必须由新密钥签名并由旧固定密钥 countersign，否则默认拒绝；若包自身签名/摘要有效但来源或固定公钥不一致，只能由用户在确认框主动勾选显式强制确认后覆盖，并保留旧值、降级为第三方信任及记录审计。内容/Manifest 篡改、无效主签名或无效轮换签名永远不可通过强制确认绕过；市场索引签名/来源 ID 完整性校验也不可绕过。
- 包内可执行文件必须在 `bin/`，解压前校验路径、类型、大小、深度、压缩比、JSON/SVG/PNG 资源和控制字符；拒绝 `..`、绝对路径、盘符、UNC、符号链接、硬链接、设备节点和 Windows 保留名。
- 发布脚本 `scripts/build-official-plugins.sh` 需要环境变量 `MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY` 与 `MTERM_OFFICIAL_MARKET_PRIVATE_KEY`；私钥不得提交到仓库。

## 7. 本地开发流程

```sh
# 生成开发用 Ed25519 密钥（不在仓库内保存私钥）
go run ./cmd/mterm-plugin-keygen -o /secure/path

# 在插件自己的 module 内开发和测试
(cd plugins/system-monitor && go test ./...)
(cd plugins/k8s && go test ./...)

# 构建独立二进制（无 cgo）
(CGO_ENABLED=0 go build -o /tmp/mterm-plugin-docker ./cmd/mterm-plugin-docker)

# 构建当前平台或全部六个平台的官方签名包与索引
MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY="$(cat /secure/path/mterm-official-plugin.key)" \
MTERM_OFFICIAL_MARKET_PRIVATE_KEY="$(cat /secure/path/mterm-official-market.key)" \
go run ./cmd/mterm-plugin-pack -targets linux/amd64 -output dist/official-plugins -resources resources \
  -asset-base-url https://github.com/xuthus5/mterm/releases/download/v0.0.2

# 本地宿主通过环境变量覆盖内置官方市场源或指定内置插件包目录
MTERM_PLUGIN_MARKET_URL=https://example.com/plugin-market-index.json \
MTERM_PLUGIN_BUNDLED_DIR=/path/to/signed/packages \
go run ./cmd/mterm
```

宿主开发/测试使用 `internal/infrastructure/plugins/testdata/fakeplugin`，它不写真实凭据、不发起真实网络，只通过标准协议实现握手、声明式 UI、宿主 API 和 callback 更新。`panic`、畸形帧、重复响应 ID、超大帧、危险压缩包和协议超时必须成为结构化错误，不得导致主进程崩溃。

## 8. 兼容性与迁移

- v1 添加字段时，插件和宿主都必须忽略未知字段；不能依赖字段顺序或额外 JSON 字段。
- 当前 v1 新增的 `SessionInfo.remote`、`host.session.system.snapshot`、`host.session.kubectl`、`host.session.terminal.insert`、`grid`/`stat`/`chart`/`tabs` 与列表项 `actions` 均为可忽略的向后兼容扩展；旧宿主会返回 `method_not_found` 或拒绝未知组件，插件应显示不可用而不是回退错误的数据源或执行危险替代操作。
- 删除字段、改变已有字段语义、改变 RPC 方法或 UI 组件约束时升级主版本，不进行最佳努力加载。
- `minHostVersion` 建议使用当前应用最低版本；宿主升级时不会自动授予新增权限，也不会自动把内置官方插件降级到更旧版本。
- 官方内置包随应用资源分发但默认禁用；用户手动安装/启用后才激活。卸载后可从内置包重新安装，但不会在下次启动时自动恢复。
- 更新失败保留当前版本并可重试/回滚；不得通过更新源修改主程序 updater 配置或主程序信任根。
