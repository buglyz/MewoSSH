package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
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
	if c.SettingsOpen {
		c.renderSettingsModal(u, p)
	}
	if c.CmdPaletteOpen {
		c.renderCommandPaletteModal(u, p)
	}
	if c.HostModalOpen {
		c.renderHostFormModal(u, p)
	}
	if c.PendingHostKey != nil {
		c.renderPendingHostKeyModal(u, p)
	}
	if c.PendingAuth != nil {
		c.renderPendingAuthModal(u, p)
	}
	if c.PendingConflict != nil && tabUsesMainWindow(c.PendingConflict.Tab) {
		c.renderConflictModal(u, p)
	}
	if c.PendingPaste != nil && tabUsesMainWindow(c.PendingPaste.Tab) {
		c.renderMultilinePasteModal(u, p)
	}
	if c.PendingCloseGuard != nil {
		c.renderCloseGuardModal(u, p)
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
	if c.SFTPPromptModal != nil && c.SFTPPromptModal.Open && tabUsesMainWindow(c.SFTPPromptModal.Tab) {
		c.renderSFTPPromptModal(u, p)
	}
	if c.ChmodModal.Open && tabUsesMainWindow(c.ChmodModal.Tab) {
		c.renderChmodModal(u, p)
	}
	if c.ServerInfoModalOpen {
		c.renderServerInfoModal(u, p)
	}
}

// --- Command Palette (Ctrl+K, Clean Prefix Filter) ---

type cmdItem struct {
	kind     string
	title    string
	subtitle string
	hint     string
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
			return kind == "主机" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ":") {
			return kind == "转发" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ">") {
			return kind == "指令" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		return strings.Contains(strings.ToLower(kind+" "+title+" "+sub), q)
	}

	for _, cn := range c.Connections {
		conn := cn
		sub := c.maskEndpoint(conn.Username, conn.Host, conn.Port) + " · " + conn.GroupName
		if match("主机", conn.Name, sub) {
			out = append(out, cmdItem{
				kind: "主机", title: "连接 " + c.displayConnectionName(conn), subtitle: sub, hint: "SSH",
				run: func() { c.ConnectSSH(conn) },
			})
		}
	}

	for _, pf := range c.ForwardRules {
		rule := pf
		st := c.Tunnels.Stats(rule.ID)
		h := "已停止"
		if st.Active {
			h = "运行中"
		}
		if match("转发", rule.Name, fmt.Sprintf(":%d", rule.BindPort)) {
			out = append(out, cmdItem{
				kind: "转发", title: fmt.Sprintf("-%s %s", rule.Kind, rule.Name),
				subtitle: fmt.Sprintf("%s:%d → %s:%d", rule.BindAddr, rule.BindPort, rule.TargetHost, rule.TargetPort),
				hint:     h,
				run:      func() { c.ToggleTunnelRule(rule) },
			})
		}
	}

	sys := []cmdItem{
		{kind: "指令", title: "打开本机终端", subtitle: "PowerShell / Shell", hint: "Ctrl+T", run: func() { c.OpenLocalShellTab() }},
		{kind: "指令", title: "新建 SSH 主机", subtitle: "添加远程连接", hint: "Ctrl+N", run: func() { c.OpenNewHostModal() }},
		{kind: "指令", title: "导入 ~/.ssh/config", subtitle: "扫描本机 SSH 配置", hint: "Import", run: func() { c.ScanLocalSSHConfig() }},
		{kind: "指令", title: "导出加密备份 (.mwb)", subtitle: "打包主机与密钥", hint: "Backup", run: func() { c.BackupModal = BackupModalState{Open: true, IsImport: false} }},
		{kind: "指令", title: "恢复加密备份 (.mwb)", subtitle: "导入备份文件", hint: "Restore", run: func() { c.BackupModal = BackupModalState{Open: true, IsImport: true} }},
		{kind: "指令", title: "切换深浅主题", subtitle: "深色 / 浅色", hint: "Theme", run: func() { c.SetAppearance(!c.Prefs.Dark, c.PrivacyMask) }},
		{kind: "指令", title: "切换隐私脱敏", subtitle: "隐藏 IP 与用户名", hint: "Privacy", run: func() { c.SetAppearance(c.Prefs.Dark, !c.PrivacyMask) }},
		{kind: "指令", title: "密钥与凭据", subtitle: "管理私钥与指纹", hint: "Vault", run: func() { c.SwitchActiveTab(0); c.SwitchHubSection(1) }},
	}
	for _, it := range sys {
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

	renderModalShell(u, p, &c.CmdPaletteOpen, 540, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 16).Gap(10).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(14.5).TextColor(p.TextSecondary)
					ui.TextInputBase(u.Key("ws-cp-in"), &c.CmdPaletteQuery).
						Placeholder("搜索主机 (@)、转发 (:)、或指令 (>)...").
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
					if closeButton(u, p, "command-close", "关闭搜索", 28).Clicked() {
						c.CmdPaletteOpen = false
						c.CmdPaletteQuery = ""
					}
				})

			ui.Row(u).Padding(8, 14).Background(p.Island).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					tags := []string{"", "@", ":", ">"}
					labels := []string{"全部", "@ 主机", ": 转发", "> 指令"}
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
							ui.Text(u, it.kind).Width(32).FontSize(10.5).FontWeight(500).TextColor(p.TextMuted)
							ui.Column(u).Grow(1).Gap(1).Children(func() {
								ui.Text(u, it.title).FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
								ui.Text(u, it.subtitle).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							})
							hCol := p.TextMuted
							if it.hint == "运行中" {
								hCol = p.Live
							}
							ui.Text(u, it.hint).Font(theme.ContextMono(u)).FontSize(11).TextColor(hCol)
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
		Group:         "默认分组",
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
		Group:         cn.GroupName,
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
	}
	c.HostModalOpen = true
}

func (c *Controller) buildConnectionFromForm(ctx context.Context) (core.Connection, error) {
	host := strings.TrimSpace(c.HostForm.Host)
	if host == "" {
		return core.Connection{}, fmt.Errorf("请填写主机地址")
	}
	name := strings.TrimSpace(c.HostForm.Name)
	if name == "" {
		name = host
	}
	user := strings.TrimSpace(c.HostForm.User)
	if user == "" {
		user = "root"
	}
	port, err := strconv.Atoi(strings.TrimSpace(c.HostForm.Port))
	if err != nil || port <= 0 || port > 65535 {
		port = 22
	}

	var auth core.AuthMethod
	switch c.HostForm.AuthTypeIdx {
	case 0:
		auth = core.AuthKey
	case 1:
		auth = core.AuthPassword
	default:
		auth = core.AuthAgent
	}

	var existing core.Connection
	for _, item := range c.Connections {
		if item.ID == c.HostForm.EditingID {
			existing = item
			break
		}
	}

	credSecID := existing.CredentialSecretID
	if strings.TrimSpace(c.HostForm.PasswordInput) != "" {
		credSecID, err = c.Store.PutSecret(ctx, c.Vault, credSecID, core.SecretPassword, []byte(c.HostForm.PasswordInput))
		if err != nil {
			return core.Connection{}, err
		}
	}

	totpSecID := existing.TOTPSecretID
	if strings.TrimSpace(c.HostForm.TOTPSeedInput) != "" {
		totpSecID, err = c.Store.PutSecret(ctx, c.Vault, totpSecID, core.SecretTOTPSeed, []byte(strings.TrimSpace(c.HostForm.TOTPSeedInput)))
		if err != nil {
			return core.Connection{}, err
		}
	}

	var jumps []string
	for _, j := range strings.Split(c.HostForm.JumpHost, ",") {
		if j = strings.TrimSpace(j); j != "" {
			jumps = append(jumps, j)
		}
	}
	var tags []string
	for _, tg := range strings.Split(c.HostForm.TagsInput, ",") {
		tg = strings.TrimPrefix(strings.TrimSpace(tg), "#")
		if tg != "" {
			tags = append(tags, tg)
		}
	}

	ka := 0
	if c.HostForm.KeepAlive {
		ka = 15
	}

	return core.Connection{
		ID:                 c.HostForm.EditingID,
		FolderID:           c.HostForm.FolderID,
		GroupName:          strings.TrimSpace(c.HostForm.Group),
		Name:               name,
		Host:               host,
		Port:               port,
		Username:           user,
		AuthType:           auth,
		CredentialSecretID: credSecID,
		KeyID:              c.HostForm.SelectedKeyID,
		TOTPSecretID:       totpSecID,
		JumpChain:          jumps,
		ProxyID:            c.HostForm.ProxyID,
		Tags:               tags,
		Favorite:           c.HostForm.Favorite,
		InitialDir:         strings.TrimSpace(c.HostForm.InitialDir),
		KeepAliveSec:       ka,
		AllowLegacyCrypto:  c.HostForm.LegacyCrypto,
		MonitorEnabled:     false,
		AllowMCP:           c.HostForm.AllowMCP,
		LastConnectedAt:    existing.LastConnectedAt,
	}, nil
}

func (c *Controller) renderHostFormModal(u *ui.Context, p theme.Palette) {
	heading := "新建主机"
	if c.HostForm.EditingID != "" {
		heading = "编辑主机"
	}

	renderModalShell(u, p, &c.HostModalOpen, 540, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, heading).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "hf-x", "关闭主机设置", 28)
					if xBtn.Clicked() {
						c.HostModalOpen = false
					}
				})

			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				renderSegmentedPills(u, p, "ws-hf-tab", []string{
					"连接",
					"跳板与代理",
					"高级",
				}, c.HostForm.Tab, func(idx int) { c.HostForm.Tab = idx })
			})

			ui.Column(u.Key(fmt.Sprintf("hf-body-%d", c.HostForm.Tab))).Padding(14, 20).Gap(12).FillWidth().
				Transition(theme.TransPage(0)).Children(func() {
				switch c.HostForm.Tab {
				case 0:
					ui.Row(u).Gap(12).FillWidth().Children(func() {
						ui.Column(u).Grow(2).Children(func() {
							renderFormInputRow(u, p, "hf-name", "名称", "prod-api-01", &c.HostForm.Name, true)
						})
						ui.Column(u).Grow(1).Children(func() {
							renderFormInputRow(u, p, "hf-grp", "分组", "默认分组", &c.HostForm.Group, false)
						})
					})
					ui.Row(u).Gap(12).FillWidth().Children(func() {
						ui.Column(u).Grow(3).Children(func() {
							renderFormInputRow(u, p, "hf-host", "主机地址", "192.168.1.10", &c.HostForm.Host, true)
						})
						ui.Column(u).Width(88).Children(func() {
							renderFormInputRow(u, p, "hf-port", "端口", "22", &c.HostForm.Port, true)
						})
						ui.Column(u).Width(120).Children(func() {
							renderFormInputRow(u, p, "hf-user", "用户名", "root", &c.HostForm.User, true)
						})
					})
					ui.Column(u).Gap(5).FillWidth().Children(func() {
						ui.Text(u, "认证方式").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
						renderSegmentedPills(u, p, "hf-auth", []string{"SSH 密钥", "密码", "SSH Agent"}, c.HostForm.AuthTypeIdx, func(idx int) {
							c.HostForm.AuthTypeIdx = idx
						})
					})

					if c.HostForm.AuthTypeIdx == 0 {
						keyLabel := "未选择密钥（点击创建或导入）"
						for _, k := range c.SSHKeys {
							if k.ID == c.HostForm.SelectedKeyID {
								keyLabel = k.Name + " (" + k.Algorithm + ")"
								break
							}
						}
						kBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-key-cycle")).Height(36).Padding(0, 12).Radius(8).
							Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center))
						kBtn.Children(func() {
							ui.Icon(u, theme.IconKey).FontSize(13).TextColor(p.TextSecondary).MarginRight(8)
							ui.Text(u, keyLabel).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
							ui.Text(u, "切换 ▾").FontSize(11.5).TextColor(p.TextSecondary)
						})
						if kBtn.Clicked() {
							if len(c.SSHKeys) == 0 {
								c.HostModalOpen = false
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
						renderFormInputRow(u, p, "hf-pw", "密码", "输入登录密码...", &c.HostForm.PasswordInput, true)
					}

				case 1:
					renderFormInputRow(u, p, "hf-jump", "跳板链 ProxyJump", "bastion 或 user@ip:22", &c.HostForm.JumpHost, true)
					prxLabel := "直连（无前置代理）"
					for _, prx := range c.Proxies {
						if prx.ID == c.HostForm.ProxyID {
							prxLabel = fmt.Sprintf("%s (%s://%s:%d)", prx.Name, prx.Protocol, prx.Host, prx.Port)
							break
						}
					}
					pBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-proxy-cycle")).Height(36).Padding(0, 12).Radius(8).
						Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center))
					pBtn.Children(func() {
						ui.Icon(u, theme.IconRoute).FontSize(13).TextColor(p.TextSecondary).MarginRight(8)
						ui.Text(u, prxLabel).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
						ui.Text(u, "切换 ▾").FontSize(11.5).TextColor(p.TextSecondary)
					})
					if pBtn.Clicked() {
						if len(c.Proxies) == 0 {
							c.HostModalOpen = false
							c.SwitchActiveTab(0)
							c.SwitchHubSection(2)
							c.TunnelsSub = 1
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
							renderFormInputRow(u, p, "hf-dir", "初始目录", "/etc/nginx", &c.HostForm.InitialDir, true)
						})
						ui.Column(u).Grow(1).Children(func() {
							renderFormInputRow(u, p, "hf-tags", "标签", "k8s, gateway", &c.HostForm.TagsInput, true)
						})
					})
					renderFormInputRow(u, p, "hf-totp", "TOTP 密钥 (可选)", "Base32 或 otpauth://", &c.HostForm.TOTPSeedInput, true)
					renderPrefSwitchCompact(u, p, "hf-fav", "置顶收藏", c.HostForm.Favorite, func() {
						c.HostForm.Favorite = !c.HostForm.Favorite
					})
					renderPrefSwitchCompact(u, p, "hf-legacy", "兼容旧版加密算法 (ssh-rsa)", c.HostForm.LegacyCrypto, func() {
						c.HostForm.LegacyCrypto = !c.HostForm.LegacyCrypto
					})
				}
			})

			ui.Row(u).Height(52).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					testBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-test")).Height(32).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center).Disabled(c.HostForm.Testing))
					testBtn.Children(func() {
						if c.HostForm.Testing {
							ui.Spinner(u).FontSize(11.5).TextColor(p.Live)
							ui.Text(u, "测试中...").FontSize(12).TextColor(p.TextPrimary)
						} else {
							ui.Text(u, "测试连接").FontSize(12).TextColor(p.TextPrimary)
						}
					})
					if testBtn.Clicked() && !c.HostForm.Testing {
						conn, err := c.buildConnectionFromForm(context.Background())
						if err != nil {
							c.HostForm.TestOK = false
							c.HostForm.TestMsg = err.Error()
						} else {
							c.HostForm.Testing = true
							c.HostForm.TestMsg = ""
							go func() {
								tCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
								defer cancel()
								chain, err := c.resolveHopChain(tCtx, conn)
								if err != nil {
									c.PostUI(func() { c.HostForm.Testing = false; c.HostForm.TestOK = false; c.HostForm.TestMsg = err.Error() })
									return
								}
								res, err := mewossh.DialChain(tCtx, chain, c.Verifier, func(h, q string, echo bool) (string, error) {
									return c.promptInteractiveAuthFromWorker(tCtx, conn.ID, h, q, echo)
								})
								if err != nil {
									c.PostUI(func() { c.HostForm.Testing = false; c.HostForm.TestOK = false; c.HostForm.TestMsg = err.Error() })
									return
								}
								rtt := res.HandshakeRTT.Milliseconds()
								_ = res.CloseAll()
								c.PostUI(func() {
									c.HostForm.Testing = false
									c.HostForm.TestOK = true
									c.HostForm.TestMsg = fmt.Sprintf("✓ 可达 (%dms)", max(1, rtt))
								})
							}()
						}
					}

					if c.HostForm.TestMsg != "" {
						col := p.Vermilion
						if c.HostForm.TestOK {
							col = p.Live
						}
						ui.Text(u, c.HostForm.TestMsg).Font(theme.ContextMono(u)).FontSize(11).TextColor(col).SingleLine()
					}

					ui.Spacer(u)

					saveConnBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-save-conn")).Height(32).Padding(0, 13).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					saveConnBtn.Children(func() { ui.Text(u, "保存并连接").FontSize(12).TextColor(p.TextPrimary) })
					if saveConnBtn.Clicked() {
						if conn, err := c.buildConnectionFromForm(context.Background()); err == nil {
							saved, sErr := c.Store.SaveConnection(context.Background(), conn)
							if sErr == nil {
								c.ReloadAllFromDB(context.Background())
								c.HostModalOpen = false
								c.ConnectSSH(saved)
							}
						} else {
							c.HostForm.TestOK = false
							c.HostForm.TestMsg = err.Error()
						}
					}

					saveBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-save")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					saveBtn.Children(func() { ui.Text(u, "保存").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if saveBtn.Clicked() {
						if conn, err := c.buildConnectionFromForm(context.Background()); err == nil {
							if saved, sErr := c.Store.SaveConnection(context.Background(), conn); sErr == nil {
								c.ReloadAllFromDB(context.Background())
								c.HostModalOpen = false
								c.PushToast(ToastSuccess, "已保存主机："+saved.Name)
							}
						} else {
							c.HostForm.TestOK = false
							c.HostForm.TestMsg = err.Error()
						}
					}
				})
		})
	})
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
					heading := "确认主机指纹"
					if pr.Mismatch {
						ic = theme.IconAlert
						col = p.Vermilion
						heading = "警告 · 主机指纹变更"
					}
					ui.Icon(u, ic).FontSize(15).TextColor(col).MarginRight(8)
					ui.Text(u, heading).FontSize(14).FontWeight(600).TextColor(col).Grow(1)
					if closeButton(u, p, "phk-x", "取消连接", 28).Clicked() {
						open = false
					}
				})

			if pr.Mismatch {
				ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
					ui.Text(u, vault.RedactDisplay(pr.HostPort, c.PrivacyMask)+" 返回的公钥与本地记录不符：").FontSize(12).TextColor(p.TextSecondary)
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "原指纹").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, pr.OldFingerprint).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
					})
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.VermilionSoft).Border(1, p.Vermilion).Children(func() {
						ui.Text(u, "新指纹").FontSize(11).FontWeight(600).TextColor(p.Vermilion)
						ui.Text(u, pr.Fingerprint).Font(theme.ContextMono(u)).FontSize(12).FontWeight(600).TextColor(p.Vermilion)
					})
					ackRow := applyPressMicro(ui.ButtonBase(u.Key("phk-ack")).Padding(6, 8).Gap(8).Radius(7).FillWidth().AlignItems(ui.Center))
					ackRow.Children(func() {
						renderCheckSquare(u, p, dlg.RiskAck, p.Vermilion)
						ui.Text(u, "确认服务器已重装或轮换密钥，覆盖旧指纹").FontSize(11.5).TextColor(p.TextPrimary)
					})
					if ackRow.Clicked() {
						dlg.RiskAck = !dlg.RiskAck
					}
				})

				ui.Row(u).Height(52).Padding(0, 20).Gap(10).
					BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
					Children(func() {
						updBtn := applyPressMicro(ui.ButtonBase(u.Key("phk-upd")).Height(32).Padding(0, 13).Radius(7).Disabled(!dlg.RiskAck).AlignItems(ui.Center))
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
							ui.Text(u, "更新并连接").FontSize(12).FontWeight(600).TextColor(fg)
						})
						if updBtn.Clicked() && dlg.RiskAck {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyTrustPersist
						}

						abortBtn := applyPressMicro(ui.ButtonBase(u.Key("phk-abort")).Height(32).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center).AutoFocus())
						abortBtn.Children(func() { ui.Text(u, "断开").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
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
						cBtn := applyPressMicro(ui.ButtonBase(u.Key("phk-cancel")).Height(32).Padding(0, 13).Radius(7).AlignItems(ui.Center))
						cBtn.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextSecondary) })
						if cBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyReject
						}

						onceBtn := applyPressMicro(ui.ButtonBase(u.Key("phk-once")).Height(32).Padding(0, 13).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
						onceBtn.Children(func() { ui.Text(u, "仅本次").FontSize(12).TextColor(p.TextPrimary) })
						if onceBtn.Clicked() {
							c.PendingHostKey = nil
							dlg.DecisionCh <- mewossh.HostKeyTrustOnce
						}

						okBtn := applyPressMicro(ui.ButtonBase(u.Key("phk-trust")).Height(32).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center).AutoFocus())
						okBtn.Children(func() { ui.Text(u, "信任并连接").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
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
					ui.Text(u, "身份验证 · "+vault.RedactDisplay(dlg.HostLabel, c.PrivacyMask)).
						FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1).SingleLine()
					if closeButton(u, p, "pauth-x", "取消身份验证", 28).Clicked() {
						open = false
					}
				})
			ui.Column(u).Padding(16, 20).Gap(10).FillWidth().Children(func() {
				renderFormInputRow(u, p, "pauth-in", dlg.PromptLabel, "输入凭据...", &dlg.InputValue, true)
				if dlg.ConnID != "" {
					svRow := applyPressMicro(ui.ButtonBase(u.Key("pauth-save")).Padding(6, 8).Gap(8).Radius(6).AlignItems(ui.Center))
					svRow.Children(func() {
						renderCheckSquare(u, p, dlg.SaveToVault, p.Live)
						ui.Text(u, "保存至本地保险箱").FontSize(11.5).TextColor(p.TextSecondary)
					})
					if svRow.Clicked() {
						dlg.SaveToVault = !dlg.SaveToVault
					}
				}
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(ui.ButtonBase(u.Key("pauth-c")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.PendingAuth = nil
						dlg.ReplyCh <- authReply{ok: false}
					}
					okBtn := applyPressMicro(ui.ButtonBase(u.Key("pauth-ok")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, "确定").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if okBtn.Clicked() {
						val := dlg.InputValue
						if dlg.SaveToVault && dlg.ConnID != "" && strings.Contains(strings.ToLower(dlg.PromptLabel), "password") {
							if secID, err := c.Store.PutSecret(context.Background(), c.Vault, "", core.SecretPassword, []byte(val)); err == nil {
								for i := range c.Connections {
									if c.Connections[i].ID == dlg.ConnID {
										cn := c.Connections[i]
										cn.CredentialSecretID = secID
										_, _ = c.Store.SaveConnection(context.Background(), cn)
										break
									}
								}
							}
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
					ui.Text(u, "文件重名冲突").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					if closeButton(u, p, "conflict-x", "取消冲突处理", 28).Clicked() {
						open = false
					}
				})

			ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
				ui.Text(u, pr.RelPath).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				ui.Row(u).Gap(10).FillWidth().Children(func() {
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "本机").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.LocalSize)).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.LocalMTime.Format("01-02 15:04")).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextSecondary)
					})
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "远端").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.RemoteSize)).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.RemoteMTime.Format("01-02 15:04")).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextSecondary)
					})
				})

				allRow := applyPressMicro(ui.ButtonBase(u.Key("cf-apply-all")).Padding(6, 8).Gap(8).Radius(6).AlignItems(ui.Center))
				allRow.Children(func() {
					renderCheckSquare(u, p, dlg.ApplyToAll, p.Live)
					ui.Text(u, "应用到后续同名冲突").FontSize(11.5).TextColor(p.TextSecondary)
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
					skipB := applyPressMicro(ui.ButtonBase(u.Key("cf-skip")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderSubtle).AlignItems(ui.Center))
					skipB.Children(func() { ui.Text(u, "跳过").FontSize(12).TextColor(p.TextSecondary) })
					if skipB.Clicked() {
						reply(mewosftp.ConflictSkip)
					}

					renB := applyPressMicro(ui.ButtonBase(u.Key("cf-rename")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					renB.Children(func() { ui.Text(u, "重命名").FontSize(12).TextColor(p.TextPrimary) })
					if renB.Clicked() {
						reply(mewosftp.ConflictRename)
					}

					resB := applyPressMicro(ui.ButtonBase(u.Key("cf-resume")).Height(31).Padding(0, 12).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					resB.Children(func() { ui.Text(u, "续传").FontSize(12).TextColor(p.Live) })
					if resB.Clicked() {
						reply(mewosftp.ConflictResume)
					}

					owB := applyPressMicro(ui.ButtonBase(u.Key("cf-overwrite")).Height(31).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					owB.Children(func() { ui.Text(u, "覆盖").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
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
					title := fmt.Sprintf("确认多行粘贴 (%d 行)", dlg.LineCount)
					if dlg.Dangerous {
						col = p.Vermilion
						title = fmt.Sprintf("高危命令预警 (%d 行)", dlg.LineCount)
					}
					ui.Icon(u, theme.IconAlert).FontSize(14.5).TextColor(col).MarginRight(8)
					ui.Text(u, title).FontSize(14.5).FontWeight(600).TextColor(col).Grow(1)
					if closeButton(u, p, "paste-x", "取消粘贴", 28).Clicked() {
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
					cBtn := applyPressMicro(ui.ButtonBase(u.Key("mlp-cancel")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.PendingPaste = nil
					}

					stripBtn := applyPressMicro(ui.ButtonBase(u.Key("mlp-strip")).Height(31).Padding(0, 13).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
					stripBtn.Children(func() { ui.Text(u, "去除末尾换行").FontSize(12).TextColor(p.TextPrimary) })
					if stripBtn.Clicked() {
						clean := strings.TrimRight(dlg.RawText, "\r\n")
						term := dlg.Term
						c.PendingPaste = nil
						if term != nil {
							term.Paste(clean)
						}
					}

					rawBtn := applyPressMicro(ui.ButtonBase(u.Key("mlp-raw")).Height(31).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					rawBtn.Children(func() { ui.Text(u, "原样粘贴").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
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

func (c *Controller) renderCloseGuardModal(u *ui.Context, p theme.Palette) {
	dlg := c.PendingCloseGuard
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
					if closeButton(u, p, "close-guard-x", "取消关闭操作", 28).Clicked() {
						open = false
					}
				})
			ui.Column(u).Padding(16, 20).FillWidth().Children(func() {
				ui.Text(u, dlg.Message).FontSize(12.5).TextColor(p.TextSecondary)
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := applyPressMicro(ui.ButtonBase(u.Key("cg-cancel")).Height(31).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center).AutoFocus())
					cBtn.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextPrimary) })
					if cBtn.Clicked() {
						c.PendingCloseGuard = nil
					}

					okBtn := applyPressMicro(ui.ButtonBase(u.Key("cg-confirm")).Height(31).Padding(0, 15).Radius(7).Background(p.Vermilion).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, dlg.ConfirmLabel).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")) })
					if okBtn.Clicked() {
						fn := dlg.OnConfirm
						c.PendingCloseGuard = nil
						if fn != nil {
							fn()
						}
					}
				})
		})
	})
	if !open && c.PendingCloseGuard == dlg {
		c.PendingCloseGuard = nil
	}
}

// --- ~/.ssh/config Import Modal (UI-OV-11) ---

func (c *Controller) renderSSHConfigImportModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.ImportModalOpen, 520, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, "导入 ~/.ssh/config").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-imp-x", "关闭 SSH 配置导入", 28)
					if xBtn.Clicked() {
						c.ImportModalOpen = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(10).FillWidth().Children(func() {
				ui.Text(u, c.ImportSourcePath).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted)
				if len(c.ImportList) == 0 {
					ui.Row(u).Padding(18).Radius(8).Background(p.SubSheet).Justify(ui.Center).Children(func() {
						ui.Text(u, "未发现可导入主机").FontSize(12).TextColor(p.TextMuted)
					})
				} else {
					ui.Scroll(u).MaxHeight(260).FillWidth().Children(func() {
						ui.Column(u).Gap(4).FillWidth().Children(func() {
							for i := range c.ImportList {
								idx := i
								cand := &c.ImportList[idx]
								row := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("ws-imp-%d", idx))).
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
					cBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-imp-c")).Height(31).Padding(0, 13).Radius(7).AlignItems(ui.Center))
					cBtn.Children(func() { ui.Text(u, "关闭").FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						c.ImportModalOpen = false
					}

					if len(c.ImportList) > 0 {
						okBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-imp-ok")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
						okBtn.Children(func() { ui.Text(u, "导入所选").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if okBtn.Clicked() {
							ctx := context.Background()
							added, updated := 0, 0
							for _, cand := range c.ImportList {
								if !cand.Selected {
									continue
								}
								h := cand.Host
								var keyID string
								if h.IdentityFile != "" {
									if raw, err := os.ReadFile(h.IdentityFile); err == nil {
										keyID = c.ImportPrivateKeyBytes(h.Alias+"-key", raw, nil)
									}
								}
								auth := core.AuthAgent
								if keyID != "" {
									auth = core.AuthKey
								}
								_, isNew, err := c.Store.UpsertImportedConnection(ctx, core.Connection{
									FolderID:     c.ActiveFolderID,
									GroupName:    "SSH Config",
									Name:         h.Alias,
									Host:         h.HostName,
									Port:         h.Port,
									Username:     h.User,
									AuthType:     auth,
									KeyID:        keyID,
									JumpChain:    h.ProxyJump,
									KeepAliveSec: 15,
								})
								if err == nil {
									if isNew {
										added++
									} else {
										updated++
									}
								}
							}
							c.ReloadAllFromDB(ctx)
							c.ImportModalOpen = false
							c.PushToast(ToastSuccess, fmt.Sprintf("导入完成：新增 %d，更新 %d", added, updated))
						}
					}
				})
		})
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
					ErrorMsg:         "请输入私钥解密口令",
				}
			})
			return ""
		}
		c.PostUI(func() {
			c.KeyModal.Busy = false
			if c.KeyModal.Open {
				c.KeyModal.ErrorMsg = err.Error()
			}
			c.PushToast(ToastError, "导入失败: "+err.Error())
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
			c.KeyModal.ErrorMsg = "保存私钥失败：" + vault.SanitizeLogText(err.Error())
			c.PushToast(ToastError, c.KeyModal.ErrorMsg)
		})
		return ""
	}
	c.PostUI(func() {
		clear(c.KeyModal.PendingFileBytes)
		c.KeyModal = KeyModalState{}
		c.ReloadAllFromDB(ctx)
		c.selectManagedKey(saved.ID)
		msg := fmt.Sprintf("已导入密钥：%s (%s)", saved.Name, saved.Algorithm)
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
					ui.Text(u, "管理 SSH 密钥").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-kg-x", "关闭密钥管理", 28).Disabled(c.KeyModal.Busy)
					if xBtn.Clicked() && !c.KeyModal.Busy {
						c.KeyModal.Open = false
					}
				})

			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				renderSegmentedPills(u, p, "km-mode", []string{"生成密钥", "导入私钥"}, c.KeyModal.ModeIdx, func(idx int) {
					if c.KeyModal.Busy {
						return
					}
					c.KeyModal.ModeIdx = idx
					c.KeyModal.ErrorMsg = ""
				})
			})

			ui.Column(u.Key(fmt.Sprintf("km-body-%d", c.KeyModal.ModeIdx))).Padding(14, 20).Gap(12).FillWidth().
				Transition(theme.TransPage(0)).Children(func() {
				renderFormInputRow(u, p, "ws-kg-name", "名称", "mewossh-ed25519", &c.KeyModal.Name, true)
				if len(c.SSHKeyGroups) > 0 {
					renderAssetSelect(u, p, "ws-kg-group", "分组", "未分组", &c.KeyModal.GroupID, c.keyGroupChoices(false), c.KeyModal.Busy)
				}
				if c.KeyModal.ModeIdx == 0 {
					ui.Column(u).Gap(5).Children(func() {
						ui.Text(u, "算法").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
						renderSegmentedPills(u, p, "ws-kg-algo", []string{"Ed25519", "ECDSA P-256", "RSA 4096"}, c.KeyModal.AlgoIdx, func(idx int) {
							c.KeyModal.AlgoIdx = idx
						})
					})
					renderKeyPassphrase(u, p, "ws-kg-pass", "保护口令（可选）", &c.KeyModal.Passphrase)
				} else {
					if len(c.KeyModal.PendingFileBytes) > 0 {
						ui.Text(u, fmt.Sprintf("已选择私钥文件 (%d B)", len(c.KeyModal.PendingFileBytes))).
							FontSize(12).TextColor(p.Live)
					} else {
						c.renderKeyDropZone(u, p, "modal-key-drop")
						ui.Column(u).Gap(5).FillWidth().Children(func() {
							ui.Text(u, "私钥文本").FontSize(11.5).TextColor(p.TextSecondary)
							ui.TextAreaBase(u.Key("ws-kg-raw"), &c.KeyModal.RawKeyText).
								Height(86).FillWidth().Padding(8, 10).Radius(8).Border(1, p.BorderStrong).
								Background(p.SubSheet).Font(theme.ContextMono(u)).FontSize(12).
								Placeholder("-----BEGIN OPENSSH PRIVATE KEY-----")
						})
					}
					renderKeyPassphrase(u, p, "ws-kg-imppass", "解密口令", &c.KeyModal.Passphrase)
				}
				if c.KeyModal.ErrorMsg != "" {
					ui.Text(u, c.KeyModal.ErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
				}
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-kg-go")).Height(31).Padding(0, 16).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center).Disabled(c.KeyModal.Busy))
					lb := "生成"
					if c.KeyModal.ModeIdx == 1 {
						lb = "导入"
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
									c.KeyModal.ErrorMsg = "保存密钥失败：" + vault.SanitizeLogText(err.Error())
								})
								return
							}
							c.PostUI(func() {
								c.KeyModal = KeyModalState{}
								c.ReloadAllFromDB(ctx)
								c.selectManagedKey(saved.ID)
								c.PushToast(ToastSuccess, "已生成密钥："+name)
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

func renderKeyPassphrase(u *ui.Context, p theme.Palette, key, label string, value *string) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).TextColor(p.TextSecondary)
		ui.TextInputBase(u.Key(key), value).Password().Placeholder("无口令留空").Height(36).
			FillWidth().Padding(0, 11).Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong)
	})
}

// --- Port-Forward Rule & Outbound Proxy Modals (UI-OV-06 / UI-OV-07) ---

func (c *Controller) renderProxyModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.ProxyModal.Open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, "出站代理").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "prx-x", "关闭代理设置", 28)
					if xBtn.Clicked() {
						c.ProxyModal.Open = false
					}
				})
			ui.Column(u).Padding(14, 20).Gap(11).FillWidth().Children(func() {
				renderFormInputRow(u, p, "prx-name", "名称", "Corp-SOCKS5", &c.ProxyModal.Name, true)
				renderSegmentedPills(u, p, "prx-proto", []string{"SOCKS5", "HTTP CONNECT"}, c.ProxyModal.ProtoIdx, func(idx int) {
					c.ProxyModal.ProtoIdx = idx
				})
				ui.Row(u).Gap(10).FillWidth().Children(func() {
					ui.Column(u).Grow(2).Children(func() {
						renderFormInputRow(u, p, "prx-host", "代理地址", "127.0.0.1", &c.ProxyModal.Host, true)
					})
					ui.Column(u).Width(96).Children(func() {
						renderFormInputRow(u, p, "prx-port", "端口", "7890", &c.ProxyModal.Port, true)
					})
				})
				ui.Row(u).Gap(10).FillWidth().Children(func() {
					ui.Column(u).Grow(1).Children(func() {
						renderFormInputRow(u, p, "prx-user", "用户名 (可选)", "", &c.ProxyModal.Username, true)
					})
					ui.Column(u).Grow(1).Children(func() {
						renderFormInputRow(u, p, "prx-pass", "密码 (可选)", "", &c.ProxyModal.Password, true)
					})
				})
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					saveB := applyPressMicro(ui.ButtonBase(u.Key("prx-save")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					saveB.Children(func() { ui.Text(u, "保存").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if saveB.Clicked() && strings.TrimSpace(c.ProxyModal.Host) != "" {
						ctx := context.Background()
						port, _ := strconv.Atoi(strings.TrimSpace(c.ProxyModal.Port))
						if port <= 0 {
							port = 1080
						}
						proto := "socks5"
						if c.ProxyModal.ProtoIdx == 1 {
							proto = "http"
						}
						var secID string
						if c.ProxyModal.Password != "" {
							secID, _ = c.Store.PutSecret(ctx, c.Vault, "", core.SecretProxyPassword, []byte(c.ProxyModal.Password))
						}
						saved, err := c.Store.SaveProxy(ctx, core.ProxyConfig{
							ID:               c.ProxyModal.EditingID,
							Name:             strings.TrimSpace(c.ProxyModal.Name),
							Protocol:         proto,
							Host:             strings.TrimSpace(c.ProxyModal.Host),
							Port:             port,
							Username:         strings.TrimSpace(c.ProxyModal.Username),
							PasswordSecretID: secID,
						})
						if err == nil {
							c.ReloadAllFromDB(ctx)
							c.ProxyModal.Open = false
							c.PushToast(ToastSuccess, "已保存代理："+saved.Name)
						}
					}
				})
		})
	})
}

// --- Folder Creation, .mwb Encrypted Backup, SFTP Mkdir/Touch/Rename & Chmod Modals ---

func (c *Controller) renderFolderModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.FolderModal.Open, 380, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(44).Padding(0, 20).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, "新建文件夹").FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if closeButton(u, p, "folder-x", "取消新建文件夹", 28).Clicked() {
					c.FolderModal.Open = false
				}
			})
			ui.Column(u).Padding(14, 20).FillWidth().Children(func() {
				renderFormInputRow(u, p, "fld-in-name", "名称", "生产集群", &c.FolderModal.Name, false)
			})
			ui.Row(u).Height(48).Padding(0, 20).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				cB := applyPressMicro(ui.ButtonBase(u.Key("fld-c")).Height(30).Padding(0, 12).Radius(6).AlignItems(ui.Center))
				cB.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextSecondary) })
				if cB.Clicked() {
					c.FolderModal.Open = false
				}
				okB := applyPressMicro(ui.ButtonBase(u.Key("fld-ok")).Height(30).Padding(0, 15).Radius(6).Background(p.InvertBg).AlignItems(ui.Center))
				okB.Children(func() { ui.Text(u, "创建").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
				if okB.Clicked() && strings.TrimSpace(c.FolderModal.Name) != "" {
					saved, err := c.Store.SaveFolder(context.Background(), core.Folder{
						ParentID: c.FolderModal.ParentID,
						Name:     strings.TrimSpace(c.FolderModal.Name),
					})
					if err == nil {
						c.ReloadAllFromDB(context.Background())
						c.ActiveFolderID = saved.ID
						c.FolderModal.Open = false
						c.PushToast(ToastSuccess, "已创建文件夹："+saved.Name)
					}
				}
			})
		})
	})
}

func (c *Controller) renderBackupModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.BackupModal.Open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, "加密备份 (.mwb)").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				xBtn := closeButton(u, p, "mwb-x", "关闭加密备份", 28).Disabled(c.BackupModal.Busy)
				if xBtn.Clicked() {
					c.BackupModal.Open = false
				}
			})
			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				modeIdx := 0
				if c.BackupModal.IsImport {
					modeIdx = 1
				}
				renderSegmentedPills(u, p, "mwb-mode", []string{"导出备份", "恢复备份"}, modeIdx, func(idx int) {
					c.BackupModal.IsImport = idx == 1
					c.BackupModal.StatusMsg = ""
				})
			})
			ui.Column(u).Padding(14, 20).Gap(11).FillWidth().Children(func() {
				renderFormInputRow(u, p, "mwb-pw", "备份加密口令", "至少 4 位...", &c.BackupModal.Passphrase, true)
				if c.BackupModal.StatusMsg != "" {
					col := p.Live
					if c.BackupModal.IsErr {
						col = p.Vermilion
					}
					ui.Text(u, c.BackupModal.StatusMsg).FontSize(11.5).TextColor(col)
				}
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				goBtn := applyPressMicro(ui.ButtonBase(u.Key("mwb-go")).Height(31).Padding(0, 16).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center).Disabled(c.BackupModal.Busy))
				lb := "导出..."
				if c.BackupModal.IsImport {
					lb = "选择文件恢复..."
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
								Title:       "保存加密备份",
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
									c.PushToast(ToastSuccess, "已导出备份："+filepath.Base(dest))
								}
							})
							return
						}

						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Parent: win,
							Title:  "选择 .mwb 备份文件",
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
						c.PostUI(func() {
							c.BackupModal.Busy = false
							if iErr != nil {
								c.BackupModal.IsErr = true
								c.BackupModal.StatusMsg = iErr.Error()
								return
							}
							c.ReloadAllFromDB(ctx)
							c.BackupModal.Open = false
							c.BackupModal.Passphrase = ""
							c.PushToast(ToastSuccess, fmt.Sprintf("已恢复 %d 台主机、%d 把密钥", stats.Connections, stats.SSHKeys))
						})
					}()
				}
			})
		})
	})
}

func (c *Controller) renderSFTPPromptModal(u *ui.Context, p theme.Palette) {
	st := c.SFTPPromptModal
	heading, action := "新建文件夹", "创建"
	if st.Kind == "touch" {
		heading = "新建文件"
	} else if st.Kind == "rename" {
		heading, action = "重命名", "保存"
	} else if st.Kind == "delete" {
		heading, action = "删除远端项目", "删除"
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
				if closeButton(u, p, "sftp-prompt-close", "关闭", 28).Clicked() {
					st.Open = false
				}
			})
			ui.Column(u).Padding(15, 18).Gap(8).FillWidth().Children(func() {
				dir := vault.RedactDisplay(st.Dir, c.PrivacyMask)
				scope := "本机"
				if st.IsRemote {
					scope = "远端"
				}
				ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(u, scope).FontSize(11).FontWeight(600).TextColor(p.Accent)
					ui.Text(u, dir).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
						Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir)
				})
				if st.Kind == "delete" {
					ui.Text(u, "确认删除「"+vault.RedactDisplay(st.InputName, c.PrivacyMask)+"」？").FillWidth().
						FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
					if st.Error != "" {
						ui.Text(u, st.Error).FillWidth().FontSize(11.5).TextColor(p.Vermilion)
					}
					return
				}
				ui.Text(u, "名称").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
				border := p.BorderStrong
				if st.Error != "" {
					border = p.Vermilion
				}
				ui.Row(u).Height(controlSize(u, 35)).Padding(0, 10).Radius(8).Background(p.SubSheet).
					Border(1, border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(u.Key("sftp-pr-in"), &st.InputName).Font(theme.ContextMono(u)).FontSize(12).
						Label("名称").Placeholder("输入名称").PlaceholderColor(p.TextMuted).AutoFocus().Grow(1).Disabled(st.Busy).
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
				cancel := applyPressMicro(ui.ButtonBase(u.Key("sftp-pr-cancel")).Height(controlSize(u, 30)).Padding(0, 13).Radius(7).
					Border(1, p.BorderStrong).AlignItems(ui.Center))
				if cancel.Hovered() {
					cancel.Background(p.Hover)
				}
				cancel.Children(func() { ui.Text(u, "取消").FontSize(12).TextColor(p.TextSecondary) })
				if cancel.Clicked() {
					st.Open = false
				}
				disabled := st.Busy || st.Kind != "delete" && strings.TrimSpace(st.InputName) == ""
				ok := applyPressMicro(ui.ButtonBase(u.Key("sftp-pr-ok")).Height(controlSize(u, 30)).MinWidth(65).Padding(0, 13).Gap(6).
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
					ui.Text(u, "权限 · "+c.ChmodModal.Name).Font(theme.ContextMono(u)).FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := closeButton(u, p, "ws-chm-x", "关闭文件权限设置", 28)
					if xBtn.Clicked() {
						c.ChmodModal.Open = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(9).FillWidth().Children(func() {
				roles := []string{"所有者", "所属组", "其他"}
				perms := []string{"r", "w", "x"}
				for rIdx, role := range roles {
					r := rIdx
					ui.Row(u).Height(34).Padding(0, 12).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Text(u, role).FontSize(12).TextColor(p.TextPrimary).Grow(1)
						ui.Row(u).Gap(12).Children(func() {
							for pIdx, pm := range perms {
								bit := r*3 + pIdx
								b := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("ws-chm-%d", bit))).Padding(4, 7).Gap(5).Radius(5).AlignItems(ui.Center))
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
					ui.Text(u, "预览").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
					ui.Text(u, fmt.Sprintf("%04o · %s", oct, sym)).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.Live)
				})
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-chm-apply")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, "应用").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if okBtn.Clicked() {
						tab := c.ChmodModal.Tab
						remotePath := c.ChmodModal.Path
						mode := os.FileMode(oct)
						c.ChmodModal.Open = false
						if tab != nil && tab.SFTPSvc != nil {
							svc := tab.SFTPSvc
							tid := c.PushToast(ToastLoading, "正在更新权限…")
							go func() {
								err := svc.ChmodRemote(remotePath, mode)
								c.PostTabUI(tab, func() {
									if err != nil {
										c.FinishToast(tid, ToastError, "权限更新失败："+vault.RedactDisplay(err.Error(), c.PrivacyMask))
										return
									}
									c.FinishToast(tid, ToastSuccess, fmt.Sprintf("权限已更新为 %04o", oct))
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
