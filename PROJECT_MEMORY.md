# MewoSSH 桌面端项目记忆

工程约束、构建命令和视图约定见 [AGENTS.md](AGENTS.md)。

## 2026-12-13 同步与账户

- 在「数据与同步」中直接切换后端。关闭保留原关联，跨后端切换和主动解除关联通过 `Store.ResetSyncTracking` 的事务保护未处理冲突。恢复快照、批量采用云端版本仍保留确认。
- 最近一次手动或自动同步的结果单独保存在 SQLite 偏好 `mewossh.sync.last_result`。仅同步完成时更新，摘要由安全的统计信息生成。合并前保护快照由 `internal/sync/merge_snapshot.go` 写入本机保险箱保护的 `workspace_snapshots`，独立于云端快照保留策略。
- 登录弹窗打开后才请求认证配置。邮箱验证码的用途为 `register` 或 `login`；发送验证码的极验挑战用途为 `send_code`。系统浏览器回调与轮询在 UI 线程共用一次性消费逻辑，关闭弹窗即取消。OAuth 复用桌面 PKCE。
- Pro 入口在「数据与同步」和「关于」。打开预览才拉取套餐配额，仅预览价格。原生场景：`settings-auth`、`settings-auth-login`、`settings-sync`、`settings-pro`。
- 桌面端使用 `assets.RegisterDesktopFonts`，旧版 `RegisterFonts` 兼容需要 SC 别名的调用方。Windows 在首帧前应用已有的 68 MiB 工作集预算，避免隐藏启动时等待渲染；多会话与重负载按 `cmd/mewossh/memory_windows.go` 调整。
