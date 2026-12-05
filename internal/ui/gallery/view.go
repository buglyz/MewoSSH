package gallery

import (
	"fmt"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func (a *App) View(c *ui.Context) {
	p := theme.Apply(c, a.Dark)

	// Global Keyboard Shortcuts across the Workspace
	c.OnShortcut(ui.Ctrl, ui.KeyK, func() {
		a.CmdPaletteOpen = !a.CmdPaletteOpen
		a.CmdPaletteCursor = 0
	})
	c.OnShortcut(ui.Ctrl, ui.KeyB, func() {
		a.ShowWing = !a.ShowWing
	})
	c.OnShortcut(ui.Ctrl, ui.KeyComma, func() {
		a.ActiveTab = 0
		a.HubSection = 3
	})
	c.OnShortcut(ui.Ctrl, ui.KeyN, func() {
		a.OpenNewHostModal()
	})
	c.OnShortcut(ui.Ctrl, ui.KeyF, func() {
		if a.ActiveTab > 0 && a.StageMode != 2 {
			a.TermFindOpen = !a.TermFindOpen
		}
	})

	// Seamless L-shaped Recessed Chassis: zero horizontal rule under the 42 DIP top bar
	ui.Column(c).Fill().Background(p.Chassis).Children(func() {
		a.renderSeamlessTopBar(c, p)

		body := ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch)
		body.Children(func() {
			if a.ShowWing {
				a.renderRecessedTray(c, p)
			}

			leftPad := float32(0)
			if !a.ShowWing {
				leftPad = 10
			}
			ui.Column(c).Grow(1).FillHeight().Padding(0, 10, 10, leftPad).Children(func() {
				island := ui.Column(c).Fill().Radius(14).Clip().Background(p.Island)
				if a.BroadcastMode && a.ActiveTab > 0 {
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
					if a.ActiveTab == 0 {
						a.renderHubIsland(c, p)
					} else {
						a.renderSessionIsland(c, p)
					}
				})
			})
		})

		// Native Dialog Modals (Esc & Backdrop click auto-dismiss with focus return)
		a.renderAllModals(c, p)
	})
}

func (a *App) renderSeamlessTopBar(c *ui.Context, p theme.Palette) {
	bar := c.TitleBar()
	h := max(bar.Height, float32(42))

	ui.Row(c).Height(h).FillWidth().
		Padding(0, bar.Right+12, 0, bar.Left+14).
		AlignItems(ui.Center).
		DragWindow().
		Children(func() {
			leftWidth := float32(210)
			if !a.ShowWing {
				leftWidth = 128
			}
			ui.Row(c).Width(leftWidth).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				sideBtn := ui.ButtonBase(c.Key("toggle-wing")).
					Padding(6).Radius(7).Label("收起或展开侧槽").Tooltip("切换侧槽 (Ctrl+B)")
				if sideBtn.Hovered() {
					sideBtn.Background(p.Hover)
				}
				sideBtn.Children(func() {
					ui.Icon(c, theme.IconSidebar).FontSize(14.5).TextColor(p.TextSecondary)
				})
				if sideBtn.Clicked() {
					a.ShowWing = !a.ShowWing
				}

				ui.Text(c, "MewoSSH").FontSize(13).FontWeight(600).LetterSpacing(-0.2).TextColor(p.TextPrimary).SingleLine()
			})

			// Unified Session & Hub Tab Strip (fixed Hub entry name avoids stale sub-module title)
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				a.renderChassisTab(c, p, 0, "工作台", "", false, false)
				a.renderChassisTab(c, p, 1, "prod-api-01", "18ms", true, a.BroadcastTargets[0])
				a.renderChassisTab(c, p, 2, "prod-worker-02", "21ms", true, a.BroadcastTargets[1])
				a.renderChassisTab(c, p, 3, "hk-bastion", "11ms", true, a.BroadcastTargets[2])

				plusBtn := ui.ButtonBase(c.Key("new-tab")).Padding(5, 7).Radius(7).Label("新建主机连接").Tooltip("新建主机连接 (Ctrl+N)")
				if plusBtn.Hovered() {
					plusBtn.Background(p.Hover)
				}
				plusBtn.Children(func() {
					ui.Icon(c, theme.IconPlus).FontSize(13.5).TextColor(p.TextMuted)
				})
				if plusBtn.Clicked() {
					a.OpenNewHostModal()
				}
			})

			ui.Spacer(c)

			// Right cluster: Command Palette Pill + Transfer Popover + Privacy Shutter + Theme + Settings
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				// 1. Subtle Command Palette Trigger (Ctrl+K)
				cmdBtn := ui.ButtonBase(c.Key("top-cmdk")).Height(27).Padding(0, 9).Gap(6).Radius(7).
					Border(1, p.BorderSubtle).AlignItems(ui.Center).
					Label("全局命令面板").Tooltip("全局搜索与命令面板 (Ctrl+K)")
				if cmdBtn.Hovered() {
					cmdBtn.Background(p.Hover)
				}
				cmdBtn.Children(func() {
					ui.Icon(c, theme.IconSearch).FontSize(12).TextColor(p.TextMuted)
					ui.Text(c, "命令").FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
					ui.Text(c, "Ctrl+K").Font(theme.MonoFont).FontSize(10).TextColor(p.TextMuted).SingleLine()
				})
				if cmdBtn.Clicked() {
					a.CmdPaletteOpen = true
					a.CmdPaletteCursor = 0
				}

				// 2. Native Collision-Safe Transfer Popover (ui.PopoverBase)
				xferBtn := ui.ButtonBase(c.Key("top-xfer")).Height(28).Padding(0, 9).Gap(6).Radius(7).
					AlignItems(ui.Center).Label("传输队列").Tooltip("查看传输任务队列")
				if a.ShowTransfers {
					xferBtn.Background(p.LiveSoft).Border(1, p.Live)
				} else if xferBtn.Hovered() {
					xferBtn.Background(p.Hover)
				}
				xferBtn.Children(func() {
					ui.Box(c).Size(5.5, 5.5).Radius(99).Background(p.Live)
					rateCol := p.TextSecondary
					if a.ShowTransfers {
						rateCol = p.Live
					}
					txt := ui.Text(c, "48.6 MiB/s").Font(theme.MonoFont).FontSize(11.5).TextColor(rateCol).SingleLine()
					if a.ShowTransfers {
						txt.FontWeight(600)
					}
				})
				if xferBtn.Clicked() {
					a.ShowTransfers = !a.ShowTransfers
				}
				a.renderAnchoredTransferPopover(c, p, xferBtn)

				// 3. Optical Privacy Shutter
				privBtn := ui.ButtonBase(c.Key("top-privacy")).Height(28).Padding(0, 8).Gap(5).Radius(7).
					AlignItems(ui.Center).Label("投屏隐私快门").Tooltip("全局遮蔽主机 IP 与账号")
				if a.PrivacyMask {
					privBtn.Background(p.VermilionSoft)
				} else if privBtn.Hovered() {
					privBtn.Background(p.Hover)
				}
				privBtn.Children(func() {
					ic := theme.IconEye
					col := p.TextSecondary
					if a.PrivacyMask {
						ic = theme.IconEyeOff
						col = p.Vermilion
					}
					ui.Icon(c, ic).FontSize(14).TextColor(col)
					if a.PrivacyMask {
						ui.Text(c, "已脱敏").FontSize(11.5).FontWeight(500).TextColor(p.Vermilion).SingleLine()
					}
				})
				if privBtn.Clicked() {
					a.SetVisualState(a.Dark, !a.PrivacyMask)
				}

				// 4. Day / Night Material Switch
				thIcon := theme.IconSun
				if !a.Dark {
					thIcon = theme.IconMoon
				}
				thBtn := ui.ButtonBase(c.Key("top-theme")).Padding(6, 7).Radius(7).Label("切换昼夜材质").Tooltip("切换暗曜碳钛 / 原铝校样外观")
				if thBtn.Hovered() {
					thBtn.Background(p.Hover)
				}
				thBtn.Children(func() {
					ui.Icon(c, thIcon).FontSize(14).TextColor(p.TextSecondary)
				})
				if thBtn.Clicked() {
					a.SetVisualState(!a.Dark, a.PrivacyMask)
				}

				// 5. Preferences Studio Trigger
				prefBtn := ui.ButtonBase(c.Key("top-settings")).Padding(6, 7).Radius(7).Label("偏好设置").Tooltip("偏好设置 (Ctrl+,)")
				if prefBtn.Hovered() {
					prefBtn.Background(p.Hover)
				}
				prefBtn.Children(func() {
					ui.Icon(c, theme.IconSettings).FontSize(14).TextColor(p.TextSecondary)
				})
				if prefBtn.Clicked() {
					a.ActiveTab = 0
					a.HubSection = 3
				}
			})
		})
}

func (a *App) renderChassisTab(c *ui.Context, p theme.Palette, idx int, title, rtt string, isSession, inBroadcast bool) {
	active := a.ActiveTab == idx
	tab := ui.ButtonBase(c.Key(fmt.Sprintf("ctab-%d", idx))).
		Height(29).Padding(0, 10).Gap(6).Radius(7).AlignItems(ui.Center)
	if active {
		tab.Background(p.TrayActive)
	} else if tab.Hovered() {
		tab.Background(p.Hover)
	}
	tab.Children(func() {
		if isSession {
			dot := p.Live
			if a.BroadcastMode && inBroadcast {
				dot = p.Vermilion
			}
			ui.Box(c).Size(6, 6).Radius(99).Background(dot)
		} else {
			ui.Icon(c, theme.IconGrid).FontSize(12.5).TextColor(p.TextSecondary)
		}
		col := p.TextSecondary
		if active {
			col = p.TextPrimary
		}
		txt := ui.Text(c, title).FontSize(12).TextColor(col).SingleLine()
		if active {
			txt.FontWeight(500)
		}
		if rtt != "" && active {
			ui.Text(c, rtt).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
		}
	})
	if tab.Clicked() {
		a.ActiveTab = idx
	}
}

func (a *App) renderRecessedTray(c *ui.Context, p theme.Palette) {
	ui.Column(c).Width(224).FillHeight().Shrink(0).
		Padding(6, 12, 14, 12).
		Children(func() {
			if a.ActiveTab == 0 {
				a.renderHubTray(c, p)
			} else {
				a.renderSessionTray(c, p)
			}
		})
}

func (a *App) renderHubTray(c *ui.Context, p theme.Palette) {
	ui.Column(c).Fill().Gap(22).Children(func() {
		// Block 1: 4 Core Hub Modules
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, "工作台模块").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Padding(0, 8, 4, 8)
			renderBraunTrayNavRow(c, p, "hub-m0", theme.IconServer, "主机名录", fmt.Sprintf("%d", len(a.Servers)), a.HubSection == 0, func() {
				a.HubSection = 0
			})
			renderBraunTrayNavRow(c, p, "hub-m1", theme.IconKey, "密钥与保险箱", fmt.Sprintf("%d", len(a.SSHKeys)), a.HubSection == 1, func() {
				a.HubSection = 1
			})
			renderBraunTrayNavRow(c, p, "hub-m2", theme.IconRoute, "端口转发总控", fmt.Sprintf("%d", len(a.Tunnels)), a.HubSection == 2, func() {
				a.HubSection = 2
			})
			renderBraunTrayNavRow(c, p, "hub-m3", theme.IconSettings, "偏好与主题", "", a.HubSection == 3, func() {
				a.HubSection = 3
			})
		})

		// Block 2: Contextual Group Filter when on Asset Directory
		if a.HubSection == 0 {
			facets := []struct {
				name  string
				count string
			}{
				{"全部主机", fmt.Sprintf("%d", len(a.Servers))},
				{"生产核心", "3"},
				{"边缘跳板", "2"},
				{"预发环境", "1"},
			}
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, "资产分组筛选").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Padding(0, 8, 4, 8)
				for i, fc := range facets {
					name := fc.name
					renderBraunTrayNavRow(c, p, fmt.Sprintf("afacet-%d", i), nil, name, fc.count, a.HomeFilter == name, func() {
						a.HomeFilter = name
					})
				}
			})
		}

		// Block 3: Security & Sync Summary
		ui.Column(c).Gap(8).PaddingX(8).Children(func() {
			ui.Text(c, "安全与隧道基座").FontSize(11).FontWeight(500).TextColor(p.TextMuted).MarginBottom(2)
			vaultTxt := "静默解锁"
			if a.VaultLocked {
				vaultTxt = "已锁定"
			}
			renderQuietKeyVal(c, p, "凭据 Vault", vaultTxt)
			renderQuietKeyVal(c, p, "SSH 密钥库", fmt.Sprintf("%d 把就绪", len(a.SSHKeys)))
			renderQuietKeyVal(c, p, "活跃连接数", "3 在线")
			renderQuietKeyVal(c, p, "主机指纹校验", "严格 TOFU")
		})
	})
}

func (a *App) renderSessionTray(c *ui.Context, p theme.Palette) {
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Gap(18).Children(func() {
			// Block 1: Active Sessions Switcher
			ui.Column(c).Gap(2).Children(func() {
				ui.Row(c).Padding(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "工作会话").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
					if a.BroadcastMode {
						ui.Text(c, "广播勾选").FontSize(10.5).TextColor(p.Vermilion)
					} else {
						ui.Text(c, "3 在线").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
					}
				})

				quickHosts := []struct {
					tabIdx int
					srvIdx int
				}{
					{1, 0},
					{2, 1},
					{3, 3},
				}
				for i, qh := range quickHosts {
					idx := i
					srv := a.Servers[qh.srvIdx]
					isFocused := a.ActiveTab == qh.tabIdx
					isEnrolled := a.BroadcastTargets[idx]
					tIdx := qh.tabIdx

					row := ui.ButtonBase(c.Key(fmt.Sprintf("qhost-%d", idx))).
						Padding(7, 8, 7, 0).Radius(8).FillWidth().AlignItems(ui.Center)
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
						ui.Box(c).Size(2.5, 15).Radius(2).Background(tickCol).MarginRight(5.5)

						ui.Column(c).Grow(1).Gap(1).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								col := p.TextSecondary
								if isFocused || (a.BroadcastMode && isEnrolled) {
									col = p.TextPrimary
								}
								txt := ui.Text(c, srv.Name).FontSize(12.5).TextColor(col).Grow(1).SingleLine()
								if isFocused {
									txt.FontWeight(500)
								}
								if a.BroadcastMode {
									renderBroadcastCheckbox(c, p, isEnrolled)
								} else {
									ui.Text(c, srv.Latency).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
								}
							})
							ui.Text(c, a.maskEndpoint(srv.User, srv.IP, srv.Port)).
								Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
						})
					})
					if row.Clicked() {
						if a.BroadcastMode {
							a.BroadcastTargets[idx] = !a.BroadcastTargets[idx]
						} else {
							a.ActiveTab = tIdx
						}
					}
				}
			})

			// Context Tray Mode Switcher: 体征 · 片段 · 进程
			ui.Row(c).PaddingX(8).Children(func() {
				ui.Row(c).FillWidth().Padding(2).Gap(2).Radius(7).Background(p.TrayActive).Children(func() {
					tabs := []string{"体征", "片段", "进程"}
					for i, lb := range tabs {
						idx := i
						act := a.SessionTrayTab == idx
						b := ui.ButtonBase(c.Key(fmt.Sprintf("stray-mode-%d", idx))).
							Height(23).Grow(1).Radius(5).Justify(ui.Center).AlignItems(ui.Center)
						if act {
							b.Background(p.Island)
						}
						b.Children(func() {
							col := p.TextMuted
							if act {
								col = p.TextPrimary
							}
							t := ui.Text(c, lb).FontSize(11).TextColor(col)
							if act {
								t.FontWeight(600)
							}
						})
						if b.Clicked() {
							a.SessionTrayTab = idx
						}
					}
				})
			})

			switch a.SessionTrayTab {
			case 1:
				a.renderTraySnippets(c, p)
			case 2:
				a.renderTrayProcesses(c, p)
			default:
				a.renderTrayVitalsAndTunnels(c, p)
			}
		})
	})
}

func (a *App) renderTrayVitalsAndTunnels(c *ui.Context, p theme.Palette) {
	// Minimalist Braun-style Vitals
	ui.Column(c).Gap(11).PaddingX(8).Children(func() {
		ui.Row(c).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, "主机体征").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
			ui.Text(c, "Load 0.64").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
		})

		ui.Column(c).Gap(5).Children(func() {
			ui.Row(c).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, "CPU").FontSize(11.5).TextColor(p.TextSecondary).Grow(1)
				ui.Text(c, "28.4%").Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
			})
			renderCleanSpline(c, a.CPUHistory, 100, 28, p.Live, p.LiveSoft)
		})

		renderMicroTrack(c, p, "内存", "12.8 / 31.3 GiB", 0.41, p.TextPrimary)
		renderMicroTrack(c, p, "存储 /data", "63%", 0.63, p.TextSecondary)
		renderMicroTrack(c, p, "吞吐 eth0", "↓ 34.4 MiB/s", 0.54, p.Live)
	})

	// Compact Micro-Pill Port Forwards (first 3 session tunnels)
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).PaddingX(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "端口转发").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
			more := ui.ButtonBase(c.Key("tray-tun-more")).Padding(2, 4).Radius(4)
			more.Children(func() {
				ui.Text(c, "总控 →").FontSize(10.5).TextColor(p.TextMuted)
			})
			if more.Clicked() {
				a.ActiveTab = 0
				a.HubSection = 2
			}
		})

		limit := min(3, len(a.Tunnels))
		for i := 0; i < limit; i++ {
			idx := i
			tun := &a.Tunnels[idx]
			tRow := ui.ButtonBase(c.Key(fmt.Sprintf("tr-tun-%d", idx))).
				Padding(6, 8).Radius(7).FillWidth()
			if tRow.Hovered() {
				tRow.Background(p.Hover)
			}
			tRow.Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "-"+tun.Kind).Font(theme.MonoFont).FontSize(10.5).FontWeight(600).TextColor(p.TextMuted)
						ui.Text(c, tun.Name).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).Grow(1).SingleLine()
						renderMicroPillSwitch(c, p, tun.Active)
					})
					ui.Text(c, RedactText(tun.Route, a.PrivacyMask)).
						Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
				})
			})
			if tRow.Clicked() {
				tun.Active = !tun.Active
			}
		}
	})
}

func (a *App) renderTraySnippets(c *ui.Context, p theme.Palette) {
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, "快捷命令片段").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Padding(0, 8, 4, 8)
		for i, sn := range a.Snippets {
			idx := i
			item := sn
			active := a.SnippetModalOpen && a.ActiveSnippetIdx == idx
			row := ui.ButtonBase(c.Key(fmt.Sprintf("tray-snip-%d", idx))).
				Padding(7, 8, 7, 0).Radius(8).FillWidth().AlignItems(ui.Center)
			if active {
				row.Background(p.TrayActive)
			} else if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				tickCol := ui.Transparent
				if active {
					tickCol = p.Vermilion
				}
				ui.Box(c).Size(2.5, 15).Radius(2).Background(tickCol).MarginRight(5.5)

				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, item.Title).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
					ui.Text(c, item.Template).Font(theme.MonoFont).FontSize(10).TextColor(p.TextMuted).SingleLine()
				})
			})
			if row.Clicked() {
				a.OpenSnippetModal(idx)
			}
		}
	})
}

func (a *App) renderTrayProcesses(c *ui.Context, p theme.Palette) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).PaddingX(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "活跃进程诊断").FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
			ui.Text(c, "Top 5").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextSecondary)
		})

		q := strings.ToLower(strings.TrimSpace(a.ProcessQuery))
		ui.Row(c).MarginX(6).Height(29).Padding(0, 8).Gap(5).Radius(6).
			Background(p.TrayActive).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, theme.IconSearch).FontSize(11.5).TextColor(p.TextSecondary)
			ui.TextInputBase(c.Key("proc-filter"), &a.ProcessQuery).
				Placeholder("过滤进程名或 PID...").PlaceholderColor(p.TextSecondary).Grow(1)
		})

		for i := range a.Processes {
			if i >= len(a.Processes) {
				break
			}
			idx := i
			pr := a.Processes[idx]
			if q != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("%d %s %s", pr.PID, pr.User, pr.Command)), q) {
				continue
			}
			row := ui.ButtonBase(c.Key(fmt.Sprintf("tray-proc-%d", pr.PID))).
				Padding(6, 8).Radius(7).FillWidth()
			if row.Hovered() {
				row.Background(p.VermilionSoft)
			}
			row.Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, fmt.Sprintf("#%d", pr.PID)).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
						ui.Text(c, pr.CPU).Font(theme.MonoFont).FontSize(11).FontWeight(600).TextColor(p.Live)
						ui.Text(c, pr.Mem).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextSecondary).Grow(1)
						if row.Hovered() {
							ui.Text(c, "SIGTERM").Font(theme.MonoFont).FontSize(10).FontWeight(600).TextColor(p.Vermilion)
						}
					})
					ui.Text(c, pr.Command).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary).SingleLine()
				})
			})
			if row.Clicked() {
				a.ActionBanner = fmt.Sprintf("已向 PID %d 发送优雅退出信号 SIGTERM", pr.PID)
				a.Processes = append(a.Processes[:idx], a.Processes[idx+1:]...)
			}
		}
	})
}

func (a *App) renderAnchoredTransferPopover(c *ui.Context, p theme.Palette, anchor ui.Element) {
	ui.PopoverBase(c, anchor, &a.ShowTransfers, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomRight, ui.AnchorTopRight).MarginTop(6).
			Width(374).Padding(14).Gap(10).Radius(12).
			Background(p.Dock).Border(1, p.BorderStrong)
		if p.Dark {
			panel.Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.45))
		} else {
			panel.Shadow(0, 10, 28, 0, ui.RGBA(24, 24, 27, 0.12))
		}

		panel.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "传输队列").FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				renderSegmentedPills(c, p, "xfer-tab", []string{"进行中 (2)", "已完成 (1)"}, a.TransferTab, func(idx int) {
					a.TransferTab = idx
				})
				ui.Spacer(c)
				closeBtn := ui.ButtonBase(c.Key("close-xfer")).Padding(4).Radius(5).Label("收起传输队列")
				if closeBtn.Hovered() {
					closeBtn.Background(p.Hover)
				}
				closeBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(12.5).TextColor(p.TextMuted) })
				if closeBtn.Clicked() {
					a.ShowTransfers = false
				}
			})

			for _, xf := range a.Transfers {
				if (a.TransferTab == 0 && xf.Done) || (a.TransferTab == 1 && !xf.Done) {
					continue
				}
				renderTransferRow(c, p, xf.ID, xf.Title, xf.Host, xf.Meta, xf.Progress, p.Live)
			}
		})
	})
}

func renderTransferRow(c *ui.Context, p theme.Palette, key, name, host, meta string, pct float32, barCol ui.Color) {
	ui.Column(c).Padding(10, 11).Gap(6).Radius(8).Background(p.SubSheet).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, name).Font(theme.MonoFont).FontSize(11.5).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
			ui.Text(c, "→ "+host).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).Grow(1).SingleLine()
			ui.Text(c, fmt.Sprintf("%.0f%%", pct*100)).Font(theme.MonoFont).FontSize(11).FontWeight(600).TextColor(p.TextPrimary)

			if pct < 1.0 {
				pBtn := ui.ButtonBase(c.Key(key + "-p")).Padding(3).Radius(4).Label("暂停")
				pBtn.Children(func() { ui.Icon(c, theme.IconPause).FontSize(11).TextColor(p.TextMuted) })
				xBtn := ui.ButtonBase(c.Key(key + "-x")).Padding(3).Radius(4).Label("取消")
				xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(11.5).TextColor(p.TextMuted) })
			}
		})
		renderThinTrack(c, p.BorderSubtle, barCol, pct, 3.5)
		ui.Text(c, meta).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
	})
}
