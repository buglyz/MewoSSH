package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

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
	message string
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
			result = updateCheckResult{phase: updateAvailable, message: trUI("发现新版本 ") + update.Version}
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
		renderSettingsAboutHero(u, sp)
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

func renderSettingsAboutHero(u *ui.Context, sp settingsPalette) {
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
		renderSettingsRow(u, sp, trUI("版本状态"), "", status, true, func() {
			if update.phase == updateAvailable {
				if settingsButton(u, sp, "pref-open-upd", trUI("查看更新"), settingsPrimary, nil, false, false).Clicked() {
					updater.CheckForUpdates()
				}
			} else if settingsButton(u, sp, "pref-chk-upd", trUI("检查更新"), settingsNeutral, nil, update.phase == updateChecking, false).Clicked() {
				c.checkForUpdates(mygo.Updater.Check)
			}
		})
	})
}
