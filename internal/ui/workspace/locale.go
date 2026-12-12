package workspace

import (
	"sync/atomic"

	"github.com/egoist/mygo"
)

// A desktop process has one active profile shared across its windows.
// Only UI-owned literals are catalog keys; never translate remote output,
// file contents, user-provided titles or stored identifiers.
var desktopEnglish atomic.Bool

func trUI(source string) string {
	if desktopEnglish.Load() {
		if value, ok := englishUI[source]; ok {
			return value
		}
	}
	return source
}

func offLabel() string {
	if desktopEnglish.Load() {
		return "Off"
	}
	return "关闭"
}

func displayGroup(name string) string {
	if name == "默认分组" {
		return trUI(name)
	}
	return name
}

func (c *Controller) DesktopLanguage() string {
	if c.Prefs.Language == "en" {
		return "en"
	}
	return "zh-Hans"
}

// ApplyDesktopLanguage also runs before the first window is constructed.
func (c *Controller) ApplyDesktopLanguage() {
	lang := c.DesktopLanguage()
	desktopEnglish.Store(lang == "en")
	mygo.App.SetLanguages(lang)
}

func (c *Controller) SetLanguage(lang string) {
	if lang != "en" {
		lang = "zh-Hans"
	}
	if lang == c.DesktopLanguage() {
		return
	}
	c.Prefs.Language = lang
	c.ApplyDesktopLanguage()
	if c.Win != nil {
		c.Win.Invalidate()
	}
	for _, tab := range c.Sessions {
		if win := tab.DetachedWin; win != nil && !win.IsDestroyed() {
			win.SetTitle("MewoSSH · " + c.displaySessionName(tab))
			win.Invalidate()
		}
	}
	c.RefreshTrayMenu()
	c.SavePrefsAsync()
}

var settingsAliases = map[string]string{
	"主题与色彩":         "accent color light dark system jade glacier iris amber",
	"字体与显示比例":       "font scale size custom typeface",
	"窗口材质与背景":       "background wallpaper opacity blur",
	"窗口与后台驻留":       "workspaces language sidebar tray close background quit ask sleep restore layout",
	"输入安全与隐私保护":     "paste privacy hide username address",
	"连接与 SFTP 默认策略": "automatic reconnect keepalive file conflicts overwrite",
	"终端配色方案":        "color theme dark light",
	"字号与排版":         "cursor font size blink",
	"本地数据与备份":       "export import database restore",
	"云端同步":          "login sign in provider account sync", "授权设备": "device access",
	"权限与主机": "access permissions credentials", "一键接入": "client install",
	"软件更新": "version update", "快捷键": "key bindings keyboard shortcuts",
}
