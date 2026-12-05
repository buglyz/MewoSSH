package gallery

import (
	"fmt"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func (a *App) renderAllModals(c *ui.Context, p theme.Palette) {
	if a.CmdPaletteOpen {
		a.renderCommandPaletteModal(c, p)
	}
	if a.HostModalOpen {
		a.renderHostFormModal(c, p)
	}
	if a.HostKeyModalOpen {
		a.renderHostKeySecurityModal(c, p)
	}
	if a.SnippetModalOpen {
		a.renderSnippetPreviewModal(c, p)
	}
	if a.ImportModalOpen {
		a.renderSSHConfigImportModal(c, p)
	}
	if a.KeyGenModalOpen {
		a.renderKeyGenModal(c, p)
	}
	if a.ChmodModalOpen {
		a.renderChmodModal(c, p)
	}
}

// UI-OV-06: Global Command Palette (Ctrl+K) — unified segmented filter & restrained color tokens
func (a *App) renderCommandPaletteModal(c *ui.Context, p theme.Palette) {
	items := a.BuildPaletteItems()
	if a.CmdPaletteCursor >= len(items) {
		a.CmdPaletteCursor = max(0, len(items)-1)
	}

	renderModalShell(c, p, &a.CmdPaletteOpen, 560, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 16).Gap(10).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				AlignItems(ui.Center).
				Children(func() {
					ui.Icon(c, theme.IconSearch).FontSize(14.5).TextColor(p.TextSecondary)
					ui.TextInputBase(c.Key("cmdp-input"), &a.CmdPaletteQuery).
						Placeholder("搜索主机 (@)、快捷片段 (#)、端口隧道 (:)、或系统指令 (>)...").
						PlaceholderColor(p.TextMuted).Grow(1).AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyDown:
								if a.CmdPaletteCursor+1 < len(items) {
									a.CmdPaletteCursor++
								}
								return true
							case ui.KeyUp:
								if a.CmdPaletteCursor > 0 {
									a.CmdPaletteCursor--
								}
								return true
							case ui.KeyEnter:
								if a.CmdPaletteCursor >= 0 && a.CmdPaletteCursor < len(items) {
									fn := items[a.CmdPaletteCursor].Run
									a.CmdPaletteOpen = false
									a.CmdPaletteQuery = ""
									if fn != nil {
										fn()
									}
								}
								return true
							}
							return false
						})
					ui.Text(c, "ESC").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted)
				})

			// Standard Unified Segmented Pill Bar
			ui.Row(c).Padding(8, 14).Background(p.Island).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).
				Children(func() {
					tags := []string{"", "@", "#", ":", ">"}
					labels := []string{"全部", "@ 主机", "# 片段", ": 隧道", "> 指令"}
					activeIdx := 0
					trimmed := strings.TrimSpace(a.CmdPaletteQuery)
					for i, tg := range tags {
						if tg != "" && strings.HasPrefix(trimmed, tg) {
							activeIdx = i
						}
					}
					renderSegmentedPills(c, p, "cp-seg", labels, activeIdx, func(idx int) {
						a.CmdPaletteQuery = tags[idx]
						a.CmdPaletteCursor = 0
					})
				})

			ui.Scroll(c).MaxHeight(340).FillWidth().Children(func() {
				ui.Column(c).Padding(6).Gap(2).FillWidth().Children(func() {
					limit := min(len(items), 12)
					for i := 0; i < limit; i++ {
						idx := i
						it := items[idx]
						sel := a.CmdPaletteCursor == idx
						row := ui.ButtonBase(c.Key(fmt.Sprintf("cp-item-%d", idx))).
							Height(40).Padding(0, 11).Gap(10).Radius(8).FillWidth().AlignItems(ui.Center)
						if sel {
							row.Background(p.RowSelect)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							// Restrained muted category badge (Jade reserved strictly for live online indicators!)
							ui.Text(c, it.Kind).Width(34).FontSize(10.5).FontWeight(500).TextColor(p.TextMuted)
							ui.Column(c).Grow(1).Gap(1).Children(func() {
								ui.Text(c, it.Title).FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
								ui.Text(c, it.Subtitle).Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
							})
							scCol := p.TextMuted
							if it.Shortcut == "运行中" {
								scCol = p.Live
							}
							ui.Text(c, it.Shortcut).Font(theme.MonoFont).FontSize(11).TextColor(scCol)
						})
						if row.Clicked() {
							fn := it.Run
							a.CmdPaletteOpen = false
							a.CmdPaletteQuery = ""
							if fn != nil {
								fn()
							}
						}
					}
					if len(items) == 0 {
						ui.Row(c).Height(64).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "未匹配到指令或主机").FontSize(12).TextColor(p.TextMuted)
						})
					}
				})
			})
		})
	})
}

// UI-OV-01: 4-Tab New / Edit Host Modal (Standard Segmented Slot + Selector Affordances)
func (a *App) renderHostFormModal(c *ui.Context, p theme.Palette) {
	title := "新建 SSH 主机资产"
	if a.HostDraft.EditingIdx >= 0 {
		title = "编辑主机配置 · " + a.HostDraft.Name
	}

	renderModalShell(c, p, &a.HostModalOpen, 580, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(50).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := ui.ButtonBase(c.Key("hm-close")).Padding(5).Radius(6)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13.5).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.HostModalOpen = false
					}
				})

			ui.Row(c).Padding(14, 20, 4, 20).Children(func() {
				renderSegmentedPills(c, p, "host-form-tab", []string{
					"基础与认证",
					"跳板与代理",
					"环境与保活",
					"安全与 MCP",
				}, a.HostDraft.Tab, func(idx int) { a.HostDraft.Tab = idx })
			})

			ui.Column(c).Padding(14, 20).Gap(13).FillWidth().Children(func() {
				switch a.HostDraft.Tab {
				case 0:
					ui.Row(c).Gap(12).FillWidth().Children(func() {
						ui.Column(c).Grow(2).Children(func() {
							renderFormInputRow(c, p, "hf-name", "显示别名", "如 prod-api-01", &a.HostDraft.Name, true)
						})
						// Group selector with explicit cycle chevron affordance
						ui.Column(c).Grow(1).Gap(5).Children(func() {
							ui.Text(c, "所属资产分组").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
							grpBtn := ui.ButtonBase(c.Key("hf-grp-sel")).Height(36).Padding(0, 11).Radius(8).
								Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center)
							if grpBtn.Hovered() {
								grpBtn.Background(p.Hover)
							}
							grpBtn.Children(func() {
								ui.Text(c, a.HostDraft.Group).FontSize(12.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
								ui.Text(c, "▾").FontSize(11).TextColor(p.TextMuted)
							})
							if grpBtn.Clicked() {
								groups := []string{"生产核心", "边缘跳板", "预发环境"}
								next := groups[0]
								for i, g := range groups {
									if g == a.HostDraft.Group {
										next = groups[(i+1)%len(groups)]
										break
									}
								}
								a.HostDraft.Group = next
							}
						})
					})

					ui.Row(c).Gap(12).FillWidth().Children(func() {
						ui.Column(c).Grow(3).Children(func() {
							renderFormInputRow(c, p, "hf-host", "主机 IP 或域名", "10.24.0.44", &a.HostDraft.Host, true)
						})
						ui.Column(c).Width(92).Children(func() {
							renderFormInputRow(c, p, "hf-port", "SSH 端口", "22", &a.HostDraft.Port, true)
						})
						ui.Column(c).Width(124).Children(func() {
							renderFormInputRow(c, p, "hf-user", "登录账号", "ops", &a.HostDraft.User, true)
						})
					})

					ui.Column(c).Gap(6).FillWidth().Children(func() {
						ui.Text(c, "首选身份认证方式").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
						renderSegmentedPills(c, p, "hf-auth", []string{"Vault 托管密钥", "密码 + 自动 TOTP", "本机 SSH Agent"}, a.HostDraft.AuthType, func(idx int) {
							a.HostDraft.AuthType = idx
						})
					})

					// Interactive Key Selector (replaces static slogan with real key switcher!)
					keyBtn := ui.ButtonBase(c.Key("hf-key-pick")).Height(38).Padding(0, 12).Radius(8).
						Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center)
					if keyBtn.Hovered() {
						keyBtn.Background(p.Hover)
					}
					keyBtn.Children(func() {
						ui.Icon(c, theme.IconKey).FontSize(13).TextColor(p.TextSecondary).MarginRight(8)
						ui.Text(c, "绑定私钥："+a.HostDraft.KeyName).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextPrimary).Grow(1).SingleLine()
						ui.Text(c, "更换密钥 ▾").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
					})
					if keyBtn.Clicked() && len(a.SSHKeys) > 0 {
						next := a.SSHKeys[0].Name
						for i, k := range a.SSHKeys {
							if k.Name == a.HostDraft.KeyName {
								next = a.SSHKeys[(i+1)%len(a.SSHKeys)].Name
								break
							}
						}
						a.HostDraft.KeyName = next
					}

				case 1:
					renderFormInputRow(c, p, "hf-jump", "前置跳板机 (ProxyJump 多跳链)", "hk-bastion 或留空直连", &a.HostDraft.Bastion, true)
					renderFormInputRow(c, p, "hf-proxy", "出站 SOCKS5 / HTTP 代理", "直连 (不使用代理)", &a.HostDraft.Proxy, false)
					ui.Row(c).Padding(12, 14).Radius(9).Background(p.SubSheet).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "链路预览：").FontSize(11.5).TextColor(p.TextMuted)
						ui.Text(c, "本机").FontSize(11.5).TextColor(p.TextSecondary)
						if a.HostDraft.Bastion != "" && a.HostDraft.Bastion != "直连 (无跳板机)" {
							renderTopologyArrow(c, p.TextMuted, 18)
							ui.Text(c, a.HostDraft.Bastion).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextPrimary)
						}
						renderTopologyArrow(c, p.Live, 18)
						ui.Text(c, a.HostDraft.Host+":"+a.HostDraft.Port).Font(theme.MonoFont).FontSize(11.5).TextColor(p.Live)
					})

				case 2:
					renderFormInputRow(c, p, "hf-dir", "连接后默认远端目录", "/etc/nginx/conf.d", &a.HostDraft.InitDir, true)
					ui.Row(c).Padding(12, 14).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "启用 SSH KeepAlive 心跳保活 (15s)").FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, "防止 NAT 网关空闲切断会话").FontSize(11).TextColor(p.TextMuted)
						})
						b := ui.ButtonBase(c.Key("hf-ka")).Padding(4)
						b.Children(func() { renderMicroPillSwitch(c, p, a.HostDraft.KeepAlive) })
						if b.Clicked() {
							a.HostDraft.KeepAlive = !a.HostDraft.KeepAlive
						}
					})

				case 3:
					ui.Row(c).Padding(12, 14).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "单次握手自动注入 6 位 TOTP 动态码").FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, "认证失败立即回退手动输入").FontSize(11).TextColor(p.TextMuted)
						})
						b := ui.ButtonBase(c.Key("hf-totp")).Padding(4)
						b.Children(func() { renderMicroPillSwitch(c, p, a.HostDraft.AutoTOTP) })
						if b.Clicked() {
							a.HostDraft.AutoTOTP = !a.HostDraft.AutoTOTP
						}
					})

					ui.Row(c).Padding(12, 14).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "允许本地 MCP Server 访问此主机").FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, "所有工具调用均记入本地审计日志").FontSize(11).TextColor(p.TextMuted)
						})
						b := ui.ButtonBase(c.Key("hf-mcp")).Padding(4)
						b.Children(func() { renderMicroPillSwitch(c, p, a.HostDraft.AllowMCP) })
						if b.Clicked() {
							a.HostDraft.AllowMCP = !a.HostDraft.AllowMCP
						}
					})
				}
			})

			ui.Row(c).Height(54).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				AlignItems(ui.Center).
				Children(func() {
					testBtn := ui.ButtonBase(c.Key("hf-test")).Height(32).Padding(0, 12).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center)
					if testBtn.Hovered() {
						testBtn.Background(p.Hover)
					}
					testBtn.Children(func() {
						ui.Text(c, "测试握手").FontSize(12).TextColor(p.TextPrimary)
					})
					if testBtn.Clicked() {
						a.HostDraft.TestOK = true
						a.HostDraft.TestStatus = "✓ 握手就绪 · SSH-2.0-OpenSSH_9.6 (19ms)"
					}

					if a.HostDraft.TestStatus != "" {
						col := p.Vermilion
						if a.HostDraft.TestOK {
							col = p.Live
						}
						ui.Text(c, a.HostDraft.TestStatus).Font(theme.MonoFont).FontSize(11).TextColor(col).SingleLine()
					}

					ui.Spacer(c)

					cancelBtn := ui.ButtonBase(c.Key("hf-cancel")).Height(32).Padding(0, 13).Radius(7).AlignItems(ui.Center)
					if cancelBtn.Hovered() {
						cancelBtn.Background(p.Hover)
					}
					cancelBtn.Children(func() { ui.Text(c, "取消").FontSize(12).TextColor(p.TextSecondary) })
					if cancelBtn.Clicked() {
						a.HostModalOpen = false
					}

					saveBtn := ui.ButtonBase(c.Key("hf-save")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					saveBtn.Children(func() {
						ui.Text(c, "保存主机").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if saveBtn.Clicked() {
						a.SaveHostDraft()
					}
				})
		})
	})
}

// UI-OV-02: Authentic Host Key Security Modal (Zero prototype mode-switch leak, zero double red border!)
func (a *App) renderHostKeySecurityModal(c *ui.Context, p theme.Palette) {
	renderModalShell(c, p, &a.HostKeyModalOpen, 540, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ic := theme.IconShield
					col := p.Live
					heading := "首次连接主机 · TOFU 指纹确认"
					if a.HostKeyMismatch {
						ic = theme.IconAlert
						col = p.Vermilion
						heading = "安全阻断 · 远端主机公钥指纹发生变更"
					}
					ui.Icon(c, ic).FontSize(15).TextColor(col).MarginRight(8)
					ui.Text(c, heading).FontSize(14).FontWeight(600).TextColor(col).Grow(1)

					xBtn := ui.ButtonBase(c.Key("hk-close")).Padding(4).Radius(5)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.HostKeyModalOpen = false
					}
				})

			if a.HostKeyMismatch {
				ui.Column(c).Padding(18, 20).Gap(12).FillWidth().Children(func() {
					ui.Text(c, "staging-k8s-03 (192.168.50.33:22) 返回的 Ed25519 主机公钥与本地 known_hosts 记录不一致，连接已被自动阻断。请确认服务器是否刚刚重装系统，警惕中间人劫持风险。").
						FontSize(12).TextColor(p.TextSecondary)

					ui.Column(c).Padding(11, 14).Gap(3).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(c, "本地已信任指纹 (2026-11-29 记录)").FontSize(11).TextColor(p.TextMuted)
						ui.Text(c, "SHA256:7xL4nQ8pM2kR9vW5tB3cF6hJ1yD0sA4eG8uI3oP6nTy").Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary)
					})
					ui.Column(c).Padding(11, 14).Gap(3).Radius(8).Background(p.VermilionSoft).Border(1, p.Vermilion).Children(func() {
						ui.Text(c, "本次握手收到的异常新指纹").FontSize(11).FontWeight(600).TextColor(p.Vermilion)
						ui.Text(c, "SHA256:0zM9kP1vR4qL8nW2tB7cF5hJ3yD6sA1eG4uI9oP2wXz").Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.Vermilion)
					})

					ackRow := ui.ButtonBase(c.Key("hk-ack-check")).Padding(8, 10).Gap(9).Radius(7).FillWidth().AlignItems(ui.Center)
					if ackRow.Hovered() {
						ackRow.Background(p.Hover)
					}
					ackRow.Children(func() {
						renderBroadcastCheckbox(c, p, a.HostKeyRiskAck)
						ui.Text(c, "我已核实该主机确系重装或密钥轮换，确认覆盖旧指纹").
							FontSize(11.5).TextColor(p.TextPrimary)
					})
					if ackRow.Clicked() {
						a.HostKeyRiskAck = !a.HostKeyRiskAck
					}
				})

				ui.Row(c).Height(54).Padding(0, 20).Gap(10).
					BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
					Justify(ui.End).AlignItems(ui.Center).
					Children(func() {
						updBtn := ui.ButtonBase(c.Key("hk-force-upd")).Height(32).Padding(0, 13).Radius(7).
							AlignItems(ui.Center).Disabled(!a.HostKeyRiskAck)
						if a.HostKeyRiskAck {
							updBtn.Background(p.Vermilion)
						} else {
							updBtn.Background(p.SubSheet)
						}
						updBtn.Children(func() {
							fg := p.TextMuted
							if a.HostKeyRiskAck {
								fg = ui.Hex("#FFFFFF")
							}
							ui.Text(c, "更新指纹并继续").FontSize(12).FontWeight(600).TextColor(fg)
						})
						if updBtn.Clicked() && a.HostKeyRiskAck {
							for i := range a.KnownHosts {
								if a.KnownHosts[i].Mismatch {
									a.KnownHosts[i].Mismatch = false
									a.KnownHosts[i].Status = "已更新 · TOFU"
								}
							}
							a.HostKeyModalOpen = false
							a.ActionBanner = "已更新 staging-k8s-03 主机指纹记录"
						}

						safeBtn := ui.ButtonBase(c.Key("hk-safe-abort")).Height(32).Padding(0, 16).Radius(7).
							Background(p.InvertBg).AlignItems(ui.Center).AutoFocus()
						safeBtn.Children(func() {
							ui.Text(c, "立即断开连接").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if safeBtn.Clicked() {
							a.HostKeyModalOpen = false
						}
					})
			} else {
				ui.Column(c).Padding(18, 20).Gap(12).FillWidth().Children(func() {
					ui.Text(c, "请核对目标主机提供的 Ed25519 公钥摘要，确认无误后加入本地 known_hosts：").
						FontSize(12).TextColor(p.TextSecondary)
					ui.Column(c).Padding(12, 14).Gap(4).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(c, "ssh-ed25519 · 256-bit").Font(theme.MonoFont).FontSize(11.5).TextColor(p.Live)
						ui.Text(c, "SHA256:5nK8mP2vR9qL4xW7tB1cF6hJ3yD0sA8eG2uI5oP9kQa").Font(theme.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
					})
				})

				ui.Row(c).Height(54).Padding(0, 20).Gap(10).
					BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
					Justify(ui.End).AlignItems(ui.Center).
					Children(func() {
						cBtn := ui.ButtonBase(c.Key("hk-tofu-cancel")).Height(32).Padding(0, 13).Radius(7).AlignItems(ui.Center)
						cBtn.Children(func() { ui.Text(c, "取消").FontSize(12).TextColor(p.TextSecondary) })
						if cBtn.Clicked() {
							a.HostKeyModalOpen = false
						}

						onceBtn := ui.ButtonBase(c.Key("hk-tofu-once")).Height(32).Padding(0, 13).Radius(7).
							Border(1, p.BorderStrong).AlignItems(ui.Center)
						onceBtn.Children(func() { ui.Text(c, "仅本次连接").FontSize(12).TextColor(p.TextPrimary) })
						if onceBtn.Clicked() {
							a.HostKeyModalOpen = false
						}

						okBtn := ui.ButtonBase(c.Key("hk-tofu-save")).Height(32).Padding(0, 16).Radius(7).
							Background(p.InvertBg).AlignItems(ui.Center).AutoFocus()
						okBtn.Children(func() {
							ui.Text(c, "信任并连接").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if okBtn.Clicked() {
							a.HostKeyModalOpen = false
							a.ActiveTab = 1
						}
					})
			}
		})
	})
}

// UI-OV-09: Parameterized Snippet Execution Preview Modal (Focused single-snippet scope, zero misplaced library tabs!)
func (a *App) renderSnippetPreviewModal(c *ui.Context, p theme.Palette) {
	if a.ActiveSnippetIdx < 0 || a.ActiveSnippetIdx >= len(a.Snippets) {
		a.SnippetModalOpen = false
		return
	}
	sn := a.Snippets[a.ActiveSnippetIdx]
	rendered := a.RenderedSnippetCommand()

	renderModalShell(c, p, &a.SnippetModalOpen, 520, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Icon(c, theme.IconSnippet).FontSize(14).TextColor(p.TextSecondary).MarginRight(8)
					ui.Text(c, sn.Title).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
					ui.Text(c, "· "+sn.Category).FontSize(12).TextColor(p.TextMuted).MarginLeft(6).Grow(1)
					xBtn := ui.ButtonBase(c.Key("snip-close")).Padding(4).Radius(5)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.SnippetModalOpen = false
					}
				})

			ui.Column(c).Padding(16, 20).Gap(13).FillWidth().Children(func() {
				for i := 0; i < len(sn.Vars) && i < 2; i++ {
					idx := i
					v := sn.Vars[idx]
					renderFormInputRow(c, p, fmt.Sprintf("snip-var-%d", idx),
						fmt.Sprintf("参数 {{%s}} · %s", v.Key, v.Label), v.Default, &a.SnippetVarInputs[idx], true)
				}

				ui.Column(c).Gap(5).FillWidth().Children(func() {
					ui.Text(c, "合成后的完整 Shell 命令").FontSize(11.5).FontWeight(500).TextColor(p.TextMuted)
					ui.Column(c).Padding(12, 14).Radius(8).Background(p.SubSheet).Children(func() {
						ui.Text(c, rendered).Font(theme.MonoFont).FontSize(12).TextColor(p.Live)
					})
				})
			})

			ui.Row(c).Height(52).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					fillBtn := ui.ButtonBase(c.Key("snip-fill")).Height(32).Padding(0, 13).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center)
					fillBtn.Children(func() { ui.Text(c, "填入命令栏").FontSize(12).TextColor(p.TextPrimary) })
					if fillBtn.Clicked() {
						a.CommandInput = rendered
						a.ActiveTab = max(1, a.ActiveTab)
						a.SnippetModalOpen = false
					}

					runBtn := ui.ButtonBase(c.Key("snip-exec")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					runBtn.Children(func() {
						ui.Text(c, "立即发送执行").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if runBtn.Clicked() {
						a.ActiveTab = max(1, a.ActiveTab)
						a.dispatchCommand(rendered)
						a.SnippetModalOpen = false
					}
				})
		})
	})
}

// UI-OV-11: ~/.ssh/config Dry-Run Import Preview Modal
func (a *App) renderSSHConfigImportModal(c *ui.Context, p theme.Palette) {
	renderModalShell(c, p, &a.ImportModalOpen, 540, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(c, "导入预览 ~/.ssh/config").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := ui.ButtonBase(c.Key("imp-close")).Padding(4).Radius(5)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.ImportModalOpen = false
					}
				})

			ui.Column(c).Padding(16, 20).Gap(8).FillWidth().Children(func() {
				ui.Text(c, "已识别 Host 节点与 ProxyJump 跳板关系（通配规则 Host * 已忽略）：").
					FontSize(12).TextColor(p.TextSecondary)

				for i := range a.ImportItems {
					idx := i
					it := &a.ImportItems[idx]
					row := ui.ButtonBase(c.Key(fmt.Sprintf("imp-row-%d", idx))).
						Height(42).Padding(0, 12).Gap(10).Radius(8).
						Background(p.SubSheet).FillWidth().AlignItems(ui.Center)
					row.Children(func() {
						renderBroadcastCheckbox(c, p, it.Selected)
						ui.Text(c, it.Alias).Width(148).Font(theme.MonoFont).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
						ui.Text(c, RedactText(it.Endpoint, a.PrivacyMask)).Grow(1).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
						ui.Text(c, it.Jump).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
					})
					if row.Clicked() {
						it.Selected = !it.Selected
					}
				}
			})

			ui.Row(c).Height(52).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					cBtn := ui.ButtonBase(c.Key("imp-cancel")).Height(32).Padding(0, 13).Radius(7).AlignItems(ui.Center)
					cBtn.Children(func() { ui.Text(c, "取消").FontSize(12).TextColor(p.TextSecondary) })
					if cBtn.Clicked() {
						a.ImportModalOpen = false
					}

					okBtn := ui.ButtonBase(c.Key("imp-confirm")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					okBtn.Children(func() {
						ui.Text(c, "导入所选主机").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if okBtn.Clicked() {
						added := 0
						for _, it := range a.ImportItems {
							if !it.Selected {
								continue
							}
							added++
							a.Servers = append(a.Servers, ServerEntry{
								ID:        fmt.Sprintf("imp-%d", len(a.Servers)+1),
								Group:     "边缘跳板",
								Name:      it.Alias,
								User:      "ops",
								IP:        "10.24.2.41",
								Port:      22,
								Bastion:   "hk-bastion",
								TopoRoute: "vpc-import:22",
								Auth:      "Ed25519",
								Latency:   "22ms",
								OS:        "Debian 12",
							})
						}
						a.ImportModalOpen = false
						a.ActionBanner = fmt.Sprintf("已从 ~/.ssh/config 导入 %d 台主机", added)
					}
				})
		})
	})
}

// UI-OV-05: Generate / Import SSH Key Modal
func (a *App) renderKeyGenModal(c *ui.Context, p theme.Palette) {
	renderModalShell(c, p, &a.KeyGenModalOpen, 460, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(c, "生成新 SSH 密钥对").FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := ui.ButtonBase(c.Key("kg-close")).Padding(4).Radius(5)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.KeyGenModalOpen = false
					}
				})

			ui.Column(c).Padding(16, 20).Gap(13).FillWidth().Children(func() {
				renderFormInputRow(c, p, "kg-name", "密钥名称 / 注释", "ops-ed25519-2026", &a.NewKeyName, true)
				ui.Column(c).Gap(6).Children(func() {
					ui.Text(c, "算法规格").FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
					renderSegmentedPills(c, p, "kg-algo", []string{"Ed25519 (256-bit)", "RSA (4096-bit)"}, a.NewKeyAlgo, func(idx int) {
						a.NewKeyAlgo = idx
					})
				})
			})

			ui.Row(c).Height(52).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := ui.ButtonBase(c.Key("kg-create")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					okBtn.Children(func() {
						ui.Text(c, "生成并存入 Vault").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if okBtn.Clicked() {
						algo, bits := "Ed25519", "256-bit"
						if a.NewKeyAlgo == 1 {
							algo, bits = "RSA", "4096-bit"
						}
						name := strings.TrimSpace(a.NewKeyName)
						if name == "" {
							name = "new-key-ed25519"
						}
						a.SSHKeys = append([]SSHKeyEntry{{
							Name:        name,
							Algo:        algo,
							Bits:        bits,
							Fingerprint: "SHA256:x3Qp9mK2vL7nR4wT8bC1fH5jY0dS6aE3uI9oP4nZa",
							PubKey:      "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIX3Qp9mK2vL7nR4wT8bC1fH5jY0dS6aE " + name,
							BoundHosts:  0,
							Created:     "2026-12-05",
							Passphrase:  true,
						}}, a.SSHKeys...)
						a.SelectedKey = 0
						a.KeyGenModalOpen = false
					}
				})
		})
	})
}

// SFTP Two-Way Octal & rwx Permission Matrix Modal
func (a *App) renderChmodModal(c *ui.Context, p theme.Palette) {
	isDir := false
	if a.ChmodState.FileIdx >= 0 && a.ChmodState.FileIdx < len(a.RemoteList) {
		isDir = a.RemoteList[a.ChmodState.FileIdx].IsDir
	}
	oct := a.ChmodState.Octal()
	sym := a.ChmodState.Symbolic(isDir)

	renderModalShell(c, p, &a.ChmodModalOpen, 440, false, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(48).Padding(0, 20).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
				Children(func() {
					ui.Text(c, "修改远端权限 · "+a.ChmodState.Name).Font(theme.MonoFont).FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
					xBtn := ui.ButtonBase(c.Key("chmod-close")).Padding(4).Radius(5)
					xBtn.Children(func() { ui.Icon(c, theme.IconClose).FontSize(13).TextColor(p.TextMuted) })
					if xBtn.Clicked() {
						a.ChmodModalOpen = false
					}
				})

			ui.Column(c).Padding(16, 20).Gap(10).FillWidth().Children(func() {
				roles := []string{"所有者 (User)", "所属组 (Group)", "其他用户 (Others)"}
				perms := []string{"读取 r", "写入 w", "执行 x"}
				for rIdx, role := range roles {
					r := rIdx
					ui.Row(c).Height(36).Padding(0, 12).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
						ui.Text(c, role).FontSize(12).TextColor(p.TextPrimary).Grow(1)
						ui.Row(c).Gap(10).Children(func() {
							for pIdx, pm := range perms {
								bit := r*3 + pIdx
								b := ui.ButtonBase(c.Key(fmt.Sprintf("chmod-b-%d", bit))).Padding(4, 7).Gap(5).Radius(5).AlignItems(ui.Center)
								if b.Hovered() {
									b.Background(p.Hover)
								}
								b.Children(func() {
									renderBroadcastCheckbox(c, p, a.ChmodState.Bits[bit])
									ui.Text(c, pm).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
								})
								if b.Clicked() {
									a.ChmodState.Bits[bit] = !a.ChmodState.Bits[bit]
								}
							}
						})
					})
				}

				ui.Row(c).Height(38).Padding(0, 12).Radius(8).Background(p.SubSheet).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "权限位预览").FontSize(11.5).TextColor(p.TextMuted).Grow(1)
					ui.Text(c, fmt.Sprintf("chmod %04o  ·  %s", oct, sym)).Font(theme.MonoFont).FontSize(13).FontWeight(600).TextColor(p.Live)
				})
			})

			ui.Row(c).Height(52).Padding(0, 20).Gap(10).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				Justify(ui.End).AlignItems(ui.Center).
				Children(func() {
					okBtn := ui.ButtonBase(c.Key("chmod-apply")).Height(32).Padding(0, 16).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					okBtn.Children(func() {
						ui.Text(c, "应用权限").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if okBtn.Clicked() {
						a.ApplyChmodDraft()
					}
				})
		})
	})
}
