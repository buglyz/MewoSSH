package workspace

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func (c *Controller) maskEndpoint(user, host string, port int) string {
	raw := fmt.Sprintf("%s@%s", user, host)
	if port != 22 && port > 0 {
		raw = fmt.Sprintf("%s@%s:%d", user, host, port)
	}
	return vault.RedactDisplay(raw, c.PrivacyMask, user)
}

func (c *Controller) broadcastCount() int {
	n := 0
	for _, s := range c.Sessions {
		if s.InBroadcast && s.State == SessionConnected {
			n++
		}
	}
	return n
}

func (c *Controller) View(u *ui.Context) {
	p := theme.Apply(u, c.Prefs.Dark)
	if c.Prefs.UIZoom >= 0.8 && c.Prefs.UIZoom <= 1.5 {
		u.SetZoom(c.Prefs.UIZoom)
	}

	// Global Keyboard Shortcuts
	u.OnShortcut(ui.Ctrl, ui.KeyK, func() {
		c.CmdPaletteOpen = !c.CmdPaletteOpen
		c.CmdPaletteCursor = 0
	})
	u.OnShortcut(ui.Ctrl, ui.KeyB, func() {
		c.ShowWing = !c.ShowWing
	})
	u.OnShortcut(ui.Ctrl, ui.KeyT, func() {
		c.OpenLocalShellTab()
	})
	u.OnShortcut(ui.Ctrl, ui.KeyN, func() {
		c.OpenNewHostModal()
	})
	u.OnShortcut(ui.Ctrl, ui.KeyComma, func() {
		c.SwitchActiveTab(0)
		c.SwitchHubSection(3)
	})
	u.OnShortcut(ui.Ctrl, ui.KeyF, func() {
		if c.ActiveSession() != nil && c.StageMode != 2 {
			c.TermFindOpen = !c.TermFindOpen
		}
	})
	u.OnShortcut(ui.Ctrl, ui.KeyS, func() {
		if tab := c.ActiveSession(); tab != nil && c.StageMode == 2 && tab.Editor != nil {
			c.SaveActiveEditor(tab, tab.Editor.HasConflict)
		}
	})
	u.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyD, func() {
		if tab := c.ActiveSession(); tab != nil {
			c.SplitSessionPane(tab, SplitHorizontal)
		}
	})
	u.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyE, func() {
		if tab := c.ActiveSession(); tab != nil {
			c.SplitSessionPane(tab, SplitVertical)
		}
	})
	u.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyEnter, func() {
		if tab := c.ActiveSession(); tab != nil {
			c.TogglePaneZoom(tab)
		}
	})
	u.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyN, func() {
		if tab := c.ActiveSession(); tab != nil {
			c.PopOutSessionWindow(tab)
		}
	})

	// Seamless L-Shaped Matte Chassis + 14px Floating Main Stage Island (Smooth Theme Transition)
	ui.Column(u).Fill().Background(p.Chassis).Transition(theme.TransSurface()).Children(func() {
		c.renderSeamlessTopBar(u, p)

		body := ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch)
		body.Children(func() {
			if c.ShowWing {
				c.renderRecessedTray(u, p)
			}

			leftPad := float32(0)
			if !c.ShowWing {
				leftPad = 10
			}
			ui.Column(u).Grow(1).FillHeight().Padding(0, 10, 10, leftPad).Transition(theme.TransMicro()).Children(func() {
				island := ui.Column(u).Fill().Radius(14).Clip().Background(p.Island).Transition(theme.TransSurface())
				if c.BroadcastMode && c.ActiveTabIdx > 0 {
					island.Border(1.5, p.Vermilion)
				} else {
					island.Border(1, p.BorderIsland)
				}
				if p.Dark {
					island.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28))
				} else {
					island.Shadow(0, 6, 20, 0, ui.RGBA(24, 24, 27, 0.055))
				}

				island.Children(func() {
					if tab := c.ActiveSession(); tab != nil {
						ui.Column(u.Key("stage-sess-" + tab.ID)).Fill().Transition(theme.TransPage(c.TabSlideDir)).Children(func() {
							if tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
								c.renderDetachedPlaceholderIsland(u, p, tab)
							} else {
								c.renderSessionIsland(u, p, tab, false)
							}
						})
					} else {
						ui.Column(u.Key("stage-hub")).Fill().Transition(theme.TransPage(c.TabSlideDir)).Children(func() {
							c.renderHubIsland(u, p)
						})
					}
				})
			})
		})

		renderToastOverlay(u, p, c.Toasts, c.DismissToast)
		c.renderAllModals(u, p)
	})
}

func (c *Controller) renderDetachedPlaceholderIsland(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
		ui.Column(u).MaxWidth(400).Padding(22, 26).Gap(14).Radius(12).Background(p.SubSheet).Transition(theme.TransModalPanel()).Children(func() {
			ui.Text(u, tab.Title+" · 独立窗口运行中").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			ui.Row(u).Gap(10).Children(func() {
				focBtn := applyPressMicro(ui.ButtonBase(u.Key("det-focus-" + tab.ID)).Height(32).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
				focBtn.Children(func() { ui.Text(u, "定位窗口").FontSize(12).TextColor(p.TextPrimary) })
				if focBtn.Clicked() && tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
					tab.DetachedWin.Show()
					tab.DetachedWin.Focus()
				}

				dockBtn := applyPressMicro(ui.ButtonBase(u.Key("det-dock-" + tab.ID)).Height(32).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
				dockBtn.Children(func() { ui.Text(u, "合并回主窗口").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
				if dockBtn.Clicked() {
					c.DockBackSession(tab)
				}
			})
		})
	})
}

func (c *Controller) renderSeamlessTopBar(u *ui.Context, p theme.Palette) {
	bar := u.TitleBar()
	h := max(bar.Height, float32(42))

	ui.Row(u).Height(h).FillWidth().
		Padding(0, bar.Right+12, 0, bar.Left+14).
		AlignItems(ui.Center).
		DragWindow().
		Transition(theme.TransSurface()).
		Children(func() {
			leftW := float32(210)
			if !c.ShowWing {
				leftW = 128
			}
			ui.Row(u).Width(leftW).Shrink(0).Gap(8).AlignItems(ui.Center).Transition(theme.TransMicro()).Children(func() {
				sideBtn := applyPressMicro(ui.ButtonBase(u.Key("toggle-wing")).
					Padding(6).Radius(7).Label("切换侧边栏").Tooltip("切换侧边栏 (Ctrl+B)"))
				if sideBtn.Hovered() {
					sideBtn.Background(p.Hover)
				}
				sideBtn.Children(func() {
					ui.Icon(u, theme.IconSidebar).FontSize(14.5).TextColor(p.TextSecondary)
				})
				if sideBtn.Clicked() {
					c.ShowWing = !c.ShowWing
				}

				ui.Text(u, "MewoSSH").Font(theme.UIFont).FontSize(13).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary).SingleLine()
			})

			// Fixed Hub Entry + Dynamic Live Session Tabs
			ui.Row(u).Gap(3).AlignItems(ui.Center).Children(func() {
				hubActive := c.ActiveTabIdx == 0
				hubTab := applyPressMicro(ui.ButtonBase(u.Key("ctab-hub")).Height(29).Padding(0, 10).Gap(6).Radius(7).AlignItems(ui.Center))
				if hubActive {
					hubTab.Background(p.TrayActive)
				} else if hubTab.Hovered() {
					hubTab.Background(p.Hover)
				}
				hubTab.Children(func() {
					ui.Icon(u, theme.IconGrid).FontSize(12.5).TextColor(p.TextSecondary)
					col := p.TextSecondary
					if hubActive {
						col = p.TextPrimary
					}
					t := ui.Text(u, "工作台").FontSize(12).TextColor(col).SingleLine()
					if hubActive {
						t.FontWeight(500)
					}
				})
				if hubTab.Clicked() {
					c.SwitchActiveTab(0)
				}

				for i, sess := range c.Sessions {
					tIdx := i + 1
					s := sess
					active := c.ActiveTabIdx == tIdx
					tab := ui.Row(u.Key("sess-tab-"+s.ID)).Height(29).Padding(0, 6, 0, 10).Gap(6).Radius(7).
						AlignItems(ui.Center).Transition(theme.TransListItem(i))
					if active {
						tab.Background(p.TrayActive)
					} else if tab.Hovered() {
						tab.Background(p.Hover)
					}
					tab.Children(func() {
						clickArea := applyPressMicro(ui.ButtonBase(u.Key("sess-sel-" + s.ID)).Height(27).Gap(6).AlignItems(ui.Center))
						clickArea.Children(func() {
							if s.State == SessionConnecting {
								ui.Spinner(u).FontSize(10.5).TextColor(p.Live)
							} else {
								dotCol := p.Live
								if s.State == SessionDisconnected {
									dotCol = p.Vermilion
								} else if c.BroadcastMode && s.InBroadcast {
									dotCol = p.Vermilion
								}
								ui.Box(u).Size(6, 6).Radius(99).Background(dotCol).Transition(theme.TransMicro())
							}

							col := p.TextSecondary
							if active {
								col = p.TextPrimary
							}
							txt := ui.Text(u, s.Title).FontSize(12).TextColor(col).SingleLine()
							if active {
								txt.FontWeight(500)
							}
							if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
								ui.Text(u, "独立").FontSize(9.5).TextColor(p.Live).SingleLine()
							} else if active && s.RTTText != "" {
								ui.Text(u, s.RTTText).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							}
						})
						if clickArea.Clicked() {
							c.SwitchActiveTab(tIdx)
							if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
								s.DetachedWin.Show()
								s.DetachedWin.Focus()
							}
						}

						if active || tab.Hovered() {
							xBtn := applyPressMicro(ui.ButtonBase(u.Key("sess-close-" + s.ID)).Padding(3).Radius(4).Label("关闭会话"))
							if xBtn.Hovered() {
								xBtn.Background(p.Hover)
							}
							xBtn.Children(func() {
								ui.Icon(u, theme.IconClose).FontSize(10.5).TextColor(p.TextMuted)
							})
							if xBtn.Clicked() {
								c.RequestCloseTab(tIdx)
							}
						}
					})

					cm := ui.ContextMenuBase(u, tab, &s.TabMenuOpen)
					cm.Popup(func(panel ui.Element) {
						panel.Width(204).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
						panel.Children(func() {
							if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
								renderContextMenuItem(u, cm, p, theme.IconSidebar, "合并回主窗口", "", false, func() {
									c.DockBackSession(s)
								})
							} else {
								renderContextMenuItem(u, cm, p, theme.IconExternal, "独立窗口打开", "Ctrl+Shift+N", false, func() {
									c.PopOutSessionWindow(s)
								})
							}
							renderContextMenuItem(u, cm, p, theme.IconSplitRight, "水平分屏", "Ctrl+Shift+D", false, func() {
								c.SwitchActiveTab(tIdx)
								c.SplitSessionPane(s, SplitHorizontal)
							})
							renderContextMenuItem(u, cm, p, theme.IconDockBottom, "垂直分屏", "Ctrl+Shift+E", false, func() {
								c.SwitchActiveTab(tIdx)
								c.SplitSessionPane(s, SplitVertical)
							})
							renderContextMenuItem(u, cm, p, theme.IconTrash, "关闭会话", "", true, func() {
								c.RequestCloseTab(tIdx)
							})
						})
					})
				}

				locBtn := applyPressMicro(ui.ButtonBase(u.Key("top-local-shell")).Height(27).Padding(0, 8).Gap(5).Radius(7).
					AlignItems(ui.Center).Tooltip("新建本机终端 (Ctrl+T)"))
				if locBtn.Hovered() {
					locBtn.Background(p.Hover)
				}
				locBtn.Children(func() {
					ui.Icon(u, theme.IconTerminal).FontSize(12.5).TextColor(p.TextMuted)
				})
				if locBtn.Clicked() {
					c.OpenLocalShellTab()
				}

				plusBtn := applyPressMicro(ui.ButtonBase(u.Key("top-new-ssh")).Padding(5, 7).Radius(7).Label("新建主机").Tooltip("新建主机 (Ctrl+N)"))
				if plusBtn.Hovered() {
					plusBtn.Background(p.Hover)
				}
				plusBtn.Children(func() {
					ui.Icon(u, theme.IconPlus).FontSize(13.5).TextColor(p.TextMuted)
				})
				if plusBtn.Clicked() {
					c.OpenNewHostModal()
				}
			})

			ui.Spacer(u)

			// Right Control Cluster
			ui.Row(u).Gap(4).AlignItems(ui.Center).Children(func() {
				cmdBtn := applyPressMicro(ui.ButtonBase(u.Key("top-cmdk")).Height(27).Padding(0, 9).Gap(6).Radius(7).
					Border(1, p.BorderSubtle).AlignItems(ui.Center).Tooltip("命令面板 (Ctrl+K)"))
				if cmdBtn.Hovered() {
					cmdBtn.Background(p.Hover)
				}
				cmdBtn.Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(12).TextColor(p.TextMuted)
					ui.Text(u, "搜索").FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
					ui.Text(u, "Ctrl+K").Font(theme.MonoFont).FontSize(10).TextColor(p.TextMuted).SingleLine()
				})
				if cmdBtn.Clicked() {
					c.CmdPaletteOpen = true
					c.CmdPaletteCursor = 0
				}

				// Live Transfer Queue Trigger & Anchored Popover
				runningCnt, speedSum := c.transferSummary()
				xferBtn := applyPressMicro(ui.ButtonBase(u.Key("top-xfer")).Height(28).Padding(0, 9).Gap(6).Radius(7).
					AlignItems(ui.Center).Label("传输队列").Tooltip("传输队列"))
				if c.ShowTransfers {
					xferBtn.Background(p.LiveSoft).Border(1, p.Live)
				} else if xferBtn.Hovered() {
					xferBtn.Background(p.Hover)
				}
				xferBtn.Children(func() {
					if runningCnt > 0 {
						ui.Spinner(u).FontSize(11).TextColor(p.Live)
						ui.Text(u, fmt.Sprintf("%s/s", mewosftp.FormatIECBytes(speedSum))).
							Font(theme.MonoFont).FontSize(11.5).TextColor(p.Live).SingleLine()
					} else {
						ui.Icon(u, theme.IconTransfer).FontSize(13).TextColor(p.TextSecondary)
					}
				})
				if xferBtn.Clicked() {
					c.ShowTransfers = !c.ShowTransfers
				}
				c.renderAnchoredTransferPopover(u, p, xferBtn)

				// Privacy Shutter
				privBtn := applyPressMicro(ui.ButtonBase(u.Key("top-privacy")).Height(28).Padding(0, 8).Gap(5).Radius(7).
					AlignItems(ui.Center).Label("隐私脱敏").Tooltip("切换地址脱敏"))
				if c.PrivacyMask {
					privBtn.Background(p.VermilionSoft)
				} else if privBtn.Hovered() {
					privBtn.Background(p.Hover)
				}
				privBtn.Children(func() {
					ic := theme.IconEye
					col := p.TextSecondary
					if c.PrivacyMask {
						ic = theme.IconEyeOff
						col = p.Vermilion
					}
					ui.Icon(u, ic).FontSize(14).TextColor(col).ContentTransition(ui.ContentTransition{})
					if c.PrivacyMask {
						ui.Text(u, "已脱敏").FontSize(11.5).FontWeight(500).TextColor(p.Vermilion).SingleLine()
					}
				})
				if privBtn.Clicked() {
					c.SetAppearance(c.Prefs.Dark, !c.PrivacyMask)
				}

				// Theme Switch (Smooth Icon + Surface Transition)
				thIcon := theme.IconSun
				if !c.Prefs.Dark {
					thIcon = theme.IconMoon
				}
				thBtn := applyPressMicro(ui.ButtonBase(u.Key("top-theme")).Padding(6, 7).Radius(7).Label("切换主题").Tooltip("切换深色 / 浅色主题"))
				if thBtn.Hovered() {
					thBtn.Background(p.Hover)
				}
				thBtn.Children(func() {
					ui.Icon(u, thIcon).FontSize(14).TextColor(p.TextSecondary).ContentTransition(ui.ContentTransition{})
				})
				if thBtn.Clicked() {
					c.SetAppearance(!c.Prefs.Dark, c.PrivacyMask)
				}

				// Preferences Trigger
				prefBtn := applyPressMicro(ui.ButtonBase(u.Key("top-settings")).Padding(6, 7).Radius(7).Label("设置").Tooltip("设置 (Ctrl+,)"))
				if prefBtn.Hovered() {
					prefBtn.Background(p.Hover)
				}
				prefBtn.Children(func() {
					ui.Icon(u, theme.IconSettings).FontSize(14).TextColor(p.TextSecondary)
				})
				if prefBtn.Clicked() {
					c.SwitchActiveTab(0)
					c.SwitchHubSection(3)
				}
			})
		})
}

func (c *Controller) transferSummary() (running int, speedBps int64) {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	for _, xf := range c.Transfers {
		if xf.Status == core.TransferRunning || xf.Status == core.TransferQueued {
			running++
			speedBps += xf.SpeedBps
		}
	}
	return running, speedBps
}

// --- Clean Left Sidebar (Zero "体征 / 片段 / 进程" Clutter, Requirement 5) ---

func (c *Controller) renderRecessedTray(u *ui.Context, p theme.Palette) {
	ui.Column(u.Key("left-sidebar")).Width(220).FillHeight().Shrink(0).
		Padding(6, 12, 14, 12).
		Transition(theme.TransSidebarWidth()).
		Children(func() {
			if tab := c.ActiveSession(); tab != nil {
				c.renderSessionSidebar(u, p)
			} else {
				c.renderHubTray(u, p)
			}
		})
}

func (c *Controller) renderHubTray(u *ui.Context, p theme.Palette) {
	ui.Column(u).Fill().Gap(10).Children(func() {
		ui.Scroll(u).Grow(1).FillWidth().Children(func() {
			ui.Column(u).FillWidth().Gap(18).Children(func() {
				ui.Column(u).Gap(2).Children(func() {
					ui.Text(u, "导航").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Padding(0, 8, 4, 8)
					renderBraunTrayNavRow(u, p, "hub-m0", theme.IconServer, "主机", fmt.Sprintf("%d", len(c.Connections)), c.HubSection == 0, func() {
						c.SwitchHubSection(0)
					})
					renderBraunTrayNavRow(u, p, "hub-m1", theme.IconKey, "密钥与凭据", fmt.Sprintf("%d", len(c.SSHKeys)), c.HubSection == 1, func() {
						c.SwitchHubSection(1)
					})
					renderBraunTrayNavRow(u, p, "hub-m2", theme.IconRoute, "端口转发", fmt.Sprintf("%d", len(c.ForwardRules)+len(c.Proxies)), c.HubSection == 2, func() {
						c.SwitchHubSection(2)
					})
					renderBraunTrayNavRow(u, p, "hub-m3", theme.IconSettings, "设置", "", c.HubSection == 3, func() {
						c.SwitchHubSection(3)
					})
				})

				if c.HubSection == 0 {
					favCount := 0
					groupCounts := map[string]int{}
					folderCounts := map[string]int{}
					var groupOrder []string
					for _, cn := range c.Connections {
						if cn.Favorite {
							favCount++
						}
						if cn.FolderID != "" {
							folderCounts[cn.FolderID]++
						}
						if groupCounts[cn.GroupName] == 0 {
							groupOrder = append(groupOrder, cn.GroupName)
						}
						groupCounts[cn.GroupName]++
					}

					ui.Column(u).Gap(2).Transition(theme.TransCollapseVertical()).Children(func() {
						ui.Row(u).Padding(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
							ui.Text(u, "分组").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
							nf := applyPressMicro(ui.ButtonBase(u.Key("tray-new-folder")).Padding(2, 4).Radius(4).Tooltip("新建文件夹"))
							if nf.Hovered() {
								nf.Background(p.Hover)
							}
							nf.Children(func() { ui.Icon(u, theme.IconFolderPlus).FontSize(12).TextColor(p.TextMuted) })
							if nf.Clicked() {
								c.FolderModal = FolderDraft{Open: true, ParentID: c.ActiveFolderID}
							}
						})

						allAct := c.HomeFilter == "全部主机" && c.ActiveFolderID == "" && !c.OnlyFavorites
						renderBraunTrayNavRow(u, p, "grp-all", nil, "全部主机", fmt.Sprintf("%d", len(c.Connections)), allAct, func() {
							c.HomeFilter = "全部主机"
							c.ActiveFolderID = ""
							c.OnlyFavorites = false
						})
						if favCount > 0 || c.OnlyFavorites {
							renderBraunTrayNavRow(u, p, "grp-fav", theme.IconStar, "收藏", fmt.Sprintf("%d", favCount), c.OnlyFavorites, func() {
								c.OnlyFavorites = !c.OnlyFavorites
								c.ActiveFolderID = ""
							})
						}

						c.renderFolderTreeRows(u, p, "", 0, folderCounts)

						for i, g := range groupOrder {
							grp := g
							act := c.HomeFilter == grp && c.ActiveFolderID == "" && !c.OnlyFavorites
							renderBraunTrayNavRow(u, p, fmt.Sprintf("grp-%d", i), nil, grp, fmt.Sprintf("%d", groupCounts[grp]), act, func() {
								c.HomeFilter = grp
								c.ActiveFolderID = ""
								c.OnlyFavorites = false
							})
						}
					})
				}
			})
		})

		// Pinned Bottom-Left Status Card (Requirement 1)
		ui.Column(u.Key("hub-bottom-status")).FillWidth().Shrink(0).
			Padding(10, 11).Gap(6).Radius(10).
			Background(p.Island).Border(1, p.BorderSubtle).
			Transition(theme.TransSurface()).
			Children(func() {
				ui.Row(u).AlignItems(ui.Center).MarginBottom(1).Children(func() {
					ui.Text(u, "状态").FontSize(11).FontWeight(600).TextColor(p.TextMuted).Grow(1)
					dotCol := p.Live
					if c.Vault.IsLocked() {
						dotCol = p.Vermilion
					}
					ui.Box(u).Size(6, 6).Radius(99).Background(dotCol)
				})
				vTxt := "已解锁"
				if c.Vault.IsLocked() {
					vTxt = "已锁定"
				}
				renderQuietKeyVal(u, p, "保险箱", vTxt)
				renderQuietKeyVal(u, p, "密钥", fmt.Sprintf("%d", len(c.SSHKeys)))
				renderQuietKeyVal(u, p, "活跃隧道", fmt.Sprintf("%d", c.ActiveTunnelCount()))
			})
	})
}

func (c *Controller) hasChildFolder(parentID string) bool {
	for _, f := range c.Folders {
		if f.ParentID == parentID {
			return true
		}
	}
	return false
}

func (c *Controller) renderFolderTreeRows(u *ui.Context, p theme.Palette, parentID string, depth int, counts map[string]int) {
	if depth > 2 {
		return
	}
	for _, f := range c.Folders {
		if f.ParentID != parentID {
			continue
		}
		fld := f
		hasSub := c.hasChildFolder(fld.ID)
		collapsed := c.CollapsedFolders[fld.ID]
		act := c.ActiveFolderID == fld.ID

		ui.Row(u.Key("fld-wrap-"+fld.ID)).AlignItems(ui.Center).PaddingLeft(float32(depth * 10)).Transition(theme.TransCollapseVertical()).Children(func() {
			if hasSub {
				tog := applyPressMicro(ui.ButtonBase(u.Key("fld-exp-" + fld.ID)).Size(18, 26).Radius(4).Justify(ui.Center).AlignItems(ui.Center))
				ic := theme.IconChevronD
				if collapsed {
					ic = theme.IconChevronR
				}
				tog.Children(func() { ui.Icon(u, ic).FontSize(10.5).TextColor(p.TextMuted) })
				if tog.Clicked() {
					c.CollapsedFolders[fld.ID] = !collapsed
				}
			}
			ui.Column(u).Grow(1).Children(func() {
				renderBraunTrayNavRow(u, p, "fld-"+fld.ID, theme.IconFolder, fld.Name, fmt.Sprintf("%d", counts[fld.ID]), act, func() {
					c.ActiveFolderID = fld.ID
					c.HomeFilter = "全部主机"
					c.OnlyFavorites = false
				})
			})
		})

		if hasSub && !collapsed {
			c.renderFolderTreeRows(u, p, fld.ID, depth+1, counts)
		}
	}
}

func (c *Controller) renderSessionSidebar(u *ui.Context, p theme.Palette) {
	tab := c.ActiveSession()
	ui.Column(u).Fill().Gap(10).Children(func() {
		ui.Scroll(u).Grow(1).FillWidth().Children(func() {
			ui.Column(u).FillWidth().Gap(18).Children(func() {
				// Active Sessions List
				ui.Column(u).Gap(2).Children(func() {
					ui.Row(u).Padding(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
						ui.Text(u, "会话").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
						if c.BroadcastMode {
							ui.Text(u, "群发勾选").FontSize(10.5).TextColor(p.Vermilion)
						} else {
							ui.Text(u, fmt.Sprintf("%d", len(c.Sessions))).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
						}
					})

					for i, s := range c.Sessions {
						tIdx := i + 1
						sess := s
						isFocused := c.ActiveTabIdx == tIdx
						row := applyPressMicro(ui.ButtonBase(u.Key("tray-sess-" + sess.ID)).
							Padding(7, 8, 7, 0).Radius(8).FillWidth().AlignItems(ui.Center))
						if isFocused {
							row.Background(p.TrayActive)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							tickCol := ui.Transparent
							if isFocused {
								tickCol = p.Vermilion
							}
							ui.Box(u).Size(2.5, 15).Radius(2).Background(tickCol).Transition(theme.TransMicro()).MarginRight(5.5)

							ui.Column(u).Grow(1).Gap(1).Children(func() {
								ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
									col := p.TextSecondary
									if isFocused {
										col = p.TextPrimary
									}
									txt := ui.Text(u, sess.Title).FontSize(12.5).TextColor(col).Grow(1).SingleLine()
									if isFocused {
										txt.FontWeight(500)
									}
									if c.BroadcastMode {
										renderCheckSquare(u, p, sess.InBroadcast, p.Vermilion)
									} else if sess.State == SessionConnecting {
										ui.Spinner(u).FontSize(10.5).TextColor(p.Live)
									} else {
										ui.Text(u, sess.RTTText).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
									}
								})
								sub := "本机 Shell"
								if !sess.IsLocal {
									sub = c.maskEndpoint(sess.ConnCfg.Username, sess.ConnCfg.Host, sess.ConnCfg.Port)
								}
								ui.Text(u, sub).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							})
						})
						if row.Clicked() {
							if c.BroadcastMode {
								sess.InBroadcast = !sess.InBroadcast
							} else {
								c.SwitchActiveTab(tIdx)
							}
						}
					}
				})

				// Quick Port-Forward Toggles (Only shown when real rules exist)
				if len(c.ForwardRules) > 0 {
					ui.Column(u).Gap(4).Transition(theme.TransCollapseVertical()).Children(func() {
						ui.Row(u).PaddingX(8).AlignItems(ui.Center).Children(func() {
							ui.Text(u, "端口转发").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
							more := applyPressMicro(ui.ButtonBase(u.Key("tray-tun-more")).Padding(2, 4).Radius(4))
							more.Children(func() { ui.Text(u, "管理 →").FontSize(10.5).TextColor(p.TextMuted) })
							if more.Clicked() {
								c.SwitchActiveTab(0)
								c.SwitchHubSection(2)
							}
						})
						limit := min(4, len(c.ForwardRules))
						for i := 0; i < limit; i++ {
							rule := c.ForwardRules[i]
							st := c.Tunnels.Stats(rule.ID)
							busy := c.ConnectingTunnels[rule.ID]
							tRow := applyPressMicro(ui.ButtonBase(u.Key("tr-pf-" + rule.ID)).Padding(6, 8).Radius(7).FillWidth())
							if tRow.Hovered() {
								tRow.Background(p.Hover)
							}
							tRow.Children(func() {
								ui.Column(u).Grow(1).Gap(2).Children(func() {
									ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
										ui.Text(u, "-"+rule.Kind).Font(theme.MonoFont).FontSize(10.5).FontWeight(600).TextColor(p.TextMuted)
										ui.Text(u, rule.Name).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).Grow(1).SingleLine()
										if busy {
											ui.Spinner(u).FontSize(11).TextColor(p.Live)
										} else {
											renderMicroPillSwitch(u, p, st.Active)
										}
									})
									route := fmt.Sprintf(":%d ▸ %s:%d", rule.BindPort, rule.TargetHost, rule.TargetPort)
									if rule.Kind == "D" {
										route = fmt.Sprintf(":%d ▸ SOCKS5", rule.BindPort)
									}
									ui.Text(u, vault.RedactDisplay(route, c.PrivacyMask)).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
								})
							})
							if tRow.Clicked() {
								c.ToggleTunnelRule(rule)
							}
						}
					})
				}
			})
		})

		// Bottom-Left Pinned Server Performance Switcher + Server Info Card (Requirement 2)
		if tab != nil {
			c.renderSessionBottomLeftDock(u, p, tab)
		}
	})
}

func metricBarColor(p theme.Palette, pct float64) ui.Color {
	if pct >= 88 {
		return p.Vermilion
	}
	if pct >= 72 {
		return ui.Hex("#F59E0B")
	}
	return p.Live
}

func formatCompactGiB(b uint64) string {
	if b == 0 {
		return "0B"
	}
	const gib = float64(1024 * 1024 * 1024)
	const mib = float64(1024 * 1024)
	if float64(b) >= gib*0.8 {
		return fmt.Sprintf("%.1fG", float64(b)/gib)
	}
	return fmt.Sprintf("%.0fM", float64(b)/mib)
}

func (c *Controller) renderSessionBottomLeftDock(u *ui.Context, p theme.Palette, tab *SessionTab) {
	m := tab.Metrics
	ui.Column(u.Key("sess-bottom-dock")).FillWidth().Shrink(0).Gap(6).Children(func() {
		// 1. Switchable Server Performance Usage Card
		ui.Column(u.Key("sess-perf-card")).FillWidth().Padding(9, 10).Gap(8).Radius(10).
			Background(p.Island).Border(1, p.BorderSubtle).
			Transition(theme.TransSurface()).
			Children(func() {
				ui.Row(u).AlignItems(ui.Center).Gap(4).Children(func() {
					ui.Text(u, "性能占用").FontSize(11).FontWeight(600).TextColor(p.TextSecondary).Grow(1).SingleLine()

					ui.Row(u).Padding(1.5).Gap(1).Radius(6).Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
						tabs := []string{"核心", "存储", "网络"}
						for i, lb := range tabs {
							idx := i
							act := c.PerfPanelTab == idx
							seg := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("perf-seg-%d", idx))).
								Height(19).Padding(0, 5.5).Radius(4.5).AlignItems(ui.Center))
							if act {
								seg.Background(p.Dock)
							} else if seg.Hovered() {
								seg.Background(p.Hover)
							}
							seg.Children(func() {
								col := p.TextMuted
								if act {
									col = p.TextPrimary
								}
								txt := ui.Text(u, lb).FontSize(10.5).TextColor(col).SingleLine()
								if act {
									txt.FontWeight(600)
								}
							})
							if seg.Clicked() {
								c.SwitchPerfPanelTab(idx)
							}
						}
					})
				})

				ui.Column(u.Key(fmt.Sprintf("perf-body-%d-%s", c.PerfPanelTab, tab.ID))).FillWidth().Gap(7).
					Transition(theme.TransPage(c.PerfSlideDir)).
					Children(func() {
						if tab.State == SessionConnecting {
							ui.Row(u).Height(42).Gap(7).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
								ui.Spinner(u).FontSize(11.5).TextColor(p.Live)
								ui.Text(u, "正在连接并采样...").FontSize(11).TextColor(p.TextMuted)
							})
							return
						}
						if tab.State == SessionDisconnected {
							ui.Row(u).Height(42).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
								ui.Text(u, "连接已断开").FontSize(11).TextColor(p.TextMuted)
							})
							return
						}
						if m.Unsupported {
							ui.Row(u).Height(42).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
								ui.Text(u, "远端环境不支持实时采样").FontSize(11).TextColor(p.TextMuted)
							})
							return
						}

						switch c.PerfPanelTab {
						case 1:
							// Storage: Primary Disk + Swap / Secondary Disk
							mntLabel := "磁盘"
							if m.DiskMount != "" {
								mntLabel = "磁盘 " + m.DiskMount
							}
							diskVal := fmt.Sprintf("%.0f%%", m.DiskUsedPct)
							if m.DiskTotalBytes > 0 {
								diskVal = fmt.Sprintf("%s / %s", formatCompactGiB(m.DiskUsedBytes), formatCompactGiB(m.DiskTotalBytes))
							}
							ui.Column(u).Gap(3).FillWidth().Children(func() {
								ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
									ui.Text(u, mntLabel).FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
									ui.Text(u, diskVal).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).
										ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
								})
								renderThinTrack(u, p.BorderSubtle, metricBarColor(p, m.DiskUsedPct), float32(m.DiskUsedPct/100.0), 4)
							})

							if m.SwapTotalBytes > 0 {
								swPct := float64(m.SwapUsedBytes) / float64(m.SwapTotalBytes) * 100.0
								ui.Column(u).Gap(3).FillWidth().Children(func() {
									ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
										ui.Text(u, "交换空间").FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
										ui.Text(u, fmt.Sprintf("%s / %s", formatCompactGiB(m.SwapUsedBytes), formatCompactGiB(m.SwapTotalBytes))).
											Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).
											ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
									})
									renderThinTrack(u, p.BorderSubtle, metricBarColor(p, swPct), float32(swPct/100.0), 4)
								})
							} else if len(m.Disks) > 1 {
								d2 := m.Disks[1]
								ui.Column(u).Gap(3).FillWidth().Children(func() {
									ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
										ui.Text(u, "磁盘 "+d2.Mount).FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
										ui.Text(u, fmt.Sprintf("%s / %s", formatCompactGiB(d2.UsedBytes), formatCompactGiB(d2.TotalBytes))).
											Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).
											ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
									})
									renderThinTrack(u, p.BorderSubtle, metricBarColor(p, d2.UsedPct), float32(d2.UsedPct/100.0), 4)
								})
							} else {
								avail := uint64(0)
								if m.DiskTotalBytes > m.DiskUsedBytes {
									avail = m.DiskTotalBytes - m.DiskUsedBytes
								}
								renderQuietKeyVal(u, p, "可用容量", formatCompactGiB(avail))
							}

						case 2:
							// Network & Load
							ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
								ui.Text(u, "下行速率 ↓").FontSize(11).TextColor(p.TextSecondary).Grow(1)
								ui.Text(u, mewosftp.FormatIECBytes(int64(m.NetRxBps))+"/s").Font(theme.MonoFont).FontSize(10.5).FontWeight(600).TextColor(p.Live).
									ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
							})
							ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
								ui.Text(u, "上行速率 ↑").FontSize(11).TextColor(p.TextSecondary).Grow(1)
								ui.Text(u, mewosftp.FormatIECBytes(int64(m.NetTxBps))+"/s").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).
									ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
							})
							if !tab.IsLocal && (m.Load1 > 0 || m.Load5 > 0) {
								renderQuietKeyVal(u, p, "系统负载", fmt.Sprintf("%.2f · %.2f", m.Load1, m.Load5))
							} else {
								renderQuietKeyVal(u, p, "运行时长", monitor.FormatUptime(m.UptimeSec))
							}

						default:
							// Core: CPU & Memory
							ui.Column(u).Gap(3).FillWidth().Children(func() {
								ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
									cpuLb := "CPU"
									if m.CPUCores > 0 {
										cpuLb = fmt.Sprintf("CPU · %d核", m.CPUCores)
									}
									ui.Text(u, cpuLb).FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
									ui.Text(u, fmt.Sprintf("%.1f%%", m.CPUPercent)).Font(theme.MonoFont).FontSize(10.5).FontWeight(600).TextColor(p.TextPrimary).
										ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
								})
								renderThinTrack(u, p.BorderSubtle, metricBarColor(p, m.CPUPercent), float32(m.CPUPercent/100.0), 4)
							})

							memPct := float64(0)
							memVal := "--"
							if m.MemTotalBytes > 0 {
								memPct = float64(m.MemUsedBytes) / float64(m.MemTotalBytes) * 100.0
								memVal = fmt.Sprintf("%s / %s", formatCompactGiB(m.MemUsedBytes), formatCompactGiB(m.MemTotalBytes))
							}
							ui.Column(u).Gap(3).FillWidth().Children(func() {
								ui.Row(u).AlignItems(ui.Center).Clip().Children(func() {
									ui.Text(u, "内存").FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
									ui.Text(u, memVal).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).
										ContentTransition(ui.ContentTransition{Numeric: true}).SingleLine()
								})
								renderThinTrack(u, p.BorderSubtle, metricBarColor(p, memPct), float32(memPct/100.0), 4)
							})
						}
					})
			})

		// 2. Very Bottom Server Info Entry Card (Clickable to view full Server Info)
		infoBtn := applyPressMicro(ui.ButtonBase(u.Key("sess-server-info-btn")).
			FillWidth().Padding(8, 10).Radius(10).
			Background(p.Island).Border(1, p.BorderSubtle).
			AlignItems(ui.Center).Tooltip("点击查看服务器详细信息"))
		if infoBtn.Hovered() {
			infoBtn.Background(p.Hover).Border(1, p.BorderStrong)
		}
		infoBtn.Children(func() {
			badgeBg := p.SubSheet
			icCol := p.Live
			if tab.State != SessionConnected {
				icCol = p.TextMuted
			}
			ui.Row(u).Size(26, 26).Radius(7).Background(badgeBg).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(u, theme.IconServer).FontSize(13).TextColor(icCol)
			})

			sub := m.PrettyOS
			if sub == "" {
				sub = m.OSRelease
			}
			if sub == "" {
				if tab.IsLocal {
					sub = "本机环境"
				} else {
					sub = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
				}
			} else if m.Hostname != "" {
				sub = vault.RedactDisplay(m.Hostname, c.PrivacyMask) + " · " + sub
			}

			ui.Column(u).Grow(1).Gap(1).MarginLeft(8).MarginRight(4).Children(func() {
				ui.Text(u, "服务器信息").FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
				ui.Text(u, sub).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
			})

			ui.Icon(u, theme.IconChevronR).FontSize(12.5).TextColor(p.TextMuted)
		})
		if infoBtn.Clicked() {
			c.ServerInfoModalOpen = true
			c.RefreshSessionMetricsNow(tab)
		}
	})
}

// --- Hub Island Views (Animated Route Transitions + Concise Copy + Key DropZone) ---

func (c *Controller) renderHubIsland(u *ui.Context, p theme.Palette) {
	ui.Column(u.Key(fmt.Sprintf("hub-route-%d", c.HubSection))).Fill().
		Transition(theme.TransPage(c.PageSlideDir)).
		Children(func() {
			switch c.HubSection {
			case 1:
				c.renderVaultKeysIsland(u, p)
			case 2:
				c.renderTunnelsHubIsland(u, p)
			case 3:
				c.renderSettingsIsland(u, p)
			default:
				c.renderHostDirectoryIsland(u, p)
			}
		})
}

func (c *Controller) renderHostDirectoryIsland(u *ui.Context, p theme.Palette) {
	ui.Scroll(u).Fill().TrackScroll(&c.HubScroll).Children(func() {
		ui.Column(u).Padding(26, 34).Gap(16).FillWidth().MaxWidth(1140).Children(func() {
			renderPullRefreshBar(u, p, "hosts", c.RefreshingHub, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Column(u).Gap(12).FillWidth().Children(func() {
				ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(u, "主机").FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
					renderHelpPopoverBtn(u, p, "help-hosts", &c.HelpPopoverHosts, "快捷建连说明", []string{
						"输入框支持按名称/IP/标签实时筛选",
						"直接输入 user@host -p 2222 -J bastion 回车即可直连",
						"支持下拉刷新列表与右键弹出独立窗口",
					})
					ui.Spacer(u)

					rfBtn := applyPressMicro(ui.ButtonBase(u.Key("dir-refresh")).Size(32, 32).Radius(7).Border(1, p.BorderSubtle).Justify(ui.Center).AlignItems(ui.Center).Tooltip("刷新列表"))
					if rfBtn.Hovered() {
						rfBtn.Background(p.Hover)
					}
					rfBtn.Children(func() {
						if c.RefreshingHub {
							ui.Spinner(u).FontSize(13).TextColor(p.Live)
						} else {
							ui.Icon(u, theme.IconRefresh).FontSize(13).TextColor(p.TextSecondary)
						}
					})
					if rfBtn.Clicked() {
						c.TriggerHubRefresh()
					}

					locBtn := applyPressMicro(ui.ButtonBase(u.Key("dir-local-term")).Height(32).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					if locBtn.Hovered() {
						locBtn.Background(p.Hover)
					}
					locBtn.Children(func() {
						ui.Icon(u, theme.IconTerminal).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, "本机终端").FontSize(12).TextColor(p.TextSecondary)
					})
					if locBtn.Clicked() {
						c.OpenLocalShellTab()
					}

					bakBtn := applyPressMicro(ui.ButtonBase(u.Key("dir-mwb-bak")).Height(32).Padding(0, 11).Gap(5).Radius(7).
						Border(1, p.BorderSubtle).AlignItems(ui.Center).Tooltip("导出或恢复加密备份 (.mwb)"))
					if bakBtn.Hovered() {
						bakBtn.Background(p.Hover)
					}
					bakBtn.Children(func() {
						ui.Icon(u, theme.IconArchive).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, "备份").FontSize(12).TextColor(p.TextSecondary)
					})
					if bakBtn.Clicked() {
						c.BackupModal = BackupModalState{Open: true}
					}

					impBtn := applyPressMicro(ui.ButtonBase(u.Key("dir-import-cfg")).Height(32).Padding(0, 12).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					if impBtn.Hovered() {
						impBtn.Background(p.Hover)
					}
					impBtn.Children(func() {
						ui.Text(u, "导入配置").FontSize(12).TextColor(p.TextSecondary)
					})
					if impBtn.Clicked() {
						c.ScanLocalSSHConfig()
					}

					newBtn := applyPressMicro(ui.ButtonBase(u.Key("dir-new-host")).Height(32).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					newBtn.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, "新建主机").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if newBtn.Clicked() {
						c.OpenNewHostModal()
					}
				})

				// Quick-Connect CLI & Search Bar with Clear Action
				ui.Row(u).Height(42).Padding(0, 14).Gap(10).Radius(10).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).
					Transition(theme.TransSurface()).
					Children(func() {
						ui.Text(u, "ssh ▸").Font(theme.MonoFont).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
						ui.TextInputBase(u.Key("dir-quick-input"), &c.SearchQuery).
							Placeholder("搜索主机，或输入 user@host -p 22 回车直连...").
							PlaceholderColor(p.TextMuted).Grow(1).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter && k.Mods == 0 {
									txt := strings.TrimSpace(k.Text())
									if txt != "" {
										if qc, err := core.ParseQuickConnect(txt); err == nil {
											k.SetText("")
											c.ConnectSSH(qc)
										} else {
											c.PushToast(ToastError, "地址格式无效")
										}
									}
									return true
								}
								return false
							})
						if strings.TrimSpace(c.SearchQuery) != "" {
							clr := applyPressMicro(ui.ButtonBase(u.Key("dir-q-clr")).Padding(4).Radius(5))
							clr.Children(func() { ui.Icon(u, theme.IconClose).FontSize(11).TextColor(p.TextMuted) })
							if clr.Clicked() {
								c.SearchQuery = ""
							}
						}
						ui.Text(u, "↵").Font(theme.MonoFont).FontSize(13).TextColor(p.TextMuted)
					})

				// Tag Filter Chips
				allTags := c.AllUniqueTags()
				if len(allTags) > 0 {
					ui.Row(u).Gap(6).AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
						allBtn := applyPressMicro(ui.ButtonBase(u.Key("tagf-all")).Height(22).Padding(0, 9).Radius(99).AlignItems(ui.Center))
						if c.ActiveTagFilter == "" {
							allBtn.Background(p.RowSelect)
						}
						allBtn.Children(func() { ui.Text(u, "全部").FontSize(11).TextColor(p.TextSecondary) })
						if allBtn.Clicked() {
							c.ActiveTagFilter = ""
						}
						for _, tg := range allTags {
							tag := tg
							act := c.ActiveTagFilter == tag
							chip := applyPressMicro(ui.ButtonBase(u.Key("tagf-" + tag)).Height(22).Padding(0, 9).Radius(99).AlignItems(ui.Center))
							if act {
								chip.Background(p.LiveSoft)
							} else {
								chip.Background(p.SubSheet)
							}
							chip.Children(func() {
								col := p.TextSecondary
								if act {
									col = p.Live
								}
								ui.Text(u, "#"+tag).Font(theme.MonoFont).FontSize(10.5).TextColor(col)
							})
							if chip.Clicked() {
								if act {
									c.ActiveTagFilter = ""
								} else {
									c.ActiveTagFilter = tag
								}
							}
						}
					})
				}
			})

			// Concise Empty State
			if len(c.Connections) == 0 {
				ui.Column(u).Padding(28, 26).Gap(14).Radius(12).Background(p.SubSheet).FillWidth().Transition(theme.TransSurface()).Children(func() {
					ui.Text(u, "暂无远程主机").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
					ui.Row(u).Gap(10).Children(func() {
						b1 := applyPressMicro(ui.ButtonBase(u.Key("empty-new")).Height(33).Padding(0, 15).Gap(6).Radius(8).
							Background(p.InvertBg).AlignItems(ui.Center))
						b1.Children(func() {
							ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
							ui.Text(u, "新建主机").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if b1.Clicked() {
							c.OpenNewHostModal()
						}

						b2 := applyPressMicro(ui.ButtonBase(u.Key("empty-imp")).Height(33).Padding(0, 14).Radius(8).
							Border(1, p.BorderStrong).AlignItems(ui.Center))
						if b2.Hovered() {
							b2.Background(p.Hover)
						}
						b2.Children(func() {
							ui.Text(u, "导入 ~/.ssh/config").FontSize(12).TextColor(p.TextPrimary)
						})
						if b2.Clicked() {
							c.ScanLocalSSHConfig()
						}

						b3 := applyPressMicro(ui.ButtonBase(u.Key("empty-loc")).Height(33).Padding(0, 14).Gap(6).Radius(8).
							Border(1, p.BorderSubtle).AlignItems(ui.Center))
						if b3.Hovered() {
							b3.Background(p.Hover)
						}
						b3.Children(func() {
							ui.Icon(u, theme.IconTerminal).FontSize(13).TextColor(p.TextSecondary)
							ui.Text(u, "本机终端").FontSize(12).TextColor(p.TextSecondary)
						})
						if b3.Clicked() {
							c.OpenLocalShellTab()
						}
					})
				})
				return
			}

			// Host Directory Table
			ui.Column(u).Gap(3).FillWidth().Children(func() {
				ui.Row(u).Padding(0, 14, 6, 14).AlignItems(ui.Center).Children(func() {
					ui.Row(u).Width(196).PaddingLeft(16).Children(func() {
						ui.Text(u, "名称").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					})
					ui.Text(u, "地址").Width(216).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(u, "链路").Grow(1).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(u, "分组").Width(124).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(u, "认证").Width(120).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(u, "状态").Width(94).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
				})

				q := strings.ToLower(strings.TrimSpace(c.SearchQuery))
				matchedRows := 0
				for i := range c.Connections {
					idx := i
					cn := c.Connections[idx]
					if c.OnlyFavorites && !cn.Favorite {
						continue
					}
					if c.ActiveFolderID != "" && cn.FolderID != c.ActiveFolderID {
						continue
					}
					if c.ActiveFolderID == "" && !c.OnlyFavorites && c.HomeFilter != "全部主机" && cn.GroupName != c.HomeFilter {
						continue
					}
					if c.ActiveTagFilter != "" {
						hasTag := false
						for _, tg := range cn.Tags {
							if tg == c.ActiveTagFilter {
								hasTag = true
								break
							}
						}
						if !hasTag {
							continue
						}
					}
					searchBlob := strings.ToLower(cn.Name + " " + cn.Host + " " + cn.GroupName + " " + cn.Username + " " + strings.Join(cn.Tags, " "))
					if q != "" && !strings.Contains(searchBlob, q) {
						continue
					}
					visIdx := matchedRows
					matchedRows++

					isOnline := false
					isDialing := c.IsConnectionDialing(cn.ID)
					for _, s := range c.Sessions {
						if !s.IsLocal && s.ConnCfg.ID == cn.ID && s.State == SessionConnected {
							isOnline = true
							break
						}
					}

					sel := c.SelectedConn == idx
					row := ui.ButtonBase(u.Key("conn-row-" + cn.ID)).
						Height(44).Padding(0, 14).Radius(9).FillWidth().AlignItems(ui.Center).
						Transition(theme.TransListItem(visIdx))
					if sel {
						row.Background(p.RowSelect)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Row(u).Width(196).Gap(8).AlignItems(ui.Center).Children(func() {
							if isDialing {
								ui.Spinner(u).FontSize(11).TextColor(p.Live)
							} else if isOnline {
								ui.Box(u).Size(7, 7).Radius(99).Background(p.Live)
							} else {
								ui.Box(u).Size(7, 7).Radius(99).Border(1.4, p.BorderStrong)
							}
							if cn.Favorite {
								ui.Icon(u, theme.IconStar).FontSize(11.5).TextColor(p.Vermilion)
							}
							ui.Text(u, cn.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
						})

						ui.Text(u, c.maskEndpoint(cn.Username, cn.Host, cn.Port)).
							Width(216).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary).SingleLine()

						ui.Row(u).Grow(1).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(u, "本机").FontSize(11).TextColor(p.TextMuted).SingleLine()
							for _, jp := range cn.JumpChain {
								renderTopologyArrow(u, p.TextMuted, 16)
								ui.Text(u, vault.RedactDisplay(jp, c.PrivacyMask)).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
							}
							endCol := p.TextSecondary
							if isOnline {
								endCol = p.Live
							}
							renderTopologyArrow(u, endCol, 16)
							ui.Text(u, fmt.Sprintf(":%d", cn.Port)).Font(theme.MonoFont).FontSize(11.5).TextColor(endCol).SingleLine()
						})

						grpTxt := cn.GroupName
						if len(cn.Tags) > 0 {
							grpTxt += " · #" + cn.Tags[0]
						}
						ui.Text(u, grpTxt).Width(124).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						authLabel := string(cn.AuthType)
						if cn.TOTPSecretID != "" {
							authLabel += " · TOTP"
						}
						ui.Text(u, authLabel).Width(120).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()

						ui.Row(u).Width(94).AlignItems(ui.Center).Children(func() {
							if isDialing {
								ui.Text(u, "连接中...").FontSize(11.5).TextColor(p.Live).SingleLine()
							} else if isOnline {
								ui.Text(u, "已连接 →").FontSize(11.5).FontWeight(600).TextColor(p.Live).SingleLine()
							} else if sel || row.Hovered() {
								ui.Text(u, "连接 ↵").FontSize(11.5).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
							} else {
								ui.Text(u, "待命").FontSize(11.5).TextColor(p.TextMuted)
							}
						})
					})

					if idx < len(c.ConnMenus) {
						cm := ui.ContextMenuBase(u, row, &c.ConnMenus[idx])
						cm.Popup(func(panel ui.Element) {
							panel.Width(200).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
							panel.Children(func() {
								renderContextMenuItem(u, cm, p, theme.IconTerminal, "连接主机", "Enter", false, func() {
									c.ConnectSSH(cn)
								})
								renderContextMenuItem(u, cm, p, theme.IconExternal, "新窗口打开", "", false, func() {
									c.ConnectSSH(cn)
									if cur := c.ActiveSession(); cur != nil && cur.ConnCfg.ID == cn.ID {
										c.PopOutSessionWindow(cur)
									}
								})
								favLb := "置顶收藏"
								if cn.Favorite {
									favLb = "取消收藏"
								}
								renderContextMenuItem(u, cm, p, theme.IconStar, favLb, "", false, func() {
									c.ToggleFavoriteConnection(cn)
								})
								renderContextMenuItem(u, cm, p, theme.IconCopy, "克隆配置", "", false, func() {
									c.CloneConnection(cn)
								})
								renderContextMenuItem(u, cm, p, theme.IconEdit, "编辑...", "", false, func() {
									c.OpenEditHostModal(cn)
								})
								renderContextMenuItem(u, cm, p, theme.IconCommand, "复制 ssh 命令", "", false, func() {
									mygo.Clipboard.WriteText(fmt.Sprintf("ssh %s@%s -p %d", cn.Username, cn.Host, cn.Port))
									c.PushToast(ToastSuccess, "已复制 ssh 命令")
								})
								renderContextMenuItem(u, cm, p, theme.IconTrash, "删除", "", true, func() {
									_ = c.Store.DeleteConnection(context.Background(), cn.ID)
									c.ReloadAllFromDB(context.Background())
									c.PushToast(ToastInfo, "已删除主机："+cn.Name)
								})
							})
						})
					}

					if row.Clicked() {
						c.SelectedConn = idx
						c.ConnectSSH(cn)
					}
				}

				if matchedRows == 0 {
					ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
						ui.Text(u, "无匹配主机").FontSize(12.5).TextColor(p.TextMuted)
					})
				}
			})
		})
	})
}

// --- Key Vault & Drag-and-Drop Key Import Zone (Requirement 4) ---

func (c *Controller) renderKeyDropZone(u *ui.Context, p theme.Palette, key string) {
	dz := ui.Column(u.Key(key)).FillWidth().Padding(14, 18).Gap(6).Radius(10).
		Justify(ui.Center).AlignItems(ui.Center).Transition(theme.TransMicro())

	isDragOver := dz.FileDragOver()
	if dropped := dz.DroppedFiles(); len(dropped) > 0 {
		c.HandleDroppedKeyFiles(dropped)
	}

	targetScale := float32(1.0)
	if isDragOver {
		targetScale = 1.012
		dz.Background(p.LiveSoft).Border(1.5, p.Live)
	} else {
		dz.Background(p.SubSheet).Border(1, p.BorderStrong)
	}
	sc := dz.AnimateTo("dz-sc", targetScale, theme.AnimMicro)
	if sc != 1.0 && sc > 0.8 {
		dz.Scale(sc, sc)
	}

	dz.Children(func() {
		ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
			if c.ImportingKeyBusy {
				ui.Spinner(u).FontSize(14).TextColor(p.Live)
				ui.Text(u, "正在校验并导入密钥...").FontSize(12.5).FontWeight(500).TextColor(p.Live)
			} else if isDragOver {
				ui.Icon(u, theme.IconUpload).FontSize(15).TextColor(p.Live)
				ui.Text(u, "松开鼠标立即导入私钥文件").FontSize(12.5).FontWeight(600).TextColor(p.Live)
			} else {
				ui.Icon(u, theme.IconKey).FontSize(14).TextColor(p.TextSecondary)
				ui.Text(u, "拖拽私钥文件至此导入 (OpenSSH / PEM / .ppk)").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
				pickBtn := applyPressMicro(ui.ButtonBase(u.Key(key + "-pick")).Height(24).Padding(0, 9).Radius(5).Border(1, p.BorderStrong).AlignItems(ui.Center))
				pickBtn.Children(func() { ui.Text(u, "选择文件").FontSize(11.5).TextColor(p.TextSecondary) })
				if pickBtn.Clicked() {
					c.ImportPrivateKeyFileDialog()
				}
			}
		})

		if c.KeyDropStatus != "" && !c.ImportingKeyBusy && !isDragOver {
			col := p.Live
			if c.KeyDropIsError {
				col = p.Vermilion
			}
			ui.Text(u, c.KeyDropStatus).FontSize(11.5).TextColor(col).SingleLine()
		}
	})
}

func (c *Controller) renderVaultKeysIsland(u *ui.Context, p theme.Palette) {
	if c.Vault.IsLocked() {
		ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
			ui.Column(u).Width(400).Padding(26, 28).Gap(15).Radius(14).
				Background(p.SubSheet).Border(1, p.BorderStrong).Transition(theme.TransModalPanel()).Children(func() {
				ui.Row(u).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(u).Size(34, 34).Radius(9).Background(p.VermilionSoft).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Icon(u, theme.IconLock).FontSize(16).TextColor(p.Vermilion)
					})
					ui.Text(u, "保险箱已锁定").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				})
				renderFormInputRow(u, p, "vault-unlock-pw", "主密码", "输入主密码解锁...", &c.VaultPassInput, false)
				if c.VaultErrorMsg != "" {
					ui.Text(u, c.VaultErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
				}
				ui.Row(u).Gap(8).Justify(ui.End).Children(func() {
					unBtn := applyPressMicro(ui.ButtonBase(u.Key("vault-do-unlock")).Height(33).Padding(0, 16).Gap(6).Radius(8).
						Background(p.InvertBg).AlignItems(ui.Center))
					unBtn.Children(func() {
						ui.Icon(u, theme.IconUnlock).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, "解锁").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if unBtn.Clicked() {
						var err error
						if c.VaultCfg.Mode == vault.ModeDeviceSilent {
							err = c.Vault.UnlockWithDevice(c.VaultCfg, c.DataDir)
						} else {
							err = c.Vault.UnlockWithPassword(c.VaultCfg, c.VaultPassInput)
						}
						if err != nil {
							c.VaultErrorMsg = err.Error()
						} else {
							c.VaultPassInput = ""
							c.VaultErrorMsg = ""
							c.PushToast(ToastSuccess, "保险箱已解锁")
							c.RefreshTrayMenu()
						}
					}
				})
			})
		})
		return
	}

	ui.Scroll(u).Fill().Children(func() {
		ui.Column(u).Padding(26, 34).Gap(18).FillWidth().MaxWidth(1140).Children(func() {
			renderPullRefreshBar(u, p, "keys", c.RefreshingHub, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, "密钥与凭据").FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
				renderHelpPopoverBtn(u, p, "help-keys", &c.HelpPopoverKeys, "密钥与加密说明", []string{
					"支持直接拖入 OpenSSH、PEM 或加密 PuTTY .ppk 私钥文件",
					"私钥与口令均经 AES-256-GCM 加密存储于本地 Vault",
					"已被主机引用的密钥受防误删保护",
				})
				ui.Spacer(u)

				lockBtn := applyPressMicro(ui.ButtonBase(u.Key("vault-lock-now")).Height(32).Padding(0, 12).Gap(6).Radius(7).
					Border(1, p.BorderStrong).AlignItems(ui.Center))
				if lockBtn.Hovered() {
					lockBtn.Background(p.Hover)
				}
				lockBtn.Children(func() {
					ui.Icon(u, theme.IconLock).FontSize(12.5).TextColor(p.TextSecondary)
					ui.Text(u, "锁定").FontSize(12).TextColor(p.TextSecondary)
				})
				if lockBtn.Clicked() {
					c.Vault.Lock()
					c.PushToast(ToastInfo, "保险箱已锁定")
					c.RefreshTrayMenu()
				}

				pasteKeyBtn := applyPressMicro(ui.ButtonBase(u.Key("key-paste-open")).Height(32).Padding(0, 12).Radius(7).
					Border(1, p.BorderSubtle).AlignItems(ui.Center))
				if pasteKeyBtn.Hovered() {
					pasteKeyBtn.Background(p.Hover)
				}
				pasteKeyBtn.Children(func() {
					ui.Text(u, "粘贴导入").FontSize(12).TextColor(p.TextSecondary)
				})
				if pasteKeyBtn.Clicked() {
					c.KeyModal = KeyModalState{Open: true, ModeIdx: 1, Name: "imported-key"}
				}

				genBtn := applyPressMicro(ui.ButtonBase(u.Key("key-gen-open")).Height(32).Padding(0, 14).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center))
				genBtn.Children(func() {
					ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
					ui.Text(u, "生成密钥").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
				})
				if genBtn.Clicked() {
					c.KeyModal = KeyModalState{Open: true, ModeIdx: 0, Name: "mewossh-ed25519"}
				}
			})

			ui.Row(u).AlignItems(ui.Center).Children(func() {
				renderSegmentedPills(u, p, "keys-sub", []string{
					fmt.Sprintf("SSH 密钥 (%d)", len(c.SSHKeys)),
					fmt.Sprintf("已知指纹 (%d)", len(c.KnownHosts)),
					"主密码保护",
				}, c.KeysSubTab, func(idx int) { c.KeysSubTab = idx })
			})

			ui.Column(u.Key(fmt.Sprintf("ksub-view-%d", c.KeysSubTab))).FillWidth().Gap(14).Transition(theme.TransPage(0)).Children(func() {
				switch c.KeysSubTab {
				case 0:
					c.renderKeyDropZone(u, p, "vault-key-drop")

					if len(c.SSHKeys) == 0 {
						ui.Row(u).Padding(20).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, "暂无已托管密钥").FontSize(12.5).TextColor(p.TextMuted)
						})
					} else {
						ui.Row(u).Gap(20).FillWidth().AlignItems(ui.Stretch).Children(func() {
							ui.Column(u).Grow(1).Gap(4).Children(func() {
								for i, k := range c.SSHKeys {
									idx := i
									keyRec := k
									sel := c.SelectedKey == idx
									boundCnt := len(c.KeyRefCounts[keyRec.ID])
									row := ui.ButtonBase(u.Key("krow-" + keyRec.ID)).
										Padding(11, 14).Radius(9).FillWidth().AlignItems(ui.Center).Gap(12).
										Transition(theme.TransListItem(idx))
									if sel {
										row.Background(p.RowSelect)
									} else if row.Hovered() {
										row.Background(p.Hover)
									}
									row.Children(func() {
										ui.Icon(u, theme.IconKey).FontSize(14).TextColor(p.TextSecondary)
										ui.Column(u).Grow(1).Gap(3).Children(func() {
											ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
												ui.Text(u, keyRec.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
												ui.Text(u, fmt.Sprintf("%s · %d", keyRec.Algorithm, keyRec.Bits)).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
												if boundCnt > 0 {
													ui.Text(u, fmt.Sprintf("%d 台绑定", boundCnt)).FontSize(10.5).TextColor(p.Live)
												}
											})
											ui.Text(u, keyRec.FingerprintSHA256).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
										})
									})
									if row.Clicked() {
										c.SelectedKey = idx
									}
								}
							})

							if c.SelectedKey >= 0 && c.SelectedKey < len(c.SSHKeys) {
								sk := c.SSHKeys[c.SelectedKey]
								boundHosts := c.KeyRefCounts[sk.ID]
								ui.Column(u.Key("kdetail-" + sk.ID)).Width(350).Shrink(0).Padding(18).Gap(12).Radius(11).
									Background(p.SubSheet).Transition(theme.TransPage(0)).Children(func() {
									ui.Text(u, sk.Name).Font(theme.MonoFont).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
									renderQuietKeyVal(u, p, "算法", fmt.Sprintf("%s (%d-bit)", sk.Algorithm, sk.Bits))
									renderQuietKeyVal(u, p, "绑定主机", fmt.Sprintf("%d", len(boundHosts)))
									renderQuietKeyVal(u, p, "创建于", time.UnixMilli(sk.CreatedAt).Format("2006-01-02 15:04"))

									ui.Column(u).Gap(4).Children(func() {
										ui.Text(u, "公钥").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
										ui.Column(u).Padding(10, 12).Radius(8).Background(p.Island).Children(func() {
											ui.Text(u, sk.PublicKey).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
										})
									})

									ui.Row(u).Gap(8).Children(func() {
										cpBtn := applyPressMicro(ui.ButtonBase(u.Key("copy-pk")).Height(30).Padding(0, 12).Gap(6).Radius(7).
											Border(1, p.BorderStrong).Grow(1).Justify(ui.Center).AlignItems(ui.Center))
										if cpBtn.Hovered() {
											cpBtn.Background(p.Hover)
										}
										cpBtn.Children(func() {
											ui.Icon(u, theme.IconCopy).FontSize(12).TextColor(p.TextPrimary)
											ui.Text(u, "复制公钥").FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
										})
										if cpBtn.Clicked() {
											mygo.Clipboard.WriteText(sk.PublicKey)
											c.PushToast(ToastSuccess, "已复制公钥")
										}

										delBtn := applyPressMicro(ui.ButtonBase(u.Key("del-pk")).Height(30).Padding(0, 10).Gap(5).Radius(7).
											Border(1, p.BorderSubtle).AlignItems(ui.Center))
										if delBtn.Hovered() {
											delBtn.Background(p.VermilionSoft)
										}
										delBtn.Children(func() {
											ui.Icon(u, theme.IconTrash).FontSize(12).TextColor(p.TextMuted)
											ui.Text(u, "移除").FontSize(11.5).TextColor(p.TextSecondary)
										})
										if delBtn.Clicked() {
											if len(boundHosts) > 0 {
												c.PushToast(ToastError, fmt.Sprintf("正被 %s 等 %d 台主机引用，无法删除", boundHosts[0], len(boundHosts)))
											} else {
												_ = c.Store.DeleteSSHKey(context.Background(), sk.ID)
												c.ReloadAllFromDB(context.Background())
												c.SelectedKey = 0
												c.PushToast(ToastInfo, "已移除密钥："+sk.Name)
											}
										}
									})
								})
							}
						})
					}

				case 1:
					if len(c.KnownHosts) == 0 {
						ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, "暂无已知主机指纹").FontSize(12.5).TextColor(p.TextMuted)
						})
					} else {
						ui.Column(u).Gap(3).FillWidth().Children(func() {
							for idx, kh := range c.KnownHosts {
								item := kh
								ui.Row(u.Key("kh-" + item.HostPort)).Height(42).Padding(0, 14).Radius(8).AlignItems(ui.Center).
									Transition(theme.TransListItem(idx)).Children(func() {
									ui.Text(u, vault.RedactDisplay(item.HostPort, c.PrivacyMask)).Width(220).Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary).SingleLine()
									ui.Text(u, item.KeyType).Width(100).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary)
									ui.Text(u, item.FingerprintSHA256).Grow(1).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
									rmBtn := applyPressMicro(ui.ButtonBase(u.Key("kh-rm-" + item.HostPort)).Height(24).Padding(0, 8).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
									rmBtn.Children(func() { ui.Text(u, "移除").FontSize(11).TextColor(p.TextSecondary) })
									if rmBtn.Clicked() {
										_ = c.Store.DeleteKnownHost(context.Background(), item.HostPort)
										c.ReloadAllFromDB(context.Background())
										c.PushToast(ToastInfo, "已移除指纹记录")
									}
								})
							}
						})
					}

				case 2:
					ui.Column(u).Padding(20, 22).Gap(14).Radius(11).Background(p.SubSheet).MaxWidth(540).Transition(theme.TransSurface()).Children(func() {
						if c.VaultCfg.Mode == vault.ModeDeviceSilent {
							renderQuietKeyVal(u, p, "保护模式", "系统级静默加密 (DPAPI)")
							renderFormInputRow(u, p, "set-master-pw", "设置主密码", "输入新主密码...", &c.VaultNewPassInput, false)
							btn := applyPressMicro(ui.ButtonBase(u.Key("apply-master-pw")).Height(32).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
							btn.Children(func() { ui.Text(u, "启用主密码").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
							if btn.Clicked() && strings.TrimSpace(c.VaultNewPassInput) != "" {
								if meta, err := c.Vault.SwitchToMasterPassword(c.VaultNewPassInput, c.DataDir); err == nil {
									meta.LockTimeoutSec = c.VaultCfg.LockTimeoutSec
									_ = c.Store.SaveVaultMeta(context.Background(), meta)
									c.VaultCfg = meta
									c.VaultNewPassInput = ""
									c.PushToast(ToastSuccess, "已启用主密码保护")
								}
							}
						} else {
							renderQuietKeyVal(u, p, "保护模式", "主密码保护 (Argon2id)")
							ui.Row(u).AlignItems(ui.Center).Children(func() {
								ui.Text(u, "闲置自动锁定").FontSize(12.5).TextColor(p.TextSecondary).Grow(1)
								secs := []int{0, 300, 900, 1800}
								labels := []string{"关闭", "5 分钟", "15 分钟", "30 分钟"}
								tIdx := 0
								for i, sc := range secs {
									if c.VaultCfg.LockTimeoutSec == sc {
										tIdx = i
									}
								}
								renderSegmentedPills(u, p, "vault-idle-sec", labels, tIdx, func(idx int) {
									c.VaultCfg.LockTimeoutSec = secs[idx]
									_ = c.Store.SaveVaultMeta(context.Background(), c.VaultCfg)
								})
							})
							btn := applyPressMicro(ui.ButtonBase(u.Key("revert-device-kek")).Height(32).Padding(0, 15).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
							btn.Children(func() { ui.Text(u, "恢复静默加密").FontSize(12).TextColor(p.TextPrimary) })
							if btn.Clicked() {
								if meta, err := c.Vault.SwitchToDeviceMode(c.DataDir); err == nil {
									_ = c.Store.SaveVaultMeta(context.Background(), meta)
									c.VaultCfg = meta
									c.PushToast(ToastSuccess, "已切换为系统静默加密")
								}
							}
						}
					})
				}
			})
		})
	})
}

func (c *Controller) renderTunnelsHubIsland(u *ui.Context, p theme.Palette) {
	ui.Scroll(u).Fill().Children(func() {
		ui.Column(u).Padding(26, 34).Gap(18).FillWidth().MaxWidth(1140).Children(func() {
			renderPullRefreshBar(u, p, "tunnels", c.RefreshingHub, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, "端口转发").FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
				renderHelpPopoverBtn(u, p, "help-tun", &c.HelpPopoverTunnel, "转发与代理说明", []string{
					"-L 本地转发：将远端内网端口映射至本机",
					"-R 远端暴露：将本机端口反向暴露至远端",
					"-D 动态代理：在本机启动 SOCKS5 出口代理",
				})
				ui.Spacer(u)

				if c.TunnelsSub == 0 {
					addBtn := applyPressMicro(ui.ButtonBase(u.Key("tun-hub-add")).Height(32).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					addBtn.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, "新建规则").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if addBtn.Clicked() {
						c.TunnelModal = TunnelDraft{
							Open:       true,
							Name:       "Local-Forward",
							BindPort:   "15432",
							TargetHost: "127.0.0.1",
							TargetPort: "5432",
						}
					}
				} else {
					addPrx := applyPressMicro(ui.ButtonBase(u.Key("prx-hub-add")).Height(32).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					addPrx.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, "新建代理").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if addPrx.Clicked() {
						c.ProxyModal = ProxyDraft{
							Open: true,
							Name: "Local-SOCKS5",
							Host: "127.0.0.1",
							Port: "7890",
						}
					}
				}
			})

			ui.Row(u).AlignItems(ui.Center).Children(func() {
				renderSegmentedPills(u, p, "tun-sub", []string{
					fmt.Sprintf("转发规则 (%d)", len(c.ForwardRules)),
					fmt.Sprintf("出站代理 (%d)", len(c.Proxies)),
				}, c.TunnelsSub, func(idx int) { c.TunnelsSub = idx })
			})

			ui.Column(u.Key(fmt.Sprintf("tsub-view-%d", c.TunnelsSub))).FillWidth().Transition(theme.TransPage(0)).Children(func() {
				if c.TunnelsSub == 1 {
					if len(c.Proxies) == 0 {
						ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, "暂无出站代理").FontSize(12.5).TextColor(p.TextMuted)
						})
						return
					}
					ui.Column(u).Gap(3).FillWidth().Children(func() {
						for idx, prx := range c.Proxies {
							item := prx
							ui.Row(u.Key("prx-row-" + item.ID)).Height(46).Padding(0, 14).Radius(9).Background(p.SubSheet).
								FillWidth().AlignItems(ui.Center).Gap(10).Transition(theme.TransListItem(idx)).Children(func() {
								ui.Text(u, strings.ToUpper(item.Protocol)).Width(78).Font(theme.MonoFont).FontSize(11.5).FontWeight(600).TextColor(p.Live)
								ui.Text(u, item.Name).Width(180).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
								addr := fmt.Sprintf("%s:%d", item.Host, item.Port)
								ui.Text(u, vault.RedactDisplay(addr, c.PrivacyMask)).Grow(1).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary)
								edBtn := applyPressMicro(ui.ButtonBase(u.Key("prx-ed-" + item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
								edBtn.Children(func() { ui.Text(u, "编辑").FontSize(11).TextColor(p.TextSecondary) })
								if edBtn.Clicked() {
									pIdx := 0
									if strings.EqualFold(item.Protocol, "http") {
										pIdx = 1
									}
									c.ProxyModal = ProxyDraft{
										Open:      true,
										EditingID: item.ID,
										Name:      item.Name,
										ProtoIdx:  pIdx,
										Host:      item.Host,
										Port:      fmt.Sprintf("%d", item.Port),
										Username:  item.Username,
									}
								}
								rmBtn := applyPressMicro(ui.ButtonBase(u.Key("prx-rm-" + item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
								rmBtn.Children(func() { ui.Text(u, "删除").FontSize(11).TextColor(p.TextMuted) })
								if rmBtn.Clicked() {
									_ = c.Store.DeleteProxy(context.Background(), item.ID)
									c.ReloadAllFromDB(context.Background())
									c.PushToast(ToastInfo, "已删除代理："+item.Name)
								}
							})
						}
					})
					return
				}

				if len(c.ForwardRules) == 0 {
					ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
						ui.Text(u, "暂无转发规则").FontSize(12.5).TextColor(p.TextMuted)
					})
					return
				}

				ui.Column(u).Gap(3).FillWidth().Children(func() {
					for idx, rule := range c.ForwardRules {
						pf := rule
						st := c.Tunnels.Stats(pf.ID)
						busy := c.ConnectingTunnels[pf.ID]
						hasErr := st.LastError != ""
						row := ui.Row(u.Key("pf-row-" + pf.ID)).Height(46).Padding(0, 14, 0, 6).Radius(9).
							FillWidth().AlignItems(ui.Center).Gap(6).Transition(theme.TransListItem(idx))
						if hasErr {
							row.Background(p.RowSelect)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							tick := ui.Transparent
							if hasErr {
								tick = p.Vermilion
							}
							ui.Box(u).Size(2.5, 18).Radius(2).Background(tick).MarginRight(4)

							kCol := p.TextMuted
							if st.Active {
								kCol = p.Live
							}
							ui.Row(u).Width(172).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(u, "-"+pf.Kind).Font(theme.MonoFont).FontSize(11.5).FontWeight(600).TextColor(kCol)
								ui.Text(u, pf.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
							})

							endCol := p.TextMuted
							if st.Active {
								endCol = p.Live
							}
							ui.Row(u).Grow(1).Gap(7).AlignItems(ui.Center).Children(func() {
								ui.Text(u, fmt.Sprintf("%s:%d", pf.BindAddr, pf.BindPort)).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary)
								if pf.BindAddr == "0.0.0.0" {
									ui.Text(u, "局域网").FontSize(10).FontWeight(600).TextColor(p.Vermilion)
								}
								renderTopologyArrow(u, endCol, 18)
								dest := fmt.Sprintf("%s:%d", pf.TargetHost, pf.TargetPort)
								if pf.Kind == "D" {
									dest = "SOCKS5"
								}
								ui.Text(u, vault.RedactDisplay(dest, c.PrivacyMask)).Font(theme.MonoFont).FontSize(12).TextColor(endCol)
							})

							ui.Row(u).Width(176).AlignItems(ui.Center).Children(func() {
								if busy {
									ui.Text(u, "启动中...").FontSize(11).TextColor(p.Live)
								} else if hasErr {
									ui.Text(u, st.LastError).FontSize(11).TextColor(p.Vermilion).SingleLine()
								} else if st.Active {
									ui.Text(u, fmt.Sprintf("%d 连接 · %s/s", st.ActiveConns, mewosftp.FormatIECBytes(st.BytesPerSec))).
										Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
								} else {
									ui.Text(u, "已停止").FontSize(11).TextColor(p.TextMuted)
								}
							})

							rmBtn := applyPressMicro(ui.ButtonBase(u.Key("pf-rm-" + pf.ID)).Padding(5).Radius(5).Tooltip("删除"))
							rmBtn.Children(func() { ui.Icon(u, theme.IconTrash).FontSize(12).TextColor(p.TextMuted) })
							if rmBtn.Clicked() {
								c.Tunnels.Stop(pf.ID)
								_ = c.Store.DeletePortForward(context.Background(), pf.ID)
								c.ReloadAllFromDB(context.Background())
								c.PushToast(ToastInfo, "已删除规则："+pf.Name)
							}

							sw := ui.ButtonBase(u.Key("pf-sw-" + pf.ID)).Padding(3).Radius(12)
							swHov := sw.Hovered()
							swPrs := sw.Pressed()
							sw.Children(func() {
								if busy {
									ui.Spinner(u).FontSize(13).TextColor(p.Live)
								} else {
									renderToggleSwitch(u, p, st.Active, swHov, swPrs)
								}
							})
							if sw.Clicked() {
								c.ToggleTunnelRule(pf)
							}
						})
					}
				})
			})
		})
	})
}

func (c *Controller) renderSettingsIsland(u *ui.Context, p theme.Palette) {
	q := strings.ToLower(strings.TrimSpace(c.SettingsQuery))
	matches := func(kw string) bool {
		return q == "" || strings.Contains(strings.ToLower(kw), q)
	}

	ui.Scroll(u).Fill().Children(func() {
		ui.Column(u).Padding(26, 34).Gap(18).FillWidth().MaxWidth(1140).Children(func() {
			ui.Column(u).Gap(12).FillWidth().Children(func() {
				ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(u, "设置").FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
					renderHelpPopoverBtn(u, p, "help-prefs", &c.HelpPopoverPrefs, "快捷键参考", []string{
						"Ctrl+K 命令面板 · Ctrl+N 新建主机 · Ctrl+T 本机终端",
						"Ctrl+Shift+D/E 终端分屏 · Ctrl+Shift+Enter 分屏缩放",
						"Ctrl+Shift+N 将当前会话弹出为独立窗口",
					})
				})
				ui.Row(u).Height(38).Padding(0, 13).Gap(9).Radius(9).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).Transition(theme.TransSurface()).Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(13.5).TextColor(p.TextMuted)
					ui.TextInputBase(u.Key("settings-search"), &c.SettingsQuery).
						Placeholder("搜索设置项...").
						PlaceholderColor(p.TextMuted).Grow(1)
					if strings.TrimSpace(c.SettingsQuery) != "" {
						clr := applyPressMicro(ui.ButtonBase(u.Key("set-q-clr")).Padding(4).Radius(5))
						clr.Children(func() { ui.Icon(u, theme.IconClose).FontSize(11).TextColor(p.TextMuted) })
						if clr.Clicked() {
							c.SettingsQuery = ""
						}
					}
				})
			})

			if matches("外观 主题 深色 浅色 暗曜 原铝 ghostty catppuccin tokyo rose 字号 字体 缩放 zoom harmony") {
				ui.Column(u).Padding(18, 22).Gap(13).Radius(11).Background(p.SubSheet).FillWidth().Transition(theme.TransSurface()).Children(func() {
					ui.Text(u, "显示与终端").FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary)

					ui.Row(u).AlignItems(ui.Center).Children(func() {
						ui.Text(u, "界面主题").FontSize(12.5).TextColor(p.TextPrimary).Grow(1)
						uiIdx := 0
						if !c.Prefs.Dark {
							uiIdx = 1
						}
						renderSegmentedPills(u, p, "pref-ui-dark", []string{"深色", "浅色"}, uiIdx, func(idx int) {
							c.SetAppearance(idx == 0, c.PrivacyMask)
						})
					})

					ui.Row(u).AlignItems(ui.Center).Children(func() {
						ui.Text(u, "界面缩放").FontSize(12.5).TextColor(p.TextPrimary).Grow(1)
						zooms := []float32{0.9, 1.0, 1.1, 1.25}
						zIdx := 1
						for i, z := range zooms {
							if c.Prefs.UIZoom == z {
								zIdx = i
							}
						}
						renderSegmentedPills(u, p, "pref-ui-zoom", []string{"90%", "100%", "110%", "125%"}, zIdx, func(idx int) {
							c.Prefs.UIZoom = zooms[idx]
							c.SavePrefsAsync()
						})
					})

					ui.Row(u).AlignItems(ui.Center).Children(func() {
						ui.Text(u, "终端配色").FontSize(12.5).TextColor(p.TextPrimary).Grow(1)
						schemes := []string{"Catppuccin Mocha", "Tokyo Night", "Rose Pine"}
						curIdx := 0
						for i, sc := range schemes {
							if c.Prefs.TermDarkScheme == sc {
								curIdx = i
							}
						}
						renderSegmentedPills(u, p, "pref-scheme", schemes, curIdx, func(idx int) {
							c.Prefs.TermDarkScheme = schemes[idx]
							c.ApplyTerminalPreferences()
						})
					})

					ui.Row(u).AlignItems(ui.Center).Children(func() {
						ui.Text(u, "终端字号").FontSize(12.5).TextColor(p.TextPrimary).Grow(1)
						sizes := []float32{11.5, 12.5, 13.5, 14.5}
						sIdx := 1
						for i, sz := range sizes {
							if c.Prefs.TermFontSize == sz {
								sIdx = i
							}
						}
						renderSegmentedPills(u, p, "pref-fsize", []string{"11.5", "12.5", "13.5", "14.5"}, sIdx, func(idx int) {
							c.Prefs.TermFontSize = sizes[idx]
							c.ApplyTerminalPreferences()
						})
					})

					renderQuietKeyVal(u, p, "全局字体", "HarmonyOS Sans")
				})
			}

			if matches("托盘 后台 多行粘贴 快照 恢复 安全 行为") {
				ui.Column(u).Padding(18, 12, 14, 12).Gap(4).Radius(11).Background(p.SubSheet).FillWidth().Transition(theme.TransSurface()).Children(func() {
					ui.Text(u, "行为与安全").FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary).PaddingX(10).MarginBottom(4)

					renderPrefSwitchCompact(u, p, "pref-tray-keep", "活跃隧道运行时关窗最小化至系统托盘", c.Prefs.MinimizeToTray, func() {
						c.Prefs.MinimizeToTray = !c.Prefs.MinimizeToTray
						c.SavePrefsAsync()
					})
					renderPrefSwitchCompact(u, p, "pref-ml-paste", "粘贴多行命令前确认预览", c.Prefs.ConfirmMultilinePaste, func() {
						c.Prefs.ConfirmMultilinePaste = !c.Prefs.ConfirmMultilinePaste
						c.SavePrefsAsync()
					})
					renderPrefSwitchCompact(u, p, "pref-ws-restore", "启动时恢复上次打开的会话", c.Prefs.RestoreWorkspace, func() {
						c.Prefs.RestoreWorkspace = !c.Prefs.RestoreWorkspace
						c.SavePrefsAsync()
					})
				})
			}

			if matches("备份 导出 导入 mwb 更新 版本 数据库 存储") {
				ui.Column(u).Padding(18, 22).Gap(12).Radius(11).Background(p.SubSheet).FillWidth().Transition(theme.TransSurface()).Children(func() {
					ui.Text(u, "数据与版本").FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary)
					renderQuietKeyVal(u, p, "版本", "MewoSSH v1.0.0")
					renderQuietKeyVal(u, p, "数据文件", c.Store.Path())

					ui.Row(u).Gap(10).MarginTop(2).Children(func() {
						expBtn := applyPressMicro(ui.ButtonBase(u.Key("pref-mwb-exp")).Height(32).Padding(0, 14).Gap(6).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
						expBtn.Children(func() {
							ui.Icon(u, theme.IconArchive).FontSize(12.5).TextColor(p.InvertFg)
							ui.Text(u, "导出备份 (.mwb)").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if expBtn.Clicked() {
							c.BackupModal = BackupModalState{Open: true, IsImport: false}
						}

						impBtn := applyPressMicro(ui.ButtonBase(u.Key("pref-mwb-imp")).Height(32).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
						impBtn.Children(func() { ui.Text(u, "恢复备份...").FontSize(12).TextColor(p.TextPrimary) })
						if impBtn.Clicked() {
							c.BackupModal = BackupModalState{Open: true, IsImport: true}
						}

						updBtn := applyPressMicro(ui.ButtonBase(u.Key("pref-chk-upd")).Height(32).Padding(0, 14).Radius(7).Border(1, p.BorderSubtle).AlignItems(ui.Center))
						updBtn.Children(func() { ui.Text(u, "检查更新").FontSize(12).TextColor(p.TextSecondary) })
						if updBtn.Clicked() {
							c.PushToast(ToastInfo, "正在检查更新...")
							updater.CheckForUpdates()
						}
					})
				})
			}
		})
	})
}

func renderPrefSwitchCompact(u *ui.Context, p theme.Palette, key, title string, on bool, toggle func()) {
	row := ui.ButtonBase(u.Key(key)).Height(38).Padding(0, 10).Radius(8).FillWidth().AlignItems(ui.Center).
		Transition(theme.TransMicro())
	hov := row.Hovered()
	prs := row.Pressed()
	if hov {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(u, title).FontSize(12.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
		renderToggleSwitch(u, p, on, hov, prs)
	})
	if row.Clicked() {
		toggle()
	}
}

// --- Live Session Island (Animated Stage Transitions + Connecting Progress + SFTP Refresh) ---

func (c *Controller) renderSessionIsland(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	ui.Column(u).Fill().Children(func() {
		if c.BroadcastMode && !inDetachedWin {
			cnt := c.broadcastCount()
			ui.Row(u.Key("bc-banner")).Height(32).FillWidth().Padding(0, 16).Gap(8).
				Background(p.VermilionSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Vermilion).
				AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
				ui.Icon(u, theme.IconBroadcast).FontSize(13.5).TextColor(p.Vermilion)
				ui.Text(u, fmt.Sprintf("群发模式 · 已选 %d 个会话", cnt)).
					FontSize(12).FontWeight(600).TextColor(p.Vermilion).Grow(1).SingleLine()
				disarm := applyPressMicro(ui.ButtonBase(u.Key("bc-disarm")).Height(22).Padding(0, 9).Radius(5).Background(p.Vermilion).AlignItems(ui.Center))
				disarm.Children(func() { ui.Text(u, "退出群发").FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")) })
				if disarm.Clicked() {
					c.BroadcastMode = false
				}
			})
		}

		// OSC 52 Remote Clipboard Read Consent Banner
		if tab.ClipboardReq != nil {
			req := tab.ClipboardReq
			ui.Row(u.Key("osc52-" + tab.ID)).Height(34).FillWidth().Padding(0, 16).Gap(10).
				Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderStrong).AlignItems(ui.Center).
				Transition(theme.TransCollapseVertical()).
				Children(func() {
					ui.Icon(u, theme.IconShield).FontSize(13).TextColor(p.Vermilion)
					ui.Text(u, "远端程序请求读取剪贴板").FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
					denyB := applyPressMicro(ui.ButtonBase(u.Key("osc52-deny-" + tab.ID)).Height(23).Padding(0, 9).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
					denyB.Children(func() { ui.Text(u, "拒绝").FontSize(11).TextColor(p.TextSecondary) })
					if denyB.Clicked() {
						tab.ClipboardReq = nil
						req.Deny()
					}
					allowB := applyPressMicro(ui.ButtonBase(u.Key("osc52-allow-" + tab.ID)).Height(23).Padding(0, 10).Radius(5).Background(p.InvertBg).AlignItems(ui.Center))
					allowB.Children(func() { ui.Text(u, "允许").FontSize(11).FontWeight(600).TextColor(p.InvertFg) })
					if allowB.Clicked() {
						tab.ClipboardReq = nil
						req.Allow()
					}
				})
		}

		c.renderSessionHeader(u, p, tab, inDetachedWin)

		if tab.State == SessionConnecting {
			ui.Column(u).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
				ui.Column(u).Width(360).Padding(24, 28).Gap(14).Radius(12).Background(p.SubSheet).
					AlignItems(ui.Center).Transition(theme.TransModalPanel()).Children(func() {
					ui.Row(u).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Spinner(u).FontSize(15).TextColor(p.Live)
						ui.Text(u, tab.StepText).Font(theme.MonoFont).FontSize(12.5).TextColor(p.TextPrimary).
							ContentTransition(ui.ContentTransition{}).SingleLine()
					})
					renderThinTrack(u, p.BorderSubtle, p.Live, max(tab.ConnectProgress, 0.2), 4)
					abortBtn := applyPressMicro(ui.ButtonBase(u.Key("abort-dial-" + tab.ID)).Height(30).Padding(0, 14).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					abortBtn.Children(func() { ui.Text(u, "取消连接").FontSize(12).TextColor(p.TextSecondary) })
					if abortBtn.Clicked() && tab.CancelDial != nil {
						tab.CancelDial()
					}
				})
			})
			return
		}

		if tab.State == SessionDisconnected {
			ui.Column(u).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
				ui.Column(u).MaxWidth(480).Padding(24, 28).Gap(14).Radius(12).Background(p.SubSheet).
					Transition(theme.TransModalPanel()).Children(func() {
					ui.Text(u, "连接已断开").FontSize(15).FontWeight(600).TextColor(p.Vermilion)
					ui.Text(u, tab.ErrorMsg).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary)
					ui.Row(u).Gap(10).Children(func() {
						retry := applyPressMicro(ui.ButtonBase(u.Key("retry-" + tab.ID)).Height(32).Padding(0, 14).Radius(7).
							Background(p.InvertBg).AlignItems(ui.Center))
						retry.Children(func() { ui.Text(u, "重新连接").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if retry.Clicked() {
							c.ReconnectSessionInPlace(tab)
						}
						if tab.ConnCfg.ID != "" {
							editB := applyPressMicro(ui.ButtonBase(u.Key("edit-err-" + tab.ID)).Height(32).Padding(0, 14).Radius(7).
								Border(1, p.BorderStrong).AlignItems(ui.Center))
							editB.Children(func() { ui.Text(u, "编辑配置").FontSize(12).TextColor(p.TextPrimary) })
							if editB.Clicked() {
								c.OpenEditHostModal(tab.ConnCfg)
							}
						}
					})
				})
			})
			return
		}

		if c.TermFindOpen && c.StageMode != 2 {
			if term := tab.PrimaryTerminal(); term != nil {
				c.renderTermFindStrip(u, p, term)
			}
		}

		ui.Column(u.Key(fmt.Sprintf("sstage-%s-%d", tab.ID, c.StageMode))).Grow(1).FillWidth().
			Transition(theme.TransPage(0)).Children(func() {
			switch c.StageMode {
			case 0:
				c.renderPaneTree(u, p, tab)
			case 1:
				if c.SftpRightSide {
					ui.Split(u, &c.RightSplitWidth, func() {
						c.renderPaneTree(u, p, tab)
					}, func() {
						c.renderSftpSheet(u, p, tab, true)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 380, SecondMin: 360, SecondMax: 640}).Fill()
				} else {
					ui.SplitVertical(u, &c.BottomDockHeight, func() {
						c.renderPaneTree(u, p, tab)
					}, func() {
						c.renderSftpSheet(u, p, tab, false)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 165, SecondMax: 440}).Fill()
				}
			case 2:
				c.renderEditorPane(u, p, tab)
			}
		})

		c.renderCommandCapsule(u, p)
	})
}

func (c *Controller) renderSessionHeader(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	hdr := ui.Row(u).Height(40).FillWidth().Padding(0, 18).Gap(9).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
		Transition(theme.TransSurface())
	if inDetachedWin {
		hdr.DragWindow()
	}
	hdr.Children(func() {
		for _, jp := range tab.ConnCfg.JumpChain {
			ui.Text(u, vault.RedactDisplay(jp, c.PrivacyMask)).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted)
			renderTopologyArrow(u, p.TextMuted, 18)
		}
		ui.Text(u, tab.Title).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
		ui.Text(u, "·").TextColor(p.TextMuted)
		ui.Text(u, tab.RemoteCWD).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary).SingleLine()

		ui.Spacer(u)

		if c.StageMode != 2 {
			fBtn := applyPressMicro(ui.ButtonBase(u.Key("sess-find-" + tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("查找 (Ctrl+F)"))
			if c.TermFindOpen {
				fBtn.Background(p.RowSelect)
			} else if fBtn.Hovered() {
				fBtn.Background(p.Hover)
			}
			fBtn.Children(func() { ui.Icon(u, theme.IconSearch).FontSize(12).TextColor(p.TextMuted) })
			if fBtn.Clicked() {
				c.TermFindOpen = !c.TermFindOpen
				if !c.TermFindOpen {
					if t := tab.PrimaryTerminal(); t != nil {
						t.EndSearch()
					}
				}
			}

			spH := applyPressMicro(ui.ButtonBase(u.Key("sess-split-h-" + tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("水平分屏 (Ctrl+Shift+D)"))
			if spH.Hovered() {
				spH.Background(p.Hover)
			}
			spH.Children(func() { ui.Icon(u, theme.IconSplitRight).FontSize(12.5).TextColor(p.TextMuted) })
			if spH.Clicked() {
				c.SplitSessionPane(tab, SplitHorizontal)
			}

			spV := applyPressMicro(ui.ButtonBase(u.Key("sess-split-v-" + tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("垂直分屏 (Ctrl+Shift+E)"))
			if spV.Hovered() {
				spV.Background(p.Hover)
			}
			spV.Children(func() { ui.Icon(u, theme.IconDockBottom).FontSize(12.5).TextColor(p.TextMuted) })
			if spV.Clicked() {
				c.SplitSessionPane(tab, SplitVertical)
			}
		}

		if inDetachedWin {
			dockB := applyPressMicro(ui.ButtonBase(u.Key("sess-dock-back-" + tab.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
			dockB.Children(func() { ui.Text(u, "合并回主窗口").FontSize(11).TextColor(p.TextSecondary) })
			if dockB.Clicked() {
				c.DockBackSession(tab)
			}
		} else {
			popB := applyPressMicro(ui.ButtonBase(u.Key("sess-popout-" + tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("弹出独立窗口 (Ctrl+Shift+N)"))
			if popB.Hovered() {
				popB.Background(p.Hover)
			}
			popB.Children(func() { ui.Icon(u, theme.IconExternal).FontSize(12).TextColor(p.TextMuted) })
			if popB.Clicked() {
				c.PopOutSessionWindow(tab)
			}
		}

		ui.Row(u).Padding(2).Gap(2).Radius(8).Background(p.SubSheet).Border(1, p.BorderSubtle).Transition(theme.TransSurface()).Children(func() {
			modes := []string{"终端", "文件", "编辑"}
			for i, m := range modes {
				idx := i
				act := c.StageMode == idx
				seg := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("smode-%s-%d", tab.ID, idx))).Height(25).Padding(0, 11).Gap(5).Radius(6).AlignItems(ui.Center))
				if act {
					seg.Background(p.Dock)
				} else if seg.Hovered() {
					seg.Background(p.Hover)
				}
				seg.Children(func() {
					col := p.TextSecondary
					if act {
						col = p.TextPrimary
					}
					t := ui.Text(u, m).FontSize(11.5).TextColor(col)
					if act {
						t.FontWeight(600)
					}
					if idx == 2 && tab.Editor != nil && tab.Editor.EditBuf.Modified() {
						ui.Box(u).Size(5, 5).Radius(99).Background(p.Vermilion)
					}
				})
				if seg.Clicked() {
					c.StageMode = idx
				}
			}
		})
	})
}

func (c *Controller) renderTermFindStrip(u *ui.Context, p theme.Palette, term interface {
	Search(string)
	SearchNext()
	EndSearch()
}) {
	ui.Row(u.Key("find-strip")).Height(34).FillWidth().Padding(0, 18).Gap(8).
		Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
		Transition(theme.TransCollapseVertical()).
		Children(func() {
			ui.Icon(u, theme.IconSearch).FontSize(12.5).TextColor(p.TextMuted)
			inp := ui.TextInputBase(u.Key("ws-tfind"), &c.TermFindQuery).
				Placeholder("查找终端内容...").PlaceholderColor(p.TextMuted).Grow(1).AutoFocus().
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						term.Search(k.Text())
						term.SearchNext()
						return true
					}
					if k.Key == ui.KeyEscape {
						term.EndSearch()
						c.TermFindOpen = false
						return true
					}
					return false
				})
			if inp.Changed() {
				if strings.TrimSpace(c.TermFindQuery) == "" {
					term.EndSearch()
				} else {
					term.Search(c.TermFindQuery)
				}
			}
			if strings.TrimSpace(c.TermFindQuery) != "" {
				cntTxt := fmt.Sprintf("%d / %d", c.TermFindStatus.Selected, c.TermFindStatus.Total)
				ui.Text(u, cntTxt).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).
					ContentTransition(ui.ContentTransition{Numeric: true})
			}
			nBtn := applyPressMicro(ui.ButtonBase(u.Key("tfind-n")).Height(23).Padding(0, 7).Radius(5))
			nBtn.Children(func() { ui.Text(u, "↓").FontSize(11).TextColor(p.TextSecondary) })
			if nBtn.Clicked() {
				term.SearchNext()
			}
		})
}

func (c *Controller) renderSftpSheet(u *ui.Context, p theme.Palette, tab *SessionTab, rightSide bool) {
	wrap := ui.Column(u).Fill().Background(p.SubSheet).Transition(theme.TransSurface())
	if rightSide {
		wrap.BorderWidth(0, 0, 0, 1).BorderColor(p.BorderSubtle)
	} else {
		wrap.BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle)
	}
	wrap.Children(func() {
		ui.Row(u).Height(34).FillWidth().Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			upBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-up-" + tab.ID)).Height(24).Padding(0, 7).Gap(4).Radius(5).AlignItems(ui.Center))
			if upBtn.Hovered() {
				upBtn.Background(p.Hover)
			}
			upBtn.Children(func() {
				ui.Icon(u, theme.IconFolderUp).FontSize(12.5).TextColor(p.TextSecondary)
				ui.Text(u, "上级").FontSize(11.5).TextColor(p.TextSecondary)
			})
			if upBtn.Clicked() {
				if tab.IsLocal {
					c.NavigateLocalDir(tab, filepath.Dir(tab.RemoteCWD))
				} else {
					c.NavigateRemoteDir(tab, path.Dir(strings.TrimRight(tab.RemoteCWD, "/")))
				}
			}

			if tab.PathEditMode {
				ui.Row(u).Width(210).Height(25).Padding(0, 8).Radius(5).Background(p.Island).Border(1, p.BorderStrong).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(u.Key("sftp-path-in-"+tab.ID), &tab.PathEditInput).
						Font(theme.MonoFont).FontSize(11).Grow(1).AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								target := strings.TrimSpace(k.Text())
								tab.PathEditMode = false
								if target != "" {
									c.NavigateRemoteDir(tab, target)
								}
								return true
							}
							if k.Key == ui.KeyEscape {
								tab.PathEditMode = false
								return true
							}
							return false
						})
				})
			} else {
				pathBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-path-btn-"+tab.ID)).Height(24).Padding(0, 6).Gap(5).Radius(5).AlignItems(ui.Center).Tooltip("点击输入路径"))
				if pathBtn.Hovered() {
					pathBtn.Background(p.Hover)
				}
				pathBtn.Children(func() {
					if tab.SFTPRefreshing {
						ui.Spinner(u).FontSize(10).TextColor(p.Live)
					} else {
						ui.Box(u).Size(5, 5).Radius(99).Background(p.Live)
					}
					ui.Text(u, tab.RemoteCWD).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
				})
				if pathBtn.Clicked() {
					tab.PathEditInput = tab.RemoteCWD
					tab.PathEditMode = true
				}
			}

			ui.Row(u).Width(116).Height(24).Padding(0, 7).Gap(4).Radius(5).Background(p.Island).AlignItems(ui.Center).Children(func() {
				ui.Icon(u, theme.IconSearch).FontSize(10.5).TextColor(p.TextMuted)
				ui.TextInputBase(u.Key("sftp-flt-"+tab.ID), &tab.SFTPFilter).
					Placeholder("筛选...").PlaceholderColor(p.TextMuted).FontSize(11).Grow(1)
			})

			ui.Spacer(u)

			dotBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-dot-"+tab.ID)).Height(24).Padding(0, 6).Radius(5).AlignItems(ui.Center).Tooltip("隐藏文件"))
			if tab.ShowHiddenFiles {
				dotBtn.Background(p.RowSelect)
			}
			dotBtn.Children(func() { ui.Text(u, ".*").Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary) })
			if dotBtn.Clicked() {
				tab.ShowHiddenFiles = !tab.ShowHiddenFiles
			}

			mkBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-mkdir-"+tab.ID)).Height(24).Padding(0, 7).Radius(5).AlignItems(ui.Center).Tooltip("新建文件夹"))
			if mkBtn.Hovered() {
				mkBtn.Background(p.Hover)
			}
			mkBtn.Children(func() { ui.Icon(u, theme.IconFolderPlus).FontSize(12.5).TextColor(p.TextSecondary) })
			if mkBtn.Clicked() {
				c.SFTPPromptModal = SFTPPromptState{Open: true, Kind: "mkdir", Tab: tab, IsRemote: !tab.IsLocal, InputName: "new-folder"}
			}

			nfBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-touch-"+tab.ID)).Height(24).Padding(0, 7).Radius(5).AlignItems(ui.Center).Tooltip("新建文件"))
			if nfBtn.Hovered() {
				nfBtn.Background(p.Hover)
			}
			nfBtn.Children(func() { ui.Icon(u, theme.IconPlus).FontSize(12.5).TextColor(p.TextSecondary) })
			if nfBtn.Clicked() {
				c.SFTPPromptModal = SFTPPromptState{Open: true, Kind: "touch", Tab: tab, IsRemote: !tab.IsLocal, InputName: "config.yaml"}
			}

			if !tab.IsLocal {
				upAct := applyPressMicro(ui.ButtonBase(u.Key("sftp-upload-" + tab.ID)).Height(24).Padding(0, 8).Gap(4).Radius(5).AlignItems(ui.Center))
				if upAct.Hovered() {
					upAct.Background(p.Hover)
				}
				upAct.Children(func() {
					ui.Icon(u, theme.IconUpload).FontSize(12).TextColor(p.TextSecondary)
					ui.Text(u, "上传").FontSize(11).TextColor(p.TextSecondary)
				})
				if upAct.Clicked() {
					win := c.Win
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Parent:   win,
							Title:    "选择上传文件",
							Multiple: true,
						})
						if err == nil {
							for _, lp := range paths {
								c.UploadLocalFileToTab(tab, lp)
							}
						}
					}()
				}

				upDirAct := applyPressMicro(ui.ButtonBase(u.Key("sftp-updir-" + tab.ID)).Height(24).Padding(0, 8).Radius(5).AlignItems(ui.Center).Tooltip("上传文件夹"))
				if upDirAct.Hovered() {
					upDirAct.Background(p.Hover)
				}
				upDirAct.Children(func() { ui.Text(u, "上传目录").FontSize(11).TextColor(p.TextSecondary) })
				if upDirAct.Clicked() {
					win := c.Win
					go func() {
						dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Parent:    win,
							Title:     "选择上传文件夹",
							Directory: true,
						})
						if err == nil && len(dirs) > 0 {
							c.StartUploadTreeToTab(tab, dirs[0], path.Join(tab.RemoteCWD, filepath.Base(dirs[0])), nil)
						}
					}()
				}
			}

			rfBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-rf-" + tab.ID)).Padding(5).Radius(5).Label("刷新目录").Tooltip("刷新目录"))
			if rfBtn.Hovered() {
				rfBtn.Background(p.Hover)
			}
			rfBtn.Children(func() {
				if tab.SFTPRefreshing {
					ui.Spinner(u).FontSize(12).TextColor(p.Live)
				} else {
					ui.Icon(u, theme.IconRefresh).FontSize(12.5).TextColor(p.TextSecondary)
				}
			})
			if rfBtn.Clicked() {
				c.RefreshSFTPTab(tab)
			}

			if !tab.IsLocal {
				dualBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-dual-" + tab.ID)).Height(24).Padding(0, 8).Radius(5).AlignItems(ui.Center))
				if c.DualPaneSFTP && !rightSide {
					dualBtn.Background(p.RowSelect)
				} else if dualBtn.Hovered() {
					dualBtn.Background(p.Hover)
				}
				dualBtn.Children(func() { ui.Text(u, "双栏").FontSize(11).TextColor(p.TextSecondary) })
				if dualBtn.Clicked() {
					if rightSide {
						c.SftpRightSide = false
						c.DualPaneSFTP = true
					} else {
						c.DualPaneSFTP = !c.DualPaneSFTP
					}
				}
			}

			posIcon := theme.IconSplitRight
			if rightSide {
				posIcon = theme.IconDockBottom
			}
			posBtn := applyPressMicro(ui.ButtonBase(u.Key("sftp-pos-" + tab.ID)).Padding(5).Radius(5).Label("切换布局").Tooltip("底部 / 右侧停靠"))
			if posBtn.Hovered() {
				posBtn.Background(p.Hover)
			}
			posBtn.Children(func() { ui.Icon(u, posIcon).FontSize(13).TextColor(p.TextSecondary) })
			if posBtn.Clicked() {
				c.SftpRightSide = !c.SftpRightSide
			}
		})

		renderPullRefreshBar(u, p, "sftp-"+tab.ID, tab.SFTPRefreshing, &tab.SFTPPullOffset, func() {
			c.RefreshSFTPTab(tab)
		})

		ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch).Padding(0, 8, 6, 8).Gap(10).Children(func() {
			if !tab.IsLocal && c.DualPaneSFTP && !rightSide {
				ui.Column(u).Grow(1).FillHeight().Children(func() {
					c.renderFileList(u, p, tab, "本机  "+tab.LocalCWD, tab.LocalFiles, false, &tab.LocalScroll)
				})
				ui.Box(u).Width(1).FillHeight().Background(p.BorderSubtle)
			}
			caption := "远端  " + tab.Title
			if tab.IsLocal {
				caption = "本机  " + tab.LocalCWD
			}
			ui.Column(u).Grow(1).FillHeight().Children(func() {
				c.renderFileList(u, p, tab, caption, tab.RemoteFiles, !tab.IsLocal, &tab.RemoteScroll)
			})
		})
	})
}

func (c *Controller) renderFileList(u *ui.Context, p theme.Palette, tab *SessionTab, caption string, items []mewosftp.FileEntry, isRemote bool, scrollSt *ui.ScrollState) {
	ui.Row(u).Height(22).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(u, caption).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1).SingleLine()
		ui.Text(u, "大小").Width(68).FontSize(10.5).TextColor(p.TextMuted)
		ui.Text(u, "权限").Width(82).FontSize(10.5).TextColor(p.TextMuted)
		ui.Text(u, "时间").Width(46).FontSize(10.5).TextColor(p.TextMuted)
	})

	flt := strings.ToLower(strings.TrimSpace(tab.SFTPFilter))
	sc := ui.Scroll(u).Grow(1).FillWidth()
	if scrollSt != nil {
		sc.TrackScroll(scrollSt)
	}
	sc.Children(func() {
		ui.Column(u).FillWidth().Gap(1).Children(func() {
			vis := 0
			for i := range items {
				idx := i
				it := items[idx]
				if !it.IsParent {
					if !tab.ShowHiddenFiles && strings.HasPrefix(it.Name, ".") {
						continue
					}
					if flt != "" && !strings.Contains(strings.ToLower(it.Name), flt) {
						continue
					}
				}
				vIdx := vis
				vis++
				selected := tab.SelectedFile == it.Name
				row := ui.ButtonBase(u.Key(fmt.Sprintf("fl-%s-%v-%s", tab.ID, isRemote, it.Name))).
					Height(29).Padding(0, 10).Gap(8).Radius(7).FillWidth().AlignItems(ui.Center).
					Transition(theme.TransListItem(vIdx))
				if selected {
					row.Background(p.RowSelect)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ic := theme.IconFile
					icCol := p.TextMuted
					nameCol := p.TextPrimary
					if it.IsParent {
						ic = theme.IconFolderUp
						nameCol = p.TextSecondary
					} else if it.IsDir {
						ic = theme.IconFolder
						icCol = p.TextSecondary
					} else if it.IsCode {
						ic = theme.IconFileCode
						icCol = p.TextPrimary
					} else if it.IsExec {
						ic = theme.IconZap
						icCol = p.Live
					}
					ui.Icon(u, ic).FontSize(13).TextColor(icCol)
					ui.Text(u, it.Name).Font(theme.MonoFont).FontSize(12).TextColor(nameCol).Grow(1).SingleLine()

					if it.IsCode && selected {
						ui.Text(u, "编辑 →").FontSize(11).FontWeight(500).TextColor(p.TextPrimary).MarginRight(4)
					}

					ui.Text(u, it.SizeText).Width(68).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
					ui.Text(u, it.PermText).Width(82).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
					ui.Text(u, it.ModText).Width(46).FontSize(11).TextColor(p.TextMuted).SingleLine()
				})

				if isRemote && !it.IsParent && idx < len(tab.RemoteMenus) {
					cm := ui.ContextMenuBase(u, row, &tab.RemoteMenus[idx])
					cm.Popup(func(panel ui.Element) {
						panel.Width(196).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
						panel.Children(func() {
							if it.IsDir {
								renderContextMenuItem(u, cm, p, theme.IconTerminal, "终端进入目录", "", false, func() {
									c.NavigateRemoteDir(tab, it.FullPath)
									c.SendCommandToSession("cd " + mewosftp.ShellQuotePOSIX(it.FullPath))
								})
								renderContextMenuItem(u, cm, p, theme.IconDownload, "下载文件夹...", "", false, func() {
									win := c.Win
									go func() {
										dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
											Parent:            win,
											Title:             "选择保存目录",
											Directory:         true,
											CreateDirectories: true,
										})
										if err == nil && len(dirs) > 0 {
											c.StartDownloadTreeFromTab(tab, it, filepath.Join(dirs[0], it.Name))
										}
									}()
								})
							} else {
								renderContextMenuItem(u, cm, p, theme.IconFileCode, "在线编辑", "", false, func() {
									c.OpenFileInEditor(tab, it, true)
								})
								renderContextMenuItem(u, cm, p, theme.IconDownload, "下载...", "", false, func() {
									win := c.Win
									go func() {
										dlDir, _ := mygo.App.Path(mygo.PathDownloads)
										dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
											Parent:      win,
											Title:       "保存文件",
											DefaultPath: filepath.Join(dlDir, it.Name),
										})
										if err == nil && dest != "" {
											c.DownloadRemoteFileFromTab(tab, it, dest)
										}
									}()
								})
							}
							renderContextMenuItem(u, cm, p, theme.IconEdit, "重命名...", "", false, func() {
								c.SFTPPromptModal = SFTPPromptState{
									Open:      true,
									Kind:      "rename",
									Tab:       tab,
									IsRemote:  true,
									OldPath:   it.FullPath,
									InputName: it.Name,
								}
							})
							renderContextMenuItem(u, cm, p, theme.IconShield, fmt.Sprintf("权限 (%04o)...", it.Octal), "", false, func() {
								c.OpenChmodForEntry(tab, idx, it)
							})
							renderContextMenuItem(u, cm, p, theme.IconCopy, "复制路径", "", false, func() {
								mygo.Clipboard.WriteText(it.FullPath)
								c.PushToast(ToastSuccess, "已复制路径")
							})
							renderContextMenuItem(u, cm, p, theme.IconTrash, "删除", "", true, func() {
								go func() {
									if err := tab.SFTPSvc.RemoveRemoteRecursive(it.FullPath); err == nil {
										c.PostUI(func() { c.PushToast(ToastInfo, "已删除 "+it.Name) })
										c.NavigateRemoteDir(tab, tab.RemoteCWD)
									} else {
										c.PostUI(func() { c.PushToast(ToastError, "删除失败: "+err.Error()) })
									}
								}()
							})
						})
					})
				} else if !isRemote && !tab.IsLocal && !it.IsParent && idx < len(tab.LocalMenus) {
					cm := ui.ContextMenuBase(u, row, &tab.LocalMenus[idx])
					cm.Popup(func(panel ui.Element) {
						panel.Width(188).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
						panel.Children(func() {
							upLb := "上传至远端"
							if it.IsDir {
								upLb = "上传文件夹至远端"
							}
							renderContextMenuItem(u, cm, p, theme.IconUpload, upLb, "", false, func() {
								c.UploadLocalFileToTab(tab, it.FullPath)
							})
							if !it.IsDir {
								renderContextMenuItem(u, cm, p, theme.IconFileCode, "编辑本机文件", "", false, func() {
									c.OpenFileInEditor(tab, it, false)
								})
							}
						})
					})
				}

				if row.Clicked() {
					tab.SelectedFile = it.Name
					if it.IsDir {
						if isRemote && !tab.IsLocal {
							c.NavigateRemoteDir(tab, it.FullPath)
						} else {
							c.NavigateLocalDir(tab, it.FullPath)
						}
					} else if it.IsCode || it.SizeBytes < 1024*1024 {
						c.OpenFileInEditor(tab, it, isRemote)
					} else if !isRemote && !tab.IsLocal {
						c.UploadLocalFileToTab(tab, it.FullPath)
					}
				}
			}
		})
	})
}

func (c *Controller) renderEditorPane(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ed := tab.Editor
	if ed == nil {
		ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(u, "未打开文件").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			back := applyPressMicro(ui.ButtonBase(u.Key("ed-empty-back")).Height(30).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
			back.Children(func() { ui.Text(u, "浏览文件").FontSize(12).TextColor(p.TextPrimary) })
			if back.Clicked() {
				c.StageMode = 1
			}
		})
		return
	}

	ui.Column(u).Fill().Background(p.Island).Transition(theme.TransSurface()).Children(func() {
		ui.Row(u).Height(38).FillWidth().Padding(0, 18).Gap(10).
			BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
			Children(func() {
				backBtn := applyPressMicro(ui.ButtonBase(u.Key("ed-back")).Height(25).Padding(0, 8).Radius(6).AlignItems(ui.Center))
				if backBtn.Hovered() {
					backBtn.Background(p.Hover)
				}
				backBtn.Children(func() { ui.Text(u, "← 文件").FontSize(11.5).TextColor(p.TextSecondary) })
				if backBtn.Clicked() {
					c.StageMode = 1
				}

				ui.Icon(u, theme.IconFileCode).FontSize(13.5).TextColor(p.TextPrimary)
				ui.Text(u, ed.DisplayName).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(u, ed.Encoding+" · "+ed.PermText).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)

				if ed.StatusMsg != "" {
					col := p.Live
					if ed.HasConflict {
						col = p.Vermilion
					}
					ui.Text(u, "· "+ed.StatusMsg).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
				}

				ui.Spacer(u)

				mLabel := "对比差异"
				if ed.ShowDiff {
					mLabel = "编辑视图"
				}
				mBtn := applyPressMicro(ui.ButtonBase(u.Key("ed-diff-toggle")).Height(26).Padding(0, 10).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
				if mBtn.Hovered() {
					mBtn.Background(p.Hover)
				}
				mBtn.Children(func() { ui.Text(u, mLabel).FontSize(11.5).TextColor(p.TextSecondary) })
				if mBtn.Clicked() {
					ed.ShowDiff = !ed.ShowDiff
				}

				saveLabel := "保存 (Ctrl+S)"
				if ed.HasConflict {
					saveLabel = "确认覆盖"
				}
				saveBtn := applyPressMicro(ui.ButtonBase(u.Key("ed-save")).Height(26).Padding(0, 13).Gap(6).Radius(6).
					Background(p.InvertBg).AlignItems(ui.Center).Disabled(ed.Saving))
				saveBtn.Children(func() {
					if ed.Saving {
						ui.Spinner(u).FontSize(11).TextColor(p.InvertFg)
						ui.Text(u, "保存中...").FontSize(11.5).FontWeight(600).TextColor(p.InvertFg)
					} else {
						ui.Text(u, saveLabel).FontSize(11.5).FontWeight(600).TextColor(p.InvertFg)
					}
				})
				if saveBtn.Clicked() && !ed.Saving {
					c.SaveActiveEditor(tab, ed.HasConflict)
				}
			})

		if ed.ShowDiff {
			editor.DiffView(u, ed.DiffState).Grow(1).FillWidth()
		} else {
			editor.View(u, ed.EdState).Grow(1).FillWidth()
		}
	})
}

func (c *Controller) renderCommandCapsule(u *ui.Context, p theme.Palette) {
	trimmed := strings.TrimSpace(c.CommandInput)
	hasCmd := trimmed != ""
	cnt := c.broadcastCount()

	ui.Row(u).Height(50).FillWidth().Padding(4, 18, 10, 18).Background(p.Island).AlignItems(ui.Center).Transition(theme.TransSurface()).Children(func() {
		capBorder := p.BorderStrong
		if c.BroadcastMode {
			capBorder = p.Vermilion
		}
		capsule := ui.Row(u).Grow(1).Height(36).Padding(0, 12).Gap(10).Radius(10).
			Background(p.Dock).Border(1, capBorder).AlignItems(ui.Center).Transition(theme.TransMicro())
		capsule.Children(func() {
			sigilCol := p.TextMuted
			if c.BroadcastMode {
				sigilCol = p.Vermilion
			}
			ui.Text(u, "❯").Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(sigilCol)

			ph := "发送命令 (↑/↓ 历史)..."
			if c.BroadcastMode {
				ph = fmt.Sprintf("群发命令至 %d 个会话...", cnt)
			}
			ui.TextInputBase(u.Key("ws-cmd-in"), &c.CommandInput).
				Placeholder(ph).PlaceholderColor(p.TextMuted).Grow(1).
				OnTextKey(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEnter:
						if k.Mods == 0 {
							cmd := strings.TrimSpace(k.Text())
							if cmd != "" {
								c.SendCommandToSession(cmd)
								k.SetText("")
							}
							return true
						}
					case ui.KeyUp:
						if len(c.CommandHistory) > 0 {
							if c.CommandHistIdx < 0 {
								c.CommandHistIdx = len(c.CommandHistory) - 1
							} else if c.CommandHistIdx > 0 {
								c.CommandHistIdx--
							}
							k.SetText(c.CommandHistory[c.CommandHistIdx])
							return true
						}
					case ui.KeyDown:
						if len(c.CommandHistory) > 0 && c.CommandHistIdx >= 0 {
							if c.CommandHistIdx+1 < len(c.CommandHistory) {
								c.CommandHistIdx++
								k.SetText(c.CommandHistory[c.CommandHistIdx])
							} else {
								c.CommandHistIdx = -1
								k.SetText("")
							}
							return true
						}
					}
					return false
				})

			for i, sn := range []string{"ls -la", "df -h", "pwd"} {
				cmd := sn
				chip := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("ws-snip-%d", i))).Height(22).Padding(0, 8).Radius(5).
					Background(p.SubSheet).AlignItems(ui.Center))
				if chip.Hovered() {
					chip.Background(p.RowSelect)
				}
				chip.Children(func() { ui.Text(u, cmd).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary) })
				if chip.Clicked() {
					c.SendCommandToSession(cmd)
				}
			}

			ui.Box(u).Size(1, 14).Background(p.BorderSubtle)

			bcBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-bc-btn")).Height(24).Padding(0, 9).Gap(5).Radius(6).AlignItems(ui.Center))
			if c.BroadcastMode {
				bcBtn.Background(p.VermilionSoft)
			} else if bcBtn.Hovered() {
				bcBtn.Background(p.Hover)
			}
			bcBtn.Children(func() {
				col := p.TextSecondary
				lb := "群发"
				if c.BroadcastMode {
					col = p.Vermilion
					lb = fmt.Sprintf("群发 · %d", cnt)
				}
				ui.Icon(u, theme.IconBroadcast).FontSize(12.5).TextColor(col)
				ui.Text(u, lb).FontSize(11.5).FontWeight(500).TextColor(col)
			})
			if bcBtn.Clicked() {
				c.BroadcastMode = !c.BroadcastMode
			}

			if hasCmd {
				subBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-cmd-send")).Height(24).Padding(0, 10).Radius(6).AlignItems(ui.Center))
				fg := p.InvertFg
				lb := "发送"
				if c.BroadcastMode {
					subBtn.Background(p.Vermilion)
					fg = ui.Hex("#FFFFFF")
					lb = "广播"
				} else {
					subBtn.Background(p.InvertBg)
				}
				subBtn.Children(func() { ui.Text(u, lb).FontSize(11.5).FontWeight(600).TextColor(fg) })
				if subBtn.Clicked() {
					c.SendCommandToSession(trimmed)
					c.CommandInput = ""
				}
			}
		})
	})
}

func (c *Controller) renderAnchoredTransferPopover(u *ui.Context, p theme.Palette, anchor ui.Element) {
	ui.PopoverBase(u, anchor, &c.ShowTransfers, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomRight, ui.AnchorTopRight).MarginTop(6).
			Width(396).Padding(14).Gap(10).Radius(12).
			Background(p.Dock).Border(1, p.BorderStrong).
			Transition(theme.TransPopover())
		if p.Dark {
			panel.Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.45))
		} else {
			panel.Shadow(0, 10, 28, 0, ui.RGBA(24, 24, 27, 0.12))
		}

		c.TransfersMu.Lock()
		snapshot := append([]core.TransferItem(nil), c.Transfers...)
		c.TransfersMu.Unlock()

		panel.Children(func() {
			ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, "传输队列").FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if len(snapshot) > 0 {
					clrBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-clear")).Height(22).Padding(0, 7).Radius(5))
					clrBtn.Children(func() { ui.Text(u, "清理已完成").FontSize(11).TextColor(p.TextMuted) })
					if clrBtn.Clicked() {
						c.TransfersMu.Lock()
						var active []core.TransferItem
						for _, it := range c.Transfers {
							if it.Status == core.TransferRunning || it.Status == core.TransferQueued || it.Status == core.TransferPaused {
								active = append(active, it)
							}
						}
						c.Transfers = active
						c.TransfersMu.Unlock()
					}
				}
				xBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-close")).Padding(4).Radius(5))
				xBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(12.5).TextColor(p.TextMuted) })
				if xBtn.Clicked() {
					c.ShowTransfers = false
				}
			})

			if len(snapshot) == 0 {
				ui.Row(u).Padding(16).Justify(ui.Center).Children(func() {
					ui.Text(u, "暂无传输任务").FontSize(11.5).TextColor(p.TextMuted)
				})
				return
			}

			limit := min(len(snapshot), 6)
			for i := 0; i < limit; i++ {
				xf := snapshot[i]
				var pct float32
				if xf.TotalBytes > 0 {
					pct = float32(xf.DoneBytes) / float32(xf.TotalBytes)
				} else if xf.Status == core.TransferDone {
					pct = 1.0
				}
				arrow := "↑ "
				if xf.Direction == "download" {
					arrow = "↓ "
				}
				title := arrow + filepath.Base(xf.LocalPath)
				if xf.IsDir && xf.TotalFiles > 0 {
					title += fmt.Sprintf(" (%d/%d)", xf.DoneFiles, xf.TotalFiles)
				}
				ui.Column(u.Key("xf-" + xf.ID)).Padding(10, 11).Gap(6).Radius(8).Background(p.SubSheet).
					Transition(theme.TransListItem(i)).Children(func() {
					ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(u, title).Font(theme.MonoFont).FontSize(11.5).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
						ui.Text(u, "→ "+xf.HostName).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).Grow(1).SingleLine()
						ui.Text(u, fmt.Sprintf("%.0f%%", pct*100)).Font(theme.MonoFont).FontSize(11).FontWeight(600).TextColor(p.TextPrimary)

						if xf.Status == core.TransferRunning {
							pBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-pause-" + xf.ID)).Padding(3).Radius(4).Tooltip("暂停"))
							pBtn.Children(func() { ui.Icon(u, theme.IconPause).FontSize(11).TextColor(p.TextSecondary) })
							if pBtn.Clicked() {
								c.PauseTransfer(xf.ID)
							}
						} else if xf.Status == core.TransferPaused || xf.Status == core.TransferFailed {
							rBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-resume-" + xf.ID)).Padding(3).Radius(4).Tooltip("继续"))
							rBtn.Children(func() { ui.Icon(u, theme.IconPlay).FontSize(11).TextColor(p.Live) })
							if rBtn.Clicked() {
								c.ResumeOrRetryTransfer(xf.ID)
							}
						}
						if xf.Status == core.TransferRunning || xf.Status == core.TransferPaused {
							cBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-cancel-" + xf.ID)).Padding(3).Radius(4).Tooltip("取消"))
							cBtn.Children(func() { ui.Icon(u, theme.IconClose).FontSize(11).TextColor(p.TextMuted) })
							if cBtn.Clicked() {
								c.CancelTransfer(xf.ID)
							}
						}
					})
					barCol := p.Live
					if xf.Status == core.TransferFailed || xf.Status == core.TransferCanceled {
						barCol = p.Vermilion
					} else if xf.Status == core.TransferPaused {
						barCol = p.TextSecondary
					}
					renderThinTrack(u, p.BorderSubtle, barCol, pct, 3.5)
					meta := fmt.Sprintf("%s / %s", mewosftp.FormatIECBytes(xf.DoneBytes), mewosftp.FormatIECBytes(xf.TotalBytes))
					if xf.Status == core.TransferRunning && xf.SpeedBps > 0 {
						meta += fmt.Sprintf(" · %s/s", mewosftp.FormatIECBytes(xf.SpeedBps))
					} else if xf.Status == core.TransferDone {
						meta += " · 完成"
					} else if xf.ErrorMsg != "" {
						meta = xf.ErrorMsg
					}
					ui.Text(u, meta).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
				})
			}
		})
	})
}

func (c *Controller) ImportPrivateKeyFileDialog() {
	win := c.Win
	go func() {
		home, _ := os.UserHomeDir()
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "选择私钥文件",
			DefaultPath: filepath.Join(home, ".ssh"),
			Multiple:    true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		c.PostUI(func() {
			c.HandleDroppedKeyFiles(paths)
		})
	}()
}
