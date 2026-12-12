# MewoSSH

一款基于 [`egoist/mygo`](https://github.com/egoist/mygo) 构建的纯 Go（`CGO_ENABLED=0`）原生 GPU 桌面端 **SSH + SFTP 远程运维工作台**。界面默认使用 **HarmonyOS Sans**。按 `Ctrl+,` 打开设置，再按 `Ctrl+K` 可跨页查找选项。外观页可预览跟随系统、深色和浅色三种模式，选择工作台配色，并用色板或十六进制值调整强调色。偏好写入成功后显示「已保存」，失败可重试。

---

## 核心特性

- **原生 GPU 终端与多维分屏**
  - 内置 `libghostty-vt` 高性能终端引擎，支持本机 Shell（Windows PowerShell / POSIX）与远端 SSH 会话无缝切换。
  - 终端内置 [JetBrainsMono Nerd Font Mono（Nerd Fonts v3.5.1）](assets/fonts/licenses/JetBrainsMono-NerdFont-upstream.md)，中文回退 HarmonyOS Sans；字体随应用分发，可离线使用。
  - 终端配色可跟随工作台，或为深浅模式分别选色。「设置 → 终端 → 滚动历史」可调整每个新终端的回滚容量（2 / 5 / 10 / 20 MiB，默认 10 MiB）。已打开的终端保留原有历史。
  - Windows 桌面预览版在单终端稳定运行时采用 68 MiB 总工作集预算，分屏或增加连接后按窗格扩展。[查看实测与适用范围](docs/DELIVERY_CHECKLIST.md#windows-resident)。
  - 单标签页支持最多 4 窗格水平 / 垂直二叉分屏与单窗格最大化缩放（`Ctrl+Shift+Enter`）。
  - 按 `Ctrl+Shift+W` 打开「工作区」，为当前布局命名并保存。下次打开时追加会话，恢复目录、左右双会话、窗格比例、焦点和放大状态。临时连接需先保存为主机。恢复时新建 Shell，保留现有标签中的未保存编辑，不重放命令。
  - 支持 `Ctrl+V` 剪贴板文件 / PNG 截图自动 SFTP 上传并回填 POSIX 转义路径、多行高危粘贴确认预览、OSC 52 剪贴板授权拦截与 `Ctrl+Click` 终端路径直开编辑器。
  - `Ctrl+Shift+N` 把当前会话移到独立原生 GPU 窗口；关闭这个弹出窗口时，会话合并回主工作台。
  - 对同一台主机，列表行末的「＋」在主窗口新建标签，右键「在新窗口打开」可开启独立连接。每个新窗口可单独关闭或通过「合并回主窗口」保留会话。

- **连接管理、跳板链与多方式认证**
  - 支持 3 层文件夹树、分组、标签筛选、置顶收藏、快捷命令行直连（`user@host -p 2222 -J bastion`）以及 `~/.ssh/config` 幂等导入。
  - 支持多级 `ProxyJump` 跳板穿透、前置 SOCKS5 / HTTP CONNECT 出站代理。
  - 「设置 → 常规 → 断线自动重连」默认开启。已建立的 SSH 连接意外断开后，按 2、4、8、16、30 秒间隔重试，最多 5 次，倒计时期间可停止。保险箱锁定时暂停自动连接，解锁后可手动重连。开启保活时，若单次心跳持续两个间隔都未收到应答，会结束失去响应的连接。
  - 完整认证支持：OpenSSH / PEM 私钥、加密 PuTTY `.ppk` (v2/v3)、Ed25519 / ECDSA / RSA 密钥生成、Windows OpenSSH Named Pipe / Unix SSH Agent、TOTP 跨窗防过期自动填充，以及严格 TOFU / MITM 主机指纹校验。

- **SFTP 双向工作台与内置代码编辑器**
  - SSH 终端就绪后即可输入命令，文件面板独立加载。SFTP 连接失败时可在文件面板重试。
  - 终端与 SFTP 同步跟随（OSC 7 目录自动联动）、支持右侧分栏 / 底部停靠与双栏本地-远端对照视图。
  - 在本机或远端文件栏新建目录；单击选中文件或目录，双击进入目录或打开受支持的文本文件。
  - 点远端路径旁的星标，打开「收藏 / 常用 / 历史」。同一台已保存主机的标签共用记录。历史保留最近 40 个不同目录，常用按访问次数显示其中前 8 个。清除历史会重置次数并保留收藏。临时连接的记录只保留在当前标签中。
  - 右键远端 UTF-8 日志文件 →「实时日志」。窄窗从行尾的文件操作菜单进入。输入关键词高亮匹配，点「暂停滚动」冻结画面，点「回到最新」查看后续内容。每秒检查路径，支持截断与同路径轮转；初次读取尾部 128 KiB，界面保留至多 2,000 行、512 KiB，每行最多显示末尾约 4 KiB。
  - 在远端目录按 `Ctrl+Shift+F`，例如文件名填 `*.conf`、内容填 `port`，按 Enter 搜索。两栏也可单独使用。点文件结果跳到命中行，点目录进入该目录；按 Esc 停止并关闭。工具栏的「筛选文件」仍只过滤当前列表。
  - 文件夹边扫描边传输（32 层限深与符号链接防环），支持暂停、继续、取消、重试和同名冲突处理。续传前逐段核对 `.mewopart` 中已有的内容，不匹配时重新传输。
  - 每条 SSH 连接最多同时运行 3 项传输、搜索或日志跟踪任务，超出时排队。每项使用独立 SFTP 子通道，服务器需有足够的会话配额。
  - 集成内置代码编辑器与 Diff 对比视图（`Ctrl+S` 直接回写远端并校验并发修改冲突）。

- **会话实时性能占用与服务器信息详情**
  - 可在主机的「高级 → 自动采集性能数据」设置后台采样，重新连接后生效。关闭后仍可在服务器信息内手动刷新。
  - 会话左下角内置可切换「性能占用」卡片（**核心** CPU/内存 · **存储** 磁盘/交换 · **网络** 实时速率/负载），同时支持远端 SSH 无代理采样与本机纯 Go 实时采集。
  - 会话侧栏提供「服务器信息」，收起侧栏或使用窄窗时可从会话标题栏打开。概览显示主机名、发行版、内核、CPU 型号与架构、逻辑处理器数和设备型号；可查看挂载与网络流量、刷新或复制摘要。
  - 「服务器信息 → 进程与服务」可按进程名、PID 或用户筛选。点击 CPU、内存等列头切换升降序，先排序再分页。点「结束」后核对主机、进程名和 PID，再确认；结束后列表自动刷新。SSH 以当前登录用户发送 TERM，Windows 本机直接终止所选进程。请先保存工作。
  - 块设备、监听端口和当前在线用户的各列也可点击排序。容量按实际大小排列，地址与端口列优先比较端口号。
  - 「服务器信息 → 历史曲线」按 1、5、15 分钟查看 CPU、内存、磁盘和上下行速率的变化与峰值。曲线复用当前会话采样，仅保留在内存中；缺测时段留空。关闭自动采样时可点「刷新」采集一个点。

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
| 本地存储与加密 | `mygo/plugins/sqlite` (Schema v5) · AES-256-GCM · Argon2id · Windows DPAPI |
| 字体与视觉体系 | 内嵌 `HarmonyOS Sans SC` (`Regular`/`Medium`/`Bold`) · 统一 GPU 动效规范 |

---

## 快速开始

### 环境要求

- 从源码启动：Go `1.27.4+`，Windows 启动脚本使用 PowerShell。首次启动需要下载 Go 模块和原生运行库。
- Windows 10/11 x64、macOS 13+（Apple Silicon）或 Linux x86-64（GTK 3 桌面）。

| 系统 | 安装方式 |
| --- | --- |
| Windows x64 | 运行 `mewossh-setup-<版本>-amd64.exe`。便携版请完整解压 ZIP 后启动 `MewoSSH.exe`。 |
| macOS Apple Silicon | 打开 DMG，将 `MewoSSH.app` 拖到「应用程序」。 |
| Linux x86-64 | Debian / Ubuntu 使用 `.deb`，Fedora 等使用 `.rpm`。仅安装到当前用户目录时，将 `install.sh` 和 `mewossh-<版本>-linux-amd64.tar.gz` 放在同一目录，运行 `sh install.sh`。 |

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

Windows x64 用 PowerShell 构建 NSIS 安装器：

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

Linux 和 macOS 分别在目标系统的终端中运行以下命令，产物位于 `bin/release/` 下各平台目录：

```sh
# Linux x86-64（包括 WSL2）：输出目录放在 Linux 文件系统中
CGO_ENABLED=0 GOFLAGS=-tags=mygo_nowebview go run github.com/egoist/mygo/cmd/mygo@v0.11.1 build -platform linux/amd64 -o bin/release

# macOS Apple Silicon
CGO_ENABLED=0 GOFLAGS=-tags=mygo_nowebview go run github.com/egoist/mygo/cmd/mygo@v0.11.1 build -platform darwin/arm64 -o bin/release
```

MyGo v0.11.1 在 Windows 上生成 Linux 包时会丢失可执行位。请在 Linux 原生文件系统中完成打包，再复制 DEB、RPM 和归档。验收时检查包内 `/opt/mewossh/mewossh` 的执行权限并从解包目录启动。macOS 对外分发前另行配置 Developer ID 签名和公证。

「设置 → 关于 → 检查更新」读取打包时配置的 MyGo 签名更新源。未配置更新源的本地预览版会明确显示在线更新未启用。

### CLI 与本地 MCP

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

## 界面语言与常用快捷键

在「设置 → 常规 → 界面语言」选择简体中文或 English，即时切换；切回中文的入口是 Settings → General → Language。主机名、命令、文件内容和终端输出保持原文。

在「设置 → 关于 → 自定义快捷键」选择操作，按下新组合键即可保存。冲突时显示已占用的操作，可重新录制或按 Esc 取消。「恢复默认」重置全部 16 项操作。下表列出常用默认值。

| 快捷键 | 功能 |
| :--- | :--- |
| `Ctrl+K` | 打开全局命令面板（`@` 主机、`:` 转发、`>` 指令） |
| `Ctrl+Shift+W` | 保存或打开工作区 |
| `Ctrl+J` | 打开 / 收起命令片段 |
| `Ctrl+F` | 查找终端内容 |
| `Ctrl+Shift+F` | 搜索当前 SFTP 目录及其子目录 |
| `Ctrl+N` | 新建远程主机 |
| `Ctrl+T` | 新建本机终端标签页 |
| `Ctrl+B` | 折叠 / 展开左侧导航栏 |
| `Ctrl+,` | 打开偏好设置 |
| `Ctrl+鼠标滚轮` | 在终端中调整字号，新终端和下次启动沿用 |
| `Ctrl+Shift+L` | 切换左右双会话分屏 |
| `Ctrl+Shift+Z` | 进入 / 退出专注模式 |
| `Ctrl+Shift+D` / `Ctrl+Shift+E` | 当前终端水平 / 垂直分屏 |
| `Ctrl+Shift+Enter` | 放大 / 还原当前焦点分屏 |
| `Ctrl+Shift+N` | 将当前会话弹出为独立窗口 |
| `Ctrl+S` | 在内置代码编辑器中保存文件至远端 / 本机 |

## 已知限制

- 应用直接使用原生 SSH 和 SFTP。窄窗支持 390 DIP 起的单区布局；此版本提供桌面客户端，浏览器、Android 和 iOS 安装包留在产品规划之外。
- 桌面远端搜索可选本层、4 层（默认）或 8 层，最多显示 200 条，超时为 2 分钟。内容搜索逐行返回命中，读取不超过 256 KiB 的 UTF-8 普通文本文件；跳过二进制文件、符号链接和无权限的子项。隐私模式隐藏结果中的内容摘要。
- 远端编辑限 UTF-8 文本、单文件最多 10 MiB。服务端缺少原子替换扩展时，仍能上传新文件；覆盖原文件会失败并保留原件，可另存或先下载备份。
- `.mwb` 覆盖连接资料；界面偏好、快捷键、路径记录和工作区保存在本机数据库。
- 隐私脱敏作用于工作台的连接信息；终端原样显示 Shell 输出。投屏前请检查终端内容。
- Windows 及 Linux 包已通过解包启动检查，Linux 验证环境为 Ubuntu 24.04 / WSLg。macOS 待实机验证，详见[验收记录](docs/DELIVERY_CHECKLIST.md#desktop-207)。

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
│   ├── storage/           # SQLite Schema v5 存储与迁移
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
