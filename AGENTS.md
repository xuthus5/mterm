# mterm 工程记忆

## UI 列表统一规范（全工程强制）

### 背景（勿重复踩坑）

MyGo 中 `s.NoWrap(true)` 会覆盖 `s.SingleLine(true)`：文字既不省略也不裁剪，会直接画到相邻列上，造成列表数据重叠。该问题已在会话树、会话管理、已信任主机、命令历史、密钥卡片、隧道快照、导入预览和文件管理等处统一修复。

禁止通过修改 `third_party/mygo` 绕过框架行为；统一在应用层通过 `ui_list.go` 的 helper 解决。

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
go test . -run 'TestList|TestFilePanel|TestSessionManagement|TestTrustedHosts|TestHistoryLong|TestSidebarLong' -count=1
go test ./... -count=1
go vet ./...
go build ./...
```

## 跨平台构建与 GitHub Actions 约定

- 所有桌面发行构建统一使用 `go tool mygo build -platform <goos>/<goarch> -o dist`；MyGo 不依赖 cgo，但 Windows 安装包（NSIS）与 macOS app/DMG 必须在对应原生 runner 上生成。
- CI 必须覆盖 `linux|windows|darwin` × `amd64|arm64` 六个组合；工作流为 `.github/workflows/ci.yml`，标签 `v*` 发布由 `.github/workflows/release.yml` 处理。
- 平台专属 Go 代码必须用 build tags 隔离，参考 `internal/localshell/process_*.go`、`internal/security/owner_*.go`；涉及平台代码时至少运行对应 `GOOS/GOARCH` 的 `go build ./...`。
- 版本号统一由 `scripts/ci/resolve-version.sh` 解析：tag 构建去掉前缀 `v`，普通构建读取 `mygo.json`。
- 版本的发布产物命名：Linux `.tar.gz`/`.deb`/`.rpm`；Windows `-setup.exe` 与 `-portable.zip`；macOS `.dmg` 与 `.app.zip`；每个平台附 `-SHA256SUMS`，发布 job 再生成聚合校验和与 provenance attestation。
