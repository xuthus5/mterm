# mterm 官方 Kubernetes 插件设计

版本：`0.3`
状态：已实施（见 [`ears-k8s-redesign.md`](ears-k8s-redesign.md)、[`ears-plugin-system.md`](ears-plugin-system.md) 与 [`plugins/k8s`](../plugins/k8s/)）
日期：`2026-12-29`
插件 ID：`io.github.xuthus5.mterm.plugins.k8s`  
关联文档：[`plugin-system-design.md`](plugin-system-design.md)、[`ears-plugin-system.md`](ears-plugin-system.md)、[`ears-k8s-redesign.md`](ears-k8s-redesign.md)

## 1. 目标与范围

### 1.1 目标

- 通过插件中心安装/启用官方 Kubernetes 插件，在启用后显示会话工具栏图标。
- 在 SSH 会话中读取当前登录远端主机的 Kubernetes 集群：使用该 SSH 窗格既有传输和远端用户的 `kubectl`/kubeconfig。
- 点击图标在现有右侧会话工具坞中以监控大屏式布局查看集群健康度、类型化 Overview、资源列表与详情；每个窗格独立选择 context 与 namespace。
- 资源列表提供固定操作列（查看 / 进入 / 日志 / Pods 下钻），支持搜索、健康过滤、排序与有界分页；Pod 详情提供按容器的终端联动。
- 点击“进入”“日志”或“Describe in terminal”时只把固定 context/namespace 的 `kubectl` 建议命令填入当前会话终端并聚焦，由用户检查后按回车；插件绝不自动执行或写入集群。
- 只有本地 Shell 会话才使用本地 kubeconfig 与 `client-go`；远端会话绝不静默读取本地集群。
- 插件作为独立进程和独立 Go module 运行；Kubernetes 依赖不进入 mterm 主程序。

### 1.2 非目标

- 不把远端会话绑定到本机 kubeconfig；也不允许远端失败时静默回退到本地集群。
- 不读取或展示 Kubernetes `Secret` 内容、ServiceAccount Token、kubeconfig 私钥内容和客户端证书。
- 不执行任意 `kubectl` 原始命令、自动 exec、port-forward、apply、delete、scale 等写操作；终端联动仅填入用户可审查的命令文本。
- 不在 P0 发起集群变更；所有入口只读。
- 不把自定义 Kubernetes Dashboard/HTML 嵌入主程序。
- 不扫描用户目录寻找 kubeconfig；本地模式由用户显式选择路径，远端模式由远端用户环境决定 kubeconfig。

## 2. 代码位置与依赖边界

```text
plugins/k8s/
  go.mod
  cmd/mterm-plugin-k8s/
    main.go
  manifest.json
  config.schema.json
  internal/
    cluster/
      cluster.go
      remote.go
      host_source.go
      resources.go
      health.go
      errors.go
    plugin/
      plugin.go
      view.go
      commands.go
      mutation.go
```

- 独立 Go module，只依赖公开 `pkg/pluginapi/v1` 和 Kubernetes 客户端库；禁止被根模块 `go.mod` 或 `cmd/mterm` 导入。
- 本地 Shell 模式可使用 `k8s.io/client-go`、`k8s.io/api`、`k8s.io/apimachinery`；远端 SSH 模式只通过这些类型解析 `host.session.kubectl` 返回的 JSON，不创建本地客户端。
- 构建产物为当前 `GOOS-GOARCH` 的独立插件可执行文件，不要求 cgo。
- 插件通过 stdin/stdout JSON-RPC 与 mterm 通信；不启动 HTTP 服务，也不打开数据库。
- 只通过声明式 UI 描述器发送视图；主程序负责 MyGo 组件、主题、字体和可访问性。

## 3. Manifest 与权限

核心 Manifest：

```json
{
  "id": "io.github.xuthus5.mterm.plugins.k8s",
  "name": "Kubernetes",
  "version": "0.3.0",
  "apiVersion": "mterm.plugin/v1",
  "target": "linux-amd64",
  "runtime": {
    "binary": "bin/mterm-plugin-k8s",
    "activation": "lazy"
  },
  "permissions": [
    "files:selected-read",
    "network",
    "session:context",
    "session:k8s-read",
    "session:terminal-insert"
  ],
  "entries": [
    {
      "id": "kubernetes",
      "location": "session.toolbar",
      "label": "Kubernetes",
      "icon": "assets/kubernetes.svg",
      "surface": "session.dock",
      "scope": "current-session"
    }
  ]
}
```

权限说明：

- `files:selected-read`：本地 Shell 模式下只允许读取用户明确选择的 kubeconfig 文件；插件不在后台遍历用户目录。
- `network`：本地 Shell 模式披露插件会访问集群 API；当前子进程方案下属于 OS 网络权限，不是强沙箱。
- `session:context`：读取当前窗格的会话 key、`remote` 标志、主机摘要和连接状态，并使宿主能够绑定该 SSH 窗格。
- `session:k8s-read`：宿主强制权限；只允许主程序在当前已连接 SSH 窗格上按固定只读白名单调用远端 `kubectl`。
- `session:terminal-insert`：宿主强制权限；仅在用户点击插件动作时，把不含换行/控制字符且不超过 1024 字节的建议命令通过 bracketed paste 填入当前插件绑定会话的终端并聚焦；不自动回车、不执行命令；远端断开、全屏程序、本地/远端类型不匹配或跨会话时拒绝。
- 会话工具入口由 Manifest `entries` 声明并在启用确认中展示，不伪装成宿主 API 权限；配置表单由 `config.schema` 声明。
- 插件不请求 `ssh:execute`、`sftp:*`、`hosts:read` 或主程序凭据权限；远端查询不经过通用远端命令或高风险审批接口，终端填入也不使用通用 SSH 执行路径。

## 4. 配置模型

### 4.1 配置字段

```json
{
  "kubeconfigPath": "/home/user/.kube/config",
  "context": "production",
  "namespace": "default",
  "refreshIntervalSeconds": 15,
  "showAllNamespaces": false,
  "execShell": "sh",
  "logTailLines": 100
}
```

- `kubeconfigPath` 仅在本地 Shell 模式使用；首次打开本地模式时提示默认候选 `~/.kube/config`，不自动读取。远端 SSH 模式忽略该字段，不读取本机文件。
- `context` 保存当前会话选择的 context 名称；不保存 server、证书、token 或 extension 内容。
- `namespace` 可以是具体 namespace 或“全部 namespace”；远端模式下只允许从远端 `kubectl` 返回的 namespace 集合中选择。
- `refreshIntervalSeconds` 范围 `5..120`；面板隐藏后停止定时刷新。
- `execShell` 允许 `sh`（默认，兼容最小容器）或 `bash`；`logTailLines` 范围 `10..2000`，默认 100，仅用于填入终端日志命令的 `--tail`。
- 非敏感配置写入 `plugin_state`；kubeconfig 本身始终留在用户选择的路径或远端主机，不复制到插件目录或 bbolt。

### 4.2 连接生命周期

- 每个 SSH 会话窗格拥有独立的 `RemoteManager`、context/namespace 选择和 UI 状态，远端列表、详情和日志不跨会话共享；本地 Shell 共用本地 kubeconfig 管理器，但绝不与远端会话共享数据或回退路径。
- 插件启动或收到 `config` 时只保存配置，不读取本机 kubeconfig；只有实际打开本地 Shell 会话的 dock、执行本地选择/重载时，才按 `kubeconfigPath` 延迟加载本机 kubeconfig。只有远端 SSH 会话的插件进程不会触碰本机 kubeconfig 文件。
- 远端 `RemoteManager` 首次请求先通过 `host.session.kubectl` 的 `contexts` 操作读取远端 context 列表，随后读取 namespace 与 overview/资源列表；未变化时缓存 context 列表，显式“Reload contexts”才重新加载。
- context 切换或面板隐藏时取消旧请求代际，避免不同集群/会话响应串入当前 UI；关闭插件或停用时关闭所有会话的远端 manager。
- SSH 从 connected 断开时，主程序立即停止该窗格 dock 的刷新定时器、取消在途请求并刷新为 `Disconnected`；重连时先取消可能残留的断开刷新，再用 connected 会话重新请求。
- kubeconfig 文件变化在本地模式允许“重新加载”；每次本地请求按当前配置解析并关闭 idle transport，不保留后台 watch 或隐藏状态 client。
- 远端错误只保留脱敏后的通用原因、资源类型、namespace/context 摘要，不回显 kubeconfig 凭据、Bearer token 或认证命令输出。

## 5. 入口与交互

### 5.1 会话工具栏和工具坞

- 插件启用后，在每个会话工具栏内置工具之后显示一个 Kubernetes 图标；入口 `scope=current-session`，每个窗格绑定自己的 SSH 或本地 Shell 会话。
- 图标点击后把当前窗格工具坞切换为 `plugin:io.github.xuthus5.mterm.plugins.k8s`；同一个插件进程可复用，但各窗格 UI 状态与数据独立。
- 工具坞顶部为单行紧凑工具栏：状态 badge、Pause/Resume、Refresh 与 Target badge（`Remote SSH · <host>` 或 `Local kubeconfig`）；连接成功后 Scope 卡只保留两列 Context/Namespace 选择与 Apply、Reload、Change kubeconfig 按钮。
- 远端模式不显示本地 kubeconfig 路径输入表单；本地模式仅在未配置、连接失败或点击 Change kubeconfig 时显示显式路径输入、Connect 与 Cancel。
- 远端断开或缺少 `session:context`/`session:k8s-read` 时显示明确 banner 和 `Disconnected`/`Permission required` 状态，不展示本地集群或自动切换 kubeconfig。
- 工具坞继续使用现有宽度和滚动边界；长资源名、标签和 namespace 使用单行省略和 Tooltip，不覆盖相邻列或越出 dock。
- 资源导航使用横向滚动 `tabs` 替代 11 个换行按钮；切换页签、Context、Namespace 或关系过滤时清理详情/日志并重置查询状态。
- 停用插件时清除全部插件 UI 状态与远端请求。

### 5.2 页面结构

- Overview：4 张 `stat` 指标卡展示 Nodes Ready/Total、Pods Running/Total、Workloads、Warning events，使用语义色；下方显示 Needs attention（异常 Pod 与 NotReady Node，最多 8 条，带 View/Enter/Logs/Pods 操作）与 Recent events。
- 资源列表：统一查询卡提供名称/命名空间搜索、健康状态过滤（All/Healthy/Warning/Danger）与排序（Name/Status/Newest/Restarts）；摘要行显示“Showing X of Y”与过滤前总数；默认展示 20 条，每次 Load more +20，最多 100 条，超过时提示精炼搜索。
- 资源行：显示语义状态点/状态徽标、名称、namespace（All namespaces 时）、按类型规划的两个 Summary 字段与右侧固定操作列。Pods 提供 View/Enter/Logs；Node、具有 selector 的工作负载与 Service 提供 View/Pods；Ingress 与 Event 提供 View。长文本单行省略并带 Tooltip。
- 节点：状态区分 Ready / NotReady / SchedulingDisabled；摘要展示 Roles、CPU/Memory 容量与 Kubelet 版本；详情展示条件、系统信息与容量。
- 工作负载：Deployment、StatefulSet、DaemonSet、Job、CronJob 的状态由 ready/desired、完成数或 suspend 计算为 Ready/Progressing/Unavailable/Succeeded/Active/Suspended 等；摘要展示副本、可用或调度信息。
- Pods：状态综合 phase、Ready 数、容器 waiting/terminated reason 与 deletionTimestamp（CrashLoopBackOff、ImagePullBackOff、OOMKilled、Failed、Pending、NotReady、Terminating、Completed、Running），行摘要展示 Ready、Restarts 与 Node。
- 网络与事件：Service 展示类型、ClusterIP/ExternalIP、端口与 selector；Ingress 展示 hosts/class；Event 使用 Warning/Normal 语义色并展示对象、原因与年龄。
- 资源详情：Kind/状态徽标与标题、Quick facts 两列网格、Metadata、Labels、Annotations (redacted)、Conditions 语义列表、Owners、Containers、Pod logs 与 Related events；事件详情在关联对象属于白名单时可一键 Open related。
- Pod 详情：Containers 以操作列表展示每个容器的镜像、Ready、Restarts 与状态色，每行提供 Enter、Logs（终端填入）与 Preview（内联拉取）；Pod logs 标明预览容器名并限制 100 行/32 KiB。
- 关系下钻：工作负载和 Service 按 MatchLabels/Selector 查询关联 Pods，Node 按 `spec.nodeName` 查询调度到该节点的 Pods；关联筛选在 Pods 页签显示来源与 selector，可 Clear filter 恢复全部 Pods。

### 5.3 明确的隐私限制

- 不请求和显示 `v1/Secret` 内容或 Secret 列表数据；第一版连 Secret 数量也不请求。
- 不读取 Pod 环境变量、exec、port-forward、ServiceAccount token 和卷挂载内容。
- 不显示 kubeconfig 的 certificate-authority-data、client-certificate-data、client-key-data、Bearer token 或 exec 配置的秘密输出。
- 资源 annotations/labels 可能含敏感信息；第一版对长值和常见凭据字段脱敏并截断，完整值只在用户主动复制且通过安全处理时展示。
- 远端 Pod 日志必须由用户点击“Load logs”后读取，限制最后 100 行/32 KiB，并在 UI 提示可能包含敏感信息。

### 5.4 终端联动边界

- Pod 行与详情中的 Enter/Logs 通过 `host.session.terminal.insert` 填入建议命令，不自动执行；单容器 Pod 直接填入，多容器 Pod 先打开容器选择区，必须由用户选定具体容器。
- 命令始终固定 `--context`、`-n <namespace>` 与 `-c <container>`；本地显式 kubeconfig 使用 `--kubeconfig <壳引用路径>`，远端会话不携带本地路径。默认进入 shell 为 `sh`（可配置 `bash`），日志为 `logs -f --tail=100`（可配置 10..2000）。
- 填入成功后宿主只执行 bracketed paste 与聚焦终端，插件显示“Command inserted into the terminal — review and press Enter to run.”提示；全屏程序、无活动终端、会话断开、权限不足或非法文本必须拒绝并显示可恢复错误。

## 6. 数据访问设计

### 6.1 远端 SSH 会话（默认路径）

- 插件通过双工 `HostClient` 调用 `host.session.kubectl`，只提交当前会话的 `sessionKey` 与结构化只读参数；宿主从自身保存的会话绑定解析 `hostId` 和窗格，不信任插件提供的主机或命令。
- 宿主只允许四种操作：
  - `contexts`：读取远端 context 名称与当前 context；
  - `list`：列出固定资源白名单（`nodes`、`namespaces`、`deployments`、`statefulsets`、`daemonsets`、`jobs`、`cronjobs`、`pods`、`services`、`ingresses`、`events`）并返回 JSON；
  - `get`：读取上述白名单中单个资源；
  - `logs`：按指定 container 读取单个 Pod 最后 100 行、最多 32 KiB 日志。
- `list` 查询 Pods 时允许受控 `labelSelector`（最多 8 个 `key=value`，key/value 仅允许 Kubernetes 标签字符与可选 DNS 前缀）和 `fieldSelector`（key 白名单 `metadata.name`、`metadata.namespace`、`spec.nodeName`、`status.phase`），用于工作负载/Service/Node 的关联 Pods 下钻；其他资源或非法字符直接拒绝。
- 宿主对 `context`、`namespace`、资源名、container、选择器与关联事件参数做严格验证和 POSIX 参数引用；所有 `kubectl` 参数由固定白名单构造，插件不能注入 shell 字符、额外 flag、raw 参数或 exec/write 子命令。
- 主程序使用当前交互式 SSH 窗格已有的认证传输执行非 PTY 命令，不新建 SSH 连接、不启动本地终端、不触碰用户可见终端。输出硬上限：普通 JSON 2 MiB，日志 32 KiB，stderr 64 KiB。
- 远端失败返回结构化 `reason`，如 `session_disconnected`、`kubectl_missing`、`kubectl_forbidden`、`kubectl_unauthorized`、`kubectl_context_not_found`、`kubectl_not_found`、`kubectl_unreachable`、`kubectl_timeout`；插件显示对应可恢复错误，绝不静默使用本地 kubeconfig。

### 6.2 本地 Shell 会话

- 只有 `session.remote == false` 的本地 Shell 才进入本地模式；用户必须显式选择 kubeconfig 路径。
- 使用 kubeconfig + context 创建 REST config，所有调用绑定请求 context 和 timeout；列表使用 `limit`/`continue` 分页，最多 5 页 × 100 条。
- 关联 Pods 同样通过标签/字段 selector 查询，并在客户端二次过滤以兼容 fake/受限 API 行为；结果仍受 200 条上限约束。
- P0 优先按需 list + 手动刷新；不建立 watch，不把整个集群无限加载到内存。
- 本地失败显示 kubeconfig/context/RBAC/API 错误，不弹管理员授权、不修改 kubeconfig。

### 6.3 数据转换

- 远端 `kubectl -o json` 结果与本地 client-go 结果进入同一组类型化摘要转换函数，不直接透传 Kubernetes 内部 Go struct 给主程序。
- 状态与颜色由结构化健康计算产生：Pod 综合 phase、ready/total、容器 waiting/terminated reason 与 terminating；工作负载按 ready/desired；Job 按完成/失败/活跃数；Node 按 Ready 与 unschedulable；不得只按状态文字子串推断。
- Overview 产出类型化统计（Namespaces、Nodes、Pods、Workloads、WarningEvents）、最多 8 条按严重度排序的 Attention 资源与最近事件；任一子查询失败时将对应指标标记为不可用。
- 资源项保留兼容的 `Status`/`Subtitle`/`Fields`，同时提供 `Tone`/`Health`/`Severity`/`Age`/`Restarts`/`Summary`/`Containers`/`Selector`/`NodeName`，供视图规划列和关系下钻。
- 插件把 Kubernetes 对象转换为协议中立资源摘要；每个列表项限制字段长度、标签数量、annotation 数量和事件消息大小，超限截断并设置 `truncated` 标记。
- 资源详情按“基础信息 / 状态条件 / 容器摘要 / 关联事件”分块返回；不在一次响应内塞入完整对象。
- 终端联动不经过 `host.session.kubectl`；插件调用 `host.session.terminal.insert` 提交 `{sessionKey, text}`，宿主复用同一会话绑定与终端校验，只做 bracket paste 并聚焦。命令构造器校验 Kubernetes 名称并对 context/kubeconfig 路径做 shell 转义，总长不超过 1024 字节。
- 所有时间以 UTC/RFC3339 传输，主程序使用当前 locale 格式化。

## 7. 错误与降级

- 远端 SSH 未连接/已断开：显示 `Disconnected`，停止刷新，不请求远端，不回退本地。
- 缺少 `session:context` 或 `session:k8s-read`：显示 `Permission required`，不显示本地 kubeconfig 表单，不接受本地 Connect 操作。
- 远端未安装 `kubectl`、`kubectl` 不在 PATH：提示远端缺少 `kubectl`/kubeconfig；不回退本地。
- context 不存在、认证失败、RBAC Forbidden、API server 不可达/超时：保留面板并显示可恢复错误；重新加载 context 或修复远端环境后重试。
- 本地 kubeconfig 不存在/无权限：提示选择显式文件，不自动创建或覆盖 kubeconfig。
- 本地 API 版本不支持：隐藏或显示不支持标签，不发送不兼容请求。
- Pod 日志/事件读取失败只影响对应详情，不阻塞 overview。
- 终端填入在缺少活动终端、SSH 断开、全屏程序、目标容器不存在或文本非法时只显示错误提示，不调用 `Send`、不发送回车，也不回退到其他终端或剪贴板。
- 插件进程崩溃时主程序关闭其 dock，插件中心显示错误和重启入口；不把崩溃堆栈直接展示给用户。

## 8. 后续变更操作（P1）

P0 不包含任何集群写操作。P1 若开放 scale、restart、cordon/uncordon、delete，必须满足：

- 用户在声明式 UI 中明确选择资源和动作，并看到 namespace、资源名、集群 context 和参数。
- 插件通过宿主 `external-action/request` 提交动作计划，主程序使用现有审批/审计机制确认；插件不能自行伪造批准。
- 主程序返回一次性 action lease；插件执行请求后上报结果，动作审计包含插件 ID/version/package digest、context、namespace、资源、动作、参数摘要和结果。
- 不能自动重试有副作用的请求；成功/失败都要明确展示。
- 任何写操作都不得通过插件回调或远端 `kubectl` 白名单绕过主程序审批流程。

## 9. 实现阶段

### 阶段 2A：最小只读面板

- 独立 `plugins/k8s` module、Manifest、官方签名和打包脚本。
- 当前 SSH 会话远端 `kubectl` 只读白名单与本地 shell 显式 kubeconfig 双路径。
- 节点和 namespace 列表、overview、错误状态、插件中心启用、会话图标和 dock 集成。

### 阶段 2B：资源覆盖

- workloads、pods、services、ingresses、events、资源详情与有界 Pod 日志。
- context 代际取消、RBAC/超时/重试状态、面板隐藏暂停、多会话隔离。
- 不使用 Secret，不增加任何写操作。

### 阶段 2C：可选只读增强

- metrics-server 指标（不存在时优雅降级）。
- 远端批量/并行查询优化，保持相同白名单、输出上限和审计要求。

### 阶段 2D：受控变更（P1）

- 外部动作审批 lease、审计和明确用户确认；在此之前插件始终只读。

### 阶段 2E：监控大屏与终端联动（0.3）

- 宿主新增横向滚动 `tabs`、列表右侧 `actions` 操作列和 `host.session.terminal.insert` 权限/方法。
- 插件重构为紧凑 Scope、类型化 Overview 指标卡、Needs attention、查询/过滤/排序/分页、资源行操作列与结构化详情。
- Pod 单/多容器进入与日志终端命令填入、Describe in terminal、工作负载/Service/Node 的关联 Pods 下钻、按容器日志预览与事件关联对象跳转。

## 10. 测试与验收

- 用 fake Kubernetes client 固定本地模式的节点、workload、Pod、事件、RBAC Forbidden、超时、分页和不支持 API 响应。
- 用 fake `RemoteSource` 覆盖远端 context、namespace、overview、list、detail、Pod logs、错误分类、请求取消与多会话隔离；不依赖真实集群。
- 健康矩阵、Overview 统计与 Attention、标签/字段 selector 校验、客户端二次过滤、按容器本地/远端日志与关联 Pods 查询均有独立测试。
- 终端测试覆盖命令构造与 shell 引用、单/多容器选择、配置 shell/tail、成功提示持久性、失败/无终端/全屏/超限文本/错误会话拒绝，以及审计不包含完整命令。
- 协议测试覆盖 `HostClient` 并发多路复用与 K8s 进程级双工 `host.session.kubectl` 往返。
- 根主程序测试覆盖固定只读 kubectl 参数引用、Secret/raw/exec/write 拒绝、host/pane 绑定、错误 reason 映射、输出上限和审计。
- UI 测试覆盖 380px 窄 dock、tabs 横向滚动、三按钮操作列对齐与不重叠、长资源名/标签、Tooltip、空状态、错误条、远端断开/缺权限不回退、本地模式保留、Change kubeconfig 流程、键盘焦点和主题/字体。
- 至少一个跨平台构建矩阵脚本验证 K8s module 独立构建，并验证根 `go list -deps ./cmd/mterm` 不包含 k8s.io 包。
