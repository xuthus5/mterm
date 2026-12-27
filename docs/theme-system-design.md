# mterm 主题系统设计方案

状态：已实施（2026-12-22 验收通过）  
日期：2026-12-22  
范围：mterm 应用框架主题与终端主题，覆盖 MyGo 原生 UI、SSH/本地终端、设置页、bbolt 持久化和跨平台构建。  
关联任务：[`ears-theme-system.md`](ears-theme-system.md)  
关联代码：`internal/presentation/theme/theme.go`、`internal/presentation/app`、`internal/domain/model`、`internal/infrastructure/terminalx`、`internal/infrastructure/store/bbolt`、`third_party/mygo/plugins/terminal`。

> 本文只定义设计、边界、验收标准和实施阶段，不包含生产代码改动。后续启动实现时，以 [`ears-theme-system.md`](ears-theme-system.md) 为任务清单。

## 实施落地说明（2026-12-22）

本轮已按本设计与 42 项 EARS 完成实现，未留下 TODO 或占位路径：

- 应用主题注册表位于 `internal/presentation/theme/app_theme.go`，默认 `new_york`，并新增无配套终端色板的 `graphite` preset 用于验证独立应用主题与 `follow_app` 回退。
- 终端主题解析、目录快照、预览缓存和刷新位于 `internal/presentation/theme/terminal_theme.go`，直接复用 MyGo 的 Ghostty 主题 API，不复制主题表或修改 `third_party/mygo`。
- `AppGeometry` 首版落地为共享的 `Radius` / `Spacing`；字体、终端字体与 Reduce Motion 保持独立设置。
- 设置页采用应用主题单选 + 紧凑语义预览；终端主题选择器采用搜索、虚拟列表、预览卡、刷新与回退警告。
- `AppTokens` 额外提供 `ShadowPanel`，用于保留 New York 设置导航阴影基线的同时让其他 preset 独立定义。
- 运行时通过 `appTheme`、`dark`、`terminalThemeSettings` 信号同步主窗口、设置窗口、原生命名背景和现有终端，应用主题切换不递增 `a.rev`。

## 0. 结论

mterm 的主题系统拆成两个相互独立、可分别选择的主题域：

1. **应用框架主题**：控制 mterm 应用的窗口、顶部栏、侧栏、页面、表单、按钮、弹窗、文字、边框、焦点、滚动条、阴影和遮罩。
2. **终端主题**：只控制终端网格的背景、前景、光标、选区、搜索高亮、16 色 ANSI palette 和程序颜色查询结果。

两套主题共享同一个应用明暗状态，但颜色来源、配置字段、预设目录和选择界面分开：

- 应用框架主题使用 mterm 自己的、经过语义建模和对比度验收的 preset；不复用 Ghostty 的 617 个终端主题作为应用主题。
- 终端主题使用 MyGo 终端插件已有的 Ghostty 主题能力，包括内置主题和 Ghostty 主题目录中的用户主题文件。
- 终端默认采用 `follow_app` 模式：使用当前应用 preset 配套的终端色板。`new_york` 应用 preset 配套现有 `NewYorkTerminal`；如果某个应用 preset 没有配套终端色板，则回退 `NewYorkTerminal`，不从 UI 颜色自动推导 ANSI 颜色。
- 终端也可以选择独立 Ghostty 主题：单一主题或浅色/深色双主题；此时应用主题变更不会改变终端颜色。

## 1. 当前实现

### 1.1 应用框架主题

- 应用主题目前只有 `theme.NewYork(dark)` 一个实现，位于 `internal/presentation/theme/theme.go:13`。
- `model.Settings.ThemePreset` 已存在，但 `internal/domain/model/settings_normalize.go:24` 只接受 `new_york`；`Dark` 表示当前明暗变体。
- `internal/presentation/app/main.go:1558` 的 `a.theme()` 固定调用 `theme.NewYork(a.dark.Peek())`。
- 主窗口和设置窗口的 `WindowOptions.BackgroundColor` 目前硬编码为 `#F6F5F1`：`internal/presentation/app/main.go:3394`、`internal/presentation/app/settings.go:575`。
- 大多数组件使用 `s.Palette.*`，会跟随 `ui.Context.SetTheme` 自动变化；但阴影、遮罩、危险按钮文字和少量局部浮层仍使用 `s.RGBA`/`s.Hex` 硬编码。
- `third_party/mygo/ui/theme.go:14` 的 `ui.Theme` 已支持语义颜色、焦点环、滚动条、`Radius`、`Spacing`、`Inverse`、`DisabledOpacity` 等基础 Token。

### 1.2 终端主题

- 终端目前固定使用 `theme.NewYorkTerminal(dark)`：`internal/presentation/theme/theme.go:75`。
- `internal/presentation/app/main.go:1562` 的 `terminalTheme()` 只返回一个 `*terminal.Theme`，`applyTheme` 最终调用 `t.SetTheme(th, nil)`，没有使用 light/dark 成对主题。
- MyGo 终端插件已经提供 Ghostty 主题能力：
  - `third_party/mygo/plugins/terminal/ghostty.go:27`：`terminal.GhosttyTheme(name)`；
  - `third_party/mygo/plugins/terminal/ghostty.go:52`：`terminal.GhosttyThemes()`；
  - `third_party/mygo/plugins/terminal/ghostty.go:131`：`terminal.ParseGhosttyTheme(data)`；
  - 当前生成表约 617 个内置主题，来源为 Ghostty 打包的 iTerm2-Color-Schemes 主题集合。
- `third_party/mygo/plugins/terminal/theme.go:12` 的 `terminal.Theme` 已包含背景、前景、光标、选区、搜索高亮和 16 色 palette；`terminal.Options` 已有 `Theme` 和 `DarkTheme`；`Terminal.SetTheme(theme, dark)` 支持运行时切换（`third_party/mygo/plugins/terminal/terminal.go:1350`）。
- mterm 设置模型和设置页还没有终端主题字段或选择入口。

### 1.3 存储

- 设置按 `settings/ui`、`settings/terminal`、`settings/connection`、`settings/security`、`settings/transfer`、`settings/shortcuts`、`settings/mcp`、`settings/ai-assistant` 分组存储。
- `settingsUIDTO`（`internal/infrastructure/store/bbolt/settings.go:29`）已有 `ThemePreset` 和 `Dark`。
- `settingsTerminalDTO` 已有字体、字号、光标、padding 等字段，但没有终端主题结构。
- 新增主题字段只扩展已有 JSON 对象，不需要新增 bucket，也不需要修改 bbolt schema 版本。

## 2. 目标与非目标

### 2.1 目标

- 应用框架主题支持独立 preset；每个 preset 必须提供完整的 Light/Dark 语义色板。
- 应用主题与终端主题分别持久化、分别选择、分别验收，界面上明确区分。
- 应用主题切换时同步更新主窗口、设置窗口、原生窗口背景和所有主题相关组件，不重建会话树或终端。
- 终端主题支持以下模式：
  - `follow_app`：跟随当前应用 preset 的配套终端色板；
  - `single`：一个 Ghostty 主题同时用于浅色和深色；
  - `dual`：浅色和深色分别使用一个 Ghostty 主题。
- 终端主题支持 Ghostty 内置主题和 Ghostty 用户主题目录中的文件；主题列表可搜索、可预览、可刷新。
- 应用主题和终端主题都提供可预测的缺失/损坏回退，不阻塞启动或终端创建。
- 所有主题变更不引入布局重叠、不产生无意义 `a.rev` 重建，不修改 `third_party/mygo` 来绕过框架行为。

### 2.2 非目标

- 不直接把 Ghostty 主题映射成应用框架主题。Ghostty 主题没有 `SurfaceHover`、`Border`、`Danger`、`Focus`、`Scrollbar`、`Inverse` 等 UI 语义 Token，直接映射会产生不可控的对比度和交互状态。
- 首版不读取或写入 Ghostty 自己的 `config` 文件；不接管 Ghostty 的 `theme = ...` 配置。
- 不把背景透明度、模糊、窗口 padding、终端字体、光标形状和 keybind 混入主题选择器；它们继续由独立终端设置或后续独立功能控制。
- 首版不做按主机、按会话或按标签覆盖主题。
- 首版不提供用户任意 JSON 应用主题；应用主题先使用经过验收的内置 preset。
- 首版不自动生成新的应用主题色板；新增 preset 必须提供完整 Light/Dark Token 并通过对比度测试。

## 3. 主题域模型

### 3.1 两个主题域

| 领域 | 选择值 | 控制范围 | 持久化字段 |
|---|---|---|---|
| 应用框架主题 | preset ID + `Dark` 变体 | 窗口、壳层、页面、控件、文本、边框、阴影、遮罩、焦点 | `settings/ui` 的 `ThemePreset`、`Dark` |
| 终端主题 | mode + Ghostty 主题名 | 终端背景、前景、光标、选区、搜索高亮、ANSI palette | `settings/terminal` 的 `theme` 对象 |

应用框架主题只决定界面 chrome，不直接决定终端颜色；终端主题只决定终端区域，不修改应用按钮、状态色和弹窗。

### 3.2 应用主题 preset

建议在 `internal/presentation/theme` 中定义纯展示层模型：

```text
AppThemeSpec
  ID         string
  Name       string
  Light      AppPalette
  Dark       AppPalette
  Geometry   AppGeometry       // 可选；首版默认共享 New York 几何
  Terminal   *TerminalThemePair // 可选；仅用于终端 follow_app 模式
```

`AppPalette` 至少包含：

- 画布与表面：`Background`、`Surface`、`SurfaceHover`、`SurfacePressed`；
- 边界：`Border`、`BorderStrong`；
- 文本：`Text`、`TextMuted`；
- 强调色：`Accent`、`AccentHover`、`AccentPressed`、`AccentText`、`InactiveAccent`；
- 状态色：`Danger`、`Warning`、`Success`；
- 交互：`Selection`、`Focus`、`FocusRingWidth`、`FocusRingOffset`；
- 滚动条：`Scrollbar`、`ScrollbarWidth`；
- 浮层：`Inverse`、`InverseText`；
- mterm 专用 Token：`Scrim`、`Shadow`、`ShadowStrong`、`OnDanger`、`OverlaySurface`、`OverlayText`。

`AppGeometry` 建议先保持与现有 New York 一致的默认值，并映射到：

- `ui.Theme.Radius`、`Spacing`、`FocusRingWidth`、`FocusRingOffset`、`ScrollbarWidth`；
- mterm 自己的面板圆角、控件圆角、发丝线和阴影半径等 helper Token。

首版应用主题以颜色 Token 为必选，几何 Token 可先共享默认值；后续如果提供“方形/圆角/紧凑”等风格 preset，再统一迁移组件中的 `s.Radius` 字面量。字体、字号和 Reduce Motion 不放进颜色主题 preset：

- 应用字体与颜色主题保持独立，由“通用 → 应用字体”配置，作用于应用界面、弹窗和 AI 工具坞；
- 终端字体由“终端 → 终端字体”单独配置，与应用字体互不影响；
- Reduce Motion 属于现有全局无障碍设置。

### 3.3 内置应用主题建议

- 必须保留 `new_york` 作为默认 preset，并保持现有 New York 的 Light/Dark 视觉基线。
- 应用主题目录由 `internal/presentation/theme` 维护；`internal/domain/model` 只保存 `ThemePreset` 字符串，不依赖 UI 类型。
- 后续可加入少量经过视觉评审的 preset，例如中性冷色系、高对比无障碍系；每个 preset 必须提供完整 Light/Dark 色板，并通过统一对比度测试。
- 不在应用主题目录中出现 Ghostty 主题名；两套目录分别培养、分别测试。

### 3.4 终端主题设置模型

终端主题使用结构化模型，而不是保存一整段原始 Ghostty 配置：

```text
TerminalThemeSettings
  Mode   string // "follow_app" | "single" | "dual"
  Light  string // single: 唯一主题；dual: 浅色主题
  Dark   string // dual: 深色主题
```

语义：

| Mode | Light 时 | Dark 时 | 说明 |
|---|---|---|---|
| `follow_app` | 当前应用 preset 的配套终端浅色色板 | 当前应用 preset 的配套终端深色色板 | 默认模式；`new_york` 对应当前 `NewYorkTerminal` |
| `single` | `GhosttyTheme(Light)` | 同一个主题 | 不随明暗切换 |
| `dual` | `GhosttyTheme(Light)` | `GhosttyTheme(Dark)` | 随 `Dark` 切换 |

这比上一轮方案里的 `app` 模式更精确：`follow_app` 是“显式跟随应用主题配套终端色板”的模式，不是无条件把应用 UI 颜色转换成终端颜色。若应用 preset 没有配套终端色板，回退到 `NewYorkTerminal`。

### 3.5 Ghostty 主题能力复用

终端主题不复制 Ghostty 数据、不重写 Ghostty 解析器，直接复用 MyGo 插件：

- `terminal.GhosttyThemes()` 返回内置主题名和用户主题目录中的主题名；
- `terminal.GhosttyTheme(name)` 返回一个新 `*terminal.Theme`；
- `terminal.ParseGhosttyTheme(data)` 支持 Ghostty 主题颜色配置；
- `terminal.Options.Theme` 和 `DarkTheme` 接收 light/dark 成对主题；
- `terminal.Terminal.SetTheme(theme, dark)` 负责运行时生效。

主题目录发现继续保持 MyGo/Ghostty 的现有规则：Linux/macOS 使用 `$XDG_CONFIG_HOME/ghostty/themes` 或 `~/.config/ghostty/themes`，Windows 使用 `%LOCALAPPDATA%\ghostty\themes` 及 `~/.config/ghostty/themes`；实际实现以 `third_party/mygo/plugins/terminal/ghostty.go` 为准。

## 4. 应用主题运行时设计

### 4.1 解析链路

```text
ThemePreset + Dark
  -> theme.ResolveAppTheme(preset, dark)
  -> *ui.Theme + theme.AppTokens
  -> ui.Context.SetTheme(...)
  -> 主窗口 / 设置窗口主题同步
  -> 同步 WindowOptions.BackgroundColor / Window.SetBackgroundColor
  -> 若终端模式为 follow_app，再同步终端 light/dark 主题
```

要求：

- `a.theme()` 只调用 `ResolveAppTheme`，不再直接调用 `theme.NewYork`；页面不得根据 preset 名写条件分支。
- 未知 preset 回退 `new_york` 并产生 warning；空 preset 在加载时归一化为 `new_york`。
- 主窗口和设置窗口各自在自己的 `ui.Context` 中订阅应用主题信号并调用 `SetTheme`；不能假设一个窗口的 `applyTheme` 会更新另一个窗口。
- 应用主题切换不递增 `a.rev`、不重建终端、不重新创建会话树；只让 MyGo 主题重绘。
- 应用主题切换后更新所有窗口的原生背景色；`mygo.Window.SetBackgroundColor` 已在 `third_party/mygo/window.go:1479` 提供。启动时窗口创建前就应解析初始主题并填入 `WindowOptions.BackgroundColor`，避免深色主题启动白闪。

### 4.2 mterm 专用 Token

MyGo `ui.Theme` 不包含 scrim、阴影和危险按钮文字等全部应用视觉 Token。建议在 `internal/presentation/theme` 中提供 `AppTokens`/helper，将其集中定义：

- `Scrim`：模态遮罩，替代当前的 `s.RGBA(0, 0, 0, 0.4/0.48)`；
- `Shadow` / `ShadowStrong`：替代弹窗和面板的固定阴影；
- `OnDanger`：危险按钮上的文字，替代 `s.Hex("#ffffff")`；
- `OverlaySurface` / `OverlayText`：替代局部浮层和文件面板的原始深色遮罩。

组件优先使用 `s.Palette.*`；MyGo 没有的 Token 通过 mterm 主题 helper 获取。除主题定义文件和确有必要的局部常量外，不在业务组件中新增裸 `style.Hex`/`style.RGBA` 颜色。

### 4.3 设置预览与提交

- 设置页打开时记录当前已应用的应用主题与 `Dark` 值。
- 用户在设置页选择应用 preset 或切换明暗时，立即在设置窗口和主窗口预览解析后的 `ui.Theme`、Token 和窗口背景色。
- 预览只存在于内存，不写入 bbolt。
- 用户点击“保存”后写入 `settings/ui`；点击“取消”、关闭设置窗口或应用退出前取消时，恢复进入设置前的已应用值并重新应用。
- 主窗口顶部的明暗快捷按钮继续作为已应用状态的快捷开关；在设置页打开期间应与草稿状态保持一致，避免两个入口互相覆盖。

### 4.4 硬编码颜色治理

实现应用主题前必须完成一次硬编码颜色盘点，至少包括：

- `main.go` 和 `settings.go` 中窗口 `BackgroundColor` 的物理常量；
- 模态遮罩 `s.RGBA(0, 0, 0, 0.4)` / `s.RGBA(0, 0, 0, 0.48)`；
- 普通和强浮层阴影；
- 危险按钮悬停时的 `s.Hex("#ffffff")`；
- `sftp_ui.go` 中的局部深色遮罩 `s.RGBA(24, 24, 24, 0.82)`；
- 其他未经过 `s.Palette` 的原始颜色。

替换原则：

- 能映射到 `ui.Theme` 的用 `s.Palette.*`；
- mterm 专用视觉 Token 用 `AppTokens`；
- 主题定义文件是唯一允许集中写色值的位置；
- `uiFont`、`mono` 等字体栈保持独立，不把它们塞入颜色 Token。

## 5. 终端主题运行时设计

### 5.1 解析链路

```text
TerminalThemeSettings + 当前 AppThemeSpec
  -> theme.ResolveTerminalThemes(settings)
  -> light, dark *terminal.Theme, warnings
  -> 新终端: terminalx.NativePort -> Options.Theme / Options.DarkTheme
  -> 现有终端: terminal.Terminal.SetTheme(light, dark)
  -> MyGo view 按当前窗口明暗选择 Theme / DarkTheme
```

### 5.2 解析规则

- `follow_app`：
  - 若当前应用 preset 提供 `TerminalLight`/`TerminalDark` 等配套终端色板，使用对应 pair；
  - `new_york` 对应当前 `NewYorkTerminal(false)` / `NewYorkTerminal(true)`；
  - 没有配套色板时回退 `NewYorkTerminal` 的对应明暗；
- `single`：解析 `GhosttyTheme(Light)`，`Theme=该主题`、`DarkTheme=nil`；
- `dual`：解析 `GhosttyTheme(Light)` 和 `GhosttyTheme(Dark)`，返回 light/dark pair；
- 主题名缺失、文件被删除、文件损坏或解析失败时，对应槽位回退到 `NewYorkTerminal` 对应明暗，保留存储的名称，并产生 warning；
- 解析结果按 `(mode, light, dark, appPreset)` 做内存缓存；主题文件刷新或设置变化时失效。

### 5.3 运行时应用

- 新终端通过 `terminalx.NativePort` 创建；`NativePort` 接受主题解析回调，不直接导入 `internal/presentation/theme`。
- 现有终端在保存终端主题设置或应用 preset 改变且终端为 `follow_app` 时调用 `SetTheme(light, dark)`。
- `single`/`dual` 终端不受应用主题 preset 切换影响；只受自己的 Ghostty 选择影响。
- 应用切换明暗时，`Theme`/`DarkTheme` 成对设置让 MyGo 终端视图自动选择对应主题；`single` 模式保持不变。
- 程序通过 OSC 4/10/11/12 查询颜色或监听 color scheme 变化时，由 MyGo 的 `Theme.apply` 和 `schemeChanged` 传播当前选择结果；mterm 不自行缓存程序查询答案。
- 终端主题变化采用 `Terminal.SetTheme`，不重建终端对象，不触发 `a.rev`。

### 5.4 主题发现与刷新

- 主题目录只在打开选择器时加载一次名称列表，不在画面、Dynamic 或每次输入时扫描磁盘。
- `GhosttyThemes()` 返回的名称列表按 MyGo/Ghostty 顺序展示；用户主题目录优先于同名内置主题。
- 选择器提供“刷新列表”；刷新清空名称目录和预览缓存，再重新发现。主题文件修改不需要文件 watcher。
- 列表只显示主题名和按需解析的颜色预览；不要在打开选择器时一次性解析全部 617 个主题。
- 预览优先只解析当前可见行和当前高亮行；解析结果按名称缓存。
- mterm 不复制 Ghostty 主题文件，也不维护第二份主题清单。

### 5.5 终端主题边界

- 支持的主题字段：背景、前景、光标、光标文字、选区背景/文字、搜索背景/文字、16 色 palette。
- 不把 `background-opacity`、`background-blur`、padding、font、cursor style、keybinds 等 Ghostty 配置项当作主题的一部分。
- 内置 Ghostty 主题没有搜索颜色时，沿用 MyGo 终端默认搜索高亮；自定义主题文件可以通过 MyGo 解析器设置搜索颜色。
- 首版不自动导入 Ghostty 的 `config` 中 `theme = ...`；后续如需支持，应作为显式“从 Ghostty 导入主题”动作，而不是隐式读取。

## 6. 持久化、默认值与迁移

### 6.1 应用主题

- 继续使用 `model.Settings.ThemePreset` 和 `model.Settings.Dark`。
- `settings/ui` JSON 不新增结构；`ThemePreset` 默认 `new_york`。
- 读取旧配置时，空值或无法解析为已知 preset 的值回退 `new_york`；不要把 `new_york` 之外的未来 preset 永久写死为非法值。
- `Dark` 继续表示当前明暗变体；如果后续增加“跟随系统”，再新增独立 `AppearanceMode` 字段并迁移 `Dark`，不要把系统模式伪装成 preset。

### 6.2 终端主题

在 `model.Settings` 增加：

```go
type TerminalThemeSettings struct {
    Mode  string // follow_app | single | dual
    Light string
    Dark  string
}
```

存入 `settings/terminal` 的 JSON 对象中，例如：

```json
{
  "fontFamily": "Consolas,'Courier New','Droid Sans Mono', monospace",
  "fontSize": 16,
  "theme": {
    "mode": "dual",
    "light": "Catppuccin Latte",
    "dark": "Catppuccin Mocha"
  }
}
```

默认值：

- `Mode = "follow_app"`；
- `Light = ""`；
- `Dark = ""`。

规范化规则：

- 空或非法 mode 统一回退 `follow_app` 并记录 warning；
- `single` 缺少 `Light` 时回退 `follow_app` 并记录 warning；
- `dual` 缺少 `Light` 或 `Dark` 时回退 `follow_app` 并记录 warning；设置页保存前应阻止不完整的 `dual` 草稿；
- 主题名去除首尾空白，限制长度并禁止控制字符；
- 未知但非空的主题名保留，运行时由解析器回退并产生 warning；
- 从 `single` 切换到 `dual` 时，界面可以把当前 `Light` 复制到 `Dark` 作为初始值；从任一模式切到 `follow_app` 时保留已选主题名，方便切回。

### 6.3 存储边界

- 不新增 bucket；
- 不修改 schema 版本；只扩展 `settings/terminal` JSON 字段；
- bbolt DTO 与 model 的读取、写入、默认值、reset 必须一起更新；
- 主题名是普通非秘密设置，不写入 `credentials`，不进入系统钥匙串。

## 7. 设置页与选择器

### 7.1 通用设置：应用外观

在“设置 → 通用”的现有“外观”分组中增加：

- **界面主题**：应用框架 preset 选择器；当前 summary 显示 `New York` 等名称。
- **明暗模式**：继续使用现有浅色/深色切换，作为 preset 的 Light/Dark 变体。
- 说明文案明确：`仅影响应用界面、面板、按钮和文字，不改变终端配色。`
- 预设数量少时用 `ui.Select` 或卡片式选择即可；如果未来 preset 增多，再复用搜索列表基础组件，但应用主题列表不展示 Ghostty 主题。

### 7.2 终端设置：终端主题

在“设置 → 终端”增加“终端主题”分组：

- **模式**：`跟随界面主题`、`单一 Ghostty 主题`、`浅色 / 深色分别设置`。
- **主题选择**：搜索框 + 虚拟列表。
- **列表行**：主题名、背景/前景和少量 ANSI 色块、浅色/深色标记、当前选中状态；长名称必须有 Tooltip。
- **预览卡**：显示终端背景、前景、光标、选区、搜索高亮、16 色 palette 和示例提示符；必须使用与终端相同的 `terminal.Theme` 解析结果。
- **刷新列表**：重新调用 `terminal.GhosttyThemes()` 并清空预览缓存；必要时提供“打开 Ghostty 主题目录”的只读入口。
- **缺失/损坏提示**：在选择器和设置页显示警告，说明运行时回退到 New York；不能因为一个主题文件损坏导致设置页崩溃。
- **选择器保存语义**：选择器确认只更新设置页草稿；点击设置页“保存”后持久化并应用到现有终端；关闭/取消恢复进入设置前的已应用主题。

### 7.3 列表与可访问性

- 600+ 主题不得用一次性创建所有行的普通 List/Popup；使用 `ui.List` 或其他虚拟化列表。
- 主题行使用 `internal/presentation/components/list.go` 的统一 helper：`listGrowCellStyle`、`listFixedCellStyle`、`listCellStyle`、`listRowStyle`。
- 长名称不覆盖色块、状态标记和操作区；窄窗口下采用裁剪/Tooltip，不允许重叠。
- 选择器支持键盘上下选择、Enter 确认、Escape 关闭、搜索输入和辅助技术 role/label。
- 新文案集中到 `internal/presentation/i18n/text.go` 与 `ui_text.go`。

## 8. 分层与代码归属

### 8.1 Domain

- `internal/domain/model`：`TerminalThemeSettings`、默认值、规范化规则、`ThemePreset`/`Dark` 兼容逻辑。
- 不导入 `mygo/ui`、`terminal.Theme`、bbolt 或任何具体主题解析器。

### 8.2 Presentation theme

- `internal/presentation/theme`：
  - `AppThemeSpec`、`AppPalette`、`AppTokens`；
  - `ResolveAppTheme(preset, dark)`；
  - `AppThemePresets()`；
  - `ResolveTerminalThemes(settings)`；
  - `TerminalThemeCatalog()` 或等价的目录快照接口；
  - `NewYorkTerminal` 保留为 `new_york` 配套终端色板。

该包负责把设置字符串解析成 MyGo `ui.Theme` 和 `terminal.Theme`，不把 UI 类型泄漏进 domain。

### 8.3 Presentation app

- 新增应用外观状态/信号，主窗口和设置窗口订阅并应用主题；
- 设置页草稿 signal、预览/恢复/保存逻辑；
- 主题目录缓存、刷新和预览缓存；
- 保存设置后更新现有终端；
- 窗口背景色同步；
- 硬编码颜色替换和 Token 使用。

### 8.4 Infrastructure terminalx

- `NativePort` 接受主题解析回调，例如 `func(model.Settings) (light, dark *terminal.Theme, warnings []string)`；
- 创建终端时设置 `Options.Theme` 和 `Options.DarkTheme`；
- 不导入 `internal/presentation/theme`，由 composition root 注入解析函数。

### 8.5 Composition root

- `cmd/mterm` 作为唯一 composition root，把 `theme.ResolveTerminalThemes` 注入 `terminalx.NativePort`；
- 如果 `Dependencies.TerminalPortFactory` 需要调整签名，必须保持 presentation 与 infrastructure 的依赖方向不变。

## 9. 测试与验收

### 9.1 应用主题

- 每个应用 preset 的 Light/Dark 色板都完整；
- 正文/背景、次要文本/背景、控件边界/背景、主按钮文字/强调色满足 WCAG 对比度要求；
- 未知 preset 回退、默认 `new_york`、`Dark` 保留；
- 主窗口和设置窗口同时更新；
- 启动时 `BackgroundColor` 与当前主题一致，切换时 `SetBackgroundColor` 同步；
- 主题切换不重建终端、不触发会话树整树重建；
- 设置页预览、取消恢复、保存提交的状态一致；
- 硬编码颜色扫描不再在业务组件中新增主题相关裸色值。

### 9.2 终端主题

- `follow_app` 对 New York 返回现有 NewYorkTerminal pair；
- `single`/`dual` 正确映射 `Options.Theme`/`DarkTheme`；
- 主题缺失、损坏、目录变化和刷新行为符合回退规则；
- 已有终端调用 `SetTheme` 后颜色更新，新建终端使用最新设置；
- 明暗切换时 dual/follow_app 正确切换，single 不变；
- Ghostty 用户主题目录优先级与 MyGo 插件一致；
- 列表搜索、虚拟渲染、预览、键盘操作和无障碍标签通过测试；
- 主题名和路径不会造成路径穿越或控制字符注入。

### 9.3 全局门禁

```sh
gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print)
sh scripts/check-architecture.sh
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go build ./...
CGO_ENABLED=0 go build ./...
```

跨平台构建继续覆盖 `linux|windows|darwin` × `amd64|arm64`；Windows 原生主题目录行为由 MyGo 终端插件测试和 mterm 解析层测试共同覆盖。

## 10. 实施阶段

| 阶段 | 内容 | 主要 EARS | 验收 |
|---|---|---|---|
| Phase 0 | 主题模型、预设注册表、解析器、设置存储与迁移 | `THEME-ARCH-*`、`THEME-CFG-*` | 单元测试、默认值和旧配置迁移通过 |
| Phase 1 | 应用框架主题运行时、窗口背景、硬编码颜色治理 | `THEME-APP-*`、`THEME-MIG-*` | 主/设置窗口同步、主题对比度通过、New York 视觉基线不变 |
| Phase 2 | 终端 Ghostty 主题运行时与多终端热更新 | `THEME-TERM-*` | 三模式解析、新建/已有终端、明暗切换和 OSC 行为通过 |
| Phase 3 | 设置页应用主题与终端主题选择器 | `THEME-UI-*` | 搜索、虚拟列表、预览、保存/取消和可访问性通过 |
| Phase 4 | 回归、截图、跨平台和最终验收 | `THEME-TEST-*` | 全量门禁、race、截图基线、六端构建通过 |

## 11. 已建议的默认决策

实现前按以下默认值推进；如产品另行确认，更新本文和 EARS 后再改代码：

- 应用框架主题默认仍为 `new_york`；Ghostty 主题不进入应用主题目录。
- 应用主题首版使用代码内置 preset；新增 preset 必须同时提供 Light/Dark 和对比度证据。
- 终端主题默认 `follow_app`；`new_york` 应用 preset 配套现有 `NewYorkTerminal`。
- 终端的 `single`/`dual` Ghostty 主题完全独立于应用主题。
- 应用字体、终端字体、Reduce Motion 保持独立设置；不放进颜色主题。
- 首版应用主题以颜色和 MyGo 基础 Token 为主，几何 Token 可先保持 New York 默认值，后续再统一形变/密度主题。
- 首版不读取/写入 Ghostty 配置，不提供任意 JSON 应用主题和按主机主题覆盖。

