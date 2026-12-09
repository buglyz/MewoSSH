package workspace

import (
	"fmt"
	"testing"
	"time"

	"mewossh/internal/core"

	"github.com/egoist/mygo/ui"
)

const pinnedNavLabelPrefix = "常驻导航 · "

func pinnedNavTester(c *Controller, width int) *ui.Tester {
	return ui.NewTesterWith(c.View, width, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}

func clickPinnedNav(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func requirePinnedNavLabel(t *testing.T, tt *ui.Tester, label string, visible bool) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if ok != visible {
		t.Fatalf("%q visible = %v, want %v", label, ok, visible)
	}
	return r
}

func waitPinnedNavLocalShell(t *testing.T, c *Controller, queue <-chan func(), count int) {
	t.Helper()
	awaitPhase1UI(t, queue, func() bool {
		return len(c.Sessions) == count || len(c.Toasts) > 0 && c.Toasts[0].Kind == ToastError
	})
	if tab := c.ActiveSession(); len(c.Sessions) != count || tab == nil || !tab.IsLocal || tab.PrimaryTerminal() == nil {
		t.Fatalf("expected %d sessions and an active local terminal; sessions=%d toasts=%v", count, len(c.Sessions), c.Toasts)
	}
}

func TestPinnedNavDefaultSessionSidebar(t *testing.T) {
	c, _ := newPhase1TestController(t)
	if c.Prefs.PinnedNavBar || !c.ShowWing {
		t.Fatal("a new profile should use the standard open drawer")
	}
	c.Sessions, c.ActiveTabIdx, c.StageMode = []*SessionTab{c.newLocalTab()}, 1, 0
	tt := pinnedNavTester(c, 1280)
	requirePinnedNavLabel(t, tt, "会话", true)
	requirePinnedNavLabel(t, tt, "性能占用", true)
	requirePinnedNavLabel(t, tt, "导航", false)
	for _, dest := range workbenchDestinations {
		requirePinnedNavLabel(t, tt, dest.name, false)
		requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+dest.name, false)
	}
	clickPinnedNav(t, tt, "切换侧边栏")
	requirePinnedNavLabel(t, tt, "会话", false)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", false)
}

func TestPinnedNavFullSidebarNavigatesAndCollapsesToRail(t *testing.T) {
	localDir := t.TempDir()
	c, queue := newPhase1TestController(t)
	c.ShowWing = false
	c.Prefs.LocalDefaultDir = localDir
	c.SetPinnedNavBar(true)
	if !c.ShowWing || c.effectivePinnedNavBarStyle() != "full" {
		t.Fatal("enabling the default pinned style should expand the drawer")
	}
	c.applyHostCatalog([]core.Connection{{ID: "host-a"}, {ID: "host-b"}}, []core.SSHKeyRecord{
		{ID: "key-a"}, {ID: "key-b"}, {ID: "key-c"},
	})
	c.ForwardRules = []core.PortForwardRule{{ID: "forward-a", Name: "转发示例", Kind: "L"}}
	c.Proxies = []core.ProxyConfig{{ID: "proxy-a"}, {ID: "proxy-b"}, {ID: "proxy-c"}}
	c.OpenLocalShellTab()
	waitPinnedNavLocalShell(t, c, queue, 1)
	c.StageMode = 0
	tt := pinnedNavTester(c, 1280)
	nav := requirePinnedNavLabel(t, tt, "导航", true)
	sessions := requirePinnedNavLabel(t, tt, "会话", true)
	checkCount := func(label string, count int) {
		t.Helper()
		row := requirePinnedNavLabel(t, tt, label, true)
		badge := requirePinnedNavLabel(t, tt, fmt.Sprint(count), true)
		if row.Y <= nav.Y || row.Y+row.H > sessions.Y || row.X+row.W > workspaceTrayWidth ||
			badge.X < row.X || badge.X+badge.W > row.X+row.W || badge.Y < row.Y || badge.Y+badge.H > row.Y+row.H {
			t.Fatalf("%q and count %d should sit above the sessions: row=%+v badge=%+v", label, count, row, badge)
		}
	}
	checkCount("主机", 2)
	checkCount("密钥与凭据", 3)
	checkCount("端口转发", 4)
	c.Proxies = append(c.Proxies, core.ProxyConfig{ID: "proxy-d"})
	tt.Frame()
	checkCount("端口转发", 5)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", false)

	clickPinnedNav(t, tt, "密钥与凭据")
	if c.ActiveSession() != nil || c.HubSection != 1 {
		t.Fatalf("key navigation should open Hub section 1, got tab=%d section=%d", c.ActiveTabIdx, c.HubSection)
	}
	requirePinnedNavLabel(t, tt, "导航", true)
	clickPinnedNav(t, tt, "切换侧边栏")
	if c.ShowWing {
		t.Fatal("the toolbar toggle should close the contextual drawer")
	}
	requirePinnedNavLabel(t, tt, "导航", false)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
	clickPinnedNav(t, tt, pinnedNavLabelPrefix+"当前会话")
	if c.ActiveTabIdx != 1 {
		t.Fatal("the collapsed rail should return to the open terminal")
	}
	tt.Key(ui.Ctrl, ui.KeyB)
	if !c.ShowWing {
		t.Fatal("Ctrl+B should expand the full pinned sidebar")
	}
	requirePinnedNavLabel(t, tt, "会话", true)
	requirePinnedNavLabel(t, tt, "导航", true)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", false)
	tt.Key(ui.Ctrl, ui.KeyB)
	requirePinnedNavLabel(t, tt, "会话", false)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
}

func TestPinnedNavRailStaysLeftAndOpensDestinations(t *testing.T) {
	localDir := t.TempDir()
	c, queue := newPhase1TestController(t)
	c.Prefs.LocalDefaultDir = localDir
	c.SetPinnedNavBarStyle("rail")
	c.SetPinnedNavBar(true)
	tt := pinnedNavTester(c, 1280)
	if !c.ShowWing {
		t.Fatal("enabling the rail should leave an open drawer open")
	}
	host := requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
	if host.W != 36 || host.H != 36 || host.X <= 0 || host.X+host.W >= workspaceRailWidth {
		t.Fatalf("expected a 36 DIP target inside the left 52 DIP rail, got %+v", host)
	}
	group := requirePinnedNavLabel(t, tt, "分组", true)
	status := requirePinnedNavLabel(t, tt, "状态", true)
	if group.X < workspaceRailWidth || status.X < workspaceRailWidth {
		t.Fatal("the drawer should sit beside the rail")
	}
	requirePinnedNavLabel(t, tt, "导航", false)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"当前会话", false)
	clickPinnedNav(t, tt, pinnedNavLabelPrefix+"本机终端")
	waitPinnedNavLocalShell(t, c, queue, 1)
	tt.Frame()
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"当前会话", true)
	requirePinnedNavLabel(t, tt, "会话", true)
	requirePinnedNavLabel(t, tt, "导航", false)
	clickPinnedNav(t, tt, pinnedNavLabelPrefix+"本机终端")
	waitPinnedNavLocalShell(t, c, queue, 2)
	tt.Frame()
	clickPinnedNav(t, tt, pinnedNavLabelPrefix+"端口转发")
	if c.ActiveSession() != nil || c.HubSection != 2 {
		t.Fatalf("the rail should open Hub section 2 directly, got tab=%d section=%d", c.ActiveTabIdx, c.HubSection)
	}
	clickPinnedNav(t, tt, "切换侧边栏")
	requirePinnedNavLabel(t, tt, "状态", false)
	if collapsed := requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true); collapsed != host {
		t.Fatalf("closing the drawer moved the rail, from %+v to %+v", host, collapsed)
	}
	mcp := requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"MCP 与审计", true)
	settings := requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"设置", true)
	if mcp.X != settings.X || mcp.W != settings.W || mcp.Y+mcp.H > settings.Y {
		t.Fatalf("MCP should sit directly above Settings: mcp=%+v settings=%+v", mcp, settings)
	}
	clickPinnedNav(t, tt, pinnedNavLabelPrefix+"MCP 与审计")
	if !c.SettingsOpen || c.SettingsPage != settingsMCP || c.settingsOpenFromTopBar {
		t.Fatal("the MCP shortcut should open MCP settings from the collapsed rail")
	}
	clickPinnedNav(t, tt, "关闭设置")
	tt.Key(ui.Ctrl, ui.KeyB)
	requirePinnedNavLabel(t, tt, "状态", true)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
}

func TestPinnedNavRailRespectsCompactAndFocusModes(t *testing.T) {
	c, _ := newPhase1TestController(t)
	c.SetPinnedNavBarStyle("rail")
	c.SetPinnedNavBar(true)
	c.Sessions, c.ActiveTabIdx, c.StageMode = []*SessionTab{c.newLocalTab()}, 1, 0
	tt := pinnedNavTester(c, 1280)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyZ)
	requirePinnedNavLabel(t, tt, "退出专注模式", true)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", false)
	tt.Key(0, ui.KeyEscape)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
	tt.SetSize(600, 720)
	requirePinnedNavLabel(t, tt, "导航", true)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", false)
	tt.SetSize(1280, 720)
	requirePinnedNavLabel(t, tt, pinnedNavLabelPrefix+"主机", true)
}

func TestPinnedNavWorkspaceStageWidth(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		width                   int
		pinned, drawer, focused bool
		style                   string
		want                    float32
	}{
		{"default drawer", 1200, false, true, false, "", 970},
		{"default hidden", 1200, false, false, false, "", 1180},
		{"full drawer", 1200, true, true, false, "full", 970},
		{"full collapsed", 1200, true, false, false, "full", 1138},
		{"rail plus drawer", 1200, true, true, false, "rail", 918},
		{"rail alone", 1200, true, false, false, "rail", 1138},
		{"compact", 700, true, true, false, "rail", 680},
		{"focused", 1200, true, true, true, "rail", 1180},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Controller{Prefs: AppPreferences{PinnedNavBar: tc.pinned, PinnedNavBarStyle: tc.style}, ShowWing: tc.drawer, FocusMode: tc.focused}
			var got float32
			ui.NewTester(func(u *ui.Context) { got = c.workspaceStageWidth(u) }, tc.width, 720)
			if got != tc.want {
				t.Fatalf("available stage width = %.0f, want %.0f", got, tc.want)
			}
		})
	}
}

func TestPinnedNavPreferencesPersist(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	open := func() *Controller {
		c, err := NewController(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	c := open()
	c.ShowWing = false
	c.SetPinnedNavBarStyle("  RaIL  ")
	c.SetPinnedNavBar(true)
	c.Close()

	c = open()
	if !c.Prefs.PinnedNavBar || c.Prefs.PinnedNavBarStyle != "rail" || c.ShowWing {
		t.Fatalf("expected the normalized rail style with its drawer closed, got pin=%v style=%q drawer=%v", c.Prefs.PinnedNavBar, c.Prefs.PinnedNavBarStyle, c.ShowWing)
	}
	c.SetPinnedNavBarStyle("unknown")
	if c.Prefs.PinnedNavBarStyle != "full" || !c.ShowWing {
		t.Fatal("normalizing a style to full should expand the pinned drawer")
	}
	// The layout is saved while on the Hub, even before shutdown and with no tabs.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var layout workbenchLayout
		ok, err := c.Store.GetPreference(ctx, "workbench_layout", &layout)
		if err != nil {
			t.Fatal(err)
		}
		if ok && layout.ShowWing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the full pin did not persist the expanded layout")
		}
	}
	c.Close()

	c = open()
	if !c.Prefs.PinnedNavBar || c.Prefs.PinnedNavBarStyle != "full" || !c.ShowWing {
		t.Fatalf("expected full pin and open drawer, got pin=%v style=%q drawer=%v", c.Prefs.PinnedNavBar, c.Prefs.PinnedNavBarStyle, c.ShowWing)
	}
	c.installRestoredTabs(core.WorkspaceSnapshot{ShowWing: false}, nil, "", "")
	if !c.ShowWing {
		t.Fatal("restoring a stale tab snapshot hid the saved full drawer")
	}
	c.SetPinnedNavBar(false)
	c.Close()

	c = open()
	if c.Prefs.PinnedNavBar || c.Prefs.PinnedNavBarStyle != "full" {
		t.Fatal("disabling the pin should persist and retain the last style")
	}
}

func TestPinnedNavSettingsOpenOrigin(t *testing.T) {
	for _, tc := range []struct {
		name, button string
		width        int
		fromTop      bool
	}{
		{"desktop gear", "设置", 1280, true},
		{"compact gear", "设置", 420, true},
		{"rail settings", pinnedNavLabelPrefix + "设置", 1280, false},
		{"shortcut", "", 1280, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			c.SetPinnedNavBarStyle("rail")
			c.SetPinnedNavBar(true)
			tt := pinnedNavTester(c, tc.width)
			if tc.button != "" {
				clickPinnedNav(t, tt, tc.button)
			} else {
				tt.Key(ui.Ctrl, ui.KeyComma)
			}
			if !c.SettingsOpen || c.settingsOpenFromTopBar != tc.fromTop {
				t.Fatalf("settings open=%v from toolbar=%v, want open with from toolbar=%v", c.SettingsOpen, c.settingsOpenFromTopBar, tc.fromTop)
			}
			if tc.fromTop {
				clickPinnedNav(t, tt, "关闭设置")
				tt.Key(ui.Ctrl, ui.KeyComma)
				if !c.SettingsOpen || c.settingsOpenFromTopBar {
					t.Fatal("Ctrl+, should reopen settings with the centered origin after a toolbar launch")
				}
			}
		})
	}
}
