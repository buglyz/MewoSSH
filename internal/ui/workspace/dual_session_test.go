package workspace

import (
	"strings"
	"testing"

	"mewossh/internal/core"

	"github.com/egoist/mygo/ui"
)

func newDualWorkspaceTester(c *Controller, width, height int) *ui.Tester {
	tt := ui.NewTesterWith(c.View, width, height, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetTitleBar(ui.TitleBar{Height: WorkspaceTitleBarHeight, Right: 138, Bottom: WorkspaceTitleBarHeight})
	tt.Frame()
	return tt
}

func dualControlAt(t *testing.T, tt *ui.Tester, name string, at func(ui.Rect) bool) ui.Rect {
	t.Helper()
	for _, item := range tt.AccessAll() {
		r := item.Bounds
		if item.Focusable && item.Name == name && r.W > 0 && r.H > 0 && at(r) {
			return r
		}
	}
	t.Fatalf("missing control %q in the expected region; rendered: %v", name, tt.Texts())
	return ui.Rect{}
}

func clickDualRect(tt *ui.Tester, r ui.Rect) {
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
}

func dualTestTabs() (left, right, third *SessionTab) {
	return &SessionTab{ID: "dual-one", Title: "生产网关", State: SessionConnected,
			ConnCfg: core.Connection{ID: "gw", Host: "prod.example.test", Port: 22, Username: "ops"}},
		&SessionTab{ID: "dual-two", Title: "备份节点", State: SessionConnected,
			ConnCfg: core.Connection{ID: "backup", Host: "backup.example.test", Port: 2222, Username: "deploy"}},
		&SessionTab{ID: "dual-three", Title: "本机终端", IsLocal: true, State: SessionConnected}
}

func TestDualSessionToggleAndPicker(t *testing.T) {
	c, _ := newPhase1TestController(t)
	if c.DualSessionSplitPct != 50 {
		t.Fatalf("default divider = %g%%", c.DualSessionSplitPct)
	}
	c.ToggleDualSessionSplit()
	if c.SplitSessionMode {
		t.Fatal("the hub opened an empty left pane")
	}
	left, right, _ := dualTestTabs()
	c.Sessions, c.ActiveTabIdx = []*SessionTab{left}, 1
	c.Connections = []core.Connection{right.ConnCfg}
	c.Connections[0].Name = right.Title
	tt := newDualWorkspaceTester(c, 1280, 800)
	header := func(r ui.Rect) bool { return r.X >= workspaceTrayWidth && r.Y >= WorkspaceTitleBarHeight && r.Y < 100 }
	for _, label := range []string{"查找", "水平分屏", "垂直分屏", "双会话分屏", "专注模式", "弹出独立窗口"} {
		occurrences := 0
		for _, txt := range tt.Texts() {
			if txt == label {
				occurrences++
			}
		}
		if r := dualControlAt(t, tt, label, header); r.W != 26 || r.H != 26 || occurrences != 1 {
			t.Fatalf("%q should be a 26×26 icon: %+v", label, r)
		}
	}
	clickTaskDialogControl(t, tt, "双会话分屏")
	if !c.SplitSessionMode || c.LeftSplitSession() != left || c.RightSplitSession() != nil {
		t.Fatal("one session should open a right-pane picker")
	}
	requireTaskDialogTexts(t, tt, "右侧分屏 · 选择或新建会话", "已保存主机", right.Title,
		"新建当前主机连接", "新建本机终端")
	clickTaskDialogControl(t, tt, "退出分屏")
	if c.SplitSessionMode || c.FocusedSession() != left {
		t.Fatal("leaving the picker did not preserve the session")
	}

	c.Sessions = append(c.Sessions, right)
	c.SplitRightSessionID = left.ID // A stale assignment must never mirror the left terminal.
	if c.RightSplitSession() != nil {
		t.Fatal("the right slot returned the left session")
	}
	c.ToggleDualSessionSplit()
	if c.LeftSplitSession() != left || c.RightSplitSession() != right || c.SplitFocusRight {
		t.Fatal("split did not auto-select the next main-window session")
	}
	c.ToggleDualSessionSplit()
	if c.SplitSessionMode || c.SplitFocusRight || c.FocusedSession() != left {
		t.Fatal("toggling off did not restore the single left session")
	}
}

func TestDualSessionSelectionSwapAndClose(t *testing.T) {
	left, right, third := dualTestTabs()
	c := &Controller{Sessions: []*SessionTab{left, right, third}}
	c.OpenSessionInRightSplit(left)
	if c.SplitSessionMode || c.ActiveTabIdx != 1 {
		t.Fatal("opening from the hub should first select the main tab")
	}
	c.OpenSessionInRightSplit(left)
	if !c.SplitSessionMode || c.RightSplitSession() != right {
		t.Fatal("opening the left session on the right must select another session")
	}
	c.OpenSessionInRightSplit(right)
	if c.ActiveTabIdx != 1 || c.LeftSplitSession() != left || c.FocusedSession() != right {
		t.Fatal("opening a right session disturbed the left slot")
	}
	c.SelectSessionTab(1)
	if c.SplitFocusRight || c.FocusedSession() != left {
		t.Fatal("clicking the left tab did not select its terminal")
	}
	c.SelectSessionTab(2)
	if !c.SplitFocusRight || c.FocusedSession() != right {
		t.Fatal("clicking the right tab did not select its terminal")
	}
	c.SelectSessionTab(3)
	if c.ActiveTabIdx != 1 || c.RightSplitSession() != third || c.FocusedSession() != third {
		t.Fatal("the third tab did not replace the focused right slot")
	}
	c.SelectSessionTab(1)
	c.SelectSessionTab(2)
	if c.LeftSplitSession() != right || c.RightSplitSession() != third || c.FocusedSession() != right {
		t.Fatal("clicking a third tab with left focus should replace the left slot")
	}
	c.SwapDualSplitSessions()
	if c.LeftSplitSession() != third || c.RightSplitSession() != right || c.FocusedSession() != right {
		t.Fatal("swap did not keep focus with the same session")
	}
	c.CloseDualSessionSplit()
	if c.SplitSessionMode || c.SplitRightSessionID != "" || c.SplitFocusRight || c.ActiveSession() != right {
		t.Fatal("closing split did not keep the previously focused session")
	}
	c.OpenSessionInRightSplit(third)
	c.SelectSessionTab(0)
	if c.SplitSessionMode || c.SplitRightSessionID != "" || c.FocusedSession() != nil {
		t.Fatal("leaving for the hub left split state behind")
	}
}

func TestDualSessionClosingTabPreservesOtherSession(t *testing.T) {
	for _, closeLeft := range []bool{true, false} {
		name := "close-right"
		if closeLeft {
			name = "close-left"
		}
		t.Run(name, func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			left, right, third := dualTestTabs()
			c.Sessions = []*SessionTab{left, right, third}
			c.SwitchActiveTab(1)
			c.OpenSessionInRightSplit(right)
			closing, kept := right, left
			if closeLeft {
				closing, kept = left, right
			}
			c.Transfers = []core.TransferItem{{SessionID: closing.ID, Status: core.TransferQueued}}
			c.RequestCloseTab(c.sessionTabIndex(closing))
			if c.PendingCloseGuard == nil || !c.SplitSessionMode || c.RightSplitSession() != right {
				t.Fatal("requesting confirmation changed the displayed sessions")
			}
			c.PendingCloseGuard.OnConfirm()
			if c.SplitSessionMode || c.SplitRightSessionID != "" || c.SplitFocusRight ||
				c.ActiveSession() != kept || c.sessionTabIndex(closing) != 0 || len(c.Sessions) != 2 {
				t.Fatal("closing a split session did not leave the other session active")
			}
		})
	}
}

func TestDualSessionCloseTabAndGoToHubFromTopBar(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right, third := dualTestTabs()
	c.Sessions, c.ActiveTabIdx = []*SessionTab{left, right, third}, 1
	c.ToggleDualSessionSplit()
	tt := newDualWorkspaceTester(c, 1280, 800)
	clickTaskDialogControl(t, tt, "关闭会话")
	if c.SplitSessionMode || c.FocusedSession() != right || len(c.Sessions) != 2 || c.sessionTabIndex(left) != 0 {
		t.Fatal("closing the top tab did not promote the surviving right session")
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	tt.Frame()
	clickTaskDialogControl(t, tt, "工作台")
	if c.SplitSessionMode || c.FocusedSession() != nil || tt.HasText("选择会话…") {
		t.Fatal("opening the hub did not clear the split")
	}
}

func TestDualSessionNumberingByLocalGroupAndEndpoint(t *testing.T) {
	left, right, local := dualTestTabs()
	right.ConnCfg = core.Connection{ID: "different-id", Host: "PROD.example.test", Port: 22, Username: left.ConnCfg.Username}
	right.Title = left.Title
	otherLocal := &SessionTab{ID: "local2", Title: local.Title, IsLocal: true}
	sameSaved := &SessionTab{ID: "same-profile", Title: left.Title, ConnCfg: left.ConnCfg}
	otherUser := &SessionTab{ID: "other-user", Title: "审计账号",
		ConnCfg: core.Connection{Host: left.ConnCfg.Host, Port: 22, Username: "audit"}}
	c := &Controller{Sessions: []*SessionTab{local, left, otherUser, right, otherLocal, sameSaved}}
	for tab, want := range map[*SessionTab]string{
		left: "生产网关 #1", right: "生产网关 #2", sameSaved: "生产网关 #3", otherUser: "审计账号",
		local: "本机终端 #1", otherLocal: "本机终端 #2",
	} {
		if got := c.displaySessionTabLabel(tab); got != want {
			t.Errorf("%s: label = %q, want %q", tab.ID, got, want)
		}
	}
	sameSaved.ConnCfg.Host = "updated.example.test"
	c.Sessions = []*SessionTab{left, sameSaved}
	if c.displaySessionTabLabel(sameSaved) != "生产网关 #2" {
		t.Fatal("changing the endpoint of the same saved host lost its session numbering")
	}
}

func TestDualSessionSideBySideFocusAndCommandTargets(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right, third := dualTestTabs()
	leftTerm, leftPeer := phase1PipeTerminal(t)
	rightTerm, rightPeer := phase1PipeTerminal(t)
	left.RootPane = NewLeafPane("left-pty", leftTerm, nil)
	right.Term = rightTerm // Also cover tabs with a terminal but no pane tree.
	c.applyTerminalAppearance(leftTerm, rightTerm)
	leftTerm.Feed([]byte("ops@prod:~$ uptime\r\n 09:41:06 up 12 days,  2 users,  load average: 0.08, 0.14, 0.19\r\nops@prod:~$ "))
	rightTerm.Feed([]byte("deploy@backup:~$ df -h\r\nFilesystem      Size  Used Avail Use% Mounted on\r\n/dev/sda1        80G   25G   55G  32% /\r\n\r\nbackup-ready\r\ndeploy@backup:~$ "))
	c.Sessions, c.ActiveTabIdx, c.StageMode = []*SessionTab{left, right, third}, 1, 1
	tt := newDualWorkspaceTester(c, 1280, 800)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyL)
	tt.Frame()
	if !c.SplitSessionMode {
		t.Fatal("Ctrl+Shift+L did not open dual-session mode")
	}
	header := func(r ui.Rect) bool { return r.X > workspaceTrayWidth && r.Y >= WorkspaceTitleBarHeight && r.Y < 140 }
	l := dualControlAt(t, tt, left.Title, header)
	r := dualControlAt(t, tt, right.Title, header)
	if l.X+l.W >= r.X || l.Y != r.Y {
		t.Fatalf("titles are not side by side: left=%+v right=%+v", l, r)
	}
	for _, badge := range []string{"左", "右"} {
		count := 0
		for _, label := range tt.Texts() {
			if label == badge {
				count++
			}
		}
		if count != 2 {
			t.Fatalf("missing %q indicator in sidebar or header: %v", badge, tt.Texts())
		}
	}
	// Clicking the terminal itself must select the right slot and accept keys
	// without the other terminal grabbing focus in the subsequent frame.
	tt.ClickAt(r.X+100, 180)
	tt.Frame()
	if c.FocusedSession() != right || c.LeftSplitSession() != left || c.visibleMetrics.Load() != right {
		t.Fatal("terminal click did not retarget the focused session and vitals")
	}
	tt.Type("r")
	assertPhase1TerminalWrite(t, rightPeer, "r")

	clickTaskDialogControl(t, tt, "命令")
	tt.Type("pwd")
	tt.Key(0, ui.KeyEnter)
	assertPhase1TerminalWrite(t, rightPeer, "pwd\r")
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	clickTaskDialogControl(t, tt, "查找终端内容")
	tt.Type("backup-ready")
	tt.Key(0, ui.KeyEnter)
	if got := rightTerm.SearchStatus(); got.Text != "backup-ready" || leftTerm.SearchStatus().Text != "" {
		t.Fatalf("Ctrl+F searched the wrong terminal: right=%+v left=%+v", got, leftTerm.SearchStatus())
	}

	clickDualRect(tt, dualControlAt(t, tt, left.Title, header))
	if c.FocusedSession() != left || c.visibleMetrics.Load() != left || rightTerm.SearchStatus().Text != "" {
		t.Fatal("left header did not transfer focus and clean up the old terminal search")
	}
	tt.Type("l")
	assertPhase1TerminalWrite(t, leftPeer, "l")

	clickTaskDialogControl(t, tt, "互换左右")
	if c.LeftSplitSession() != right || c.RightSplitSession() != left || c.FocusedSession() != left {
		t.Fatal("the swap control lost the focused session")
	}
	clickTaskDialogControl(t, tt, "关闭分屏")
	if c.SplitSessionMode || c.ActiveSession() != left || tt.HasText("选择会话…") {
		t.Fatal("closing split from the header did not restore the focused tab")
	}
}

func TestDualSessionDividerAndNarrowFallback(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right, _ := dualTestTabs()
	c.Sessions, c.ActiveTabIdx = []*SessionTab{left, right}, 1
	c.OpenSessionInRightSplit(right)
	tt := newDualWorkspaceTester(c, 1620, 800)
	divider, ok := tt.Find("Divider")
	if !ok || divider.W <= 0 {
		t.Fatal("missing draggable split divider")
	}
	x, y := divider.X+divider.W/2, divider.Y+divider.H/2
	tt.Press(x, y)
	tt.Move(workspaceTrayWidth+5, y)
	tt.Release(workspaceTrayWidth+5, y)
	tt.Frame()
	if c.DualSessionSplitPct != 25 {
		t.Fatalf("divider was not clamped at 25%%: %g", c.DualSessionSplitPct)
	}

	tt.SetSize(640, 800)
	tt.Frame()
	if !tt.HasText(right.Title) || tt.HasText("选择会话…") || c.LeftSplitSession() != left || c.FocusedSession() != right {
		t.Fatal("a narrow window should show the focused session and preserve both slots")
	}
	tt.SetSize(1280, 800)
	tt.Frame()
	requireTaskDialogTexts(t, tt, "选择会话…", "左", "右")
}

func TestDualSessionFocusWithinNestedTerminal(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right, _ := dualTestTabs()
	upper, _ := phase1PipeTerminal(t)
	lower, peer := phase1PipeTerminal(t)
	right.RootPane = &PaneNode{IsSplit: true, Axis: SplitVertical, Pct: 50,
		Left: NewLeafPane("right-upper", upper, nil), Right: NewLeafPane("right-lower", lower, nil)}
	right.ActivePaneID = right.RootPane.Left.ID
	c.Sessions, c.ActiveTabIdx = []*SessionTab{left, right}, 1
	c.ToggleDualSessionSplit()
	tt := newDualWorkspaceTester(c, 1280, 800)
	tt.ClickAt(920, 560)
	tt.Frame()
	if c.FocusedSession() != right || c.LeftSplitSession() != left || right.PrimaryTerminal() != lower {
		t.Fatal("clicking a nested terminal did not make it the focused side's command target")
	}
	tt.Type("y")
	assertPhase1TerminalWrite(t, peer, "y")
}

func TestDualSessionContextMenusAndSwitcher(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right, third := dualTestTabs()
	c.Sessions, c.ActiveTabIdx, c.PrivacyMask = []*SessionTab{left, right, third}, 1, true
	tt := newDualWorkspaceTester(c, 1280, 800)
	for _, item := range tt.AccessAll() {
		if item.Focusable && item.Bounds.X < workspaceTrayWidth &&
			(item.Name == "新建同主机连接" || item.Name == "在右侧分屏显示") {
			t.Fatalf("session sidebar rendered an inline action: %q", item.Name)
		}
	}
	rightClick := func(r ui.Rect) {
		tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}
	pickMenuItem := func(name string) {
		t.Helper()
		item, ok := tt.AccessByRole(ui.RoleMenuItem, name)
		if !ok || item.Bounds.W <= 0 {
			t.Fatalf("missing menu item %q: %v", name, tt.Texts())
		}
		clickDualRect(tt, item.Bounds)
	}
	sidebar := func(r ui.Rect) bool { return r.X < workspaceTrayWidth && r.Y >= WorkspaceTitleBarHeight }
	rightClick(dualControlAt(t, tt, right.Title, sidebar))
	if _, ok := tt.AccessByRole(ui.RoleMenuItem, "新建同主机连接"); !ok {
		t.Fatal("sidebar context menu is missing the independent connection action")
	}
	pickMenuItem("在右侧分屏显示")
	if c.RightSplitSession() != right || c.FocusedSession() != right || c.ActiveTabIdx != 1 {
		t.Fatal("sidebar context menu did not open the requested session on the right")
	}
	assertSettingsHiddenText(t, tt, left.ConnCfg.Host, right.ConnCfg.Host)

	switcher := func(r ui.Rect) bool { return r.X > 750 && r.Y >= WorkspaceTitleBarHeight && r.Y < 100 }
	clickDualRect(tt, dualControlAt(t, tt, "选择会话…", switcher))
	pickMenuItem(third.Title)
	if c.RightSplitSession() != third || c.FocusedSession() != third || c.LeftSplitSession() != left {
		t.Fatal("the right switcher displaced the left session")
	}
	top := func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }
	rightClick(dualControlAt(t, tt, third.Title, top))
	if _, ok := tt.AccessByRole(ui.RoleMenuItem, "移到独立窗口"); !ok {
		t.Fatal("top tab context menu lost the explicit window action")
	}
	pickMenuItem("退出右侧分屏")
	if c.SplitSessionMode || c.ActiveSession() != third {
		t.Fatal("exiting from a tab context menu did not keep the focused session")
	}
}

func TestDualSessionRightPickerStartsIndependentSSH(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c, cn := f.controller, f.conn
	c.ConnectSSH(cn)
	left := c.ActiveSession()
	f.await(t, func() bool { return left.State != SessionConnecting })
	if left.State != SessionConnected {
		t.Fatal(left.ErrorMsg)
	}
	c.ToggleDualSessionSplit()
	tt := newDualWorkspaceTester(c, 1280, 800)
	clickTaskDialogControl(t, tt, "新建当前主机连接")
	right := c.RightSplitSession()
	if right == nil || c.ActiveTabIdx != 1 || c.LeftSplitSession() != left || c.FocusedSession() != right ||
		right.DetachedWin != nil || right.closeWithWindow {
		t.Fatal("the picker displaced the left tab or launched an independent window")
	}
	f.await(t, func() bool { return right.State != SessionConnecting })
	if right.State != SessionConnected || right.DialRes.Client == left.DialRes.Client {
		t.Fatalf("the picker did not open a separate connection: %s", right.ErrorMsg)
	}
}

func TestDualSessionRightPickerStartsLocalShell(t *testing.T) {
	localDir := t.TempDir()
	c, queue := newPhase1TestController(t)
	left, _, _ := dualTestTabs()
	c.Sessions, c.ActiveTabIdx = []*SessionTab{left}, 1
	c.Prefs.LocalDefaultDir = localDir
	c.ToggleDualSessionSplit()
	tt := newDualWorkspaceTester(c, 1280, 800)
	clickDualRect(tt, dualControlAt(t, tt, "新建本机终端", func(r ui.Rect) bool {
		return r.X > 750 && r.Y >= WorkspaceTitleBarHeight
	}))
	awaitPhase1UI(t, queue, func() bool {
		return len(c.Sessions) == 2 || len(c.Toasts) > 0 && c.Toasts[0].Kind == ToastError
	})
	right := c.RightSplitSession()
	if right == nil || !right.IsLocal || right.PrimaryTerminal() == nil || c.LeftSplitSession() != left ||
		c.FocusedSession() != right || right.DetachedWin != nil {
		t.Fatalf("the local shell did not enter the right pane: %v", c.Toasts)
	}
}

func TestDualSessionTopAccountEntry(t *testing.T) {
	routeP3Cloud(t, p3Cloud(t, nil).URL)
	for _, tc := range []struct {
		name    string
		width   int
		backend SyncBackendChoice
	}{
		{"desktop-off", 1280, SyncBackendOff},
		{"compact-unset", 390, ""},
		{"cloud-signed-out", 1280, SyncBackendMewoCloud},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			c.SyncSettings.Backend = tc.backend
			tt := newDualWorkspaceTester(c, tc.width, 800)
			r := dualControlAt(t, tt, "登录", func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight })
			if r.X+r.W > float32(tc.width)-138 {
				t.Fatalf("login sits under native caption controls: %+v", r)
			}
			clickDualRect(tt, r)
			if !c.IsAuthModalOpen() || c.SyncSettings.AuthModal.RegisterMode || c.SettingsOpen {
				t.Fatalf("account entry did not open the standalone sign-in dialog: %v", tt.Texts())
			}
			requireTaskDialogTexts(t, tt, "登录 MewoCloud", "邮箱", "密码", "还没有账号？前往注册")
			clickTaskDialogControl(t, tt, "还没有账号？前往注册")
			requireTaskDialogTexts(t, tt, "注册 MewoCloud 账号", "确认密码")
			tt.Key(0, ui.KeyEscape)
			if c.IsAuthModalOpen() || c.hasBlockingOverlay(nil) {
				t.Fatal("dismissing account registration did not return control to the workbench")
			}
		})
	}
}

func TestDualSessionTopSyncAccountPrivacyAndConflicts(t *testing.T) {
	c, _ := newPhase1TestController(t)
	const email = "user@example.test"
	c.SyncSettings = SyncSettingsState{Backend: SyncBackendMewoCloud, SignedIn: true, UserEmail: email, ConflictCount: 1}
	tt := newDualWorkspaceTester(c, 1280, 800)
	topBar := func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }
	dualControlAt(t, tt, "云端同步 · 1 项冲突", topBar)
	account, _ := tt.Access("云端同步 · 1 项冲突")
	if !strings.Contains(account.Description, email) || !strings.Contains(account.Description, "已登录") {
		t.Fatalf("missing account tooltip: %q", account.Description)
	}
	c.PrivacyMask = true
	tt.Frame()
	account, _ = tt.Access("云端同步 · 1 项冲突")
	if strings.Contains(account.Description, email) || strings.Contains(account.Description, "example.test") ||
		!strings.Contains(account.Description, "已登录") {
		t.Fatalf("masked account tooltip: %q", account.Description)
	}
	clickDualRect(tt, dualControlAt(t, tt, "云端同步 · 1 项冲突", topBar))
	if !c.SyncConflict.Open {
		t.Fatal("the conflict indicator did not open conflict review")
	}
}
