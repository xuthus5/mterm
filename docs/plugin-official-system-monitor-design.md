# mterm 官方系统资源插件设计

版本：`0.2`
状态：已实施（见 [`ears-plugin-system.md`](ears-plugin-system.md) 与 [`plugins/system-monitor`](../plugins/system-monitor/)）
日期：`2026-12-28`
插件 ID：`io.github.xuthus5.mterm.plugins.system-monitor`  
关联文档：[`plugin-system-design.md`](plugin-system-design.md)、[`ears-plugin-system.md`](ears-plugin-system.md)

## 1. 目标与范围

### 1.1 目标

- 作为第一个官方内置示例插件，用最小依赖验证插件安装、启用、会话入口、右侧 dock、声明式 UI、lazy 进程和停用清理。
- 在 SSH 会话中查看当前登录远端主机的实时资源：CPU、内存/交换区、load/uptime、磁盘、网络和进程摘要。
- 只有本地 Shell 会话才查看运行 mterm 的本机资源；远端会话绝不静默回退为本机数据。
- 保持主程序不链接系统指标第三方库；插件作为独立进程、独立 Go module 发行，但远端 Linux 只读探针由主程序固定实现。
- 没有对应指标、远端缺少 `/proc` 或当前用户权限不足时优雅降级，不弹管理员授权。

### 1.2 非目标

- 不执行提权、修改系统配置、结束进程或清理磁盘等写操作。
- 不接受插件或 UI 提供的任意远端命令；远端探针由主程序固定实现，插件只提交当前会话键。
- 不在主程序界面之外启动后台常驻采集；面板隐藏时停止采样。
- 不保存长期指标历史、不上传遥测或发送指标到网络。

## 2. 代码位置与依赖

```text
plugins/system-monitor/
  go.mod
  cmd/mterm-plugin-system-monitor/
    main.go
    server.go
  manifest.json
  config.schema.json
  internal/
    collector/
      collector.go
      gopsutil.go
    plugin/
      plugin.go
      remote.go
      history.go
```

主程序侧固定只读探针与解析器位于：

```text
internal/application/
  session_read.go
  session_read_system.go
```

- 插件是独立 Go module，只依赖公开 `pkg/pluginapi/v1` 和本机采集所需的纯 Go 库（`gopsutil`）。
- 远端 SSH 会话不经过插件内采集器：插件通过双向 RPC 调用主程序的 `host.session.system.snapshot`，主程序使用该 SSH 窗格已经建立的认证传输执行固定只读探针。
- 必须覆盖 Linux、Windows、macOS 的 `amd64` 和 `arm64` 构建；不要求 cgo。
- 插件只接收结构化快照；远端脚本、命令路径和解析规则均由主程序维护。

## 3. Manifest、入口与权限

```json
{
  "id": "io.github.xuthus5.mterm.plugins.system-monitor",
  "name": "System Monitor",
  "version": "0.2.0",
  "apiVersion": "mterm.plugin/v1",
  "target": "linux-amd64",
  "runtime": {
    "binary": "bin/mterm-plugin-system-monitor",
    "activation": "lazy"
  },
  "permissions": [
    "session:context",
    "session:system-read",
    "system:read"
  ],
  "entries": [
    {
      "id": "system-monitor",
      "location": "session.toolbar",
      "label": "System Monitor",
      "icon": "assets/system-monitor.svg",
      "surface": "session.dock",
      "scope": "current-session"
    }
  ]
}
```

- `session:context`：让插件获得当前窗格的 `key`、`remote`、主机摘要和连接状态，并让宿主把远端只读请求绑定到该 SSH 窗格。
- `session:system-read`：宿主强制权限；仅允许主程序在当前已连接 SSH 会话的既有传输上执行固定只读系统探针。
- `system:read`：明确告知插件在本地 Shell 会话中会使用插件内 `gopsutil` 读取本机资源；当前进程模型下属于风险披露，不是强沙箱。
- `scope=current-session`：每个会话窗格的工具坞绑定自己的 SSH/本地会话；远端会话不会显示本机指标。若缺少 `session:context`，插件仍能看到 `session.remote=true`，必须显示权限提示而不是本机数据。
- 插件不需要 `hosts:read`、`ssh:execute`、`sftp:*`、`secrets:*`、剪贴板或通知权限，也不能提交任意远端命令。
- 插件不会在后台自动启动采样；首次点击 dock 时 lazy 启动进程，面板不可见时停止高频采样但保留最近快照供恢复显示。

## 4. 采集数据模型

### 4.1 数据项

| 数据项 | 内容 | 默认采样 |
|---|---|---|
| CPU | 总利用率、每核利用率、逻辑核数、负载均值 | 1 秒 |
| 内存 | 总量、已用、可用、swap 使用 | 1 秒 |
| 系统 | hostname（可脱敏）、OS/平台、uptime | 1 秒 |
| 磁盘 | 每挂载点容量、可用、使用率 | 1 秒 |
| 网络 | 每接口累计收发、当前速率、错误/丢包 | 1 秒 |
| 进程 | PID、名称、用户、CPU%、内存%、状态、RSS | 1 秒 |

### 4.2 远端来源与边界

- SSH 会话由主程序在远端执行固定只读探针：Linux `/proc/stat`、`/proc/meminfo`、`/proc/loadavg`、`/proc/uptime`、`/proc/net/dev`、`df -Pk` 和有界的进程摘要；不执行插件提供的参数或命令。
- 远端探针输出有固定格式、总大小上限、元素上限（最多 256 核、32 挂载点、32 接口、100 进程）和结束标记；缺少结束标记、协议行或 `/proc` 时返回结构化不可用错误。
- 本地 Shell 会话使用插件内 `gopsutil` 采集器，不调用 `top`/`ps` 等 shell 命令。
- CPU/网络速率按前后快照差分计算；第一帧显示“采集中”，不能把累计值当瞬时速率。
- 进程列表只返回有限 top N（默认 100，可按名称筛选），不返回命令行完整参数，避免凭据出现在 UI/日志。
- 磁盘挂载点、网络接口和 hostname 长度有限；控制字符过滤，列表在 UI 中单行省略并提供完整 Tooltip。
- 只有内存结构，不落盘历史；CPU、内存、swap、load、磁盘峰值和网络 RX/TX/总吞吐每项最多保留最近 60 个差分点用于 sparkline/图表，窗口缩放/插件停用时释放。

## 5. UI 设计

### 5.1 工具坞

- 顶部工具栏显示插件名、采集状态（Live/Paused/Unavailable/Disconnected/Permission required）、暂停/继续和刷新按钮；概览区用 `grid` 展示 Target 徽标、采样间隔、Host、Uptime、Platform 与 Last sample。
- `Golden Signals` 区使用四个 `stat` 指标卡展示 CPU、内存、磁盘峰值和网络吞吐：大号着色当前值、补充说明、进度条、60 点 sparkline，并按阈值语义（success/warning/danger）着色。
- CPU 区绘制 CPU 利用率面积折线图、按核热度的 `progress` 网格与 Load 压力折线图；内存区绘制利用率折线图与 RAM/Swap 进度条。
- 网络区绘制 RX/TX 双序列吞吐折线图，并以 `list` 展示接口的实时速率、累计流量、错误和丢包（带语义色徽标）；磁盘区以 `list` 展示挂载点使用率、文件系统、已用/总量/可用空间。
- 进程区使用声明式表格展示 PID、名称、状态、CPU%、内存%和 RSS，支持名称筛选、按 CPU/内存排序和采样间隔设置；长名称、接口和挂载点单行省略并提供 Tooltip，不覆盖相邻列。
- 任一黄金指标达到 warning/danger 阈值时，在顶部显示汇总的资源压力 banner；进程页只读，P0 不提供“结束进程”按钮。
- 所有强调色只通过声明式 `tone` 从宿主主题选择，不在插件 Manifest 或 UI 中传任意 CSS 颜色。
- 远端断开、远端缺权限或远端读取失败时显示明确 banner；此时不得展示本机快照。

### 5.2 刷新策略

- 默认间隔 `1s`，用户可在 `1/2/5/10s` 选择。
- dock 不显示或窗口最小化时取消定时器，不继续采集；重新打开后先采集一帧。
- 远端会话断开或缺少必要权限时 `RefreshMs=0`，停止轮询；重连或授权后通过当前窗格会话重新刷新。
- SSH 从 connected 断开时，主程序立即停止该窗格 dock 的定时刷新、取消在途请求并触发一次断开刷新，不等下一个采样周期。
- 采集慢于间隔时不得重入：上一帧未完成就跳过下一 tick，并在 UI 标记“采样延迟”。
- 显示暂停状态时保留最后一次数据，并明确标注时间；不应让用户误以为数据仍实时。
- 每个会话窗格的快照、暂停、过滤、排序、历史与差分基线独立保存，切换会话不会串数据。

## 6. 错误与平台降级

- 远端 SSH 未连接/已断开：显示 `Disconnected`，不发起远端探针，不回退本机。
- 缺少 `session:system-read` 或 `session:context`：显示 `Permission required` 与授权说明，不展示本机数据。
- 宿主返回 `-32003` 且 `data.reason=permission_denied` 时，插件必须识别为缺少插件权限并显示 `Permission required`、停止自动轮询；不能误报为普通 `Unavailable`，也不能回退本机采集；用户授权后手动刷新可恢复。
- 远端缺少 `/bin/sh`、`/proc` 或探针失败：显示远端 `Unavailable` 与脱敏原因，其他会话状态不受影响。
- 远端探针超时：取消该窗格探针请求，不遗留 SSH channel 或 goroutine；保留最后远端快照并明确标注不可用。
- 本地 Shell 的 CPU/内存/磁盘/网络/进程采集失败：对应项显示 N/A，不 panic、不阻塞其他卡片，也不弹管理员授权。
- 采集库在平台返回部分错误：返回可用的部分快照并记录有界的插件错误，不把底层高噪声错误直接展示给用户。

## 7. 安全与隐私

- 远端数据只来自当前插件已绑定的 SSH 窗格；宿主会校验主机与窗格匹配、连接状态，并且不新建 SSH 连接或本地终端窗口。
- 不接受插件提供的远端命令或脚本参数；系统探针是宿主固定只读实现，权限、输出上限和超时由宿主统一控制。
- 不读取终端缓冲区、选区、命令历史、主机凭据或 kubeconfig；不展示进程命令行、环境变量、打开文件路径或当前工作目录。
- hostname 可配置为“隐藏详细主机名”；插件日志不记录进程列表、网络地址或其他完整快照。
- 远端只读宿主调用需要 `session:context` 与 `session:system-read`，并记录目标主机审计；高频请求按插件/方法/目标/状态做有界摘要，权限拒绝始终记录。
- 未来若增加结束进程、优先级调整、服务重启等写动作，必须通过主程序外部动作审批与审计，P0/P1 先保持只读。

## 8. RPC 与声明式 UI

- `plugin.initialize` 返回 `system-monitor` 能力和版本；`plugin.initialized` 后插件保持一个双工 `HostClient`。
- 宿主通过 `plugin.ui.call` 的 `open`/`event` 发送当前 `SessionInfo`；插件按 `session.key` 与 `session.hostId` 区分本机会话和远端会话。
- 远端会话由插件通过 `host.session.system.snapshot` 发起宿主请求，只传 `sessionKey`，不传任意主机/命令；宿主响应在同一 stdin/stdout 上多路复用，写帧由 `HostClient` 串行化。
- 宿主在执行期间发送 `plugin.cancel` 取消；插件必须取消正在等待的宿主调用并忽略迟到响应。
- 返回值是声明式页面完整快照；主程序限制节点数、文本大小和更新频率；面板不可见或窗口最小化时宿主停止发送定时 refresh，不保留后台采样循环。
- `plugin.health` 返回采集器状态；插件 shutdown 必须停止 ticker、取消 collector context、关闭所有 goroutine。

## 9. 打包与测试

- 构建为独立官方插件包，使用官方插件发布者密钥签名，随发行包作为官方示例提供但默认禁用；版本 `0.2.0` 的权限扩张需要通过插件中心更新确认。
- 单元测试使用 fake collector 与 fake remote sampler 注入固定快照，验证远端不调用本机采集器、失败/断开/缺权限不静默回退、多会话隔离、CPU/网络差分、限值和 unavailable 状态。
- 协议测试覆盖 `HostClient` 并发多路复用、取消、错误 reason 以及系统监视器进程级双工宿主请求。
- 主程序测试覆盖 Linux `/proc` 固定探针语法与解析、目标主机/窗格校验、输出大小上限、超时和权限解析。
- UI 测试覆盖窄 dock、长 hostname/接口/进程名、Tooltip、暂停/恢复、空指标和进程表排序。
- 性能测试确认 1 秒采样不积压 goroutine、不阻塞 dock、面板隐藏后无 ticker。
- 构建防回归测试确认根模块 `go list -deps ./cmd/mterm` 不包含采集库，插件 module 可独立构建六平台目标。
