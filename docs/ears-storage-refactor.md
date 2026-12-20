# mterm 下一轮重构 EARS 清单：代码分层与 bbolt 存储层

状态：已完成（38/38）  
范围：Linux/Windows/macOS 桌面应用，MyGo 原生 UI，无 cgo；彻底重写存储层，不兼容、不迁移旧 JSON。  
关联决策：使用 `go.etcd.io/bbolt`；窗口状态迁入 bbolt；不做导出/导入/备份；历史上限 10000 条；凭据暂明文存储。

## 0. 已锁定决策

- 使用 `go.etcd.io/bbolt`，禁止引入 cgo SQLite 驱动。
- 新数据库路径为 `<UserData>/mterm.db`，目录 `0700`，文件 `0600`。
- 不读取 `mterm.json`、`history.json`、`window-state.json`，不提供旧数据迁移。
- 不实现 JSON/CSV 导出、导入、配置备份和恢复。
- 窗口几何状态保存到 bbolt 的 `window_state` bucket，删除 `window-state.json` 及其文件存储实现。
- 命令历史最多保留 10000 条，写入时在同一个事务中裁剪最旧记录。
- 主机密码/私钥口令当前明文保存到独立的 `credentials` bucket；后续安全阶段再替换为加密或系统钥匙串实现。
- `known_hosts`、私钥文件、`mterm.log`、`session-running` 继续独立于 bbolt。
- 设置按逻辑分组存为 JSON key，不存成一个全局 `model.File` 大 JSON，也不拆成几十个单字段 key。

## 1. 目标分层结构

```text
cmd/mterm/
  main.go                    # 仅启动、窗口生命周期和依赖装配

internal/domain/             # 纯 Go 领域层：不依赖 MyGo UI、bbolt、OS 适配器
  model/                     # Host、Group、Identity、Settings、SessionRecord、Macro、HistoryEntry
  session/                   # 连接状态机、重连规则
  history/                   # 历史过滤、敏感命令规则
  macro/                     # 宏校验和危险命令判定
  security/                  # 纯策略：URL、路径、脱敏规则
  errors.go

internal/application/        # 应用层：用例、事务边界、端口接口
  ports.go                   # Repository 与外部服务接口
  host_service.go
  group_service.go
  identity_service.go
  settings_service.go
  session_service.go
  history_service.go
  macro_service.go
  credential_service.go
  transfer_service.go

internal/infrastructure/     # 基础设施适配器
  store/bbolt/               # 唯一允许直接 import go.etcd.io/bbolt 的包
  ssh/                       # SSH 适配器（封装现有 sshx）
  sftp/                      # SFTP 适配器（封装现有 sftpx）
  transfer/                  # 传输引擎适配器
  tunnel/
  hostkey/                   # known_hosts 适配器
  keyring/                   # secretstore 适配器
  credential/                # 本地私钥文件检查/生成
  configimport/              # SSH config 解析
  sessionimport/             # CSV 会话导入解析
  localshell/
  serial/
  terminalx/                 # settings -> MyGo terminal 适配器
  logx/

internal/presentation/       # 展示层：MyGo 原生 UI
  app/                       # 应用壳、顶层布局、页面状态和事件转发
  components/                # 通用控件、列表样式、对话框
  pages/                     # settings、session、sftp、trusted_hosts、key_vault 等
  theme/
  i18n/

internal/platform/           # 与平台/框架集成的小工具（pane key 等）
```

### 1.1 依赖方向

```text
presentation  ->  application  ->  domain
infrastructure ->  application/domain 端口
cmd/mterm      ->  presentation + infrastructure + application（装配）
```

禁止：

- `domain` 导入 `mygo/ui`、`mygo/plugins/terminal`、`go.etcd.io/bbolt` 或 `internal/infrastructure`。
- `application` 导入 `mygo/ui`、`go.etcd.io/bbolt` 或具体存储/SSH/SFTP 实现。
- `presentation` 导入 `go.etcd.io/bbolt`、`internal/infrastructure/store`、具体 SSH/SFTP 包。
- `infrastructure` 导入 `internal/presentation`。
- 在 `presentation` 中直接持有或调用 `*store.Store`。

## 2. 目标存储布局

### 2.1 文件

```text
<UserData>/
  mterm.db          # bbolt 唯一结构化数据存储
  known_hosts       # OpenSSH 文本格式
  mterm.log         # 滚动文本日志
  session-running   # 异常退出检测标记
```

不再创建或读取：

```text
mterm.json
history.json
window-state.json
mterm.json.v1.bak
mterm.json.bak
mterm.json.before-restore
```

### 2.2 Bucket

| Bucket | Key | Value |
|---|---|---|
| `meta` | `schema_version` | 整数 |
| `meta` | `active_tab` | 整数 |
| `meta` | `history_seq` | 递增整数 |
| `hosts` | `hostID` | `Host` JSON |
| `groups` | `groupID` | `Group` JSON |
| `identities` | `identityID` | `Identity` JSON |
| `identity_paths` | 规范化路径 | `identityID` |
| `sessions` | 8 字节大端位置 | `SessionRecord` JSON |
| `macros` | 8 字节大端位置 | `Macro` JSON |
| `history` | 8 字节时间戳 + 8 字节序号 | `HistoryEntry` JSON |
| `credentials` | `hostID#password` / `hostID#passphrase` | 原始字节（当前明文） |
| `settings` | `ui` / `terminal` / `connection` / `security` / `transfer` / `shortcuts` | 对应设置分组 JSON |
| `window_state` | `WindowOptions.StateKey` | `mygo.WindowState` JSON |

### 2.3 设置分组

`SettingsRepository` 对外继续暴露完整 `Settings` 聚合，内部存储为：

- `settings/ui`：主题、明暗、侧栏/文件面板宽度、折叠、导航、减少动态效果
- `settings/terminal`：字体、字号、滚动回看、光标、内边距、选择即复制、鼠标右键行为
- `settings/connection`：keepalive、连接超时、自动重连、agent 转发、历史开关
- `settings/security`：OSC 52 写入/读取策略
- `settings/transfer`：`TransferSettings` 完整嵌套结构
- `settings/shortcuts`：快捷键 map

读取时在一个 `db.View` 中读取并合并默认值；保存时在一个 `db.Update` 中写入全部分组。

## 3. 执行阶段

1. **阶段 1：架构基础**：`ARCH-001` 至 `ARCH-003`、`ARCH-009`。
2. **阶段 2：应用层与展示层拆分**：`ARCH-004` 至 `ARCH-008`，同步拆出 `APP-001` 至 `APP-007` 所需用例。
3. **阶段 3：bbolt 适配器**：`BBOLT-001` 至 `BBOLT-013`。
4. **阶段 4：切换与清理**：`BBOLT-014`、`UI-001` 至 `UI-003`。
5. **阶段 5：测试与交付**：`VERIFY-001` 至 `VERIFY-005`。

分层阶段允许临时让旧的 JSON 存储实现 repository 接口作为开发脚手架，但最终必须删除；不得把 JSON 读取/迁移/兼容逻辑带入新架构。

---

## 4. EARS 任务清单

### ARCH：分层架构

#### ARCH-001 分层骨架与依赖规则（P0，done）

**EARS**：系统必须采用 domain、application、infrastructure、presentation 四层结构，依赖只能由外向内，任意内层不得依赖 MyGo UI、bbolt 或具体适配器。

**实现任务**：

- [x] 建立目标包目录和职责边界，确定 `cmd/mterm/main.go` 作为唯一 composition root。
- [x] 在文档和代码注释中记录依赖矩阵与包归属。
- [x] 将现有 `internal/model`、`internal/session`、`internal/history` 等包标记为待搬迁的 domain/infrastructure 来源。

**验收与证据**：

- [x] 包目录存在且无循环依赖。
- [x] `go list` 输出符合目标依赖方向。

#### ARCH-002 Domain 层抽离（P0，done）

**EARS**：领域层必须只包含纯 Go 实体和业务规则，不依赖 bbolt、MyGo UI、文件系统或网络；旧 `model.File` 和 JSON 文件迁移模型必须移除。

**实现任务**：

- [x] 将 `Host`、`Group`、`Identity`、`Settings`、`SessionRecord`、`Macro`、`HistoryEntry` 归入 domain model，并删除 `model.File`、JSON `schemaVersion` 迁移逻辑。
- [x] 将 `internal/session` 状态机、`internal/history` 过滤/脱敏规则、`internal/macro` 危险命令规则拆入 domain 纯逻辑包。
- [x] 将 `internal/security` 的纯 URL/路径/脱敏规则与 OS 文件权限适配分离。
- [x] 移除 domain 对 `go.etcd.io/bbolt`、`mygo/ui`、`mygo/plugins/terminal` 的导入。

**验收与证据**：

- [x] domain 包 `go list -deps` 不包含 UI、存储和适配器依赖。
- [x] domain 规则测试全部通过。

#### ARCH-003 Application 端口定义（P0，done）

**EARS**：应用层必须定义主机、分组、密钥索引、设置、会话、宏、历史、凭据、窗口状态仓储端口，以及 SSH、SFTP、主机密钥、钥匙串、本地 Shell、隧道、终端适配端口，禁止依赖具体实现。

**实现任务**：

- [x] 在 `internal/application/ports.go` 定义仓储接口和外部服务接口。
- [x] 所有接口接受领域模型/基本参数，返回领域模型/结果错误，不暴露 bbolt bucket、SQL 或 UI Signal。
- [x] 为端口编写内存 fake，供应用服务和 UI 测试使用。

**验收与证据**：

- [x] application 包不导入 bbolt、MyGo UI 或 infrastructure 实现。
- [x] 应用服务可用 fake 端口独立测试。

#### ARCH-004 主机/分组/密钥索引用例（P0，done）

**EARS**：当用户新增、编辑、复制、删除、移动或排序主机/分组时，应用服务必须在一个业务操作中完成校验、事务性持久化、必要凭据联动和结果返回，展示层不得直接调用存储。

**实现任务**：

- [x] 实现 `HostService`、`GroupService`、`IdentityService`。
- [x] 将主机表单校验、分组名解析/创建、分组删除迁移、主机复制、批量删除逻辑从根包迁入应用服务。
- [x] 实现密钥按 ID/路径 upsert 的业务编排，路径索引更新由仓储端口保证。
- [x] 所有写操作以单个仓储事务完成为目标，失败时返回明确错误。

**验收与证据**：

- [x] 应用服务测试覆盖新增、编辑、复制、删除、移动、排序、分组删除和路径冲突。
- [x] UI 文件不再直接调用 `a.store.PutHost` 等方法。

#### ARCH-005 设置/宏/历史/凭据用例（P0，done）

**EARS**：设置归一化与保存、宏校验与持久化、历史追加/裁剪/搜索、凭据保存/删除/认证失败清理必须由应用服务编排，展示层和领域层不得直接接触存储实现。

**实现任务**：

- [x] 实现 `SettingsService`：默认值、归一化、分组读取、整体保存、恢复默认。
- [x] 实现 `MacroService`：CRUD、危险命令检查、快捷键更新和排序。
- [x] 实现 `HistoryService`：敏感过滤、追加、搜索、10000 条上限裁剪。
- [x] 实现 `CredentialService`：主机表单、密码提示、CSV 导入、SFTP 连接的凭据保存/读取/清理策略。

**验收与证据**：

- [x] 四个服务的单元测试只使用 fake 仓储。
- [x] 应用层不出现具体存储类型。

#### ARCH-006 会话/终端/SFTP 应用编排（P0，done）

**EARS**：连接尝试、取消、重连、标签恢复、终端对象生命周期、本地 Shell 和 SFTP 传输编排必须位于应用层控制器/服务中，不得混入 UI 渲染函数或存储层。

**实现任务**：

- [x] 将 `startConnect`、`finishAttempt`、`cancelAttempt`、`scheduleReconnect`、标签保存/恢复从根 `main.go` 抽为会话用例/控制器。
- [x] 将终端创建、焦点、退出处理、命令捕获和小终端/分屏生命周期移出 UI 页面。
- [x] 将 `sftp_transfer_runtime.go` 的传输计划、调度、凭据解析和重建连接逻辑归入应用服务，通过 SFTP/传输端口访问底层。
- [x] 让 UI 只触发用例并订阅视图状态变化。

**验收与证据**：

- [x] 会话/SFTP 业务测试不需要创建 MyGo UI 树。
- [x] `main.go` 不再包含连接、重连和传输状态机实现。

#### ARCH-007 Presentation 抽离与 composition root（P0，done）

**EARS**：MyGo 原生 UI 页面和组件必须位于 presentation 层，页面只依赖应用服务和视图状态；`cmd/mterm/main.go` 只负责启动、窗口创建、平台初始化和依赖装配。

**实现任务**：

- [x] 将根包 UI 文件按 app/components/pages/theme/i18n 拆分到 `internal/presentation`。
- [x] 将根 `main.go` 缩减为 composition root：初始化日志、store、application services、presentation app、窗口并运行。
- [x] 把页面中的业务操作替换为 application service 调用，页面只保留输入状态和 view-model。
- [x] 将现有 UI 测试、截图基线测试迁移到对应包或集成测试目录。

**验收与证据**：

- [x] presentation 不导入 `go.etcd.io/bbolt` 或具体 store 实现。
- [x] 现有 UI/截图/无障碍测试通过。

#### ARCH-008 Infrastructure 适配器归位（P0，done）

**EARS**：SSH、SFTP、传输引擎、隧道、主机密钥、钥匙串、本地 Shell、串口、配置/CSV 导入、日志和终端适配代码必须位于 infrastructure，并实现 application 定义的端口。

**实现任务**：

- [x] 将现有 `sshx`、`sftpx`、`transfer`、`tunnel`、`hostkey`、`secretstore`、`credential`、`config`、`sessionimport`、`localshell`、`serial`、`logx`、`terminalx` 按目标结构归位或封装适配器。
- [x] 适配器构造函数只接受基础设施配置/回调，不依赖 presentation。
- [x] 应用程序通过端口注入适配器，不在业务代码中直接创建具体实现。

**验收与证据**：

- [x] infrastructure 适配器可单独测试。
- [x] application/presentation 不直接导入 SSH/SFTP 具体包。

#### ARCH-009 架构边界自动化检查（P1，done）

**EARS**：CI 必须在每次提交时检查包依赖边界，发现 domain/application/presentation 越界导入时构建失败。

**实现任务**：

- [x] 新增架构检查测试或 `scripts/check-architecture.sh`，使用 `go list`/AST 扫描禁止导入。
- [x] 在 `scripts/ci-local.sh` 和 `.github/workflows/ci.yml` 中执行边界检查。
- [x] 在 `AGENTS.md` 和架构文档中记录依赖规则。

**验收与证据**：

- [x] 故意引入越界 import 时检查失败。
- [x] 正常构建六端目标时检查通过。

### BBOLT：bbolt 存储层

#### BBOLT-001 引入 bbolt 并隔离依赖（P0，done）

**EARS**：系统必须引入 `go.etcd.io/bbolt`，且只有 `internal/infrastructure/store/bbolt` 可以直接导入该包；项目必须保持无 cgo 和六端可构建。

**实现任务**：

- [x] 在 `go.mod` 引入 `go.etcd.io/bbolt v1.5.1`（或确认后的兼容版本）。
- [x] 新建 `internal/infrastructure/store/bbolt`，实现 application 仓储端口。
- [x] 确认 Linux/Windows/macOS 的 amd64/arm64 均可构建。

**验收与证据**：

- [x] `rg 'go.etcd.io/bbolt'` 仅命中 bbolt 适配器包。
- [x] 六端 `go build ./...` 通过。

#### BBOLT-002 数据库打开、关闭与错误策略（P0，done）

**EARS**：应用启动时必须打开 `<UserData>/mterm.db`，目录权限为 `0700`、文件权限为 `0600`；读锁等待超时、损坏数据库或未来 schema 版本必须返回明确错误，禁止静默重置或读取旧 JSON。

**实现任务**：

- [x] 实现 `Open(path)`：创建目录、设置文件权限、bbolt 文件锁超时、初始化 bucket。
- [x] 实现 `Close()`，在 `mygo.App.Run()` 返回后执行，并处理关闭错误。
- [x] 定义 `ErrCorrupt`、`ErrFutureSchema`、`ErrNotFound`、`ErrClosed` 等错误。
- [x] 不读取 `mterm.json`、`history.json` 或 `window-state.json`。

**验收与证据**：

- [x] 新库创建、关闭重开、损坏文件、未来版本和错误权限路径均有测试。

#### BBOLT-003 Bucket 初始化与 schema 版本（P0，done）

**EARS**：数据库必须初始化所有约定 bucket，并在 `meta/schema_version` 中记录版本；较旧版本执行 Go 迁移函数，较新版本拒绝启动。

**实现任务**：

- [x] 定义 bucket 常量：`meta`、`hosts`、`groups`、`identities`、`identity_paths`、`sessions`、`macros`、`history`、`credentials`、`settings`、`window_state`。
- [x] 创建 `schema_version`、默认设置和空 bucket。
- [x] 建立按版本递增的迁移入口，保持未来扩展能力；不实现 JSON 迁移。

**验收与证据**：

- [x] 空环境初始化、重复打开、旧 schema 迁移和未来 schema 拒绝测试通过。

#### BBOLT-004 主机与分组仓储（P0，done）

**EARS**：主机和分组仓储必须支持按 ID 读写、完整列表、排序、批量删除、移动主机和删除分组迁移，所有多记录操作必须在单个 bbolt 事务内完成。

**实现任务**：

- [x] 实现 `HostRepository` 与 `GroupRepository` 的 bbolt 适配器：`List/Host/Put/Add/Remove/RemoveMany/Move/Sort` 和分组 `Put/Remove/MoveHosts/Sort`。
- [x] 保存主机/分组的 JSON 值，读取时返回独立 `model` 对象。
- [x] 删除主机时同步清理该主机的凭据；删除分组时在同一事务把主机 `GroupID` 置空。
- [x] 不引入 SQL 或外键；业务约束由仓储事务和校验保证。

**验收与证据**：

- [x] 主机/分组 CRUD、排序、批量操作和事务回滚测试通过。

#### BBOLT-005 密钥索引与路径索引（P0，done）

**EARS**：密钥索引必须按 ID 存储并在 `identity_paths` 中维护规范化路径到 ID 的唯一映射；按路径 upsert 和删除必须在同一事务中更新两份数据。

**实现任务**：

- [x] 实现 `IdentityRepository`：`List/Put/Remove/FindByPath`。
- [x] 规范化路径规则复用现有 credential/security 逻辑。
- [x] 删除时清理 `identity_paths`；更新路径时删除旧路径索引。

**验收与证据**：

- [x] 新路径插入、重复路径更新、路径变化、删除清理测试通过。

#### BBOLT-006 设置分组存储（P0，done）

**EARS**：设置必须按 `ui`、`terminal`、`connection`、`security`、`transfer`、`shortcuts` 逻辑分组保存到 `settings` bucket；读取必须在单个 `View` 中合并默认值，保存必须在单个 `Update` 中原子写入全部设置分组。

**实现任务**：

- [x] 实现 `SettingsRepository`，创建分组 DTO/JSON 编解码和默认值归一化。
- [x] 将现有 `normalizeSettings` 逻辑移入应用/领域规则，不留在 UI 表单中。
- [x] 设置读取不暴露 bbolt 字节切片；返回完整 `Settings`。
- [x] 保存失败不留下部分分组更新。

**验收与证据**：

- [x] 默认设置、设置归一化、分组保存/读取、单字段变更和失败回滚测试通过。

#### BBOLT-007 会话与活动标签仓储（P0，done）

**EARS**：会话标签必须按位置顺序保存到 `sessions` bucket，活动标签保存到 `meta/active_tab`；`SaveSessions` 必须在一个事务内原子替换并保持顺序，重启后可恢复。

**实现任务**：

- [x] 使用 8 字节大端位置 key 保存 `SessionRecord` JSON。
- [x] 实现 `Sessions()`、`SaveSessions(records, active)`，处理空列表和索引范围。
- [x] 会话读取按 key 顺序返回，活动标签越界时确定性回退。

**验收与证据**：

- [x] 多标签顺序、活动索引、空列表、关闭重开、替换失败回滚测试通过。

#### BBOLT-008 宏仓储（P0，done）

**EARS**：宏必须按顺序保存到 `macros` bucket，支持完整列表读取和原子替换保存；宏的业务校验和危险命令判断留在应用/领域层。

**实现任务**：

- [x] 使用位置 key 或等价有序 key 保存 `Macro` JSON。
- [x] 实现 `Macros()`、`SaveMacros()`、单个宏新增/更新/删除的应用层到仓储映射。
- [x] 顺序在关闭重开后保持。

**验收与证据**：

- [x] 宏顺序、空列表、关闭重开和事务回滚测试通过。

#### BBOLT-009 历史记录仓储与 10000 条裁剪（P0，done）

**EARS**：命令历史必须使用“时间戳 + 单调序号”有序 key 保存，单次追加和超过 10000 条时的最旧记录裁剪必须在同一事务完成；搜索必须支持按时间倒序、主机过滤和命令前缀过滤。

**实现任务**：

- [x] 在 `meta/history_seq` 维护单调序号；key 使用 8 字节 UnixMilli + 8 字节序号的大端编码。
- [x] 实现 `AppendHistory`、`TrimHistory`、`SearchHistory(host, prefix, limit)`。
- [x] 追加后若 bucket 条目超过 10000，使用 cursor 从头删除最旧记录。
- [x] 移除 `history.json` 文件持久化，将敏感命令过滤/脱敏规则保留在 domain/application。

**验收与证据**：

- [x] 10000 条上限、同毫秒并发生成、主机过滤、前缀搜索、倒序、裁剪和重启恢复测试通过。

#### BBOLT-010 凭据仓储（P0，done）

**EARS**：主机密码和私钥口令必须保存到独立 `credentials` bucket，按 `hostID#password` / `hostID#passphrase` 读写；当前明文存储，删除主机时必须同步清理对应凭据。

**实现任务**：

- [x] 实现 `CredentialRepository`：`Get/Set/Delete/DeleteHostCredentials`。
- [x] 值与 JSON 分离，存原始字节，便于后续替换加密 codec。
- [x] 删除主机在同一事务中删除其所有 `hostID#` 凭据。
- [x] 不将凭据放入主机 JSON 或设置 JSON。

**验收与证据**：

- [x] 密码/口令读写覆盖、删除主机清理、空值删除测试通过。

#### BBOLT-011 窗口状态迁入 bbolt（P0，done）

**EARS**：窗口状态必须保存到 `window_state` bucket，并通过实现 `mygo.WindowStateStore` 的适配器接入 MyGo；不得再创建 `window-state.json`。

**实现任务**：

- [x] 实现 `window_state` 读写及 `LoadWindowStates()` / `SaveWindowStates()` 适配器。
- [x] key 使用窗口 `StateKey`，value 保存 `mygo.WindowState` JSON（保留像素字段）。
- [x] 在创建第一个窗口前调用 `mygo.App.SetWindowStateStore(...)`；退出时确保 MyGo 保存完成后再关闭 DB。
- [x] 删除 `fileWindowStateStore` 和 `window-state.json` 相关代码/测试。

**验收与证据**：

- [x] 关闭重开后窗口位置/尺寸/最大化/全屏状态恢复测试通过。
- [x] 数据目录不再产生 `window-state.json`。

#### BBOLT-012 事务与并发纪律（P0，done）

**EARS**：所有读-改-写操作必须在单个 bbolt 写事务中完成；读事务必须短生命周期，禁止嵌套事务和返回 bbolt 内部字节切片；并发读和串行写必须通过 `-race` 验证。

**实现任务**：

- [x] 仓储方法内部完成全部读取、校验、写入、删除，不将事务对象暴露给应用层。
- [x] 对 bbolt 返回的字节在事务内完成 JSON 解码或复制。
- [x] 为并发读、并发写、上下文取消和关闭中的 DB 添加测试。
- [x] 明确不长期持有只读事务，不在同一 goroutine 嵌套读写事务。

**验收与证据**：

- [x] 并发/竞态测试和 `go test -race ./...` 通过。

#### BBOLT-013 错误、完整性与文件维护策略（P1，done）

**EARS**：数据库损坏、值解码失败、schema 不兼容和事务失败必须返回可诊断错误，禁止静默重置；删除数据后的 bbolt 文件增长行为必须有明确文档和维护策略。

**实现任务**：

- [x] 定义并传播 typed errors，启动失败时展示明确错误且不覆盖数据库。
- [x] 对未知/损坏 JSON 值、缺失 bucket、非法 schema 版本的行为写测试。
- [x] 文档说明 bbolt 删除后不自动缩小文件，以及未来可选的重建/压缩维护方案。

**验收与证据**：

- [x] 损坏 DB、损坏值、未来 schema 错误测试通过。

#### BBOLT-014 删除旧 JSON、导出与备份实现（P0，done）

**EARS**：在切换到 bbolt 后，系统必须删除 `mterm.json`、`history.json`、导出/导入、备份/恢复及其 UI 入口，不得保留旧 JSON 兼容路径或迁移代码。

**实现任务**：

- [x] 删除 `internal/store` 旧 JSON 文件实现及 `model.File`、JSON schema 迁移逻辑。
- [x] 删除 `Export`、`ExportWithSecrets`、`ExportCSV`、`Import`、`WriteBackup`、`RestoreBackup`、`BackupPath`。
- [x] 删除 `settings.go` 中备份配置、导出资产、导出 CSV、导入资产、导出含密钥路径的入口及对应处理函数/文案常量。
- [x] 确认代码不再读取或创建 `mterm.json`、`history.json`、`window-state.json`、`.bak`/`.before-restore`。

**验收与证据**：

- [x] `rg` 不再发现旧 JSON 存储和导出/备份入口。
- [x] 新数据目录只产生 `mterm.db`、`known_hosts`、`mterm.log`、`session-running`。

### APP：应用用例与行为

#### APP-001 主机、分组、密钥索引端到端（P0，done）

**EARS**：用户通过主机表单、分组弹窗、会话管理列表和密钥页面执行操作时，数据必须经过应用服务写入 bbolt，界面刷新结果，且不出现直接存储调用。

**实现任务**：

- [x] 主机新增、编辑、复制、删除、移动、排序通过 `HostService`/`GroupService` 完成。
- [x] 分组创建、重命名、删除迁移和排序通过应用服务完成。
- [x] 密钥生成/导入/删除只更新索引和本地文件，不把私钥写入 bbolt。
- [x] UI 只接收服务返回的新状态或视图模型。

**验收与证据**：

- [x] 相关应用服务测试和 UI 集成测试通过。

#### APP-002 设置与终端选项端到端（P0，done）

**EARS**：设置页加载、修改、保存、恢复默认必须使用分组设置仓储，并将字体、光标、选择即复制、右键行为等实时应用到现有终端；不得依赖 JSON 文件。

**实现任务**：

- [x] 设置表单通过 `SettingsService` 读写；保存后刷新应用状态。
- [x] 保留 `CopyOnSelect` 默认开启、右键行为菜单/粘贴等已有功能。
- [x] 设置保存失败时保持当前有效状态并显示错误。
- [x] 恢复默认设置同步更新现有终端的可热更新选项。

**验收与证据**：

- [x] 设置读写、归一化、恢复默认和终端选项测试通过。

#### APP-003 会话、标签与恢复端到端（P0，done）

**EARS**：打开、关闭、分屏、自动重连、异常退出恢复和活动标签切换必须通过会话服务持久化到 bbolt；连接状态变化不得再触发整文件重写。

**实现任务**：

- [x] 抽出会话状态机和连接控制器，持久化调用 `SessionRepository`。
- [x] 标签恢复读取 bbolt 会话顺序和活动标签。
- [x] 终端的创建/关闭/焦点和重连逻辑与应用状态分离。

**验收与证据**：

- [x] 会话顺序、重连、异常退出恢复和标签生命周期测试通过。

#### APP-004 历史命令端到端（P0，done）

**EARS**：终端提交命令和宏发送命令时，历史必须按配置记录到 bbolt，达到 10000 条自动裁剪，历史查询支持主机与前缀搜索，并保留敏感命令过滤。

**实现任务**：

- [x] 命令捕获回调调用 `HistoryService.Append`。
- [x] 历史页面调用 `HistoryService.Search`，不再依赖 `history.Store` 文件对象。
- [x] 禁用历史记录时不写入。

**验收与证据**：

- [x] 捕获、敏感过滤、10000 条上限、主机/前缀搜索测试通过。

#### APP-005 凭据端到端（P0，done）

**EARS**：主机表单输入、首次连接密码提示、CSV 导入和 SFTP 独立连接获得密码后必须保存到本地凭据；重启后自动使用；认证失败和删除主机时清理错误或关联凭据。

**实现任务**：

- [x] 主机表单保存/回显/清空密码和口令。
- [x] 连接提示使用 `CredentialService` 持久化；认证失败清理对应凭据。
- [x] CSV 导入密码和 SFTP 独立连接的凭据读取/保存统一走 `CredentialService`。
- [x] 删除主机清理凭据，复制主机按明确策略复制凭据。

**验收与证据**：

- [x] 凭据读写、重启复用、认证失败清理、删除主机清理和 SFTP 读取测试通过。

#### APP-006 宏端到端（P0，done）

**EARS**：宏的创建、编辑、删除、快捷键和侧栏点击执行必须通过应用服务持久化宏列表，保持顺序，并在终端上下文发送命令。

**实现任务**：

- [x] `MacroService` 负责校验、危险命令判断、CRUD 和排序。
- [x] 宏执行复用会话服务/终端端口，不直接访问存储。
- [x] 宏列表从 bbolt 恢复并保持顺序。

**验收与证据**：

- [x] 宏 CRUD、顺序、危险命令确认和发送测试通过。
- [x] 终端内宏快捷键优先路由、动态刷新与危险命令确认测试通过。

#### APP-007 SFTP、CSV 导入与外部适配协作（P0，done）

**EARS**：SFTP 文件管理、传输调度、CSV 会话导入和 SSH config 导入必须通过应用服务与端口协作，禁止 UI 直接访问 bbolt 或凭据 bucket。

**实现任务**：

- [x] 将 `sftp_transfer_runtime` 的凭据解析、连接重建和任务调度通过应用服务端口编排。
- [x] CSV/config 导入经应用服务校验后批量写入主机/分组/密钥索引。
- [x] 导入失败时事务回滚并给出逐行结果，不留下半写入数据。

**验收与证据**：

- [x] 导入、SFTP 传输、凭据读取和失败回滚测试通过。

### UI：展示层与入口

#### UI-001 移除导出、导入与备份入口（P0，done）

**EARS**：设置页数据区域必须移除备份配置、导出资产、导出 CSV、导出含密钥路径、导入资产等入口及所有处理函数；保留数据目录展示、密钥管理和恢复默认设置。

**实现任务**：

- [x] 修改设置数据页，只保留数据目录、密钥管理、恢复默认设置。
- [x] 删除 `export_dialog.go`、`exportAssets*`、`importAssets` 及对应文案/测试。
- [x] 删除与导出/导入/备份相关的 EARS、回归矩阵和菜单文案。

**验收与证据**：

- [x] 设置页 UI 测试确认不再出现导出/导入/备份按钮。
- [x] 代码中无 export/import/backup 旧存储入口。

#### UI-002 设置页与新设置存储对齐（P0，done）

**EARS**：设置页必须以应用服务为唯一数据来源，保存后设置状态、终端设置和窗口相关状态一致，且不依赖存储内部 JSON 分组键。

**实现任务**：

- [x] 页面通过 `SettingsService` 读取/保存，不直接构造或解析存储 JSON。
- [x] 失败提示、恢复默认和关闭窗口后重新打开的草稿行为保持。
- [x] 保留现有终端设置项（包括选择即复制、鼠标右键行为）。

**验收与证据**：

- [x] 设置页渲染、保存、重置和状态测试通过。

#### UI-003 现有页面与视觉基线回归（P0，done）

**EARS**：分层重构和存储重写后，现有侧栏、会话树、会话管理、终端分屏、设置、SFTP、工具、密钥库、已信任主机、历史和宏页面必须保持可用，截图基线和无障碍行为不得无意变化。

**实现任务**：

- [x] 迁移并维护现有 UI/截图基线测试到新展示层包或集成测试。
- [x] 验证所有页面不再直接引用 store/bbolt。
- [x] 对预期 UI 变化（仅移除导出/备份入口）更新对应基线并记录原因。

**验收与证据**：

- [x] 页面交互测试、无障碍测试和截图基线测试通过。

### VERIFY：测试、构建与文档

#### VERIFY-001 应用服务单元测试（P0，done）

**EARS**：应用服务必须能在不启动 bbolt、MyGo UI 或真实 SSH 的情况下，通过 fake 端口完成核心用例测试。

**实现任务**：

- [x] 为每个 repository/external port 提供 fake。
- [x] 覆盖主机/分组、设置、会话、历史、凭据、宏、导入/传输编排的规则与错误路径。
- [x] 确保测试不依赖文件系统、网络或真实界面。

**验收与证据**：

- [x] 应用层测试独立、快速通过。

#### VERIFY-002 bbolt 仓储集成测试（P0，done）

**EARS**：bbolt 适配器必须覆盖所有 bucket 的 CRUD、顺序保持、事务回滚、关闭重开、10000 条历史裁剪、凭据清理、窗口状态、损坏 DB 和未来 schema 拒绝。

**实现任务**：

- [x] 使用临时目录创建真实 bbolt DB 进行集成测试。
- [x] 覆盖事务中途失败不产生部分写入。
- [x] 覆盖并发读/写并运行 `-race`。
- [x] 测试 DB 文件权限、目录权限、关闭后重开。

**验收与证据**：

- [x] bbolt 适配器测试和 `-race` 通过。

#### VERIFY-003 全新启动与无旧文件假设测试（P0，done）

**EARS**：在存在旧 `mterm.json`、`history.json`、`window-state.json` 的目录中启动新版本时，系统必须忽略旧文件并从新的空 `mterm.db` 启动，不得读取、迁移或覆盖旧文件。

**实现任务**：

- [x] 测试数据目录预置旧 JSON 文件时，新 store 只创建/使用 `mterm.db`。
- [x] 测试首次启动产生默认设置和空主机列表。
- [x] 测试退出后数据目录不产生旧 JSON 类型的新文件。

**验收与证据**：

- [x] 全新启动/旧文件忽略测试通过。

#### VERIFY-004 全量质量与跨平台构建门禁（P0，done）

**EARS**：每次提交必须通过格式化、静态检查、单元测试、竞态测试、构建、架构边界检查以及六端 MyGo 打包构建。

**实现任务**：

- [x] 更新 `scripts/ci-local.sh` 和 `.github/workflows/ci.yml`，加入架构边界检查和 bbolt 测试。
- [x] 运行 `gofmt -l`、`go vet ./...`、`go test ./...`、`go test -race ./...`、`go build ./...`。
- [x] 运行六端 `GOOS/GOARCH` 编译和 `go tool mygo build` 打包验证。
- [x] 确认无 cgo、无 SQLite 依赖。

**验收与证据**：

- [x] 全部门禁通过并记录结果。

#### VERIFY-005 文档、工程记忆与旧声明清理（P1，done）

**EARS**：重构完成后，工程文档必须反映 bbolt 为唯一结构化存储、无导出/备份、无旧 JSON 兼容、分层依赖和窗口状态归属，且不得保留与实际行为冲突的旧描述。

**实现任务**：

- [x] 更新 `AGENTS.md` 的分层、存储、窗口状态和 SFTP 相关约定。
- [x] 更新 `docs/ears-implementation.md`、`docs/regression-matrix.md` 和架构文档中的 JSON/SQLite/导出/备份描述。
- [x] 在 `docs/` 记录最终 bucket 布局、schema 版本和 bbolt 文件维护说明。
- [x] 清理未使用的导出/备份文案常量和旧测试。

**验收与证据**：

- [x] 文档检索不到互相矛盾的旧存储描述。
- [x] 新存储设计文档与本清单状态一致。

---

## 5. 完成定义（DoD）

一个任务只有在以下条件全部满足时才能勾选完成：

- [x] 有对应代码路径，不存在 `TODO`、占位实现或旧 JSON 旁路。
- [x] 有单元测试或集成测试；存储和并发任务有 `-race` 测试。
- [x] 不破坏六端无 cgo 构建和 MyGo 原生 UI。
- [x] 不引入导出/导入/备份/旧 JSON 兼容逻辑。
- [x] 验证证据记录在对应任务和 `docs/regression-matrix.md` 中。

## 6. 回归命令

```sh
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
go build ./...
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
  GOOS=${target%/*} GOARCH=${target#*/} go build ./...
done
```

---

## 7. 实施验证记录（2026-12-20）

- `go mod tidy`：通过；`go.etcd.io/bbolt v1.5.1` 为直接依赖，无 SQLite/cgo 依赖。
- `gofmt -l ...`：无输出。
- `sh scripts/check-architecture.sh`：`architecture boundaries OK`。
- `go vet ./...`：通过。
- `go test ./... -count=1`：全部包通过。
- `go test -race ./... -count=1`：全部包通过。
- `go build ./...` 与 `CGO_ENABLED=0 go build ./...`：通过。
- 六端 `linux/amd64`、`linux/arm64`、`windows/amd64`、`windows/arm64`、`darwin/amd64`、`darwin/arm64` 无 cgo 构建：全部通过。
- `go tool mygo build -platform linux/amd64 -o dist`：通过，产物含 `mterm`、`libghostty-vt.so`、桌面条目、PNG 图标及 deb/rpm/tar.gz。
- `rg -n 'go\.etcd\.io/bbolt' --glob '*.go' --glob '!third_party/**'`：仅命中 `internal/infrastructure/store/bbolt`。
- 旧 JSON/导出/备份代码检索：仅测试中保留“旧文件被忽略”的验证用例；生产代码无旧存储旁路。
- 全仓 `go test -race ./...` 覆盖 bbolt 并发/回滚、连接关闭重连、传输池、UI 主线程队列及列表布局回归。
