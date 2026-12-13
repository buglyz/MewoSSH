# 贡献指南

感谢你关注并参与 MewoSSH 的开发。提交 Issue 或 Pull Request 前，请先阅读以下说明。

## 环境要求

- **Go 1.27.4+**
- 所有本地构建与测试必须使用纯 Go 模式（`CGO_ENABLED=0`），使用 `go build ./cmd/mewossh` 时不要附加 `-trimpath`（详见 [AGENTS.md](AGENTS.md)）。
- 构建 Linux 发布包时请在 Linux 原生文件系统（含 WSL2 ext4）上执行，以保留二进制与动态库可执行权限。

## 反馈问题与提出建议

- 提交 Bug 前请先检索已有 [Issues](https://github.com/znc15/MewoSSH/issues)，避免重复提交。
- 反馈问题时请附上：操作系统与架构、MewoSSH 版本、复现步骤、预期行为与实际现象。
- **切勿在公开 Issue 或日志中附带私钥、密码、口令、TOTP 密钥、真实服务器凭据或未脱敏的敏感主机信息**。涉及安全漏洞请按 [SECURITY.md](SECURITY.md) 的私有渠道上报。

## 开发与提交流程

1. Fork 本仓库并基于 `main` 创建功能或修复分支（如 `fix/sftp-resume` 或 `feat/key-export`）。
2. 阅读 [AGENTS.md](AGENTS.md) 了解模块划分、UI 状态键规范、非阻塞主线程约束及隐私脱敏要求。
3. 完成修改后，在仓库根目录运行静态检查与测试：

```powershell
# Windows PowerShell
$env:CGO_ENABLED = "0"
go vet ./...
go test ./internal/... ./cmd/...
```

```sh
# macOS / Linux
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./internal/... ./cmd/...
```

4. 涉及界面改动时，请补充或更新 `internal/ui/workspace/workspace_test.go` 中的布局、无障碍与隐私遮罩回归测试，并通过 `--smoke-shot` 核对实际渲染效果。
5. 提交信息建议采用清晰前缀（`feat:`、`fix:`、`docs:`、`refactor:`、`test:`），每个 PR 聚焦单一主题并说明改动动机与验证方式。

## 代码与许可约定

- 新增界面文案请通过 `trUI` 维护并同步更新 `internal/ui/workspace/locale_en.go`。
- 请仅提交你有权贡献的原创代码或兼容许可证的改动；严禁复制或搬运第三方受限代码。
- 本项目采用 [GNU General Public License v3.0](LICENSE) 发布，向本仓库提交的贡献将遵循相同许可证。
