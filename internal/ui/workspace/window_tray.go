package workspace

import (
	"fmt"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var detachedPinIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3h8l-1 2v4c0 1.8 1.4 3.2 3 4v2H6v-2c1.6-.8 3-2.2 3-4V5zM12 15v6"/></svg>`))

// InitSystemTray registers the native OS notification-area icon and dynamic quick-action menu.
func (c *Controller) InitSystemTray(trayPNG []byte) {
	if len(trayPNG) == 0 {
		trayPNG = assets.TrayIconPNG()
	}
	tr, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "mewossh-tray",
		Icon:    trayPNG,
		ToolTip: "MewoSSH",
		Menu:    c.buildTrayMenu(),
	})
	if err != nil {
		return
	}
	c.Tray = tr
	c.Tray.OnClick(func() {
		c.ShowMainWindow()
	})
	c.RefreshTrayMenu()
}

func (c *Controller) ShowMainWindow() {
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.Win.Show()
		c.Win.Restore()
		c.Win.Focus()
	}
}

func (c *Controller) RefreshTrayMenu() {
	if c.Tray == nil {
		return
	}
	tunCnt := c.ActiveTunnelCount()
	sessCnt := len(c.Sessions)
	tip := fmt.Sprintf(trUI("MewoSSH · %d 会话 · %d 活跃隧道"), sessCnt, tunCnt)
	c.Tray.SetToolTip(tip)
	c.Tray.SetMenu(c.buildTrayMenu())
}

func (c *Controller) buildTrayMenu() *mygo.Menu {
	tunCnt := c.ActiveTunnelCount()
	var hostItems []*mygo.MenuItem
	limit := min(8, len(c.Connections))
	for i := 0; i < limit; i++ {
		cn := c.Connections[i]
		label := c.displayConnectionName(cn)
		if cn.Favorite {
			label = "★ " + label
		}
		hostItems = append(hostItems, &mygo.MenuItem{
			Label:    label,
			Subtitle: c.maskEndpoint(cn.Username, cn.Host, cn.Port),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.ShowMainWindow()
				c.ConnectSSH(cn)
			},
		})
	}
	if len(hostItems) == 0 {
		hostItems = append(hostItems, &mygo.MenuItem{
			Label:    trUI("暂无已保存主机"),
			Disabled: true,
		})
	}

	items := []*mygo.MenuItem{
		{
			Label: trUI("打开 MewoSSH"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.ShowMainWindow()
			},
		},
		{
			Label: trUI("新建本机终端"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.ShowMainWindow()
				c.OpenLocalShellTab()
			},
		},
		{
			Label:   trUI("连接主机"),
			Submenu: hostItems,
		},
		mygo.Separator(),
		{
			Label:    fmt.Sprintf(trUI("后台活跃隧道：%d 条"), tunCnt),
			Disabled: true,
		},
		{
			Label:    trUI("锁定保险箱"),
			Disabled: c.Vault.IsLocked(),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.Vault.Lock()
				c.syncVaultLocked()
				c.RefreshTrayMenu()
			},
		},
		{
			Label: trUI("检查更新…"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				if c.openUpdaterWindow() {
					return
				}
				c.ShowMainWindow()
				c.OpenAboutSettingsPage()
				c.checkForUpdates(mygo.Updater.Check)
			},
		},
		mygo.Separator(),
		{
			Label: trUI("断开全部连接并退出"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.RequestQuitApplication()
			},
		},
	}
	return mygo.NewMenu(items)
}

func (c *Controller) anyUnsavedEditor() (bool, string) {
	for _, s := range c.Sessions {
		if s.Editor != nil && s.Editor.EditBuf != nil && s.Editor.EditBuf.Modified() {
			return true, s.Editor.DisplayName
		}
	}
	return false, ""
}

func (c *Controller) RequestQuitApplication() {
	c.requestQuitWith(func() { mygo.App.Quit() })
}

func (c *Controller) requestQuitWith(quitFn func()) {
	if quitFn == nil {
		if c.quitAppTest != nil {
			quitFn = c.quitAppTest
		} else {
			quitFn = func() { mygo.App.Quit() }
		}
	}
	runningXfer := c.HasRunningTransfersForSession("")
	unsaved, fileName := c.anyUnsavedEditor()
	if runningXfer == 0 && !unsaved {
		c.Quitting = true
		c.Close()
		quitFn()
		return
	}

	c.ShowMainWindow()
	msg := fmt.Sprintf(trUI("当前仍有 %d 项进行中的 SFTP 传输任务"), runningXfer)
	if unsaved {
		msg = fmt.Sprintf(trUI("文件 %s 存在尚未写回保存的修改"), fileName)
	}
	c.PendingCloseGuard = &PendingCloseGuardDialog{
		Title:        trUI("确认退出 MewoSSH"),
		Message:      msg + trUI("。立即退出将中断活跃传输并丢弃未保存内容，是否确认退出？"),
		ConfirmLabel: trUI("强制断开并退出"),
		OnConfirm: func() {
			c.Quitting = true
			c.Close()
			quitFn()
		},
	}
}

func (c *Controller) hideMainWindowToTray(hideFn func()) bool {
	if hideFn == nil {
		switch {
		case c.hideWindowTest != nil:
			hideFn = c.hideWindowTest
		case c.Tray != nil && c.Win != nil && !c.Win.IsDestroyed():
			hideFn = c.Win.Hide
		}
	}
	if hideFn == nil {
		return false
	}
	hideFn()
	if c.Tray != nil {
		c.Tray.SetToolTip(fmt.Sprintf(trUI("MewoSSH · 后台运行中（%d 会话 · %d 隧道）"), len(c.Sessions), c.ActiveTunnelCount()))
		c.RefreshTrayMenu()
	}
	return true
}

func (c *Controller) OpenClosePromptModal() {
	c.ClosePromptOpen = true
	c.ClosePromptRemember = false
}

func (c *Controller) ConfirmCloseToTray(remember bool, hideFn func()) {
	c.ClosePromptOpen = false
	c.ClosePromptRemember = false
	if remember {
		c.SetCloseBehavior(CloseBehaviorTray)
	}
	if !c.hideMainWindowToTray(hideFn) {
		c.PushToast(ToastError, trUI("当前系统环境未启用系统托盘"))
	}
}

func (c *Controller) ConfirmCloseQuit(remember bool, quitFn func()) {
	c.ClosePromptOpen = false
	c.ClosePromptRemember = false
	if remember {
		c.SetCloseBehavior(CloseBehaviorQuit)
	}
	c.requestQuitWith(quitFn)
}

func (c *Controller) handleMainWindowClose(hideFn func(), quitFn func()) bool {
	if c.Quitting {
		return false
	}
	if quitFn == nil {
		if c.quitAppTest != nil {
			quitFn = c.quitAppTest
		} else {
			quitFn = func() { mygo.App.Quit() }
		}
	}
	switch c.effectiveCloseBehavior() {
	case CloseBehaviorTray:
		if c.hideMainWindowToTray(hideFn) {
			return true
		}
	case CloseBehaviorAsk:
		c.OpenClosePromptModal()
		return true
	}

	runningXfer := c.HasRunningTransfersForSession("")
	unsaved, fileName := c.anyUnsavedEditor()
	if runningXfer > 0 || unsaved {
		msg := fmt.Sprintf(trUI("当前仍有 %d 项进行中的 SFTP 传输"), runningXfer)
		if unsaved {
			msg = fmt.Sprintf(trUI("在线编辑器中的 %s 尚未保存"), fileName)
		}
		c.PendingCloseGuard = &PendingCloseGuardDialog{
			Title:        trUI("关闭窗口前请确认"),
			Message:      msg + trUI("。关闭将中断连接并丢失未保存更改，确定要退出吗？"),
			ConfirmLabel: trUI("仍然退出"),
			OnConfirm: func() {
				c.Quitting = true
				c.Close()
				quitFn()
			},
		}
		return true
	}
	return false
}

// AttachMainWindowGuards intercepts main window close events according to CloseBehavior:
// keep running in the System Tray, ask the user (with a "remember" option), or quit safely.
func (c *Controller) AttachMainWindowGuards(win *mygo.Window) {
	if win == nil {
		return
	}
	c.applyWindowAppearance(win)
	win.OnClose(func(e *mygo.CloseEvent) {
		var hideFn func()
		if c.Tray != nil {
			hideFn = win.Hide
		}
		if c.handleMainWindowClose(hideFn, func() { mygo.App.Quit() }) {
			e.PreventDefault()
			if c.ClosePromptOpen || c.PendingCloseGuard != nil {
				win.Show()
				win.Focus()
				win.Invalidate()
			}
		}
	})
}

// PopOutSessionWindow detaches a live SessionTab into its own native GPU secondary window without dropping SSH/PTY.
func (c *Controller) PopOutSessionWindow(tab *SessionTab) {
	if tab == nil || c.Win == nil {
		return
	}
	if dw := tab.DetachedWin; dw != nil && !dw.IsDestroyed() {
		dw.Show()
		dw.Focus()
		if tab.DetachedPinned {
			applyNativeWindowTopmost(dw, true)
		}
		return
	}

	tab.DetachedPinned, tab.favoritesOpen = false, false
	dWin := mygo.NewWindow(mygo.WindowOptions{
		Title:           "MewoSSH · " + c.displaySessionName(tab),
		Width:           1120,
		Height:          720,
		MinWidth:        720,
		MinHeight:       460,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: MacOSTrafficLightX, Y: MacOSTrafficLightY},
		TitleBarHeight:       WorkspaceTitleBarHeight,
		Transparent:     true,
		Vibrancy:        c.ResolvedVibrancy(),
		BackgroundColor: c.BackgroundColor(),
		Content: ui.View(func(u *ui.Context) {
			c.renderDetachedWindowView(u, tab)
		}),
	})
	_ = dWin.SetIcon(assets.AppIconPNG())
	c.removeFromDualSessionSplit(tab)
	tab.DetachedWin = dWin
	if c.indexedSession() == tab {
		c.FocusMode = false
	}
	c.DetachedMap[tab.ID] = dWin
	c.applyWindowAppearance(dWin)

	dWin.OnClose(func(e *mygo.CloseEvent) {
		if !tab.closeWithWindow || c.Quitting || tab.DetachedWin != dWin {
			return
		}
		if guard := c.sessionCloseGuard(tab); guard != nil {
			e.PreventDefault()
			tab.closeGuard = guard
			dWin.Invalidate()
		}
	})
	// A newly opened connection belongs to its window. An existing session
	// moved out of the workbench retains the old dock-back-on-close behavior.
	dWin.OnClosed(func() {
		if tab.DetachedWin != dWin {
			return
		}
		tab.DetachedWin = nil
		tab.DetachedPinned, tab.favoritesOpen = false, false
		tab.closeGuard = nil
		delete(c.DetachedMap, tab.ID)
		select {
		case <-c.closed:
			return
		default:
		}
		if tab.closeWithWindow {
			c.CloseTabForce(c.sessionTabIndex(tab))
		} else {
			c.ActionBanner = trUI("独立窗口已合并回主工作台：") + tab.Title
		}
		c.Win.Invalidate()
	})
}

func (c *Controller) SetDetachedWindowPinned(tab *SessionTab, pinned bool) {
	if tab == nil || tab.DetachedPinned == pinned {
		return
	}
	tab.DetachedPinned = pinned
	message := trUI("已取消独立窗口置顶")
	if pinned {
		message = trUI("已开启独立窗口置顶")
	}
	if dw := tab.DetachedWin; dw != nil && !dw.IsDestroyed() {
		if !applyNativeWindowTopmost(dw, pinned) {
			tab.DetachedPinned = !pinned
			if pinned {
				c.PushToast(ToastError, trUI("独立窗口置顶未生效"))
			} else {
				c.PushToast(ToastError, trUI("未能取消独立窗口置顶"))
			}
			dw.Invalidate()
			return
		}
		dw.Invalidate()
	}
	c.PushToast(ToastSuccess, message)
}

func (c *Controller) DockBackSession(tab *SessionTab) {
	c.dockBackSession(tab, true)
}

func (c *Controller) dockBackSession(tab *SessionTab, selectInMain bool) {
	if tab == nil {
		return
	}
	dw := tab.DetachedWin
	tab.DetachedWin = nil
	tab.DetachedPinned, tab.favoritesOpen = false, false
	tab.closeGuard = nil
	tab.closeWithWindow = false
	delete(c.DetachedMap, tab.ID)
	if dw != nil && !dw.IsDestroyed() {
		dw.Close()
	}
	if selectInMain {
		if idx := c.sessionTabIndex(tab); idx != 0 {
			c.SwitchActiveTab(idx)
		}
	}
	c.ShowMainWindow()
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.Win.Invalidate()
	}
}

func tabUsesMainWindow(tab *SessionTab) bool {
	return tab == nil || tab.DetachedWin == nil || tab.DetachedWin.IsDestroyed()
}

func (c *Controller) renderDetachedWindowView(u *ui.Context, tab *SessionTab) {
	base := theme.ApplyPaletteWithFontFamily(u, c.workspacePalette(c.isDark()), c.uiFontFamily())
	if c.Prefs.UIZoom >= 0.8 && c.Prefs.UIZoom <= 1.5 {
		u.SetZoom(c.Prefs.UIZoom)
	}
	c.bind(u, "Ctrl+J", func() {
		if !u.ShortcutRepeated() {
			c.toggleSnippetsModal(tab)
		}
	})
	c.bind(u, "Ctrl+,", func() {
		c.ShowMainWindow()
		c.OpenSettings()
		if c.Win != nil {
			c.Win.Invalidate()
		}
	})
	c.bind(u, "Ctrl+Shift+F", func() { c.openRemoteSearch(tab) })
	c.bind(u, "Ctrl+S", func() {
		if c.StageMode == 2 && tab.Editor != nil {
			c.SaveActiveEditor(tab, false)
		}
	})
	c.bind(u, "Ctrl+F", func() {
		if c.StageMode == 0 || !narrowWorkspace(u) && c.StageMode == 1 {
			c.toggleTerminalFind(tab)
		}
	})
	c.bind(u, "Ctrl+Shift+D", func() { c.SplitSessionPane(tab, SplitHorizontal) })
	c.bind(u, "Ctrl+Shift+E", func() { c.SplitSessionPane(tab, SplitVertical) })
	bar := u.TitleBar()
	backdrop := c.applyWindowBackdrop(u, tab, true)
	p := base.WithSurfaceOpacity(backdrop.cfg.ChassisOpacity, backdrop.cfg.IslandOpacity, backdrop.active())
	allowDrag := !c.hasBlockingOverlay(tab)
	if !c.showsSessionCommandCapsule(u, tab, true) || c.StageMode == 2 {
		tab.favoritesOpen = false
	}

	ui.Column(u.Key("detached-root")).Fill().Background(backdrop.rootColor(base, p)).Children(func() {
		backdrop.renderWallpaper(u, p)
		titlebar := ui.Row(u.Key("det-titlebar")).Height(workspaceTopBarHeight(bar, 38)).FillWidth().Shrink(0).
			Padding(0, bar.Right+10, 0, bar.Left+12).Gap(9).AlignItems(ui.Center)
		if allowDrag {
			titlebar.DragWindow()
		}
		titlebar.Children(func() {
			renderSessionStatusDot(u, p, tab.State)
			name, endpoint := c.displaySessionTabLabel(tab), c.sessionEndpoint(tab)
			ui.Text(u, name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).MaxWidth(180).
				MinWidth(0).SingleLine().TruncateMiddle().Tooltip(name)
			if !tab.IsLocal {
				ui.Text(u, endpoint).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).MaxWidth(260).
					MinWidth(0).SingleLine().TruncateMiddle().Tooltip(endpoint)
			}
			if tab.RTTText != "" {
				ui.Text(u, tab.RTTText).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
			}
			dragFill := ui.Spacer(u.Key("det-titlebar-drag")).FillHeight()
			if allowDrag {
				dragFill.DragWindow()
			}

			label, ink, border := trUI("窗口置顶"), p.TextSecondary, p.BorderSubtle
			if tab.DetachedPinned {
				label, ink, border = trUI("取消置顶"), p.Accent, p.Accent
			}
			pin := applyPressMicro(u, ui.ButtonBase(u.Key("det-pin-"+tab.ID)).Height(28).MinWidth(28).Padding(0, 7).
				Gap(5).Shrink(0).Radius(7).Border(1, border).Center().
				Label(label).Tooltip(label).AccessSelected(tab.DetachedPinned))
			if tab.DetachedPinned {
				pin.Background(p.AccentSoft)
			} else if pin.Hovered() || pin.FocusVisible() {
				pin.Background(p.Hover)
			}
			pin.Children(func() {
				ui.Icon(u, detachedPinIcon).FontSize(13).TextColor(ink)
				if tab.DetachedPinned {
					ui.Text(u, trUI("已置顶")).FontSize(11).TextColor(ink).SingleLine()
				}
			})
			if pin.Clicked() {
				c.SetDetachedWindowPinned(tab, !tab.DetachedPinned)
			}
			dock := applyPressMicro(u, ui.ButtonBase(u.Key("det-dock-back-"+tab.ID)).Height(28).Padding(0, 9).
				Shrink(0).Radius(7).Border(1, p.BorderSubtle).Center().Label(trUI("合并回主窗口")))
			if dock.Hovered() || dock.FocusVisible() {
				dock.Background(p.Hover)
			}
			dock.Children(func() { ui.Text(u, trUI("合并回主窗口")).FontSize(11.5).TextColor(p.TextSecondary).SingleLine() })
			if dock.Clicked() {
				c.DockBackSession(tab)
			}
		})
		ui.Column(u).Grow(1).FillWidth().MinHeight(0).Padding(0, 10, 10, 10).Children(func() {
			backdrop.island(u, p, c.sessionStageShowsTerminal(tab, narrowWorkspace(u))).Children(func() {
				c.renderSessionIsland(u, p, tab, backdrop, true, true)
			})
		})
		toastBottom := float32(20)
		if c.showsSessionCommandCapsule(u, tab, true) {
			toastBottom = c.commandToastInset(u, true)
		}
		renderToastOverlayAt(u, base, c.Toasts, toastBottom, c.DismissToast)
		c.renderSnippetsDialog(u, base, tab)
		if dlg := c.PendingHostKey; dlg != nil && dlg.Tab == tab {
			c.renderPendingHostKeyModal(u, base)
		}
		if dlg := c.PendingAuth; dlg != nil && dlg.Tab == tab {
			c.renderPendingAuthModal(u, base)
		}
		if tab.closeGuard != nil {
			renderCloseGuardModal(u, base, &tab.closeGuard)
		}
		if dlg := c.PendingConflict; dlg != nil && dlg.Tab == tab {
			c.renderConflictModal(u, base)
		}
		if dlg := c.PendingPaste; dlg != nil && dlg.Tab == tab {
			c.renderMultilinePasteModal(u, base)
		}
		if c.libraryDialog.open && c.libraryDialog.tab == tab {
			c.renderLibrary(u, base)
		}
		if c.tail != nil && c.tail.tab == tab {
			c.renderTail(u, base)
		}
		if st := c.remoteSearch; st != nil && st.open && st.tab == tab {
			c.renderRemoteSearch(u, base)
		}
		if dlg := c.SFTPPromptModal; dlg != nil && dlg.Open && dlg.Tab == tab {
			c.renderSFTPPromptModal(u, base)
		}
		if c.ChmodModal.Open && c.ChmodModal.Tab == tab {
			c.renderChmodModal(u, base)
		}
		c.ThemeWipe.Render(u, base)
	})
}
