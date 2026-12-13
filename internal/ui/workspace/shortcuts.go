package workspace

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// Default chords are the stable identifiers used by views, help and menus.
var shortcutActions = []struct{ label, keys string }{
	{"全局搜索", "Ctrl+K"}, {"新建主机", "Ctrl+N"}, {"本机终端", "Ctrl+T"},
	{"工作区", "Ctrl+Shift+W"}, {"切换侧边栏", "Ctrl+B"}, {"打开设置", "Ctrl+,"},
	{"命令片段与收藏", "Ctrl+J"}, {"查找终端", "Ctrl+F"}, {"搜索远端文件", "Ctrl+Shift+F"},
	{"保存文件", "Ctrl+S"}, {"左右双会话分屏", "Ctrl+Shift+L"},
	{"水平分屏", "Ctrl+Shift+D"}, {"垂直分屏", "Ctrl+Shift+E"},
	{"放大或还原分屏", "Ctrl+Shift+Enter"}, {"弹出独立窗口", "Ctrl+Shift+N"}, {"专注模式", "Ctrl+Shift+Z"},
}

type shortcutMap map[string]string
type shortcutEditor struct {
	open               bool
	target, draft, err string
}
type keyChord struct {
	mods ui.Modifiers
	key  ui.Key
}

var chordNames = func() map[ui.Key]string {
	m := map[ui.Key]string{ui.KeyEnter: "Enter", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeyMinus: "-", ui.KeyEqual: "="}
	for i := range 26 {
		m[ui.KeyA+ui.Key(i)] = string(rune('A' + i))
	}
	for i := range 10 {
		m[ui.Key0+ui.Key(i)] = strconv.Itoa(i)
	}
	for i := range 12 {
		m[ui.KeyF1+ui.Key(i)] = "F" + strconv.Itoa(i+1)
	}
	return m
}()

func (k keyChord) name() string {
	suffix := chordNames[k.key]
	if suffix == "" || k.mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
		return ""
	}
	name := ""
	if k.mods&ui.Ctrl != 0 {
		name += "Ctrl+"
	}
	if k.mods&ui.Super != 0 {
		name += "Cmd+"
	}
	if k.mods&ui.Alt != 0 {
		name += "Alt+"
	}
	if k.mods&ui.Shift != 0 {
		name += "Shift+"
	}
	return name + suffix
}

var chords = func() map[string]keyChord {
	m := map[string]keyChord{}
	for _, base := range []ui.Modifiers{ui.Ctrl, ui.Alt, ui.Ctrl | ui.Alt, ui.Super, ui.Super | ui.Alt} {
		for _, mod := range []ui.Modifiers{base, base | ui.Shift} {
			for k := range chordNames {
				v := keyChord{mod, k}
				m[v.name()] = v
			}
		}
	}
	return m
}()

func (c *Controller) configureShortcuts() {
	if c.Prefs.Keymap == nil {
		return
	}
	used := map[string]bool{}
	for _, item := range shortcutActions {
		name := c.shortcut(item.keys)
		if _, ok := chords[name]; !ok || used[name] {
			c.Prefs.Keymap = nil
			return
		}
		used[name] = true
	}
}

func (c *Controller) shortcut(id string) string {
	if c.Prefs.Keymap != nil {
		if name := (*c.Prefs.Keymap)[id]; name != "" {
			return name
		}
	}
	return id
}

func (c *Controller) bind(u *ui.Context, id string, fn func()) {
	key := chords[c.shortcut(id)]
	u.OnShortcut(key.mods, key.key, fn)
}

func (c *Controller) shortcutHint(text, id string) string {
	return strings.Replace(text, id, c.shortcut(id), 1)
}

func (c *Controller) assignShortcut(id, name string) string {
	if _, ok := chords[name]; !ok {
		return trUI("请按带修饰键的组合键")
	}
	switch name {
	case "Ctrl+C", "Ctrl+V", "Ctrl+X", "Ctrl+A", "Ctrl+Z", "Ctrl+Y", "Ctrl+Shift+V", "Alt+F4":
		return trUI("与系统或编辑快捷键冲突")
	}
	for _, other := range shortcutActions {
		if other.keys != id && c.shortcut(other.keys) == name {
			return fmt.Sprintf(trUI("已用于「%s」"), trUI(other.label))
		}
	}
	keys := shortcutMap{}
	if c.Prefs.Keymap != nil && *c.Prefs.Keymap != nil {
		keys = maps.Clone(*c.Prefs.Keymap)
	}
	if name == id {
		delete(keys, id)
	} else {
		keys[id] = name
	}
	if len(keys) == 0 {
		c.Prefs.Keymap = nil
	} else {
		c.Prefs.Keymap = &keys
	}
	c.SavePrefsAsync()
	return ""
}

func (c *Controller) renderShortcutEditor(u *ui.Context, p theme.Palette) {
	st := &c.shortcutEdit
	sp := flatSettingsPalette(p)
	_, h := u.Size()
	renderModalShell(u.Key("shortcut-dialog"), p, &st.open, 560, func() {
		ui.Column(u).Height(min(h-28, 590)).FillWidth().Padding(14).Gap(10).Children(func() {
			ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(u, trUI("自定义快捷键")).Grow(1).MinWidth(0).FontWeight(600).FontSize(15).TextColor(p.TextPrimary)
				if settingsButton(u, sp, "reset", trUI("恢复默认"), settingsGhost, theme.IconRefresh, false, c.Prefs.Keymap == nil).Clicked() {
					c.Prefs.Keymap = nil
					c.SavePrefsAsync()
					st.target, st.err = "", ""
				}
				if closeButton(u, p, "close-keys", trUI("关闭快捷键"), 30).Clicked() {
					st.open = false
				}
			})
			if st.target != "" {
				prompt := trUI("按下组合键")
				for _, action := range shortcutActions {
					if action.keys == st.target {
						prompt = trUI(action.label) + " · " + prompt
						break
					}
				}
				ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Row(u).Grow(1).MinWidth(0).Height(38).Padding(0, 10).Radius(7).Border(1, p.Accent).AlignItems(ui.Center).Children(func() {
						ui.TextInputBase(u.Key("record-"+st.target), &st.draft).AutoFocus().ReadOnly(true).Label(trUI("录制快捷键")).Placeholder(prompt).Grow(1).MinWidth(0).OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape {
								st.target = ""
								st.err = ""
								return true
							}
							name := keyChord{k.Mods, k.Key}.name()
							st.err = c.assignShortcut(st.target, name)
							if st.err == "" {
								st.target = ""
							}
							return true
						})
					})
					if settingsButton(u, sp, "cancel", trUI("取消"), settingsGhost, nil, false, false).Clicked() {
						st.target, st.err = "", ""
					}
				})
				if st.err != "" {
					ui.Text(u, st.err).FontSize(12).TextColor(p.Vermilion)
				}
			}
			ui.Scroll(u.Key("shortcut-list")).Grow(1).MinHeight(0).FillWidth().Padding(0, 8, 0, 0).Children(func() {
				for _, item := range shortcutActions {
					key := c.shortcut(item.keys)
					b := applyPressMicro(u, ui.ButtonBase(u.Key(item.keys)).Label(trUI("修改：")+trUI(item.label)).FillWidth().Height(44).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7))
					if item.keys == st.target {
						b.Background(p.AccentSoft)
					} else if b.Hovered() {
						b.Background(p.Hover)
					}
					b.Children(func() {
						ui.Text(u, trUI(item.label)).Grow(1).MinWidth(0).FontSize(13).TextColor(p.TextPrimary)
						renderSettingsKbd(u, sp, key, 11)
					})
					if b.Clicked() {
						st.target = item.keys
						st.err = ""
					}
				}
			})
		})
	}, trUI("自定义快捷键"))
}
