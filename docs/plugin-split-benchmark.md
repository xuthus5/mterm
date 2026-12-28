# mterm 官方后端外置基准报告

日期：`2026-12-28`  
环境：Linux `7.3.11-300.fc45.x86_64`、`amd64`、Go `1.27.5`、MyGo `v1.0.0-beta.16`、CPU `12th Gen Intel(R) Core(TM) i7-12700H`。  
对应需求：[`PLUG-EXT-004`](ears-plugin-system.md)

## 1. 结论

本轮保留两个官方后端外置方案：

- **Kubernetes 只读运维**：`io.github.xuthus5.mterm.plugins.k8s`，独立二进制 `mterm-plugin-k8s`。
- **系统资源**：`io.github.xuthus5.mterm.plugins.system-monitor`，独立二进制 `mterm-plugin-system-monitor`。

拆分后主程序可执行文件从 **57.69 MiB** 降到 **32.73 MiB**（`-24.96 MiB`，`-43.3%`），不含内置插件资源的主程序安装包从 **20.58 MiB** 降到 **13.28 MiB**（`-7.30 MiB`，`-35.5%`）；启动 RSS 中位数从 **233.1 MiB** 降到 **215.4 MiB**（`-17.7 MiB`，`-7.6%`）。RPC 往返成本在几十微秒以内，对运维/监控低频面板可接受。

需要如实记录一个分发层权衡：当按 `PLUG-EXT-006` 把所有官方插件包同时嵌入应用资源时，总归档体积比“全部静态链接”版本多约 **3.52 MiB**。原因是插件包本身是已压缩的签名 ZIP，外层安装包再次压缩无法获得收益，且每个子进程包含独立 Go runtime。主程序本体和核心安装包的收益仍为正；官方插件可按平台独立更新、回退和按需启用，因此保留外置方案。系统资源与 Kubernetes 插件均 `activation=lazy`，未打开面板时不会加载对应进程内存。

`AssistantModelPort` 和 MCP Server worker 本轮未拆出：它们主要依赖标准库，拆分后收益会被独立 Go runtime、嵌入 ZIP 不可二次压缩和逐 token/请求 IPC 延迟抵消，未测出正收益，继续保留在核心。

## 2. 主程序与安装包体积

### 2.1 对照方法

“全部链接”列不是仓库正式构建：在 `/tmp` 临时副本中把 `plugins/k8s/internal` 与 `plugins/system-monitor/internal` 的实现复制进主模块，用 `init()` 保留 `HandleUI`/采集器符号并链接进 `cmd/mterm`，再用同一 `go tool mygo build -platform linux/amd64 -version 0.0.1 -o dist` 构建；“核心拆分”列是正式仓库不嵌入官方插件包资源的同命令构建；“拆分并内置官方包”列是正式仓库执行 `scripts/build-official-plugins.sh all` 后的发行布局。“全部链接”为拆分阶段的临时对照实测；其余两列为最终收尾构建实测（收尾安全加固使主程序约增加 0.1 MiB），所有数字均为字节实测值；安装包内含构建元数据时间戳，后续重建可能有数百字节波动。

| 项目 | 全部链接（临时对照） | 核心拆分（正式主程序） | 拆分并内置官方包 |
|---|---:|---:|---:|
| `mterm` 可执行文件 | 60,489,991 B（57.69 MiB） | 34,320,647 B（32.73 MiB） | 34,320,647 B（32.73 MiB） |
| `.tar.gz` | 21,579,152 B（20.58 MiB） | 13,929,095 B（13.28 MiB） | 25,265,510 B（24.10 MiB） |
| `.deb` | 21,588,404 B（20.59 MiB） | 13,937,812 B（13.29 MiB） | 25,274,388 B（24.10 MiB） |
| `.rpm` | 21,589,540 B（20.59 MiB） | 13,940,087 B（13.29 MiB） | 25,276,779 B（24.11 MiB） |

Linux `amd64` 官方插件包：

| 插件包 | 大小 |
|---|---:|
| `mterm-plugin-k8s-0.1.0-linux-amd64.mterm-plugin` | 9,764,593 B（9.31 MiB） |
| `mterm-plugin-system-monitor-0.1.0-linux-amd64.mterm-plugin` | 1,615,362 B（1.54 MiB） |
| 两个签名包合计 | 11,379,955 B（10.85 MiB） |

说明：核心拆分主程序安装包与全部链接对照相比减少 **7.30 MiB**；若把两个官方包一并放进应用资源，总发行归档比全部链接对照增加 **3.52 MiB**，主要来自两个独立 Go runtime 和已压缩 ZIP 的不可再压缩性。主程序可执行文件与核心安装包的正收益成立，且插件可独立更新，故保留拆分。

第 2–4 节的体积、启动内存与 RPC 数据为 `0.1.0` 阶段基准快照。`0.2.0` 保留外置拆分，并增加当前 SSH 会话远端只读能力与双工宿主通信；Linux `amd64` 两个签名包实测为 `mterm-plugin-k8s-0.2.0-linux-amd64.mterm-plugin` 9,807,578 B（9.35 MiB）、`mterm-plugin-system-monitor-0.2.0-linux-amd64.mterm-plugin` 1,632,019 B（1.56 MiB），合计 11,439,597 B（10.91 MiB）。

## 3. 启动内存

使用 GTK4 Broadway 无头显示服务 `gtk4-broadwayd` 启动真实 `mterm`，设置 `GDK_BACKEND=broadway` 与 `MTERM_CAPTURE` 走完整启动/首帧流程，每 150 ms 读取 `/proc/<pid>/status` 的 `VmRSS` 峰值，运行 3 次取中位数。测试包含 GTK/MyGo 窗口、数据库初始化和空会话首屏，不包含打开插件面板。

| 构建 | 三次峰值 RSS（KiB） | 中位数 |
|---|---|---:|
| 核心拆分 | 219,256 / 220,584 / 225,308 | 220,584 KiB（215.4 MiB） |
| 全部链接对照 | 237,300 / 238,660 / 239,212 | 238,660 KiB（233.1 MiB） |

拆分后主窗口启动 RSS 中位数降低 **18,076 KiB（-7.6%）**。

官方插件按需启动后的空闲进程 RSS（初始化握手后等待 500 ms）：

| 插件 | `plugin.initialize` 耗时 | 空闲进程 RSS |
|---|---:|---:|
| Kubernetes | 5.83 ms | 20,008 KiB（19.5 MiB） |
| System Monitor | 4.38 ms | 4,616 KiB（4.5 MiB） |

两个插件均使用 `activation=lazy`。只有用户打开对应工具坞后才会启动并计入 RSS；关闭/停用会取消请求、终止进程树并释放内存。若两个面板同时打开，额外内存约 24.0 MiB，高于静态链接版本约 17.7 MiB 的启动增量；但这部分内存仅在按需打开面板时产生，常态启动与未打开插件的会话不会承担它。

## 4. RPC 成本

在真实子进程与宿主监督器之间测量 `plugin.health` 往返：

| 测量 | 结果 |
|---|---|
| Go 基准 `BenchmarkPluginRPCHealth`（fake plugin，300 次） | 34,936 ns/op（0.035 ms），2,721 B/op，57 allocs/op |
| Kubernetes 官方进程（Python 管道驱动，200 次平均） | 9.7 µs/次 |
| System Monitor 官方进程（Python 管道驱动，200 次平均） | 8.1 µs/次 |

RPC 成本远低于 Kubernetes API 网络请求或 1 秒系统采样周期。更新/面板大结果使用分页或声明式树限制，不传输无界终端缓冲区。

## 5. 复现命令

```sh
# 1) 构建六端签名官方插件与索引（密钥从环境变量提供）
MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY="$(cat "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key")" \
MTERM_OFFICIAL_MARKET_PRIVATE_KEY="$(cat "$HOME/.config/mygo/plugin-keys/mterm-official-market.key")" \
sh scripts/build-official-plugins.sh all dist/official-plugins resources \
  https://github.com/xuthus5/mterm/releases/download/v0.0.1

# 2) 构建主程序与安装包
go tool mygo build -platform linux/amd64 -version 0.0.1 -o dist

# 3) RPC 基准
go test ./internal/infrastructure/plugins -run '^$' \
  -bench BenchmarkPluginRPCHealth -benchtime=300x -benchmem
```

启动内存在具备 GTK4 Broadway 的 Linux 环境使用 `gtk4-broadwayd`、`GDK_BACKEND=broadway`、`BROADWAY_DISPLAY=:<n>` 与 `MTERM_CAPTURE` 采集；临时“全部链接”对照仅在 `/tmp` 副本中生成，不修改仓库 `go.mod` 或交付二进制。
