package workspace

import (
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

const (
	hostNewConnectionWidth = 34
	hostTableGap           = 10
	hostTablePadding       = 12
	workspaceHostGlyph     = 25
)

type hostDirectoryFilter struct {
	query, group, folder, tag string
	favorites                 bool
}

type hostFilterFields struct {
	name, host, group, user, folder string
	favorite                        bool
}

func hostFields(cn core.Connection) hostFilterFields {
	return hostFilterFields{cn.Name, cn.Host, cn.GroupName, cn.Username, cn.FolderID, cn.Favorite}
}

type hostFilterEntry struct {
	hostFilterFields
	tags       []string
	searchable string
}

const hostVirtualThreshold = 12

type hostDirectoryCache struct {
	list    ui.ListState
	filter  hostDirectoryFilter
	entries []hostFilterEntry
	indexes []int
}

func (c *Controller) visibleHostIndexes() []int {
	filter := hostDirectoryFilter{c.SearchQuery, c.HomeFilter, c.ActiveFolderID, c.ActiveTagFilter, c.OnlyFavorites}
	cache := &c.hostDirectory
	// Compare only the inputs the directory uses. A refresh or edit can keep
	// the same number of hosts, and tags may change in place.
	sameCatalog := slices.EqualFunc(cache.entries, c.Connections, func(entry hostFilterEntry, cn core.Connection) bool {
		return entry.hostFilterFields == hostFields(cn) && slices.Equal(entry.tags, cn.Tags)
	})
	if sameCatalog && filter == cache.filter {
		return cache.indexes
	}
	if filter != cache.filter || !sameCatalog && len(c.Connections) <= hostVirtualThreshold {
		cache.list = ui.ListState{}
	}
	if !sameCatalog {
		cache.entries = make([]hostFilterEntry, len(c.Connections))
		for i, cn := range c.Connections {
			cache.entries[i] = hostFilterEntry{hostFilterFields: hostFields(cn), tags: slices.Clone(cn.Tags)}
		}
	}

	query := strings.ToLower(strings.TrimSpace(filter.query))
	var out []int
	for i := range cache.entries {
		entry := &cache.entries[i]
		switch {
		case filter.favorites && !entry.favorite:
			continue
		case filter.folder != "" && entry.folder != filter.folder:
			continue
		case filter.folder == "" && !filter.favorites && filter.group != "全部主机" && entry.group != filter.group:
			continue
		case filter.tag != "" && !slices.Contains(entry.tags, filter.tag):
			continue
		}
		if query != "" {
			if entry.searchable == "" {
				entry.searchable = strings.ToLower(entry.name + " " + entry.host + " " + entry.group + " " + entry.user + " " + strings.Join(entry.tags, " "))
			}
			if !strings.Contains(entry.searchable, query) {
				continue
			}
		}
		out = append(out, i)
	}
	cache.filter, cache.indexes = filter, out
	return out
}

func (c *Controller) connectSelectedHost(indexes []int) {
	if slices.Contains(indexes, c.SelectedConn) {
		c.ConnectSSH(c.Connections[c.SelectedConn])
	}
}

func (c *Controller) renderHostDirectoryList(u *ui.Context, p theme.Palette, backdrop windowBackdrop, columns []ui.Track, indexes []int, blocked bool) {
	if len(indexes) == 0 {
		ui.Row(u).FillWidth().Padding(24).Radius(9).Background(p.SubSheet).Border(1, p.BorderSubtle).Gap(8).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(u, theme.IconSearch).FontSize(14).TextColor(p.TextMuted)
			ui.Text(u, trUI("没有匹配的主机")).FontSize(12.5).TextColor(p.TextSecondary)
		})
		return
	}
	focusIndex := -1
	if !blocked {
		up, down := u.Shortcut(0, ui.KeyUp), u.Shortcut(0, ui.KeyDown)
		home, end := u.Shortcut(0, ui.KeyHome), u.Shortcut(0, ui.KeyEnd)
		if up || down || home || end {
			at := slices.Index(indexes, c.SelectedConn)
			switch {
			case home:
				at = 0
			case end, up && at < 0:
				at = len(indexes) - 1
			case up:
				at = max(0, at-1)
			default:
				at = min(len(indexes)-1, at+1)
			}
			if len(indexes) > hostVirtualThreshold {
				c.hostDirectory.list.ScrollIntoView(at)
			}
			focusIndex = indexes[at]
			c.SelectedConn = focusIndex
		}
		if c.SelectedConn >= 0 {
			u.OnShortcut(0, ui.KeyEnter, func() {
				if !u.ShortcutRepeated() {
					c.connectSelectedHost(indexes)
				}
			})
		}
	}
	// Calculate the display count once, regardless of how many filtered rows we render.
	online := map[string]int{}
	dialingIDs := map[string]bool{}
	for _, session := range c.Sessions {
		if !session.IsLocal && session.State == SessionConnected {
			online[session.ConnCfg.ID]++
		} else if !session.IsLocal && session.State == SessionConnecting && session.ConnCfg.ID != "" {
			dialingIDs[session.ConnCfg.ID] = true
		}
	}
	list := ui.Column(u.Key("host-directory-list")).FillWidth()
	surface := backdrop.innerSurface(p)
	if len(columns) == 0 {
		list.Gap(6)
	} else {
		list.Radius(theme.RadiusGroup).Clip().Background(surface).Border(1, p.BorderIsland).Transition(theme.TransSurface())
	}
	virtual := len(indexes) > hostVirtualThreshold
	if virtual {
		// The outer short-window scroll view has unbounded content height.
		// Give the inner list a viewport even when the toolbar must scroll.
		if _, h := u.Size(); h < 540 {
			list.Height(max(172, h-238)).Shrink(0)
		} else {
			list.Grow(1).MinHeight(172)
		}
	}
	list.Children(func() {
		if len(columns) != 0 {
			renderHostDirectoryHeader(u, p, columns)
		}
		row := func(position int) {
			idx := indexes[position]
			cn := c.Connections[idx]
			selected, count := c.SelectedConn == idx, online[cn.ID]
			dialing := dialingIDs[cn.ID]
			if len(columns) == 0 {
				cardBg := p.SubSheet
				if backdrop.active() {
					cardBg = surface
				}
				c.renderCompactHostRow(u, p, cardBg, cn, idx, selected, idx == focusIndex, count, dialing)
			} else {
				c.renderHostDirectoryRow(u, p, surface, columns, cn, idx, position, selected, idx == focusIndex, count, dialing)
			}
		}
		if !virtual {
			for i := range indexes {
				row(i)
			}
			return
		}
		state := &c.hostDirectory.list
		connections := c.Connections
		state.Key = func(i int) any { return connections[indexes[i]].ID }
		ui.List(u.Key("hosts-virtual"), state, len(indexes), func(i int) {
			if len(columns) == 0 {
				ui.Column(u).FillWidth().PaddingBottom(6).Children(func() { row(i) })
			} else {
				row(i)
			}
		}).Grow(1).FillWidth()
	})
}

func renderHostDirectoryHeader(u *ui.Context, p theme.Palette, columns []ui.Track) {
	ui.Row(u).FillWidth().MinHeight(36).Padding(0, hostTablePadding).Gap(hostTableGap).AlignItems(ui.Center).
		Background(p.SubSheet).Children(func() {
		ui.Grid(u).Grow(1).MinWidth(0).ColumnTracks(columns...).Gap(12).AlignItems(ui.Center).Children(func() {
			heading := func(label string) { ui.Text(u, label).FontSize(11).FontWeight(600).TextColor(p.TextSecondary) }
			ui.Row(u).PaddingLeft(workspaceHostGlyph + 8).Children(func() { heading(trUI("名称")) })
			heading(trUI("地址"))
			heading(trUI("链路"))
			if len(columns) == 6 {
				heading(trUI("分组"))
				heading(trUI("认证"))
			}
			heading(trUI("状态"))
		})
		ui.Text(u, trUI("新连接")).Width(hostNewConnectionWidth).Shrink(0).TextAlign(ui.Center).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
	})
}

func (c *Controller) renderHostDirectoryRow(u *ui.Context, p theme.Palette, surface ui.Color, columns []ui.Track, cn core.Connection, idx, position int, selected, focus bool, online int, dialing bool) {
	name := c.displayConnectionName(cn)
	row := ui.Row(u.Key("conn-frame-"+cn.ID)).FillWidth().MinHeight(50).Padding(0, hostTablePadding).
		Gap(hostTableGap).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).
		Background(surface).Transition(theme.TransListItem(position))
	row.Children(func() {
		connect := ui.ButtonBase(u.Key("conn-row-" + cn.ID)).Grow(1).MinWidth(0).MinHeight(48).
			Label(trUI("连接主机 ") + name).AccessSelected(selected).Background(ui.Transparent).FocusRingColor(p.Accent).
			Grid().ColumnTracks(columns...).Gap(12).AlignItems(ui.Center)
		pressed := connect.Pressed() || row.Pressed()
		applyCardPressMicro(u, row, pressed, p.Accent)
		switch {
		case pressed:
			row.Background(p.RowSelect.Mix(p.Accent, 0.08))
		case selected:
			row.Background(p.RowSelect)
		case row.Hovered() || connect.Hovered() || connect.FocusVisible():
			row.Background(p.Hover)
		}
		connect.Children(func() {
			ui.Row(u).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				bg, fg := p.SubSheet, p.TextSecondary
				if online > 0 {
					bg, fg = p.LiveSoft, p.Live
				}
				ui.Box(u).Size(workspaceHostGlyph, workspaceHostGlyph).Shrink(0).Radius(6).Background(bg).Center().Children(func() {
					ui.Icon(u, theme.IconServer).FontSize(13).TextColor(fg)
				})
				ui.Text(u, name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(name)
				if cn.Favorite {
					ui.Icon(u, theme.IconStar).FontSize(11).TextColor(p.Vermilion).Shrink(0)
				}
			})
			endpoint := c.maskEndpoint(cn.Username, cn.Host, cn.Port)
			ui.Text(u, endpoint).MinWidth(0).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).
				SingleLine().Ellipsis("…").Tooltip(endpoint)
			c.renderHostRoute(u, p, cn, online > 0)
			if len(columns) == 6 {
				group := displayGroup(cn.GroupName)
				if len(cn.Tags) != 0 {
					group += " · #" + cn.Tags[0]
				}
				ui.Text(u, group).MinWidth(0).FontSize(11.5).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(group)
				auth := string(cn.AuthType)
				switch cn.AuthType {
				case core.AuthPassword:
					auth = trUI("密码")
				case core.AuthKey:
					auth = trUI("密钥")
				case core.AuthAgent:
					auth = "SSH Agent"
				}
				if cn.TOTPSecretID != "" {
					auth += " · TOTP"
				}
				ui.Text(u, auth).MinWidth(0).FontSize(11.5).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(auth)
			}
			ui.Row(u).MinWidth(0).AlignItems(ui.Center).Children(func() { renderHostState(u, p, online, dialing) })
		})
		if idx < len(c.ConnMenus) {
			menu := ui.ContextMenuBase(u, connect, &c.ConnMenus[idx])
			menu.Popup(func(panel ui.Element) {
				panel.Width(200).Padding(5).Radius(10).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
				panel.Children(func() { c.renderHostActions(u, menu, p, cn) })
			})
		}
		c.handleHostRowInput(u, connect, cn, idx, focus)
		c.renderHostNewConnectionButton(u, p, cn, idx, name, hostNewConnectionWidth, 30)
	})
}

func (c *Controller) handleHostRowInput(u *ui.Context, row ui.Element, cn core.Connection, idx int, focus bool) {
	if focus {
		row.Focus()
	}
	enter := row.Shortcut(0, ui.KeyEnter)
	switch {
	case row.DoubleClicked() || enter && !u.ShortcutRepeated():
		c.SelectedConn = idx
		c.ConnectSSH(cn)
	case row.Clicked():
		c.SelectedConn = idx
	}
}

func (c *Controller) renderHostNewConnectionButton(u *ui.Context, p theme.Palette, cn core.Connection, idx int, name string, width, height float32) {
	newTab := applyPressMicro(u, ui.ButtonBase(u.Key("conn-new-tab-"+cn.ID)).Size(width, height).Shrink(0).Center().
		Radius(6).Label(trUI("新建同主机连接 ") + name).Tooltip(trUI("在当前窗口新建同主机连接")).FocusRingColor(p.Accent))
	ink := p.TextSecondary
	if newTab.Pressed() || newTab.Hovered() || newTab.FocusVisible() {
		ink = p.Accent
		newTab.Background(p.AccentSoft)
	} else {
		newTab.Background(p.SubSheet).Border(1, p.BorderSubtle)
	}
	newTab.Children(func() { ui.Icon(u, theme.IconPlus).FontSize(14).TextColor(ink) })
	if newTab.Clicked() {
		c.SelectedConn = idx
		c.ConnectSSHNewTab(cn)
	}
}

func renderHostState(u *ui.Context, p theme.Palette, online int, dialing bool) {
	label, ink, bg := trUI("待连接"), p.TextSecondary, p.SubSheet
	if online > 0 {
		label, ink, bg = trUI("已连接"), p.Live, p.LiveSoft
		if online > 1 {
			label = fmt.Sprintf(trUI("已连接 · %d"), online)
		}
	} else if dialing {
		label, ink, bg = trUI("连接中"), p.Accent, p.AccentSoft
	}
	ui.Row(u).MinHeight(23).Shrink(0).Padding(0, 6).Gap(4).Radius(5).Background(bg).AlignItems(ui.Center).Children(func() {
		if dialing && online == 0 {
			ui.Spinner(u).FontSize(8.5).TextColor(ink)
		} else {
			ui.Box(u).Size(4, 4).Shrink(0).Radius(2).Background(ink)
		}
		ui.Text(u, label).FontSize(10.5).FontFeatures("tnum").TextColor(ink).SingleLine()
	})
}
