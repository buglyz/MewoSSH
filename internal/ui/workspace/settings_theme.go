package workspace

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func (c *Controller) renderAppearanceSettings(u *ui.Context, p theme.Palette, sp settingsPalette, matches settingsSections, query string) {
	if matches.has(0) {
		renderSettingsSection(u, sp, "01", "主题与色彩", nil, func() { c.renderThemeSettings(u, p, sp) })
	}
	if matches.has(1) {
		renderSettingsSection(u, sp, "02", "字体与显示比例", nil, func() {
			c.renderUIFontChoice(u, sp)
			c.renderCustomFontSettings(u, sp, query != "" &&
				slices.ContainsFunc([]string{"字体", "自定义", "衬线", "等宽", "font", "ttf", "otf"}, func(term string) bool {
					return strings.Contains(query, term)
				}))
			renderSettingsRow(u, sp, "界面缩放", "等比调整全局文字与控件密度", nil, false, func() {
				zooms := []float32{0.9, 1, 1.1, 1.25}
				renderSettingsFlatSegmented(u, sp, "pref-ui-zoom", []string{"90%", "100%", "110%", "125%"},
					slices.Index(zooms, c.Prefs.UIZoom), false, func(i int) {
						if c.Prefs.UIZoom != zooms[i] {
							c.Prefs.UIZoom = zooms[i]
							c.updateWindowAppearance()
							c.SavePrefsAsync()
						}
					})
			})
		})
	}
	if matches.has(2) {
		c.renderBackdropSettings(u, p)
	}
}

func (c *Controller) renderThemeSettings(u *ui.Context, p theme.Palette, sp settingsPalette) {
	mode := 1
	if c.Prefs.FollowSystemTheme {
		mode = 0
	} else if !c.Prefs.Dark {
		mode = 2
	}
	renderSettingsStackedRow(u, sp, "界面主题", "切换深浅模式，或随系统外观自动切换", true, func() {
		labels := []string{"跟随系统", "深色", "浅色"}
		columns := 3
		if w, _ := u.Size(); w < 340 {
			columns = 2
		}
		renderSettingsGrid(u, len(labels), columns, 10, func(i int) {
			active := mode == i
			b := settingsVisualChoice(u, sp, fmt.Sprintf("pref-ui-dark-%d", i), labels[i], active).FillWidth().Padding(9)
			b.Children(func() {
				ui.Column(u).FillWidth().MinWidth(0).Gap(8).Children(func() {
					ui.Box(u).FillWidth().Height(54).Radius(6).Border(1, sp.BorderSubtle).Clip().Children(func() {
						ui.Box(u).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
							switch i {
							case 0:
								half := r.W / 2
								drawSettingsThemeThumb(p, ui.Rect{X: r.X, Y: r.Y, W: half, H: r.H}, sp.Accent, true)
								drawSettingsThemeThumb(p, ui.Rect{X: r.X + half, Y: r.Y, W: r.W - half, H: r.H}, sp.Accent, false)
							default:
								drawSettingsThemeThumb(p, r, sp.Accent, i == 1)
							}
						})
					})
					ui.Row(u).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(u, labels[i]).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(500).
							TextColor(sp.TextPrimary).SingleLine()
						radio := ui.Box(u.Key("theme-radio")).Size(14, 14).Shrink(0).Radius(7).
							Border(1.5, sp.BorderStrong).Center().Transition(theme.TransSettingsControl())
						if active {
							radio.Background(sp.Accent).Border(1.5, sp.Accent).Children(func() {
								ui.Box(u).Size(5, 5).Radius(3).Background(ui.Hex("#FFFFFF")).Transition(settingsSelectionMark(0.3))
							})
						}
					})
				})
			})
			if b.Clicked() {
				c.SetDarkMode(i == 0, i == 1)
			}
		})
	})
	renderSettingsStackedRow(u, sp, "工作台配色", "影响选中态、活跃标签与关键操作高亮", false, func() {
		choices := [...]struct {
			name string
			id   theme.ColorScheme
		}{{"青玉", theme.SchemeJade}, {"冰川", theme.SchemeGlacier}, {"鸢尾", theme.SchemeIris}, {"琥珀", theme.SchemeAmber}}
		columns := 4
		if compactWorkspace(u) {
			columns = 2
		}
		renderSettingsGrid(u, len(choices), columns, 8, func(i int) {
			choice := choices[i]
			selected := choice.id == c.Prefs.ColorScheme
			sample := theme.WorkspacePalette(p.Dark, choice.id)
			b := settingsVisualChoice(u, sp, "pref-palette-"+string(choice.id), choice.name, selected).
				FillWidth().Padding(8, 9).Gap(9).AlignItems(ui.Center)
			b.Children(func() {
				ui.Row(u).Size(26, 18).Shrink(0).Radius(5).Clip().Border(1, sp.BorderStrong).
					Background(sample.Island).Children(func() {
					ui.Box(u).WidthPercent(40).FillHeight().Background(sample.Accent)
				})
				ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(u, choice.name).FontSize(12.5).FontWeight(500).TextColor(sp.TextPrimary).SingleLine()
					ui.Text(u, accentHex(sample.Accent)).Font(settingsMono(u)).FontSize(10.5).
						TextColor(sp.TextMuted).SingleLine()
				})
			})
			if b.Clicked() {
				c.setWorkspaceScheme(choice.id)
			}
		})
	})
	renderSettingsRow(u, sp, "强调色", "覆盖当前工作台配色的高亮色调", nil, false, func() {
		c.renderAccentSetting(u, sp)
	})
}

func drawSettingsThemeThumb(p *ui.Painter, r ui.Rect, accent ui.Color, dark bool) {
	bg, rail, line, ink, pill := ui.Hex("#F4F6F9"), ui.Hex("#E7EBF1"), ui.Hex("#D5DCE6"), ui.Hex("#8D99AE"), ui.Hex("#FFFFFF")
	if dark {
		bg, rail, line, ink, pill = ui.Hex("#12151B"), ui.Hex("#0C0E13"), ui.Hex("#20252F"), ui.Hex("#5A6577"), ui.Hex("#1D222B")
	}
	p.Fill(r, bg, 0)
	railWidth := r.W * 0.28
	p.Fill(ui.Rect{X: r.X, Y: r.Y, W: railWidth, H: r.H}, rail, 0)
	p.Fill(ui.Rect{X: r.X + railWidth, Y: r.Y, W: 1, H: r.H}, line, 0)
	p.Fill(ui.Rect{X: r.X + 5, Y: r.Y + 8, W: max(0, railWidth-10), H: 4}, accent, 2)
	p.Fill(ui.Rect{X: r.X + 5, Y: r.Y + 16, W: max(0, (railWidth-10)*0.72), H: 4}, line, 2)
	p.Fill(ui.Rect{X: r.X + 5, Y: r.Y + 24, W: max(0, (railWidth-10)*0.85), H: 4}, line, 2)
	x, w := r.X+railWidth+8, max(0, r.W-railWidth-16)
	p.Fill(ui.Rect{X: x, Y: r.Y + 9, W: w * 0.45, H: 4}, ink, 2)
	p.Fill(ui.Rect{X: x, Y: r.Y + 18, W: w * 0.94, H: 9}, pill, 3)
	p.Fill(ui.Rect{X: x + 4, Y: r.Y + 20, W: 5, H: 5}, accent, 3)
	p.Fill(ui.Rect{X: x, Y: r.Y + 32, W: w * 0.65, H: 4}, line, 2)
}

type accentInput struct {
	text    string
	saved   ui.Color
	scheme  theme.ColorScheme
	invalid bool
}

func accentHex(c ui.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

func (c *Controller) renderAccentSetting(u *ui.Context, sp settingsPalette) {
	box := ui.Column(u.Key("pref-accent-editor")).MinWidth(0).Gap(5)
	draft := ui.Local(box, "draft", func() accentInput { return accentInput{} })
	if draft.saved != c.Prefs.AccentColor || draft.scheme != c.Prefs.ColorScheme {
		*draft = accentInput{saved: c.Prefs.AccentColor, scheme: c.Prefs.ColorScheme}
		if draft.saved.A != 0 {
			draft.text = accentHex(draft.saved)
		}
	}
	apply := func() {
		color, ok := parseRGBHex(draft.text)
		if !ok {
			draft.invalid = true
			return
		}
		draft.saved, draft.text, draft.invalid = color, accentHex(color), false
		c.setWorkspaceAccent(color)
	}
	box.Children(func() {
		ui.Row(u).Wrap().Gap(7).AlignItems(ui.Center).Children(func() {
			field := ui.Row(u).Width(113).Height(32).Shrink(0).Padding(0, 8).Gap(7).Radius(7).
				Background(sp.SidebarBg).Border(1, sp.BorderDefault).AlignItems(ui.Center).Transition(theme.TransSettingsControl())
			field.Children(func() {
				swatch := sp.Accent
				if color, ok := parseRGBHex(draft.text); ok {
					swatch = color
				}
				ui.Box(u).Size(18, 18).Shrink(0).Radius(4).Background(swatch).Border(1, sp.BorderSubtle).
					Transition(theme.TransSettingsControl())
				input := ui.TextInputBase(u.Key("pref-accent-hex"), &draft.text).Grow(1).MinWidth(0).
					Font(theme.ContextMono(u)).FontSize(12.5).TextColor(sp.TextPrimary).CaretWidth(slimTextCaretWidth).
					Label("自定义强调色").Placeholder(accentHex(sp.Accent)).PlaceholderColor(sp.TextMuted).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter || k.Mods != 0 {
							return false
						}
						draft.text = k.Text()
						apply()
						return true
					}).OnChange(func() {
					if _, valid := parseRGBHex(draft.text); valid {
						draft.invalid = false
					}
				})
				if draft.invalid {
					field.Border(1, sp.Danger)
				} else if input.Focused() {
					field.Border(1, sp.Accent)
				}
			})
			kind := settingsNeutral
			if color, valid := parseRGBHex(draft.text); valid && color != sp.Accent {
				kind = settingsPrimary
			}
			if settingsButton(u, sp, "pref-accent-apply", "应用颜色", kind, nil, false, strings.TrimSpace(draft.text) == "").Clicked() {
				apply()
			}
			if draft.saved.A != 0 && settingsButton(u, sp, "pref-accent-reset", "恢复强调色", settingsGhost, nil, false, false).Clicked() {
				*draft = accentInput{scheme: c.Prefs.ColorScheme}
				c.setWorkspaceAccent(ui.Color{})
			}
		})
		if draft.invalid {
			ui.Text(u, "请输入 6 位十六进制颜色").FontSize(12).TextColor(sp.Danger)
		}
	})
}

func backdropModeChoices(mode theme.BackdropMode) ([]theme.BackdropOption, []string, int) {
	options := theme.SupportedBackdropsForOS(runtime.GOOS)
	labels := make([]string, len(options))
	selected := 0
	for i, option := range options {
		labels[i] = option.Label
		if option.Mode == mode {
			selected = i
		}
	}
	return options, labels, selected
}

func (c *Controller) setBackdropMode(mode theme.BackdropMode) {
	cfg := c.backdropConfig()
	if cfg.Mode == mode {
		return
	}
	cfg.Mode = mode
	if mode == theme.BackdropWallpaper && cfg.WallpaperPath == "" {
		cfg.WallpaperPath = theme.DefaultWallpaperPresetID
		cfg.GlassIsland, cfg.WallpaperBlur, cfg.WallpaperDim = true, 14, 0.20
	}
	c.SetBackdropConfig(cfg)
}

const (
	backdropPreviewInset = 14
	backdropPreviewPad   = 8
)

func (c *Controller) backdropPreviewBottom(u *ui.Context) float32 {
	bottom := float32(backdropPreviewInset)
	if tab := c.FocusedSession(); tabUsesMainWindow(tab) && c.showsSessionCommandCapsule(u, tab, false) {
		bottom = max(bottom, c.commandToastInset(u, false))
	}
	return bottom
}

func (c *Controller) renderBackdropPreview(u *ui.Context, p theme.Palette) {
	sp := flatSettingsPalette(p)
	options, labels, i := backdropModeChoices(c.backdropConfig().Mode)
	selected := labels[i]
	w, _ := u.Size()
	bottom := c.backdropPreviewBottom(u)
	u.OnWindowShortcut(0, ui.KeyEscape, func() { c.BackdropPreview = false })
	ui.Overlay(u, func() {
		ui.Row(u.Key("backdrop-preview")).Absolute().Right(backdropPreviewInset).Bottom(bottom).Wrap().
			MaxWidth(max(0, w-2*backdropPreviewInset)).Padding(backdropPreviewPad, 12).Gap(8).
			Radius(10).Background(sp.CardBg).Border(1, sp.AccentBorder).
			Shadow(0, 5, 18, 0, ui.RGBA(0, 0, 0, 0.22)).AlignItems(ui.Center).Children(func() {
			ui.Text(u, "透视预览模式：当前窗口材质为 "+selected).
				MinWidth(0).FontSize(12.5).TextColor(sp.TextPrimary)
			ui.Row(u).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Select(u.Key("backdrop-preview-mode"), &selected, labels).Label("预览材质").
					Height(32).MinWidth(104).Gap(8).Background(sp.SidebarBg).Border(1, sp.BorderDefault).Radius(7).
					FocusRingColor(sp.Accent).OnChange(func() {
					if index := slices.Index(labels, selected); index >= 0 {
						c.setBackdropMode(options[index].Mode)
					}
				})
				if settingsButton(u, sp, "backdrop-preview-return", "返回设置", settingsPrimary, nil, false, false).Clicked() {
					c.BackdropPreview = false
				}
			})
		})
	})
}

func (c *Controller) renderBackdropSettings(u *ui.Context, p theme.Palette) {
	sp := flatSettingsPalette(p)
	cfg := c.backdropConfig()
	update := func(change func(*theme.BackdropConfig)) {
		next := c.backdropConfig()
		change(&next)
		c.SetBackdropConfig(next)
	}
	renderSettingsSection(u, sp, "03", "窗口材质与背景", func() {
		if settingsButton(u, sp, "pref-backdrop-preview", "透视预览", settingsGhost, nil, false, false).Height(28).Clicked() {
			if c.SettingsPage != settingsAppearance {
				c.selectSettingsPage(settingsAppearance)
			}
			c.BackdropPreview = true
		}
	}, func() {
		options, labels, selected := backdropModeChoices(cfg.Mode)
		renderSettingsStackedRow(u, sp, "背景材质", "", true, func() {
			renderSettingsFlatSegmented(u, sp, "pref-backdrop-mode", labels, selected, true, func(i int) {
				c.setBackdropMode(options[i].Mode)
			})
			ui.Text(u, options[selected].Description).FontSize(12).TextColor(sp.TextSecondary)
		})
		wallpaper := cfg.Mode == theme.BackdropWallpaper
		renderSettingsReveal(u, "backdrop-extra", wallpaper || theme.IsWindowBlur(cfg.Mode, runtime.GOOS), func() {
			if wallpaper {
				c.renderWallpaperSetting(u, sp, cfg)
			}
			backdropSlider(u, sp, "pref-chassis-alpha", "外壳透明度", "%", (1-cfg.ChassisOpacity)*100, 0, 100, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.ChassisOpacity, next.ChassisOpacitySet = 1-v/100, true })
			})
			backdropSlider(u, sp, "pref-island-alpha", "浮岛透明度", "%", (1-cfg.IslandOpacity)*100, 0, 88, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.IslandOpacity = 1 - v/100 })
			})
			backdropSlider(u, sp, "pref-terminal-alpha", "终端背景透明度", "%", (1-cfg.TerminalOpacity)*100, 0, 80, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.TerminalOpacity = 1 - v/100 })
			})
			if !wallpaper {
				// Native materials use the opacity controls above. Wallpaper
				// choices below edit the saved wallpaper without changing material.
				c.renderWallpaperSetting(u, sp, cfg)
			}
			renderSettingsRow(u.Key("pref-wallpaper-fit-row"), sp, "填充方式", "", nil, false, func() {
				fits := []theme.WallpaperFit{theme.FitCover, theme.FitContain, theme.FitTile}
				renderSettingsFlatSegmented(u, sp, "pref-wallpaper-fit", []string{"裁剪铺满", "完整适应", "平铺"},
					slices.Index(fits, cfg.WallpaperFit), false, func(i int) {
						update(func(next *theme.BackdropConfig) { next.WallpaperFit = fits[i] })
					})
			})
			backdropSlider(u, sp, "pref-wallpaper-blur", "壁纸模糊强度", " px", cfg.WallpaperBlur, 0, 36, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperBlur = v })
			})
			backdropSlider(u, sp, "pref-wallpaper-dim", "遮罩强度", "%", cfg.WallpaperDim*100, 0, 80, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperDim = v / 100 })
			})
			backdropSlider(u, sp, "pref-wallpaper-opacity", "壁纸不透明度", "%", cfg.WallpaperOpacity*100, 10, 100, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperOpacity = v / 100 })
			})
			if wallpaper && renderSettingsSwitchRow(u, sp, "pref-glass-island", "浮岛液态玻璃质感", "", nil, cfg.GlassIsland, false, false).Clicked() {
				update(func(next *theme.BackdropConfig) { next.GlassIsland = !next.GlassIsland })
			}
		})
	})
}

func backdropSlider(u *ui.Context, sp settingsPalette, key, label, unit string, value, lo, hi float32, change func(float32)) {
	current := float64(value)
	renderSettingsRow(u.Key(key+"-row"), sp, label, "", nil, false, func() {
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			slider := ui.SliderBase(u.Key(key), &current, float64(lo), float64(hi)).Step(1).Size(148, 24).
				Padding(0, 6).Label(label).FocusRingColor(sp.Accent).
				OnChange(func() { change(float32(current)) })
			thumb := float32(5)
			if slider.Pressed() {
				thumb = 6
			} else if slider.Hovered() {
				thumb = 5.5
			}
			thumb = slider.AnimateTo("thumb-radius", thumb, theme.AnimMicro)
			slider.Draw(func(p *ui.Painter, r ui.Rect) {
				x, w := r.X+6, r.W-12
				fill := w * max(0, min(1, float32((current-float64(lo))/float64(hi-lo))))
				y := r.Y + r.H/2
				p.Fill(ui.Rect{X: x, Y: y - 2, W: w, H: 4}, sp.ElevatedBg, 2)
				p.Fill(ui.Rect{X: x, Y: y - 2, W: fill, H: 4}, sp.Accent, 2)
				p.Fill(ui.Rect{X: x + fill - thumb, Y: y - thumb, W: 2 * thumb, H: 2 * thumb}, sp.Accent, thumb)
			})
			ui.Text(u, fmt.Sprintf("%.0f%s", current, unit)).Width(45).TextAlign(ui.End).
				Font(theme.ContextMono(u)).FontSize(12).TextColor(sp.TextSecondary)
		})
	})
}

func (c *Controller) renderWallpaperSetting(u *ui.Context, sp settingsPalette, cfg theme.BackdropConfig) {
	img := c.wallpaperFor(&c.wallpaperPreview, wallpaperRequest{path: cfg.WallpaperPath, blur: cfg.WallpaperBlur}, nil)
	status, ink := "未选择壁纸", sp.TextSecondary
	switch {
	case c.wallpaperImporting:
		status = "正在导入…"
	case cfg.WallpaperPath == "":
	case img.err != nil:
		status, ink = "壁纸加载失败", sp.Danger
	case img.bitmap != nil:
		status = "已选择壁纸"
	default:
		status = "正在加载…"
	}
	renderSettingsStackedRow(u.Key("pref-wallpaper-row"), sp, "壁纸", "", false, func() {
		presets := theme.WallpaperPresets()
		columns := len(presets)
		if compactWorkspace(u) {
			columns = 2
		}
		renderSettingsGrid(u, len(presets), columns, 8, func(i int) {
			preset := presets[i]
			active := cfg.WallpaperPath == preset.ID
			b := settingsVisualChoice(u, sp, preset.ID, preset.Label, active).FillWidth().Padding(6)
			b.Children(func() {
				ui.Column(u).FillWidth().MinWidth(0).Gap(5).Children(func() {
					ui.Image(u, preset.Swatch).FillWidth().Height(35).Fit(ui.Cover).Radius(5).
						Border(1, sp.BorderSubtle).Clip().Role(ui.RoleNone)
					ui.Text(u, preset.Label).FontSize(11.5).FontWeight(500).TextColor(sp.TextPrimary).
						SingleLine().Ellipsis("…")
				})
			})
			if b.Clicked() && !active {
				next := c.backdropConfig()
				next.WallpaperPath = preset.ID
				c.SetBackdropConfig(next)
			}
		})
		ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(u).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				thumb := ui.Box(u).Size(46, 30).Shrink(0).Radius(5).Clip().Background(sp.SidebarBg).Border(1, sp.BorderSubtle).Center()
				if img.bitmap != nil {
					thumb.Draw(func(p *ui.Painter, r ui.Rect) { paintWallpaper(p, r, img, theme.FitCover, 1) })
				} else {
					thumb.Children(func() { ui.Icon(u, theme.IconImage).FontSize(14).TextColor(sp.TextMuted) })
				}
				ui.Text(u, status).FontSize(12).TextColor(ink).SingleLine()
			})
			if settingsButton(u, sp, "pref-wallpaper-pick", "选择壁纸…", settingsNeutral, nil, c.wallpaperImporting, false).Clicked() {
				c.chooseWallpaper()
			}
			if cfg.WallpaperPath != "" && settingsButton(u, sp, "pref-wallpaper-clear", "清除壁纸", settingsGhost, nil, false, c.wallpaperImporting).Clicked() {
				cfg.WallpaperPath = ""
				c.SetBackdropConfig(cfg)
			}
		})
	})
}
