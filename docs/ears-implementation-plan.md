# mterm EARS 实施计划

版本：`1.0`
输入基线：`docs/ears-implementation.md`、`docs/ears-storage-refactor.md`
范围：Linux/Windows/macOS 桌面应用，MyGo 原生 UI，无 WebView，真实 SSH + 远端 PTY。

AI/MCP 能力设计见 [`ai-mcp-design.md`](ai-mcp-design.md)，实施任务见 [`ears-ai-mcp.md`](ears-ai-mcp.md)。

主题系统设计与实施任务见 [`theme-system-design.md`](theme-system-design.md)、[`ears-theme-system.md`](ears-theme-system.md)。

## 0. 当前状态

| 范围 | 状态 | 说明 |
|---|---|---|
| 产品 EARS | 可用基线 | 终端、SSH/SFTP、隧道、本地 Shell、宏、历史、设置、主机/分组/密钥/已信任主机均可用 |
| 分层与 bbolt 重构 | 38/38 完成 | 详见 `docs/ears-storage-refactor.md` |
| 主题系统 | 42/42 完成 | 应用框架主题与终端主题独立配置，详见 `docs/ears-theme-system.md` |
| 存储设计 | schema v1 | 唯一结构文件为 `<UserData>/mterm.db`，详见 `docs/storage-bbolt.md` |
| 构建矩阵 | 已配置 | Linux/Windows/macOS × amd64/arm64 六端构建；原生 runner 生成平台安装包 |
| 明确不做 | 移除 | 资产导出、导入资产、配置备份/恢复、旧 JSON 兼容、审计日志、多主机批量执行 UI、串口 UI |

## 1. 分层结构

```text
cmd/mterm/main.go              # 唯一 composition root
internal/domain/               # 纯 Go 模型和规则，不依赖 UI/存储/网络适配器
  model/                       # Host、Group、Identity、Settings、SessionRecord、Macro、HistoryEntry、WindowState
  history/                     # 敏感命令过滤与搜索匹配
  macro/                       # 宏校验、快捷键冲突与危险命令
  security/                    # URL、路径、脱敏规则
  session/                     # 会话状态机
  sessionimport/               # CSV 映射/解析
  sshconfig/                   # OpenSSH config 解析与快速连接
  transfer/                    # 传输协议无关类型与错误
internal/application/          # 用例与端口；只依赖 domain 与标准库
  ports.go
  *_service.go
  connection_manager.go
  transfer_runtime.go
  fakes/                       # 仓储与外部端口的内存 fake
internal/infrastructure/       # 端口实现
  store/bbolt/                 # 唯一 import go.etcd.io/bbolt 的包
  ssh/ sftp/ transfer/ tunnel/
  hostkey/ keyring/ credential/ fileperm/
  configimport/ sessionimport/ sessionmarker/
  localshell/ serial/ terminalx/ logx/ batch/
internal/presentation/         # MyGo 原生 UI
  app/ components/ pages/ theme/ i18n/
internal/platform/pane/        # 窗格 key 工具
```

依赖规则：`presentation -> application -> domain`；`infrastructure -> application/domain 端口`；`cmd/mterm -> presentation + infrastructure + application`。`scripts/check-architecture.sh` 在 CI 中强制检查。

## 2. 存储与窗口状态

- 数据库：`<UserData>/mterm.db`，目录 `0700`、文件 `0600`，2 秒锁等待超时。
- schema：`meta/schema_version = 1`；未来版本返回 `ErrFutureSchema` 且不修改文件，非法版本返回 `ErrCorrupt`。
- bucket：`meta`、`hosts`、`groups`、`identities`、`identity_paths`、`sessions`、`macros`、`history`、`credentials`、`settings`、`window_state`。
- 设置：按 `ui/terminal/connection/security/transfer/shortcuts` 分组 JSON 原子读写。
- 历史：时间戳 + 单调序号有序 key；10000 条上限，追加与裁剪同事务。
- 凭据：独立 `credentials` bucket 明文存储（当前过渡方案），读取顺序内存 → bbolt → 系统钥匙串；认证失败和删除主机清理。
- 窗口状态：实现 `mygo.WindowStateStore`，在 `mygo.App.Run()` 返回后由 composition root 关闭数据库。
- 不使用、不迁移、不兼容旧 JSON；文件删除后 bbolt 不自动缩小，维护策略见 `docs/storage-bbolt.md`。

## 3. 核心运行能力

- SSH：密码、私钥、OpenSSH 用户证书、ssh-agent、keyboard-interactive、ProxyJump、PTY、resize、keepalive、取消与有上限重连。
- 主机密钥：未知确认、指纹变化阻断、应用私有 `known_hosts`，只读兼容 `~/.ssh/known_hosts`。
- 终端：MyGo `terminal.View` + `libghostty-vt.so`，复制/粘贴/搜索/链接确认/OSC 52/选择即复制/右键行为/光标闪烁。
- 标签与分屏：多标签、左右分屏、窗格独立连接与重连、正常退出恢复、异常退出自动重连。
- SFTP 与文件传输：无固定总超时、有界全局并发、流水线请求、断点续传、临时文件保留策略、共享/独立连接、兼容模式及完整设置页。
- 其他：本地 Shell、local/remote/SOCKS5 隧道、宏侧栏快速输入、CSV/SSH config 导入、已信任主机管理、密钥管理。

## 4. 测试与门禁

```sh
go mod tidy
test -z "$(gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print))"
sh scripts/check-architecture.sh
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go build ./...
CGO_ENABLED=0 go build ./...
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
  GOOS=${target%/*} GOARCH=${target#*/} CGO_ENABLED=0 go build ./...
done
go tool mygo build -platform linux/amd64 -o dist
```

当前结果（2026-12-20）：以上命令全部通过；无 cgo、无 SQLite 依赖；`go tool mygo build` 产物包含 `mterm`、`libghostty-vt.so`、桌面条目、图标及 deb/rpm/tar.gz。

分组命令与 EARS 映射见 `docs/regression-matrix.md`。

## 5. 外部依赖与已知限制

| 项 | 说明 |
|---|---|
| 凭据加密 | 当前按用户确认使用 bbolt 明文 `credentials` bucket；安全阶段在仓储端口后替换加密 codec 或系统钥匙串 |
| 硬件密钥真机验收 | ssh-agent 签名路径已测；FIDO2 需要硬件环境验收 |
| 串口 UI | 当前不提供 UI，保留 `internal/infrastructure/serial` 与 Linux PTY 测试 |
| 原生平台打包 | Windows NSIS、macOS app/DMG 需在对应原生 runner 生成；CI 已覆盖六端 |
| 远程 CI 状态 | 本机门禁已通过；远程工作流结果以 GitHub Actions 运行记录为准 |

## 6. 完成定义

- 每项 EARS 有对应生产代码路径，无 TODO/占位实现/旧存储旁路。
- 有单元或集成测试；存储与并发路径通过 `-race`。
- 六端无 cgo 构建与 MyGo 原生 UI 不被破坏。
- 不引入资产导出/导入、备份/恢复或旧 JSON 兼容逻辑。
- 验证证据记录在 `docs/ears-storage-refactor.md` 与 `docs/regression-matrix.md`。
