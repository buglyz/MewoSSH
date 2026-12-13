package workspace

import (
	"fmt"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

const (
	compactControlSize float32 = 44
	slimTextCaretWidth float32 = 1.2
)

// Width is measured after the user's interface zoom, so magnifying a narrow
// window gets the same single-pane layout as resizing it.
func compactWorkspace(u *ui.Context) bool {
	w, _ := u.Size()
	return w <= 600
}

func controlSize(u *ui.Context, desktop float32) float32 {
	if compactWorkspace(u) {
		return max(desktop, compactControlSize)
	}
	return desktop
}

type ToastKind string

const (
	ToastInfo    ToastKind = "info"
	ToastLoading ToastKind = "loading"
	ToastSuccess ToastKind = "success"
	ToastError   ToastKind = "error"
)

type ToastNotice struct {
	ID   string
	Kind ToastKind
	Text string
}

func applyPressMicro(u *ui.Context, btn ui.Element) ui.Element {
	btn.Transition(theme.TransMicro())
	if btn.Pressed() {
		btn.Opacity(0.89)
	}
	pressScale(u, btn, btn.Pressed(), 0.965)
	return btn
}

func pressScale(u *ui.Context, btn ui.Element, pressed bool, depth float32) {
	if u.Preferences().ReduceMotion {
		return
	}
	target, anim := float32(1), theme.AnimSettingsControl
	if pressed {
		target, anim = depth, theme.AnimPress
	}
	if sc := btn.AnimateTo("press-scale", target, anim); sc != 1 && sc > 0.5 {
		btn.Scale(sc, sc)
	}
}

// Use the actual hit target's state, also for rows with independent child actions.
func applyCardPressMicro(u *ui.Context, card ui.Element, pressed bool, accent ui.Color) {
	pressScale(u, card, pressed, 0.988)
	if pressed {
		card.Border(0.5, accent.Alpha(0.62))
	}
}

func closeButton(c *ui.Context, p theme.Palette, key, label string, size float32) ui.Element {
	hit := controlSize(c, size)
	btn := applyPressMicro(c, ui.ButtonBase(c.Key(key)).Size(hit, hit).Shrink(0).Radius(6).
		Label(label).Tooltip(label).FocusRingColor(p.Accent))
	ink, bg, border := p.TextSecondary, p.SubSheet, p.BorderSubtle
	switch {
	case btn.Pressed():
		ink, bg, border = p.TextPrimary, p.VermilionSoft, p.Vermilion
	case btn.Hovered():
		ink, bg, border = p.TextPrimary, p.Dock, p.BorderStrong
	}
	btn.Background(bg).Border(1, border).Children(func() {
		ui.Icon(c, theme.IconClose).FontSize(min(16, max(13, size*0.57))).TextColor(ink)
	})
	return btn
}

func renderBraunTrayNavRow(c *ui.Context, p theme.Palette, key string, icon *ui.SVG, label, badge string, active bool, onClick func()) {
	row := ui.ButtonBase(c.Key(key)).Label(label).AccessSelected(active).
		Height(controlSize(c, 31)).Padding(0, 8, 0, 0).Radius(8).FillWidth().AlignItems(ui.Center)
	applyCardPressMicro(c, row, row.Pressed(), p.Accent)
	if row.Pressed() {
		row.Background(p.RowSelect)
	} else if active {
		row.Background(p.TrayActive)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		tickCol := ui.Transparent
		if active {
			tickCol = p.Accent
		}
		ui.Box(c).Size(2.5, 14).Radius(2).Background(tickCol).Transition(theme.TransMicro()).MarginRight(5.5)

		col := p.TextSecondary
		if active {
			col = p.TextPrimary
		}
		if icon != nil {
			ui.Icon(c, icon).FontSize(13).TextColor(col).MarginRight(7)
		}
		txt := ui.Text(c, label).FontSize(12.5).TextColor(col).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if active {
			txt.FontWeight(500)
		}
		if badge != "" {
			ui.Text(c, badge).Font(theme.ContextMono(c)).FontSize(10.5).TextColor(p.TextMuted).
				ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
		}
	})
	if row.Clicked() && onClick != nil {
		onClick()
	}
}

func renderSegmentedPills(c *ui.Context, p theme.Palette, keyPrefix string, items []string, activeIdx int, onSelect func(int)) ui.Element {
	group := ui.Row(c.Key(keyPrefix)).Padding(2).Gap(2).Radius(theme.RadiusGroup).Background(p.SubSheet).Border(0.5, p.BorderSubtle).Clip().Transition(theme.TransSurface())
	if compactWorkspace(c) {
		group.Wrap().FillWidth().MinWidth(0)
	}
	group.Children(func() {
		for i, label := range items {
			idx := i
			active := idx == activeIdx
			seg := ui.ButtonBase(c.Key(fmt.Sprintf("%s-%d", keyPrefix, idx))).Label(label).AccessSelected(active).
				MinWidth(controlSize(c, 0)).Height(controlSize(c, 25)).Padding(0, 11).Radius(6).AlignItems(ui.Center)
			applyPressMicro(c, seg)
			if seg.Pressed() {
				seg.Background(p.Accent.Alpha(0.18))
			} else if !active && seg.Hovered() {
				seg.Background(p.Hover)
			}
			seg.Children(func() {
				col := p.TextSecondary
				if active {
					col = p.Accent
					renderSettingsSelectionPill(c, settingsSegPillMatch{keyPrefix}, 6, p.AccentSoft, p.Accent.Alpha(0.24))
				}
				txt := ui.Text(c, label).FontSize(12).TextColor(col).SingleLine()
				if active {
					txt.FontWeight(600)
				}
			})
			if seg.Clicked() {
				onSelect(idx)
			}
		}
	})
	return group
}

func modalScrimColor(dark bool) ui.Color {
	if dark {
		return ui.RGBA(8, 8, 10, 0.64)
	}
	return ui.RGBA(24, 24, 27, 0.32)
}

func renderModalShell(c *ui.Context, p theme.Palette, open *bool, width float32, build func(), labels ...string) {
	renderModalShellWithScrim(c, p, open, width, modalScrimColor(p.Dark), build, labels...)
}

func renderModalShellWithScrim(c *ui.Context, p theme.Palette, open *bool, width float32, scrim ui.Color, build func(), labels ...string) {
	renderModalFrameWithScrim(c, open, scrim, func(panel ui.Element) {
		w, h := c.Size()
		inset := float32(24)
		if compactWorkspace(c) {
			inset = 12
		}
		panel.Width(max(0, min(width, w-inset))).MaxHeight(max(0, h-inset)).Radius(theme.RadiusSurface).Clip().
			Background(p.Island).Border(1, p.BorderStrong).Transition(theme.TransModalPanel())
		if p.Dark {
			panel.Shadow(0, 24, 60, 0, ui.RGBA(0, 0, 0, 0.58))
		} else {
			panel.Shadow(0, 16, 44, 0, ui.RGBA(24, 24, 27, 0.16))
		}
		panel.Children(build)
	}, labels...)
}

func renderModalFrameWithScrim(c *ui.Context, open *bool, scrim ui.Color, build func(ui.Element), labels ...string) {
	// DialogBase owns a full-window, clickable modal backdrop. Keep it as
	// the hit target outside the panel so a press never starts a drag below.
	ui.DialogBase(c, open, func(backdrop ui.Element, panel ui.Element) {
		backdrop.Background(scrim).Transition(theme.TransModalBackdrop())
		if len(labels) > 0 {
			panel.Label(labels[0])
		}
		if panel.Shortcut(0, ui.KeyEscape) {
			*open = false
		}
		build(panel)
	})
}

// The caller supplies its pinned header and footer height in reserved. Keeping
// the body as the only scroll region leaves both actions reachable as height shrinks.
func renderDialogBody(c *ui.Context, key string, reserved float32, build func()) {
	_, h := c.Size()
	ui.Scroll(c.Key(key)).FillWidth().MinHeight(0).
		MaxHeight(max(32, min(740, h-24)-reserved-2)).Children(build)
}

func renderFormInputRow(c *ui.Context, p theme.Palette, key, label, placeholder string, val *string, mono bool) ui.Element {
	var input ui.Element
	ui.Column(c).Gap(5).FillWidth().Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
		box := ui.Row(c).Height(controlSize(c, 36)).Padding(0, 11).Radius(8).
			Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).
			Transition(theme.TransMicro())
		box.Children(func() {
			input = ui.TextInputBase(c.Key(key), val).
				Label(label).Placeholder(placeholder).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).CaretWidth(slimTextCaretWidth)
			if mono {
				input.Font(theme.ContextMono(c)).FontSize(12)
			}
		})
	})
	return input
}

func renderContextMenuItem(c *ui.Context, m ui.MenuParts, p theme.Palette, icon *ui.SVG, label, shortcut string, danger bool, fn func()) {
	item := m.Item().Height(controlSize(c, 30)).Label(label).Padding(0, 10).Gap(8).Radius(6).FillWidth().AlignItems(ui.Center)
	item.Transition(theme.TransMicro())
	if item.Hovered() || item.Focused() {
		if danger {
			item.Background(p.VermilionSoft)
		} else {
			item.Background(p.Hover)
		}
	}
	item.Children(func() {
		col := p.TextPrimary
		icCol := p.TextSecondary
		if danger {
			col = p.Vermilion
			icCol = p.Vermilion
		}
		if icon != nil {
			ui.Icon(c, icon).FontSize(13).TextColor(icCol)
		}
		ui.Text(c, label).FontSize(12).TextColor(col).Grow(1).SingleLine()
		if shortcut != "" {
			ui.Text(c, shortcut).Font(theme.ContextMono(c)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
		}
	})
	if item.Clicked() && fn != nil {
		fn()
	}
}

func renderCheckSquare(c *ui.Context, p theme.Palette, checked bool, accent ui.Color) {
	box := ui.Row(c).Size(14, 14).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Transition(theme.TransMicro())
	if checked {
		box.Background(accent)
		box.Children(func() {
			ui.Icon(c, theme.IconCheck).FontSize(10).TextColor(ui.Hex("#FFFFFF"))
		})
	} else {
		box.Border(1.2, p.BorderStrong)
	}
}

func renderQuietKeyVal(c *ui.Context, p theme.Palette, k, v string) {
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		ui.Text(c, k).FontSize(12).TextColor(p.TextSecondary).Grow(1)
		ui.Text(c, v).Font(theme.ContextMono(c)).FontSize(11).TextColor(p.TextMuted).
			ContentTransition(ui.ContentTransition{Numeric: true})
	})
}

func renderThinTrack(c *ui.Context, track, fill ui.Color, pct float32, h float32) {
	clamped := min(max(pct, 0), 1)
	bar := ui.Row(c).Height(h).FillWidth().Radius(99).Background(track).Transition(theme.TransSurface())
	animPct := bar.AnimateTo("track-pct", clamped*100, theme.AnimNormal)
	bar.Children(func() {
		if animPct > 0.2 {
			ui.Box(c).WidthPercent(min(max(animPct, 0), 100)).FillHeight().Radius(99).Background(fill).Transition(theme.TransSurface())
		}
	})
}

// renderToggleSwitch draws a precision GPU stadium switch with an elevated white thumb,
// subtle inner border sheen, Oklab track blending, and springy tactile press stretch.
func renderToggleSwitch(c *ui.Context, p theme.Palette, on, hovered, pressed bool) {
	renderStyledSwitch(c, p, on, hovered, pressed, 38, 21, 2.0)
}

func renderMicroPillSwitch(c *ui.Context, p theme.Palette, on bool) {
	renderStyledSwitch(c, p, on, false, false, 28, 16, 2.0)
}

func renderStyledSwitch(c *ui.Context, p theme.Palette, on, hovered, pressed bool, w, h, inset float32) {
	targetPos := float32(0)
	if on {
		targetPos = 1
	}
	targetPress := float32(0)
	if pressed {
		targetPress = 1
	}

	sw := ui.Box(c.Key("switch-track")).Size(w, h).Radius(h / 2).Shrink(0)
	pos := sw.AnimateTo("sw-pos", targetPos, theme.AnimSettingsControl)
	pressAmt := sw.AnimateTo("sw-press", targetPress, theme.AnimSettingsControl)
	if c.Preferences().ReduceMotion {
		pos, pressAmt = targetPos, 0
	}

	onCol := p.Accent
	if p.Dark {
		onCol = onCol.Mix(p.Chassis, 0.28)
	}
	if hovered {
		onCol = onCol.Mix(p.Accent, 0.25)
	}
	var offCol, rimOff, rimOn, thumbOff ui.Color
	if p.Dark {
		offCol = ui.Hex("#2A2A33")
		if hovered {
			offCol = ui.Hex("#353540")
		}
		rimOff = ui.RGBA(255, 255, 255, 0.11)
		rimOn = ui.RGBA(255, 255, 255, 0.20)
		thumbOff = ui.Hex("#E4E4EA")
		if hovered {
			thumbOff = ui.Hex("#F4F4F6")
		}
	} else {
		offCol = ui.Hex("#D4D2CA")
		if hovered {
			offCol = ui.Hex("#C5C2B8")
		}
		rimOff = ui.RGBA(24, 24, 27, 0.10)
		rimOn = ui.RGBA(255, 255, 255, 0.22)
		thumbOff = ui.Hex("#FFFFFF")
	}

	clampedPos := min(max(pos, 0), 1)
	trackCol := offCol.Mix(onCol, clampedPos)
	rimCol := rimOff.Mix(rimOn, clampedPos)
	thumbCol := thumbOff.Mix(ui.Hex("#FFFFFF"), clampedPos)

	if pressed {
		rimCol = p.Accent.Alpha(0.65)
	}
	sw.Background(trackCol).Border(0.5, rimCol)
	sw.Draw(func(pt *ui.Painter, r ui.Rect) {
		d := r.H - 2*inset
		stretch := min(max(pressAmt, 0), 1) * (d * 0.24)
		kw := d + stretch
		travel := max(0, r.W-2*inset-kw)
		kx := r.X + inset + clampedPos*travel
		knob := ui.Rect{X: kx, Y: r.Y + inset + stretch*0.16, W: kw, H: d-stretch*0.32}

		pt.Shadow(knob, d/2, 0, 1.2, 3.2, 0, ui.RGBA(0, 0, 0, 0.28))
		pt.Fill(knob, thumbCol, d/2)
	})
}

// renderHelpPopoverBtn tucks secondary help tips into an on-demand animated '?' popover, keeping main views clean.
func renderHelpPopoverBtn(c *ui.Context, p theme.Palette, key string, open *bool, title string, lines []string) {
	btn := ui.ButtonBase(c.Key(key)).Size(26, 26).Radius(7).Justify(ui.Center).AlignItems(ui.Center).Tooltip(trUI("查看说明"))
	applyPressMicro(c, btn)
	if *open || btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Icon(c, theme.IconHelp).FontSize(13.5).TextColor(p.TextMuted)
	})
	if btn.Clicked() {
		*open = !*open
	}

	renderAnchoredPopover(c, key, btn, open, func(panel ui.Element) {
		w, _ := c.Size()
		panel.AttachTo(btn, ui.AnchorBottomRight, ui.AnchorTopRight).MarginTop(6).
			Width(min(310, w-16)).Padding(12, 14).Gap(6).Radius(11).
			Background(p.Dock).Border(1, p.BorderStrong).
			Transition(theme.TransPopover())
		if p.Dark {
			panel.Shadow(0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.42))
		} else {
			panel.Shadow(0, 10, 26, 0, ui.RGBA(24, 24, 27, 0.12))
		}
		panel.Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
			for _, ln := range lines {
				ui.Text(c, "· "+ln).FontSize(11.5).TextColor(p.TextSecondary)
			}
		})
	})
}

// The transparent target dismisses the popover without passing presses
// through to window chrome, split grips or the underlying list.
func renderAnchoredPopover(u *ui.Context, key string, anchor ui.Element, open *bool, build func(ui.Element)) {
	if !*open {
		return
	}
	ui.Overlay(u, func() {
		if ui.Box(u.Key(key + "-backdrop")).Absolute().Top(0).Left(0).Fill().AccessHidden(true).Clicked() {
			*open = false
		}
	})
	ui.PopoverBase(u, anchor, open, build)
}

// renderPullRefreshBar provides both pull-down gesture & loading spinner indicator for scrollable lists.
func renderPullRefreshBar(c *ui.Context, p theme.Palette, key string, refreshing, blocked bool, pullOffset *ui.Point, onRefresh func()) {
	dragZone := ui.Row(c.Key(key + "-pull")).FillWidth().Height(6)
	var dy float32
	if blocked {
		*pullOffset = ui.Point{}
	} else {
		dragZone.Draggable(pullOffset, ui.DraggableOptions{Axis: ui.Vertical})
		dy = dragZone.DragOffset().Y
		if _, _, ended := dragZone.DragEnded(); ended {
			*pullOffset = ui.Point{}
			if dy > 28 && !refreshing && onRefresh != nil {
				onRefresh()
			}
			dy = 0
		}
	}

	showStrip := refreshing || dy > 8
	if showStrip {
		ui.Row(c.Key(key + "-ind")).Height(30).FillWidth().Gap(8).Justify(ui.Center).AlignItems(ui.Center).
			Background(p.SubSheet).Radius(8).Transition(theme.TransCollapseVertical()).
			Children(func() {
				if refreshing {
					ui.Spinner(c).FontSize(12.5).TextColor(p.Live)
					ui.Text(c, trUI("正在刷新…")).FontSize(11.5).TextColor(p.Live)
				} else {
					label := trUI("继续下拉刷新")
					if dy > 28 {
						label = trUI("松开立即刷新")
					}
					ui.Icon(c, theme.IconRefresh).FontSize(12).TextColor(p.TextSecondary).
						Transform(ui.Rotation(min(dy*3.5, 180)))
					ui.Text(c, label).FontSize(11.5).TextColor(p.TextSecondary)
				}
			})
	}
}

func renderToastOverlay(c *ui.Context, p theme.Palette, toasts []ToastNotice, onDismiss func(string)) {
	renderToastOverlayAt(c, p, toasts, 20, onDismiss)
}

// renderToastOverlayAt keeps transient feedback clear of bottom controls.
func renderToastOverlayAt(c *ui.Context, p theme.Palette, toasts []ToastNotice, bottomOffset float32, onDismiss func(string)) {
	if len(toasts) == 0 {
		return
	}
	w, _ := c.Size()
	ui.Column(c.Key("workspace-toasts")).Absolute().Right(20).Bottom(bottomOffset).ZIndex(90).
		MaxWidth(w - 40).Gap(6).AlignItems(ui.End).Children(func() {
		limit := min(len(toasts), 4)
		for i := 0; i < limit; i++ {
			tn := toasts[i]
			borderCol := p.BorderStrong
			accentCol := p.TextPrimary
			switch tn.Kind {
			case ToastSuccess:
				borderCol = p.Live
				accentCol = p.Live
			case ToastError:
				borderCol = p.Vermilion
				accentCol = p.Vermilion
			case ToastLoading:
				accentCol = p.Live
			}

			card := ui.Row(c.Key("toast-"+tn.ID)).Height(controlSize(c, 34)).MaxWidth(w-40).Padding(0, 12).Gap(8).Radius(9).
				Background(p.Dock).Border(1, borderCol).AlignItems(ui.Center).
				Transition(theme.TransToastBottomRight())
			if p.Dark {
				card.Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.36))
			} else {
				card.Shadow(0, 6, 18, 0, ui.RGBA(24, 24, 27, 0.10))
			}
			card.Children(func() {
				switch tn.Kind {
				case ToastLoading:
					ui.Spinner(c).FontSize(12.5).TextColor(accentCol)
				case ToastSuccess:
					ui.Icon(c, theme.IconCheck).FontSize(13).TextColor(accentCol)
				case ToastError:
					ui.Icon(c, theme.IconAlert).FontSize(13).TextColor(accentCol)
				default:
					ui.Icon(c, theme.IconZap).FontSize(12.5).TextColor(p.TextSecondary)
				}
				ui.Text(c, tn.Text).MinWidth(0).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).
					SingleLine().Ellipsis("…").Tooltip(tn.Text)

				xBtn := closeButton(c, p, "toast-x-"+tn.ID, trUI("关闭通知"), 22)
				if xBtn.Clicked() && onDismiss != nil {
					onDismiss(tn.ID)
				}
			})
		}
	})
}

func renderTopologyArrow(c *ui.Context, col ui.Color, width float32) {
	ui.Box(c).Size(width, 10).Draw(func(pt *ui.Painter, r ui.Rect) {
		midY := r.Y + r.H/2
		var line ui.Path
		line.MoveTo(r.X, midY)
		line.LineTo(r.X+r.W-2, midY)
		pt.StrokePath(&line, 1.2, col)

		var head ui.Path
		head.MoveTo(r.X+r.W-4.5, midY-2.6)
		head.LineTo(r.X+r.W-1, midY)
		head.LineTo(r.X+r.W-4.5, midY+2.6)
		pt.StrokePath(&head, 1.2, col)
	})
}
