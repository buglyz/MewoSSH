package workspace

import (
	"slices"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestCloseLastTabReleasesSessionSlot(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c := f.controller
	c.ConnectSSH(f.conn)
	tab := c.ActiveSession()
	f.await(t, func() bool { return tab.SFTPSvc != nil })
	slots := c.Sessions
	c.CloseTabForce(1)
	if len(c.Sessions) != 0 || slots[0] != nil {
		t.Fatal("the backing array still holds the closed terminal and its glyph cache")
	}
	select {
	case <-tab.Term.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("closing the last tab left its terminal running")
	}
}

func TestTransportDropRestoresSplit(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c := f.controller
	c.ConnectSSH(f.conn)
	tab := c.ActiveSession()
	f.await(t, func() bool { return tab.SFTPSvc != nil })
	c.SplitSessionPane(tab, SplitVertical)
	f.await(t, func() bool { return tab.RootPane.LeafCount() == 2 })
	tab.RootPane.Pct = 37
	tab.ZoomedPaneID = tab.ActivePaneID
	old := tab.DialRes
	if err := old.Client.Close(); err != nil {
		t.Fatal(err)
	}
	f.await(t, func() bool { return tab.reconnect != nil })
	f.await(t, func() bool { return tab.SFTPSvc != nil && tab.DialRes != old })
	if tab.RootPane.LeafCount() != 2 || tab.RootPane.Pct != 37 || tab.RootPane.Axis != SplitVertical || tab.ActivePaneID != tab.RootPane.Right.ID || tab.ZoomedPaneID != tab.ActivePaneID || tab.retries != 0 {
		t.Fatalf("lost split after reconnect: %+v", tab.RootPane)
	}
	if err := tab.DialRes.Client.Close(); err != nil {
		t.Fatal(err)
	}
	f.await(t, func() bool { return tab.reconnect != nil })
	tt := ui.NewTesterWith(c.View, 1160, 780, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if !tt.HasText("秒后自动重连") {
		t.Fatalf("missing countdown: %v", tt.Texts())
	}
	if err := tt.Click("停止重连"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.reconnect != nil || tab.State != SessionDisconnected {
		t.Fatal("retry still scheduled")
	}
}

func TestKeepAliveTimeoutSchedulesRecovery(t *testing.T) {
	f := newIndependentSSHFixture(t)
	f.conn.KeepAliveSec = 1
	c := f.controller
	c.ConnectSSH(f.conn)
	tab := c.ActiveSession()
	f.await(t, func() bool { return tab.SFTPSvc != nil })
	// The fixture rejects the first keepalive, then stops replying entirely.
	deadline := time.Now().Add(4 * time.Second)
	for f.keepAlives.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if f.keepAlives.Load() < 1 {
		t.Fatal("missing keepalive")
	}
	f.muteKeepAlive.Store(true)
	f.await(t, func() bool { return tab.reconnect != nil })
	if tab.State != SessionDisconnected || f.keepAlives.Load() < 2 {
		t.Fatal("connection should time out only after a missing reply")
	}
	c.stopReconnect(tab)
}

func TestSavedSpaceAndPlacesAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	c := newBackdropTestController(t, dir)
	a, b := c.newLocalTab(), c.newLocalTab()
	a.RootPane = NewLeafPane("first", nil, nil)
	a.RootPane.SplitLeaf("first", SplitVertical, NewLeafPane("second", nil, nil))
	a.RootPane.Pct = 41
	c.Sessions = []*SessionTab{a, b}
	c.ActiveTabIdx = 1
	c.OpenSessionInRightSplit(b)
	c.DualSessionSplitPct = 61
	tt := ui.NewTesterWith(c.View, 1180, 780, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	tt.Frame()
	if !c.libraryDialog.open {
		t.Fatal("library shortcut")
	}
	if err := tt.Click("工作区名称"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Daily")
	if err := tt.Click("保存当前布局"); err != nil {
		t.Fatal(err)
	}
	if len(c.library.Spaces) != 1 || c.saveNamedWorkspace("daily") {
		t.Fatal("workspace not unique")
	}
	tab := &SessionTab{ConnCfg: core.Connection{ID: "fixture"}}
	for _, d := range []string{"/etc", "/app", "/etc", "/srv"} {
		c.recordVisit(tab, d)
	}
	c.bookmark(tab, "/app")
	c.Close()
	next := newBackdropTestController(t, dir)
	v := next.places(tab)
	if !slices.Equal(v.Recent, []string{"/srv", "/etc", "/app"}) || v.frequent()[0] != "/etc" || !slices.Equal(v.Favorites, []string{"/app"}) {
		t.Fatalf("stored paths: %+v", v)
	}
	if len(next.places(&SessionTab{ConnCfg: core.Connection{ID: "other"}}).Recent) > 0 {
		t.Fatal("history leaked")
	}
	posted := make(chan func(), 128)
	next.postUITest = func(fn func()) { posted <- fn }
	next.openLibrary(nil)
	tt = ui.NewTesterWith(next.View, 1150, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if err := tt.Click("打开工作区：Daily"); err != nil {
		t.Fatal(err)
	}
	waitBackdropActions(t, posted, func() bool { return len(next.Sessions) == 2 })
	if !next.SplitFocusRight || next.DualSessionSplitPct != 61 || next.RightSplitSession() != next.Sessions[1] || next.Sessions[0].RootPane.Pct != 41 || next.Sessions[0].RootPane.Axis != SplitVertical {
		t.Fatalf("layout not restored: %+v", next.captureWorkspace())
	}
}

func TestRecordShortcutConflictAndDispatch(t *testing.T) {
	c, _ := p3Controller(t)
	c.OpenAboutSettingsPage()
	c.SettingsQuery = "快捷键"
	tt := ui.NewTesterWith(c.View, 1200, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	clickSettingsControl(t, tt, "自定义快捷键")
	tt.Frame()
	clickSettingsControl(t, tt, "修改：工作区")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyT)
	tt.Frame()
	if !tt.HasText("已用于") || c.shortcut("Ctrl+Shift+W") != "Ctrl+Shift+W" {
		t.Fatalf("conflict: %v", tt.Texts())
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyY)
	tt.Frame()
	if c.shortcut("Ctrl+Shift+W") != "Ctrl+Alt+Y" {
		t.Fatalf("capture: %v", tt.Texts())
	}
	clickSettingsControl(t, tt, "关闭快捷键")
	tt.Frame()
	clickSettingsControl(t, tt, "关闭设置")
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyW)
	tt.Frame()
	if c.libraryDialog.open {
		t.Fatal("old binding still installed")
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyY)
	tt.Frame()
	if !c.libraryDialog.open {
		t.Fatal("new binding did not dispatch")
	}
	c.Close()
	again := newBackdropTestController(t, c.DataDir)
	if again.shortcut("Ctrl+Shift+W") != "Ctrl+Alt+Y" {
		t.Fatal("lost saved binding")
	}
}

func TestCustomSnippetShortcutTogglesAndResets(t *testing.T) {
	c, _ := p3Controller(t)
	if c.assignShortcut("Ctrl+J", "Ctrl+V") == "" {
		t.Fatal("accepted reserved paste shortcut")
	}
	if err := c.assignShortcut("Ctrl+J", "Ctrl+Alt+J"); err != "" {
		t.Fatal(err)
	}
	tt := ui.NewTesterWith(c.View, 1200, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	for _, wantOpen := range []bool{true, false} {
		tt.Key(ui.Ctrl|ui.Alt, ui.KeyJ)
		tt.Frame()
		if c.SnippetDrawer.Open != wantOpen {
			t.Fatalf("snippet modal open=%t want %t", c.SnippetDrawer.Open, wantOpen)
		}
	}
	c.OpenAboutSettingsPage()
	c.SettingsQuery = "快捷键"
	tt.Frame()
	clickSettingsControl(t, tt, "自定义快捷键")
	tt.Frame()
	clickSettingsControl(t, tt, "恢复默认")
	tt.Frame()
	if c.shortcut("Ctrl+J") != "Ctrl+J" || c.Prefs.Keymap != nil {
		t.Fatal("reset did not remove custom keys")
	}
}

func TestResourceHistoryGapsAndBounds(t *testing.T) {
	tab := &SessionTab{}
	now := time.Now()
	for i := range 510 {
		tab.history.add(core.HostMetricsSnapshot{CPUAvailable: true, CPUPercent: float64(i % 100), NetRateReady: i > 5, NetRxBps: 1024}, now.Add(time.Duration(i)*3*time.Second))
	}
	points := tab.history.points
	if len(points) != 301 || points[len(points)-1].values[1] != -1 {
		t.Fatal("history retention or missing value")
	}
	tt := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ui.Column(u).Fill().Children(func() { renderHistoryCharts(u, p, tab) })
	}, 740, 810)
	tt.Frame()
	if err := tt.Click("5 分钟"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.history.window != 1 || !tt.HasText("99.0%") {
		t.Fatal("chart range did not update")
	}
}
