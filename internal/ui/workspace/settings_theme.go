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
		renderSettingsSection(u, sp, theme.IconSun, trUI("主题与色彩"), nil, func() { c.renderThemeSettings(u, p, sp) })
	}
	if matches.has(1) {
		renderSettingsSection(u, sp, theme.IconMaximize, trUI("字体与显示比例"), nil, func() {
			c.renderUIFontChoice(u, sp)
			c.renderCustomFontSettings(u, sp, query != "" &&
				slices.ContainsFunc([]string{trUI("字体"), trUI("自定义"), trUI("衬线"), trUI("等宽"), "font", "ttf", "otf"}, func(term string) bool {
					return strings.Contains(query, term)
				}))
			renderSettingsRow(u, sp, trUI("界面缩放"), "", nil, false, func() {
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
	renderSettingsStackedRow(u, sp, "", "", true, func() {
		labels := []string{trUI("跟随系统"), trUI("深色"), trUI("浅色")}
		width, _ := u.Size()
		narrow := width < 366
		gap, pad, preview := float32(12), float32(9), float32(86)
		if narrow {
			gap, pad, preview = 5, 4, 50
		} else if compactWorkspace(u) {
			gap, pad, preview = 6, 6, 58
		}
		renderSettingsGrid(u, len(labels), 3, gap, func(i int) {
			active := mode == i
			b := settingsVisualChoice(u, sp, fmt.Sprintf("pref-ui-dark-%d", i), labels[i], active).FillWidth().Padding(pad)
			b.Children(func() {
				ui.Column(u).FillWidth().MinWidth(0).Gap(8).Children(func() {
					ui.Box(u).FillWidth().Height(preview).Radius(6).Border(1, sp.BorderSubtle).Clip().Children(func() {
						ui.Box(u).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
							switch i {
							case 0:
								for _, dark := range []bool{true, false} {
									clip := r
									clip.W /= 2
									if !dark {
										clip.X += clip.W
									}
									p.Clip(clip, 0, func() { drawSettingsThemeThumb(p, r, sp.Accent, dark) })
								}
							default:
								drawSettingsThemeThumb(p, r, sp.Accent, i == 1)
							}
						})
					})
					ui.Row(u).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
						label := ui.Text(u, labels[i]).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(500).TextColor(sp.TextPrimary).SingleLine()
						if active && narrow {
							label.TextColor(sp.Accent).FontWeight(600)
						}
						if active && !narrow {
							ui.Box(u.Key("theme-check")).Size(16, 16).Radius(8).Shrink(0).Background(sp.Accent).Center().Transition(settingsSelectionMark(0.3)).Children(func() {
								ui.Icon(u, theme.IconCheck).FontSize(12).TextColor(sp.AccentOn)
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
	renderSettingsStackedRow(u, sp, trUI("工作台配色"), "", false, func() {
		choices := [...]struct {
			name string
			id   theme.ColorScheme
		}{{trUI("青玉"), theme.SchemeJade}, {trUI("冰川"), theme.SchemeGlacier}, {trUI("鸢尾"), theme.SchemeIris}, {trUI("琥珀"), theme.SchemeAmber}}
		columns := 4
		if compactWorkspace(u) {
			columns = 2
		}
		renderSettingsGrid(u, len(choices), columns, 8, func(i int) {
			choice := choices[i]
			selected := choice.id == c.Prefs.ColorScheme
			sample := theme.WorkspacePalette(p.Dark, choice.id)
			b := settingsVisualChoice(u, sp, "pref-palette-"+string(choice.id), choice.name, selected).
				FillWidth().Height(44).Padding(0, 12).Gap(10).AlignItems(ui.Center).Tooltip(accentHex(sample.Accent))
			b.Children(func() {
				ui.Box(u).Size(18, 18).Shrink(0).Radius(9).Background(sample.Accent).Border(1, sp.BorderSubtle)
				ui.Text(u, choice.name).FontSize(13).FontWeight(500).TextColor(sp.TextPrimary).SingleLine().Grow(1)
				if selected {
					ui.Icon(u, theme.IconCheck).FontSize(15).TextColor(sp.Accent).Transition(settingsSelectionMark(0.3))
				}
			})
			if b.Clicked() {
				c.setWorkspaceScheme(choice.id)
			}
		})
	})
	renderSettingsRow(u, sp, trUI("强调色"), "", nil, false, func() {
		c.renderAccentSetting(u, sp)
	})
}

func drawSettingsThemeThumb(p *ui.Painter, r ui.Rect, accent ui.Color, dark bool) {
	// A miniature session rail and shell; system mode clips the same scene
	// in two palettes so its lines stay continuous across the dividing edge.
	bg, chrome, ink, muted, code := ui.Hex("#FAFCFF"), ui.Hex("#E3E9F0"), ui.Hex("#66758C"), ui.Hex("#B6C2D1"), ui.Hex("#9071CF")
	if dark {
		bg, chrome, ink, muted, code = ui.Hex("#0A0F16"), ui.Hex("#19212D"), ui.Hex("#AEBBD0"), ui.Hex("#445166"), ui.Hex("#C5A4FA")
	} else {
		accent = accent.Mix(ui.Hex("#133451"), 0.22)
	}
	fill := func(x, y, w, h float32, col ui.Color, round float32) {
		p.Fill(ui.Rect{X: r.X + x*r.W, Y: r.Y + y*r.H, W: w * r.W, H: h * r.H}, col, round)
	}
	p.Fill(r, chrome, 0)
	fill(.25, .15, .75, .85, bg, 0)
	for i := 0; i < 3; i++ {
		d := min(float32(4), r.H*.05)
		p.Fill(ui.Rect{X: r.X + 5 + float32(i)*(d+2), Y: r.Y + .075*r.H - d/2, W: d, H: d}, muted, d/2)
	}
	fill(.25, .035, .27, .13, bg, 3)
	fill(.29, .08, .13, .032, accent, 2)
	fill(.58, .08, .14, .032, muted, 2)
	fill(.025, .23, .20, .14, accent.Alpha(.21), 3)
	for i := 0; i < 4; i++ {
		col := muted
		if i == 0 {
			col = accent
		}
		fill(.048, .28+float32(i)*.17, .15, .04, col, 2)
	}
	fill(.30, .28, .15, .041, accent, 2)
	fill(.47, .28, .23, .041, ink, 2)
	fill(.30, .405, .36, .035, muted, 2)
	fill(.68, .405, .18, .035, code, 2)
	fill(.30, .525, .25, .035, muted, 2)
	fill(.57, .525, .19, .035, muted, 2)
	fill(.30, .645, .12, .035, code, 2)
	fill(.44, .645, .16, .035, ink, 2)
	fill(.30, .79, .12, .041, accent, 2)
	fill(.44, .765, .028, .09, ink, 1)
}

type accentInput struct {
	text    string
	saved   ui.Color
	scheme  theme.ColorScheme
	invalid bool
	palette bool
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
		draft.saved, draft.text, draft.invalid, draft.palette = color, accentHex(color), false, false
		c.setWorkspaceAccent(color)
	}
	box.Children(func() {
		ui.Row(u).Wrap().Gap(7).AlignItems(ui.Center).Children(func() {
			field := ui.Row(u).Width(130).Height(34).Shrink(0).Padding(0, 8).Gap(7).Radius(7).
				Background(sp.SidebarBg).Border(1, sp.BorderDefault).AlignItems(ui.Center).Transition(theme.TransSettingsControl())
			field.Children(func() {
				swatch := sp.Accent
				if color, ok := parseRGBHex(draft.text); ok {
					swatch = color
				}
				well := settingsPressMicro(u, ui.ButtonBase(u.Key("accent-well")).Size(23, 23).Shrink(0).Radius(6).Background(swatch).Border(1, sp.BorderDefault).Center().Label(trUI("选择强调色")).Tooltip(trUI("选择强调色")))
				well.Children(func() {
					ink := ui.Hex("#FFFFFF")
					if 299*int(swatch.R)+587*int(swatch.G)+114*int(swatch.B) >= 140000 {
						ink = ui.Hex("#0F172A")
					}
					ui.Icon(u, theme.IconChevronD).FontSize(14).TextColor(ink)
				})
				if well.Clicked() {
					draft.palette = !draft.palette
				}
				input := ui.TextInputBase(u.Key("pref-accent-hex"), &draft.text).Grow(1).MinWidth(0).
					Font(theme.ContextMono(u)).FontSize(12.5).TextColor(sp.TextPrimary).CaretWidth(slimTextCaretWidth).
					Label(trUI("自定义强调色")).Placeholder(accentHex(sp.Accent)).PlaceholderColor(sp.TextMuted).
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
			color, valid := parseRGBHex(draft.text)
			if valid && color != draft.saved {
				kind = settingsPrimary
			}
			if settingsButton(u, sp, "pref-accent-apply", trUI("应用颜色"), kind, nil, false, strings.TrimSpace(draft.text) == "" || valid && color == draft.saved).Clicked() {
				apply()
			}
			if draft.saved.A != 0 && settingsButton(u, sp, "pref-accent-reset", trUI("恢复强调色"), settingsGhost, nil, false, false).Clicked() {
				*draft = accentInput{scheme: c.Prefs.ColorScheme}
				c.setWorkspaceAccent(ui.Color{})
			}
		})
		renderSettingsReveal(u, "accent-swatches", draft.palette, func() {
			ui.Row(u).Gap(5).Wrap().PaddingTop(4).Children(func() {
				for _, hex := range []string{"#37D1AE", "#2ABCD0", "#60A5FA", "#818CF8", "#B48CF5", "#F080AD", "#FA8062", "#E8B449"} {
					chip := settingsPressMicro(u, ui.ButtonBase(u.Key(hex)).Size(24, 24).Radius(12).Background(ui.Hex(hex)).Label(hex).Tooltip(hex))
					if chip.Hovered() || chip.Focused() {
						chip.Border(2, sp.TextPrimary)
					}
					if chip.Clicked() {
						draft.text = hex
						apply()
					}
				}
			})
		})
		if draft.invalid {
			ui.Text(u, trUI("请输入 6 位十六进制颜色")).FontSize(12).TextColor(sp.Danger)
		}
	})
}

func backdropModeChoices(mode theme.BackdropMode) ([]theme.BackdropOption, []string, int) {
	options := theme.SupportedBackdropsForOS(runtime.GOOS)
	labels := make([]string, len(options))
	selected := 0
	for i, option := range options {
		labels[i] = trUI(option.Label)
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
			ui.Text(u, trUI("透视预览模式：当前窗口材质为 ")+selected).
				MinWidth(0).FontSize(12.5).TextColor(sp.TextPrimary)
			ui.Row(u).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Select(u.Key("backdrop-preview-mode"), &selected, labels).Label(trUI("预览材质")).
					Height(32).MinWidth(104).Gap(8).Background(sp.SidebarBg).Border(1, sp.BorderDefault).Radius(7).
					FocusRingColor(sp.Accent).OnChange(func() {
					if index := slices.Index(labels, selected); index >= 0 {
						c.setBackdropMode(options[index].Mode)
					}
				})
				if settingsButton(u, sp, "backdrop-preview-return", trUI("返回设置"), settingsPrimary, nil, false, false).Clicked() {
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
	renderSettingsSection(u, sp, theme.IconGrid, trUI("窗口材质与背景"), func() {
		if settingsButton(u, sp, "pref-backdrop-preview", trUI("透视预览"), settingsGhost, nil, false, false).Height(28).Clicked() {
			if c.SettingsPage != settingsAppearance {
				c.selectSettingsPage(settingsAppearance)
			}
			c.BackdropPreview = true
		}
	}, func() {
		options, labels, selected := backdropModeChoices(cfg.Mode)
		renderSettingsStackedRow(u, sp, trUI("背景材质"), "", true, func() {
			renderSettingsFlatSegmented(u, sp, "pref-backdrop-mode", labels, selected, true, func(i int) {
				c.setBackdropMode(options[i].Mode)
			})
			ui.Text(u, trUI(options[selected].Description)).FontSize(12).TextColor(sp.TextSecondary)
		})
		wallpaper := cfg.Mode == theme.BackdropWallpaper
		renderSettingsReveal(u, "backdrop-extra", wallpaper || theme.IsWindowBlur(cfg.Mode, runtime.GOOS), func() {
			if wallpaper {
				c.renderWallpaperSetting(u, sp, cfg)
			}
			backdropSlider(u, sp, "pref-chassis-alpha", trUI("外壳透明度"), "%", (1-cfg.ChassisOpacity)*100, 0, 100, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.ChassisOpacity, next.ChassisOpacitySet = 1-v/100, true })
			})
			backdropSlider(u, sp, "pref-island-alpha", trUI("浮岛透明度"), "%", (1-cfg.IslandOpacity)*100, 0, 88, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.IslandOpacity = 1 - v/100 })
			})
			backdropSlider(u, sp, "pref-terminal-alpha", trUI("终端背景透明度"), "%", (1-cfg.TerminalOpacity)*100, 0, 80, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.TerminalOpacity = 1 - v/100 })
			})
			if !wallpaper {
				// Native materials use the opacity controls above. Wallpaper
				// choices below edit the saved wallpaper without changing material.
				c.renderWallpaperSetting(u, sp, cfg)
			}
			renderSettingsRow(u.Key("pref-wallpaper-fit-row"), sp, trUI("填充方式"), "", nil, false, func() {
				fits := []theme.WallpaperFit{theme.FitCover, theme.FitContain, theme.FitTile}
				renderSettingsFlatSegmented(u, sp, "pref-wallpaper-fit", []string{trUI("裁剪铺满"), trUI("完整适应"), trUI("平铺")},
					slices.Index(fits, cfg.WallpaperFit), false, func(i int) {
						update(func(next *theme.BackdropConfig) { next.WallpaperFit = fits[i] })
					})
			})
			backdropSlider(u, sp, "pref-wallpaper-blur", trUI("壁纸模糊强度"), " px", cfg.WallpaperBlur, 0, 36, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperBlur = v })
			})
			backdropSlider(u, sp, "pref-wallpaper-dim", trUI("遮罩强度"), "%", cfg.WallpaperDim*100, 0, 80, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperDim = v / 100 })
			})
			backdropSlider(u, sp, "pref-wallpaper-opacity", trUI("壁纸不透明度"), "%", cfg.WallpaperOpacity*100, 10, 100, func(v float32) {
				update(func(next *theme.BackdropConfig) { next.WallpaperOpacity = v / 100 })
			})
			if wallpaper && renderSettingsSwitchRow(u, sp, "pref-glass-island", trUI("浮岛液态玻璃质感"), "", nil, cfg.GlassIsland, false, false).Clicked() {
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
	status, ink := trUI("未选择壁纸"), sp.TextSecondary
	switch {
	case c.wallpaperImporting:
		status = trUI("正在导入…")
	case cfg.WallpaperPath == "":
	case img.err != nil:
		status, ink = trUI("壁纸加载失败"), sp.Danger
	case img.bitmap != nil:
		status = trUI("已选择壁纸")
	default:
		status = trUI("正在加载…")
	}
	renderSettingsStackedRow(u.Key("pref-wallpaper-row"), sp, trUI("壁纸"), "", false, func() {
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
			if settingsButton(u, sp, "pref-wallpaper-pick", trUI("选择壁纸…"), settingsNeutral, nil, c.wallpaperImporting, false).Clicked() {
				c.chooseWallpaper()
			}
			if cfg.WallpaperPath != "" && settingsButton(u, sp, "pref-wallpaper-clear", trUI("清除壁纸"), settingsGhost, nil, false, c.wallpaperImporting).Clicked() {
				cfg.WallpaperPath = ""
				c.SetBackdropConfig(cfg)
			}
		})
	})
}
