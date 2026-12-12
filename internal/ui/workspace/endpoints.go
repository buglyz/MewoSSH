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

// Connection labels conceal the endpoint even for loopback and wildcard
// hosts; forwarding routes keep their local bind addresses for debugging.
func displayConnectionEndpoint(host string, port int, mask bool) string {
	name := displayHost(host, mask)
	if mask && name != "" && name == displayHost(host, false) {
		name = "•••"
	}
	return displayNetworkEndpoint(name, port, false)
}

func (c *Controller) maskEndpoint(user, host string, port int) string {
	if port == 22 {
		port = 0
	}
	addr := displayConnectionEndpoint(host, port, c.PrivacyMask)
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
		masked := displayConnectionEndpoint(host, port, true)
		if username != "" {
			return "•••@" + masked
		}
		return masked
	}
	return redactEndpointLabel(conn.Name, conn.Username, strings.Trim(conn.Host, "[]"))
}

func redactEndpointLabel(label, user, host string) string {
	folded := strings.ToLower(label)
	if user != "" && strings.Contains(folded, strings.ToLower(user)) ||
		host != "" && strings.Contains(folded, strings.ToLower(host)) {
		return "•••"
	}
	return vault.RedactDisplay(label, true)
}

func (c *Controller) displayFileLabel(tab *SessionTab, text string) string {
	if !c.PrivacyMask {
		return text
	}
	// Mask only the affected path components. A home directory containing
	// the login must not turn every search hit into the same label.
	user, host := tab.ConnCfg.Username, strings.Trim(tab.ConnCfg.Host, "[]")
	if !strings.Contains(text, "/") {
		return redactEndpointLabel(text, user, host)
	}
	parts := strings.Split(text, "/")
	for i, part := range parts {
		parts[i] = redactEndpointLabel(part, user, host)
	}
	return strings.Join(parts, "/")
}

func (c *Controller) displaySessionName(tab *SessionTab) string {
	conn := tab.ConnCfg
	conn.Name = tab.Title
	if tab.IsLocal {
		conn.Name = trUI(tab.Title)
	}
	return c.displayConnectionName(conn)
}

func (c *Controller) displaySessionTabLabel(tab *SessionTab) string {
	name := c.displaySessionName(tab)
	var count, ordinal int
	for _, other := range c.Sessions {
		if sameSessionHost(tab, other) {
			count++
			if tab == other {
				ordinal = count
			}
		}
	}
	if count > 1 && ordinal > 0 {
		return fmt.Sprintf("%s #%d", name, ordinal)
	}
	return name
}

func sameSessionHost(a, b *SessionTab) bool {
	if a.IsLocal || b.IsLocal {
		return a.IsLocal && b.IsLocal
	}
	if a == b {
		return true
	}
	x, y := a.ConnCfg, b.ConnCfg
	return x.ID != "" && x.ID == y.ID || x.Host != "" && x.Username == y.Username &&
		strings.EqualFold(strings.Trim(x.Host, "[]"), strings.Trim(y.Host, "[]")) && x.Port == y.Port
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
	route := trUI("本机 → ")
	if len(hops) > 0 {
		route += strings.Join(hops, " → ") + " → "
	}
	route += port
	ui.Row(u).MinWidth(0).Gap(7).AlignItems(ui.Center).Clip().Tooltip(route).Children(func() {
		ui.Text(u, trUI("本机")).FontSize(11.5).TextColor(p.TextSecondary).Shrink(0).SingleLine()
		if len(hops) > 0 {
			renderTopologyArrow(u, p.TextMuted, 14)
			ui.Text(u, fmt.Sprintf(trUI("%d 跳"), len(hops))).FontSize(11.5).TextColor(p.TextSecondary).Shrink(0).SingleLine()
		}
		ink := p.TextSecondary
		if connected {
			ink = p.Live
		}
		renderTopologyArrow(u, ink, 14)
		ui.Text(u, port).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(ink).Shrink(0).SingleLine()
	})
}
