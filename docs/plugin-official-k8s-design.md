# mterm 官方 Kubernetes 插件设计

版本：`0.2`
状态：已实施（见 [`ears-plugin-system.md`](ears-plugin-system.md) 与 [`plugins/k8s`](../plugins/k8s/)）
日期：`2026-12-28`
插件 ID：`io.github.xuthus5.mterm.plugins.k8s`  
关联文档：[`plugin-system-design.md`](plugin-system-design.md)、[`ears-plugin-system.md`](ears-plugin-system.md)

## 1. 目标与范围

### 1.1 目标

- 通过插件中心安装/启用官方 Kubernetes 插件，在启用后显示会话工具栏图标。
- 在 SSH 会话中读取当前登录远端主机的 Kubernetes 集群：使用该 SSH 窗格既有传输和远端用户的 `kubectl`/kubeconfig。
- 点击图标在现有右侧会话工具坞中查看集群资源、资源详情和有界 Pod 日志；每个窗格独立选择 context 与 namespace。
- 只有本地 Shell 会话才使用本地 kubeconfig 与 `client-go`；远端会话绝不静默读取本地集群。
- 插件作为独立进程和独立 Go module 运行；Kubernetes 依赖不进入 mterm 主程序。

### 1.2 非目标

- 不把远端会话绑定到本机 kubeconfig；也不允许远端失败时静默回退到本地集群。
- 不读取或展示 Kubernetes `Secret` 内容、ServiceAccount Token、kubeconfig 私钥内容和客户端证书。
- 不执行任意 `kubectl` 原始命令、exec、port-forward、apply、delete、scale 等写操作。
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
      errors.go
    plugin/
      plugin.go
      view.go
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
  "version": "0.2.0",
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
    "session:k8s-read"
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
- 会话工具入口由 Manifest `entries` 声明并在启用确认中展示，不伪装成宿主 API 权限；配置表单由 `config.schema` 声明。
- 插件不请求 `ssh:execute`、`sftp:*`、`hosts:read` 或主程序凭据权限；远端查询也不经过通用远端命令或高风险审批接口。

## 4. 配置模型

### 4.1 配置字段

```json
{
  "kubeconfigPath": "/home/user/.kube/config",
  "context": "production",
  "namespace": "default",
  "refreshIntervalSeconds": 15,
  "showAllNamespaces": false
}
```

- `kubeconfigPath` 仅在本地 Shell 模式使用；首次打开本地模式时提示默认候选 `~/.kube/config`，不自动读取。远端 SSH 模式忽略该字段，不读取本机文件。
- `context` 保存当前会话选择的 context 名称；不保存 server、证书、token 或 extension 内容。
- `namespace` 可以是具体 namespace 或“全部 namespace”；远端模式下只允许从远端 `kubectl` 返回的 namespace 集合中选择。
- `refreshIntervalSeconds` 范围 `5..120`；面板隐藏后停止定时刷新。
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
- 工具坞顶部显示：Kubernetes 图标、Target（`Remote SSH · <host>` 或本地 kubeconfig 模式）、context 下拉框、namespace 下拉框、状态 badge、刷新/暂停/重新加载按钮。
- 远端模式不显示本地 kubeconfig 路径输入表单；本地模式才显示 kubeconfig 选择与 Connect 入口。
- 远端断开或缺少 `session:context`/`session:k8s-read` 时显示明确 banner 和 `Disconnected`/`Permission required` 状态，不展示本地集群或自动切换 kubeconfig。
- 工具坞继续使用现有宽度和滚动边界；长资源名、标签和 namespace 使用单行省略和 Tooltip，不覆盖相邻列或越出 dock。
- 停用插件时清除全部插件 UI 状态与远端请求。

### 5.2 页面结构

- 概览：节点数量、namespace 数量、工作负载数、Pod 运行/异常数，以及最近事件。
- 节点：名称、状态、角色、版本、可调度状态、CPU/内存容量摘要。
- 工作负载：Deployment、StatefulSet、DaemonSet、Job、CronJob 的 namespace、名称、副本/就绪状态。
- Pods：namespace、名称、phase、restart count、node、age；namespace 通过顶栏上下文/namespace 选择器筛选。
- 网络：Service 的类型、ClusterIP/ExternalIP、端口和 selector 摘要；Ingress 的 host/path/backend 摘要。
- 事件：类型、原因、资源、namespace、最近时间和脱敏消息摘要。
- 资源详情：metadata、labels、annotations（敏感键过滤/截断）、conditions、containers、ownerReferences 和关联事件。

### 5.3 明确的隐私限制

- 不请求和显示 `v1/Secret` 内容或 Secret 列表数据；第一版连 Secret 数量也不请求。
- 不读取 Pod 环境变量、exec、port-forward、ServiceAccount token 和卷挂载内容。
- 不显示 kubeconfig 的 certificate-authority-data、client-certificate-data、client-key-data、Bearer token 或 exec 配置的秘密输出。
- 资源 annotations/labels 可能含敏感信息；第一版对长值和常见凭据字段脱敏并截断，完整值只在用户主动复制且通过安全处理时展示。
- 远端 Pod 日志必须由用户点击“Load logs”后读取，限制最后 100 行/32 KiB，并在 UI 提示可能包含敏感信息。

## 6. 数据访问设计

### 6.1 远端 SSH 会话（默认路径）

- 插件通过双工 `HostClient` 调用 `host.session.kubectl`，只提交当前会话的 `sessionKey` 与结构化只读参数；宿主从自身保存的会话绑定解析 `hostId` 和窗格，不信任插件提供的主机或命令。
- 宿主只允许四种操作：
  - `contexts`：读取远端 context 名称与当前 context；
  - `list`：列出固定资源白名单（`nodes`、`namespaces`、`deployments`、`statefulsets`、`daemonsets`、`jobs`、`cronjobs`、`pods`、`services`、`ingresses`、`events`）并返回 JSON；
  - `get`：读取上述白名单中单个资源；
  - `logs`：读取单个 Pod 最后 100 行、最多 32 KiB 日志。
- 宿主对 `context`、`namespace`、资源名、container 与关联事件参数做严格验证和 POSIX 参数引用；所有 `kubectl` 参数由固定白名单构造，插件不能注入 shell 字符、额外 flag、raw 参数或 exec/write 子命令。
- 主程序使用当前交互式 SSH 窗格已有的认证传输执行非 PTY 命令，不新建 SSH 连接、不启动本地终端、不触碰用户可见终端。输出硬上限：普通 JSON 2 MiB，日志 32 KiB，stderr 64 KiB。
- 远端失败返回结构化 `reason`，如 `session_disconnected`、`kubectl_missing`、`kubectl_forbidden`、`kubectl_unauthorized`、`kubectl_context_not_found`、`kubectl_not_found`、`kubectl_unreachable`、`kubectl_timeout`；插件显示对应可恢复错误，绝不静默使用本地 kubeconfig。

### 6.2 本地 Shell 会话

- 只有 `session.remote == false` 的本地 Shell 才进入本地模式；用户必须显式选择 kubeconfig 路径。
- 使用 kubeconfig + context 创建 REST config，所有调用绑定请求 context 和 timeout；列表使用 `limit`/`continue` 分页，最多 5 页 × 100 条。
- P0 优先按需 list + 手动刷新；不建立 watch，不把整个集群无限加载到内存。
- 本地失败显示 kubeconfig/context/RBAC/API 错误，不弹管理员授权、不修改 kubeconfig。

### 6.3 数据转换

- 远端 `kubectl -o json` 结果与本地 client-go 结果进入同一组类型化摘要转换函数，不直接透传 Kubernetes 内部 Go struct 给主程序。
- 插件把 Kubernetes 对象转换为协议中立资源摘要；每个列表项限制字段长度、标签数量、annotation 数量和事件消息大小，超限截断并设置 `truncated` 标记。
- 资源详情按“基础信息 / 状态条件 / 容器摘要 / 关联事件”分块返回；不在一次响应内塞入完整对象。
- 所有时间以 UTC/RFC3339 传输，主程序使用当前 locale 格式化。

## 7. 错误与降级

- 远端 SSH 未连接/已断开：显示 `Disconnected`，停止刷新，不请求远端，不回退本地。
- 缺少 `session:context` 或 `session:k8s-read`：显示 `Permission required`，不显示本地 kubeconfig 表单，不接受本地 Connect 操作。
- 远端未安装 `kubectl`、`kubectl` 不在 PATH：提示远端缺少 `kubectl`/kubeconfig；不回退本地。
- context 不存在、认证失败、RBAC Forbidden、API server 不可达/超时：保留面板并显示可恢复错误；重新加载 context 或修复远端环境后重试。
- 本地 kubeconfig 不存在/无权限：提示选择显式文件，不自动创建或覆盖 kubeconfig。
- 本地 API 版本不支持：隐藏或显示不支持标签，不发送不兼容请求。
- Pod 日志/事件读取失败只影响对应详情，不阻塞 overview。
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

## 10. 测试与验收

- 用 fake Kubernetes client 固定本地模式的节点、workload、Pod、事件、RBAC Forbidden、超时、分页和不支持 API 响应。
- 用 fake `RemoteSource` 覆盖远端 context、namespace、overview、list、detail、Pod logs、错误分类、请求取消与多会话隔离；不依赖真实集群。
- 协议测试覆盖 `HostClient` 并发多路复用与 K8s 进程级双工 `host.session.kubectl` 往返。
- 根主程序测试覆盖固定只读 kubectl 参数引用、Secret/raw/exec/write 拒绝、host/pane 绑定、错误 reason 映射、输出上限和审计。
- UI 测试覆盖窄 dock、长资源名/标签、Tooltip、空状态、错误条、远端断开/缺权限不回退、本地模式保留、键盘焦点和主题/字体。
- 至少一个跨平台构建矩阵脚本验证 K8s module 独立构建，并验证根 `go list -deps ./cmd/mterm` 不包含 k8s.io 包。
