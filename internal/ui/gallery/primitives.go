package gallery

import (
	"fmt"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// Braun mechanical left-tick navigation row used across all recessed tray lists.
func renderBraunTrayNavRow(c *ui.Context, p theme.Palette, key string, icon *ui.SVG, label, badge string, active bool, onClick func()) {
	row := ui.ButtonBase(c.Key(key)).
		Height(31).Padding(0, 8, 0, 0).Radius(8).FillWidth().AlignItems(ui.Center)
	if active {
		row.Background(p.TrayActive)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		tickCol := ui.Transparent
		if active {
			tickCol = p.Vermilion
		}
		ui.Box(c).Size(2.5, 14).Radius(2).Background(tickCol).MarginRight(5.5)

		col := p.TextSecondary
		if active {
			col = p.TextPrimary
		}
		if icon != nil {
			ui.Icon(c, icon).FontSize(13).TextColor(col).MarginRight(7)
		}
		txt := ui.Text(c, label).FontSize(12.5).TextColor(col).Grow(1).SingleLine()
		if active {
			txt.FontWeight(500)
		}
		if badge != "" {
			ui.Text(c, badge).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
		}
	})
	if row.Clicked() && onClick != nil {
		onClick()
	}
}

// Quiet segmented pill bar used for sub-views without introducing boxy grid borders.
func renderSegmentedPills(c *ui.Context, p theme.Palette, keyPrefix string, items []string, activeIdx int, onSelect func(int)) {
	ui.Row(c).Padding(2).Gap(2).Radius(8).Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
		for i, label := range items {
			idx := i
			active := idx == activeIdx
			seg := ui.ButtonBase(c.Key(fmt.Sprintf("%s-%d", keyPrefix, idx))).
				Height(25).Padding(0, 11).Radius(6).AlignItems(ui.Center)
			if active {
				seg.Background(p.Dock)
			} else if seg.Hovered() {
				seg.Background(p.Hover)
			}
			seg.Children(func() {
				col := p.TextSecondary
				if active {
					col = p.TextPrimary
				}
				txt := ui.Text(c, label).FontSize(11.5).TextColor(col).SingleLine()
				if active {
					txt.FontWeight(600)
				}
			})
			if seg.Clicked() {
				onSelect(idx)
			}
		}
	})
}

// Shared v2 Modal Shell built on native ui.DialogBase (Esc & Backdrop click auto-dismiss + focus return).
func renderModalShell(c *ui.Context, p theme.Palette, open *bool, width float32, dangerBorder bool, build func()) {
	ui.DialogBase(c, open, func(backdrop ui.Element, panel ui.Element) {
		if p.Dark {
			backdrop.Background(ui.RGBA(8, 8, 10, 0.64))
		} else {
			backdrop.Background(ui.RGBA(24, 24, 27, 0.32))
		}

		borderCol := p.BorderStrong
		borderW := float32(1)
		if dangerBorder {
			borderCol = p.Vermilion
			borderW = 1.5
		}

		panel.Width(width).MaxHeight(720).Radius(14).Clip().
			Background(p.Island).Border(borderW, borderCol)
		if p.Dark {
			panel.Shadow(0, 24, 60, 0, ui.RGBA(0, 0, 0, 0.58))
		} else {
			panel.Shadow(0, 16, 44, 0, ui.RGBA(24, 24, 27, 0.16))
		}

		panel.Children(build)
	})
}

// Shared labeled 36 DIP form field row for modals and settings.
func renderFormInputRow(c *ui.Context, p theme.Palette, key, label, placeholder string, val *string, mono bool) {
	ui.Column(c).Gap(5).FillWidth().Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
		box := ui.Row(c).Height(36).Padding(0, 11).Radius(8).
			Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center)
		box.Children(func() {
			inp := ui.TextInputBase(c.Key(key), val).
				Placeholder(placeholder).PlaceholderColor(p.TextMuted).Grow(1)
			if mono {
				inp.Font(theme.MonoFont).FontSize(12)
			}
		})
	})
}

// Shared context-menu item styled in the v2 Dock palette.
func renderContextMenuItem(c *ui.Context, m ui.MenuParts, p theme.Palette, icon *ui.SVG, label, shortcut string, danger bool, fn func()) {
	item := m.Item().Height(30).Padding(0, 10).Gap(8).Radius(6).FillWidth().AlignItems(ui.Center)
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
			ui.Text(c, shortcut).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
		}
	})
	if item.Clicked() && fn != nil {
		fn()
	}
}

func renderBroadcastCheckbox(c *ui.Context, p theme.Palette, checked bool) {
	box := ui.Row(c).Size(14, 14).Radius(4).Justify(ui.Center).AlignItems(ui.Center)
	if checked {
		box.Background(p.Vermilion)
		box.Children(func() {
			ui.Icon(c, theme.IconCheck).FontSize(10).TextColor(ui.Hex("#FFFFFF"))
		})
	} else {
		box.Border(1.2, p.BorderStrong)
	}
}

func (a *App) renderQuietActionBtn(c *ui.Context, p theme.Palette, key string, ic *ui.SVG, label string, fn func()) {
	b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 7).Gap(4).Radius(5).AlignItems(ui.Center)
	if label != "" {
		b.Label(label)
	} else {
		b.Label("刷新")
	}
	if b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Icon(c, ic).FontSize(12.5).TextColor(p.TextSecondary)
		if label != "" {
			ui.Text(c, label).FontSize(11.5).TextColor(p.TextSecondary)
		}
	})
	if b.Clicked() {
		fn()
	}
}

func renderQuietKeyVal(c *ui.Context, p theme.Palette, k, v string) {
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		ui.Text(c, k).FontSize(12).TextColor(p.TextSecondary).Grow(1)
		ui.Text(c, v).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
	})
}

func renderMicroTrack(c *ui.Context, p theme.Palette, label, val string, pct float32, fill ui.Color) {
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, label).FontSize(11.5).TextColor(p.TextSecondary).Grow(1)
			ui.Text(c, val).Font(theme.MonoFont).FontSize(11).TextColor(p.TextPrimary)
		})
		renderThinTrack(c, p.BorderStrong, fill, pct, 3)
	})
}

func renderThinTrack(c *ui.Context, track, fill ui.Color, pct float32, h float32) {
	ui.Row(c).Height(h).FillWidth().Radius(99).Background(track).Children(func() {
		if pct > 0 {
			ui.Box(c).WidthPercent(pct * 100).FillHeight().Radius(99).Background(fill)
		}
	})
}

func renderMicroPillSwitch(c *ui.Context, p theme.Palette, on bool) {
	bg := p.BorderStrong
	justify := ui.Start
	knob := p.TextSecondary
	if !p.Dark {
		knob = ui.Hex("#FFFFFF")
	}
	if on {
		bg = p.Live
		justify = ui.End
		if p.Dark {
			knob = ui.Hex("#111113")
		} else {
			knob = ui.Hex("#FAF9F5")
		}
	}
	ui.Row(c).Size(20, 11).Padding(1.5).Radius(99).Background(bg).
		Justify(justify).AlignItems(ui.Center).
		Children(func() {
			ui.Box(c).Size(8, 8).Radius(99).Background(knob)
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

func renderCleanSpline(c *ui.Context, data []float32, maxVal, height float32, stroke, fill ui.Color) {
	ui.Box(c).Height(height).FillWidth().Draw(func(pt *ui.Painter, r ui.Rect) {
		if len(data) < 2 || r.W <= 4 || r.H <= 4 {
			return
		}
		var linePath ui.Path
		var areaPath ui.Path
		step := r.W / float32(len(data)-1)
		for i, v := range data {
			norm := min(max(v/maxVal, 0), 1)
			x := r.X + float32(i)*step
			y := r.Y + r.H - norm*(r.H-3) - 1.5
			if i == 0 {
				linePath.MoveTo(x, y)
				areaPath.MoveTo(x, r.Y+r.H)
				areaPath.LineTo(x, y)
			} else {
				linePath.LineTo(x, y)
				areaPath.LineTo(x, y)
			}
		}
		areaPath.LineTo(r.X+r.W, r.Y+r.H)
		areaPath.Close()
		pt.FillPath(&areaPath, fill)
		pt.StrokePath(&linePath, 1.35, stroke)
	})
}
