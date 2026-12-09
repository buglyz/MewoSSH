package workspace

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

const (
	settingsAppearance = iota
	settingsTerminal
	settingsGeneral
	settingsDataSync
	settingsMCP
	settingsAbout
)

// Existing workspace callers still refer to the former sync page.
const settingsSync = settingsDataSync

type settingsSearchSection struct{ title, keywords string }

var settingsPages = [...]struct {
	title, desc string
	icon        *ui.SVG
	sections    []settingsSearchSection
}{
	settingsAppearance: {
		"外观", "自定义界面色彩、字体排版与窗口材质，实时应用至当前工作台。", theme.IconSun,
		[]settingsSearchSection{
			{"主题与色彩", "界面主题 跟随系统 深色 浅色 工作台配色 青玉 冰川 鸢尾 琥珀 强调色 自定义强调色 颜色 accent palette"},
			{"字体与显示比例", "界面与编辑器字体 本机自定义字体 harmonyos sans harmony jetbrains 系统 代码等宽 无衬线 衬线 ttf otf fonts UI 缩放 zoom 90% 100% 110% 125%"},
			{"窗口材质与背景", "背景材质 纯色 自动 Mica Mica Alt Acrylic 液态玻璃 壁纸 背景图 模糊 透明 毛玻璃 透视预览 wallpaper backdrop"},
		},
	},
	settingsTerminal: {
		"终端", "基于 libghostty-vt 的原生渲染终端，独立于界面配色与字号配置。", theme.IconTerminal,
		[]settingsSearchSection{
			{"实时终端预览", "terminal ghostty 深色预览 浅色预览 docker"},
			{"终端配色方案", "terminal 跟随界面 深色时 浅色时 Catppuccin Mocha Tokyo Night Rose Rosé Pine Latte Solarized Light"},
			{"字号与排版", "terminal fonts 终端和编辑器字号 常用字号快选 大小 缩放 恢复字号 9.5 10.5 12.5 14.0 终端光标样式 光标闪烁 cursor blink 块状 竖线 下划线"},
		},
	},
	settingsGeneral: {
		"常规", "窗口生命周期、输入安全防线与默认会话连接策略。", theme.IconSettings,
		[]settingsSearchSection{
			{"窗口与后台驻留", "常驻导航栏 导航栏 侧边栏 固定 图标栏 展开侧栏 精简图标栏 sidebar nav rail 导航栏样式 活跃隧道运行时 关窗转入托盘 启动时恢复上次会话标签 传输时阻止系统休眠 分屏 keepawake"},
			{"输入安全与隐私保护", "粘贴多行命令前预览 隐藏界面中的主机地址和用户名 脱敏 演示模式"},
			{"连接与 SFTP 默认策略", "SSH 心跳保活间隔 keepalive NAT 30 秒 60 秒 关闭 SFTP 同名文件冲突 每次询问 覆盖 跳过 conflict"},
		},
	},
	settingsDataSync: {
		"数据与同步", "统一管理本地数据库备份、端到端加密云端同步与历史快照回滚。", theme.IconArchive,
		[]settingsSearchSection{
			{"本地数据与备份", "数据文件 数据库 复制路径 导出备份 恢复备份 导入 mwb backup"},
			{"云端同步", "sync 同步引擎 MewoCloud S3 R2 OSS WebDAV 账号 登录 注册 退出登录 网页控制台 版本状态 立即同步 自动创建快照 自动同步 差异合并 冲突 解除同步关联"},
			{"授权设备", "MewoCloud 当前设备 撤销授权 device"},
			{"历史快照", "快照 回滚 snapshot"},
		},
	},
	settingsMCP: {
		"MCP 与审计", "", theme.IconShield, []settingsSearchSection{
			{"权限与主机", "服务器 总开关 暴露工具 权限 凭据 sudo sftp 主机授权 自检"},
			{"一键接入", "导入 Agent Claude Desktop Claude Code Codex Cursor Windsurf Antigravity Gemini stdio JSON TOML 复制配置"},
			{"工具与能力", "tools resources prompts 工具 列表 SFTP 命令 监控 指标 片段"},
			{"审计日志", "audit 日志 哈希链 校验 筛选 导出"},
		},
	},
	settingsAbout: {
		"关于", "版本信息、引擎架构与快捷键参考。", theme.IconInfo,
		[]settingsSearchSection{
			{"MewoSSH", "版本 终端引擎 运行时架构 设计语言 libghostty-vt Pure Go CGO Flat Obsidian"},
			{"软件更新", "版本 检查更新 查看更新"},
			{"快捷键", "全局搜索 新建主机 本机终端 命令片段与收藏 分屏 独立窗口 专注模式 Ctrl shortcut"},
		},
	},
}

type settingsSections uint8

const allSettingsSections settingsSections = 0xff

func (s settingsSections) has(index int) bool { return s&(1<<index) != 0 }

func matchSettingsSections(page int, query string) settingsSections {
	if query == "" {
		return allSettingsSections
	}
	entry := settingsPages[page]
	terms := strings.Fields(query)
	var matches settingsSections
	for i, section := range entry.sections {
		index := strings.ToLower(entry.title + " " + section.title + " " + section.keywords)
		if !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(index, term) }) {
			matches |= 1 << i
		}
	}
	return matches
}

type settingsScrollPositions struct {
	pages  [len(settingsPages)]ui.ScrollState
	search ui.ScrollState
	query  string
}

func (c *Controller) OpenSettings() {
	c.BackdropPreview = false
	if !c.SettingsOpen {
		c.SettingsQuery = ""
		c.ShowTransfers = false
		c.SettingsOpen = true
		c.mcpPageVisible = false
	}
}

func (c *Controller) openSettingsPage(page int) {
	c.OpenSettings()
	c.selectSettingsPage(page)
}

func (c *Controller) OpenMCPSettingsPage()   { c.openSettingsPage(settingsMCP) }
func (c *Controller) OpenAboutSettingsPage() { c.openSettingsPage(settingsAbout) }

func (c *Controller) selectSettingsPage(page int) {
	if page != settingsAppearance {
		c.BackdropPreview = false
	}
	if page != settingsDataSync {
		c.SyncSettings.clearSyncDrafts()
	}
	c.SettingsPage, c.SettingsQuery = page, ""
}

func (c *Controller) backdropPreviewActive() bool {
	return c.BackdropPreview && c.SettingsOpen && c.SettingsPage == settingsAppearance
}

const (
	settingsModalInset  float32 = 24
	settingsSidebarSize float32 = 212
)

func (c *Controller) renderSettingsModal(u *ui.Context, p theme.Palette, openProg float32) {
	if c.backdropPreviewActive() {
		c.renderBackdropPreview(u, p)
		c.RenderAuthModalOverlay(u, p)
		return
	}

	// The preview temporarily unmounts the modal. Keep page offsets on the
	// window so returning lands on the same controls.
	scrolls := ui.Local(u.Root(), "settings-scroll-positions", func() settingsScrollPositions { return settingsScrollPositions{} })
	sp := flatSettingsPalette(p)
	scrim := ui.RGBA(15, 23, 42, 0.22)
	shadow := ui.RGBA(15, 23, 42, 0.18)
	if sp.Dark {
		scrim = ui.RGBA(8, 10, 14, 0.40)
		shadow = ui.RGBA(0, 0, 0, 0.42)
	}
	w, h := u.Size()
	width := max(0, min(980, w-settingsModalInset))
	height := min(710, max(320, h-settingsModalInset-2), max(0, h-settingsModalInset))
	compact := w <= 760 || height < 366
	if u.Preferences().ReduceMotion || math.Abs(float64(1-openProg)) < 0.002 {
		openProg = 1
	}
	ui.DialogBase(u.Key("settings-modal"), &c.SettingsOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(scrim).Transition(theme.TransSettingsBackdrop())
		panel.Label("设置")
		if panel.Shortcut(0, ui.KeyEscape) {
			c.SettingsOpen = false
		}
		if openProg != 1 {
			inv := 1 - openProg
			scale := 0.90 + 0.10*openProg
			tx, ty := float32(0), 18*inv
			if c.settingsOpenFromTopBar {
				tx, ty = 28*inv, -16*inv
			}
			panel.Scale(scale, scale).Translate(tx, ty).Opacity(min(1, max(0, openProg*1.45)))
		}
		panel.Size(width, height).Radius(12).Clip().Background(sp.ModalBg).Border(1, sp.BorderDefault).
			Shadow(0, 14, 44, 0, shadow).Transition(theme.TransSurface()).Children(func() {
			sheet := ui.Column(u.Key("settings-sheet")).Fill().MinHeight(0)
			slide := ui.Local(sheet, "page-motion", func() settingsSlide { return settingsSlide{index: c.SettingsPage} })
			sheet.Children(func() {
				c.renderSettingsHeader(u, sp, sheet, width, compact, slide.index != c.SettingsPage)
				renderBody := func() {
					c.renderSettingsNav(u, sp, width, compact)
					dir := slide.toward(c.SettingsPage)
					c.renderSettingsContent(u, p, sp, scrolls, dir, compact)
				}
				if compact {
					renderBody()
					return
				}
				ui.Row(u).Grow(1).FillWidth().MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(renderBody)
			})
		})
	})
	c.RenderAuthModalOverlay(u, p)
	if !c.SettingsOpen {
		c.settingsOpenFromTopBar = false
		c.BackdropPreview = false
		*scrolls = settingsScrollPositions{}
		c.mcpPageVisible = false
		c.SyncSettings.clearSyncDrafts()
	}
}

func (c *Controller) renderSettingsHeader(u *ui.Context, sp settingsPalette, sheet ui.Element, width float32, compact, pageChanged bool) {
	// Right-to-left layout gives the Close button the first tab stop while
	// preserving the visual order. Search gets focus by choice, not on open.
	ui.Row(u).Direction(ui.RightToLeft).FillWidth().Height(52).Shrink(0).
		Padding(0, 14, 0, 16).Gap(8).AlignItems(ui.Center).Background(sp.SidebarBg).
		BorderWidth(0, 0, 1, 0).BorderColor(sp.BorderSubtle).Transition(theme.TransSurface()).Children(func() {
		close := settingsIconButton(u, sp, "settings-close", "关闭设置", theme.IconClose, controlSize(u, 32)).AutoFocus()
		if close.Clicked() {
			c.SettingsOpen = false
		}

		searchWidth := float32(240)
		if compact {
			searchWidth = min(240, width*0.44)
		}
		field := ui.Row(u).Direction(ui.LeftToRight).Width(searchWidth).Height(32).Shrink(0).
			Padding(0, 6, 0, 9).Gap(7).Radius(7).Background(sp.CardBg).
			Border(1, sp.BorderDefault).AlignItems(ui.Center).Transition(theme.TransSettingsControl())
		field.Children(func() {
			ui.Icon(u, theme.IconSearch).FontSize(14).TextColor(sp.TextMuted).Shrink(0)
			search := ui.TextInputBase(u.Key("settings-search"), &c.SettingsQuery).Grow(1).MinWidth(0).
				Label("搜索设置").Placeholder("搜索全部设置...").FontSize(12.5).TextColor(sp.TextPrimary).
				PlaceholderColor(sp.TextMuted).CaretWidth(slimTextCaretWidth).CaretColor(sp.Accent)
			if pageChanged && search.Focused() {
				close.Focus()
			}
			if sheet.Shortcut(ui.Ctrl, ui.KeyK) || runtime.GOOS == "darwin" && sheet.Shortcut(ui.Cmd, ui.KeyK) {
				search.Focus()
			}
			if search.Focused() {
				field.Border(1, sp.Accent)
			}
			if c.SettingsQuery != "" {
				if settingsIconButton(u, sp, "settings-clear", "清除设置搜索", theme.IconClose, 20).Clicked() {
					c.SettingsQuery = ""
					close.Focus()
				}
			} else if searchWidth >= 152 {
				renderSettingsKbd(u, sp, "Ctrl K", 10)
			}
		})

		if width >= 354 {
			saved, ink := "自动保存", sp.TextMuted
			if !c.settingsSavedAt.IsZero() {
				if remaining := 2*time.Second - u.Now().Sub(c.settingsSavedAt); remaining > 0 {
					saved, ink = "已保存", sp.Success
					u.After(remaining)
				}
			}
			renderSettingsPill(u, sp, saved, ink).Shrink(0).ContentTransition(ui.ContentTransition{})
		}
		ui.Row(u).Direction(ui.LeftToRight).Grow(1).MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(u).Size(26, 26).Shrink(0).Radius(6).Background(sp.AccentSoft).Border(1, sp.AccentBorder).
				Center().Children(func() {
				ui.Icon(u, theme.IconSettings).FontSize(14).TextColor(sp.Accent)
			})
			ui.Text(u, "设置").FontSize(14).FontWeight(600).TextColor(sp.TextPrimary).Shrink(0).SingleLine()
			if compact {
				return
			}
			ui.Box(u).Size(1, 16).Shrink(0).Background(sp.BorderDefault)
			breadcrumb := settingsPages[c.SettingsPage].title
			if q := strings.TrimSpace(c.SettingsQuery); q != "" {
				breadcrumb = "搜索 “" + q + "”"
			}
			ui.Text(u, breadcrumb).MinWidth(0).FontSize(12).TextColor(sp.TextMuted).SingleLine().Ellipsis("…").
				ContentTransition(ui.ContentTransition{})
		})
	})
}

type settingsNavPillMatch struct{ compact bool }

func (c *Controller) renderSettingsNav(u *ui.Context, sp settingsPalette, width float32, compact bool) {
	draw := func(i int, icons bool) {
		page := settingsPages[i]
		active := c.SettingsPage == i && strings.TrimSpace(c.SettingsQuery) == ""
		b := settingsPressMicro(ui.ButtonBase(u.Key(i)).Label(page.title).Selected(active).FillWidth().MinWidth(0).
			Height(34).Padding(0, 10).Gap(9).Radius(7).AlignItems(ui.Center).Justify(ui.Start).FocusRingColor(sp.Accent))
		bg, ink := ui.Transparent, sp.TextSecondary
		if b.Hovered() || b.Pressed() {
			bg, ink = sp.HoverBg, sp.TextPrimary
		}
		if active {
			ink = sp.Accent
		}
		if compact {
			b.Height(controlSize(u, 34)).Justify(ui.Center).Padding(0, 3).Gap(5)
		}
		b.Background(bg).Border(1, ui.Transparent).Children(func() {
			if active {
				renderSettingsSelectionPill(u, settingsNavPillMatch{compact}, 7, sp.AccentSoft, sp.AccentBorder)
			}
			if icons {
				ui.Icon(u, page.icon).FontSize(15).TextColor(ink).Shrink(0).Transition(theme.TransSettingsControl())
			}
			ui.Text(u, page.title).FontSize(13).FontWeight(500).TextColor(ink).SingleLine().
				Transition(theme.TransSettingsControl())
		})
		if b.Clicked() {
			c.selectSettingsPage(i)
		}
	}
	if compact {
		ui.Column(u.Key("settings-compact-nav")).FillWidth().Shrink(0).Padding(7, 9).Gap(3).
			Background(sp.SidebarBg).BorderWidth(0, 0, 1, 0).BorderColor(sp.BorderSubtle).
			Clip().Transition(theme.TransSurface()).Children(func() {
			row := func(start, end int, icons bool) {
				ui.Row(u.Key(start)).FillWidth().Gap(3).Children(func() {
					for i := start; i < end; i++ {
						ui.Column(u.Key(i)).Grow(1).Basis(0).MinWidth(0).Children(func() { draw(i, icons) })
					}
				})
			}
			if width >= 640 {
				row(0, len(settingsPages), true)
			} else {
				row(0, settingsDataSync, width >= 486)
				row(settingsDataSync, len(settingsPages), width >= 486)
			}
		})
		return
	}
	ui.Column(u.Key("settings-nav")).Width(settingsSidebarSize).Shrink(0).FillHeight().Padding(14, 10).
		Background(sp.SidebarBg).BorderWidth(0, 1, 0, 0).BorderColor(sp.BorderSubtle).
		Clip().Transition(theme.TransSurface()).Children(func() {
		group := func(title string, start, end int) {
			ui.Column(u.Key(start)).FillWidth().Gap(2).Children(func() {
				ui.Text(u, title).FontSize(11).FontWeight(600).TextColor(sp.TextMuted).Padding(0, 10, 6, 10)
				for i := start; i < end; i++ {
					draw(i, true)
				}
			})
		}
		group("界面与体验", settingsAppearance, settingsDataSync)
		ui.Box(u).Height(14).Shrink(0)
		group("数据与集成", settingsDataSync, settingsAbout)
		ui.Box(u).Grow(1)
		ui.Column(u).FillWidth().PaddingTop(10).BorderWidth(1, 0, 0, 0).BorderColor(sp.BorderSubtle).Children(func() {
			draw(settingsAbout, true)
		})
	})
}

func (c *Controller) renderSettingsContent(u *ui.Context, p theme.Palette, sp settingsPalette, scrolls *settingsScrollPositions, pageDir float32, compact bool) {
	q := strings.ToLower(strings.TrimSpace(c.SettingsQuery))
	if scrolls.query != q {
		scrolls.search.Y = 0
		scrolls.query = q
	}
	// Keep the viewport mounted across page switches. Each page keeps its own
	// scroll, so the exit snapshot slides out from the place the user left it.
	pane := ui.Column(u.Key("settings-content")).Grow(1).Basis(0).MinHeight(0).MinWidth(0).Clip()
	if compact {
		pane.FillWidth()
	} else {
		pane.FillHeight()
	}
	pane.Children(func() {
		if q != "" {
			pane.ChildExit(ui.Motion{Opacity: 0})
			c.renderSettingsScroll(u.Key("settings-search-results"), p, sp, &scrolls.search, q, compact)
			return
		}
		page := c.SettingsPage
		motion := theme.TransSettingsPage(pageDir)
		pane.ChildExit(*motion.Exit)
		ui.Column(u.Key(page)).Fill().MinHeight(0).MinWidth(0).Transition(motion).Children(func() {
			c.renderSettingsScroll(u, p, sp, &scrolls.pages[page], q, compact)
		})
	})
}

func (c *Controller) renderSettingsScroll(u *ui.Context, p theme.Palette, sp settingsPalette, scroll *ui.ScrollState, q string, compact bool) {
	view := ui.Scroll(u).TrackScroll(scroll).Grow(1).Basis(0).FillWidth().MinHeight(0).MinWidth(0).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 6, Thumb: sp.BorderDefault, Hover: sp.BorderStrong})
	padTop, padX, padBottom := float32(24), float32(28), float32(36)
	if compact {
		padTop, padX, padBottom = 18, 16, 24
	}
	view.Children(func() {
		// Keep the overlay scrollbar outside the centered content measure.
		ui.Column(u).FillWidth().Padding(padTop, padX+6, padBottom, padX).AlignItems(ui.Center).Children(func() {
			ui.Column(u).FillWidth().MaxWidth(680).Gap(22).Children(func() {
				found, showMCP := false, false
				for i, page := range settingsPages {
					if q == "" && c.SettingsPage != i {
						continue
					}
					matches := matchSettingsSections(i, q)
					if q != "" && i == settingsDataSync {
						matches &= availableSyncSettingsSections(&c.SyncSettings)
					}
					if matches == 0 {
						continue
					}
					found = true
					ui.Column(u.Key(i)).FillWidth().MinWidth(0).Gap(22).Children(func() {
						if i == settingsMCP {
							if q != "" {
								c.renderSettingsMCPSearch(u, sp, matches)
								return
							}
							if !c.mcpPageVisible {
								switch c.MCPSettings.Subtab {
								case mcpClientTab:
									c.RefreshMCPClientsAsync()
								case mcpAuditTab:
									c.RefreshAuditLogAsync(c.MCPSettings.AuditHostFilter)
								}
							}
							showMCP = true
							RenderMCPSettingsPage(u, p, &c.MCPSettings, c.mcpSettingsCallbacks())
							return
						}
						renderSettingsPaneHeader(u, sp, page.title, page.desc, nil)
						c.renderSettingsPage(u, p, sp, i, matches, q)
					})
				}
				c.mcpPageVisible = showMCP
				if !found {
					ui.Text(u, "未找到匹配的设置").FillWidth().Padding(32, 0).TextAlign(ui.Center).
						FontSize(13).TextColor(sp.TextMuted)
				}
			})
		})
	})
}

// Show links to matching MCP tabs without refreshing data on each keystroke.
func (c *Controller) renderSettingsMCPSearch(u *ui.Context, sp settingsPalette, matches settingsSections) {
	entry := settingsPages[settingsMCP]
	renderSettingsSection(u, sp, "", entry.title, nil, func() {
		first := true
		for i, section := range entry.sections {
			if !matches.has(i) {
				continue
			}
			renderSettingsRow(u, sp, section.title, "", nil, first, func() {
				if settingsButton(u, sp, fmt.Sprintf("settings-result-%d", i), "打开", settingsGhost, theme.IconChevronR, false, false).
					Label("打开" + section.title).Clicked() {
					c.MCPSettings.Subtab = i
					c.selectSettingsPage(settingsMCP)
				}
			})
			first = false
		}
	})
}

func (c *Controller) renderSettingsPage(u *ui.Context, p theme.Palette, sp settingsPalette, page int, matches settingsSections, query string) {
	switch page {
	case settingsAppearance:
		c.renderAppearanceSettings(u, p, sp, matches, query)
	case settingsTerminal:
		c.renderTerminalSettings(u, p, sp, matches)
	case settingsGeneral:
		c.renderGeneralSettings(u, sp, matches)
	case settingsDataSync:
		if matches.has(0) {
			c.renderLocalBackupSettings(u, sp)
		}
		renderSyncSettingsSections(u, sp, &c.SyncSettings, c.syncSettingsCallbacks(), matches)
	case settingsAbout:
		c.renderSettingsAbout(u, sp, matches)
	}
}

func (c *Controller) renderGeneralSettings(u *ui.Context, sp settingsPalette, matches settingsSections) {
	switchRow := func(key, title, desc string, on, first bool, badge func(), toggle func()) {
		if renderSettingsSwitchRow(u, sp, key, title, desc, badge, on, first, false).Clicked() {
			toggle()
		}
	}
	if matches.has(0) {
		renderSettingsSection(u, sp, "01", "窗口与后台驻留", nil, func() {
			pinned := c.Prefs.PinnedNavBar
			var navBadge func()
			if pinned {
				navBadge = func() { renderSettingsPill(u, sp, "已常驻", sp.Accent) }
			}
			switchRow("pref-pinned-nav", "常驻导航栏", "固定显示左侧导航栏，在终端会话中也可一键切换主机、密钥与端口转发",
				pinned, true, navBadge, func() { c.SetPinnedNavBar(!pinned) })
			renderSettingsReveal(u, "pref-pinned-nav-style-wrap", pinned, func() {
				renderSettingsRow(u, sp, "导航栏样式", "展开侧栏保留完整导航文字；精简图标栏常驻极窄图标通道", nil, false, func() {
					styles := []string{"full", "rail"}
					renderSettingsFlatSegmented(u, sp, "pref-pinned-nav-style", []string{"展开侧栏", "精简图标栏"},
						slices.Index(styles, c.effectivePinnedNavBarStyle()), false, func(i int) { c.SetPinnedNavBarStyle(styles[i]) })
				})
			})
			switchRow("pref-tray-keep", "活跃隧道运行时，关窗转入托盘", "存在运行中的本地或远端端口转发时，关闭主窗口将最小化至系统托盘",
				c.Prefs.MinimizeToTray, false, nil, func() {
					c.Prefs.MinimizeToTray = !c.Prefs.MinimizeToTray
					c.SavePrefsAsync()
				})
			switchRow("pref-restore-tabs", "启动时恢复上次会话标签", "重新打开应用时自动恢复上次未关闭的主机标签与分屏布局",
				c.Prefs.RestoreTabsOnLaunch, false, nil, func() {
					c.Prefs.RestoreTabsOnLaunch = !c.Prefs.RestoreTabsOnLaunch
					c.SavePrefsAsync()
				})
			switchRow("pref-keep-awake", "传输时阻止系统休眠", "SFTP 大文件上传下载期间保持系统唤醒，避免连接中断",
				c.Prefs.KeepAwakeOnTransfer, false, nil, func() { c.setKeepAwakeOnTransfer(!c.Prefs.KeepAwakeOnTransfer) })
		})
	}
	if matches.has(1) {
		renderSettingsSection(u, sp, "02", "输入安全与隐私保护", nil, func() {
			switchRow("pref-ml-paste", "粘贴多行命令前预览", "向终端粘贴包含换行的命令时弹出二次确认窗口，防止误执行危险脚本",
				c.Prefs.ConfirmMultilinePaste, true, nil, func() {
					c.Prefs.ConfirmMultilinePaste = !c.Prefs.ConfirmMultilinePaste
					c.SavePrefsAsync()
				})
			var privacyBadge func()
			if c.PrivacyMask {
				privacyBadge = func() { renderSettingsPill(u, sp, "隐私脱敏已开启", sp.Accent) }
			}
			switchRow("pref-privacy", "隐藏界面中的主机地址和用户名", "录屏或演示时自动脱敏 IP 地址、域名、用户名和邮箱",
				c.PrivacyMask, false, privacyBadge, func() { c.SetPrivacyMask(!c.PrivacyMask) })
		})
	}
	if matches.has(2) {
		renderSettingsSection(u, sp, "03", "连接与 SFTP 默认策略", nil, func() {
			renderSettingsRow(u, sp, "SSH 心跳保活间隔", "定期发送 KeepAlive 空包防止 NAT 或防火墙断开空闲连接", nil, true, func() {
				// Zero in persisted preferences means the default interval.
				seconds := []int{30, 60, -1}
				renderSettingsFlatSegmented(u, sp, "pref-ssh-keepalive", []string{"30 秒", "60 秒", "关闭"},
					slices.Index(seconds, c.effectiveSSHKeepAliveSec()), false, func(i int) { c.SetSSHKeepAliveSec(seconds[i]) })
			})
			renderSettingsRow(u, sp, "SFTP 同名文件冲突", "拖拽上传或下载目标目录已存在同名文件时的默认行为", nil, false, func() {
				policies := []string{"ask", "overwrite", "skip"}
				renderSettingsFlatSegmented(u, sp, "pref-sftp-conflict", []string{"每次询问", "覆盖", "跳过"},
					slices.Index(policies, c.effectiveSFTPConflictPolicy()), false, func(i int) { c.SetSFTPConflictPolicy(policies[i]) })
			})
		})
	}
}

func (c *Controller) renderLocalBackupSettings(u *ui.Context, sp settingsPalette) {
	path := c.Store.Path()
	renderSettingsSection(u, sp, "01", "本地数据与备份", nil, func() {
		renderSettingsStackedRow(u, sp, "数据文件", "", true, func() {
			ui.Row(u).FillWidth().MinWidth(0).Padding(5, 9).Gap(10).AlignItems(ui.Center).Radius(7).
				Background(sp.SidebarBg).Border(1, sp.BorderSubtle).Children(func() {
				display := syncDisplayText(path, c.PrivacyMask)
				ui.Text(u, display).Font(settingsMono(u)).Grow(1).MinWidth(0).FontSize(12).
					TextColor(sp.TextSecondary).SingleLine().Ellipsis("…").Tooltip(display)
				if settingsButton(u, sp, "pref-copy-db-path", "复制路径", settingsGhost, nil, false, false).
					Height(24).Padding(0, 8).Clicked() {
					u.WriteClipboardThen(path, func(err error) {
						if err != nil {
							c.PushToast(ToastError, "复制数据库路径失败")
						} else {
							c.PushToast(ToastSuccess, "已复制数据库路径")
						}
					})
				}
			})
		})
		renderSettingsRow(u, sp, "备份与恢复", "导出加密 .mwb 归档包或从已有备份恢复主机与密钥", nil, false, func() {
			ui.Row(u).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if settingsButton(u, sp, "pref-mwb-exp", "导出备份 (.mwb)", settingsNeutral, nil, false, false).Clicked() {
					c.BackupModal = BackupModalState{Open: true}
				}
				if settingsButton(u, sp, "pref-mwb-imp", "恢复备份…", settingsGhost, nil, false, false).Clicked() {
					c.BackupModal = BackupModalState{Open: true, IsImport: true}
				}
			})
		})
	})
}

var (
	settingsDarkSchemeLabels  = []string{"跟随界面", "Mocha", "Tokyo Night", "Rosé Pine"}
	settingsLightSchemeLabels = []string{"跟随界面", "Latte", "Solarized Light"}
)

func (c *Controller) renderTerminalSettings(u *ui.Context, p theme.Palette, sp settingsPalette, matches settingsSections) {
	page := ui.Column(u.Key("settings-terminal")).FillWidth().MinWidth(0).Gap(22)
	previewMode := ui.Local(page, "preview-mode", func() int { return -1 })
	page.Children(func() {
		if matches.has(0) {
			dark := p.Dark
			if *previewMode >= 0 {
				dark = *previewMode == 0
			}
			renderSettingsSection(u, sp, "01", "实时终端预览", nil, func() {
				c.renderSettingsTerminalPreview(u, sp, dark, previewMode)
			})
		}
		if matches.has(1) {
			renderSettingsSection(u, sp, "02", "终端配色方案", nil, func() {
				renderSettingsStackedRow(u, sp, "深色时", "", true, func() {
					c.renderSettingsTerminalSchemes(u, sp, true, terminalDarkSchemes, settingsDarkSchemeLabels, c.Prefs.TermDarkScheme, previewMode)
				})
				renderSettingsStackedRow(u, sp, "浅色时", "", false, func() {
					c.renderSettingsTerminalSchemes(u, sp, false, terminalLightSchemes, settingsLightSchemeLabels, c.Prefs.TermLightScheme, previewMode)
				})
			})
		}
		if matches.has(2) {
			renderSettingsSection(u, sp, "03", "字号与排版", nil, func() {
				c.renderTermSizeSetting(u, sp)
			})
		}
	})
}

func (c *Controller) renderSettingsTerminalPreview(u *ui.Context, sp settingsPalette, dark bool, previewMode *int) {
	ids, labels, name, active := terminalLightSchemes, settingsLightSchemeLabels, c.Prefs.TermLightScheme, 1
	if dark {
		ids, labels, name, active = terminalDarkSchemes, settingsDarkSchemeLabels, c.Prefs.TermDarkScheme, 0
	}
	label := labels[0]
	if index := slices.Index(ids, name); index >= 0 {
		label = labels[index]
	} else if c.terminalThemes[name] != nil {
		label = name
	}
	t := c.terminalTheme(dark)
	caption := fmt.Sprintf("prod-tokyo-01 · %s · %.1f pt", label, c.Prefs.TermFontSize)
	ui.Row(u.Key("settings-terminal-chrome")).FillWidth().Height(34).Padding(0, 12).Gap(10).AlignItems(ui.Center).
		Background(sp.SidebarBg).BorderWidth(0, 0, 1, 0).BorderColor(sp.BorderSubtle).Transition(theme.TransSurface()).Children(func() {
		ui.Row(u).Gap(6).Shrink(0).Children(func() {
			for _, color := range []ui.Color{sp.Danger, sp.Warning, sp.Success} {
				ui.Box(u).Size(9, 9).Radius(5).Background(color.Mix(sp.SidebarBg, 0.33)).Transition(theme.TransSurface())
			}
		})
		ui.Text(u, caption).Grow(1).MinWidth(0).Font(settingsMono(u)).FontSize(11).
			TextAlign(ui.Center).TextColor(sp.TextSecondary).SingleLine().Ellipsis("…").Tooltip(caption)
		const key = "settings-terminal-mode"
		ui.Row(u.Key(key)).Shrink(0).Gap(2).Padding(2).Radius(5).Background(sp.ElevatedBg).
			Clip().Transition(theme.TransSettingsControl()).Children(func() {
			for i, title := range []string{"深色预览", "浅色预览"} {
				b := settingsPressMicro(ui.ButtonBase(u.Key(i)).Height(22).Padding(0, 6).Radius(4).Center().
					Label(title).Selected(i == active).FocusRingColor(sp.Accent))
				ink := sp.TextSecondary
				if i == active || b.Hovered() {
					ink = sp.TextPrimary
				}
				if i != active && b.Hovered() {
					b.Background(sp.CardBg)
				}
				b.Children(func() {
					if i == active {
						renderSettingsSelectionPill(u, settingsSegPillMatch{key}, 4, sp.HoverBg, ui.Transparent)
					}
					ui.Text(u, title).FontSize(10.5).TextColor(ink).SingleLine().Transition(theme.TransSettingsControl())
				})
				if b.Clicked() {
					*previewMode = i
				}
			}
		})
	})

	style, blink := c.effectiveTermCursorStyle(), c.Prefs.TermCursorBlink && !u.Preferences().ReduceMotion
	type cursorClock struct {
		style string
		blink bool
		since time.Time
	}
	canvas := ui.Column(u.Key("settings-terminal-canvas")).FillWidth().Padding(16, 18).
		Background(t.Background).Transition(theme.TransSurface())
	clock := ui.Local(canvas, "cursor-clock", func() cursorClock { return cursorClock{style, blink, u.Now()} })
	if clock.style != style || clock.blink != blink {
		*clock = cursorClock{style, blink, u.Now()}
	}
	visible := true
	if blink {
		const halfPeriod = 550 * time.Millisecond
		elapsed := u.Now().Sub(clock.since)
		visible = (elapsed/halfPeriod)%2 == 0
		u.After(halfPeriod - elapsed%halfPeriod)
	}
	font := c.terminalFont().Family
	size := min(18, max(9.5, c.Prefs.TermFontSize))
	cellWidth, _ := u.MeasureText(0, ui.Span{Text: "M", Font: font, Size: size})
	cursor := t.Cursor
	if cursor.A == 0 {
		cursor = t.Foreground
	}
	// The canvas transition handles its background. ANSI spans and the
	// painter's cursor keep their own colors in step with that same fade.
	color := func(key any, target ui.Color) ui.Color { return canvas.AnimateColor(key, target, theme.AnimSurface) }
	fg := color("fg", t.Foreground)
	cursor = color("cursor", cursor)
	green, yellow, blue, magenta := color(2, t.Palette[2]), color(3, t.Palette[3]), color(4, t.Palette[4]), color(5, t.Palette[5])
	prompt := []ui.Span{
		{Text: "ops@prod-tokyo-01 ", Color: green, Weight: 500},
		{Text: "~/deploy", Color: blue},
		{Text: " $ "},
	}
	spans := append([]ui.Span{}, prompt...)
	spans = append(spans,
		ui.Span{Text: "docker ps --format \"table {{.Names}}\\t{{.Status}}\"\n"},
		ui.Span{Text: "NAMES             STATUS              PORTS\n", Color: color("muted", t.Foreground.Mix(t.Background, 0.36))},
		ui.Span{Text: "mewo-api", Color: magenta},
		ui.Span{Text: "          Up 14 days", Color: green},
		ui.Span{Text: "          0.0.0.0:443->8443/tcp\n"},
		ui.Span{Text: "mewo-sync", Color: yellow},
		ui.Span{Text: "         Up 14 days", Color: green},
		ui.Span{Text: "          127.0.0.1:9000/tcp\n"},
	)
	spans = append(spans, prompt...)
	spans = append(spans, ui.Span{Text: "\uFFFC", ObjectWidth: cellWidth, ObjectHeight: size, ObjectDescent: 2})
	canvas.Children(func() {
		ui.RichText(u, spans...).FillWidth().MinWidth(0).Font(font).FontSize(size).LineHeight(1.56).
			TextColor(fg).DrawObjects(func(p *ui.Painter, _ int, r ui.Rect) {
			if !visible {
				return
			}
			switch style {
			case "bar":
				r.W = 1.5
			case "underline":
				r.Y, r.H = r.Y+r.H-2, 2
			}
			p.Fill(r, cursor, 0)
		})
	})
}

func (c *Controller) renderSettingsTerminalSchemes(u *ui.Context, sp settingsPalette, dark bool, choices, labels []string,
	saved string, previewMode *int,
) {
	columns := len(choices)
	if compactWorkspace(u) {
		columns = 2
	}
	selected := slices.Index(choices, saved)
	if selected < 0 && c.terminalThemes[saved] == nil {
		selected = 0
	}
	renderSettingsGrid(u, len(choices), columns, 8, func(i int) {
		active := i == selected
		b := settingsVisualChoice(u, sp, choices[i], labels[i], active).FillWidth().Padding(9)
		sample := c.terminalThemes[choices[i]]
		if i == 0 {
			if active {
				sample = c.terminalTheme(dark)
			} else {
				// The follow-workspace sample uses the same base ANSI palette
				// and overrides as the live terminal, even when another scheme is selected.
				base := c.terminalThemes[choices[1]]
				if base == nil {
					base = terminal.LightTheme()
					if dark {
						base = terminal.DarkTheme()
					}
				}
				follow := *base
				p := c.workspacePalette(dark)
				follow.Background, follow.Foreground, follow.Cursor = p.Island, p.TextPrimary, p.Accent
				sample = &follow
			}
		}
		if sample == nil {
			sample = c.terminalTheme(dark)
			b.Disabled(true)
		}
		b.Children(func() {
			ui.Column(u).FillWidth().MinWidth(0).Gap(7).Children(func() {
				ui.Column(u).FillWidth().Height(38).Padding(5, 7).Gap(4).Justify(ui.Center).Radius(5).
					Background(sample.Background).Border(1, sample.Foreground.Alpha(0.17)).Clip().Transition(theme.TransSurface()).
					Children(func() {
						ui.Row(u).Gap(4).AlignItems(ui.Center).Children(func() {
							accent := sample.Cursor
							if accent.A == 0 {
								accent = sample.Palette[2]
							}
							ui.Box(u).Size(18, 4).Radius(2).Background(accent)
							ui.Box(u).Size(27, 4).Radius(2).Background(sample.Foreground.Alpha(0.75))
							ui.Box(u).Size(5, 5).Radius(3).Background(sample.Palette[4])
						})
						ui.Row(u).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Box(u).Size(12, 4).Radius(2).Background(sample.Palette[5])
							ui.Box(u).Size(32, 4).Radius(2).Background(sample.Foreground.Alpha(0.30))
							ui.Box(u).Size(5, 5).Radius(3).Background(sample.Palette[3])
						})
					})
				ui.Row(u).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(u, labels[i]).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).
						TextColor(sp.TextPrimary).SingleLine().Ellipsis("…")
					ui.Box(u.Key("scheme-check")).Size(12, 12).Shrink(0).Center().Children(func() {
						if active {
							ui.Icon(u, theme.IconCheck).FontSize(12).TextColor(sp.Accent).Transition(settingsSelectionMark(0.5))
						}
					})
				})
			})
		})
		if b.Clicked() {
			if dark {
				c.Prefs.TermDarkScheme, *previewMode = choices[i], 0
			} else {
				c.Prefs.TermLightScheme, *previewMode = choices[i], 1
			}
			if saved != choices[i] {
				c.ApplyTerminalPreferences()
			}
		}
	})
}

func (c *Controller) renderTermSizeSetting(u *ui.Context, sp settingsPalette) {
	size := c.Prefs.TermFontSize
	desc := fmt.Sprintf("滚轮 Ctrl+滚动 也可实时缩放，支持 %.1f–%.1f pt", terminalFontSizeMin, terminalFontSizeMax)
	renderSettingsRow(u, sp, "终端和编辑器字号", desc, nil, true, func() {
		ui.Row(u).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(u).Height(32).Radius(7).Background(sp.SidebarBg).Border(1, sp.BorderDefault).Clip().AlignItems(ui.Stretch).
				Children(func() {
					change := func(key, label, glyph string, delta float32, disabled bool) {
						b := settingsPressMicro(ui.ButtonBase(u.Key(key)).Width(30).Label(label).Tooltip(label).Disabled(disabled).
							Center().FocusRingColor(sp.Accent))
						if b.Hovered() || b.Pressed() {
							b.Background(sp.ElevatedBg)
						}
						b.Children(func() { ui.Text(u, glyph).FontSize(15).TextColor(sp.TextSecondary) })
						if b.Clicked() {
							c.SetTerminalFontSize(size + delta)
						}
					}
					change("pref-font-smaller", "减小字号", "−", -terminalFontSizeStep, size <= terminalFontSizeMin)
					ui.Box(u).Width(56).FillHeight().BorderWidth(0, 1, 0, 1).BorderColor(sp.BorderSubtle).
						Center().Children(func() {
						ui.Text(u, fmt.Sprintf("%.1f", size)).Font(settingsMono(u)).FontSize(12.5).
							FontWeight(500).TextColor(sp.TextPrimary).SingleLine()
					})
					change("pref-font-larger", "增大字号", "+", terminalFontSizeStep, size >= terminalFontSizeMax)
				})
			if settingsButton(u, sp, "pref-font-reset", "恢复字号", settingsGhost, nil, false, size == defaultTerminalFontSize).Clicked() {
				c.SetTerminalFontSize(defaultTerminalFontSize)
			}
		})
	})
	renderSettingsRow(u, sp, "常用字号快选", "", nil, false, func() {
		ui.Row(u).Gap(6).Wrap().Children(func() {
			for i, v := range []float32{9.5, 10.5, 12.5, 14.0} {
				label := fmt.Sprintf("%.1f pt", v)
				b := settingsVisualChoice(u, sp, fmt.Sprintf("term-size-preset-%d", i), label, v == size).
					Height(26).Padding(0, 8).Radius(5).Center()
				b.Children(func() {
					ink := sp.TextSecondary
					if v == size {
						ink = sp.Accent
					}
					ui.Text(u, label).Font(settingsMono(u)).FontSize(11.5).TextColor(ink).SingleLine()
				})
				if b.Clicked() {
					c.SetTerminalFontSize(v)
				}
			}
		})
	})
	renderSettingsRow(u, sp, "终端光标样式", "控制新建与已打开终端的默认光标形态", nil, false, func() {
		styles := []string{"block", "bar", "underline"}
		renderSettingsFlatSegmented(u, sp, "pref-cursor-style", []string{"块状", "竖线", "下划线"},
			slices.Index(styles, c.effectiveTermCursorStyle()), false, func(i int) {
				c.SetTerminalCursor(styles[i], c.Prefs.TermCursorBlink)
			})
	})
	if renderSettingsSwitchRow(u, sp, "pref-cursor-blink", "光标闪烁", "静止模式下降低视觉干扰",
		nil, c.Prefs.TermCursorBlink, false, false).Clicked() {
		c.SetTerminalCursor(c.effectiveTermCursorStyle(), !c.Prefs.TermCursorBlink)
	}
}
