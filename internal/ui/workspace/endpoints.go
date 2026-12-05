package workspace

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

func displayHost(host string, mask bool) string {
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	if !mask || host == "" || strings.EqualFold(host, "localhost") {
		return host
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.IsLoopback() || addr.IsUnspecified() {
			return host
		}
		if addr.Is4() {
			octets := addr.As4()
			return fmt.Sprintf("%d.•••.%d", octets[0], octets[3])
		}
	}
	return "•••"
}

func displayNetworkEndpoint(host string, port int, mask bool) string {
	host = displayHost(host, mask)
	if port > 0 {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return host
}

func (c *Controller) maskEndpoint(user, host string, port int) string {
	if port == 22 {
		port = 0
	}
	addr := displayNetworkEndpoint(host, port, c.PrivacyMask)
	if user == "" {
		return addr
	}
	if c.PrivacyMask {
		user = "•••"
	}
	return user + "@" + addr
}

func (c *Controller) displayConnectionName(conn core.Connection) string {
	if !c.PrivacyMask || conn.Host == "" {
		return conn.Name
	}
	name := strings.TrimSpace(conn.Name)
	endpoint := name
	username := ""
	if user, addr, ok := strings.Cut(name, "@"); ok {
		username, endpoint = user, addr
	}
	host, port := endpoint, 0
	if h, p, err := net.SplitHostPort(endpoint); err == nil {
		host = h
		port, _ = strconv.Atoi(p)
	}
	if strings.EqualFold(strings.Trim(host, "[]"), strings.Trim(conn.Host, "[]")) {
		masked := displayNetworkEndpoint(host, port, true)
		if username != "" {
			return "•••@" + masked
		}
		return masked
	}
	return vault.RedactDisplay(conn.Name, true, conn.Username)
}

func (c *Controller) displaySessionName(tab *SessionTab) string {
	conn := tab.ConnCfg
	conn.Name = tab.Title
	return c.displayConnectionName(conn)
}

func (c *Controller) displayJumpRef(ref string) string {
	if !c.PrivacyMask {
		return ref
	}
	for _, conn := range c.Connections {
		if ref == conn.ID || ref == conn.Host || strings.EqualFold(ref, conn.Name) {
			return c.maskEndpoint(conn.Username, conn.Host, conn.Port)
		}
	}
	if jc, err := core.ParseQuickConnect(ref); err == nil {
		return c.maskEndpoint(jc.Username, jc.Host, jc.Port)
	}
	return "•••"
}

func (c *Controller) renderHostRoute(u *ui.Context, p theme.Palette, conn core.Connection, connected bool) {
	hops := make([]string, len(conn.JumpChain))
	for i, ref := range conn.JumpChain {
		hops[i] = c.displayJumpRef(ref)
	}
	port := fmt.Sprintf(":%d", conn.Port)
	route := "本机 → "
	if len(hops) > 0 {
		route += strings.Join(hops, " → ") + " → "
	}
	route += port
	ui.Row(u).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Clip().Tooltip(route).Children(func() {
		ui.Text(u, "本机").FontSize(11.5).TextColor(p.TextSecondary).Shrink(0).SingleLine()
		if len(hops) > 0 {
			renderTopologyArrow(u, p.TextMuted, 14)
			ui.Text(u, fmt.Sprintf("%d 跳", len(hops))).FontSize(11.5).TextColor(p.TextSecondary).Shrink(0).SingleLine()
		}
		ink := p.TextSecondary
		if connected {
			ink = p.Live
		}
		renderTopologyArrow(u, ink, 14)
		ui.Text(u, port).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(ink).Shrink(0).SingleLine()
	})
}
