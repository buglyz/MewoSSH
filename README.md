<h1 align="center">
  <br>
  <a href="https://ssh.mewoo.us"><img src="./assets/mewossh_icon.png" width="112" alt="MewoSSH 图标"></a>
  <br>
  MewoSSH
  <br>
</h1>

<h4 align="center">纯 Go 原生 GPU 渲染的桌面 SSH、SFTP 与主机监控工作台。</h4>

<p align="center">
  <a href="https://github.com/znc15/MewoSSH/releases"><img src="https://img.shields.io/badge/release-v2.0.12-10b981?style=flat-square" alt="Release v2.0.12"></a>
  <a href="https://ssh.mewoo.us/#download"><img src="https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-27272a?style=flat-square" alt="Windows macOS Linux"></a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00add8?style=flat-square" alt="Go 1.27+">
  <img src="https://img.shields.io/badge/runtime-Zero%20Electron-059669?style=flat-square" alt="Zero Electron">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-2563eb?style=flat-square" alt="License GPL-3.0"></a>
</p>

<p align="center">
  <a href="https://ssh.mewoo.us">官网</a> |
  <a href="https://ssh.mewoo.us/docs">文档</a> |
  <a href="https://ssh.mewoo.us/#download">下载</a> |
  <a href="https://ssh.mewoo.us/console">云端控制台</a> |
  <a href="https://github.com/znc15/MewoSSH/releases">Releases</a> |
  <a href="CHANGELOG.md">更新日志</a>
</p>

![MewoSSH 工作台界面](./docs/images/workbench.png)

## 特性

- 原生 GPU 桌面架构：纯 Go 构建，无 Electron 与 WebView 依赖，支持 Windows（Direct3D 11）、macOS（Metal）与 Linux（GTK 3），支持原生窗口模糊、系统托盘驻留与签名在线更新。
- 终端与多窗格工作区：基于 `libghostty-vt`，支持单标签最多 4 窗格分屏、左右双会话对照、独立弹出窗口，以及命名工作区保存与目录布局恢复。
- 多跳连接与端口转发：支持 `~/.ssh/config` 导入、多级 ProxyJump、SOCKS5 / HTTP CONNECT 代理、密码 / OpenSSH / PuTTY `.ppk` / SSH Agent / TOTP 认证、断线自动退避重连与 `-L` / `-R` / `-D` 隧道管理。
- SFTP 与在线编辑：支持目录树流式传输与 `.mewopart` 校验断点续传、OSC 7 目录跟随、远端按文件名与内容搜索、在线代码 Diff 原子保存及实时日志高亮跟踪。
- 无代理主机监控：实时查看 CPU、内存、磁盘、网络趋势与历史曲线，支持进程、块设备、监听端口与在线用户排序查看。
- 凭据保险箱与零知识同步：本地 AES-256-GCM 加密保险箱（支持 Windows DPAPI 与 Argon2id 主密码）、投屏隐私遮罩、`.mwb` 加密备份迁移，支持 MewoCloud、S3 / R2 / OSS 与 WebDAV 端到端加密同步。
- 本地 MCP 集成：内置按主机授权的本地 MCP 服务与审计日志，便于 AI 编程客户端安全协同排查。

## 安装

前往 [官网下载页](https://ssh.mewoo.us/#download) 或 [GitHub Releases](https://github.com/znc15/MewoSSH/releases) 获取对应平台安装包（附带 `SHA256SUMS.txt` 校验单）：

- **Windows 10/11 x64**：运行 NSIS 安装包，或解压便携 ZIP 直接启动 `MewoSSH.exe`（同目录放置空文件 `portable.flag` 即启用 `./data` 便携模式）。
- **macOS 13+（Apple Silicon）**：推荐使用终端一键安装脚本，或下载 DMG 拖入「应用程序」：

```sh
curl -fsSL https://ssh.mewoo.us/downloads/install-macos.sh | sh
```

- **Linux x86-64（GTK 3）**：提供 DEB、RPM 安装包，以及搭配 `install.sh` 的用户级 `.tar.gz` 压缩包。

## 构建

准备 **Go 1.27.4+**，在仓库根目录直接运行或构建，详细构建与打包规范见 [工程指南](AGENTS.md) 与 [在线文档](https://ssh.mewoo.us/docs)。

Windows PowerShell：

```powershell
.\scripts\start.ps1 --local-shell
```

macOS / Linux：

```sh
CGO_ENABLED=0 go run -tags=mygo_nowebview ./cmd/mewossh --local-shell
```

## 技术栈

- [Go](https://go.dev/) + [MyGo](https://github.com/egoist/mygo) + [libghostty-vt](https://ghostty.org/)
- [golang.org/x/crypto/ssh](https://pkg.go.dev/golang.org/x/crypto/ssh) + [pkg/sftp](https://github.com/pkg/sftp) + SQLite
- [MewoCloud](https://github.com/znc15/MewoCloud)（零知识端到端加密同步服务端与 Web 控制台）

## 贡献

欢迎提交 Issue 或 Pull Request，参与开发前请先阅读 [贡献指南](CONTRIBUTING.md) 与 [工程指南](AGENTS.md)。

## 安全

如发现安全漏洞，请勿在公开渠道披露，请按 [安全策略](SECURITY.md) 通过 GitHub 私有安全公告上报。

## 感谢

感谢以下社区、开源项目与字体作者的支持和贡献：

- 感谢 [LINUX DO](https://linux.do) 社区的支持、交流与反馈。
- 感谢 [MyGo](https://github.com/egoist/mygo) 与 [Ghostty](https://ghostty.org/)（`libghostty-vt`）提供原生 GPU 渲染、终端引擎与跨平台桌面打包能力。
- 感谢 [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) 与 [pkg/sftp](https://github.com/pkg/sftp) 提供底层 SSH 与 SFTP 协议实现。
- 感谢 [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono)、[Nerd Fonts](https://github.com/ryanoasis/nerd-fonts) 与 HarmonyOS Sans 提供终端与界面字体。

## 许可证

[GPL-3.0](LICENSE)
