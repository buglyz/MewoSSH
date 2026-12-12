package workspace

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"mewossh"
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

func TestCloseBehaviorSettingsAndPromptModal(t *testing.T) {
	dir := t.TempDir()
	c, err := NewController(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.effectiveCloseBehavior(); got != CloseBehaviorAsk {
		t.Fatalf("default close behavior = %q, want %q", got, CloseBehaviorAsk)
	}

	hidden, quitCount := 0, 0
	c.hideWindowTest = func() { hidden++ }
	c.quitAppTest = func() { quitCount++ }

	if !c.handleMainWindowClose(c.hideWindowTest, c.quitAppTest) || !c.ClosePromptOpen {
		t.Fatal("ask mode should prevent default close and open the close prompt modal")
	}

	tt := ui.NewTesterWith(c.View, 1100, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if !tt.HasText("关闭 MewoSSH") || !tt.HasText("记住我的选择") || !tt.HasText("最小化到托盘") || !tt.HasText("直接退出") {
		t.Fatalf("close prompt missing expected controls: %v", tt.Texts())
	}

	// Choose tray WITHOUT checking "remember" -> hides once, stays "ask".
	if err := tt.Click("最小化到托盘"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if hidden != 1 || c.ClosePromptOpen || c.effectiveCloseBehavior() != CloseBehaviorAsk {
		t.Fatalf("without remember: hidden=%d open=%v behavior=%q", hidden, c.ClosePromptOpen, c.effectiveCloseBehavior())
	}

	// Trigger close again, check "remember", choose tray -> hides and persists "tray".
	if !c.handleMainWindowClose(c.hideWindowTest, c.quitAppTest) || !c.ClosePromptOpen {
		t.Fatal("ask mode should reopen close prompt")
	}
	tt.Frame()
	if err := tt.Click("记住我的选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !c.ClosePromptRemember {
		t.Fatal("clicking remember checkbox did not toggle ClosePromptRemember")
	}
	if err := tt.Click("最小化到托盘"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if hidden != 2 || c.effectiveCloseBehavior() != CloseBehaviorTray {
		t.Fatalf("remember tray failed: hidden=%d behavior=%q", hidden, c.effectiveCloseBehavior())
	}

	// Subsequent close hides immediately without opening the prompt.
	if !c.handleMainWindowClose(c.hideWindowTest, c.quitAppTest) || hidden != 3 || c.ClosePromptOpen {
		t.Fatalf("tray mode should hide immediately without prompting: hidden=%d open=%v", hidden, c.ClosePromptOpen)
	}

	// Settings UI switches back to ask, then remember "quit".
	c.OpenSettings()
	c.SettingsPage = settingsGeneral
	tt.Frame()
	if !tt.HasText("关闭主窗口时") {
		t.Fatalf("general settings missing close behavior row: %v", tt.Texts())
	}
	c.SetCloseBehavior(CloseBehaviorAsk)
	c.SettingsOpen = false
	if !c.handleMainWindowClose(c.hideWindowTest, c.quitAppTest) || !c.ClosePromptOpen {
		t.Fatal("reset to ask should open close prompt again")
	}
	tt.Frame()
	if err := tt.Click("记住我的选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("直接退出"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if quitCount != 1 || c.effectiveCloseBehavior() != CloseBehaviorQuit {
		t.Fatalf("remember quit failed: quitCount=%d behavior=%q", quitCount, c.effectiveCloseBehavior())
	}

	// Verify persistence in SQLite after controller reload.
	reloaded, err := NewController(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	if got := reloaded.effectiveCloseBehavior(); got != CloseBehaviorQuit {
		t.Fatalf("reloaded close behavior = %q, want %q", got, CloseBehaviorQuit)
	}
}

func TestSettingsAboutReleaseNotesAndUpdaterToggles(t *testing.T) {
	if notes := mewossh.ReleaseNotesFor("2.0.8"); !strings.Contains(notes, "关闭应用保留后台") {
		t.Fatalf("embedded CHANGELOG.md missing 2.0.8 notes: %q", notes)
	}

	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	posted := make(chan func(), 1)
	c.postUITest = func(fn func()) { posted <- fn }
	autoCheck, autoInstall := true, false
	c.updaterHooks = &desktopUpdaterHooks{
		enabled:            func() bool { return true },
		automaticChecks:    func() bool { return autoCheck },
		setAutomaticChecks: func(v bool) { autoCheck = v },
		automaticDownloads: func() bool { return autoInstall },
		setAutoDownloads:   func(v bool) { autoInstall = v },
		lastCheck:          func() time.Time { return time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC) },
	}
	c.OpenAboutSettingsPage()
	tt := ui.NewTesterWith(c.View, 1100, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	if !tt.HasText("自动检查更新") || !tt.HasText("自动下载并安装更新") || !tt.HasText("更新内容") {
		t.Fatalf("About updater section missing toggles or release notes slot: %v", tt.Texts())
	}
	if err := tt.Click("自动检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if autoCheck {
		t.Fatal("clicking 自动检查更新 did not toggle hook")
	}

	c.checkForUpdates(func(context.Context) (*mygo.Update, error) {
		return &mygo.Update{Version: "2.0.9", Notes: "- 预留更新说明测试条目"}, nil
	})
	applyUpdateResult(t, posted)
	tt.Frame()
	if c.settingsUpdate.phase != updateAvailable || c.settingsUpdate.version != "2.0.9" || !tt.HasText("预留更新说明测试条目") {
		t.Fatalf("incoming update notes were not displayed: state=%+v texts=%v", c.settingsUpdate, tt.Texts())
	}
}
