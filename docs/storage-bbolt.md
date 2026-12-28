# mterm bbolt 存储设计

状态：已落地（schema version 5）

适配器：`internal/infrastructure/store/bbolt`  
唯一结构化数据文件：`<UserData>/mterm.db`

## 1. 边界与文件

`mterm.db` 是 mterm 唯一的结构化存储。应用不再读取、迁移或创建旧的
`mterm.json`、`history.json`、`window-state.json`、`.bak` 或
`.before-restore` 文件，也不提供资产导出、导入或配置备份/恢复。

以下文件独立于 bbolt，保持原有文本/进程语义：

| 文件 | 用途 |
|---|---|
| `<UserData>/known_hosts` | OpenSSH 兼容主机密钥，只读兼容 `~/.ssh/known_hosts` |
| `<UserData>/mterm.log` | 1 MiB × 3 轮转诊断日志 |
| `<UserData>/session-running` | 正常/异常退出检测标记 |
| `~/.ssh/*` | 私钥和公钥文件，bbolt 只保存路径索引与公钥元数据 |

目录权限为 `0700`，数据库文件权限为 `0600`。`Open` 会创建目录、设置权限，
并以 2 秒文件锁超时打开 bbolt，避免与另一个 mterm 进程并发写同一数据库。

## 2. Schema 与迁移

- 当前 `SchemaVersion = 5`，记录在 `meta/schema_version`。
- 打开时先检查版本再创建 bucket：高于当前版本返回 `ErrFutureSchema`，且不修改文件。
- 非法版本值（非整数、负数或空值）返回 `ErrCorrupt`。
- 较旧版本通过 `migrateTx` 按升序执行 Go 迁移函数：`0 -> 1` 补齐初始化 bucket，`1 -> 2` 新增 `tunnels` bucket，`2 -> 3` 新增 `audit` bucket，`3 -> 4` 新增 `macro_groups` bucket 并把未分组宏迁移到默认宏分组，`4 -> 5` 新增运行时插件的 `plugins` 与 `plugin_state` bucket，不修改既有主机、凭据、设置、历史或审计数据。
- bbolt 迁移与旧 JSON 无关；旧 JSON 数据不导入。
- 缺失 bucket、损坏数据库文件或无法解码的 JSON 值返回 `ErrCorrupt`，不静默重置。

## 3. Bucket 布局

| Bucket | Key | Value |
|---|---|---|
| `meta` | `schema_version` | 十进制 schema 版本 |
| `meta` | `active_tab` | 活动标签索引 |
| `meta` | `history_seq` | 单调递增历史序号 |
| `meta` | `history_count` | 当前历史条目数（追加/裁剪同事务维护） |
| `meta` | `default_group_seeded` / `macro_default_group_seeded` | 会话分组与宏分组的默认分组一次性预置标记 |
| `hosts` | `hostID` | `model.Host` JSON |
| `groups` | `groupID` | `model.Group` JSON |
| `identities` | `identityID` | `model.Identity` JSON（不含私钥内容） |
| `identity_paths` | 规范化路径 | `identityID` 字符串索引 |
| `sessions` | 8 字节大端位置 | `model.SessionRecord` JSON |
| `macros` | 8 字节大端位置 | `model.Macro` JSON（`groupId` 指向 `macro_groups`） |
| `macro_groups` | `groupID` | 宏分组 `model.Group` JSON |
| `history` | 8 字节 UnixMilli + 8 字节序号，大端 | `model.HistoryEntry` JSON |
| `credentials` | `hostID#password` / `hostID#passphrase`、`mcp#server_token`、`assistant#provider#<id>#api_key`、`plugin#<id>#<key>` | 原始凭据字节（当前明文） |
| `settings` | `ui` / `terminal` / `connection` / `security` / `transfer` / `shortcuts` / `mcp` / `ai-assistant` | 对应设置分组 JSON |
| `audit` | 8 字节大端位置 | `model.AIAuditRecord` JSON（脱敏，保留策略在写入时裁剪） |
| `window_state` | 窗口 `StateKey` | `mygo.WindowState` JSON（保留 Windows 像素字段） |
| `tunnels` | `tunnelID` | `model.TunnelProfile` JSON（不含运行态监听与快照） |
| `plugins` | `pluginID` | 插件安装记录 `plugin.Installation` JSON（版本、固定发布者公钥、权限、启用状态、更新与回滚元数据） |
| `plugin_state` | `<pluginID>#data/<namespace>/<key>`、`_host#plugin-config:<id>`、`_host#plugin-sources`、`_host#plugin-global-update`、`_host#plugin-center-settings` | 插件私有状态/配置与宿主插件设置 JSON（含插件中心代理配置）；单值有大小上限 |

### 3.1 设置分组

`settings` bucket 以逻辑分组保存，而不是单个全局大 JSON，也不是几十个单字段 key：

- `ui`：主题、明暗、应用字体族与字号、侧栏/文件面板宽度、折叠、导航、减少动态效果、关闭主窗口行为（直接退出/最小化到托盘）。
- `terminal`：终端字体族与字号、本地终端 shell 路径、滚动回看、光标、内边距、选择即复制、鼠标右键行为；与 `ui` 中的应用字体互不影响。
- `connection`：keepalive、连接超时、自动重连、agent 转发、历史开关与历史上限（默认 1000，范围 1–10000）。
- `security`：OSC 52 写入/读取策略。
- `transfer`：完整 `TransferSettings` 嵌套结构。
- `shortcuts`：快捷键覆盖 map。
- `mcp`：MCP 服务开关、绑定地址/端口、认证、共享安全策略、审批超时和审计配置（不含 Token）。
- `ai-assistant`：内置助手开关、当前提供商和模型提供商列表（不含 API Key）。

读取在一个读事务中合并默认值并归一化；保存在一个写事务中原子写入全部分组。
打开数据库时会把旧 `ai` 分组迁移到 `mcp` 与 `ai-assistant` 并删除旧键；重复打开幂等。

### 3.2 历史记录

历史 key 为 `(UnixMilli, 单调序号)` 的 16 字节大端编码。`AppendHistory`
在同一写事务中按 `(HostID, Command)` 删除同主机重复命令、分配 `history_seq`、
把最新执行写入记录末尾、裁剪到当前配置上限并更新 `history_count`；配置默认
`1000`，硬上限 `10000`。进程内按需构建去重索引，首次加载后追加为常数级查找，
事务失败时索引失效并在下一次追加重建。搜索从 cursor 末尾向前，支持按主机、
命令前缀过滤并折叠旧版本遗留的重复项，默认最新优先。

### 3.3 凭据

按用户当前确认的过渡方案，主机密码和私钥口令以明文原始字节保存在独立
`credentials` bucket，不进入主机 JSON 或设置 JSON：

- 读：内存 → `credentials` → 系统钥匙串；钥匙串命中时回填 bbolt。
- 写/删：主机表单、交互式密码提示、CSV 导入和 SFTP 独立连接统一走
  `CredentialService`。
- MCP Token（`mcp#server_token`）、模型提供商 API Key（`assistant#provider#<id>#api_key`）与插件私有密钥（`plugin#<id>#<key>`）直接写入 `credentials` bucket，不使用系统钥匙串，也不回退；插件只能通过 `host.secrets.*` 访问固定 `plugin#<自身ID>#` 前缀。
- 删除主机：在同一 bbolt 事务中删除该主机所有 `hostID#` 凭据，但跳过上述应用级密钥和全部 `plugin#` 凭据，避免主机 ID 恰好为 `mcp`、`assistant` 或与插件 ID 冲突时误删。
- 认证失败：清理错误凭据和会话内存缓存。

后续安全阶段计划在 `CredentialRepository` 端口后替换为加密 codec 或系统钥匙串，
不需要改变上层服务。

### 3.4 窗口状态

`Store` 实现 `mygo.WindowStateStore`，在创建第一个窗口前通过
`mygo.App.SetWindowStateStore` 注入；退出时 MyGo 先保存窗口状态，随后
composition root 再关闭 bbolt。`window_state` 不产生 `window-state.json`。

### 3.5 隧道配置

`tunnels` bucket 保存本地转发、远程转发和 SOCKS5 的持久化配置，按
`Sort` 与名称稳定排序；同一主机下名称唯一，同监听侧的监听地址冲突会被拒绝。
运行时监听器、连接数和错误状态只存在于 `TunnelService` 内存中，不写入数据库。

删除主机时，`RemoveHost` / `RemoveHosts` 在同一写事务内删除该主机的凭据、
`tunnels` 配置及其他关联记录；事务失败则全部回滚。删除非默认分组时，可在
同一写事务内把主机迁移到指定分组，或连同该分组下全部主机及其凭据、隧道配置
一起删除。`Open` 通过 `ensureDefaultGroupTx` 与 `meta/default_group_seeded`
一次性预置 ID `default`、名称“默认分组”的初始分组；若已有自定义默认分组则
保留现有选择。只有当前默认分组拒绝删除；切换默认后原“默认分组”恢复为普通
分组，可删除且重启不会再次创建；`PutGroup` / `SetDefaultGroup` 保证默认标记唯一。
隧道配置不提供导出或备份。

### 3.6 宏分组

`macro_groups` bucket 独立于会话 `groups` bucket。新库首次打开时通过
`ensureDefaultMacroGroupTx` 与 `meta/macro_default_group_seeded` 预置 ID
`default`、名称“默认分组”的初始宏分组；已有自定义默认分组时保留其选择。
旧版本宏在 schema 4 迁移时自动归属当前默认宏分组，之后每次打开也会修正
空或失效的分组引用，不保留未分组宏。

同一时刻最多一个宏 `IsDefault`：`PutMacroGroup` 与 `SetDefaultMacroGroup`
在单事务内切换默认标记。只有当前默认宏分组拒绝删除；切换默认后原“默认分组”
可按普通分组删除且重启不会复活。删除非默认宏分组时：

- 默认模式在单事务内把该分组下的宏迁移到当前默认宏分组并保留原有顺序；
- 显式级联模式在单事务内删除该分组下的全部宏，再删除分组。

宏分组重命名、默认切换、迁移和级联删除均不改变未涉及分组的宏顺序或快捷键配置。

### 3.7 运行时插件

`plugins` bucket 保存安装记录；活动版本目录位于 `<UserData>/plugins/<id>/<version>/`，
插件进程无权直接读取 bbolt。安装记录中的 `pinnedPublisherKey` 是更新信任根，
`activeVersion` 解析实际版本目录；启用状态、已授予权限、自动检查/安装偏好、
最后检查时间与回滚版本均随记录持久化。

`plugin_state` bucket 通过 `<pluginID>#` 前缀隔离插件数据。插件经宿主 API 只能访问
`data/<namespace>/<key>`；宿主自身的配置（`_host#plugin-config:<id>`）、市场源、
全局更新偏好与 HTTP 缓存也存放在同一 bucket 的独立 `_host#` namespace，插件无法读写。
单值上限 64 KiB，namespace/key 均有界并拒绝 `#`、控制字符和越界路径。

卸载插件在同一生命周期操作中停止进程、删除版本目录与安装记录；用户可选同时删除
插件 `plugin_state`、宿主保存的插件配置和 `plugin#<id>#` 凭据。取消删除时保留状态与
凭据，但保留的安装记录已移除，重新安装不会自动启用。删除主机不会清理插件凭据；
删除插件也不会清理主机、MCP 或模型提供商凭据。

## 4. 事务与并发纪律

- 所有读-改-写操作由仓储方法在单个 bbolt 写事务中完成，不向应用层暴露事务对象。
- 读事务短生命周期，不在同一 goroutine 嵌套事务；bbolt 返回的字节在事务内完成复制或解码。
- 映射/删除类操作（删除分组迁移主机或级联删除会话、删除主机清凭据与隧道配置、批量导入、历史裁剪）均为单事务。
- `ApplyImport` 在事务内先校验分组引用，再 upsert 分组、主机、凭据与密钥路径索引；失败时整体回滚。
- 并发读写和关闭中的访问由 `go test -race ./...` 验证。

## 5. 错误策略

| 错误 | 含义 | 行为 |
|---|---|---|
| `domain.ErrCorrupt` | 文件损坏、非法 JSON、缺失 bucket、非法 schema 值 | 返回错误，保留原文件，不静默重置 |
| `domain.ErrFutureSchema` | 数据库版本高于当前程序 | 拒绝打开，不写入 |
| `domain.ErrClosed` | 数据库已关闭 | 返回错误，重复 `Close` 幂等 |
| `domain.ErrNotFound` | 请求记录不存在 | 返回错误，不修改数据 |
| `domain.ErrConflict` | 唯一记录重复或导入批次冲突 | 事务回滚 |

启动阶段打开失败时，presentation 显示启动错误对话框，不覆盖数据库文件。

## 6. 文件增长与维护

bbolt 使用页式 copy-on-write 存储，删除或覆盖记录释放的页通常留在 freelist 中，
**数据库文件不会自动缩小**。常规使用下只需依赖 freelist 复用；如果大量历史裁剪、
批量删除或导入后文件明显大于有效数据，可采用以下维护策略：

1. 应用退出、无其他 mterm 进程时，读取所有 bucket 到临时新库，执行
   `bolt.Compact` 或逐 bucket 复制，`Sync` 后原子替换 `mterm.db`，保留 `0600` 权限。
2. 维护前先关闭现有数据库句柄；任何压缩失败都保留旧文件。
3. 该维护属于显式工具/未来维护命令，不在正常退出流程中自动执行，避免启动/退出延迟。
4. 当前数据规模下不自动压缩；新增自动化前必须先写失败回滚测试和备份策略。

## 7. 验证命令

```sh
go test ./internal/infrastructure/store/bbolt -count=1
go test -race ./internal/infrastructure/store/bbolt -count=1
go test ./... -count=1
go test -race ./... -count=1
sh scripts/check-architecture.sh
```
