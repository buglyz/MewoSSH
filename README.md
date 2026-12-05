# MewoSSH

一款基于 [`egoist/mygo`](https://github.com/egoist/mygo) 构建的纯 Go（`CGO_ENABLED=0`）原生 GPU 桌面端 **SSH + SFTP 远程运维工作台**。无 Electron / WebView 内存负担，原生 Direct3D 11 / Metal 渲染，全局采用 **HarmonyOS Sans** 字体与「曜石与原铝悬浮画板台」深浅双色设计系统。

---

## 核心特性

- **原生 GPU 终端与多维分屏**
  - 内置 `libghostty-vt` 高性能终端引擎，支持本机 Shell（Windows PowerShell / POSIX）与远端 SSH 会话无缝切换。
  - 单标签页支持最多 4 窗格水平 / 垂直二叉分屏与单窗格最大化缩放（`Ctrl+Shift+Enter`）。
  - 支持 `Ctrl+V` 剪贴板文件 / PNG 截图自动 SFTP 上传并回填 POSIX 转义路径、多行高危粘贴确认预览、OSC 52 剪贴板授权拦截与 `Ctrl+Click` 终端路径直开编辑器。
  - 支持一键将会话弹出为独立原生 GPU 窗口（`Ctrl+Shift+N`），关闭独立窗无缝合并回主工作台。

- **连接管理、跳板链与多方式认证**
  - 支持 3 层文件夹树、分组、标签筛选、置顶收藏、快捷命令行直连（`user@host -p 2222 -J bastion`）以及 `~/.ssh/config` 幂等导入。
  - 支持多级 `ProxyJump` 跳板穿透、前置 SOCKS5 / HTTP CONNECT 出站代理。
  - 完整认证支持：OpenSSH / PEM 私钥、加密 PuTTY `.ppk` (v2/v3)、Ed25519 / ECDSA / RSA 密钥生成、Windows OpenSSH Named Pipe / Unix SSH Agent、TOTP 跨窗防过期自动填充，以及严格 TOFU / MITM 主机指纹校验。

- **SFTP 双向工作台与内置代码编辑器**
  - 终端与 SFTP 同步跟随（OSC 7 目录自动联动）、支持右侧分栏 / 底部停靠与双栏本地-远端对照视图。
  - 支持文件夹递归上传 / 下载（32 层限深与符号链接防环）、`.mewopart` 断点续传、暂停 / 继续 / 取消 / 重试以及同名冲突策略裁决。
  - 集成内置代码编辑器与 Diff 对比视图（`Ctrl+S` 直接回写远端并校验并发修改冲突）。

- **会话实时性能占用与服务器信息详情**
  - 会话左下角内置可切换「性能占用」卡片（**核心** CPU/内存 · **存储** 磁盘/交换 · **网络** 实时速率/负载），同时支持远端 SSH 无代理采样与本机纯 Go 实时采集。
  - 最下方提供「服务器信息」快捷入口，点开即可查看主机名、发行版、内核架构、CPU 型号与核心数、运行时长、多盘挂载详情与网络累计吞吐，支持刷新与一键复制摘要。

- **凭据保险箱、拖拽导入密钥与安全机制**
  - 信封加密保险箱（AES-256-GCM + Windows DPAPI 系统静默保护或 Argon2id 主密码保护），支持闲置自动锁定与输错指数退避冷却。
  - 密钥管理主视图与导入弹窗均支持**直接拖拽私钥文件导入**（悬停高亮、格式校验、加密密钥自动唤起口令解锁）。
  - 支持一键「隐私脱敏」快门（全局隐藏真实 IP / 主机名，适合投屏演示）与 `.mwb` 全量加密备份 / 恢复。

- **端口转发与系统托盘保活**
  - 统一管理 `-L` 本地转发、`-R` 远端暴露与 `-D` 动态 SOCKS5 代理，展示实时连接数与吞吐速率。
  - 存在活跃隧道时关闭窗口可自动最小化至系统托盘保活，并通过托盘菜单快捷直连收藏主机。

---

## 技术栈

| 层级 | 技术选型 |
| :--- | :--- |
| 应用与 GPU UI 框架 | `github.com/egoist/mygo` (`v0.11.1`, Direct3D 11 / Metal) |
| 终端与编辑器 | `mygo/plugins/terminal` (`libghostty-vt`) · `mygo/ui/editor` |
| SSH / SFTP 协议 | `golang.org/x/crypto/ssh` · `github.com/pkg/sftp` |
| 本地存储与加密 | `mygo/plugins/sqlite` (Schema v2) · AES-256-GCM · Argon2id · Windows DPAPI |
| 字体与视觉体系 | 内嵌 `HarmonyOS Sans SC` (`Regular`/`Medium`/`Bold`) · 统一 GPU 动效规范 |

---

## 快速开始

### 环境要求

- Go `1.27+`（纯 Go 构建，`CGO_ENABLED=0`，无需 C 编译器）
- Windows 10/11（Direct3D 11）或 macOS 13+（Metal）

### 构建与运行（Windows PowerShell）

```powershell
# 1. 运行静态检查与全套单元测试（含无头 UI 回归测试）
$env:CGO_ENABLED="0"
go vet ./...
go test -v ./internal/... ./cmd/...

# 2. 编译桌面客户端（请勿在普通 go build 中添加 -trimpath）
$env:CGO_ENABLED="0"
go build -ldflags="-H=windowsgui" -o "bin\mewossh.exe" ./cmd/mewossh

# 3. 启动客户端
.\bin\mewossh.exe
```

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
| `Ctrl+K` | 打开全局命令面板（支持 `@` 筛选主机、`>` 筛选隧道） |
| `Ctrl+N` | 新建远程主机 |
| `Ctrl+T` | 新建本机终端标签页 |
| `Ctrl+B` | 折叠 / 展开左侧导航栏 |
| `Ctrl+,` | 打开偏好设置 |
| `Ctrl+Shift+D` / `Ctrl+Shift+E` | 当前终端水平 / 垂直分屏 |
| `Ctrl+Shift+Enter` | 放大 / 还原当前焦点分屏 |
| `Ctrl+Shift+N` | 将当前会话弹出为独立窗口 |
| `Ctrl+S` | 在内置代码编辑器中保存文件至远端 / 本机 |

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
│   ├── storage/           # SQLite Schema v2 存储与迁移
│   ├── backup/            # .mwb 全量加密备份导出与恢复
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
- 产品规划、功能与 UI 设计文档：[docs/PRODUCT_AND_UI_PLAN.md](docs/PRODUCT_AND_UI_PLAN.md)
