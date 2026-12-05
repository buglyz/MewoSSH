package workspace

import (
	"fmt"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// InitSystemTray registers the native OS notification-area icon and dynamic quick-action menu.
func (c *Controller) InitSystemTray(trayPNG []byte) {
	if len(trayPNG) == 0 {
		trayPNG = assets.TrayIconPNG()
	}
	tr, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "mewossh-tray",
		Icon:    trayPNG,
		ToolTip: "MewoSSH V1.0 · 远程工作台",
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
	tip := fmt.Sprintf("MewoSSH · %d 会话 · %d 活跃隧道", sessCnt, tunCnt)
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
			Label:    "暂无已保存主机",
			Disabled: true,
		})
	}

	items := []*mygo.MenuItem{
		{
			Label: "显示 MewoSSH 主工作台",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.ShowMainWindow()
			},
		},
		{
			Label: "新建本机终端标签",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.ShowMainWindow()
				c.OpenLocalShellTab()
			},
		},
		{
			Label:   "快捷连接服务器",
			Submenu: hostItems,
		},
		mygo.Separator(),
		{
			Label:    fmt.Sprintf("后台活跃隧道：%d 条", tunCnt),
			Disabled: true,
		},
		{
			Label:    "锁定凭据保险箱 (Vault)",
			Disabled: c.Vault.IsLocked(),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				c.Vault.Lock()
				c.RefreshTrayMenu()
			},
		},
		mygo.Separator(),
		{
			Label: "断开全部连接并退出",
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
	runningXfer := c.HasRunningTransfersForSession("")
	unsaved, fileName := c.anyUnsavedEditor()
	if runningXfer == 0 && !unsaved {
		c.Quitting = true
		c.Close()
		mygo.App.Quit()
		return
	}

	c.ShowMainWindow()
	msg := fmt.Sprintf("当前仍有 %d 项进行中的 SFTP 传输任务", runningXfer)
	if unsaved {
		msg = fmt.Sprintf("文件 %s 存在尚未写回保存的修改", fileName)
	}
	c.PendingCloseGuard = &PendingCloseGuardDialog{
		Title:        "确认退出 MewoSSH",
		Message:      msg + "。立即退出将中断活跃传输并丢弃未保存内容，是否确认退出？",
		ConfirmLabel: "强制断开并退出",
		OnConfirm: func() {
			c.Quitting = true
			c.Close()
			mygo.App.Quit()
		},
	}
}

// AttachMainWindowGuards intercepts main window close events to keep tunnels alive in the System Tray
// or guard against losing in-flight SFTP transfers and unsaved remote edits.
func (c *Controller) AttachMainWindowGuards(win *mygo.Window) {
	if win == nil {
		return
	}
	win.OnClose(func(e *mygo.CloseEvent) {
		if c.Quitting {
			return
		}
		if c.Prefs.MinimizeToTray && c.Tray != nil && c.ActiveTunnelCount() > 0 {
			e.PreventDefault()
			win.Hide()
			c.Tray.SetToolTip(fmt.Sprintf("MewoSSH · 后台保活 %d 条端口转发隧道", c.ActiveTunnelCount()))
			return
		}

		runningXfer := c.HasRunningTransfersForSession("")
		unsaved, fileName := c.anyUnsavedEditor()
		if runningXfer > 0 || unsaved {
			e.PreventDefault()
			win.Show()
			win.Focus()
			msg := fmt.Sprintf("当前仍有 %d 项进行中的 SFTP 传输", runningXfer)
			if unsaved {
				msg = fmt.Sprintf("在线编辑器中的 %s 尚未保存", fileName)
			}
			c.PendingCloseGuard = &PendingCloseGuardDialog{
				Title:        "关闭窗口前请确认",
				Message:      msg + "。关闭将中断连接并丢失未保存更改，确定要退出吗？",
				ConfirmLabel: "仍然退出",
				OnConfirm: func() {
					c.Quitting = true
					c.Close()
					mygo.App.Quit()
				},
			}
		}
	})
}

// PopOutSessionWindow detaches a live SessionTab into its own native GPU secondary window without dropping SSH/PTY.
func (c *Controller) PopOutSessionWindow(tab *SessionTab) {
	if tab == nil || c.Win == nil {
		return
	}
	if tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
		tab.DetachedWin.Show()
		tab.DetachedWin.Focus()
		return
	}

	dWin := mygo.NewWindow(mygo.WindowOptions{
		Title:           "MewoSSH · " + c.displaySessionName(tab),
		Width:           1120,
		Height:          720,
		MinWidth:        720,
		MinHeight:       460,
		TitleBarStyle:   mygo.TitleBarHidden,
		BackgroundColor: c.BackgroundColor(),
		Content: ui.View(func(u *ui.Context) {
			c.renderDetachedWindowView(u, tab)
		}),
	})
	_ = dWin.SetIcon(assets.AppIconPNG())
	tab.DetachedWin = dWin
	c.DetachedMap[tab.ID] = dWin

	// Closing a detached window seamlessly docks the live session back into the main workspace window.
	dWin.OnClosed(func() {
		tab.DetachedWin = nil
		delete(c.DetachedMap, tab.ID)
		c.PostUI(func() {
			c.ActionBanner = "独立窗口已合并回主工作台：" + tab.Title
		})
	})
}

func (c *Controller) DockBackSession(tab *SessionTab) {
	if tab == nil {
		return
	}
	dw := tab.DetachedWin
	tab.DetachedWin = nil
	delete(c.DetachedMap, tab.ID)
	if dw != nil && !dw.IsDestroyed() {
		dw.Close()
	}
	c.ShowMainWindow()
}

func tabUsesMainWindow(tab *SessionTab) bool {
	return tab == nil || tab.DetachedWin == nil || tab.DetachedWin.IsDestroyed()
}

func (c *Controller) renderDetachedWindowView(u *ui.Context, tab *SessionTab) {
	p := theme.ApplyWorkspace(u, c.Prefs.Dark, c.Prefs.ColorScheme, c.Prefs.Font)
	if c.Prefs.UIZoom >= 0.8 && c.Prefs.UIZoom <= 1.5 {
		u.SetZoom(c.Prefs.UIZoom)
	}
	u.OnShortcut(ui.Ctrl, ui.KeyComma, func() {
		c.ShowMainWindow()
		c.OpenSettings()
		if c.Win != nil {
			c.Win.Invalidate()
		}
	})
	bar := u.TitleBar()
	topPad := max(bar.Height, float32(10))

	ui.Column(u).Fill().Background(p.Chassis).Padding(topPad, 10, 10, 10).Children(func() {
		island := ui.Column(u).Fill().Radius(theme.RadiusSurface).Clip().Background(p.Island).Border(1, p.BorderIsland)
		island.Children(func() {
			c.renderSessionIsland(u, p, tab, true)
		})
		renderToastOverlay(u, p, c.Toasts, c.DismissToast)
		if dlg := c.PendingConflict; dlg != nil && dlg.Tab == tab {
			c.renderConflictModal(u, p)
		}
		if dlg := c.PendingPaste; dlg != nil && dlg.Tab == tab {
			c.renderMultilinePasteModal(u, p)
		}
		if dlg := c.SFTPPromptModal; dlg != nil && dlg.Open && dlg.Tab == tab {
			c.renderSFTPPromptModal(u, p)
		}
		if c.ChmodModal.Open && c.ChmodModal.Tab == tab {
			c.renderChmodModal(u, p)
		}
	})
}
