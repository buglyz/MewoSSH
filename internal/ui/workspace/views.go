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
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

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
	p := theme.ApplyWorkspace(u, c.Prefs.Dark, c.Prefs.ColorScheme, c.Prefs.Font)
	if c.Prefs.UIZoom >= 0.8 && c.Prefs.UIZoom <= 1.5 {
		u.SetZoom(c.Prefs.UIZoom)
	}
	compact := narrowWorkspace(u)
	root := ui.Column(u.Key("workspace-root")).Fill().Background(p.Chassis).Transition(theme.TransSurface())
	navOpen := ui.Local(root, "compact-navigation", func() bool { return false })
	if !compact {
		*navOpen = false
	}
	if c.ShowWing && !compact || c.ServerInfoModalOpen || compact && *navOpen {
		c.visibleMetrics.Store(c.ActiveSession())
	} else {
		c.visibleMetrics.Store(nil)
	}

	// Global Keyboard Shortcuts
	u.OnShortcut(ui.Ctrl, ui.KeyK, func() {
		c.CmdPaletteOpen = !c.CmdPaletteOpen
		c.CmdPaletteCursor = 0
	})
	u.OnShortcut(ui.Ctrl, ui.KeyB, func() {
		if compact {
			*navOpen = !*navOpen
		} else {
			c.ShowWing = !c.ShowWing
		}
	})
	u.OnShortcut(ui.Ctrl, ui.KeyT, func() {
		c.OpenLocalShellTab()
	})
	u.OnShortcut(ui.Ctrl, ui.KeyN, func() {
		c.OpenNewHostModal()
	})
	u.OnShortcut(ui.Ctrl, ui.KeyComma, c.OpenSettings)
	u.OnShortcut(ui.Ctrl, ui.KeyF, func() {
		if c.ActiveSession() != nil && (c.StageMode == 0 || !compact && c.StageMode == 1) {
			c.TermFindOpen = !c.TermFindOpen
		}
	})
	u.OnShortcut(ui.Ctrl, ui.KeyS, func() {
		if tab := c.ActiveSession(); tab != nil && c.StageMode == 2 && tab.Editor != nil {
			c.SaveActiveEditor(tab, false)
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
	root.Children(func() {
		if compact {
			c.renderCompactTopBar(u, p, navOpen)
		} else {
			c.renderSeamlessTopBar(u, p)
		}

		body := ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch)
		body.Children(func() {
			if c.ShowWing && !compact {
				c.renderRecessedTray(u, p)
			}

			leftPad := float32(0)
			if !c.ShowWing || compact {
				leftPad = 10
			}
			ui.Column(u).Grow(1).FillHeight().Padding(0, 10, 10, leftPad).Transition(theme.TransMicro()).Children(func() {
				island := ui.Column(u).Fill().Radius(theme.RadiusSurface).Clip().Background(p.Island).Transition(theme.TransSurface())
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
		if compact && *navOpen {
			c.renderCompactNavigation(u, p, navOpen)
		}
		c.renderAllModals(u, p)
	})
}

func (c *Controller) renderDetachedPlaceholderIsland(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
		ui.Column(u).MaxWidth(400).Padding(22, 26).Gap(14).Radius(12).Background(p.SubSheet).Transition(theme.TransModalPanel()).Children(func() {
			ui.Text(u, tab.Title+" · 独立窗口运行中").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			ui.Row(u).Gap(10).Children(func() {
				focBtn := applyPressMicro(ui.ButtonBase(u.Key("det-focus-"+tab.ID)).Height(32).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
				focBtn.Children(func() { ui.Text(u, "定位窗口").FontSize(12).TextColor(p.TextPrimary) })
				if focBtn.Clicked() && tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
					tab.DetachedWin.Show()
					tab.DetachedWin.Focus()
				}

				dockBtn := applyPressMicro(ui.ButtonBase(u.Key("det-dock-"+tab.ID)).Height(32).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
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

				ui.Text(u, "MewoSSH").FontSize(13).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary).SingleLine()
			})

			// Fixed Hub Entry + Dynamic Live Session Tabs
			ui.ScrollHorizontal(u.Key("workspace-tab-strip")).Height(34).Grow(1).MinWidth(0).Scrollbars(false).Children(func() {
				ui.Row(u).Height(34).Gap(3).AlignItems(ui.Center).Children(func() {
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
								txt := ui.Text(u, c.displaySessionName(s)).FontSize(12).TextColor(col).SingleLine()
								if active {
									txt.FontWeight(500)
								}
								if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
									ui.Text(u, "独立").FontSize(9.5).TextColor(p.Live).SingleLine()
								} else if active && s.RTTText != "" {
									ui.Text(u, s.RTTText).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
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
								xBtn := closeButton(u, p, "sess-close-"+s.ID, "关闭会话", 21)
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
						AlignItems(ui.Center).Label("新建本机终端").Tooltip("新建本机终端 (Ctrl+T)"))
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
			})

			// Right Control Cluster
			ui.Row(u).Gap(4).AlignItems(ui.Center).Children(func() {
				cmdBtn := applyPressMicro(ui.ButtonBase(u.Key("top-cmdk")).Height(27).Padding(0, 9).Gap(6).Radius(7).
					Border(1, p.BorderSubtle).AlignItems(ui.Center).Label("搜索").Tooltip("命令面板 (Ctrl+K)"))
				if cmdBtn.Hovered() {
					cmdBtn.Background(p.Hover)
				}
				cmdBtn.Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(12).TextColor(p.TextMuted)
					ui.Text(u, "搜索").FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
					ui.Text(u, "Ctrl+K").Font(theme.ContextMono(u)).FontSize(10).TextColor(p.TextMuted).SingleLine()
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
							Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.Live).SingleLine()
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
					c.OpenSettings()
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
					renderBraunTrayNavRow(u, p, "hub-m3", theme.IconSettings, "设置", "", c.SettingsOpen, c.OpenSettings)
				})

				if c.HubSection == 0 {
					c.renderHostGroups(u, p, func() {})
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

func (c *Controller) renderHostGroups(u *ui.Context, p theme.Palette, done func()) {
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
			nf := applyPressMicro(ui.ButtonBase(u.Key("tray-new-folder")).MinWidth(controlSize(u, 20)).MinHeight(controlSize(u, 20)).
				Padding(2, 4).Radius(4).Label("新建主机分组").Tooltip("新建主机分组"))
			if nf.Hovered() {
				nf.Background(p.Hover)
			}
			nf.Children(func() { ui.Icon(u, theme.IconFolderPlus).FontSize(12).TextColor(p.TextMuted) })
			if nf.Clicked() {
				c.FolderModal = FolderDraft{Open: true, ParentID: c.ActiveFolderID}
				done()
			}
		})

		allAct := c.HomeFilter == "全部主机" && c.ActiveFolderID == "" && !c.OnlyFavorites
		renderBraunTrayNavRow(u, p, "grp-all", nil, "全部主机", fmt.Sprintf("%d", len(c.Connections)), allAct, func() {
			c.HomeFilter = "全部主机"
			c.ActiveFolderID = ""
			c.OnlyFavorites = false
			done()
		})
		if favCount > 0 || c.OnlyFavorites {
			renderBraunTrayNavRow(u, p, "grp-fav", theme.IconStar, "收藏", fmt.Sprintf("%d", favCount), c.OnlyFavorites, func() {
				c.OnlyFavorites = !c.OnlyFavorites
				c.ActiveFolderID = ""
				done()
			})
		}

		c.renderFolderTreeRows(u, p, "", 0, folderCounts, done)

		for i, g := range groupOrder {
			grp := g
			act := c.HomeFilter == grp && c.ActiveFolderID == "" && !c.OnlyFavorites
			renderBraunTrayNavRow(u, p, fmt.Sprintf("grp-%d", i), nil, grp, fmt.Sprintf("%d", groupCounts[grp]), act, func() {
				c.HomeFilter = grp
				c.ActiveFolderID = ""
				c.OnlyFavorites = false
				done()
			})
		}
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

func (c *Controller) renderFolderTreeRows(u *ui.Context, p theme.Palette, parentID string, depth int, counts map[string]int, done func()) {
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

		ui.Row(u.Key("fld-wrap-" + fld.ID)).AlignItems(ui.Center).PaddingLeft(float32(depth * 10)).Transition(theme.TransCollapseVertical()).Children(func() {
			if hasSub {
				tog := applyPressMicro(ui.ButtonBase(u.Key("fld-exp-"+fld.ID)).Size(controlSize(u, 18), controlSize(u, 26)).
					Radius(4).Justify(ui.Center).AlignItems(ui.Center).Label("下级分组 " + fld.Name).Expanded(!collapsed))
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
					done()
				})
			})
		})

		if hasSub && !collapsed {
			c.renderFolderTreeRows(u, p, fld.ID, depth+1, counts, done)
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
							ui.Text(u, fmt.Sprintf("%d", len(c.Sessions))).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted)
						}
					})

					for i, s := range c.Sessions {
						tIdx := i + 1
						sess := s
						isFocused := c.ActiveTabIdx == tIdx
						row := applyPressMicro(ui.ButtonBase(u.Key("tray-sess-"+sess.ID)).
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
									txt := ui.Text(u, c.displaySessionName(sess)).FontSize(12.5).TextColor(col).Grow(1).SingleLine()
									if isFocused {
										txt.FontWeight(500)
									}
									if c.BroadcastMode {
										renderCheckSquare(u, p, sess.InBroadcast, p.Vermilion)
									} else if sess.State == SessionConnecting {
										ui.Spinner(u).FontSize(10.5).TextColor(p.Live)
									} else {
										ui.Text(u, sess.RTTText).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted)
									}
								})
								sub := "本机 Shell"
								if !sess.IsLocal {
									sub = c.maskEndpoint(sess.ConnCfg.Username, sess.ConnCfg.Host, sess.ConnCfg.Port)
								}
								ui.Text(u, sub).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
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
							tRow := applyPressMicro(ui.ButtonBase(u.Key("tr-pf-"+rule.ID)).Padding(6, 8).Radius(7).FillWidth())
							if tRow.Hovered() {
								tRow.Background(p.Hover)
							}
							tRow.Children(func() {
								ui.Column(u).Grow(1).Gap(2).Children(func() {
									ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
										ui.Text(u, "-"+rule.Kind).Font(theme.ContextMono(u)).FontSize(10.5).FontWeight(600).TextColor(p.TextMuted)
										ui.Text(u, rule.Name).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).Grow(1).SingleLine()
										if busy {
											ui.Spinner(u).FontSize(11).TextColor(p.Live)
										} else {
											renderMicroPillSwitch(u, p, st.Active)
										}
									})
									route := c.forwardRoute(rule, st.BoundAddr)
									ui.Text(u, route).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).
										FillWidth().MinWidth(0).SingleLine().Ellipsis("…").Tooltip(route)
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
			default:
				c.renderHostDirectoryIsland(u, p)
			}
		})
}

func (c *Controller) renderHostDirectoryIsland(u *ui.Context, p theme.Palette) {
	compact := compactWorkspace(u)
	padY, padX := float32(26), float32(34)
	if compact {
		padY, padX = 12, 12
	}
	ui.Scroll(u).Fill().TrackScroll(&c.HubScroll).Children(func() {
		ui.Column(u).Padding(padY, padX).Gap(16).FillWidth().MaxWidth(1140).Children(func() {
			renderPullRefreshBar(u, p, "hosts", c.RefreshingHub, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Column(u).Gap(12).FillWidth().Children(func() {
				ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(u, "主机").FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
					if compact {
						ui.Spacer(u)
						if compactIconButton(u, p, "dir-refresh-small", "刷新主机列表", theme.IconRefresh, c.RefreshingHub).Disabled(c.RefreshingHub).Clicked() {
							c.TriggerHubRefresh()
						}
						if compactIconButton(u, p, "dir-import-small", "导入 SSH 配置", theme.IconDownload, c.ImportModalOpen).Clicked() {
							c.ScanLocalSSHConfig()
						}
						if assetAction(u, p, "dir-new-small", "新建主机", true, false, false).Height(compactControlSize).Clicked() {
							c.OpenNewHostModal()
						}
						return
					}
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
				ui.Row(u).Height(controlSize(u, 42)).Padding(0, 6, 0, 12).Gap(5).Radius(10).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).
					Transition(theme.TransSurface()).
					Children(func() {
						ui.Text(u, "ssh ▸").Font(theme.ContextMono(u)).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
						placeholder := "搜索主机，或输入 user@host -p 22 回车直连..."
						if compact {
							placeholder = "搜索主机或输入地址"
						}
						ui.TextInputBase(u.Key("dir-quick-input"), &c.SearchQuery).Label("搜索主机或输入地址").
							Placeholder(placeholder).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).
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
							clr := closeButton(u, p, "dir-q-clr", "清除主机搜索", 23)
							if clr.Clicked() {
								c.SearchQuery = ""
							}
						}
						if compact {
							if compactIconButton(u, p, "dir-quick-go", "连接输入的地址", theme.IconChevronR, false).
								Disabled(strings.TrimSpace(c.SearchQuery) == "").Clicked() {
								if qc, err := core.ParseQuickConnect(strings.TrimSpace(c.SearchQuery)); err == nil {
									c.SearchQuery = ""
									c.ConnectSSH(qc)
								} else {
									c.PushToast(ToastError, "地址格式无效")
								}
							}
						} else {
							ui.Text(u, "↵").Font(theme.ContextMono(u)).FontSize(13).TextColor(p.TextMuted)
						}
					})

				// Tag Filter Chips
				allTags := c.AllUniqueTags()
				if len(allTags) > 0 {
					ui.Row(u).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
						allBtn := applyPressMicro(ui.ButtonBase(u.Key("tagf-all")).Height(controlSize(u, 22)).Padding(0, 9).Radius(99).
							Label("全部标签").Selected(c.ActiveTagFilter == "").AlignItems(ui.Center))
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
							chip := applyPressMicro(ui.ButtonBase(u.Key("tagf-"+tag)).Height(controlSize(u, 22)).Padding(0, 9).MaxWidth(220).
								Label("筛选标签 " + tag).Selected(act).Radius(99).AlignItems(ui.Center))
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
								ui.Text(u, "#"+tag).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(col).SingleLine().Ellipsis("…")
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
					if compact {
						return
					}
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
			windowWidth, _ := u.Size()
			compactTable := windowWidth < 1060
			nameWidth, addrWidth, stateWidth := float32(170), float32(174), float32(76)
			if compactTable {
				nameWidth, addrWidth, stateWidth = 136, 154, 68
			}
			ui.Column(u).Gap(3).FillWidth().Children(func() {
				if !compact {
					ui.Row(u).Padding(0, 14, 6, 14).Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Row(u).Width(nameWidth).PaddingLeft(16).Children(func() {
							ui.Text(u, "名称").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						})
						ui.Text(u, "地址").Width(addrWidth).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(u, "链路").Grow(1).MinWidth(0).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						if !compactTable {
							ui.Text(u, "分组").Width(88).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
							ui.Text(u, "认证").Width(75).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						}
						ui.Text(u, "状态").Width(stateWidth).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					})
				}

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
					if compact {
						c.renderCompactHostRow(u, p, cn, idx, sel, isOnline, isDialing)
						continue
					}
					row := ui.ButtonBase(u.Key("conn-row-"+cn.ID)).
						Label("连接主机 "+c.displayConnectionName(cn)).Selected(sel).
						Height(44).Padding(0, 14).Gap(12).Radius(9).FillWidth().AlignItems(ui.Center).
						Transition(theme.TransListItem(visIdx))
					if sel {
						row.Background(p.RowSelect)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Row(u).Width(nameWidth).Gap(8).AlignItems(ui.Center).Children(func() {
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
							ui.Text(u, c.displayConnectionName(cn)).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})

						endpoint := c.maskEndpoint(cn.Username, cn.Host, cn.Port)
						ui.Text(u, endpoint).Width(addrWidth).MinWidth(0).Font(theme.ContextMono(u)).
							FontSize(11.5).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(endpoint)
						c.renderHostRoute(u, p, cn, isOnline)

						if !compactTable {
							grpTxt := cn.GroupName
							if len(cn.Tags) > 0 {
								grpTxt += " · #" + cn.Tags[0]
							}
							ui.Text(u, grpTxt).Width(88).MinWidth(0).FontSize(11.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
							authLabel := string(cn.AuthType)
							if cn.TOTPSecretID != "" {
								authLabel += " · TOTP"
							}
							ui.Text(u, authLabel).Width(75).MinWidth(0).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
						}

						ui.Row(u).Width(stateWidth).AlignItems(ui.Center).Children(func() {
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
								c.renderHostActions(u, cm, p, cn)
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

func (c *Controller) renderHostActions(u *ui.Context, cm ui.MenuParts, p theme.Palette, cn core.Connection) {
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
				pickBtn := applyPressMicro(ui.ButtonBase(u.Key(key+"-pick")).Height(24).Padding(0, 9).Radius(5).Border(1, p.BorderStrong).AlignItems(ui.Center))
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
				if c.VaultCfg.Mode == vault.ModeMasterPassword {
					renderVaultPasswordInput(u, p, "vault-unlock-pw", "主密码", &c.VaultPassInput)
				}
				if c.VaultErrorMsg != "" {
					ui.Text(u, c.VaultErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
				}
				ui.Row(u).Gap(8).Justify(ui.End).Children(func() {
					if assetAction(u, p, "vault-do-unlock", "解锁", true, false, c.VaultBusy).Clicked() {
						c.unlockVault()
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
					Border(1, p.BorderStrong).AlignItems(ui.Center).Disabled(c.VaultBusy))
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
					c.KeyModal = KeyModalState{Open: true, ModeIdx: 1, Name: "imported-key", GroupID: c.keyGroupForNewKey()}
				}

				genBtn := applyPressMicro(ui.ButtonBase(u.Key("key-gen-open")).Height(32).Padding(0, 14).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center))
				genBtn.Children(func() {
					ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
					ui.Text(u, "生成密钥").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
				})
				if genBtn.Clicked() {
					c.KeyModal = KeyModalState{Open: true, ModeIdx: 0, Name: "mewossh-ed25519", GroupID: c.keyGroupForNewKey()}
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
					c.renderKeyGroupBar(u, p)

					showKey := func(k core.SSHKeyRecord) bool {
						return c.KeyGroupView == allKeyGroups || c.KeyGroupView == k.GroupID
					}
					firstKey := -1
					for i, k := range c.SSHKeys {
						if showKey(k) {
							firstKey = i
							break
						}
					}
					if firstKey == -1 {
						ui.Row(u).Padding(20).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, "暂无已托管密钥").FontSize(12.5).TextColor(p.TextMuted)
						})
					} else {
						if c.SelectedKey < 0 || c.SelectedKey >= len(c.SSHKeys) || !showKey(c.SSHKeys[c.SelectedKey]) {
							c.SelectedKey = firstKey
						}
						ui.Row(u).Gap(20).FillWidth().AlignItems(ui.Stretch).Children(func() {
							ui.Column(u).Grow(1).Gap(4).Children(func() {
								for i, k := range c.SSHKeys {
									if !showKey(k) {
										continue
									}
									idx := i
									keyRec := k
									sel := c.SelectedKey == idx
									boundCnt := len(c.KeyRefCounts[keyRec.ID])
									row := ui.ButtonBase(u.Key("krow-"+keyRec.ID)).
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
												ui.Text(u, fmt.Sprintf("%s · %d", keyRec.Algorithm, keyRec.Bits)).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary)
												if boundCnt > 0 {
													ui.Text(u, fmt.Sprintf("%d 台绑定", boundCnt)).FontSize(10.5).TextColor(p.Live)
												}
											})
											ui.Text(u, keyRec.FingerprintSHA256).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).SingleLine()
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
									ui.Text(u, sk.Name).Font(theme.ContextMono(u)).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
									renderQuietKeyVal(u, p, "算法", fmt.Sprintf("%s (%d-bit)", sk.Algorithm, sk.Bits))
									ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Text(u, "分组").FontSize(12).TextColor(p.TextSecondary)
										ui.Text(u, c.keyGroupName(sk.GroupID)).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										if assetAction(u, p, "key-move-"+sk.ID, "移动", false, false, false).Clicked() {
											c.KeyGroupMove = keyGroupMove{Open: true, KeyID: sk.ID, GroupID: sk.GroupID}
										}
									})
									renderQuietKeyVal(u, p, "绑定主机", fmt.Sprintf("%d", len(boundHosts)))
									renderQuietKeyVal(u, p, "创建于", time.UnixMilli(sk.CreatedAt).Format("2006-01-02 15:04"))

									ui.Column(u).Gap(4).Children(func() {
										ui.Text(u, "公钥").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
										ui.Column(u).Padding(10, 12).Radius(8).Background(p.Island).Children(func() {
											ui.Text(u, sk.PublicKey).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary)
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
											} else if err := c.Store.DeleteSSHKey(context.Background(), sk.ID); err != nil {
												c.PushToast(ToastError, "移除密钥失败："+vault.SanitizeLogText(err.Error()))
											} else {
												c.ReloadAllFromDB(context.Background())
												c.SelectedKey = 0
												c.PushToast(ToastSuccess, "已移除密钥："+sk.Name)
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
								ui.Row(u.Key("kh-"+item.HostPort)).Height(42).Padding(0, 14).Radius(8).AlignItems(ui.Center).
									Transition(theme.TransListItem(idx)).Children(func() {
									ui.Text(u, vault.RedactDisplay(item.HostPort, c.PrivacyMask)).Width(220).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary).SingleLine()
									ui.Text(u, item.KeyType).Width(100).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary)
									ui.Text(u, item.FingerprintSHA256).Grow(1).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
									rmBtn := applyPressMicro(ui.ButtonBase(u.Key("kh-rm-"+item.HostPort)).Height(24).Padding(0, 8).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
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
							renderVaultPasswordInput(u, p, "set-master-pw", "设置主密码", &c.VaultNewPassInput)
							if assetAction(u, p, "apply-master-pw", "启用主密码", true, false, c.VaultBusy).Clicked() {
								c.switchVaultMode(vault.ModeMasterPassword)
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
									c.saveVaultIdleTimeout(secs[idx])
								})
							})
							if assetAction(u, p, "revert-device-kek", "恢复静默加密", true, false, c.VaultBusy).Clicked() {
								c.switchVaultMode(vault.ModeDeviceSilent)
							}
						}
						if c.VaultErrorMsg != "" {
							ui.Text(u, c.VaultErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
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
						c.TunnelModal = newTunnelDraft(core.PortForwardRule{})
						if len(c.Connections) == 1 {
							c.TunnelModal.ConnectionID = c.Connections[0].ID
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
							ui.Row(u.Key("prx-row-"+item.ID)).Height(46).Padding(0, 14).Radius(9).Background(p.SubSheet).
								FillWidth().AlignItems(ui.Center).Gap(10).Transition(theme.TransListItem(idx)).Children(func() {
								ui.Text(u, strings.ToUpper(item.Protocol)).Width(78).Font(theme.ContextMono(u)).FontSize(11.5).FontWeight(600).TextColor(p.Live)
								ui.Text(u, item.Name).Width(180).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
								addr := displayNetworkEndpoint(item.Host, item.Port, c.PrivacyMask)
								ui.Text(u, addr).Grow(1).MinWidth(0).Font(theme.ContextMono(u)).FontSize(12).
									TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(addr)
								edBtn := applyPressMicro(ui.ButtonBase(u.Key("prx-ed-"+item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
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
								rmBtn := applyPressMicro(ui.ButtonBase(u.Key("prx-rm-"+item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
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
					for _, rule := range c.ForwardRules {
						c.renderForwardRow(u, p, rule)
					}
				})
			})
		})
	})
}

func renderPrefSwitchCompact(u *ui.Context, p theme.Palette, key, title string, on bool, toggle func()) {
	row := ui.ButtonBase(u.Key(key)).Role(ui.RoleSwitch).Label(title).Checked(on).
		MinHeight(controlSize(u, 38)).Padding(0, 10).Gap(6).Radius(8).FillWidth().AlignItems(ui.Center).
		Transition(theme.TransMicro())
	hov := row.Hovered()
	prs := row.Pressed()
	if prs {
		row.Background(p.AccentSoft)
	} else if hov {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(u, title).FontSize(12.5).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
		renderToggleSwitch(u, p, on, hov, prs)
	})
	if row.Clicked() {
		toggle()
	}
}

// --- Live Session Island (Animated Stage Transitions + Connecting Progress + SFTP Refresh) ---

func (c *Controller) renderSessionIsland(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	compact := narrowWorkspace(u)
	ui.Column(u).Fill().Children(func() {
		if c.BroadcastMode && !inDetachedWin {
			cnt := c.broadcastCount()
			ui.Row(u.Key("bc-banner")).MinHeight(controlSize(u, 32)).FillWidth().Padding(0, 16).Gap(8).
				Background(p.VermilionSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Vermilion).
				AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
				ui.Icon(u, theme.IconBroadcast).FontSize(13.5).TextColor(p.Vermilion)
				ui.Text(u, fmt.Sprintf("群发模式 · 已选 %d 个会话", cnt)).
					FontSize(12).FontWeight(600).TextColor(p.Vermilion).Grow(1).SingleLine()
				disarm := applyPressMicro(ui.ButtonBase(u.Key("bc-disarm")).Height(controlSize(u, 22)).Padding(0, 9).Radius(5).Background(p.Vermilion).AlignItems(ui.Center))
				disarm.Children(func() { ui.Text(u, "退出群发").FontSize(11).FontWeight(600).TextColor(p.InvertFg) })
				if disarm.Clicked() {
					c.BroadcastMode = false
				}
			})
		}

		// OSC 52 Remote Clipboard Read Consent Banner
		if tab.ClipboardReq != nil {
			req := tab.ClipboardReq
			ui.Row(u.Key("osc52-"+tab.ID)).MinHeight(controlSize(u, 34)).FillWidth().Padding(0, 16).Gap(10).
				Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderStrong).AlignItems(ui.Center).
				Transition(theme.TransCollapseVertical()).
				Children(func() {
					ui.Icon(u, theme.IconShield).FontSize(13).TextColor(p.Vermilion)
					ui.Text(u, "远端程序请求读取剪贴板").FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
					denyB := applyPressMicro(ui.ButtonBase(u.Key("osc52-deny-"+tab.ID)).Height(controlSize(u, 23)).Padding(0, 9).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
					denyB.Children(func() { ui.Text(u, "拒绝").FontSize(11).TextColor(p.TextSecondary) })
					if denyB.Clicked() {
						tab.ClipboardReq = nil
						req.Deny()
					}
					allowB := applyPressMicro(ui.ButtonBase(u.Key("osc52-allow-"+tab.ID)).Height(controlSize(u, 23)).Padding(0, 10).Radius(5).Background(p.InvertBg).AlignItems(ui.Center))
					allowB.Children(func() { ui.Text(u, "允许").FontSize(11).FontWeight(600).TextColor(p.InvertFg) })
					if allowB.Clicked() {
						tab.ClipboardReq = nil
						req.Allow()
					}
				})
		}

		if compact {
			c.renderCompactSessionHeader(u, p, tab, inDetachedWin)
		} else {
			c.renderSessionHeader(u, p, tab, inDetachedWin)
		}

		if tab.State == SessionConnecting {
			ui.Column(u).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
				ui.Column(u).FillWidth().MaxWidth(360).Padding(24, 28).Gap(14).Radius(12).Background(p.SubSheet).
					AlignItems(ui.Center).Transition(theme.TransModalPanel()).Children(func() {
					ui.Row(u).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Spinner(u).FontSize(15).TextColor(p.Live)
						ui.Text(u, tab.StepText).Font(theme.ContextMono(u)).FontSize(12.5).TextColor(p.TextPrimary).
							Grow(1).MinWidth(0).ContentTransition(ui.ContentTransition{}).SingleLine().Ellipsis("…")
					})
					renderThinTrack(u, p.BorderSubtle, p.Live, max(tab.ConnectProgress, 0.2), 4)
					abortBtn := applyPressMicro(ui.ButtonBase(u.Key("abort-dial-"+tab.ID)).Height(controlSize(u, 30)).Padding(0, 14).Radius(7).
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
					ui.Text(u, tab.ErrorMsg).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary)
					ui.Row(u).Gap(10).Children(func() {
						retry := applyPressMicro(ui.ButtonBase(u.Key("retry-"+tab.ID)).Height(32).Padding(0, 14).Radius(7).
							Background(p.InvertBg).AlignItems(ui.Center))
						retry.Children(func() { ui.Text(u, "重新连接").FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
						if retry.Clicked() {
							c.ReconnectSessionInPlace(tab)
						}
						if tab.ConnCfg.ID != "" {
							editB := applyPressMicro(ui.ButtonBase(u.Key("edit-err-"+tab.ID)).Height(32).Padding(0, 14).Radius(7).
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

		if c.TermFindOpen && (c.StageMode == 0 || !compact && c.StageMode == 1) {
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
				if compact {
					c.renderSftpSheet(u, p, tab, false)
				} else if c.SftpRightSide && c.canDockFilesRight(u, tab) {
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

		if !compact || c.StageMode == 0 {
			c.renderCommandCapsule(u, p)
		}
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
			ui.Text(u, c.displayJumpRef(jp)).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextMuted)
			renderTopologyArrow(u, p.TextMuted, 18)
		}
		ui.Text(u, c.displaySessionName(tab)).Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
		ui.Text(u, "·").TextColor(p.TextMuted)
		ui.Text(u, tab.RemoteCWD).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary).SingleLine()

		ui.Spacer(u)

		if c.StageMode != 2 {
			fBtn := applyPressMicro(ui.ButtonBase(u.Key("sess-find-"+tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("查找 (Ctrl+F)"))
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

			spH := applyPressMicro(ui.ButtonBase(u.Key("sess-split-h-"+tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("水平分屏 (Ctrl+Shift+D)"))
			if spH.Hovered() {
				spH.Background(p.Hover)
			}
			spH.Children(func() { ui.Icon(u, theme.IconSplitRight).FontSize(12.5).TextColor(p.TextMuted) })
			if spH.Clicked() {
				c.SplitSessionPane(tab, SplitHorizontal)
			}

			spV := applyPressMicro(ui.ButtonBase(u.Key("sess-split-v-"+tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("垂直分屏 (Ctrl+Shift+E)"))
			if spV.Hovered() {
				spV.Background(p.Hover)
			}
			spV.Children(func() { ui.Icon(u, theme.IconDockBottom).FontSize(12.5).TextColor(p.TextMuted) })
			if spV.Clicked() {
				c.SplitSessionPane(tab, SplitVertical)
			}
		}

		if inDetachedWin {
			dockB := applyPressMicro(ui.ButtonBase(u.Key("sess-dock-back-"+tab.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
			dockB.Children(func() { ui.Text(u, "合并回主窗口").FontSize(11).TextColor(p.TextSecondary) })
			if dockB.Clicked() {
				c.DockBackSession(tab)
			}
		} else {
			popB := applyPressMicro(ui.ButtonBase(u.Key("sess-popout-"+tab.ID)).Height(26).Padding(0, 7).Radius(6).AlignItems(ui.Center).Tooltip("弹出独立窗口 (Ctrl+Shift+N)"))
			if popB.Hovered() {
				popB.Background(p.Hover)
			}
			popB.Children(func() { ui.Icon(u, theme.IconExternal).FontSize(12).TextColor(p.TextMuted) })
			if popB.Clicked() {
				c.PopOutSessionWindow(tab)
			}
		}

		c.renderSessionModes(u, p, tab)
	})
}

func (c *Controller) renderSessionModes(u *ui.Context, p theme.Palette, tab *SessionTab) {
	group := ui.Row(u).Padding(2).Gap(2).Radius(theme.RadiusGroup).Background(p.SubSheet).Border(1, p.BorderSubtle).Transition(theme.TransSurface())
	if narrowWorkspace(u) {
		group.FillWidth()
	}
	group.Children(func() {
		modes := []string{"终端", "文件", "编辑"}
		for i, m := range modes {
			idx := i
			act := c.StageMode == idx
			seg := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("smode-%s-%d", tab.ID, idx))).
				Label(m).Selected(act).MinWidth(controlSize(u, 0)).Height(controlSize(u, 25)).Padding(0, 11).Gap(5).Radius(6).AlignItems(ui.Center))
			if narrowWorkspace(u) {
				seg.Grow(1).Justify(ui.Center)
			}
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
				if idx == 2 && tab.Editor != nil && tab.Editor.EditBuf != nil && tab.Editor.EditBuf.Modified() {
					ui.Box(u).Size(5, 5).Radius(99).Background(p.Vermilion)
				}
			})
			if seg.Clicked() {
				c.StageMode = idx
			}
		}
	})
}

func (c *Controller) renderTermFindStrip(u *ui.Context, p theme.Palette, term interface {
	Search(string)
	SearchNext()
	EndSearch()
}) {
	ui.Row(u.Key("find-strip")).MinHeight(controlSize(u, 34)).FillWidth().Padding(0, 12).Gap(6).
		Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
		Transition(theme.TransCollapseVertical()).
		Children(func() {
			ui.Icon(u, theme.IconSearch).FontSize(12.5).TextColor(p.TextMuted)
			inp := ui.TextInputBase(u.Key("ws-tfind"), &c.TermFindQuery).
				Label("查找终端内容").Placeholder("查找终端内容").PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).AutoFocus().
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
				ui.Text(u, cntTxt).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).
					ContentTransition(ui.ContentTransition{Numeric: true})
			}
			nBtn := applyPressMicro(ui.ButtonBase(u.Key("tfind-n")).Height(controlSize(u, 23)).MinWidth(controlSize(u, 23)).Label("下一项匹配").Padding(0, 7).Radius(5))
			nBtn.Children(func() { ui.Text(u, "↓").FontSize(11).TextColor(p.TextSecondary) })
			if nBtn.Clicked() {
				term.SearchNext()
			}
			if closeButton(u, p, "tfind-close", "关闭终端查找", 24).Clicked() {
				term.EndSearch()
				c.TermFindOpen = false
			}
		})
}

func (c *Controller) renderSftpSheet(u *ui.Context, p theme.Palette, tab *SessionTab, rightSide bool) {
	compact := compactWorkspace(u) && !rightSide
	wrap := ui.Column(u).Fill().Background(p.SubSheet).Transition(theme.TransSurface())
	if rightSide {
		wrap.BorderWidth(0, 0, 0, 1).BorderColor(p.BorderSubtle)
	} else {
		wrap.BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle)
	}
	wrap.Children(func() {
		c.renderSFTPToolbar(u, p, tab, rightSide)

		c.renderSFTPPullHandle(u, p, tab)

		ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch).Padding(0, 8, 6, 8).Gap(10).Children(func() {
			if !tab.IsLocal && c.DualPaneSFTP && !rightSide && !compact {
				ui.Column(u).Grow(1).FillHeight().Children(func() {
					c.renderFileList(u, p, tab, "本机", tab.LocalFiles, false, false)
				})
				ui.Box(u).Width(1).FillHeight().Background(p.BorderSubtle)
			}
			caption := "远端"
			items, remote := tab.RemoteFiles, !tab.IsLocal
			if compact && !tab.IsLocal && tab.sftpLocalSide {
				items, remote = tab.LocalFiles, false
			}
			if !remote {
				caption = "本机"
			}
			ui.Column(u).Grow(1).FillHeight().Children(func() {
				c.renderFileList(u, p, tab, caption, items, remote, compact)
			})
		})
	})
}

func (c *Controller) renderFileList(u *ui.Context, p theme.Palette, tab *SessionTab, caption string, items []mewosftp.FileEntry, isRemote, compact bool) {
	const sizeWidth, permWidth, modWidth = 58, 68, 42
	localSide := !isRemote && !tab.IsLocal && !compact
	key := fmt.Sprintf("filepane-%s-%t-", tab.ID, isRemote)
	if localSide {
		dir := vault.RedactDisplay(tab.LocalCWD, c.PrivacyMask)
		ui.Row(u).FillWidth().Height(30).Padding(0, 5).Gap(4).AlignItems(ui.Center).Children(func() {
			if sftpToolButton(u, p, key+"up", "本机上级目录", theme.IconFolderUp, false, false, tab.LocalCWD == filepath.Dir(tab.LocalCWD)).Clicked() {
				c.readSFTPDirectory(tab, filepath.Dir(tab.LocalCWD), false, false)
			}
			ui.Text(u, dir).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
				Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir)
			if sftpToolButton(u, p, key+"mkdir", "本机新建文件夹", theme.IconFolderPlus, false, false, tab.localFilePane.loading).Clicked() {
				c.showSFTPPrompt(tab, "mkdir", false, "", "")
			}
		})
	}
	ui.Row(u).FillWidth().Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		if compact {
			caption = "名称"
		}
		ui.Text(u, caption).FontSize(11).FontWeight(600).TextColor(p.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		ui.Text(u, "大小").Width(sizeWidth).FontSize(10.5).TextColor(p.TextMuted)
		if !compact {
			ui.Text(u, "权限").Width(permWidth).FontSize(10.5).TextColor(p.TextMuted)
		}
		ui.Text(u, "时间").Width(modWidth).FontSize(10.5).TextColor(p.TextMuted)
		if compact {
			ui.Box(u).Width(42)
		}
	})

	pane := tab.filePane(isRemote)
	flt := strings.ToLower(strings.TrimSpace(tab.SFTPFilter))
	visible := pane.visibleFiles(items, flt, tab.ShowHiddenFiles)
	if len(visible) == 0 || len(visible) == 1 && items[visible[0]].IsParent {
		pane.list.Key = nil // Release previous directory rows held by the virtual list.
		msg := "此文件夹为空"
		canRetry := false
		switch {
		case isRemote && tab.SFTPSvc == nil:
			msg = "SFTP 通道未就绪"
		case pane.loading:
			msg = "正在读取目录…"
		case pane.readError != "" || isRemote && tab.SFTPError != "" && len(items) == 0:
			msg, canRetry = "读取目录失败", true
		case flt != "" || len(items) > 1:
			msg = "没有匹配的文件"
		}
		ui.Column(u).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(8).Gap(7).Children(func() {
			ui.Text(u, msg).FontSize(12).TextColor(p.TextSecondary).Tooltip(pane.readError)
			if canRetry && sftpToolButton(u, p, key+"retry", "重试", theme.IconRefresh, true, false, false).Clicked() {
				target := pane.targetDir
				if target == "" {
					target = tab.fileDirectory(isRemote)
				}
				c.readSFTPDirectory(tab, target, isRemote, false)
			}
		})
		return
	}

	pane.list.Key = func(i int) any { return items[visible[i]].FullPath }
	ui.List(u.Key(key+"list"), &pane.list, len(visible), func(i int) {
		idx := visible[i]
		it := items[idx]
		rowHeight := float32(29)
		if compact {
			rowHeight = 44
		}
		menus := tab.LocalMenus
		if isRemote {
			menus = tab.RemoteMenus
		}
		menuAvailable := !it.IsParent && idx < len(menus)
		row := ui.ButtonBase(u.Key(it.FullPath)).Height(rowHeight).Padding(0, 8).Gap(6).Radius(6).
			FillWidth().AlignItems(ui.Center).Selected(pane.selectedPath == it.FullPath)
		switch {
		case row.Pressed():
			row.Background(p.TrayActive)
		case pane.selectedPath == it.FullPath:
			row.Background(p.AccentSoft)
		case row.Hovered() || row.Focused():
			row.Background(p.Hover)
		}
		row.Children(func() {
			ic, icCol := theme.IconFile, p.TextSecondary
			switch {
			case it.IsParent:
				ic = theme.IconFolderUp
			case it.IsDir:
				ic, icCol = theme.IconFolder, p.Accent
			case it.IsCode:
				ic, icCol = theme.IconFileCode, p.TextPrimary
			case it.IsExec:
				ic = theme.IconZap
			}
			ui.Icon(u, ic).Size(16, 16).FontSize(16).TextColor(icCol)
			ui.Text(u, it.Name).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary).
				Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(it.Name)
			ui.Text(u, it.SizeText).Width(sizeWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			if !compact {
				ui.Text(u, it.PermText).Width(permWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			}
			ui.Text(u, it.ModText).Width(modWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			if compact {
				if menuAvailable {
					if sizedSFTPButton(u, p, it.FullPath+"-actions", "文件操作："+it.Name, theme.IconChevronR, 42, false, menus[idx], false).Clicked() {
						pane.selectedPath, menus[idx] = it.FullPath, true
					}
				} else {
					ui.Box(u).Width(42)
				}
			}
		})

		if isRemote && !it.IsParent && idx < len(tab.RemoteMenus) {
			cm := ui.ContextMenuBase(u, row, &tab.RemoteMenus[idx])
			cm.Popup(func(panel ui.Element) {
				panel.Width(196).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
				panel.Children(func() {
					if it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFolder, "打开文件夹", "", false, func() {
							c.openSFTPEntry(tab, it, true)
						})
						renderContextMenuItem(u, cm, p, theme.IconTerminal, "终端进入目录", "", false, func() {
							c.NavigateRemoteDir(tab, it.FullPath)
							if term := tab.PrimaryTerminal(); term != nil {
								dir := it.FullPath
								if strings.HasPrefix(dir, "-") {
									dir = "./" + dir
								}
								term.Send([]byte("cd " + mewosftp.ShellQuotePOSIX(dir) + "\r"))
							}
						})
						renderContextMenuItem(u, cm, p, theme.IconDownload, "下载文件夹...", "", false, func() {
							if !mewosftp.LocalEntryName(it.Name) {
								c.PushToast(ToastError, "此名称不适用于本机，请先在远端重命名")
								return
							}
							win := c.sftpWindow(tab)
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
							if !mewosftp.LocalEntryName(it.Name) {
								c.PushToast(ToastError, "此名称不适用于本机，请先在远端重命名")
								return
							}
							win := c.sftpWindow(tab)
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
						c.showSFTPPrompt(tab, "rename", true, it.FullPath, it.Name)
					})
					renderContextMenuItem(u, cm, p, theme.IconShield, fmt.Sprintf("权限 (%04o)...", it.Octal), "", false, func() {
						c.OpenChmodForEntry(tab, idx, it)
					})
					renderContextMenuItem(u, cm, p, theme.IconCopy, "复制路径", "", false, func() {
						mygo.Clipboard.WriteText(it.FullPath)
						c.PushToast(ToastSuccess, "已复制路径")
					})
					renderContextMenuItem(u, cm, p, theme.IconTrash, "删除…", "", true, func() {
						c.showSFTPPrompt(tab, "delete", true, it.FullPath, it.Name)
					})
				})
			})
		} else if !isRemote && menuAvailable {
			cm := ui.ContextMenuBase(u, row, &tab.LocalMenus[idx])
			cm.Popup(func(panel ui.Element) {
				panel.Width(188).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
				panel.Children(func() {
					upLb := "上传至远端"
					if it.IsDir {
						upLb = "上传文件夹至远端"
					}
					if !tab.IsLocal {
						renderContextMenuItem(u, cm, p, theme.IconUpload, upLb, "", false, func() {
							dir := tab.RemoteCWD
							if it.IsDir {
								c.StartUploadTreeToTab(tab, it.FullPath, path.Join(dir, it.Name), nil)
							} else {
								go c.StartUploadFileToTab(tab, it.FullPath, dir, false, nil)
							}
						})
					}
					if it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFolder, "打开文件夹", "", false, func() {
							c.openSFTPEntry(tab, it, false)
						})
					}
					if !it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFileCode, "编辑本机文件", "", false, func() {
							c.OpenFileInEditor(tab, it, false)
						})
					}
				})
			})
		}

		if row.DoubleClicked() || row.Focused() && row.Shortcut(0, ui.KeyEnter) {
			pane.selectedPath = it.FullPath
			c.openSFTPEntry(tab, it, isRemote)
		} else if row.Clicked() {
			pane.selectedPath = it.FullPath
		}
	}).Grow(1).FillWidth()
}

func (c *Controller) renderEditorPane(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ed := tab.Editor
	if ed == nil {
		ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(u, "未打开文件").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			if sizedSFTPButton(u, p, "ed-empty-back", "浏览文件", theme.IconFolder, 42, true, false, false).Clicked() {
				c.StageMode = 1
			}
		})
		return
	}

	compact := compactWorkspace(u)
	size := float32(28)
	if compact {
		size = 42
	}
	dirty := ed.EditBuf.Modified()
	header := func() {
		ui.Icon(u, theme.IconFileCode).Size(16, 16).FontSize(16).TextColor(p.Accent)
		ui.Text(u, ed.DisplayName).Font(theme.ContextMono(u)).FontSize(13).FontWeight(600).
			TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(ed.DisplayName)
		if dirty {
			ui.Text(u, "未保存").FontSize(11).TextColor(p.TextSecondary)
		}
		ui.Text(u, ed.Encoding+" · "+ed.PermText).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).SingleLine()
	}
	actions := func() {
		if sizedSFTPButton(u, p, "ed-file-back", "文件", theme.IconFolder, size, true, false, false).Clicked() {
			c.StageMode = 1
		}
		diffLabel := "对比差异"
		if ed.ShowDiff {
			diffLabel = "编辑视图"
		}
		if sizedSFTPButton(u, p, "ed-diff-toggle", diffLabel, theme.IconFileCode, size, true, ed.ShowDiff, ed.Saving).Clicked() {
			ed.ShowDiff = !ed.ShowDiff
		}
		if dirty && sizedSFTPButton(u, p, "ed-discard", "放弃更改", theme.IconTrash, size, !compact, ed.DiscardOpen, ed.Saving).Clicked() {
			ed.DiscardOpen = !ed.DiscardOpen
		}
		saveLabel := "保存"
		if ed.Saving {
			saveLabel = "保存中…"
		} else if ed.HasConflict {
			saveLabel = "确认覆盖"
		}
		disabled := ed.Saving || !dirty
		btn := applyPressMicro(ui.ButtonBase(u.Key("ed-save")).Height(size).MinWidth(size).Padding(0, 12).Gap(5).
			Radius(theme.RadiusGroup).AlignItems(ui.Center).Justify(ui.Center).Disabled(disabled).Label(saveLabel).Tooltip(saveLabel))
		bg, ink := p.InvertBg, p.InvertFg
		if disabled {
			bg, ink = p.Dock, p.TextMuted
		} else if btn.Pressed() || btn.Hovered() || btn.Focused() {
			bg, ink = p.Accent, p.Chassis
		}
		btn.Background(bg).Children(func() {
			if ed.Saving {
				ui.Spinner(u).Size(14, 14).FontSize(12).TextColor(p.Accent)
			}
			ui.Text(u, saveLabel).FontSize(12).FontWeight(600).TextColor(ink).SingleLine()
		})
		if btn.Clicked() {
			c.SaveActiveEditor(tab, ed.HasConflict && ed.ShowDiff)
		}
	}

	ui.Column(u).Fill().Background(p.Island).Transition(theme.TransSurface()).Children(func() {
		bar := ui.Column(u).FillWidth().Padding(5, 10).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle)
		bar.Children(func() {
			if compact {
				ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(header)
				ui.Row(u).FillWidth().Gap(3).AlignItems(ui.Center).Children(actions)
			} else {
				ui.Row(u).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					header()
					ui.Spacer(u)
					actions()
				})
			}
			if ed.DiscardOpen {
				ui.Row(u).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(u, "放弃当前文件的更改？").FontSize(11.5).TextColor(p.Vermilion).Grow(1).MinWidth(0)
					if sizedSFTPButton(u, p, "ed-discard-cancel", "取消", theme.IconClose, size, true, false, false).Clicked() {
						ed.DiscardOpen = false
					}
					if sizedSFTPButton(u, p, "ed-discard-confirm", "放弃", theme.IconTrash, size, true, false, ed.Saving).Clicked() {
						c.discardActiveEditor(ed)
					}
				})
			}
			if ed.StatusMsg != "" {
				ink := p.Live
				if ed.SaveError {
					ink = p.Vermilion
				}
				ui.Text(u, ed.StatusMsg).FillWidth().FontSize(11.5).TextColor(ink)
			}
		})
		if ed.ShowDiff {
			ed.DiffState.Layout = editor.DiffSplit
			if compact {
				ed.DiffState.Layout = editor.DiffUnified
			}
			editor.DiffView(u, ed.DiffState).Grow(1).FillWidth()
		} else {
			editor.View(u, ed.EdState).Grow(1).FillWidth()
		}
	})
}

func (c *Controller) renderCommandCapsule(u *ui.Context, p theme.Palette) {
	compact := compactWorkspace(u)
	trimmed := strings.TrimSpace(c.CommandInput)
	hasCmd := trimmed != ""
	cnt := c.broadcastCount()

	row := ui.Row(u).Height(50).FillWidth().Padding(4, 18, 10, 18).Background(p.Island).AlignItems(ui.Center).Transition(theme.TransSurface())
	if compact {
		row.Height(62).Padding(4, 8, 6, 8)
	}
	row.Children(func() {
		capBorder := p.BorderStrong
		if c.BroadcastMode {
			capBorder = p.Vermilion
		}
		capsule := ui.Row(u).Grow(1).Height(36).Padding(0, 12).Gap(10).Radius(theme.RadiusGroup).
			Background(p.Dock).Border(1, capBorder).AlignItems(ui.Center).Transition(theme.TransMicro())
		if compact {
			capsule.Height(52).Padding(0, 4, 0, 10).Gap(4)
		}
		capsule.Children(func() {
			sigilCol := p.TextMuted
			if c.BroadcastMode {
				sigilCol = p.Vermilion
			}
			ui.Text(u, "❯").Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(sigilCol)

			ph := "发送命令 (↑/↓ 历史)..."
			if c.BroadcastMode {
				ph = fmt.Sprintf("群发命令至 %d 个会话...", cnt)
			}
			ui.TextInputBase(u.Key("ws-cmd-in"), &c.CommandInput).
				Label("命令").Placeholder(ph).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).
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

			if !compact {
				for i, sn := range []string{"ls -la", "df -h", "pwd"} {
					cmd := sn
					chip := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("ws-snip-%d", i))).Height(22).Padding(0, 8).Radius(5).
						Background(p.SubSheet).AlignItems(ui.Center))
					if chip.Hovered() {
						chip.Background(p.RowSelect)
					}
					chip.Children(func() { ui.Text(u, cmd).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary) })
					if chip.Clicked() {
						c.SendCommandToSession(cmd)
					}
				}
				ui.Box(u).Size(1, 14).Background(p.BorderSubtle)
			}

			bcBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-bc-btn")).Label("命令群发").Selected(c.BroadcastMode).
				Height(controlSize(u, 24)).Padding(0, 9).Gap(5).Radius(6).AlignItems(ui.Center).Shrink(0))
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

			if hasCmd || compact {
				subBtn := applyPressMicro(ui.ButtonBase(u.Key("ws-cmd-send")).Disabled(!hasCmd).Shrink(0).
					MinWidth(controlSize(u, 0)).Height(controlSize(u, 24)).Padding(0, 10).Radius(6).AlignItems(ui.Center))
				fg := p.InvertFg
				lb := "发送"
				if c.BroadcastMode {
					subBtn.Background(p.Vermilion)
					fg = p.InvertFg
					lb = "广播"
				} else {
					subBtn.Background(p.InvertBg)
				}
				if !hasCmd {
					subBtn.Background(p.SubSheet)
					fg = p.TextMuted
				}
				subBtn.Label(lb).Children(func() { ui.Text(u, lb).FontSize(11.5).FontWeight(600).TextColor(fg) })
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
		width, height := u.Size()
		panel.AttachTo(anchor, ui.AnchorBottomRight, ui.AnchorTopRight).MarginTop(6).
			Width(min(396, width-16)).Padding(12).Gap(8).Radius(12).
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
			hasFinished := false
			for _, xf := range snapshot {
				hasFinished = hasFinished || xf.Status == core.TransferDone || xf.Status == core.TransferCanceled
			}
			ui.Row(u).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, "传输队列").FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if hasFinished {
					clrBtn := applyPressMicro(ui.ButtonBase(u.Key("xf-clear")).Height(controlSize(u, 22)).Padding(0, 7).Radius(5))
					clrBtn.Children(func() { ui.Text(u, "清理已结束").FontSize(11).TextColor(p.TextMuted) })
					if clrBtn.Clicked() {
						c.TransfersMu.Lock()
						var active []core.TransferItem
						for _, it := range c.Transfers {
							if it.Status == core.TransferDone || it.Status == core.TransferCanceled {
								delete(c.transferCtrl, it.ID)
							} else {
								active = append(active, it)
							}
						}
						c.Transfers = active
						c.TransfersMu.Unlock()
					}
				}
				xBtn := closeButton(u, p, "xf-close", "关闭传输队列", 28)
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

			rowEstimate := float32(72)
			if compactWorkspace(u) {
				rowEstimate = 88
			}
			ui.List(u.Key("xf-list"), nil, len(snapshot)).
				ItemKey(func(i int) any { return snapshot[i].ID }).
				FillWidth().Height(min(rowEstimate*float32(len(snapshot)), max(96, min(350, height-160)))).
				Rows(func(row ui.ListRow) {
					i, xf := row.Index, snapshot[row.Index]
					var pct float32
					if xf.TotalBytes > 0 {
						pct = min(1, float32(xf.DoneBytes)/float32(xf.TotalBytes))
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
					ui.Column(u.Key("xf-"+xf.ID)).Padding(10, 11).Gap(6).Radius(8).Background(p.SubSheet).
						Transition(theme.TransListItem(i)).Children(func() {
						ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(u, vault.RedactDisplay(title, c.PrivacyMask)).Font(theme.ContextMono(u)).FontSize(11.5).FontWeight(500).
								TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(vault.RedactDisplay(title, c.PrivacyMask))
							ui.Text(u, "→ "+vault.RedactDisplay(xf.HostName, c.PrivacyMask)).Font(theme.ContextMono(u)).
								FontSize(10.5).TextColor(p.TextMuted).MaxWidth(86).SingleLine().Ellipsis("…")
							ui.Text(u, fmt.Sprintf("%.0f%%", pct*100)).Font(theme.ContextMono(u)).FontSize(11).FontWeight(600).TextColor(p.TextPrimary)

							if xf.Status == core.TransferRunning {
								pBtn := sizedSFTPButton(u, p, "xf-pause-"+xf.ID, "暂停传输", theme.IconPause, controlSize(u, 24), false, false, false)
								if pBtn.Clicked() {
									c.PauseTransfer(xf.ID)
								}
							} else if xf.Status == core.TransferPaused || xf.Status == core.TransferFailed {
								retryLabel := "继续传输"
								if xf.Status == core.TransferFailed {
									retryLabel = "重试传输"
								}
								rBtn := sizedSFTPButton(u, p, "xf-resume-"+xf.ID, retryLabel, theme.IconPlay, controlSize(u, 24), false, false, false)
								if rBtn.Clicked() {
									c.ResumeOrRetryTransfer(xf.ID)
								}
							}
							if xf.Status == core.TransferRunning || xf.Status == core.TransferPaused {
								cBtn := closeButton(u, p, "xf-cancel-"+xf.ID, "取消传输", 22)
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
							meta = vault.RedactDisplay(xf.ErrorMsg, c.PrivacyMask)
						}
						ui.Text(u, meta).FontSize(10.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…").Tooltip(meta)
					})
				})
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
