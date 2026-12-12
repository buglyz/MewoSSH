<p align="center">
  <img src="./internal/ui/workspace/connect_cat.webp" width="344" alt="MewoSSH 连接画面：猫咪用笔记本连接远端服务器">
</p>

<h1 align="center">
  <img src="./assets/mewossh_icon.png" width="38" align="absmiddle" alt="MewoSSH 猫耳终端图标">
  MewoSSH
</h1>

<p align="center">
  <strong>集成 SSH、SFTP 和主机监控的桌面工作台</strong><br>
  Windows · macOS · Linux
</p>

<p align="center">
  <a href="#项目介绍">项目介绍</a> ·
  <a href="#安装">安装</a> ·
  <a href="#开发">开发</a> ·
  <a href="#感谢">感谢</a> ·
  <a href="#文档">文档</a>
</p>

## 项目介绍

MewoSSH 是一款面向开发者和运维人员的原生桌面客户端。每个 SSH 会话都带有终端、文件浏览器和主机监控。排查服务异常时，可以在同一个标签里查监听端口、定位配置行、对照改动并跟踪日志。

- **多主机对照**　并排查看两台主机，或将一个标签拆成最多 4 个终端窗格。保存工作区后，下次打开可恢复目录和布局。
- **远端文件管理**　通过 SFTP 传输文件，支持断点续传和按名称、内容搜索。编辑器支持差异对照，写回前检查远端变更。
- **性能监控**　查看 CPU、内存、磁盘与网络趋势，按资源占用排序进程，核对主机和 PID 后结束进程。
- **连接管理**　从 `~/.ssh/config` 导入主机，配置多级跳板和端口转发，用加密保险箱管理凭据。

## 安装

在 [GitHub Releases](https://github.com/znc15/MewoSSH/releases) 或官网下载对应平台的安装包，也可以直接[从源码启动](#开发)：

- **Windows 10/11 x64**　运行 EXE 安装器，或完整解压便携 ZIP 后启动 `MewoSSH.exe`。在程序旁创建空文件 `portable.flag`，即可将资料保存到同级 `data/` 目录。
- **macOS 13+ · Apple Silicon**　打开 DMG，将 `MewoSSH.app` 拖入「应用程序」。当前构建采用临时签名，首次启动请右键打开。
- **Linux x86-64 · GTK 3**　Debian / Ubuntu 选 DEB，Fedora 选 RPM。仅为当前用户安装时，将 `install.sh` 和 `mewossh-<版本>-linux-amd64.tar.gz` 放在同一目录，运行 `sh install.sh`。

`v2.0.8` 起支持「关闭主窗口时」保留后台运行（每次询问 / 最小化到托盘 / 直接退出，询问框支持记住选择）以及应用内 Ed25519 签名自动更新，各版本更新内容维护在 [CHANGELOG.md](CHANGELOG.md)。历史验收记录见[交付与验收记录](docs/DELIVERY_CHECKLIST.md)。

## 开发

准备 **Go 1.27.4+**，在仓库根目录执行对应命令。首次启动时会下载依赖和原生运行库。

### 从源码启动（Windows PowerShell）

```powershell
.\scripts\start.ps1 --local-shell
```

如需与日常使用的主机和凭据分开，添加 `--data-dir` 指定独立的资料目录：

```powershell
$dir = "$env:TEMP\MewoSSH-dev"
.\scripts\start.ps1 --data-dir $dir
```

### 从源码启动（macOS / Linux）

```sh
CGO_ENABLED=0 \
  go run -tags=mygo_nowebview \
  ./cmd/mewossh --local-shell
```

`--local-shell` 会直接打开本机终端。省略此参数时，应用按你的启动偏好打开工作台。

<details>
<summary><strong>运行检查与构建三端安装包</strong></summary>

Windows PowerShell：

```powershell
$env:CGO_ENABLED = "0"
go vet ./...
go test ./...
```

构建 Windows x64 NSIS 安装器：

```powershell
$env:CGO_ENABLED = "0"
$mygo = "github.com/egoist/mygo"
$previousGoFlags = $env:GOFLAGS
try {
  $env:GOFLAGS = "-tags=mygo_nowebview"
  go run "$mygo/cmd/mygo@v0.11.1" `
    build -platform windows/amd64 `
    -o bin/release
} finally {
  $env:GOFLAGS = $previousGoFlags
}
```

Linux 和 macOS 在目标系统上分别执行对应命令：

```sh
# Linux x86-64
mygo=github.com/egoist/mygo
CGO_ENABLED=0 \
GOFLAGS=-tags=mygo_nowebview \
go run "$mygo/cmd/mygo@v0.11.1" build \
  -platform linux/amd64 -o bin/release

# macOS Apple Silicon
mygo=github.com/egoist/mygo
CGO_ENABLED=0 \
GOFLAGS=-tags=mygo_nowebview \
go run "$mygo/cmd/mygo@v0.11.1" build \
  -platform darwin/arm64 -o bin/release
```

MyGo v0.11.1 在 Windows 上打 Linux 包会丢失可执行位。使用 Linux 原生文件系统（含 WSL2）构建，检查包内 `/opt/mewossh/mewossh` 的执行权限后再分发。macOS 对外分发前需配置 Developer ID 签名和公证。

</details>

Windows 单终端的总工作集预算为 68 MiB，按窗格数量扩展。查看[内存实测](docs/DELIVERY_CHECKLIST.md#windows-resident)和[设置弹窗帧耗时](docs/DELIVERY_CHECKLIST.md#settings-open)。

## 感谢

感谢以下开源项目和字体的开发者与维护者：

- [MyGo](https://github.com/egoist/mygo) 提供原生 GPU 界面、编辑器和桌面打包工具，[Ghostty](https://ghostty.org/) 的 `libghostty-vt` 负责终端模拟。
- [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) 和 [pkg/sftp](https://github.com/pkg/sftp) 提供 SSH 连接与文件传输能力。
- [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono)、[Nerd Fonts](https://github.com/ryanoasis/nerd-fonts) 与 HarmonyOS Sans 提供终端字形、图标和中文字体。

## 文档

- [工程指南](AGENTS.md) · 模块索引、构建命令与协作规范
- [交付与验收记录](docs/DELIVERY_CHECKLIST.md) · 三端安装包、功能验证与复测步骤
- [产品与界面规划](docs/PRODUCT_AND_UI_PLAN.md) · 功能设计与界面规范

### 使用指南

<a id="连接第一台主机"></a>

<details>
<summary><strong>连接第一台主机</strong></summary>

在「主机」顶部搜索框输入连接串，换成自己的用户名、地址和端口，按回车：

```text
ops@web.example.com -p 2222
```

首次连接时，向服务器管理员核对主机指纹再确认。经过跳板机时可追加 `-J bastion`，多级跳板用逗号分隔。终端就绪后即可输入命令，SFTP 在后台独立连接。

按 `Ctrl+N` 新建并保存常用主机，也可从 `~/.ssh/config` 导入。点击主机行末的「＋」可再开一个标签；右键「在新窗口打开」可建立独立连接。

</details>

<a id="从监听端口找到配置行"></a>

<details>
<summary><strong>从监听端口找到配置行，再跟踪实时日志</strong></summary>

1. **查进程**　连上主机，打开「服务器信息 → 网络与端口」。点「地址:端口」排序，查看谁在监听 `8080`。
2. **找配置**　切到「文件」，进入服务的配置目录，按 <kbd>Ctrl</kbd> + <kbd>Shift</kbd> + <kbd>F</kbd>。文件名填 `*.conf`，内容填 `8080`，按回车。
3. **核对改动**　点击结果直达命中行。用 Diff 对照原文，按 <kbd>Ctrl</kbd> + <kbd>S</kbd> 保存。写回前会检查远端文件是否有改动。
4. **跟踪日志**　右键远端日志文件，选择「实时日志」，输入关键词高亮匹配行。暂停滚动后，点「回到最新」继续跟踪。

</details>

<a id="会话与文件"></a>

<details>
<summary><strong>会话、分屏与常用目录</strong></summary>

- **分屏对照**　按 `Ctrl+Shift+L` 并排查看两台主机。同一标签也能拆成最多 4 个终端窗格。
- **保存工作区**　按 `Ctrl+Shift+W` 给布局命名。重开时追加会话，恢复目录、分屏比例与焦点，不重放命令。
- **粘贴上传**　在远端终端按 `Ctrl+V` 上传剪贴板文件或 PNG，终端会填入转义后的远端路径。
- **收藏目录**　点远端路径旁的星标，打开收藏、常用和历史。同一台已保存主机的标签共享记录。
- **查高占用进程**　在「服务器信息 → 进程与服务」按名称、PID 或用户筛选，点 CPU 或内存列头切换升降序。
- **看负载趋势**　在「服务器信息 → 历史曲线」查看最近 1、5 或 15 分钟的 CPU、内存、磁盘和网络速率。

</details>

<details>
<summary><strong>认证、重连与端口转发</strong></summary>

- 支持多级 ProxyJump、SOCKS5 和 HTTP CONNECT 代理。认证可用密码、OpenSSH / PEM 私钥、PuTTY `.ppk` v2/v3、SSH Agent 和 TOTP。
- 「设置 → 常规 → 断线自动重连」默认开启。已建立的连接意外断开后，依次间隔 2、4、8、16、30 秒重试，可在倒计时中停止。保险箱锁定后暂停，解锁后可手动重连。
- 「端口转发」管理本地 `-L`、远端 `-R` 和动态 SOCKS5 `-D` 规则。端口填 `0` 可自动分配，启动后查看实际监听地址、连接数和吞吐量。有活跃隧道时，可让应用最小化到托盘保持连接。

</details>

<details>
<summary><strong>SFTP 传输、搜索与编辑范围</strong></summary>

- **浏览**：文件面板可停靠在右侧或底部。支持 OSC 7 的 Shell 可让面板跟随终端目录。历史记录保留最近 40 个不同目录，常用列表显示访问次数最多的 8 个。
- **续传**：文件夹边扫描边传输，最多 32 层，自动防止符号链接循环。恢复前逐段核对 `.mewopart`，内容不匹配时重新传输。每个 SSH 连接最多同时运行 3 项传输、搜索或日志任务，其余排队。
- **搜索**：「筛选文件」只筛当前列表。远端搜索可选本层、4 层（默认）或 8 层，最多 200 条结果，超时 2 分钟。内容搜索读取 256 KiB 以内的 UTF-8 普通文本，跳过二进制、符号链接和无权限项。
- **编辑**：远端 UTF-8 文本上限为 10 MiB。服务端缺少原子替换扩展时，覆盖保存会失败，原文件保持不变，请另存为新文件。
- **日志**：首次读取末尾 128 KiB，每秒检查截断与同路径轮转。窗口保留最多 2,000 行、512 KiB，每行显示末尾约 4 KiB。

</details>

<details>
<summary><strong>监控采样与结束进程</strong></summary>

在主机「高级 → 自动采集性能数据」调整采样，重新连接后生效。关闭自动采样后，可在服务器信息中手动刷新。历史曲线保存在当前会话的内存中，缺测时段留空。

进程、块设备、监听端口和在线用户都可按列排序。结束进程前，请先保存工作，核对主机、名称和 PID。SSH 使用当前登录用户发送 `TERM`，Windows 本机直接终止所选进程。操作后列表自动刷新。

</details>

<a id="快捷键"></a>

<details>
<summary><strong>常用快捷键</strong></summary>

| 默认按键 | 操作 |
| --- | --- |
| `Ctrl+K` | 全局搜索：`@` 主机、`:` 转发、`>` 指令 |
| `Ctrl+N` | 新建主机 |
| `Ctrl+T` | 打开本机终端 |
| `Ctrl+J` | 打开命令片段与收藏 |
| `Ctrl+F` | 查找终端内容 |
| `Ctrl+Shift+F` | 搜索远端文件 |
| `Ctrl+S` | 保存文件 |
| `Ctrl+,` | 打开设置，再按 `Ctrl+K` 搜索选项 |

</details>

<details>
<summary><strong>分屏、窗口与工作区快捷键</strong></summary>

| 默认按键 | 操作 |
| --- | --- |
| `Ctrl+Shift+W` | 保存或打开工作区 |
| `Ctrl+Shift+L` | 切换左右双会话 |
| `Ctrl+Shift+D` | 水平分屏 |
| `Ctrl+Shift+E` | 垂直分屏 |
| `Ctrl+Shift+Enter` | 放大或还原当前窗格 |
| `Ctrl+Shift+N` | 将会话移到独立窗口 |
| `Ctrl+Shift+Z` | 切换专注模式 |
| `Ctrl+B` | 展开或收起侧栏 |

关闭从主窗口弹出的会话窗口时，会话会合并回工作台。「设置 → 关于 → 自定义快捷键」可修改全部 16 项操作。

</details>

<details>
<summary><strong>语言、字体与滚动历史</strong></summary>

- 「设置 → 常规 → 界面语言」可选简体中文和 English。切回中文的入口是 Settings → General → Language。
- 按住 `Ctrl` 滚动鼠标滚轮调整终端字号。默认使用 [JetBrainsMono Nerd Font Mono](assets/fonts/licenses/JetBrainsMono-NerdFont-upstream.md)，中文回退 HarmonyOS Sans。
- 「设置 → 终端 → 滚动历史」可为新终端选择 2、5、10（默认）或 20 MiB。已打开的终端保留原有历史。

</details>

<a id="凭据与同步"></a>

<details>
<summary><strong>凭据保险箱、备份与跨设备同步</strong></summary>

**保存凭据**　将私钥拖入「密钥与凭据」即可导入。保险箱使用 AES-256-GCM 加密，支持 Windows DPAPI 或 Argon2id 主密码保护，可设置闲置自动锁定。投屏时，隐私模式会隐藏工作台中的地址与用户名，Shell 输出仍显示原文。

**迁移主机**　用 `.mwb` 加密备份和恢复主机、密钥、凭据、代理、转发与指纹。工作区、路径记录、快捷键和界面偏好保存在本机数据库中。

**跨设备同步**　在「设置 → 数据与同步」登录 MewoCloud，或配置 S3 / WebDAV，点击「立即同步」。有变更时生成加密快照。冲突可按字段选择版本，采用云端版本前会保存本机快照，可从「历史快照」回滚。[查看同步范围与恢复流程](docs/DELIVERY_CHECKLIST.md#p3-云端同步--2026-12-06)

</details>

<a id="命令行与-mcp"></a>

<details>
<summary><strong>命令行与 MCP 客户端</strong></summary>

同一个程序也能在命令行读取已保存的会话。以下 PowerShell 示例只列出名称、主机和端口：

```powershell
.\scripts\start.ps1 cli sessions --json |
  ConvertFrom-Json | Sort-Object name |
  Format-Table name,host,port
```

示例输出：

```text
name host             port
---- ----             ----
logs logs.example.com   22
web  web.example.com  2222
```

使用便携版时，在程序目录将 `.\scripts\start.ps1` 换成 `.\MewoSSH.exe`。运行 `cli help` 查看命令，`cli audit --limit 20` 查看最近 20 条审计记录。

**接入 MCP 客户端**

1. 在目标主机的「高级」页勾选「允许 MCP 访问此会话」。
2. 到「设置 → MCP 与审计」选择所需权限，复制配置到客户端。主密码模式通过 `MEWOSSH_VAULT_PASSWORD` 解锁。
3. 客户端通过 stdio 启动 `mcp serve`，沿用当前资料目录和 SSH 指纹记录。调用后，可回到设置查看并校验 `mcp-audit.jsonl`。

</details>
