# MewoSSH

一款基于 [`egoist/mygo`](https://github.com/egoist/mygo) 构建的纯 Go（`CGO_ENABLED=0`）原生 GPU 桌面端 **SSH + SFTP 远程运维工作台**。采用 Direct3D 11 / Metal 渲染；界面默认使用 **HarmonyOS Sans**。按 `Ctrl+,` 打开设置，可选择跟随系统、深色或浅色，预览工作台配色并自定义强调色。终端可跟随工作台，或为深浅模式分别选色；修改即时生效并自动保存。

---

## 核心特性

- **原生 GPU 终端与多维分屏**
  - 内置 `libghostty-vt` 高性能终端引擎，支持本机 Shell（Windows PowerShell / POSIX）与远端 SSH 会话无缝切换。
  - 终端内置 [JetBrainsMono Nerd Font Mono（Nerd Fonts v3.5.1）](assets/fonts/licenses/JetBrainsMono-NerdFont-upstream.md)，中文回退 HarmonyOS Sans；字体随应用分发，可离线使用。
  - 单标签页支持最多 4 窗格水平 / 垂直二叉分屏与单窗格最大化缩放（`Ctrl+Shift+Enter`）。
  - 支持 `Ctrl+V` 剪贴板文件 / PNG 截图自动 SFTP 上传并回填 POSIX 转义路径、多行高危粘贴确认预览、OSC 52 剪贴板授权拦截与 `Ctrl+Click` 终端路径直开编辑器。
  - `Ctrl+Shift+N` 把当前会话移到独立原生 GPU 窗口；关闭这个弹出窗口时，会话合并回主工作台。
  - 对同一台主机，列表行末的「新窗口」或右键「新建连接窗口」可开启一条独立 SSH 连接。每个新窗口可单独关闭或通过「合并回主窗口」保留会话。

- **连接管理、跳板链与多方式认证**
  - 支持 3 层文件夹树、分组、标签筛选、置顶收藏、快捷命令行直连（`user@host -p 2222 -J bastion`）以及 `~/.ssh/config` 幂等导入。
  - 支持多级 `ProxyJump` 跳板穿透、前置 SOCKS5 / HTTP CONNECT 出站代理。
  - 完整认证支持：OpenSSH / PEM 私钥、加密 PuTTY `.ppk` (v2/v3)、Ed25519 / ECDSA / RSA 密钥生成、Windows OpenSSH Named Pipe / Unix SSH Agent、TOTP 跨窗防过期自动填充，以及严格 TOFU / MITM 主机指纹校验。

- **SFTP 双向工作台与内置代码编辑器**
  - 终端与 SFTP 同步跟随（OSC 7 目录自动联动）、支持右侧分栏 / 底部停靠与双栏本地-远端对照视图。
  - 在本机或远端文件栏新建目录；单击选中文件或目录，双击进入目录或打开受支持的文本文件。
  - 支持文件夹递归上传 / 下载（32 层限深与符号链接防环）、`.mewopart` 断点续传、暂停 / 继续 / 取消 / 重试以及同名冲突策略裁决。
  - 集成内置代码编辑器与 Diff 对比视图（`Ctrl+S` 直接回写远端并校验并发修改冲突）。

- **会话实时性能占用与服务器信息详情**
  - 会话左下角内置可切换「性能占用」卡片（**核心** CPU/内存 · **存储** 磁盘/交换 · **网络** 实时速率/负载），同时支持远端 SSH 无代理采样与本机纯 Go 实时采集。
  - 会话侧栏提供「服务器信息」，收起侧栏或使用窄窗时可从会话标题栏打开。概览显示主机名、发行版、内核、CPU 型号与架构、逻辑处理器数和设备型号；可查看挂载与网络流量、刷新或复制摘要。

- **凭据保险箱、拖拽导入密钥与安全机制**
  - 信封加密保险箱（AES-256-GCM + Windows DPAPI 系统静默保护或 Argon2id 主密码保护），支持闲置自动锁定与输错指数退避冷却。
  - 密钥管理主视图与导入弹窗均支持**直接拖拽私钥文件导入**（悬停高亮、格式校验、加密密钥自动唤起口令解锁）。
  - 从「密钥与凭据」侧栏切换或新建分组，组名旁显示密钥数。删除分组后，密钥归入「未分组」，已有主机引用照常使用。
  - 可隐藏工作台显示的主机地址和用户名；用 `.mwb` 加密备份和恢复主机、密钥、凭据、代理、转发、指纹等连接资料。

- **端口转发与系统托盘保活**
  - 统一管理 `-L` 本地转发、`-R` 远端暴露与 `-D` 动态 SOCKS5 代理，展示实时连接数与吞吐速率。
  - 可编辑、启停已保存的规则，并使用端口 `0` 让系统分配空闲端口。规则启动后会显示实际监听地址和端口。
  - 存在活跃隧道时关闭窗口可自动最小化至系统托盘保活，并通过托盘菜单快捷直连收藏主机。

---

## 技术栈

| 层级 | 技术选型 |
| :--- | :--- |
| 应用与 GPU UI 框架 | `github.com/egoist/mygo` (`v0.11.1`, Direct3D 11 / Metal) |
| 终端与编辑器 | `mygo/plugins/terminal` (`libghostty-vt`) · `mygo/ui/editor` |
| SSH / SFTP 协议 | `golang.org/x/crypto/ssh` · `github.com/pkg/sftp` |
| 本地存储与加密 | `mygo/plugins/sqlite` (Schema v3) · AES-256-GCM · Argon2id · Windows DPAPI |
| 字体与视觉体系 | 内嵌 `HarmonyOS Sans SC` (`Regular`/`Medium`/`Bold`) · 统一 GPU 动效规范 |

---

## 快速开始

### 环境要求

- 从源码启动：Go `1.27.4+` 和 PowerShell，首次启动需要下载 Go 模块和原生运行库。安装包已包含运行库。
- Windows 10/11（Direct3D 11）或 macOS 13+（Metal）

### 从源码启动（Windows PowerShell）

```powershell
.\scripts\start.ps1
```

命令会下载依赖并打开工作台。每次启动都从工作台开始；要直接打开本机终端，传入 `--local-shell`。首次试用开发构建时，可同时传入独立资料目录：

```powershell
.\scripts\start.ps1 --data-dir "$env:TEMP\MewoSSH-dev" --local-shell
```

### 检查与打包

```powershell
$env:CGO_ENABLED="0"
go vet ./...
go test ./...
```

在其他 Windows 机器上安装时，使用 MyGo 打包，让安装器一并携带终端和数据库运行库：

```powershell
$env:CGO_ENABLED="0"
$previousGoFlags = $env:GOFLAGS
try {
  $env:GOFLAGS="-tags=mygo_nowebview"
  go run github.com/egoist/mygo/cmd/mygo@v0.11.1 build -platform windows/amd64 -o "bin\release"
} finally {
  $env:GOFLAGS = $previousGoFlags
}
```

安装器与可直接运行的目录版都位于 `bin/release/windows-amd64/`。复制目录版时，请一起保留配套 DLL 和资源。

「设置 → 关于 → 检查更新」读取打包时配置的 MyGo 签名更新源。未配置更新源的本地预览版会明确显示在线更新未启用。

### AI 助手与本地 MCP

在「设置 → AI 助手」保存模型配置后，按 `Ctrl+Shift+A` 打开副驾，或在会话中按 `Ctrl+I` 生成单条命令。可选择附带脱敏后的终端、编辑器和报错上下文。配置页面只显示密钥的保存状态；API Key 由凭据保险箱加密保存。命令卡可以填入命令栏或执行；高危命令需要先核对命令与目标会话，再点击执行。

同一个可执行文件也可以直接读取会话和审计日志：

```powershell
.\bin\mewossh.exe cli sessions --json | Out-String
.\bin\mewossh.exe cli audit --limit 20 | Out-String
```

接入 MCP 客户端时，在主机的「高级」页勾选「允许 MCP 访问此会话」，再到「设置 → MCP 与审计」开启所需权限并复制客户端配置。配置使用 `mcp serve` 通过 stdio 通信，沿用当前资料目录和 SSH 指纹信任记录。有主密码保护的资料目录通过 `MEWOSSH_VAULT_PASSWORD` 解锁。审计日志保存在资料目录的 `mcp-audit.jsonl`，可在同一页刷新并校验。

### 云端同步与差异合并

在「设置 → 数据与同步」登录 MewoCloud，或配置 S3 / WebDAV，再点「立即同步」。本地新增、修改或删除会随同步生成加密快照；仅拉取云端更新或本地无变更时沿用现有快照。版本和云端更新时间显示在同步按钮旁。

有待合并差异时，可按字段对照本地与云端，逐项选择或对整批使用同一版本。采用云端版本前会在本机保存保护快照，在「历史快照」内选择「回滚」即可恢复。云端可用时，批量合并还会保存云端副本。可跨设备同步终端字号、最小对比度和光标设置；本机路径、主题文件与隐私设置留在当前设备。

### 可选启动参数与便携模式

- `--data-dir <path>`：自定义数据库与设备密钥存放目录。
- `--local-shell`：启动时自动打开一个本机终端标签页。
- **便携模式**：在 `mewossh.exe` 同级目录放置一个空文件 `portable.flag`，数据将自动保存至 `./data`。
- **独立 UI 组件预览画廊**：
  ```powershell
  $env:CGO_ENABLED="0"
  go build -ldflags="-H=windowsgui" -o "bin\mewossh-gallery.exe" ./cmd/ui-gallery
  .\bin\mewossh-gallery.exe
  ```

---

## 常用快捷键

| 快捷键 | 功能 |
| :--- | :--- |
| `Ctrl+K` | 打开全局命令面板（`@` 主机、`:` 转发、`>` 指令） |
| `Ctrl+Shift+A` | 打开 / 收起 AI 运维副驾 |
| `Ctrl+I` | 打开 / 收起当前会话的 AI 行内命令 |
| `Ctrl+N` | 新建远程主机 |
| `Ctrl+T` | 新建本机终端标签页 |
| `Ctrl+B` | 折叠 / 展开左侧导航栏 |
| `Ctrl+,` | 打开偏好设置 |
| `Ctrl+鼠标滚轮` | 在终端中调整字号，新终端和下次启动沿用 |
| `Ctrl+Shift+D` / `Ctrl+Shift+E` | 当前终端水平 / 垂直分屏 |
| `Ctrl+Shift+Enter` | 放大 / 还原当前焦点分屏 |
| `Ctrl+Shift+N` | 将当前会话弹出为独立窗口 |
| `Ctrl+S` | 在内置代码编辑器中保存文件至远端 / 本机 |

## 已知限制

- 应用直接使用原生 SSH 和 SFTP。窄窗支持 390 DIP 起的单区布局；此版本提供桌面客户端，浏览器、Android 和 iOS 安装包留在产品规划之外。
- 远端编辑限 UTF-8 文本、单文件最多 10 MiB。服务端缺少原子替换扩展时，仍能上传新文件；覆盖原文件会失败并保留原件，可另存或先下载备份。
- `.mwb` 覆盖连接资料；界面偏好和会话快照仍保存在本机数据库。
- 隐私脱敏作用于工作台的连接信息；终端原样显示 Shell 输出。投屏前请检查终端内容。
- Windows 安装包已做实机解包和原生启动检查；macOS 实机体验与安装流程需在对应平台验收。

---

## 目录结构

```text
MewoSSH/
├── cmd/
│   ├── mewossh/           # 主桌面客户端入口
│   └── ui-gallery/        # 独立 UI 组件画廊入口
├── assets/                # 内嵌 HarmonyOS Sans 字体与纯 Go 矢量图标
├── internal/
│   ├── core/              # 领域模型、快捷建连与 ~/.ssh/config 解析
│   ├── vault/             # 信封加密保险箱、DPAPI/Argon2id 与日志/隐私脱敏
│   ├── storage/           # SQLite Schema v3 存储与迁移
│   ├── backup/            # .mwb 连接资料加密备份导出与恢复
│   ├── ssh/               # 多跳板拨号、代理、密钥/PPK、TOTP、Agent 与指纹校验
│   ├── sftp/              # SFTP 递归目录树传输、断点续传与冲突裁决
│   ├── tunnel/            # -L / -R / -D 端口转发与流量统计
│   ├── monitor/           # 远端 POSIX 探针与本机纯 Go 实时性能采集
│   └── ui/
│       ├── theme/         # 色彩 Token、SVG 图标与全局动效预设
│       ├── workspace/     # 主工作台控制器、视图、弹窗、分屏树与回归测试
│       └── gallery/       # 组件预览画廊视图
├── docs/
│   └── PRODUCT_AND_UI_PLAN.md  # 产品规划、功能与 UI 详细设计文档
├── Agent.md               # 工程架构规范与 AI 协作开发指南
└── mygo.json              # mygo 应用清单
```

---

## 相关文档

- 架构与开发协作规范：[Agent.md](Agent.md)
- 交付清单与复验命令：[docs/DELIVERY_CHECKLIST.md](docs/DELIVERY_CHECKLIST.md)
- 产品规划、功能与 UI 设计文档：[docs/PRODUCT_AND_UI_PLAN.md](docs/PRODUCT_AND_UI_PLAN.md)
