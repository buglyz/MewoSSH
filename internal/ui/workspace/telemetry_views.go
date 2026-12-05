package workspace

import (
	"fmt"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func metricBarColor(p theme.Palette, pct float64) ui.Color {
	if pct >= 88 {
		return p.Vermilion
	}
	if pct >= 72 {
		return ui.Hex("#F59E0B")
	}
	return p.Accent
}

func compactBytes(b uint64) string {
	if b < 1024*1024 {
		return mewosftp.FormatIECBytes(int64(b))
	}
	if b < 1024*1024*1024 {
		return fmt.Sprintf("%.0f MiB", float64(b)/(1024*1024))
	}
	return fmt.Sprintf("%.1f GiB", float64(b)/(1024*1024*1024))
}

func usageValue(used, total uint64) string {
	if total == 0 {
		return "—"
	}
	if used >= 1024*1024*1024 && total >= 1024*1024*1024 {
		return fmt.Sprintf("%.1f / %.1f GiB", float64(used)/(1024*1024*1024), float64(total)/(1024*1024*1024))
	}
	return compactBytes(used) + " / " + compactBytes(total)
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return 100 * float64(used) / float64(total)
}

func sampledCPU(m core.HostMetricsSnapshot) string {
	if !m.CPUAvailable {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", m.CPUPercent)
}

func sampledNetworkRate(ready bool, bps uint64) string {
	if !ready {
		return "—"
	}
	return mewosftp.FormatIECBytes(int64(bps)) + "/s"
}

func metricStatus(tab *SessionTab) string {
	switch {
	case tab.State == SessionConnecting:
		return "正在连接"
	case tab.State == SessionDisconnected:
		return "连接已断开"
	case tab.Metrics.Unsupported:
		return "当前环境未提供性能数据"
	case tab.Metrics.UpdatedAt == 0:
		return "正在等待采样"
	default:
		return ""
	}
}

func metricTrack(u *ui.Context, p theme.Palette, pct float64, height float32) {
	ui.Row(u).Height(height).FillWidth().Radius(height / 2).Background(p.BorderStrong).Clip().Children(func() {
		// Sampling updates a single short bar; text and the rest of the panel stay still.
		if pct > 0 {
			ui.Box(u).WidthPercent(float32(min(pct, 100))).MinWidth(1).Height(height).
				Radius(height / 2).Background(metricBarColor(p, pct))
		}
	})
}

func renderMetricLine(u *ui.Context, p theme.Palette, label, value string, accent bool) {
	color := p.TextPrimary
	if accent {
		color = p.Accent
	}
	ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(u, label).FontSize(11).TextColor(p.TextSecondary).Grow(1).SingleLine()
		ui.Text(u, value).Font(theme.ContextMono(u)).FontSize(11).FontWeight(500).TextColor(color).Shrink(0).SingleLine()
	})
}

func renderMetricGauge(u *ui.Context, p theme.Palette, label, value string, pct float64) {
	ui.Column(u).FillWidth().Gap(4).Children(func() {
		renderMetricLine(u, p, label, value, false)
		metricTrack(u, p, pct, 4)
	})
}

func displayMetricFilesystem(source string, masked bool) string {
	if masked {
		switch {
		case strings.HasPrefix(source, "//"):
			host, rest, _ := strings.Cut(strings.TrimPrefix(source, "//"), "/")
			return "//" + displayHost(host, true) + "/" + rest
		case strings.Contains(source, ":/"):
			host, rest, _ := strings.Cut(source, ":/")
			return displayHost(host, true) + ":/" + rest
		}
	}
	return vault.RedactDisplay(source, masked)
}

func (c *Controller) renderSessionBottomLeftDock(u *ui.Context, p theme.Palette, tab *SessionTab) {
	m := tab.Metrics
	ui.Column(u.Key("sess-bottom-dock")).FillWidth().Shrink(0).Gap(6).Children(func() {
		ui.Column(u.Key("sess-perf-card")).FillWidth().Padding(8, 10, 9, 10).Gap(8).Radius(theme.RadiusSurface).
			Background(p.Island).Border(1, p.BorderSubtle).
			Children(func() {
				ui.Row(u).AlignItems(ui.Center).Gap(4).Children(func() {
					ui.Text(u, "性能占用").FontSize(11).FontWeight(600).TextColor(p.TextPrimary).Grow(1).SingleLine()
					ui.Row(u).Padding(2).Gap(1).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
						for idx, label := range []string{"核心", "存储", "网络"} {
							active := c.PerfPanelTab == idx
							seg := applyPressMicro(ui.ButtonBase(u.Key(fmt.Sprintf("perf-seg-%d", idx))).
								Label(label).Selected(active).MinWidth(controlSize(u, 0)).Height(controlSize(u, 21)).Padding(0, 5).Radius(5).AlignItems(ui.Center))
							col := p.TextSecondary
							switch {
							case seg.Pressed(), active && seg.Hovered():
								seg.Background(p.RowSelect)
							case active:
								seg.Background(p.AccentSoft)
							case seg.Hovered():
								seg.Background(p.Hover)
							}
							if active {
								col = p.Accent
							}
							seg.Children(func() { ui.Text(u, label).FontSize(10.5).FontWeight(500).TextColor(col).SingleLine() })
							if seg.Clicked() {
								c.SwitchPerfPanelTab(idx)
							}
						}
					})
				})

				body := ui.Column(u).FillWidth().Height(76).Clip()
				body.Children(func() {
					ui.Column(u.Key(fmt.Sprintf("perf-body-%d-%s", c.PerfPanelTab, tab.ID))).Fill().Gap(5).
						Transition(theme.TransPage(c.PerfSlideDir)).Children(func() {
						if status := metricStatus(tab); status != "" {
							ui.Row(u).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								ui.Text(u, status).FontSize(11).TextColor(p.TextSecondary)
							})
							return
						}
						switch c.PerfPanelTab {
						case 1:
							mount := "磁盘"
							if m.DiskMount != "" {
								mount = vault.RedactDisplay(m.DiskMount, c.PrivacyMask)
							}
							renderMetricGauge(u, p, mount, usageValue(m.DiskUsedBytes, m.DiskTotalBytes), m.DiskUsedPct)
							if m.SwapTotalBytes > 0 {
								renderMetricGauge(u, p, "交换空间", usageValue(m.SwapUsedBytes, m.SwapTotalBytes), percent(m.SwapUsedBytes, m.SwapTotalBytes))
							} else {
								for _, disk := range m.Disks {
									if disk.Mount != m.DiskMount {
										renderMetricGauge(u, p, vault.RedactDisplay(disk.Mount, c.PrivacyMask), usageValue(disk.UsedBytes, disk.TotalBytes), disk.UsedPct)
										break
									}
								}
							}
							if m.DiskTotalBytes > 0 {
								free := m.DiskTotalBytes - min(m.DiskTotalBytes, m.DiskUsedBytes)
								renderMetricLine(u, p, "剩余容量", compactBytes(free), false)
							}
						case 2:
							renderMetricLine(u, p, "↓ 下行", sampledNetworkRate(m.NetRateReady, m.NetRxBps), true)
							renderMetricLine(u, p, "↑ 上行", sampledNetworkRate(m.NetRateReady, m.NetTxBps), false)
							if !tab.IsLocal && tab.RTTText != "" {
								renderMetricLine(u, p, "握手延迟", tab.RTTText, false)
							} else if m.NetAvailable {
								renderMetricLine(u, p, "累计接收", compactBytes(m.NetRxTotal), false)
							}
						default:
							cpu := "CPU"
							if m.CPUCores > 0 {
								cpu = fmt.Sprintf("CPU · %d 核", m.CPUCores)
							}
							renderMetricGauge(u, p, cpu, sampledCPU(m), m.CPUPercent)
							renderMetricGauge(u, p, "内存", usageValue(m.MemUsedBytes, m.MemTotalBytes), percent(m.MemUsedBytes, m.MemTotalBytes))
							if m.LoadAvailable {
								renderMetricLine(u, p, "1 分钟负载", fmt.Sprintf("%.2f", m.Load1), false)
							} else if m.UptimeSec > 0 {
								renderMetricLine(u, p, "运行时长", monitor.FormatUptime(m.UptimeSec), false)
							}
						}
					})
				})
			})

		btn := applyPressMicro(ui.ButtonBase(u.Key("sess-server-info-btn")).Label("服务器信息").MinHeight(controlSize(u, 0)).FillWidth().Padding(8, 10).Radius(theme.RadiusSurface).
			Background(p.Island).Border(1, p.BorderSubtle).Gap(8).AlignItems(ui.Center))
		if btn.Hovered() || btn.Pressed() {
			btn.Background(p.Hover).Border(1, p.BorderStrong)
		}
		btn.Children(func() {
			ui.Row(u).Size(26, 26).Radius(theme.RadiusGroup).Background(p.AccentSoft).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(u, theme.IconServer).FontSize(13).TextColor(p.Accent)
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
			}
			ui.Column(u).Grow(1).Gap(1).Children(func() {
				ui.Text(u, "服务器信息").FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
				ui.Text(u, sub).FontSize(10.5).TextColor(p.TextSecondary).SingleLine()
			})
			ui.Icon(u, theme.IconChevronR).FontSize(12.5).TextColor(p.TextSecondary)
		})
		if btn.Clicked() {
			c.ServerInfoPanel = 0
			c.ServerInfoModalOpen = true
		}
	})
}

type serverInfoRow struct{ label, value string }

func (c *Controller) serverIdentityRows(tab *SessionTab) []serverInfoRow {
	m := tab.Metrics
	endpoint := "本机 Shell"
	if !tab.IsLocal {
		endpoint = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
	}
	osDisplay := m.PrettyOS
	if osDisplay == "" {
		osDisplay = m.OSRelease
	}
	cpu := m.CPUModel
	if m.CPUCores > 0 {
		cores := fmt.Sprintf("%d 逻辑核心", m.CPUCores)
		if cpu != "" {
			cpu += " · " + cores
		} else {
			cpu = cores
		}
	}
	rows := []serverInfoRow{
		{"主机名", displayHost(m.Hostname, c.PrivacyMask)},
		{"连接端点", endpoint},
		{"操作系统", osDisplay},
		{"内核与架构", strings.Trim(strings.Join([]string{m.OSRelease, m.Arch}, " · "), " ·")},
		{"处理器", cpu},
	}
	if m.UptimeSec > 0 {
		rows = append(rows, serverInfoRow{"运行时长", monitor.FormatUptime(m.UptimeSec)})
	}
	if m.LoadAvailable {
		rows = append(rows, serverInfoRow{"负载 · 1 / 5 / 15 分钟", fmt.Sprintf("%.2f / %.2f / %.2f", m.Load1, m.Load5, m.Load15)})
	}
	return rows
}

func (c *Controller) formatServerSummaryText(tab *SessionTab) string {
	if tab == nil {
		return ""
	}
	m := tab.Metrics
	var lines []string
	add := func(label, value string) {
		if value != "" && value != "—" {
			lines = append(lines, label+": "+value)
		}
	}
	add("会话", displayHost(tab.Title, c.PrivacyMask))
	for _, row := range c.serverIdentityRows(tab) {
		add(row.label, row.value)
	}
	add("处理器占用", sampledCPU(m))
	add("内存", usageValue(m.MemUsedBytes, m.MemTotalBytes))
	for _, d := range m.Disks {
		add("存储 "+vault.RedactDisplay(d.Mount, c.PrivacyMask), usageValue(d.UsedBytes, d.TotalBytes))
	}
	add("交换空间", usageValue(m.SwapUsedBytes, m.SwapTotalBytes))
	if !tab.IsLocal {
		add("握手延迟", tab.RTTText)
	}
	if m.NetAvailable {
		add("累计接收", compactBytes(m.NetRxTotal))
		add("累计发送", compactBytes(m.NetTxTotal))
	}
	return strings.Join(lines, "\n")
}

func renderServerInfoRow(u *ui.Context, p theme.Palette, row serverInfoRow) {
	if row.value == "" {
		return
	}
	ui.Row(u).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Text(u, row.label).Width(103).Shrink(0).FontSize(12).TextColor(p.TextSecondary)
		ui.Text(u, row.value).Grow(1).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
	})
}

func renderServerMetricCard(u *ui.Context, p theme.Palette, icon *ui.SVG, title, value string, pct float64) {
	ui.Column(u).Basis(0).Grow(1).Padding(11, 13).Gap(7).Radius(theme.RadiusGroup).Background(p.SubSheet).
		Children(func() {
			ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(u, icon).FontSize(13).TextColor(p.Accent)
				ui.Text(u, title).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
			})
			ui.Text(u, value).Font(theme.ContextMono(u)).FontSize(17).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
			metricTrack(u, p, pct, 4)
		})
}

func renderServerAction(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, disabled, spinning bool) ui.Element {
	btn := applyPressMicro(ui.ButtonBase(u.Key(key)).Height(34).Padding(0, 12).Gap(6).Radius(theme.RadiusGroup).
		AlignItems(ui.Center).Border(1, p.BorderStrong).Disabled(disabled))
	col := p.TextPrimary
	if disabled {
		col = p.TextMuted
	} else if btn.Pressed() {
		btn.Background(p.RowSelect)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		if spinning {
			ui.Spinner(u).FontSize(12).TextColor(p.Accent)
		} else if icon != nil {
			ui.Icon(u, icon).FontSize(13).TextColor(col)
		}
		ui.Text(u, label).FontSize(12).TextColor(col).SingleLine()
	})
	return btn
}

func (c *Controller) renderServerInfoModal(u *ui.Context, p theme.Palette) {
	tab := c.ActiveSession()
	if tab == nil {
		c.ServerInfoModalOpen = false
		return
	}
	m := tab.Metrics
	w, h := u.Size()
	scrollHeight := min(float32(322), max(float32(100), h-180))

	renderModalShell(u, p, &c.ServerInfoModalOpen, min(float32(550), w-28), func() {
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(55).Padding(0, 16).Gap(10).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Row(u).Size(30, 30).Radius(theme.RadiusGroup).Background(p.AccentSoft).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Icon(u, theme.IconServer).FontSize(15).TextColor(p.Accent)
				})
				ui.Text(u, "服务器信息").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				tag := "SSH 远端"
				if tab.IsLocal {
					tag = "本机环境"
				}
				ui.Text(u, tag).FontSize(11).TextColor(p.TextSecondary)
				ui.Spacer(u)
				if closeButton(u, p, "srv-info-x", "关闭服务器信息", 28).Clicked() {
					c.ServerInfoModalOpen = false
				}
			})
			ui.Row(u).FillWidth().Padding(9, 16).AlignItems(ui.Center).Children(func() {
				renderSegmentedPills(u, p, "srv-section", []string{"概览", "存储挂载", "网络流量"}, c.ServerInfoPanel, func(next int) {
					c.ServerInfoPanel = next
				})
				ui.Spacer(u)
				if status := metricStatus(tab); status != "" {
					ui.Text(u, status).FontSize(11).TextColor(p.TextSecondary)
				}
			})
			ui.Scroll(u.Key(fmt.Sprintf("srv-scroll-%d", c.ServerInfoPanel))).Height(scrollHeight).FillWidth().Children(func() {
				ui.Column(u.Key(fmt.Sprintf("srv-section-%d", c.ServerInfoPanel))).Padding(3, 16, 12, 16).Gap(11).
					FillWidth().Transition(theme.TransPage(0)).Children(func() {
					switch c.ServerInfoPanel {
					case 1:
						c.renderServerStorage(u, p, m)
					case 2:
						c.renderServerNetwork(u, p, tab)
					default:
						ui.Row(u).FillWidth().Gap(8).Children(func() {
							renderServerMetricCard(u, p, theme.IconCpu, "处理器占用", sampledCPU(m), m.CPUPercent)
							renderServerMetricCard(u, p, theme.IconActivity, "物理内存", usageValue(m.MemUsedBytes, m.MemTotalBytes), percent(m.MemUsedBytes, m.MemTotalBytes))
						})
						ui.Column(u).FillWidth().Padding(12, 13).Gap(7).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
							ui.Text(u, "系统与硬件").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
							for _, row := range c.serverIdentityRows(tab) {
								renderServerInfoRow(u, p, row)
							}
						})
					}
				})
			})

			ui.Row(u).Height(52).Padding(0, 16).Gap(8).FillWidth().
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).Children(func() {
				if renderServerAction(u, p, "srv-info-refresh", "刷新", theme.IconRefresh, !canRefreshMetrics(tab), tab.RefreshingVitals).Clicked() {
					c.RefreshSessionMetricsNow(tab)
				}
				if m.UpdatedAt > 0 {
					ui.Text(u, "更新于 "+time.Unix(m.UpdatedAt, 0).Format("15:04:05")).FontSize(11).TextColor(p.TextSecondary).SingleLine()
				}
				ui.Spacer(u)
				if renderServerAction(u, p, "srv-info-copy", "复制信息", theme.IconCopy, false, false).Clicked() {
					mygo.Clipboard.WriteText(c.formatServerSummaryText(tab))
					c.PushToast(ToastSuccess, "已复制服务器信息")
				}
				if renderServerAction(u, p, "srv-info-close", "关闭", nil, false, false).Clicked() {
					c.ServerInfoModalOpen = false
				}
			})
		})
	})
}

func (c *Controller) renderServerStorage(u *ui.Context, p theme.Palette, m core.HostMetricsSnapshot) {
	if len(m.Disks) == 0 && m.SwapTotalBytes == 0 {
		ui.Text(u, "暂无存储数据").FontSize(12).TextColor(p.TextSecondary)
		return
	}
	for i, disk := range m.Disks {
		ui.Column(u.Key(fmt.Sprintf("srv-disk-%d", i))).FillWidth().Padding(10, 13).Gap(5).
			Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
			label := vault.RedactDisplay(disk.Mount, c.PrivacyMask)
			renderMetricLine(u, p, label, fmt.Sprintf("%.0f%%", disk.UsedPct), false)
			renderMetricLine(u, p, displayMetricFilesystem(disk.Filesystem, c.PrivacyMask), usageValue(disk.UsedBytes, disk.TotalBytes), false)
			metricTrack(u, p, disk.UsedPct, 4)
		})
	}
	if m.SwapTotalBytes > 0 {
		ui.Column(u).FillWidth().Padding(10, 13).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
			renderMetricGauge(u, p, "交换空间", usageValue(m.SwapUsedBytes, m.SwapTotalBytes), percent(m.SwapUsedBytes, m.SwapTotalBytes))
		})
	}
}

func (c *Controller) renderServerNetwork(u *ui.Context, p theme.Palette, tab *SessionTab) {
	m := tab.Metrics
	ui.Row(u).FillWidth().Gap(8).Children(func() {
		for _, entry := range []serverInfoRow{{"↓ 实时下行", sampledNetworkRate(m.NetRateReady, m.NetRxBps)}, {"↑ 实时上行", sampledNetworkRate(m.NetRateReady, m.NetTxBps)}} {
			ui.Column(u).Basis(0).Grow(1).Padding(12, 13).Gap(5).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
				ui.Text(u, entry.label).FontSize(11.5).TextColor(p.TextSecondary)
				ui.Text(u, entry.value).Font(theme.ContextMono(u)).FontSize(17).FontWeight(600).TextColor(p.Accent)
			})
		}
	})
	ui.Column(u).FillWidth().Padding(12, 13).Gap(7).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
		if m.NetAvailable {
			renderServerInfoRow(u, p, serverInfoRow{"累计接收", compactBytes(m.NetRxTotal)})
			renderServerInfoRow(u, p, serverInfoRow{"累计发送", compactBytes(m.NetTxTotal)})
		} else {
			ui.Text(u, "暂无累计流量数据").FontSize(12).TextColor(p.TextSecondary)
		}
		if !tab.IsLocal {
			renderServerInfoRow(u, p, serverInfoRow{"握手延迟", tab.RTTText})
		}
	})
}
