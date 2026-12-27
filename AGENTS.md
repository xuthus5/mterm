# mterm 工程记忆

## UI 列表统一规范（全工程强制）

### 背景（勿重复踩坑）

MyGo 中 `s.NoWrap(true)` 会覆盖 `s.SingleLine(true)`：文字既不省略也不裁剪，会直接画到相邻列上，造成列表数据重叠。该问题已在会话树、会话管理、已信任主机、命令历史、密钥卡片、隧道快照、导入预览和文件管理等处统一修复。

禁止通过修改 `third_party/mygo` 绕过框架行为；统一通过 `internal/presentation/components/list.go` 的 helper 解决，`internal/presentation/app/ui_list.go` 仅提供包内别名。

### 强制规则

1. **列表单元格必须使用统一 helper**
   - 弹性列：`listGrowCellStyle(grow, maxWidth, attrs...)`，包含 `Grow + MinWidth(0) + NoShrink(false)`，并强制 `NoWrap(false) + SingleLine(true) + Overflow(ClipX)`。
   - 固定列：`listFixedCellStyle(width, attrs...)`，包含 `Width + NoShrink(true)` 并裁剪文本。
   - 纯文本/自定义单元格：`listCellStyle(attrs...)`；即使调用方传入 `s.NoWrap(true)`，helper 也必须最终覆盖为 `NoWrap(false)`。
2. **列表行容器必须使用 `listRowStyle(attrs...)`**
   - 强制 `MinWidth(0) + Overflow(ClipX)`，防止行的最小内容宽度把相邻列或侧栏撑开。
   - 适用于自定义 `ui.Row`、`ui.List(...).RowStyle(...)` 和 `ui.Tree(...).RowStyle(...)`。
3. **列宽在表头和数据行之间必须完全一致**
   - 固定列使用同一个宽度常量；图标占位宽度必须与行内图标宽度一致。
   - 表头 Button 做扁平化并显式对齐：`Padding(0)`、`BorderWidth(0)`、`Background(Transparent)`、`Justify(align)`、`TextAlign(align)`；弹性表头需 `NoShrink(false)`。
   - 文本默认左对齐，数值/时间按列约定右对齐；不要依赖按钮默认的居中对齐。
4. **长文本必须单行省略并提供完整内容入口**
   - 使用 `Tooltip` 或 `TooltipTruncated()` 暴露完整文件名、命令、地址、路径、指纹等。
   - 不允许通过隐藏列、压缩固定列或允许换行来掩盖宽度不足。
5. **窄右侧栏优先横向滚动，不得压缩或重叠**
   - 文件管理等窄侧栏：外层用 `ui.ScrollView().Style(s.Overflow(s.ScrollBoth))`，内部内容使用响应式显式宽度，例如：
     `s.Width(func() float32 { return filePanelListContentWidth(panelWidth, hasEntries) })`。
   - 表格内容的基准宽度至少为 `filePanelListMinWidth`，宽度变化随面板信号重算；不要在横向滚动容器内直接依赖 `Width(Fill)`，因为 MyGo 横向滚动时宽度无界，长文本会把内容按 intrinsic width 撑开。
   - 表头与数据行必须处于同一滚动内容内，整列一起横向滚动；内容宽度需要扣除面板边框，避免刚好达到阈值时出现 1px 横向滚动条。
6. **新增或修改列表必须补不重叠回归测试**
   - 至少验证：长文本不覆盖相邻列、固定列宽度不被压缩、行内容不越过视口/侧栏、横向滚动后右侧列可见且与表头对齐。
   - 复用现有测试工具：`textAccessInfo`、`accessInfo`、`assertColumnsOrdered`、`tt.Scroll(...)`；参考 `ui_list_test.go`、`sftp_ui_test.go`、`session_management_ui_test.go`、`trusted_hosts_ui_test.go`。
   - 视觉变化如属于预期布局调整，再运行 `go test -run TestCaptureLayoutBaselines -update-baselines .` 更新基线；不得用更新基线掩盖重叠问题。

### 检查命令

```sh
go test ./internal/presentation/app -run 'TestList|TestFilePanel|TestSessionManagement|TestTrustedHosts|TestHistoryLong|TestSidebarLong' -count=1
go test ./... -count=1
sh scripts/check-architecture.sh
go vet ./...
go build ./...
```

## 跨平台构建与 GitHub Actions 约定

- 所有桌面发行构建统一使用 `go tool mygo build -platform <goos>/<goarch> -o dist`；MyGo 不依赖 cgo，但 Windows 安装包（NSIS）与 macOS app/DMG 必须在对应原生 runner 上生成。
- CI 必须覆盖 `linux|windows|darwin` × `amd64|arm64` 六个组合；分支/PR 门禁为 `.github/workflows/ci.yml`，`main` 的滚动预发布由 `.github/workflows/nightly.yml` 处理，标签 `v*` 正式发布由 `.github/workflows/release.yml` 处理。
- 平台专属 Go 代码必须用 build tags 隔离，参考 `internal/localshell/process_*.go`、`internal/security/owner_*.go`；涉及平台代码时至少运行对应 `GOOS/GOARCH` 的 `go build ./...`。
- 版本号统一由 `scripts/ci/resolve-version.sh` 解析：tag 构建去掉前缀 `v`，普通构建读取 `mygo.json`；nightly 使用 `<mygo.json 版本>-nightly.<run_number>` 并滚动更新 `nightly` 标签与 prerelease。
- 版本的发布产物命名：Linux `.tar.gz`/`.deb`/`.rpm`；Windows `-setup.exe` 与 `-portable.zip`；macOS `.dmg` 与 `.app.zip`；每个平台附 `-SHA256SUMS`，发布 job 再生成聚合校验和与 provenance attestation。

## 分层与依赖方向（全工程强制）

```text
presentation -> application -> domain
infrastructure -> application/domain ports
cmd/mterm -> presentation + infrastructure + application（唯一 composition root）
```

- `internal/domain` 只含纯 Go 模型和规则；禁止依赖 MyGo UI、bbolt、SSH/SFTP 适配器或基础设施包。
- `internal/application` 只定义用例和端口；禁止依赖 bbolt、MyGo UI、具体 SSH/SFTP 或 presentation。
- `internal/presentation` 只通过 application 服务和端口访问能力；禁止导入 bbolt、旧 `internal/store` 或具体 SSH/SFTP 实现。
- `internal/infrastructure` 实现 application 端口，不得反向依赖 presentation。
- 只有 `internal/infrastructure/store/bbolt` 可以直接导入 `go.etcd.io/bbolt`。
- 架构边界由 `sh scripts/check-architecture.sh` 检查，并接入 `scripts/ci-local.sh` 与 `.github/workflows/ci.yml`。

## 存储与凭据（bbolt）

- 唯一结构化存储为 `<UserData>/mterm.db`（bbolt，目录 `0700`、文件 `0600`）；不读取、不迁移、不兼容旧 `mterm.json`、`history.json`、`window-state.json`。
- 不做资产导出、导入、配置备份或恢复；OpenSSH config 与 CSV 会话导入仍保留，但只写入 bbolt。
- bucket 包括 `meta`、`hosts`、`groups`、`identities`、`identity_paths`、`sessions`、`macros`、`history`、`credentials`、`settings`、`window_state`、`tunnels`、`audit`；当前 `SchemaVersion = 3`，详见 [`docs/storage-bbolt.md`](docs/storage-bbolt.md)。
- 隧道配置按主机保存在 `tunnels` bucket，运行时监听与状态只存内存；删除主机必须同事务级联删除其隧道配置，并在确认框提示数量。
- 设置按 `ui/terminal/connection/security/transfer/shortcuts/mcp/ai-assistant` 逻辑分组存为 JSON key；旧 `ai` 分组在打开数据库时迁移到 `mcp` 与 `ai-assistant` 并删除。窗口状态通过 `mygo.WindowStateStore` 写入 `window_state`，退出时由 composition root 在 MyGo 返回后关闭 DB。
- 命令历史默认上限 `1000` 条，可在设置中配置为 `1..10000`（硬上限 `10000`）；同一主机的重复命令移到最前，追加、去重与裁剪在同一写事务内。SSH Bash 会话通过会话级 shell 集成回传最终执行的完整命令行，不按按键字节猜测；`known_hosts`、私钥文件、`mterm.log`、`session-running` 继续独立于 bbolt。
- 当前阶段按用户要求允许将主机密码/私钥口令明文保存在独立 `credentials` bucket（键为 `hostID#password` / `hostID#passphrase`）；后续安全加固必须迁移到加密存储或系统钥匙串。
- 凭据读取顺序为内存 → bbolt `credentials` → 系统钥匙串（钥匙串命中时回填 bbolt）；主机表单、密码提示、CSV 导入均统一走 `CredentialService`。
- MCP Token（`mcp#server_token`）与模型提供商 API Key（`assistant#provider#<profileID>#api_key`）直接写入 bbolt `credentials` bucket，不使用系统钥匙串；删除主机时不得误删这些应用级密钥。
- 删除主机在同一 bbolt 事务中清理 `hostID#` 凭据；认证失败必须清除错误凭据与内存缓存；复制主机同步复制本地凭据。
- bbolt 删除数据后不会自动缩小文件；需要空间回收时按 [`docs/storage-bbolt.md`](docs/storage-bbolt.md) 的重建/压缩维护策略处理。

## 重构状态

- 分层与 bbolt 存储重写已按 [`docs/ears-storage-refactor.md`](docs/ears-storage-refactor.md) 完成（38/38），验证记录见该清单与 [`docs/regression-matrix.md`](docs/regression-matrix.md)。
