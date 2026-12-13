package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mewossh/internal/backup"
	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (c *Controller) renderAllModals(u *ui.Context, p theme.Palette) {
	settingsMounted := c.SettingsOpen
	// The backdrop owns the exit fade. Reset the root spring as soon as the
	// panel unmounts so closing it doesn't keep rebuilding the workspace.
	const settingsMotion = "settings-modal-open"
	var settingsOpenProg float32
	if settingsMounted && !c.backdropPreviewActive() {
		spring := theme.AnimSettingsSpring.Spring
		spring.Duration = 270 * time.Millisecond
		settingsOpenProg = u.Root().Spring(settingsMotion, 1, spring)
	} else {
		u.Root().Jump(settingsMotion, 0)
	}
	if settingsMounted {
		c.renderSettingsModal(u, p, settingsOpenProg)
		if c.shortcutEdit.open {
			c.renderShortcutEditor(u, p)
		}
	} else {
		c.settingsOpenFromTopBar = false
		c.mcpPageVisible = false
	}
	if c.CmdPaletteOpen {
		c.renderCommandPaletteModal(u, p)
	}
	if c.HostModalOpen {
		c.renderHostFormModal(u, p)
	}
	c.renderSnippetsDialog(u, p, nil)
	RenderMultiImportModal(u, &c.MultiImport, MultiImportCallbacks{
		Palette:         p,
		PrivacyMask:     c.PrivacyMask,
		OnPickFile:      func(kind core.ImportSourceKind) { c.PickMultiImportSource(kind, false) },
		OnPickDirectory: func(kind core.ImportSourceKind) { c.PickMultiImportSource(kind, true) },
		OnScanLocalSSH:  c.ScanLocalSSHConfigIntoMultiImport,
		OnConfirmImport: c.ConfirmMultiImportAsync,
	})
	if c.PendingHostKey != nil && tabUsesMainWindow(c.PendingHostKey.Tab) {
		c.renderPendingHostKeyModal(u, p)
	}
	if c.PendingAuth != nil && tabUsesMainWindow(c.PendingAuth.Tab) {
		c.renderPendingAuthModal(u, p)
	}
	if c.PendingConflict != nil && tabUsesMainWindow(c.PendingConflict.Tab) {
		c.renderConflictModal(u, p)
	}
	if c.PendingPaste != nil && tabUsesMainWindow(c.PendingPaste.Tab) {
		c.renderMultilinePasteModal(u, p)
	}
	var resolveSync func(string, string)
	var resolveAllSync func(string)
	if c.SyncSettings.SyncUnlocked && !c.SyncSettings.controlsBusy() {
		resolveSync = c.ResolveSyncConflictAsync
		resolveAllSync = c.requestResolveAllSyncConflicts
	}
	RenderSyncConflictModal(u, &c.SyncConflict, SyncConflictCallbacks{
		Palette: p, PrivacyMask: c.PrivacyMask, OnResolve: resolveSync, OnResolveAll: resolveAllSync,
		OnClose: func() {
			if c.SyncConflict.BusyID == "" {
				c.SyncConflict.ErrorMsg = ""
			}
		},
	})
	if c.ClosePromptOpen {
		c.renderClosePromptModal(u, p)
	}
	if c.PendingCloseGuard != nil {
		renderCloseGuardModal(u, p, &c.PendingCloseGuard)
	}
	if c.ImportModalOpen {
		c.renderSSHConfigImportModal(u, p)
	}
	if c.KeyModal.Open {
		c.renderKeyModal(u, p)
	}
	c.renderKeyGroupModals(u, p)
	if c.TunnelModal.Open {
		c.renderNewTunnelModal(u, p)
	}
	if c.ProxyModal.Open {
		c.renderProxyModal(u, p)
	}
	if c.FolderModal.Open {
		c.renderFolderModal(u, p)
	}
	if c.BackupModal.Open {
		c.renderBackupModal(u, p)
	}
	if c.libraryDialog.open && tabUsesMainWindow(c.libraryDialog.tab) {
		c.renderLibrary(u, p)
	}
	if c.tail != nil && tabUsesMainWindow(c.tail.tab) {
		c.renderTail(u, p)
	}
	if st := c.remoteSearch; st != nil && st.open && tabUsesMainWindow(st.tab) {
		c.renderRemoteSearch(u, p)
	}
	if c.SFTPPromptModal != nil && c.SFTPPromptModal.Open && tabUsesMainWindow(c.SFTPPromptModal.Tab) {
		c.renderSFTPPromptModal(u, p)
	}
	if c.ChmodModal.Open && tabUsesMainWindow(c.ChmodModal.Tab) {
		c.renderChmodModal(u, p)
	}
	if c.ServerInfoModalOpen {
		c.renderServerInfoModal(u, p)
	}
	if !settingsMounted && !c.SettingsOpen {
		c.RenderAuthModalOverlay(u, p)
	}
	if c.syncAutoQueued {
		c.runQueuedAutoSync()
	}
}

func (c *Controller) renderSnippetsDialog(u *ui.Context, p theme.Palette, owner *SessionTab) {
	if !c.SnippetDrawer.Open || c.snippetsWindowOwner() != owner {
		return
	}
	active := owner
	if active == nil {
		active = c.ActiveSession()
	}
	RenderSnippetsModal(u, &c.SnippetDrawer, SnippetPanelCallbacks{
		Palette: p, ToggleShortcut: c.shortcut("Ctrl+J"), Snippets: c.Snippets, Targets: c.snippetTargets(active),
		OnSave: c.SaveSnippetAsync, OnDelete: c.DeleteSnippetAsync, OnExecute: c.ExecuteSnippetOnSessions,
		OnToggleFavorite: c.ToggleSnippetFavoriteAsync,
		OnClose:          func() { c.snippetOwner = nil },
	})
}

// --- Command Palette (Ctrl+K, Clean Prefix Filter) ---

type cmdItem struct {
	kind     string
	title    string
	subtitle string
	hint     string
	icon     *ui.SVG
	run      func()
}

func (c *Controller) buildPaletteList() []cmdItem {
	var out []cmdItem
	q := strings.ToLower(strings.TrimSpace(c.CmdPaletteQuery))
	match := func(kind, title, sub string) bool {
		if q == "" {
			return true
		}
		if strings.HasPrefix(q, "@") {
			return kind == trUI("主机") && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ":") {
			return kind == trUI("转发") && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ">") {
			return kind == trUI("指令") && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		return strings.Contains(strings.ToLower(kind+" "+title+" "+sub), q)
	}

	for _, cn := range c.Connections {
		conn := cn
		group := displayGroup(conn.GroupName)
		if c.PrivacyMask {
			group = redactEndpointLabel(group, conn.Username, strings.Trim(conn.Host, "[]"))
		}
		sub := c.maskEndpoint(conn.Username, conn.Host, conn.Port) + " · " + group
		if match(trUI("主机"), conn.Name, sub) {
			out = append(out, cmdItem{
				kind: trUI("主机"), title: trUI("连接 ") + c.displayConnectionName(conn), subtitle: sub, hint: "SSH",
				run: func() { c.ConnectSSH(conn) },
			})
		}
	}

	for _, pf := range c.ForwardRules {
		rule := pf
		st := c.Tunnels.Stats(rule.ID)
		h := trUI("已停止")
		if st.Active {
			h = trUI("运行中")
		}
		if match(trUI("转发"), rule.Name, fmt.Sprintf(":%d", rule.BindPort)) {
			name, bind, target := rule.Name, rule.BindAddr, rule.TargetHost
			if c.PrivacyMask {
				name = redactEndpointLabel(name, "", strings.Trim(target, "[]"))
				bind, target = displayHost(bind, true), displayHost(target, true)
			}
			out = append(out, cmdItem{
				kind: trUI("转发"), title: fmt.Sprintf("-%s %s", rule.Kind, name),
				subtitle: fmt.Sprintf("%s:%d → %s:%d", bind, rule.BindPort, target, rule.TargetPort),
				hint:     h,
				run:      func() { c.ToggleTunnelRule(rule) },
			})
		}
	}

	sys := []cmdItem{
		{kind: trUI("指令"), title: trUI("工作区"), subtitle: "Workspaces", hint: "Ctrl+Shift+W", run: func() { c.openLibrary(nil) }},
		{kind: trUI("指令"), title: trUI("打开本机终端"), subtitle: "PowerShell / Shell", hint: "Ctrl+T", run: func() { c.OpenLocalShellTab() }},
		{kind: trUI("指令"), title: trUI("新建 SSH 主机"), subtitle: trUI("添加远程连接"), hint: "Ctrl+N", run: func() { c.OpenNewHostModal() }},
		{kind: trUI("指令"), title: trUI("打开命令片段库"), subtitle: "Snippet", hint: "Ctrl+J", run: c.OpenSnippetsModal},
		{kind: trUI("指令"), title: trUI("多客户端主机导入 (FinalShell / Xshell / Termius / PuTTY)"), subtitle: trUI("选择文件或目录"), hint: "Import", run: c.OpenMultiImportModal},
		{kind: trUI("指令"), title: trUI("导入 ~/.ssh/config"), subtitle: trUI("扫描本机 SSH 配置"), hint: "Import", run: func() { c.ScanLocalSSHConfig() }},
		{kind: trUI("指令"), title: trUI("导出加密备份 (.mwb)"), subtitle: trUI("打包主机与密钥"), hint: "Backup", run: func() { c.BackupModal = BackupModalState{Open: true, IsImport: false} }},
		{kind: trUI("指令"), title: trUI("恢复加密备份 (.mwb)"), subtitle: trUI("导入备份文件"), hint: "Restore", run: func() { c.BackupModal = BackupModalState{Open: true, IsImport: true} }},
		{kind: trUI("指令"), title: trUI("切换深浅主题"), subtitle: trUI("深色 / 浅色"), hint: "Theme", run: func() { c.SetDarkMode(false, !c.isDark()) }},
		{kind: trUI("指令"), title: trUI("切换隐私脱敏"), subtitle: trUI("隐藏 IP 与用户名"), hint: "Privacy", run: func() { c.SetPrivacyMask(!c.PrivacyMask) }},
		{kind: trUI("指令"), title: trUI("密钥与凭据"), subtitle: trUI("管理私钥与指纹"), hint: "Vault", run: func() { c.SwitchActiveTab(0); c.SwitchHubSection(1) }},
	}
	if tab := c.ActiveSession(); tab != nil && tabUsesMainWindow(tab) {
		sys = append(sys, cmdItem{kind: trUI("指令"), title: trUI("切换专注模式"), subtitle: trUI("收起侧栏与命令栏"), hint: "Ctrl+Shift+Z", run: c.toggleFocusMode})
	}
	sys = append(sys,
		cmdItem{kind: trUI("指令"), title: trUI("打开 MCP 与审计"), subtitle: trUI("管理本地 MCP 服务、权限与操作审计"), icon: theme.IconShield, run: c.OpenMCPSettingsPage},
		cmdItem{kind: trUI("指令"), title: trUI("一键导入 MCP 到 Agent"), subtitle: trUI("自动写入 Claude / Codex / Cursor / Windsurf 等客户端配置"), icon: theme.IconShield, run: c.OpenMCPClientImportPage},
		cmdItem{kind: trUI("指令"), title: trUI("账号与云端同步"), subtitle: "Sync", hint: "Sync", run: c.OpenSyncSettingsPage},
		cmdItem{kind: trUI("指令"), title: trUI("立即云端同步"), subtitle: "Sync", hint: "Sync", run: c.SyncNowAsync},
	)
	if c.SyncSettings.ConflictCount > 0 {
		sys = append(sys, cmdItem{kind: trUI("指令"), title: trUI("处理同步冲突"), subtitle: "Sync", hint: "Sync", run: c.OpenSyncConflictsModal})
	}
	for _, it := range sys {
		it.hint = c.shortcut(it.hint)
		if match(it.kind, it.title, it.subtitle) {
			out = append(out, it)
		}
	}
	return out
}

func (c *Controller) renderCommandPaletteModal(u *ui.Context, p theme.Palette) {
	items := c.buildPaletteList()
	if c.CmdPaletteCursor >= len(items) {
		c.CmdPaletteCursor = max(0, len(items)-1)
	}

	renderModalShell(u.Key("command-palette-modal"), p, &c.CmdPaletteOpen, 540, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 16).Gap(10).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(14.5).TextColor(p.TextSecondary)
					ui.TextInputBase(u.Key("ws-cp-in"), &c.CmdPaletteQuery).
						Placeholder(trUI("搜索主机（@）、转发（:）或指令（>）")).
						PlaceholderColor(p.TextMuted).Grow(1).AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyDown:
								if c.CmdPaletteCursor+1 < len(items) {
									c.CmdPaletteCursor++
								}
								return true
							case ui.KeyUp:
								if c.CmdPaletteCursor > 0 {
									c.CmdPaletteCursor--
								}
								return true
							case ui.KeyEnter:
								if c.CmdPaletteCursor >= 0 && c.CmdPaletteCursor < len(items) {
									fn := items[c.CmdPaletteCursor].run
									c.CmdPaletteOpen = false
									c.CmdPaletteQuery = ""
									if fn != nil {
										fn()
									}
								}
								return true
							}
							return false
						})
					if closeButton(u, p, "command-close", trUI("关闭搜索"), 28).Clicked() {
						c.CmdPaletteOpen = false
						c.CmdPaletteQuery = ""
					}
				})

			ui.Row(u).Padding(8, 14).Background(p.Island).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					tags := []string{"", "@", ":", ">"}
					labels := []string{trUI("全部"), trUI("@ 主机"), trUI(": 转发"), trUI("> 指令")}
					actIdx := 0
					tr := strings.TrimSpace(c.CmdPaletteQuery)
					for i, tg := range tags {
						if tg != "" && strings.HasPrefix(tr, tg) {
							actIdx = i
						}
					}
					renderSegmentedPills(u, p, "ws-cp-seg", labels, actIdx, func(idx int) {
						c.CmdPaletteQuery = tags[idx]
						c.CmdPaletteCursor = 0
					})
				})

			ui.Scroll(u).MaxHeight(320).FillWidth().Children(func() {
				ui.Column(u).Padding(6).Gap(2).FillWidth().Children(func() {
					limit := min(len(items), 12)
					for i := 0; i < limit; i++ {
						idx := i
						it := items[idx]
						sel := c.CmdPaletteCursor == idx
						row := ui.ButtonBase(u.Key(fmt.Sprintf("ws-cp-r-%d", idx))).
							Height(38).Padding(0, 11).Gap(10).Radius(8).FillWidth().AlignItems(ui.Center).
							Transition(theme.TransListItem(idx))
						if sel {
							row.Background(p.RowSelect)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							if it.icon != nil {
								ui.Row(u).Width(32).Shrink(0).AlignItems(ui.Center).Children(func() {
									ui.Icon(u, it.icon).FontSize(15).TextColor(p.TextSecondary)
								})
							} else {
								ui.Text(u, it.kind).Width(32).FontSize(10.5).FontWeight(500).TextColor(p.TextMuted)
							}
							ui.Column(u).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(u, it.title).FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
								ui.Text(u, it.subtitle).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
							})
							if it.hint != "" {
								hCol := p.TextMuted
								if it.hint == trUI("运行中") {
									hCol = p.Live
								}
								ui.Text(u, it.hint).Font(theme.ContextMono(u)).FontSize(11).TextColor(hCol)
							}
						})
						if row.Clicked() {
							fn := it.run
							c.CmdPaletteOpen = false
							c.CmdPaletteQuery = ""
							if fn != nil {
								fn()
							}
						}
					}
				})
			})
		})
	})
}

// --- New / Edit Host Modal (Concise Labels + Async Handshake Spinner) ---

// An empty group uses the translated placeholder; storage supplies the
// same built-in group ID in either language.
func hostFormGroup(name string) string {
	if desktopEnglish.Load() && name == "默认分组" {
		return ""
	}
	return name
}

func (c *Controller) OpenNewHostModal() {
	defKey := ""
	if len(c.SSHKeys) > 0 {
		defKey = c.SSHKeys[0].ID
	}
	authIdx := 1
	if defKey != "" {
		authIdx = 0
	}
	c.HostForm = HostFormState{
		FolderID:      c.ActiveFolderID,
		Group:         hostFormGroup("默认分组"),
		Port:          "22",
		User:          "root",
		AuthTypeIdx:   authIdx,
		SelectedKeyID: defKey,
		KeepAlive:     true,
	}

	c.HostModalOpen = true
}

func (c *Controller) OpenEditHostModal(cn core.Connection) {
	aIdx := 0
	if cn.AuthType == core.AuthPassword {
		aIdx = 1
	} else if cn.AuthType == core.AuthAgent {
		aIdx = 2
	}
	c.HostForm = HostFormState{
		EditingID:     cn.ID,
		FolderID:      cn.FolderID,
		Name:          cn.Name,
		Group:         hostFormGroup(cn.GroupName),
		TagsInput:     strings.Join(cn.Tags, ", "),
		Favorite:      cn.Favorite,
		Host:          cn.Host,
		Port:          fmt.Sprintf("%d", cn.Port),
		User:          cn.Username,
		AuthTypeIdx:   aIdx,
		SelectedKeyID: cn.KeyID,
		JumpHost:      strings.Join(cn.JumpChain, ","),
		ProxyID:       cn.ProxyID,
		InitialDir:    cn.InitialDir,
		KeepAlive:     cn.KeepAliveSec > 0,
		LegacyCrypto:  cn.AllowLegacyCrypto,
		AllowMCP:      cn.AllowMCP,
		MonitorOff:    !cn.MonitorEnabled,
	}

	c.HostModalOpen = true
}

func (c *Controller) renderHostFormModal(u *ui.Context, p theme.Palette) {
	heading := trUI("新建主机")
	if c.HostForm.EditingID != "" {
		heading = trUI("编辑主机")
	}

	busy := c.HostForm.Saving || c.HostForm.Testing
	open := &c.HostModalOpen
	if busy {
		stayOpen := true
		open = &stayOpen
	}
	renderModalShell(u, p, open, 540, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, heading).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "hf-x", trUI("关闭主机设置"), 28).Disabled(busy)
					if xBtn.Clicked() {
						c.HostModalOpen = false
					}
				})

			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				renderSegmentedPills(u, p, "ws-hf-tab", []string{
					trUI("连接"),
					trUI("跳板与代理"),
					trUI("高级"),
				}, c.HostForm.Tab, func(idx int) {
					if !busy {
						c.HostForm.Tab = idx
					}
				})
			})

			renderDialogBody(u, "host-fields", 162, func() {
				ui.Column(u.Key(fmt.Sprintf("hf-body-%d", c.HostForm.Tab))).Disabled(busy).Padding(14, 20).Gap(12).FillWidth().
					Transition(theme.TransPage(0)).Children(func() {
					switch c.HostForm.Tab {
					case 0:
						ui.Row(u).Gap(12).FillWidth().Children(func() {
							ui.Column(u).Grow(2).Children(func() {
								renderFormInputRow(u, p, "hf-name", trUI("名称"), "prod-api-01", &c.HostForm.Name, true)
							})
							ui.Column(u).Grow(1).Children(func() {
								renderFormInputRow(u, p, "hf-grp", trUI("分组"), trUI("默认分组"), &c.HostForm.Group, false)
							})
						})
						compact := compactWorkspace(u)
						if compact {
							c.renderHostAddressInput(u, p)
						}
						ui.Row(u).Gap(12).FillWidth().Children(func() {
							if !compact {
								c.renderHostAddressInput(u, p)
							}
							ui.Column(u).Width(88).Children(func() {
								renderFormInputRow(u, p, "hf-port", trUI("端口"), "22", &c.HostForm.Port, true)
							})
							user := ui.Column(u).Width(120)
							if compact {
								user.Grow(1)
							}
							user.Children(func() {
								renderFormInputRow(u, p, "hf-user", trUI("用户名"), "root", &c.HostForm.User, true)
							})
						})
						ui.Column(u).Gap(5).FillWidth().Children(func() {
							ui.Text(u, trUI("认证方式")).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
							renderSegmentedPills(u, p, "hf-auth", []string{trUI("SSH 密钥"), trUI("密码"), "SSH Agent"}, c.HostForm.AuthTypeIdx, func(idx int) {
								c.HostForm.AuthTypeIdx = idx
							})
						})

						if c.HostForm.AuthTypeIdx == 0 {
							keyLabel := trUI("未选择密钥（点击创建或导入）")
							for _, k := range c.SSHKeys {
								if k.ID == c.HostForm.SelectedKeyID {
									keyLabel = k.Name + " (" + k.Algorithm + ")"
									break
								}
							}
							kBtn := applyPressMicro(u, ui.ButtonBase(u.Key("hf-key-cycle")).Height(36).Padding(0, 12).Radius(8).
								Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center))
							kBtn.Children(func() {
								ui.Icon(u, theme.IconKey).FontSize(13).TextColor(p.TextSecondary).MarginRight(8)
								ui.Text(u, keyLabel).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
								ui.Text(u, trUI("切换 ▾")).FontSize(11.5).TextColor(p.TextSecondary)
							})
							if kBtn.Clicked() {
								if len(c.SSHKeys) == 0 {

									c.KeyModal = KeyModalState{Open: true, ModeIdx: 0, Name: "mewossh-ed25519"}
								} else {
									next := c.SSHKeys[0].ID
									for i, k := range c.SSHKeys {
										if k.ID == c.HostForm.SelectedKeyID {
											next = c.SSHKeys[(i+1)%len(c.SSHKeys)].ID
											break
										}
									}
									c.HostForm.SelectedKeyID = next
								}
							}
						} else if c.HostForm.AuthTypeIdx == 1 {
							ph := trUI("输入登录密码")
							for _, conn := range c.Connections {
								if conn.ID == c.HostForm.EditingID && conn.CredentialSecretID != "" {
									ph = trUI("留空保留已保存密码")
									break
								}
							}
							renderCredentialInput(u, p, "hf-pw", trUI("密码"), ph, &c.HostForm.PasswordInput)
						}

					case 1:
						renderFormInputRow(u, p, "hf-jump", trUI("跳板链 ProxyJump"), trUI("bastion 或 user@ip:22"), &c.HostForm.JumpHost, true)
						prxLabel := trUI("直连（无前置代理）")
						for _, prx := range c.Proxies {
							if prx.ID == c.HostForm.ProxyID {
								prxLabel = fmt.Sprintf("%s (%s://%s:%d)", prx.Name, prx.Protocol, prx.Host, prx.Port)
								break
							}
						}
						pBtn := applyPressMicro(u, ui.ButtonBase(u.Key("hf-proxy-cycle")).Height(36).Padding(0, 12).Radius(8).
							Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center))
						pBtn.Children(func() {
							ui.Icon(u, theme.IconRoute).FontSize(13).TextColor(p.TextSecondary).MarginRight(8)
							ui.Text(u, prxLabel).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
							ui.Text(u, trUI("切换 ▾")).FontSize(11.5).TextColor(p.TextSecondary)
						})
						if pBtn.Clicked() {
							if len(c.Proxies) == 0 {

								c.ProxyModal = ProxyDraft{Open: true, Name: "Local-SOCKS5", Host: "127.0.0.1", Port: "7890"}
							} else if c.HostForm.ProxyID == "" {
								c.HostForm.ProxyID = c.Proxies[0].ID
							} else {
								next := ""
								for i, prx := range c.Proxies {
									if prx.ID == c.HostForm.ProxyID {
										if i+1 < len(c.Proxies) {
											next = c.Proxies[i+1].ID
										}
										break
									}
								}
								c.HostForm.ProxyID = next
							}
						}

					case 2:
						ui.Row(u).Gap(12).FillWidth().Children(func() {
							ui.Column(u).Grow(1).Children(func() {
								renderFormInputRow(u, p, "hf-dir", trUI("初始目录"), "/etc/nginx", &c.HostForm.InitialDir, true)
							})
							ui.Column(u).Grow(1).Children(func() {
								renderFormInputRow(u, p, "hf-tags", trUI("标签"), "k8s, gateway", &c.HostForm.TagsInput, true)
							})
						})
						renderCredentialInput(u, p, "hf-totp", trUI("TOTP 密钥"), trUI("Base32 或 otpauth://"), &c.HostForm.TOTPSeedInput)
						renderPrefSwitchCompact(u, p, "hf-fav", trUI("置顶收藏"), c.HostForm.Favorite, func() {
							c.HostForm.Favorite = !c.HostForm.Favorite
						})
						renderPrefSwitchCompact(u, p, "hf-monitor", trUI("自动采集性能数据"), !c.HostForm.MonitorOff, func() { c.HostForm.MonitorOff = !c.HostForm.MonitorOff })
						renderPrefSwitchCompact(u, p, "hf-keepalive", trUI("SSH 保活"), c.HostForm.KeepAlive, func() {
							c.HostForm.KeepAlive = !c.HostForm.KeepAlive
						})
						renderPrefSwitchCompact(u, p, "hf-legacy", trUI("兼容旧版加密算法 (ssh-rsa)"), c.HostForm.LegacyCrypto, func() {
							c.HostForm.LegacyCrypto = !c.HostForm.LegacyCrypto
						})
						renderPrefSwitchCompact(u, p, "hf-allow-mcp", trUI("允许 MCP 访问此会话"), c.HostForm.AllowMCP, func() {
							c.HostForm.AllowMCP = !c.HostForm.AllowMCP
						})
					}
				})

			})
			if v := c.HostForm.TestMsg; v != "" {
				ink := p.Vermilion
				if c.HostForm.TestOK {
					ink = p.Live
				}
				ui.Text(u, v).Padding(0, 18, 8, 18).FontSize(11.5).TextColor(ink).
					SingleLine().Ellipsis("…").Tooltip(v)
			}
			ui.Row(u).Height(controlSize(u, 52)+8).Padding(0, 14).Gap(6).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					test := trUI("测试连接")
					if c.HostForm.Testing {
						test = trUI("测试中…")
					}
					if assetAction(u, p, "hf-test", test, false, false, busy).Clicked() {
						c.runHostFormAction(true, false)
					}
					if assetAction(u, p, "hf-save-conn", trUI("保存并连接"), false, false, busy).Clicked() {
						c.runHostFormAction(false, true)
					}
					save := trUI("保存")
					if c.HostForm.Saving {
						save = trUI("保存中…")
					}
					if assetAction(u, p, "hf-save", save, true, false, busy).Clicked() {
						c.runHostFormAction(false, false)
					}
				})
		})
	}, heading)
	if !c.HostModalOpen {
		c.HostForm = HostFormState{}
	}
}

// --- Live Blocking Host Key TOFU / MITM Blocker Modal (UI-OV-02) ---

func (c *Controller) renderPendingHostKeyModal(u *ui.Context, p theme.Palette) {
	dlg := c.PendingHostKey
	if dlg == nil {
		return
	}
	open := true
	renderModalShell(u, p, &open, 520, func() {
		pr := dlg.Prompt
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ic := theme.IconShield
					col := p.Live
					heading := trUI("确认主机指纹")
					if pr.Mismatch {
						ic = theme.IconAlert
						col = p.Vermilion
						heading = trUI("警告 · 主机指纹变更")
					}
					ui.Icon(u, ic).FontSize(15).TextColor(col).MarginRight(8)
					ui.Text(u, heading).FontSize(14).FontWeight(600).TextColor(col).Grow(1)
					if closeButton(u, p, "phk-x", trUI("取消连接"), 28).Clicked() {
						open = false
					}
				})

			if pr.Mismatch {
				ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
					ui.Text(u, vault.RedactDisplay(pr.HostPort, c.PrivacyMask)+trUI(" 返回的公钥与本地记录不符：")).FontSize(12).TextColor(p.TextSecondary)
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, trUI("原指纹")).FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, pr.OldFingerprint).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
					})
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.VermilionSoft).Border(1, p.Vermilion).Children(func() {
						ui.Text(u, trUI("新指纹")).FontSize(11).FontWeight(600).TextColor(p.Vermilion)
						ui.Text(u, pr.Fingerprint).Font(theme.ContextMono(u)).FontSize(12).FontWeight(600).TextColor(p.Vermilion)
					})
					ackRow := applyPressMicro(u, ui.ButtonBase(u.Key("phk-ack")).Padding(6, 8).Gap(8).Radius(7).FillWidth().AlignItems(ui.Center))
					ackRow.Children(func() {
						renderCheckSquare(u, p, dlg.RiskAck, p.Vermilion)
						ui.Text(u, trUI("确认服务器已重装或轮换密钥，覆盖旧指纹")).FontSize(11.5).TextColor(p.TextPrimary)
					})
					if ackRow.Clicked() {
						dlg.RiskAck = !dlg.RiskAck
					}
				})

				ui.Row(u).Height(52).Padding(0, 20).Gap(10).
					BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
					Children(func() {
						updBtn := applyPressMicro(u, ui.ButtonBase(u.Key("phk-upd")).Height(32).Padding(0, 13).Radius(7).Disabled(!dlg.RiskAck).AlignItems(ui.Center))
						if dlg.RiskAck {
							updBtn.Background(p.Vermilion)
						} else {
							updBtn.Background(p.SubSheet)
						}
						updBtn.Children(func() {
							fg := p.TextMuted
							if dlg.RiskAck {
								fg = ui.Hex("#FFFFFF")
							}
							ui.Text(u, trUI("更新并连接")).FontSize(12).FontWeight(600).TextColor(fg)
						})
						if updBtn.Clicked() && dlg.RiskAck {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyTrustPersist
						}

						abortBtn := applyPressMicro(u, ui.ButtonBase(u.Key("phk-abort")).Height(32).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center).AutoFocus())
						abortBtn.Children(func() { ui.Text(u, trUI("断开")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if abortBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyReject
						}
					})
			} else {
				ui.Column(u).Padding(16, 20).Gap(10).FillWidth().Children(func() {
					ui.Text(u, vault.RedactDisplay(pr.HostPort, c.PrivacyMask)).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
					ui.Column(u).Padding(11, 14).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, pr.KeyType).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.Live)
						ui.Text(u, pr.Fingerprint).Font(theme.ContextMono(u)).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
					})
				})

				ui.Row(u).Height(52).Padding(0, 20).Gap(10).
					BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
					Children(func() {
						cBtn := applyPressMicro(u, ui.ButtonBase(u.Key("phk-cancel")).Height(32).Padding(0, 13).Radius(7).AlignItems(ui.Center))
						cBtn.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextSecondary) })
						if cBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyReject
						}

						onceBtn := applyPressMicro(u, ui.ButtonBase(u.Key("phk-once")).Height(32).Padding(0, 13).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
						onceBtn.Children(func() { ui.Text(u, trUI("仅本次")).FontSize(12).TextColor(p.TextPrimary) })
						if onceBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyTrustOnce
						}

						okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("phk-trust")).Height(32).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center).AutoFocus())
						okBtn.Children(func() { ui.Text(u, trUI("信任并连接")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if okBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyTrustPersist
						}
					})
			}
		})
	})
	if !open && c.PendingHostKey == dlg {
		c.PendingHostKey = nil
		dlg.DecisionCh <- mewossh.HostKeyReject
	}
}

// --- Interactive Auth / OTP Prompt Modal (UI-OV-03) ---

func (c *Controller) renderPendingAuthModal(u *ui.Context, p theme.Palette) {
	dlg := c.PendingAuth
	if dlg == nil {
		return
	}
	open := true
	renderModalShell(u, p, &open, 420, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, trUI("身份验证 · ")+vault.RedactDisplay(dlg.HostLabel, c.PrivacyMask)).
						FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1).SingleLine()
					if closeButton(u, p, "pauth-x", trUI("取消身份验证"), 28).Clicked() {
						open = false
					}
				})
			ui.Column(u).Padding(16, 20).Gap(10).FillWidth().Children(func() {
				if dlg.Echo {
					renderFormInputRow(u, p, "pauth-in", dlg.PromptLabel, "", &dlg.InputValue, true)
				} else {
					renderCredentialInput(u, p, "pauth-in", dlg.PromptLabel, "", &dlg.InputValue)
				}
				if dlg.ConnID != "" {
					svRow := applyPressMicro(u, ui.ButtonBase(u.Key("pauth-save")).Padding(6, 8).Gap(8).Radius(6).AlignItems(ui.Center))
					svRow.Children(func() {
						renderCheckSquare(u, p, dlg.SaveToVault, p.Live)
						ui.Text(u, trUI("保存至本地保险箱")).FontSize(11.5).TextColor(p.TextSecondary)
					})
					if svRow.Clicked() {
						dlg.SaveToVault = !dlg.SaveToVault
					}
				}
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(u, ui.ButtonBase(u.Key("pauth-c")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.PendingAuth = nil
						dlg.ReplyCh <- authReply{ok: false}
					}
					okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("pauth-ok")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, trUI("确定")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if okBtn.Clicked() {
						val := dlg.InputValue
						if dlg.SaveToVault && dlg.ConnID != "" && val != "" {
							c.rememberInteractivePassword(dlg.ConnID, val)
						}
						c.PendingAuth = nil
						dlg.ReplyCh <- authReply{value: val, ok: true}
					}
				})
		})
	})
	if !open && c.PendingAuth == dlg {
		c.PendingAuth = nil
		dlg.ReplyCh <- authReply{ok: false}
	}
}

// --- SFTP File Conflict Resolution Modal (UI-OV-08) ---

func (c *Controller) renderConflictModal(u *ui.Context, p theme.Palette) {
	dlg := c.PendingConflict
	if dlg == nil {
		return
	}
	open := true
	pr := dlg.Prompt
	renderModalShell(u, p, &open, 510, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Icon(u, theme.IconAlert).FontSize(14.5).TextColor(p.Vermilion).MarginRight(8)
					ui.Text(u, trUI("文件重名冲突")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					if closeButton(u, p, "conflict-x", trUI("取消冲突处理"), 28).Clicked() {
						open = false
					}
				})

			ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
				ui.Text(u, pr.RelPath).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				ui.Row(u).Gap(10).FillWidth().Children(func() {
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, trUI("本机")).FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.LocalSize)).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.LocalMTime.Format("01-02 15:04")).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextSecondary)
					})
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, trUI("远端")).FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.RemoteSize)).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.RemoteMTime.Format("01-02 15:04")).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextSecondary)
					})
				})

				allRow := applyPressMicro(u, ui.ButtonBase(u.Key("cf-apply-all")).Padding(6, 8).Gap(8).Radius(6).AlignItems(ui.Center))
				allRow.Children(func() {
					renderCheckSquare(u, p, dlg.ApplyToAll, p.Live)
					ui.Text(u, trUI("应用到后续同名冲突")).FontSize(11.5).TextColor(p.TextSecondary)
				})
				if allRow.Clicked() {
					dlg.ApplyToAll = !dlg.ApplyToAll
				}
			})

			reply := func(act mewosftp.ConflictAction) {
				all := dlg.ApplyToAll
				c.PendingConflict = nil
				dlg.ReplyCh <- conflictReply{action: act, applyAll: all}
			}

			ui.Row(u).Height(52).Padding(0, 20).Gap(8).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					skipB := applyPressMicro(u, ui.ButtonBase(u.Key("cf-skip")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderSubtle).AlignItems(ui.Center))
					skipB.Children(func() { ui.Text(u, trUI("跳过")).FontSize(12).TextColor(p.TextSecondary) })
					if skipB.Clicked() {
						reply(mewosftp.ConflictSkip)
					}

					renB := applyPressMicro(u, ui.ButtonBase(u.Key("cf-rename")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					renB.Children(func() { ui.Text(u, trUI("重命名")).FontSize(12).TextColor(p.TextPrimary) })
					if renB.Clicked() {
						reply(mewosftp.ConflictRename)
					}

					resB := applyPressMicro(u, ui.ButtonBase(u.Key("cf-resume")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					resB.Children(func() { ui.Text(u, trUI("续传")).FontSize(12).TextColor(p.Live) })
					if resB.Clicked() {
						reply(mewosftp.ConflictResume)
					}

					owB := applyPressMicro(u, ui.ButtonBase(u.Key("cf-overwrite")).Height(31).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					owB.Children(func() { ui.Text(u, trUI("覆盖")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if owB.Clicked() {
						reply(mewosftp.ConflictOverwrite)
					}
				})
		})
	})
	if !open && c.PendingConflict == dlg {
		c.PendingConflict = nil
		dlg.ReplyCh <- conflictReply{action: mewosftp.ConflictAbort}
	}
}

// --- Multi-line Paste & Close Safety Interception Modals (UI-OV-10) ---

func (c *Controller) renderMultilinePasteModal(u *ui.Context, p theme.Palette) {
	dlg := c.PendingPaste
	if dlg == nil {
		return
	}
	open := true
	renderModalShell(u, p, &open, 500, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					col := p.TextPrimary
					title := fmt.Sprintf(trUI("确认多行粘贴 (%d 行)"), dlg.LineCount)
					if dlg.Dangerous {
						col = p.Vermilion
						title = fmt.Sprintf(trUI("高危命令预警 (%d 行)"), dlg.LineCount)
					}
					ui.Icon(u, theme.IconAlert).FontSize(14.5).TextColor(col).MarginRight(8)
					ui.Text(u, title).FontSize(14.5).FontWeight(600).TextColor(col).Grow(1)
					if closeButton(u, p, "paste-x", trUI("取消粘贴"), 28).Clicked() {
						open = false
					}
				})

			ui.Column(u).Padding(16, 20).FillWidth().Children(func() {
				preview := dlg.RawText
				if len(preview) > 600 {
					preview = preview[:600] + "\n..."
				}
				box := ui.Column(u).Padding(11, 14).Radius(8).Background(p.SubSheet).FillWidth()
				if dlg.Dangerous {
					box.Border(1, p.Vermilion)
				}
				box.Children(func() {
					ui.Text(u, preview).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary)
				})
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(u, ui.ButtonBase(u.Key("mlp-cancel")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.PendingPaste = nil
					}

					stripBtn := applyPressMicro(u, ui.ButtonBase(u.Key("mlp-strip")).Height(31).Padding(0, 13).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					stripBtn.Children(func() { ui.Text(u, trUI("去除末尾换行")).FontSize(12).TextColor(p.TextPrimary) })
					if stripBtn.Clicked() {
						clean := strings.TrimRight(dlg.RawText, "\r\n")
						term := dlg.Term
						c.PendingPaste = nil
						if term != nil {
							term.Paste(clean)
						}
					}

					rawBtn := applyPressMicro(u, ui.ButtonBase(u.Key("mlp-raw")).Height(31).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					rawBtn.Children(func() { ui.Text(u, trUI("原样粘贴")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if rawBtn.Clicked() {
						txt := dlg.RawText
						term := dlg.Term
						c.PendingPaste = nil
						if term != nil {
							term.Paste(txt)
						}
					}
				})
		})
	})
	if !open && c.PendingPaste == dlg {
		c.PendingPaste = nil
	}
}

func (c *Controller) renderClosePromptModal(u *ui.Context, p theme.Palette) {
	open := c.ClosePromptOpen
	if !open {
		return
	}
	runningXfer := c.HasRunningTransfersForSession("")
	unsaved, fileName := c.anyUnsavedEditor()
	renderModalShell(u, p, &open, 456, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Icon(u, theme.IconSidebar).FontSize(14.5).TextColor(p.Accent).MarginRight(8)
					ui.Text(u, trUI("关闭 MewoSSH")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					if closeButton(u, p, "close-prompt-x", trUI("取消关闭操作"), 28).Clicked() {
						open = false
					}
				})

			ui.Column(u).Padding(16, 20).Gap(12).FillWidth().Children(func() {
				ui.Text(u, trUI("关闭主窗口后希望如何处理？最小化到系统托盘可保持会话与端口转发在后台运行。")).
					FontSize(12.5).LineHeight(1.55).TextColor(p.TextSecondary)

				if runningXfer > 0 || unsaved {
					warn := fmt.Sprintf(trUI("当前仍有 %d 项进行中的 SFTP 传输，直接退出将会中断。"), runningXfer)
					if unsaved {
						warn = fmt.Sprintf(trUI("在线编辑器中的 %s 尚未保存，直接退出将丢失更改。"), fileName)
					}
					ui.Row(u).FillWidth().Padding(9, 12).Gap(8).Radius(8).AlignItems(ui.Center).
						Background(p.VermilionSoft).Border(1, p.Vermilion).
						Children(func() {
							ui.Icon(u, theme.IconAlert).FontSize(13.5).TextColor(p.Vermilion).Shrink(0)
							ui.Text(u, warn).FontSize(11.5).LineHeight(1.45).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
						})
				}

				remBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cp-remember")).FillWidth().Padding(8, 10).Gap(9).Radius(8).
					AlignItems(ui.Center).Justify(ui.Start).Role(ui.RoleCheckBox).Checked(c.ClosePromptRemember).
					Label(trUI("记住我的选择")))
				if remBtn.Hovered() || remBtn.FocusVisible() {
					remBtn.Background(p.Hover)
				}
				remBtn.Children(func() {
					renderCheckSquare(u, p, c.ClosePromptRemember, p.Accent)
					ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(u, trUI("记住我的选择")).FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
						ui.Text(u, trUI("之后可在「设置 → 常规」中随时修改")).FontSize(11).TextColor(p.TextMuted)
					})
				})
				if remBtn.Clicked() {
					c.ClosePromptRemember = !c.ClosePromptRemember
				}
			})

			ui.Row(u).Padding(12, 20).Gap(8).Wrap().
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cancelBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cp-cancel")).Height(32).Padding(0, 13).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center).Label(trUI("取消")))
					if cancelBtn.Hovered() || cancelBtn.FocusVisible() {
						cancelBtn.Background(p.Hover)
					}
					cancelBtn.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextPrimary).SingleLine() })
					if cancelBtn.Clicked() {
						open = false
					}

					quitBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cp-quit")).Height(32).Padding(0, 14).Radius(7).
						Border(1, p.Vermilion).AlignItems(ui.Center).Label(trUI("直接退出")))
					if quitBtn.Hovered() || quitBtn.FocusVisible() {
						quitBtn.Background(p.VermilionSoft)
					}
					quitBtn.Children(func() { ui.Text(u, trUI("直接退出")).FontSize(12).FontWeight(500).TextColor(p.Vermilion).SingleLine() })
					if quitBtn.Clicked() {
						open = false
						c.ConfirmCloseQuit(c.ClosePromptRemember, nil)
					}

					trayInk := flatSettingsPalette(p).AccentOn
					trayBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cp-tray")).Height(32).Padding(0, 15).Radius(7).
						Background(p.Accent).AlignItems(ui.Center).AutoFocus().Label(trUI("最小化到托盘")))
					trayBtn.Children(func() {
						ui.Text(u, trUI("最小化到托盘")).FontSize(12).FontWeight(600).TextColor(trayInk).SingleLine()
					})
					if trayBtn.Clicked() {
						open = false
						c.ConfirmCloseToTray(c.ClosePromptRemember, nil)
					}
				})
		})
	})
	if !open && c.ClosePromptOpen {
		c.ClosePromptOpen = false
		c.ClosePromptRemember = false
	}
}

func renderCloseGuardModal(u *ui.Context, p theme.Palette, guard **PendingCloseGuardDialog) {
	dlg := *guard
	if dlg == nil {
		return
	}
	open := true
	renderModalShell(u, p, &open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Icon(u, theme.IconAlert).FontSize(14.5).TextColor(p.Vermilion).MarginRight(8)
					ui.Text(u, dlg.Title).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					if closeButton(u, p, "close-guard-x", trUI("取消关闭操作"), 28).Clicked() {
						open = false
					}
				})
			ui.Column(u).Padding(16, 20).FillWidth().Children(func() {
				ui.Text(u, dlg.Message).FontSize(12.5).TextColor(p.TextSecondary)
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cg-cancel")).Height(31).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center).AutoFocus())
					cBtn.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextPrimary) })
					if cBtn.Clicked() {
						*guard = nil
					}

					okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("cg-confirm")).Height(31).Padding(0, 15).Radius(7).Background(p.Vermilion).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, dlg.ConfirmLabel).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")) })
					if okBtn.Clicked() {
						fn := dlg.OnConfirm
						*guard = nil
						if fn != nil {
							fn()
						}
					}
				})
		})
	})
	if !open && *guard == dlg {
		*guard = nil
	}
}

// --- ~/.ssh/config Import Modal (UI-OV-11) ---

func (c *Controller) renderSSHConfigImportModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.ImportModalOpen, 520, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, trUI("导入 ~/.ssh/config")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-imp-x", trUI("关闭 SSH 配置导入"), 28)
					if xBtn.Clicked() {
						c.ImportModalOpen = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(10).FillWidth().Children(func() {
				ui.Text(u, c.ImportSourcePath).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted)
				if len(c.ImportList) == 0 {
					ui.Row(u).Padding(18).Radius(8).Background(p.SubSheet).Justify(ui.Center).Children(func() {
						ui.Text(u, trUI("未发现可导入主机")).FontSize(12).TextColor(p.TextMuted)
					})
				} else {
					ui.Scroll(u).MaxHeight(260).FillWidth().Children(func() {
						ui.Column(u).Gap(4).FillWidth().Children(func() {
							for i := range c.ImportList {
								idx := i
								cand := &c.ImportList[idx]
								row := applyPressMicro(u, ui.ButtonBase(u.Key(fmt.Sprintf("ws-imp-%d", idx))).
									Height(38).Padding(0, 12).Gap(10).Radius(8).Background(p.SubSheet).FillWidth().AlignItems(ui.Center))
								row.Children(func() {
									renderCheckSquare(u, p, cand.Selected, p.Live)
									ui.Text(u, cand.Host.Alias).Width(150).Font(theme.ContextMono(u)).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
									ui.Text(u, fmt.Sprintf("%s@%s:%d", cand.Host.User, cand.Host.HostName, cand.Host.Port)).
										Grow(1).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
								})
								if row.Clicked() {
									cand.Selected = !cand.Selected
								}
							}
						})
					})
				}
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(u, ui.ButtonBase(u.Key("ws-imp-c")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, trUI("关闭")).FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.ImportModalOpen = false
					}

					if len(c.ImportList) > 0 {
						okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("ws-imp-ok")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
						okBtn.Children(func() { ui.Text(u, trUI("导入所选")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if okBtn.Clicked() {
							candidates, folderID := slices.Clone(c.ImportList), c.ActiveFolderID
							c.ImportModalOpen = false
							tid := c.PushToast(ToastLoading, trUI("正在导入主机…"))
							go func() {
								ctx := context.Background()
								added, updated := 0, 0
								for _, cand := range candidates {
									if !cand.Selected {
										continue
									}
									h := cand.Host
									var keyID string
									if h.IdentityFile != "" {
										if raw, err := os.ReadFile(h.IdentityFile); err == nil {
											keyID = c.ImportPrivateKeyBytes(h.Alias+"-key", raw, nil)
											clear(raw)
										}
									}
									auth := core.AuthAgent
									if keyID != "" {
										auth = core.AuthKey
									}
									_, isNew, err := c.Store.UpsertImportedConnection(ctx, core.Connection{
										FolderID:       folderID,
										GroupName:      "SSH Config",
										Name:           h.Alias,
										Host:           h.HostName,
										Port:           h.Port,
										Username:       h.User,
										AuthType:       auth,
										KeyID:          keyID,
										JumpChain:      h.ProxyJump,
										KeepAliveSec:   15,
										MonitorEnabled: true,
									})
									if err == nil {
										if isNew {
											added++
										} else {
											updated++
										}
									}
								}
								rows, err := c.Store.ListConnections(ctx)
								c.PostUI(func() {
									if err != nil {
										c.FinishToast(tid, ToastError, trUI("刷新主机列表失败"))
										return
									}
									c.applyHostCatalog(rows, c.SSHKeys)
									c.RefreshTrayMenu()
									c.FinishToast(tid, ToastSuccess, fmt.Sprintf(trUI("导入完成：新增 %d，更新 %d"), added, updated))
								})
							}()

						}
					}
				})
		})
	})
}

func (c *Controller) renderHostAddressInput(u *ui.Context, p theme.Palette) {
	field := ui.Column(u.Key("host-address-field")).Grow(1).MinWidth(0)
	paste := ui.Local(field, "paste", func() string { return "" })
	field.Children(func() {
		form := &c.HostForm
		in := renderFormInputRow(u, p, "host-addr", trUI("主机地址"), trUI("IP、域名，或粘贴 ssh user@host -p 2222"), &form.Host, true).
			OnPaste(func(raw string) bool { return form.splitHostAddressPaste(raw, paste) })
		// MyGo applies paste before constructing the input. Replace the
		// complete address through the editor so it keeps the parsed host.
		if *paste != "" {
			in.ReplaceText(0, len(form.Host), *paste)
			*paste = ""
		}
	})
}

// --- Key Generation & Drag/Paste Import Modal (UI-OV-05) ---

func (c *Controller) ImportPrivateKeyBytes(name string, raw []byte, passphrase []byte) string {
	return c.importPrivateKeyInGroup(name, "", raw, passphrase)
}

func (c *Controller) importPrivateKeyInGroup(name, groupID string, raw []byte, passphrase []byte) string {
	if vErr := ValidatePrivateKeyCandidate(raw); vErr != nil {
		c.PostUI(func() {
			c.KeyModal.Busy = false
			if c.KeyModal.Open {
				c.KeyModal.ErrorMsg = vErr.Error()
			}
			c.PushToast(ToastError, vErr.Error())
		})
		return ""
	}

	_, pubLine, fp, bits, err := mewossh.ParsePrivateKeyAny(raw, passphrase)
	if err != nil {
		if errors.Is(err, mewossh.ErrEncryptedKeyNeedsPass) {
			pending := append([]byte(nil), raw...)
			c.PostUI(func() {
				clear(c.KeyModal.PendingFileBytes)
				c.KeyModal = KeyModalState{
					Open:             true,
					ModeIdx:          1,
					Name:             name,
					GroupID:          groupID,
					PendingFileBytes: pending,
					ErrorMsg:         trUI("请输入私钥解密口令"),
				}
			})
			return ""
		}
		c.PostUI(func() {
			c.KeyModal.Busy = false
			if c.KeyModal.Open {
				c.KeyModal.ErrorMsg = err.Error()
			}
			c.PushToast(ToastError, trUI("导入失败: ")+err.Error())
		})
		return ""
	}

	ctx := context.Background()
	algo := "Ed25519"
	if strings.HasPrefix(pubLine, "ssh-rsa") {
		algo = "RSA"
	} else if strings.HasPrefix(pubLine, "ecdsa-") {
		algo = "ECDSA"
	}
	saved, err := c.Store.CreateSSHKey(ctx, c.Vault, core.SSHKeyRecord{
		Name: name, GroupID: groupID, Algorithm: algo, Bits: bits, FingerprintSHA256: fp, PublicKey: pubLine,
	}, raw, passphrase)
	if err != nil {
		c.PostUI(func() {
			c.KeyModal.Busy = false
			c.KeyModal.ErrorMsg = trUI("保存私钥失败：") + vault.SanitizeLogText(err.Error())
			c.PushToast(ToastError, c.KeyModal.ErrorMsg)
		})
		return ""
	}
	c.PostUI(func() {
		clear(c.KeyModal.PendingFileBytes)
		c.KeyModal = KeyModalState{}
		c.addManagedKeys(saved)
		msg := fmt.Sprintf(trUI("已导入密钥：%s (%s)"), saved.Name, saved.Algorithm)
		c.KeyDropIsError = false
		c.KeyDropStatus = msg
		c.PushToast(ToastSuccess, msg)
	})
	return saved.ID
}

func (c *Controller) renderKeyModal(u *ui.Context, p theme.Palette) {
	open := &c.KeyModal.Open
	if c.KeyModal.Busy {
		busyOpen := true
		open = &busyOpen
	}
	renderModalShell(u, p, open, 480, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, trUI("管理 SSH 密钥")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-kg-x", trUI("关闭密钥管理"), 28).Disabled(c.KeyModal.Busy)
					if xBtn.Clicked() && !c.KeyModal.Busy {
						c.KeyModal.Open = false
					}
				})

			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				renderSegmentedPills(u, p, "km-mode", []string{trUI("生成密钥"), trUI("导入私钥")}, c.KeyModal.ModeIdx, func(idx int) {
					if c.KeyModal.Busy {
						return
					}
					c.KeyModal.ModeIdx = idx
					c.KeyModal.ErrorMsg = ""
				})
			})

			ui.Column(u.Key(fmt.Sprintf("km-body-%d", c.KeyModal.ModeIdx))).Padding(14, 20).Gap(12).FillWidth().
				Transition(theme.TransPage(0)).Children(func() {
				renderFormInputRow(u, p, "ws-kg-name", trUI("名称"), "mewossh-ed25519", &c.KeyModal.Name, true)
				if len(c.SSHKeyGroups) > 0 {
					renderAssetSelect(u, p, "ws-kg-group", trUI("分组"), trUI("未分组"), &c.KeyModal.GroupID, c.keyGroupChoices(false), c.KeyModal.Busy)
				}
				if c.KeyModal.ModeIdx == 0 {
					ui.Column(u).Gap(5).Children(func() {
						ui.Text(u, trUI("算法")).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
						renderSegmentedPills(u, p, "ws-kg-algo", []string{"Ed25519", "ECDSA P-256", "RSA 4096"}, c.KeyModal.AlgoIdx, func(idx int) {
							c.KeyModal.AlgoIdx = idx
						})
					})
					renderKeyPassphrase(u, p, "ws-kg-pass", trUI("保护口令（可选）"), trUI("无口令留空"), &c.KeyModal.Passphrase)
				} else {
					if len(c.KeyModal.PendingFileBytes) > 0 {
						ui.Text(u, fmt.Sprintf(trUI("已选择私钥文件 (%d B)"), len(c.KeyModal.PendingFileBytes))).
							FontSize(12).TextColor(p.Live)
					} else {
						c.renderKeyDropZone(u, p, "modal-key-drop")
						ui.Column(u).Gap(5).FillWidth().Children(func() {
							ui.Text(u, trUI("私钥文本")).FontSize(11.5).TextColor(p.TextSecondary)
							ui.TextAreaBase(u.Key("ws-kg-raw"), &c.KeyModal.RawKeyText).
								Height(86).FillWidth().Padding(8, 10).Radius(8).Border(1, p.BorderStrong).
								Background(p.SubSheet).Font(theme.ContextMono(u)).FontSize(12).
								Placeholder(trUI("粘贴 OpenSSH、PEM 或 PuTTY .ppk 私钥"))
						})
					}
					renderKeyPassphrase(u, p, "ws-kg-imppass", trUI("私钥口令"), trUI("填写原私钥口令，未加密可留空"), &c.KeyModal.Passphrase)
				}
				if c.KeyModal.ErrorMsg != "" {
					ui.Text(u, c.KeyModal.ErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
				}
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("ws-kg-go")).Height(31).Padding(0, 16).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center).Disabled(c.KeyModal.Busy))
					lb := trUI("生成")
					if c.KeyModal.ModeIdx == 1 {
						lb = trUI("导入")
					}
					okBtn.Children(func() {
						if c.KeyModal.Busy {
							ui.Spinner(u).FontSize(11.5).TextColor(p.InvertFg)
						}
						ui.Text(u, lb).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if okBtn.Clicked() && !c.KeyModal.Busy {
						name := strings.TrimSpace(c.KeyModal.Name)
						if name == "" {
							name = "mewossh-key"
						}
						groupID := c.KeyModal.GroupID
						c.KeyModal.Busy, c.KeyModal.ErrorMsg = true, ""
						if c.KeyModal.ModeIdx == 1 {
							raw := append([]byte(nil), c.KeyModal.PendingFileBytes...)
							if len(raw) == 0 {
								raw = []byte(c.KeyModal.RawKeyText)
							}
							pass := []byte(c.KeyModal.Passphrase)
							go func() {
								defer clear(raw)
								defer clear(pass)
								c.importPrivateKeyInGroup(name, groupID, raw, pass)
							}()
							return
						}

						algos := []string{"ed25519", "ecdsa-p256", "rsa-4096"}
						algo := algos[min(c.KeyModal.AlgoIdx, 2)]
						pass := c.KeyModal.Passphrase
						go func() {
							gen, err := mewossh.GenerateKeyPair(algo, name, pass)
							if err != nil {
								c.PostUI(func() {
									c.KeyModal.Busy = false
									c.KeyModal.ErrorMsg = err.Error()
								})
								return
							}
							ctx := context.Background()
							defer clear(gen.PrivatePEM)
							passphrase := []byte(pass)
							defer clear(passphrase)
							saved, err := c.Store.CreateSSHKey(ctx, c.Vault, core.SSHKeyRecord{
								Name: name, GroupID: groupID, Algorithm: gen.Algorithm, Bits: gen.Bits,
								FingerprintSHA256: gen.Fingerprint, PublicKey: gen.PublicKey,
							}, gen.PrivatePEM, passphrase)
							if err != nil {
								c.PostUI(func() {
									c.KeyModal.Busy = false
									c.KeyModal.ErrorMsg = trUI("保存密钥失败：") + vault.SanitizeLogText(err.Error())
								})
								return
							}
							c.PostUI(func() {
								c.KeyModal = KeyModalState{}
								c.addManagedKeys(saved)
								c.PushToast(ToastSuccess, trUI("已生成密钥：")+name)
							})
						}()
					}
				})
		})
	})
	if !c.KeyModal.Open {
		clear(c.KeyModal.PendingFileBytes)
		c.KeyModal = KeyModalState{}
	}
}

func renderKeyPassphrase(u *ui.Context, p theme.Palette, key, label, placeholder string, value *string) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).TextColor(p.TextSecondary)
		ui.TextInputBase(u.Key(key), value).Label(label).Password().Placeholder(placeholder).Height(controlSize(u, 36)).
			FillWidth().Padding(0, 11).Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong)
	})
}

// --- Port-Forward Rule & Outbound Proxy Modals (UI-OV-06 / UI-OV-07) ---

func (c *Controller) renderProxyModal(u *ui.Context, p theme.Palette) {
	d := &c.ProxyModal
	open := &d.Open
	if d.Busy {
		keepOpen := true
		open = &keepOpen
	}
	renderModalShell(u, p, open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, trUI("出站代理")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "prx-x", trUI("关闭代理设置"), 28).Disabled(d.Busy)
					if xBtn.Clicked() {
						c.ProxyModal.Open = false
					}
				})
			renderDialogBody(u, "proxy-fields", 104, func() {
				ui.Column(u).Disabled(d.Busy).Padding(14, 20).Gap(11).FillWidth().Children(func() {
					renderFormInputRow(u, p, "prx-name", trUI("名称"), "Corp-SOCKS5", &c.ProxyModal.Name, true)
					renderSegmentedPills(u, p, "prx-proto", []string{"SOCKS5", "HTTP CONNECT"}, c.ProxyModal.ProtoIdx, func(idx int) {
						c.ProxyModal.ProtoIdx = idx
					})
					ui.Row(u).Gap(10).FillWidth().Children(func() {
						ui.Column(u).Grow(2).Children(func() {
							renderFormInputRow(u, p, "prx-host", trUI("代理地址"), "127.0.0.1", &c.ProxyModal.Host, true)
						})
						ui.Column(u).Width(96).Children(func() {
							renderFormInputRow(u, p, "prx-port", trUI("端口"), "7890", &c.ProxyModal.Port, true)
						})
					})
					ui.Row(u).Gap(10).FillWidth().Children(func() {
						ui.Column(u).Grow(1).Children(func() {
							renderFormInputRow(u, p, "prx-user", trUI("用户名 (可选)"), "", &c.ProxyModal.Username, true)
						})
						ui.Column(u).Grow(1).Children(func() {
							ph := trUI("输入代理密码")
							for _, proxy := range c.Proxies {
								if proxy.ID == d.EditingID && proxy.PasswordSecretID != "" {
									ph = trUI("留空保留原密码")
									break
								}
							}
							renderCredentialInput(u, p, "prx-pass", trUI("密码（可选）"), ph, &d.Password)
						})
					})
				})
			})
			if d.Error != "" {
				ui.Text(u, d.Error).Padding(0, 20, 8, 20).FontSize(11.5).TextColor(p.Vermilion)
			}
			ui.Row(u).Height(55).Padding(0, 16).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					label := trUI("保存")
					if d.Busy {
						label = trUI("保存中…")
					}
					if assetAction(u, p, "prx-save", label, true, false, d.Busy).Clicked() {
						c.saveProxyDraft()
					}
				})
		})
	}, trUI("出站代理"))
	if !d.Open {
		*d = ProxyDraft{}
	}
}

// --- Folder Creation, .mwb Encrypted Backup, SFTP Mkdir/Touch/Rename & Chmod Modals ---

func (c *Controller) renderFolderModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.FolderModal.Open, 380, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(44).Padding(0, 20).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, trUI("新建文件夹")).FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if closeButton(u, p, "folder-x", trUI("取消新建文件夹"), 28).Clicked() {
					c.FolderModal.Open = false
				}
			})
			ui.Column(u).Padding(14, 20).FillWidth().Children(func() {
				renderFormInputRow(u, p, "fld-in-name", trUI("名称"), trUI("生产集群"), &c.FolderModal.Name, false)
			})
			ui.Row(u).Height(48).Padding(0, 20).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				cB := applyPressMicro(u, ui.ButtonBase(u.Key("fld-c")).Height(30).Padding(0, 12).Radius(6).AlignItems(ui.Center))
				cB.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextSecondary) })
				if cB.Clicked() {
					c.FolderModal.Open = false
				}
				okB := applyPressMicro(u, ui.ButtonBase(u.Key("fld-ok")).Height(30).Padding(0, 15).Radius(6).Background(p.InvertBg).AlignItems(ui.Center))
				okB.Children(func() { ui.Text(u, trUI("创建")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
				if okB.Clicked() && strings.TrimSpace(c.FolderModal.Name) != "" {
					draft := core.Folder{ParentID: c.FolderModal.ParentID, Name: strings.TrimSpace(c.FolderModal.Name)}
					c.FolderModal.Open = false
					tid := c.PushToast(ToastLoading, trUI("正在创建文件夹…"))
					go func() {
						saved, err := c.Store.SaveFolder(context.Background(), draft)
						c.PostUI(func() {
							if err != nil {
								c.FinishToast(tid, ToastError, trUI("创建文件夹失败：")+vault.SanitizeLogText(err.Error()))
								return
							}
							at := slices.IndexFunc(c.Folders, func(f core.Folder) bool {
								return f.SortOrder > saved.SortOrder || f.SortOrder == saved.SortOrder && f.CreatedAt > saved.CreatedAt
							})
							if at < 0 {
								at = len(c.Folders)
							}
							c.Folders = slices.Insert(c.Folders, at, saved)
							c.ActiveFolderID = saved.ID
							c.FinishToast(tid, ToastSuccess, trUI("已创建文件夹：")+saved.Name)
						})
					}()
				}
			})
		})
	})
}

func (c *Controller) renderBackupModal(u *ui.Context, p theme.Palette) {
	open := &c.BackupModal.Open
	if c.BackupModal.Busy {
		keepOpen := true
		open = &keepOpen
	}
	renderModalShell(u, p, open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, trUI("加密备份 (.mwb)")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				xBtn := closeButton(u, p, "mwb-x", trUI("关闭加密备份"), 28).Disabled(c.BackupModal.Busy)
				if xBtn.Clicked() {
					c.BackupModal.Open = false
				}
			})
			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				modeIdx := 0
				if c.BackupModal.IsImport {
					modeIdx = 1
				}
				renderSegmentedPills(u, p, "mwb-mode", []string{trUI("导出备份"), trUI("恢复备份")}, modeIdx, func(idx int) {
					c.BackupModal.IsImport = idx == 1
					c.BackupModal.StatusMsg = ""
				})
			})
			ui.Column(u).Padding(14, 20).Gap(11).FillWidth().Children(func() {
				renderCredentialInput(u, p, "mwb-pw", trUI("备份加密口令"), trUI("至少 4 位"), &c.BackupModal.Passphrase)
				if c.BackupModal.StatusMsg != "" {
					col := p.Live
					if c.BackupModal.IsErr {
						col = p.Vermilion
					}
					ui.Text(u, c.BackupModal.StatusMsg).FontSize(11.5).TextColor(col)
				}
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				goBtn := applyPressMicro(u, ui.ButtonBase(u.Key("mwb-go")).Height(31).Padding(0, 16).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center).Disabled(c.BackupModal.Busy))
				lb := trUI("导出…")
				if c.BackupModal.IsImport {
					lb = trUI("选择备份文件…")
				}
				goBtn.Children(func() {
					if c.BackupModal.Busy {
						ui.Spinner(u).FontSize(11.5).TextColor(p.InvertFg)
					}
					ui.Text(u, lb).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
				})
				if goBtn.Clicked() && !c.BackupModal.Busy {
					pw := c.BackupModal.Passphrase
					isImp := c.BackupModal.IsImport
					win := c.Win
					c.BackupModal.Busy = true
					go func() {
						ctx := context.Background()
						if !isImp {
							raw, err := backup.ExportBundle(ctx, c.Store, c.Vault, pw)
							if err != nil {
								c.PostUI(func() { c.BackupModal.Busy = false; c.BackupModal.IsErr = true; c.BackupModal.StatusMsg = err.Error() })
								return
							}
							dlDir, _ := mygo.App.Path(mygo.PathDownloads)
							dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
								Parent:      win,
								Title:       trUI("保存加密备份"),
								DefaultPath: filepath.Join(dlDir, fmt.Sprintf("mewossh-backup-%s.mwb", time.Now().Format("20060102"))),
							})
							if err != nil || dest == "" {
								c.PostUI(func() { c.BackupModal.Busy = false })
								return
							}
							wErr := os.WriteFile(dest, raw, 0o600)
							c.PostUI(func() {
								c.BackupModal.Busy = false
								if wErr != nil {
									c.BackupModal.IsErr = true
									c.BackupModal.StatusMsg = wErr.Error()
								} else {
									c.BackupModal.Open = false
									c.BackupModal.Passphrase = ""
									c.PushToast(ToastSuccess, trUI("已导出备份：")+filepath.Base(dest))
								}
							})
							return
						}

						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Parent: win,
							Title:  trUI("选择 .mwb 备份文件"),
						})
						if err != nil || len(paths) == 0 {
							c.PostUI(func() { c.BackupModal.Busy = false })
							return
						}
						raw, rErr := os.ReadFile(paths[0])
						if rErr != nil {
							c.PostUI(func() { c.BackupModal.Busy = false; c.BackupModal.IsErr = true; c.BackupModal.StatusMsg = rErr.Error() })
							return
						}
						stats, iErr := backup.ImportBundle(ctx, c.Store, c.Vault, raw, pw)
						var catalog workspaceCatalog
						if iErr == nil {
							catalog, iErr = c.readWorkspaceCatalog(ctx)
						}
						c.PostUI(func() {
							c.BackupModal.Busy = false
							if iErr != nil {
								c.BackupModal.IsErr = true
								c.BackupModal.StatusMsg = iErr.Error()
								return
							}
							c.applyWorkspaceCatalog(catalog)
							c.BackupModal.Open = false
							c.BackupModal.Passphrase = ""
							c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已恢复 %d 台主机、%d 把密钥"), stats.Connections, stats.SSHKeys))
						})
					}()
				}
			})
		})
	})
}

func (c *Controller) renderSFTPPromptModal(u *ui.Context, p theme.Palette) {
	st := c.SFTPPromptModal
	heading, action := trUI("新建文件夹"), trUI("创建")
	if st.Kind == "touch" {
		heading = trUI("新建文件")
	} else if st.Kind == "rename" {
		heading, action = trUI("重命名"), trUI("保存")
	} else if st.Kind == "delete" {
		heading, action = trUI("删除远端项目"), trUI("删除")
	}
	renderModalShell(u, p, &st.Open, 420, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 16, 0, 18).Gap(9).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				icon := theme.IconFolderPlus
				if st.Kind == "delete" {
					icon = theme.IconTrash
				} else if st.Kind != "mkdir" {
					icon = theme.IconFile
				}
				ui.Icon(u, icon).Size(16, 16).FontSize(16).TextColor(p.Accent)
				ui.Text(u, heading).FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if closeButton(u, p, "sftp-prompt-close", trUI("关闭"), 28).Clicked() {
					st.Open = false
				}
			})
			ui.Column(u).Padding(15, 18).Gap(8).FillWidth().Children(func() {
				dir := vault.RedactDisplay(st.Dir, c.PrivacyMask)
				scope := trUI("本机")
				if st.IsRemote {
					scope = trUI("远端")
				}
				ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(u, scope).FontSize(11).FontWeight(600).TextColor(p.Accent)
					ui.Text(u, dir).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
						Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir)
				})
				if st.Kind == "delete" {
					ui.Text(u, trUI("确认删除「")+vault.RedactDisplay(st.InputName, c.PrivacyMask)+"」？").FillWidth().
						FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
					if st.Error != "" {
						ui.Text(u, st.Error).FillWidth().FontSize(11.5).TextColor(p.Vermilion)
					}
					return
				}
				ui.Text(u, trUI("名称")).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
				border := p.BorderStrong
				if st.Error != "" {
					border = p.Vermilion
				}
				ui.Row(u).Height(controlSize(u, 35)).Padding(0, 10).Radius(8).Background(p.SubSheet).
					Border(1, border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(u.Key("sftp-pr-in"), &st.InputName).Font(theme.ContextMono(u)).FontSize(12).
						Label(trUI("名称")).Placeholder(trUI("输入名称")).PlaceholderColor(p.TextMuted).AutoFocus().Grow(1).Disabled(st.Busy).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								c.submitSFTPPrompt(st)
								return true
							}
							return false
						})
				})
				if st.Error != "" {
					ui.Text(u, st.Error).FillWidth().FontSize(11.5).TextColor(p.Vermilion)
				}
			})
			ui.Row(u).Height(controlSize(u, 30)+18).Padding(0, 18).Gap(8).BorderWidth(1, 0, 0, 0).
				BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				cancel := applyPressMicro(u, ui.ButtonBase(u.Key("sftp-pr-cancel")).Height(controlSize(u, 30)).Padding(0, 13).Radius(7).
					Border(1, p.BorderStrong).AlignItems(ui.Center))
				if cancel.Hovered() {
					cancel.Background(p.Hover)
				}
				cancel.Children(func() { ui.Text(u, trUI("取消")).FontSize(12).TextColor(p.TextSecondary) })
				if cancel.Clicked() {
					st.Open = false
				}
				disabled := st.Busy || st.Kind != "delete" && strings.TrimSpace(st.InputName) == ""
				ok := applyPressMicro(u, ui.ButtonBase(u.Key("sftp-pr-ok")).Height(controlSize(u, 30)).MinWidth(65).Padding(0, 13).Gap(6).
					Radius(7).Justify(ui.Center).AlignItems(ui.Center).Disabled(disabled))
				bg, fg := p.InvertBg, p.InvertFg
				if disabled {
					bg, fg = p.Dock, p.TextMuted
				} else if st.Kind == "delete" {
					bg, fg = p.VermilionSoft, p.Vermilion
					if ok.Pressed() || ok.Hovered() {
						bg, fg = p.Vermilion, p.Chassis
					}
				} else if ok.Pressed() || ok.Hovered() {
					bg, fg = p.Accent, p.Island
				}
				ok.Background(bg)
				ok.Children(func() {
					if st.Busy {
						ui.Spinner(u).FontSize(12).TextColor(p.Accent)
					}
					ui.Text(u, action).FontSize(12).FontWeight(600).TextColor(fg)
				})
				if ok.Clicked() {
					c.submitSFTPPrompt(st)
				}
			})
		})
	})
}

// --- SFTP Chmod Modal ---

func (c *Controller) OpenChmodForEntry(tab *SessionTab, idx int, entry mewosftp.FileEntry) {
	oct := entry.Octal
	if oct == 0 {
		oct = 0o644
	}
	var bits [9]bool
	for b := 0; b < 9; b++ {
		bits[b] = (oct & (1 << uint(8-b))) != 0
	}
	c.ChmodModal = ChmodModalState{
		Open:    true,
		Tab:     tab,
		FileIdx: idx,
		Name:    entry.Name,
		IsDir:   entry.IsDir,
		Path:    entry.FullPath,
		Bits:    bits,
	}
}

func (c *Controller) renderChmodModal(u *ui.Context, p theme.Palette) {
	oct := 0
	chars := []byte("rwxrwxrwx")
	for b := 0; b < 9; b++ {
		if c.ChmodModal.Bits[b] {
			oct |= 1 << uint(8-b)
		} else {
			chars[b] = '-'
		}
	}
	prefix := "-"
	if c.ChmodModal.IsDir {
		prefix = "d"
	}
	sym := prefix + string(chars)

	renderModalShell(u, p, &c.ChmodModal.Open, 420, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, trUI("权限 · ")+c.ChmodModal.Name).Font(theme.ContextMono(u)).FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-chm-x", trUI("关闭文件权限设置"), 28)
					if xBtn.Clicked() {
						c.ChmodModal.Open = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(9).FillWidth().Children(func() {
				roles := []string{trUI("所有者"), trUI("所属组"), trUI("其他")}
				perms := []string{"r", "w", "x"}
				for rIdx, role := range roles {
					r := rIdx
					ui.Row(u).Height(34).Padding(0, 12).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Text(u, role).FontSize(12).TextColor(p.TextPrimary).Grow(1)
						ui.Row(u).Gap(12).Children(func() {
							for pIdx, pm := range perms {
								bit := r*3 + pIdx
								b := applyPressMicro(u, ui.ButtonBase(u.Key(fmt.Sprintf("ws-chm-%d", bit))).Padding(4, 7).Gap(5).Radius(5).AlignItems(ui.Center))
								b.Children(func() {
									renderCheckSquare(u, p, c.ChmodModal.Bits[bit], p.Live)
									ui.Text(u, pm).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary)
								})
								if b.Clicked() {
									c.ChmodModal.Bits[bit] = !c.ChmodModal.Bits[bit]
								}
							}
						})
					})
				}

				ui.Row(u).Height(36).Padding(0, 12).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
					ui.Text(u, trUI("预览")).FontSize(11.5).TextColor(p.TextMuted).Grow(1)
					ui.Text(u, fmt.Sprintf("%04o · %s", oct, sym)).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.Live)
				})
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := applyPressMicro(u, ui.ButtonBase(u.Key("ws-chm-apply")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, trUI("应用")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if okBtn.Clicked() {
						tab := c.ChmodModal.Tab
						remotePath := c.ChmodModal.Path
						mode := os.FileMode(oct)
						c.ChmodModal.Open = false
						if tab != nil && tab.SFTPSvc != nil {
							svc := tab.SFTPSvc
							tid := c.PushToast(ToastLoading, trUI("正在更新权限…"))
							go func() {
								err := svc.ChmodRemote(remotePath, mode)
								c.PostTabUI(tab, func() {
									if err != nil {
										c.FinishToast(tid, ToastError, trUI("权限更新失败：")+vault.RedactDisplay(err.Error(), c.PrivacyMask))
										return
									}
									c.FinishToast(tid, ToastSuccess, fmt.Sprintf(trUI("权限已更新为 %04o"), oct))
									if tab.RemoteCWD == path.Dir(remotePath) && !tab.remoteFilePane.loading {
										c.readSFTPDirectory(tab, tab.RemoteCWD, true, false)
									}
								})
							}()
						}
					}
				})
		})
	})
}
