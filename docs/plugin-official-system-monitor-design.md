# mterm 官方系统资源插件设计

版本：`0.1`  
状态：已实施（见 [`ears-plugin-system.md`](ears-plugin-system.md) 与 [`plugins/system-monitor`](../plugins/system-monitor/)）  
日期：`2026-12-27`  
插件 ID：`io.github.xuthus5.mterm.plugins.system-monitor`  
关联文档：[`plugin-system-design.md`](plugin-system-design.md)、[`ears-plugin-system.md`](ears-plugin-system.md)

## 1. 目标与范围

### 1.1 目标

- 作为第一个官方内置示例插件，用最小依赖验证插件安装、启用、会话入口、右侧 dock、声明式 UI、lazy 进程和停用清理。
- 查看运行 mterm 的本机实时资源：CPU、内存/交换区、load/uptime、磁盘、网络和进程摘要。
- 保持主程序不链接系统指标第三方库；插件作为独立进程、独立 Go module 发行。
- 没有对应平台指标或当前用户权限不足时优雅降级，不弹管理员授权。

### 1.2 非目标

- 不查看被连接 SSH 主机的资源；第一版只查看本机，远端资源另由后续插件或 MCP 工具提供。
- 不执行提权、修改系统配置、结束进程或清理磁盘等写操作。
- 不调用 `top`、`ps`、`iostat` 等外部命令解析文本；使用平台 API 或纯 Go 采集库。
- 不在主程序界面之外启动后台常驻采集；面板隐藏后停止采样。
- 不保存长期指标历史、不上传遥测或发送指标到网络。

## 2. 代码位置与依赖

```text
plugins/system-monitor/
  go.mod
  cmd/mterm-plugin-system-monitor/main.go
  manifest.json
  config.schema.json
  internal/
    collector/
      collector.go
      linux.go
      darwin.go
      windows.go
    protocol/
```

- 插件是独立 Go module，只依赖公开 `pkg/pluginapi/v1` 和插件自己的纯 Go 采集库。
- 初版可在 `internal/collector` 内封装 `gopsutil` 等跨平台库；接口保持 `Snapshot(ctx) (Metrics, error)`，使平台实现可替换，主程序不感知库选择。
- 必须覆盖 Linux、Windows、macOS 的 `amd64` 和 `arm64` 构建；不要求 cgo。
- 采集器只返回结构化值，不返回原始诊断字符串或 shell 输出。

## 3. Manifest、入口与权限

```json
{
  "id": "io.github.xuthus5.mterm.plugins.system-monitor",
  "name": "System Monitor",
  "version": "0.1.0",
  "apiVersion": "mterm.plugin/v1",
  "target": "linux-amd64",
  "runtime": {
    "binary": "bin/mterm-plugin-system-monitor",
    "activation": "lazy"
  },
  "permissions": ["system:read"],
  "entries": [
    {
      "id": "system-monitor",
      "location": "session.toolbar",
      "label": "System Monitor",
      "icon": "assets/system-monitor.svg",
      "surface": "session.dock",
      "scope": "application"
    }
  ]
}
```

- `system:read` 明确告知插件会读取本机资源；当前进程模型下它也是风险披露，不能描述为 OS 强制沙箱。
- `scope=application`：插件监控本机，不读取当前 SSH 主机或终端上下文。启用后所有会话显示同一个入口。
- 插件不需要 `hosts:read`、`ssh:*`、`sftp:*`、`secrets:*`、剪贴板或通知权限。
- 插件不会在后台自动启动采样；首次点击 dock 时 lazy 启动进程，面板关闭后停止高频采样但仍保留最近快照用于下次打开。

## 4. 采集数据模型

### 4.1 数据项

| 数据项 | 内容 | 默认采样 |
|---|---|---|
| CPU | 总利用率、每核利用率、逻辑核数、负载均值/CPU 时间 | 1 秒 |
| 内存 | 总量、已用、可用、swap 使用 | 1 秒 |
| 系统 | uptime、hostname（可脱敏）、内核平台摘要 | 5 秒 |
| 磁盘 | 每挂载点容量、可用、使用率、文件系统类型；可选 IO 速率 | 3 秒 |
| 网络 | 每接口累计收发、当前速率、错误/丢包 | 1 秒 |
| 进程 | PID、名称、用户、CPU%、内存%、状态、启动时间 | 2 秒 |

### 4.2 边界

- CPU/磁盘/网络速率按前后快照差分计算；第一帧显示“采集中”，不能把累计值当瞬时速率。
- 进程列表只返回有限 top N（默认 100，可按名称筛选），不返回命令行完整参数，避免凭据出现在 UI/日志。
- 磁盘设备/挂载点、网络接口和 hostname 长度有限；控制字符过滤，列表在 UI 中单行省略并提供完整 Tooltip。
- 对文件系统容量、进程数、接口数和 CPU 核数设置合理上限；异常值标记为 unavailable。
- 只有内存结构，不落盘历史；每项最多保留最近 60 个差分点用于 sparkline，窗口缩放/插件停用时释放。

## 5. UI 设计

### 5.1 工具坞

- 顶部显示插件名、采集状态（运行中/采样中/不可用）、刷新间隔、暂停/继续按钮。
- 概览卡片：CPU、内存、磁盘、网络和 uptime；卡片显示当前值、容量/速率单位和简单趋势。
- CPU 卡片提供总利用率和每核摘要；内存卡片显示 used/total/available；磁盘按挂载点显示使用率；网络按接口显示 RX/TX 速率。
- 一个资源详情列表使用声明式 `list/table` 组件，支持名称筛选和按 CPU/内存/大小排序；长名称、接口和挂载点不得覆盖相邻列。
- 进程页只读；P0 不提供“结束进程”按钮。
- 状态 badge 使用核心语义颜色，不在插件 Manifest 中传任意 CSS 颜色。

### 5.2 刷新策略

- 默认间隔 `1s`，用户可在 `1/2/5/10s` 选择；超过 10s 时只更新概览，不更新进程 top N。
- dock 不显示或窗口最小化时取消定时器，不继续采集；重新打开后先采集一帧。
- 采集慢于间隔时不得重入：上一帧未完成就跳过下一 tick，并在 UI 标记“采样延迟”。
- 显示暂停状态时保留最后一次数据，并明确标注时间；不应让用户误以为数据仍实时。

## 6. 错误与平台降级

- CPU/内存不可用：显示 N/A 和平台原因，不 panic、不阻塞其他卡片。
- 磁盘/网络指标权限不足：对应项不可用，其他项继续展示。
- 进程列表需要更高权限时：显示“当前用户无法读取全部进程”，仍显示可读进程，不弹管理员权限。
- 采集库在平台返回部分错误：返回可用的部分快照并记录有界的插件错误，不把底层高噪声错误直接展示给用户。
- 采集超时：取消 context、清理 goroutine，UI 标记超时；下次手动/定时重试。

## 7. 安全与隐私

- 不读取当前 SSH 主机、终端选区、命令历史、主机凭据或 kubeconfig。
- 不展示进程命令行、环境变量、打开文件路径或当前工作目录，避免泄漏 token/password。
- hostname 可配置为“隐藏详细主机名”；插件日志不记录进程列表、网络地址或其他完整快照。
- 不使用 shell 命令，不执行任意脚本；只通过平台 API/受审查的纯 Go 采集库读取数据。
- 未来若增加结束进程、优先级调整、服务重启等写动作，必须通过主程序外部动作审批与审计，P0/P1 先保持只读。

## 8. RPC 与声明式 UI

- `plugin.initialize` 返回 `system-monitor` 能力和版本，不声明远程主机能力。
- 宿主通过 `plugin.ui.call` 的 `open` action 创建或恢复本机监控面板；插件在返回值中发送声明式页面完整快照。
- 宿主通过 `plugin.ui.call` 的 `event` action 发送暂停、刷新、排序、过滤和采样间隔变更；插件返回新的完整快照。
- 主程序限制节点数、文本大小和更新频率；面板不可见或窗口最小化时宿主停止发送定时 refresh，不保留后台采样循环。
- `plugin.health` 返回采集器状态；插件 shutdown 必须停止 ticker、取消 collector context、关闭所有 goroutine。

## 9. 打包与测试

- 构建为独立官方插件包，使用官方插件发布者密钥签名，随发行包作为官方示例提供但默认禁用。
- 单元测试使用 fake collector 注入固定 CPU/内存/磁盘/网络/进程快照，验证差分、限值和 unavailable 状态。
- 平台测试覆盖 Linux/macOS/Windows 可用的 API 路径和缺少权限的降级路径；不依赖真实管理员权限。
- UI 测试覆盖窄 dock、长 hostname/接口/进程名、Tooltip、暂停/恢复、空指标和进程表排序。
- 性能测试确认 1 秒采样不积压 goroutine、不阻塞 dock、面板隐藏后无 ticker。
- 构建防回归测试确认根模块 `go list -deps ./cmd/mterm` 不包含采集库，插件 module 可独立构建六平台目标。

