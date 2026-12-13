package workspace

import (
	"cmp"
	"fmt"
	"strconv"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// Settings surfaces stay opaque even when the workbench uses a native
// material or wallpaper. Only the accent follows the workspace palette.
type settingsPalette struct {
	Dark bool

	ModalBg, SidebarBg, CardBg, ElevatedBg, HoverBg ui.Color
	BorderSubtle, BorderDefault, BorderStrong       ui.Color
	TextPrimary, TextSecondary, TextMuted           ui.Color
	Accent, AccentSoft, AccentBorder, AccentOn      ui.Color
	Success, Warning, Danger                        ui.Color
}

func flatSettingsPalette(p theme.Palette) settingsPalette {
	sp := settingsPalette{
		Dark: p.Dark, Accent: p.Accent,
		AccentOn: ui.Hex("#0F172A"),
	}
	// Custom colors range from very dark to very light; keep primary
	// actions legible in either appearance.
	if 299*int(p.Accent.R)+587*int(p.Accent.G)+114*int(p.Accent.B) < 140000 {
		sp.AccentOn = ui.Hex("#FFFFFF")
	}
	if p.Dark {
		sp.ModalBg, sp.SidebarBg, sp.CardBg = ui.Hex("#12151A"), ui.Hex("#101317"), ui.Hex("#1A1E24")
		sp.ElevatedBg, sp.HoverBg = ui.Hex("#222830"), ui.Hex("#242B37")
		line := ui.Hex("#FFFFFF")
		sp.BorderSubtle, sp.BorderDefault, sp.BorderStrong = line.Alpha(0.075), line.Alpha(0.10), line.Alpha(0.18)
		sp.TextPrimary, sp.TextSecondary, sp.TextMuted = ui.Hex("#EAECEF"), ui.Hex("#B2BAC6"), ui.Hex("#909BAB")
		sp.AccentSoft, sp.AccentBorder = p.Accent.Alpha(0.12), p.Accent.Alpha(0.32)
		sp.Success, sp.Warning, sp.Danger = ui.Hex("#46D39B"), ui.Hex("#F59E0B"), ui.Hex("#EF4444")
	} else {
		sp.ModalBg, sp.SidebarBg, sp.CardBg = ui.Hex("#F5F7FA"), ui.Hex("#EDF1F5"), ui.Hex("#FFFFFF")
		sp.ElevatedBg, sp.HoverBg = ui.Hex("#E9EDF3"), ui.Hex("#E1E6EE")
		line := ui.Hex("#0F172A")
		sp.BorderSubtle, sp.BorderDefault, sp.BorderStrong = line.Alpha(0.07), line.Alpha(0.12), line.Alpha(0.20)
		sp.TextPrimary, sp.TextSecondary, sp.TextMuted = line, ui.Hex("#475569"), ui.Hex("#586779")
		sp.AccentSoft, sp.AccentBorder = p.Accent.Alpha(0.10), p.Accent.Alpha(0.28)
		sp.Success, sp.Warning, sp.Danger = ui.Hex("#16A34A"), ui.Hex("#D97706"), ui.Hex("#DC2626")
	}
	return sp
}

type settingsSlide struct {
	index int
	dir   float32
}

func (s *settingsSlide) toward(index int) float32 {
	// MyGo can rebuild after processing a click before it lays out the frame.
	// Keep the new direction through every pass of that frame.
	if index != s.index {
		s.dir = float32(cmp.Compare(index, s.index))
		s.index = index
	}
	return s.dir
}

func renderSettingsSection(u *ui.Context, sp settingsPalette, icon *ui.SVG, title string, rightHeader, body func()) {
	ui.Column(u).FillWidth().MinWidth(0).Gap(11).Children(func() {
		ui.Row(u).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			ui.Icon(u, icon).Size(17, 17).FontSize(17).TextColor(sp.Accent).Shrink(0)
			ui.Text(u, title).Grow(1).MinWidth(0).FontSize(15).FontWeight(600).TextColor(sp.TextPrimary).Role(ui.RoleHeading)
			if rightHeader != nil {
				rightHeader()
			}
		})
		settingsSectionCard(u, sp).Children(body)
	})
}

func settingsSectionCard(u *ui.Context, sp settingsPalette) ui.Element {
	return ui.Column(u).FillWidth().MinWidth(0).Radius(10).Background(sp.CardBg).Border(1, sp.BorderDefault).
		Clip().Transition(theme.TransSurface())
}

func settingsRowRule(row ui.Element, sp settingsPalette, first bool) ui.Element {
	if !first {
		row.BorderWidth(1, 0, 0, 0).BorderColor(sp.BorderSubtle)
	}
	return row.Transition(theme.TransSettingsControl())
}

func renderSettingsRow(u *ui.Context, sp settingsPalette, title, desc string, badge func(), first bool, rightControl func()) {
	build := func() {
		renderSettingsRowInfo(u, sp, title, desc, badge)
		if rightControl != nil {
			rightControl()
		}
	}
	if compactWorkspace(u) && rightControl != nil {
		settingsRowRule(ui.Column(u).FillWidth().Padding(14, 16).Gap(10).AlignItems(ui.Start), sp, first).Children(build)
		return
	}
	settingsRowRule(ui.Row(u).FillWidth().Padding(14, 16).Gap(16).AlignItems(ui.Center), sp, first).Children(build)
}

func renderSettingsStackedRow(u *ui.Context, sp settingsPalette, title, desc string, first bool, body func()) {
	settingsRowRule(ui.Column(u).FillWidth().Padding(14, 16).Gap(12), sp, first).Children(func() {
		if title != "" || desc != "" {
			renderSettingsRowInfo(u, sp, title, desc, nil)
		}
		body()
	})
}

func renderSettingsRowInfo(u *ui.Context, sp settingsPalette, title, desc string, badge func()) {
	ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
		if title != "" {
			if badge == nil {
				ui.Text(u, title).FontSize(13.5).FontWeight(500).TextColor(sp.TextPrimary)
			} else {
				ui.Row(u).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(u, title).FontSize(13.5).FontWeight(500).TextColor(sp.TextPrimary).MinWidth(0)
					badge()
				})
			}
		}
		if desc != "" {
			ui.Text(u, desc).FontSize(12).LineHeight(1.38).TextColor(sp.TextSecondary)
		}
	})
}

func renderSettingsFlatSwitch(u *ui.Context, sp settingsPalette, key, label string, on, danger, disabled bool) ui.Element {
	b := ui.ButtonBase(u.Key(key)).Size(36, 20).Shrink(0).Label(label).Role(ui.RoleSwitch).Checked(on).
		Disabled(disabled).Radius(10).FocusRingColor(sp.Accent)
	return renderSettingsSwitchTrack(u, sp, b, on, danger, !disabled && b.Hovered(), !disabled && b.Pressed())
}

// The label and the track share one focus stop and one click target.
func renderSettingsSwitchRow(u *ui.Context, sp settingsPalette, key, title, desc string, badge func(), on, first, disabled bool) ui.Element {
	row := ui.ButtonBase(u.Key(key)).FillWidth().Padding(14, 16).Gap(16).AlignItems(ui.Center).Justify(ui.Start).
		Label(title).Role(ui.RoleSwitch).Checked(on).Disabled(disabled).FocusRingColor(sp.Accent)
	row.MinHeight(54)
	if w, _ := u.Size(); w < 340 {
		row.Padding(12, 10).Gap(8)
	} else if compactWorkspace(u) {
		row.Padding(12, 14).Gap(10)
	}
	hovered, pressed := !disabled && row.Hovered(), !disabled && row.Pressed()
	if pressed {
		row.Background(sp.HoverBg)
	} else if hovered {
		row.Background(sp.ElevatedBg)
	}
	settingsRowRule(row, sp, first)
	applyCardPressMicro(u, row, pressed, sp.Accent)
	row.Children(func() {
		renderSettingsRowInfo(u, sp, title, desc, badge)
		renderSettingsSwitchTrack(u, sp, ui.Row(u.Key("switch-track")), on, false, hovered, pressed)
	})
	return row
}

func renderSettingsSwitchTrack(u *ui.Context, sp settingsPalette, track ui.Element, on, danger, hovered, pressed bool) ui.Element {
	bg, rim, ink := sp.ElevatedBg, sp.BorderStrong, sp.TextMuted
	if hovered {
		bg, ink = sp.HoverBg, sp.TextSecondary
	}
	targetX := float32(0)
	if on {
		targetX = 16 // 36 - two 3px insets (including rim) - 14px knob.
		bg, rim, ink = sp.Accent, sp.Accent, ui.Hex("#FFFFFF")
		if danger {
			bg, rim = sp.Danger, sp.Danger
		}
		if hovered {
			bg = bg.Mix(sp.CardBg, 0.08)
		}
	}
	knobX := track.Spring("switch-knob-x", targetX, theme.AnimSettingsControl.Spring)
	targetPress := float32(0)
	if pressed {
		targetPress = 1
		rim = sp.Accent
	}
	press := track.AnimateTo("switch-knob-press", targetPress, theme.AnimSettingsControl)
	if u.Preferences().ReduceMotion {
		knobX, press = targetX, 0
	}
	track.Size(36, 20).Shrink(0).Radius(10).Padding(2.5).AlignItems(ui.Center).
		Background(bg).Border(0.5, rim).Justify(ui.Start).Transition(theme.TransSettingsControl()).Children(func() {
		knob := ui.Box(u.Key("knob")).Size(14, 14).Shrink(0).Radius(7).Background(ink).
			Transition(theme.TransSettingsControl())
		if press != 0 {
			knob.Scale(1+0.24*press, 1-0.09*press)
			knobX += (1 - knobX/8) * press * 1.6
		}
		if knobX != 0 {
			knob.Translate(knobX, 0)
		}
	})
	return track
}

type settingsSegPillMatch struct{ prefix string }

// Match moves the selection under the labels without lifting it out of the track.
func renderSettingsSelectionPill(u *ui.Context, match any, radius float32, bg, line ui.Color) {
	// An absolute child otherwise paints above the button's flowing label.
	pill := ui.Box(u.Key("pill")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(-1).Radius(radius).
		Background(bg).Border(0.5, line)
	if !u.Preferences().ReduceMotion {
		pill.Transition(ui.ElementTransition{Match: match, Animation: &theme.AnimSettingsControl})
	}
}

func renderSettingsFlatSegmented(u *ui.Context, sp settingsPalette, keyPrefix string, labels []string,
	activeIdx int, fullWidth bool, onSelect func(int),
) ui.Element {
	pad := float32(10)
	if width, _ := u.Size(); width < 366 {
		pad = 5
	}
	group := ui.Column(u.Key(keyPrefix)).Padding(3).Gap(2).Radius(8).
		Background(sp.SidebarBg).Border(1, sp.BorderSubtle).MaxWidthPercent(100).Clip().Transition(theme.TransSettingsControl())
	if fullWidth {
		group.FillWidth().MinWidth(0)
	}
	group.Children(func() {
		draw := func(i int) {
			active := i == activeIdx
			b := settingsPressMicro(u, ui.ButtonBase(u.Key(strconv.Itoa(i))).Label(labels[i]).AccessSelected(active).Height(28).
				Padding(0, pad).Radius(5).Center().FocusRingColor(sp.Accent).Disabled(onSelect == nil))
			if fullWidth {
				b.FillWidth().MinWidth(0).Padding(0, 3)
			}
			bg, ink, weight := ui.Transparent, sp.TextSecondary, 500
			hover := b.Hovered() || b.Pressed()
			if active {
				ink, weight = sp.TextPrimary, 600
			} else if hover {
				bg, ink = sp.HoverBg, sp.TextPrimary
			}
			rim := ui.Transparent
			if b.Pressed() {
				bg, rim = sp.AccentSoft, sp.AccentBorder
			}
			b.Background(bg).Border(0.5, rim).Children(func() {
				if active {
					line := sp.BorderDefault
					if hover {
						line = sp.BorderStrong
					}
					renderSettingsSelectionPill(u, settingsSegPillMatch{keyPrefix}, 5, sp.CardBg, line)
				}
				ui.Text(u, labels[i]).FontSize(12.5).FontWeight(weight).TextColor(ink).SingleLine().
					Transition(theme.TransSettingsControl())
			})
			if onSelect != nil && b.Clicked() {
				onSelect(i)
			}
		}
		if fullWidth {
			columns := len(labels)
			if compactWorkspace(u) && columns > 3 {
				columns = (columns + 1) / 2
			}
			renderSettingsGrid(u, len(labels), columns, 2, draw)
			return
		}
		ui.Row(u).Wrap().Gap(2).Children(func() {
			for i := range labels {
				draw(i)
			}
		})
	})
	return group
}

func renderSettingsGrid(u *ui.Context, count, columns int, gap float32, draw func(int)) {
	ui.Column(u).FillWidth().MinWidth(0).Gap(gap).Children(func() {
		for start := 0; start < count; start += columns {
			ui.Row(u.Key(start)).FillWidth().Gap(gap).AlignItems(ui.Stretch).Children(func() {
				for i := start; i < start+columns; i++ {
					ui.Column(u.Key(i)).Grow(1).Basis(0).MinWidth(0).Children(func() {
						if i < count {
							draw(i)
						}
					})
				}
			})
		}
	})
}

func settingsVisualChoice(u *ui.Context, sp settingsPalette, key, label string, selected bool) ui.Element {
	b := settingsPressMicro(u, ui.ButtonBase(u.Key(key)).Label(label).AccessSelected(selected).Radius(9).
		FocusRingColor(sp.Accent).MinWidth(0))
	bg, line := sp.SidebarBg, sp.BorderDefault
	switch {
	case selected:
		bg, line = sp.AccentSoft, sp.Accent
		if b.Hovered() || b.Pressed() {
			bg = bg.Mix(sp.HoverBg, 0.20)
		}
	case b.Hovered() || b.Pressed():
		bg, line = sp.HoverBg, sp.BorderStrong
	}
	return b.Background(bg).Border(1, line)
}

func settingsPressMicro(u *ui.Context, b ui.Element) ui.Element {
	return applyPressMicro(u, b).Transition(theme.TransSettingsControl())
}

func settingsSelectionMark(scale float32) ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &theme.AnimSettingsControl,
		ExitDuration: theme.DurInstant,
		Enter:        &ui.Motion{Scale: scale, Opacity: 0},
		Exit:         &ui.Motion{Scale: scale, Opacity: 0},
	}
}

// The slot animates its layout height; the body paints inside it, including
// the inert exit snapshot. A transition on the body alone would move the
// following rows immediately and draw the snapshot under their text.
func renderSettingsReveal(u *ui.Context, key string, open bool, build func()) ui.Element {
	slot := ui.Column(u.Key(key)).FillWidth().MinWidth(0).Shrink(0)
	measured := ui.Local(slot, "reveal-height", func() float32 { return 0 })
	motion := theme.TransSettingsReveal()
	target := float32(0)
	curve := ui.Animation{Duration: motion.ExitDuration, Ease: motion.ExitEase}
	if open {
		target = 1
		curve = ui.Animation{Duration: motion.Duration, Ease: motion.Ease}
	}
	progress := slot.AnimateTo("reveal", target, curve)
	var body ui.Element
	if open {
		slot.Children(func() {
			body = ui.Column(u.Key("reveal-body")).FillWidth().MinWidth(0).Shrink(0)
			if h := body.LayoutBounds().H; h > 0 {
				*measured = h
			}
			if !u.Preferences().ReduceMotion {
				motion.Height, motion.Enter.Collapse, motion.Exit.Collapse = false, false, false
				body.Transition(motion)
			}
			body.Children(build)
		})
	}
	if progress < 1 {
		slot.Height(*measured * progress).ClipY()
	}
	return body
}

type settingsButtonKind uint8

const (
	settingsNeutral settingsButtonKind = iota
	settingsGhost
	settingsPrimary
	settingsDanger
)

func settingsButton(u *ui.Context, sp settingsPalette, key, text string, kind settingsButtonKind, icon *ui.SVG, busy, disabled bool) ui.Element {
	b := settingsPressMicro(u, ui.ButtonBase(u.Key(key)).Label(text).Height(32).Padding(0, 11).Gap(6).Radius(7).
		Shrink(0).Center().Disabled(disabled || busy).FocusRingColor(sp.Accent))
	bg, line, ink, weight := sp.ElevatedBg, sp.BorderDefault, sp.TextPrimary, 500
	switch kind {
	case settingsGhost:
		bg, ink = ui.Transparent, sp.TextSecondary
	case settingsPrimary:
		bg, line, ink, weight = sp.Accent, sp.Accent, sp.AccentOn, 600
	case settingsDanger:
		bg, line, ink = sp.Danger.Alpha(0.10), sp.Danger.Alpha(0.38), sp.Danger
	}
	if !disabled && !busy && (b.Hovered() || b.Pressed()) {
		switch kind {
		case settingsPrimary:
			bg = sp.Accent.Mix(sp.AccentOn, 0.10)
		case settingsDanger:
			bg = sp.Danger.Alpha(0.18)
		default:
			bg, line, ink = sp.HoverBg, sp.BorderStrong, sp.TextPrimary
		}
	}
	if b.Pressed() && !disabled && !busy {
		bg, line = bg.Mix(ink, 0.10), ink.Alpha(0.46)
	}
	b.Background(bg).Border(0.5, line).Children(func() {
		if busy {
			ui.Spinner(u).FontSize(12).TextColor(ink)
		} else if icon != nil {
			ui.Icon(u, icon).FontSize(13).TextColor(ink)
		}
		ui.Text(u, text).FontSize(12.5).FontWeight(weight).TextColor(ink).SingleLine()
	})
	return b
}

func settingsIconButton(u *ui.Context, sp settingsPalette, key, label string, icon *ui.SVG, size float32) ui.Element {
	b := settingsPressMicro(u, ui.ButtonBase(u.Key(key)).Size(size, size).Shrink(0).Label(label).Tooltip(label).Radius(7).
		FocusRingColor(sp.Accent).Center())
	ink, line, bg := sp.TextSecondary, ui.Transparent, ui.Transparent
	if b.Hovered() || b.Pressed() {
		ink, line, bg = sp.TextPrimary, sp.BorderSubtle, sp.ElevatedBg
	}
	b.Background(bg).Border(1, line).Children(func() {
		ui.Icon(u, icon).FontSize(min(15, size-4)).TextColor(ink)
	})
	return b
}

func renderSettingsChevron(u *ui.Context, trigger ui.Element, open bool, ink ui.Color, size float32) {
	target := float32(0)
	if open {
		target = 90
	}
	rot := trigger.AnimateTo("chev-rot", target, theme.AnimMicro)
	ui.Icon(u, theme.IconChevronR).FontSize(size).TextColor(ink).Shrink(0).Rotate(rot)
}

func settingsDisclosureButton(u *ui.Context, sp settingsPalette, key, label string, expanded, disabled bool) ui.Element {
	b := settingsButton(u, sp, key, label, settingsGhost, nil, false, disabled).Expanded(expanded)
	return b.Children(func() { renderSettingsChevron(u, b, expanded, sp.TextMuted, 13) })
}

func renderSettingsPill(u *ui.Context, sp settingsPalette, label string, ink ui.Color) ui.Element {
	bg, line := sp.SidebarBg, sp.BorderSubtle
	if ink != sp.TextMuted {
		bg, line = ink.Alpha(0.10), ink.Alpha(0.28)
		if ink == sp.Accent {
			bg, line = sp.AccentSoft, sp.AccentBorder
		}
	}
	return ui.Text(u, label).FontSize(11).FontWeight(500).TextColor(ink).Padding(2, 7).Radius(4).
		Background(bg).Border(1, line).MinWidth(0).SingleLine().Ellipsis("…").Transition(theme.TransSettingsControl())
}

func settingsMono(u *ui.Context) string {
	return "JetBrains Mono, " + theme.ContextMono(u)
}

func renderSettingsKbd(u *ui.Context, sp settingsPalette, keys string, size float32) ui.Element {
	return ui.Text(u, keys).Font(settingsMono(u)).FontSize(size).TextColor(sp.TextMuted).Padding(1, 5).
		Radius(4).Background(sp.ElevatedBg).Border(1, sp.BorderSubtle).Shrink(0).SingleLine()
}

func paginateRange(total, pageSize int, page *int) (start, end, current, totalPages int) {
	if pageSize <= 0 {
		pageSize = 1
	}
	if total <= 0 {
		*page = 0
		return 0, 0, 0, 0
	}
	totalPages = (total + pageSize - 1) / pageSize
	if *page < 0 {
		*page = 0
	} else if *page >= totalPages {
		*page = totalPages - 1
	}
	current = *page
	start = current * pageSize
	end = min(total, start+pageSize)
	return start, end, current, totalPages
}

func renderSettingsPaginationBar(u *ui.Context, sp settingsPalette, key string, total, page, totalPages int, onPage func(int)) {
	if totalPages <= 1 {
		return
	}
	summary := fmt.Sprintf(trUI("共 %d 条 · 第 %d / %d 页"), total, page+1, totalPages)
	if compactWorkspace(u) {
		summary = fmt.Sprintf(trUI("第 %d / %d 页"), page+1, totalPages)
	}
	bar := ui.Row(u.Key(key)).FillWidth().MinWidth(0).Padding(10, 16).Gap(8).AlignItems(ui.Center)
	settingsRowRule(bar, sp, false).Children(func() {
		ui.Text(u, summary).Grow(1).MinWidth(0).Font(settingsMono(u)).FontSize(11.5).
			TextColor(sp.TextSecondary).SingleLine().Ellipsis("…")
		ui.Row(u).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if settingsButton(u, sp, "prev", trUI("上一页"), settingsGhost, nil, false, page <= 0).Height(28).Clicked() {
				onPage(page - 1)
			}
			if settingsButton(u, sp, "next", trUI("下一页"), settingsGhost, nil, false, page >= totalPages-1).Height(28).Clicked() {
				onPage(page + 1)
			}
		})
	})
}
