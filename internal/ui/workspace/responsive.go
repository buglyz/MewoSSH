package workspace

import (
	"fmt"

	"mewossh/assets"
	"mewossh/internal/core"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

var workbenchDestinations = [...]struct {
	name string
	icon *ui.SVG
}{
	{"主机", theme.IconServer}, {"密钥与凭据", theme.IconKey}, {"端口转发", theme.IconRoute},
}

const (
	// WorkspaceTitleBarHeight also sizes the native Windows caption controls.
	WorkspaceTitleBarHeight = 52

	// MacOSTrafficLightX and MacOSTrafficLightY pin the macOS traffic lights
	// inside a symmetric title bar (Height = buttonHeight + 2*Y) so their
	// vertical center matches the top bar on macOS 13–26 and all UI zoom levels.
	MacOSTrafficLightX = 18
	MacOSTrafficLightY = 19

	workspaceTrayWidth   float32 = 220
	workspaceRailWidth   float32 = 52
	workspaceIslandInset float32 = 10
)

func rightCaptionBand(bar ui.TitleBar) bool {
	return bar.Right > 0 && bar.Height > 0 && bar.Bottom == bar.Height
}

func leftCaptionBand(bar ui.TitleBar) bool {
	return bar.Left > 0 && bar.Height > 0
}

func workspaceTopBarHeight(bar ui.TitleBar, fallback float32) float32 {
	if rightCaptionBand(bar) || leftCaptionBand(bar) {
		// mygo reports this in content units, including the current UI zoom,
		// so matching bar.Height keeps both Windows caption buttons and macOS
		// traffic lights vertically centered in the top bar.
		return bar.Height
	}
	return max(bar.Height, fallback)
}

// The full chrome includes a 220 DIP tray and native caption controls. Move
// navigation out of the content area before those rails starve a session.
func narrowWorkspace(u *ui.Context) bool {
	w, _ := u.Size()
	return w < 820
}

func (c *Controller) workspaceSidebars(compact, focused bool) (wing, rail bool) {
	if compact || focused {
		return false, false
	}
	return c.ShowWing, c.Prefs.PinnedNavBar && (c.effectivePinnedNavBarStyle() == "rail" || !c.ShowWing)
}

func (c *Controller) workspaceStageWidth(u *ui.Context) float32 {
	w, _ := u.Size()
	wing, rail := c.workspaceSidebars(narrowWorkspace(u), c.FocusMode)
	if wing {
		w -= workspaceTrayWidth
	}
	if rail {
		w -= workspaceRailWidth
	}
	if !wing && !rail {
		w -= workspaceIslandInset
	}
	return w - workspaceIslandInset
}

func (c *Controller) canDockFilesRight(u *ui.Context, tab *SessionTab) bool {
	if narrowWorkspace(u) {
		return false
	}
	w := c.workspaceStageWidth(u)
	if !tabUsesMainWindow(tab) {
		w, _ = u.Size()
		w -= 2 * workspaceIslandInset
	}
	return w >= 756 // Two split minima (380 and 360), the grip and stage inset.
}

// These buttons keep the same visual vocabulary as the desktop chrome but
// get a complete finger target and a name independent of the icon.
func compactIconButton(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, selected bool) ui.Element {
	b := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Size(compactControlSize, compactControlSize).
		Shrink(0).Radius(8).Label(label).Tooltip(label).AccessSelected(selected))
	fg := p.TextSecondary
	if b.Pressed() || selected {
		b.Background(p.AccentSoft)
		fg = p.Accent
	} else if b.Hovered() || b.FocusVisible() {
		b.Background(p.Hover)
		fg = p.TextPrimary
	}
	b.Children(func() { ui.Icon(u, icon).FontSize(18).TextColor(fg) })
	return b
}

func (c *Controller) renderCompactTopBar(u *ui.Context, p theme.Palette, navOpen *bool, allowDrag bool) ui.Element {
	bar := u.TitleBar()
	buttonSize, inset, gap := compactControlSize, float32(6), float32(5)
	if rightCaptionBand(bar) {
		// Keep 44 native DIPs for hit targets without outgrowing the caption at high UI zoom.
		buttonSize, inset, gap = compactControlSize/u.Zoom(), 4, 2
	} else if leftCaptionBand(bar) {
		buttonSize, inset, gap = min(compactControlSize/u.Zoom(), max(28, bar.Height-4)), 6, 3
	}
	const brandSize, brandGap, titleSize, utilityCount = 20, 3, 13, 4
	title, ink := "MewoSSH", p.TextPrimary
	if c.ActiveSession() == nil && c.HubSection > 0 && c.HubSection < len(workbenchDestinations) {
		title = trUI(workbenchDestinations[c.HubSection].name)
	}
	if c.PrivacyMask {
		title, ink = trUI("已脱敏 · ")+title, p.Vermilion
	}
	w, _ := u.Size()
	contentWidth := w - bar.Left - bar.Right - 2*inset - (utilityCount+1)*gap
	wordmarkWidth, _ := u.MeasureText(0, ui.Span{Text: "MewoSSH", Size: titleSize, Weight: 600})
	utilityWidth := buttonSize
	if rightCaptionBand(bar) || leftCaptionBand(bar) || contentWidth < buttonSize*(utilityCount+1)+brandSize+brandGap {
		// Leave room for the wordmark beside the fixed native controls. The
		// navigation target keeps its full width; only the utility buttons contract.
		utilityWidth = max(32/u.Zoom(), min(buttonSize, (contentWidth-buttonSize-brandSize-brandGap-wordmarkWidth-1)/utilityCount))
	}
	titleRoom := contentWidth - buttonSize - utilityCount*utilityWidth - brandSize - brandGap
	showTitle := titleRoom >= wordmarkWidth
	if c.PrivacyMask && !showTitle {
		// Keep the existing privacy indicator readable even if the product name has to yield.
		privacyWidth, _ := u.MeasureText(0, ui.Span{Text: trUI("已脱敏"), Size: titleSize, Weight: 600})
		if titleRoom >= privacyWidth {
			title, showTitle = trUI("已脱敏"), true
		}
	}
	button := func(key, label string, icon *ui.SVG, selected bool, width float32) ui.Element {
		return compactIconButton(u, p, key, label, icon, selected).Size(width, buttonSize)
	}
	topbar := ui.Row(u.Key("compact-topbar")).Height(workspaceTopBarHeight(bar, WorkspaceTitleBarHeight)).FillWidth().Shrink(0).
		Padding(0, bar.Right+inset, 0, bar.Left+inset).Gap(gap).AlignItems(ui.Center)
	if allowDrag {
		topbar.DragWindow()
	}
	return topbar.Children(func() {
		menu := button("compact-nav", trUI("导航"), theme.IconSidebar, *navOpen, buttonSize).
			HasPopup(ui.PopupDialog).Expanded(*navOpen)
		if menu.Clicked() {
			*navOpen = !*navOpen
			c.ShowTransfers = false
		}
		brand := ui.Row(u.Key("compact-topbar-drag")).Grow(1).FillHeight().MinWidth(0).Gap(brandGap).AlignItems(ui.Center)
		if allowDrag {
			brand.DragWindow()
		}
		brand.Children(func() {
			mark := ui.Image(u, assets.AppLogo()).Size(brandSize, brandSize).Fit(ui.Contain).Shrink(0).Role(ui.RoleNone)
			if showTitle {
				ui.Text(u, title).Grow(1).MinWidth(0).FontSize(titleSize).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…")
			} else {
				mark.Role(ui.RoleImage).Label(title).Tooltip(title)
			}
		})
		running, _ := c.transferSummary()
		xfers := button("compact-transfers", trUI("传输队列"), theme.IconTransfer, c.ShowTransfers || running > 0, utilityWidth)
		if xfers.Clicked() {
			c.ShowTransfers = !c.ShowTransfers
		}
		c.renderAnchoredTransferPopover(u, p, xfers)
		if button("compact-top-settings", trUI("设置"), theme.IconSettings, c.SettingsOpen, utilityWidth).Clicked() {
			c.OpenSettingsFromTopBar()
		}
		if button("compact-command", trUI("搜索"), theme.IconSearch, c.CmdPaletteOpen, utilityWidth).
			Radius(7).Border(1, p.BorderSubtle).Tooltip(c.shortcutHint(trUI("搜索 (Ctrl+K)"), "Ctrl+K")).Clicked() {
			c.CmdPaletteOpen, c.CmdPaletteCursor = true, 0
		}
		c.renderTopAccount(u, p, utilityWidth, buttonSize)
	})
}

func (c *Controller) renderCompactNavigation(u *ui.Context, p theme.Palette, open *bool) {
	closeNav := func() { *open = false }
	renderModalShell(u.Key("compact-nav-modal"), p, open, 420, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(56).Padding(0, 10, 0, 16).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, trUI("工作台")).Grow(1).FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				if closeButton(u, p, "compact-nav-close", trUI("关闭导航"), 28).Clicked() {
					closeNav()
				}
			})
			renderDialogBody(u, "compact-nav-body", 56, func() {
				ui.Column(u).FillWidth().Padding(10, 12, 12, 12).Gap(4).Children(func() {
					active := c.FocusedSession()
					for i, screen := range workbenchDestinations {
						renderBraunTrayNavRow(u, p, fmt.Sprintf("compact-hub-%d", i), screen.icon, trUI(screen.name), "", active == nil && c.HubSection == i, func() {
							c.SwitchActiveTab(0)
							c.SwitchHubSection(i)
							closeNav()
						})
					}
					if c.ActiveTabIdx == 0 {
						switch c.HubSection {
						case 0:
							if len(c.Connections) > 0 || len(c.Folders) > 0 {
								c.renderHostGroups(u, p, closeNav)
							}
						case 1:
							c.renderSidebarKeyGroups(u, p, closeNav)
						}
					}
					ui.Row(u).FillWidth().MarginTop(6).PaddingLeft(8).Children(func() {
						ui.Text(u, trUI("会话")).FontSize(11.5).TextColor(p.TextMuted).FontWeight(600)
					})
					for i, tab := range c.Sessions {
						tabIdx := i + 1
						name := c.displaySessionTabLabel(tab)
						ui.Row(u.Key("compact-session-" + tab.ID)).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Column(u).Grow(1).MinWidth(0).Children(func() {
								badge := tab.RTTText
								selected := active == tab
								if c.BroadcastMode {
									selected = tab.InBroadcast
									if selected {
										badge = trUI("已选")
									} else {
										badge = trUI("未选")
									}
								}
								renderBraunTrayNavRow(u, p, "compact-switch-"+tab.ID, theme.IconTerminal, name, badge, selected, func() {
									if c.BroadcastMode {
										tab.InBroadcast = !tab.InBroadcast
										return
									}
									c.SelectSessionTab(tabIdx)
									closeNav()
								})
							})
							closeButton(u, p, "compact-end-"+tab.ID, trUI("关闭会话 ")+name, 28).OnClick(func() {
								closeNav()
								c.RequestCloseTab(c.sessionTabIndex(tab))
							})
						})
					}
					renderBraunTrayNavRow(u, p, "compact-local", theme.IconPlus, trUI("新建本机终端"), "", false, func() {
						closeNav()
						c.OpenLocalShellTab()
					})
					if active != nil {
						c.renderSessionBottomLeftDock(u, p, active)
						if c.ServerInfoModalOpen {
							closeNav()
						}
					}
				})
			})
		})
	}, trUI("工作台导航"))
}

func (c *Controller) renderCompactSessionHeader(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	ui.Column(u).FillWidth().Shrink(0).Padding(5, 8, 6, 8).Gap(3).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
		ui.Row(u).MinHeight(31).FillWidth().Padding(0, 5).Gap(8).AlignItems(ui.Center).Children(func() {
			w, _ := u.Size()
			ui.Text(u, c.displaySessionTabLabel(tab)).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).
				MinWidth(0).SingleLine().MaxWidth(min(140, w*0.37)).TruncateMiddle()
			detail := ""
			if !tab.IsLocal && !inDetachedWin {
				detail = c.sessionEndpoint(tab)
			} else {
				detail = vault.RedactDisplay(tab.RemoteCWD, c.PrivacyMask, tab.ConnCfg.Username)
			}
			ui.Text(u, detail).Font(theme.ContextMono(u)).FontSize(11.5).Grow(1).MinWidth(0).
				TextColor(p.TextSecondary).SingleLine().TruncateMiddle().Tooltip(detail)
			if tab.RTTText != "" {
				ui.Text(u, tab.RTTText).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
			if !inDetachedWin {
				c.renderServerInfoButton(u, p, "compact-server-info-"+tab.ID)
			}
		})
		ui.Row(u).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Column(u).Grow(1).MinWidth(0).Children(func() { c.renderSessionModes(u, p, tab) })
			if c.StageMode == 0 {
				find := splitIconButton(u, p, "compact-term-find", c.shortcutHint(trUI("查找终端 (Ctrl+F)"), "Ctrl+F"), theme.IconSearch).AccessSelected(c.TermFindOpen)
				if c.TermFindOpen {
					find.Background(p.RowSelect)
				}
				find.OnClick(func() { c.toggleTerminalFind(tab) })
			}
			if !inDetachedWin && !narrowWorkspace(u) {
				c.renderDualSplitToggle(u, p, tab)
			}
		})
	})
}

func (c *Controller) renderCompactHostRow(u *ui.Context, p theme.Palette, bg ui.Color, cn core.Connection, idx int, selected, focus bool, online int, dialing bool) {
	name := c.displayConnectionName(cn)
	if selected {
		bg = p.RowSelect
	}
	card := ui.Row(u.Key("host-compact-"+cn.ID)).FillWidth().MinHeight(58).Gap(4).Padding(3, 5).
		Radius(9).Background(bg).Border(1, p.BorderSubtle).AlignItems(ui.Center)
	open := ui.Local(card, "host-actions", func() bool { return false })
	card.Children(func() {
		connect := ui.ButtonBase(u.Key("compact-connect-"+cn.ID)).Label(trUI("连接主机 ")+name).Background(ui.Transparent).
			AccessSelected(selected).Grow(1).MinWidth(0).MinHeight(compactControlSize).Padding(5, 8).
			Gap(8).Radius(7).AlignItems(ui.Center).FocusRingColor(p.Accent)
		pressed := connect.Pressed() || card.Pressed()
		applyCardPressMicro(u, card, pressed, p.Accent)
		switch {
		case pressed:
			card.Background(p.RowSelect.Mix(p.Accent, 0.08))
		case selected:
			card.Background(p.RowSelect)
		case card.Hovered() || connect.Hovered() || connect.FocusVisible():
			card.Background(p.Hover)
		}
		connect.Children(func() {
			ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(u).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					if cn.Favorite {
						ui.Icon(u, theme.IconStar).FontSize(13).TextColor(p.Vermilion)
					}
					ui.Text(u, name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				ui.Text(u, c.maskEndpoint(cn.Username, cn.Host, cn.Port)).Font(theme.ContextMono(u)).FontSize(11.5).
					TextColor(p.TextSecondary).SingleLine().TruncateMiddle()
			})
			renderHostState(u, p, online, dialing)
		})
		c.handleHostRowInput(u, connect, cn, idx, focus)
		size := controlSize(u, 34)
		c.renderHostNewConnectionButton(u, p, cn, idx, name, size, size)
		menu := ui.MenuBase(u.Key("compact-host-menu-"+cn.ID), open)
		trigger := applyPressMicro(u, menu.Trigger.Size(compactControlSize, compactControlSize).Shrink(0).
			Label(trUI("主机操作 ") + name).Radius(7).AlignItems(ui.Center).Justify(ui.Center))
		if trigger.Hovered() || trigger.Pressed() || *open {
			trigger.Background(p.Hover)
		}
		trigger.Children(func() { ui.Text(u, "⋯").FontSize(20).TextColor(p.TextPrimary) })
		menu.Popup(func(panel ui.Element) {
			panel.Width(196).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).
				Transition(theme.TransPopover()).Children(func() {
				_, h := u.Size()
				ui.Scroll(u).FillWidth().MaxHeight(min(330, h-48)).Children(func() {
					ui.Column(u).FillWidth().Children(func() { c.renderHostActions(u, menu, p, cn) })
				})
			})
		})
	})
}
