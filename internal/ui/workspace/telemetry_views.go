package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"
)

func displayUptime(sec int64) string {
	if !desktopEnglish.Load() {
		return monitor.FormatUptime(sec)
	}
	switch {
	case sec >= 86400:
		return fmt.Sprintf("%dd %dh", sec/86400, sec/3600%24)
	case sec >= 3600:
		return fmt.Sprintf("%dh %dm", sec/3600, sec/60%60)
	default:
		return fmt.Sprintf("%d min", max(1, sec/60))
	}
}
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
		return trUI("正在连接")
	case tab.State == SessionDisconnected:
		return trUI("连接已断开")
	case tab.Metrics.Unsupported:
		return trUI("当前环境未提供性能数据")
	case !tab.IsLocal && !tab.ConnCfg.MonitorEnabled && tab.Metrics.UpdatedAt == 0 && !tab.RefreshingVitals:
		return trUI("自动采集已关闭")
	case tab.Metrics.UpdatedAt == 0:
		return trUI("正在等待采样")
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
					ui.Text(u, trUI("性能占用")).FontSize(11).FontWeight(600).TextColor(p.TextPrimary).Grow(1).SingleLine()
					ui.Row(u).Padding(2).Gap(1).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
						for idx, label := range []string{trUI("核心"), trUI("存储"), trUI("网络")} {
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
							mount := trUI("磁盘")
							if m.DiskMount != "" {
								mount = vault.RedactDisplay(m.DiskMount, c.PrivacyMask)
							}
							renderMetricGauge(u, p, mount, usageValue(m.DiskUsedBytes, m.DiskTotalBytes), m.DiskUsedPct)
							if m.SwapTotalBytes > 0 {
								renderMetricGauge(u, p, trUI("交换空间"), usageValue(m.SwapUsedBytes, m.SwapTotalBytes), percent(m.SwapUsedBytes, m.SwapTotalBytes))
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
								renderMetricLine(u, p, trUI("剩余容量"), compactBytes(free), false)
							}
						case 2:
							renderMetricLine(u, p, trUI("↓ 下行"), sampledNetworkRate(m.NetRateReady, m.NetRxBps), true)
							renderMetricLine(u, p, trUI("↑ 上行"), sampledNetworkRate(m.NetRateReady, m.NetTxBps), false)
							if !tab.IsLocal && tab.RTTText != "" {
								renderMetricLine(u, p, trUI("握手延迟"), tab.RTTText, false)
							} else if m.NetAvailable {
								renderMetricLine(u, p, trUI("累计接收"), compactBytes(m.NetRxTotal), false)
							}
						default:
							cpu := "CPU"
							if m.CPUCores > 0 {
								cpu = fmt.Sprintf(trUI("CPU · %d 核"), m.CPUCores)
							}
							renderMetricGauge(u, p, cpu, sampledCPU(m), m.CPUPercent)
							renderMetricGauge(u, p, trUI("内存"), usageValue(m.MemUsedBytes, m.MemTotalBytes), percent(m.MemUsedBytes, m.MemTotalBytes))
							if m.LoadAvailable {
								renderMetricLine(u, p, trUI("1 分钟负载"), fmt.Sprintf("%.2f", m.Load1), false)
							} else if m.UptimeSec > 0 {
								renderMetricLine(u, p, trUI("运行时长"), displayUptime(m.UptimeSec), false)
							}
						}
					})
				})
			})

		btn := applyPressMicro(ui.ButtonBase(u.Key("sess-server-info-btn")).Label(trUI("服务器信息")).MinHeight(controlSize(u, 0)).FillWidth().Padding(8, 10).Radius(theme.RadiusSurface).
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
					sub = trUI("本机环境")
				} else {
					sub = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
				}
			}
			ui.Column(u).Grow(1).Gap(1).Children(func() {
				ui.Text(u, trUI("服务器信息")).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
				ui.Text(u, sub).FontSize(10.5).TextColor(p.TextSecondary).SingleLine()
			})
			ui.Icon(u, theme.IconChevronR).FontSize(12.5).TextColor(p.TextSecondary)
		})
		if btn.Clicked() {
			c.openServerInfo()
		}
	})
}

func (c *Controller) openServerInfo() {
	c.ServerInfoPanel = 0
	c.ServerInfoModalOpen = true
}

func (c *Controller) renderServerInfoButton(u *ui.Context, p theme.Palette, key string) {
	if w, _ := u.Size(); w < 324 {
		if compactIconButton(u, p, key, trUI("服务器信息"), theme.IconServer, false).HasPopup(ui.PopupDialog).Clicked() {
			c.openServerInfo()
		}
		return
	}
	btn := applyPressMicro(ui.ButtonBase(u.Key(key)).Height(controlSize(u, 27)).Padding(0, 8).
		Shrink(0).Gap(5).Radius(7).AlignItems(ui.Center).Label(trUI("服务器信息")).HasPopup(ui.PopupDialog))
	ink := p.TextSecondary
	if btn.Pressed() {
		btn.Background(p.AccentSoft)
		ink = p.Accent
	} else if btn.Hovered() || btn.FocusVisible() {
		btn.Background(p.Hover)
		ink = p.TextPrimary
	}
	btn.Children(func() {
		ui.Icon(u, theme.IconServer).FontSize(13).TextColor(ink)
		ui.Text(u, trUI("服务器信息")).FontSize(11.5).TextColor(ink).SingleLine()
	})
	if btn.Clicked() {
		c.openServerInfo()
	}
}

type serverInfoRow struct{ label, value string }

func (c *Controller) serverConnectionPath(conn core.Connection) (path string, relayed bool) {
	first := conn
	config := dialCatalog{connections: c.Connections, proxies: c.Proxies}
	if chain, err := config.route(conn); err == nil && len(chain) > 1 {
		first = chain[0]
		conn.JumpChain = make([]string, 0, len(chain)-1)
		for _, hop := range chain[:len(chain)-1] {
			label := strings.TrimSpace(hop.Name)
			if label == "" {
				label = hop.Host
			}
			conn.JumpChain = append(conn.JumpChain, label)
		}
	}
	var proxyName string
	if first.ProxyID != "" {
		if i := slices.IndexFunc(c.Proxies, func(proxy core.ProxyConfig) bool { return proxy.ID == first.ProxyID }); i >= 0 {
			proxy := c.Proxies[i]
			proxyName = strings.TrimSpace(proxy.Name)
			if proxyName == "" {
				proxyName = strings.ToUpper(proxy.Protocol)
			}
		}
	}
	return monitor.FormatConnectionPath(conn, proxyName), len(conn.JumpChain) != 0 || first.ProxyID != ""
}

func serverRouteIP(input string) netip.Addr {
	input = strings.TrimSpace(input)
	addr, err := netip.ParseAddr(strings.Trim(input, "[]"))
	if err != nil {
		endpoint, _ := netip.ParseAddrPort(input)
		addr = endpoint.Addr()
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsUnspecified() {
		return netip.Addr{}
	}
	return addr
}

func serverRoutePeer(tab *SessionTab, relayed bool) string {
	// A proxy socket can report the proxy's address. A ProxyJump channel
	// has no TCP peer address. Use the configured destination in both cases.
	if dial := tab.DialRes; !relayed && dial != nil && dial.Client != nil {
		if peer := dial.Client.RemoteAddr(); peer != nil {
			if ip := serverRouteIP(peer.String()); ip.IsValid() {
				return ip.String()
			}
		}
	}
	if ip := serverRouteIP(tab.ConnCfg.Host); ip.IsValid() {
		return ip.String()
	}
	return ""
}

type serverRouteViewKey struct {
	tab  *SessionTab
	dial *mewossh.DialResult
}

const (
	serverOverviewTab = iota
	serverIPTab
	serverHistoryTab
	serverHardwareTab
	serverStorageTab
	serverNetworkTab
	serverProcessesTab
	serverEnvironmentTab
)

var serverTabs = [...]string{"概览", "IP 线路与纯净度", "历史曲线", "硬件与系统", "存储挂载", "网络与端口", "进程与服务", "容器与环境"}

type serverInfoProbes struct {
	detail func(context.Context, *gossh.Client) (core.ServerDetailSnapshot, error)
	local  func(context.Context, func(core.ServerDetailSnapshot)) core.ServerDetailSnapshot
	purity func(context.Context, string, bool) core.NetworkRouteInfo
}

type serverInfoView struct {
	started      bool
	refreshing   bool
	detail       *core.ServerDetailSnapshot
	detailError  string
	route        core.NetworkRouteInfo
	selection    *core.NetworkRouteInfo
	target       string
	draft        string
	inputError   string
	processOrder int
	ipScroll     ui.ScrollState
	detailCancel context.CancelFunc
	routeCancel  context.CancelFunc
	queryCancel  context.CancelFunc
}

func (v *serverInfoView) stop() {
	for _, cancel := range []context.CancelFunc{v.detailCancel, v.routeCancel, v.queryCancel} {
		if cancel != nil {
			cancel()
		}
	}
	v.detailCancel, v.routeCancel, v.queryCancel = nil, nil, nil
	v.route.LookupPending = false
	v.started, v.refreshing = false, false
	v.selection, v.target, v.draft, v.inputError = nil, "", "", ""
}

func (v *serverInfoView) publish(tab *SessionTab) {
	r := v.route
	if d := v.detail; d != nil {
		if d.EgressIPv4 != "" {
			r.EgressIPv4 = d.EgressIPv4
		}
		if d.EgressIPv6 != "" {
			r.EgressIPv6 = d.EgressIPv6
		}
	}
	tab.Metrics.Route, tab.Metrics.Detail = r, v.detail
}

func (c *Controller) postServerInfo(ctx context.Context, key serverRouteViewKey, fn func()) {
	if ctx.Err() != nil {
		return
	}
	c.PostTabUI(key.tab, func() {
		if ctx.Err() == nil && c.ServerInfoModalOpen && key.tab == c.ActiveSession() && key.dial == key.tab.DialRes {
			fn()
		}
	})
}

func (key serverRouteViewKey) canCollect() bool {
	return key.tab.IsLocal || key.tab.State == SessionConnected && key.dial != nil
}

func (c *Controller) collectServerInfo(key serverRouteViewKey, v *serverInfoView, probes serverInfoProbes) {
	local := key.tab.IsLocal
	if !key.canCollect() || !local && (key.dial.Client == nil || probes.detail == nil) || local && probes.local == nil {
		return
	}
	if v.detailCancel != nil {
		v.detailCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.detailCancel, v.detailError = cancel, ""
	go func() {
		var (
			d   core.ServerDetailSnapshot
			err error
		)
		if local {
			d = probes.local(ctx, func(progress core.ServerDetailSnapshot) {
				c.postServerInfo(ctx, key, func() {
					if v.detail == nil {
						v.detail = &progress
						v.publish(key.tab)
					}
				})
			})
		} else {
			d, err = probes.detail(ctx, key.dial.Client)
		}
		c.postServerInfo(ctx, key, func() {
			v.detailCancel = nil
			cancel()
			if err != nil {
				v.detailError = trUI("服务器详情获取失败，请刷新重试")
				if errors.Is(err, context.DeadlineExceeded) {
					v.detailError = trUI("服务器详情查询超时，请刷新重试")
				}
			}
			if d.UpdatedAt != 0 && (err == nil || d.SystemTime != "") {
				v.detail, v.detailError = &d, trUI(d.ErrorNote)
			}
			v.publish(key.tab)
			// With a relayed hostname there may be no trustworthy SSH peer
			// address. In that case analyze the measured server egress.
			if !local && v.route.PeerIP == "" && (d.EgressIPv4 != "" || d.EgressIPv6 != "") {
				c.lookupServerRoute(key, v, probes, false)
			}
		})
	}()
}

func (c *Controller) lookupServerRoute(key serverRouteViewKey, v *serverInfoView, probes serverInfoProbes, force bool) {
	if !key.canCollect() || probes.purity == nil {
		return
	}
	local := key.tab.IsLocal
	path, peer, target := trUI("本机网络"), "", ""
	if !local {
		var relayed bool
		path, relayed = c.serverConnectionPath(key.tab.ConnCfg)
		peer = serverRoutePeer(key.tab, relayed)
		target = peer
		if target == "" && v.detail != nil {
			target = firstServerValue(v.detail.EgressIPv4, v.detail.EgressIPv6)
		}
	}
	if v.routeCancel != nil {
		v.routeCancel()
	}
	ipVersion := ""
	if a := serverRouteIP(peer); a.Is4() {
		ipVersion = "IPv4"
	} else if a.Is6() {
		ipVersion = "IPv6"
	}
	if !local && (v.route.PeerIP != peer || v.route.Purity != nil && v.route.Purity.TargetIP != target) {
		v.route = core.NetworkRouteInfo{}
	}
	v.route.ConnectionPath, v.route.LookupPending = path, true
	if !local {
		v.route.PeerIP, v.route.IPVersion = peer, ipVersion
	}
	v.publish(key.tab)
	ctx, cancel := context.WithCancel(context.Background())
	v.routeCancel = cancel
	go func() {
		var info core.NetworkRouteInfo
		if !local && target == "" {
			info.LookupNote = trUI("暂未获取 SSH 对端 IP")
		} else {
			info = probes.purity(ctx, target, force)
		}
		info.ConnectionPath, info.LookupPending = path, false
		if !local {
			info.PeerIP, info.IPVersion = peer, ipVersion
		}
		c.postServerInfo(ctx, key, func() {
			v.routeCancel = nil
			cancel()
			v.route = info
			v.publish(key.tab)
		})
	}()
}

func (c *Controller) lookupSelectedIP(key serverRouteViewKey, v *serverInfoView, probes serverInfoProbes, target string, force bool) {
	if probes.purity == nil {
		return
	}
	if v.queryCancel != nil {
		v.queryCancel()
	}
	if v.selection == nil || v.target != target {
		v.selection = &core.NetworkRouteInfo{Purity: &core.IPPurityReport{TargetIP: target, Pending: true}}
	}
	v.selection.LookupPending, v.target, v.inputError = true, target, ""
	ctx, cancel := context.WithCancel(context.Background())
	v.queryCancel = cancel
	go func() {
		result := probes.purity(ctx, target, force)
		c.postServerInfo(ctx, key, func() {
			v.queryCancel = nil
			cancel()
			v.selection = &result
		})
	}()
}

func (c *Controller) submitServerIP(key serverRouteViewKey, v *serverInfoView, probes serverInfoProbes) {
	a, err := netip.ParseAddr(strings.TrimSpace(v.draft))
	if err != nil {
		v.inputError = trUI("请输入有效的 IPv4 或 IPv6 地址")
		return
	}
	target := a.WithZone("").Unmap().String()
	if v.target != target || v.queryCancel == nil {
		c.lookupSelectedIP(key, v, probes, target, false)
	}
}

func firstServerValue(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func serverSensitiveValue(text string, mask bool) string {
	if text != "" && text != "—" && mask {
		return trUI("已隐藏")
	}
	return text
}

func serverIPDisplay(ip string, mask bool) string {
	if ip != "" && mask {
		return "•••"
	}
	return ip
}

func (c *Controller) serverRoutePath(tab *SessionTab) string {
	path := tab.Metrics.Route.ConnectionPath
	if path == "" {
		if tab.IsLocal {
			return trUI("本机网络")
		}
		path, _ = c.serverConnectionPath(tab.ConnCfg)
	}
	if c.PrivacyMask {
		if kind, _, ok := strings.Cut(path, "："); ok {
			masked := kind + "：•••"
			if strings.Contains(path, "（代理：") {
				masked += trUI("（经代理）")
			}
			path = masked
		}
	}
	if desktopEnglish.Load() {
		if path == "直连" {
			return trUI(path)
		}
		for _, prefix := range []string{"经跳板机：", "经代理："} {
			if rest, ok := strings.CutPrefix(path, prefix); ok {
				if hops, proxy, ok := strings.Cut(rest, "（代理："); ok {
					rest = hops + trUI("（代理：") + strings.TrimSuffix(proxy, "）") + ")"
				}
				return trUI(prefix) + rest
			}
		}
	}
	return path
}

func (c *Controller) serverRouteRows(tab *SessionTab) []serverInfoRow {
	info := tab.Metrics.Route
	label, peer := trUI("服务器 IP"), info.PeerIP
	if tab.IsLocal {
		label, peer = trUI("本机出口 IP"), firstServerValue(info.PublicIP, info.EgressIPv4, info.EgressIPv6)
	}
	peer = firstServerValue(serverIPDisplay(peer, c.PrivacyMask), "—")
	line := trUI(info.LineSummary)
	switch {
	case info.LookupPending:
		line = trUI("正在查询线路…")
	case info.LookupNote == "内网地址" || info.LookupNote == "链路本地地址" || info.LookupNote == "运营商共享地址":
		line = trUI("内网地址")
	case info.LookupNote == "回环地址", info.LookupNote == "特殊用途地址":
		line = trUI(info.LineSummary)
	case c.PrivacyMask && line != "":
		line = trUI("已隐藏")
	case line == "":
		line = trUI(info.LookupNote)
	}
	if line == "" {
		line = trUI("未获取线路")
	}
	return []serverInfoRow{{trUI("连接方式"), c.serverRoutePath(tab)}, {label, peer}, {trUI("IP 线路"), line}}
}

func (c *Controller) renderServerRouteRows(u *ui.Context, p theme.Palette, tab *SessionTab) {
	for _, row := range c.serverRouteRows(tab) {
		var tag string
		if row.label == trUI("服务器 IP") || row.label == trUI("本机出口 IP") {
			tag = tab.Metrics.Route.IPVersion
		}
		renderServerTaggedRow(u, p, row, tag)
	}
}

func (c *Controller) serverIdentityRows(tab *SessionTab) []serverInfoRow {
	m := tab.Metrics
	endpoint := trUI("本机 Shell")
	if !tab.IsLocal {
		endpoint = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
	}
	osDisplay := m.PrettyOS
	if osDisplay == "" {
		osDisplay = m.OSRelease
	}
	rows := []serverInfoRow{
		{trUI("主机名"), displayConnectionEndpoint(m.Hostname, 0, c.PrivacyMask)},
		{trUI("连接端点"), endpoint},
		{trUI("操作系统"), osDisplay},
		{trUI("内核版本"), m.OSRelease},
	}
	if m.UptimeSec > 0 {
		rows = append(rows, serverInfoRow{trUI("运行时长"), displayUptime(m.UptimeSec)})
	}
	if m.LoadAvailable {
		rows = append(rows, serverInfoRow{trUI("负载 1/5/15 分"), fmt.Sprintf("%.2f / %.2f / %.2f", m.Load1, m.Load5, m.Load15)})
	}
	return rows
}

func (c *Controller) serverHardwareRows(m core.HostMetricsSnapshot) []serverInfoRow {
	model := vault.RedactDisplay(m.CPUModel, c.PrivacyMask)
	if model == "" && m.CPUCoreModels == "" && m.UpdatedAt != 0 && !m.Unsupported {
		model = trUI("系统未提供")
	}
	logical := ""
	if m.CPUCores > 0 {
		logical = strconv.Itoa(m.CPUCores)
	}
	return []serverInfoRow{
		{trUI("CPU 型号"), model},
		{trUI("CPU 核心型号"), m.CPUCoreModels},
		{trUI("CPU 标识"), m.CPUIdentifiers},
		{trUI("逻辑处理器"), logical},
		{trUI("CPU 架构"), m.Arch},
		{trUI("设备型号"), vault.RedactDisplay(m.SystemModel, c.PrivacyMask)},
	}
}

func (c *Controller) formatServerSummaryText(tab *SessionTab, selected ...*core.NetworkRouteInfo) string {
	if tab == nil {
		return ""
	}
	m := tab.Metrics
	var lines []string
	add := func(label, value string) {
		if value != "" && value != "—" && value != trUI("系统未提供") {
			lines = append(lines, label+": "+value)
		}
	}
	add(trUI("会话"), displayConnectionEndpoint(tab.Title, 0, c.PrivacyMask))
	for _, row := range c.serverHardwareRows(m) {
		add(row.label, row.value)
	}
	for _, row := range c.serverIdentityRows(tab) {
		add(row.label, row.value)
	}
	for _, row := range c.serverRouteRows(tab) {
		if (row.label == trUI("服务器 IP") || row.label == trUI("本机出口 IP")) && row.value != "—" && m.Route.IPVersion != "" {
			row.value += " · " + m.Route.IPVersion
		}
		add(row.label, row.value)
	}
	add(trUI("出口 IPv4"), serverIPDisplay(m.Route.EgressIPv4, c.PrivacyMask))
	add(trUI("出口 IPv6"), serverIPDisplay(m.Route.EgressIPv6, c.PrivacyMask))
	route := m.Route
	if len(selected) > 0 && selected[0] != nil {
		route = *selected[0]
		add(trUI("检测线路"), serverSensitiveValue(routeLineLabel(route), c.PrivacyMask))
	}
	if report := route.Purity; report != nil {
		add(trUI("检测目标"), serverIPDisplay(report.TargetIP, c.PrivacyMask))
		add(trUI("IP 纯净度"), purityVerdict(report))
		add(trUI("检测状态"), trUI(report.ErrorNote))
		add(trUI("IP 类型"), report.UsageType)
		add(trUI("原生 / 广播"), nativeIPDisplay(report.NativeIPHint, c.PrivacyMask))
		add("DNSBL", dnsblSummary(report))
	}
	add(trUI("归属地"), serverSensitiveValue(routeLocation(route), c.PrivacyMask))
	add(trUI("BGP 前缀"), serverSensitiveValue(route.BGPPrefix, c.PrivacyMask))
	add(trUI("反向解析"), serverSensitiveValue(route.ReverseDNS, c.PrivacyMask))
	if m.Detail != nil {
		d := m.Detail
		add(trUI("物理核心"), serverCount(d.CPUPhysicalCores, d.CPUPhysicalCores > 0))
		add(trUI("主频"), d.CPUMHz)
		add(trUI("CPU 缓存"), d.CPUCache)
		add(trUI("虚拟化"), serverVirtDisplay(d.Virtualization))
		add(trUI("TCP 拥塞算法"), d.TCPCongestion)
		add(trUI("网卡"), serverCount(len(d.Interfaces), len(d.Interfaces) > 0))
		add(trUI("监听端口"), serverCount(len(d.ListeningPorts), len(d.ListeningPorts) > 0))
		add(trUI("默认网关"), serverIPDisplay(d.DefaultGateway, c.PrivacyMask))
		add("DNS", serverSensitiveValue(strings.Join(d.DNSServers, " / "), c.PrivacyMask))
	}
	add(trUI("处理器占用"), sampledCPU(m))
	add(trUI("内存"), usageValue(m.MemUsedBytes, m.MemTotalBytes))
	for _, d := range m.Disks {
		add(trUI("存储 ")+vault.RedactDisplay(d.Mount, c.PrivacyMask), usageValue(d.UsedBytes, d.TotalBytes))
	}
	add(trUI("交换空间"), usageValue(m.SwapUsedBytes, m.SwapTotalBytes))
	if !tab.IsLocal {
		add(trUI("握手延迟"), tab.RTTText)
	}
	if m.NetAvailable {
		add(trUI("累计接收"), compactBytes(m.NetRxTotal))
		add(trUI("累计发送"), compactBytes(m.NetTxTotal))
	}
	if m.NetRateReady {
		add(trUI("实时下行"), sampledNetworkRate(true, m.NetRxBps))
		add(trUI("实时上行"), sampledNetworkRate(true, m.NetTxBps))
	}
	return strings.Join(lines, "\n")
}

func renderServerInfoRow(u *ui.Context, p theme.Palette, row serverInfoRow) {
	renderServerTaggedRow(u, p, row, "")
}

func renderServerTaggedRow(u *ui.Context, p theme.Palette, row serverInfoRow, tag string) {
	if row.value == "" {
		return
	}
	text := func() ui.Element {
		return ui.Text(u, row.value).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary).MinWidth(0)
	}
	value := func() ui.Element {
		if tag == "" {
			return text()
		}
		return ui.Row(u).MinWidth(0).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			text()
			renderTaskBadge(u, tag, p.Dock, p.TextSecondary)
		})
	}
	if w, _ := u.Size(); w < 348 {
		ui.Column(u).MinWidth(0).FillWidth().Gap(2).Children(func() {
			ui.Text(u, row.label).FontSize(11).TextColor(p.TextSecondary)
			value().FillWidth()
		})
		return
	}
	ui.Row(u).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Text(u, row.label).Width(105).Shrink(0).FontSize(12).TextColor(p.TextSecondary)
		value().Grow(1)
	})
}

func renderServerMetricCard(u *ui.Context, p theme.Palette, icon *ui.SVG, title, value string, pct float64) {
	ui.Column(u).Basis(0).Grow(1).MinWidth(0).Padding(11, 13).Gap(7).Radius(theme.RadiusGroup).Background(p.SubSheet).
		Children(func() {
			ui.Row(u).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(u, icon).FontSize(13).TextColor(p.Accent)
				ui.Text(u, title).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
			})
			ui.Text(u, value).Font(theme.ContextMono(u)).FontSize(17).FontWeight(600).TextColor(p.TextPrimary).MinWidth(0).SingleLine()
			if pct >= 0 {
				metricTrack(u, p, pct, 4)
			}
		})
}

func renderServerAction(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, disabled, spinning bool) ui.Element {
	btn := applyPressMicro(ui.ButtonBase(u.Key(key)).Height(controlSize(u, 34)).MinWidth(controlSize(u, 0)).
		Padding(0, 10).Gap(5).Radius(theme.RadiusGroup).AlignItems(ui.Center).Justify(ui.Center).
		Border(1, p.BorderStrong).Label(label).Disabled(disabled))
	col := p.TextPrimary
	if disabled {
		col = p.TextMuted
	} else if btn.Pressed() {
		btn.Background(p.RowSelect)
	} else if btn.Hovered() || btn.FocusVisible() {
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
	c.renderServerInfoModalWithProbes(u, p, serverInfoProbes{
		detail: monitor.CollectServerDetail,
		local:  monitor.CollectLocalDetailProgress,
		purity: func(ctx context.Context, ip string, force bool) core.NetworkRouteInfo {
			return monitor.LookupIPPurity(ctx, ip, nil, force)
		},
	})
}

func (c *Controller) renderServerInfoModalWithProbes(u *ui.Context, p theme.Palette, probes serverInfoProbes) {
	tab := c.ActiveSession()
	if tab == nil {
		c.ServerInfoModalOpen = false
		return
	}
	key := serverRouteViewKey{tab, tab.DialRes}
	w, h := u.Size()
	width := min(float32(760), w-24)
	scrollHeight := min(float32(480), max(float32(32), h-176))
	refreshIcon, copyIcon := theme.IconRefresh, theme.IconCopy
	footerPadding, footerGap := float32(14), float32(7)
	if w < 320 {
		refreshIcon, copyIcon = nil, nil
		footerPadding, footerGap = 6, 4
	}
	if c.ServerInfoPanel < 0 || c.ServerInfoPanel >= len(serverTabs) {
		c.ServerInfoPanel = serverOverviewTab
	}
	var view *serverInfoView
	renderModalShell(u.Key("srv-info-dialog"), p, &c.ServerInfoModalOpen, 760, func() {
		body := ui.Column(u.Key(key)).FillWidth()
		v := ui.Local(body, "server-info", func() serverInfoView {
			r := tab.Metrics.Route
			r.LookupPending = false
			return serverInfoView{route: r, detail: tab.Metrics.Detail}
		})
		view = v
		body.OnUnmount(v.stop)
		if !v.started && c.ServerInfoModalOpen {
			v.started = true
			c.collectServerInfo(key, v, probes)
			c.lookupServerRoute(key, v, probes, false)
		}
		// The three-second poll replaces Metrics; dialog data stays attached
		// to this SSH connection and never owns or slows the next sample.
		v.publish(tab)
		m := tab.Metrics
		body.Children(func() {
			ui.Row(u).Height(54).Padding(0, 16).Gap(9).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Row(u).Size(30, 30).Radius(theme.RadiusGroup).Background(p.AccentSoft).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(u, theme.IconServer).FontSize(15).TextColor(p.Accent)
				})
				ui.Text(u, trUI("服务器信息")).FontSize(15).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
				tag := trUI("SSH 远端")
				if tab.IsLocal {
					tag = trUI("本机环境")
				}
				if w >= 270 {
					ui.Text(u, tag).FontSize(11.5).TextColor(p.TextSecondary).SingleLine()
				}
				ui.Spacer(u)
				if closeButton(u, p, "srv-info-x", trUI("关闭服务器信息"), 28).Clicked() {
					c.ServerInfoModalOpen = false
				}
			})
			c.renderServerInfoTabs(u, p)
			scroll := ui.Scroll(u.Key(fmt.Sprintf("srv-scroll-%d", c.ServerInfoPanel))).Height(scrollHeight).MinHeight(0).FillWidth()
			if c.ServerInfoPanel == serverIPTab {
				scroll.TrackScroll(&v.ipScroll)
			}
			scroll.Children(func() {
				ui.Column(u).Padding(5, 16, 14, 16).Gap(12).FillWidth().Children(func() {
					if c.ServerInfoPanel >= serverHardwareTab {
						renderDetailStatus(u, p, v)
						if v.detail == nil && v.detailCancel != nil {
							return
						}
					}
					switch c.ServerInfoPanel {
					case serverHistoryTab:
						renderHistoryCharts(u, p, tab)
					case serverIPTab:
						c.renderServerIP(u, p, key, v, probes, width)
					case serverHardwareTab:
						c.renderServerHardware(u, p, m)
					case serverStorageTab:
						c.renderServerStorage(u, p, m)
					case serverNetworkTab:
						c.renderServerNetwork(u, p, tab)
					case serverProcessesTab:
						c.renderServerProcesses(u, p, tab, v)
					case serverEnvironmentTab:
						c.renderServerEnvironment(u, p, m.Detail)
					default:
						c.renderServerOverview(u, p, tab, width)
					}
				})
			})
			ui.Row(u).Height(max(float32(50), controlSize(u, 34)+8)).Padding(0, footerPadding).Gap(footerGap).FillWidth().
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).Children(func() {
				if v.refreshing && v.detailCancel == nil && v.routeCancel == nil && v.queryCancel == nil {
					v.refreshing = false
				}
				busy := tab.RefreshingVitals || v.refreshing
				refreshDisabled := busy || (!canRefreshMetrics(tab) && !key.canCollect() && v.selection == nil)
				if renderServerAction(u, p, "srv-info-refresh", trUI("刷新"), refreshIcon, refreshDisabled, busy).Clicked() {
					v.refreshing = true
					c.collectServerInfo(key, v, probes)
					if v.selection != nil {
						c.lookupSelectedIP(key, v, probes, v.target, true)
					} else {
						c.lookupServerRoute(key, v, probes, true)
					}
					c.RefreshSessionMetricsNow(tab)
				}
				if m.UpdatedAt > 0 && w >= 440 {
					ui.Text(u, trUI("采样 ")+time.Unix(m.UpdatedAt, 0).Format("15:04:05")).FontSize(11).TextColor(p.TextSecondary).SingleLine()
				}
				ui.Spacer(u)
				if renderServerAction(u, p, "srv-info-copy", trUI("复制信息"), copyIcon, false, false).Clicked() {
					u.Services().WriteClipboard(c.formatServerSummaryText(tab, v.selection))
					c.PushToast(ToastSuccess, trUI("已复制服务器信息"))
				}
				if renderServerAction(u, p, "srv-info-close", trUI("关闭"), nil, false, false).Clicked() {
					c.ServerInfoModalOpen = false
				}
			})
		})
	}, trUI("服务器信息"))
	if !c.ServerInfoModalOpen && view != nil {
		view.stop()
		view.publish(tab)
	}
}

func (c *Controller) renderServerInfoTabs(u *ui.Context, p theme.Palette) {
	strip := ui.ScrollHorizontal(u.Key("srv-tabs")).Height(controlSize(u, 29)+12).FillWidth().MinWidth(0).
		Padding(5, 16, 6, 16).Gap(5).AlignItems(ui.Center).ScrollbarInsets(0, 16, 0, 16)
	lastActive := ui.Local(strip, "active", func() int { return -1 })
	strip.Children(func() {
		for idx, label := range serverTabs {
			label = trUI(label)
			active := c.ServerInfoPanel == idx
			btn := applyPressMicro(ui.ButtonBase(u.Key(idx)).Label(label).Selected(active).Shrink(0).
				Height(controlSize(u, 28)).Padding(0, 11).Radius(theme.RadiusGroup).AlignItems(ui.Center))
			ink := p.TextSecondary
			switch {
			case active:
				ink = p.Accent
				btn.Background(p.AccentSoft)
			case btn.Hovered() || btn.FocusVisible():
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				txt := ui.Text(u, label).FontSize(12).TextColor(ink).SingleLine()
				if active {
					txt.FontWeight(600)
				}
			})
			if active && *lastActive != idx {
				*lastActive = idx
				btn.ScrollIntoView()
			}
			if btn.Clicked() {
				c.ServerInfoPanel = idx
			}
		}
	})
}

func renderServerSection(u *ui.Context, p theme.Palette, title string, build func()) {
	ui.Column(u).FillWidth().MinWidth(0).Padding(12, 14).Gap(8).Radius(theme.RadiusGroup).Background(p.SubSheet).
		Children(func() {
			ui.Text(u, title).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
			build()
		})
}

func renderServerQuiet(u *ui.Context, p theme.Palette, text string) {
	ui.Text(u, text).FontSize(12).TextColor(p.TextSecondary)
}

func renderDetailStatus(u *ui.Context, p theme.Palette, v *serverInfoView) {
	if v.detailCancel != nil {
		if v.detail == nil {
			ui.Row(u).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Spinner(u).FontSize(12).TextColor(p.Accent)
				renderServerQuiet(u, p, trUI("正在采集服务器详情…"))
			})
		}
		return
	}
	if v.detailError != "" {
		ui.Text(u, v.detailError).FontSize(12).TextColor(p.Vermilion)
	}
}

func serverDetail(m core.HostMetricsSnapshot) core.ServerDetailSnapshot {
	if m.Detail != nil {
		return *m.Detail
	}
	return core.ServerDetailSnapshot{}
}

func serverCount(n int, known bool) string {
	if !known {
		return "—"
	}
	return strconv.Itoa(n)
}

func serverMetricBytes(n uint64, known bool) string {
	if !known && n == 0 {
		return "—"
	}
	return compactBytes(n)
}

func serverVirtDisplay(v string) string {
	if v == "none" {
		return trUI("未检测到")
	}
	return v
}

func (c *Controller) renderServerOverview(u *ui.Context, p theme.Palette, tab *SessionTab, width float32) {
	m, d := tab.Metrics, serverDetail(tab.Metrics)
	if status := metricStatus(tab); status != "" {
		renderServerQuiet(u, p, status)
	}
	cpu := func() { renderServerMetricCard(u, p, theme.IconCpu, "CPU", sampledCPU(m), m.CPUPercent) }
	memory := func() {
		value := serverMetricBytes(m.MemUsedBytes, m.MemTotalBytes > 0)
		renderServerMetricCard(u, p, theme.IconActivity, trUI("物理内存"), value, percent(m.MemUsedBytes, m.MemTotalBytes))
	}
	disk := func() {
		value := "—"
		if m.DiskTotalBytes > 0 {
			value = fmt.Sprintf("%.0f%%", m.DiskUsedPct)
		}
		renderServerMetricCard(u, p, theme.IconHardDrive, trUI("磁盘占用"), value, m.DiskUsedPct)
	}
	network := func() {
		ui.Column(u).Basis(0).Grow(1).MinWidth(0).Padding(11, 13).Gap(4).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
			ui.Text(u, trUI("实时网络")).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
			ui.Text(u, "↓ "+sampledNetworkRate(m.NetRateReady, m.NetRxBps)).Font(theme.ContextMono(u)).FontSize(13).TextColor(p.Accent).SingleLine()
			ui.Text(u, "↑ "+sampledNetworkRate(m.NetRateReady, m.NetTxBps)).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary).SingleLine()
		})
	}
	kpis := func() {
		if width >= 625 {
			ui.Row(u).FillWidth().Gap(8).Children(func() { cpu(); memory(); disk(); network() })
		} else {
			ui.Row(u).FillWidth().Gap(8).Children(func() { cpu(); memory() })
			ui.Row(u).FillWidth().Gap(8).Children(func() { disk(); network() })
		}
	}

	hardware := func() {
		renderServerSection(u, p, trUI("系统与硬件"), func() {
			for _, row := range c.serverHardwareRows(m) {
				renderServerInfoRow(u, p, row)
			}
			renderServerInfoRow(u, p, serverInfoRow{trUI("虚拟化"), serverVirtDisplay(d.Virtualization)})
		})
	}
	system := func() {
		renderServerSection(u, p, trUI("系统与连接"), func() {
			for _, row := range c.serverIdentityRows(tab) {
				renderServerInfoRow(u, p, row)
			}
		})
	}
	switch {
	case width < 340:
		// Preserve the machine identity above the fold in zoomed compact windows.
		hardware()
		kpis()
		system()
	case width >= 680:
		kpis()
		ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(u).Basis(0).Grow(1).MinWidth(0).Children(hardware)
			ui.Column(u).Basis(0).Grow(1).MinWidth(0).Children(system)
		})
	default:
		kpis()
		hardware()
		system()
	}
	renderServerSection(u, p, trUI("IP 线路与纯净度速览"), func() {
		c.renderServerRouteRows(u, p, tab)
		if verdict := purityVerdict(m.Route.Purity); verdict != "" {
			renderServerInfoRow(u, p, serverInfoRow{trUI("纯净度"), verdict})
		}
		if renderServerAction(u, p, "srv-open-ip", trUI("查看完整 IP 体检 →"), nil, false, false).AlignSelf(ui.Start).Clicked() {
			c.ServerInfoPanel = serverIPTab
		}
	})
}

func purityVerdict(r *core.IPPurityReport) string {
	if r == nil || r.Grade == "" {
		return ""
	}
	return fmt.Sprintf("%d/100 · %s", r.Score, trUI(r.Grade))
}

func nativeIPDisplay(hint string, mask bool) string {
	if strings.HasPrefix(hint, "广播 IP") {
		if mask {
			return trUI("广播 IP")
		}
		if desktopEnglish.Load() {
			return strings.NewReplacer("广播 IP（AS 归属 ", "Announced IP (AS: ", " / 定位 ", " / Location: ", "）", ")").Replace(hint)
		}
	}
	return trUI(hint)
}

func routeLocation(r core.NetworkRouteInfo) string {
	parts := make([]string, 0, 3)
	for _, value := range []string{firstServerValue(r.Country, r.CountryCode), r.Region, r.City} {
		if value != "" && !slices.Contains(parts, value) {
			parts = append(parts, value)
		}
	}
	return firstServerValue(strings.Join(parts, " / "), r.Location)
}

func routeLineLabel(r core.NetworkRouteInfo) string {
	line := trUI(r.LineSummary)
	if r.ASN != "" {
		line = strings.TrimPrefix(line, r.ASN+" · ")
	}
	if r.Location != "" {
		line = strings.TrimSuffix(line, " · "+r.Location)
	}
	if line == r.ASN || line == r.Location {
		return ""
	}
	return line
}

func serverSignalColors(p theme.Palette, tone string) (bg, ink ui.Color) {
	switch tone {
	case "green":
		if p.Dark {
			return ui.RGBA(74, 222, 128, 0.13), ui.Hex("#86EFAC")
		}
		return ui.RGBA(22, 101, 52, 0.12), ui.Hex("#166534")
	case "amber":
		if p.Dark {
			return ui.RGBA(245, 158, 11, 0.15), ui.Hex("#FCD34D")
		}
		return ui.RGBA(180, 83, 9, 0.12), ui.Hex("#92400E")
	case "red":
		return p.VermilionSoft, p.Vermilion
	case "accent":
		return p.AccentSoft, p.Accent
	default:
		return p.Dock, p.TextSecondary
	}
}

func renderServerPill(u *ui.Context, p theme.Palette, label, tone string) {
	if label == "" {
		return
	}
	bg, ink := serverSignalColors(p, tone)
	ui.Row(u).Padding(4, 8).Radius(theme.RadiusGroup).Background(bg).MinWidth(0).Children(func() {
		ui.Text(u, label).FontSize(11.5).TextColor(ink).MinWidth(0)
	})
}

func (c *Controller) renderServerIP(u *ui.Context, p theme.Palette, key serverRouteViewKey, v *serverInfoView, probes serverInfoProbes, width float32) {
	placeholder := trUI("输入任意 IPv4 / IPv6 查询纯净度")
	server := key.tab.Metrics.Route
	var submit, useServer bool
	field := func() {
		ui.Row(u).Height(controlSize(u, 36)).MinWidth(0).Grow(1).Padding(0, 10).AlignItems(ui.Center).
			Radius(theme.RadiusGroup).Background(p.SubSheet).Border(1, p.BorderStrong).Children(func() {
			input := ui.TextInputBase(u.Key("srv-ip-query"), &v.draft).Label(placeholder).Placeholder(placeholder).
				PlaceholderColor(p.TextMuted).FontSize(12).MinWidth(0).Grow(1)
			if c.PrivacyMask {
				input.Password()
			}
			if input.Changed() {
				v.inputError = ""
			}
			submit = input.Submitted()
		})
	}
	actions := func() {
		query := renderServerAction(u, p, "srv-ip-submit", trUI("查询"), nil, false, false)
		if !query.Pressed() && !query.Hovered() {
			query.Background(p.AccentSoft)
		}
		if query.Clicked() {
			submit = true
		}
		if renderServerAction(u, p, "srv-ip-server", trUI("测本服务器"), nil, !key.canCollect() && server.Purity == nil, false).Clicked() {
			useServer = true
		}
	}
	if width < 470 {
		ui.Row(u).FillWidth().Children(field)
		ui.Row(u).FillWidth().Gap(6).Children(actions)
	} else {
		ui.Row(u).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() { field(); actions() })
	}
	if submit {
		c.submitServerIP(key, v, probes)
	}
	if useServer {
		if v.queryCancel != nil {
			v.queryCancel()
		}
		v.queryCancel, v.selection, v.target, v.inputError = nil, nil, "", ""
		c.lookupServerRoute(key, v, probes, true)
	}
	if v.inputError != "" {
		ui.Text(u, v.inputError).FontSize(12).TextColor(p.Vermilion)
	}
	info := server
	if v.selection != nil {
		info = *v.selection
	}
	c.renderPurityScore(u, p, info)
	renderServerSection(u, p, trUI("线路与归属地"), func() {
		renderServerInfoRow(u, p, serverInfoRow{trUI("连接方式"), c.serverRoutePath(key.tab)})
		if !key.tab.IsLocal {
			renderServerTaggedRow(u, p, serverInfoRow{trUI("SSH 对端 IP"), firstServerValue(serverIPDisplay(server.PeerIP, c.PrivacyMask), "—")}, server.IPVersion)
		}
		ui.Row(u).FillWidth().Gap(6).Wrap().Children(func() {
			for _, item := range []struct{ key, label, ip string }{
				{"srv-ip-peer", trUI("测 SSH 对端"), server.PeerIP}, {"srv-ip-v4", trUI("测出口 IPv4"), server.EgressIPv4}, {"srv-ip-v6", trUI("测出口 IPv6"), server.EgressIPv6},
			} {
				if item.ip == "" || item.key == "srv-ip-peer" && key.tab.IsLocal {
					continue
				}
				busy := v.queryCancel != nil && v.target == item.ip
				if renderServerAction(u, p, item.key, item.label, nil, busy, false).Clicked() {
					c.lookupSelectedIP(key, v, probes, item.ip, false)
					v.ipScroll.Y = 0
				}
			}
		})
		v4, v6 := trUI("出口 IPv4"), trUI("出口 IPv6")
		if key.tab.IsLocal {
			v4, v6 = trUI("本机出口 IPv4"), trUI("本机出口 IPv6")
		}
		renderServerInfoRow(u, p, serverInfoRow{v4, firstServerValue(serverIPDisplay(server.EgressIPv4, c.PrivacyMask), "—")})
		renderServerInfoRow(u, p, serverInfoRow{v6, firstServerValue(serverIPDisplay(server.EgressIPv6, c.PrivacyMask), "—")})
		line := routeLineLabel(info)
		switch info.LookupNote {
		case "内网地址", "链路本地地址", "运营商共享地址":
			line = trUI("内网地址")
		default:
			line = serverSensitiveValue(line, c.PrivacyMask)
		}
		if line == "" {
			line = trUI(info.LookupNote)
		}
		renderServerInfoRow(u, p, serverInfoRow{trUI("IP 线路"), firstServerValue(line, "—")})
		for _, row := range []serverInfoRow{{"ASN", info.ASN}, {trUI("运营商"), info.ISP}, {trUI("组织"), info.Organization},
			{trUI("BGP 前缀"), info.BGPPrefix}, {trUI("互联网注册局"), info.RIR}, {trUI("国家 / 地区 / 城市"), routeLocation(info)},
			{trUI("时区"), info.Timezone}, {trUI("反向解析 rDNS"), info.ReverseDNS}} {
			renderServerInfoRow(u, p, serverInfoRow{row.label, serverSensitiveValue(row.value, c.PrivacyMask)})
		}
		if !key.tab.IsLocal {
			renderServerInfoRow(u, p, serverInfoRow{trUI("握手延迟"), key.tab.RTTText})
		}
	})
	if report := info.Purity; report != nil && report.CheckedAt > 0 && !report.IsBogon {
		c.renderPurityRisks(u, p, report)
		renderPurityDNSBL(u, p, report)
	}
}

func (c *Controller) renderPurityScore(u *ui.Context, p theme.Palette, info core.NetworkRouteInfo) {
	report := info.Purity
	title := trUI("纯净度评分")
	if report != nil && report.Grade != "" && report.ErrorNote != "" {
		title = trUI("纯净度参考评分")
	}
	renderServerSection(u, p, title, func() {
		if report == nil && !info.LookupPending {
			renderServerQuiet(u, p, firstServerValue(info.LookupNote, trUI("选择 IP 开始检测")))
			return
		}
		if report != nil && report.TargetIP != "" {
			family := "IPv4"
			if serverRouteIP(report.TargetIP).Is6() {
				family = "IPv6"
			}
			renderServerTaggedRow(u, p, serverInfoRow{trUI("检测目标"), serverIPDisplay(report.TargetIP, c.PrivacyMask)}, family)
		}
		if report != nil && report.Grade != "" {
			ui.Row(u).Gap(6).AlignItems(ui.Center).Wrap().FillWidth().Children(func() {
				ui.Text(u, strconv.Itoa(report.Score)).Font(theme.ContextMono(u)).FontSize(37).FontWeight(600).FontFeatures("tnum").TextColor(p.TextPrimary)
				ui.Text(u, "/ 100").Font(theme.ContextMono(u)).FontSize(15).TextColor(p.TextSecondary)
				tone := map[string]string{"纯净": "green", "良好": "accent", "注意": "amber", "高风险": "red"}[report.Grade]
				renderServerPill(u, p, trUI(report.Grade), tone)
				renderServerPill(u, p, report.UsageType, "neutral")
				renderServerPill(u, p, nativeIPDisplay(report.NativeIPHint, c.PrivacyMask), "neutral")
			})
		} else if report != nil && !info.LookupPending {
			ui.Row(u).Gap(6).Wrap().Children(func() {
				renderServerPill(u, p, report.UsageType, "neutral")
				renderServerPill(u, p, nativeIPDisplay(report.NativeIPHint, c.PrivacyMask), "neutral")
			})
		}
		if info.LookupPending || report != nil && report.Pending {
			ui.Row(u).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Spinner(u).FontSize(12).TextColor(p.Accent)
				renderServerQuiet(u, p, trUI("正在查询线路…"))
			})
		}
		if report != nil && report.CheckedAt > 0 {
			if report.ErrorNote != "" {
				renderServerQuiet(u, p, trUI(report.ErrorNote))
			}
			stamp := time.Unix(report.CheckedAt, 0).Format("01-02 15:04:05")
			if report.Source != "" {
				stamp = report.Source + "  /  " + stamp
			}
			renderServerQuiet(u, p, stamp)
		}
	})
}

func (c *Controller) renderPurityRisks(u *ui.Context, p theme.Palette, r *core.IPPurityReport) {
	renderServerSection(u, p, trUI("风险画像"), func() {
		ui.Row(u).FillWidth().Gap(6).Wrap().Children(func() {
			for _, tag := range []struct {
				id, name string
				hit      bool
			}{
				{"proxy", trUI("代理"), r.IsProxy}, {"vpn", "VPN", r.IsVPN}, {"tor", "Tor", r.IsTor},
				{"datacenter", trUI("机房数据中心"), r.IsDatacenter}, {"abuser", trUI("滥用记录"), r.IsAbuser},
				{"crawler", trUI("爬虫"), r.IsCrawler}, {"relay", trUI("中继"), r.IsRelay}, {"mobile", trUI("移动网络"), r.IsMobile},
			} {
				text, tone := trUI("未提供"), "neutral"
				if tag.hit {
					text, tone = trUI("命中"), "red"
					if tag.id == "datacenter" || tag.id == "mobile" {
						text, tone = trUI("是"), "amber"
					}
				} else if slices.Contains(r.KnownRisks, tag.id) {
					text, tone = trUI("未检出"), "green"
				}
				renderServerPill(u, p, tag.name+" · "+text, tone)
			}
		})
		tone := "green"
		switch {
		case strings.HasSuffix(r.AbuseScore, " · 高"):
			tone = "red"
		case strings.HasSuffix(r.AbuseScore, " · 偏高"):
			tone = "amber"
		case r.AbuseScore == "":
			tone = "neutral"
		}
		ui.Row(u).Children(func() {
			score := r.AbuseScore
			if raw, level, ok := strings.Cut(score, " · "); ok {
				score = raw + " · " + trUI(level)
			}
			renderServerPill(u, p, trUI("滥用评分 ")+firstServerValue(score, trUI("未提供")), tone)
		})
		for _, row := range []serverInfoRow{
			{trUI("组织类型"), r.CompanyType}, {trUI("ASN 类型"), r.ASNType}, {trUI("ASN 归属地"), serverSensitiveValue(r.ASNCountry, c.PrivacyMask)},
		} {
			renderServerInfoRow(u, p, row)
		}
	})
}

func dnsblSummary(report *core.IPPurityReport) string {
	total := len(report.DNSBLResults)
	if total == 0 {
		return ""
	}
	if report.DNSBLChecked != total {
		return fmt.Sprintf(trUI("%d/%d 已核实 · %d 命中"), report.DNSBLChecked, total, report.DNSBLListed)
	}
	if report.DNSBLListed == 0 {
		return fmt.Sprintf(trUI("0/%d 未命中"), total)
	}
	return fmt.Sprintf(trUI("%d/%d 命中"), report.DNSBLListed, total)
}

func renderPurityDNSBL(u *ui.Context, p theme.Palette, r *core.IPPurityReport) {
	renderServerSection(u, p, trUI("DNSBL 黑名单检测"), func() {
		if len(r.DNSBLResults) == 0 {
			hint := trUI("暂无名单结果")
			if serverRouteIP(r.TargetIP).Is6() {
				hint = trUI("本次 IPv6 查询未运行 DNSBL")
			}
			renderServerQuiet(u, p, hint)
			return
		}
		tone := "neutral"
		if r.DNSBLListed > 0 {
			tone = "red"
		} else if r.DNSBLChecked == len(r.DNSBLResults) {
			tone = "green"
		}
		ui.Row(u).Children(func() { renderServerPill(u, p, dnsblSummary(r), tone) })
		ui.Row(u).FillWidth().Gap(6).Wrap().Children(func() {
			for _, list := range r.DNSBLResults {
				text, tone := trUI("未核实"), "neutral"
				switch {
				case list.Listed && list.Checked:
					text, tone = trUI("命中"), "red"
				case list.Checked:
					text, tone = trUI("未命中"), "green"
				}
				renderServerPill(u, p, firstServerValue(list.Label, list.Zone)+" · "+text, tone)
			}
		})
	})
}

func (c *Controller) renderServerHardware(u *ui.Context, p theme.Palette, m core.HostMetricsSnapshot) {
	d := serverDetail(m)
	renderServerSection(u, p, trUI("CPU 与设备"), func() {
		for _, row := range c.serverHardwareRows(m) {
			renderServerInfoRow(u, p, row)
		}
		for _, row := range []serverInfoRow{
			{trUI("物理核心"), serverCount(d.CPUPhysicalCores, d.CPUPhysicalCores > 0)}, {trUI("主频"), firstServerValue(d.CPUMHz, "—")},
			{trUI("缓存"), firstServerValue(d.CPUCache, "—")}, {trUI("虚拟化"), firstServerValue(serverVirtDisplay(d.Virtualization), "—")},
		} {
			renderServerInfoRow(u, p, row)
		}
	})
	renderServerSection(u, p, trUI("内存与缓存"), func() {
		for _, row := range []serverInfoRow{{trUI("物理内存"), serverMetricBytes(m.MemTotalBytes, false)},
			{trUI("已用"), serverMetricBytes(m.MemUsedBytes, m.MemTotalBytes > 0)},
			{trUI("可用"), serverMetricBytes(d.MemAvailableBytes, d.HasMemAvailable)},
			{"Buffers", serverMetricBytes(d.MemBuffersBytes, d.HasMemBuffers)}, {"Cached", serverMetricBytes(d.MemCachedBytes, d.HasMemCached)},
			{trUI("交换空间"), usageValue(m.SwapUsedBytes, m.SwapTotalBytes)}} {
			renderServerInfoRow(u, p, row)
		}
	})
	renderServerSection(u, p, trUI("系统与内核"), func() {
		clock := d.SystemTime
		if c.PrivacyMask && len(clock) > len("2006-01-02 15:04:05") {
			clock = clock[:len("2006-01-02 15:04:05")]
		}
		for _, row := range []serverInfoRow{{trUI("操作系统"), firstServerValue(m.PrettyOS, m.OSRelease)}, {trUI("内核版本"), m.OSRelease},
			{trUI("时区"), serverSensitiveValue(d.Timezone, c.PrivacyMask)}, {trUI("系统时间"), clock},
			{trUI("TCP 拥塞算法"), d.TCPCongestion}, {trUI("文件描述符上限"), d.FileLimit}, {"SELinux", d.SELinuxStatus}} {
			renderServerInfoRow(u, p, row)
		}
	})
}

func (c *Controller) renderServerStorage(u *ui.Context, p theme.Palette, m core.HostMetricsSnapshot) {
	d := serverDetail(m)
	mounts := m.Disks
	if len(mounts) == 0 && m.DiskTotalBytes > 0 {
		mounts = []core.DiskMountSnapshot{{Mount: m.DiskMount, UsedBytes: m.DiskUsedBytes, TotalBytes: m.DiskTotalBytes, UsedPct: m.DiskUsedPct}}
	}
	renderServerSection(u, p, trUI("挂载点"), func() {
		if len(mounts) == 0 && len(d.Inodes) == 0 {
			renderServerQuiet(u, p, trUI("暂无挂载点数据"))
		}
		for _, disk := range mounts {
			ui.Column(u).FillWidth().Gap(4).Children(func() {
				renderMetricLine(u, p, vault.RedactDisplay(disk.Mount, c.PrivacyMask), fmt.Sprintf("%.0f%%", disk.UsedPct), false)
				metricTrack(u, p, disk.UsedPct, 4)
				renderMetricLine(u, p, displayMetricFilesystem(disk.Filesystem, c.PrivacyMask), usageValue(disk.UsedBytes, disk.TotalBytes), false)
				if i := slices.IndexFunc(d.Inodes, func(in core.DiskInodeMetric) bool { return in.Mount == disk.Mount }); i >= 0 {
					in := d.Inodes[i]
					renderServerInfoRow(u, p, serverInfoRow{trUI("Inode 占用"), fmt.Sprintf("%.0f%%  (%d / %d)", in.UsedPct, in.Used, in.Total)})
				}
			})
		}
		if len(mounts) == 0 {
			for _, in := range d.Inodes {
				renderMetricGauge(u, p, vault.RedactDisplay(in.Mount, c.PrivacyMask)+trUI(" · Inode 占用"), fmt.Sprintf("%.0f%%", in.UsedPct), in.UsedPct)
			}
		}
	})
	renderServerSection(u, p, trUI("块设备"), func() {
		if len(d.BlockDevices) == 0 {
			renderServerQuiet(u, p, trUI("暂无块设备数据"))
			return
		}
		rows := make([][]string, 0, len(d.BlockDevices))
		for _, b := range d.BlockDevices {
			rows = append(rows, []string{b.Name, b.Size, b.Type, b.Model, displayMetricFilesystem(b.Mount, c.PrivacyMask)})
		}
		renderServerTable(u, p, "srv-blocks", []serverColumn{{trUI("设备"), 76}, {trUI("容量"), 66}, {trUI("类型"), 70}, {trUI("型号"), 164}, {trUI("挂载点"), 95}}, rows)
	})
	renderServerSection(u, p, trUI("交换空间"), func() {
		renderMetricGauge(u, p, trUI("已用 / 总量"), usageValue(m.SwapUsedBytes, m.SwapTotalBytes), percent(m.SwapUsedBytes, m.SwapTotalBytes))
	})
}

func (c *Controller) renderServerNetwork(u *ui.Context, p theme.Palette, tab *SessionTab) {
	m, d := tab.Metrics, serverDetail(tab.Metrics)
	ui.Row(u).FillWidth().Gap(8).Children(func() {
		renderServerMetricCard(u, p, theme.IconActivity, trUI("↓ 实时下行"), sampledNetworkRate(m.NetRateReady, m.NetRxBps), -1)
		renderServerMetricCard(u, p, theme.IconActivity, trUI("↑ 实时上行"), sampledNetworkRate(m.NetRateReady, m.NetTxBps), -1)
	})
	renderServerSection(u, p, trUI("流量与连接"), func() {
		renderServerInfoRow(u, p, serverInfoRow{trUI("累计接收"), serverMetricBytes(m.NetRxTotal, m.NetAvailable)})
		renderServerInfoRow(u, p, serverInfoRow{trUI("累计发送"), serverMetricBytes(m.NetTxTotal, m.NetAvailable)})
		if !tab.IsLocal {
			renderServerInfoRow(u, p, serverInfoRow{trUI("握手延迟"), firstServerValue(tab.RTTText, "—")})
		}
		renderServerInfoRow(u, p, serverInfoRow{trUI("默认网关"), firstServerValue(serverIPDisplay(d.DefaultGateway, c.PrivacyMask), "—")})
		renderServerInfoRow(u, p, serverInfoRow{trUI("DNS 服务器"), firstServerValue(serverSensitiveValue(strings.Join(d.DNSServers, " / "), c.PrivacyMask), "—")})
		if d.TCPStates != nil {
			ui.Row(u).FillWidth().Gap(5).Wrap().Children(func() {
				for _, name := range []string{"ESTABLISHED", "LISTEN", "TIME_WAIT", "CLOSE_WAIT"} {
					renderServerPill(u, p, fmt.Sprintf("%s %d", name, d.TCPStates[name]), "neutral")
				}
			})
		}
	})
	renderServerSection(u, p, trUI("网卡接口"), func() {
		if len(d.Interfaces) == 0 {
			renderServerQuiet(u, p, trUI("暂无网卡数据"))
		}
		for _, iface := range d.Interfaces {
			ui.Column(u).FillWidth().Padding(7, 0).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Row(u).Gap(7).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(u, iface.Name).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
					state, tone := iface.State, "neutral"
					if state == "UP" {
						state, tone = trUI("启用"), "green"
					} else if state == "DOWN" {
						state = trUI("停用")
					}
					renderServerPill(u, p, state, tone)
				})
				for _, row := range []serverInfoRow{
					{"IPv4", serverSensitiveValue(strings.Join(iface.IPv4, " / "), c.PrivacyMask)},
					{"IPv6", serverSensitiveValue(strings.Join(iface.IPv6, " / "), c.PrivacyMask)},
					{"MAC", serverSensitiveValue(iface.MAC, c.PrivacyMask)}, {"MTU", serverCount(iface.MTU, iface.MTU > 0)},
				} {
					renderServerInfoRow(u, p, row)
				}
			})
		}
	})
	renderServerSection(u, p, trUI("监听端口"), func() {
		if len(d.ListeningPorts) == 0 {
			renderServerQuiet(u, p, trUI("暂无监听端口数据"))
			return
		}
		rows := make([][]string, 0, len(d.ListeningPorts))
		for _, port := range d.ListeningPorts {
			addr := net.JoinHostPort(serverIPDisplay(port.LocalAddr, c.PrivacyMask), strconv.Itoa(port.Port))
			rows = append(rows, []string{port.Proto, addr, port.Process, serverCount(port.PID, port.PID > 0)})
		}
		renderServerTable(u, p, "srv-ports", []serverColumn{{trUI("协议"), 63}, {trUI("地址:端口"), 212}, {trUI("进程"), 110}, {"PID", 52}}, rows)
	})
}

func (c *Controller) renderServerProcesses(u *ui.Context, p theme.Palette, tab *SessionTab, v *serverInfoView) {
	m, d := tab.Metrics, serverDetail(tab.Metrics)
	renderServerSection(u, p, trUI("进程计数"), func() {
		for _, row := range []serverInfoRow{{trUI("总进程"), serverCount(d.TotalProcesses, d.HasProcessCounts || d.TotalProcesses > 0)},
			{trUI("运行中"), serverCount(d.RunningProcesses, d.HasProcessCounts)}, {trUI("僵尸进程"), serverCount(d.ZombieProcesses, d.HasProcessCounts)}} {
			renderServerInfoRow(u, p, row)
		}
	})
	renderServerSection(u, p, trUI("Top 进程"), func() {
		windowsLocal := tab.IsLocal && runtime.GOOS == "windows"
		order := v.processOrder
		if windowsLocal {
			order = 1
		} else {
			ui.Row(u).Children(func() {
				renderSegmentedPills(u, p, "srv-proc-order", []string{trUI("按 CPU"), trUI("按内存")}, order, func(next int) { v.processOrder = next })
			})
		}
		processes := d.TopCPU
		if order == 1 {
			processes = d.TopMemory
		}
		if len(processes) == 0 && len(m.Processes) > 0 && !windowsLocal {
			processes = make([]core.ProcessMetric, 0, len(m.Processes))
			for _, item := range m.Processes {
				processes = append(processes, core.ProcessMetric{PID: item.PID, User: item.User, CPUPct: item.CPUPct, MemPct: item.MemPct, Command: item.Command})
			}
			slices.SortStableFunc(processes, func(a, b core.ProcessMetric) int {
				if order == 1 {
					return scoreOrder(a.MemPct, b.MemPct)
				}
				return scoreOrder(a.CPUPct, b.CPUPct)
			})
		}
		if len(processes) == 0 {
			renderServerQuiet(u, p, trUI("暂无进程数据"))
			return
		}
		rows := make([][]string, 0, len(processes))
		for _, process := range processes {
			cpu := fmt.Sprintf("%.1f%%", process.CPUPct)
			if windowsLocal {
				cpu = "—"
			}
			rows = append(rows, []string{strconv.Itoa(process.PID), serverIPDisplay(process.User, c.PrivacyMask), cpu,
				fmt.Sprintf("%.1f%%", process.MemPct), vault.RedactDisplay(process.Command, c.PrivacyMask)})
		}
		renderServerTable(u, p, "srv-procs", []serverColumn{{"PID", 65}, {trUI("用户"), 100}, {"CPU %", 77}, {trUI("内存 %"), 76}, {trUI("进程名"), 156}}, rows)
	})
	renderServerSection(u, p, trUI("Systemd 服务"), func() {
		renderServerInfoRow(u, p, serverInfoRow{trUI("运行服务"), serverCount(d.ActiveServices, d.HasActiveServices || d.ActiveServices > 0)})
		renderServerInfoRow(u, p, serverInfoRow{trUI("失败服务"), firstServerValue(strings.Join(d.FailedServices, " / "), "—")})
	})
	renderServerSection(u, p, trUI("当前在线用户"), func() {
		if len(d.LoggedInUsers) == 0 {
			renderServerQuiet(u, p, trUI("暂无在线用户数据"))
			return
		}
		rows := make([][]string, 0, len(d.LoggedInUsers))
		for _, user := range d.LoggedInUsers {
			rows = append(rows, []string{serverIPDisplay(user.User, c.PrivacyMask), user.TTY, serverSensitiveValue(user.From, c.PrivacyMask), user.LoginAt})
		}
		renderServerTable(u, p, "srv-online", []serverColumn{{trUI("用户"), 88}, {"TTY", 75}, {trUI("来源"), 128}, {trUI("登录时间"), 150}}, rows)
	})
}

func scoreOrder(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	default:
		return 0
	}
}

func (c *Controller) renderServerEnvironment(u *ui.Context, p theme.Palette, d *core.ServerDetailSnapshot) {
	if d == nil {
		d = &core.ServerDetailSnapshot{}
	}
	renderServerSection(u, p, trUI("容器"), func() {
		if len(d.Containers) == 0 {
			renderServerQuiet(u, p, trUI("暂无容器数据"))
		}
		for _, container := range d.Containers {
			ui.Column(u).FillWidth().Padding(7, 0).Gap(4).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Row(u).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(u, container.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
					renderServerPill(u, p, container.Runtime, "neutral")
					tone := "neutral"
					if strings.HasPrefix(container.Status, "Up") {
						tone = "green"
					} else if strings.HasPrefix(container.Status, "Exited") {
						tone = "amber"
					}
					renderServerPill(u, p, container.Status, tone)
				})
				renderServerInfoRow(u, p, serverInfoRow{trUI("镜像"), serverSensitiveValue(container.Image, c.PrivacyMask)})
				renderServerInfoRow(u, p, serverInfoRow{trUI("端口"), serverSensitiveValue(container.Ports, c.PrivacyMask)})
			})
		}
	})
	renderServerSection(u, p, trUI("运行环境与版本"), func() {
		if len(d.Runtimes) == 0 {
			renderServerQuiet(u, p, trUI("暂无运行环境数据"))
		}
		ui.Row(u).FillWidth().Gap(6).Wrap().Children(func() {
			for _, rt := range d.Runtimes {
				label := rt.Version
				if !strings.HasPrefix(strings.ToLower(rt.Version), strings.ToLower(rt.Name)) {
					label = rt.Name + "  " + rt.Version
				}
				renderServerPill(u, p, label, "neutral")
			}
		})
		renderServerInfoRow(u, p, serverInfoRow{trUI("防火墙状态"), firstServerValue(d.FirewallStatus, "—")})
	})
	renderServerSection(u, p, trUI("最近登录"), func() {
		if len(d.RecentLogins) == 0 {
			renderServerQuiet(u, p, trUI("暂无登录记录"))
		} else if c.PrivacyMask {
			renderServerQuiet(u, p, fmt.Sprintf(trUI("已隐藏 %d 条登录记录"), len(d.RecentLogins)))
		} else {
			for _, line := range d.RecentLogins {
				ui.Text(u, line).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextPrimary).MinWidth(0)
			}
		}
	})
}

type serverColumn struct {
	label string
	width float32
}

func renderServerTable(u *ui.Context, p theme.Palette, key string, cols []serverColumn, values [][]string) {
	const rowHeight = 28
	var width float32
	for _, col := range cols {
		width += col.width
	}
	ui.ScrollHorizontal(u.Key(key)).FillWidth().MinWidth(0).Height(rowHeight*float32(len(values)+1) + 5).Children(func() {
		ui.Column(u).MinWidth(width).Grow(1).Shrink(0).Children(func() {
			row := func(contents []string, header bool) {
				el := ui.Row(u).FillWidth().Height(rowHeight).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle)
				ink := p.TextPrimary
				if header {
					el.Background(p.Dock).Radius(theme.RadiusGroup)
					ink = p.TextSecondary
				}
				el.Children(func() {
					for i, col := range cols {
						text := col.label
						if !header {
							text = firstServerValue(contents[i], "—")
						}
						ui.Row(u).Width(col.width).Shrink(0).MinWidth(0).Padding(0, 7).Children(func() {
							cell := ui.Text(u, text).FontSize(11.5).TextColor(ink).SingleLine().MinWidth(0).Ellipsis("…")
							if !header {
								cell.Tooltip(text)
							}
						})
					}
				})
			}
			row(nil, true)
			for _, cells := range values {
				row(cells, false)
			}
		})
	})
}
