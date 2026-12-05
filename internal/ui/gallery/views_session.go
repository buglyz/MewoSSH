package gallery

import (
	"fmt"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func (a *App) renderSessionIsland(c *ui.Context, p theme.Palette) {
	ui.Column(c).Fill().Children(func() {
		// Top High-Voltage Broadcast Seal when armed
		if a.BroadcastMode {
			cnt := a.broadcastCount()
			ui.Row(c).Height(32).FillWidth().Padding(0, 16).Gap(8).
				Background(p.VermilionSoft).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Vermilion).
				AlignItems(ui.Center).
				Children(func() {
					ui.Icon(c, theme.IconBroadcast).FontSize(13.5).TextColor(p.Vermilion)
					ui.Text(c, fmt.Sprintf("群发已武装 · 指令将同步广播至 %d 台勾选主机 (%s)", cnt, a.broadcastHostList())).
						FontSize(12).FontWeight(600).TextColor(p.Vermilion).Grow(1).SingleLine()

					disarm := ui.ButtonBase(c.Key("seal-disarm")).Height(22).Padding(0, 9).Radius(5).
						Background(p.Vermilion).AlignItems(ui.Center)
					disarm.Children(func() {
						ui.Text(c, "解除群发").FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF"))
					})
					if disarm.Clicked() {
						a.BroadcastMode = false
					}
				})
		}

		// Quiet Single-Line Island Context Header (40 DIP)
		a.renderIslandContextHeader(c, p)

		// Optional Inline Terminal Find Bar (Ctrl+F)
		if a.TermFindOpen && a.StageMode != 2 {
			a.renderInlineTermFindBar(c, p)
		}

		// Main Content Stage
		ui.Column(c).Grow(1).FillWidth().Children(func() {
			switch a.StageMode {
			case 0:
				a.renderSeamlessTerminalArea(c, p)
			case 1:
				if a.SftpRightSide {
					ui.Split(c, &a.RightSplitWidth, func() {
						a.renderSeamlessTerminalArea(c, p)
					}, func() {
						a.renderCleanSftpSheet(c, p, true)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 380, SecondMin: 360, SecondMax: 620}).Fill()
				} else {
					ui.SplitVertical(c, &a.BottomDockHeight, func() {
						a.renderSeamlessTerminalArea(c, p)
					}, func() {
						a.renderCleanSftpSheet(c, p, false)
					}).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 165, SecondMax: 400}).Fill()
				}
			case 2:
				a.renderCleanDiffPane(c, p)
			}
		})

		// Reserved Bottom Floating Command Capsule Zone
		a.renderFloatingCommandCapsule(c, p)
	})
}

func (a *App) renderInlineTermFindBar(c *ui.Context, p theme.Palette) {
	ui.Row(c).Height(34).FillWidth().Padding(0, 18).Gap(8).
		Background(p.SubSheet).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
		AlignItems(ui.Center).
		Children(func() {
			ui.Icon(c, theme.IconSearch).FontSize(12.5).TextColor(p.TextMuted)
			inp := ui.TextInputBase(c.Key("term-find-input"), &a.TermFindQuery).
				Placeholder("在当前终端回滚缓冲区中查找关键字 (Enter 下一个)...").
				PlaceholderColor(p.TextMuted).Grow(1).AutoFocus().
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						a.Term1.Search(k.Text())
						a.Term1.SearchNext()
						return true
					}
					if k.Key == ui.KeyEscape {
						a.Term1.EndSearch()
						a.TermFindOpen = false
						return true
					}
					return false
				})
			if inp.Changed() {
				if strings.TrimSpace(a.TermFindQuery) == "" {
					a.Term1.EndSearch()
				} else {
					a.Term1.Search(a.TermFindQuery)
				}
			}

			prevBtn := ui.ButtonBase(c.Key("tfind-prev")).Height(23).Padding(0, 7).Radius(5).AlignItems(ui.Center)
			if prevBtn.Hovered() {
				prevBtn.Background(p.Hover)
			}
			prevBtn.Children(func() { ui.Text(c, "↑ 上一处").FontSize(11).TextColor(p.TextSecondary) })
			if prevBtn.Clicked() {
				a.Term1.SearchPrevious()
			}

			nextBtn := ui.ButtonBase(c.Key("tfind-next")).Height(23).Padding(0, 7).Radius(5).AlignItems(ui.Center)
			if nextBtn.Hovered() {
				nextBtn.Background(p.Hover)
			}
			nextBtn.Children(func() { ui.Text(c, "↓ 下一处").FontSize(11).TextColor(p.TextSecondary) })
			if nextBtn.Clicked() {
				a.Term1.SearchNext()
			}

			closeBtn := ui.ButtonBase(c.Key("tfind-close")).Padding(4).Radius(5).Label("关闭查找")
			if closeBtn.Hovered() {
				closeBtn.Background(p.Hover)
			}
			closeBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(12).TextColor(p.TextMuted) })
			if closeBtn.Clicked() {
				a.Term1.EndSearch()
				a.TermFindOpen = false
			}
		})
}

func (a *App) renderIslandContextHeader(c *ui.Context, p theme.Palette) {
	srv := a.activeServer()

	ui.Row(c).Height(40).FillWidth().Padding(0, 18).Gap(10).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
		AlignItems(ui.Center).
		Children(func() {
			if srv.Bastion != "" {
				ui.Text(c, srv.Bastion).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted)
				renderTopologyArrow(c, p.TextMuted, 18)
			}
			ui.Text(c, srv.Name).Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)

			ui.Text(c, "·").TextColor(p.TextMuted)

			a.renderInlinePathBreadcrumb(c, p)

			if a.ActionBanner != "" {
				ui.Row(c).Height(22).Padding(0, 8).Gap(5).Radius(5).Background(p.LiveSoft).AlignItems(ui.Center).Children(func() {
					ui.Text(c, a.ActionBanner).FontSize(11).TextColor(p.Live).SingleLine()
					x := ui.ButtonBase(c.Key("clr-banner")).Padding(2).Radius(3)
					x.Children(func() { ui.Icon(c, theme.IconClose).FontSize(10).TextColor(p.Live) })
					if x.Clicked() {
						a.ActionBanner = ""
					}
				})
			}

			ui.Spacer(c)

			if a.StageMode != 2 {
				findBtn := ui.ButtonBase(c.Key("hdr-find-term")).Height(26).Padding(0, 7).Gap(4).Radius(6).
					AlignItems(ui.Center).Tooltip("终端内查找 (Ctrl+F)")
				if a.TermFindOpen {
					findBtn.Background(p.RowSelect)
				} else if findBtn.Hovered() {
					findBtn.Background(p.Hover)
				}
				findBtn.Children(func() {
					ui.Icon(c, theme.IconSearch).FontSize(12).TextColor(p.TextMuted)
				})
				if findBtn.Clicked() {
					a.TermFindOpen = !a.TermFindOpen
					if !a.TermFindOpen {
						a.Term1.EndSearch()
					}
				}
			}

			if a.StageMode == 0 || (a.StageMode == 1 && !a.SftpRightSide) {
				spLabel := "双终端并排"
				if a.SplitTerminal {
					spLabel = "单终端视图"
				}
				spBtn := ui.ButtonBase(c.Key("hdr-split-term")).Height(26).Padding(0, 9).Radius(6).AlignItems(ui.Center)
				if spBtn.Hovered() {
					spBtn.Background(p.Hover)
				}
				spBtn.Children(func() {
					ui.Text(c, spLabel).FontSize(11.5).TextColor(p.TextMuted)
				})
				if spBtn.Clicked() {
					a.SplitTerminal = !a.SplitTerminal
				}
			}

			// 3-item converged Mode Switcher: 终端 · 分屏 SFTP · 配置 Diff
			ui.Row(c).Padding(2).Gap(2).Radius(8).Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
				modes := []string{"终端", "分屏 SFTP", "配置 Diff"}
				for i, m := range modes {
					idx := i
					active := a.StageMode == idx
					seg := ui.ButtonBase(c.Key(fmt.Sprintf("stage-mode-%d", idx))).
						Height(25).Padding(0, 11).Gap(5).Radius(6).AlignItems(ui.Center)
					if active {
						seg.Background(p.Dock)
					} else if seg.Hovered() {
						seg.Background(p.Hover)
					}
					seg.Children(func() {
						col := p.TextSecondary
						if active {
							col = p.TextPrimary
						}
						txt := ui.Text(c, m).FontSize(11.5).TextColor(col).SingleLine()
						if active {
							txt.FontWeight(600)
						}
						if idx == 2 && a.EditorM.EditBuf.Modified() {
							ui.Box(c).Size(5, 5).Radius(99).Background(p.Vermilion)
						}
					})
					if seg.Clicked() {
						a.StageMode = idx
					}
				}
			})
		})
}

func (a *App) renderInlinePathBreadcrumb(c *ui.Context, p theme.Palette) {
	parts := strings.Split(strings.Trim(a.CurrentCWD, "/"), "/")
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		rBtn := ui.ButtonBase(c.Key("ibc-root")).Padding(2, 3).Radius(4)
		if rBtn.Hovered() {
			rBtn.Background(p.Hover)
		}
		rBtn.Children(func() { ui.Text(c, "/").Font(theme.MonoFont).FontSize(12).TextColor(p.TextMuted) })
		if rBtn.Clicked() {
			a.CurrentCWD = "/"
		}

		built := ""
		for i, seg := range parts {
			if seg == "" {
				continue
			}
			built += "/" + seg
			target := built
			isLast := i == len(parts)-1
			if i > 0 {
				ui.Text(c, "/").Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted)
			}
			b := ui.ButtonBase(c.Key(fmt.Sprintf("ibc-%d", i))).Padding(2, 4).Radius(4)
			if b.Hovered() {
				b.Background(p.Hover)
			}
			b.Children(func() {
				col := p.TextSecondary
				if isLast {
					col = p.TextPrimary
				}
				txt := ui.Text(c, seg).Font(theme.MonoFont).FontSize(12).TextColor(col).SingleLine()
				if isLast {
					txt.FontWeight(500)
				}
			})
			if b.Clicked() {
				a.CurrentCWD = target
			}
		}
	})
}

func (a *App) renderSeamlessTerminalArea(c *ui.Context, p theme.Palette) {
	if !a.SplitTerminal {
		terminal.View(c, a.Term1).Fill().AutoFocus()
		return
	}

	ui.SplitPercent(c, &a.TermSplitPct, func() {
		ui.Column(c).Fill().Background(p.Island).Children(func() {
			ui.Row(c).Height(24).Padding(0, 18).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "01 · prod-api-01").Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
			})
			terminal.View(c, a.Term1).Grow(1).FillWidth().AutoFocus()
		})
	}, func() {
		ui.Row(c).Fill().Background(p.Island).BorderWidth(0, 0, 0, 1).BorderColor(p.BorderSubtle).Children(func() {
			ui.Column(c).Width(6).FillHeight().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(2, 24).Radius(99).Background(p.BorderStrong)
			})
			ui.Column(c).Grow(1).FillHeight().Children(func() {
				ui.Row(c).Height(24).Padding(0, 12).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "02 · prod-worker-02").Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
				})
				terminal.View(c, a.Term2).Grow(1).FillWidth()
			})
		})
	}).Fill()
}

func (a *App) renderCleanSftpSheet(c *ui.Context, p theme.Palette, rightSide bool) {
	if rightSide {
		ui.Row(c).Fill().Background(p.SubSheet).BorderWidth(0, 0, 0, 1).BorderColor(p.BorderSubtle).Children(func() {
			ui.Column(c).Width(7).FillHeight().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(2.5, 28).Radius(99).Background(p.BorderStrong)
			})
			ui.Column(c).Grow(1).FillHeight().Children(func() {
				a.renderSftpInnerContent(c, p, true)
			})
		})
		return
	}

	ui.Column(c).Fill().Background(p.SubSheet).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
		ui.Row(c).Height(6).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(28, 2.5).Radius(99).Background(p.BorderStrong)
		})
		a.renderSftpInnerContent(c, p, false)
	})
}

func (a *App) renderSftpInnerContent(c *ui.Context, p theme.Palette, rightSide bool) {
	srv := a.activeServer()

	ui.Row(c).Height(32).FillWidth().Padding(0, 12).Gap(5).AlignItems(ui.Center).Children(func() {
		upBtn := ui.ButtonBase(c.Key("sftp-up")).Height(24).Padding(0, 7).Gap(4).Radius(5).AlignItems(ui.Center).Label("上级目录")
		if upBtn.Hovered() {
			upBtn.Background(p.Hover)
		}
		upBtn.Children(func() {
			ui.Icon(c, theme.IconFolderUp).FontSize(12.5).TextColor(p.TextSecondary)
			ui.Text(c, "上级").FontSize(11.5).TextColor(p.TextSecondary)
		})
		if upBtn.Clicked() {
			a.navigateParentDir()
		}

		ui.Row(c).Gap(5).PaddingX(4).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(5, 5).Radius(99).Background(p.Live)
			syncLabel := "OSC-7 " + a.CurrentCWD
			if !rightSide {
				syncLabel = "OSC-7 同步 " + a.CurrentCWD
			}
			ui.Text(c, syncLabel).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
		})

		ui.Spacer(c)

		a.renderQuietActionBtn(c, p, "sf-up", theme.IconUpload, "上传", func() { a.ShowTransfers = true })
		a.renderQuietActionBtn(c, p, "sf-dn", theme.IconDownload, "下载", func() { a.ShowTransfers = true })
		if !rightSide {
			a.renderQuietActionBtn(c, p, "sf-rf", theme.IconRefresh, "", func() {})
		}

		dualBtn := ui.ButtonBase(c.Key("sf-dual")).Height(24).Padding(0, 8).Radius(5).AlignItems(ui.Center).
			Tooltip("切换本机与远端双栏对照")
		if a.DualPaneSFTP && !rightSide {
			dualBtn.Background(p.RowSelect)
		} else if dualBtn.Hovered() {
			dualBtn.Background(p.Hover)
		}
		dualBtn.Children(func() {
			ui.Text(c, "本地对照").FontSize(11.5).TextColor(p.TextSecondary)
		})
		if dualBtn.Clicked() {
			if rightSide {
				a.SftpRightSide = false
				a.DualPaneSFTP = true
			} else {
				a.DualPaneSFTP = !a.DualPaneSFTP
			}
		}

		posIcon := theme.IconSplitRight
		posTip := "停靠至右侧对开"
		if rightSide {
			posIcon = theme.IconDockBottom
			posTip = "停靠至底部叠层"
		}
		posBtn := ui.ButtonBase(c.Key("sf-pos")).Padding(5).Radius(5).Label(posTip).Tooltip(posTip)
		if posBtn.Hovered() {
			posBtn.Background(p.Hover)
		}
		posBtn.Children(func() { ui.Icon(c, posIcon).FontSize(13).TextColor(p.TextSecondary) })
		if posBtn.Clicked() {
			a.SftpRightSide = !a.SftpRightSide
		}
	})

	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Padding(0, 8, 6, 6).Gap(10).Children(func() {
		if a.DualPaneSFTP && !rightSide {
			ui.Column(c).Grow(1).FillHeight().Children(func() {
				a.renderBorderlessFileList(c, p, "本机  L:\\MewoSSH\\deploy", a.LocalList, false)
			})
			ui.Box(c).Width(1).FillHeight().Background(p.BorderSubtle)
		}
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			a.renderBorderlessFileList(c, p, "远端  "+srv.Name, a.RemoteList, true)
		})
	})
}

func (a *App) renderBorderlessFileList(c *ui.Context, p theme.Palette, caption string, items []SftpItem, isRemote bool) {
	ui.Row(c).Height(22).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, caption).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1).SingleLine()
		ui.Text(c, "大小").Width(64).FontSize(10.5).TextColor(p.TextMuted)
		ui.Text(c, "权限").Width(80).FontSize(10.5).TextColor(p.TextMuted)
		ui.Text(c, "更新").Width(44).FontSize(10.5).TextColor(p.TextMuted)
	})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			for i := range items {
				idx := i
				item := &items[idx]
				selected := isRemote && a.SelectedFile == item.Name
				row := ui.ButtonBase(c.Key(fmt.Sprintf("bfile-%v-%d", isRemote, idx))).
					Height(29).Padding(0, 10).Gap(8).Radius(7).FillWidth().AlignItems(ui.Center)
				if selected {
					row.Background(p.RowSelect)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ic := theme.IconFile
					icCol := p.TextMuted
					nameCol := p.TextPrimary
					if item.IsParent {
						ic = theme.IconFolderUp
						nameCol = p.TextSecondary
					} else if item.IsDir {
						ic = theme.IconFolder
						icCol = p.TextSecondary
					} else if item.IsCode {
						ic = theme.IconFileCode
						icCol = p.TextPrimary
					} else if item.IsExec {
						ic = theme.IconZap
						icCol = p.Live
					}
					ui.Icon(c, ic).FontSize(13).TextColor(icCol)
					ui.Text(c, item.Name).Font(theme.MonoFont).FontSize(12).TextColor(nameCol).Grow(1).SingleLine()

					if isRemote && item.IsCode && selected {
						ui.Text(c, "编辑 Diff →").FontSize(11).FontWeight(500).TextColor(p.TextPrimary).MarginRight(4)
					}

					ui.Text(c, item.Size).Width(64).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
					ui.Text(c, item.Perm).Width(80).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
					ui.Text(c, item.Modified).Width(44).FontSize(11).TextColor(p.TextMuted).SingleLine()
				})

				// Native Right-Click Context Menu on Remote SFTP Rows (chmod, edit, cd, download)
				if isRemote && !item.IsParent {
					cm := ui.ContextMenuBase(c, row, &a.RemoteList[idx].MenuOpen)
					cm.Popup(func(panel ui.Element) {
						panel.Width(208).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong)
						if p.Dark {
							panel.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.45))
						} else {
							panel.Shadow(0, 8, 24, 0, ui.RGBA(24, 24, 27, 0.12))
						}
						panel.Children(func() {
							if item.IsDir {
								renderContextMenuItem(c, cm, p, theme.IconTerminal, "在终端 cd 进入此目录", "", false, func() {
									nextDir := strings.TrimRight(a.CurrentCWD, "/") + "/" + item.Name
									a.CurrentCWD = nextDir
									a.dispatchCommand("cd " + nextDir)
								})
							} else {
								renderContextMenuItem(c, cm, p, theme.IconFileCode, "在线编辑与对比 Diff", "Enter", false, func() {
									a.SelectedFile = item.Name
									a.StageMode = 2
								})
								renderContextMenuItem(c, cm, p, theme.IconDownload, "下载至本机目录", "", false, func() {
									a.ShowTransfers = true
								})
							}
							renderContextMenuItem(c, cm, p, theme.IconEdit, fmt.Sprintf("修改权限 chmod (%04o)...", item.Octal), "", false, func() {
								a.OpenChmodModal(idx)
							})
							renderContextMenuItem(c, cm, p, theme.IconCopy, "复制远端完整路径", "", false, func() {
								a.ActionBanner = "已复制路径：" + strings.TrimRight(a.CurrentCWD, "/") + "/" + item.Name
							})
						})
					})
				}

				if row.Clicked() && isRemote {
					if item.IsParent {
						a.navigateParentDir()
					} else {
						a.SelectedFile = item.Name
						if item.IsCode {
							a.StageMode = 2
						}
					}
				}
			}
		})
	})
}

// Helper method is avoided; attach ContextMenuBase directly when isRemote!
func (a *App) renderCleanDiffPane(c *ui.Context, p theme.Palette) {
	ed := a.EditorM
	ui.Column(c).Fill().Background(p.Island).Children(func() {
		ui.Row(c).Height(38).FillWidth().Padding(0, 18).Gap(10).
			BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
			AlignItems(ui.Center).
			Children(func() {
				backBtn := ui.ButtonBase(c.Key("diff-back")).Height(25).Padding(0, 8).Radius(6).AlignItems(ui.Center)
				if backBtn.Hovered() {
					backBtn.Background(p.Hover)
				}
				backBtn.Children(func() {
					ui.Text(c, "← 分屏 SFTP").FontSize(11.5).TextColor(p.TextSecondary)
				})
				if backBtn.Clicked() {
					a.StageMode = 1
				}

				ui.Box(c).Size(1, 13).Background(p.BorderSubtle)

				ui.Icon(c, theme.IconFileCode).FontSize(13.5).TextColor(p.TextPrimary)
				ui.Text(c, "api-gateway.conf").Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(c, ed.Encoding+" · "+ed.ModePerm+" · 远端内存原子写回").Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)

				if a.SavedToast != "" {
					ui.Text(c, "· "+a.SavedToast).FontSize(11.5).FontWeight(500).TextColor(p.Live).SingleLine()
				}

				ui.Spacer(c)

				ui.Text(c, "变更前 (远端基线)  ⇄  变更后 (待写回)").FontSize(11).TextColor(p.TextMuted).MarginRight(6)

				modeLabel := "切换纯编辑"
				if !ed.ShowDiff {
					modeLabel = "切换双栏对比"
				}
				mBtn := ui.ButtonBase(c.Key("diff-switch")).Height(26).Padding(0, 10).Radius(6).
					Border(1, p.BorderSubtle).AlignItems(ui.Center)
				if mBtn.Hovered() {
					mBtn.Background(p.Hover)
				}
				mBtn.Children(func() {
					ui.Text(c, modeLabel).FontSize(11.5).TextColor(p.TextSecondary)
				})
				if mBtn.Clicked() {
					ed.ShowDiff = !ed.ShowDiff
				}

				saveBtn := ui.ButtonBase(c.Key("diff-save")).Height(26).Padding(0, 13).Radius(6).
					Background(p.InvertBg).AlignItems(ui.Center)
				saveBtn.Children(func() {
					ui.Text(c, "保存并写回").FontSize(11.5).FontWeight(600).TextColor(p.InvertFg)
				})
				if saveBtn.Clicked() {
					ed.EditBuf.MarkSaved()
					a.SavedToast = "已原子写回远端"
				}
			})

		if ed.ShowDiff {
			editor.DiffView(c, ed.Diff).Grow(1).FillWidth()
		} else {
			editor.View(c, ed.Editor).Grow(1).FillWidth()
		}
	})
}

func (a *App) renderFloatingCommandCapsule(c *ui.Context, p theme.Palette) {
	trimmed := strings.TrimSpace(a.CommandInput)
	hasCmd := trimmed != ""
	cnt := a.broadcastCount()

	ui.Row(c).Height(50).FillWidth().Padding(4, 18, 10, 18).Background(p.Island).AlignItems(ui.Center).Children(func() {
		capBorder := p.BorderStrong
		if a.BroadcastMode {
			capBorder = p.Vermilion
		}

		capsule := ui.Row(c).Grow(1).Height(36).Padding(0, 12).Gap(10).Radius(10).
			Background(p.Dock).Border(1, capBorder).AlignItems(ui.Center)
		if p.Dark {
			capsule.Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.22))
		} else {
			capsule.Shadow(0, 3, 10, 0, ui.RGBA(24, 24, 27, 0.05))
		}

		capsule.Children(func() {
			sigilCol := p.TextMuted
			if a.BroadcastMode {
				sigilCol = p.Vermilion
			}
			ui.Text(c, "❯").Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(sigilCol)

			ph := "输入快捷命令发送至当前会话..."
			if a.BroadcastMode {
				ph = fmt.Sprintf("输入群发指令，同步广播至已勾选的 %d 台主机...", cnt)
			}
			ui.TextInputBase(c.Key("island-cmd-input"), &a.CommandInput).
				Placeholder(ph).PlaceholderColor(p.TextMuted).Grow(1).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						cmd := strings.TrimSpace(k.Text())
						if cmd != "" {
							a.dispatchCommand(cmd)
							k.SetText("")
						}
						return true
					}
					return false
				})

			for i, sn := range []string{"ls -la", "df -h", "nginx -t"} {
				cmd := sn
				chip := ui.ButtonBase(c.Key(fmt.Sprintf("dock-snip-%d", i))).Height(22).Padding(0, 8).Radius(5).
					Background(p.SubSheet).AlignItems(ui.Center)
				if chip.Hovered() {
					chip.Background(p.RowSelect)
				}
				chip.Children(func() {
					ui.Text(c, cmd).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
				})
				if chip.Clicked() {
					a.dispatchCommand(cmd)
				}
			}

			// Snippet parameter modal trigger
			snipTrigger := ui.ButtonBase(c.Key("dock-param-snip")).Height(22).Padding(0, 7).Gap(4).Radius(5).
				AlignItems(ui.Center).Tooltip("打开参数化快捷片段库")
			if snipTrigger.Hovered() {
				snipTrigger.Background(p.Hover)
			}
			snipTrigger.Children(func() {
				ui.Icon(c, theme.IconSnippet).FontSize(11.5).TextColor(p.TextSecondary)
				ui.Text(c, "模板").FontSize(11).TextColor(p.TextSecondary)
			})
			if snipTrigger.Clicked() {
				a.OpenSnippetModal(0)
			}

			ui.Box(c).Size(1, 14).Background(p.BorderSubtle)

			bcBtn := ui.ButtonBase(c.Key("dock-bc-toggle")).Height(24).Padding(0, 9).Gap(5).Radius(6).AlignItems(ui.Center)
			if a.BroadcastMode {
				bcBtn.Background(p.VermilionSoft)
			} else if bcBtn.Hovered() {
				bcBtn.Background(p.Hover)
			}
			bcBtn.Children(func() {
				col := p.TextSecondary
				label := "群发"
				if a.BroadcastMode {
					col = p.Vermilion
					label = fmt.Sprintf("群发中 · %d 台", cnt)
				}
				ui.Icon(c, theme.IconBroadcast).FontSize(12.5).TextColor(col)
				ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(col)
			})
			if bcBtn.Clicked() {
				a.BroadcastMode = !a.BroadcastMode
				if a.BroadcastMode {
					a.SplitTerminal = true
				}
			}

			if hasCmd {
				subBtn := ui.ButtonBase(c.Key("dock-submit")).Height(24).Padding(0, 10).Radius(6).AlignItems(ui.Center)
				fg := p.InvertFg
				label := "发送"
				if a.BroadcastMode {
					subBtn.Background(p.Vermilion)
					fg = ui.Hex("#FFFFFF")
					label = "立即广播"
				} else {
					subBtn.Background(p.InvertBg)
				}
				subBtn.Children(func() {
					ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg)
				})
				if subBtn.Clicked() {
					a.dispatchCommand(trimmed)
					a.CommandInput = ""
				}
			}
		})
	})
}
