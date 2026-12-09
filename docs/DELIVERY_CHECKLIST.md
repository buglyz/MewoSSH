# MewoSSH 交付验收

本轮交付沿用 [产品规划](PRODUCT_AND_UI_PLAN.md) 的原生桌面范围。在桌面上验证 390–480 DIP 的触控窄窗和中间窗口尺寸；浏览器与移动端安装包未列入产品范围。浏览器控制台和 404 检查对应到原生窗口启动、运行库加载、图标和文字的实拍检查。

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

用同级仓库已构建的 MewoCloud API 重跑双客户端测试。测试启动独立的回环端口与 SQLite 目录，验证密文推拉、SSH 凭据解密、SSE、冲突和快照恢复，并在结束后回收进程。

```powershell
$env:CGO_ENABLED = "0"
$env:GOTMPDIR = $env:TEMP = $env:TMP = "L:\MewoSSH\bin\.gotmp"
New-Item -ItemType Directory -Force $env:GOTMPDIR | Out-Null
$env:MEWOCLOUD_API_EXE = "L:\MewoCloud\api\bin\mewocloud-api.exe"
go test -count=1 -v -run '^TestP3LiveMewoCloudAPI$' ./internal/ui/workspace
```

## Windows 2.0.1 本地验收 · 2026-12-07

- **交付包**：`bin/release-v2.0.1-opt/dist`。MyGo v0.11.1 生成 NSIS 安装包；便携 ZIP 带 `portable.flag`、两个原生 DLL 和字体许可。两个归档均通过 7-Zip 完整性检查；解压后的便携版通过本地会话查询和双终端冒烟。
- **回归与性能**：`go vet ./...` 和 `go test -count=1 ./...` 通过，后者启用了独立回环 MewoCloud API 测试。基准以 30 台主机、3 个会话和 10 条 Markdown 回复分别测量主机列表和活动会话。`evidence` 下保留前后基准、冷启动采样和归档清单。
- **原生截图**：`bin/smoke-final` 有 8 张 1360×840 的窗口实拍，D3D11 日志见 `evidence/native-*.stderr.log`。用 `settings-mcp-client` 直达 JSON 操作行，用 `settings-about` 检查快捷键右对齐；服务器信息场景等待本机采样后再截图。
