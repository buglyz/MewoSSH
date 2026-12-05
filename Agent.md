# Agent.md — MewoSSH Engineering & AI Collaboration Guide

This guide defines the architecture, invariants, build/test commands, and UI rules for coding agents and contributors working in **MewoSSH**.

---

## 1. Project Overview & Tech Stack

- **Application**: **MewoSSH** — a native desktop SSH + SFTP remote workbench with zero WebView/Electron overhead.
- **Framework**: [`github.com/egoist/mygo`](https://github.com/egoist/mygo) (`v0.11.1`), pure Go (`CGO_ENABLED=0`), GPU-accelerated rendering (Direct3D 11 on Windows, Metal on macOS).
- **Terminal & Editor**: `mygo/plugins/terminal` (`libghostty-vt`), `mygo/ui/editor` (code editor & diff view).
- **Persistence & Security**: `mygo/plugins/sqlite` (SQLite schema v2), `internal/vault` (Envelope encryption: AES-256-GCM DEK + Windows DPAPI / Argon2id master password KEK), `internal/backup` (`.mwb` encrypted full-state bundles).
- **Protocols & Telemetry**: `golang.org/x/crypto/ssh` (multi-hop ProxyJump, SOCKS5/HTTP proxy, OpenSSH Named Pipe / Unix Agent, PuTTY `.ppk` v2/v3, TOTP, TOFU/MITM verification), `github.com/pkg/sftp` (recursive directory transfer with `.mewopart` resume & conflict resolution), `internal/tunnel` (`-L`/`-R`/`-D`), `internal/monitor` (agentless POSIX SSH probe + pure-Go Win32/POSIX local telemetry).

---

## 2. Repository Map

| Path | Responsibility |
| :--- | :--- |
| `cmd/mewossh/main.go` | Production desktop entrypoint, window/tray wiring, portable mode (`portable.flag`), and `--smoke-shot` verification scenes. |
| `cmd/ui-gallery/main.go` | Standalone UI preview & component gallery entrypoint (`internal/ui/gallery`). |
| `assets/` | Embedded `HarmonyOS Sans SC` (`Regular`/`Medium`/`Bold`) & `JetBrains Mono` fonts (`fonts.go`), plus pure-Go rasterized app/tray icons (`icons.go`). |
| `internal/core/` | Shared domain models (`Connection`, `Folder`, `SSHKeyRecord`, `PortForwardRule`, `HostMetricsSnapshot`), `~/.ssh/config` parser, quick-connect parser. |
| `internal/vault/` | `EnvelopeVault` (DEK/KEK wrapping, idle auto-lock, exponential backoff), Windows DPAPI KEK, display redaction & log sanitization. |
| `internal/storage/` | SQLite store, automatic `.bak.v1` backup & v1→v2 migration, CRUD repositories, key reference guards, workspace snapshots. |
| `internal/backup/` | `.mwb` Argon2id + AES-256-GCM encrypted backup export and cross-vault re-encryption restore. |
| `internal/ssh/` | Multi-hop dialer (`DialChain`), proxy dialer, host key TOFU/MITM verifier, PTY stream wrapper, keygen & `.ppk` parser, TOTP with `< 2s` window rollover guard, Windows Named Pipe / Unix SSH Agent. |
| `internal/sftp/` | SFTP service, recursive directory tree transfer (32-depth + symlink-loop guard), pause/resume/cancel, conflict actions, POSIX quoting. |
| `internal/tunnel/` | Port forwarding lifecycle (`-L`, `-R`, `-D` SOCKS5) with active connection & throughput counters. |
| `internal/monitor/` | Remote SSH POSIX telemetry poller (`poller.go`) and zero-CGO local host telemetry (`local_windows.go`, `local_other.go`). |
| `internal/ui/theme/` | Visual tokens (`tokens.go`: 「曜石与原铝悬浮画板台」 Dark/Light palettes, SVG icons, font stacks) and unified motion presets (`motion.go`). |
| `internal/ui/workspace/` | Main desktop workbench: `controller.go` (state & workers), `views.go` (layout, sidebar, hub, session, SFTP, editor), `modals.go` (all dialogs including Server Info), `primitives.go` (switches, toasts, help popovers, pull-to-refresh), `panetree.go` (N-ary split tree), `terminal_hooks.go` (paste/upload/OSC52), `window_tray.go` (tray & detached windows), `workspace_test.go`. |
| `docs/PRODUCT_AND_UI_PLAN.md` | Full product planning, feature catalog, UI specification, and engineering blueprint. |

---

## 3. Build, Test & Verification Commands

### Pure-Go Build Rules (CRITICAL)

1. Always build with **`CGO_ENABLED=0`**.
2. **NEVER pass `-trimpath`** when invoking plain `go build` on `cmd/mewossh`: `mygo`'s `sqlitecore_native.go` resolves cached native prebuilts via `runtime.Caller(0)` + `filepath.IsAbs`.

### Commands (Windows PowerShell)

```powershell
# Static analysis & full test suite (all packages including headless ui.NewTester)
$env:CGO_ENABLED="0"
go vet ./...
go test -v ./internal/... ./cmd/...

# Build production Windows GUI binary
$env:CGO_ENABLED="0"
go build -ldflags="-H=windowsgui" -o "bin\mewossh.exe" ./cmd/mewossh

# Build standalone UI gallery
$env:CGO_ENABLED="0"
go build -ldflags="-H=windowsgui" -o "bin\mewossh-gallery.exe" ./cmd/ui-gallery

# Capture real GPU verification screenshots (use Start-Process -Wait for windowsgui binaries)
Start-Process -FilePath ".\bin\mewossh.exe" -ArgumentList @("--local-shell", "--smoke-scene", "default", "--smoke-shot", "out-session.png") -Wait
Start-Process -FilePath ".\bin\mewossh.exe" -ArgumentList @("--local-shell", "--smoke-scene", "server-info", "--smoke-shot", "out-server-info.png") -Wait
Start-Process -FilePath ".\bin\mewossh.exe" -ArgumentList @("--smoke-scene", "settings", "--smoke-shot", "out-settings.png") -Wait
```

---

## 4. Non-Negotiable Engineering & UI Invariants

### Typography
- Global font is unified to **HarmonyOS Sans** (`assets/fonts.go` embeds `HarmonyOS_Sans_SC_{Regular,Medium,Bold}.ttf`).
- Both `theme.UIFont` and `theme.MonoFont` must lead with `HarmonyOS Sans`.
- `terminal.Font` must retain `CellWidth: 0.58`, `LineHeight: 1.35`, and `Features: []string{"tnum"}` so CJK-capable `HarmonyOS Sans` renders crisp, natural-width ASCII terminal columns in `libghostty-vt`.

### Motion, Feedback & Controls
- Reuse unified timing and transition builders in `internal/ui/theme/motion.go` (`DurMicro 130ms`, `DurNormal 190ms`, `DurSurface 240ms`, `TransSurface`, `TransPage`, `TransModalPanel`, `TransPopover`, `TransListItem`, `TransCollapseVertical`).
- Every async action (connect, refresh, save, import, export, delete, tunnel toggle) must emit visible loading/success/error feedback (`Spinner` / `PushToast` / `FinishToast`).
- Use `renderToggleSwitch` / `renderMicroPillSwitch` (`primitives.go`) for boolean toggles — never revert to flat dark-knob micro-pills.
- Wrap animated `ContentTransition{Numeric: true}` rows with `.Clip()` so rolling digits never bleed outside row bounds.

### `mygo/ui` Programming Conventions
- Always pass stable keys via `u.Key(...)` **before** constructing stateful widgets (e.g., `terminal.View(u.Key("term-"+leaf.ID), leaf.Term)`), never call `.Key(...)` after state reads.
- Position floating overlays with `.Absolute()` (not `.Position(...)`).
- Never perform blocking I/O (SSH dial, SFTP transfer, disk reads, Argon2id/keygen) on the UI goroutine; run in a worker goroutine and apply state mutations back via `c.PostUI(func() { ... })`.
- Protect shared background sampling state with mutexes (`SessionTab.MetricMu`, `Controller.TransfersMu`, `Controller.standaloneMu`).

### Layout, Copy & Sidebar Contract
- Keep main views concise; move secondary help explanations into `?` popovers (`renderHelpPopoverBtn`).
- Do **not** add placeholder or dead navigation entries to the sidebar.
- **Hub sidebar**: Pin the `状态` card (`保险箱` / `密钥` / `活跃隧道`) at the bottom-left (`hub-bottom-status`).
- **Session sidebar**: Pin the switchable `性能占用` (`核心` / `存储` / `网络`) card at the bottom-left, with the clickable `服务器信息` card directly underneath it at the very bottom opening `renderServerInfoModal`.
- **Key Vault**: Preserve drag-and-drop private key import (`FileDragOver` highlight, drag-leave restore, format/size validation, encrypted key passphrase modal, auto-refresh).

### Security & Privacy
- Never log decrypted private keys, passphrases, passwords, or TOTP seeds; sanitize error strings with `vault.SanitizeLogText`.
- All rendered IPs, endpoints, hostnames, and forward routes must respect `c.PrivacyMask` via `vault.RedactDisplay` / `c.maskEndpoint`.
- When modifying UI views or modals, update and run `internal/ui/workspace/workspace_test.go` to verify zero duplicate-key panics, layout geometry, drag-and-drop import, and zero privacy leaks.
