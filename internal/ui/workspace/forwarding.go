package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"
)

var forwardKinds = []string{"L", "D", "R"}

func newTunnelDraft(rule core.PortForwardRule) TunnelDraft {
	d := TunnelDraft{Open: true, EditingID: rule.ID, Name: rule.Name, ConnectionID: rule.ConnectionID,
		BindAddr: rule.BindAddr, BindPort: strconv.Itoa(rule.BindPort), TargetHost: rule.TargetHost,
		TargetPort: strconv.Itoa(rule.TargetPort), AutoStart: rule.AutoStart, Standalone: rule.Standalone}
	if rule.ID == "" {
		d.Name, d.BindAddr, d.BindPort, d.TargetHost, d.TargetPort = "Local-Forward", "127.0.0.1", "15432", "127.0.0.1", "5432"
	}
	if d.BindAddr == "" {
		d.BindAddr = "127.0.0.1"
	}
	if d.TargetPort == "0" {
		d.TargetPort = ""
	}
	for i, kind := range forwardKinds {
		if kind == rule.Kind {
			d.KindIdx = i
			break
		}
	}
	return d
}

func forwardHost(input string) (string, bool) {
	host := strings.TrimSpace(input)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host, true
	}
	if host == "" {
		return "", false
	}
	for _, r := range host {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '-' && r != '_' {
			return "", false
		}
	}
	return host, true
}

func (d TunnelDraft) rule() (core.PortForwardRule, error) {
	r := core.PortForwardRule{ID: d.EditingID, ConnectionID: d.ConnectionID, Name: strings.TrimSpace(d.Name),
		AutoStart: d.AutoStart, Standalone: d.Standalone}
	if r.Name == "" {
		return r, errors.New("请输入规则名称")
	}
	if d.KindIdx < 0 || d.KindIdx >= len(forwardKinds) {
		return r, errors.New("请选择转发类型")
	}
	r.Kind = forwardKinds[d.KindIdx]
	if r.ConnectionID == "" {
		return r, errors.New("请选择承载主机")
	}
	var ok bool
	if r.BindAddr, ok = forwardHost(d.BindAddr); !ok {
		return r, errors.New("请输入有效的监听地址")
	}
	port, err := strconv.Atoi(strings.TrimSpace(d.BindPort))
	if err != nil || port < 0 || port > 65535 {
		return r, errors.New("监听端口应为 0–65535")
	}
	r.BindPort = port
	if r.Kind != "D" {
		if r.TargetHost, ok = forwardHost(d.TargetHost); !ok {
			return r, errors.New("请输入有效的目标地址")
		}
		port, err = strconv.Atoi(strings.TrimSpace(d.TargetPort))
		if err != nil || port < 1 || port > 65535 {
			return r, errors.New("目标端口应为 1–65535")
		}
		r.TargetPort = port
	}
	return r, nil
}

func (c *Controller) forwardingHost(id string) (core.Connection, bool) {
	for _, conn := range c.Connections {
		if conn.ID == id {
			return conn, true
		}
	}
	return core.Connection{}, false
}

func (c *Controller) renderNewTunnelModal(u *ui.Context, p theme.Palette) {
	d := &c.TunnelModal
	open := &d.Open
	if d.Busy {
		busyOpen := true
		open = &busyOpen
	}
	renderModalShell(u, p, open, 476, func() {
		ui.Column(u).FillWidth().Children(func() {
			title, action := "新建转发规则", "保存"
			if d.Removing {
				title, action = "删除转发规则", "删除规则"
			} else if d.EditingID != "" {
				title = "编辑转发规则"
			}
			close := func() { d.Open = false }
			renderAssetDialogHeader(u, p, "tun-x", title, d.Busy, close)
			_, winHeight := u.Size()
			ui.Scroll(u).MaxHeight(max(160, winHeight-132)).FillWidth().Children(func() {
				ui.Column(u).Padding(16, 20).Gap(10).FillWidth().Children(func() {
					if d.Removing {
						ui.Text(u, "「"+d.Name+"」将从列表移除。").FontSize(12.5).TextColor(p.TextPrimary)
					} else {
						renderFormInputRow(u, p, "tun-name", "名称", "例如：数据库转发", &d.Name, false)
						renderSegmentedPills(u, p, "tun-kind", []string{"-L 本地", "-D SOCKS5", "-R 远端"}, d.KindIdx, func(idx int) {
							if !d.Busy {
								d.KindIdx, d.ErrorMsg = idx, ""
							}
						})
						choices := make([]assetChoice, 0, len(c.Connections))
						for _, conn := range c.Connections {
							choices = append(choices, assetChoice{conn.ID, c.displayConnectionName(conn) + " · " + c.maskEndpoint(conn.Username, conn.Host, conn.Port)})
						}
						fallback := "选择承载主机"
						if len(choices) == 0 {
							fallback = "暂无已保存主机"
						} else if d.ConnectionID != "" {
							fallback = "原承载主机已移除"
						}
						renderAssetSelect(u, p, "tun-conn-pick", "承载主机", fallback, &d.ConnectionID, choices, d.Busy)
						if c.PrivacyMask {
							ui.Row(u).Justify(ui.End).FillWidth().Children(func() {
								label := "显示配置地址"
								if d.RevealAddresses {
									label = "隐藏配置地址"
								}
								if assetAction(u, p, "tun-reveal-addresses", label, false, false, d.Busy).Clicked() {
									d.RevealAddresses = !d.RevealAddresses
								}
							})
						}
						bind, dest := "本机监听地址", "远端目标地址"
						if d.KindIdx == 2 {
							bind, dest = "SSH 服务端监听地址", "本机目标地址"
						}
						ui.Row(u).Gap(10).FillWidth().Children(func() {
							ui.Column(u).Grow(1).Children(func() {
								renderForwardHostInput(u, p, "tun-baddr", bind, &d.BindAddr, c.PrivacyMask && !d.RevealAddresses)
							})
							ui.Column(u).Width(116).Children(func() {
								renderFormInputRow(u, p, "tun-bport", "监听端口", "0 为自动分配", &d.BindPort, true)
							})
						})
						if d.KindIdx != 1 {
							ui.Row(u).Gap(10).FillWidth().Children(func() {
								ui.Column(u).Grow(1).Children(func() {
									renderForwardHostInput(u, p, "tun-thost", dest, &d.TargetHost, c.PrivacyMask && !d.RevealAddresses)
								})
								ui.Column(u).Width(116).Children(func() {
									renderFormInputRow(u, p, "tun-tport", "目标端口", "5432", &d.TargetPort, true)
								})
							})
						}
						renderPrefSwitchCompact(u, p, "tun-auto", "随主机连接自动开启", d.AutoStart, func() {
							if !d.Busy {
								d.AutoStart = !d.AutoStart
							}
						})
						renderPrefSwitchCompact(u, p, "tun-independent", "使用独立 SSH 连接", d.Standalone, func() {
							if !d.Busy {
								d.Standalone = !d.Standalone
							}
						})
					}
					if d.ErrorMsg != "" {
						ui.Text(u, d.ErrorMsg).FontSize(11.5).TextColor(p.Vermilion)
					}
				})
			})
			ui.Row(u).Height(50).Padding(0, 20).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
				Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if assetAction(u, p, "tun-cancel", "取消", false, false, d.Busy).Clicked() {
					close()
				}
				if assetAction(u, p, "tun-save", action, !d.Removing, d.Removing, d.Busy).Clicked() {
					c.saveTunnelDraft()
				}
			})
		})
	})
}

func renderForwardHostInput(u *ui.Context, p theme.Palette, key, label string, value *string, mask bool) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
		ui.Row(u).Height(36).Padding(0, 11).Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).Children(func() {
			inp := ui.TextInputBase(u.Key(key), value).Label(label).Placeholder("127.0.0.1").PlaceholderColor(p.TextMuted).
				Grow(1).MinWidth(0).Font(theme.ContextMono(u)).FontSize(12)
			if mask && displayHost(*value, true) != displayHost(*value, false) {
				inp.Password()
			}
		})
	})
}

func (c *Controller) saveTunnelDraft() {
	draft := c.TunnelModal
	if draft.EditingID != "" && (c.ConnectingTunnels[draft.EditingID] || (!draft.Removing && c.Tunnels.Stats(draft.EditingID).Active)) {
		c.TunnelModal.ErrorMsg = "请先停止转发"
		return
	}
	var rule core.PortForwardRule
	if !draft.Removing {
		var err error
		if rule, err = draft.rule(); err != nil {
			c.TunnelModal.ErrorMsg = err.Error()
			return
		}
		if _, ok := c.forwardingHost(rule.ConnectionID); !ok {
			c.TunnelModal.ErrorMsg = "请选择有效的承载主机"
			return
		}
	}
	c.TunnelModal.Busy, c.TunnelModal.ErrorMsg = true, ""
	go func() {
		ctx := context.Background()
		var err error
		message := "已保存转发：" + rule.Name
		if draft.Removing {
			err = c.Store.DeletePortForward(ctx, draft.EditingID)
			if err == nil {
				c.stopTunnel(draft.EditingID)
			}
			message = "已删除转发：" + draft.Name
		} else {
			_, err = c.Store.SavePortForward(ctx, rule)
		}
		c.PostUI(func() {
			c.TunnelModal.Busy = false
			if err != nil {
				c.TunnelModal.ErrorMsg = vault.SanitizeLogText(err.Error())
				return
			}
			c.TunnelModal.Open = false
			c.ReloadAllFromDB(ctx)
			c.PushToast(ToastSuccess, message)
		})
	}()
}

func (c *Controller) ToggleTunnelRule(rule core.PortForwardRule) {
	c.Vault.TouchActivity()
	if c.ConnectingTunnels[rule.ID] {
		return
	}
	if !c.Tunnels.Stats(rule.ID).Active {
		c.startTunnelRule(rule)
		return
	}
	c.ConnectingTunnels[rule.ID] = true
	go func() {
		c.stopTunnel(rule.ID)
		c.PostUI(func() {
			delete(c.ConnectingTunnels, rule.ID)
			c.PushToast(ToastInfo, "已停止转发："+rule.Name)
			c.RefreshTrayMenu()
		})
	}()
}

func (c *Controller) stopTunnel(id string) {
	c.Tunnels.Stop(id)
	c.standaloneMu.Lock()
	result := c.standaloneConns[id]
	delete(c.standaloneConns, id)
	c.standaloneMu.Unlock()
	if result != nil {
		_ = result.CloseAll()
	}
}

func (c *Controller) startTunnelRule(rule core.PortForwardRule) {
	if c.ConnectingTunnels[rule.ID] || c.Tunnels.Stats(rule.ID).Active {
		return
	}
	target, ok := c.forwardingHost(rule.ConnectionID)
	if !ok {
		c.PushToast(ToastError, "请选择有效的承载主机")
		return
	}
	var client *gossh.Client
	if !rule.Standalone {
		for _, tab := range c.Sessions {
			if !tab.IsLocal && tab.State == SessionConnected && tab.ConnCfg.ID == rule.ConnectionID && tab.DialRes != nil {
				client = tab.DialRes.Client
				break
			}
		}
	}
	// The snapshots keep an in-flight connection independent of edits to saved assets.
	conns, keys, proxies := c.Connections, c.SSHKeys, c.Proxies
	c.ConnectingTunnels[rule.ID] = true
	toastID := c.PushToast(ToastLoading, "正在开启转发："+rule.Name)
	go func() {
		var standalone *mewossh.DialResult
		var err error
		if client == nil {
			standalone, err = c.dialForwardHost(target, conns, keys, proxies)
			if err == nil {
				client = standalone.Client
			}
		}
		if err == nil {
			err = c.Tunnels.Start(rule, client)
		}
		c.standaloneMu.Lock()
		select {
		case <-c.closed:
			c.standaloneMu.Unlock()
			c.Tunnels.Stop(rule.ID)
			if standalone != nil {
				_ = standalone.CloseAll()
			}
			return
		default:
		}
		if err == nil && standalone != nil {
			c.standaloneConns[rule.ID] = standalone
		}
		c.standaloneMu.Unlock()
		if standalone != nil {
			if err != nil {
				_ = standalone.CloseAll()
			} else {
				go c.watchStandaloneForward(rule.ID, standalone)
			}
		}
		c.PostUI(func() {
			delete(c.ConnectingTunnels, rule.ID)
			if err != nil {
				message := "启动转发失败：" + vault.SanitizeLogText(err.Error())
				if c.PrivacyMask {
					message = fmt.Sprintf("启动转发失败 · 监听端口 %d", rule.BindPort)
				}
				c.FinishToast(toastID, ToastError, message)
			} else {
				c.FinishToast(toastID, ToastSuccess, "已开启转发："+rule.Name)
			}
			c.RefreshTrayMenu()
		})
	}()
}

func (c *Controller) dialForwardHost(target core.Connection, connections []core.Connection, keys []core.SSHKeyRecord, proxies []core.ProxyConfig) (*mewossh.DialResult, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	chain, err := c.resolveHopChainFrom(ctx, target, connections, keys, proxies)
	if err != nil {
		return nil, err
	}
	defer clearRouteSecrets(chain)
	return mewossh.DialChain(ctx, chain, c.Verifier, func(host, question string, echo bool) (string, error) {
		return c.promptInteractiveAuthFromWorker(ctx, authConnectionID(chain, host), host, question, echo)
	})
}

func (c *Controller) watchStandaloneForward(id string, result *mewossh.DialResult) {
	_ = result.Client.Wait()
	c.standaloneMu.Lock()
	ownsResult := c.standaloneConns[id] == result
	if ownsResult {
		delete(c.standaloneConns, id)
	}
	c.standaloneMu.Unlock()
	if ownsResult {
		c.Tunnels.StopClient(result.Client)
		_ = result.CloseAll()
		c.PostUI(c.RefreshTrayMenu)
	}
}

func (c *Controller) renderForwardRow(u *ui.Context, p theme.Palette, pf core.PortForwardRule) {
	st := c.Tunnels.Stats(pf.ID)
	busy := c.ConnectingTunnels[pf.ID]
	route := c.forwardRoute(pf, st.BoundAddr)
	status, statusInk := "已停止", p.TextMuted
	if busy {
		status, statusInk = "处理中…", p.Live
	} else if st.LastError != "" {
		status, statusInk = st.LastError, p.Vermilion
		if c.PrivacyMask {
			status = fmt.Sprintf("转发异常 · :%d", pf.BindPort)
		}
	} else if st.Active {
		status = fmt.Sprintf("%d 连接 · %s/s · 累计 %s", st.ActiveConns, mewosftp.FormatIECBytes(st.BytesPerSec), mewosftp.FormatIECBytes(st.TotalBytes))
		statusInk = p.Live
	}
	ui.Row(u.Key("pf-row-"+pf.ID)).Padding(9, 12).Gap(8).Radius(9).FillWidth().AlignItems(ui.Center).
		Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
		ui.Column(u).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(u).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(u, "-"+pf.Kind).Font(theme.ContextMono(u)).FontSize(11).FontWeight(600).TextColor(p.Live)
				ui.Text(u, pf.Name).Grow(1).MinWidth(0).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				if pf.AutoStart {
					ui.Text(u, "自动").FontSize(10.5).TextColor(p.TextSecondary)
				}
				if pf.Standalone {
					ui.Text(u, "独立").FontSize(10.5).TextColor(p.TextSecondary)
				}
			})
			host, ok := c.forwardingHost(pf.ConnectionID)
			if ok {
				route = host.Name + " · " + route
			} else {
				route = "未绑定主机 · " + route
			}
			ui.Text(u, route).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
				FillWidth().MinWidth(0).SingleLine().Ellipsis("…").Tooltip(route)
		})
		ui.Text(u, status).Width(160).MinWidth(0).FontSize(11).TextColor(statusInk).SingleLine().Ellipsis("…").Tooltip(status)
		if st.BoundAddr != "" {
			if assetAction(u, p, "pf-copy-"+pf.ID, "复制监听地址", false, false, false).Clicked() {
				mygo.Clipboard.WriteText(st.BoundAddr)
				c.PushToast(ToastSuccess, "已复制监听地址")
			}
		}
		if !st.Active && !busy {
			if assetAction(u, p, "pf-edit-"+pf.ID, "编辑", false, false, false).Clicked() {
				c.TunnelModal = newTunnelDraft(pf)
			}
			if assetAction(u, p, "pf-rm-"+pf.ID, "删除", false, true, false).Clicked() {
				c.TunnelModal = TunnelDraft{Open: true, Removing: true, EditingID: pf.ID, Name: pf.Name}
			}
		}
		label := "启动 " + pf.Name
		if st.Active {
			label = "停止 " + pf.Name
		}
		sw := ui.ButtonBase(u.Key("pf-sw-" + pf.ID)).Label(label).Tooltip(label).Padding(3).Radius(12).Disabled(busy)
		hovered, pressed := sw.Hovered(), sw.Pressed()
		sw.Children(func() {
			if busy {
				ui.Row(u).Size(30, 16).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Spinner(u).FontSize(12).TextColor(p.Live)
				})
			} else {
				renderToggleSwitch(u, p, st.Active, hovered, pressed)
			}
		})
		if sw.Clicked() {
			c.ToggleTunnelRule(pf)
		}
	})
}

func (c *Controller) forwardRoute(rule core.PortForwardRule, bound string) string {
	listener := displayNetworkEndpoint(rule.BindAddr, rule.BindPort, c.PrivacyMask)
	if host, port, err := net.SplitHostPort(bound); err == nil {
		p, _ := strconv.Atoi(port)
		listener = displayNetworkEndpoint(host, p, c.PrivacyMask)
	} else if rule.BindPort == 0 {
		listener += ":自动端口"
	}
	if rule.Kind == "D" {
		return listener + " → SOCKS5"
	}
	target := displayNetworkEndpoint(rule.TargetHost, rule.TargetPort, c.PrivacyMask)
	if rule.Kind == "R" {
		return "远端 " + listener + " → 本机 " + target
	}
	return "本机 " + listener + " → 远端 " + target
}
