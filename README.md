# mterm

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8.svg)](https://go.dev/)
[![Platform](https://img.shields.io/badge/platform-Linux%20%7C%20Windows%20%7C%20macOS-blue.svg)](#平台支持)
[![CI](https://github.com/xuthus5/mterm/actions/workflows/ci.yml/badge.svg)](https://github.com/xuthus5/mterm/actions/workflows/ci.yml)

mterm 是一个基于 [MyGo](https://github.com/egoist/mygo) 的原生跨平台 SSH 工作区，面向日常运维与开发场景，提供会话管理、终端、SFTP 文件传输、端口转发、本地 Shell、宏与命令历史，以及内置 MCP Server 和 AI 会话助手。

项目使用 Go 编写，界面由 MyGo 原生渲染，不依赖 WebView 或 Electron；所有桌面端构建均不依赖 cgo。

> 当前版本为 `0.0.2`，仍在持续迭代。欢迎通过 [Issues](https://github.com/xuthus5/mterm/issues) 反馈问题和建议。

## 功能特性

- **原生桌面体验**：MyGo 原生 UI，无 WebView；支持 Linux、Windows、macOS 的 `amd64` 与 `arm64`。
- **系统托盘**：可在“设置 → 通用 → 应用行为”选择关闭主窗口时直接退出或最小化到托盘；托盘菜单可恢复主窗口或退出应用。
- **SSH 会话管理**：主机、分组、密钥与凭据管理；支持 Agent、密码、私钥和 keyboard-interactive 认证。
- **连接可靠性**：ProxyJump、Agent Forwarding、Keepalive、自动重连、主机密钥严格校验与已信任主机管理。
- **终端能力**：多标签与分屏、终端搜索、选择即复制、右键行为、OSC 52 策略、本地 Shell 标签；本地终端会自动探测系统可用 shell（bash/zsh/fish、PowerShell/cmd/Git Bash 等），也可手动填写可执行文件路径。
- **SFTP 文件传输**：文件浏览与管理、上传/下载队列、断点续传、重试、无进度超时、并发与内存预算限制。
- **SSH 隧道**：本地转发、远程转发与 SOCKS5 代理，支持保存配置、状态查看和非回环监听确认。
- **效率工具**：宏与快捷键、命令历史检索、范围限定的敏感信息过滤。
- **MCP Server**：内嵌 Streamable HTTP MCP 服务（默认仅回环地址），支持 Bearer/匿名认证、只读/审批/YOLO 策略、全局审批、硬安全边界和脱敏审计。
- **stdio bridge**：`mterm-mcp` 通过受保护本地 IPC 连接运行中的 mterm，不直接访问数据库或 SSH。
- **内置 AI 会话助手**：支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages、Gemini 四类协议，均支持流式与非流式响应；支持多提供商与工具调用。
- **运行时插件系统**：顶部“插件中心”提供签名市场、离线安装、启停、权限确认、配置、日志、更新与回滚；插件以独立进程和版本化 JSON-RPC 运行，不链接主程序。官方 Kubernetes 只读运维与系统资源插件作为独立签名包随发行版提供，默认禁用；在 SSH 会话中读取当前远端主机的 Kubernetes 与系统指标，在本地 Shell 会话中才使用本机 kubeconfig 或本机采集器。
- **签名自动更新**：集成 MyGo updater 插件，默认每日后台检查稳定版本；安装包、更新清单和增量包均带 Ed25519 签名，并提供原生更新窗口与手动检查入口。
- **本地优先存储**：唯一结构化存储为 bbolt 数据库 `mterm.db`，不读取或迁移旧 JSON 配置。

## 平台支持

| 平台 | 架构 | 构建方式 |
|---|---|---|
| Linux | `amd64` / `arm64` | `go tool mygo build -platform linux/<arch> -o dist` |
| Windows | `amd64` / `arm64` | `go tool mygo build -platform windows/<arch> -o dist` |
| macOS | `amd64` / `arm64` | `go tool mygo build -platform darwin/<arch> -o dist` |

Windows 安装包（NSIS）与 macOS `.app` / DMG 需要在对应原生 runner 上生成；本地交叉编译仅验证 Go 构建。

## 快速开始

### 获取发行版

从 [GitHub Releases](https://github.com/xuthus5/mterm/releases) 下载对应平台的安装包或压缩包。

### 从源码构建

前置条件：

- Go `1.27.5` 或更高版本（以 `go.mod` 为准）
- 无需安装 Node.js、WebView 或 C 编译器
- MyGo 构建工具已通过 `go.mod` 的 `tool` 指令提供

```sh
git clone https://github.com/xuthus5/mterm.git
cd mterm
go mod download

# 开发运行（热重载）
go tool mygo dev

# 构建当前平台发行产物
go tool mygo build -platform linux/amd64 -o dist
```

构建输出位于 `dist/`。Linux 产物包含可执行文件、桌面文件、图标以及 `.deb` / `.rpm` / `.tar.gz` 包。

### 验证构建

```sh
go test ./... -count=1
go test -race ./... -count=1
go vet ./...
go build ./...
sh scripts/check-architecture.sh
```

完整本地门禁可运行：

```sh
sh scripts/ci-local.sh
```

## 使用指南

### 会话与终端

首次启动后，在侧栏新建主机并保存，即可连接 SSH。支持分组、标签、环境/项目备注、ProxyJump 和密钥选择；已连接会话可在右侧工具坞中使用文件管理、隧道和 AI 助手。

### SFTP 文件传输

会话工具坞的“文件管理”提供远端目录浏览、上传、下载和常用文件操作。传输队列支持断点续传、重试、无进度超时，以及并发数、全局请求数和内存预算限制。

### SSH 隧道

可在会话工具坞创建本地转发、远程转发或 SOCKS5 代理。保存的配置按主机存储，非 loopback 监听会要求显式确认，运行状态仅保存在内存中。

### 本地 Shell

顶部工具栏可打开本地 Shell 标签，用于本机命令操作；本地 Shell 与 SSH 会话共享标签、分屏和终端设置。

### MCP 服务

在“设置 → MCP”中启用 MCP 服务：

- 默认关闭，默认监听 `127.0.0.1:8765`，仅允许回环地址。
- 默认 Bearer Token 认证；匿名模式仅限回环地址并要求显式确认。
- 安全策略支持“只读”“审批”“YOLO”；YOLO 必须显式确认且硬安全边界始终生效。
- 可复制当前 MCP 客户端配置；Token 仅保存在本地 bbolt `credentials` bucket。
- 可使用 `go build ./cmd/mterm-mcp` 构建 stdio bridge，通过本地 IPC 连接运行中的 mterm。

### 内置 AI 会话助手

在“设置 → AI 助手”中：

- 启用内置助手并添加一个或多个模型提供商。
- 支持 `openai-chat`、`openai-responses`、`anthropic`、`gemini` 四类协议，分别配置 Base URL、模型、流式开关、超时、输出上限和工具轮数。
- API Key 直接写入 bbolt `credentials` bucket，不写入设置 JSON，也不使用系统钥匙串。
- 在会话工具坞中切换当前提供商；运行中的回合使用开始时捕获的提供商，切换在下一条消息生效。
- AI 回复按 GitHub 风格 Markdown 实时渲染，标题、列表、表格、链接和代码块直接呈现；每条完整回复右上角提供复制按钮，复制内容始终是渲染前的 Markdown 原文。
- 应用字体在“设置 → 通用 → 应用字体”中独立配置，作用于应用界面、弹窗和 AI 工具坞；终端字体在“设置 → 终端 → 终端字体”中单独配置，二者互不影响。
- 终端选区、日志缓冲区与命令历史默认不会发送给模型，必须由用户显式采集或引用。
- 所有模型工具调用统一经过 MCP 的策略、审批、硬安全边界与审计。

## 数据与安全

- 结构化数据保存在平台用户数据目录下的 `mterm.db`（bbolt，目录 `0700`、文件 `0600`），设置按 `ui`、`terminal`、`connection`、`security`、`transfer`、`shortcuts`、`mcp`、`ai-assistant` 分组保存。
- 主机密码/私钥口令当前按过渡方案保存在独立 `credentials` bucket；MCP Token 与模型 API Key 同样直接保存在该 bucket，不进入普通设置 JSON。
- 主机密钥采用严格校验策略：交互式会话遇到未知或变化的主机密钥时会弹框展示主机与旧/新指纹，必须显式确认后才会写入 known_hosts；MCP/AI 工具调用始终保持严格校验，不会弹框或自动信任。
- MCP Token、模型 API Key、密码和私钥内容不会返回给模型或 MCP 工具，也不会写入审计正文。
- 应用不包含遥测或自动上报；MCP 服务默认关闭且只监听回环地址。
- 当前版本不提供资产导出、配置备份/恢复或旧 JSON 迁移；OpenSSH config 与 CSV 会话导入仍然可用，且只写入 bbolt。

## 项目结构

```text
cmd/
  mterm/           桌面应用 composition root
  mterm-mcp/       MCP stdio bridge
internal/
  domain/          纯领域模型与规则（无 UI/存储/SSH 依赖）
  application/     用例服务与端口定义
  infrastructure/  bbolt、SSH/SFTP、隧道、本地 Shell、模型协议适配器
  presentation/    MyGo 原生 UI、MCP 协议适配器、i18n
docs/              设计文档、EARS 清单、存储说明与回归矩阵
scripts/           本地门禁与 CI 脚本
third_party/mygo/  MyGo 框架源码（仅通过 go.mod replace 引入）
```

分层依赖方向固定为 `presentation -> application -> domain`，`infrastructure` 实现 `application/domain` 端口，`cmd/mterm` 是唯一 composition root；`sh scripts/check-architecture.sh` 会强制检查边界。

## 文档

| 文档 | 说明 |
|---|---|
| [`docs/ai-mcp-design.md`](docs/ai-mcp-design.md) | MCP Server、安全策略、审批、审计与 AI 助手设计 |
| [`docs/plugin-system-design.md`](docs/plugin-system-design.md) | 运行时插件、插件中心、会话入口、权限与更新系统设计 |
| [`docs/ears-plugin-system.md`](docs/ears-plugin-system.md) | 插件系统 EARS 任务清单与阶段门禁 |
| [`docs/plugin-official-k8s-design.md`](docs/plugin-official-k8s-design.md) | 官方 Kubernetes 只读运维插件设计 |
| [`docs/plugin-official-system-monitor-design.md`](docs/plugin-official-system-monitor-design.md) | 官方系统资源查看插件设计（当前 SSH 会话远端只读 + 本地 Shell 本机采集） |
| [`docs/plugin-development.md`](docs/plugin-development.md) | 运行时插件 Manifest、权限、RPC、UI、更新与签名开发指南 |
| [`docs/auto-updates.md`](docs/auto-updates.md) | MyGo 签名自动更新、运行入口与发布流程 |
| [`docs/ears-ai-mcp.md`](docs/ears-ai-mcp.md) | AI / MCP / 会话助手 EARS 任务清单与验证证据 |
| [`docs/theme-system-design.md`](docs/theme-system-design.md) | 应用框架主题与终端主题系统设计方案 |
| [`docs/ears-theme-system.md`](docs/ears-theme-system.md) | 应用框架主题与终端主题 EARS 任务清单与验证证据 |
| [`docs/storage-bbolt.md`](docs/storage-bbolt.md) | bbolt schema、bucket、迁移与凭据存储说明 |
| [`docs/regression-matrix.md`](docs/regression-matrix.md) | 回归检查矩阵与验证命令 |
| [`docs/ears-storage-refactor.md`](docs/ears-storage-refactor.md) | 分层与 bbolt 存储重构记录 |
| [`AGENTS.md`](AGENTS.md) | 工程约束与开发检查清单 |

## 贡献

欢迎提交 Issue 和 Pull Request。提交前请确保：

- 遵循分层与存储约束，不绕过 `application` 端口直接访问 bbolt、SSH 或 UI 状态。
- 列表使用 `internal/presentation/components/list.go` 的统一 helper，并补充不重叠回归测试。
- 所有可见中文文案集中到 `internal/presentation/i18n/text.go`，不在生产 UI 文件中直接写中文。
- 新增功能补充自动化测试，并通过 `sh scripts/ci-local.sh` 以及六平台 `CGO_ENABLED=0 go build ./...`。

## 许可证

本项目采用 [MIT License](LICENSE) 开源。

## 致谢

感谢 [MyGo](https://github.com/egoist/mygo)、[bbolt](https://github.com/etcd-io/bbolt)、[golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto)、[pkg/sftp](https://github.com/pkg/sftp) 以及 [Model Context Protocol Go SDK](https://github.com/modelcontextprotocol/go-sdk) 等开源项目。
