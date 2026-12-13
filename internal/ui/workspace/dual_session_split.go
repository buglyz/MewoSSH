package workspace

import (
	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

const dualSessionPaneMin = 300

var dualSessionIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="5" width="7" height="14" rx="1.4"/><rect x="14" y="5" width="7" height="14" rx="1.4"/></svg>`))

func (c *Controller) dualSessionVisible(u *ui.Context) bool {
	return c.SplitSessionMode && !c.FocusMode && !narrowWorkspace(u) && c.LeftSplitSession() != nil &&
		c.workspaceStageWidth(u) >= 2*dualSessionPaneMin+2
}

func (c *Controller) LeftSplitSession() *SessionTab {
	if tab := c.indexedSession(); tab != nil && tabUsesMainWindow(tab) {
		return tab
	}
	return nil
}

func (c *Controller) RightSplitSession() *SessionTab {
	left := c.LeftSplitSession()
	if left == nil || c.SplitRightSessionID == "" || c.SplitRightSessionID == left.ID {
		return nil
	}
	for _, tab := range c.Sessions {
		if tab.ID == c.SplitRightSessionID && tabUsesMainWindow(tab) {
			return tab
		}
	}
	return nil
}

func (c *Controller) FocusedSession() *SessionTab {
	if c.SplitSessionMode && c.SplitFocusRight {
		if tab := c.RightSplitSession(); tab != nil {
			return tab
		}
	}
	return c.indexedSession()
}

func (c *Controller) ToggleDualSessionSplit() {
	if c.SplitSessionMode {
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
		c.SplitSessionMode, c.SplitFocusRight = false, false
		return
	}
	if left := c.LeftSplitSession(); left != nil {
		c.SplitSessionMode = true
		c.SplitFocusRight = false
		c.FocusMode = false
		c.pickRightSplitSession(left)
	}
}

func (c *Controller) pickRightSplitSession(left *SessionTab) {
	if c.RightSplitSession() != nil {
		return
	}
	c.SplitRightSessionID = ""
	for _, tab := range c.Sessions {
		if tab.ID != left.ID && tabUsesMainWindow(tab) {
			c.SplitRightSessionID = tab.ID
			return
		}
	}
}

func (c *Controller) OpenSessionInRightSplit(tab *SessionTab) {
	idx := c.sessionTabIndex(tab)
	if idx == 0 {
		return
	}
	left := c.LeftSplitSession()
	if !tabUsesMainWindow(tab) {
		c.dockBackSession(tab, left == nil)
	}
	switch {
	case left == nil:
		c.SwitchActiveTab(idx)
	case left.ID == tab.ID:
		c.SplitSessionMode = true
		c.FocusMode = false
		c.pickRightSplitSession(left)
		c.focusSplitSide(false)
	default:
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
		c.SplitSessionMode, c.SplitRightSessionID, c.SplitFocusRight = true, tab.ID, true
		c.FocusMode = false
	}
}

func (c *Controller) SwapDualSplitSessions() {
	left, right := c.LeftSplitSession(), c.RightSplitSession()
	if !c.SplitSessionMode || left == nil || right == nil {
		return
	}
	// Keep the same terminal focused as it moves to the opposite side.
	c.ActiveTabIdx = c.sessionTabIndex(right)
	c.SplitRightSessionID = left.ID
	c.SplitFocusRight = !c.SplitFocusRight
}

func (c *Controller) CloseDualSessionSplit() {
	tab := c.FocusedSession()
	c.clearDualSessionSplit()
	if idx := c.sessionTabIndex(tab); idx != 0 {
		c.SwitchActiveTab(idx)
	}
}

func (c *Controller) clearDualSessionSplit() {
	c.SplitSessionMode, c.SplitRightSessionID, c.SplitFocusRight = false, "", false
}

// Run before removing or detaching the tab, while the other slot is still
// resolvable. Closing a guarded tab only gets here after confirmation.
func (c *Controller) removeFromDualSessionSplit(tab *SessionTab) {
	if tab.ID == c.SplitRightSessionID {
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
		c.clearDualSessionSplit()
	} else if c.SplitSessionMode && tab == c.LeftSplitSession() {
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
		right := c.RightSplitSession()
		c.clearDualSessionSplit()
		if right != nil {
			c.SwitchActiveTab(c.sessionTabIndex(right))
		}
	}
}

func (c *Controller) SelectSessionTab(tIdx int) {
	if tIdx < 0 || tIdx > len(c.Sessions) {
		return
	}
	if tIdx == 0 {
		c.SwitchActiveTab(0)
		return
	}
	clicked := c.Sessions[tIdx-1]
	if dw := clicked.DetachedWin; dw != nil && !dw.IsDestroyed() {
		if !c.SplitSessionMode {
			c.SwitchActiveTab(tIdx)
		}
		dw.Show()
		dw.Focus()
		return
	}
	if !c.SplitSessionMode {
		c.SwitchActiveTab(tIdx)
		return
	}
	switch {
	case clicked == c.LeftSplitSession():
		c.focusSplitSide(false)
	case clicked == c.RightSplitSession():
		c.focusSplitSide(true)
	case c.SplitFocusRight:
		c.OpenSessionInRightSplit(clicked)
	default:
		c.SwitchActiveTab(tIdx)
	}
}

func (c *Controller) focusSplitSide(right bool) {
	defer c.endFindOnSplitSessionChange(c.FocusedSession())
	c.SplitFocusRight = right && c.RightSplitSession() != nil
}

func (c *Controller) endFindOnSplitSessionChange(prev *SessionTab) {
	if c.TermFindOpen && prev != nil && prev != c.FocusedSession() {
		if term := prev.PrimaryTerminal(); term != nil {
			term.EndSearch()
		}
		c.TermFindOpen = false
		c.TermFindStatus = terminal.SearchStatus{}
	}
}

func (c *Controller) ConnectSSHInRightSplit(conn core.Connection) {
	if tab := c.connectSSH(conn, true, false); tab != nil {
		c.OpenSessionInRightSplit(tab)
		c.SaveWorkspaceSnapshotAsync()
	}
}

func (c *Controller) OpenLocalShellInRightSplit() {
	left, rightID, mode := c.LeftSplitSession(), c.SplitRightSessionID, c.SplitSessionMode
	c.openLocalShellTabAsync(c.Prefs.LocalDefaultDir, func(tab *SessionTab) {
		// A shell that finishes loading after a navigation stays available
		// as a tab without reopening or overwriting the user's split.
		if c.LeftSplitSession() == left && c.SplitRightSessionID == rightID && c.SplitSessionMode == mode {
			c.OpenSessionInRightSplit(tab)
		}
	})
}

func (c *Controller) duplicateSession(tab *SessionTab) {
	if tab.IsLocal {
		c.OpenLocalShellTab()
	} else {
		c.ConnectSSHNewTab(tab.ConnCfg)
	}
}

func (c *Controller) dualSessionRightAction(tab *SessionTab) (string, func()) {
	if c.SplitSessionMode && c.RightSplitSession() == tab {
		return trUI("退出右侧分屏"), c.CloseDualSessionSplit
	}
	return trUI("在右侧分屏显示"), func() { c.OpenSessionInRightSplit(tab) }
}

func renderDualSessionBadge(u *ui.Context, p theme.Palette, right, focused bool) {
	label, bg, ink := trUI("左"), p.SubSheet, p.TextSecondary
	if right {
		label = trUI("右")
	}
	if focused {
		bg, ink = p.AccentSoft, p.Accent
	}
	ui.Box(u).Size(19, 19).Shrink(0).Radius(5).Background(bg).Center().Children(func() {
		ui.Text(u, label).FontSize(10.5).FontWeight(600).TextColor(ink)
	})
}

func splitIconButton(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG) ui.Element {
	btn := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Size(26, 26).Shrink(0).Radius(6).Center().
		Label(label).Tooltip(label))
	if btn.Hovered() || btn.FocusVisible() {
		btn.Background(p.Hover)
	}
	btn.Children(func() { ui.Icon(u, icon).FontSize(13).TextColor(p.TextSecondary) })
	return btn
}

func (c *Controller) renderDualSplitToggle(u *ui.Context, p theme.Palette, tab *SessionTab) {
	btn := applyPressMicro(u, ui.ButtonBase(u.Key("sess-dual-split-"+tab.ID)).
		Size(26, 26).Shrink(0).Center().Radius(6).
		Label(trUI("双会话分屏")).Tooltip(c.shortcutHint(trUI("左右双会话分屏 (Ctrl+Shift+L)"), "Ctrl+Shift+L")).AccessSelected(c.SplitSessionMode))
	ink := p.TextSecondary
	if c.SplitSessionMode {
		btn.Background(p.AccentSoft)
		ink = p.Accent
	} else if btn.Hovered() || btn.FocusVisible() {
		btn.Background(p.Hover)
	}
	btn.Children(func() { ui.Icon(u, dualSessionIcon).FontSize(14).TextColor(ink) })
	btn.OnClick(c.ToggleDualSessionSplit)
}

func (c *Controller) renderDualSessionSplit(u *ui.Context, p theme.Palette, left *SessionTab, backdrop windowBackdrop) {
	right := c.RightSplitSession()
	focusRight := right != nil && c.SplitFocusRight
	c.DualSessionSplitPct = min(75, max(25, c.DualSessionSplitPct))
	ui.Column(u.Key("dual-session-stage")).Fill().Children(func() {
		if tab := c.FocusedSession(); c.TermFindOpen && tab != nil && tab.State == SessionConnected {
			if term := tab.PrimaryTerminal(); term != nil {
				c.renderTermFindStrip(u, p, term)
			}
		}
		ui.SplitPercent(u.Key("workspace-dual-session-split"), &c.DualSessionSplitPct, func() {
			c.renderDualSessionPane(u, p, left, left, backdrop, false, !focusRight)
		}, func() {
			c.renderDualSessionPane(u, p, right, left, backdrop, true, focusRight)
		}).SplitLimits(ui.SplitLimits{FirstMin: dualSessionPaneMin, SecondMin: dualSessionPaneMin}).
			SplitReset(50).Fill().Grow(1).MinHeight(0)
		if tab := c.FocusedSession(); tab != nil && tab.State == SessionConnected {
			c.renderCommandCapsule(u, p, nil, backdrop)
		}
	})
}

func (c *Controller) renderDualSessionPane(u *ui.Context, p theme.Palette, tab, left *SessionTab, backdrop windowBackdrop, right, focused bool) {
	side := "left"
	if right {
		side = "right"
	}
	ui.Column(u.Key("dual-pane-" + side)).Fill().MinWidth(0).Clip().Children(func() {
		stripe := p.BorderSubtle
		if focused {
			stripe = p.Accent
		}
		ui.Box(u).FillWidth().Height(2).Shrink(0).Background(stripe)
		if tab == nil {
			c.renderRightSplitPicker(u, p, left)
			return
		}
		c.renderDualSessionHeader(u, p, side, tab, right, focused)
		c.renderSessionClipboardBanner(u, p, tab)
		if c.renderSessionConnectionStage(u, p, tab) {
			return
		}
		surface := c.renderTerminalSurfaceWithFocus(u, p, tab, backdrop, focused && !c.TermFindOpen)
		// A click or Tab into Ghostty also selects the slot, without
		// intercepting terminal mouse input or stealing focus from controls.
		hasFocus := surface.FocusWithin()
		hadFocus := ui.Local(surface, "had-focus", func() bool { return false })
		if hasFocus && !*hadFocus && !focused {
			c.focusSplitSide(right)
			u.Services().Invalidate()
		}
		*hadFocus = hasFocus
	})
}

// Keep the existing single-window backdrop API; the dual surface exposes its
// focus subtree and supplies per-slot permission to every terminal leaf.
func (c *Controller) renderTerminalSurfaceWithFocus(u *ui.Context, p theme.Palette, tab *SessionTab, b windowBackdrop, allowAutoFocus bool) ui.Element {
	surface := ui.Column(u.Key("terminal-surface-" + tab.ID)).Grow(1).FillWidth().MinHeight(0).
		Background(c.terminalSurface(p, b))
	surface.Children(func() {
		p.Island = ui.Transparent
		c.renderPaneTree(u, p, tab, allowAutoFocus)
	})
	return surface
}

func (c *Controller) renderDualSessionHeader(u *ui.Context, p theme.Palette, side string, tab *SessionTab, right, focused bool) {
	name, endpoint := c.displaySessionTabLabel(tab), c.sessionEndpoint(tab)
	ui.Row(u.Key("dual-header-"+side)).Height(43).FillWidth().Shrink(0).Padding(0, 8).Gap(4).
		AlignItems(ui.Center).Background(p.Island).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
		focus := ui.ButtonBase(u.Key("dual-focus-" + side)).Grow(1).MinWidth(0).Height(36).Gap(7).
			AlignItems(ui.Center).Radius(6).Label(name).AccessSelected(focused)
		if focus.Hovered() {
			focus.Background(p.Hover)
		}
		focus.Children(func() {
			renderDualSessionBadge(u, p, right, focused)
			ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(u).FillWidth().MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
					ink := p.Live
					switch tab.State {
					case SessionConnecting:
						ink = p.Accent
					case SessionDisconnected:
						ink = p.Vermilion
					}
					ui.Box(u).Size(5, 5).Shrink(0).Radius(3).Background(ink)
					ui.Text(u, name).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).
						TextColor(p.TextPrimary).SingleLine().TruncateMiddle()
				})
				ui.Text(u, endpoint).FillWidth().MinWidth(0).Font(theme.ContextMono(u)).FontSize(10.5).
					TextColor(p.TextSecondary).SingleLine().TruncateMiddle().Tooltip(endpoint)
			})
		})
		focus.OnClick(func() { c.focusSplitSide(right) })
		c.renderDualSessionSwitcher(u, p, side, tab, right)
		if right {
			swap := applyPressMicro(u, ui.ButtonBase(u.Key("dual-swap")).Size(26, 26).Shrink(0).Radius(6).
				Center().Label(trUI("互换左右")).Tooltip(trUI("互换左右")))
			if swap.Hovered() || swap.FocusVisible() {
				swap.Background(p.Hover)
			}
			swap.Children(func() { ui.Text(u, "⇄").FontSize(15).TextColor(p.TextSecondary) })
			swap.OnClick(c.SwapDualSplitSessions)
			closeButton(u, p, "dual-close", trUI("关闭分屏"), 26).Shrink(0).OnClick(c.CloseDualSessionSplit)
		}
	})
}

func (c *Controller) renderDualSessionSwitcher(u *ui.Context, p theme.Palette, side string, tab *SessionTab, right bool) {
	root := ui.Row(u.Key("dual-switcher-" + side)).Shrink(0)
	open := ui.Local(root, "open", func() bool { return false })
	root.Children(func() {
		menu := ui.MenuBase(u.Key("dual-select-"+tab.ID), open)
		trigger := applyPressMicro(u, menu.Trigger.Height(26).Padding(0, 7).Gap(4).Shrink(0).
			Label(trUI("选择会话…")).AlignItems(ui.Center).Radius(6))
		if trigger.Hovered() || trigger.FocusVisible() || *open {
			trigger.Background(p.Hover)
		}
		trigger.Children(func() {
			ui.Text(u, trUI("选择会话…")).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
			ui.Icon(u, theme.IconChevronD).FontSize(11).TextColor(p.TextMuted)
		})
		menu.Popup(func(panel ui.Element) {
			dock := c.workspacePalette(p.Dark).Dock
			panel.Width(216).Padding(5).Radius(10).Background(dock).Border(1, p.BorderStrong).
				Transition(theme.TransPopover()).Children(func() {
				_, h := u.Size()
				ui.Scroll(u).FillWidth().MaxHeight(min(320, h-42)).Children(func() {
					ui.Column(u).FillWidth().Children(func() {
						for _, other := range c.Sessions {
							if other == tab || !tabUsesMainWindow(other) {
								continue
							}
							renderContextMenuItem(u, menu, p, theme.IconTerminal, c.displaySessionTabLabel(other), "", false, func() {
								c.selectIntoSplitSide(other, right)
							})
						}
						if !tab.IsLocal {
							renderContextMenuItem(u, menu, p, theme.IconPlus, trUI("新建同主机连接"), "", false, func() {
								if right {
									c.ConnectSSHInRightSplit(tab.ConnCfg)
								} else {
									c.ConnectSSHNewTab(tab.ConnCfg)
								}
							})
						}
						renderContextMenuItem(u, menu, p, theme.IconTerminal, trUI("新建本机终端"), "", false, func() {
							if right {
								c.OpenLocalShellInRightSplit()
							} else {
								c.OpenLocalShellTab()
							}
						})
					})
				})
			})
		})
	})
}

func (c *Controller) selectIntoSplitSide(tab *SessionTab, right bool) {
	if right && tab == c.LeftSplitSession() || !right && tab == c.RightSplitSession() {
		c.SwapDualSplitSessions()
		c.focusSplitSide(right)
	} else if right {
		c.OpenSessionInRightSplit(tab)
	} else {
		c.SwitchActiveTab(c.sessionTabIndex(tab))
	}
}

func (c *Controller) sessionEndpoint(tab *SessionTab) string {
	if tab.IsLocal {
		return trUI("本机 Shell")
	}
	return c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
}

func (c *Controller) renderRightSplitPicker(u *ui.Context, p theme.Palette, left *SessionTab) {
	ui.Column(u.Key("dual-right-picker")).Grow(1).FillWidth().MinHeight(0).Padding(12).
		Background(p.Island).Children(func() {
		ui.Column(u).Grow(1).FillWidth().MinHeight(0).Padding(11).Gap(10).
			Radius(theme.RadiusSurface).Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
			ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				renderDualSessionBadge(u, p, true, false)
				ui.Text(u, trUI("右侧分屏 · 选择或新建会话")).Grow(1).MinWidth(0).FontSize(12.5).
					FontWeight(600).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				closeButton(u, p, "dual-picker-close", trUI("退出分屏"), 24).Shrink(0).OnClick(c.CloseDualSessionSplit)
			})
			ui.Row(u).FillWidth().Gap(6).Children(func() {
				if !left.IsLocal {
					assetAction(u, p, "dual-new-current-host", trUI("新建当前主机连接"), true, false, false).
						OnClick(func() { c.ConnectSSHInRightSplit(left.ConnCfg) })
				}
				assetAction(u, p, "dual-new-local", trUI("新建本机终端"), left.IsLocal, false, false).
					OnClick(c.OpenLocalShellInRightSplit)
			})
			ui.Scroll(u.Key("dual-picker-list")).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Column(u).FillWidth().Gap(3).Children(func() {
					for _, tab := range c.Sessions {
						if tab != left && tabUsesMainWindow(tab) {
							renderDualPickerRow(u, p, "dual-pick-session-"+tab.ID, c.displaySessionTabLabel(tab),
								c.sessionEndpoint(tab), theme.IconTerminal, func() { c.OpenSessionInRightSplit(tab) })
						}
					}
					if len(c.Connections) != 0 {
						ui.Text(u, trUI("已保存主机")).Padding(4, 5).FontSize(11).FontWeight(500).TextColor(p.TextSecondary)
					}
					for _, conn := range c.Connections {
						renderDualPickerRow(u, p, "dual-pick-host-"+conn.ID, c.displayConnectionName(conn),
							c.maskEndpoint(conn.Username, conn.Host, conn.Port), theme.IconServer,
							func() { c.ConnectSSHInRightSplit(conn) })
					}
				})
			})
		})
	})
}

func renderDualPickerRow(u *ui.Context, p theme.Palette, key, title, endpoint string, icon *ui.SVG, pick func()) {
	btn := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Height(39).FillWidth().Padding(0, 8).
		Gap(8).AlignItems(ui.Center).Radius(6).Label(title))
	if btn.Hovered() || btn.FocusVisible() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Icon(u, icon).FontSize(13).TextColor(p.TextSecondary)
		ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(u, title).FillWidth().MinWidth(0).FontSize(12).TextColor(p.TextPrimary).SingleLine().TruncateMiddle()
			ui.Text(u, endpoint).FillWidth().MinWidth(0).Font(theme.ContextMono(u)).FontSize(10.5).
				TextColor(p.TextSecondary).SingleLine().TruncateMiddle()
		})
	})
	btn.OnClick(pick)
}
