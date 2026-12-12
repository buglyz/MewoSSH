# MewoSSH 交付验收

本轮交付沿用 [产品规划](PRODUCT_AND_UI_PLAN.md) 的原生桌面范围。在桌面上验证 390–480 DIP 的触控窄窗和中间窗口尺寸；浏览器与移动端安装包未列入产品范围。浏览器控制台和 404 检查对应到原生窗口启动、运行库加载、图标和文字的实拍检查。

[2.0.7 三端安装包及验证](#desktop-207) · [P0–P2 七项功能入口](#p0-p2-20261212)

## 缺口与验收

| 范围 | 修复内容与验收依据 |
| --- | --- |
| 构建与启动 | [一条命令下载依赖并启动](../README.md#从源码启动windows-powershell)。Windows 启动冒烟生成原生截图；MyGo 生成 NSIS，解包后验证 SQLite 和终端 DLL 来自包内。macOS arm64 源码交叉构建通过，实机运行待对应设备验收。 |
| 连接与代理 | 测试连接只使用表单草稿；失败保留输入。显式代理、跳板和密钥缺失会报错，输入端口通过范围校验。回环覆盖端口、代理握手、双向转发、指纹并发和凭据弹窗。 |
| 保险箱与恢复 | 修改保护模式前持久化新元数据；原子恢复连接资料和密文。回归验证失败后回滚、重新打开仍能解锁、分组与引用保留。 |
| 文件与编辑 | 双击打开后可用 `Ctrl+S` 保存；外部变更需复核，传输或覆盖失败时保留原文件。回归覆盖同秒远端冲突、CRLF、同名文件、新建、重试，以及回环「保存并连接 → 打开远端文件 → 写回 → 读回」。 |
| 布局 | 共用色板、字体、间距、圆角和控件反馈。390/480 DIP、125% 缩放和短窗主要交互，680 DIP 文件区和常规桌面均有布局检查；Windows 原生实拍用于复看遮挡、滚动和图标。 |
| 可读性与操作 | 验证六套深浅主题的主要文本对比度（最低 4.5:1）、触控主要入口、Tab 顺序与 Escape。纯图标操作有可访问名称；系统窗口继续使用原生标题栏控件。 |
| 流程反馈 | 按保存、测试、新建、刷新和弹窗关闭路径验证禁用、加载、错误、空状态和成功结果。后台任务经 UI 分派更新；保留动效，隐藏窗口停止自动监控采样。 |
| 仓库卫生 | 按领域划分功能与测试，移除启动冒烟的常规调试输出；产物、数据目录、数据库、密钥和备份文件留在暂存区之外。交付分支的每批构建和测试均使用导出的暂存版本。 |

## 重跑检查

```powershell
$env:CGO_ENABLED = "0"
go vet ./...
go test ./...
go build ./...
```

本地原生窄窗实拍（使用独立临时资料）：

```powershell
.\scripts\start.ps1 --local-shell --smoke-scene settings --smoke-size 420x760 --smoke-shot "$env:TEMP\mewossh-settings.png"
```

安装包构建、运行方式及服务器差异见 [README](../README.md)。验证不使用真实用户连接或凭据。

## P3 云端同步 · 2026-12-06

- 从 **设置 → 数据与同步 → 云端同步** 选择 MewoCloud、S3 或 WebDAV。普通桌面启动接管浏览器授权；通过 `--data-dir` 启动独立资料目录时可直接使用邮箱登录。关闭同步会保留关联；更换已关联的远端前，先在设置中解除关联。
- `sync_config` 保存连接设置与凭据引用。登录令牌、同步密钥缓存和后端密码留在本机保险箱；`.mwb` 仍随包转移 SSH 等资产凭据。
- Windows 已实拍 `settings-sync` 与 `sync-conflicts` 的常规和窄窗布局。`ui.NewTester` 覆盖脱敏、快照入口和三种冲突裁决；PKCE 回调由本地模拟 API 验证。

用同级仓库当前源码构建独立 MewoCloud API，重跑双客户端测试。测试启动独立的回环端口与 SQLite 目录，验证密文推拉、SSH 凭据解密、SSE、冲突和快照恢复，并在结束后回收进程。

```powershell
$env:CGO_ENABLED = "0"
$env:GOTMPDIR = $env:TEMP = $env:TMP = "L:\MewoSSH\bin\.gotmp"
New-Item -ItemType Directory -Force $env:GOTMPDIR | Out-Null
$env:MEWOCLOUD_API_EXE = Join-Path $env:GOTMPDIR "mewocloud-test-$([guid]::NewGuid()).exe"
go -C "L:\MewoCloud\api" build -mod=readonly -o $env:MEWOCLOUD_API_EXE ./cmd/mewocloud-api
if ($LASTEXITCODE -ne 0) { throw 'MewoCloud test build failed' }
go test -count=1 -v -run '^TestP3LiveMewoCloudAPI$' ./internal/ui/workspace
```

## Windows 2.0.1 本地验收 · 2026-12-07

- **交付包**：`bin/release-v2.0.1-opt/dist`。MyGo v0.11.1 生成 NSIS 安装包；便携 ZIP 带 `portable.flag`、两个原生 DLL 和字体许可。两个归档均通过 7-Zip 完整性检查；解压后的便携版通过本地会话查询和双终端冒烟。
- **回归与性能**：`go vet ./...` 和 `go test -count=1 ./...` 通过，后者启用了独立回环 MewoCloud API 测试。基准以 30 台主机、3 个会话和 10 条 Markdown 回复分别测量主机列表和活动会话。`evidence` 下保留前后基准、冷启动采样和归档清单。
- **原生截图**：`bin/smoke-final` 有 8 张 1360×840 的窗口实拍，D3D11 日志见 `evidence/native-*.stderr.log`。用 `settings-mcp-client` 直达 JSON 操作行，用 `settings-about` 检查快捷键右对齐；服务器信息场景等待本机采样后再截图。

## Windows 2.0.6 本地修复验收 · 2026-12-12

**范围**：基于 `87a4fe4` 修复文件传输、连接就绪、列表渲染、后台采样、数据库刷新和审计追加。保留原版号与 SQLite v5。本地目录版在 `bin/local-fixes-20261212/`，同级 `MewoSSH-2.0.6-local-fixes-20261212.zip` 带运行库及字体许可。证据目录：`bin/fix-evidence-20261212/`。

### 可靠性与交互

- 续传逐段比较临时文件和已打开的源文件，上传设置两端偏移。前缀过期则重新传输。回环用例验证正确前缀、旧前缀、跨分块的中间单字节差异；上传与下载最终内容均一致。完整前缀校验会读取相应远端数据，恢复很大的临时文件时会有准备时间。
- 同一 SSH 连接最多并行三个传输任务，每项使用可独立终止的 SFTP 通道。实际回环在扣住文件响应时取消，1 秒内退出，原目标、浏览与相邻下载正常。内存服务持续扣住响应时，原先到 22 秒仍在等，现约 20 秒主动结束。等待用户裁决冲突时暂停无响应计时。服务端会话配额需容纳额外通道。
- 目录逐层扫描、逐项处理；取消后停止遍历；进度排除已验证前缀和跳过项的速率贡献。完成后仅保留摘要。集成用例覆盖暂停同名冲突、重试、上传、文件读回与释放运行句柄。
- 终端与文件通道分开就绪；SFTP 未应答时先交付终端，文件区提供重试。仅在文件面板显示或使用路径时检查 OSC 7；旧目录请求可取消。主机高级页可开关自动采样，远端基础指标与低频字段分开采样，手动刷新拉取最新数据。已有资料目录启动动画缩至 240 ms，首次为 820 ms。
- 连接成功后局部更新最近连接时间和排序，指纹持久化后单项更新。密钥、主机增删改按实体更新，手动全量刷新在后台执行。审计追加在排他锁内重新验证已校验前缀的内容及新增链，冷启动和前缀变化时完整解析；已覆盖并发写入、同长度篡改与非法尾部拒写。

### 同口径实测

Windows amd64，Go 1.27.4，Ryzen 7 7800X3D，CGO 关闭。下表取三次中位数；目录为 1,000 台模拟资料库、3 个管道终端、1360×840 的 `ui.NewTester` 稳态帧。连接样本从回环服务端首次写入终端开始，到界面切换为已连接为止。拆分后在该时间点记录，再等待文件通道完成并继续远端编辑读回。

| 场景 | 修复前 | 修复后 |
|---|---:|---:|
| 主机列表 30 / 300 / 1,000 行 | 0.81 / 7.28 / 30.56 ms | 0.58 / 0.70 / 0.75 ms |
| 千台列表每帧分配 | 618,899 B，17,157 次 | 16,824 B，401 次 |
| SFTP 应答延迟 1.2 秒时的终端就绪 | 1,220.1 ms | 25.5 ms |
| 10,000 个乱序混合大小写文件名排序 | 24.74 ms，9.33 MB | 2.19 ms，1.85 MB |
| 4 MiB 内存 SFTP 下载，额外 40 ms 响应延迟 | 1.52 MiB/s | 24.61 MiB/s |
| 同一 logger，约万条审计链，连续三次追加 | 41.98 ms | 5.02 ms |

审计复测三次分别为 47.52 / 5.02 / 4.00 ms，首条包含冷校验。下载对照隔离了 SSH 加密和真实磁盘。原生检查覆盖桌面、窄窗、短窗、自动采样开关及本机 PowerShell；GPU 帧率、进程常驻内存、公网传输速度和 macOS 仍待各自环境验证。

### 回归入口

`go vet -mod=readonly ./...` 与 `go test -mod=readonly -p 4 -count=1 ./...` 通过。另跑 `TestP3LiveMewoCloudAPI`：同级目录 12 月 6 日旧二进制注册返回 HTTP 400；按上方命令从当前 API 源码构建独立回环进程，双客户端同步测试通过。未改动同级仓库和线上服务。

```powershell
$env:CGO_ENABLED = "0"
go test -count=1 -run 'Test(TransferResume|CancelBlocked|UploadTreeReports|EntryOrder)' ./internal/sftp
go test -count=1 -run 'Test(HostDirectoryVirtual|WorkspaceSaveConnect|IndependentSSH|PinnedNavFull)' ./internal/ui/workspace
go test -run '^$' -bench 'Benchmark(LargeHostDirectory|WorkspaceViewFrame|SortLargeDirectory)' -benchmem ./internal/ui/workspace ./internal/sftp
.\scripts\start.ps1 --smoke-scene hosts-large --smoke-size 1360x840 --smoke-shot "$env:TEMP\hosts-large.png"
.\scripts\start.ps1 --smoke-scene host-advanced --smoke-size 420x760 --smoke-shot "$env:TEMP\host-advanced.png"
```

## Windows 2.0.6 设置与远端搜索 · 2026-12-12

**上一轮试用版**：`bin/MewoSSH-2.0.6-settings-20261212.zip`（包含上一轮本地修复），解压后运行 `MewoSSH-Preview.cmd`，或直接运行 `bin/MewoSSH-local-next/MewoSSH-Preview.cmd`。该入口用 `--data-dir` 把资料写到同目录的 `preview-data/`，可与已安装版并行使用。直接启动 `MewoSSH.exe` 沿用常规资料与单实例规则。版本号与数据库架构保持 2.0.6 / v5，未发布。

- **设置**：六个页面共用导航和分区标题；`Ctrl+K` 搜索设置，按分区筛选，保留各页滚动位置。强调色新增 8 个色样，已操作主题切换、工作台配色、选择紫色色样、HEX 校验与还原。回滚容量保存在本机，只对新建终端生效。`TestSettingsSaveReceiptAndScrollback` 覆盖过时的写入回执、序列化失败、重试及快速切换后的数据库读回。
- **搜索**：`Ctrl+Shift+F` 或远端文件栏放大镜打开。桌面与 CLI/MCP 复用 `internal/filesearch`；桌面按行列出命中，CLI/MCP 保留每文件首条和匹配前脱敏。沿用传输并发限制和独立通道。`TestWorkspaceSaveConnectAndEditLoopback` 通过本机 SSH/SFTP 回环，在 `*.conf` 中搜索 `port`、选择第 4 行、修改、`Ctrl+S` 并读回，另验停止、重搜和目录导航。窄窗取消、隐私遮罩、双会话焦点和未保存内容保护也有回归。
- **证据**：`bin/workspace-next-checks/`。解压版独立入口成功创建试用数据库并生成原生窗口截图 `archive-settings.png`；另有浅色、终端、常规、同步、MCP、关于及设置搜索截图。`zoom-*.png`、`accent-*.png` 和 `search-loopback.png` 是 MyGo 测试器画面。Windows 390 DIP、420 DIP、800×520 和桌面布局已检查；390 DIP 下 125% 缩放通过测试器验证。公网服务器、macOS 实机及正式安装升级未在此轮执行。
- **回归**：`CGO_ENABLED=0`，`go vet -mod=readonly ./...` 与 `go test -mod=readonly -p 4 -count=1 ./...` 通过，输出见 `vet-final.log`、`test-final.log`。

<a id="p0-p2-20261212"></a>
## Windows 2.0.6 · P0–P2 七项功能 · 2026-12-12

**2.0.6 试用版**：`bin/MewoSSH-2.0.6-P0-P2-20261212.zip`，包含上述性能、设置和远端搜索改动。解压到可写目录后打开 `MewoSSH-Preview.cmd`，本机可直接使用 `bin/MewoSSH-local-p2/MewoSSH-Preview.cmd`。该入口将资料放在同目录 `preview-data/`，直接运行 EXE 则按常规资料目录和单实例规则启动。版本保持 2.0.6 / SQLite v5。尚未发布或覆盖已安装版本。

| 优先级 | 功能与入口 | 本轮验收 |
| --- | --- | --- |
| P0 | SFTP 路径旁星标 → 收藏、常用、历史 | 通过星标进入并收藏 `/etc`、从历史返回 `/`；关闭重开后核对收藏、常用排序与不同主机的记录隔离。每台已保存主机保留 40 条去重历史、显示 8 条常用。 |
| P0 | 设置 → 常规 → 断线自动重连 | 已建立的回环 SSH 主动切断后换用新连接，恢复 SFTP、双窗格、上下方向、37% 分割点、焦点及放大状态。另测服务端先拒绝保活请求、再停止应答，只有超时才断开；倒计时可点击停止。重试间隔 2/4/8/16/30 秒。 |
| P1 | `Ctrl+Shift+W` → 保存当前布局 → 打开 | 写入本机数据库再重启控制器，从列表恢复两个本机会话，核对 61% 双会话分隔、右侧焦点和 41% 的内部上下分屏。手动恢复追加到现有标签中；只重建会话和布局，命令与编辑缓冲区不写进快照。 |
| P1 | 设置 → 关于 → 自定义快捷键 | 16 个动作。实际录制 `Ctrl+T` 触发冲突，再改用 `Ctrl+Alt+Y`，验证旧键停用、新键派发、重启读回。另验保留键、片段弹窗同键开关和恢复默认。 |
| P1 | 远端文件右键 → 实时日志 | SSH/SFTP 回环实际点击菜单，核对大小写无关的高亮、暂停期间继续读取、回到最新、同路径轮转与关闭。另用文件系统追加拆分的中文 UTF-8 字符、截断文件、检查取消及二进制拒绝。 |
| P2 | 服务器信息 → 历史曲线 | 复用每个会话原有采样，CPU、内存、磁盘、上下行速率按 1/5/15 分钟显示；缺测留空。510 个定时输入覆盖 15 分钟保留窗口和切换。另用本机 Windows 的 20 个实际样本检查折线。 |
| P2 | 设置 → 常规 → 界面语言 | 操作中英文切换、六个设置页、英文搜索和重启读回；中英文都验证隐私遮罩。加载 MyGo 简体中文内建控件词库。用户数据与终端输出保持原文。 |

**验证与证据**：`bin/p0-p2-checks/`。`CGO_ENABLED=0` 下 `go vet -mod=readonly ./...` 和 `go test -mod=readonly -p 4 -count=1 ./...` 通过（`vet-final.log`、`test-final.log`）。补入框架控件语言包后复查入口包 vet 和测试（`native-locale.log`）。重新解压并从独立入口创建数据库、打开设置，另从解压版启动英文窄窗和本机 PowerShell；三份启动日志均无报错。原生截图为 `archive-final-settings.png`、`archive-final-en-settings-general-390x720.png`、`archive-final-terminal-1200x800.png`。`workspace.png`、`places.png`、`keyboard.png`、`highlight.png` 和 `history-local.png` 为 MyGo 测试器截图。此轮验证范围是 Windows、本机采样和回环服务，公网实机、macOS 和安装升级留待对应环境验收。

<a id="desktop-207"></a>

## 2.0.7 三端安装包 · 2026-12-12

构建源：[`cb02286`](https://github.com/znc15/MewoSSH/commit/cb02286e58ce23942899db470ece346a0efc7543)。先推送到 `main`，再从该提交导出源码，以 Go 1.27.4、MyGo v0.11.1、`CGO_ENABLED=0`、`mygo_nowebview` 打包。交付目录 `bin/release-v2.0.7/dist/`，验证材料在同级 `evidence/`。本次为本地安装包，GitHub 仅更新源码与说明。

| 平台 | 交付物 | 通过的检查 |
| --- | --- | --- |
| Windows x64 | `mewossh-setup-2.0.7-amd64.exe`、`MewoSSH-2.0.7-windows-amd64-portable.zip` | 从 NSIS 解包后启动：关于页显示 2.0.7，双终端各自打开 PowerShell 7.7。便携 ZIP 解压后运行 `cli sessions --json`，在其 `data/` 创建独立数据库。 |
| macOS 13+ Apple Silicon | `mewossh-2.0.7-darwin-arm64.dmg` | 交叉构建 `.app`，用 rcodesign 0.29.0 做 ad hoc 签名，HFS+ 镜像包含应用与 `/Applications` 链接。独立解出分区后 `fsck.hfsplus -fn` 通过，主程序为 0755。对 DMG 中的应用核对版本、arm64 架构、主程序和两份动态库的 CodeDirectory 签名页、Info.plist 与 5 个资源封印。 |
| Linux x86-64 | `mewossh_2.0.7_amd64.deb`、`mewossh-2.0.7-1.x86_64.rpm`、`install.sh` 和 `mewossh-2.0.7-linux-amd64.tar.gz` | Ubuntu 24.04 / WSL2 原生打包。DEB 和 RPM 分别解包，核对 0755、库、命令链接和桌面项，在 WSLg 下打开关于页和双 Bash 终端。另用独立临时 HOME 执行用户级安装，验证命令入口与数据库。 |

**交付注意**：Windows 生成的初版 Linux 包主程序为 0644，已由 Linux 原生构建替换，后续保持这一打包流程。Windows EXE 未做 Authenticode 签名。macOS 使用临时签名，`rcodesign verify` 对空 CMS 报错；签名页与资源检查见 `macos-signature-check.txt`。Apple Developer ID 签名、公证、Gatekeeper 和 Mac 实机启动尚待对应环境验证。本轮未在用户系统执行覆盖安装。
