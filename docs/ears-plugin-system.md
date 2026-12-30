# mterm 插件系统 EARS 任务清单

版本：`0.2`
状态：全部 139 项已闭环；生产代码、测试、打包与文档均已落地（2026-12-28）
日期：`2026-12-28`
设计依据：[`plugin-system-design.md`](plugin-system-design.md)

## 0. 约定

### 0.1 优先级

| 标记 | 含义 |
|---|---|
| P0 | 插件系统首个可用闭环必需 |
| P1 | 重要增强能力 |
| P2 | 后续可选能力 |

### 0.2 状态

- `todo`：已定义但尚未实现。
- `doing`：正在实现。
- `done`：已有生产代码、测试和验证证据。
- `blocked`：存在明确外部依赖。

本清单所有条目均已完成并附验证证据；未保留 `todo`、占位实现或未接通路径。

### 0.3 硬约束

- 插件代码不得编译链接进 mterm 主程序；运行时插件必须使用独立进程和版本化协议。
- 插件不得直接打开 `mterm.db`、直接调用 SSH/SFTP 适配器、读取任意主机凭据或修改主程序安全策略。
- 插件会话入口必须由 Manifest 显式声明；不是所有插件自动增加工具栏图标。
- 每个插件最多一个会话工具栏图标；插件工具坞必须复用现有会话工具坞和视口边界规则。
- 插件更新只能提供候选，下载验证、权限确认、安装、回滚和审计必须由主程序执行。
- 插件签名密钥独立于主程序 updater 私钥。官方插件由主程序内置官方发布者公钥校验；第三方插件首次安装由用户确认并固定发布者公钥，更新源不能自行改变信任根。来源或固定发布者公钥不一致时默认拒绝，仅允许用户在当前确认框显式强制确认后覆盖并审计；包内容/Manifest/主签名/轮换签名无效及市场索引完整性失败永远不可强制绕过，后台自动更新不得自动强制确认。
- 官方示例插件在仓库 `plugins/` 中作为独立 module、独立二进制和签名包构建，随应用发行包分发且默认禁用，不得静态链接进主程序。
- 第一版插件核心不依赖 WebView；不能把任意第三方原生 UI 注入主窗口。

## 1. 架构与边界

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-ARCH-001 | 0 | P0 | 当插件安装并启用时，系统必须在不重新编译主程序的情况下启动独立插件进程，并通过版本化 IPC 通信；不得把插件 Go 包链接进 `cmd/mterm` 或使用 `plugin.Open`。 | done | 架构扫描、`TestPluginProcessDoesNotLinkPluginBinary` |
| PLUG-ARCH-002 | 0 | P0 | 当实现插件系统时，系统必须保持 `presentation -> application -> domain` 和 `infrastructure` 反向隔离；插件基础设施只能实现 application 端口，不得从 domain/application 导入 bbolt、MyGo UI、HTTP 或子进程包。 | done | `scripts/check-architecture.sh`、`scripts/check-plugin-boundaries.sh` |
| PLUG-ARCH-003 | 0 | P0 | 当第三方插件作者接入 mterm 时，插件只能导入公开 `pkg/pluginapi/v1`，不得导入 `internal`、bbolt、SSH/SFTP 或主程序 presentation 包。 | done | `TestPluginAPIHasNoInternalImports`、示例插件在干净模块编译 |
| PLUG-ARCH-004 | 0 | P0 | 当 mterm 使用 MyGo 编译期插件（如 updater）时，那些模块必须继续作为主程序模块；运行时插件管理器不得把 `mygo.Use` 当作安装/卸载机制。 | done | `scripts/check-plugin-boundaries.sh`、`TestPluginFakeLifecycle`、`TestPluginEnableDisableLifecycle` |
| PLUG-ARCH-005 | 1 | P0 | 当插件进程运行时，它必须只能通过宿主 API 访问主机、会话、SFTP、隧道、通知、存储和凭据代理；不得持有 bbolt 句柄、SSH 连接或主程序 updater 配置。 | done | 宿主 API 权限测试、静态依赖测试 |
| PLUG-ARCH-006 | 1 | P1 | 当插件系统接入后，主机、SSH、终端、SFTP、传输和隧道核心路径的行为必须保持不变；插件失败不得影响终端输入、重连、文件传输或程序退出。 | done | `go test ./...`、`TestPluginCrashDoesNotAffectSession`、`TestPluginShutdownAndNoOrphanProcesses` |
| PLUG-ARCH-007 | 1 | P0 | 当插件提供工具、命令、页面或会话入口时，核心必须通过统一的插件目录服务注册和撤销贡献，不允许在 UI 或业务代码中按插件 ID 写死分支。 | done | `TestPluginContributionRegistry`、代码审查 |

## 2. Manifest、包与签名

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-PKG-001 | 0 | P0 | 当读取插件包时，系统必须要求根目录存在合法 `manifest.json`，并校验 schemaVersion、API 版本、插件 ID、SemVer、名称、发布者、目标平台、入口和大小限制；非法 Manifest 不得进入安装流程。 | done | `TestPluginManifestValidateAndLimits` |
| PLUG-PKG-002 | 0 | P0 | 当插件声明运行时，系统必须只接受当前支持的 `activation`、`runtime.binary`、`entries` 和 permissions；未知字段只能被忽略，未知枚举、越界路径和未知权限必须拒绝。 | done | `TestPluginManifestRejectsUnknownEnumsAndPaths` |
| PLUG-PKG-003 | 0 | P0 | 当插件需要更新能力时，生产 Manifest 必须声明合法 `update` 契约；不得通过省略 provider 静默跳过更新。开发包必须使用 `local-directory` provider。 | done | `TestPluginManifestRequiresUpdateContract` |
| PLUG-PKG-004 | 0 | P0 | 当插件包被市场下载或离线导入时，系统必须先校验包 SHA-256、大小、固定发布者公钥签名和 Manifest 摘要，再进行解压；校验失败必须不留下可执行文件。 | done | `TestPluginSignatureRejectsTamperedPackage`、`TestPluginTrustAnchorPinned` |
| PLUG-PKG-005 | 0 | P0 | 当解压插件包时，系统必须拒绝绝对路径、`..`、盘符、UNC、符号链接、硬链接、设备节点和越界路径，并限制文件数、总大小、单文件大小、深度和 JSON 大小。 | done | `TestPluginArchivePathTraversalAndLimits` |
| PLUG-PKG-006 | 0 | P0 | 当第三方插件首次安装时，系统必须展示来源、发布者名称和公钥指纹并要求用户确认，随后固定公钥；当安装官方插件时，系统必须使用主程序内置官方发布者公钥验证并显示官方标识。 | done | `TestPluginPublisherKeyPinning`、`TestOfficialPluginEmbeddedKeyVerification`、`TestOfficialPluginSignatureAndTargetValidation` |
| PLUG-PKG-007 | 0 | P1 | 当插件更新涉及密钥轮换时，更新包必须同时携带旧密钥和新密钥签名；只有新密钥签名且包自身完整性有效的包默认拒绝，仅允许用户显式强制确认覆盖固定公钥并审计，不能接受静默更新。 | done | `TestPluginKeyRotationPolicy`、`TestPluginInstallMismatchPublisherKeyForceAndBoundaries` |
| PLUG-PKG-008 | 0 | P1 | 当插件提供 SVG/PNG 图标、配置 Schema、README 和许可证时，系统必须限制资源大小、解析深度和控制字符，并只在允许的资源目录内加载；图标不可用时必须使用名称占位而不是阻塞入口。 | done | `TestPluginIconFallbackAndResourceLimits` |
| PLUG-PKG-009 | 0 | P1 | 当用户选择离线插件包时，系统必须完成和在线安装相同的签名、权限、平台和压缩包检查，并记录离线安装来源；不允许绕过信任根。 | done | `TestPluginOfflineInstallUsesSameValidation` |
| PLUG-PKG-010 | 2 | P1 | 当插件市场提供不同目标平台包时，系统必须只下载当前 `GOOS-GOARCH` 的包，并在缺少当前目标包时显示“不可用”，不得尝试加载其他平台二进制。 | done | `TestPluginMarketTargetSelection` |
| PLUG-PKG-011 | 1 | P0 | 当第三方插件发布者公钥变化、来源变化或市场只声称“已验证”但包签名不匹配时，系统默认必须拒绝更新并保留旧版本，展示期望/实际 mismatch；只有用户显式强制确认来源/公钥不一致（包自身签名与摘要有效）才能更新并写 `trust_override` 审计；市场验证徽章不得替代本地固定公钥。 | done | `TestPluginMarketBadgeDoesNotReplacePinnedKey`、`TestPluginInstallMismatchSourceRequiresExplicitForce`、`TestPluginInstallMismatchPublisherKeyForceAndBoundaries`、`TestPluginOfflineInstallMismatchRequiresExplicitForce`、`TestPluginCatalogInstallSurfacesBackendMismatch` |
| PLUG-PKG-012 | 1 | P0 | 当官方插件包签名由非官方密钥生成、缺少当前平台、或签名覆盖的 ID/版本/目标与 Manifest 不一致时，系统必须拒绝并显示官方校验失败原因。 | done | `TestOfficialPluginSignatureAndTargetValidation` |

## 3. 存储、安装与生命周期

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-LIFE-001 | 0 | P0 | 当打开旧数据库时，系统必须从 schema 4 幂等迁移到 schema 5，创建 `plugins` 和 `plugin_state` bucket，并保留全部主机、设置、凭据、历史、宏和审计数据；重复打开不得重复迁移。 | done | `TestPluginSchemaV4ToV5Migration`、`go test ./internal/infrastructure/store/bbolt` |
| PLUG-LIFE-002 | 0 | P0 | 当安装插件版本时，系统必须把文件放入 `<UserData>/plugins/<id>/<version>/`，检查目录权限和可执行文件摘要，并将活动版本、信任公钥、权限和更新策略写入 bbolt。 | done | `TestPluginInstallLayoutAndPersistence` |
| PLUG-LIFE-003 | 0 | P0 | 当下载或导入插件时，系统必须先在 `.staging` 完整写入、验签和原子移动；任何失败必须回滚、删除暂存文件并保持旧活动版本可用。 | done | `TestPluginInstallAtomicAndRollback` |
| PLUG-LIFE-004 | 0 | P0 | 当插件安装完成时，必须处于“已安装、未启用”状态，不能自动启动进程、注册工具或显示会话图标；只有用户确认权限并启用后才激活。 | done | `TestPluginInstallDoesNotActivate` |
| PLUG-LIFE-005 | 0 | P0 | 当用户启用插件时，系统必须在主线程更新状态并在后台注册贡献、启动 background 进程或按需懒启动 session 进程；启用失败必须回退为禁用并展示错误。 | done | `TestPluginEnableDisableLifecycle` |
| PLUG-LIFE-006 | 0 | P0 | 当用户停用插件时，系统必须在限定时间内取消调用、关闭工具坞、停止进程树并撤销工具、命令、页面和会话入口，不重启主程序。 | done | `TestPluginDisableClosesDockAndKillsProcess`、`TestPluginLifecycleMutationCancelsPendingStart` |
| PLUG-LIFE-007 | 0 | P0 | 当用户卸载插件时，系统必须确认影响、停止活动进程、删除版本目录并清理安装记录；默认同时删除插件私有密钥/state，用户取消删除保留项时必须在 UI 明确标示。 | done | `TestPluginUninstallCleanupChoices` |
| PLUG-LIFE-008 | 1 | P0 | 当应用启动时，系统必须恢复已启用插件的声明与配置；background 插件可以启动，session/global 插件按激活策略懒启动，损坏或版本不兼容插件进入错误状态而不是阻塞主窗口。 | done | `TestPluginStartupRestoreAndIncompatibleQuarantine` |
| PLUG-LIFE-009 | 1 | P1 | 当插件更新成功后，系统必须保留上一版本直到新版本握手成功；新版本启动失败时必须自动切换回上一版本，并只允许一次回滚通知。 | done | `TestPluginUpdateRollback` |
| PLUG-LIFE-010 | 1 | P1 | 当插件进入启动或运行错误时，系统必须指数退避重启；短时间连续崩溃必须进入 `quarantined`，插件中心保留手动重启、查看日志和更新入口；不得无限重启。 | done | `TestPluginCrashLoopQuarantine` |
| PLUG-LIFE-011 | 1 | P1 | 当插件处于 disabled、error 或 quarantined 状态时，系统不得保留其会话图标、可调用工具或仍在执行的请求；退出主程序必须等待或取消所有插件进程和管道。 | done | `TestPluginShutdownAndNoOrphanProcesses`、`TestPluginCloseCancelsInFlightUpdate` |
| PLUG-LIFE-012 | 1 | P1 | 当插件配置或状态超过上限、包含控制字符或写入非法 namespace 时，系统必须拒绝写入并返回结构化错误；插件不能读写其他插件或应用配置 namespace。 | done | `TestPluginStorageNamespaceAndBounds` |

## 4. 子进程、协议与宿主能力

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-RPC-001 | 0 | P0 | 当启用插件进程时，系统必须以换行分隔 JSON-RPC 2.0 在 stdin/stdout 完成 initialize/initialized 握手，校验 API 主版本、插件 ID/版本和 Manifest 贡献；stdout 只能包含协议帧。 | done | `TestPluginHandshakeAndStdoutPurity` |
| PLUG-RPC-002 | 0 | P0 | 当插件 API 主版本或平台不兼容、Manifest 贡献超出声明或握手超时时，系统必须拒绝注册并进入可诊断的错误状态，不得尝试运行部分能力。 | done | `TestPluginIncompatibleAndExtraContributionRejected` |
| PLUG-RPC-003 | 0 | P0 | 当插件发送超大帧、畸形 JSON、重复请求 ID、超时响应或异常 UTF-8 时，系统必须有界拒绝该请求；单个坏请求不得导致主进程 panic。 | done | `TestPluginProtocolLimitsAndMalformedFrames`、`TestPluginHostRejectsTrailingJSON` |
| PLUG-RPC-004 | 0 | P0 | 当多个会话同时调用同一插件时，系统必须复用一个受监督进程并按请求 ID 多路复用；同时调用数、单次请求体、响应体和总连接队列必须有硬上限。 | done | `TestPluginConcurrentCallsAndLimits` |
| PLUG-RPC-005 | 0 | P0 | 当插件调用超时、取消或主程序关闭时，系统必须发送 cancel、停止等待、释放队列并终止仍在运行的任务；插件不能继续复用已取消的请求上下文。 | done | `TestPluginCancelAndTimeoutPropagation`、`TestPluginCancelNotificationCancelsHostRequest` |
| PLUG-RPC-006 | 0 | P0 | 当插件进程需要环境时，系统必须只提供最小安全环境和工作目录，移除 updater 私钥、GitHub Token、SSH agent、主机凭据和其他宿主秘密；敏感值不得出现在命令行参数中。 | done | `TestPluginProcessEnvironmentSanitized` |
| PLUG-RPC-007 | 0 | P0 | 当插件调用宿主 API 时，系统必须按 Manifest 权限逐项判定；缺少权限时必须返回 `permission_denied`，不得因为插件处于 enabled 状态而放行。 | done | `TestPluginHostAPIPermissionChecks` |
| PLUG-RPC-008 | 0 | P0 | 当插件请求主机或会话摘要时，系统必须仅返回允许的脱敏字段；不得返回密码、口令、私钥、Token 或未显式采集的终端缓冲区。 | done | `TestPluginHostReadAPIRedactionAndPrivacy` |
| PLUG-RPC-009 | 0 | P0 | 当插件请求执行远端命令、SFTP 写、隧道管理或其他有副作用动作时，系统必须转交现有 Ops/Policy/Approval/Audit 路径，不能直接调用 SSH/SFTP/Tunnel 适配器。 | done | `TestPluginActionsUseCorePolicyAndAudit` |
| PLUG-RPC-010 | 0 | P1 | 当插件请求自身凭据或配置时，系统必须只暴露 `plugin#<id>#` 和本插件 `plugin_state` namespace；主机凭据和主程序全局密钥必须不可读取。 | done | `TestPluginSelfSecretsAndStateIsolation` |
| PLUG-RPC-011 | 0 | P0 | 当插件产生 stderr 或日志时，系统必须启用脱敏、限速、截断和环形保存；日志输出不得阻塞协议读写或将未脱敏秘密写入 `mterm.log`。 | done | `TestPluginLogRedactionAndBoundedStorage` |
| PLUG-RPC-012 | 1 | P1 | 当插件进程退出、崩溃或监督器执行停止时，系统必须关闭管道、取消所有未完成请求、终止子进程树并让监督器进入明确状态，不遗留孤儿进程或 goroutine。 | done | `TestPluginSupervisorCleanup`、`TestPluginNaturalExitKillsDescendants`、`TestPluginSupervisorStopWithCanceledContextStillKills`、`-race` |
| PLUG-RPC-013 | 1 | P0 | 当插件读取当前 SSH 会话的远端系统指标或 Kubernetes 资源时，系统必须同时校验 `session:context` 与对应只读权限，仅使用插件已绑定且当前已连接的 SSH 窗格既有传输执行主程序固定只读探针或固定白名单 `kubectl`；不得新建本地终端或 SSH 连接、不得接受插件提供的任意命令、不得访问 Secret/写集群，失败或断开时不得静默回退本机数据。 | done | `TestPluginRemoteSessionHostCallsRequirePermissionsAndBinding`、`TestPluginRemoteReadAuditThrottlesHighFrequencyCalls`、`TestHostBridgeRemoteSessionReadsDoNotDependOnAI`、`TestHostBridgeMapsSessionReadErrorReasons`、`TestSessionReadSystemSnapshotUsesLiveTransport`、`TestKubectlValidationRejectsUnsafeRequests`、`TestRemoteSystemProbeScriptOnLinux` |
| PLUG-RPC-014 | 1 | P0 | 当 Windows 上由宿主后台启动或停止插件进程时，系统必须使用 `CREATE_NO_WINDOW` 和 `HideWindow` 隐藏插件及 `taskkill` 的控制台窗口；点击插件图标或在后台调用宿主能力时不得弹出本地黑终端。 | done | `TestWindowsPluginProcessHiddenBackground`、Windows `go test -c ./internal/infrastructure/plugins` 与六端构建 |
| PLUG-RPC-015 | 1 | P0 | 当插件在处理 UI 请求期间调用宿主 API 时，系统必须支持同一条 stdin/stdout 双向 JSON-RPC 连接上的并发请求、宿主响应、取消和错误 reason 回传，且写帧不得交错。 | done | `TestHostClientMultiplexesConcurrentCalls`、`TestHostClientCancellationAndLateResponse`、`TestHostClientPropagatesErrorReason`、`TestSystemMonitorDuplexHostRemoteSnapshot`、`TestK8sDuplexHostRemoteSession` |

## 5. 插件中心、会话入口与声明式 UI

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-UI-001 | 1 | P0 | 当主窗口构建顶部栏时，系统必须在右上角显示“插件中心”图标入口，带 accessible label、Tooltip 和更新/错误 badge；点击打开插件中心，不占用现有主题和设置按钮的点击区域。 | done | `TestPluginCenterTopBarEntryAndAccessibility` |
| PLUG-UI-002 | 1 | P0 | 当打开插件中心时，系统必须提供“市场 / 已安装 / 更新 / 设置”导航和搜索、分类、来源筛选；缺少市场源时仍可离线导入和管理已安装插件。 | done | `TestPluginCenterLayoutAndOfflineMode`、`TestPluginCenterSettingsProxyWorkflow` |
| PLUG-UI-003 | 1 | P0 | 当展示插件卡片和详情时，系统必须显示名称、图标、版本、发布者、签名状态、第三方标识、平台、大小、描述和权限；未知或校验失败状态必须明显，不得显示为可启用。 | done | `TestPluginCenterCardMetadataAndTrustLabels` |
| PLUG-UI-004 | 1 | P0 | 当用户安装插件时，系统必须显示权限确认和发布者指纹；取消确认不得下载或安装，确认后记住用户选择并允许后续更新继续校验同一信任根。 | done | `TestPluginInstallConsentFlow` |
| PLUG-UI-005 | 1 | P0 | 当打开已安装插件详情时，系统必须提供启用/停用、配置、版本、权限、日志、重启、更新、回滚和卸载入口；不适用动作必须禁用并说明原因。 | done | `TestPluginInstalledDetailActions` |
| PLUG-UI-006 | 1 | P0 | 当插件目录包含更新时，插件中心必须显示可用版本、发布说明、大小、发布者和权限差异，并支持“立即更新”“稍后”和“跳过此版本”。 | done | `TestPluginUpdateCenter`、`TestPluginUpdateFallbackAvailableActions`、`TestPluginUpdateCandidateMetadataPersists` |
| PLUG-UI-007 | 1 | P0 | 当插件 Manifest 没有 `session.toolbar` entry 时，系统不得在该插件的会话工具栏位置创建图标；后台和全局插件只能出现在插件中心、菜单或全局页面。 | done | `TestPluginBackgroundHasNoSessionIcon` |
| PLUG-UI-008 | 1 | P0 | 当插件声明 `session.toolbar` 时，启用后必须显示一个固定 28×28 的插件图标，与内置工具同层且在内置工具之后；同一插件多个页面只能共用一个图标。 | done | `TestPluginSessionToolbarIcon` |
| PLUG-UI-009 | 1 | P0 | 当可用会话工具超过工具栏宽度时，系统必须保留内置工具并显示“更多插件”溢出入口；插件图标不得遮挡内置图标、破坏文本裁剪或越出窗口。 | done | `TestPluginSessionToolbarOverflowAtNarrowWidth` |
| PLUG-UI-010 | 1 | P0 | 当点击 session.dock 类型插件图标时，系统必须复用现有右侧工具坞并将 `sessionDockMode` 切换为 `plugin:<id>`；停用或卸载插件时关闭该窗口并回退到可用内置工具。 | done | `TestPluginDockOpenSwitchAndFallback` |
| PLUG-UI-011 | 1 | P0 | 当插件会话面板使用声明式组件时，系统必须只接受 `text`、`markdown`、`list`、`form`、`status`、`progress`、`button` 等约定组件，并统一使用当前应用字体、主题、焦点环和无障碍名称。 | done | `TestPluginDeclarativeUIRenderingAndTheme`、`TestPluginDeclarativeMethodActionAndDisabledControls`、`TestPluginProgressSparklineRenders` |
| PLUG-UI-012 | 1 | P1 | 当插件发送非法组件、过深视图树、超量节点、超长文本或未知 action ID 时，系统必须截断或拒绝并显示安全错误，不得 panic 或把原始内容当作可执行 UI。 | done | `TestPluginUISchemaLimitsAndMalformedInput`、`TestPluginDockUserActionCancelsInFlightRefresh`、`TestPluginDockSelectOptionsReconcile` |
| PLUG-UI-013 | 1 | P1 | 当插件提供配置 Schema 时，系统必须自动生成可访问表单，校验类型、必填、范围和选项，提交后通过标准 RPC 返回插件，并保持插件实例配置隔离。 | done | `TestPluginConfigSchemaForm` |
| PLUG-UI-014 | 1 | P1 | 当插件声明链接或 Markdown 时，系统必须使用现有安全 Markdown/URL 校验，只允许用户点击触发 http/https 外部链接；不得执行脚本、HTML 或主程序导入。 | done | `TestPluginUISafeLinksAndMarkdown` |
| PLUG-UI-015 | 2 | P2 | 当插件提供需要独立窗口的自定义 UI 时，系统必须在插件中心明确显示“打开插件窗口”，由插件进程自己管理窗口；主程序不得把第三方原生控件嵌入主窗口。 | done | `TestPluginOwnWindowIsolatedSurface` |
| PLUG-UI-016 | 1 | P0 | 当刷新、重连或恢复插件工具坞时，系统必须按该 dock 自身窗格解析当前会话，不跟随其他活动标签或窗格；本地 Shell 与 application-scope 不得误标为远端，远端会话缺少 `session:context` 时插件仍须识别其为远端且不得伪装成本机数据；SSH 断开时立即停止轮询，重连时取消旧刷新并使用新会话刷新。 | done | `TestPluginDockUsesItsOwnPaneSession`、`TestPluginDockRefreshesOnReconnectWithConnectedSession`、`TestPluginDockReconnectCancelsStaleDisconnectRefresh`、`TestPluginDockDisconnectDuringInitialOpenReloadsDisconnectedSession`、`TestPluginSessionForLocalShellIsNotRemote`、`TestPluginSessionToolbarIcon`、`TestPluginSessionContextFlagsRemoteAndStripsHostDetails` |
| PLUG-UI-017 | 1 | P1 | 当鼠标悬停在插件市场的“安装”按钮上时，按钮必须切换为当前应用主题的强调色悬停/按下状态，不得回落为灰色 `SurfaceHover`。 | done | `TestPluginMarketInstallButtonHoverUsesAccentHover` |
| PLUG-UI-018 | 1 | P1 | 当用户在插件中心设置页配置、修改或清除代理时，界面必须显示当前生效状态（凭据脱敏）、校验反馈和保存结果，并在重新打开插件中心后恢复已保存值。 | done | `TestPluginCenterSettingsProxyWorkflow`、`TestPluginCenterProxySettingsPersistenceIsolation` |
| PLUG-UI-019 | 1 | P0 | 当插件工具坞收到定时刷新、操作回复或结构相同的新 `View` 快照时，系统必须通过 MyGo 细粒度响应式绑定原地更新文本、状态、进度、按钮和表格单元格，不得重建 dock 外壳或滚动容器，也不得把用户滚动位置重置到顶部；当结构变化需要局部重建或切换工具坞后返回时，必须使用 `ScrollState` 恢复滚动位置。 | done | `TestPluginDockRefreshUpdatesInPlaceWithoutResettingScroll`、`TestPluginDockStructuralRefreshAndRemountPreserveScroll` |

## 6. 权限、安全与审计

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-SEC-001 | 1 | P0 | 当插件首次安装或启用且未声明权限时，系统必须默认不授予任何宿主能力；只有用户确认的权限集合可生效。 | done | `TestPluginDefaultDenyPermissions` |
| PLUG-SEC-002 | 1 | P0 | 当展示权限时，系统必须区分 `hosts:read`、`session:context`、`session:system-read`、`session:k8s-read`、`ssh:execute`、`sftp:write`、`tunnels:manage`、`secrets:self`、`clipboard:write`、`links:open` 等语义，不得使用“全部权限”模糊授权。 | done | `TestPluginPermissionCatalog` |
| PLUG-SEC-003 | 1 | P0 | 当插件更新新增权限时，系统必须暂停自动安装并显示权限 diff；用户拒绝后新版本不得切换，旧版本继续运行。 | done | `TestPluginUpdatePermissionDiffRequiresConsent` |
| PLUG-SEC-004 | 1 | P0 | 当插件调用有副作用能力时，系统的风险等级、审批和审计必须由主程序决定；插件自报只读或低风险不能降低实际策略。 | done | `TestPluginCannotDowngradeRisk` |
| PLUG-SEC-005 | 1 | P0 | 当插件尝试读取主机密码、私钥口令、原始私钥、主程序 API Key、MCP Token、主程序策略或 updater 配置时，系统必须返回 `permission_denied` 或能力不存在。 | done | `TestPluginHardDeniedCapabilities` |
| PLUG-SEC-006 | 1 | P0 | 当插件执行会改变状态的动作时，审计必须记录插件 ID、版本、包摘要、工具/动作、脱敏参数、目标主机、授权权限、策略/审批结果、状态、耗时和错误码。 | done | `TestPluginAuditCoverageAndRedaction` |
| PLUG-SEC-007 | 1 | P0 | 当插件安装、更新、回滚、启用、停用或卸载时，系统必须记录不含凭据/配置秘密的配置变更事件，并可追踪到发布者公钥指纹和来源。 | done | `TestPluginLifecycleAudit`、`TestPluginAuditRedactionAndEventPersistence` |
| PLUG-SEC-008 | 1 | P1 | 当第三方插件没有提供签名、签名无效或发布者身份与首次安装不一致时，系统必须拒绝安装/启用并显示具体原因，不得提供“忽略签名”默认开关；签名/内容/Manifest 篡改永远不可强制，仅来源或固定公钥不一致可由用户显式勾选强制确认并审计。 | done | `TestPluginSignatureEnforcement`、`TestPluginInstallMismatchPublisherKeyForceAndBoundaries` |
| PLUG-SEC-009 | 1 | P1 | 当插件请求通知或剪贴板写入时，系统必须强制携带插件来源并在非用户触发的后台调用上按权限拒绝；剪贴板只保存用户可见动作产生的内容。 | done | `TestPluginNotificationAndClipboardConsent`、`TestPluginHostNotificationIncludesSource` |
| PLUG-SEC-010 | 1 | P1 | 当运行第三方子进程时，系统必须显示其使用当前用户 OS 权限、并非强沙箱的事实，并拒绝把 Manifest 权限描述为对所有网络/文件访问的强制隔离。 | done | `TestPluginInstallConsentFlow`、[`docs/plugin-development.md`](plugin-development.md) |
| PLUG-SEC-011 | 1 | P1 | 当插件崩溃或输出恶意错误时，主程序和日志不得泄漏环境变量、凭据、完整配置或未截断的第三方输出；错误在 UI 中有稳定错误码和脱敏摘要。 | done | `TestPluginErrorRedaction`、`TestPluginErrorFormattingStableCodeAndRedaction` |
| PLUG-SEC-012 | 1 | P0 | 当插件安装记录显示来源时，系统必须区分“内置官方”“官方市场”“第三方已验证”和“第三方自签名”；这些标签只影响展示与官方内置公钥选择，不得绕过包签名和权限确认。 | done | `TestPluginTrustLabels`、`TestPluginCenterCardMetadataAndTrustLabels` |
| PLUG-SEC-013 | 1 | P0 | 当第三方插件通过自建 API、callback 或第三方市场发布更新时，系统必须继续使用首次安装固定的发布者公钥校验包签名；更新源不能自行声明新的受信发布者或扩展权限。来源或固定公钥不一致默认拒绝，仅用户显式强制确认后可覆盖并写审计，自动更新不得强制确认。 | done | `TestThirdPartyUpdateUsesPinnedPublisher`、`TestPluginUpdateMismatchConsentForceAndSchedulerBoundary` |
| PLUG-SEC-014 | 1 | P0 | 当官方插件更新时，系统必须使用内置官方插件公钥（或旧官方密钥批准的轮换链）验证；主程序 updater 公钥/私钥、官方市场索引密钥和官方插件包签名密钥必须彼此隔离。 | done | `TestOfficialPluginKeySeparation`、`TestPluginOfficialRotationInspectAndBundle` |

## 7. 插件更新系统

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-UPD-001 | 2 | P0 | 当安装生产插件时，系统必须验证 Manifest 中声明的 `mterm.plugin-update/v1` 更新契约；缺少 provider、非法渠道或不支持的 API 版本不得启用更新。 | done | `TestPluginUpdateContractValidation` |
| PLUG-UPD-002 | 2 | P0 | 当宿主检查更新时，所有 provider 必须实现统一 `Check` 和 `Fetch` 语义：返回候选版本、平台产物、大小、SHA-256、签名和说明，并支持进度与取消。 | done | `TestPluginUpdateProviderContract`、`TestPluginCallbackManifestDigest` |
| PLUG-UPD-003 | 2 | P0 | 当 provider 为 `https-json` 时，系统必须通过 HTTPS 获取标准 schemaVersion=1 的插件索引，支持条件 GET、重定向限制、超时、大小上限和错误状态。 | done | `TestPluginHTTPSJSONProvider` |
| PLUG-UPD-004 | 2 | P1 | 当 provider 为 `github-release` 时，系统必须按仓库、tagPrefix 和当前平台资产查找稳定/预发布版本，并解析标准候选结构；不得下载其他平台资产。 | done | `TestPluginGitHubReleaseProvider`、`TestPluginGitHubChecksumAndSignatureAssets` |
| PLUG-UPD-005 | 2 | P0 | 当 provider 为 `plugin-callback` 时，系统必须调用 `plugin.update/check`、`fetch`、`cancel` RPC，将结果转换为统一候选结构；回调返回的错误、超时或超量响应不得阻塞主程序。 | done | `TestPluginCallbackUpdateProvider` |
| PLUG-UPD-006 | 2 | P1 | 当 provider 为 `local-directory` 时，系统必须支持离线目录检查，并完成与网络 provider 相同的版本、签名、平台和权限校验。 | done | `TestPluginLocalUpdateProvider` |
| PLUG-UPD-007 | 2 | P0 | 当更新检查返回多个候选时，系统必须按 SemVer、渠道、当前 OS/Arch、minHostVersion、API 主版本和跳过版本筛选；不得把低版本、错误平台或更高 API 主版本当作可安装更新。 | done | `TestPluginUpdateCandidateSelection` |
| PLUG-UPD-008 | 2 | P0 | 当更新包下载完成时，系统必须验证大小、SHA-256、发布者固定公钥签名、插件 ID、版本、目标平台和 Manifest 摘要；任何失败必须保留当前版本且隔离新包。 | done | `TestPluginUpdatePackageVerification`、`TestPluginCallbackManifestDigest` |
| PLUG-UPD-009 | 2 | P0 | 当更新包通过验证时，系统必须展示权限 diff、版本说明、大小和签名状态；新增权限、新增后台能力或来源/固定公钥 mismatch 必须等待用户显式确认（mismatch 需额外勾选强制确认），拒绝时不得切换版本。 | done | `TestPluginUpdatePermissionDiffRequiresConsent`、`TestPluginUpdateMismatchConsentRequiresExplicitForce` |
| PLUG-UPD-010 | 2 | P0 | 当存在多个启用插件时，系统必须由主程序统一调度检查，默认每日检查、随机抖动、指数退避和并发限制；插件不得自己绕过调度器触发高频宿主请求。 | done | `TestPluginUpdateSchedulerJitterBackoff` |
| PLUG-UPD-011 | 2 | P1 | 当用户打开插件中心更新页或执行“检查全部”时，系统必须显示每个 provider 的最后检查时间、结果、版本和错误；失败不能影响其他插件。 | done | `TestPluginUpdateCenterStatus`、`TestPluginUpdateCandidateMetadataPersists`、`TestPluginUpdateErrorPersists` |
| PLUG-UPD-012 | 2 | P1 | 当用户切换全局或单插件自动检查/自动安装设置时，系统必须持久化并在后续启动恢复；第三方插件默认只检查不自动安装，新增权限永不自动安装。 | done | `TestPluginUpdatePreferencesPersistence` |
| PLUG-UPD-013 | 2 | P0 | 当用户安装更新时，系统必须先在 staging 完成完整验证，再停止旧进程、原子切换版本、启动新版本并握手；新版本失败必须自动回滚旧版本且不要求重启主程序。 | done | `TestPluginUpdateAtomicInstallHealthAndRollback` |
| PLUG-UPD-014 | 2 | P0 | 当插件更新被取消、网络断开、签名失败或磁盘空间不足时，旧版本必须继续运行，错误必须可恢复且不改变其他插件状态。 | done | `TestPluginUpdateFailureMatrix` |
| PLUG-UPD-015 | 2 | P1 | 当插件更新源返回 ETag/Last-Modified 时，系统必须缓存和复用；网络错误、429、5xx 必须重试退避并最终进入可诊断状态，不能无限同步重试。 | done | `TestPluginUpdateCacheAndRetry`、`TestPluginUpdateCacheIgnoresDifferentURLAndGatewayRetry`、`TestPluginUpdateRetriesMidStreamNetworkFailure`、`TestPluginUpdateSchedulerExecutesBackoffRetry` |
| PLUG-UPD-016 | 2 | P1 | 当插件更新涉及密钥轮换时，系统必须要求旧密钥和新密钥签名，并保留固定发布者审计；只有新密钥签名且包自身完整性有效的包默认拒绝，仅允许用户显式强制确认覆盖固定公钥并保留旧值与 `trust_override` 审计。 | done | `TestPluginUpdateKeyRotation`、`TestPluginUpdateMismatchConsentForceAndSchedulerBoundary` |
| PLUG-UPD-017 | 2 | P1 | 当插件版本说明包含 Markdown/链接时，系统必须使用安全渲染、截断超长文本并显示来源和发布日期；不得执行说明内嵌 HTML/脚本或打开非 http/https 链接。 | done | `TestPluginUpdateNotesSafety` |

## 8. 插件市场与分发

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-MKT-001 | 2 | P0 | 当插件中心访问市场时，系统必须读取签名静态索引并验证索引签名、schemaVersion、条目 ID、版本、目标平台和包摘要；损坏或未签名索引不得显示为可安装。 | done | `TestPluginMarketSignedIndexValidation`、`TestPluginCatalogInstallRejectsPackageIdentityMismatch` |
| PLUG-MKT-002 | 2 | P1 | 当用户添加第三方市场源时，系统必须确认 HTTPS URL、源名称和公钥，并保存来源；不能在安装过程中由插件回调自动新增市场源。 | done | `TestPluginMarketSourceManagement` |
| PLUG-MKT-003 | 2 | P1 | 当市场请求使用系统代理或插件中心配置的自定义代理、认证或受限网络时，系统必须遵循代理和超时设置，拒绝重定向到非 HTTPS，且不得把认证 Token 写入 URL、日志、索引缓存或插件 Manifest。 | done | `TestPluginMarketNetworkPolicyAndSecretHandling`、`TestGitHubTokenHostGating`、`TestPluginCenterProxyRoutesCatalogInstallAndUpdates` |
| PLUG-MKT-004 | 1 | P1 | 当用户在没有市场源或离线环境中打开插件中心时，系统必须仍能展示已安装插件并支持导入离线插件包和查看本地日志。 | done | `TestPluginCenterOfflineWorkflow` |
| PLUG-MKT-005 | 2 | P1 | 当市场插件安装包包含非当前平台产物时，系统必须忽略/拒绝该包并显示目标平台不匹配，不允许主程序尝试运行它。 | done | `TestPluginMarketPlatformMismatch` |
| PLUG-MKT-006 | 2 | P1 | 当市场索引或插件元数据超过大小限制时，系统必须截断/拒绝并保持插件中心可用；插件列表和详情不得因恶意文本、长名称或长描述重叠或越界。 | done | `TestPluginCenterLongTextLayoutAndLimits` |
| PLUG-MKT-007 | 2 | P0 | 当用户在插件中心设置中保存、修改或清除代理时，系统必须持久化配置并立即应用到市场索引、插件安装、更新检查、GitHub 资产与更新包下载等全部插件中心外出 HTTP 请求；未配置时恢复跟随系统代理环境变量，支持 `http`/`https`/`socks5`/`socks5h`，拒绝非法地址，不得在错误或日志中回显代理用户名与密码，状态仅显示隐藏密码后的脱敏地址。 | done | `TestPluginCenterProxySettingsPersistenceIsolation`、`TestPluginCenterProxyRestoresInjectedFallback`、`TestPluginCenterProxyRoutesCatalogInstallAndUpdates`、`TestPluginCenterProxyErrorsDoNotLeakCredentials`、`TestPluginCenterSettingsProxyWorkflow`、`TestPluginProxyURLNormalization`、`TestPluginProxyURLRedaction` |

## 9. 官方功能外置与主程序减重

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-EXT-001 | 3 | P1 | 当规划核心减重时，系统必须明确核心保留主机、SSH、终端、SFTP、传输、隧道、设置、bbolt、凭据和更新；不得把这些共享连接状态的能力先拆为外部插件。 | done | [`docs/plugin-system-design.md`](plugin-system-design.md)、`scripts/check-architecture.sh`、`scripts/check-plugin-boundaries.sh` |
| PLUG-EXT-002 | 1 | P0 | 当构建官方示例插件时，主程序不得直接导入 `plugins/*`、Kubernetes client-go、系统指标库或插件实现包；插件只作为独立 module/二进制存在。 | done | `TestPluginProcessDoesNotLinkPluginBinary`、`scripts/check-plugin-boundaries.sh` |
| PLUG-EXT-003 | 1 | P0 | 当提供一个官方插件时，发布系统必须生成带平台目标、签名、Manifest、权限和更新索引的独立插件包，并与主程序包、主程序 updater 使用不同签名密钥。 | done | `scripts/build-official-plugins.sh`、`TestOfficialPluginDistributionBuildAndSigning`、`TestOfficialMarketDistributionEndToEnd` |
| PLUG-EXT-004 | 3 | P1 | 当选择一个拆出候选（优先 `AssistantModelPort` 或 MCP Server worker）时，必须记录拆分前后主程序 exe、安装包、插件包、启动内存和 RPC 成本；只有收益为正才保留拆分。 | done | [`docs/plugin-split-benchmark.md`](plugin-split-benchmark.md) |
| PLUG-EXT-005 | 3 | P1 | 当主程序升级时，已安装插件必须按 API 主版本和 minHostVersion 校验；核心升级不得自动授予插件新增权限，也不得让插件更新影响核心 updater。 | done | `TestPluginHostUpgradeCompatibility` |
| PLUG-EXT-006 | 1 | P0 | 当官方示例随发行包分发时，系统必须把签名插件包作为应用资源提供并显示为“内置官方、未安装/未启用”；不得静态链接或默认启动，卸载后保留可重新安装但不得自动恢复。 | done | `TestOfficialPluginDistributionBuildAndSigning`、`TestBundledOfficialPluginNoDowngrade`、`.github/workflows/release.yml` |
| PLUG-EXT-007 | 2 | P1 | 当应用升级带来的内置官方插件版本低于用户已安装版本时，系统不得自动降级；更高版本内置包必须通过签名/平台/API/`minHostVersion` 校验，权限扩张必须展示 diff 并等待用户明确确认，不能自动授权或静默启用。 | done | `TestBundledOfficialPluginNoDowngrade`、`TestBundledOfficialUpdateWithPermissionsRequiresConsent` |

## 10. 官方 Kubernetes 官方插件

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-K8S-001 | 2 | P0 | 当构建 Kubernetes 官方插件时，它必须是 `plugins/k8s` 下的独立 Go module，依赖 limit、分页 client-go 和公开 pluginapi；根 `go.mod` 与 `cmd/mterm` 不得包含 k8s.io 依赖。 | done | `TestPluginProcessDoesNotLinkPluginBinary`、`.github/workflows/ci.yml` 六端矩阵、`scripts/ci-local.sh` |
| PLUG-K8S-002 | 2 | P0 | 当官方 K8s 包随发行版提供时，它必须使用官方插件公钥签名并默认禁用；用户启用后显示会话工具栏图标，点击以 `plugin:<id>` 打开该窗格右侧 dock；`scope=current-session` 在 SSH 会话中绑定当前远端主机，经宿主只读白名单查询远端 `kubectl`，仅本地 Shell 才使用显式 kubeconfig。 | done | `TestK8sOfficialBundleAndToolbarEntry`、`TestOfficialPluginManifestsBindCurrentSession`、`TestK8sRemoteSessionUsesOnlyRemoteSource`、`TestK8sMultipleRemoteSessionsStayIsolated` |
| PLUG-K8S-003 | 2 | P0 | 当处于本地 Shell 模式时，面板必须要求通过文件选择或显式路径确认 kubeconfig，默认路径只能作为候选；SSH 会话不得读取或回退本地 kubeconfig，也不得把 kubeconfig 内容、证书或 token 写入 bbolt/日志/UI。 | done | `TestK8sKubeconfigSelectionAndSecretProtection`、`TestK8sConfigureDoesNotReadLocalKubeconfigUntilLocalSession`、`TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack`、`TestK8sRemoteSessionUsesOnlyRemoteSource` |
| PLUG-K8S-004 | 2 | P0 | 当选择或切换 context 时，系统必须验证 context 存在、取消旧 context 请求、释放旧客户端并显示当前 context；不同集群响应不得串入当前面板。 | done | `TestK8sContextSwitchCancellation`、`TestK8sRequestCancelHandleRetainedAcrossGenerations` |
| PLUG-K8S-005 | 2 | P0 | 当选择 namespace 时，面板必须支持单个 namespace 和“全部 namespace”，并把选择限制在有权列出的 namespace；无权 namespace 不得从其他列表泄漏。 | done | `TestK8sNamespaceSelectionAndRBAC` |
| PLUG-K8S-006 | 2 | P0 | 当 K8s 插件 P0 在 SSH 会话中运行时，面板必须通过宿主固定只读白名单调用远端 `kubectl`，以只读方式提供 overview、nodes、deployments、statefulsets、daemonsets、jobs、cronjobs、pods、services、ingresses 和 events 的摘要；本地 Shell 模式使用显式 kubeconfig 的 client-go。 | done | `TestK8sReadOnlyResourceViews`、`TestRemoteManagerOverviewSelectionDetailAndLogs`、`TestK8sRemoteDetailAndPodLogsFlow`、`TestK8sDuplexHostRemoteSession` |
| PLUG-K8S-007 | 2 | P0 | 当读取 Kubernetes 资源（远端 `kubectl` 或本地 client-go）时，插件及主程序不得请求或显示 Secret 内容、Pod 环境变量、ServiceAccount token、卷挂载内容或 kubeconfig 私钥字段；日志和错误也不得包含授权 header。 | done | `TestK8sNoSecretsOrCredentialLeakage`、`TestKubectlValidationRejectsUnsafeRequests`、`TestHostRemoteSourceMethodsAndErrorMapping` |
| PLUG-K8S-008 | 2 | P0 | 当资源列表包含长名称、label、annotation 或事件消息时，系统必须使用 list/table helper、Tooltip、字段截断、分页和单行省略；内容不得覆盖相邻列或越出 dock 宽度。 | done | `TestK8sResourceListLayoutNoOverlap` |
| PLUG-K8S-009 | 2 | P1 | 当打开资源详情时，面板必须按声明式分组展示 metadata、labels/annotations（脱敏）、conditions、containers 和关联事件，并对超限字段显示截断标记。 | done | `TestK8sResourceDetailLayoutAndLimits`、`TestK8sRelatedEventsFieldSelectorAndOrdering` |
| PLUG-K8S-010 | 2 | P0 | 当远端缺少 `kubectl`、SSH 断开、缺少 `session:context`/`session:k8s-read`、认证失败、RBAC Forbidden、context 不存在、超时或不可达，或本地 kubeconfig 不存在、认证失败、API 版本不支持、429 时，面板必须保留可操作结构并显示对应可恢复错误；远端错误绝不静默回退本地集群。 | done | `TestK8sErrorAndRBACMatrix`、`TestRemoteManagerErrorsAndCloseCancellation`、`TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack`、`TestK8sRemoteReadPermissionDeniedShowsPermissionRequired`、`TestHostRemoteSourceMethodsAndErrorMapping` |
| PLUG-K8S-011 | 2 | P0 | 当面板隐藏、SSH 会话断开或插件停用时，系统必须暂停定时刷新、取消 list context 并释放远端请求或本地 Kubernetes 客户端；重连或重新打开后按该窗格当前会话刷新，不展示本地集群数据。 | done | `TestK8sPollingPauseCancelAndCleanup`、`TestK8sMultipleRemoteSessionsStayIsolated`、`TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack`、`TestPluginDockRefreshesOnReconnectWithConnectedSession`、`TestPluginDockReconnectCancelsStaleDisconnectRefresh` |
| PLUG-K8S-012 | 2 | P0 | 当插件处于 P0 阶段时，系统不得暴露 scale、restart、cordon、delete、自动 exec、port-forward 或任何集群写动作；0.3 终端联动只允许经 `session:terminal-insert` 填入无换行建议命令并由用户回车执行，不得自动执行（详见 [`ears-k8s-redesign.md`](ears-k8s-redesign.md)）。 | done | `TestK8sP0HasNoMutationSurface`、`TestK8sTerminalInsertSingleContainerAndDetailActions`、`TestSessionTerminalInsertRejectsUnsafeText` |
| PLUG-K8S-013 | 3 | P1 | 当后续开放集群变更时，插件必须通过宿主 `external-action/request` 提交 context/namespace/资源/动作/参数摘要，主程序完成用户确认与审计并发放一次性 lease 后才能执行；失败不得自动重试。 | done | `TestK8sMutationRequiresApprovalLeaseAndAudit` |
| PLUG-K8S-014 | 3 | P1 | 当用户显式打开 Pod 日志时，系统必须限制返回字节/行数、取消旧日志流、提示日志可能包含敏感信息，并不得把完整日志写入持久化插件 state。 | done | `TestK8sPodLogExplicitBoundsAndRedaction` |
| PLUG-K8S-015 | 2 | P0 | 当测试 K8s 插件时，必须使用 fake client 与 fake remote source 覆盖本地/远端 context、namespace、pagination、RBAC、API 版本、超时、取消、Secret 禁止、断线/缺权限不回退和 UI 错误，不依赖真实集群；另提供可选 kind 集成验证。 | done | `TestK8sPluginFakeClientSuite`、`TestRemoteManagerOverviewSelectionDetailAndLogs`、`TestK8sRemoteSessionUsesOnlyRemoteSource`、`TestK8sDuplexHostRemoteSession`、`scripts/plugin-k8s-kind-smoke.sh`、`.github/workflows/ci.yml` 可选 job |

## 11. 官方系统资源插件

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-SYS-001 | 1 | P0 | 当构建系统资源官方插件时，它必须是 `plugins/system-monitor` 下的独立 Go module，采集依赖只存在于插件 module；主程序不得导入指标库、采集器或插件代码。 | done | `TestPluginProcessDoesNotLinkPluginBinary`、`.github/workflows/ci.yml` 六端矩阵、`scripts/ci-local.sh` |
| PLUG-SYS-002 | 1 | P0 | 当官方系统资源包随发行版提供时，它必须使用官方插件公钥签名并默认禁用；启用后显示会话工具栏图标并打开该窗格右侧 dock；`scope=current-session` 在 SSH 会话中展示远端主机指标，在本地 Shell 中才使用本机采集，不得静默回退。 | done | `TestSystemMonitorBundleToolbarAndSessionScope`、`TestOfficialPluginManifestsBindCurrentSession`、`TestRemoteSessionUsesRemoteSamplerAndNeverLocalCollector`、`TestRemoteFailureAndDisconnectNeverFallBackToLocal` |
| PLUG-SYS-003 | 1 | P0 | 当系统资源面板运行时，必须展示当前会话的 CPU（总量/每核/load 或平台等价）、内存/swap、uptime、磁盘容量/使用率、网络累计/速率和进程摘要，并统一单位为 KiB/MiB/GiB；SSH 会话必须使用主程序固定远端只读探针，本地 Shell 使用插件内本机采集器。 | done | `TestSystemMonitorMetricsAndUnits`、`TestRemoteSessionUsesRemoteSamplerAndNeverLocalCollector`、`TestRemoteSystemProbeScriptOnLinux`、`TestSystemMonitorDuplexHostRemoteSnapshot` |
| PLUG-SYS-004 | 1 | P0 | 当展示进程列表时，系统必须限制 top N、隐藏完整命令行/环境变量/打开文件、支持名称筛选与 CPU/内存排序，P0 不提供结束进程或其他控制按钮。 | done | `TestSystemMonitorProcessPrivacyAndReadOnly` |
| PLUG-SYS-005 | 1 | P0 | 当面板可见时，默认按 1 秒采样并由用户选择 1/2/5/10 秒；上一帧未完成不得重入，面板隐藏或插件停用必须暂停 ticker、取消 context 并释放采集 goroutine。 | done | `TestSystemMonitorSamplingPauseAndNoReentry` |
| PLUG-SYS-006 | 1 | P0 | 当远端断开、缺少 `session:context`/`session:system-read`、远端探针失败，或本地平台缺少指标/权限不足时，必须显示对应 Disconnected/Permission required/unavailable，不得回退本机数据、请求提权、执行插件提供的 shell 或阻塞面板。 | done | `TestSystemMonitorUnavailableAndNoElevation`、`TestRemoteFailureAndDisconnectNeverFallBackToLocal`、`TestRemoteReadPermissionDeniedShowsPermissionRequired`、`TestLocalShellStillUsesLocalCollector` |
| PLUG-SYS-007 | 1 | P1 | 当需要趋势展示时，插件只能保留内存中最多 60 个采样点用于 sparkline；插件停用/卸载必须释放历史，不得写遥测、上传网络或持久化完整采样。 | done | `TestSystemMonitorBoundedHistoryNoTelemetry` |
| PLUG-SYS-008 | 1 | P0 | 当系统资源面板使用声明式 UI 时，CPU/内存/磁盘/网络卡片和进程表必须使用核心 themes/font/焦点/无障碍规则，并验证窄 dock、长接口/挂载点/进程名不重叠、不越出视口。 | done | `TestSystemMonitorUILayoutAndTheme` |
| PLUG-SYS-009 | 1 | P0 | 当插件 lazy 启动、关闭面板、停用、卸载或主程序退出时，系统必须停止 collector、关闭协议流并保证没有遗留 ticker/goroutine/子进程。 | done | `TestSystemMonitorLifecycleAndRace` |
| PLUG-SYS-010 | 2 | P1 | 当后续开放结束进程、调整优先级或服务控制时，插件必须通过外部动作审批/审计接口执行，并获得明确用户确认；未实现前不得暴露这些入口。 | done | `TestSystemMonitorMutationsRequireApproval` |
| PLUG-SYS-011 | 1 | P0 | 当测试系统资源插件时，必须使用 fake collector 与 fake remote sampler 覆盖本地/远端 CPU/内存/磁盘/网络差分、限值、空数据、远端失败/断线/缺权限不回退、多会话隔离、暂停恢复，并在 Linux/macOS/Windows 目标完成无 cgo 构建。 | done | `TestSystemMonitorFakeCollectorSuite`、`TestRemoteSessionUsesRemoteSamplerAndNeverLocalCollector`、`TestMultipleRemoteSessionsKeepIndependentState`、`TestSystemMonitorDuplexHostRemoteSnapshot`、六端构建 |

## 12. 测试、文档与交付

| ID | 阶段 | P | EARS 验收条件 | 现状 | 验证 |
|---|---|---|---|---|---|
| PLUG-QA-001 | 0 | P0 | 当实现插件基础时，必须提供不写真实凭据、不启动真实网络的 fake plugin，用于 Domain、Application、RPC、进程监督和 UI 集成测试。 | done | `TestPluginFakeLifecycle` |
| PLUG-QA-002 | 0 | P0 | 当实现包安装时，必须覆盖签名篡改、发布者更换、路径穿越、符号链接、恶意 JSON、超大包、磁盘失败和跨平台换行/权限测试。 | done | `TestPluginPackageSecurityMatrix` |
| PLUG-QA-003 | 1 | P0 | 当实现进程监督时，必须覆盖启动失败、超时、取消、崩溃、协议超限、并发调用、主程序退出、子进程树清理和 -race。 | done | `go test -race ./internal/infrastructure/plugins ./internal/application ./internal/presentation/app` |
| PLUG-QA-004 | 1 | P0 | 当实现插件中心时，必须验证顶部入口、导航、卡片/详情、权限确认、更新状态、会话工具栏溢出、工具坞回退、主题适配、键盘焦点和长文本不重叠。 | done | `TestPluginCenterTopBarEntryAndAccessibility`、`TestPluginCenterLayoutAndOfflineMode`、`TestPluginCenterCardMetadataAndTrustLabels`、`TestPluginInstalledDetailActions`、`TestPluginUpdateCenter`、`TestPluginSessionToolbarOverflowAtNarrowWidth`、`TestPluginDockOpenSwitchAndFallback`、`TestPluginDeclarativeUIRenderingAndTheme`、`TestPluginCenterLongTextLayoutAndLimits` |
| PLUG-QA-005 | 1 | P0 | 当实现插件 SDK/协议时，必须提供 `plugins/` 下可编译的官方示例插件和公开文档，说明 Manifest、权限、RPC、配置、更新契约和本地开发命令；示例不得导入 `internal`。 | done | `TestPluginExampleBuild`、`plugins/system-monitor`/`plugins/k8s` 测试与六端构建、[`docs/plugin-development.md`](plugin-development.md) |
| PLUG-QA-006 | 2 | P0 | 当实现更新系统时，必须覆盖所有 provider 的成功、离线、429/5xx、超时、签名失败、版本回滚、权限升级、取消和并发调度场景。 | done | `TestPluginUpdateMatrix`、`-race` |
| PLUG-QA-007 | 2 | P1 | 当发布插件 SDK 或变更协议时，必须运行跨平台 `GOOS/GOARCH` 编译、架构检查、Vet、全量测试和构建，并记录兼容性/迁移说明。 | done | `scripts/ci-local.sh`、`.github/workflows/ci.yml` 六端矩阵、[`docs/plugin-development.md`](plugin-development.md) 兼容性章节 |

## 13. 默认阶段门禁

| 门禁 | 必要条件 |
|---|---|
| 阶段 0 完成 | PLUG-ARCH、PLUG-PKG、PLUG-LIFE 基础项、PLUG-RPC 协议和 fake plugin 测试通过。 |
| 阶段 1 可用 | 插件中心、安装/启用/停用/卸载、子进程监督、声明式 UI、会话工具栏/工具坞、系统资源官方插件和安全性测试通过。 |
| 阶段 2 可用 | Kubernetes 官方只读插件、所有 update provider、权限 diff、签名更新、原子切换、回滚、签名市场和离线流程通过。 |
| 阶段 3 可减重 | 至少一个官方后端实际上移，主程序与安装包体积基准正收益，且核心行为无回归。 |

## 14. 验证记录

验证日期：`2026-12-28`（Linux `amd64`，Go `1.27.5`，MyGo `v1.0.0-beta.16`）。

| 检查 | 结果 |
|---|---|
| `gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print)` | 无输出 |
| 根 module 与 `plugins/system-monitor`、`plugins/k8s` 的 `go mod tidy` | 无 `go.mod`/`go.sum` 差异 |
| `sh scripts/check-architecture.sh` | `architecture boundaries OK` |
| `sh scripts/check-plugin-boundaries.sh` | `plugin boundaries OK`；确认 `pkg/pluginapi/v1` 仅依赖标准库、`cmd/mterm` 不链接 `mterm/plugins/*`/`k8s.io/*`/`gopsutil`/Go `plugin` 包 |
| `go vet ./...` 及两个官方插件 module 的 `go vet ./...` | 通过 |
| `go test ./... -count=1` | 根 module 全部通过 |
| `go test ./... -count=1`（两个官方插件 module） | 全部通过 |
| `go test -race ./... -count=1` | 根 module 全部通过 |
| `go test -race ./... -count=1`（两个官方插件 module） | 全部通过 |
| 六端 `CGO_ENABLED=0 GOOS=<os> GOARCH=<arch> go build ./...`（根、system-monitor、k8s） | `linux/windows/darwin` × `amd64/arm64` 全部通过 |
| Windows 测试编译（根、system-monitor、k8s） | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -exec=/bin/true ./...` 全部通过；`GOOS=windows go test -c ./internal/infrastructure/plugins` 通过，覆盖 Windows `CREATE_NO_WINDOW`/`HideWindow` 隐藏后台启动测试 |
| `scripts/build-official-plugins.sh all dist/official-plugins resources <url>` | 使用独立官方插件/市场密钥生成 12 个签名包（2 插件 × 6 平台）、2 个更新索引与签名 `plugin-market-index.json`；逐包回读并独立用 Ed25519 验签通过，资源副本与发布资产摘要一致 |
| 签名官方包内二进制 JSON-RPC 冒烟 | 解包 `resources/linux-amd64/plugins/official/linux-amd64/` 的两个 0.2.0 实际包，完成 `plugin.initialize` → `plugin.initialized` → `plugin.ui.call(open)` → `plugin.shutdown`；本地模式正常打开，远端模式经模拟宿主验证 System Monitor 2 次远端采样、Kubernetes 10 次白名单查询均返回 `Remote SSH` 视图，权限拒绝模式均返回 `Permission required` 且 `RefreshMs=0`，进程均健康退出 |
| `go tool mygo build -platform linux/amd64 -o dist` | 生成 `0.0.2` 的 Linux 可执行文件、`.tar.gz`、`.deb`、`.rpm`；`.tar.gz` 与 `.rpm` 均包含 `plugins/official/linux-amd64/*-0.2.0-*.mterm-plugin` |
| `go test ./internal/infrastructure/plugins -run '^$' -bench BenchmarkPluginRPCHealth -benchtime=300x -benchmem` | `34936 ns/op`、`2721 B/op`、`57 allocs/op` |
| [`plugin-split-benchmark.md`](plugin-split-benchmark.md) | 记录主程序 exe、核心安装包、内置插件资源包、启动 RSS 与 RPC 成本真实测量 |
| `scripts/plugin-k8s-kind-smoke.sh` + CI `k8s-kind-smoke` job | 可选 kind 集成验证已提供；本地环境无 Docker/kind，未在本机执行 |

GitHub Actions 的 `nightly` 与 `release` 工作流需要配置两个独立 Secret：`MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY`（官方插件包发布者私钥）与 `MTERM_OFFICIAL_MARKET_PRIVATE_KEY`（官方市场索引私钥）。两者均与 `MYGO_UPDATER_PRIVATE_KEY` 隔离；任一缺失时工作流会明确失败，不会发布未签名官方插件包。官方插件公钥常量位于 [`internal/infrastructure/plugins/official_key.go`](../internal/infrastructure/plugins/official_key.go)。
