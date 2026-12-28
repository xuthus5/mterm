# mterm 官方 Kubernetes 插件设计

版本：`0.1`  
状态：已实施（见 [`ears-plugin-system.md`](ears-plugin-system.md) 与 [`plugins/k8s`](../plugins/k8s/)）  
日期：`2026-12-27`  
插件 ID：`io.github.xuthus5.mterm.plugins.k8s`  
关联文档：[`plugin-system-design.md`](plugin-system-design.md)、[`ears-plugin-system.md`](ears-plugin-system.md)

## 1. 目标与范围

### 1.1 目标

- 通过插件中心安装/启用官方 Kubernetes 插件，在启用后显示会话工具栏图标。
- 点击图标在现有右侧会话工具坞中查看 Kubernetes 集群资源。
- 支持选择 kubeconfig、context 和 namespace，并清晰显示连接状态与 RBAC 错误。
- 第一版只读展示节点、工作负载、Pod、服务、Ingress 和事件，不修改集群。
- 插件作为独立进程和独立 Go module 运行；Kubernetes 依赖不进入 mterm 主程序。

### 1.2 非目标

- 不把 Kubernetes 上下文自动绑定到当前 SSH 主机；第一版由用户在插件面板显式选择 context。
- 不读取或展示 Kubernetes `Secret` 内容、ServiceAccount Token、kubeconfig 私钥内容和客户端证书。
- 不要求主程序或用户安装 `kubectl`，插件直接使用 Kubernetes API 客户端。
- 不在 P0 发起 scale、restart、cordon、delete、exec 等写操作。
- 不把自定义 Kubernetes Dashboard/HTML 嵌入主程序。
- 不默认扫描整个用户目录寻找 kubeconfig；由配置选择明确路径。

## 2. 代码位置与依赖边界

推荐目录：

```text
plugins/k8s/
  go.mod
  cmd/mterm-plugin-k8s/main.go
  manifest.json
  config.schema.json
  internal/
    cluster/
    resources/
    protocol/
```

- 独立 Go module，只依赖公开 `pkg/pluginapi/v1` 和 Kubernetes 客户端库。
- 可使用 `k8s.io/client-go`、`k8s.io/api`、`k8s.io/apimachinery`；禁止被根模块 `go.mod` 或 `cmd/mterm` 导入。
- 构建产物为当前 `GOOS-GOARCH` 的独立插件可执行文件，不要求 cgo。
- 插件通过 stdin/stdout JSON-RPC 与 mterm 通信；不启动 HTTP 服务，也不打开数据库。
- 只通过声明式 UI 描述器发送视图；主程序负责 MyGo 组件、主题、字体和可访问性。

## 3. Manifest 与权限

核心 Manifest：

```json
{
  "id": "io.github.xuthus5.mterm.plugins.k8s",
  "name": "Kubernetes",
  "version": "0.1.0",
  "apiVersion": "mterm.plugin/v1",
  "target": "linux-amd64",
  "runtime": {
    "binary": "bin/mterm-plugin-k8s",
    "activation": "lazy"
  },
  "permissions": [
    "files:selected-read",
    "network"
  ],
  "entries": [
    {
      "id": "kubernetes",
      "location": "session.toolbar",
      "label": "Kubernetes",
      "icon": "assets/kubernetes.svg",
      "surface": "session.dock",
      "scope": "application"
    }
  ]
}
```

权限说明：

- `files:selected-read`：只允许读取用户明确选择的 kubeconfig 文件；插件不在后台遍历用户目录。
- `network`：披露插件会访问集群 API；当前子进程方案下属于 OS 网络权限，不是强沙箱。
- 会话工具入口由 Manifest `entries` 声明并在启用确认中展示，不伪装成宿主 API 权限；配置表单由 `config.schema` 声明。
- 插件不请求 `ssh:execute`、`sftp:*`、`hosts:read` 或主程序凭据权限。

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

- `kubeconfigPath` 首版由用户通过文件选择或显式路径配置；首次打开时提示默认候选 `~/.kube/config`，不自动读取。
- `context` 保存 context 名称，不保存 server、证书、token 或 extension 内容。
- `namespace` 可以是具体 namespace 或“全部 namespace”。
- `refreshIntervalSeconds` 范围 `5..120`；面板隐藏后停止定时刷新。
- 非敏感配置写入 `plugin_state`；kubeconfig 本身始终留在用户选择的路径，不复制到插件目录或 bbolt。

### 4.2 连接生命周期

- 每次实际请求按当前配置创建绑定 context 的 Kubernetes client，请求完成或取消后立即关闭其 idle transport；不保留后台 watch 或 hidden 状态的 client。
- context 切换必须先取消旧 context 的全部请求，避免不同集群响应串入当前 UI。
- kubeconfig 文件变化后允许“重新加载”并立即刷新；每次请求使用当前配置解析，避免缓存过期凭据或残留 client。
- 认证插件（如云厂商 exec credential）失败时只显示通用错误和 kubeconfig/context 信息，不回显其标准输出中的 token。

## 5. 入口与交互

### 5.1 会话工具栏和工具坞

- 插件启用后，在所有会话工具栏内置工具之后显示一个 Kubernetes 图标；`scope=application` 表示资源与当前 SSH 会话解耦。
- 图标点击后把当前窗格工具坞切换为 `plugin:io.github.xuthus5.mterm.plugins.k8s`。
- 工具坞顶部显示：Kubernetes 图标、context 下拉框、namespace 下拉框、连接状态、刷新/暂停按钮。
- 工具坞继续使用现有宽度和滚动边界；长资源名、标签和 namespace 使用单行省略和 Tooltip，不覆盖相邻列或越出 dock。
- 不同会话可以共享插件进程和 API client，但每个窗格的筛选、选中资源和滚动状态独立保存在 UI 状态中；停用插件时清除全部插件 UI 状态。

### 5.2 页面结构

- 概览：节点数量、namespace 数量、工作负载数、Pod 运行/异常数，以及最近事件。
- 节点：名称、状态、角色、版本、可调度状态、CPU/内存容量摘要。
- 工作负载：Deployment、StatefulSet、DaemonSet、Job、CronJob 的 namespace、名称、副本/就绪状态。
- Pods：namespace、名称、phase、restart count、node、age；namespace 通过顶栏上下文/namespace 选择器筛选。
- 网络：Service 的类型、ClusterIP/ExternalIP、端口和 selector 摘要；Ingress 的 host/path/backend 摘要。
- 事件：类型、原因、资源、namespace、最近时间和脱敏消息摘要。
- 资源详情：metadata、labels、annotations（敏感键过滤/截断）、conditions、containers、ownerReferences 和关联事件。

### 5.3 明确的隐私限制

- 不请求和显示 `v1/Secret` 内容或 Secret 列表数据；只允许显示“资源数量”时不包含名称和值，第一版连数量也不请求。
- 不读取 Pod 环境变量、exec、port-forward、ServiceAccount token 和卷挂载内容。
- 不显示 kubeconfig 的 certificate-authority-data、client-certificate-data、client-key-data、Bearer token 或 exec 配置的秘密输出。
- 资源 annotations/labels 可能含敏感信息；第一版对长值和常见凭据字段脱敏并截断，完整值只在用户主动复制且通过安全处理时展示。

## 6. 数据访问设计

### 6.1 Kubernetes 客户端

- 使用 kubeconfig + context 创建 REST config，所有调用绑定请求 `context` 和 timeout。
- 使用 discovery 获取 API 版本，再使用 typed/dynamic client 读取资源；对不支持 CRD 或 API 版本返回“当前集群不支持”。
- 列表请求必须使用 `limit`、`continue` 分页；不把整个集群无限加载到内存。
- P0 优先使用按需 list + 手动刷新；P1 才评估 watch 优化。轮询隐藏时暂停，打开后先刷新一次。
- 不把 kubeconfig 或认证 header 写入日志、错误、UI 状态或审计；错误只保留资源类型、namespace、HTTP status 和通用原因。

### 6.2 数据转换

- 插件把 Kubernetes 对象转换为协议中立资源摘要，不直接传 Kubernetes 内部 Go struct 给主程序。
- 每个列表项限制字段长度、标签数量、annotation 数量和事件消息大小；超限截断并设置 `truncated` 标记。
- 资源详情按“基础信息 / 状态条件 / 容器摘要 / 关联事件”分块返回；不在一次响应内塞入完整对象。
- 所有时间以 UTC/RFC3339 传输，主程序使用当前 locale 格式化。

## 7. 错误与降级

- kubeconfig 不存在/无权限：提示选择文件，不自动创建或覆盖 kubeconfig。
- context 不存在/token 过期/证书错误：保留面板结构并显示可恢复错误和“重新加载”。
- RBAC Forbidden：标明当前 context/namespace 没有该资源权限，其他可访问资源继续展示。
- API server 不可达/超时/429：显示状态，不循环高频重试；按退避策略刷新。
- API 版本不支持：隐藏或显示不支持标签，不发送不兼容请求。
- Pod 日志/事件读取失败只影响对应详情，不阻塞 overview。
- 插件进程崩溃时主程序关闭其 dock，插件中心显示错误和重启入口；不把崩溃堆栈直接展示给用户。

## 8. 后续变更操作（P1）

P0 不包含任何集群写操作。P1 若开放 scale、restart、cordon/uncordon、delete，必须满足：

- 用户在声明式 UI 中明确选择资源和动作，并看到 namespace、资源名、集群 context 和参数。
- 插件通过宿主 `external-action/request` 提交动作计划，主程序使用现有审批/审计机制确认；插件不能自行伪造批准。
- 主程序返回一次性 action lease；插件执行请求后上报结果，动作审计包含插件 ID/version/package digest、context、namespace、资源、动作、参数摘要和结果。
- 不能自动重试有副作用的请求；成功/失败都要明确展示。
- 任何写操作都不得通过插件回调绕过主程序审批流程。

## 9. 实现阶段

### 阶段 2A：最小只读面板

- 独立 `plugins/k8s` module、Manifest、官方签名和打包脚本。
- kubeconfig/context/namespace 配置，节点和 namespace 列表，overview，错误状态。
- 插件中心启用、会话图标和 dock 集成。

### 阶段 2B：资源覆盖

- workloads、pods、services、ingresses、events 和资源详情。
- 分页、摘要截断、RBAC/超时/重试状态和面板隐藏暂停。
- 不使用 Secret，不增加任何写操作。

### 阶段 2C：可选只读增强

- Pod 日志查看（显式点击、独立确认、大小和行数上限、敏感值提示）。
- metrics-server 指标（不存在时优雅降级）。

### 阶段 2D：受控变更（P1）

- 外部动作审批 lease、审计和明确用户确认；在此之前插件始终只读。

## 10. 测试与验收

- 用 fake Kubernetes client 固定节点、workload、Pod、事件、RBAC Forbidden、超时、分页和不支持 API 的响应。
- 测试 context 切换取消旧请求、kubeconfig 变化重载、关闭面板停止采样。
- 测试 Secret 不被请求、kubeconfig 私钥字段不进入日志/state/UI、错误不含 token。
- UI 测试覆盖窄 dock、长资源名/标签、Tooltip、空状态、错误条、键盘焦点和主题/字体。
- 至少一个跨平台构建矩阵脚本验证 K8s module 独立构建，并验证根 `go list -deps ./cmd/mterm` 不包含 k8s.io 包。

