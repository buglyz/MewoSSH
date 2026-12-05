package gallery

import (
	"fmt"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func (a *App) renderHubIsland(c *ui.Context, p theme.Palette) {
	switch a.HubSection {
	case 1:
		a.renderVaultKeysIsland(c, p)
	case 2:
		a.renderTunnelsHubIsland(c, p)
	case 3:
		a.renderSettingsIsland(c, p)
	default:
		a.renderAssetDirectoryIsland(c, p)
	}
}

// UI-PG-01: Asset Directory
func (a *App) renderAssetDirectoryIsland(c *ui.Context, p theme.Palette) {
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Padding(30, 36).Gap(22).FillWidth().MaxWidth(1140).Children(func() {
			ui.Column(c).Gap(12).FillWidth().Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "快速建连与主机名录").FontSize(18).FontWeight(600).LetterSpacing(-0.3).TextColor(p.TextPrimary).Grow(1)

					impBtn := ui.ButtonBase(c.Key("asset-import")).Height(32).Padding(0, 12).Radius(7).
						Border(1, p.BorderStrong).AlignItems(ui.Center)
					if impBtn.Hovered() {
						impBtn.Background(p.Hover)
					}
					impBtn.Children(func() {
						ui.Text(c, "导入 ~/.ssh/config").FontSize(12).TextColor(p.TextSecondary)
					})
					if impBtn.Clicked() {
						a.ImportModalOpen = true
					}

					newBtn := ui.ButtonBase(c.Key("asset-new")).Height(32).Padding(0, 14).Gap(6).Radius(7).
						Background(p.InvertBg).AlignItems(ui.Center)
					newBtn.Children(func() {
						ui.Icon(c, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
						ui.Text(c, "新建主机").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if newBtn.Clicked() {
						a.OpenNewHostModal()
					}
				})

				// Tactile Quick-Connect Bar (neutral prompt sigil, zero danger-red misuse)
				ui.Row(c).Height(44).Padding(0, 14).Gap(10).Radius(10).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).
					Children(func() {
						ui.Text(c, "ssh ▸").Font(theme.MonoFont).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
						ui.TextInputBase(c.Key("asset-search"), &a.SearchQuery).
							Placeholder("输入别名筛选，或直输 root@10.24.0.8 -p 2222 回车连接...").
							PlaceholderColor(p.TextMuted).Grow(1).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter && k.Mods == 0 && strings.TrimSpace(k.Text()) != "" {
									a.ActiveTab = 1
									a.ActionBanner = "已发起快速连接：" + strings.TrimSpace(k.Text())
									k.SetText("")
									return true
								}
								return false
							})
						ui.Text(c, "↵").Font(theme.MonoFont).FontSize(13).TextColor(p.TextMuted)
					})
			})

			// Editorial Host Directory Rows
			ui.Column(c).Gap(3).FillWidth().Children(func() {
				ui.Row(c).Padding(0, 14, 6, 14).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Width(158).PaddingLeft(16).Children(func() {
						ui.Text(c, "主机").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					})
					ui.Text(c, "终端地址").Width(212).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(c, "网络跳点拓扑").Grow(1).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(c, "系统环境").Width(98).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(c, "认证凭证").Width(120).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					ui.Text(c, "状态 / 延迟").Width(88).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
				})

				q := strings.ToLower(strings.TrimSpace(a.SearchQuery))
				matched := 0
				for i := range a.Servers {
					idx := i
					s := &a.Servers[idx]
					if a.HomeFilter != "全部主机" && s.Group != a.HomeFilter {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(s.Name+" "+s.Group+" "+s.IP+" "+s.OS), q) {
						continue
					}
					matched++
					selected := a.SelectedAsset == idx
					row := ui.ButtonBase(c.Key(fmt.Sprintf("dir-row-%d", idx))).
						Height(44).Padding(0, 14).Radius(9).FillWidth().AlignItems(ui.Center)
					if selected {
						row.Background(p.RowSelect)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Row(c).Width(158).Gap(9).AlignItems(ui.Center).Children(func() {
							if s.Connected {
								ui.Box(c).Size(7, 7).Radius(99).Background(p.Live)
							} else {
								ui.Box(c).Size(7, 7).Radius(99).Border(1.4, p.BorderStrong)
							}
							ui.Text(c, s.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
						})

						ui.Text(c, a.maskEndpoint(s.User, s.IP, s.Port)).
							Width(212).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary).SingleLine()

						ui.Row(c).Grow(1).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "本机").FontSize(11).TextColor(p.TextMuted).SingleLine()
							if s.Bastion != "" {
								renderTopologyArrow(c, p.TextMuted, 16)
								ui.Text(c, s.Bastion).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
								endCol := p.TextSecondary
								if s.Connected {
									endCol = p.Live
								}
								renderTopologyArrow(c, endCol, 16)
								ui.Text(c, s.TopoRoute).Font(theme.MonoFont).FontSize(11.5).TextColor(endCol).SingleLine()
							} else {
								renderTopologyArrow(c, p.BorderStrong, 20)
								ui.Text(c, s.TopoRoute).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
							}
						})

						ui.Text(c, s.OS).Width(98).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						ui.Text(c, s.Auth).Width(120).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()

						ui.Row(c).Width(88).AlignItems(ui.Center).Children(func() {
							if selected || row.Hovered() {
								cta := "回车建连 ↵"
								ctaCol := p.TextPrimary
								if s.Connected {
									cta = "切回会话 →"
									ctaCol = p.Live
								}
								ui.Text(c, cta).FontSize(11.5).FontWeight(600).TextColor(ctaCol).SingleLine()
							} else {
								rttCol := p.TextSecondary
								if s.Connected {
									rttCol = p.Live
								}
								ui.Text(c, s.Latency).Font(theme.MonoFont).FontSize(12).FontWeight(500).TextColor(rttCol).SingleLine()
							}
						})
					})

					cm := ui.ContextMenuBase(c, row, &s.MenuOpen)
					cm.Popup(func(panel ui.Element) {
						panel.Width(214).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong)
						if p.Dark {
							panel.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.45))
						} else {
							panel.Shadow(0, 8, 24, 0, ui.RGBA(24, 24, 27, 0.12))
						}
						panel.Children(func() {
							renderContextMenuItem(c, cm, p, theme.IconTerminal, "连接 SSH 会话", "Enter", false, func() {
								a.SelectedAsset = idx
								if s.SessionTab > 0 {
									a.ActiveTab = s.SessionTab
								} else {
									a.ActiveTab = 1
								}
							})
							renderContextMenuItem(c, cm, p, theme.IconFolder, "打开联动 SFTP", "SFTP", false, func() {
								a.SelectedAsset = idx
								a.ActiveTab = 1
								a.StageMode = 1
							})
							renderContextMenuItem(c, cm, p, theme.IconEdit, "编辑主机配置...", "Ctrl+E", false, func() {
								a.OpenEditHostModal(idx)
							})
							renderContextMenuItem(c, cm, p, theme.IconShield, "查验主机 SHA256 指纹", "TOFU", false, func() {
								a.HostKeyMismatch = false
								a.HostKeyModalOpen = true
							})
							renderContextMenuItem(c, cm, p, theme.IconCopy, "复制 ssh 命令", "", false, func() {
								a.ActionBanner = fmt.Sprintf("已复制：ssh %s@%s -p %d", s.User, s.IP, s.Port)
							})
						})
					})

					if row.Clicked() {
						a.SelectedAsset = idx
						if s.Connected && s.SessionTab > 0 {
							a.ActiveTab = s.SessionTab
						} else {
							a.ActiveTab = 1
						}
					}
				}

				if matched == 0 && q != "" {
					ui.Row(c).Padding(20, 16).Radius(10).Background(p.SubSheet).
						AlignItems(ui.Center).Gap(12).Children(func() {
						ui.Column(c).Grow(1).Gap(3).Children(func() {
							ui.Text(c, "未找到匹配「"+a.SearchQuery+"」的已存资产").FontSize(13).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, "可直接作为临时地址发起连接").FontSize(11.5).TextColor(p.TextMuted)
						})
						qBtn := ui.ButtonBase(c.Key("adhoc-conn")).Height(30).Padding(0, 12).Radius(7).
							Background(p.InvertBg).AlignItems(ui.Center)
						qBtn.Children(func() {
							ui.Text(c, "临时直连 →").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
						})
						if qBtn.Clicked() {
							a.ActiveTab = 1
							a.SearchQuery = ""
						}
					})
				}
			})
		})
	})
}

// UI-PG-06: Keys & Vault Manager (Zero nested borders, balanced CTA hierarchy)
func (a *App) renderVaultKeysIsland(c *ui.Context, p theme.Palette) {
	if a.VaultLocked {
		ui.Column(c).Fill().Justify(ui.Center).AlignItems(ui.Center).Padding(32).Children(func() {
			ui.Column(c).Width(420).Padding(28, 30).Gap(16).Radius(14).
				Background(p.SubSheet).Border(1, p.BorderStrong).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(36, 36).Radius(9).Background(p.VermilionSoft).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, theme.IconLock).FontSize(17).TextColor(p.Vermilion)
					})
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, "凭据保险箱已锁定").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
						ui.Text(c, "会话私钥与口令解密缓存已清空").FontSize(11.5).TextColor(p.TextMuted)
					})
				})

				renderFormInputRow(c, p, "vault-pin", "Vault 主密码", "输入主密码解锁凭据库...", &a.VaultPinInput, false)

				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					backBtn := ui.ButtonBase(c.Key("vault-back-dir")).Height(34).Padding(0, 13).Radius(8).
						Border(1, p.BorderSubtle).AlignItems(ui.Center)
					backBtn.Children(func() { ui.Text(c, "返回名录").FontSize(12).TextColor(p.TextSecondary) })
					if backBtn.Clicked() {
						a.HubSection = 0
					}

					unBtn := ui.ButtonBase(c.Key("vault-unlock-go")).Height(34).Padding(0, 16).Gap(6).Radius(8).
						Background(p.InvertBg).AlignItems(ui.Center)
					unBtn.Children(func() {
						ui.Icon(c, theme.IconUnlock).FontSize(13).TextColor(p.InvertFg)
						ui.Text(c, "解锁保险箱").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
					})
					if unBtn.Clicked() {
						a.VaultLocked = false
						a.VaultPinInput = ""
					}
				})
			})
		})
		return
	}

	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Padding(30, 36).Gap(22).FillWidth().MaxWidth(1140).Children(func() {
			// Clean Header (zero marketing subtitle!)
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "密钥库与凭据保险箱").FontSize(18).FontWeight(600).LetterSpacing(-0.3).TextColor(p.TextPrimary).Grow(1)

				lockBtn := ui.ButtonBase(c.Key("vault-lock-btn")).Height(32).Padding(0, 12).Gap(6).Radius(7).
					Border(1, p.BorderStrong).AlignItems(ui.Center)
				if lockBtn.Hovered() {
					lockBtn.Background(p.Hover)
				}
				lockBtn.Children(func() {
					ui.Icon(c, theme.IconLock).FontSize(12.5).TextColor(p.TextSecondary)
					ui.Text(c, "锁定 Vault").FontSize(12).TextColor(p.TextSecondary)
				})
				if lockBtn.Clicked() {
					a.VaultLocked = true
				}

				// SOLE Primary Inverted CTA on the page
				genBtn := ui.ButtonBase(c.Key("key-gen-open")).Height(32).Padding(0, 14).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center)
				genBtn.Children(func() {
					ui.Icon(c, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
					ui.Text(c, "生成 / 导入密钥").FontSize(12).FontWeight(600).TextColor(p.InvertFg)
				})
				if genBtn.Clicked() {
					a.KeyGenModalOpen = true
				}
			})

			ui.Row(c).AlignItems(ui.Center).Children(func() {
				renderSegmentedPills(c, p, "keys-sub", []string{
					fmt.Sprintf("SSH 密钥对 (%d)", len(a.SSHKeys)),
					fmt.Sprintf("已知主机指纹 known_hosts (%d)", len(a.KnownHosts)),
				}, a.KeysSubTab, func(idx int) { a.KeysSubTab = idx })
				ui.Spacer(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(99).Background(p.Live)
					ui.Text(c, "系统硬件信封已解锁").FontSize(11.5).TextColor(p.TextMuted)
				})
			})

			if a.KeysSubTab == 0 {
				ui.Row(c).Gap(20).FillWidth().AlignItems(ui.Stretch).Children(func() {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						for i, k := range a.SSHKeys {
							idx := i
							keyItem := k
							sel := a.SelectedKey == idx
							row := ui.ButtonBase(c.Key(fmt.Sprintf("sshkey-row-%d", idx))).
								Padding(11, 14).Radius(9).FillWidth().AlignItems(ui.Center).Gap(12)
							if sel {
								row.Background(p.RowSelect)
							} else if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Icon(c, theme.IconKey).FontSize(14).TextColor(p.TextSecondary)
								ui.Column(c).Grow(1).Gap(3).Children(func() {
									ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Text(c, keyItem.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
										ui.Text(c, keyItem.Algo+" · "+keyItem.Bits).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
									})
									ui.Text(c, keyItem.Fingerprint).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted).SingleLine()
								})
								ui.Text(c, fmt.Sprintf("关联 %d 台", keyItem.BoundHosts)).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
							})
							if row.Clicked() {
								a.SelectedKey = idx
							}
						}
					})

					// Right Inspector: single outer tonal surface (ZERO nested inner border!) + secondary actions
					if a.SelectedKey >= 0 && a.SelectedKey < len(a.SSHKeys) {
						sk := a.SSHKeys[a.SelectedKey]
						ui.Column(c).Width(356).Shrink(0).Padding(18).Gap(13).Radius(11).
							Background(p.SubSheet).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Children(func() {
								ui.Text(c, sk.Name).Font(theme.MonoFont).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
								passTag := "无口令"
								if sk.Passphrase {
									passTag = "口令受控"
								}
								ui.Text(c, passTag).FontSize(11).TextColor(p.Live)
							})

							renderQuietKeyVal(c, p, "算法规格", sk.Algo+" ("+sk.Bits+")")
							renderQuietKeyVal(c, p, "创建时间", sk.Created)
							renderQuietKeyVal(c, p, "绑定主机", fmt.Sprintf("%d 台服务器", sk.BoundHosts))

							// Pure tonal code block — no nested 1px border inside SubSheet!
							ui.Column(c).Gap(5).Children(func() {
								ui.Text(c, "OpenSSH 公钥 (authorized_keys)").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
								ui.Column(c).Padding(10, 12).Radius(8).Background(p.Island).Children(func() {
									ui.Text(c, sk.PubKey).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary)
								})
							})

							// Secondary action buttons (never outsizing the page's primary + 生成/导入密钥 CTA!)
							ui.Row(c).Gap(8).Children(func() {
								cpBtn := ui.ButtonBase(c.Key("copy-pubkey")).Height(30).Padding(0, 12).Gap(6).Radius(7).
									Border(1, p.BorderStrong).Grow(1).Justify(ui.Center).AlignItems(ui.Center)
								if cpBtn.Hovered() {
									cpBtn.Background(p.Hover)
								}
								cpBtn.Children(func() {
									ui.Icon(c, theme.IconCopy).FontSize(12).TextColor(p.TextPrimary)
									ui.Text(c, "复制公钥").FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
								})
								if cpBtn.Clicked() {
									a.ActionBanner = "已复制公钥：" + sk.Name
								}

								if len(a.SSHKeys) > 1 {
									delBtn := ui.ButtonBase(c.Key("del-key")).Height(30).Padding(0, 10).Gap(5).Radius(7).
										Border(1, p.BorderSubtle).AlignItems(ui.Center)
									if delBtn.Hovered() {
										delBtn.Background(p.VermilionSoft)
									}
									delBtn.Children(func() {
										ui.Icon(c, theme.IconTrash).FontSize(12).TextColor(p.TextMuted)
										ui.Text(c, "移除").FontSize(11.5).TextColor(p.TextSecondary)
									})
									if delBtn.Clicked() {
										a.SSHKeys = append(a.SSHKeys[:a.SelectedKey], a.SSHKeys[a.SelectedKey+1:]...)
										a.SelectedKey = 0
									}
								}
							})
						})
					}
				})
			} else {
				// Borderless known_hosts table matching Host Directory
				ui.Column(c).Gap(3).FillWidth().Children(func() {
					ui.Row(c).Padding(0, 14, 6, 14).Children(func() {
						ui.Text(c, "远端主机端点").Width(240).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "算法").Width(86).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "公钥 SHA256 指纹摘要").Grow(1).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "首次记录").Width(96).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "安全状态").Width(110).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
					})
					for i, kh := range a.KnownHosts {
						item := kh
						row := ui.Row(c).Key(fmt.Sprintf("kh-%d", i)).Height(42).Padding(0, 14).Radius(8).
							AlignItems(ui.Center)
						if item.Mismatch {
							row.Background(p.RowSelect)
						}
						row.Children(func() {
							ui.Text(c, RedactText(item.Host, a.PrivacyMask)).Width(240).Font(theme.MonoFont).FontSize(12).TextColor(p.TextPrimary).SingleLine()
							ui.Text(c, item.Algo).Width(86).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary)
							ui.Text(c, item.Fingerprint).Grow(1).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
							ui.Text(c, item.FirstSeen).Width(96).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
							ui.Row(c).Width(110).AlignItems(ui.Center).Children(func() {
								if item.Mismatch {
									btn := ui.ButtonBase(c.Key(fmt.Sprintf("kh-fix-%d", i))).Height(24).Padding(0, 9).Radius(5).
										Background(p.Vermilion).AlignItems(ui.Center)
									btn.Children(func() {
										ui.Text(c, "核验变更 →").FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF"))
									})
									if btn.Clicked() {
										a.HostKeyMismatch = true
										a.HostKeyRiskAck = false
										a.HostKeyModalOpen = true
									}
								} else {
									ui.Text(c, item.Status).FontSize(11.5).TextColor(p.Live)
								}
							})
						})
					}
				})
			}
		})
	})
}

// UI-PG-07: Standalone Port Forwarding & Proxies Hub (Primary + 新建规则 CTA, clean borderless rows, truthful Jade colors!)
func (a *App) renderTunnelsHubIsland(c *ui.Context, p theme.Palette) {
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Padding(30, 36).Gap(22).FillWidth().MaxWidth(1140).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "端口转发与出站代理总控台").FontSize(18).FontWeight(600).LetterSpacing(-0.3).TextColor(p.TextPrimary).Grow(1)

				renderSegmentedPills(c, p, "tun-hub-sub", []string{
					fmt.Sprintf("端口转发规则 (%d)", len(a.Tunnels)),
					fmt.Sprintf("出站代理库 (%d)", len(a.Proxies)),
				}, a.TunnelsSubTab, func(idx int) { a.TunnelsSubTab = idx })

				// Primary CTA present & consistent with Host Directory / Vault Keys!
				addBtn := ui.ButtonBase(c.Key("tun-hub-new")).Height(32).Padding(0, 14).Gap(6).Radius(7).
					Background(p.InvertBg).AlignItems(ui.Center)
				addBtn.Children(func() {
					ui.Icon(c, theme.IconPlus).FontSize(13).TextColor(p.InvertFg)
					label := "新建转发规则"
					if a.TunnelsSubTab == 1 {
						label = "添加代理服务器"
					}
					ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(p.InvertFg)
				})
				if addBtn.Clicked() {
					a.Tunnels = append([]TunnelItem{{
						Name:    fmt.Sprintf("Redis-Tun-%d", len(a.Tunnels)+1),
						Kind:    "L",
						Local:   "127.0.0.1:16379",
						ViaHost: "hk-bastion",
						Target:  "10.24.0.18:6379",
						Route:   ":16379 ▸ 10.24.0.18:6379",
						Conns:   1,
						Rate:    "64 KiB/s",
						Active:  true,
					}}, a.Tunnels...)
				}
			})

			if a.TunnelsSubTab == 0 {
				ui.Column(c).Gap(3).FillWidth().Children(func() {
					ui.Row(c).Padding(0, 14, 6, 14).Children(func() {
						ui.Text(c, "转发规则").Width(172).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "转发链路拓扑 (入口 ──▶ 跳板 ──▶ 目标)").Grow(1).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Text(c, "状态 / 吞吐").Width(204).FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						ui.Row(c).Width(64).Justify(ui.End).Children(func() {
							ui.Text(c, "监听").FontSize(11).FontWeight(500).TextColor(p.TextMuted)
						})
					})

					for i := range a.Tunnels {
						idx := i
						t := &a.Tunnels[idx]
						healthy := t.Active && t.ErrState == ""
						hasErr := t.ErrState != ""

						row := ui.Row(c).Key(fmt.Sprintf("hub-tun-%d", idx)).
							Height(46).Padding(0, 14, 0, 6).Radius(9).FillWidth().AlignItems(ui.Center)
						if hasErr {
							row.Background(p.RowSelect)
						} else if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							// Subtle left tick ONLY on port-conflict row (zero full-width brown-red fill!)
							tick := ui.Transparent
							if hasErr {
								tick = p.Vermilion
							}
							ui.Box(c).Size(2.5, 18).Radius(2).Background(tick).MarginRight(6)

							kindCol := p.TextMuted
							if healthy {
								kindCol = p.Live
							}
							ui.Row(c).Width(172).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "-"+t.Kind).Font(theme.MonoFont).FontSize(11.5).FontWeight(600).TextColor(kindCol)
								ui.Text(c, t.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
							})

							// Jade-Mint ONLY when tunnel is actively listening & healthy!
							endCol := p.TextSecondary
							if healthy {
								endCol = p.Live
							} else if !t.Active {
								endCol = p.TextMuted
							}
							ui.Row(c).Grow(1).Gap(7).AlignItems(ui.Center).Children(func() {
								ui.Text(c, RedactText(t.Local, a.PrivacyMask)).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary).SingleLine()
								renderTopologyArrow(c, p.TextMuted, 18)
								ui.Text(c, t.ViaHost).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
								renderTopologyArrow(c, endCol, 18)
								ui.Text(c, RedactText(t.Target, a.PrivacyMask)).Font(theme.MonoFont).FontSize(12).TextColor(endCol).SingleLine()
							})

							ui.Row(c).Width(204).Gap(8).AlignItems(ui.Center).Children(func() {
								if hasErr {
									ui.Text(c, t.ErrState).FontSize(11).FontWeight(500).TextColor(p.Vermilion).SingleLine()
									fixBtn := ui.ButtonBase(c.Key(fmt.Sprintf("tun-rebind-%d", idx))).Height(22).Padding(0, 7).Radius(5).
										Border(1, p.BorderStrong).AlignItems(ui.Center)
									fixBtn.Children(func() {
										ui.Text(c, "改绑 :13306").Font(theme.MonoFont).FontSize(10.5).TextColor(p.TextPrimary)
									})
									if fixBtn.Clicked() {
										t.Local = "127.0.0.1:13306"
										t.Route = ":13306 ▸ 10.24.1.28:3306"
										t.ErrState = ""
										t.Active = true
									}
								} else if t.Active {
									ui.Text(c, fmt.Sprintf("%d 连接 · %s", t.Conns, t.Rate)).Font(theme.MonoFont).FontSize(11).TextColor(p.TextSecondary).SingleLine()
								} else {
									ui.Text(c, "未监听").FontSize(11).TextColor(p.TextMuted)
								}
							})

							ui.Row(c).Width(64).Justify(ui.End).AlignItems(ui.Center).Children(func() {
								sw := ui.ButtonBase(c.Key(fmt.Sprintf("tun-sw-%d", idx))).Padding(4).Radius(6)
								sw.Children(func() { renderMicroPillSwitch(c, p, t.Active) })
								if sw.Clicked() {
									t.Active = !t.Active
									if t.Active {
										t.ErrState = ""
									}
								}
							})
						})
					}
				})
			} else {
				ui.Column(c).Gap(3).FillWidth().Children(func() {
					for i, px := range a.Proxies {
						ui.Row(c).Key(fmt.Sprintf("proxy-%d", i)).Height(46).Padding(0, 14).Radius(9).
							AlignItems(ui.Center).Gap(14).Children(func() {
							ui.Box(c).Size(7, 7).Radius(99).Background(p.Live)
							ui.Text(c, px.Name).Width(180).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
							ui.Text(c, px.Protocol).Width(120).Font(theme.MonoFont).FontSize(11.5).TextColor(p.Live)
							ui.Text(c, RedactText(px.Endpoint, a.PrivacyMask)).Grow(1).Font(theme.MonoFont).FontSize(12).TextColor(p.TextSecondary)
							ui.Text(c, px.Auth).Width(140).FontSize(11.5).TextColor(p.TextMuted)
							ui.Text(c, fmt.Sprintf("关联 %d 台跳板", px.UsedBy)).Font(theme.MonoFont).FontSize(11.5).TextColor(p.TextSecondary)
						})
					}
				})
			}
		})
	})
}

// UI-PG-08: Searchable Preferences & Theme Studio (Zero nested borders, symmetric layout, authentic Ghostty palette preview!)
func (a *App) renderSettingsIsland(c *ui.Context, p theme.Palette) {
	q := strings.ToLower(strings.TrimSpace(a.SettingsQuery))
	matches := func(keywords string) bool {
		return q == "" || strings.Contains(strings.ToLower(keywords), q)
	}

	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Padding(30, 36).Gap(22).FillWidth().MaxWidth(1140).Children(func() {
			ui.Column(c).Gap(12).FillWidth().Children(func() {
				ui.Text(c, "偏好设置与终端主题工坊").FontSize(18).FontWeight(600).LetterSpacing(-0.3).TextColor(p.TextPrimary)
				ui.Row(c).Height(40).Padding(0, 13).Gap(9).Radius(9).
					Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, theme.IconSearch).FontSize(13.5).TextColor(p.TextMuted)
					ui.TextInputBase(c.Key("settings-search"), &a.SettingsQuery).
						Placeholder("检索配置：外观、终端色板、字号、对比度、OSC 7、S3 同步、MCP 授权...").
						PlaceholderColor(p.TextMuted).Grow(1)
				})
			})

			// Section 1: Pure tonal surface (ZERO outer 1px border, ZERO self-congratulatory subtitles!)
			if matches("外观 主题 暗曜 原铝 浅色 深色 ghostty catppuccin tokyo rose 字号 字体 对比度 wcag") {
				ui.Column(c).Padding(20, 22).Gap(14).Radius(11).Background(p.SubSheet).FillWidth().Children(func() {
					ui.Text(c, "外观与终端配色").FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary)

					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "工作台界面外观").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary).Grow(1)
						uiIdx := 0
						if !a.Dark {
							uiIdx = 1
						}
						renderSegmentedPills(c, p, "pref-ui-mat", []string{"深色 (暗曜)", "浅色 (原铝)"}, uiIdx, func(idx int) {
							a.SetVisualState(idx == 0, a.PrivacyMask)
						})
					})

					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Ghostty 终端色板").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary).Grow(1)
						schemes := []string{"Catppuccin Mocha", "Tokyo Night", "Rose Pine"}
						curIdx := 0
						for i, sc := range schemes {
							if a.TermDarkScheme == sc {
								curIdx = i
							}
						}
						renderSegmentedPills(c, p, "pref-term-sc", schemes, curIdx, func(idx int) {
							a.TermDarkScheme = schemes[idx]
							a.ApplyTerminalPreferences()
						})
					})

					ui.Row(c).AlignItems(ui.Center).Gap(18).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "终端等宽字号与最小对比度").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, fmt.Sprintf("JetBrains Mono %.1f DIP · WCAG 最小对比度 %.1f:1", a.TermFontSize, a.TermMinContrast)).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
						})
						sizes := []float32{11.5, 12.5, 13.5, 14.5}
						sIdx := 1
						for i, sz := range sizes {
							if a.TermFontSize == sz {
								sIdx = i
							}
						}
						renderSegmentedPills(c, p, "pref-fsize", []string{"11.5", "12.5", "13.5", "14.5"}, sIdx, func(idx int) {
							a.TermFontSize = sizes[idx]
							a.ApplyTerminalPreferences()
						})
					})

					// Authentic Ghostty Scheme Preview (renders actual Mocha / Tokyo Night / Rose Pine dark palette, zero nested border!)
					prevBg := ui.Hex("#1E1E2E")
					prevPrompt := ui.Hex("#94E2D5")
					prevFg := ui.Hex("#CDD6F4")
					prevMuted := ui.Hex("#7F849C")
					if a.TermDarkScheme == "Tokyo Night" {
						prevBg = ui.Hex("#1A1B26")
						prevPrompt = ui.Hex("#7DCFFF")
						prevFg = ui.Hex("#C0CAF5")
						prevMuted = ui.Hex("#565F89")
					} else if a.TermDarkScheme == "Rose Pine" {
						prevBg = ui.Hex("#191724")
						prevPrompt = ui.Hex("#9CCFD8")
						prevFg = ui.Hex("#E0DEF4")
						prevMuted = ui.Hex("#6E6A86")
					}
					ui.Column(c).Padding(13, 16).Gap(4).Radius(9).Background(prevBg).Children(func() {
						ui.Text(c, "色板预览 · "+a.TermDarkScheme).FontSize(10.5).TextColor(prevMuted)
						ui.Text(c, "ops@prod-api-01 /etc/nginx/conf.d ❯ nginx -t && systemctl reload nginx").
							Font(theme.MonoFont).FontSize(a.TermFontSize).TextColor(prevPrompt)
						ui.Text(c, "nginx: configuration file /etc/nginx/nginx.conf test is successful (11ms)").
							Font(theme.MonoFont).FontSize(a.TermFontSize).TextColor(prevFg)
					})
				})
			}

			// Section 2: E2EE Sync & MCP Gate (pure tonal surface, clean factual copy!)
			if matches("s3 webdav 同步 备份 端到端 加密 mcp cli ai 审计 只读 权限 osc 7 totp") {
				ui.Column(c).Padding(20, 22).Gap(14).Radius(11).Background(p.SubSheet).FillWidth().Children(func() {
					ui.Text(c, "加密同步与本地 MCP 授权").FontSize(13.5).FontWeight(600).TextColor(p.TextPrimary)

					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "S3 / WebDAV 端到端加密同步").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, a.SyncEndpoint).Font(theme.MonoFont).FontSize(11).TextColor(p.TextMuted)
						})
						sw := ui.ButtonBase(c.Key("pref-sync-toggle")).Padding(4).Radius(6)
						sw.Children(func() { renderMicroPillSwitch(c, p, a.SyncEnabled) })
						if sw.Clicked() {
							a.SyncEnabled = !a.SyncEnabled
						}
					})

					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, "本地 MCP Server 权限范围 (mewossh mcp serve)").FontSize(12.5).FontWeight(500).TextColor(p.TextPrimary)
							ui.Text(c, "仅对单机配置中勾选允许 MCP 的主机生效").FontSize(11).TextColor(p.TextMuted)
						})
						renderSegmentedPills(c, p, "pref-mcp-gate", []string{"全局关闭", "仅只读诊断", "允许受控执行"}, a.MCPServerGate, func(idx int) {
							a.MCPServerGate = idx
						})
					})
				})
			}
		})
	})
}
