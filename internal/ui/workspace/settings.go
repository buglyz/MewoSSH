package workspace

import (
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

var settingsPages = [...]struct {
	title, keywords string
	icon            *ui.SVG
}{
	{"外观", "主题 配色 字体 harmony jetbrains 系统 缩放 zoom 深色 浅色", theme.IconSun},
	{"终端", "ghostty catppuccin tokyo rose solarized 字号 大小", theme.IconTerminal},
	{"常规", "启动 恢复 会话 托盘 粘贴 安全 隐私 脱敏 地址", theme.IconSettings},
	{"数据与备份", "数据文件 数据库 导出 导入 恢复 mwb", theme.IconArchive},
	{"关于", "版本 更新 MewoSSH 快捷键", theme.IconInfo},
}

func (c *Controller) OpenSettings() {
	if !c.SettingsOpen {
		c.SettingsQuery = ""
		c.ShowTransfers = false
		c.SettingsOpen = true
	}
}

func (c *Controller) renderSettingsModal(u *ui.Context, p theme.Palette) {
	compact := compactWorkspace(u)
	renderModalShell(u.Key("settings-modal"), p, &c.SettingsOpen, 690, func() {
		_, h := u.Size()
		sheetHeight := min(410, h-26)
		if compact {
			sheetHeight = min(538, h-14)
		}
		ui.Column(u).FillWidth().Height(sheetHeight).Children(func() {
			ui.Row(u).Height(54).Shrink(0).Padding(0, 10, 0, 16).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Icon(u, theme.IconSettings).FontSize(15).TextColor(p.Accent)
				ui.Text(u, "设置").FontSize(15).FontWeight(600).TextColor(p.TextPrimary).Grow(1).SingleLine()
				searchW := float32(184)
				if compact {
					w, _ := u.Size()
					searchW = min(searchW, w/2)
				}
				ui.Row(u).Width(searchW).Height(controlSize(u, 30)).Padding(0, 4, 0, 8).Gap(4).Radius(7).
					Background(p.SubSheet).Border(1, p.BorderSubtle).AlignItems(ui.Center).Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(12).TextColor(p.TextSecondary)
					ui.TextInputBase(u.Key("settings-search"), &c.SettingsQuery).Grow(1).MinWidth(0).Label("搜索设置").
						Placeholder("搜索设置").PlaceholderColor(p.TextMuted)
					if c.SettingsQuery != "" && closeButton(u, p, "settings-clear", "清除设置搜索", 20).Clicked() {
						c.SettingsQuery = ""
					}
				})
				if closeButton(u, p, "settings-close", "关闭设置", 28).Clicked() {
					c.SettingsOpen = false
				}
			})

			if compact {
				ui.Row(u).FillWidth().Shrink(0).Padding(5, 10).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
					pages := make([]string, 0, len(settingsPages))
					for _, page := range settingsPages {
						pages = append(pages, page.title)
					}
					active := c.SettingsPage
					if c.SettingsQuery != "" {
						active = -1
					}
					renderSegmentedPills(u, p, "settings-compact-nav", pages, active, func(i int) {
						c.SettingsPage, c.SettingsQuery = i, ""
					})
				})
				c.renderSettingsContent(u, p, 14, 14)
				return
			}
			ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
				ui.Column(u).Width(137).Shrink(0).FillHeight().Padding(12, 8).Gap(3).
					Background(p.SubSheet).BorderWidth(0, 1, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
					for i, page := range settingsPages {
						if i == len(settingsPages)-1 {
							ui.Box(u).Grow(1)
						}
						renderBraunTrayNavRow(u, p, fmt.Sprintf("settings-nav-%d", i), page.icon, page.title, "",
							c.SettingsPage == i && c.SettingsQuery == "", func() {
								c.SettingsPage, c.SettingsQuery = i, ""
							})
					}
				})
				c.renderSettingsContent(u, p, 20, 22)
			})
		})
	}, "设置")
}

func (c *Controller) renderSettingsContent(u *ui.Context, p theme.Palette, padY, padX float32) {
	q := strings.ToLower(strings.TrimSpace(c.SettingsQuery))
	view := ui.Scroll(u.Key(fmt.Sprintf("settings-content-%d", c.SettingsPage))).Grow(1).MinHeight(0).MinWidth(0)
	if compactWorkspace(u) {
		view.FillWidth()
	} else {
		view.FillHeight()
	}
	view.Children(func() {
		ui.Column(u).FillWidth().Padding(padY, padX).Gap(21).Children(func() {
			found := false
			for i, page := range settingsPages {
				if q == "" && c.SettingsPage != i ||
					q != "" && !strings.Contains(strings.ToLower(page.title+" "+page.keywords), q) {
					continue
				}
				found = true
				ui.Column(u).FillWidth().Gap(7).Children(func() {
					ui.Text(u, page.title).FontSize(16).FontWeight(600).TextColor(p.TextPrimary).MarginBottom(5)
					c.renderSettingsPage(u, p, i)
				})
			}
			if !found {
				ui.Text(u, "未找到匹配的设置").FontSize(13).TextColor(p.TextSecondary)
			}
		})
	})
}

func settingChoice(u *ui.Context, p theme.Palette, key, title string, labels []string, index int, change func(int)) {
	settingChoiceRow(u, p, title, func() {
		renderSegmentedPills(u, p, key, labels, index, change)
	})
}

func settingChoiceRow(u *ui.Context, p theme.Palette, title string, options func()) {
	if compactWorkspace(u) {
		ui.Column(u).FillWidth().Gap(5).MarginBottom(7).Children(func() {
			ui.Text(u, title).FontSize(12.5).TextColor(p.TextPrimary)
			options()
		})
		return
	}
	ui.Row(u).FillWidth().MinHeight(39).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(u, title).Grow(1).FontSize(12.5).TextColor(p.TextPrimary).SingleLine()
		options()
	})
}

func settingsPaletteOptions(u *ui.Context, content func()) {
	if compactWorkspace(u) {
		ui.Row(u).FillWidth().Wrap().Gap(6).Children(content)
	} else {
		content()
	}
}

func (c *Controller) renderSettingsPage(u *ui.Context, p theme.Palette, page int) {
	switch page {
	case 0:
		mode := 0
		if !c.Prefs.Dark {
			mode = 1
		}
		settingChoice(u, p, "pref-ui-dark", "界面主题", []string{"深色", "浅色"}, mode, func(i int) {
			c.SetAppearance(i == 0, c.PrivacyMask)
		})
		settingChoiceRow(u, p, "工作台配色", func() {
			settingsPaletteOptions(u, func() {
				choices := [...]struct {
					name string
					id   theme.ColorScheme
				}{{"青玉", theme.SchemeJade}, {"冰川", theme.SchemeGlacier}, {"鸢尾", theme.SchemeIris}}
				for _, choice := range choices {
					selected := p.Accent == theme.WorkspacePalette(p.Dark, choice.id).Accent
					btn := applyPressMicro(ui.ButtonBase(u.Key("pref-palette-"+string(choice.id))).
						Height(controlSize(u, 29)).Padding(0, 8).Gap(6).Radius(7).Label(choice.name).Selected(selected).AlignItems(ui.Center))
					switch {
					case btn.Pressed():
						btn.Background(p.RowSelect).Border(1, p.Accent)
					case selected:
						btn.Background(p.AccentSoft).Border(1, p.Accent)
					case btn.Hovered():
						btn.Background(p.Dock).Border(1, p.BorderStrong)
					default:
						btn.Background(p.SubSheet).Border(1, p.BorderSubtle)
					}
					btn.Children(func() {
						ui.Box(u).Size(8, 8).Radius(99).Background(theme.WorkspacePalette(p.Dark, choice.id).Accent)
						ui.Text(u, choice.name).FontSize(11.5).TextColor(p.TextPrimary)
					})
					if btn.Clicked() && !selected {
						c.Prefs.ColorScheme = choice.id
						c.ApplyTerminalPreferences()
					}
				}
			})
		})
		fonts := []theme.FontChoice{theme.FontHarmony, theme.FontSystem, theme.FontCode}
		settingChoice(u, p, "pref-ui-font", "全局字体", []string{"HarmonyOS Sans", "系统", "JetBrains Mono"},
			max(0, slices.Index(fonts, c.Prefs.Font)), func(i int) {
				if c.Prefs.Font != fonts[i] {
					c.Prefs.Font = fonts[i]
					c.ApplyTerminalPreferences()
				}
			})
		zooms := []float32{0.9, 1, 1.1, 1.25}
		settingChoice(u, p, "pref-ui-zoom", "界面缩放", []string{"90%", "100%", "110%", "125%"},
			slices.Index(zooms, c.Prefs.UIZoom), func(i int) {
				c.Prefs.UIZoom = zooms[i]
				c.updateWindowAppearance()
				c.SavePrefsAsync()
			})
	case 1:
		dark := []string{"workspace", "Catppuccin Mocha", "TokyoNight", "Rose Pine"}
		light := []string{"workspace", "Catppuccin Latte", "iTerm2 Solarized Light"}
		settingChoice(u, p, "pref-scheme-dark", "深色时", []string{"跟随界面", "Mocha", "Tokyo Night", "Rosé Pine"},
			slices.Index(dark, c.Prefs.TermDarkScheme), func(i int) {
				c.Prefs.TermDarkScheme = dark[i]
				c.ApplyTerminalPreferences()
			})
		settingChoice(u, p, "pref-scheme-light", "浅色时", []string{"跟随界面", "Latte", "Solarized Light"},
			slices.Index(light, c.Prefs.TermLightScheme), func(i int) {
				c.Prefs.TermLightScheme = light[i]
				c.ApplyTerminalPreferences()
			})
		sizes := []float32{11.5, 12.5, 13.5, 14.5}
		settingChoice(u, p, "pref-fsize", "终端和编辑器字号", []string{"11.5", "12.5", "13.5", "14.5"},
			slices.Index(sizes, c.Prefs.TermFontSize), func(i int) {
				c.Prefs.TermFontSize = sizes[i]
				c.ApplyTerminalPreferences()
			})
	case 2:
		renderPrefSwitchCompact(u, p, "pref-tray-keep", "活跃隧道运行时，关窗转入托盘", c.Prefs.MinimizeToTray, func() {
			c.Prefs.MinimizeToTray = !c.Prefs.MinimizeToTray
			c.SavePrefsAsync()
		})
		renderPrefSwitchCompact(u, p, "pref-ml-paste", "粘贴多行命令前预览", c.Prefs.ConfirmMultilinePaste, func() {
			c.Prefs.ConfirmMultilinePaste = !c.Prefs.ConfirmMultilinePaste
			c.SavePrefsAsync()
		})
		renderPrefSwitchCompact(u, p, "pref-ws-restore", "启动时恢复上次的会话", c.Prefs.RestoreWorkspace, func() {
			c.Prefs.RestoreWorkspace = !c.Prefs.RestoreWorkspace
			c.SavePrefsAsync()
		})
		renderPrefSwitchCompact(u, p, "pref-privacy", "隐藏界面中的主机地址和用户名", c.PrivacyMask, func() {
			c.SetAppearance(p.Dark, !c.PrivacyMask)
		})
	case 3:
		ui.Text(u, "数据文件").FontSize(12).TextColor(p.TextSecondary)
		ui.Text(u, c.Store.Path()).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
		ui.Row(u).FillWidth().Wrap().Gap(8).MarginTop(8).Children(func() {
			if settingsAction(u, p, "pref-mwb-exp", "导出备份 (.mwb)", theme.IconArchive) {
				c.BackupModal = BackupModalState{Open: true}
			}
			if settingsAction(u, p, "pref-mwb-imp", "恢复备份…", nil) {
				c.BackupModal = BackupModalState{Open: true, IsImport: true}
			}
		})
	case 4:
		ui.Row(u).Padding(10, 0).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(u).Size(42, 42).Radius(10).Background(p.AccentSoft).Center().Children(func() {
				ui.Icon(u, theme.IconTerminal).FontSize(23).TextColor(p.Accent)
			})
			ui.Column(u).Gap(3).Children(func() {
				ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(u, "MewoSSH").FontSize(18).FontWeight(600).TextColor(p.TextPrimary)
					if version := mygo.App.Version(); version != "" {
						ui.Text(u, version).Padding(3, 6).Radius(5).
							Background(p.AccentSoft).FontSize(10.5).TextColor(p.Accent)
					}
				})
				ui.Text(u, "SSH 与 SFTP 远程工作台").FontSize(12).TextColor(p.TextSecondary)
			})
		})
		if mygo.Updater.Enabled() && settingsAction(u, p, "pref-chk-upd", "检查更新", nil) {
			updater.CheckForUpdates()
		}
		ui.Column(u).FillWidth().MaxWidth(330).Gap(6).MarginTop(5).Children(func() {
			ui.Text(u, "快捷键").FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).MarginBottom(2)
			renderQuietKeyVal(u, p, "全局搜索", "Ctrl+K")
			renderQuietKeyVal(u, p, "新建主机", "Ctrl+N")
			renderQuietKeyVal(u, p, "本机终端", "Ctrl+T")
			renderQuietKeyVal(u, p, "水平 / 垂直分屏", "Ctrl+Shift+D / E")
			renderQuietKeyVal(u, p, "弹出当前会话", "Ctrl+Shift+N")
		})
	}
}

func settingsAction(u *ui.Context, p theme.Palette, key, title string, icon *ui.SVG) bool {
	b := applyPressMicro(ui.ButtonBase(u.Key(key)).Height(controlSize(u, 34)).Label(title).Padding(0, 12).Gap(6).Radius(7).AlignItems(ui.Center))
	bg := p.SubSheet
	if b.Pressed() {
		bg = p.AccentSoft
	} else if b.Hovered() {
		bg = p.Dock
	}
	b.Background(bg).Border(1, p.BorderStrong).Children(func() {
		if icon != nil {
			ui.Icon(u, icon).FontSize(13).TextColor(p.Accent)
		}
		ui.Text(u, title).FontSize(12).TextColor(p.TextPrimary)
	})
	return b.Clicked()
}
