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
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (c *Controller) renderAllModals(u *ui.Context, p theme.Palette) {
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
	if c.PendingConflict != nil {
		c.renderConflictModal(u, p)
	}
	if c.PendingPaste != nil {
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
	if c.SFTPPromptModal.Open {
		c.renderSFTPPromptModal(u, p)
	}
	if c.ChmodModal.Open {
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
				kind: "主机", title: "连接 " + conn.Name, subtitle: sub, hint: "SSH",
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
					ui.Text(u, "ESC").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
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
								ui.Text(u, it.subtitle).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							})
							hCol := p.TextMuted
							if it.hint == "运行中" {
								hCol = p.Live
							}
							ui.Text(u, it.hint).Font(theme.MonoFont).FontSize(11).TextColor(hCol)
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
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("hf-x")).Padding(5).Radius(6))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13.5).TextColor(p.TextMuted) })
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
							ui.Text(u, keyLabel).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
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
						ui.Text(u, prxLabel).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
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
						ui.Text(u, c.HostForm.TestMsg).Font(theme.MonoFont).FontSize(11).TextColor(col).SingleLine()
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
				})

			if pr.Mismatch {
				ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
					ui.Text(u, pr.HostPort+" 返回的公钥与本地记录不符：").FontSize(12).TextColor(p.TextSecondary)
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "原指纹").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, pr.OldFingerprint).Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary)
					})
					ui.Column(u).Padding(10, 14).Gap(2).Radius(8).Background(p.VermilionSoft).Border(1, p.Vermilion).Children(func() {
						ui.Text(u, "新指纹").FontSize(11).FontWeight(600).TextColor(p.Vermilion)
						ui.Text(u, pr.Fingerprint).Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.Vermilion)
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
					ui.Text(u, pr.HostPort).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
					ui.Column(u).Padding(11, 14).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, pr.KeyType).Font(theme.MonoFont).FontSize(11).TextColor(p.Live)
						ui.Text(u, pr.Fingerprint).Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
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
					ui.Text(u, "身份验证 · "+dlg.HostLabel).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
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
				})

			ui.Column(u).Padding(16, 20).Gap(11).FillWidth().Children(func() {
				ui.Text(u, pr.RelPath).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				ui.Row(u).Gap(10).FillWidth().Children(func() {
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "本机").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.LocalSize)).Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.LocalMTime.Format("01-02 15:04")).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextSecondary)
					})
					ui.Column(u).Grow(1).Padding(10, 12).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(u, "远端").FontSize(11).TextColor(p.TextMuted)
						ui.Text(u, mewosftp.FormatIECBytes(pr.RemoteSize)).Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(u, pr.RemoteMTime.Format("01-02 15:04")).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextSecondary)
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
					ui.Text(u, preview).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextPrimary)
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
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-imp-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						c.ImportModalOpen = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(10).FillWidth().Children(func() {
				ui.Text(u, c.ImportSourcePath).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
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
									ui.Text(u, cand.Host.Alias).Width(150).Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
									ui.Text(u, fmt.Sprintf("%s@%s:%d", cand.Host.User, cand.Host.HostName, cand.Host.Port)).
										Grow(1).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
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
	if vErr := ValidatePrivateKeyCandidate(raw); vErr != nil {
		c.PostUI(func() {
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
			c.PostUI(func() {
				c.KeyModal = KeyModalState{
					Open:             true,
					ModeIdx:          1,
					Name:             name,
					PendingFileBytes: append([]byte(nil), raw...),
					ErrorMsg:         "请输入私钥解密口令",
				}
			})
			return ""
		}
		c.PostUI(func() {
			if c.KeyModal.Open {
				c.KeyModal.ErrorMsg = err.Error()
			}
			c.PushToast(ToastError, "导入失败: "+err.Error())
		})
		return ""
	}

	ctx := context.Background()
	secID, err := c.Store.PutSecret(ctx, c.Vault, "", core.SecretPrivateKey, raw)
	if err != nil {
		c.PostUI(func() { c.PushToast(ToastError, "保存私钥失败: "+err.Error()) })
		return ""
	}
	var passSecID string
	if len(passphrase) > 0 {
		passSecID, _ = c.Store.PutSecret(ctx, c.Vault, "", core.SecretKeyPassphrase, passphrase)
	}
	algo := "Ed25519"
	if strings.HasPrefix(pubLine, "ssh-rsa") {
		algo = "RSA"
	} else if strings.HasPrefix(pubLine, "ecdsa-") {
		algo = "ECDSA"
	}
	saved, err := c.Store.SaveSSHKey(ctx, core.SSHKeyRecord{
		Name:               name,
		Algorithm:          algo,
		Bits:               bits,
		FingerprintSHA256:  fp,
		PublicKey:          pubLine,
		PrivateKeySecretID: secID,
		PassphraseSecretID: passSecID,
	})
	if err != nil {
		return ""
	}
	c.PostUI(func() {
		c.KeyModal.Open = false
		c.KeyModal.Passphrase = ""
		c.KeyModal.RawKeyText = ""
		c.KeyModal.PendingFileBytes = nil
		c.ReloadAllFromDB(ctx)
		c.SelectedKey = 0
		msg := fmt.Sprintf("已导入密钥：%s (%s)", saved.Name, saved.Algorithm)
		c.KeyDropIsError = false
		c.KeyDropStatus = msg
		c.PushToast(ToastSuccess, msg)
	})
	return saved.ID
}

func (c *Controller) renderKeyModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.KeyModal.Open, 480, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, "管理 SSH 密钥").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-kg-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						c.KeyModal.Open = false
					}
				})

			ui.Row(u).Padding(12, 20, 4, 20).Children(func() {
				renderSegmentedPills(u, p, "km-mode", []string{"生成密钥", "导入私钥"}, c.KeyModal.ModeIdx, func(idx int) {
					c.KeyModal.ModeIdx = idx
					c.KeyModal.ErrorMsg = ""
				})
			})

			ui.Column(u.Key(fmt.Sprintf("km-body-%d", c.KeyModal.ModeIdx))).Padding(14, 20).Gap(12).FillWidth().
				Transition(theme.TransPage(0)).Children(func() {
				renderFormInputRow(u, p, "ws-kg-name", "名称", "mewossh-ed25519", &c.KeyModal.Name, true)
				if c.KeyModal.ModeIdx == 0 {
					ui.Column(u).Gap(5).Children(func() {
						ui.Text(u, "算法").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
						renderSegmentedPills(u, p, "ws-kg-algo", []string{"Ed25519", "ECDSA P-256", "RSA 4096"}, c.KeyModal.AlgoIdx, func(idx int) {
							c.KeyModal.AlgoIdx = idx
						})
					})
					renderFormInputRow(u, p, "ws-kg-pass", "保护口令 (可选)", "无口令留空", &c.KeyModal.Passphrase, true)
				} else {
					if len(c.KeyModal.PendingFileBytes) > 0 {
						ui.Text(u, fmt.Sprintf("已选择私钥文件 (%d B)", len(c.KeyModal.PendingFileBytes))).
							FontSize(12).TextColor(p.Live)
					} else {
						c.renderKeyDropZone(u, p, "modal-key-drop")
						renderFormInputRow(u, p, "ws-kg-raw", "或粘贴私钥文本", "-----BEGIN OPENSSH PRIVATE KEY----- ...", &c.KeyModal.RawKeyText, true)
					}
					renderFormInputRow(u, p, "ws-kg-imppass", "解密口令 (无口令留空)", "输入口令...", &c.KeyModal.Passphrase, true)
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
						if c.KeyModal.ModeIdx == 1 {
							raw := c.KeyModal.PendingFileBytes
							if len(raw) == 0 {
								raw = []byte(c.KeyModal.RawKeyText)
							}
							var pass []byte
							if c.KeyModal.Passphrase != "" {
								pass = []byte(c.KeyModal.Passphrase)
							}
							c.ImportPrivateKeyBytes(name, raw, pass)
							return
						}

						algos := []string{"ed25519", "ecdsa-p256", "rsa-4096"}
						algo := algos[min(c.KeyModal.AlgoIdx, 2)]
						pass := c.KeyModal.Passphrase
						c.KeyModal.Busy = true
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
							privSecID, err := c.Store.PutSecret(ctx, c.Vault, "", core.SecretPrivateKey, gen.PrivatePEM)
							if err != nil {
								c.PostUI(func() { c.KeyModal.Busy = false })
								return
							}
							var passSecID string
							if pass != "" {
								passSecID, _ = c.Store.PutSecret(ctx, c.Vault, "", core.SecretKeyPassphrase, []byte(pass))
							}
							_, _ = c.Store.SaveSSHKey(ctx, core.SSHKeyRecord{
								Name:               name,
								Algorithm:          gen.Algorithm,
								Bits:               gen.Bits,
								FingerprintSHA256:  gen.Fingerprint,
								PublicKey:          gen.PublicKey,
								PrivateKeySecretID: privSecID,
								PassphraseSecretID: passSecID,
							})
							c.PostUI(func() {
								c.KeyModal.Busy = false
								c.KeyModal.Open = false
								c.KeyModal.Passphrase = ""
								c.ReloadAllFromDB(ctx)
								c.SelectedKey = 0
								c.PushToast(ToastSuccess, "已生成密钥："+name)
							})
						}()
					}
				})
		})
	})
}

// --- Port-Forward Rule & Outbound Proxy Modals (UI-OV-06 / UI-OV-07) ---

func (c *Controller) renderNewTunnelModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.TunnelModal.Open, 460, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, "新建端口转发").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-tun-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						c.TunnelModal.Open = false
					}
				})

			ui.Column(u).Padding(14, 20).Gap(11).FillWidth().Children(func() {
				renderFormInputRow(u, p, "tun-name", "名称", "PG-Primary", &c.TunnelModal.Name, true)
				renderSegmentedPills(u, p, "tun-kind", []string{"-L 本地", "-D SOCKS5", "-R 远端"}, c.TunnelModal.KindIdx, func(idx int) {
					c.TunnelModal.KindIdx = idx
				})
				if len(c.Connections) > 0 {
					idx := min(c.TunnelModal.ConnIdx, len(c.Connections)-1)
					connBtn := applyPressMicro(ui.ButtonBase(u.Key("tun-conn-pick")).Height(36).Padding(0, 12).Radius(8).
						Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center))
					connBtn.Children(func() {
						ui.Text(u, "承载主机："+c.Connections[idx].Name).FontSize(12).TextColor(p.TextPrimary).Grow(1)
						ui.Text(u, "切换 ▾").FontSize(11).TextColor(p.TextMuted)
					})
					if connBtn.Clicked() {
						c.TunnelModal.ConnIdx = (idx + 1) % len(c.Connections)
					}
				}
				renderFormInputRow(u, p, "tun-bport", "监听端口", "15432", &c.TunnelModal.BindPort, true)
				if c.TunnelModal.KindIdx != 1 {
					ui.Row(u).Gap(10).FillWidth().Children(func() {
						ui.Column(u).Grow(2).Children(func() {
							renderFormInputRow(u, p, "tun-thost", "目标地址", "127.0.0.1", &c.TunnelModal.TargetHost, true)
						})
						ui.Column(u).Width(100).Children(func() {
							renderFormInputRow(u, p, "tun-tport", "目标端口", "5432", &c.TunnelModal.TargetPort, true)
						})
					})
				}

				renderPrefSwitchCompact(u, p, "tun-bind-all", "允许局域网访问 (0.0.0.0)", c.TunnelModal.BindAll, func() {
					c.TunnelModal.BindAll = !c.TunnelModal.BindAll
				})
				renderPrefSwitchCompact(u, p, "tun-auto", "随主机连接自动开启", c.TunnelModal.AutoStart, func() {
					c.TunnelModal.AutoStart = !c.TunnelModal.AutoStart
				})
			})

			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := applyPressMicro(ui.ButtonBase(u.Key("tun-save")).Height(31).Padding(0, 16).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() { ui.Text(u, "保存").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
					if okBtn.Clicked() {
						kinds := []string{"L", "D", "R"}
						bPort, _ := strconv.Atoi(strings.TrimSpace(c.TunnelModal.BindPort))
						tPort, _ := strconv.Atoi(strings.TrimSpace(c.TunnelModal.TargetPort))
						if bPort <= 0 {
							bPort = 10808
						}
						bindAddr := "127.0.0.1"
						if c.TunnelModal.BindAll {
							bindAddr = "0.0.0.0"
						}
						var connID string
						if len(c.Connections) > 0 {
							connID = c.Connections[min(c.TunnelModal.ConnIdx, len(c.Connections)-1)].ID
						}
						saved, err := c.Store.SavePortForward(context.Background(), core.PortForwardRule{
							ID:           c.TunnelModal.EditingID,
							ConnectionID: connID,
							Name:         strings.TrimSpace(c.TunnelModal.Name),
							Kind:         kinds[c.TunnelModal.KindIdx],
							BindAddr:     bindAddr,
							BindPort:     bPort,
							TargetHost:   strings.TrimSpace(c.TunnelModal.TargetHost),
							TargetPort:   tPort,
							AutoStart:    c.TunnelModal.AutoStart,
						})
						if err == nil {
							c.ReloadAllFromDB(context.Background())
							c.TunnelModal.Open = false
							c.PushToast(ToastSuccess, "已保存转发："+saved.Name)
						}
					}
				})
		})
	})
}

func (c *Controller) renderProxyModal(u *ui.Context, p theme.Palette) {
	renderModalShell(u, p, &c.ProxyModal.Open, 440, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(46).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(u, "出站代理").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("prx-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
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
				xBtn := applyPressMicro(ui.ButtonBase(u.Key("mwb-x")).Padding(4).Radius(5))
				xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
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
	st := &c.SFTPPromptModal
	heading := "新建文件夹"
	if st.Kind == "touch" {
		heading = "新建文件"
	} else if st.Kind == "rename" {
		heading = "重命名"
	}
	renderModalShell(u, p, &st.Open, 380, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(44).Padding(0, 20).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, heading).FontSize(14).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
			})
			ui.Column(u).Padding(14, 20).FillWidth().Children(func() {
				renderFormInputRow(u, p, "sftp-pr-in", "名称", "输入名称...", &st.InputName, true)
			})
			ui.Row(u).Height(48).Padding(0, 20).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				okB := applyPressMicro(ui.ButtonBase(u.Key("sftp-pr-ok")).Height(30).Padding(0, 15).Radius(6).Background(p.InvertBg).AlignItems(ui.Center))
				okB.Children(func() { ui.Text(u, "确定").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
				if okB.Clicked() && strings.TrimSpace(st.InputName) != "" && st.Tab != nil {
					name := strings.TrimSpace(st.InputName)
					tab := st.Tab
					kind := st.Kind
					oldP := st.OldPath
					isRem := st.IsRemote && !tab.IsLocal
					st.Open = false
					go func() {
						if isRem {
							if tab.SFTPSvc == nil {
								return
							}
							var err error
							switch kind {
							case "mkdir":
								err = tab.SFTPSvc.MkdirRemote(path.Join(tab.RemoteCWD, name))
							case "touch":
								err = tab.SFTPSvc.CreateEmptyRemoteFile(path.Join(tab.RemoteCWD, name))
							case "rename":
								err = tab.SFTPSvc.RenameRemote(oldP, path.Join(path.Dir(oldP), name))
							}
							if err != nil {
								c.PostUI(func() { c.PushToast(ToastError, "操作失败: "+err.Error()) })
							} else {
								c.PostUI(func() { c.PushToast(ToastSuccess, "已完成："+name) })
								c.NavigateRemoteDir(tab, tab.RemoteCWD)
							}
						} else {
							var err error
							switch kind {
							case "mkdir":
								err = os.MkdirAll(filepath.Join(tab.LocalCWD, name), 0o755)
							case "touch":
								err = os.WriteFile(filepath.Join(tab.LocalCWD, name), nil, 0o644)
							case "rename":
								err = os.Rename(oldP, filepath.Join(filepath.Dir(oldP), name))
							}
							if err == nil {
								c.PostUI(func() { c.PushToast(ToastSuccess, "已完成："+name) })
								c.NavigateLocalDir(tab, tab.LocalCWD)
							}
						}
					}()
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
					ui.Text(u, "权限 · "+c.ChmodModal.Name).Font(theme.MonoFont).FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-chm-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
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
									ui.Text(u, pm).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary)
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
					ui.Text(u, fmt.Sprintf("%04o · %s", oct, sym)).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.Live)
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
							go func() {
								if err := tab.SFTPSvc.ChmodRemote(remotePath, mode); err == nil {
									c.PostUI(func() { c.PushToast(ToastSuccess, fmt.Sprintf("权限已更新为 %04o", oct)) })
									c.NavigateRemoteDir(tab, tab.RemoteCWD)
								}
							}()
						}
					}
				})
		})
	})
}

// --- Server Information Detail Modal (Requirement 2: 点开查看服务器信息) ---

func (c *Controller) formatServerSummaryText(tab *SessionTab) string {
	if tab == nil {
		return ""
	}
	m := tab.Metrics
	endpoint := "本机 Shell"
	if !tab.IsLocal {
		endpoint = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
	}
	osText := m.PrettyOS
	if osText == "" {
		osText = m.OSRelease
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("会话: %s (%s)", tab.Title, endpoint))
	if m.Hostname != "" {
		lines = append(lines, "主机名: "+vault.RedactDisplay(m.Hostname, c.PrivacyMask))
	}
	if osText != "" {
		lines = append(lines, "系统: "+osText)
	}
	if m.OSRelease != "" || m.Arch != "" {
		lines = append(lines, strings.TrimSpace("内核/架构: "+m.OSRelease+" "+m.Arch))
	}
	if m.CPUModel != "" || m.CPUCores > 0 {
		lines = append(lines, fmt.Sprintf("处理器: %s (%d 核) · 当前 %.1f%%", m.CPUModel, m.CPUCores, m.CPUPercent))
	}
	if m.MemTotalBytes > 0 {
		lines = append(lines, fmt.Sprintf("内存: %s / %s", mewosftp.FormatIECBytes(int64(m.MemUsedBytes)), mewosftp.FormatIECBytes(int64(m.MemTotalBytes))))
	}
	if m.DiskTotalBytes > 0 {
		lines = append(lines, fmt.Sprintf("存储 (%s): %s / %s (%.1f%%)", m.DiskMount, mewosftp.FormatIECBytes(int64(m.DiskUsedBytes)), mewosftp.FormatIECBytes(int64(m.DiskTotalBytes)), m.DiskUsedPct))
	}
	lines = append(lines, "运行时长: "+monitor.FormatUptime(m.UptimeSec))
	return strings.Join(lines, "\n")
}

func (c *Controller) renderServerInfoModal(u *ui.Context, p theme.Palette) {
	tab := c.ActiveSession()
	if tab == nil {
		c.ServerInfoModalOpen = false
		return
	}
	m := tab.Metrics

	renderModalShell(u, p, &c.ServerInfoModalOpen, 540, func() {
		ui.Column(u).FillWidth().Children(func() {
			// Header
			ui.Row(u).Height(48).Padding(0, 20).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Icon(u, theme.IconServer).FontSize(15).TextColor(p.Live)
					ui.Text(u, "服务器信息").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary)
					tagTxt := "SSH 远端"
					if tab.IsLocal {
						tagTxt = "本机环境"
					}
					ui.Row(u).Height(20).Padding(0, 7).Radius(5).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Text(u, tagTxt).FontSize(10.5).FontWeight(500).TextColor(p.TextSecondary)
					})
					ui.Spacer(u)
					xBtn := applyPressMicro(ui.ButtonBase(u.Key("srv-info-x")).Padding(4).Radius(5))
					xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						c.ServerInfoModalOpen = false
					}
				})

			// Scrollable Details Body
			ui.Scroll(u).MaxHeight(520).FillWidth().Children(func() {
				ui.Column(u).Padding(16, 20).Gap(14).FillWidth().Children(func() {
					// Section 1: System & Hardware Overview
					ui.Column(u).Padding(13, 15).Gap(7).Radius(10).Background(p.SubSheet).FillWidth().Children(func() {
						ui.Text(u, "系统与硬件").FontSize(11.5).FontWeight(600).TextColor(p.TextMuted).MarginBottom(2)

						hn := m.Hostname
						if hn == "" {
							hn = tab.Title
						}
						renderQuietKeyVal(u, p, "主机名", vault.RedactDisplay(hn, c.PrivacyMask))

						endpoint := "本机 Shell"
						if !tab.IsLocal {
							endpoint = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
							if tab.RTTText != "" {
								endpoint += " · " + tab.RTTText
							}
						}
						renderQuietKeyVal(u, p, "连接端点", endpoint)

						osDisplay := m.PrettyOS
						if osDisplay == "" {
							osDisplay = m.OSRelease
						}
						if osDisplay == "" {
							osDisplay = "--"
						}
						renderQuietKeyVal(u, p, "操作系统", osDisplay)

						kernArch := strings.TrimSpace(m.OSRelease)
						if m.Arch != "" {
							if kernArch != "" {
								kernArch += " · " + m.Arch
							} else {
								kernArch = m.Arch
							}
						}
						if kernArch != "" {
							renderQuietKeyVal(u, p, "内核与架构", kernArch)
						}

						cpuDesc := m.CPUModel
						if m.CPUCores > 0 {
							if cpuDesc != "" {
								cpuDesc = fmt.Sprintf("%s (%d 核)", cpuDesc, m.CPUCores)
							} else {
								cpuDesc = fmt.Sprintf("%d 逻辑核心", m.CPUCores)
							}
						}
						if cpuDesc != "" {
							renderQuietKeyVal(u, p, "处理器", cpuDesc)
						}

						renderQuietKeyVal(u, p, "运行时长", monitor.FormatUptime(m.UptimeSec))
						if !tab.IsLocal && (m.Load1 > 0 || m.Load5 > 0 || m.Load15 > 0) {
							renderQuietKeyVal(u, p, "平均负载 (1/5/15m)", fmt.Sprintf("%.2f / %.2f / %.2f", m.Load1, m.Load5, m.Load15))
						}
					})

					// Section 2: Real-Time Compute & Memory Cards
					ui.Row(u).Gap(10).FillWidth().Children(func() {
						ui.Column(u).Grow(1).Padding(12, 14).Gap(6).Radius(10).Background(p.SubSheet).Children(func() {
							ui.Row(u).AlignItems(ui.Center).Children(func() {
								ui.Icon(u, theme.IconCpu).FontSize(13).TextColor(p.Live).MarginRight(6)
								ui.Text(u, "处理器占用").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary).Grow(1)
								ui.Text(u, fmt.Sprintf("%.1f%%", m.CPUPercent)).Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
							})
							renderThinTrack(u, p.BorderSubtle, metricBarColor(p, m.CPUPercent), float32(m.CPUPercent/100.0), 4.5)
						})

						memPct := float64(0)
						memSub := "--"
						if m.MemTotalBytes > 0 {
							memPct = float64(m.MemUsedBytes) / float64(m.MemTotalBytes) * 100.0
							memSub = fmt.Sprintf("%s / %s", formatCompactGiB(m.MemUsedBytes), formatCompactGiB(m.MemTotalBytes))
						}
						ui.Column(u).Grow(1).Padding(12, 14).Gap(6).Radius(10).Background(p.SubSheet).Children(func() {
							ui.Row(u).AlignItems(ui.Center).Children(func() {
								ui.Icon(u, theme.IconActivity).FontSize(13).TextColor(p.Live).MarginRight(6)
								ui.Text(u, "物理内存").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary).Grow(1)
								ui.Text(u, memSub).Font(theme.MonoFont).FontSize(11.5).FontWeight(600).TextColor(p.TextPrimary)
							})
							renderThinTrack(u, p.BorderSubtle, metricBarColor(p, memPct), float32(memPct/100.0), 4.5)
						})
					})

					// Section 3: Disk Mounts
					if len(m.Disks) > 0 {
						ui.Column(u).Padding(13, 15).Gap(9).Radius(10).Background(p.SubSheet).FillWidth().Children(func() {
							ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Icon(u, theme.IconHardDrive).FontSize(13).TextColor(p.TextSecondary)
								ui.Text(u, "存储挂载").FontSize(11.5).FontWeight(600).TextColor(p.TextMuted)
							})
							for i, d := range m.Disks {
								dsk := d
								ui.Column(u.Key(fmt.Sprintf("srv-dsk-%d", i))).Gap(4).FillWidth().Children(func() {
									ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(u, dsk.Mount).Font(theme.MonoFont).FontSize(11.5).FontWeight(600).TextColor(p.TextPrimary)
										ui.Text(u, dsk.Filesystem).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).Grow(1).SingleLine()
										ui.Text(u, fmt.Sprintf("%s / %s (%.0f%%)", formatCompactGiB(dsk.UsedBytes), formatCompactGiB(dsk.TotalBytes), dsk.UsedPct)).
											Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
									})
									renderThinTrack(u, p.BorderSubtle, metricBarColor(p, dsk.UsedPct), float32(dsk.UsedPct/100.0), 4)
								})
							}
						})
					}

					// Section 4: Network Interface
					ui.Column(u).Padding(13, 15).Gap(7).Radius(10).Background(p.SubSheet).FillWidth().Children(func() {
						ifc := m.NetInterface
						if ifc == "" {
							ifc = "默认接口"
						}
						ui.Text(u, "网络吞吐 · "+ifc).FontSize(11.5).FontWeight(600).TextColor(p.TextMuted).MarginBottom(1)
						renderQuietKeyVal(u, p, "实时速率", fmt.Sprintf("↓ %s/s  ·  ↑ %s/s", mewosftp.FormatIECBytes(int64(m.NetRxBps)), mewosftp.FormatIECBytes(int64(m.NetTxBps))))
						if m.NetRxTotal > 0 || m.NetTxTotal > 0 {
							renderQuietKeyVal(u, p, "累计流量", fmt.Sprintf("总收 %s  ·  总发 %s", mewosftp.FormatIECBytes(int64(m.NetRxTotal)), mewosftp.FormatIECBytes(int64(m.NetTxTotal))))
						}
					})
				})
			})

			// Footer Actions
			ui.Row(u).Height(50).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					rfBtn := applyPressMicro(ui.ButtonBase(u.Key("srv-info-refresh")).Height(31).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center).Disabled(tab.RefreshingVitals))
					rfBtn.Children(func() {
						if tab.RefreshingVitals {
							ui.Spinner(u).FontSize(11.5).TextColor(p.Live)
						} else {
							ui.Icon(u, theme.IconRefresh).FontSize(12).TextColor(p.TextSecondary)
						}
						ui.Text(u, "刷新").FontSize(12).TextColor(p.TextPrimary)
					})
					if rfBtn.Clicked() && !tab.RefreshingVitals {
						c.RefreshSessionMetricsNow(tab)
					}

					ui.Spacer(u)

					cpBtn := applyPressMicro(ui.ButtonBase(u.Key("srv-info-copy")).Height(31).Padding(0, 13).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					cpBtn.Children(func() {
						ui.Icon(u, theme.IconCopy).FontSize(12).TextColor(p.TextSecondary)
						ui.Text(u, "复制信息").FontSize(12).TextColor(p.TextPrimary)
					})
					if cpBtn.Clicked() {
						mygo.Clipboard.WriteText(c.formatServerSummaryText(tab))
						c.PushToast(ToastSuccess, "已复制服务器信息")
					}

					okBtn := applyPressMicro(ui.ButtonBase(u.Key("srv-info-close")).Height(31).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					okBtn.Children(func() {
						ui.Text(u, "关闭").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if okBtn.Clicked() {
						c.ServerInfoModalOpen = false
					}
				})
		})
	})
}
