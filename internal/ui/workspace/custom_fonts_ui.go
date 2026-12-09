package workspace

import (
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (c *Controller) uiFontFamily() string {
	return c.resolvedCustomFonts.UIFamily(c.Prefs.Font)
}

func (c *Controller) codeFontFamily() string {
	return c.resolvedCustomFonts.CodeFamily(c.Prefs.Font)
}

func customUIFontChoice(slot theme.FontSlot) theme.FontChoice {
	switch slot {
	case theme.FontSlotSans:
		return theme.FontCustomSans
	case theme.FontSlotSerif:
		return theme.FontCustomSerif
	default:
		return ""
	}
}

func (c *Controller) setCustomFontAlias(slot theme.FontSlot, alias string) {
	switch slot {
	case theme.FontSlotSans:
		c.resolvedCustomFonts.SansAlias = alias
	case theme.FontSlotSerif:
		c.resolvedCustomFonts.SerifAlias = alias
	case theme.FontSlotMono:
		c.resolvedCustomFonts.MonoAlias = alias
	}
	delete(c.resolvedCustomFonts.Errors, slot)
}

func (c *Controller) beginCustomFontJob(slot theme.FontSlot) bool {
	if c.CustomFonts == nil || slot.Label() == "" || c.customFontBusy[slot] {
		return false
	}
	select {
	case <-c.closed:
		return false
	default:
	}
	if c.customFontBusy == nil {
		c.customFontBusy = make(map[theme.FontSlot]bool)
	}
	c.customFontBusy[slot] = true
	return true
}

func (c *Controller) finishCustomFontJob(slot theme.FontSlot, apply func()) {
	c.PostUI(func() {
		select {
		case <-c.closed:
			return
		default:
		}
		delete(c.customFontBusy, slot)
		apply()
	})
}

// PickCustomFont opens the native single-file dialog for the selected slot.
func (c *Controller) PickCustomFont(slot theme.FontSlot) {
	win := c.Win
	if win == nil || win.IsDestroyed() || !c.beginCustomFontJob(slot) {
		return
	}
	go func() {
		// MyGo v0.11.1 exposes the native OpenFile dialog as Dialog.Open.
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: "导入" + slot.Label(),
			Filters: []mygo.FileFilter{{Name: "字体文件", Extensions: []string{"ttf", "otf"}}},
		})
		c.finishCustomFontJob(slot, func() {
			if err != nil {
				c.PushToast(ToastError, "打开字体选择器失败")
			} else if len(paths) != 0 {
				c.ImportCustomFontAsync(slot, paths[0])
			}
		})
	}()
}

// ImportCustomFontAsync copies and registers the font off the UI thread.
func (c *Controller) ImportCustomFontAsync(slot theme.FontSlot, srcPath string) {
	if srcPath == "" || !c.beginCustomFontJob(slot) {
		return
	}
	manager, label := c.CustomFonts, slot.Label()
	toast := c.PushToast(ToastLoading, "正在导入"+label+"…")
	go func() {
		storedPath, alias, err := manager.ImportSlot(slot, srcPath)
		c.finishCustomFontJob(slot, func() {
			if err != nil {
				c.FinishToast(toast, ToastError, "导入"+label+"失败："+customFontErrorSummary(err.Error()))
				return
			}
			c.Prefs.CustomFonts = c.Prefs.CustomFonts.WithPath(slot, storedPath)
			c.setCustomFontAlias(slot, alias)
			if choice := customUIFontChoice(slot); choice != "" {
				c.Prefs.Font = choice
			}
			c.ApplyTerminalPreferences()
			c.FinishToast(toast, ToastSuccess, "已导入"+label)
		})
	}()
}

func customFontErrorSummary(message string) string {
	// Keep the manager's Chinese action message, omitting OS diagnostics.
	summary, _, _ := strings.Cut(message, "：")
	return summary
}

// ClearCustomFont removes the slot assignment, leaving shared managed copies intact.
func (c *Controller) ClearCustomFont(slot theme.FontSlot) {
	if slot.Label() == "" || c.customFontBusy[slot] {
		return
	}
	c.Prefs.CustomFonts = c.Prefs.CustomFonts.WithPath(slot, "")
	c.setCustomFontAlias(slot, "")
	if choice := customUIFontChoice(slot); choice != "" && c.Prefs.Font == choice {
		c.Prefs.Font = theme.FontHarmony
	}
	c.ApplyTerminalPreferences()
}

func (c *Controller) SetUseCustomMonoInTerminal(enabled bool) {
	if c.Prefs.CustomFonts.UseMonoInTerm != enabled {
		c.Prefs.CustomFonts.UseMonoInTerm = enabled
		c.ApplyTerminalPreferences()
	}
}

func (c *Controller) renderUIFontChoice(u *ui.Context, sp settingsPalette) {
	fonts := []theme.FontChoice{theme.FontHarmony, theme.FontSystem, theme.FontCode}
	labels := []string{theme.PrimaryFont, "系统", "代码等宽"}
	for _, slot := range [...]theme.FontSlot{theme.FontSlotSans, theme.FontSlotSerif} {
		if c.Prefs.CustomFonts.HasSlot(slot) {
			fonts = append(fonts, customUIFontChoice(slot))
			labels = append(labels, slot.Label())
		}
	}
	renderSettingsRow(u, sp, "界面与编辑器字体", "全局界面与内置文件编辑器的默认字体", nil, true, func() {
		seg := renderSettingsFlatSegmented(u, sp, "pref-ui-font", labels, max(0, slices.Index(fonts, c.Prefs.Font)), false, func(i int) {
			if c.Prefs.Font != fonts[i] {
				c.Prefs.Font = fonts[i]
				c.ApplyTerminalPreferences()
			}
		})
		if len(fonts) > 3 && !compactWorkspace(u) {
			seg.MaxWidth(410)
		}
	})
}

func (c *Controller) renderCustomFontSettings(u *ui.Context, sp settingsPalette, autoExpand bool) {
	panel := ui.Column(u.Key("pref-custom-fonts")).FillWidth().MinWidth(0).
		BorderWidth(1, 0, 0, 0).BorderColor(sp.BorderSubtle)
	type disclosure struct{ open, force bool }
	force := autoExpand || len(c.resolvedCustomFonts.Errors) > 0
	state := ui.Local(panel, "disclosure", func() disclosure { return disclosure{} })
	if force && !state.force {
		state.open = true
	}
	state.force = force
	slots := [...]theme.FontSlot{theme.FontSlotSans, theme.FontSlotSerif, theme.FontSlotMono}
	count := 0
	for _, slot := range slots {
		if c.Prefs.CustomFonts.HasSlot(slot) && c.resolvedCustomFonts.Errors[slot] == "" {
			count++
		}
	}
	summary, ink := "未导入", sp.TextMuted
	if count > 0 {
		summary, ink = fmt.Sprintf("已导入 %d 项", count), sp.Accent
	}
	panel.Children(func() {
		const title = "本机自定义字体"
		trigger := settingsPressMicro(ui.ButtonBase(u.Key("pref-custom-fonts-toggle")).FillWidth().Padding(13, 16).
			Label(title).Gap(9).AlignItems(ui.Center).FocusRingColor(sp.Accent))
		if trigger.Hovered() || trigger.Pressed() {
			trigger.Background(sp.ElevatedBg)
		}
		if trigger.Clicked() {
			state.open = !state.open
		}
		trigger.Expanded(state.open).Children(func() {
			renderSettingsRowInfo(u, sp, title, "导入 .ttf / .otf 字体文件，缺失中文字形自动回退至 HarmonyOS Sans", nil)
			renderSettingsPill(u, sp, summary, ink).Shrink(0)
			renderSettingsChevron(u, trigger, state.open, sp.TextMuted, 15)
		})
		renderSettingsReveal(u, "pref-custom-fonts-body", state.open, func() {
			for i, slot := range slots {
				c.renderCustomFontSlot(u, sp, slot, i == 0)
			}
			if c.resolvedCustomFonts.MonoAlias != "" {
				on := c.Prefs.CustomFonts.UseMonoInTerm
				if renderSettingsSwitchRow(u, sp, "pref-custom-mono-terminal", "终端同步使用自定义等宽", "",
					nil, on, false, false).Clicked() {
					c.SetUseCustomMonoInTerminal(!on)
				}
			}
		}).Background(sp.SidebarBg).BorderWidth(1, 0, 0, 0).BorderColor(sp.BorderSubtle)
	})
}

func (c *Controller) renderCustomFontSlot(u *ui.Context, sp settingsPalette, slot theme.FontSlot, first bool) {
	key, label := "pref-custom-font-"+string(slot), slot.Label()
	configured, busy := c.Prefs.CustomFonts.HasSlot(slot), c.customFontBusy[slot]
	problem := c.resolvedCustomFonts.Errors[slot]
	status, ink := "未导入", sp.TextMuted
	switch {
	case problem != "":
		status, ink = "加载失败", sp.Danger
	case configured:
		status, ink = "已导入", sp.Accent
	}
	row := ui.Row(u.Key(key)).FillWidth().MinWidth(0).Padding(10, 16).Gap(12).AlignItems(ui.Center)
	settingsRowRule(row, sp, first).Children(func() {
		renderSettingsRowInfo(u, sp, label, "", func() {
			badge := renderSettingsPill(u, sp, status, ink)
			if problem != "" {
				badge.Tooltip(customFontErrorSummary(problem))
			}
		})
		ui.Row(u).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if settingsButton(u, sp, key+"-import", "导入", settingsGhost, nil, busy, false).
				Height(28).Label("导入" + label).Clicked() {
				c.PickCustomFont(slot)
			}
			if configured && settingsButton(u, sp, key+"-clear", "清除", settingsGhost, nil, false, busy).
				Height(28).Label("清除"+label).Clicked() {
				c.ClearCustomFont(slot)
			}
		})
	})
}
