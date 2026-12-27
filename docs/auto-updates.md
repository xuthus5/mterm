# MyGo 自动更新

mterm 使用 MyGo 官方 updater 插件和签名更新源。应用默认每日在后台检查最新稳定版本，并可通过原生菜单或设置页手动检查。

## 更新配置

`mygo.json` 的 `updates` 固定三项发布约定：

- `publicKey`：应用内置的 Ed25519 更新公钥；只能安装由对应私钥签名的归档和增量包。
- `github`：发布仓库 `xuthus5/mterm`，稳定版使用 `v*` 标签。
- `tagPrefix`：保持默认 `v`，与 `.github/workflows/release.yml` 的稳定版标签一致。

私钥不能提交到仓库。本地密钥由以下命令创建，默认位于仓库外的 MyGo 配置目录：

```sh
go tool mygo keygen
```

GitHub Actions 必须配置仓库 Secret `MYGO_UPDATER_PRIVATE_KEY`，值为 `mygo-update.key` 的完整内容。丢失私钥会使已安装应用无法接受后续更新；泄露私钥则允许他人发布可被现有应用接受的更新，因此私钥应保存在密码管理器和 GitHub Secrets 中。

使用 GitHub CLI 时可一次性写入已有密钥：

```sh
gh secret set MYGO_UPDATER_PRIVATE_KEY < "$HOME/.config/mygo/update-keys/mygo-update.key"
```

## 应用入口

- 应用启动时调用 `mygo.Use(updater.New(updater.Options{Language: "zh-Hans"}))`，启用后台检查和原生更新窗口。
- macOS 在应用菜单的“关于”之后提供“检查更新…”。
- 所有平台在“设置 → 通用 → 软件更新”提供“检查更新…”按钮。
- 无法自更新的构建（开发构建、包管理器安装在只读目录的应用）会在插件窗口中明确提示，不会执行覆盖安装。

## 发布产物

正式标签 `v*` 的 `.github/workflows/release.yml` 会使用 `MYGO_UPDATER_PRIVATE_KEY` 构建并签名，每个平台除安装包外还必须上传：

- `mterm-<version>-<target>.tar.gz`：MyGo 自更新归档。
- `update-<target>.json`：该平台的版本、大小、签名与增量包信息。
- 可用的 `.delta` 文件：从已发布旧版本升级的小体积增量包。
- `install.sh` 或 `install.ps1`：对应平台的安装脚本。

`mygo build` 会从已发布版本读取历史清单并生成最多 3 个旧版本的增量包。发布工作流在私钥缺失、更新清单缺失或签名不匹配时直接失败，避免发布无法自更新的正式版本。

## 发布通道

- 稳定版使用 `v<version>` 标签，发布后成为 GitHub 最新版本，也是 updater 默认检查的 feed。
- nightly 继续使用滚动 `nightly` 标签和 prerelease 约定，不冒充稳定版 feed；nightly 安装可以直接接收后续更高的稳定版。nightly 之间的滚动升级不通过 MyGo 的稳定版 feed 完成。

