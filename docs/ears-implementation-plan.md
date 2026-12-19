# mterm EARS 详细实现方案

版本：`0.9-plan`  
输入基线：`docs/ears-implementation.md`  
范围：Linux 桌面优先；MyGo 原生 UI；`terminal.View` + `libghostty-vt.so`；真实 SSH，不使用 WebView，不用本地 shell 冒充远端。

本文档不是完成声明。它把 EARS 清单收敛成可执行工作包；只有同时具备代码路径和验收证据，条目才能标为 `done`。当前主清单共 **176 条**（不含 ADR 编号），已按主表逐行复核。

---

## 0. 当前状态快照

| 范围 | done | partial | todo | n/a | 合计 |
|---|---:|---:|---:|---:|---:|
| P0 | 84 | 0 | 0 | 0 | 84 |
| P1 | 64 | 1 | 0 | 0 | 65 |
| P2 | 24 | 1 | 0 | 2 | 27 |
| 合计 | 172 | 2 | 0 | 2 | 176 |

结论：

- P0 已全部闭环，包含 5 分钟空闲连接 CPU 采样。
- P1 代码与证据已闭环；`BUILD-007` 保留为 `partial`，因为尚无远程 CI 全绿记录。
- P2 剩余：FIDO2/硬件密钥真机验收。串口 UI 当前暂缓，`SERIAL-001/002` 标记为 `n/a`；内部库和 Linux PTY 测试暂时保留。

### 0.1 闭环证据规则

每条 EARS 至少具备一种证据，并写回主表“验证”列：

- 单元测试：数据结构、状态机、协议、权限、脱敏、迁移、错误分支。
- 进程内集成测试：真实 SSH 服务端、PTY、resize、stdout/stderr、退出状态、取消和重连。
- UI 测试/截图：`ui.NewTester` 交互断言，或固定尺寸截图。
- 打包验证：`mygo build -platform linux/amd64` 后在隔离 HOME 启动，动态库可加载。
- 手工验收：仅用于必须桌面环境、系统钥匙串、硬件或显示服务器的条目，并保留环境与时间。

---

## 1. 当前架构

```text
main.go                 # 组合根、窗口、布局、页面、对话框与标签生命周期
settings.go             # 设置页、备份、资产导入导出
ui_features.go          # 分组、拖放、主机移动
ui_credentials.go       # 密钥生成
trusted_hosts_ui.go     # 已信任主机右侧列表、搜索、关联会话和删除管理
ui_import.go            # OpenSSH config 导入、快速连接
ui_shortcuts.go         # 标签和终端快捷键
sftp_ui.go              # SFTP 面板与传输任务
sftp_transfer_runtime.go # 传输连接池、全局限流与多文件调度
tools_ui.go             # 隧道、本地 Shell 终端生命周期
internal/model          # Host、Settings、SessionRecord、Macro、History
internal/store          # 原子 JSON、迁移、备份、导入导出、批量 CRUD
internal/sshx           # TCP/SSH、认证、PTY、ProxyJump、keepalive、命令通道
internal/session        # 可测试的会话状态机与有上限重连
internal/hostkey        # known_hosts 校验、列表、删除
internal/credential     # 私钥检查、Ed25519 生成
internal/security       # URL/路径/权限/脱敏
internal/terminalx      # terminal.Options 工厂
internal/history        # 有界历史、敏感命令过滤
internal/macro          # 宏 CRUD、危险命令、快捷键冲突
internal/sftpx          # SFTP 子系统适配
internal/transfer       # 临时文件、原子替换、重试、取消、流水线与断点续传
internal/tunnel         # local/remote/SOCKS5
internal/batch          # 有界并发、部分失败
internal/serial         # 串口校验、独占锁、读协程（UI 暂缓）
internal/localshell     # 独立进程组与关闭
```

依赖方向保持 `main -> internal/* -> model`。后台结果通过 `mygo.RunOnMain` 回到主线程；UI 不直接持有可变共享状态。

---

## 2. 核心契约

### 2.1 数据模型 v2

```go
type Host struct {
    ID, GroupID, Name, Addr string
    Port                    int
    User, Auth              string
    IdentityID, KeyPath     string
    Startup                 string
    Tags                    []string
    Notes, Environment      string
    Project                 string
    LastConnectedAt         time.Time
    Sort                    int
    ProxyJump               string
    AgentForwarding         bool
    CreatedAt, UpdatedAt    time.Time
}

type Settings struct {
    Dark, Collapsed                    bool
    SideWidth, FontSize                float32
    Nav                                int
    FontFamily, CursorStyle            string
    Scrollback, KeepaliveSecs          int
    Reconnect                          bool
    ConnectSecs                        int
    CursorBlink, CopyOnSelect          bool
    PaddingX, PaddingY                 int
    OSC52Write, OSC52Read              string
    ConfirmCloseAll                    bool
    ReconnectMax, ReconnectBaseSecs    int
    KeepaliveFails                     int
    AgentForwarding                    bool
    HistoryEnabled                     bool
    ReduceMotion                       bool
}

type SessionRecord struct {
    ID, HostID, Title, Status string
    ExitCode                  int
    OpenedAt, ClosedAt        time.Time
    ManualTitle               bool
}

type Macro struct{ ID, Name, Command, Shortcut, Scope string; Dangerous bool }
type HistoryEntry struct{ ID, HostID, Command, Source string; At time.Time }
```

`File` 持久化 `Version`、`Hosts`、`Groups`、`Keys`、`Settings`、`Sessions`、`ActiveTab`、`Macros`、`History`。秘密只允许引用，不允许新增密码或口令字段。

### 2.2 会话状态机

```text
idle -> connecting -> connected -> disconnected
                  \-> failed -> (bounded reconnect) -> connecting
```

约束：

- 每个标签独立 `context.CancelFunc` 和 generation。
- 取消、关闭、窗口退出幂等；关闭成功后旧 generation 的后台结果不得回写 UI。
- 重连保留标签和 `terminal.Terminal`，只替换底层 SSH Conn。
- `Max`、`Base`、`MaxDelay` 均有上限；达到上限显示“手动重连”。

### 2.3 终端配置工厂

`internal/terminalx.Options` 是唯一映射入口：

- `Scrollback`、`Cursor`、`NoBlink`、`Padding`、`Font`、`Theme`。
- `CopyOnSelect`、`NoClipboardWrite`、`ClipboardRead`。
- `OnTitle`、`OnExit`、`OnCopy`、`OpenLink`、`OnSearch`、`OnClipboardRequest`。
- `Conn` 必须是 `io.ReadWriteCloser + Resize`。

### 2.4 安全策略

- `security.HTTPURL`：仅 `http/https`，拒绝控制字符和空 host。
- `security.LocalPath`：拒绝绝对路径、`..`、NUL、控制字符和越界。
- `security.Redact`：密码、口令、token、私钥块和 agent 数据进入日志或诊断预览前统一脱敏。
- `security.EnsurePrivateFile`：只修正当前用户拥有的普通文件；symlink 或其他所有者拒绝。
- OSC 52 默认 `deny`；读剪贴板 `ask` 必须弹出显式确认。

---

## 3. Schema 与迁移

- 当前 `SchemaVersion = 2`。
- `Version == 1`：自动迁移并保留 `mterm.json.v1.bak`。
- `Version > 2`：拒绝写操作，保留原文件并报可诊断错误。
- 半截 JSON：不覆盖，显示启动错误；用户可从备份恢复。
- 备份恢复：校验 schema、大小后原子替换，先保留 `mterm.json.before-restore`。

---

## 4. 已完成能力

以下能力已有代码与测试/构建证据，已从实施队列移入回归集：

- 应用壳：原生 MyGo UI、合并工具栏/标签栏、可调左栏、无右栏/底栏、单实例锁、窗口状态。
- SSH：密码、私钥、agent、keyboard-interactive、ProxyJump 建链、PTY、resize、stdout/stderr、退出码、取消、keepalive 阈值、有界重连。
- 主机密钥：TOFU、指纹变化阻断、known_hosts 列表与删除。
- 主机与资产：CRUD、分组迁移、拖放排序、环境/项目/备注/标签参与搜索、JSON 导入导出、会话管理列表、MSSH/PuTTY/SecureCRT/MobaXterm/mterm CSV 导入与冲突策略、最近连接。
- 终端：复制/粘贴/清屏/搜索、链接确认、OSC 标题清洗、字体/光标/闪烁/内边距/主题、选中即复制。
- 标签：复制、重命名、关闭其他/全部确认、`Ctrl+Tab`、`Ctrl+Shift+Tab`、`Ctrl+1..9`、正常退出后恢复标签、异常退出后自动重连活动会话。
- 设置与存储：完整设置页、重置、数据目录、备份、schema 迁移、原子写入。
- P2 核心：SFTP 传输编排、local/remote/SOCKS5 隧道、本地 Shell 标签与进程组；串口 UI 当前暂缓。
- 文件传输优化：移除固定总超时，支持可关闭的无进展检测、SFTP 流水线与全局有界并发、断点续传、临时文件保留/清理、性能/严格持久化、自动/强制兼容、共享/独立连接，以及完整“文件传输”设置页。
- 构建：`mygo build -platform linux/amd64` 产物包含 `libghostty-vt.so`、desktop、PNG 图标和 deb/rpm/tar.gz；GitHub Actions 六端矩阵覆盖 Linux/Windows/macOS × amd64/arm64。

---

## 5. 剩余缺口与工作包

### 5.1 P0（0 条）

P0 已全部闭环，无剩余工作包。

### 5.2 P1（1 条）

| ID | 现状 | 下一步 | 验收证据 |
|---|---|---|---|
| BUILD-007 | partial | CI 已配置并可在本机逐步复现：gofmt、vet、test、race、build、`go tool mygo` 打包、SSH fixture。 | 远程 CI 全绿记录 |

### 5.3 P2（1 条）

| ID | 现状 | 下一步 | 验收证据 |
|---|---|---|---|
| CRED-011 | partial | 有 FIDO2/硬件密钥时通过 ssh-agent 完成真机验收；无设备时保留 partial。 | 硬件验收记录 |

当前版本不提供串口 UI，`SERIAL-001/002` 标记为 `n/a`；`internal/serial` 及其 Linux PTY 测试保留，待恢复 UI 后再补真实硬件验收。

---

## 6. 测试与验收计划

### 6.1 自动化测试

- `internal/store`：原子写、回滚、迁移、未来版本拒绝、备份恢复、导入导出。
- `internal/sessionimport`：Provider 识别、字段映射、预览遮罩、大小/行数限制、逐行校验和列表字段解析。
- `internal/sshx`：密码/私钥/agent、PTY、resize、stdout/stderr、退出码、取消、keepalive、100 次连接泄漏。
- `internal/credential`、`hostkey`、`security`：权限、格式、TOFU、脱敏、URL/路径。
- `internal/session`：重连上限、取消、并发幂等、替换旧连接。
- `internal/transfer`、`tunnel`、`batch`、`serial`、`localshell`：故障注入、生命周期、部分失败；传输额外覆盖无进展中止与禁用、流水线全局限流、断点续传、阻塞请求中止、兼容回退和持久化策略。
- 根包：标题清洗、错误分类、最近连接、1000 主机搜索 P95、主题对比度。

### 6.2 门禁

```bash
export PATH=/home/x/.local/go-toolchain/bin:/home/x/go/bin:$PATH
gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print)
go vet ./...
go test ./...
go test -race ./...
go build ./...
mygo build -platform linux/amd64
```

本轮结果：`gofmt` 无输出，`go vet`、单测、race、`go build` 和 `mygo build -platform linux/amd64` 全部通过。

### 6.3 当前产物

`dist/linux-amd64/`：

- `mterm`
- `libghostty-vt.so`
- `mterm.desktop`
- `icon.png`、`mterm.png`、`mterm-256x256.png`、`mterm-512x512.png`
- `mterm_0.1.0_amd64.deb`
- `mterm-0.1.0-1.x86_64.rpm`
- `mterm-0.1.0-linux-amd64.tar.gz`
- `PKGBUILD`、`install.sh`

---

## 7. 状态更新流程

1. 先实现，再写最小验证命令。
2. 保留原始 EARS 文本，只更新“现状”和“验证”。
3. `done` 必须同时有代码路径和测试/构建/手工证据。
4. 只满足部分验收条件时保持 `partial`，并写清剩余缺口。
5. 每轮完成后重新统计当前 EARS 基线（本轮为 180 条）；正则必须包含 `A11Y-*` 等带数字前缀的 ID。

---

## 8. 风险与外部依赖

| 风险 | 应对 |
|---|---|
| 无远程 CI 全绿记录 | 本机门禁与 CI 配置已就绪；`BUILD-007` 保持 partial |
| 串口 UI 暂缓 | 当前不暴露串口入口；保留 `internal/serial` 与测试，恢复 UI 时再做硬件验收 |
| 无 FIDO2 硬件 | ssh-agent 签名路径已测；`CRED-011` 保持 partial |
| 本地无 arm64 运行环境 | CI 通过 `ubuntu-24.04-arm` 原生构建 `linux/arm64`，并在 Windows/macOS runner 构建对应架构产物；真机运行验收仍按平台逐步补齐 |
| UI 组合根仍在 `main.go` | 核心域已拆包；`ADR-009` 明确本轮保留 UI 组合根，不列为发布阻塞 |

---

## 9. 完成定义

当前“第一版可用”已满足：

- 真实 SSH、PTY、输入输出和尺寸同步可用。
- 密码、私钥、ssh-agent 和 keyboard-interactive 有成功路径。
- 主机密钥确认与变化阻断可用。
- 主机 CRUD、标签、侧栏、搜索、设置和恢复可用。
- 取消、关闭、窗口退出通过 race 和泄漏测试。
- Linux amd64 构建、打包和动态库分发通过。

主清单已无 `todo`；剩余 3 条 `partial` 均需要本机无法提供的外部验收条件，不能以代码测试替代。
