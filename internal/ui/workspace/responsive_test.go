package workspace

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestCompactWorkspaceNavigationAndModes(t *testing.T) {
	assets.RegisterFonts()
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dir := t.TempDir()
	local := &SessionTab{
		ID: "compact-local-session", Title: "本机终端", State: SessionConnected, IsLocal: true,
		LocalCWD: dir, RemoteCWD: dir, StopBgCh: make(chan struct{}),
	}
	c.Sessions = []*SessionTab{local}
	c.Connections = []core.Connection{{ID: "compact-host", Name: "演示服务器", Host: "test.internal", Port: 22, Username: "fixture"}}
	c.ConnMenus = make([]bool, 1)
	for _, w := range []int{390, 480} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			c.ActiveTabIdx, c.HubSection, c.StageMode = 1, 0, 0
			c.Prefs.UIZoom = 1
			c.SftpRightSide = true
			tt := ui.NewTester(c.View, w, 680)
			tt.SetTitleBar(ui.TitleBar{Height: 31, Right: 138})
			settle := func() {
				tt.Frame()
				tt.Advance(260 * time.Millisecond)
				tt.Frame()
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("%v; visible: %v", err, tt.Texts())
				}
				settle()
			}
			fits := func(label string, minW, minH float32, width, height int) {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.W < minW || r.H < minH || r.X < 0 || r.Y < 0 || r.X+r.W > float32(width)+0.5 || r.Y+r.H > float32(height)+0.5 {
					t.Fatalf("%s outside %d×%d: %+v; visible: %v", label, width, height, r, tt.Texts())
				}
			}
			settle()
			fits("导航", 44, 44, w, 680)
			fits("文件", 44, 44, w, 680)
			fits("发送", 44, 44, w, 680)
			click("文件")
			if c.StageMode != 1 || tt.HasText("群发") {
				t.Fatalf("文件应独占内容区: %v", tt.Texts())
			}
			fits("新建文件夹", 42, 38, w, 680)
			click("终端")
			if c.StageMode != 0 {
				t.Fatal("文件区无法回到终端")
			}
			click("导航")
			fits("关闭导航", 44, 44, w, 680)
			click("主机")
			if c.ActiveTabIdx != 0 || tt.HasText("会话") {
				t.Fatalf("选择主机后应关闭导航: %v", tt.Texts())
			}
			fits("连接主机 演示服务器", 100, 44, w, 680)
			click("主机操作 演示服务器")
			fits("克隆配置", 140, 44, w, 680)
			tt.Key(0, ui.KeyEscape)
			settle()
			click("导航")
			click("设置")
			if !c.SettingsOpen {
				t.Fatal("导航未打开设置")
			}
			click("125%")
			if c.Prefs.UIZoom != 1.25 {
				t.Fatal("窄屏缩放选项未生效")
			}
			tt.SetSize(w, 390) // e.g. while an on-screen keyboard reduces ambient height.
			settle()
			fits("关闭设置", 44, 44, w, 390)
			fits("关于", 44, 44, w, 390)
			click("搜索设置")
			tt.Key(0, ui.KeyTab)
			if !tt.Focused("关闭设置") {
				t.Fatal("从设置搜索按 Tab 应聚焦同一弹窗内的关闭按钮")
			}
			tt.Key(0, ui.KeyEscape)
			settle()
			if c.SettingsOpen || tt.HasText("工作台配色") {
				t.Fatal("Escape 应关闭设置并把交互还给主工作区")
			}
			c.Prefs.UIZoom = 1
			c.ActiveTabIdx, c.StageMode = 1, 1
			tt.SetSize(680, 540)
			settle()
			fits("导航", 44, 44, 680, 540)
			fits("新建文件夹", 42, 27, 680, 540)
			if tt.HasText("群发") {
				t.Fatal("中等窄窗的文件也应独占工作区")
			}
			tt.SetSize(1180, 720)
			settle()
			fits("切换侧边栏", 20, 20, 1180, 720)
			if _, ok := tt.Find("导航"); ok && tt.HasText("工作台导航") {
				t.Fatal("桌面尺寸仍显示紧凑覆盖层")
			}
		})
	}
}

func TestWorkstationPaletteContrast(t *testing.T) {
	const ratio = 4.5
	for _, dark := range []bool{true, false} {
		for _, scheme := range []theme.ColorScheme{theme.SchemeJade, theme.SchemeGlacier, theme.SchemeIris} {
			p := theme.WorkspacePalette(dark, scheme)
			for name, col := range map[string]ui.Color{"text": p.TextMuted, "accent": p.Accent, "alert": p.Vermilion, "live": p.Live} {
				for _, surface := range []ui.Color{p.Chassis, p.Island, p.SubSheet, p.Dock} {
					if r := paletteContrast(col, surface); r < ratio {
						t.Errorf("%v %s %s on %#v = %.2f, want %.1f", dark, scheme, name, surface, r, ratio)
					}
				}
			}
		}
	}
}

func paletteContrast(a, b ui.Color) float64 {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	lum := func(c ui.Color) float64 { return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B) }
	l, r := lum(a), lum(b)
	return (max(l, r) + 0.05) / (min(l, r) + 0.05)
}
