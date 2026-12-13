package workspace

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"mewossh/internal/ai/safety"
	"mewossh/internal/audit"
	"mewossh/internal/core"
	"mewossh/internal/mcp"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

const (
	mcpPermTab = iota
	mcpClientTab
	mcpToolsTab
	mcpAuditTab
)

const (
	mcpSnippetJSON = iota
	mcpSnippetTOML
	mcpSnippetSSE
)

type MCPSettingsState struct {
	Subtab         int
	Settings       mcp.Settings
	ExecutablePath string
	DataDir        string

	Clients         []mcp.ClientInfo
	ClientsLoaded   bool
	ClientsLoading  bool
	BusyClientID    mcp.ClientID
	ClientStatusMsg string
	ClientStatusErr bool
	clientDetail    string
	clientBackup    string

	SelfTestDone   bool
	SelfTestBusy   bool
	SelfTestResult mcp.SelfTestResult
	ToolsFilter    int

	AuditEntries    []audit.Entry
	AuditVerify     audit.VerifyResult
	AuditHostFilter string
	AuditResult     int
	AuditPage       int
	AuditLoading    bool
	AuditError      string
	auditQueryHost  string

	BusySave     bool
	BusyHostID   string
	BusyAllHosts bool

	CopiedSnippet bool
	CopiedAudit   bool
	ShowJSON      bool
	TargetClient  int
	UseSSE        bool
	SSEEndpoint   string
	SSEBridge     string

	mcpInstallTargetOverride *mcp.InstallTarget // Isolates GUI integration tests from the user's Agent configs.
}

type MCPSettingsCallbacks struct {
	PrivacyMask       bool
	Hosts             []core.Connection
	OnUpdateSettings  func(next mcp.Settings)
	OnToggleHostMCP   func(connID string, allow bool)
	OnSetAllHostsMCP  func(allow bool)
	OnSelfTest        func()
	OnRefreshClients  func()
	OnInstallClient   func(id mcp.ClientID)
	OnUninstallClient func(id mcp.ClientID)
	OnCopyMCPConfig   func(snippet string)
	OnRefreshAudit    func(hostFilter string)
	OnCopyAudit       func(text string)
	monoAlias         string
}

func RenderMCPSettingsPage(u *ui.Context, p theme.Palette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	sp := flatSettingsPalette(p)
	gap := float32(16)
	if compactWorkspace(u) {
		gap = 14
	}
	page := ui.Column(u.Key("settings-mcp")).Label(trUI("MCP 与审计")).FillWidth().MinWidth(0).Gap(gap)
	slide := ui.Local(page, "subtab-motion", func() settingsSlide { return settingsSlide{index: st.Subtab} })
	page.Children(func() {
		ui.Column(u).FillWidth().AlignItems(ui.Start).Gap(12).Children(func() {
			mcpSettingsSegments(u, sp, "mcp-settings-subtab", []string{trUI("权限与主机"), trUI("一键接入"), trUI("工具与能力"), trUI("审计日志")}, st.Subtab, func(i int) {
				if i == st.Subtab {
					return
				}
				st.Subtab = i
				switch i {
				case mcpClientTab:
					if !st.ClientsLoaded && !st.ClientsLoading && cb.OnRefreshClients != nil {
						cb.OnRefreshClients()
					}
				case mcpAuditTab:
					if cb.OnRefreshAudit != nil {
						cb.OnRefreshAudit(st.AuditHostFilter)
					}
				}
			})
		})
		motion := theme.TransSettingsSubtab(slide.toward(st.Subtab))
		page.ChildExit(*motion.Exit)
		ui.Column(u.Key(st.Subtab)).FillWidth().MinWidth(0).Gap(gap).Transition(motion).Children(func() {
			switch st.Subtab {
			case mcpClientTab:
				renderMCPClients(u, sp, st, cb)
				renderMCPClientConfig(u, sp, st, cb)
			case mcpToolsTab:
				renderMCPCapabilities(u, sp, st, cb)
			case mcpAuditTab:
				renderMCPAuditSettings(u, sp, st, cb)
			default:
				renderMCPSettingsPermissions(u, sp, st, cb)
				renderMCPHostPermissions(u, sp, st, cb)
			}
		})
	})
}

func mcpSettingsSegments(u *ui.Context, sp settingsPalette, key string, labels []string, selected int, set func(int)) {
	ui.Row(u.Key(key)).Wrap().MaxWidthPercent(100).Padding(3).Gap(2).Radius(7).AlignItems(ui.Center).
		Background(sp.SidebarBg).Border(1, sp.BorderDefault).Clip().Transition(theme.TransSettingsControl()).Children(func() {
		for i, label := range labels {
			active := i == selected
			button := settingsPressMicro(u, ui.ButtonBase(u.Key(i)).Label(label).Height(28).Padding(0, 10).
				Radius(5).Center().AccessSelected(active).FocusRingColor(sp.Accent))
			bg, ink := ui.Transparent, sp.TextSecondary
			if active {
				ink = sp.Accent
			} else if button.Hovered() || button.Pressed() {
				bg, ink = sp.CardBg, sp.TextPrimary
			}
			button.Background(bg).Border(1, ui.Transparent).Children(func() {
				if active {
					renderSettingsSelectionPill(u, settingsSegPillMatch{key}, 5, sp.AccentSoft, sp.AccentBorder)
				}
				ui.Text(u, label).FontSize(12.5).FontWeight(500).TextColor(ink).SingleLine().
					Transition(theme.TransSettingsControl())
			})
			if button.Clicked() {
				set(i)
			}
		}
	})
}

func renderMCPSettingsPermissions(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	next := st.Settings
	disabled := st.BusySave || cb.OnUpdateSettings == nil
	renderSettingsSection(u, sp, theme.IconZap, trUI("服务总开关"), func() {
		ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
			label, ink := trUI("本地 MCP 未启用"), sp.TextSecondary
			if st.BusySave {
				label = trUI("正在保存…")
			} else if next.Enabled {
				label, ink = trUI("本地 MCP 已启用"), sp.Success
			}
			renderSettingsPill(u, sp, label, ink)
			testLabel := trUI("自检服务")
			if st.SelfTestBusy {
				testLabel = trUI("自检中…")
			}
			if settingsButton(u, sp, "mcp-self-test", testLabel, settingsNeutral, nil, st.SelfTestBusy,
				cb.OnSelfTest == nil || st.BusySave || st.BusyHostID != "" || st.BusyAllHosts).Clicked() {
				cb.OnSelfTest()
			}
		})
	}, func() {
		label := trUI("启用本地 MCP")
		if mcpSwitchRow(u, sp, "mcp-enabled", label, next.Enabled, false, disabled, true, func() {
			renderSettingsRowInfo(u, sp, label, trUI("允许本机 Agent 接入"), nil)
		}).Clicked() {
			next.Enabled = !next.Enabled
			cb.OnUpdateSettings(next)
		}
		renderSettingsReveal(u, "mcp-selftest-result", st.SelfTestDone, func() {
			renderMCPSelfTestResult(u, sp, st.SelfTestResult, cb.PrivacyMask)
		})
	})

	perms := []struct {
		key, label, detail string
		flag               *bool
		danger             bool
	}{
		{"credentials", trUI("允许使用已保存凭据"), trUI("使用凭据库中的认证信息自动连接主机"), &next.AllowSavedCredentials, false},
		{"exec", trUI("允许执行远端 SSH 命令"), trUI("开放 run_command 远端 Shell 命令执行"), &next.AllowExec, false},
		{"files", trUI("允许 SFTP 文件读写与传输"), trUI("开放远端文件写入、创建目录、重命名、删除与上传下载"), &next.AllowFileTransfer, false},
		{"sudo", trUI("允许 sudo / 切换用户运行"), trUI("开放提权和指定用户身份执行"), &next.AllowSudo, true},
	}
	count := 0
	for _, perm := range perms {
		if *perm.flag {
			count++
		}
	}
	renderSettingsSection(u, sp, theme.IconShield, trUI("能力授权范围"), func() {
		renderSettingsPill(u, sp, fmt.Sprintf(trUI("已勾选 %d / 4 项"), count), sp.TextMuted)
	}, func() {
		for i, perm := range perms {
			if mcpPermissionSwitch(u, sp, "mcp-"+perm.key, perm.label, perm.detail, *perm.flag, perm.danger,
				disabled || !next.Enabled, i == 0) {
				*perm.flag = !*perm.flag
				cb.OnUpdateSettings(next)
			}
		}
	})
}

func mcpPermissionSwitch(u *ui.Context, sp settingsPalette, key, label, detail string, on, danger, disabled, first bool) bool {
	description := detail
	if compactWorkspace(u) {
		description = ""
	}
	row := mcpSwitchRow(u, sp, key, label, on, danger, disabled, first, func() {
		infoPalette := sp
		if disabled {
			infoPalette.TextPrimary = sp.TextPrimary.Mix(sp.CardBg, 0.18)
		}
		var badge func()
		if danger {
			infoPalette.TextPrimary = sp.Danger
			badge = func() { renderSettingsPill(u, sp, trUI("高危"), sp.Danger) }
		}
		renderSettingsRowInfo(u, infoPalette, label, description, badge)
	})
	if description == "" {
		row.Tooltip(detail)
	}
	return row.Clicked()
}

func mcpSwitchRow(u *ui.Context, sp settingsPalette, key, label string, on, danger, disabled, first bool, info func()) ui.Element {
	row := settingsRowRule(ui.ButtonBase(u.Key(key)).Role(ui.RoleSwitch).Label(label).Checked(on).Disabled(disabled).
		DimDisabled(false).FillWidth().MinHeight(controlSize(u, 42)).Padding(11, 16).Gap(14).AlignItems(ui.Center).FocusRingColor(sp.Accent), sp, first)
	hovered, pressed := !disabled && row.Hovered(), !disabled && row.Pressed()
	applyCardPressMicro(u, row, pressed, sp.Accent)
	switch {
	case pressed:
		row.Background(sp.HoverBg)
	case hovered:
		row.Background(sp.ElevatedBg)
	}
	row.Children(func() {
		info()
		track := ui.Row(u.Key("switch-track"))
		if disabled {
			track.Opacity(0.45)
		}
		renderSettingsSwitchTrack(u, sp, track, on, danger, hovered, pressed)
	})
	return row
}

func renderMCPSelfTestResult(u *ui.Context, sp settingsPalette, result mcp.SelfTestResult, privacy bool) {
	settingsRowRule(ui.Column(u).FillWidth().MinWidth(0).Gap(6).Padding(12, 16), sp, false).Children(func() {
		ui.Row(u).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			if result.OK {
				renderSettingsPill(u, sp, trUI("自检通过"), sp.Success)
			} else {
				renderSettingsPill(u, sp, trUI("自检异常"), sp.Danger)
			}
			if result.ServerVersion != "" {
				ui.Text(u, trUI("服务版本 ")+aiDisplayText(result.ServerVersion, privacy)).FontSize(11.5).TextColor(sp.TextMuted)
			}
		})
		if result.ProtocolVersion != "" {
			ui.Text(u, fmt.Sprintf(trUI("协议 %s · %d 个工具 · %d 项资源 · %d 个模板 · 耗时 %d ms · 已授权 %d 台主机"),
				result.ProtocolVersion, result.ToolCount, result.ResourceCount, result.PromptCount, result.LatencyMs, result.ApprovedHosts)).
				MinWidth(0).FontSize(12).LineHeight(1.4).TextColor(sp.TextSecondary)
		}
		if result.Error != "" {
			ui.Text(u, aiDisplayText(result.Error, privacy)).MinWidth(0).FontSize(12).TextColor(sp.Danger)
		} else if result.ProtocolVersion == "" && result.Summary != "" {
			ui.Text(u, aiDisplayText(result.Summary, privacy)).MinWidth(0).FontSize(12).TextColor(sp.TextSecondary)
		}
	})
}

func renderMCPHostPermissions(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	count := 0
	for _, conn := range cb.Hosts {
		if conn.AllowMCP {
			count++
		}
	}
	busy := st.BusyAllHosts || st.BusyHostID != ""
	status := func() {
		if st.BusyAllHosts {
			renderSettingsPill(u, sp, trUI("正在保存…"), sp.TextSecondary)
		} else {
			renderSettingsPill(u, sp, fmt.Sprintf(trUI("已授权 %d / %d 台主机"), count, len(cb.Hosts)), sp.TextSecondary)
		}
	}
	actions := func() {
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			if settingsButton(u, sp, "mcp-allow-all-hosts", trUI("全部允许"), settingsGhost, nil, false,
				busy || cb.OnSetAllHostsMCP == nil || count == len(cb.Hosts)).Height(28).Clicked() {
				cb.OnSetAllHostsMCP(true)
			}
			if settingsButton(u, sp, "mcp-deny-all-hosts", trUI("全部关闭"), settingsGhost, nil, false,
				busy || cb.OnSetAllHostsMCP == nil || count == 0).Height(28).Clicked() {
				cb.OnSetAllHostsMCP(false)
			}
		})
	}
	renderSettingsSection(u, sp, theme.IconServer, trUI("已授权主机"), func() {
		if compactWorkspace(u) && len(cb.Hosts) != 0 {
			ui.Column(u).Gap(4).AlignItems(ui.End).Children(func() { status(); actions() })
			return
		}
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			status()
			if len(cb.Hosts) != 0 {
				actions()
			}
		})
	}, func() {
		if len(cb.Hosts) == 0 {
			mcpSectionMessage(u, sp, trUI("暂无已保存主机，添加服务器后可在此授权给 MCP。"), true, sp.TextMuted)
			return
		}
		for i, conn := range cb.Hosts {
			renderMCPHostRow(u, sp, st, cb, conn, i == 0, busy)
		}
	})
}

func renderMCPHostRow(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks, conn core.Connection, first, busy bool) {
	name, addr := mcpHostName(conn, cb.PrivacyMask), mcpHostAddress(conn, cb.PrivacyMask)
	if name == "" {
		name, addr = addr, ""
	}
	if mcpSwitchRow(u, sp, "mcp-host-"+conn.ID, trUI("允许 MCP 访问 ")+name, conn.AllowMCP, false,
		busy || cb.OnToggleHostMCP == nil, first, func() {
			ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(u).Wrap().Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(u, name).MinWidth(0).FontSize(13).FontWeight(500).TextColor(sp.TextPrimary)
					if len(conn.JumpChain) != 0 {
						renderSettingsPill(u, sp, trUI("跳板"), sp.TextMuted)
					}
					if st.BusyHostID == conn.ID {
						renderSettingsPill(u, sp, trUI("正在保存…"), sp.TextMuted)
					}
				})
				if addr != "" {
					mcpMonoLine(u, sp, cb, addr)
				}
			})
		}).Clicked() {
		cb.OnToggleHostMCP(conn.ID, !conn.AllowMCP)
	}
}

func mcpHostName(conn core.Connection, privacy bool) string {
	if privacy {
		return aiDisplayText(redactEndpointLabel(conn.Name, conn.Username, strings.Trim(conn.Host, "[]")), true)
	}
	return aiDisplayText(conn.Name, false)
}

func mcpHostAddress(conn core.Connection, privacy bool) string {
	address := displayConnectionEndpoint(conn.Host, conn.Port, privacy)
	if conn.Username != "" {
		username := conn.Username
		if privacy {
			username = "•••"
		}
		address = username + "@" + address
	}
	return aiDisplayText(address, privacy)
}

func mcpMono(u *ui.Context, cb MCPSettingsCallbacks) string {
	if cb.monoAlias != "" {
		return cb.monoAlias + ", " + settingsMono(u)
	}
	return settingsMono(u)
}

func mcpMonoLine(u *ui.Context, sp settingsPalette, cb MCPSettingsCallbacks, text string) {
	ui.Text(u, text).FillWidth().MinWidth(0).Font(mcpMono(u, cb)).FontSize(11.5).
		TextColor(sp.TextSecondary).SingleLine().TruncateMiddle()
}

func mcpSectionMessage(u *ui.Context, sp settingsPalette, message string, first bool, ink ui.Color) {
	settingsRowRule(ui.Text(u, message).FillWidth().MinWidth(0).Padding(12, 16).FontSize(12).
		LineHeight(1.4).TextColor(ink), sp, first)
}

func renderMCPClients(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	installed := 0
	for _, client := range st.Clients {
		if client.Status == mcp.StatusInstalled {
			installed++
		}
	}
	renderSettingsSection(u, sp, theme.IconDownload, trUI("一键导入到本机 Agent"), func() {
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			if st.ClientsLoaded {
				renderSettingsPill(u, sp, fmt.Sprintf(trUI("已接入 %d / %d"), installed, len(st.Clients)), sp.TextMuted)
			}
			label := trUI("重新检测")
			if st.ClientsLoading {
				label = trUI("检测中…")
			}
			if settingsButton(u, sp, "mcp-refresh-clients", label, settingsNeutral, nil, st.ClientsLoading,
				st.BusyClientID != "" || cb.OnRefreshClients == nil).Clicked() {
				cb.OnRefreshClients()
			}
		})
	}, func() {
		for i, client := range st.Clients {
			renderMCPClientRow(u.Key(client.ID), sp, st, cb, client, i == 0)
		}
		if len(st.Clients) == 0 {
			label := trUI("待检测本机 Agent")
			if st.ClientsLoading {
				label = trUI("正在检测本机 Agent…")
			}
			mcpSectionMessage(u, sp, label, true, sp.TextMuted)
		}
		renderSettingsReveal(u, "mcp-client-feedback", st.ClientStatusMsg != "", func() {
			ink := sp.Success
			if st.ClientStatusErr {
				ink = sp.Danger
			}
			settingsRowRule(ui.Column(u).FillWidth().MinWidth(0).Padding(12, 16).Gap(4), sp, false).Children(func() {
				ui.Text(u, aiDisplayText(st.ClientStatusMsg, cb.PrivacyMask)).FontSize(12.5).TextColor(ink)
				if st.clientBackup != "" {
					mcpMonoLine(u, sp, cb, trUI("备份：")+mcpDisplayConfigPath(st.clientBackup, cb.PrivacyMask))
				}
				if st.clientDetail != "" && !cb.PrivacyMask {
					ui.Text(u, aiDisplayText(st.clientDetail, false)).MinWidth(0).FontSize(12).TextColor(sp.TextSecondary)
				}
			})
		})
		mcpSectionMessage(u, sp, trUI("仅合并 mewossh 配置，保留其他服务和 TOML 注释。改动前备份已有配置（.mewossh.bak），接入后重启 Agent。"), false, sp.TextSecondary)
	})
}

func renderMCPClientRow(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks, client mcp.ClientInfo, first bool) {
	invalid := client.Status == mcp.StatusInvalidFile || client.Error != ""
	row := ui.Row(u).FillWidth().MinWidth(0).Padding(12, 16).Gap(12).AlignItems(ui.Center)
	if compactWorkspace(u) {
		row.Column().AlignItems(ui.Stretch).Gap(8)
	}
	settingsRowRule(row, sp, first).Children(func() {
		ui.Column(u).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(u).Wrap().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(u, client.Name).MinWidth(0).FontSize(13).FontWeight(500).TextColor(sp.TextPrimary)
				switch {
				case client.Status == mcp.StatusInstalled:
					renderSettingsPill(u, sp, trUI("已接入"), sp.Success)
				case client.Status == mcp.StatusNeedsUpdate:
					renderSettingsPill(u, sp, trUI("需更新"), sp.Warning)
				case invalid:
					renderSettingsPill(u, sp, trUI("配置异常"), sp.Danger)
				case client.Detected:
					renderSettingsPill(u, sp, trUI("已检测"), sp.Accent)
				default:
					renderSettingsPill(u, sp, trUI("未接入"), sp.TextSecondary)
				}
				renderSettingsPill(u, sp, strings.ToUpper(client.Format), sp.TextMuted)
			})
			if client.ConfigPath != "" {
				mcpMonoLine(u, sp, cb, mcpDisplayConfigPath(client.ConfigPath, cb.PrivacyMask))
			}
			if invalid && client.Error != "" {
				detail := trUI("配置文件无法解析或读取")
				if !cb.PrivacyMask {
					detail = aiDisplayText(client.Error, false)
				}
				ui.Text(u, detail).MinWidth(0).FontSize(11.5).LineHeight(1.35).TextColor(sp.Danger)
			}
		})
		ui.Row(u).Wrap().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if invalid {
				renderSettingsPill(u, sp, trUI("请先修复原配置"), sp.TextMuted)
				return
			}
			if st.BusyClientID == client.ID {
				settingsButton(u, sp, "busy", trUI("处理中…"), settingsNeutral, nil, true, true)
				return
			}
			label, kind := trUI("一键导入"), settingsPrimary
			switch client.Status {
			case mcp.StatusNeedsUpdate:
				label = trUI("更新配置")
			case mcp.StatusInstalled:
				label, kind = trUI("重新导入"), settingsNeutral
			}
			busy := st.BusyClientID != "" || st.ClientsLoading
			if settingsButton(u, sp, "install", label, kind, nil, false, busy || cb.OnInstallClient == nil).
				Label(label + " " + client.Name).Clicked() {
				cb.OnInstallClient(client.ID)
			}
			if (client.Status == mcp.StatusInstalled || client.Status == mcp.StatusNeedsUpdate) &&
				settingsButton(u, sp, "remove", trUI("移除"), settingsGhost, nil, false, busy || cb.OnUninstallClient == nil).
					Label(trUI("移除 ")+client.Name).Clicked() {
				cb.OnUninstallClient(client.ID)
			}
		})
	})
}

func mcpDisplayConfigPath(path string, privacy bool) string {
	if privacy && path != "" {
		base := path[strings.LastIndexAny(path, "/\\")+1:]
		return "…/" + aiDisplayText(base, true)
	}
	return aiDisplayText(path, false)
}

// BuildMCPClientSnippet formats a generic JSON stdio server entry.
func BuildMCPClientSnippet(exePath string) string {
	return buildMCPClientSnippet(exePath, "")
}

type mcpServerConfig struct {
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
}

func mcpSnippet(server mcpServerConfig) string {
	data, _ := json.MarshalIndent(struct {
		Servers map[string]mcpServerConfig `json:"mcpServers"`
	}{map[string]mcpServerConfig{"mewossh": server}}, "", "  ")
	return string(data)
}

func buildMCPClientSnippet(exePath, dataDir string) string {
	args := []string{"mcp", "serve"}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	return mcpSnippet(mcpServerConfig{Command: exePath, Args: args})
}

func (st *MCPSettingsState) clientSnippet(privacy bool) string {
	if st.TargetClient == mcpSnippetSSE || st.UseSSE {
		url, err := mcp.LoopbackURL(st.SSEEndpoint)
		bridge := strings.TrimSpace(st.SSEBridge)
		if err != nil || bridge == "" {
			return ""
		}
		endpoint := url.String()
		if privacy {
			bridge, endpoint = trUI("〈本机桥接命令〉"), trUI("〈本机 SSE 地址〉")
		}
		return mcpSnippet(mcpServerConfig{Command: bridge, Args: []string{endpoint, "--transport", "sse-only"}})
	}
	exe, dir := st.ExecutablePath, st.DataDir
	if exe == "" {
		return ""
	}
	if privacy {
		exe = mcpDisplayConfigPath(exe, true)
		if dir != "" {
			dir = trUI("〈资料目录〉")
		}
	}
	if st.TargetClient == mcpSnippetTOML {
		return mcp.FormatClientSnippet(mcp.ClientCodex, exe, dir)
	}
	return buildMCPClientSnippet(exe, dir)
}

func renderMCPClientConfig(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	renderSettingsSection(u, sp, theme.IconFileCode, trUI("手动配置生成"), nil, func() {
		selected := st.TargetClient
		if st.UseSSE {
			selected = mcpSnippetSSE
		}
		renderSettingsStackedRow(u, sp, trUI("配置格式"), "", true, func() {
			mcpSettingsSegments(u, sp, "mcp-client-target", []string{trUI("JSON（通用）"), "TOML（Codex）", trUI("SSE 桥接")}, selected, func(i int) {
				if selected != i {
					st.TargetClient, st.UseSSE, st.CopiedSnippet = i, i == mcpSnippetSSE, false
				}
			})
		})
		renderSettingsReveal(u, "mcp-sse-options", selected == mcpSnippetSSE, func() {
			renderSettingsStackedRow(u, sp, "", "", false, func() {
				if mcpConfigField(u, sp, cb, "mcp-sse-endpoint", trUI("本机 SSE 桥接地址"), "http://localhost:19420/sse", &st.SSEEndpoint).Changed() {
					st.CopiedSnippet = false
				}
				if st.SSEEndpoint != "" {
					if _, err := mcp.LoopbackURL(st.SSEEndpoint); err != nil {
						ui.Text(u, trUI("请输入有效的本机 SSE 地址")).FontSize(12).TextColor(sp.Danger)
					}
				}
				if mcpConfigField(u, sp, cb, "mcp-sse-bridge", trUI("已安装的 SSE → stdio 桥接命令"), trUI("例如：mcp-remote"), &st.SSEBridge).Changed() {
					st.CopiedSnippet = false
				}
			})
		})
		snippet := st.clientSnippet(false)
		renderSettingsStackedRow(u, sp, "", "", false, func() {
			ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				preview := trUI("查看配置")
				if st.ShowJSON {
					preview = trUI("收起配置")
				}
				if settingsDisclosureButton(u, sp, "mcp-config-preview", preview, st.ShowJSON, snippet == "").Clicked() {
					st.ShowJSON = !st.ShowJSON
				}
				label := trUI("复制配置")
				if st.CopiedSnippet {
					label = trUI("已复制")
				}
				button := settingsButton(u, sp, "mcp-copy-config", label, settingsPrimary, nil, false, snippet == "" || cb.OnCopyMCPConfig == nil)
				if cb.PrivacyMask {
					button.Tooltip(trUI("复制可用配置（含实际路径或地址）"))
				}
				if button.Clicked() {
					st.CopiedSnippet = true
					cb.OnCopyMCPConfig(snippet)
				}
			})
		})
		renderSettingsReveal(u, "mcp-config-code", st.ShowJSON && snippet != "", func() {
			renderSettingsStackedRow(u, sp, "", "", false, func() {
				file, format := "mcp.json", "JSON"
				if selected == mcpSnippetTOML {
					file, format = "config.toml", "TOML"
				}
				preview := snippet
				if cb.PrivacyMask {
					preview = st.clientSnippet(true)
				}
				renderMCPCodeBox(u, sp, file, format, aiDisplayText(preview, cb.PrivacyMask), mcpMono(u, cb))
			})
		})
	})
}

func mcpConfigField(u *ui.Context, sp settingsPalette, cb MCPSettingsCallbacks, key, label, placeholder string, value *string) ui.Element {
	var input ui.Element
	ui.Column(u).FillWidth().MinWidth(0).Gap(5).Children(func() {
		ui.Text(u, label).MinWidth(0).FontSize(12.5).FontWeight(500).TextColor(sp.TextPrimary)
		input = mcpTextInput(u, sp, cb, key, label, placeholder, value).FillWidth()
	})
	return input
}

func mcpTextInput(u *ui.Context, sp settingsPalette, cb MCPSettingsCallbacks, key, label, placeholder string, value *string) ui.Element {
	input := ui.TextInputBase(u.Key(key), value).Label(label).Placeholder(placeholder).PlaceholderColor(sp.TextMuted).
		Height(35).Padding(0, 10).Radius(7).MinWidth(0).Font(mcpMono(u, cb)).FontSize(12).
		TextColor(sp.TextPrimary).Background(sp.SidebarBg).Border(1, sp.BorderDefault).
		FocusRingColor(sp.Accent).Transition(theme.TransSettingsControl())
	if cb.PrivacyMask || aiDisplayText(*value, false) != *value {
		input.Password()
	}
	return input
}

var mcpCodeToken = regexp.MustCompile(`(?m)^\[[^\]\r\n]+\]|^[a-zA-Z_][a-zA-Z0-9_-]*[ \t]*=|"(?:[^"\\]|\\.)*"`)

func renderMCPCodeBox(u *ui.Context, sp settingsPalette, file, format, snippet, font string) {
	var spans []ui.Span
	prev := 0
	for _, loc := range mcpCodeToken.FindAllStringIndex(snippet, -1) {
		start, end := loc[0], loc[1]
		if start != prev {
			spans = append(spans, ui.Span{Text: snippet[prev:start]})
		}
		ink := sp.Accent
		if snippet[start] == '"' && !strings.HasPrefix(strings.TrimSpace(snippet[end:]), ":") {
			ink = sp.Warning
		}
		spans = append(spans, ui.Span{Text: snippet[start:end], Color: ink})
		prev = end
	}
	spans = append(spans, ui.Span{Text: snippet[prev:]})
	ui.Column(u).FillWidth().MinWidth(0).Radius(8).Clip().Background(sp.SidebarBg).
		Border(1, sp.BorderDefault).Transition(theme.TransSurface()).Children(func() {
		ui.Row(u).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
			Background(sp.ElevatedBg).BorderWidth(0, 0, 1, 0).BorderColor(sp.BorderSubtle).Children(func() {
			ui.Text(u, file).Grow(1).MinWidth(0).Font(font).FontSize(11).TextColor(sp.TextSecondary)
			renderSettingsPill(u, sp, format, sp.TextMuted)
		})
		ui.RichText(u, spans...).FillWidth().MinWidth(0).Padding(12, 14).Font(font).FontSize(12).
			LineHeight(1.6).TextColor(sp.TextPrimary)
	})
}

func renderMCPCapabilities(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	tools := mcp.CatalogTools()
	filters := func() {
		mcpSettingsSegments(u, sp, "mcp-tools-filter", []string{trUI("全部"), trUI("只读"), trUI("写入 / 执行")}, st.ToolsFilter,
			func(i int) { st.ToolsFilter = i })
	}
	compact := compactWorkspace(u)
	renderSettingsSection(u, sp, theme.IconCommand, trUI("MCP 工具列表"), func() {
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			renderSettingsPill(u, sp, fmt.Sprintf(trUI("%d 个工具"), len(tools)), sp.TextMuted)
			if !compact {
				filters()
			}
		})
	}, func() {
		if compact {
			ui.Row(u).FillWidth().Padding(8, 16).Children(filters)
		}
		shown := 0
		for _, tool := range tools {
			if (st.ToolsFilter == 1 && !tool.ReadOnly) || (st.ToolsFilter == 2 && tool.ReadOnly) {
				continue
			}
			renderMCPTool(u.Key(tool.Name), sp, st.Settings, cb, tool, shown == 0 && !compact)
			shown++
		}
		if shown == 0 {
			mcpSectionMessage(u, sp, trUI("暂无匹配的工具"), !compact, sp.TextMuted)
		}
	})
	renderSettingsSection(u, sp, theme.IconSnippet, trUI("MCP 资源与运维模板"), nil, func() {
		for i, resource := range mcp.CatalogResources() {
			renderMCPCatalogItem(u.Key(resource.URI), sp, cb, trUI("资源"), resource.URI, resource.Description, i == 0)
		}
		for _, prompt := range mcp.CatalogPrompts() {
			renderMCPCatalogItem(u.Key(prompt.Name), sp, cb, trUI("模板"), prompt.Name, prompt.Description, false)
		}
	})
}

func renderMCPTool(u *ui.Context, sp settingsPalette, prefs mcp.Settings, cb MCPSettingsCallbacks, tool mcp.ToolCatalogItem, first bool) {
	row := ui.Row(u).FillWidth().MinWidth(0).Gap(10).Padding(12, 16).AlignItems(ui.Center)
	if compactWorkspace(u) {
		row.Column().AlignItems(ui.Start).Gap(6)
	}
	settingsRowRule(row, sp, first).Children(func() {
		ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(u, tool.Name).MinWidth(0).Font(mcpMono(u, cb)).FontSize(12.5).FontWeight(600).
				TextColor(sp.TextPrimary).SingleLine().TruncateMiddle()
			ui.Text(u, mcpCapabilityDescription(tool.Name, tool.Summary)).MinWidth(0).FontSize(12).LineHeight(1.35).TextColor(sp.TextSecondary)
		})
		ui.Row(u).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			enabled := prefs.Enabled
			switch tool.Permission {
			case "exec", "sudo_optional":
				enabled = enabled && prefs.AllowExec
				renderSettingsPill(u, sp, trUI("需命令权限"), sp.Warning)
			case "file_transfer":
				enabled = enabled && prefs.AllowFileTransfer
				renderSettingsPill(u, sp, trUI("需文件权限"), sp.Warning)
			default:
				if tool.ReadOnly {
					renderSettingsPill(u, sp, trUI("只读"), sp.TextMuted)
				}
			}
			if tool.Destructive {
				renderSettingsPill(u, sp, trUI("高危"), sp.Danger)
			}
			label, ink := trUI("未开启"), sp.TextSecondary
			if enabled {
				label, ink = trUI("可用"), sp.Success
			}
			renderSettingsPill(u, sp, label, ink)
		})
	})
}

func renderMCPCatalogItem(u *ui.Context, sp settingsPalette, cb MCPSettingsCallbacks, kind, identifier, desc string, first bool) {
	settingsRowRule(ui.Column(u).FillWidth().MinWidth(0).Gap(3).Padding(12, 16), sp, first).Children(func() {
		ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(u, identifier).Grow(1).MinWidth(0).Font(mcpMono(u, cb)).FontSize(12.5).FontWeight(600).
				TextColor(sp.TextPrimary).SingleLine().TruncateMiddle()
			renderSettingsPill(u, sp, kind, sp.TextMuted)
		})
		ui.Text(u, mcpCapabilityDescription(identifier, desc)).FontSize(12).LineHeight(1.35).TextColor(sp.TextSecondary)
	})
}

// The protocol catalog owns capabilities and permission flags. The UI only
// localizes the description of the identifiers that it knows.
var mcpCapabilityDescriptions = map[string]string{
	"list_sessions":          "列出已授权的主机和连接信息",
	"get_session":            "读取一台已授权主机的连接信息",
	"run_command":            "执行远端 Shell 命令，返回输出和退出码",
	"list_remote_files":      "列出远端目录中的文件和子目录",
	"read_remote_text_file":  "预览远端 UTF-8 文本文件",
	"upload_file":            "上传本地文件到远端目录",
	"download_file":          "下载远端文件到本地目录",
	"list_audit_log":         "读取已授权主机的近期审计记录",
	"test_connection":        "验证 SSH 连接与认证，返回握手延迟和服务版本",
	"get_host_metrics":       "采集主机性能指标和运行状态",
	"list_port_forwards":     "查看已保存的端口转发规则",
	"list_snippets":          "查看已保存的运维命令片段",
	"stat_remote_path":       "查看远端路径的类型、权限、大小和修改时间",
	"search_remote_files":    "搜索远端文件名和文本内容",
	"write_remote_text_file": "写入远端 UTF-8 文本文件",
	"mkdir_remote":           "创建远端目录",
	"rename_remote_path":     "重命名或移动远端文件与目录",
	"delete_remote_path":     "删除远端文件或目录",
	"mewossh://sessions":     "已授权的 SSH 主机信息",
	"mewossh://snippets":     "已脱敏的运维命令片段",
	"mewossh://audit/recent": "已授权主机的近期审计记录",
	"diagnose_host":          "使用只读 SSH 指标诊断主机状态",
	"inspect_service_logs":   "查看近期服务日志并归纳错误",
	"audit_remote_config":    "检查远端配置，归纳关键设置和问题",
	"safe_change_plan":       "先读取现状，再拟定带备份和回滚的变更方案",
}

func mcpCapabilityDescription(id, fallback string) string {
	if description := mcpCapabilityDescriptions[id]; description != "" {
		return trUI(description)
	}
	return fallback
}

const (
	mcpAuditLimit    = 200
	mcpAuditPageSize = 6
)

func renderMCPAuditSettings(u *ui.Context, sp settingsPalette, st *MCPSettingsState, cb MCPSettingsCallbacks) {
	refresh := func() {
		st.AuditPage = 0
		if cb.OnRefreshAudit != nil {
			cb.OnRefreshAudit(st.AuditHostFilter)
		}
	}
	rows := mcpAuditRows(st, cb)
	start, end, page, totalPages := paginateRange(len(rows), mcpAuditPageSize, &st.AuditPage)
	heading, verdict := mcpAuditVerdict(sp, st)
	ui.Column(u).FillWidth().MinWidth(0).Gap(9).Children(func() {
		ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(u, "01").Font(settingsMono(u)).FontSize(10.5).FontWeight(600).TextColor(sp.Accent).
				Background(sp.AccentSoft).Radius(4).Padding(2, 6)
			ui.Text(u, trUI("操作审计日志")).FontSize(12.5).FontWeight(600).TextColor(sp.TextSecondary).Role(ui.RoleHeading)
			ui.Box(u).Grow(1).MinWidth(0)
			badge := renderSettingsPill(u, sp, heading, verdict)
			if st.AuditVerify.Reason != "" {
				badge.Tooltip(aiDisplayText(st.AuditVerify.Reason, cb.PrivacyMask))
			}
			ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
				label := trUI("复制日志")
				if st.CopiedAudit {
					label = trUI("已复制")
				}
				if settingsButton(u, sp, "mcp-audit-copy", label, settingsGhost, nil, false,
					cb.OnCopyAudit == nil || st.AuditLoading || st.AuditError != "" || len(rows) == 0).
					Tooltip(trUI("复制当前筛选出的已校验记录")).Clicked() {
					st.CopiedAudit = true
					cb.OnCopyAudit(mcpAuditClipboardText(heading, rows))
				}
				if settingsButton(u, sp, "mcp-audit-refresh", trUI("刷新并校验"), settingsNeutral, nil, st.AuditLoading, cb.OnRefreshAudit == nil).Clicked() {
					refresh()
				}
			})
		})
		ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			if mcpTextInput(u, sp, cb, "mcp-audit-host", trUI("按主机筛选"), trUI("按主机筛选"), &st.AuditHostFilter).
				Grow(1).MinWidth(136).OnSubmit(refresh).Changed() {
				st.CopiedAudit, st.AuditPage = false, 0
			}
			mcpSettingsSegments(u, sp, "mcp-audit-result", []string{trUI("全部"), trUI("允许"), trUI("已拦截")}, st.AuditResult, func(i int) {
				if st.AuditResult != i {
					st.AuditResult, st.CopiedAudit, st.AuditPage = i, false, 0
				}
			})
		})
		settingsSectionCard(u, sp).Children(func() {
			switch {
			case st.AuditError != "":
				mcpSectionMessage(u, sp, aiDisplayText(st.AuditError, cb.PrivacyMask), true, sp.Danger)
			case len(rows) != 0:
				for i, row := range rows[start:end] {
					renderMCPAuditEntry(u.Key(row.Seq), sp, cb, row, i == 0)
				}
				renderSettingsPaginationBar(u, sp, "mcp-audit-pager", len(rows), page, totalPages, func(next int) {
					st.AuditPage = next
				})
			case st.AuditLoading:
				mcpSectionMessage(u, sp, trUI("正在读取审计日志…"), true, sp.TextMuted)
			case strings.TrimSpace(st.AuditHostFilter) != st.auditQueryHost:
				mcpSectionMessage(u, sp, trUI("按 Enter 应用主机筛选"), true, sp.TextMuted)
			default:
				mcpSectionMessage(u, sp, trUI("暂无匹配的审计记录"), true, sp.TextMuted)
			}
		})
	})
}

func mcpAuditVerdict(sp settingsPalette, st *MCPSettingsState) (string, ui.Color) {
	switch {
	case st.AuditLoading:
		return trUI("正在校验…"), sp.TextMuted
	case st.AuditError != "":
		return trUI("校验失败"), sp.Danger
	case st.AuditVerify.Valid:
		return fmt.Sprintf(trUI("哈希链完整 · %d 条记录"), st.AuditVerify.Count), sp.Success
	case st.AuditVerify.BrokenAtSeq != 0:
		return fmt.Sprintf(trUI("检测到篡改 · 第 #%d 条"), st.AuditVerify.BrokenAtSeq), sp.Danger
	default:
		return trUI("尚未校验"), sp.TextMuted
	}
}

type mcpAuditRow struct {
	Seq                  uint64
	Source, Action, Host string
	Summary, Error, Time string
	ExitCode             int
	Blocked              bool
}

func mcpAuditRows(st *MCPSettingsState, cb MCPSettingsCallbacks) []mcpAuditRow {
	query := strings.TrimSpace(st.AuditHostFilter)
	// A snapshot fetched for one host cannot supply the history for other hosts.
	if st.auditQueryHost != "" && st.auditQueryHost != query {
		return nil
	}
	var rows []mcpAuditRow
	for _, entry := range st.AuditEntries {
		blocked := auditEntryBlocked(entry)
		if (query != "" && entry.Host != query) || (st.AuditResult == 1 && blocked) || (st.AuditResult == 2 && !blocked) {
			continue
		}
		host := aiDisplayText(entry.Host, cb.PrivacyMask)
		var username string
		if cb.PrivacyMask && entry.Host != "" {
			if !strings.EqualFold(entry.Host, "localhost") {
				host = aiDisplayText(maskAIHost(entry.Host), true)
			}
			for _, conn := range cb.Hosts {
				if (entry.SessionID != "" && conn.ID == entry.SessionID) || strings.EqualFold(conn.Host, entry.Host) {
					username = conn.Username
					break
				}
			}
		}
		display := func(text string) string {
			if cb.PrivacyMask {
				if entry.Host != "" && host != entry.Host {
					text = strings.ReplaceAll(text, entry.Host, host)
				}
				text = vault.RedactDisplay(text, true, username)
			}
			return aiDisplayText(text, cb.PrivacyMask)
		}
		when := ""
		if at, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			when = at.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		rows = append(rows, mcpAuditRow{
			Seq: entry.Seq, Source: strings.ToUpper(display(entry.Source)), Action: display(entry.Action), Host: host,
			Summary: display(entry.Summary), Error: display(entry.Error), Time: when, ExitCode: entry.ExitCode, Blocked: blocked,
		})
	}
	return rows
}

func (row mcpAuditRow) outcome() string {
	if row.Blocked {
		return trUI("已拦截")
	}
	return trUI("允许")
}

func mcpAuditClipboardText(heading string, rows []mcpAuditRow) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n", heading)
	for _, row := range rows {
		fmt.Fprintf(&text, "\n#%d · %s", row.Seq, row.outcome())
		for _, part := range []string{row.Time, row.Source, row.Action, row.Host} {
			if part != "" {
				fmt.Fprintf(&text, " · %s", part)
			}
		}
		if row.ExitCode != 0 {
			fmt.Fprintf(&text, trUI(" · 退出码 %d"), row.ExitCode)
		}
		text.WriteByte('\n')
		for _, line := range []string{row.Summary, row.Error} {
			if line != "" {
				fmt.Fprintf(&text, "  %s\n", strings.ReplaceAll(line, "\n", "\n  "))
			}
		}
	}
	return text.String()
}

// Legacy AI permission rows are still present in existing audit files.
const aiPermissionDenied = "ACP 工具请求已拦截"

func auditEntryBlocked(entry audit.Entry) bool {
	if entry.Action == "tool_permission" {
		return entry.Error == aiPermissionDenied
	}
	if entry.Source == "mcp" {
		for _, denial := range []string{"未开启 MCP 访问", "未授权", "需要已保存凭据", "禁止使用已保存凭据", "MCP 跳板须引用", "MCP 已关闭", "MCP 未开启"} {
			if strings.Contains(entry.Error, denial) {
				return true
			}
		}
	}
	return false
}

func renderMCPAuditEntry(u *ui.Context, sp settingsPalette, cb MCPSettingsCallbacks, row mcpAuditRow, first bool) {
	settingsRowRule(ui.Column(u).FillWidth().MinWidth(0).Gap(5).Padding(12, 16), sp, first).Children(func() {
		ui.Row(u).FillWidth().Wrap().Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Text(u, fmt.Sprintf("#%d", row.Seq)).Font(mcpMono(u, cb)).FontSize(11.5).TextColor(sp.TextMuted)
			renderSettingsPill(u, sp, row.Source, sp.Accent)
			ui.Text(u, row.Action).MinWidth(0).FontSize(12.5).FontWeight(500).TextColor(sp.TextPrimary)
			ui.Box(u).Grow(1).MinWidth(0)
			ink := sp.Success
			if row.Blocked {
				ink = sp.Danger
			}
			renderSettingsPill(u, sp, row.outcome(), ink)
			if row.ExitCode != 0 {
				renderSettingsPill(u, sp, fmt.Sprintf(trUI("退出码 %d"), row.ExitCode), sp.Danger)
			}
		})
		if row.Summary != "" {
			ui.Text(u, row.Summary).FillWidth().MinWidth(0).Font(mcpMono(u, cb)).FontSize(12).TextColor(sp.TextPrimary)
		}
		if row.Error != "" {
			ui.Text(u, row.Error).FillWidth().MinWidth(0).FontSize(12).TextColor(sp.Danger)
		}
		ui.Row(u).FillWidth().Wrap().Gap(8).Children(func() {
			if row.Host != "" {
				ui.Text(u, row.Host).MinWidth(0).Font(mcpMono(u, cb)).FontSize(11.5).TextColor(sp.TextSecondary)
			}
			if row.Time != "" {
				ui.Text(u, row.Time).Font(mcpMono(u, cb)).FontSize(11.5).TextColor(sp.TextMuted)
			}
		})
	})
}

// Shared by settings and the sync/conflict surfaces.
func aiDisplayText(text string, privacy bool) string {
	text, _ = safety.SanitizeContext(safety.StripANSI(text), privacy)
	return text
}

func maskAIHost(host string) string {
	if masked := vault.RedactDisplay(host, true); masked != host {
		return masked
	}
	return displayConnectionEndpoint(host, 0, true)
}

func aiMCPSettingsHeading(u *ui.Context, p theme.Palette, title string) ui.Element {
	return ui.Text(u, title).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
}

func aiMCPSettingsPill(u *ui.Context, label string, ink, background ui.Color) ui.Element {
	return ui.Text(u, label).MinWidth(0).MaxWidthPercent(100).Padding(2, 6).Radius(5).
		Background(background).FontSize(11.5).TextColor(ink)
}

func aiMCPSettingsSwitch(u *ui.Context, p theme.Palette, key, label string, ink ui.Color, on, disabled bool) ui.Element {
	row := ui.ButtonBase(u.Key(key)).Role(ui.RoleSwitch).Label(label).Checked(on).Disabled(disabled).
		MinHeight(controlSize(u, 38)).Padding(0, 10).Gap(6).Radius(8).FillWidth().AlignItems(ui.Center).
		Transition(theme.TransSettingsControl())
	hovered, pressed := !disabled && row.Hovered(), !disabled && row.Pressed()
	applyCardPressMicro(u, row, pressed, p.Accent)
	if pressed {
		row.Background(p.AccentSoft)
	} else if hovered {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(u, label).FontSize(12.5).TextColor(ink).Grow(1).MinWidth(0)
		renderSettingsSwitchTrack(u, flatSettingsPalette(p), ui.Row(u.Key("switch-track")), on, false, hovered, pressed)
	})
	return row
}
