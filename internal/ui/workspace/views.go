package workspace

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mewossh/assets"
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
	if !c.backdropPreviewActive() {
		c.BackdropPreview = false
	}
	base := theme.ApplyPaletteWithFontFamily(u, c.workspacePalette(c.isDark()), c.uiFontFamily())
	if c.Prefs.UIZoom >= 0.8 && c.Prefs.UIZoom <= 1.5 {
		u.SetZoom(c.Prefs.UIZoom)
	}
	tab := c.FocusedSession()
	dual := c.dualSessionVisible(u)
	backdropTab := tab
	if dual {
		backdropTab = c.LeftSplitSession()
	}
	backdrop := c.applyWindowBackdrop(u, backdropTab, false)
	p := base.WithSurfaceOpacity(backdrop.cfg.ChassisOpacity, backdrop.cfg.IslandOpacity, backdrop.active())
	focused := c.FocusMode && tab != nil && tabUsesMainWindow(tab)
	compact := narrowWorkspace(u)
	showWing, showRail := c.workspaceSidebars(compact, focused)
	root := ui.Column(u.Key("workspace-root")).Fill().Background(backdrop.rootColor(base, p)).Transition(theme.TransSurface())
	navOpen := ui.Local(root, "compact-navigation", func() bool { return false })
	if !compact || focused {
		*navOpen = false
	}
	if focused {
		c.ShowTransfers = false
	}
	if compactWorkspace(u) {
		c.HelpPopoverHosts = false
	}
	if !tabUsesMainWindow(tab) || !c.showsSessionCommandCapsule(u, tab, false) || c.StageMode == 2 && !dual {
		c.favoritesOpen = false
	}
	windowOverlayBlocks := func() bool {
		return c.hasBlockingOverlay(nil) || compact && *navOpen
	}
	if showWing || c.ServerInfoModalOpen || compact && *navOpen {
		c.visibleMetrics.Store(c.FocusedSession())
	} else {
		c.visibleMetrics.Store(nil)
	}

	// Global Keyboard Shortcuts
	c.bind(u, "Ctrl+Shift+W", func() { c.openLibrary(nil) })
	c.bind(u, "Ctrl+K", func() {
		c.CmdPaletteOpen = !c.CmdPaletteOpen
		c.CmdPaletteCursor = 0
	})
	c.bind(u, "Ctrl+J", func() {
		if !u.ShortcutRepeated() {
			c.toggleSnippetsModal(nil)
		}
	})
	c.bind(u, "Ctrl+B", func() {
		if focused {
			return
		} else if compact {
			*navOpen = !*navOpen
		} else {
			c.ShowWing = !c.ShowWing
		}
	})
	c.bind(u, "Ctrl+T", func() {
		c.OpenLocalShellTab()
	})
	c.bind(u, "Ctrl+N", func() {
		c.OpenNewHostModal()
	})
	c.bind(u, "Ctrl+,", c.OpenSettings)
	c.bind(u, "Ctrl+Shift+F", func() {
		if tab := c.FocusedSession(); tabUsesMainWindow(tab) {
			c.openRemoteSearch(tab)
		}
	})
	c.bind(u, "Ctrl+F", func() {
		if target := c.FocusedSession(); target != nil && (dual || c.StageMode == 0 || !compact && c.StageMode == 1) {
			c.toggleTerminalFind(target)
		}
	})
	c.bind(u, "Ctrl+S", func() {
		if tab := c.FocusedSession(); !dual && tab != nil && c.StageMode == 2 && tab.Editor != nil {
			c.SaveActiveEditor(tab, false)
		}
	})
	c.bind(u, "Ctrl+Shift+D", func() {
		if tab := c.ActiveSession(); tab != nil {
			c.SplitSessionPane(tab, SplitHorizontal)
		}
	})
	c.bind(u, "Ctrl+Shift+E", func() {
		if tab := c.ActiveSession(); tab != nil {
			c.SplitSessionPane(tab, SplitVertical)
		}
	})
	c.bind(u, "Ctrl+Shift+L", func() {
		if !c.SettingsOpen && !u.ShortcutRepeated() && (!compact || c.SplitSessionMode) {
			c.ToggleDualSessionSplit()
		}
	})
	c.bind(u, "Ctrl+Shift+Enter", func() {
		if tab := c.ActiveSession(); tab != nil {
			c.TogglePaneZoom(tab)
		}
	})
	c.bind(u, "Ctrl+Shift+N", func() {
		if tab := c.ActiveSession(); tab != nil {
			c.PopOutSessionWindow(tab)
		}
	})
	if tab != nil && tabUsesMainWindow(tab) {
		c.bind(u, "Ctrl+Shift+Z", func() {
			if !u.ShortcutRepeated() {
				c.toggleFocusMode()
			}
		})
	}
	if focused {
		u.OnShortcut(0, ui.KeyEscape, func() { c.FocusMode = false })
	}

	// Seamless L-Shaped Matte Chassis + 14px Floating Main Stage Island (Smooth Theme Transition)
	root.Children(func() {
		backdrop.renderWallpaper(u, p)
		covered := c.Splash.Render(u, base)
		allowDrag := !c.Splash.Active && !covered && !windowOverlayBlocks()
		if focused {
			bar := u.TitleBar()
			titlebar := ui.Row(u.Key("focus-titlebar")).FillWidth().Height(workspaceTopBarHeight(bar, 18)).Shrink(0)
			if allowDrag {
				titlebar.DragWindow()
			}
		} else if compact {
			c.renderCompactTopBar(u, p, navOpen, allowDrag)
		} else {
			c.renderSeamlessTopBar(u, p, allowDrag)
		}

		body := ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch)
		body.Children(func() {
			if showRail {
				c.renderPinnedNavRail(u, p)
			}
			if showWing {
				c.renderRecessedTray(u, p)
			}

			leftPad := float32(0)
			if !showWing && !showRail {
				leftPad = workspaceIslandInset
			}
			ui.Column(u).Grow(1).FillHeight().Padding(0, workspaceIslandInset, workspaceIslandInset, leftPad).Transition(theme.TransMicro()).Children(func() {
				dual, stageTab := c.dualSessionVisible(u), c.FocusedSession()
				hasTerminal := dual || tabUsesMainWindow(stageTab) && c.sessionStageShowsTerminal(stageTab, compact)
				island := backdrop.island(u, p, hasTerminal).Transition(theme.TransSurface())
				if c.BroadcastMode && c.ActiveTabIdx > 0 {
					island.Border(1.5, p.Vermilion)
				}
				if p.Dark {
					island.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28))
				} else {
					island.Shadow(0, 6, 20, 0, ui.RGBA(24, 24, 27, 0.055))
				}

				island.Children(func() {
					switch {
					case dual:
						ui.Column(u.Key("stage-dual-session")).Fill().MinWidth(0).Children(func() {
							c.renderDualSessionSplit(u, p, c.LeftSplitSession(), backdrop)
						})
					case stageTab != nil:
						ui.Column(u.Key("stage-sess-" + stageTab.ID)).Fill().MinWidth(0).
							Transition(theme.TransPage(c.TabSlideDir)).Children(func() {
							if !tabUsesMainWindow(stageTab) {
								c.renderDetachedPlaceholderIsland(u, p, stageTab)
							} else {
								c.renderSessionIsland(u, p, stageTab, backdrop, false, true)
							}
						})
					default:
						ui.Column(u.Key("stage-hub")).Fill().MinWidth(0).
							Transition(theme.TransPage(c.TabSlideDir)).Children(func() {
							c.renderHubIsland(u, p, backdrop, windowOverlayBlocks())
						})
					}
				})
			})
		})

		toastBottom := float32(20)
		if tab := c.FocusedSession(); tabUsesMainWindow(tab) && c.showsSessionCommandCapsule(u, tab, false) {
			toastBottom = c.commandToastInset(u, false)
		}
		if c.backdropPreviewActive() {
			toastBottom = max(toastBottom, c.backdropPreviewBottom(u)+2*backdropPreviewPad+controlSize(u, 34)+8)
		}
		renderToastOverlayAt(u, base, c.Toasts, toastBottom, c.DismissToast)
		if compact && *navOpen {
			c.renderCompactNavigation(u, base, navOpen)
		}
		c.renderAllModals(u, base)
		c.ThemeWipe.Render(u, base)
	})
}

func (c *Controller) renderDetachedPlaceholderIsland(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
		ui.Column(u).MaxWidth(400).Padding(22, 26).Gap(14).Radius(12).Background(p.SubSheet).Transition(theme.TransModalPanel()).Children(func() {
			ui.Text(u, c.displaySessionName(tab)+trUI(" · 独立窗口运行中")).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			ui.Row(u).Gap(10).Children(func() {
				focBtn := applyPressMicro(u, ui.ButtonBase(u.Key("det-focus-"+tab.ID)).Height(32).Padding(0, 14).Radius(7).Border(1, p.BorderStrong).AlignItems(ui.Center))
				focBtn.Children(func() { ui.Text(u, trUI("定位窗口")).FontSize(12).TextColor(p.TextPrimary) })
				if focBtn.Clicked() && tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
					c.PopOutSessionWindow(tab)
				}

				dockBtn := applyPressMicro(u, ui.ButtonBase(u.Key("det-dock-"+tab.ID)).Height(32).Padding(0, 15).Radius(7).Background(p.InvertBg).AlignItems(ui.Center))
				dockBtn.Children(func() { ui.Text(u, trUI("合并回主窗口")).FontSize(12).FontWeight(600).TextColor(p.InvertFg) })
				if dockBtn.Clicked() {
					c.DockBackSession(tab)
				}
			})
		})
	})
}

func (c *Controller) renderSeamlessTopBar(u *ui.Context, p theme.Palette, allowDrag bool) ui.Element {
	bar := u.TitleBar()
	h := workspaceTopBarHeight(bar, 42)

	leftPad := bar.Left + 14
	topbar := ui.Row(u.Key("workspace-topbar")).Height(h).FillWidth().Shrink(0).
		Padding(0, bar.Right+12, 0, leftPad).
		AlignItems(ui.Center)
	if allowDrag {
		topbar.DragWindow()
	}
	return topbar.Children(func() {
		leftW := float32(210)
		if !c.ShowWing {
			leftW = 128
		} else if leftCaptionBand(bar) {
			// On macOS, native traffic lights occupy the leading inset of the
			// title bar; tuck the sidebar toggle and brand into the remaining
			// sidebar header width so the tab strip stays aligned with the stage.
			leftW = max(132, 224-leftPad)
		}
		ui.Row(u).Width(leftW).FillHeight().Shrink(0).Gap(8).AlignItems(ui.Center).Transition(theme.TransMicro()).Children(func() {
			sideBtn := applyPressMicro(u, ui.ButtonBase(u.Key("toggle-wing")).
				Padding(6).Radius(7).Label(trUI("切换侧边栏")).Tooltip(c.shortcutHint(trUI("切换侧边栏 (Ctrl+B)"), "Ctrl+B")))
			if sideBtn.Hovered() {
				sideBtn.Background(p.Hover)
			}
			sideBtn.Children(func() {
				ui.Icon(u, theme.IconSidebar).FontSize(14.5).TextColor(p.TextSecondary)
			})
			if sideBtn.Clicked() {
				c.ShowWing = !c.ShowWing
			}

			brand := ui.Row(u.Key("workspace-topbar-brand")).FillHeight().Gap(5).AlignItems(ui.Center)
			if allowDrag {
				brand.DragWindow()
			}
			brand.Children(func() {
				ui.Image(u, assets.AppLogo()).Size(27, 27).Fit(ui.Contain).Shrink(0).Role(ui.RoleNone)
				ui.Text(u, "MewoSSH").FontSize(13).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary).SingleLine()
			})
		})

		// Fixed Hub Entry + Dynamic Live Session Tabs
		ui.ScrollHorizontal(u.Key("workspace-tab-strip")).Height(34).Shrink(1).MinWidth(0).Scrollbars(false).Children(func() {
			ui.Row(u).Height(34).Gap(3).AlignItems(ui.Center).Children(func() {
				hubActive := c.ActiveTabIdx == 0
				hubTab := applyPressMicro(u, ui.ButtonBase(u.Key("ctab-hub")).Height(29).Padding(0, 10).Gap(6).Radius(7).AlignItems(ui.Center))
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
					t := ui.Text(u, trUI("工作台")).FontSize(12).TextColor(col).SingleLine()
					if hubActive {
						t.FontWeight(500)
					}
				})
				if hubTab.Clicked() {
					c.SwitchActiveTab(0)
				}

				var closing *SessionTab
				for i, sess := range c.Sessions {
					tIdx := i + 1
					s := sess
					active := c.FocusedSession() == s
					name := c.displaySessionTabLabel(s)
					tab := ui.Row(u.Key("sess-tab-"+s.ID)).Height(29).Padding(0, 6, 0, 10).Gap(6).Radius(7).
						AlignItems(ui.Center).Transition(theme.TransListItem(i))
					if active {
						tab.Background(p.TrayActive)
					} else if tab.Hovered() {
						tab.Background(p.Hover)
					}
					tab.Children(func() {
						clickArea := applyPressMicro(u, ui.ButtonBase(u.Key("sess-sel-" + s.ID)).
							Height(27).Gap(6).AlignItems(ui.Center).Label(name).AccessSelected(active))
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
							txt := ui.Text(u, name).FontSize(12).TextColor(col).SingleLine()
							if active {
								txt.FontWeight(500)
							}
							if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
								ui.Text(u, trUI("独立")).FontSize(9.5).TextColor(p.Live).SingleLine()
							} else if active && s.RTTText != "" {
								ui.Text(u, s.RTTText).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							}
						})
						if clickArea.Clicked() {
							c.SelectSessionTab(tIdx)
						}

						if active || tab.Hovered() {
							xBtn := closeButton(u, p, "sess-close-"+s.ID, trUI("关闭会话"), 21)
							if xBtn.Clicked() {
								closing = s
							}
						}
					})

					cm := ui.ContextMenuBase(u, tab, &s.TabMenuOpen)
					cm.Popup(func(panel ui.Element) {
						panel.Width(204).Padding(5).Radius(10).Background(c.workspacePalette(p.Dark).Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
						panel.Children(func() {
							c.renderSessionMenuActions(u, cm, p, s)
							if s.DetachedWin != nil && !s.DetachedWin.IsDestroyed() {
								renderContextMenuItem(u, cm, p, theme.IconSidebar, trUI("合并回主窗口"), "", false, func() {
									c.DockBackSession(s)
								})
							} else {
								renderContextMenuItem(u, cm, p, theme.IconExternal, trUI("移到独立窗口"), c.shortcut("Ctrl+Shift+N"), false, func() {
									c.PopOutSessionWindow(s)
								})
							}
							renderContextMenuItem(u, cm, p, theme.IconSplitRight, trUI("水平分屏"), c.shortcut("Ctrl+Shift+D"), false, func() {
								c.SelectSessionTab(tIdx)
								c.SplitSessionPane(s, SplitHorizontal)
							})
							renderContextMenuItem(u, cm, p, theme.IconDockBottom, trUI("垂直分屏"), c.shortcut("Ctrl+Shift+E"), false, func() {
								c.SelectSessionTab(tIdx)
								c.SplitSessionPane(s, SplitVertical)
							})
							renderContextMenuItem(u, cm, p, theme.IconTrash, trUI("关闭会话"), "", true, func() {
								closing = s
							})
						})
					})
				}
				if closing != nil {
					c.RequestCloseTab(c.sessionTabIndex(closing))
				}

				if sizedSFTPButton(u, p, "open-library", trUI("工作区"), theme.IconArchive, 27, false, c.libraryDialog.open, false).Clicked() {
					c.openLibrary(nil)
				}
				locBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-local-shell")).Height(27).Padding(0, 8).Gap(5).Radius(7).
					AlignItems(ui.Center).Label(trUI("新建本机终端")).Tooltip(c.shortcutHint(trUI("新建本机终端 (Ctrl+T)"), "Ctrl+T")))
				if locBtn.Hovered() {
					locBtn.Background(p.Hover)
				}
				locBtn.Children(func() {
					ui.Icon(u, theme.IconTerminal).FontSize(12.5).TextColor(p.TextMuted)
				})
				if locBtn.Clicked() {
					c.OpenLocalShellTab()
				}

				plusBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-new-ssh")).Padding(5, 7).Radius(7).Label(trUI("新建主机")).Tooltip(c.shortcutHint(trUI("新建主机 (Ctrl+N)"), "Ctrl+N")))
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

		dragFill := ui.Box(u.Key("workspace-topbar-drag")).Grow(1).FillHeight().MinWidth(28)
		if allowDrag {
			dragFill.DragWindow()
		}

		// Right Control Cluster
		ui.Row(u).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			// Live Transfer Queue Trigger & Anchored Popover
			runningCnt, speedSum := c.transferSummary()
			xferBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-xfer")).Height(28).Padding(0, 9).Gap(6).Radius(7).
				AlignItems(ui.Center).Label(trUI("传输队列")).Tooltip(trUI("传输队列")))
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
			privBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-privacy")).Height(28).Padding(0, 8).Gap(5).Radius(7).
				AlignItems(ui.Center).Label(trUI("隐私脱敏")).Tooltip(trUI("切换地址脱敏")))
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
					ui.Text(u, trUI("已脱敏")).FontSize(11.5).FontWeight(500).TextColor(p.Vermilion).SingleLine()
				}
			})
			if privBtn.Clicked() {
				c.SetPrivacyMask(!c.PrivacyMask)
			}

			// Theme Switch (Smooth Icon + Surface Transition)
			thIcon := theme.IconSun
			if !p.Dark {
				thIcon = theme.IconMoon
			}
			thBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-theme")).Size(28, 28).Center().
				Radius(7).Label(trUI("切换主题")).Tooltip(trUI("切换深色 / 浅色主题")))
			if thBtn.Hovered() {
				thBtn.Background(p.Hover)
			}
			thBtn.Children(func() {
				ui.Icon(u, thIcon).FontSize(14).TextColor(p.TextSecondary).ContentTransition(ui.ContentTransition{})
			})
			if thBtn.Clicked() {
				c.SetDarkMode(false, !p.Dark)
			}

			// Preferences Trigger
			prefBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-settings")).Size(28, 28).Center().
				Radius(7).Label(trUI("设置")).Tooltip(c.shortcutHint(trUI("设置 (Ctrl+,)"), "Ctrl+,")))
			if prefBtn.Hovered() {
				prefBtn.Background(p.Hover)
			}
			prefBtn.Children(func() {
				ui.Icon(u, theme.IconSettings).FontSize(14).TextColor(p.TextSecondary)
			})
			if prefBtn.Clicked() {
				c.OpenSettingsFromTopBar()
			}

			cmdBtn := applyPressMicro(u, ui.ButtonBase(u.Key("top-cmdk")).Height(28).Padding(0, 9).Gap(6).Radius(7).
				Border(1, p.BorderSubtle).AlignItems(ui.Center).Label(trUI("搜索")).Tooltip(c.shortcutHint(trUI("搜索 (Ctrl+K)"), "Ctrl+K")))
			if cmdBtn.Hovered() {
				cmdBtn.Background(p.Hover)
			}
			cmdBtn.Children(func() {
				ui.Icon(u, theme.IconSearch).FontSize(12).TextColor(p.TextMuted)
				ui.Text(u, trUI("搜索")).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
				ui.Text(u, c.shortcut("Ctrl+K")).Font(theme.ContextMono(u)).FontSize(10).TextColor(p.TextMuted).SingleLine()
			})
			if cmdBtn.Clicked() {
				c.CmdPaletteOpen, c.CmdPaletteCursor = true, 0
			}
			c.renderTopAccount(u, p, 0, 28)
		})
	})
}

func (c *Controller) renderTopAccount(u *ui.Context, p theme.Palette, width, height float32) {
	st := &c.SyncSettings
	login := !st.SignedIn && (st.Backend == SyncBackendOff || st.Backend == "" || st.Backend == SyncBackendMewoCloud)
	key, label, tip := "top-sync", c.syncIndicator(), ""
	icon, ink := theme.IconRefresh, p.TextSecondary
	hasConflicts := st.ConflictCount > 0
	if login {
		key, label, tip = "top-account", trUI("登录"), trUI("登录或注册 MewoCloud 账号")
		icon, ink = theme.IconKey, p.Accent
	} else {
		tip = label
		if st.SignedIn {
			tip += trUI(" · 已登录")
			if st.UserEmail != "" {
				email := syncDisplayText(st.UserEmail, false)
				if c.PrivacyMask {
					email = syncMaskedAccount(st.UserEmail)
				}
				tip += " · " + email
			}
		}
		if st.Syncing {
			ink = p.Accent
		} else if st.SyncUnlocked && st.LastSyncText != "" && !st.StatusIsError && st.PendingChanges == 0 && !hasConflicts {
			ink = p.Live
		}
	}

	btn := ui.ButtonBase(u.Key(key)).Height(height).Shrink(0).
		Radius(7).AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(tip).Transition(theme.TransMicro())
	switch {
	case width > 0:
		btn.Size(width, height).Padding(0).Gap(3)
	case login:
		btn.Padding(0, 8).Gap(5)
	default:
		btn.Padding(0, 9).Gap(6)
	}
	if !login {
		btn.Border(1, p.BorderSubtle)
	}
	applyCardPressMicro(u, btn, btn.Pressed(), p.Accent)
	if btn.Hovered() || btn.FocusVisible() {
		btn.Background(p.Hover)
	} else if login {
		btn.Background(p.AccentSoft)
	}
	btn.Children(func() {
		ui.Icon(u, icon).FontSize(13).TextColor(ink)
		if width == 0 {
			text := trUI("同步")
			if login {
				text = trUI("登录")
			}
			ui.Text(u, text).FontSize(11.5).FontWeight(500).TextColor(ink).SingleLine()
		}
		if !login && hasConflicts {
			ui.Box(u).Size(5, 5).Shrink(0).Radius(3).Background(p.Vermilion)
		}
	})
	btn.OnClick(func() {
		switch {
		case login:
			c.OpenAuthModal(false)
		case hasConflicts:
			c.OpenSyncConflictsModal()
		default:
			c.OpenSyncSettingsPage()
		}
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

func (c *Controller) renderPinnedNavRail(u *ui.Context, p theme.Palette) {
	ui.Column(u.Key("pinned-nav-rail")).Width(workspaceRailWidth).FillHeight().Shrink(0).
		Padding(6, 7, 14, 7).AlignItems(ui.Center).Gap(4).
		Radius(theme.RadiusSurface).Background(p.SubSheet).Border(1, p.BorderSubtle).
		Transition(theme.TransSidebarWidth()).Children(func() {
		button := func(key, label, tip string, icon *ui.SVG, active bool) ui.Element {
			b := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Size(36, 36).Shrink(0).Center().
				Radius(theme.RadiusGroup).Label(trUI("常驻导航 · ") + label).Tooltip(tip).AccessSelected(active).FocusRingColor(p.Accent))
			ink, marker := p.TextSecondary, ui.Transparent
			switch {
			case active:
				b.Background(p.AccentSoft)
				ink, marker = p.Accent, p.Accent
			case b.Pressed(), b.Hovered(), b.FocusVisible():
				b.Background(p.Hover)
				ink = p.TextPrimary
			}
			b.Children(func() {
				ui.Box(u).Absolute().Left(0).Top(11).Size(2.5, 14).Radius(2).
					Background(marker).Transition(theme.TransMicro())
				ui.Icon(u, icon).FontSize(17).TextColor(ink)
			})
			return b
		}

		inSession := c.ActiveSession() != nil
		for i, dest := range workbenchDestinations {
			button(fmt.Sprintf("rail-hub-%d", i), trUI(dest.name), trUI(dest.name), dest.icon, !inSession && c.HubSection == i).OnClick(func() {
				c.SwitchActiveTab(0)
				c.SwitchHubSection(i)
			})
		}
		ui.Box(u).Width(22).Height(1).Background(p.BorderSubtle).Margin(4, 0)

		shellIcon := theme.IconTerminal
		if len(c.Sessions) > 0 {
			button("rail-session", trUI("当前会话"), trUI("当前会话"), theme.IconTerminal, inSession).OnClick(func() {
				if c.ActiveSession() == nil {
					c.SelectSessionTab(1)
				}
			})
			shellIcon = theme.IconPlus
		}
		button("rail-local", trUI("本机终端"), c.shortcutHint(trUI("新建本机终端 (Ctrl+T)"), "Ctrl+T"), shellIcon, false).OnClick(c.OpenLocalShellTab)

		ui.Box(u).Grow(1)
		mcpActive := c.SettingsOpen && c.SettingsPage == settingsMCP
		button("pinned-nav-mcp", trUI("MCP 与审计"), trUI("MCP 与审计"), theme.IconShield, mcpActive).OnClick(func() {
			c.settingsOpenFromTopBar = false
			c.OpenMCPSettingsPage()
		})
		button("pinned-nav-settings", trUI("设置"), c.shortcutHint(trUI("设置 (Ctrl+,)"), "Ctrl+,"), theme.IconSettings, c.SettingsOpen && !mcpActive).OnClick(c.OpenSettings)
	})
}

func (c *Controller) renderRecessedTray(u *ui.Context, p theme.Palette) {
	ui.Column(u.Key("left-sidebar")).Width(workspaceTrayWidth).FillHeight().Shrink(0).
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

func (c *Controller) renderWorkbenchNavigation(u *ui.Context, p theme.Palette, keyPrefix string, fromSession bool) {
	counts := [...]int{len(c.Connections), len(c.SSHKeys), len(c.ForwardRules) + len(c.Proxies)}
	ui.Column(u).Gap(2).Shrink(0).Children(func() {
		ui.Text(u, trUI("导航")).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Padding(0, 8, 4, 8)
		for i, dest := range workbenchDestinations {
			renderBraunTrayNavRow(u, p, fmt.Sprintf("%s%d", keyPrefix, i), dest.icon, trUI(dest.name), fmt.Sprint(counts[i]), !fromSession && c.HubSection == i, func() {
				if fromSession {
					c.SwitchActiveTab(0)
				}
				c.SwitchHubSection(i)
			})
		}
	})
}

func (c *Controller) renderHubTray(u *ui.Context, p theme.Palette) {
	ui.Column(u).Fill().Gap(10).Children(func() {
		if c.Prefs.PinnedNavBar && c.effectivePinnedNavBarStyle() == "full" {
			c.renderWorkbenchNavigation(u, p, "hub-m", false)
		}
		ui.Scroll(u).Grow(1).FillWidth().Children(func() {
			ui.Column(u).FillWidth().Gap(18).Children(func() {
				if !c.Prefs.PinnedNavBar {
					c.renderWorkbenchNavigation(u, p, "hub-m", false)
				}

				switch c.HubSection {
				case 0:
					c.renderHostGroups(u, p, func() {})
				case 1:
					c.renderSidebarKeyGroups(u, p, func() {})
				}
			})
		})

		c.renderHubStatus(u, p)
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
			ui.Text(u, trUI("分组")).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
			nf := applyPressMicro(u, ui.ButtonBase(u.Key("tray-new-folder")).MinWidth(controlSize(u, 20)).MinHeight(controlSize(u, 20)).
				Padding(2, 4).Radius(4).Label(trUI("新建主机分组")).Tooltip(trUI("新建主机分组")))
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
		renderBraunTrayNavRow(u, p, "grp-all", nil, trUI("全部主机"), fmt.Sprintf("%d", len(c.Connections)), allAct, func() {
			c.HomeFilter = "全部主机"
			c.ActiveFolderID = ""
			c.OnlyFavorites = false
			done()
		})
		if favCount > 0 || c.OnlyFavorites {
			renderBraunTrayNavRow(u, p, "grp-fav", theme.IconStar, trUI("收藏"), fmt.Sprintf("%d", favCount), c.OnlyFavorites, func() {
				c.OnlyFavorites = !c.OnlyFavorites
				c.ActiveFolderID = ""
				done()
			})
		}

		c.renderFolderTreeRows(u, p, "", 0, folderCounts, done)

		for i, g := range groupOrder {
			grp := g
			act := c.HomeFilter == grp && c.ActiveFolderID == "" && !c.OnlyFavorites
			renderBraunTrayNavRow(u, p, fmt.Sprintf("grp-%d", i), nil, displayGroup(grp), fmt.Sprintf("%d", groupCounts[grp]), act, func() {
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
				tog := applyPressMicro(u, ui.ButtonBase(u.Key("fld-exp-"+fld.ID)).Size(controlSize(u, 18), controlSize(u, 26)).
					Radius(4).Justify(ui.Center).AlignItems(ui.Center).Label(trUI("下级分组 ") + fld.Name).Expanded(!collapsed))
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
	dual := c.dualSessionVisible(u)
	left, right := c.LeftSplitSession(), c.RightSplitSession()
	ui.Column(u).Fill().Gap(10).Children(func() {
		if c.Prefs.PinnedNavBar && c.effectivePinnedNavBarStyle() == "full" {
			c.renderWorkbenchNavigation(u, p, "sess-nav-", true)
		}
		ui.Scroll(u).Grow(1).FillWidth().Children(func() {
			ui.Column(u).FillWidth().Gap(18).Children(func() {
				// Active Sessions List
				ui.Column(u).Gap(2).Children(func() {
					ui.Row(u).Padding(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
						ui.Text(u, trUI("会话")).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
						if c.BroadcastMode {
							ui.Text(u, trUI("群发勾选")).FontSize(10.5).TextColor(p.Vermilion)
						} else {
							ui.Text(u, fmt.Sprintf("%d", len(c.Sessions))).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted)
						}
					})

					var closing *SessionTab
					for i, sess := range c.Sessions {
						if c.renderSidebarSessionRow(u, p, sess, i+1, dual && (sess == left || sess == right), sess == right) {
							closing = sess
						}
					}
					if closing != nil {
						c.RequestCloseTab(c.sessionTabIndex(closing))
					}
				})

				// Quick Port-Forward Toggles (Only shown when real rules exist)
				if len(c.ForwardRules) > 0 {
					ui.Column(u).Gap(4).Transition(theme.TransCollapseVertical()).Children(func() {
						ui.Row(u).PaddingX(8).AlignItems(ui.Center).Children(func() {
							ui.Text(u, trUI("端口转发")).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
							more := applyPressMicro(u, ui.ButtonBase(u.Key("tray-tun-more")).Padding(2, 4).Radius(4))
							more.Children(func() { ui.Text(u, trUI("管理 →")).FontSize(10.5).TextColor(p.TextMuted) })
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
							tRow := ui.ButtonBase(u.Key("tr-pf-"+rule.ID)).Padding(6, 8).Radius(7).FillWidth().Transition(theme.TransMicro())
							applyCardPressMicro(u, tRow, tRow.Pressed(), p.Accent)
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
		if tab := c.FocusedSession(); tab != nil {
			c.renderSessionBottomLeftDock(u, p, tab)
		}
	})
}

func (c *Controller) renderSidebarSessionRow(u *ui.Context, p theme.Palette, tab *SessionTab, idx int, inSplit, right bool) (closeRequested bool) {
	focused := c.FocusedSession() == tab
	name := c.displaySessionTabLabel(tab)
	row := applyPressMicro(u, ui.ButtonBase(u.Key("tray-sess-"+tab.ID)).FillWidth().MinWidth(0).Height(32).
		Padding(0, 8).Gap(8).Radius(7).AlignItems(ui.Center).Label(name).AccessSelected(focused))
	if focused {
		row.Background(p.TrayActive)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		renderSessionStatusDot(u, p, tab.State)
		ink := p.TextSecondary
		if focused {
			ink = p.TextPrimary
		}
		ui.Text(u, name).FontSize(12.5).TextColor(ink).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
		if c.BroadcastMode {
			renderCheckSquare(u, p, tab.InBroadcast, p.Vermilion)
		} else if inSplit {
			label := trUI("左")
			if right {
				label = trUI("右")
			}
			ui.Text(u, label).FontSize(10.5).TextColor(p.TextMuted)
		}
	})
	row.OnClick(func() {
		if c.BroadcastMode {
			tab.InBroadcast = !tab.InBroadcast
		} else {
			c.SelectSessionTab(idx)
		}
	})
	open := ui.Local(row, "context-menu", func() bool { return false })
	cm := ui.ContextMenuBase(u, row, open)
	cm.Popup(func(panel ui.Element) {
		panel.Width(188).Padding(5).Radius(10).Background(c.workspacePalette(p.Dark).Dock).
			Border(1, p.BorderStrong).Transition(theme.TransPopover()).Children(func() {
			c.renderSessionMenuActions(u, cm, p, tab)
			renderContextMenuItem(u, cm, p, theme.IconTrash, trUI("关闭会话"), "", true, func() { closeRequested = true })
		})
	})
	return closeRequested
}

func renderSessionStatusDot(u *ui.Context, p theme.Palette, state SessionState) {
	ink := p.Live
	switch state {
	case SessionConnecting:
		ink = p.Accent
	case SessionDisconnected:
		ink = p.Vermilion
	}
	ui.Box(u).Size(6, 6).Shrink(0).Radius(3).Background(ink)
}

func (c *Controller) renderSessionMenuActions(u *ui.Context, cm ui.MenuParts, p theme.Palette, tab *SessionTab) {
	renderContextMenuItem(u, cm, p, theme.IconPlus, trUI("新建同主机连接"), "", false, func() { c.duplicateSession(tab) })
	label, action := c.dualSessionRightAction(tab)
	renderContextMenuItem(u, cm, p, theme.IconSplitRight, label, "", false, action)
}

// --- Hub Island Views (Animated Route Transitions + Concise Copy + Key DropZone) ---

func (c *Controller) renderHubIsland(u *ui.Context, p theme.Palette, backdrop windowBackdrop, blocked bool) {
	ui.Column(u.Key(fmt.Sprintf("hub-route-%d", c.HubSection))).Fill().
		Transition(theme.TransPage(c.PageSlideDir)).
		Children(func() {
			switch c.HubSection {
			case 1:
				c.renderVaultKeysIsland(u, p, backdrop, blocked)
			case 2:
				c.renderTunnelsHubIsland(u, p, backdrop, blocked)
			default:
				c.renderHostDirectoryIsland(u, p, backdrop, blocked)
			}
		})
}

const maxHubPageWidth = 1440

func (c *Controller) hubPageLayout(u *ui.Context) (width, padY, padX float32) {
	width = c.workspaceStageWidth(u)
	if compactWorkspace(u) {
		return width, 12, 12
	}
	return width, 26, min(34, max(16, width*0.026))
}

func (c *Controller) renderHostDirectoryIsland(u *ui.Context, p theme.Palette, backdrop windowBackdrop, blocked bool) {
	compact := compactWorkspace(u)
	contentWidth, padY, padX := c.hubPageLayout(u)
	// Reserve two DIPs for the island border before selecting the column layout.
	tableWidth := min(contentWidth, maxHubPageWidth) - 2*padX - 2
	hosts := c.visibleHostIndexes()
	if !slices.Contains(hosts, c.SelectedConn) {
		c.SelectedConn = -1
	}
	var columns []ui.Track
	if !compact {
		columns = hostDirectoryColumns(tableWidth - hostNewConnectionWidth - hostTableGap)
	}
	_, height := u.Size()
	fixed := len(hosts) > hostVirtualThreshold && height >= 540
	content := func() {
		page := ui.Column(u).Padding(padY, padX).Gap(16).FillWidth().MaxWidth(maxHubPageWidth)
		if fixed {
			page.FillHeight()
		}
		page.Children(func() {
			renderPullRefreshBar(u, p, "hosts", c.RefreshingHub, blocked, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Column(u).Gap(12).FillWidth().Children(func() {
				ui.Row(u).MinHeight(42).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(u, trUI("主机")).FontSize(22).FontWeight(650).LetterSpacing(-0.35).TextColor(p.TextPrimary).SingleLine()
					count := fmt.Sprintf(trUI("%d 台"), len(hosts))
					if len(hosts) != len(c.Connections) {
						count = fmt.Sprintf(trUI("%d / %d 台"), len(hosts), len(c.Connections))
					}
					ui.Text(u, count).FontSize(11).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine().
						Padding(3, 7).Radius(6).Background(p.SubSheet)
					if compact {
						ui.Spacer(u)
						if compactIconButton(u, p, "dir-refresh-small", trUI("刷新主机列表"), theme.IconRefresh, c.RefreshingHub).Disabled(c.RefreshingHub).Clicked() {
							c.TriggerHubRefresh()
						}
						if compactIconButton(u, p, "dir-import-small", trUI("导入主机"), theme.IconImport, c.MultiImport.Open).Clicked() {
							c.OpenMultiImportModal()
						}
						if assetAction(u, p, "dir-new-small", trUI("新建主机"), true, false, false).Height(compactControlSize).Clicked() {
							c.OpenNewHostModal()
						}
						return
					}
					renderHelpPopoverBtn(u, c.workspacePalette(p.Dark), "help-hosts", &c.HelpPopoverHosts, trUI("快捷建连说明"), []string{
						trUI("按名称、IP 或标签搜索"),
						trUI("输入 user@host -p 2222 -J bastion，按回车连接"),
						trUI("双击主机即可连接；点击行尾 + 可另开一个连接"),
					})
					ui.Spacer(u)

					rfBtn := applyPressMicro(u, ui.ButtonBase(u.Key("dir-refresh")).Size(32, 32).Radius(7).Border(1, p.BorderSubtle).Justify(ui.Center).AlignItems(ui.Center).Tooltip(trUI("刷新列表")))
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

					locBtn := applyPressMicro(u, ui.ButtonBase(u.Key("dir-local-term")).Height(32).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					if locBtn.Hovered() {
						locBtn.Background(p.Hover)
					}
					locBtn.Children(func() {
						ui.Icon(u, theme.IconTerminal).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, trUI("本机终端")).FontSize(12).TextColor(p.TextSecondary)
					})
					if locBtn.Clicked() {
						c.OpenLocalShellTab()
					}

					bakBtn := applyPressMicro(u, ui.ButtonBase(u.Key("dir-mwb-bak")).Height(32).Padding(0, 11).Gap(5).Radius(7).
						Border(1, p.BorderSubtle).AlignItems(ui.Center).Tooltip(trUI("导出或恢复加密备份 (.mwb)")))
					if bakBtn.Hovered() {
						bakBtn.Background(p.Hover)
					}
					bakBtn.Children(func() {
						ui.Icon(u, theme.IconArchive).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, trUI("备份")).FontSize(12).TextColor(p.TextSecondary)
					})
					if bakBtn.Clicked() {
						c.BackupModal = BackupModalState{Open: true}
					}

					impBtn := applyPressMicro(u, ui.ButtonBase(u.Key("dir-import-cfg")).Label(trUI("导入主机")).Height(32).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center))
					if impBtn.Hovered() {
						impBtn.Background(p.Hover)
					}
					impBtn.Children(func() {
						ui.Icon(u, theme.IconImport).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, trUI("导入主机")).FontSize(12).TextColor(p.TextSecondary)
					})
					if impBtn.Clicked() {
						c.OpenMultiImportModal()
					}

					newBtn := applyPressMicro(u, ui.ButtonBase(u.Key("dir-new-host")).Height(36).Padding(0, 14).Gap(6).Radius(8).
						Background(p.InvertBg).AlignItems(ui.Center))
					newBtn.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, trUI("新建主机")).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if newBtn.Clicked() {
						c.OpenNewHostModal()
					}
				})

				// Quick-Connect CLI & Search Bar with Clear Action
				search := ui.Row(u.Key("host-search-box")).Height(controlSize(u, 45)).Padding(0, 6, 0, 12).Gap(8).Radius(9).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).Transition(theme.TransSurface())
				if search.FocusWithin() {
					search.Border(1, p.Accent)
				}
				search.Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(14).TextColor(p.TextMuted).Shrink(0)
					placeholder := trUI("搜索主机，或输入 user@host -p 22 后按回车")
					if compact {
						placeholder = trUI("搜索主机或输入地址")
					}
					ui.TextInputBase(u.Key("dir-quick-input"), &c.SearchQuery).Label(trUI("搜索主机或输入地址")).
						Placeholder(placeholder).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								txt := strings.TrimSpace(k.Text())
								if txt != "" {
									if qc, err := core.ParseQuickConnect(txt); err == nil {
										k.SetText("")
										c.ConnectSSH(qc)
									} else {
										c.PushToast(ToastError, trUI("地址格式无效"))
									}
								} else {
									c.connectSelectedHost(c.visibleHostIndexes())
								}
								return true
							}
							return false
						})
					if strings.TrimSpace(c.SearchQuery) != "" {
						clr := closeButton(u, p, "dir-q-clr", trUI("清除主机搜索"), 23)
						if clr.Clicked() {
							c.SearchQuery = ""
						}
					}
					if compact {
						if compactIconButton(u, p, "dir-quick-go", trUI("连接输入的地址"), theme.IconChevronR, false).
							Disabled(strings.TrimSpace(c.SearchQuery) == "").Clicked() {
							if qc, err := core.ParseQuickConnect(strings.TrimSpace(c.SearchQuery)); err == nil {
								c.SearchQuery = ""
								c.ConnectSSH(qc)
							} else {
								c.PushToast(ToastError, trUI("地址格式无效"))
							}
						}
					} else {
						ui.Text(u, "SSH ↵").Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).SingleLine().
							Padding(2, 5).Radius(4).Background(p.Dock)
					}
				})

				// Tag Filter Chips
				allTags := c.AllUniqueTags()
				if len(allTags) > 0 {
					ui.Row(u).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
						allBtn := applyPressMicro(u, ui.ButtonBase(u.Key("tagf-all")).Height(controlSize(u, 22)).Padding(0, 9).Radius(99).
							Label(trUI("全部标签")).AccessSelected(c.ActiveTagFilter == "").AlignItems(ui.Center))
						if c.ActiveTagFilter == "" {
							allBtn.Background(p.RowSelect)
						}
						allBtn.Children(func() { ui.Text(u, trUI("全部")).FontSize(11).TextColor(p.TextSecondary) })
						if allBtn.Clicked() {
							c.ActiveTagFilter = ""
						}
						for _, tg := range allTags {
							tag := tg
							act := c.ActiveTagFilter == tag
							chip := applyPressMicro(u, ui.ButtonBase(u.Key("tagf-"+tag)).Height(controlSize(u, 22)).Padding(0, 9).MaxWidth(220).
								Label(trUI("筛选标签 ") + tag).AccessSelected(act).Radius(99).AlignItems(ui.Center))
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
				ui.Column(u).Padding(24, 26).Gap(12).Radius(12).Background(p.SubSheet).Border(1, p.BorderSubtle).FillWidth().Transition(theme.TransSurface()).Children(func() {
					ui.Box(u).Size(36, 36).Radius(8).Background(p.AccentSoft).Center().Children(func() {
						ui.Icon(u, theme.IconServer).FontSize(18).TextColor(p.Accent)
					})
					ui.Text(u, trUI("暂无远程主机")).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
					if compact {
						return
					}
					ui.Row(u).Gap(10).Children(func() {
						b1 := applyPressMicro(u, ui.ButtonBase(u.Key("empty-new")).Height(33).Padding(0, 15).Gap(6).Radius(8).
							Background(p.InvertBg).AlignItems(ui.Center))
						b1.Children(func() {
							ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
							ui.Text(u, trUI("新建主机")).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if b1.Clicked() {
							c.OpenNewHostModal()
						}

						b2 := applyPressMicro(u, ui.ButtonBase(u.Key("empty-imp")).Height(33).Padding(0, 14).Radius(8).
							Border(1, p.BorderStrong).AlignItems(ui.Center))
						if b2.Hovered() {
							b2.Background(p.Hover)
						}
						b2.Children(func() {
							ui.Text(u, trUI("导入 ~/.ssh/config")).FontSize(12).TextColor(p.TextPrimary)
						})
						if b2.Clicked() {
							c.ScanLocalSSHConfig()
						}

						b3 := applyPressMicro(u, ui.ButtonBase(u.Key("empty-loc")).Height(33).Padding(0, 14).Gap(6).Radius(8).
							Border(1, p.BorderSubtle).AlignItems(ui.Center))
						if b3.Hovered() {
							b3.Background(p.Hover)
						}
						b3.Children(func() {
							ui.Icon(u, theme.IconTerminal).FontSize(13).TextColor(p.TextSecondary)
							ui.Text(u, trUI("本机终端")).FontSize(12).TextColor(p.TextSecondary)
						})
						if b3.Clicked() {
							c.OpenLocalShellTab()
						}
					})
				})
				return
			}

			c.renderHostDirectoryList(u, p, backdrop, columns, hosts, blocked)
		})
	}
	if fixed {
		ui.Column(u.Key("host-viewport")).Fill().AlignItems(ui.Center).Children(content)
	} else {
		ui.Scroll(u).Fill().AlignItems(ui.Center).TrackScroll(&c.HubScroll).Children(content)
	}
}

func hostDirectoryColumns(width float32) []ui.Track {
	switch {
	case width >= 792:
		return []ui.Track{ui.Fr(1.12).Min(125), ui.Fr(1.48).Min(164), ui.Fr(0.72).Min(132), ui.Fr(0.62).Min(82), ui.Fixed(100), ui.Fixed(80)}
	case width >= 548:
		return []ui.Track{ui.Fr(1.1).Min(135), ui.Fr(1.4).Min(145), ui.Fr(0.65).Min(130), ui.Fixed(74)}
	default:
		return nil
	}
}

func (c *Controller) renderHostActions(u *ui.Context, cm ui.MenuParts, p theme.Palette, cn core.Connection) {
	renderContextMenuItem(u, cm, p, theme.IconTerminal, trUI("连接主机"), "Enter", false, func() {
		c.ConnectSSH(cn)
	})
	renderContextMenuItem(u, cm, p, theme.IconPlus, trUI("新建连接标签"), "", false, func() {
		c.ConnectSSHNewTab(cn)
	})
	renderContextMenuItem(u, cm, p, theme.IconExternal, trUI("在新窗口打开"), "", false, func() {
		c.ConnectSSHInNewWindow(cn)
	})
	favLb := trUI("置顶收藏")
	if cn.Favorite {
		favLb = trUI("取消收藏")
	}
	renderContextMenuItem(u, cm, p, theme.IconStar, favLb, "", false, func() {
		c.ToggleFavoriteConnection(cn)
	})
	renderContextMenuItem(u, cm, p, theme.IconCopy, trUI("复制为新主机"), "", false, func() {
		c.CloneConnection(cn)
	})
	renderContextMenuItem(u, cm, p, theme.IconEdit, trUI("编辑…"), "", false, func() {
		c.OpenEditHostModal(cn)
	})
	renderContextMenuItem(u, cm, p, theme.IconCommand, trUI("复制 ssh 命令"), "", false, func() {
		mygo.Clipboard.WriteText(fmt.Sprintf("ssh %s@%s -p %d", cn.Username, cn.Host, cn.Port))
		c.PushToast(ToastSuccess, trUI("已复制 ssh 命令"))
	})
	renderContextMenuItem(u, cm, p, theme.IconTrash, trUI("删除"), "", true, func() {
		c.removeAsset(c.Store.DeleteConnection, cn.ID, trUI("已删除主机：")+c.displayConnectionName(cn), func() {
			rows := slices.DeleteFunc(slices.Clone(c.Connections), func(row core.Connection) bool { return row.ID == cn.ID })
			c.applyHostCatalog(rows, c.SSHKeys)
			c.RefreshTrayMenu()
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
		ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if c.ImportingKeyBusy {
				ui.Spinner(u).FontSize(14).TextColor(p.Live)
				ui.Text(u, trUI("正在导入密钥…")).FontSize(12.5).FontWeight(500).TextColor(p.Live)
			} else if isDragOver {
				ui.Icon(u, theme.IconUpload).FontSize(15).TextColor(p.Live)
				ui.Text(u, trUI("松开鼠标立即导入私钥文件")).FontSize(12.5).FontWeight(600).TextColor(p.Live)
			} else {
				ui.Icon(u, theme.IconKey).FontSize(14).TextColor(p.TextSecondary)
				ui.Text(u, trUI("拖拽私钥文件至此导入 (OpenSSH / PEM / .ppk)")).FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
				pickBtn := applyPressMicro(u, ui.ButtonBase(u.Key(key+"-pick")).Height(24).Padding(0, 9).Radius(5).Border(1, p.BorderStrong).AlignItems(ui.Center))
				pickBtn.Children(func() { ui.Text(u, trUI("选择文件")).FontSize(11.5).TextColor(p.TextSecondary) })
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

func (c *Controller) renderVaultKeysIsland(u *ui.Context, p theme.Palette, backdrop windowBackdrop, blocked bool) {
	width, padY, padX := c.hubPageLayout(u)
	compact := width < 680
	if c.Vault.IsLocked() {
		ui.Column(u).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32, padX).Children(func() {
			card := ui.Column(u).Width(400).MaxWidth(400)
			if compact {
				card.FillWidth()
			}
			card.Padding(26, 28).Gap(15).Radius(14).
				Background(p.SubSheet).Border(1, p.BorderStrong).Transition(theme.TransModalPanel()).Children(func() {
				ui.Row(u).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(u).Size(34, 34).Radius(9).Background(p.VermilionSoft).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Icon(u, theme.IconLock).FontSize(16).TextColor(p.Vermilion)
					})
					ui.Text(u, trUI("保险箱已锁定")).FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				})
				if c.VaultCfg.Mode == vault.ModeMasterPassword {
					renderVaultPasswordInput(u, p, "vault-unlock-pw", trUI("主密码"), &c.VaultPassInput)
				}
				if c.VaultErrorMsg != "" {
					ui.Text(u, c.VaultErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
				}
				ui.Row(u).Gap(8).Justify(ui.End).Children(func() {
					if assetAction(u, p, "vault-do-unlock", trUI("解锁"), true, false, c.VaultBusy).Clicked() {
						c.unlockVault()
					}
				})
			})
		})
		return
	}

	ui.Scroll(u).Fill().AlignItems(ui.Center).Children(func() {
		ui.Column(u).Padding(padY, padX).Gap(18).FillWidth().MaxWidth(maxHubPageWidth).Children(func() {
			renderPullRefreshBar(u, p, "keys", c.RefreshingHub, blocked, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Row(u).AlignItems(ui.Center).FillWidth().Gap(8).Children(func() {
				help := func() {
					renderHelpPopoverBtn(u, c.workspacePalette(p.Dark), "help-keys", &c.HelpPopoverKeys, trUI("密钥与加密说明"), []string{
						trUI("支持直接拖入 OpenSSH、PEM 或加密 PuTTY .ppk 私钥文件"),
						trUI("私钥和口令使用 AES-256-GCM 加密，保存在本机保险箱"),
						trUI("删除密钥前，请先解除主机绑定"),
					})
				}
				if !compact {
					ui.Row(u).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(u, trUI("密钥与凭据")).FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary).SingleLine()
						help()
					})
					ui.Spacer(u)
				}
				actions := ui.Row(u).AlignItems(ui.Center).Gap(8)
				if compact {
					actions.Wrap().FillWidth().Justify(ui.End)
				}
				actions.Children(func() {
					if compact {
						help()
					}
					lockBtn := applyPressMicro(u, ui.ButtonBase(u.Key("vault-lock-now")).Height(controlSize(u, 32)).Padding(0, 12).Gap(6).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center).Disabled(c.VaultBusy))
					if lockBtn.Hovered() {
						lockBtn.Background(p.Hover)
					}
					lockBtn.Children(func() {
						ui.Icon(u, theme.IconLock).FontSize(12.5).TextColor(p.TextSecondary)
						ui.Text(u, trUI("锁定")).FontSize(12).TextColor(p.TextSecondary)
					})
					if lockBtn.Clicked() {
						c.Vault.Lock()
						c.syncVaultLocked()
						c.PushToast(ToastInfo, trUI("保险箱已锁定"))
						c.RefreshTrayMenu()
					}

					pasteKeyBtn := applyPressMicro(u, ui.ButtonBase(u.Key("key-paste-open")).Height(controlSize(u, 32)).Padding(0, 12).Radius(7).
						Border(1, p.BorderSubtle).AlignItems(ui.Center))
					if pasteKeyBtn.Hovered() {
						pasteKeyBtn.Background(p.Hover)
					}
					pasteKeyBtn.Children(func() {
						ui.Text(u, trUI("粘贴导入")).FontSize(12).TextColor(p.TextSecondary)
					})
					if pasteKeyBtn.Clicked() {
						c.KeyModal = KeyModalState{Open: true, ModeIdx: 1, Name: "imported-key", GroupID: c.keyGroupForNewKey()}
					}

					genBtn := applyPressMicro(u, ui.ButtonBase(u.Key("key-gen-open")).Height(controlSize(u, 32)).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					genBtn.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, trUI("生成密钥")).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if genBtn.Clicked() {
						c.KeyModal = KeyModalState{Open: true, ModeIdx: 0, Name: "mewossh-ed25519", GroupID: c.keyGroupForNewKey()}
					}
				})
			})

			ui.Row(u).AlignItems(ui.Center).Children(func() {
				renderSegmentedPills(u, p, "keys-sub", []string{
					fmt.Sprintf(trUI("SSH 密钥 (%d)"), len(c.SSHKeys)),
					fmt.Sprintf(trUI("已知指纹 (%d)"), len(c.KnownHosts)),
					trUI("主密码保护"),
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
					if c.SelectedKey >= len(c.SSHKeys) || c.SelectedKey >= 0 && !showKey(c.SSHKeys[c.SelectedKey]) {
						c.SelectedKey = -1
					}
					if !slices.ContainsFunc(c.SSHKeys, showKey) {
						ui.Row(u).Padding(20).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, trUI("暂无 SSH 密钥")).FontSize(12.5).TextColor(p.TextMuted)
						})
					} else {
						var keyPane ui.Element
						if compact {
							keyPane = ui.Column(u)
						} else {
							keyPane = ui.Row(u)
						}
						keyPane.Gap(20).FillWidth().AlignItems(ui.Stretch).Children(func() {
							ui.Column(u).Grow(1).MinWidth(0).Gap(4).Children(func() {
								for i, k := range c.SSHKeys {
									if !showKey(k) {
										continue
									}
									c.renderManagedKeyRow(u, p, k, i)
								}
							})

							if c.SelectedKey >= 0 && c.SelectedKey < len(c.SSHKeys) {
								sk := c.SSHKeys[c.SelectedKey]
								boundHosts := c.KeyRefCounts[sk.ID]
								detail := ui.Column(u.Key("kdetail-" + sk.ID)).Shrink(0)
								if compact {
									detail.FillWidth()
								} else {
									detail.Width(350)
								}
								detail.Padding(18).Gap(12).Radius(11).
									Background(p.SubSheet).Transition(theme.TransPage(0)).Children(func() {
									ui.Text(u, sk.Name).Font(theme.ContextMono(u)).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
									renderQuietKeyVal(u, p, trUI("算法"), fmt.Sprintf("%s (%d-bit)", sk.Algorithm, sk.Bits))
									renderQuietKeyVal(u, p, trUI("分组"), c.keyGroupName(sk.GroupID))
									renderQuietKeyVal(u, p, trUI("绑定主机"), fmt.Sprintf("%d", len(boundHosts)))
									renderQuietKeyVal(u, p, trUI("创建于"), time.UnixMilli(sk.CreatedAt).Format("2006-01-02 15:04"))

									ui.Column(u).Gap(4).Children(func() {
										ui.Text(u, trUI("公钥")).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
										ui.Column(u).Padding(10, 12).Radius(8).Background(backdrop.innerSurface(p)).Children(func() {
											ui.Text(u, sk.PublicKey).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary)
										})
									})

									ui.Row(u).FillWidth().Wrap().Gap(8).Children(func() {
										if assetAction(u, p, "copy-pk", trUI("复制公钥"), false, false, false).Clicked() {
											u.Services().WriteClipboard(sk.PublicKey)
											c.PushToast(ToastSuccess, trUI("已复制公钥"))
										}
										if assetAction(u, p, "copy-key-deploy", trUI("复制部署命令"), false, false, false).
											Tooltip(trUI("在目标主机的终端运行")).Disabled(strings.TrimSpace(sk.PublicKey) == "").Clicked() {
											u.WriteClipboardThen(publicKeyDeployCommand(sk.PublicKey), func(err error) {
												if err != nil {
													c.PushToast(ToastError, trUI("复制部署命令失败"))
													return
												}
												c.PushToast(ToastSuccess, trUI("已复制部署命令"))
											})
										}

										delBtn := applyPressMicro(u, ui.ButtonBase(u.Key("del-pk")).Height(30).Padding(0, 10).Gap(5).Radius(7).
											Border(1, p.BorderSubtle).AlignItems(ui.Center))
										if delBtn.Hovered() {
											delBtn.Background(p.VermilionSoft)
										}
										delBtn.Children(func() {
											ui.Icon(u, theme.IconTrash).FontSize(12).TextColor(p.TextMuted)
											ui.Text(u, trUI("移除")).FontSize(11.5).TextColor(p.TextSecondary)
										})
										if delBtn.Clicked() {
											if len(boundHosts) > 0 {
												c.PushToast(ToastError, fmt.Sprintf(trUI("正被 %s 等 %d 台主机引用，无法删除"), boundHosts[0], len(boundHosts)))
											} else {
												c.removeAsset(c.Store.DeleteSSHKey, sk.ID, trUI("已移除密钥：")+sk.Name, func() {
													c.SSHKeys = slices.DeleteFunc(c.SSHKeys, func(k core.SSHKeyRecord) bool { return k.ID == sk.ID })
													c.SelectedKey = -1
												})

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
							ui.Text(u, trUI("暂无已知主机指纹")).FontSize(12.5).TextColor(p.TextMuted)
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
									rmBtn := applyPressMicro(u, ui.ButtonBase(u.Key("kh-rm-"+item.HostPort)).Height(24).Padding(0, 8).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
									rmBtn.Children(func() { ui.Text(u, trUI("移除")).FontSize(11).TextColor(p.TextSecondary) })
									if rmBtn.Clicked() {
										c.removeAsset(c.Store.DeleteKnownHost, item.HostPort, trUI("已移除指纹记录"), func() {
											c.KnownHosts = slices.DeleteFunc(c.KnownHosts, func(k core.KnownHostRecord) bool { return k.HostPort == item.HostPort })
										})
									}
								})
							}
						})
					}

				case 2:
					ui.Column(u).Padding(20, 22).Gap(14).Radius(11).Background(p.SubSheet).MaxWidth(540).Transition(theme.TransSurface()).Children(func() {
						if c.VaultCfg.Mode == vault.ModeDeviceSilent {
							renderQuietKeyVal(u, p, trUI("保护模式"), trUI("系统级静默加密 (DPAPI)"))
							renderVaultPasswordInput(u, p, "set-master-pw", trUI("设置主密码"), &c.VaultNewPassInput)
							if assetAction(u, p, "apply-master-pw", trUI("启用主密码"), true, false, c.VaultBusy).Clicked() {
								c.switchVaultMode(vault.ModeMasterPassword)
							}
						} else {
							renderQuietKeyVal(u, p, trUI("保护模式"), trUI("主密码保护 (Argon2id)"))
							ui.Row(u).AlignItems(ui.Center).Children(func() {
								ui.Text(u, trUI("闲置自动锁定")).FontSize(12.5).TextColor(p.TextSecondary).Grow(1)
								secs := []int{0, 300, 900, 1800}
								labels := []string{offLabel(), trUI("5 分钟"), trUI("15 分钟"), trUI("30 分钟")}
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
							if assetAction(u, p, "revert-device-kek", trUI("恢复静默加密"), true, false, c.VaultBusy).Clicked() {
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

func (c *Controller) renderManagedKeyRow(u *ui.Context, p theme.Palette, keyRec core.SSHKeyRecord, index int) {
	selected := c.SelectedKey == index
	row := ui.Row(u.Key("krow-frame-" + keyRec.ID)).FillWidth().Height(44).AlignItems(ui.Center).
		Gap(4).Radius(9).Transition(theme.TransListItem(index))
	if selected {
		row.Background(p.RowSelect)
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		pick := ui.ButtonBase(u.Key("krow-"+keyRec.ID)).Grow(1).MinWidth(0).Height(44).Padding(0, 10).
			Gap(8).AlignItems(ui.Center).Label(keyRec.Name).AccessSelected(selected)
		applyCardPressMicro(u, row, pick.Pressed(), p.Accent)
		pick.Children(func() {
			ui.Icon(u, theme.IconKey).FontSize(14).TextColor(p.TextSecondary).Shrink(0)
			ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(u, keyRec.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).
					SingleLine().Ellipsis("…").Tooltip(keyRec.Name)
				metadata := fmt.Sprintf("%s · %d", keyRec.Algorithm, keyRec.Bits)
				if keyRec.FingerprintSHA256 != "" {
					metadata += " · " + keyRec.FingerprintSHA256
				}
				ui.Text(u, metadata).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).
					SingleLine().Ellipsis("…").Tooltip(metadata)
			})
			if n := len(c.KeyRefCounts[keyRec.ID]); n > 0 {
				ui.Text(u, fmt.Sprintf(trUI("%d 台绑定"), n)).FontSize(10.5).TextColor(p.Live).Shrink(0)
			}
		})
		if pick.Clicked() {
			c.SelectedKey = index
		}
		size := controlSize(u, 28)
		splitIconButton(u, p, "key-move-"+keyRec.ID, trUI("移动"), theme.IconFolder).Size(size, size).Tooltip(trUI("移动到分组")).
			OnClick(func() { c.KeyGroupMove = keyGroupMove{Open: true, KeyID: keyRec.ID, GroupID: keyRec.GroupID} })
	})
}

func publicKeyDeployCommand(publicKey string) string {
	return fmt.Sprintf(`(umask 077; key=%s; mkdir -p ~/.ssh && chmod 700 ~/.ssh && touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys && { grep -Fqx -- "$key" ~/.ssh/authorized_keys || printf '%%s\n' "$key" >> ~/.ssh/authorized_keys; })`,
		mewosftp.ShellQuotePOSIX(strings.TrimSpace(publicKey)))
}

func (c *Controller) renderTunnelsHubIsland(u *ui.Context, p theme.Palette, backdrop windowBackdrop, blocked bool) {
	_, padY, padX := c.hubPageLayout(u)
	rowPalette := p
	if backdrop.active() {
		rowPalette.SubSheet = backdrop.innerSurface(p)
	}
	ui.Scroll(u).Fill().AlignItems(ui.Center).Children(func() {
		ui.Column(u).Padding(padY, padX).Gap(18).FillWidth().MaxWidth(maxHubPageWidth).Children(func() {
			renderPullRefreshBar(u, p, "tunnels", c.RefreshingHub, blocked, &c.HubPullOffset, c.TriggerHubRefresh)

			ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, trUI("端口转发")).FontSize(17).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary)
				renderHelpPopoverBtn(u, c.workspacePalette(p.Dark), "help-tun", &c.HelpPopoverTunnel, trUI("转发与代理说明"), []string{
					trUI("-L 本地转发：将远端内网端口映射至本机"),
					trUI("-R 远端暴露：将本机端口反向暴露至远端"),
					trUI("-D 动态代理：在本机启动 SOCKS5 出口代理"),
				})
				ui.Spacer(u)

				if c.TunnelsSub == 0 {
					addBtn := applyPressMicro(u, ui.ButtonBase(u.Key("tun-hub-add")).Height(controlSize(u, 32)).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					addBtn.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, trUI("新建规则")).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if addBtn.Clicked() {
						c.TunnelModal = newTunnelDraft(core.PortForwardRule{})
						if len(c.Connections) == 1 {
							c.TunnelModal.ConnectionID = c.Connections[0].ID
						}
					}
				} else {
					addPrx := applyPressMicro(u, ui.ButtonBase(u.Key("prx-hub-add")).Height(controlSize(u, 32)).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center))
					addPrx.Children(func() {
						ui.Icon(u, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(u, trUI("新建代理")).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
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
					fmt.Sprintf(trUI("转发规则 (%d)"), len(c.ForwardRules)),
					fmt.Sprintf(trUI("出站代理 (%d)"), len(c.Proxies)),
				}, c.TunnelsSub, func(idx int) { c.TunnelsSub = idx })
			})

			ui.Column(u.Key(fmt.Sprintf("tsub-view-%d", c.TunnelsSub))).FillWidth().Transition(theme.TransPage(0)).Children(func() {
				if c.TunnelsSub == 1 {
					if len(c.Proxies) == 0 {
						ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
							ui.Text(u, trUI("暂无出站代理")).FontSize(12.5).TextColor(p.TextMuted)
						})
						return
					}
					ui.Column(u).Gap(3).FillWidth().Children(func() {
						for idx, prx := range c.Proxies {
							item := prx
							ui.Row(u.Key("prx-row-"+item.ID)).Height(46).Padding(0, 14).Radius(9).Background(rowPalette.SubSheet).
								FillWidth().AlignItems(ui.Center).Gap(10).Transition(theme.TransListItem(idx)).Children(func() {
								ui.Text(u, strings.ToUpper(item.Protocol)).Width(78).Font(theme.ContextMono(u)).FontSize(11.5).FontWeight(600).TextColor(p.Live)
								ui.Text(u, item.Name).Width(180).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
								addr := displayNetworkEndpoint(item.Host, item.Port, c.PrivacyMask)
								ui.Text(u, addr).Grow(1).MinWidth(0).Font(theme.ContextMono(u)).FontSize(12).
									TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(addr)
								edBtn := applyPressMicro(u, ui.ButtonBase(u.Key("prx-ed-"+item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
								edBtn.Children(func() { ui.Text(u, trUI("编辑")).FontSize(11).TextColor(p.TextSecondary) })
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
								rmBtn := applyPressMicro(u, ui.ButtonBase(u.Key("prx-rm-"+item.ID)).Height(26).Padding(0, 9).Radius(6).Border(1, p.BorderSubtle).AlignItems(ui.Center))
								rmBtn.Children(func() { ui.Text(u, trUI("删除")).FontSize(11).TextColor(p.TextMuted) })
								if rmBtn.Clicked() {
									c.removeAsset(c.Store.DeleteProxy, item.ID, trUI("已删除代理：")+item.Name, func() {
										c.Proxies = slices.DeleteFunc(c.Proxies, func(p core.ProxyConfig) bool { return p.ID == item.ID })
									})

								}
							})
						}
					})
					return
				}

				if len(c.ForwardRules) == 0 {
					ui.Row(u).Padding(22).Radius(10).Background(p.SubSheet).Justify(ui.Center).Children(func() {
						ui.Text(u, trUI("暂无转发规则")).FontSize(12.5).TextColor(p.TextMuted)
					})
					return
				}

				ui.Column(u).Gap(3).FillWidth().Children(func() {
					for _, rule := range c.ForwardRules {
						c.renderForwardRow(u, rowPalette, rule)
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
	applyCardPressMicro(u, row, prs, p.Accent)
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

func (c *Controller) renderSessionIsland(u *ui.Context, p theme.Palette, tab *SessionTab, backdrop windowBackdrop, inDetachedWin, allowAutoFocus bool) {
	compact := narrowWorkspace(u)
	focused := c.FocusMode && !inDetachedWin
	renderTerminal := func() {
		if allowAutoFocus {
			c.renderTerminalSurface(u, p, tab, backdrop)
		} else {
			c.renderTerminalSurfaceWithFocus(u, p, tab, backdrop, false)
		}
	}
	ui.Column(u).Fill().Children(func() {
		if stripe, ok := backdrop.hostBanner(tab); ok {
			ui.Box(u.Key("session-host-accent")).FillWidth().Height(2.5).Shrink(0).Background(stripe)
		}
		if c.BroadcastMode && !inDetachedWin {
			cnt := c.broadcastCount()
			ui.Row(u.Key("bc-banner")).MinHeight(controlSize(u, 32)).FillWidth().Padding(0, 16).Gap(8).
				Background(p.VermilionSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Vermilion).
				AlignItems(ui.Center).Transition(theme.TransCollapseVertical()).Children(func() {
				ui.Icon(u, theme.IconBroadcast).FontSize(13.5).TextColor(p.Vermilion)
				ui.Text(u, fmt.Sprintf(trUI("群发模式 · 已选 %d 个会话"), cnt)).
					FontSize(12).FontWeight(600).TextColor(p.Vermilion).Grow(1).SingleLine()
				disarm := applyPressMicro(u, ui.ButtonBase(u.Key("bc-disarm")).Height(controlSize(u, 22)).Padding(0, 9).Radius(5).Background(p.Vermilion).AlignItems(ui.Center))
				disarm.Children(func() { ui.Text(u, trUI("退出群发")).FontSize(11).FontWeight(600).TextColor(p.InvertFg) })
				if disarm.Clicked() {
					c.BroadcastMode = false
				}
			})
		}

		c.renderSessionClipboardBanner(u, p, tab)

		header := ui.Column(u.Key("session-header-surface")).FillWidth().Shrink(0)
		if backdrop.active() && c.sessionStageShowsTerminal(tab, compact) {
			header.Background(p.Island)
		}
		header.Children(func() {
			if focused {
				c.renderFocusHeader(u, p, tab)
			} else if compact {
				c.renderCompactSessionHeader(u, p, tab, inDetachedWin)
			} else {
				c.renderSessionHeader(u, p, tab, inDetachedWin)
			}
		})

		if c.renderSessionConnectionStage(u, p, tab) {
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
				renderTerminal()
			case 1:
				if compact {
					c.renderSftpSheet(u, p, tab, false)
				} else if c.SftpRightSide && (focused || c.canDockFilesRight(u, tab)) {
					ui.Split(u, &c.RightSplitWidth, renderTerminal, func() {
						c.renderSftpSheet(u, p, tab, true)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 380, SecondMin: 360, SecondMax: 640}).Fill()
				} else {
					ui.SplitVertical(u, &c.BottomDockHeight, renderTerminal, func() {
						c.renderSftpSheet(u, p, tab, false)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 165, SecondMax: 440}).Fill()
				}
			case 2:
				c.renderEditorPane(u, p, tab)
			}
		})

		if c.showsSessionCommandCapsule(u, tab, inDetachedWin) {
			var owner *SessionTab
			if inDetachedWin {
				owner = tab
			}
			c.renderCommandCapsule(u, p, owner, backdrop)
		}
	})
}

func (c *Controller) showsSessionCommandCapsule(u *ui.Context, tab *SessionTab, inDetachedWin bool) bool {
	return tab != nil && tab.State == SessionConnected && (inDetachedWin || !c.FocusMode) &&
		(!narrowWorkspace(u) || c.StageMode == 0)
}

// Keep the clipboard-read consent available in every presentation of a tab.
func (c *Controller) renderSessionClipboardBanner(u *ui.Context, p theme.Palette, tab *SessionTab) {
	req := tab.ClipboardReq
	if req == nil {
		return
	}
	ui.Row(u.Key("osc52-"+tab.ID)).MinHeight(controlSize(u, 34)).FillWidth().Padding(0, 12).Gap(8).
		Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderStrong).AlignItems(ui.Center).
		Transition(theme.TransCollapseVertical()).Children(func() {
		ui.Icon(u, theme.IconShield).FontSize(13).TextColor(p.Vermilion)
		ui.Text(u, trUI("远端程序请求读取剪贴板")).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine()
		deny := applyPressMicro(u, ui.ButtonBase(u.Key("osc52-deny-"+tab.ID)).Height(controlSize(u, 23)).
			Padding(0, 9).Radius(5).Border(1, p.BorderSubtle).AlignItems(ui.Center))
		deny.Children(func() { ui.Text(u, trUI("拒绝")).FontSize(11).TextColor(p.TextSecondary) })
		deny.OnClick(func() { tab.ClipboardReq = nil; req.Deny() })
		allow := applyPressMicro(u, ui.ButtonBase(u.Key("osc52-allow-"+tab.ID)).Height(controlSize(u, 23)).
			Padding(0, 10).Radius(5).Background(p.InvertBg).AlignItems(ui.Center))
		allow.Children(func() { ui.Text(u, trUI("允许")).FontSize(11).FontWeight(600).TextColor(p.InvertFg) })
		allow.OnClick(func() { tab.ClipboardReq = nil; req.Allow() })
	})
}

func (c *Controller) renderSessionConnectionStage(u *ui.Context, p theme.Palette, tab *SessionTab) bool {
	switch tab.State {
	case SessionConnecting:
		renderConnectingStage(u, p, tab)
	case SessionDisconnected:
		ui.Column(u).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(18).Children(func() {
			ui.Column(u).FillWidth().MaxWidth(480).Padding(20).Gap(12).Radius(12).Background(p.SubSheet).
				Transition(theme.TransModalPanel()).Children(func() {
				ui.Text(u, trUI("连接已断开")).FontSize(15).FontWeight(600).TextColor(p.Vermilion)
				if message := tab.ErrorMsg; message != "" {
					if c.PrivacyMask {
						message = redactEndpointLabel(message, tab.ConnCfg.Username, tab.ConnCfg.Host)
					}
					ui.Text(u, message).FillWidth().Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary)
				}
				if tab.reconnect != nil {
					remaining := max(1, int(time.Until(tab.reconnectAt).Seconds())+1)
					ui.Text(u, fmt.Sprintf(trUI("%d 秒后自动重连 · %d/%d"), remaining, tab.retries, len(reconnectDelays))).FontSize(12).TextColor(p.TextSecondary)
					u.After(time.Second)
				}
				ui.Row(u).Gap(8).Wrap().Children(func() {
					assetAction(u, p, "retry-"+tab.ID, trUI("重新连接"), true, false, false).
						OnClick(func() { c.ReconnectSessionInPlace(tab) })
					if tab.reconnect != nil {
						assetAction(u, p, "stop-reconnect-"+tab.ID, trUI("停止重连"), false, false, false).OnClick(func() { c.stopReconnect(tab) })
					} else if tab.ConnCfg.ID != "" {
						assetAction(u, p, "edit-err-"+tab.ID, trUI("编辑配置"), false, false, false).
							OnClick(func() { c.OpenEditHostModal(tab.ConnCfg) })
					}
				})
			})
		})
	default:
		return false
	}
	return true
}

func (c *Controller) toggleFocusMode() {
	if tab := c.ActiveSession(); tab != nil && tabUsesMainWindow(tab) {
		c.FocusMode = !c.FocusMode
	}
}

func (c *Controller) renderFocusHeader(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ui.Row(u).FillWidth().Height(controlSize(u, 36)).Shrink(0).Padding(0, 10).Gap(8).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).Children(func() {
		ui.Text(u, c.displaySessionTabLabel(tab)).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().
			Font(theme.ContextMono(u)).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
		exit := closeButton(u, p, "session-focus-exit", trUI("退出专注模式"), 24).Width(98).Gap(5).Radius(theme.RadiusGroup)
		exit.Children(func() {
			ui.Text(u, trUI("退出专注")).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
		})
		if exit.Clicked() {
			c.FocusMode = false
		}
	})
}

func (c *Controller) renderFocusButton(u *ui.Context, p theme.Palette, tab *SessionTab) {
	if !tabUsesMainWindow(tab) {
		return
	}
	splitIconButton(u, p, "session-focus-"+tab.ID, trUI("专注模式"), theme.IconFocus).
		Tooltip(c.shortcutHint(trUI("专注模式 (Ctrl+Shift+Z)"), "Ctrl+Shift+Z")).OnClick(func() { c.FocusMode = true })
}

func (c *Controller) renderSessionHeader(u *ui.Context, p theme.Palette, tab *SessionTab, inDetachedWin bool) {
	ui.Row(u).Height(43).FillWidth().Shrink(0).Padding(0, 14).Gap(9).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
		Transition(theme.TransSurface()).Children(func() {
		cwd := vault.RedactDisplay(tab.RemoteCWD, c.PrivacyMask, tab.ConnCfg.Username)
		ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(u).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(8).Children(func() {
				if !inDetachedWin {
					name := c.displaySessionTabLabel(tab)
					ui.Text(u, name).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).
						MinWidth(0).SingleLine().TruncateMiddle().Tooltip(name)
				}
				if cwd != "" {
					ui.Text(u, cwd).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).
						Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(cwd)
				}
			})
			if !tab.IsLocal && !inDetachedWin {
				endpoint := c.sessionEndpoint(tab)
				route := make([]string, 0, len(tab.ConnCfg.JumpChain)+1)
				for _, jp := range tab.ConnCfg.JumpChain {
					route = append(route, c.displayJumpRef(jp))
				}
				endpoint = strings.Join(append(route, endpoint), " → ")
				ui.Text(u, endpoint).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextMuted).
					FillWidth().MinWidth(0).SingleLine().TruncateMiddle().Tooltip(endpoint)
			}
		})
		if !c.ShowWing && !inDetachedWin {
			c.renderServerInfoButton(u, p, "sess-header-server-info-"+tab.ID)
		}
		ui.Row(u).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
			if c.StageMode != 2 {
				find := splitIconButton(u, p, "sess-find-"+tab.ID, trUI("查找"), theme.IconSearch).
					Tooltip(c.shortcutHint(trUI("查找 (Ctrl+F)"), "Ctrl+F")).AccessSelected(c.TermFindOpen)
				if c.TermFindOpen {
					find.Background(p.RowSelect)
				}
				find.OnClick(func() { c.toggleTerminalFind(tab) })

				splitIconButton(u, p, "sess-split-h-"+tab.ID, trUI("水平分屏"), theme.IconSplitRight).
					Tooltip(c.shortcutHint(trUI("水平分屏 (Ctrl+Shift+D)"), "Ctrl+Shift+D")).OnClick(func() { c.SplitSessionPane(tab, SplitHorizontal) })
				splitIconButton(u, p, "sess-split-v-"+tab.ID, trUI("垂直分屏"), theme.IconDockBottom).
					Tooltip(c.shortcutHint(trUI("垂直分屏 (Ctrl+Shift+E)"), "Ctrl+Shift+E")).OnClick(func() { c.SplitSessionPane(tab, SplitVertical) })
			}
			if !inDetachedWin {
				c.renderDualSplitToggle(u, p, tab)
				c.renderFocusButton(u, p, tab)
				splitIconButton(u, p, "sess-popout-"+tab.ID, trUI("弹出独立窗口"), theme.IconExternal).
					Tooltip(c.shortcutHint(trUI("弹出独立窗口 (Ctrl+Shift+N)"), "Ctrl+Shift+N")).OnClick(func() { c.PopOutSessionWindow(tab) })
			}
		})

		c.renderSessionModes(u, p, tab)
	})
}

func (c *Controller) renderSessionModes(u *ui.Context, p theme.Palette, tab *SessionTab) {
	group := ui.Row(u).Padding(2).Gap(2).Radius(theme.RadiusGroup).Background(p.SubSheet).Border(1, p.BorderSubtle).Transition(theme.TransSurface())
	if narrowWorkspace(u) {
		group.FillWidth()
	}
	group.Children(func() {
		modes := []string{trUI("终端"), trUI("文件"), trUI("编辑")}
		for i, m := range modes {
			idx := i
			act := c.StageMode == idx
			seg := applyPressMicro(u, ui.ButtonBase(u.Key(fmt.Sprintf("smode-%s-%d", tab.ID, idx))).
				Label(m).AccessSelected(act).MinWidth(controlSize(u, 0)).Height(controlSize(u, 25)).Padding(0, 11).Gap(5).Radius(6).AlignItems(ui.Center))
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
		if narrowWorkspace(u) {
			c.renderFocusButton(u, p, tab)
		}
	})
}

func (c *Controller) toggleTerminalFind(tab *SessionTab) {
	c.TermFindOpen = !c.TermFindOpen
	if !c.TermFindOpen {
		if term := tab.PrimaryTerminal(); term != nil {
			term.EndSearch()
		}
	}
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
				Label(trUI("查找终端内容")).Placeholder(trUI("查找终端内容")).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).AutoFocus().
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
			nBtn := applyPressMicro(u, ui.ButtonBase(u.Key("tfind-n")).Height(controlSize(u, 23)).MinWidth(controlSize(u, 23)).Label(trUI("下一项匹配")).Padding(0, 7).Radius(5))
			nBtn.Children(func() { ui.Text(u, "↓").FontSize(11).TextColor(p.TextSecondary) })
			if nBtn.Clicked() {
				term.SearchNext()
			}
			if closeButton(u, p, "tfind-close", trUI("关闭终端查找"), 24).Clicked() {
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
		if !compact || !tab.sftpLocalSide {
			c.followTerminalDirectory(tab)
		}
		c.renderSFTPToolbar(u, p, tab, rightSide)

		c.renderSFTPPullHandle(u, p, tab)

		ui.Row(u).Grow(1).FillWidth().AlignItems(ui.Stretch).Padding(0, 8, 6, 8).Gap(10).Children(func() {
			if !tab.IsLocal && c.DualPaneSFTP && !rightSide && !compact {
				ui.Column(u).Grow(1).FillHeight().Children(func() {
					c.renderFileList(u, p, tab, trUI("本机"), tab.LocalFiles, false, false)
				})
				ui.Box(u).Width(1).FillHeight().Background(p.BorderSubtle)
			}
			caption := trUI("远端")
			items, remote := tab.RemoteFiles, !tab.IsLocal
			if compact && !tab.IsLocal && tab.sftpLocalSide {
				items, remote = tab.LocalFiles, false
			}
			if !remote {
				caption = trUI("本机")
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
			if sftpToolButton(u, p, key+"up", trUI("本机上级目录"), theme.IconFolderUp, false, false, tab.LocalCWD == filepath.Dir(tab.LocalCWD)).Clicked() {
				c.readSFTPDirectory(tab, filepath.Dir(tab.LocalCWD), false, false)
			}
			ui.Text(u, dir).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
				Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir)
			if sftpToolButton(u, p, key+"mkdir", trUI("本机新建文件夹"), theme.IconFolderPlus, false, false, tab.localFilePane.loading).Clicked() {
				c.showSFTPPrompt(tab, "mkdir", false, "", "")
			}
		})
	}
	ui.Row(u).FillWidth().Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		if compact {
			caption = trUI("名称")
		}
		ui.Text(u, caption).FontSize(11).FontWeight(600).TextColor(p.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		ui.Text(u, trUI("大小")).Width(sizeWidth).FontSize(10.5).TextColor(p.TextMuted)
		if !compact {
			ui.Text(u, trUI("权限")).Width(permWidth).FontSize(10.5).TextColor(p.TextMuted)
		}
		ui.Text(u, trUI("时间")).Width(modWidth).FontSize(10.5).TextColor(p.TextMuted)
		if compact {
			ui.Box(u).Width(42)
		}
	})

	pane := tab.filePane(isRemote)
	flt := strings.ToLower(strings.TrimSpace(tab.SFTPFilter))
	visible := pane.visibleFiles(items, flt, tab.ShowHiddenFiles)
	if len(visible) == 0 || len(visible) == 1 && items[visible[0]].IsParent {
		pane.list.Key = nil // Release previous directory rows held by the virtual list.
		msg := trUI("此文件夹为空")
		canRetry := false
		switch {
		case isRemote && tab.SFTPSvc == nil && pane.loading:
			msg = trUI("正在连接 SFTP…")
		case isRemote && tab.SFTPSvc == nil:
			msg = trUI("SFTP 通道未就绪")
			if tab.SFTPError != "" {
				msg, canRetry = trUI("SFTP 连接失败"), true
			}
		case pane.loading:
			msg = trUI("正在读取目录…")
		case pane.readError != "" || isRemote && tab.SFTPError != "" && len(items) == 0:
			msg, canRetry = trUI("读取目录失败"), true
		case flt != "" || len(items) > 1:
			msg = trUI("没有匹配的文件")
		}
		ui.Column(u).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(8).Gap(7).Children(func() {
			ui.Text(u, msg).FontSize(12).TextColor(p.TextSecondary).Tooltip(pane.readError)
			if canRetry && sftpToolButton(u, p, key+"retry", trUI("重试"), theme.IconRefresh, true, false, false).Clicked() {
				if isRemote && tab.SFTPSvc == nil {
					c.startSessionSFTP(tab)
					return
				}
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
			FillWidth().AlignItems(ui.Center).AccessSelected(pane.selectedPath == it.FullPath)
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
			display := c.displayFileLabel(tab, it.Name)
			ui.Text(u, display).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary).
				Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(display)
			ui.Text(u, it.SizeText).Width(sizeWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			if !compact {
				ui.Text(u, it.PermText).Width(permWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			}
			ui.Text(u, trUI(it.ModText)).Width(modWidth).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			if compact {
				if menuAvailable {
					if sizedSFTPButton(u, p, it.FullPath+"-actions", trUI("文件操作：")+display, theme.IconChevronR, 42, false, menus[idx], false).Clicked() {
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
				panel.Width(196).Padding(5).Radius(10).Background(c.workspacePalette(p.Dark).Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
				panel.Children(func() {
					if it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFolder, trUI("打开文件夹"), "", false, func() {
							c.openSFTPEntry(tab, it, true)
						})
						renderContextMenuItem(u, cm, p, theme.IconTerminal, trUI("终端进入目录"), "", false, func() {
							c.NavigateRemoteDir(tab, it.FullPath)
							if term := tab.PrimaryTerminal(); term != nil {
								dir := it.FullPath
								if strings.HasPrefix(dir, "-") {
									dir = "./" + dir
								}
								term.Send([]byte("cd " + mewosftp.ShellQuotePOSIX(dir) + "\r"))
							}
						})
						renderContextMenuItem(u, cm, p, theme.IconDownload, trUI("下载文件夹…"), "", false, func() {
							if !mewosftp.LocalEntryName(it.Name) {
								c.PushToast(ToastError, trUI("此名称不适用于本机，请先在远端重命名"))
								return
							}
							win := c.sftpWindow(tab)
							go func() {
								dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
									Parent:            win,
									Title:             trUI("选择保存目录"),
									Directory:         true,
									CreateDirectories: true,
								})
								if err == nil && len(dirs) > 0 {
									c.PostTabUI(tab, func() { c.StartDownloadTreeFromTab(tab, it, filepath.Join(dirs[0], it.Name)) })
								}
							}()
						})
					} else {
						renderContextMenuItem(u, cm, p, theme.IconActivity, trUI("实时日志"), "", false, func() { c.followLog(tab, it.FullPath) })
						renderContextMenuItem(u, cm, p, theme.IconFileCode, trUI("在线编辑"), "", false, func() {
							c.OpenFileInEditor(tab, it, true)
						})
						renderContextMenuItem(u, cm, p, theme.IconDownload, trUI("下载…"), "", false, func() {
							if !mewosftp.LocalEntryName(it.Name) {
								c.PushToast(ToastError, trUI("此名称不适用于本机，请先在远端重命名"))
								return
							}
							win := c.sftpWindow(tab)
							go func() {
								dlDir, _ := mygo.App.Path(mygo.PathDownloads)
								dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
									Parent:      win,
									Title:       trUI("保存文件"),
									DefaultPath: filepath.Join(dlDir, it.Name),
								})
								if err == nil && dest != "" {
									c.PostTabUI(tab, func() { c.DownloadRemoteFileFromTab(tab, it, dest) })
								}
							}()
						})
					}
					renderContextMenuItem(u, cm, p, theme.IconEdit, trUI("重命名…"), "", false, func() {
						c.showSFTPPrompt(tab, "rename", true, it.FullPath, it.Name)
					})
					renderContextMenuItem(u, cm, p, theme.IconShield, fmt.Sprintf(trUI("权限（%04o）…"), it.Octal), "", false, func() {
						c.OpenChmodForEntry(tab, idx, it)
					})
					renderContextMenuItem(u, cm, p, theme.IconCopy, trUI("复制路径"), "", false, func() {
						mygo.Clipboard.WriteText(it.FullPath)
						c.PushToast(ToastSuccess, trUI("已复制路径"))
					})
					renderContextMenuItem(u, cm, p, theme.IconTrash, trUI("删除…"), "", true, func() {
						c.showSFTPPrompt(tab, "delete", true, it.FullPath, it.Name)
					})
				})
			})
		} else if !isRemote && menuAvailable {
			cm := ui.ContextMenuBase(u, row, &tab.LocalMenus[idx])
			cm.Popup(func(panel ui.Element) {
				panel.Width(188).Padding(5).Radius(10).Background(c.workspacePalette(p.Dark).Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
				panel.Children(func() {
					upLb := trUI("上传至远端")
					if it.IsDir {
						upLb = trUI("上传文件夹至远端")
					}
					if !tab.IsLocal {
						renderContextMenuItem(u, cm, p, theme.IconUpload, upLb, "", false, func() {
							dir := tab.RemoteCWD
							if it.IsDir {
								c.StartUploadTreeToTab(tab, it.FullPath, path.Join(dir, it.Name), nil)
							} else {
								c.StartUploadFileToTab(tab, it.FullPath, dir, false, nil)
							}
						})
					}
					if it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFolder, trUI("打开文件夹"), "", false, func() {
							c.openSFTPEntry(tab, it, false)
						})
					}
					if !it.IsDir {
						renderContextMenuItem(u, cm, p, theme.IconFileCode, trUI("编辑本机文件"), "", false, func() {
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
			ui.Text(u, trUI("未打开文件")).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			if sizedSFTPButton(u, p, "ed-empty-back", trUI("浏览文件"), theme.IconFolder, 42, true, false, false).Clicked() {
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
		display := c.displayFileLabel(tab, ed.DisplayName)
		ui.Text(u, display).Font(theme.ContextMono(u)).FontSize(13).FontWeight(600).
			TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(display)
		if dirty {
			ui.Text(u, trUI("未保存")).FontSize(11).TextColor(p.TextSecondary)
		}
		ui.Text(u, ed.Encoding+" · "+ed.PermText).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextMuted).SingleLine()
	}
	actions := func() {
		if sizedSFTPButton(u, p, "ed-file-back", trUI("文件"), theme.IconFolder, size, true, false, false).Clicked() {
			c.StageMode = 1
		}
		diffLabel := trUI("对比差异")
		if ed.ShowDiff {
			diffLabel = trUI("编辑视图")
		}
		if sizedSFTPButton(u, p, "ed-diff-toggle", diffLabel, theme.IconFileCode, size, true, ed.ShowDiff, ed.Saving).Clicked() {
			ed.ShowDiff = !ed.ShowDiff
		}
		if dirty && sizedSFTPButton(u, p, "ed-discard", trUI("放弃更改"), theme.IconTrash, size, !compact, ed.DiscardOpen, ed.Saving).Clicked() {
			ed.DiscardOpen = !ed.DiscardOpen
		}
		saveLabel := trUI("保存")
		if ed.Saving {
			saveLabel = trUI("保存中…")
		} else if ed.HasConflict {
			saveLabel = trUI("确认覆盖")
		}
		disabled := ed.Saving || !dirty
		btn := applyPressMicro(u, ui.ButtonBase(u.Key("ed-save")).Height(size).MinWidth(size).Padding(0, 12).Gap(5).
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
					ui.Text(u, trUI("放弃当前文件的更改？")).FontSize(11.5).TextColor(p.Vermilion).Grow(1).MinWidth(0)
					if sizedSFTPButton(u, p, "ed-discard-cancel", trUI("取消"), theme.IconClose, size, true, false, false).Clicked() {
						ed.DiscardOpen = false
					}
					if sizedSFTPButton(u, p, "ed-discard-confirm", trUI("放弃"), theme.IconTrash, size, true, false, ed.Saving).Clicked() {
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

func (c *Controller) commandStageWidth(u *ui.Context, detached bool) float32 {
	if detached {
		w, _ := u.Size()
		return w - 2*workspaceIslandInset
	}
	return c.workspaceStageWidth(u)
}

func (c *Controller) commandCapsuleHeight(u *ui.Context, detached bool) float32 {
	if c.commandStageWidth(u, detached) < 560 {
		return 2*controlSize(u, 25) + 20
	}
	return 50
}

func (c *Controller) commandToastInset(u *ui.Context, detached bool) float32 {
	return max(72, c.commandCapsuleHeight(u, detached)+workspaceIslandInset+2)
}

func (c *Controller) renderCommandCapsule(u *ui.Context, p theme.Palette, owner *SessionTab, backdrop windowBackdrop) {
	w := c.commandStageWidth(u, owner != nil)
	h := c.commandCapsuleHeight(u, owner != nil)
	tight := h != 50
	iconTools := w < 320
	trimmed := strings.TrimSpace(c.CommandInput)
	hasCmd := trimmed != ""
	starred := hasCmd && slices.ContainsFunc(c.Snippets, func(sn core.Snippet) bool {
		return sn.Favorite && strings.TrimSpace(sn.Template) == trimmed
	})
	cnt := c.broadcastCount()
	send := func(cmd string) {
		if owner != nil {
			c.sendCommandToTab(cmd, owner)
		} else {
			c.SendCommandToSession(cmd)
		}
	}

	height := controlSize(u, 25)
	button := func(key, label string) ui.Element {
		b := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Label(label).Height(height).Padding(0, 7).
			Gap(4).Radius(6).Center().Shrink(0))
		if b.Hovered() || b.Pressed() || b.FocusVisible() {
			b.Background(p.Hover)
		}
		return b
	}
	toolContents := func(b ui.Element, icon *ui.SVG, title string, iconInk, ink ui.Color) {
		b.Children(func() {
			ui.Icon(u, icon).FontSize(13).TextColor(iconInk)
			if !iconTools {
				ui.Text(u, title).FontSize(11.5).FontWeight(500).TextColor(ink).SingleLine()
			}
		})
		if iconTools {
			b.Width(height)
		}
	}

	var commandInput ui.Element
	renderInput := func() {
		sigilInk := p.TextMuted
		placeholder := trUI("发送命令（↑/↓ 历史）")
		if c.BroadcastMode {
			sigilInk = p.Vermilion
			placeholder = fmt.Sprintf(trUI("群发命令至 %d 个会话"), cnt)
		}
		ui.Text(u, "❯").Font(theme.ContextMono(u)).FontSize(12.5).FontWeight(600).TextColor(sigilInk).Shrink(0)
		commandInput = ui.TextInputBase(u.Key("ws-cmd-in"), &c.CommandInput).
			Label(trUI("命令")).Placeholder(placeholder).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0).
			OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEnter:
					if k.Mods == 0 {
						if cmd := strings.TrimSpace(k.Text()); cmd != "" {
							send(cmd)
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
		if vault.RedactDisplay(c.CommandInput, c.PrivacyMask) != c.CommandInput {
			commandInput.Password()
		}

		star := button("ws-cmd-star", trUI("收藏当前命令")).Size(height, height).Padding(0).
			Tooltip(trUI("收藏当前命令")).AccessSelected(starred).Disabled(!hasCmd || c.SnippetDrawer.Busy)
		icon, ink := "☆", p.TextMuted
		if starred {
			icon, ink = "★", p.Accent
			star.Background(p.AccentSoft)
		}
		star.Children(func() { ui.Text(u, icon).FontSize(16).TextColor(ink) })
		star.OnClick(func() { c.QuickBookmarkCommandAsync(trimmed) })
	}

	renderTools := func() {
		if w >= 850 {
			limit, count := min(3, 1+int(w-850)/100), 0
			for sn := range c.eachFavoriteSnippet {
				cmd := vault.RedactDisplay(strings.Join(strings.Fields(sn.Template), " "), c.PrivacyMask)
				chip := button("ws-snip-"+sn.ID, cmd).MaxWidth(100).Tooltip(cmd).Disabled(c.SnippetDrawer.Busy)
				if !chip.Hovered() {
					chip.Background(p.SubSheet)
				}
				chip.Children(func() {
					ui.Text(u, cmd).MinWidth(0).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).SingleLine().Ellipsis("…")
				})
				chip.OnClick(func() { c.runFavoriteCommand(owner, sn) })
				count++
				if count == limit {
					break
				}
			}
			if count > 0 {
				ui.Box(u).Size(1, 14).Background(p.BorderSubtle)
			}
		}

		if c.StageMode != 2 || owner == nil && c.dualSessionVisible(u) {
			snippets := button("ws-open-snippets", trUI("片段")).Tooltip(c.shortcutHint(trUI("命令片段 (Ctrl+J)"), "Ctrl+J"))
			toolContents(snippets, theme.IconSnippet, trUI("片段"), p.TextSecondary, p.TextSecondary)
			snippets.OnClick(func() { c.openSnippetsFor(owner) })

			open := &c.favoritesOpen
			if owner != nil {
				open = &owner.favoritesOpen
			}
			favs := button("ws-open-favs", trUI("收藏命令")).Tooltip(trUI("收藏命令")).Expanded(*open)
			starInk := p.TextSecondary
			if *open {
				favs.Background(p.AccentSoft)
				starInk = p.Accent
			}
			if iconTools {
				favs.Width(height)
			}
			favs.Children(func() {
				ui.Text(u, "★").FontSize(13).TextColor(starInk)
				if !iconTools {
					ui.Text(u, trUI("收藏")).FontSize(11.5).FontWeight(500).TextColor(starInk).SingleLine()
				}
			})
			if favs.Clicked() {
				*open = !*open
			}
			c.renderCommandFavorites(u, favs, owner, open, func(cmd string) {
				c.CommandInput = cmd
				commandInput.Focus()
				u.Services().Invalidate()
			})
		}

		bc := button("ws-bc-btn", trUI("命令群发")).Tooltip(trUI("命令群发")).AccessSelected(c.BroadcastMode)
		ink, label := p.TextSecondary, trUI("群发")
		if c.BroadcastMode {
			bc.Background(p.VermilionSoft)
			ink, label = p.Vermilion, fmt.Sprintf(trUI("群发 · %d"), cnt)
		}
		toolContents(bc, theme.IconBroadcast, label, ink, ink)
		bc.OnClick(func() { c.BroadcastMode = !c.BroadcastMode })
	}

	renderSend := func() {
		if !hasCmd && !tight {
			return
		}
		label, bg, ink := trUI("发送"), p.InvertBg, p.InvertFg
		if c.BroadcastMode {
			label, bg = trUI("广播"), p.Vermilion
		}
		if !hasCmd {
			bg, ink = p.SubSheet, p.TextMuted
		}
		submit := button("ws-cmd-send", label).MinWidth(height).Disabled(!hasCmd).Background(bg)
		submit.Children(func() { ui.Text(u, label).FontSize(11.5).FontWeight(600).TextColor(ink) })
		submit.OnClick(func() {
			send(trimmed)
			c.CommandInput = ""
		})
	}

	strip := ui.Row(u.Key("command-strip")).Height(h).FillWidth().Shrink(0).Padding(4, 18, 10, 18).
		Background(backdrop.innerSurface(p)).AlignItems(ui.Center).Transition(theme.TransSurface())
	if tight {
		strip.Padding(4, 8, 6, 8)
	}
	strip.Children(func() {
		border := p.BorderStrong
		if c.BroadcastMode {
			border = p.Vermilion
		}
		if tight {
			ui.Column(u.Key("command-capsule")).Grow(1).MinWidth(0).FillHeight().Padding(3, 8).Gap(3).
				Radius(theme.RadiusGroup).Background(p.Dock).Border(1, border).Children(func() {
				ui.Row(u).Height(height).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					renderInput()
					renderSend()
				})
				ui.Row(u).Height(height).FillWidth().Gap(5).AlignItems(ui.Center).Justify(ui.End).Children(renderTools)
			})
		} else {
			ui.Row(u.Key("command-capsule")).Grow(1).MinWidth(0).Height(36).Padding(0, 12).Gap(7).
				Radius(theme.RadiusGroup).Background(p.Dock).Border(1, border).AlignItems(ui.Center).Children(func() {
				renderInput()
				renderTools()
				renderSend()
			})
		}
	})
}

func (c *Controller) runFavoriteCommand(owner *SessionTab, sn core.Snippet) {
	active := owner
	if active == nil {
		active = c.FocusedSession()
	}
	// Keep parameter entry and the snippet's confirmation policy in the
	// same run dialog as the library. Plain favorites can send immediately.
	if sn.RequireConfirm || core.IsDangerousCommand(sn.Template) || len(core.ExtractSnippetVars(sn.Template)) > 0 {
		c.openSnippetsFor(owner)
		c.SnippetDrawer.PrepareRun(sn, c.snippetTargets(active))
		return
	}
	var targets []string
	if c.BroadcastMode {
		for _, tab := range c.Sessions {
			if tab.InBroadcast {
				targets = append(targets, tab.ID)
			}
		}
	} else if active != nil {
		targets = append(targets, active.ID)
	}
	c.ExecuteSnippetOnSessions(sn.Template, sn.AutoEnter, targets)
}

func (c *Controller) renderCommandFavorites(u *ui.Context, anchor ui.Element, owner *SessionTab, open *bool, fill func(string)) {
	renderAnchoredPopover(u, "ws-open-favs", anchor, open, func(panel ui.Element) {
		p := c.workspacePalette(c.isDark())
		w, h := u.Size()
		panel.AttachTo(anchor, ui.AnchorTopRight, ui.AnchorBottomRight).MarginBottom(7).
			Width(min(w-24, 364)).Padding(10).Gap(8).Radius(10).
			Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover()).Children(func() {
			favorites := c.FavoriteSnippets()
			if len(favorites) == 0 {
				ui.Text(u, trUI("暂无收藏命令")).Padding(5, 4).FontSize(12).TextColor(p.TextMuted)
			} else {
				ui.Scroll(u.Key("ws-fav-list")).FillWidth().MaxHeight(min(276, h/2)).Children(func() {
					ui.Column(u).FillWidth().MinWidth(0).Gap(3).Children(func() {
						for _, sn := range favorites {
							title := vault.RedactDisplay(sn.Title, c.PrivacyMask)
							cmd := vault.RedactDisplay(strings.Join(strings.Fields(sn.Template), " "), c.PrivacyMask)
							ui.Row(u.Key("ws-fav-"+sn.ID)).FillWidth().MinWidth(0).Padding(3, 4).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
									ui.Text(u, title).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
									if title != cmd {
										ui.Text(u, cmd).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
											SingleLine().Ellipsis("…").Tooltip(cmd)
									}
								})
								size := controlSize(u, 26)
								run := trUI("运行 ")
								if !sn.AutoEnter {
									run = trUI("填入终端 ")
								}
								splitIconButton(u, p, "run", run+title, theme.IconPlay).Size(size, size).
									Disabled(c.SnippetDrawer.Busy).OnClick(func() {
									*open = false
									c.runFavoriteCommand(owner, sn)
								})
								splitIconButton(u, p, "fill", trUI("填入命令栏 ")+title, theme.IconEdit).Size(size, size).
									OnClick(func() {
										*open = false
										fill(sn.Template)
									})
								splitIconButton(u, p, "unstar", trUI("取消收藏 ")+title, theme.IconStar).Size(size, size).
									Disabled(c.SnippetDrawer.Busy).OnClick(func() { c.ToggleSnippetFavoriteAsync(sn.ID, false) })
							})
						}
					})
				})
			}
			assetAction(u, p, "ws-fav-manage", trUI("管理全部片段…"), false, false, false).OnClick(func() {
				*open = false
				c.openSnippetsFor(owner)
				c.SnippetDrawer.ActiveCategory, c.SnippetDrawer.Query, c.SnippetDrawer.OnlyFavorites = "", "", false
			})
		})
	})
}

func (c *Controller) renderAnchoredTransferPopover(u *ui.Context, p theme.Palette, anchor ui.Element) {
	p = c.workspacePalette(p.Dark)
	renderAnchoredPopover(u, "transfer-queue", anchor, &c.ShowTransfers, func(panel ui.Element) {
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
				ui.Text(u, trUI("传输队列")).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
				if hasFinished {
					clrBtn := applyPressMicro(u, ui.ButtonBase(u.Key("xf-clear")).Height(controlSize(u, 22)).Padding(0, 7).Radius(5))
					clrBtn.Children(func() { ui.Text(u, trUI("清理已结束")).FontSize(11).TextColor(p.TextMuted) })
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
				xBtn := closeButton(u, p, "xf-close", trUI("关闭传输队列"), 28)
				if xBtn.Clicked() {
					c.ShowTransfers = false
				}
			})

			if len(snapshot) == 0 {
				ui.Row(u).Padding(16).Justify(ui.Center).Children(func() {
					ui.Text(u, trUI("暂无传输任务")).FontSize(11.5).TextColor(p.TextMuted)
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
					if xf.IsDir && xf.Status == core.TransferRunning {
						title += fmt.Sprintf(trUI(" · 已完成 %d 项"), xf.DoneFiles)
					} else if xf.IsDir && xf.TotalFiles > 0 {
						title += fmt.Sprintf(" (%d/%d)", xf.DoneFiles, xf.TotalFiles)
					}
					ui.Column(u.Key("xf-"+xf.ID)).Padding(10, 11).Gap(6).Radius(8).Background(p.SubSheet).
						Transition(theme.TransListItem(i)).Children(func() {
						ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(u, vault.RedactDisplay(title, c.PrivacyMask)).Font(theme.ContextMono(u)).FontSize(11.5).FontWeight(500).
								TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(vault.RedactDisplay(title, c.PrivacyMask))
							ui.Text(u, "→ "+vault.RedactDisplay(xf.HostName, c.PrivacyMask)).Font(theme.ContextMono(u)).
								FontSize(10.5).TextColor(p.TextMuted).MaxWidth(86).SingleLine().Ellipsis("…")
							label := fmt.Sprintf("%.0f%%", pct*100)
							if xf.Status == core.TransferQueued {
								label = trUI("排队中")
							} else if xf.IsDir && xf.Status == core.TransferRunning {
								label = trUI("传输中")
							}
							ui.Text(u, label).Font(theme.ContextMono(u)).FontSize(11).FontWeight(600).TextColor(p.TextPrimary)

							if xf.Status == core.TransferQueued || xf.Status == core.TransferRunning {
								pBtn := sizedSFTPButton(u, p, "xf-pause-"+xf.ID, trUI("暂停传输"), theme.IconPause, controlSize(u, 24), false, false, false)
								if pBtn.Clicked() {
									c.PauseTransfer(xf.ID)
								}
							} else if xf.Status == core.TransferPaused || xf.Status == core.TransferFailed {
								retryLabel := trUI("继续传输")
								if xf.Status == core.TransferFailed {
									retryLabel = trUI("重试传输")
								}
								rBtn := sizedSFTPButton(u, p, "xf-resume-"+xf.ID, retryLabel, theme.IconPlay, controlSize(u, 24), false, false, false)
								if rBtn.Clicked() {
									c.ResumeOrRetryTransfer(xf.ID)
								}
							}
							if xf.Status == core.TransferQueued || xf.Status == core.TransferRunning || xf.Status == core.TransferPaused {
								cBtn := closeButton(u, p, "xf-cancel-"+xf.ID, trUI("取消传输"), 22)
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
						if !xf.IsDir || xf.Status == core.TransferDone {
							renderThinTrack(u, p.BorderSubtle, barCol, pct, 3.5)
						}
						meta := fmt.Sprintf("%s / %s", mewosftp.FormatIECBytes(xf.DoneBytes), mewosftp.FormatIECBytes(xf.TotalBytes))
						if xf.IsDir && xf.Status == core.TransferRunning {
							meta = mewosftp.FormatIECBytes(xf.DoneBytes)
						}
						if xf.Status == core.TransferRunning && xf.SpeedBps > 0 {
							meta += fmt.Sprintf(" · %s/s", mewosftp.FormatIECBytes(xf.SpeedBps))
						} else if xf.Status == core.TransferDone {
							meta += trUI(" · 完成")
							if xf.ErrorMsg != "" {
								meta += " · " + vault.RedactDisplay(xf.ErrorMsg, c.PrivacyMask)
							}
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
			Title:       trUI("选择私钥文件"),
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
