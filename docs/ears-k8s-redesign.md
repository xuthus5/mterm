# mterm Kubernetes 插件优化 EARS 任务清单

版本：`0.3`
状态：全部 61 项已闭环（`done`），生产代码、测试与文档均已落地
日期：`2026-12-29`
设计依据：[`plugin-official-k8s-design.md`](plugin-official-k8s-design.md)、[`plugin-system-design.md`](plugin-system-design.md)

## 0. 约定

### 0.1 状态

- `todo`：已定义但尚未实现。
- `doing`：正在实现。
- `done`：已有生产代码、测试和验证证据。

### 0.2 硬约束

- 插件不得执行任何集群写操作（delete/scale/restart/cordon/apply/edit 等），也不得自动执行 `kubectl exec`、`kubectl logs` 或其他终端命令。
- 终端联动只允许把经过校验、不含换行的建议命令通过宿主填入当前插件会话绑定的终端，必须由用户检查并主动按回车执行。
- 终端填入必须使用独立宿主权限 `session:terminal-insert` 与独立宿主方法 `host.session.terminal.insert`，不得复用通用 `ssh:execute` 或 `host.terminal.*` 能力。
- 命令必须显式固定 context 与 namespace，并带用户当前插件看到的 container；本地显式 kubeconfig 必须带 `--kubeconfig`，远端会话不得携带本地路径。
- 远端 Kubernetes 查询继续只通过宿主固定只读白名单 `host.session.kubectl`，不得接受任意命令或引入 exec/port-forward 查询操作。
- 列表、表格和操作列继续遵守统一列表规范：长文本单行省略 + Tooltip，固定列不被压缩，行内容不越出 Dock。

## 1. 宿主声明式 UI 能力

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-UI-001 | P0 | 当宿主解析声明式视图时，系统必须支持 `tabs` 组件，校验最多 32 个页签、唯一 `value`、文本长度/控制字符、启用页签必须带 `actionId`，并允许可选 `badge`、`tone`、`disabled`。 | done | `TestPluginDeclarativeUIValidation`、`TestPluginUISchemaLimitsAndMalformedInput`、`TestPluginTabsAndListRowActionsRendering` |
| K8SD-UI-002 | P0 | 当宿主渲染 `tabs` 时，系统必须以横向滚动胶囊条展示，当前值对应页签使用选中态，点击页签通过标准 `UIEvent` 发送其 `actionId`，禁用页签不可点击，徽标按语义色显示且在刷新时原地更新。 | done | `plugin_dock_ui.go` `case "tabs"`、`TestPluginTabsAndListRowActionsRendering`（点击页签 action 断言） |
| K8SD-UI-003 | P0 | 当宿主解析列表项时，系统必须支持每项 `actions`（最多 4 个），校验唯一 ID、非空 `actionId`、文本长度/控制字符；启用按钮缺少动作或动作过多必须拒绝。 | done | `ui_validate.go`、`plugin_dock_ui.go`、`TestPluginDeclarativeUIValidation`、`TestPluginUISchemaLimitsAndMalformedInput` |
| K8SD-UI-004 | P0 | 当列表项包含 `actions` 时，系统必须渲染固定宽度的右侧操作列，所有操作按钮纵向对齐且不压缩主信息列；点击按钮必须携带对应 `itemId` 调用插件动作；无 `actions` 时保留原有整行按钮兼容行为。 | done | `pluginDockListItem`、`TestPluginTabsAndListRowActionsRendering`（按钮对齐、dock 边界、itemId 载荷） |
| K8SD-UI-005 | P0 | 当列表项 `actions`、`tabs` 或字段结构变化时，系统必须通过结构签名重建受影响组件；仅文本、徽标、禁用态、`checked` 变化时必须原地更新，不重建整个 Dock。 | done | `pluginWriteViewStructure`、`pluginListItemShape`、`TestPluginTabsAndActionsSignature` |
| K8SD-UI-006 | P0 | 当在 380px 窄 Dock 渲染 tabs、三按钮操作列和长 Pod 名时，系统必须保证按钮不重叠、主信息列单行省略并带 Tooltip、整体不越出 Dock 视口。 | done | `TestPluginTabsAndListRowActionsRendering`、`TestPluginDashboardPrimitivesRendering`、380px 真实视图渲染检查 |
| K8SD-UI-007 | P1 | 当插件使用 `tabs` 或列表 `actions` 时，文档必须说明字段、限制、事件语义与兼容行为。 | done | `docs/plugin-development.md`、`docs/plugin-system-design.md` |

## 2. 终端填入能力与权限

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-TERM-001 | P0 | 当定义插件权限目录时，系统必须增加 `session:terminal-insert`，描述明确为“仅填入建议命令、不自动回车或执行”，风险级别为 elevated 且由宿主强制检查。 | done | `internal/domain/plugin/plugin.go`、`TestPluginPermissionCatalog` |
| K8SD-TERM-002 | P0 | 当宿主提供终端填入能力时，公开 `pkg/pluginapi/v1` 必须定义 `host.session.terminal.insert`、请求/结果结构与 `terminal_unavailable`、`terminal_busy`、`invalid_text` 等稳定错误原因。 | done | `pkg/pluginapi/v1/session_read.go`、`TestHostClient`/`TestHostBridgeTerminalInsertMapsErrorsAndRequiresPermissions` |
| K8SD-TERM-003 | P0 | 当应用层处理终端填入时，系统必须拒绝空文本、超过 1024 字节、非 UTF-8、任何控制字符（含 CR/LF/TAB）和无效 pane；本地会话必须找到本地终端，远端会话必须校验 host 绑定且传输在线。 | done | `internal/application/session_terminal.go`、`TestSessionTerminalInsertRejectsUnsafeText`、`TestSessionTerminalInsertRejectsUnavailableMismatchAndBusy` |
| K8SD-TERM-004 | P0 | 当目标终端处于全屏程序（alternate screen）时，系统必须返回 `terminal_busy` 并拒绝填入；普通终端必须通过 bracketed paste 的 `Terminal.Paste` 填入文本、调用 `Focus` 聚焦终端，绝不得调用 `Send` 注入回车或执行命令。 | done | `session_terminal.go`（`CursorRow` 检测、`Paste`+`Focus`）、`TestSessionTerminalInsertLocalAndRemote`（断言 sent=0） |
| K8SD-TERM-005 | P0 | 当插件调用终端填入宿主方法时，宿主必须同时检查 `session:context` 与 `session:terminal-insert` 权限，并只允许当前插件已绑定会话的 pane；缺少权限、错误会话、断开连接或本地/远端类型不匹配必须拒绝。 | done | `internal/infrastructure/plugins/host.go`、`bridge.go`、`TestPluginHostTerminalInsertPermissionsBindingAndAudit`、`TestHostBridgeTerminalInsertMapsErrorsAndRequiresPermissions` |
| K8SD-TERM-006 | P0 | 当宿主审计终端填入调用时，系统必须记录插件、会话/目标主机、状态、风险级别与文本长度，不得把完整命令文本写入审计参数摘要。 | done | `auditHostArgumentsForMethod`、`TestPluginHostTerminalInsertPermissionsBindingAndAudit` |
| K8SD-TERM-007 | P0 | 当 K8s 插件 Manifest 升级到 `0.3.0` 时，必须新增 `session:terminal-insert` 权限并保持原有 `session:context`/`session:k8s-read`/`files:selected-read`/`network` 权限，插件中心权限说明自动更新。 | done | `plugins/k8s/manifest.json`、`TestOfficialPluginManifestsBindCurrentSession`、权限目录 |
| K8SD-TERM-008 | P0 | 当 K8s 插件插入命令成功时，面板必须显示成功提示（命令已填入终端，请检查后按回车），失败时显示脱敏错误提示；提示不得在定时刷新时被无故清除，下一次用户导航动作必须清除。 | done | `insertTerminal`/`setNotice`、`TestK8sTerminalInsertFailureAndMissingSession`、`TestK8sTerminalNoticeSurvivesRefreshAndClearsOnAction` |
| K8SD-TERM-009 | P1 | 当宿主、应用层或插件处理终端填入时，必须有单元测试覆盖权限拒绝、会话不匹配、断线、控制字符/超长文本拒绝、全屏终端拒绝、成功填入与无自动回车保证。 | done | `TestSessionTerminal*`、`TestPluginHostTerminalInsert*`、`TestHostBridgeTerminalInsert*`、`TestK8sTerminal*` |

## 3. 终端命令构造

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-CMD-001 | P0 | 当生成进入容器命令时，系统必须输出 `kubectl [--kubeconfig <q>] --context <q> -n <ns> exec -it <pod> -c <container> -- <shell>`；远端会话不得输出 `--kubeconfig`，本地显式 kubeconfig 必须输出转义后的路径。 | done | `commands.go`、`TestBuildExecCommandLocalAndRemote`、`TestBuildCommandsQuoteSpecialContextAndPath` |
| K8SD-CMD-002 | P0 | 当生成终端日志命令时，系统必须输出 `kubectl ... -n <ns> logs -f <pod> [-c <container>] --tail=<lines>`。 | done | `commands.go`、`TestBuildTerminalLogsAndDescribeCommands` |
| K8SD-CMD-003 | P0 | 当生成 `describe` 命令时，系统必须按资源 Kind 映射到合法 kubectl 资源名，集群级 Node 不得附加 namespace，命名空间资源必须固定 namespace。 | done | `kubectlDescribeResource`、`TestBuildTerminalLogsAndDescribeCommands` |
| K8SD-CMD-004 | P0 | 当构造命令时，系统必须校验 pod/namespace/container 等 Kubernetes 名称，拒绝非法名称和控制字符；context、kubeconfig 路径等非安全字符必须使用 POSIX shell 单引号转义，总长度超限必须拒绝。 | done | `commands.go`、`TestBuildCommandsRejectUnsafeInputs` |
| K8SD-CMD-005 | P0 | 当读取插件配置时，系统必须支持 `execShell`（默认 `sh`，允许 `sh`/`bash`）和 `logTailLines`（默认 100，范围 10..2000），在 `config.schema.json` 中声明并在 Normalize 中回退非法值。 | done | `cluster.Config.Normalize`、`plugins/k8s/config.schema.json`、`TestConfigNormalizeTerminalPreferences`、`TestK8sTerminalConfigurationChangesCommand` |
| K8SD-CMD-006 | P1 | 当测试命令构造时，必须精确覆盖本地/远端、默认/自定义 kubeconfig、需要引用的 context/path、单/多容器、日志尾行、describe 与非法输入拒绝。 | done | `plugins/k8s/internal/plugin/commands_test.go` |

## 4. 集群数据与查询

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-DATA-001 | P0 | 当汇总 Pod 时，系统必须综合 phase、ready/total、容器 waiting reason、deletionTimestamp 计算状态文本、语义 tone 与 health 等级，使 CrashLoopBackOff/ImagePullBackOff/Failed/Pending/NotReady 得到正确警告或危险色。 | done | `plugins/k8s/internal/cluster/health.go`、`TestPodHealthMatrix` |
| K8SD-DATA-002 | P0 | 当汇总工作负载、Job、CronJob、Node、Service、Ingress 与 Event 时，系统必须分别计算结构化状态、tone、health/severity、年龄/排序键与关键指标，不得只依赖状态字符串子串匹配。 | done | `health.go`、`resources.go`、`TestWorkloadNodeAndEventHealth` |
| K8SD-DATA-003 | P0 | 当构造资源项时，系统必须提供 `Tone`、`Health`、`Severity`、`Age`/`AgeSeconds`、`Restarts`、排序后的 `Summary`、Pod `Containers` 摘要、Selector、NodeName 与 Owner 信息，同时保留兼容的 `Status`/`Subtitle`/`Fields`。 | done | `ResourceItem`/`ContainerSummary`、`TestWorkloadNodeAndEventHealth`、`TestPodHealthMatrix`、`TestK8sQueryFilterSortReset` |
| K8SD-DATA-004 | P0 | 当构造 Overview 时，本地与远端路径都必须产出类型化统计（Namespaces、Nodes ready/total、Pods running/total/abnormal、Workloads、WarningEvents）与最多 8 条 Needs attention 资源，且任一子查询失败时为对应指标标记不可用而不是伪造 0。 | done | `Cluster.Overview`、`RemoteManager.overview`、`TestOverviewStatsAndAttention`、`TestRemoteOverviewStatsAndAttention`、`TestK8sOverviewAttentionAndRelatedPodsLocal` |
| K8SD-DATA-005 | P0 | 当读取 Pod 详情时，系统必须额外返回有界结构化容器列表（名称、镜像、Ready、重启、状态/tone），同时保留原有 Containers 键值摘要与全部截断上限。 | done | `podDetail`/`podContainerSummaries`、`TestPodLogsContainerSelectionLocalAndRemote`、`TestK8sResourceDetailLayoutAndLimits` |
| K8SD-DATA-006 | P0 | 当读取 Pod 内联日志时，系统必须支持按容器选择；指定容器不存在时必须返回明确错误；本地与远端都必须把容器参数映射到实际日志请求，并保持 100 行/32 KiB 上限与脱敏。 | done | `PodLogs(ctx,…,container)`、`selectPodContainer`、`TestPodLogsContainerSelectionLocalAndRemote`、`TestK8sEventDetailRelatedJumpAndInvalidContainerPreview` |
| K8SD-DATA-007 | P0 | 当从工作负载、Service 或 Node 查看关联 Pods 时，系统必须支持标签选择器与字段选择器查询；远端 `host.session.kubectl` 必须严格校验选择器键值并安全加入参数，非法选择器必须拒绝。 | done | `BuildPodSelectors`/`ValidatePodSelectors`、`validKubectlLabelSelector`/`validKubectlFieldSelector`、`TestLoadRelatedPodsLocalAndRemote`、`TestKubectlValidationRejectsUnsafeRequests`、`TestK8sOverviewAttentionAndRelatedPodsLocal`、`TestK8sRemoteRelatedPodsSelectors` |
| K8SD-DATA-008 | P0 | 当用户在资源列表搜索、过滤或排序时，系统必须在已取回的有界数据上按名称/命名空间搜索、按健康状态过滤、按名称/状态严重度/最新/重启次数排序，并在切换 Kind、Context、Namespace 或清除关系时重置/保持约定的状态。 | done | `filterAndSortResources`、`TestK8sQueryFilterSortReset` |
| K8SD-DATA-009 | P0 | 当资源数量超过展示窗口时，系统必须显示“共 X 条、显示 Y 条”，以 20 条为步长最多展示 100 条并提供加载更多；过滤结果超过 100 条时提示精炼搜索，不得静默截断。 | done | `listView` reveal 逻辑、`TestK8sRevealPaginationBounds` |
| K8SD-DATA-010 | P0 | 当 Overview 包含异常资源或最近事件时，其资源项必须可查看详情，Pod 异常项还必须支持进入/日志操作，插件必须维护覆盖列表、Attention 与事件的资源索引。 | done | `indexResources`、`TestK8sOverviewAttentionAndRelatedPodsLocal`（attention 行操作与详情打开） |
| K8SD-DATA-011 | P0 | 当配置新增终端偏好或系统调用 Overview/列表/详情/日志时，本地与远端两条路径必须返回一致的字段语义和错误分类，远端失败不得回退本地。 | done | `TestK8sRemoteSessionUsesOnlyRemoteSource`、`TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack`、`TestK8sTerminalConfigurationChangesCommand`、`TestRemoteOverviewStatsAndAttention` |
| K8SD-DATA-012 | P1 | 当关联 Pods 查询结果被 200 条上限截断时，系统必须明确显示截断提示并仍允许搜索与过滤。 | done | `LoadRelatedPods` 200 条截断标记与 `listView` truncated banner + 查询表单 |

## 5. 页面、布局与交互

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-VIEW-001 | P0 | 当面板处于主视图时，顶部必须显示包含状态徽标、暂停/继续、刷新与连接模式徽标的紧凑工具栏，并在作用域卡提供两列 Context/Namespace 选择、Apply、Reload 与本地 Change kubeconfig 入口，不得常驻大段 kubeconfig 表单。 | done | `view.go` `buildView`/`selectionView`、380px 渲染检查、`TestK8sChangeKubeconfigFlow` |
| K8SD-VIEW-002 | P0 | 当本地模式未配置 kubeconfig、连接失败或用户点击“更改连接”时，系统必须显示 kubeconfig 设置卡与 Connect 按钮；连接成功后设置卡收起，底部提供更改入口。 | done | `setupView`、`TestK8sKubeconfigSelectionInPlugin`、`TestK8sChangeKubeconfigFlow` |
| K8SD-VIEW-003 | P0 | 当展示资源导航时，系统必须使用横向滚动 `tabs` 替代 11 个换行按钮，覆盖 Overview 与全部 10 类资源，切换时清理详情/关系/日志并加载新类型。 | done | `kindTabs`/`tabsView`、`handleAction` view:*、`TestK8sReadOnlyViewsAndDetailUI`、`TestK8sQueryFilterSortReset` |
| K8SD-VIEW-004 | P0 | 当展示 Overview 时，系统必须使用 2 列 `grid` 的 4 张 `stat` 指标卡展示 Nodes、Pods、Workloads、Warning events，按健康状态使用语义色并显示清晰的分子/分母或不可用状态。 | done | `overviewView`、`TestK8sOverviewAttentionAndRelatedPodsLocal`（stat 文本与 tone 断言） |
| K8SD-VIEW-005 | P0 | 当 Overview 存在异常资源或事件时，系统必须展示 Needs attention 列表（含操作列）与 Recent events 列表（Warning 优先/语义色、可查看详情）；不存在时显示空状态。 | done | `overviewView`、Overview warning-first 排序、`TestOverviewStatsAndAttention`、`TestK8sOverviewAttentionAndRelatedPodsLocal` |
| K8SD-VIEW-006 | P0 | 当展示资源列表时，系统必须提供搜索框、健康过滤、排序选择和 Apply 操作，显示结果摘要；存在关联筛选时必须显示“关联 Pods”提示与清除按钮。 | done | `resourceQueryForm`/`listView`/`relationCard`、`TestK8sQueryFilterSortReset`、`TestK8sOverviewAttentionAndRelatedPodsLocal` |
| K8SD-VIEW-007 | P0 | 当渲染资源行时，系统必须按资源类型使用规划好的 Summary（最多 2 个字段）、语义状态徽标、All namespaces 时的 namespace 提示与右侧操作列（查看/进入/日志/Pods），长文本必须省略并带 Tooltip。 | done | `resourceListItem`、`TestK8sQueryFilterSortReset`（多 namespace 前缀）、`TestPluginTabsAndListRowActionsRendering` |
| K8SD-VIEW-008 | P0 | 当 Pod 行点击“进入”或“日志”时，单容器 Pod 必须直接填入对应终端命令；多容器 Pod 必须打开详情的容器操作区并提示先选择容器；无容器时禁用/提示不可用。 | done | `handlePodRowTerminal`、`TestK8sTerminalInsertSingleContainerAndDetailActions`、`TestK8sTerminalInsertMultiContainerOpensChooser` |
| K8SD-VIEW-009 | P0 | 当打开资源详情时，系统必须展示 Kind/状态徽标与名称、Quick facts 两列网格、Metadata、标签/注解、Conditions 语义列表、Owners 与 Related events；截断时必须保留明确提示。 | done | `detailView`、`quickFacts`、`detailFieldsGrid`、`conditionItems`、`TestK8sReadOnlyViewsAndDetailUI` |
| K8SD-VIEW-010 | P0 | 当打开 Pod 详情时，系统必须展示 Containers 操作列表，每个容器提供进入、终端日志、预览日志三个动作；重复点击或切换容器不得串日志，内联日志必须标明容器名与敏感信息提示。 | done | `containersSection`/`podLogsSection`、`TestK8sTerminalInsertSingleContainerAndDetailActions`、`TestK8sTerminalInsertMultiContainerOpensChooser`、`TestK8sEventDetailRelatedJumpAndInvalidContainerPreview` |
| K8SD-VIEW-011 | P0 | 当点击工作负载/Service/Node 的 Pods 动作时，系统必须切换到 Pods 页签并仅展示关联 Pods；关联视图支持搜索/过滤/排序，清除关联后恢复全部 Pods。 | done | `openRelatedPods`、`TestK8sOverviewAttentionAndRelatedPodsLocal`、`TestK8sRemoteRelatedPodsSelectors` |
| K8SD-VIEW-012 | P0 | 当打开 Event 详情且关联对象 Kind 在白名单内时，系统必须提供“打开关联对象”按钮；不支持或缺少名称时不显示。 | done | `eventDetail` `Related*` 映射、`detailView` Open related、`TestK8sEventDetailRelatedJumpAndInvalidContainerPreview` |
| K8SD-VIEW-013 | P0 | 当从资源列表进入详情、切换详情内容器/关联对象或返回列表时，系统必须保留原搜索/过滤/排序与每会话独立状态；停止插件或切换连接时释放日志与提示状态。 | done | `TestK8sQueryFilterSortReset`（detail round-trip 保留 query）、`resetBrowseLocked`、`Close` 清理、`TestK8sMultipleRemoteSessionsStayIsolated` |
| K8SD-VIEW-014 | P0 | 当在浅色/暗色主题与 380px 窄 Dock 下渲染页面时，所有语义色必须来自宿主 tone，所有可交互控件必须有 accessible label/Tooltip，列表与表格不得重叠或越界。 | done | `TestPluginTabsAndListRowActionsRendering`、`TestPluginDashboardPrimitivesRendering`、380px 暗色 K8s Overview/Pods/Detail 实际渲染检查 |
| K8SD-VIEW-015 | P1 | 当插件发布时，README、官方 K8s 设计文档与插件系统组件文档必须反映新仪表盘、操作列、终端填入权限与命令规则。 | done | `plugins/k8s/README.md`、`docs/plugin-official-k8s-design.md`、`docs/plugin-development.md`、`docs/plugin-system-design.md` |

## 6. 安全、兼容与回归

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-SEC-001 | P0 | 当插件扫描动作面时，不得出现 delete/scale/restart/cordon/drain/apply/edit/port-forward 等集群变更或自动执行动作；终端动作只生成建议命令并由宿主填入，必须由用户按回车。 | done | `TestK8sP0HasNoMutationSurface`、`TestSessionTerminalInsertLocalAndRemote`（无自动回车） |
| K8SD-SEC-002 | P0 | 当生成视图、审计或错误信息时，不得泄漏 kubeconfig token、Secret 内容、Pod 环境变量、未脱敏注解/事件；终端填入审计只保留长度/会话信息，不保留完整命令。 | done | `TestK8sPluginViewLimitsAndNoSecrets`、`TestK8sNoSecretsOrCredentialLeakage`、`TestPluginHostTerminalInsertPermissionsBindingAndAudit` |
| K8SD-SEC-003 | P0 | 当远端会话缺少权限、断开、RBAC 失败、kubectl 缺失或超时时，系统必须保持既有结构化错误与不回退本机行为，终端动作必须禁用或报会话不可用。 | done | `TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack`、`TestK8sRemoteReadPermissionDeniedShowsPermissionRequired`、`TestK8sTerminalInsertFailureAndMissingSession` |
| K8SD-SEC-004 | P0 | 当远端列表带选择器时，宿主必须只接受由安全键值对组成、长度有界的 label/field selector，拒绝注入字符和未允许字段键。 | done | `TestKubectlValidationRejectsUnsafeRequests`、`TestSessionReadKubectlOperationsAndQuoting`、`TestBuildAndValidatePodSelectors` |
| K8SD-SEC-005 | P0 | 当插件尝试写入错误会话、非绑定 pane 或跨本地/远端类型终端时，系统必须拒绝且不得回退到当前焦点终端。 | done | `TestSessionTerminalInsertRejectsUnavailableMismatchAndBusy`、`TestPluginHostTerminalInsertPermissionsBindingAndAudit` |
| K8SD-SEC-006 | P1 | 当文档说明权限和只读边界时，必须明确区分“集群只读”和“用户触发、仅填入终端的建议命令”，不得宣称插件自动执行 exec。 | done | `docs/plugin-official-k8s-design.md`、`plugins/k8s/README.md`、`docs/plugin-system-design.md`、`docs/ears-plugin-system.md` |

## 7. 测试与验证证据

| ID | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|
| K8SD-QA-001 | P0 | 宿主 UI 校验与渲染测试必须覆盖 tabs、列表 actions、结构签名、窄 Dock 不重叠与点击 actionId/itemId。 | done | `TestPluginDeclarativeUIValidation`、`TestPluginTabsAndActionsSignature`、`TestPluginTabsAndListRowActionsRendering`、`TestPluginDashboardPrimitivesRendering` |
| K8SD-QA-002 | P0 | 应用层与插件宿主测试必须覆盖终端填入全部校验、权限、成功/拒绝/全屏/审计脱敏。 | done | `session_terminal_test.go`、`TestPluginHostTerminalInsertPermissionsBindingAndAudit`、`TestHostBridgeTerminalInsertMapsErrorsAndRequiresPermissions` |
| K8SD-QA-003 | P0 | K8s 插件模块测试必须覆盖命令构造、健康/状态矩阵、Overview 统计、关联选择器、容器日志、搜索/过滤/排序/分页、详情与动作白名单。 | done | `commands_test.go`、`health_test.go`、`redesign_test.go`、`terminal_test.go`、`plugin_test.go` |
| K8SD-QA-004 | P0 | 本地与远端 fake 测试必须验证新字段、关联 Pods、按容器日志、Overview Attention、终端填入调用与会话隔离。 | done | `TestK8sRemoteRelatedPodsSelectors`、`TestRemoteOverviewStatsAndAttention`、`TestPodLogsContainerSelectionLocalAndRemote`、`TestHostRemoteSourceListPodsAndTerminalInsert`、`TestK8sMultipleRemoteSessionsStayIsolated` |
| K8SD-QA-005 | P0 | 回归矩阵与 EARS 文档必须更新，全部任务项状态为 `done` 且附实际执行的验证命令/测试名。 | done | 本清单、`docs/regression-matrix.md` |
| K8SD-QA-006 | P0 | 最终验证必须通过根模块全量测试、`go vet`、`go build`、架构检查、插件边界检查，以及 `plugins/k8s` 的测试、`vet` 与构建。 | done | 最终验证记录见下节 |

## 8. 验证记录

验证日期：`2026-12-29`（Linux `amd64`，Go `1.27.5`）。

| 检查 | 结果 |
|---|---|
| `go test ./... -count=1`（根 module） | 全部通过 |
| `cd plugins/k8s && go test ./... -count=1` | `cmd/mterm-plugin-k8s`、`internal/cluster`、`internal/plugin` 全部通过 |
| `cd plugins/system-monitor && go test ./... -count=1` | 全部通过（保持前序系统监控优化无回归） |
| 根 module 与 `plugins/k8s` 的 `go vet ./...`、`go build ./...` | 全部通过 |
| `go test -race`（`internal/application`、`internal/domain/plugin`、`internal/infrastructure/plugins` 新用例与 `plugins/k8s` 全 module） | 全部通过 |
| `sh scripts/check-architecture.sh`、`sh scripts/check-plugin-boundaries.sh` | `architecture boundaries OK`、`plugin boundaries OK` |
| 六端无 cgo 构建（`linux/windows/darwin` × `amd64/arm64`，根 module 与 `plugins/k8s`） | 全部通过 |
| 380px 暗色 Dock 实际渲染检查（Overview / Pods / Pod Detail） | 标签栏、指标卡、搜索排序、三按钮操作列与容器详情无重叠/越界；浅色与暗色均使用宿主主题 token |
