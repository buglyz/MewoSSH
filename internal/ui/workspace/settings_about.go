package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"mewossh"
	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

type updateCheckPhase uint8

const (
	updateIdle updateCheckPhase = iota
	updateChecking
	updateUnavailable
	updateCurrent
	updateAvailable
	updateFailed
)

type updateCheckResult struct {
	phase   updateCheckPhase
	version string
	notes   string
	message string
}

type desktopUpdaterHooks struct {
	enabled            func() bool
	automaticChecks    func() bool
	setAutomaticChecks func(bool)
	automaticDownloads func() bool
	setAutoDownloads   func(bool)
	availableVersion   func() string
	lastCheck          func() time.Time
	openWindow         func()
}

// AttachNativeUpdater wires MyGo's native Sparkle-style updater plugin into Settings and Tray actions.
func (c *Controller) AttachNativeUpdater() func() {
	c.updaterHooks = &desktopUpdaterHooks{
		enabled:            mygo.Updater.Enabled,
		automaticChecks:    updater.AutomaticChecks,
		setAutomaticChecks: updater.SetAutomaticChecks,
		automaticDownloads: updater.AutomaticDownloads,
		setAutoDownloads:   updater.SetAutomaticDownloads,
		availableVersion:   updater.AvailableVersion,
		lastCheck:          updater.LastCheck,
		openWindow:         updater.CheckForUpdates,
	}
	if ver := updater.AvailableVersion(); ver != "" && c.settingsUpdate.phase == updateIdle {
		c.settingsUpdate = updateCheckResult{
			phase:   updateAvailable,
			version: ver,
			message: trUI("发现新版本 ") + ver,
		}
	}
	return updater.OnChange(func() {
		select {
		case <-c.closed:
			return
		default:
			c.PostUI(func() {
				if ver := updater.AvailableVersion(); ver != "" && c.settingsUpdate.phase != updateAvailable {
					c.settingsUpdate = updateCheckResult{
						phase:   updateAvailable,
						version: ver,
						message: trUI("发现新版本 ") + ver,
					}
				}
			})
		}
	})
}

func (c *Controller) openUpdaterWindow() bool {
	if c.updaterHooks != nil && c.updaterHooks.openWindow != nil {
		c.updaterHooks.openWindow()
		return true
	}
	return false
}

// Manual checks are bound to the app, so switching pages doesn't discard
// their result. MyGo owns the feed, version comparison, and update installer.
func (c *Controller) checkForUpdates(check func(context.Context) (*mygo.Update, error)) {
	if c.settingsUpdate.phase == updateChecking {
		return
	}
	c.settingsUpdate = updateCheckResult{phase: updateChecking, message: trUI("正在检查更新…")}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		update, err := check(ctx)
		var result updateCheckResult
		switch {
		case errors.Is(err, mygo.ErrUpdatesDisabled):
			result = updateCheckResult{phase: updateUnavailable, message: trUI("此版本未启用在线更新")}
		case errors.Is(err, context.DeadlineExceeded):
			result = updateCheckResult{phase: updateFailed, message: trUI("连接更新服务超时，请重试")}
		case err != nil:
			result = updateCheckResult{phase: updateFailed, message: trUI("检查失败，请稍后重试")}
		case update != nil:
			result = updateCheckResult{
				phase:   updateAvailable,
				version: update.Version,
				notes:   strings.TrimSpace(update.Notes),
				message: trUI("发现新版本 ") + update.Version,
			}
		default:
			result = updateCheckResult{phase: updateCurrent, message: trUI("已是最新版本")}
		}
		select {
		case <-c.closed:
			return
		default:
			c.PostUI(func() { c.settingsUpdate = result })
		}
	}()
}

func (c *Controller) renderSettingsAbout(u *ui.Context, sp settingsPalette, matches settingsSections) {
	if matches.has(0) {
		c.renderSettingsAboutHero(u, sp)
	}
	if matches.has(1) {
		c.renderSettingsUpdate(u, sp)
	}
	if matches.has(2) {
		renderSettingsSection(u, sp, theme.IconCommand, trUI("快捷键"), func() {
			if settingsButton(u, sp, "custom-keys", trUI("自定义快捷键"), settingsGhost, theme.IconEdit, false, false).Clicked() {
				c.shortcutEdit = shortcutEditor{open: true}
			}
		}, func() {
			for i, shortcut := range settingsShortcuts {
				row := ui.Row(u.Key(i)).FillWidth().Padding(14, 16).Gap(16).AlignItems(ui.Center)
				settingsRowRule(row, sp, i == 0).Children(func() {
					ui.Text(u, trUI(shortcut.label)).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(sp.TextPrimary)
					key := c.shortcut(shortcut.keys)
					if shortcut.keys == "Ctrl+Shift+D / E" && (c.shortcut("Ctrl+Shift+D") != "Ctrl+Shift+D" || c.shortcut("Ctrl+Shift+E") != "Ctrl+Shift+E") {
						key = c.shortcut("Ctrl+Shift+D") + " / " + c.shortcut("Ctrl+Shift+E")
					}
					renderSettingsKbd(u, sp, key, 11.5).TextColor(sp.TextSecondary)
				})
			}
		})
	}
}

func (c *Controller) renderSettingsAboutHero(u *ui.Context, sp settingsPalette) {
	settingsSectionCard(u, sp).Children(func() {
		ui.Row(u).FillWidth().Padding(22, 20).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Box(u).Size(52, 52).Shrink(0).Center().Radius(12).
				Background(sp.SidebarBg).Border(1, sp.BorderDefault).Children(func() {
				ui.Image(u, assets.AppLogo()).Size(38, 38).Fit(ui.Contain).Shrink(0).Role(ui.RoleNone)
			})
			ui.Column(u).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(u).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(u, "MewoSSH").FontSize(20).FontWeight(700).TextColor(sp.TextPrimary).SingleLine()
					if version := mygo.App.Version(); version != "" {
						renderSettingsPill(u, sp, "v"+strings.TrimPrefix(version, "v"), sp.Accent).
							Font(theme.ContextMono(u)).Shrink(0)
					}
				})
				ui.Text(u, trUI("SSH 与 SFTP 远程工作台")).FontSize(12.5).TextColor(sp.TextSecondary)
				link := settingsPressMicro(u, ui.ButtonBase(u.Key("about-pro")).Label("MewoCloud Pro").
					AlignSelf(ui.Start).Height(26).Gap(4).AlignItems(ui.Center).FocusRingColor(sp.Accent))
				link.Children(func() {
					ui.Text(u, "MewoCloud Pro").FontSize(12).FontWeight(600).TextColor(sp.Accent)
					ui.Icon(u, theme.IconChevronR).FontSize(12).TextColor(sp.Accent)
				})
				if link.Clicked() {
					c.OpenProPlanModal()
				}
			})
		})
		compact := compactWorkspace(u)
		var specs ui.Element
		if compact {
			specs = ui.Column(u)
		} else {
			specs = ui.Row(u).AlignItems(ui.Stretch)
		}
		specs.FillWidth().BorderWidth(1, 0, 0, 0).BorderColor(sp.BorderSubtle).Children(func() {
			for i, spec := range [][2]string{
				{trUI("终端引擎"), "libghostty-vt"},
				{trUI("运行时架构"), "Pure Go · CGO=0"},
				{trUI("设计语言"), "Flat Obsidian"},
			} {
				cell := ui.Column(u.Key(i)).Padding(14, 18).Gap(3).MinWidth(0)
				if compact {
					cell.FillWidth().Padding(10, 16)
					settingsRowRule(cell, sp, i == 0)
				} else {
					cell.Grow(1).Basis(0)
					if i != 0 {
						cell.BorderWidth(0, 0, 0, 1).BorderColor(sp.BorderSubtle)
					}
				}
				cell.Children(func() {
					ui.Text(u, spec[0]).FontSize(11).TextColor(sp.TextMuted)
					ui.Text(u, spec[1]).Font(settingsMono(u)).FontSize(12.5).FontWeight(500).TextColor(sp.TextPrimary)
				})
			}
		})
	})
}

var settingsShortcuts = [...]struct{ label, keys string }{
	{"全局搜索", "Ctrl+K"},
	{"搜索远端文件", "Ctrl+Shift+F"},
	{"新建主机", "Ctrl+N"},
	{"本机终端", "Ctrl+T"},
	{"命令片段与收藏", "Ctrl+J"},
	{"左右双会话分屏", "Ctrl+Shift+L"},
	{"水平 / 垂直分屏", "Ctrl+Shift+D / E"},
	{"弹出独立窗口", "Ctrl+Shift+N"},
	{"专注模式", "Ctrl+Shift+Z"},
}

func (c *Controller) effectiveReleaseNotes() (badge, body string, isIncoming bool) {
	if c.settingsUpdate.phase == updateAvailable {
		ver := strings.TrimPrefix(c.settingsUpdate.version, "v")
		if ver != "" {
			badge = "v" + ver
		}
		body = strings.TrimSpace(c.settingsUpdate.notes)
		if body == "" {
			body = trUI("本次更新暂未附带更新说明。")
		}
		return badge, body, true
	}
	ver := strings.TrimPrefix(mygo.App.Version(), "v")
	if ver != "" {
		badge = "v" + ver
	}
	body = mewossh.ReleaseNotesFor(ver)
	if body == "" {
		body = trUI("暂未预留当前版本更新说明，后续发布新版本时将在此展示更新内容。")
	}
	return badge, body, false
}

func (c *Controller) renderSettingsUpdate(u *ui.Context, sp settingsPalette) {
	renderSettingsSection(u, sp, theme.IconDownload, trUI("软件更新"), nil, func() {
		update := c.settingsUpdate
		var status func()
		if update.message != "" {
			ink := sp.TextMuted
			switch update.phase {
			case updateCurrent, updateAvailable:
				ink = sp.Success
			case updateFailed:
				ink = sp.Danger
			}
			status = func() { renderSettingsPill(u, sp, update.message, ink) }
		}
		desc := ""
		if c.updaterHooks != nil && c.updaterHooks.lastCheck != nil {
			if last := c.updaterHooks.lastCheck(); !last.IsZero() {
				desc = trUI("上次检查：") + last.Local().Format("01-02 15:04")
			}
		}
		renderSettingsRow(u, sp, trUI("版本状态"), desc, status, true, func() {
			if update.phase == updateAvailable {
				if settingsButton(u, sp, "pref-open-upd", trUI("查看更新"), settingsPrimary, nil, false, false).Clicked() {
					if !c.openUpdaterWindow() {
						updater.CheckForUpdates()
					}
				}
			} else if settingsButton(u, sp, "pref-chk-upd", trUI("检查更新"), settingsNeutral, nil, update.phase == updateChecking, false).Clicked() {
				c.checkForUpdates(mygo.Updater.Check)
			}
		})

		if h := c.updaterHooks; h != nil && h.automaticChecks != nil && h.setAutomaticChecks != nil {
			autoCheck := h.automaticChecks()
			if renderSettingsSwitchRow(u, sp, "pref-upd-auto-check", trUI("自动检查更新"), trUI("在后台定期检查并提醒新版本"),
				nil, autoCheck, false, false).Clicked() {
				h.setAutomaticChecks(!autoCheck)
			}
			if h.automaticDownloads != nil && h.setAutoDownloads != nil {
				autoInstall := h.automaticDownloads()
				if renderSettingsSwitchRow(u, sp, "pref-upd-auto-install", trUI("自动下载并安装更新"), trUI("发现新版本后在后台完成安装，下次启动生效"),
					nil, autoInstall, false, false).Clicked() {
					h.setAutoDownloads(!autoInstall)
				}
			}
		}

		// Reserved release-notes slot: always visible inside Software Updates,
		// automatically expanded when a new update arrives, or expandable on demand.
		notesOpen := ui.Local(u.Root(), "settings-update-notes-open", func() bool { return false })
		badge, notesBody, isIncoming := c.effectiveReleaseNotes()
		expanded := isIncoming || *notesOpen
		var badgeFn func()
		if badge != "" {
			ink := sp.TextSecondary
			if isIncoming {
				ink = sp.Success
			}
			badgeFn = func() { renderSettingsPill(u, sp, badge, ink).Font(settingsMono(u)) }
		}
		notesTitle := trUI("更新内容")
		toggleText := trUI("查看说明")
		if expanded {
			toggleText = trUI("收起说明")
		}
		renderSettingsRow(u, sp, notesTitle, trUI("展示当前版本及后续新版本的发布说明"), badgeFn, false, func() {
			if !isIncoming {
				if settingsButton(u, sp, "pref-upd-notes-toggle", toggleText, settingsGhost, nil, false, false).Clicked() {
					*notesOpen = !*notesOpen
				}
			}
		})
		renderSettingsReveal(u, "pref-upd-notes-panel", expanded, func() {
			ui.Column(u).FillWidth().Padding(0, 16, 14, 16).Children(func() {
				ui.Column(u).FillWidth().Padding(12, 14).Radius(8).
					Background(sp.SidebarBg).Border(1, sp.BorderSubtle).Children(func() {
					ui.Text(u, notesBody).FillWidth().MinWidth(0).FontSize(12).LineHeight(1.6).TextColor(sp.TextSecondary)
				})
			})
		})
	})
}
