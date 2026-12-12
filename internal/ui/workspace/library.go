package workspace

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

// Maps and slices handed to writePreferences are immutable snapshots.
type desktopLibrary struct {
	Places map[string]directoryVisits `json:"places,omitempty"`
	Spaces []namedWorkspace           `json:"spaces,omitempty"`
	notice string
}

type namedWorkspace struct {
	Name     string                 `json:"name"`
	Snapshot core.WorkspaceSnapshot `json:"snapshot"`
}

type directoryVisits struct {
	Favorites []string       `json:"favorites,omitempty"`
	Recent    []string       `json:"recent,omitempty"`
	Counts    map[string]int `json:"counts,omitempty"`
}

type libraryDialog struct {
	open          bool
	tab           *SessionTab
	name, confirm string
	mode          int
}

func (c *Controller) saveLibrary(notice string) {
	if c.libraryWrites == nil {
		return
	}
	select {
	case <-c.closed:
		return
	default:
	}
	next := c.library
	next.notice = notice
	select {
	case c.libraryWrites <- next:
	default:
		select {
		case prev := <-c.libraryWrites:
			if next.notice == "" {
				next.notice = prev.notice
			}
		default:
		}
		c.libraryWrites <- next
	}
}

func (c *Controller) places(tab *SessionTab) directoryVisits {
	if tab.ConnCfg.ID == "" {
		return tab.visits
	}
	return c.library.Places[tab.ConnCfg.ID]
}

func (c *Controller) storePlaces(tab *SessionTab, v directoryVisits) {
	if tab.ConnCfg.ID == "" {
		tab.visits = v
		return
	}
	next := maps.Clone(c.library.Places)
	if next == nil {
		next = make(map[string]directoryVisits)
	}
	next[tab.ConnCfg.ID] = v
	c.library.Places = next
	c.saveLibrary("")
}

func (c *Controller) recordVisit(tab *SessionTab, dir string) {
	if tab.IsLocal || dir == "" {
		return
	}
	dir = path.Clean(dir)
	v := c.places(tab)
	if len(v.Recent) > 0 && v.Recent[0] == dir {
		return
	}
	next := []string{dir}
	counts := map[string]int{dir: v.Counts[dir] + 1}
	for _, d := range v.Recent {
		if len(next) >= 40 {
			break
		}
		if d != dir {
			next = append(next, d)
			counts[d] = v.Counts[d]
		}
	}
	v.Recent, v.Counts = next, counts
	c.storePlaces(tab, v)
}

func (v directoryVisits) frequent() []string {
	rows := slices.Clone(v.Recent)
	slices.SortStableFunc(rows, func(a, b string) int { return v.Counts[b] - v.Counts[a] })
	return rows[:min(len(rows), 8)]
}

func (c *Controller) bookmark(tab *SessionTab, dir string) {
	if dir == "" {
		return
	}
	v := c.places(tab)
	if i := slices.Index(v.Favorites, dir); i >= 0 {
		v.Favorites = slices.Delete(slices.Clone(v.Favorites), i, i+1)
	} else {
		v.Favorites = append([]string{dir}, v.Favorites...)
	}
	c.storePlaces(tab, v)
}

func (c *Controller) openLibrary(tab *SessionTab) {
	c.libraryDialog = libraryDialog{open: true, tab: tab}
	if tab != nil && len(c.places(tab).Favorites) == 0 {
		c.libraryDialog.mode = 2
	}
}

func (c *Controller) saveNamedWorkspace(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len(c.Sessions) == 0 {
		return false
	}
	for _, item := range c.library.Spaces {
		if strings.EqualFold(item.Name, name) {
			return false
		}
	}
	snap := c.captureWorkspace()
	for _, tab := range snap.Tabs {
		if !tab.IsLocal && !slices.ContainsFunc(c.Connections, func(cn core.Connection) bool { return cn.ID != "" && tab.ConnectionID == cn.ID }) {
			c.PushToast(ToastInfo, trUI("请先保存临时连接"))
			return false
		}
	}
	c.library.Spaces = append([]namedWorkspace{{Name: name, Snapshot: snap}}, c.library.Spaces...)
	c.saveLibrary(trUI("工作区已保存"))
	return true
}

func (c *Controller) openWorkspace(w namedWorkspace) <-chan struct{} {
	snap := w.Snapshot
	snap.Named = true
	done := make(chan struct{})
	c.restoreSnapshot(snap, c.PushToast(ToastLoading, trUI("正在恢复会话标签…")), done)
	return done
}

func (c *Controller) renderLibrary(u *ui.Context, p theme.Palette) {
	st := &c.libraryDialog
	sp := flatSettingsPalette(p)
	title, icon := trUI("工作区"), theme.IconGrid
	if st.tab != nil {
		title, icon = trUI("远端路径"), theme.IconStar
	}
	_, h := u.Size()
	height := 166 + 62*float32(len(c.library.Spaces))
	if st.tab != nil {
		v := c.places(st.tab)
		height = 230 + 44*float32(max(len(v.Recent), len(v.Favorites)))
	}
	renderModalShell(u.Key("library"), p, &st.open, 574, func() {
		ui.Column(u).FillWidth().Height(min(h-30, 466, height)).Padding(12, 16, 16, 16).Gap(12).Children(func() {
			ui.Row(u).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
				ui.Icon(u, icon).FontSize(17).TextColor(p.Accent)
				ui.Text(u, title).Grow(1).FontSize(16).FontWeight(600).TextColor(p.TextPrimary)
				if closeButton(u, p, "close-library", trUI("关闭"), 32).Clicked() {
					st.open = false
				}
			})
			if st.tab != nil {
				c.renderPlaces(u, p, sp, st)
				return
			}
			name := strings.TrimSpace(st.name)
			duplicate := slices.ContainsFunc(c.library.Spaces, func(item namedWorkspace) bool { return strings.EqualFold(item.Name, name) })
			ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Row(u).Grow(1).MinWidth(0).Padding(0, 10).Height(36).Radius(7).Background(p.SubSheet).Border(1, p.BorderStrong).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(u.Key("workspace-name"), &st.name).AutoFocus().Label(trUI("工作区名称")).Placeholder(trUI("工作区名称")).MinWidth(0).Grow(1)
				})
				if settingsButton(u, sp, "capture", trUI("保存当前布局"), settingsPrimary, theme.IconPlus, false, duplicate || name == "" || len(c.Sessions) == 0).Clicked() && c.saveNamedWorkspace(name) {
					st.name = ""
				}
			})
			if duplicate {
				ui.Text(u, trUI("工作区名称已存在")).FontSize(12).TextColor(p.Vermilion)
			} else if len(c.Sessions) == 0 && len(c.library.Spaces) == 0 {
				ui.Text(u, trUI("打开会话后可保存布局")).FontSize(13).TextColor(p.TextSecondary)
			}
			spaces := c.library.Spaces
			ui.List(u.Key("spaces"), nil, len(spaces), func(i int) {
				item := spaces[i]
				label := vault.RedactDisplay(item.Name, c.PrivacyMask)
				ui.Row(u.Key(item.Name)).FillWidth().Height(62).Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
					ui.Column(u).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(u, label).FontSize(14).FontWeight(500).TextColor(p.TextPrimary).FillWidth().SingleLine().Ellipsis("…")
						ui.Text(u, fmt.Sprintf(trUI("%d 个会话"), len(item.Snapshot.Tabs))).FontSize(12).TextColor(p.TextSecondary)
					})
					if st.confirm == item.Name {
						if settingsButton(u, sp, "cancel", trUI("取消"), settingsGhost, nil, false, false).Clicked() {
							st.confirm = ""
						}
						if settingsButton(u, sp, "remove", trUI("确认删除"), settingsDanger, nil, false, false).Clicked() {
							c.library.Spaces = slices.Delete(slices.Clone(spaces), i, i+1)
							st.confirm = ""
							c.saveLibrary(trUI("工作区已删除"))
						}
					} else {
						if settingsButton(u, sp, "open", trUI("打开"), settingsNeutral, theme.IconPlay, false, false).Label(trUI("打开工作区：") + label).Clicked() {
							st.open = false
							c.SettingsOpen = false
							c.openWorkspace(item)
						}
						if settingsIconButton(u, sp, "delete", trUI("删除工作区：")+label, theme.IconTrash, 32).Clicked() {
							st.confirm = item.Name
						}
					}
				})
			}).FillWidth().Grow(1).MinHeight(0)
		})
	}, title)
}

func (c *Controller) renderPlaces(u *ui.Context, p theme.Palette, sp settingsPalette, st *libraryDialog) {
	tab := st.tab
	v := c.places(tab)
	dir := tab.RemoteCWD
	ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		display := c.displayFileLabel(tab, dir)
		ui.Text(u, display).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(display).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
		label := trUI("收藏当前目录")
		if slices.Contains(v.Favorites, dir) {
			label = trUI("取消收藏")
		}
		if settingsButton(u, sp, "pin", label, settingsNeutral, theme.IconStar, false, dir == "").Clicked() {
			c.bookmark(tab, dir)
			st.mode = 0
		}
	})
	renderSettingsFlatSegmented(u, sp, "place-mode", []string{trUI("收藏"), trUI("常用"), trUI("历史")}, st.mode, true, func(i int) { st.mode = i; st.confirm = "" })
	rows := v.Favorites
	switch st.mode {
	case 1:
		rows = v.frequent()
	case 2:
		rows = v.Recent
	}
	if len(rows) == 0 {
		ui.Text(u, trUI("暂无路径")).FontSize(13).TextColor(p.TextSecondary)
	}
	ui.List(u.Key(st.mode), nil, len(rows), func(i int) {
		target := rows[i]
		label := c.displayFileLabel(tab, target)
		ui.Row(u.Key(target)).FillWidth().Height(44).Gap(4).AlignItems(ui.Center).Children(func() {
			b := ui.ButtonBase(u.Key("navigate")).Label(label).Height(40).Grow(1).MinWidth(0).Gap(8).Padding(0, 8).Radius(7).AlignItems(ui.Center)
			if b.Hovered() || b.Focused() {
				b.Background(p.Hover)
			}
			b.Children(func() {
				ui.Icon(u, theme.IconFolder).FontSize(15).TextColor(p.Accent)
				ui.Text(u, label).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(label).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
				if st.mode == 1 {
					ui.Text(u, fmt.Sprintf("×%d", v.Counts[target])).FontSize(12).TextColor(p.TextSecondary)
				}
			})
			if b.Clicked() {
				st.open = false
				tab.SFTPFilter = ""
				tab.PathEditMode = false
				c.readSFTPDirectory(tab, target, true, false)
			}
			pinned := slices.Contains(v.Favorites, target)
			action := trUI("收藏目录")
			if pinned {
				action = trUI("取消收藏")
			}
			if sizedSFTPButton(u, p, "bookmark", action, theme.IconStar, 32, false, pinned, false).Clicked() {
				c.bookmark(tab, target)
			}
		})
	}).Grow(1).FillWidth().MinHeight(0)
	if st.mode == 2 && len(rows) > 0 {
		if st.confirm == "history" {
			ui.Row(u).Gap(6).Children(func() {
				if settingsButton(u, sp, "keep", trUI("取消"), settingsNeutral, nil, false, false).Clicked() {
					st.confirm = ""
				}
				if settingsButton(u, sp, "clear", trUI("确认清除"), settingsDanger, nil, false, false).Clicked() {
					v.Counts, v.Recent = nil, nil
					c.storePlaces(tab, v)
					st.confirm = ""
				}
			})
		} else if settingsButton(u, sp, "clear-history", trUI("清除历史"), settingsGhost, theme.IconTrash, false, false).Clicked() {
			st.confirm = "history"
		}
	}
}
