# mterm 主题系统 EARS 任务清单

版本：`0.1`  
状态：已完成（42/42，全部任务为 `done`）  
日期：2026-12-22  
设计依据：[`theme-system-design.md`](theme-system-design.md)  
范围：应用框架主题与终端主题，MyGo 原生 UI、Ghostty 终端主题适配、设置页、bbolt 持久化、跨平台构建。

> 本清单只定义需求和验收条件，不包含生产代码改动。后续启动实现时按 Phase 0 到 Phase 4 推进，并在每项完成后补齐验证证据。

## 0. 约定

### 0.1 优先级

| 标记 | 含义 |
|---|---|
| P0 | 本轮主题系统商用闭环必需 |
| P1 | 重要增强能力，可在 P0 闭环后追加 |
| P2 | 后续可选能力 |

### 0.2 状态

- `done`：已有生产代码和自动化/手工验证证据。
- `doing`：本轮正在实现。
- `todo`：尚未实现；本清单初始全部为 `todo`。

### 0.3 EARS 句式

- 通用：系统必须……
- 事件驱动：当……时，系统必须……
- 状态驱动：在……状态下，系统必须……
- 异常：如果……，系统必须……
- 可选：如果启用……，系统必须……

### 0.4 已锁定决策

- 应用框架主题与终端主题是两个独立主题域；不能把 Ghostty 617 个终端主题直接作为应用 UI 主题。
- 应用框架主题默认仍为 `new_york`；每个应用 preset 必须同时提供 Light 和 Dark 完整色板。
- 应用主题使用 `ThemePreset` + `Dark` 选择 preset 和明暗变体；首版不新增“跟随系统”字段。
- 终端主题默认 `follow_app`；`new_york` 配套现有 `NewYorkTerminal`。终端 `single`/`dual` Ghostty 模式独立于应用主题。
- 终端主题复用 MyGo 插件的 `GhosttyThemes()`、`GhosttyTheme()`、`ParseGhosttyTheme()`；不复制主题表、不修改 `third_party/mygo` 来绕过框架行为。
- 首版不读取或写入 Ghostty 的 `config`；不把透明度、模糊、字体、padding、光标样式和 keybind 混入颜色主题。
- 新增主题字段只扩展 `settings/ui` 的既有语义和 `settings/terminal` JSON，不新增 bucket、不修改 bbolt schema 版本。
- 应用字体、终端字体和 Reduce Motion 保持独立设置；不把它们绑进颜色主题。
- 设置页采用草稿与即时预览：取消/关闭恢复已应用值，保存后持久化并应用到窗口和现有终端。

## 1. 任务分组总览

| 分组 | 任务数 | 主要内容 |
|---|---:|---|
| `THEME-ARCH-*` | 7 | 双主题域、数据模型、注册表、解析器、缓存与错误边界 |
| `THEME-APP-*` | 6 | 应用框架主题 preset、运行时、窗口背景、预览提交和对比度 |
| `THEME-TERM-*` | 6 | Ghostty 终端主题发现、模式解析、新建/现有终端、回退和刷新 |
| `THEME-CFG-*` | 5 | Settings/model/bbolt 字段、默认值、迁移、名称校验和架构边界 |
| `THEME-UI-*` | 7 | 通用外观区、终端主题区、搜索、虚拟列表、预览、保存和可访问性 |
| `THEME-MIG-*` | 4 | 硬编码颜色治理、New York 基线保护、几何/字体/动效边界 |
| `THEME-TEST-*` | 7 | 单元、UI、运行时、端到端、架构、跨平台和最终门禁 |

## 2. 详细 EARS 任务

### 2.1 主题架构

#### THEME-ARCH-001 双主题域与依赖边界（P0，done）

**EARS**：系统必须将应用框架主题与终端主题作为两个独立的主题域；应用主题代码不得依赖终端主题解析结果，终端主题代码不得修改应用 UI Token；两者只能通过显式的 `follow_app` 配套终端色板规则关联。

**实现任务**：

- [x] 明确 `AppThemeSpec`/`AppPalette`/`AppTokens` 与 `TerminalThemeSettings` 的职责边界。
- [x] 在 `internal/presentation/theme` 分离应用主题解析与终端主题解析入口。
- [x] 确认 `internal/domain/model` 不导入 MyGo UI、MyGo terminal 或 bbolt。
- [x] 在 `internal/infrastructure/terminalx` 只通过注入的解析回调获取 `*terminal.Theme`。

**验收与证据**：

- [x] `sh scripts/check-architecture.sh` 通过。
- [x] 代码审查确认终端主题变更不会修改应用 `ui.Theme`，应用主题变更不会隐式改写终端 Ghostty 选择。

**依赖**：无。

#### THEME-ARCH-002 应用主题数据模型与语义 Token（P0，done）

**EARS**：系统必须为应用框架主题定义完整的语义 Token 模型，至少覆盖背景、表面、边框、文本、强调色、状态色、选区、焦点、滚动条、反色、遮罩、阴影和危险按钮文字；每个应用 preset 必须同时提供 Light 和 Dark 两套完整 Token。

**实现任务**：

- [x] 定义 `AppThemeSpec`、`AppPalette`、`AppTokens` 和必要的 `AppGeometry` 类型。
- [x] 定义 `ui.Theme` 已有字段与 mterm 专用 Token 的映射表。
- [x] 为 `Scrim`、`Shadow`、`ShadowStrong`、`OnDanger`、`OverlaySurface`、`OverlayText` 建立统一来源。
- [x] 禁止组件通过 preset ID 分支读取不同色板。

**验收与证据**：

- [x] 单元测试验证每个 preset 的 Light/Dark Token 完整且可解析。
- [x] 代码审查确认组件使用语义 Token/helper，不直接判断主题 ID。

**依赖**：`THEME-ARCH-001`。

#### THEME-ARCH-003 应用主题 preset 注册表与解析器（P0，done）

**EARS**：当应用解析主题时，系统必须根据 `ThemePreset` 和 `Dark` 从应用主题注册表返回 `*ui.Theme` 与 mterm 专用 Token；如果 preset 为空或未知，系统必须回退到 `new_york` 并产生可诊断 warning。

**实现任务**：

- [x] 在 `internal/presentation/theme` 建立应用 preset 注册表。
- [x] 实现 `ResolveAppTheme(preset, dark)`，返回 `*ui.Theme` 和 `AppTokens`。
- [x] 保留 `new_york` 为默认 preset，并将现有 `theme.NewYork` 收敛为 preset 构造逻辑。
- [x] 对未知 preset 输出 warning，不 panic、不返回不完整 `ui.Theme`。

**验收与证据**：

- [x] `new_york` 的 Light/Dark 解析结果与当前视觉基线一致。
- [x] 未知 preset、空 preset、大小写差异的行为有测试。
- [x] 业务组件不再直接调用 `theme.NewYork`。

**依赖**：`THEME-ARCH-002`。

#### THEME-ARCH-004 终端主题设置模型与模式（P0，done）

**EARS**：系统必须定义终端主题设置模型，包含 `follow_app`、`single`、`dual` 三种模式；在 `follow_app` 模式下必须使用当前应用 preset 的配套终端色板，在 `single` 模式下同一 Ghostty 主题用于两种明暗，在 `dual` 模式下必须分别使用浅色和深色 Ghostty 主题。

**实现任务**：

- [x] 在领域模型定义 `TerminalThemeSettings`、模式常量和默认值。
- [x] 定义模式枚举字符串 `follow_app`、`single`、`dual`，禁止把任意字符串当作模式。
- [x] 明确 `Theme`/`DarkTheme` 的参数语义，供终端解析器和终端适配层共享。
- [x] 明确 `follow_app` 默认使用 `NewYorkTerminal` 配套色板。

**验收与证据**：

- [x] 三种模式在模型层的序列化/反序列化和默认值测试通过。
- [x] 默认设置解析为 `follow_app`，不改变现有用户终端外观。

**依赖**：`THEME-ARCH-001`。

#### THEME-ARCH-005 终端主题解析器与 Ghostty 适配（P0，done）

**EARS**：当终端解析主题时，系统必须复用 MyGo 插件提供的 Ghostty 主题目录和解析器，不得在 mterm 重复实现 Ghostty 主题表或颜色解析语法；解析结果必须转换为 `terminal.Options` 可消费的 `Theme`/`DarkTheme` 对。

**实现任务**：

- [x] 在 `internal/presentation/theme` 实现 `ResolveTerminalThemes(settings)`。
- [x] 使用 `terminal.GhosttyThemes()` 获取内置和用户主题名。
- [x] 使用 `terminal.GhosttyTheme(name)` 解析单个主题。
- [x] 复用 `terminal.Theme` 的现有缺失颜色回退规则，不在 mterm 另写颜色推导。
- [x] 不复制 `third_party/mygo/plugins/terminal/ghostty_themes.go` 的内容。

**验收与证据**：

- [x] `follow_app`、`single`、`dual` 三种解析结果通过单元测试。
- [x] Ghostty 内置主题和用户主题目录均能解析。
- [x] mterm 代码中不存在第二份 Ghostty 主题清单或解析器。

**依赖**：`THEME-ARCH-004`。

#### THEME-ARCH-006 主题关系与 `follow_app` 配套终端色板（P0，done）

**EARS**：当终端使用 `follow_app` 时，系统必须使用当前应用 preset 显式提供的配套终端色板；如果该 preset 没有配套终端色板，系统必须回退到 `NewYorkTerminal`，不得根据应用 UI 颜色自动推导 ANSI palette；当终端使用 `single` 或 `dual` 时，应用 preset 变化不得改变终端主题。

**实现任务**：

- [x] 在 `AppThemeSpec` 中预留可选配套终端色板（`TerminalLight`/`TerminalDark` 或 `TerminalThemePair`），仅用于 `follow_app`。
- [x] `new_york` preset 明确配套 `NewYorkTerminal(false)` / `NewYorkTerminal(true)`。
- [x] 明确无配套色板时的 `NewYorkTerminal` 回退规则。
- [x] 明确应用主题改变时，只有 `follow_app` 终端需要重新解析。

**验收与证据**：

- [x] 测试覆盖 `new_york`、无配套色板 preset、`single`/`dual` 独立终端。
- [x] 应用 preset 变化不会修改 `single`/`dual` 终端当前 Ghostty 选择。

**依赖**：`THEME-ARCH-003`、`THEME-ARCH-005`。

#### THEME-ARCH-007 主题缓存、刷新与错误边界（P0，done）

**EARS**：系统必须缓存已解析的应用主题和终端主题结果；主题目录列表和预览解析不得在每帧渲染、每个输入事件或普通 Dynamic 绑定中扫描磁盘；刷新主题目录或保存设置后必须使相关缓存失效。

**实现任务**：

- [x] 应用主题按 `(preset, dark)` 缓存结果。
- [x] 终端主题按 `(mode, light, dark, appPreset)` 缓存结果。
- [x] 主题目录按选择器会话加载并支持显式刷新。
- [x] 预览按主题名懒加载并缓存，避免打开选择器时解析全部 617 个主题。
- [x] 缓存失效与刷新错误不影响应用启动和终端运行。

**验收与证据**：

- [x] 帧/Dynamic 路径不调用 `GhosttyThemes()` 或读取主题文件。
- [x] 目录刷新后新增/删除的用户主题可见。
- [x] 相关测试覆盖缓存命中和刷新失效。

**依赖**：`THEME-ARCH-003`、`THEME-ARCH-005`。

### 2.2 应用框架主题

#### THEME-APP-001 New York 默认 preset 与视觉兼容（P0，done）

**EARS**：系统必须将当前 `new_york` 注册为默认应用主题 preset，并保持现有 Light/Dark 色板、圆角、间距、字体和窗口背景的视觉基线；升级后未修改主题的用户不得出现非预期视觉变化。

**实现任务**：

- [x] 将现有 `NewYork` 色板迁移到 `new_york` preset 定义。
- [x] 保留 `ThemePreset` 默认值 `new_york` 和 `Dark` 默认 `false`。
- [x] 保留现有 `ui.Theme` 的圆角、间距、焦点环和滚动条相关值。
- [x] 保证 `TestNewYorkDefaultsToLight` 等现有基线测试继续通过。

**验收与证据**：

- [x] 新安装和旧数据库加载都得到 `new_york` 与同样的默认颜色。
- [x] New York 的现有截图基线不被无意改变。

**依赖**：`THEME-ARCH-002`、`THEME-ARCH-003`。

#### THEME-APP-002 应用主题 preset 目录与扩展规则（P0，done）

**EARS**：系统必须维护独立的应用程序 preset 目录，每个 preset 必须提供唯一 ID、显示名称、Light/Dark 完整色板和可选的配套终端色板；新增 preset 不得要求修改业务组件，不得把 Ghostty 主题名加入应用主题目录。

**实现任务**：

- [x] 提供 `AppThemePresets()` 或等价目录供设置页读取。
- [x] 为 preset 定义唯一 ID、名称和 Light/Dark 完整性校验。
- [x] 确认 `new_york` 为目录默认项；后续 preset 只能通过新增完整定义加入。
- [x] 明确 Ghostty 主题目录不参与应用主题选择。

**验收与证据**：

- [x] preset 目录单测检查 ID 唯一、名称非空、Light/Dark 完整。
- [x] 设置页只展示应用 preset，不展示 Ghostty 主题。

**依赖**：`THEME-APP-001`。

#### THEME-APP-003 应用主题运行时、窗口背景与多窗口同步（P0，done）

**EARS**：当应用启动、保存应用主题或切换明暗时，系统必须解析当前 preset 并将 `ui.Theme` 应用到主窗口和设置窗口，同时更新所有原生窗口的背景色；启动窗口的 `WindowOptions.BackgroundColor` 必须来自当前主题背景，不得使用固定的浅色常量。

**实现任务**：

- [x] 将 `a.theme()` 改为调用 `ResolveAppTheme`。
- [x] 主窗口和设置窗口的 `ui.Dynamic` 都订阅应用主题和明暗信号并调用自己的 `SetTheme`。
- [x] 启动创建主窗口和设置窗口时使用解析后的 `Background` 作为 `WindowOptions.BackgroundColor`。
- [x] 运行时主题变化后调用 `Window.SetBackgroundColor` 更新窗口背景。
- [x] 设置窗口句柄如果需要同步背景色，补齐相应接口。

**验收与证据**：

- [x] 主窗口与设置窗口同时切换，不出现一个窗口更新另一个未更新的情况。
- [x] 深色主题启动时第一帧前背景不出现浅色闪烁。
- [x] 运行时切换后窗口背景和 `s.Palette.Background` 一致。

**依赖**：`THEME-APP-001`、`THEME-ARCH-006`。

#### THEME-APP-004 应用主题切换不重建终端或会话树（P0，done）

**EARS**：当用户切换应用主题或明暗时，系统必须只更新主题、窗口背景和必要的 `follow_app` 终端色板，不得递增 `a.rev`、销毁终端、重建会话树或重新创建所有会话视图。

**实现任务**：

- [x] 检查 `applyTheme` 与 `a.rev` 的调用关系，确保主题切换不触发全局重建。
- [x] 只在终端为 `follow_app` 且解析结果变化时调用现有终端 `SetTheme`。
- [x] 主题切换只使用 MyGo 的局部重绘机制。
- [x] 验证主窗口、设置窗口和 `single`/`dual` 终端的独立行为。

**验收与证据**：

- [x] 切换应用主题前后终端对象、PTY/连接和会话树保持同一实例。
- [x] 回归测试断言不增加 `a.rev` 或会话树重建次数。
- [x] `MYGO_CHECK_DAMAGE=1` 相关测试通过。

**依赖**：`THEME-APP-003`。

#### THEME-APP-005 应用主题草稿、预览、取消和保存（P0，done）

**EARS**：当用户在设置页选择应用主题或切换明暗时，系统必须即时预览解析后的界面主题和窗口背景，但预览不得写入 bbolt；如果用户取消或关闭设置，系统必须恢复进入设置前的已应用值；如果用户保存，系统必须持久化并保留预览值。

**实现任务**：

- [x] 在设置表单中保存应用主题 preset 和明暗的草稿信号。
- [x] 设置页打开时捕获当前已应用外观状态。
- [x] 预览时更新主窗口、设置窗口和主题相关背景，不写存储。
- [x] 取消/关闭和保存分别执行恢复或提交。
- [x] 处理设置页打开期间顶部明暗快捷按钮与草稿状态的一致性。

**验收与证据**：

- [x] 取消后主窗口和设置窗口恢复打开设置前的主题。
- [x] 保存后重启应用保留新主题。
- [x] 预览阶段 bbolt 中的 `settings/ui` 不发生变化。

**依赖**：`THEME-APP-003`。

#### THEME-APP-006 应用主题对比度与无障碍验收（P0，done）

**EARS**：每个应用主题 preset 的 Light 和 Dark 两套色板都必须满足可读性门槛：正文/背景和次要文本/背景对比度不低于 4.5，控件边界/背景不低于 3.0，主按钮文字/强调色不低于 4.5，焦点态和危险操作必须可辨识。

**实现任务**：

- [x] 将现有 `TestThemeContrastAA` 扩展为遍历所有应用 preset 和两种明暗。
- [x] 为每个 preset 检查 `Text`、`TextMuted`、`BorderStrong`、`AccentText`、焦点和状态色。
- [x] 视觉验收检查悬停、按下、选中、禁用、错误和危险操作状态。
- [x] 新增 preset 时自动纳入对比度测试，不允许只测试 New York。

**验收与证据**：

- [x] 所有 preset 的自动化对比度测试通过。
- [x] 视觉验收记录包含 Light/Dark 关键组件状态。

**依赖**：`THEME-APP-002`。

### 2.3 终端主题

#### THEME-TERM-001 Ghostty 内置/用户主题发现与目录（P0，done）

**EARS**：当用户打开终端主题选择器或刷新列表时，系统必须通过 MyGo 插件发现 Ghostty 内置主题和用户主题目录中的主题；用户主题与内置主题同名时遵循 MyGo/Ghostty 的用户目录优先规则，不得在 mterm 复制主题文件。

**实现任务**：

- [x] 在终端主题目录适配层调用 `terminal.GhosttyThemes()`。
- [x] 明确 Windows、Linux、macOS 主题目录行为由 MyGo 插件负责。
- [x] 提供主题名称列表、总数和刷新入口。
- [x] 不修改或复制 Ghostty 主题目录文件。

**验收与证据**：

- [x] 内置主题和临时用户主题目录都能被列出。
- [x] 同名用户主题按 Ghostty 规则覆盖内置主题。
- [x] 主题发现不修改用户文件。

**依赖**：`THEME-ARCH-005`。

#### THEME-TERM-002 终端主题模式解析与 Options 映射（P0，done）

**EARS**：系统必须按 `follow_app`、`single`、`dual` 三种模式解析终端主题，并将结果正确映射到 `terminal.Options.Theme` 和 `terminal.Options.DarkTheme`：`single` 只设置 `Theme`，`dual` 设置成对主题，`follow_app` 使用当前应用 preset 的配套终端色板。

**实现任务**：

- [x] 实现 `ResolveTerminalThemes` 的三种模式分支。
- [x] `single` 模式返回 `Theme=GhosttyTheme(light)`、`DarkTheme=nil`。
- [x] `dual` 模式返回 `Theme=GhosttyTheme(light)`、`DarkTheme=GhosttyTheme(dark)`。
- [x] `follow_app` 模式按 `THEME-ARCH-006` 获取配套终端色板并处理回退。
- [x] 将解析结果映射到 `terminalx.Options`。

**验收与证据**：

- [x] 三种模式的 `Options.Theme`/`DarkTheme` 值有单元测试。
- [x] `single` 在应用明暗切换时保持同一主题。
- [x] `dual`/`follow_app` 在明暗切换时选择对应主题。

**依赖**：`THEME-ARCH-004`、`THEME-ARCH-006`。

#### THEME-TERM-003 新建终端主题注入（P0，done）

**EARS**：当创建新终端时，`terminalx.NativePort` 必须使用 `TerminalSpec.Settings` 调用注入的终端主题解析器，并将解析出的 Light/Dark 主题写入终端选项；如果主题解析失败，必须使用 New York 回退主题创建终端，不得阻止终端连接。

**实现任务**：

- [x] 为 `terminalx.NativePort` 增加主题解析回调依赖。
- [x] 在 `Create` 中解析并设置 `Options.Theme` 和 `Options.DarkTheme`。
- [x] 调整 `Dependencies.TerminalPortFactory` 和 `cmd/mterm` composition root 的接线。
- [x] 解析错误仅产出 warning，不向上阻断终端创建。

**验收与证据**：

- [x] 新建终端接收到当前保存的终端主题。
- [x] `follow_app` 新终端接收到应用 preset 配套主题。
- [x] 主题文件缺失时终端仍可创建。

**依赖**：`THEME-TERM-002`。

#### THEME-TERM-004 现有终端热更新、明暗切换和 OSC 行为（P0，done）

**EARS**：当用户保存终端主题设置或应用 preset 变化且终端处于 `follow_app` 时，系统必须对已经打开的终端调用 `SetTheme`，使其无需重连或被重建即可显示新配色；当应用切换明暗时，成对主题必须自动切换，程序查询 OSC 4/10/11/12 或监听 color scheme 变化时必须得到当前主题结果。

**实现任务**：

- [x] 在设置保存和 `follow_app` 应用主题变化路径上解析主题并调用现有终端 `SetTheme(light, dark)`。
- [x] 只对受影响的终端调用，不对 `single`/`dual` 终端应用应用 preset 变化。
- [x] 依赖 MyGo 的主题刷新和 `schemeChanged` 逻辑更新程序颜色查询。
- [x] 终端主题变化不重建终端实例、不递增 `a.rev`。

**验收与证据**：

- [x] 已打开终端保存设置后立即变色。
- [x] 明暗切换后 `dual`/`follow_app` 终端切换对应主题，`single` 不变。
- [x] OSC 颜色查询和 color scheme 通知测试通过。

**依赖**：`THEME-TERM-002`、`THEME-TERM-003`。

#### THEME-TERM-005 缺失/损坏主题回退与警告（P0，done）

**EARS**：如果用户选择的 Ghostty 主题不存在、文件被删除或内容解析失败，系统必须按槽位回退到 `NewYorkTerminal` 对应的浅色/深色主题，保留已存储的主题名，并产生可诊断 warning；不得崩溃、阻断终端或静默清除用户选择。

**实现任务**：

- [x] 在解析器中区分 `follow_app` 回退、单个槽位回退和整体模式回退。
- [x] 主题缺失或解析错误时返回 warning，不返回 nil 主题。
- [x] 设置页和选择器显示警告与“重新选择/刷新”提示。
- [x] 日志记录主题名和解析错误，不记录主题文件内容、凭据或其他敏感信息。

**验收与证据**：

- [x] 删除/损坏主题文件后应用仍能启动并显示终端。
- [x] 重新放回主题文件并刷新/重选后恢复该主题。
- [x] warning 在测试和 UI 中可观察。

**依赖**：`THEME-TERM-002`。

#### THEME-TERM-006 终端主题目录缓存、刷新与预览懒解析（P0，done）

**EARS**：系统必须按选择器会话缓存 Ghostty 主题名称、预览解析结果和错误状态；打开选择器、搜索和刷新不得在每一帧或每次输入时扫描磁盘，也不得在打开时一次性解析全部 600+ 主题；刷新必须使名称和预览缓存失效，并重新读取用户主题目录。

**实现任务**：

- [x] 实现名称目录快照和刷新接口。
- [x] 对预览/选中主题按名称懒解析并缓存。
- [x] 搜索只在内存名称列表上过滤，不访问磁盘。
- [x] 刷新时清理缓存并处理目录读取失败。
- [x] 不在 `Dynamic` 或 `paint` 路径调用主题发现。

**验收与证据**：

- [x] 高频输入搜索不触发磁盘扫描。
- [x] 打开选择器不会一次性创建/解析全部 600+ 主题。
- [x] 新增/删除用户主题文件后刷新可体现变化。

**依赖**：`THEME-TERM-001`、`THEME-TERM-005`。

### 2.4 设置模型、持久化与迁移

#### THEME-CFG-001 Settings、bbolt DTO 与主题字段（P0，done）

**EARS**：系统必须在 `model.Settings` 和 bbolt `settings/terminal` 分组中保存结构化终端主题设置，并继续使用 `settings/ui` 中已有的 `ThemePreset` 和 `Dark` 保存应用主题；不得新增 bucket，不得把主题字段写入凭据 bucket。

**实现任务**：

- [x] 在 `internal/domain/model` 定义 `TerminalThemeSettings` 并挂入 `Settings`。
- [x] 更新 `settingsUIDTO`/`settingsTerminalDTO` 的读写和默认值。
- [x] 确认 `settingsTerminal` JSON 旧字段保持兼容。
- [x] 确认主题名不进入 `credentials` bucket 或系统钥匙串。

**验收与证据**：

- [x] bbolt round-trip 测试覆盖三种终端主题模式。
- [x] `settings/ui` 与 `settings/terminal` 分组边界测试通过。
- [x] 不产生新 bucket 或 schema 变更。

**依赖**：`THEME-ARCH-002`、`THEME-ARCH-004`。

#### THEME-CFG-002 默认值、归一化与模式合法性（P0，done）

**EARS**：系统必须为新安装和缺失字段提供默认主题配置：`ThemePreset=new_york`、`Dark=false`、`TerminalTheme.Mode=follow_app`，Light/Dark 为空；保存和启动时必须把空或非法 mode 归一化为 `follow_app`，`single` 缺少 Light 或 `dual` 缺少 Light/Dark 时必须回退 `follow_app` 并记录 warning，设置页保存前必须阻止不完整的草稿。

**实现任务**：

- [x] 更新 `DefaultSettings`。
- [x] 在 `NormalizeSettings` 中归一化应用 `ThemePreset` 和终端主题 mode。
- [x] 实现 `single` 缺少 Light、`dual` 缺少 Light/Dark 时统一回退 `follow_app` 的固定策略。
- [x] 去除主题名首尾空白并限制长度/控制字符。

**验收与证据**：

- [x] 默认设置和非法设置测试覆盖所有 mode。
- [x] 保存前/加载后归一化结果一致。

**依赖**：`THEME-CFG-001`。

#### THEME-CFG-003 旧配置兼容、未知值和恢复默认（P0，done）

**EARS**：当读取没有 `terminalTheme` 字段的旧设置时，系统必须按默认 `follow_app` 加载且不改变现有终端外观；当 `ThemePreset` 为空或未知时必须回退 `new_york` 并保留 `Dark` 的合理值；恢复默认设置时必须同时恢复应用主题和终端主题默认值。

**实现任务**：

- [x] 构造旧版 settings JSON fixture 验证缺失字段加载。
- [x] 处理 `ThemePreset` 空值/未知值与 `Dark` 的兼容。
- [x] 处理 `TerminalTheme` 未知但非空主题名的保留策略。
- [x] 更新 `resetSettings` 和设置表单重置路径。

**验收与证据**：

- [x] 旧配置加载、恢复默认、重启后持久化测试通过。
- [x] 旧用户升级后终端默认仍为 New York 视觉。

**依赖**：`THEME-CFG-002`。

#### THEME-CFG-004 主题名合法性、路径安全与无秘密存储（P0，done）

**EARS**：系统必须把主题选择和主题名限制为设置数据：主题名必须去除控制字符并限制长度，用户选择不可包含路径穿越或秘密；不得把主题名当作文件系统任意路径执行，也不得把 API Key、密码或其他秘密写入主题设置。

**实现任务**：

- [x] 在模型/解析层规定主题名长度和控制字符约束。
- [x] 主题选择只接受目录中的名称；如果未来支持文件选择，必须单独定义绝对路径校验和文件类型规则。
- [x] 审查设置 JSON、日志和错误提示不包含凭据。
- [x] 对非法名称测试回退和 warning。

**验收与证据**：

- [x] 非法名称不会触发路径访问或崩溃。
- [x] 设置/日志/主题解析测试确认无秘密泄露。

**依赖**：`THEME-CFG-001`。

#### THEME-CFG-005 主题设置与分层架构边界（P0，done）

**EARS**：主题设置必须遵守现有分层：domain 只保存纯数据类型；presentation 负责 MyGo 主题和选择器；terminalx 通过注入回调解析 `terminal.Theme`；bbolt 只负责持久化；不得让 infrastructure 导入 presentation，也不得让 UI 直接访问 bbolt。

**实现任务**：

- [x] 审查新增代码的导入方向。
- [x] 在 composition root 注入应用/终端主题解析函数。
- [x] 确认 `internal/presentation/app` 不导入 bbolt 或具体存储实现。
- [x] 补充架构约束测试或沿用现有检查脚本。

**验收与证据**：

- [x] `sh scripts/check-architecture.sh` 通过。
- [x] 代码审查确认主题字段只通过 `Settings`/应用服务流转。

**依赖**：`THEME-CFG-001`。

### 2.5 设置页与选择器

#### THEME-UI-001 通用设置“外观”区（P0，done）

**EARS**：设置页“通用”必须提供明确的“界面主题”和“明暗模式”入口；界面主题 controls 只列出应用 preset，明暗模式控制 `Dark` 变体；说明文案必须明确应用主题不影响终端配色。

**实现任务**：

- [x] 在 `settingsGeneralPage` 的“外观”分组增加应用主题选择器和说明。
- [x] 保留并清晰标注现有浅色/深色切换。
- [x] 使用统一的设置行布局，不把终端主题混入通用页。
- [x] 处理应用 preset 为空时的默认显示。

**验收与证据**：

- [x] 设置页渲染测试确认应用主题控件存在且位置正确。
- [x] 界面主题和终端主题在有多个设置页时不会互相混淆。

**依赖**：`THEME-APP-002`、`THEME-CFG-001`。

#### THEME-UI-002 应用主题选择器与预览（P0，done）

**EARS**：当用户打开应用主题选择器时，系统必须展示应用 preset 名称、当前选择和基于解析后 `ui.Theme`/`AppTokens` 的界面预览；选择器不得展示 Ghostty 主题列表；如果当前 preset 未知，必须显示回退提示和 New York 预览。

**实现任务**：

- [x] 实现应用主题选择器或小规模 preset 选择控件。
- [x] 用背景、表面、文字、强调色、危险色、焦点/表单样例构建预览卡。
- [x] 预览使用 `ResolveAppTheme` 的结果，不复制色板。
- [x] 处理未知 preset 的提示和回退显示。

**验收与证据**：

- [x] 选择器只显示应用主题目录。
- [x] 预览在 Light/Dark 切换时更新。
- [x] 未知 preset 显示回退提示。

**依赖**：`THEME-APP-002`、`THEME-APP-003`、`THEME-APP-005`。

#### THEME-UI-003 终端设置“终端主题”区与模式选择（P0，done）

**EARS**：设置页“终端”必须提供独立的“终端主题”分组，包含 `follow_app`、`single`、`dual` 三种模式和当前主题摘要；说明必须明确它只影响终端区域，不修改应用框架主题。

**实现任务**：

- [x] 在 `settingsTerminalPage` 添加终端主题分组和模式控件。
- [x] 显示当前模式摘要：`New York（跟随界面）`、`主题名（单一）`、`浅色 / 深色`。
- [x] `single`/`dual` 模式下提供选择入口，`follow_app` 下不显示无关的 Ghostty 选择控件。
- [x] 文案与通用页应用主题明确区分。

**验收与证据**：

- [x] 设置页测试验证三种模式控件和摘要。
- [x] 切换模式时草稿状态符合预期。

**依赖**：`THEME-TERM-002`、`THEME-CFG-001`。

#### THEME-UI-004 终端主题搜索与虚拟列表（P0，done）

**EARS**：当用户浏览 600+ Ghostty 主题时，系统必须提供大小写不敏感的搜索过滤，前缀匹配优先于包含匹配，并使用虚拟化列表或等效机制避免一次性创建全部行；主题名必须使用 Tooltip，长名称不得覆盖色块、状态或操作列。

**实现任务**：

- [x] 实现搜索输入和过滤逻辑：空查询显示全部，前缀匹配优先，包含匹配次之。
- [x] 使用 `ui.List`/虚拟化列表展示主题，不在普通 `ui.Select` 中创建全部主题。
- [x] 行内使用 `listGrowCellStyle`、`listFixedCellStyle`、`listRowStyle` 等统一 helper。
- [x] 长主题名提供 Tooltip，窄宽度不重叠。

**验收与证据**：

- [x] 600+ 条主题打开/搜索不卡顿，不同时创建全部 UI 行。
- [x] 长名称不覆盖相邻列；列表不越出视口。
- [x] 新增不重叠回归测试。

**依赖**：`THEME-TERM-001`、`THEME-UI-003`。

#### THEME-UI-005 终端主题预览、刷新与错误提示（P0，done）

**EARS**：当用户高亮或选择终端主题时，系统必须使用与终端相同的解析结果展示预览，包括背景、前景、光标、选区、搜索高亮、16 色 palette 和示例文本；如果主题缺失或解析失败，系统必须显示错误/回退提示，并提供刷新列表入口。

**实现任务**：

- [x] 构建自绘终端主题预览卡，不创建临时 PTY 或真实终端实例。
- [x] 展示 16 色 palette、背景、前景、光标、选区、搜索高亮和示例提示符。
- [x] 预览按需解析并缓存；不一次性解析全部主题。
- [x] 提供刷新按钮、缺失/损坏提示和 New York 回退说明。

**验收与证据**：

- [x] 预览颜色与 `ResolveTerminalThemes` 结果一致。
- [x] 删除/损坏主题文件时显示警告且不崩溃。
- [x] 刷新后新增用户主题可见。

**依赖**：`THEME-TERM-005`、`THEME-UI-004`。

#### THEME-UI-006 保存、取消和预览状态一致性（P0，done）

**EARS**：在设置页或主题选择器中修改应用主题、终端主题或明暗时，系统必须先更新草稿预览，不得立即写入 bbolt；用户保存时一次性持久化并应用到窗口和现有终端，用户取消或关闭时恢复进入设置前的已应用状态。

**实现任务**：

- [x] 统一设置表单中的草稿状态和已应用状态。
- [x] 明确选择器确认/取消与设置页底部保存/取消的关系。
- [x] 取消/关闭恢复应用主题、窗口背景和 `follow_app` 终端主题。
- [x] 保存后刷新表单和已应用状态，避免二次保存产生差异。

**验收与证据**：

- [x] 取消路径不修改 bbolt，不留下主题或终端颜色副作用。
- [x] 保存路径重启后仍保持选择。
- [x] 应用主题的全局预览可即时更新主窗口/设置窗口，但必须可回滚且不写 bbolt。
- [x] 终端主题选择器只更新预览卡和草稿，不提前改变现有终端。

**依赖**：`THEME-UI-001` 至 `THEME-UI-005`。

#### THEME-UI-007 文案、键盘和可访问性（P0，done）

**EARS**：所有新增主题文案必须集中到 i18n 文案表；主题选择器必须支持键盘导航、Enter 确认、Escape 取消、搜索输入、焦点可见和辅助技术语义，不得在业务 UI 文件中直接写中文。

**实现任务**：

- [x] 在 `internal/presentation/i18n/text.go`/`ui_text.go` 增加主题区域、模式、搜索、刷新、回退、警告等文案。
- [x] 为列表、搜索框、模式切换和按钮提供正确的 role/label/description。
- [x] 支持键盘上下、Enter、Escape 和焦点恢复。
- [x] 运行 UI copy 集中化测试和键盘/焦点测试。

**验收与证据**：

- [x] `TestUICopyIsCentralized` 通过。
- [x] 主题选择器键盘操作和焦点可见性测试通过。
- [x] 辅助技术可读出当前主题、模式和警告。

**依赖**：`THEME-UI-001` 至 `THEME-UI-006`。

### 2.6 硬编码颜色与视觉边界

#### THEME-MIG-001 硬编码颜色与背景盘点（P0，done）

**EARS**：在接入应用主题前，系统必须盘点所有不经过语义 Token 的主题相关颜色，至少覆盖窗口 `BackgroundColor`、模态遮罩、阴影、危险按钮文字、文件面板浮层和任何裸 `style.Hex`/`style.RGBA` 使用点。

**实现任务**：

- [x] 扫描 `internal/presentation/app` 和 `internal/presentation/theme` 的裸颜色。
- [x] 区分主题相关颜色、主题定义内部颜色和与主题无关的局部常量。
- [x] 形成替换清单，标明目标 Token/helper。
- [x] 将盘点结果作为实现前的检查基线。

**验收与证据**：

- [x] 清单覆盖所有已知硬编码点：`main.go`、`settings.go`、`about.go`、`hostkey_ui.go`、`ai_approval_ui.go`、`sftp_ui.go` 等。
- [x] 每个主题相关颜色都有替换策略。

**依赖**：`THEME-APP-001`。

#### THEME-MIG-002 窗口背景、遮罩、阴影和危险文字 Token 化（P0，done）

**EARS**：当应用主题切换时，所有主题相关的窗口背景、模态遮罩、普通/强阴影、危险按钮文字和局部浮层必须跟随当前 `AppTokens`；不得继续使用固定 `#F6F5F1`、固定黑色 alpha 或固定白色文字。

**实现任务**：

- [x] 用解析后的 `Background` 替代主窗口和设置窗口的硬编码 `BackgroundColor`。
- [x] 用 `Scrim` 替换模态遮罩。
- [x] 用 `Shadow`/`ShadowStrong` 替换固定 `BoxShadow`。
- [x] 用 `OnDanger` 替换危险按钮硬编码白色。
- [x] 用 `OverlaySurface`/`OverlayText` 替换 sftp 等局部深色浮层。

**验收与证据**：

- [x] Light/Dark 和不同应用 preset 下关键弹窗/按钮/浮层颜色正确变化。
- [x] 原始硬编码点被替换且有回归检查。

**依赖**：`THEME-MIG-001`、`THEME-ARCH-002`。

#### THEME-MIG-003 New York 视觉基线与组件兼容（P0，done）

**EARS**：完成应用主题抽象后，现有使用 `s.Palette.*` 的组件必须在 New York 下保持原有颜色、层级和状态表现；不得为了主题化而无意改变布局、圆角、字体或交互状态。

**实现任务**：

- [x] 保留现有 `s.Palette` 组件路径，优先只替换硬编码颜色。
- [x] 运行现有布局/截图/对比度测试。
- [x] 对照 Light/Dark 截图检查顶部栏、侧栏、工作区、设置页、弹窗和表单。
- [x] 仅在确认视觉预期变化时更新图片基线。

**验收与证据**：

- [x] New York 的 Light/Dark 核心截图通过。
- [x] 没有新的列表重叠或布局越界。
- [x] 现有 `TestThemeContrastAA`/截图基线记录更新说明。

**依赖**：`THEME-MIG-002`、`THEME-APP-006`。

#### THEME-MIG-004 几何、字体和动效边界（P0，done）

**EARS**：应用主题首版必须以颜色和 MyGo 基础 Token 为主；字体、字号、终端字体、几何密度和 Reduce Motion 必须保持独立或有明确的 Token 转换方案，不得悄悄把不相关设置捆绑成主题副作用。

**实现任务**：

- [x] 在主题设计中记录 `AppGeometry` 的可选字段和默认策略。
- [x] 明确 `uiFont`、`mono`、终端字体、`ReduceMotion` 的归属。
- [x] 识别硬编码 `s.Radius`/`s.Spacing` 是否需要后续迁移，不在本轮无边界重构。
- [x] 更新 `docs/theme-system-design.md` 与 `docs/new-york-theme-spec.md` 的关联说明。

**验收与证据**：

- [x] 代码审查确认主题切换不会无意改变字体/动效。
- [x] 文档明确首版范围与后续几何主题扩展边界。

**依赖**：`THEME-APP-001`、`THEME-MIG-001`。

### 2.7 测试、回归与交付

#### THEME-TEST-001 应用主题单元测试（P0，done）

**EARS**：系统必须为应用主题注册表、preset 完整性、默认 `new_york`、未知 preset 回退、Light/Dark 解析和全部 preset 对比度提供自动化测试。

**实现任务**：

- [x] 测试 preset ID 唯一、名称非空、Light/Dark 完整。
- [x] 扩展 `TestThemeContrastAA` 遍历所有应用 preset。
- [x] 测试 `ResolveAppTheme` 默认/未知/大小写行为。
- [x] 测试 `NewYork` 视觉默认值不回归。

**验收与证据**：

- [x] `go test ./internal/presentation/app ./internal/presentation/theme -count=1` 通过。
- [x] 对比度测试对所有 preset 生效。

**依赖**：`THEME-APP-002`、`THEME-APP-006`。

#### THEME-TEST-002 终端主题单元测试（P0，done）

**EARS**：系统必须测试终端主题的 `follow_app`、`single`、`dual` 解析、Ghostty 内置/用户主题发现、缺失/损坏回退、目录优先级和缓存刷新行为。

**实现任务**：

- [x] 测试 `ResolveTerminalThemes` 三种模式和 fallback。
- [x] 使用临时用户主题目录测试用户主题优先与刷新。
- [x] 测试损坏主题文件不会导致 nil 主题或 panic。
- [x] 测试目录列表与预览缓存失效。

**验收与证据**：

- [x] `go test ./internal/presentation/theme ./internal/infrastructure/terminalx -count=1` 通过。
- [x] 终端主题解析覆盖所有 EARS 边界。

**依赖**：`THEME-TERM-001`、`THEME-TERM-002`、`THEME-TERM-005`、`THEME-TERM-006`。

#### THEME-TEST-003 设置持久化、迁移与重置测试（P0，done）

**EARS**：系统必须验证 bbolt `settings/ui` 与 `settings/terminal` 的主题字段 round-trip、旧配置缺失字段默认值、非法值归一化、未知主题名保留、恢复默认和重启后持久化。

**实现任务**：

- [x] 更新 bbolt 设置测试 fixture。
- [x] 测试应用 `ThemePreset`/`Dark` 和终端 `TerminalThemeSettings` 的保存/读取。
- [x] 测试旧 JSON、非法 mode、空名称、未知名称和 reset。
- [x] 测试不新增 bucket、不修改 schema。

**验收与证据**：

- [x] `go test ./internal/infrastructure/store/bbolt ./internal/domain/model -count=1` 通过。
- [x] 旧数据库升级测试通过。

**依赖**：`THEME-CFG-001` 至 `THEME-CFG-005`。

#### THEME-TEST-004 运行时多窗口、终端和背景色测试（P0，done）

**EARS**：系统必须验证应用主题切换同步更新主窗口、设置窗口、窗口背景和 `follow_app` 终端，同时不重建终端、不触发 `a.rev` 和会话树整树重建；`single`/`dual` 终端不受应用 preset 切换影响。

**实现任务**：

- [x] 使用 UI Tester 验证两个窗口的 `ui.Theme` 更新。
- [x] 检查 `Window.BackgroundColor`/`SetBackgroundColor` 调用结果。
- [x] 测试终端对象实例、连接和 PTY 保持不变。
- [x] 测试 `follow_app`、`single`、`dual` 的运行时差异。
- [x] 测试明暗切换的终端颜色和 OSC 行为。

**验收与证据**：

- [x] 运行时测试通过且无 `a.rev` 非预期递增。
- [x] 终端主题变化后不重连、不重建。

**依赖**：`THEME-APP-003`、`THEME-APP-004`、`THEME-TERM-004`。

#### THEME-TEST-005 设置页交互与列表布局测试（P0，done）

**EARS**：当运行设置页测试时，必须覆盖应用主题选择、终端主题模式切换、600+ 主题搜索、虚拟列表、键盘操作、预览更新、刷新、缺失主题提示、取消恢复、保存提交和长名称不重叠。

**实现任务**：

- [x] 测试主题搜索前缀优先和包含匹配。
- [x] 测试列表行数、固定列和 Tooltip，避免长名称覆盖。
- [x] 测试键盘、焦点、Escape、Enter 和辅助技术标签。
- [x] 测试取消/保存/重启持久化。
- [x] 测试应用主题与终端主题区域文案不会混淆。

**验收与证据**：

- [x] UI 交互和列表不重叠测试通过。
- [x] 截图基线仅在预期视觉变化时更新。

**依赖**：`THEME-UI-001` 至 `THEME-UI-007`。

#### THEME-TEST-006 端到端主题生命周期测试（P0，done）

**EARS**：端到端测试必须覆盖默认启动、选择应用 preset、选择 `single`/`dual` Ghostty 主题、重启恢复、应用明暗切换、`follow_app` 联动、终端新建/已有更新、用户主题目录刷新和缺失主题回退。

**实现任务**：

- [x] 构造从默认设置到主题切换、保存、重启的完整流程测试。
- [x] 验证重启后主窗口、设置窗口和终端颜色一致。
- [x] 验证用户主题文件存在/删除/恢复的行为。
- [x] 验证退出和取消流程没有持久化预览值。

**验收与证据**：

- [x] 端到端测试通过。
- [x] 日志和设置 JSON 不包含秘密或无效主题路径。

**依赖**：`THEME-APP-005`、`THEME-TERM-004`、`THEME-UI-006`。

#### THEME-TEST-007 架构、跨平台与最终门禁（P0，done）

**EARS**：主题系统完成后必须通过格式化、架构边界、vet、单元测试、race、常规构建、六端无 cgo 构建和 MyGo 打包检查；不得留下硬编码主题颜色、TODO 或未覆盖的关键路径。

**实现任务**：

- [x] 运行架构、静态、测试、race、构建和跨平台构建门禁。
- [x] 检查主题相关硬编码颜色和未使用 preset/模式。
- [x] 检查无 `third_party/mygo` 绕过修改。
- [x] 更新 `docs/regression-matrix.md` 的主题验证行和最终验证记录。
- [x] 完成 Light/Dark 截图/视觉验收记录。

**验收与证据**：

```sh
gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print)
sh scripts/check-architecture.sh
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go build ./...
CGO_ENABLED=0 go build ./...
```

- [x] 六端 `linux|windows|darwin` × `amd64|arm64` 构建通过。
- [x] 回归矩阵和验证证据已更新。

**依赖**：全部任务。

## 3. 实施阶段顺序

| 阶段 | 任务 | 目标 |
|---|---|---|
| Phase 0：模型与解析基础 | `THEME-ARCH-*`、`THEME-CFG-*` | 双主题域、应用/终端设置模型、解析器、存储和默认兼容 |
| Phase 1：应用框架主题 | `THEME-APP-*`、`THEME-MIG-*` | New York preset 化、多窗口同步、窗口背景、硬编码颜色治理、对比度 |
| Phase 2：终端 Ghostty 主题 | `THEME-TERM-*` | Ghostty 发现、三模式解析、新建/现有终端热更新、回退和刷新 |
| Phase 3：设置页选择器 | `THEME-UI-*` | 应用主题入口、终端主题入口、搜索、虚拟列表、预览、草稿/保存/取消 |
| Phase 4：验证与交付 | `THEME-TEST-*` | 单元、UI、端到端、架构、race、跨平台和最终门禁 |

阶段之间允许并行做无冲突的文档/测试准备，但进入下一阶段前必须完成前一阶段中影响接口和持久化的 P0 任务。

## 4. 完成定义

一个任务只有在以下条件全部满足后才能标记为 `done`：

- 有对应生产代码路径，不是只有文档或测试桩；
- 没有 TODO、占位实现或绕过 application/domain 的存储访问；
- 有自动化测试；涉及窗口、并发、终端生命周期时通过 `-race`；
- 有与 EARS 对应的验证命令或手工验收证据；
- 主题相关测试不依赖固定字体/网络/外部 Ghostty 安装；
- 不修改 `third_party/mygo` 来规避框架行为；
- 验证证据记录在本清单及 `docs/regression-matrix.md`。

## 5. 启动实现前置确认

后续启动实现前，确认以下默认决策仍然有效：

1. 应用主题默认仍为 `new_york`，不把 Ghostty 主题搬进应用主题目录。
2. 终端主题默认 `follow_app`，`new_york` 配套现有 `NewYorkTerminal`。
3. 终端 `single`/`dual` Ghostty 主题独立于应用主题。
4. 应用字体、终端字体和 Reduce Motion 保持独立设置。
5. 首版应用主题颜色和 MyGo 基础 Token 为必选；几何 Token 先共享 New York 默认值，后续需要形状主题时再统一迁移。
6. 首版不读取/写入 Ghostty 配置，不提供任意 JSON 应用主题。

## 6. 实施验证记录（2026-12-22）

本清单 42/42 项已闭环，全部勾选项均有对应生产代码与自动化验证；未留下 TODO、占位实现或未接通路径。

### 6.1 自动化验证矩阵

| 范围 | 验证命令 | 覆盖证据 |
|---|---|---|
| 应用主题注册表与 Token | `go test ./internal/presentation/theme -run 'TestAppTheme|TestResolveAppTheme|TestAllAppThemes|TestNewYorkVisualBaseline' -count=1` | preset 完整性、Light/Dark、未知/空/大小写回退、对比度、New York 基线 |
| 终端主题与 Ghostty 目录 | `go test ./internal/presentation/theme -run 'TestResolveTerminalThemes|TestTerminalTheme|TestFilterTerminalThemeNames|TestTerminalPreviewColors' -count=1` | `follow_app`/`single`/`dual`、缺失/损坏/路径穿越回退、用户覆盖、缓存刷新、前缀优先搜索 |
| 领域模型与 bbolt | `go test ./internal/domain/model ./internal/infrastructure/store/bbolt ./internal/application -count=1` | 默认值、归一化、安全主题名、旧 JSON 缺字段、三模式 round-trip、bucket/schema 不变、reset |
| 终端适配与 OSC | `go test ./internal/infrastructure/terminalx -count=1` | 新建终端 Theme/DarkTheme 注入、解析失败不阻断、OSC 4/10/11/12 查询与 2031 明暗方案通知 |
| 运行时多窗口与热更新 | `go test ./internal/presentation/app -run 'TestApplyThemeSyncs|TestThemeSwitchUpdates|TestThemeLifecycle' -count=1` | 主/设置窗口与背景同步、终端实例不重建、`a.rev` 不递增、`follow_app` 联动、`single`/`dual` 独立、重启恢复、删除主题回退 |
| 设置页交互与列表 | `go test ./internal/presentation/app -run 'TestSettingsAppearance|TestSettingsUnknownAppTheme|TestSettingsRejectIncomplete|TestMainDarkToggle|TestTerminalTheme|TestResetSettingsRestoresThemeDefaults|TestAppThemePreviewCard' -count=1` | 应用主题选择/预览/取消/保存、未知 preset 警告、草稿校验、明暗同步、终端模式/摘要、600+ 虚拟列表、搜索、刷新、键盘、焦点恢复、长名称不重叠、缺失主题警告 |
| 主题颜色与文案门禁 | `go test ./internal/presentation/app -run 'TestThemeColorsUseSemanticTokens|TestUICopyIsCentralized|TestThemeContrastAA' -count=1` | 禁止业务组件裸 `s.Hex`/`s.RGBA` 与硬编码窗口背景、全部文案集中 i18n、全部 preset 对比度 |
| 增量绘制 | `MYGO_CHECK_DAMAGE=1 go test ./internal/presentation/app -run 'TestApplyThemeSyncs|TestThemeSwitchUpdates|TestSettingsAppearance|TestTerminalTheme|TestCaptureLayoutBaselines/(empty|single|settings|about)' -count=1` | 主题切换与设置页局部重绘无 damage 不一致 |
| 全量门禁 | `test -z "$(gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print))" && sh scripts/check-architecture.sh && go vet ./... && go test ./... -count=1 && go test -race ./... -count=1 && go build ./... && CGO_ENABLED=0 go build ./...` | 2026-12-22 全部通过 |
| 六端无 cgo 构建 | `for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do GOOS=${target%/*} GOARCH=${target#*/} CGO_ENABLED=0 go build ./...; done` | 2026-12-22 六端全部通过 |
| MyGo 打包 | `go tool mygo build -platform linux/amd64 -o dist` | 2026-12-22 生成 `dist/linux-amd64/mterm`、deb/rpm/tar.gz 与图标/桌面元数据 |

### 6.2 视觉与迁移记录

- 硬编码盘点覆盖 `main.go`、`settings.go`、`about.go`、`hostkey_ui.go`、`ai_approval_ui.go`、`sftp_ui.go` 等 16 处裸颜色与 2 处窗口背景常量，现已全部迁移到 `s.Palette` 或 `AppTokens`；`TestThemeColorsUseSemanticTokens` 固化回归门禁。
- New York 的 Light/Dark 颜色、圆角、焦点环、滚动条、字体与动效保持既有实现；`docs/baselines/settings-light.png` 与 `docs/baselines/settings-dark.png` 仅因新增界面主题控件与预览而更新，更新后已目视确认无遮挡和重叠。
- 终端设置页与主题选择器在 Light/Dark 下目视确认：模式单选、摘要、模式描述、虚拟列表、预览卡、16 色 palette、刷新与确认/取消按钮均无重叠。
- 应用主题与终端主题在设置页明确分区；应用主题预览卡展示背景、表面、正文、强调、危险与焦点 Token；终端预览卡展示背景、前景、光标、选区、搜索高亮与 16 色 palette。
