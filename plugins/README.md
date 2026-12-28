# mterm 官方示例插件

本目录包含随 mterm 发行但**不静态链接进主程序**的官方示例插件。每个目录都是独立的 Go module 和独立进程，只通过公开的 [`pkg/pluginapi/v1`](../pkg/pluginapi/v1) 协议与宿主通信。

| 插件 | 模块 | 运行形态 | 权限 |
|---|---|---|---|
| Kubernetes | [`k8s/`](k8s/) | 独立进程、声明式会话 dock、当前 SSH 会话经远端 `kubectl` 只读查询；本地 Shell 使用显式 kubeconfig | `files:selected-read`、`network`、`session:context`、`session:k8s-read` |
| System Monitor | [`system-monitor/`](system-monitor/) | 独立进程、声明式会话 dock、当前 SSH 会话经宿主固定只读探针采集；本地 Shell 使用本机采集器 | `session:context`、`session:system-read`、`system:read` |

## 构建与测试

```sh
(cd plugins/system-monitor && go test ./...)
(cd plugins/k8s && go test ./...)

for module in plugins/system-monitor plugins/k8s; do
  (cd "$module" && CGO_ENABLED=0 go build ./...)
done
```

发布前由 `cmd/mterm-plugin-pack` 交叉编译六个目标平台并生成独立签名包：

```sh
# 私钥从 GitHub Actions secrets 或本机受保护文件提供，绝不写入仓库。
MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY="$(cat "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key")" \
MTERM_OFFICIAL_MARKET_PRIVATE_KEY="$(cat "$HOME/.config/mygo/plugin-keys/mterm-official-market.key")" \
sh scripts/build-official-plugins.sh all dist/official-plugins resources \
  https://github.com/xuthus5/mterm/releases/download/v0.0.2
```

脚本生成：

- `dist/official-plugins/packages/<target>/*.mterm-plugin`：当前平台的签名插件包；
- `resources/<target>/plugins/official/<target>/*.mterm-plugin`：由 MyGo 打入对应平台应用资源的包；
- `dist/official-plugins/plugin-assets/`：仓库 Release 上传用的包、`plugin-k8s-index.json`、`plugin-system-monitor-index.json` 与 `plugin-market-index.json`；
- `dist/official-plugins/official-plugins.json`：构建摘要（不含私钥）。

官方插件发布者公钥内置在 `internal/infrastructure/plugins/official_key.go`，官方市场索引密钥与插件包签名密钥彼此独立，也独立于 `mygo.json` 中的主程序更新公钥。GitHub Actions 需要配置 `MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY` 与 `MTERM_OFFICIAL_MARKET_PRIVATE_KEY` 两个 secret。

完整开发约定见 [`docs/plugin-development.md`](../docs/plugin-development.md)。
