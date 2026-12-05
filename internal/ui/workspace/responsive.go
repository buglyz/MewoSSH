package workspace

import (
	"fmt"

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

// The full chrome includes a 220 DIP tray and native caption controls. Move
// navigation out of the content area before those rails starve a session.
func narrowWorkspace(u *ui.Context) bool {
	w, _ := u.Size()
	return w < 820
}

func (c *Controller) canDockFilesRight(u *ui.Context, tab *SessionTab) bool {
	if narrowWorkspace(u) {
		return false
	}
	w, _ := u.Size()
	if c.ShowWing && tabUsesMainWindow(tab) {
		w -= 220
	}
	return w >= 756 // Two split minima (380 and 360), the grip and stage inset.
}

// These buttons keep the same visual vocabulary as the desktop chrome but
// get a complete finger target and a name independent of the icon.
func compactIconButton(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, selected bool) ui.Element {
	b := applyPressMicro(ui.ButtonBase(u.Key(key)).Size(compactControlSize, compactControlSize).
		Shrink(0).Radius(8).Label(label).Tooltip(label).Selected(selected))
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

func (c *Controller) renderCompactTopBar(u *ui.Context, p theme.Palette, navOpen *bool) {
	bar := u.TitleBar()
	ui.Row(u).Height(max(bar.Height, 52)).FillWidth().Padding(0, bar.Right+6, 0, bar.Left+6).
		Gap(5).AlignItems(ui.Center).DragWindow().Children(func() {
		menu := compactIconButton(u, p, "compact-nav", "导航", theme.IconSidebar, *navOpen).
			HasPopup(ui.PopupDialog).Expanded(*navOpen)
		if menu.Clicked() {
			*navOpen = !*navOpen
			c.ShowTransfers = false
		}
		title := "MewoSSH"
		if c.ActiveSession() == nil && c.HubSection > 0 && c.HubSection < len(workbenchDestinations) {
			title = workbenchDestinations[c.HubSection].name
		}
		ink := p.TextPrimary
		if c.PrivacyMask {
			title, ink = "已脱敏 · "+title, p.Vermilion
		}
		ui.Text(u, title).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(ink).SingleLine().Ellipsis("…")
		if compactIconButton(u, p, "compact-command", "搜索", theme.IconSearch, c.CmdPaletteOpen).Clicked() {
			c.CmdPaletteOpen, c.CmdPaletteCursor = true, 0
		}
		running, _ := c.transferSummary()
		xfers := compactIconButton(u, p, "compact-transfers", "传输队列", theme.IconTransfer, c.ShowTransfers || running > 0)
		if xfers.Clicked() {
			c.ShowTransfers = !c.ShowTransfers
		}
		c.renderAnchoredTransferPopover(u, p, xfers)
	})
}

func (c *Controller) renderCompactNavigation(u *ui.Context, p theme.Palette, open *bool) {
	closeNav := func() { *open = false }
	renderModalShell(u.Key("compact-nav-modal"), p, open, 420, func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(56).Padding(0, 10, 0, 16).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Text(u, "工作台").Grow(1).FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				if closeButton(u, p, "compact-nav-close", "关闭导航", 28).Clicked() {
					closeNav()
				}
			})
			renderDialogBody(u, "compact-nav-body", 56, func() {
				ui.Column(u).FillWidth().Padding(10, 12, 12, 12).Gap(4).Children(func() {
					active := c.ActiveSession()
					for i, screen := range workbenchDestinations {
						renderBraunTrayNavRow(u, p, fmt.Sprintf("compact-hub-%d", i), screen.icon, screen.name, "", active == nil && c.HubSection == i, func() {
							c.SwitchActiveTab(0)
							c.SwitchHubSection(i)
							closeNav()
						})
					}
					renderBraunTrayNavRow(u, p, "compact-settings", theme.IconSettings, "设置", "", false, func() { closeNav(); c.OpenSettings() })
					if c.ActiveTabIdx == 0 && c.HubSection == 0 && (len(c.Connections) > 0 || len(c.Folders) > 0) {
						c.renderHostGroups(u, p, closeNav)
					}
					ui.Row(u).FillWidth().MarginTop(6).PaddingLeft(8).Children(func() {
						ui.Text(u, "会话").FontSize(11.5).TextColor(p.TextMuted).FontWeight(600)
					})
					for i, tab := range c.Sessions {
						tabIdx := i + 1
						name := c.displaySessionName(tab)
						ui.Row(u.Key("compact-session-" + tab.ID)).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Column(u).Grow(1).MinWidth(0).Children(func() {
								badge := tab.RTTText
								selected := active == tab
								if c.BroadcastMode {
									selected = tab.InBroadcast
									if selected {
										badge = "已选"
									} else {
										badge = "未选"
									}
								}
								renderBraunTrayNavRow(u, p, "compact-switch-"+tab.ID, theme.IconTerminal, name, badge, selected, func() {
									if c.BroadcastMode {
										tab.InBroadcast = !tab.InBroadcast
										return
									}
									c.SwitchActiveTab(tabIdx)
									closeNav()
								})
							})
							if closeButton(u, p, "compact-end-"+tab.ID, "关闭会话 "+name, 28).Clicked() {
								closeNav()
								c.RequestCloseTab(tabIdx)
							}
						})
					}
					renderBraunTrayNavRow(u, p, "compact-local", theme.IconPlus, "新建本机终端", "", false, func() {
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
	}, "工作台导航")
}

func (c *Controller) renderCompactSessionHeader(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	ui.Column(u).FillWidth().Shrink(0).Padding(5, 8, 6, 8).Gap(3).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
		ui.Row(u).MinHeight(31).FillWidth().Padding(0, 5).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(u, c.displaySessionName(tab)).FontSize(13).FontWeight(600).Shrink(0).TextColor(p.TextPrimary).SingleLine().MaxWidth(140).Ellipsis("…")
			if tab.RemoteCWD != "" {
				cwd := vault.RedactDisplay(tab.RemoteCWD, c.PrivacyMask, tab.ConnCfg.Username)
				ui.Text(u, cwd).Font(theme.ContextMono(u)).FontSize(11.5).Grow(1).MinWidth(0).
					TextColor(p.TextSecondary).SingleLine().TruncateMiddle()
			}
		})
		ui.Row(u).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Column(u).Grow(1).MinWidth(0).Children(func() { c.renderSessionModes(u, p, tab) })
			if c.StageMode == 0 && compactIconButton(u, p, "compact-term-find", "查找终端", theme.IconSearch, c.TermFindOpen).Clicked() {
				c.TermFindOpen = !c.TermFindOpen
				if !c.TermFindOpen && tab.PrimaryTerminal() != nil {
					tab.PrimaryTerminal().EndSearch()
				}
			}
			if inDetachedWin && compactIconButton(u, p, "compact-dock-back", "合并回主窗口", theme.IconDockBottom, false).Clicked() {
				c.DockBackSession(tab)
			}
		})
	})
}

func (c *Controller) renderCompactHostRow(u *ui.Context, p theme.Palette, cn core.Connection, idx int, selected, online, dialing bool) {
	name := c.displayConnectionName(cn)
	card := ui.Row(u.Key("host-compact-"+cn.ID)).FillWidth().MinHeight(58).Gap(4).Padding(3, 5).
		Radius(9).Background(p.SubSheet).AlignItems(ui.Center)
	open := ui.Local(card, "host-actions", func() bool { return false })
	if selected {
		card.Background(p.AccentSoft)
	}
	card.Children(func() {
		connect := applyPressMicro(ui.ButtonBase(u.Key("compact-connect-"+cn.ID)).Label("连接主机 "+name).
			Selected(selected).Grow(1).MinWidth(0).MinHeight(compactControlSize).Padding(5, 8).
			Gap(8).Radius(7).AlignItems(ui.Center))
		if connect.Pressed() || connect.FocusVisible() {
			connect.Background(p.Hover)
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
			state, ink := "连接", p.TextPrimary
			if dialing {
				state, ink = "连接中", p.Live
			} else if online {
				state, ink = "已连接", p.Live
			}
			ui.Text(u, state).Shrink(0).FontSize(11.5).TextColor(ink).SingleLine()
		})
		if connect.Clicked() {
			c.SelectedConn = idx
			c.ConnectSSH(cn)
		}
		menu := ui.MenuBase(u.Key("compact-host-menu-"+cn.ID), open)
		trigger := applyPressMicro(menu.Trigger.Size(compactControlSize, compactControlSize).Shrink(0).
			Label("主机操作 " + name).Radius(7).AlignItems(ui.Center).Justify(ui.Center))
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
