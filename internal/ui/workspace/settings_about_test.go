package workspace

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestSettingsAboutUpdateActionWithoutFeed(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	posted := make(chan func(), 1)
	c.postUITest = func(fn func()) { posted <- fn }
	c.OpenAboutSettingsPage()
	tt := ui.NewTesterWith(c.View, 1100, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("正在检查更新") || c.settingsUpdate.phase != updateChecking {
		t.Fatalf("manual check showed no in-progress feedback: %v", tt.Texts())
	}
	applyUpdateResult(t, posted)
	tt.Frame()
	if c.settingsUpdate.phase != updateUnavailable || !tt.HasText("此版本未启用在线更新") || tt.HasText("已是最新版本") {
		t.Fatalf("a build without a feed must never claim that it is current: %v", tt.Texts())
	}

	tt.SetSize(420, 650)
	tt.Frame()
	for _, label := range []string{"关闭设置", "搜索设置", "关于", "检查更新"} {
		r, ok := tt.Find(label)
		if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > 420 || r.Y+r.H > 650 {
			t.Fatalf("narrow About control %q is outside the window: %+v", label, r)
		}
	}
	for _, text := range []string{"终端引擎", "libghostty-vt", "运行时架构", "Pure Go · CGO=0", "设计语言", "Flat Obsidian"} {
		if !tt.HasText(text) {
			t.Errorf("About hero is missing %q", text)
		}
	}
}

func TestAboutShortcutsShareTheContentEdge(t *testing.T) {
	for _, size := range syncTestSizes {
		t.Run(size.name, func(t *testing.T) {
			c := &Controller{}
			tt, scroll := newAIAndMCPSettingsTester(size.width, size.height, func(u *ui.Context, p theme.Palette) {
				c.renderSettingsAbout(u, flatSettingsPalette(p), allSettingsSections)
			})
			if last, ok := tt.Find("专注模式"); ok && last.H == 0 {
				scroll.Y = last.Y - float32(size.height) + 64
				tt.Frame()
			}
			shortcuts := [][2]string{
				{"全局搜索", "Ctrl+K"}, {"新建主机", "Ctrl+N"}, {"本机终端", "Ctrl+T"},
				{"命令片段与收藏", "Ctrl+J"}, {"左右双会话分屏", "Ctrl+Shift+L"},
				{"水平 / 垂直分屏", "Ctrl+Shift+D / E"}, {"弹出独立窗口", "Ctrl+Shift+N"}, {"专注模式", "Ctrl+Shift+Z"},
			}
			// The test pane and card contribute 14 px and 1 px; rows add 16 px.
			width := min(float32(size.width), 638)
			left := (float32(size.width)-width)/2 + 31
			right := float32(size.width) - left
			var previousBottom float32
			for _, shortcut := range shortcuts {
				label, found := tt.Find(shortcut[0])
				keys, foundKeys := tt.Find(shortcut[1])
				if !found || !foundKeys || label.X != left || math.Abs(float64(keys.X+keys.W-right)) > 0.1 ||
					math.Abs(float64(label.Y+label.H/2-keys.Y-keys.H/2)) > 0.6 || label.Y < previousBottom {
					t.Errorf("shortcut %q is not aligned to the row and content edges: %+v / %+v", shortcut[0], label, keys)
				}
				previousBottom = label.Y + label.H
			}
		})
	}
}

func TestSettingsUpdateCheckResults(t *testing.T) {
	for _, tc := range []struct {
		name    string
		update  *mygo.Update
		err     error
		phase   updateCheckPhase
		message string
	}{
		{"current", nil, nil, updateCurrent, "已是最新版本"},
		{"new", &mygo.Update{Version: "2.3.1"}, nil, updateAvailable, "发现新版本 2.3.1"},
		{"timeout", nil, context.DeadlineExceeded, updateFailed, "连接更新服务超时，请重试"},
		{"error", nil, errors.New("bad manifest"), updateFailed, "检查失败，请稍后重试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posted := make(chan func(), 1)
			c := &Controller{closed: make(chan struct{}), postUITest: func(fn func()) { posted <- fn }}
			c.checkForUpdates(func(context.Context) (*mygo.Update, error) { return tc.update, tc.err })
			c.checkForUpdates(func(context.Context) (*mygo.Update, error) {
				t.Error("an active check allowed a duplicate request")
				return nil, nil
			})
			applyUpdateResult(t, posted)
			if got := c.settingsUpdate; got.phase != tc.phase || got.message != tc.message {
				t.Fatalf("unexpected result: %+v", got)
			}
		})
	}
}

func applyUpdateResult(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case apply := <-posted:
		apply()
	case <-time.After(3 * time.Second):
		t.Fatal("update check did not dispatch its result")
	}
}
