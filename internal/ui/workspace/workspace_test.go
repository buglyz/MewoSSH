package workspace

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"mewossh/internal/core"
	"mewossh/internal/filesearch"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func BenchmarkWorkspaceViewFrame(b *testing.B) {
	ctx := b.Context()
	c, err := NewController(ctx, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Close)
	c.SkipWorkspaceSnapshots = true

	for i := range 30 {
		if _, err := c.Store.SaveConnection(ctx, core.Connection{
			Name: fmt.Sprintf("EDGE-%02d · 巡检节点", i+1), Host: fmt.Sprintf("192.0.2.%d", i+1),
			Username: "ops", Port: 22, AuthType: core.AuthAgent,
			GroupName: "生产", Tags: []string{"巡检", "Linux"}, Favorite: i%3 == 0,
		}); err != nil {
			b.Fatal(err)
		}
	}
	for _, title := range []string{"uptime", "df -h", "systemctl status api"} {
		if _, err := c.Store.SaveSnippet(ctx, core.Snippet{
			Title: title, Template: title, Category: "巡检", Favorite: true,
		}); err != nil {
			b.Fatal(err)
		}
	}
	c.ReloadAllFromDB(ctx)
	for i, conn := range c.Connections[:3] {
		pipe, peer := net.Pipe()
		b.Cleanup(func() { _ = peer.Close() })
		term, err := terminal.New(terminal.Options{Conn: pipe})
		if err != nil {
			_ = pipe.Close()
			b.Fatal(err)
		}
		term.Feed([]byte("ops@edge:~$ uptime\r\n 16:20:00 up 12 days, load average: 0.32, 0.41, 0.38\r\nops@edge:~$ "))
		id := fmt.Sprintf("benchmark-%d", i)
		c.Sessions = append(c.Sessions, &SessionTab{
			ID: id, Title: conn.Name, ConnCfg: conn, State: SessionConnected, Term: term,
			StopBgCh: make(chan struct{}), RootPane: NewLeafPane(id, term, nil), ActivePaneID: id,
		})
	}

	c.SearchQuery, c.CommandInput = "edge", "uptime"

	// The directory and terminal are alternate stages of the same workbench.
	for _, stage := range []struct {
		name string
		tab  int
	}{{"HostDirectory", 0}, {"ActiveSession", 1}} {
		b.Run(stage.name, func(b *testing.B) {
			c.ActiveTabIdx = stage.tab
			tt := ui.NewTester(c.View, 1360, 840)
			tt.Advance(time.Second) // Measure settled frames, excluding startup and transitions.
			tt.Frame()
			b.ReportAllocs()
			for b.Loop() {
				tt.Frame()
			}
		})
	}
}

func seedHostRows(c *Controller, n int) {
	rows := make([]core.Connection, n)
	for i := range rows {
		rows[i] = core.Connection{ID: fmt.Sprintf("row-%d", i), Name: fmt.Sprintf("edge-%04d", i), Host: "node.example.test", Username: "ops", AuthType: core.AuthAgent, Port: 22, Tags: []string{"prod"}}
	}
	c.applyHostCatalog(rows, nil)
}

func BenchmarkLargeHostDirectory(b *testing.B) {
	c, err := NewController(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Close)
	for _, n := range []int{300, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			seedHostRows(c, n)
			tt := ui.NewTester(c.View, 1360, 840)
			tt.Advance(time.Second)
			tt.Frame()
			b.ReportAllocs()
			for b.Loop() {
				tt.Frame()
			}
		})
	}
}

func TestHostDirectoryVirtualNavigation(t *testing.T) {
	for _, size := range [][2]int{{1360, 840}, {420, 760}, {640, 440}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			seedHostRows(c, 1000)
			tt := ui.NewTester(c.View, size[0], size[1])
			tt.Advance(time.Second)
			tt.Frame()
			first, last := "连接主机 edge-0000", "连接主机 edge-0999"
			if _, ok := tt.Access(first); !ok {
				t.Fatal("first host missing")
			}
			if _, ok := tt.Access(last); ok {
				t.Fatal("rendered a distant host")
			}
			for _, step := range []struct {
				key   ui.Key
				index int
				label string
			}{{ui.KeyEnd, 999, last}, {ui.KeyHome, 0, first}} {
				tt.Key(0, step.key)
				tt.Frame()
				tt.Advance(time.Second)
				tt.Frame()
				if c.SelectedConn != step.index || !tt.Focused(step.label) {
					lo, hi := c.hostDirectory.list.Visible()
					t.Fatalf("wanted %q, selected=%d visible=%d..%d", step.label, c.SelectedConn, lo, hi)
				}
			}
			c.SearchQuery = "edge-0999"
			tt.Frame()
			if _, ok := tt.Access(last); !ok || c.SelectedConn != -1 {
				t.Fatal("filtered item inaccessible")
			}
		})
	}
}

func TestHostDirectoryCacheUsesCurrentFiltersAndCatalog(t *testing.T) {
	c := Controller{HomeFilter: "全部主机", Connections: []core.Connection{
		{Name: "Gateway", FolderID: "east", GroupName: "生产", Favorite: true, Tags: []string{"Linux"}},
		{Name: "Gateway 2", FolderID: "west", GroupName: "预发", Tags: []string{"Linux"}},
		{Name: "DB", FolderID: "east", GroupName: "生产", Favorite: true, Tags: []string{"Postgres"}},
	}}
	require := func(want ...int) []int {
		t.Helper()
		got := c.visibleHostIndexes()
		if !slices.Equal(got, want) {
			t.Fatalf("visible hosts: got %v, want %v", got, want)
		}
		return got
	}
	c.SearchQuery = " GaTeWaY "
	first := require(0, 1)
	if current := require(0, 1); &first[0] != &current[0] {
		t.Fatal("unchanged input rebuilt the visible indexes")
	}
	c.HomeFilter = "生产"
	require(0)
	c.ActiveFolderID = "west"
	require(1)
	c.OnlyFavorites = true
	require()
	c.Connections[1].Favorite = true
	require(1)
	c.ActiveTagFilter = "Linux"
	require(1)
	c.Connections[1].Tags[0] = "Windows"
	require()
	c.ActiveTagFilter, c.SearchQuery = "", "windows"
	require(1)
	c.Connections[1] = core.Connection{Name: "New host", FolderID: "west", Favorite: true}
	require()
	c.SearchQuery, c.ActiveFolderID = "", ""
	require(0, 1, 2) // Favorites ignore the group selector unless a folder is selected.
	if !slices.Equal(first, []int{0, 1}) {
		t.Fatal("changing filters mutated a previous result")
	}
}

func TestWorkspaceAppearanceCachesBothPalettesAndRefreshesTerminal(t *testing.T) {
	c := Controller{}
	light, dark := c.buildTerminalThemes()
	if nextLight, nextDark := c.buildTerminalThemes(); nextLight != light || nextDark != dark || light == dark {
		t.Fatal("the two appearances did not keep their terminal themes")
	}
	originalDark := *dark
	c.Prefs.ColorScheme = theme.SchemeIris
	c.Prefs.AccentColor = ui.RGB(191, 124, 45)
	for _, isDark := range []bool{true, false} {
		want := theme.WorkspacePalette(isDark, c.Prefs.ColorScheme).WithCustomAccent(c.Prefs.AccentColor)
		if got := c.workspacePalette(isDark); got != want {
			t.Fatalf("stale palette after changing scheme/accent (dark=%t)", isDark)
		}
		if term := c.terminalTheme(isDark); term.Background != want.Island || term.Cursor != want.Accent {
			t.Fatalf("stale terminal theme (dark=%t)", isDark)
		}
	}
	if *dark != originalDark {
		t.Fatal("the updated appearance mutated the theme held by an open terminal")
	}
}

func TestWorkspaceStopsRequestingFramesWhenIdle(t *testing.T) {
	c, _ := newPhase1TestController(t)
	c.RefreshingHub = true
	frames := 0
	tt := ui.NewTester(func(u *ui.Context) {
		frames++
		c.View(u)
	}, 1360, 840)
	if !tt.HasText("正在刷新…") {
		t.Fatal("the loading state did not render before the idle check")
	}
	c.RefreshingHub = false
	tt.Frame()
	tt.Advance(time.Second)
	if tt.FramePending() {
		t.Fatal("the settled workspace still requests a frame")
	}
	before := frames
	tt.Advance(2 * time.Second)
	if frames != before {
		t.Fatalf("the idle workspace drew %d additional frames", frames-before)
	}
}

func TestWorkbenchChromeCentersOnNativeCaption(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Sessions = []*SessionTab{{ID: "caption-sample", Title: "演示终端", State: SessionConnected, StopBgCh: make(chan struct{})}}
	const captionWidth = 138
	for _, tc := range []struct {
		name  string
		width int
		zoom  float32
		first string
	}{
		{"desktop", 1360, 1, "切换侧边栏"},
		{"desktop-150%", 1360, 1.5, "切换侧边栏"},
		{"compact", 390, 1, "导航"},
		{"compact-150%", 390, 1.5, "导航"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.Prefs.UIZoom, c.SettingsOpen = tc.zoom, false
			tt := ui.NewTester(c.View, tc.width, 680)
			tt.SetTitleBar(ui.TitleBar{Height: WorkspaceTitleBarHeight, Right: captionWidth, Bottom: WorkspaceTitleBarHeight})
			tt.Frame()
			tt.Advance(260 * time.Millisecond)
			tt.Frame()
			utilities := []string{"传输队列", "设置", "搜索", "登录"}
			if tc.first == "切换侧边栏" {
				utilities = []string{"传输队列", "隐私脱敏", "切换主题", "设置", "搜索", "登录"}
			}
			labels := append([]string{tc.first}, utilities...)
			if tc.first == "切换侧边栏" {
				labels = append(labels, "演示终端")
			}
			for _, label := range labels {
				r, ok := tt.Find(label)
				if !ok || math.Abs(float64(r.Y+r.H/2-WorkspaceTitleBarHeight/2)) > 1 || r.Y < 0 || r.X+r.W > float32(tc.width-captionWidth) {
					t.Fatalf("%q must be aligned and clear of the system controls: %+v", label, r)
				}
			}
			for i, label := range utilities {
				r, _ := tt.Find(label)
				if tc.first == "切换侧边栏" && math.Abs(float64(r.H-28*tc.zoom)) > 1 {
					t.Fatalf("%q should be 28 DIPs high: %+v", label, r)
				}
				if i > 0 {
					prev, _ := tt.Find(utilities[i-1])
					gap := r.X - prev.X - prev.W
					if gap < 0 || tc.first == "切换侧边栏" && math.Abs(float64(gap-6*tc.zoom)) > 1 {
						t.Fatalf("wrong order or spacing before %q: %v", label, gap)
					}
				}
			}
			settingsLinks := 0
			for _, text := range tt.Texts() {
				if text == "设置" {
					settingsLinks++
				}
			}
			if settingsLinks != 1 {
				t.Fatalf("expected one settings trigger in the title bar, found %d", settingsLinks)
			}
			if err := tt.Click("设置"); err != nil || !c.SettingsOpen {
				t.Fatalf("top bar settings trigger failed: %v", err)
			}
		})
	}
}

func TestWorkspaceProPreviewAndPermanentRecord(t *testing.T) {
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "GET" || r.URL.Path != "/api/v1/billing/plan" {
			return false
		}
		fmt.Fprint(w, `{"current_plan":"free","sales_open":false,"tiers":[{"id":"free","quotas":{"max_devices":3,"max_snapshots":10,"max_snapshot_bytes":10485760,"snapshot_retention_days":30,"audit_retention_days":7}},{"id":"pro","quotas":{"max_devices":12,"max_snapshots":60,"max_snapshot_bytes":5368709120,"snapshot_retention_days":120,"audit_retention_days":90}}]}`)
		return true
	})
	routeP3Cloud(t, srv.URL)
	c, posted := p3Controller(t)
	c.SyncSettings.LastSyncRecord = LastSyncRecord{AtMS: time.Now().UnixMilli(), Backend: "webdav",
		ServerRev: 91, Outcome: "error", PushedCount: 3, PulledCount: 4, SnapshotID: "private-snapshot-id"}
	c.OpenSyncSettingsPage()
	tt := newDualWorkspaceTester(c, 1200, 810)
	for _, label := range []string{"最近同步记录", "同步失败", "永久保留", "Free", "即将开放", "查看套餐方案"} {
		if !tt.HasText(label) {
			t.Errorf("missing disabled-backend content: %s", label)
		}
	}
	if content := strings.Join(tt.Texts(), "\n"); !strings.Contains(content, "#91") || !strings.Contains(content, "推送 3 项，拉取 4 项") {
		t.Fatal("permanent record is missing its summary or previous revision")
	}
	assertSettingsHiddenText(t, tt, "private-snapshot-id")
	clickSettingsControl(t, tt, "查看套餐方案")
	p3Apply(t, posted)
	tt.Frame()
	for _, label := range []string{"暂未开放售卖", "免费", "¥3 / 月", "¥15 / 年", "12 台设备", "120 天", "前往官网查看完整方案"} {
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), label) {
			t.Fatalf("missing plan data: %q", label)
		}
	}
	for _, size := range [][2]int{{1200, 810}, {420, 640}, {390, 520}} {
		tt.SetSize(size[0], size[1])
		tt.Frame()
		panel, ok := tt.AccessByRole(ui.RoleDialog, "MewoCloud Pro")
		if !ok || panel.Bounds.X < 0 || panel.Bounds.Y < 0 || panel.Bounds.W > float32(size[0]) || panel.Bounds.H > float32(size[1]) {
			t.Fatalf("plan comparison overflows the workspace at %v: %+v", size, panel)
		}
		for _, label := range []string{"关闭", "前往官网查看完整方案"} {
			button, ok := tt.AccessByRole(ui.RoleButton, label)
			if !ok || button.Offscreen || button.Bounds.Y+button.Bounds.H > panel.Bounds.Y+panel.Bounds.H {
				t.Fatalf("plan action %q not visible at %v: %+v", label, size, button)
			}
		}
	}
	tt.Key(0, ui.KeyEscape)
	if c.ProPlanModal.Open || !c.SettingsOpen {
		t.Fatal("Escape should dismiss only the plan preview")
	}
	tt.SetSize(1200, 810)
	c.OpenAboutSettingsPage()
	tt.Frame()
	p3Must(t, tt.Click("MewoCloud Pro"))
	if !c.ProPlanModal.Open {
		t.Fatal("About did not open the native preview")
	}
	p3Must(t, tt.Click("关闭"))
	if c.ProPlanModal.Open {
		t.Fatal("plan close did not return to About")
	}
}

func TestWorkbenchSyncEntryPoints(t *testing.T) {
	c, err := NewController(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SyncSettings = SyncSettingsState{Backend: SyncBackendMewoCloud, SignedIn: true,
		EnvelopeInitialized: true, SyncUnlocked: true, LastSyncText: "12-06 18:29"}
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if err := tt.Click("云端同步 · 已同步"); err != nil || !c.SettingsOpen || c.SettingsPage != settingsSync {
		t.Fatalf("the desktop status icon did not open sync settings: %v", err)
	}
	c.SettingsOpen = false
	c.CmdPaletteQuery = "同步"
	for _, conflicts := range []int{0, 1} {
		c.SyncSettings.ConflictCount = conflicts
		items := c.buildPaletteList()
		byTitle := make(map[string]func(), len(items))
		for _, item := range items {
			byTitle[item.title] = item.run
		}
		openConflicts := byTitle["处理同步冲突"]
		if byTitle["账号与云端同步"] == nil || byTitle["立即云端同步"] == nil || (openConflicts != nil) != (conflicts > 0) {
			t.Fatalf("unexpected palette actions with %d conflicts", conflicts)
		}
		if openConflicts != nil {
			openConflicts()
			if !c.SyncConflict.Open {
				t.Fatal("the palette action did not open conflict review")
			}
		}
	}
}

func TestHostDirectoryTracksAvailableWidth(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const name = "巡检入口"
	c.Connections = []core.Connection{
		{ID: "entry", Name: name, Username: "ops", Host: "192.0.2.12", Port: 22, GroupName: "演示分组", AuthType: core.AuthAgent},
		{ID: "ipv6", Name: "亚太生产集群 · 容灾数据同步与巡检节点", Username: "deploy", Host: "2001:db8:7::26", Port: 2222},
	}
	for _, tc := range []struct {
		name  string
		width int
		zoom  float32
		tray  bool
		cols  int
	}{
		{"wide", 1620, 1, true, 6},
		{"ultrawide", 2560, 1, true, 6},
		{"narrower-panel", 930, 1, true, 4},
		{"sidebar-hidden", 930, 1, false, 6},
		{"zoomed", 1100, 1.25, true, 4},
		{"cards", 600, 1, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.ShowWing, c.Prefs.UIZoom = tc.tray, tc.zoom
			tt := ui.NewTesterWith(c.View, tc.width, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tt.Frame()
			find := func(text string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(text)
				if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(tc.width)+1 {
					t.Fatalf("%q outside %d DIP: %+v; texts=%v", text, tc.width, r, tt.Texts())
				}
				return r
			}
			row := find("连接主机 " + name)
			find("搜索主机或输入地址")
			find("新建主机")
			_, auth := tt.Find("认证")
			_, route := tt.Find("链路")
			if auth != (tc.cols == 6) || route != (tc.cols > 0) {
				t.Fatalf("wrong columns for the content width: %v", tt.Texts())
			}
			if tc.cols == 0 {
				find("主机操作 " + name)
				return
			}
			newTab := find("新建同主机连接 " + name)
			if newTab.X < row.X+row.W || newTab.Y < row.Y || newTab.Y+newTab.H > row.Y+row.H {
				t.Fatalf("the new connection action must have a separate target: row=%+v action=%+v", row, newTab)
			}
			for _, pair := range [][2]string{{"名称", name}, {"地址", "ops@192.0.2.12"}, {"链路", "本机"}} {
				if head, data := find(pair[0]), find(pair[1]); math.Abs(float64(head.X-data.X)) > 1 {
					t.Fatalf("header %q and cell %q are misaligned: %v != %v", pair[0], pair[1], head.X, data.X)
				}
			}
			if tc.name == "wide" {
				if gap := float32(tc.width) - newTab.X - newTab.W; gap > 58 {
					t.Fatalf("wide host list leaves a large blank right strip: %g DIP", gap)
				}
				address, link := find("地址"), find("链路")
				if link.W >= address.W {
					t.Fatal("link column still takes more room than the address")
				}
			}
			if tc.name == "ultrawide" {
				end := newTab.X + newTab.W
				left, right := row.X-workspaceTrayWidth, float32(tc.width)-end
				if end-row.X > 1440 || math.Abs(float64(left-right)) > 12 {
					t.Fatalf("ultrawide table should stay centered and bounded: row=%+v action=%+v, gaps=%g/%g", row, newTab, left, right)
				}
			}
		})
	}
}

func TestHostDirectoryShowsFilteredAndConnectedCounts(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	host := core.Connection{ID: "field", Name: "巡检入口", Host: "192.0.2.12", Port: 22}
	c.Connections = []core.Connection{host, {ID: "backup", Name: "备用入口", Host: "192.0.2.20", Port: 22}}
	for _, state := range []SessionState{SessionConnected, SessionConnected, SessionConnecting} {
		c.Sessions = append(c.Sessions, &SessionTab{ConnCfg: host, ID: fmt.Sprintf("sample-%d", len(c.Sessions)), State: state, StopBgCh: make(chan struct{})})
	}
	tt := ui.NewTester(c.View, 1400, 760)
	tt.Frame()
	vaultState := "已解锁"
	if c.Vault.IsLocked() {
		vaultState = "已锁定"
	}
	if !tt.HasText("2 台") || !tt.HasText("已连接 · 2") || !tt.HasText(vaultState) {
		t.Fatalf("missing host or status counts: %v", tt.Texts())
	}
	c.SearchQuery = "巡检"
	tt.Frame()
	if !tt.HasText("1 / 2 台") || tt.HasText("备用入口") {
		t.Fatalf("directory count did not follow search: %v", tt.Texts())
	}
	if err := tt.Click("查看密钥与凭据"); err != nil || c.HubSection != 1 {
		t.Fatalf("status tile did not open the key workspace: %v", err)
	}
}

func TestHubAssetPagesShareTheHostPageEdge(t *testing.T) {
	c, _ := newPhase1TestController(t)
	c.SSHKeys = []core.SSHKeyRecord{{
		ID: "sample", Name: "部署密钥", Algorithm: "Ed25519", Bits: 256, PublicKey: "ssh-ed25519 AAAA is'public",
	}}
	for _, width := range []int{420, 1620, 2560} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			c.HubSection, c.SelectedKey = 0, -1
			tt := newDualWorkspaceTester(c, width, 820)
			inPage := func(r ui.Rect) bool { return r.Y >= WorkspaceTitleBarHeight }
			edge := func(label string) float32 {
				r := dualControlAt(t, tt, label, inPage)
				return r.X + r.W
			}
			want := edge("新建主机")
			c.SwitchHubSection(1)
			tt.Frame()
			if r := edge("生成密钥"); math.Abs(float64(r-want)) > 1 {
				t.Fatalf("key actions must share the hosts' right edge: got %g, want %g", r, want)
			}
			if row, ok := tt.Access("部署密钥"); !ok || row.Selected || c.SelectedKey != -1 {
				t.Fatal("opening the vault selected its first key")
			}
			clickTaskDialogControl(t, tt, "部署密钥")
			clickTaskDialogControl(t, tt, "复制部署命令")
			if cmd := tt.Clipboard(); !strings.Contains(cmd, `'ssh-ed25519 AAAA is'\''public'`) || !strings.Contains(cmd, ">> ~/.ssh/authorized_keys") {
				t.Fatalf("deployment command is missing a quoted public key or authorized_keys destination: %q", cmd)
			}
			c.Toasts = nil
			c.SwitchHubSection(2)
			tt.Frame()
			if r := edge("新建规则"); math.Abs(float64(r-want)) > 1 {
				t.Fatalf("tunnel actions must share the hosts' right edge: got %g, want %g", r, want)
			}
		})
	}
}

func TestAcceptanceFontMotionSidebarCleanupAndKeyDragImport(t *testing.T) {
	// 1. Verify global HarmonyOS Sans font stack configuration
	if !strings.HasPrefix(theme.UIFont, "HarmonyOS Sans") {
		t.Fatalf("UIFont must lead with HarmonyOS Sans, got %q", theme.UIFont)
	}
	if !strings.HasPrefix(theme.MonoFont, "HarmonyOS Sans") {
		t.Fatalf("MonoFont must lead with HarmonyOS Sans, got %q", theme.MonoFont)
	}

	ctx := context.Background()
	dataDir := t.TempDir()

	ctrl, err := NewController(ctx, dataDir)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}
	defer ctrl.Close()
	if ctrl.Prefs.Font != theme.FontHarmony || ctrl.uiFontFamily() != theme.UIFont {
		t.Fatalf("fresh profile changed the default interface font: %q", ctrl.uiFontFamily())
	}

	fld, _ := ctrl.Store.SaveFolder(ctx, core.Folder{Name: "香港集群"})
	_, _ = ctrl.Store.SaveConnection(ctx, core.Connection{
		FolderID:  fld.ID,
		GroupName: "生产核心",
		Name:      "hk-edge-gw",
		Host:      "103.42.18.84",
		Port:      2222,
		Username:  "secops",
		AuthType:  core.AuthAgent,
		Tags:      []string{"edge", "prod"},
		Favorite:  true,
	})
	if _, err := ctrl.Store.SaveConnection(ctx, core.Connection{
		Name: "imported.example.test", Host: "imported.example.test", Port: 22, Username: "deploy", AuthType: core.AuthAgent,
	}); err != nil {
		t.Fatal(err)
	}
	_ = ctrl.Store.UpsertKnownHost(ctx, core.KnownHostRecord{
		HostPort:          "103.42.18.84:2222",
		KeyType:           "ssh-ed25519",
		FingerprintSHA256: "SHA256:testfingerprint123456",
		PublicKeyBase64:   "AAAA",
	})
	_, _ = ctrl.Store.SaveProxy(ctx, core.ProxyConfig{
		Name:     "HK-SOCKS5",
		Protocol: "socks5",
		Host:     "103.42.18.84",
		Port:     1080,
	})
	_, _ = ctrl.Store.SavePortForward(ctx, core.PortForwardRule{
		Name:       "PG-Primary",
		Kind:       "L",
		BindAddr:   "0.0.0.0",
		BindPort:   15432,
		TargetHost: "103.42.18.84",
		TargetPort: 5432,
	})
	ctrl.ReloadAllFromDB(ctx)

	tester := ui.NewTester(ctrl.View, 1360, 840)

	// 2. Traverse routes with animated transitions & theme crossfades (zero duplicate Key panics)
	for sec := 0; sec < 3; sec++ {
		ctrl.SwitchHubSection(sec)
		tester.Frame()
		tester.Advance(100 * time.Millisecond)
		tester.Frame()
	}
	// Smooth Light/Dark theme switch transition check
	ctrl.SetDarkMode(false, false)
	tester.Frame()
	tester.Advance(150 * time.Millisecond)
	tester.Frame()
	ctrl.SetDarkMode(false, true)
	tester.Frame()

	// Verify Hub Sidebar Status Card is pinned to the bottom-left (Y > 640 in 840px window)
	ctrl.SwitchHubSection(0)
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	statusRect, okStatus := tester.Find("保险箱")
	if !okStatus || statusRect.Y < 640 || statusRect.X > 220 {
		t.Fatalf("expected Hub status card pinned at bottom-left, got found=%v rect=%+v", okStatus, statusRect)
	}

	// 3. Verify Drag-and-Drop SSH Key Import: hover highlight, leave restore, invalid rejection & valid import
	ctrl.SwitchHubSection(1)
	ctrl.KeysSubTab = 0
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()

	// Locate drop zone via its text
	dzRect, found := tester.Find("拖拽私钥文件至此导入 (OpenSSH / PEM / .ppk)")
	if !found {
		t.Fatalf("expected key drop zone in Key Vault view, rendered texts: %v", tester.Texts())
	}
	cx, cy := dzRect.X+dzRect.W/2, dzRect.Y+dzRect.H/2

	// Drag enter highlights drop zone
	tester.DragFiles(cx, cy)
	tester.Frame()
	if !tester.HasText("松开鼠标立即导入私钥文件") {
		t.Fatalf("expected drag-enter highlight prompt on key drop zone")
	}
	// Drag leave restores resting state
	tester.DragFilesOut()
	tester.Frame()
	if tester.HasText("松开鼠标立即导入私钥文件") {
		t.Fatalf("expected drag-leave to restore resting key drop zone")
	}

	// Drop unsupported file -> must reject with explicit error status
	badFile := filepath.Join(dataDir, "not_a_key.txt")
	_ = os.WriteFile(badFile, []byte("hello world not a private key"), 0o600)
	tester.DropFiles(cx, cy, badFile)
	tester.Frame()
	deadline := time.Now().Add(2 * time.Second)
	for ctrl.ImportingKeyBusy && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	tester.Frame()
	if !ctrl.KeyDropIsError || !strings.Contains(ctrl.KeyDropStatus, "不支持的文件格式") {
		t.Fatalf("expected unsupported format error on bad file drop, got err=%v status=%q", ctrl.KeyDropIsError, ctrl.KeyDropStatus)
	}

	// Drop valid generated Ed25519 private key -> must import & refresh SSHKeys list!
	gen, err := mewossh.GenerateKeyPair("ed25519", "dragged-key", "")
	if err != nil {
		t.Fatal(err)
	}
	goodKeyPath := filepath.Join(dataDir, "prod_ed25519")
	_ = os.WriteFile(goodKeyPath, gen.PrivatePEM, 0o600)
	tester.DropFiles(cx, cy, goodKeyPath)
	tester.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for ctrl.ImportingKeyBusy && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	tester.Frame()
	if ctrl.KeyDropIsError || len(ctrl.SSHKeys) != 1 || ctrl.SSHKeys[0].Name != "prod_ed25519" {
		t.Fatalf("expected valid key drop to import prod_ed25519, got keys=%+v status=%q", ctrl.SSHKeys, ctrl.KeyDropStatus)
	}

	// 4. Privacy Mask zero-IP-leak check across views
	ctrl.SetPrivacyMask(true)
	for _, sec := range []int{0, 1, 2} {
		ctrl.SwitchHubSection(sec)
		if sec == 1 {
			ctrl.KeysSubTab = 1
		}
		for sub := 0; sub <= 1; sub++ {
			if sec == 2 {
				ctrl.TunnelsSub = sub
			}
			tester.Frame()
			tester.Advance(220 * time.Millisecond)
			tester.Frame()
			for _, txt := range tester.Texts() {
				if strings.Contains(txt, "103.42.18.84") || strings.Contains(txt, "imported.example.test") {
					t.Fatalf("PRIVACY LEAK in HubSection=%d sub=%d: %q", sec, sub, txt)
				}
			}
		}
	}

	// 5. Keep the session sidebar free of unused entries. The snippet launcher
	// belongs to the terminal command capsule, outside the editor stage below.
	var localSample monitor.SampleState
	liveSnap := monitor.CollectLocal(&localSample)
	if liveSnap.CPUCores <= 0 || liveSnap.MemTotalBytes == 0 {
		t.Fatalf("expected CollectLocal to return real host CPU/RAM metrics, got %+v", liveSnap)
	}
	liveSnap.Hostname = "103.42.18.84" // Verify PrivacyMask also redacts hostname in Server Info!

	orig := editor.NewBuffer("server_name example.com;\n")
	curr := editor.NewBuffer("server_name example.com;\n")
	edSt := &editor.State{Buffer: curr, DiffBase: orig}
	edSt.Insert("# modified unsaved line\n")
	ctrl.Sessions = append(ctrl.Sessions, &SessionTab{
		ID:       "sess_guard_test",
		Title:    "hk-edge-gw",
		State:    SessionConnected,
		ConnCfg:  core.Connection{Name: "hk-edge-gw", Host: "103.42.18.84", Port: 2222, Username: "secops"},
		Metrics:  liveSnap,
		StopBgCh: make(chan struct{}),
		Editor: &EditorSession{
			FilePath:    "/etc/nginx/nginx.conf",
			DisplayName: "nginx.conf",
			IsRemote:    true,
			OrigBuf:     orig,
			EditBuf:     curr,
			EdState:     edSt,
			DiffState:   &editor.DiffState{Old: orig, New: curr},
		},
	})
	ctrl.SwitchActiveTab(1)
	ctrl.StageMode = 2
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()

	for _, txt := range tester.Texts() {
		if txt == "体征" || txt == "片段" || txt == "进程" || strings.Contains(txt, "主机体征") || strings.Contains(txt, "进程诊断") {
			t.Fatalf("expected unused sidebar entries (体征/片段/进程) to be completely removed, found %q", txt)
		}
	}

	// Verify Session bottom-left Performance Switcher + Server Info at very bottom
	perfRect, okPerf := tester.Find("性能占用")
	srvRect, okSrv := tester.Find("服务器信息")
	if !okPerf || !okSrv {
		t.Fatalf("expected bottom-left 性能占用 and 服务器信息 cards in Session sidebar, perf=%v srv=%v", okPerf, okSrv)
	}
	if perfRect.Y < 560 || srvRect.Y <= perfRect.Y {
		t.Fatalf("expected 性能占用 at bottom-left and 服务器信息 below it at very bottom, got perf=%+v srv=%+v", perfRect, srvRect)
	}
	// Switch across 核心 -> 存储 -> 网络 tabs
	for tabIdx := 0; tabIdx <= 2; tabIdx++ {
		ctrl.SwitchPerfPanelTab(tabIdx)
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
		tester.Frame()
	}

	// Click 服务器信息 at the bottom to open Server Info Modal & verify PrivacyMask redaction
	tester.Click("服务器信息")
	tester.Frame()
	tester.Advance(200 * time.Millisecond)
	tester.Frame()
	if !ctrl.ServerInfoModalOpen || !tester.HasText("系统与硬件") {
		t.Fatalf("expected clicking 服务器信息 to open Server Info detail modal")
	}
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "103.42.18.84") {
			t.Fatalf("PRIVACY LEAK inside Server Info modal: %q", txt)
		}
	}
	ctrl.ServerInfoModalOpen = false
	tester.Frame()

	// 6. Command Palette modal scale+fade & Close Guard check
	tester.Key(ui.Ctrl, ui.KeyK)
	tester.Frame()
	if !ctrl.CmdPaletteOpen {
		t.Fatalf("expected Ctrl+K to open Command Palette")
	}
	tester.Type("指令")
	tester.Frame()
	for _, action := range []string{"打开命令片段库", "多客户端主机导入", "切换专注模式"} {
		if !tester.HasText(action) {
			t.Fatalf("command palette is missing %q", action)
		}
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if ctrl.CmdPaletteOpen {
		t.Fatalf("expected Escape to dismiss Command Palette")
	}

	ctrl.RequestCloseTab(1)
	tester.Frame()
	if ctrl.PendingCloseGuard == nil {
		t.Fatalf("expected PendingCloseGuard modal when closing tab with modified editor buffer")
	}
}

func TestCommandPaletteOpensMCPDestinations(t *testing.T) {
	c, _ := newPhase1TestController(t)
	tt := newDualWorkspaceTester(c, 1360, 840)
	for _, tc := range []struct {
		title string
		tab   int
	}{
		{"打开 MCP 与审计", mcpPermTab},
		{"一键导入 MCP 到 Agent", mcpClientTab},
	} {
		tt.Key(ui.Ctrl, ui.KeyK)
		tt.Type("mcp")
		clickTaskDialogControl(t, tt, tc.title)
		if c.CmdPaletteOpen || !c.SettingsOpen || c.SettingsPage != settingsMCP || c.MCPSettings.Subtab != tc.tab {
			t.Fatalf("%q did not open the intended MCP settings tab", tc.title)
		}
		clickTaskDialogControl(t, tt, "关闭设置")
	}
}

func TestCommandCapsuleFavorites(t *testing.T) {
	c, queue := newPhase1TestController(t)
	term, peer := phase1PipeTerminal(t)
	c.Sessions = []*SessionTab{{ID: "favorite-session", IsLocal: true, State: SessionConnected, Term: term}}
	c.ActiveTabIdx, c.StageMode = 1, 0
	tt := newDualWorkspaceTester(c, 1360, 840)
	if b, ok := tt.Access("收藏当前命令"); !ok || !b.Disabled {
		t.Fatal("an empty command should not be bookmarkable")
	}

	const command = "printf 'favorite'"
	c.CommandInput = command
	tt.Frame()
	clickTaskDialogControl(t, tt, "收藏当前命令")
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	tt.Frame()
	star, _ := tt.Access("收藏当前命令")
	if c.CommandInput != command || len(c.FavoriteSnippets()) != 1 || !star.Checked {
		t.Fatalf("bookmark did not preserve and mark the command: %+v", star)
	}
	if !tt.HasText(command) {
		t.Fatal("favorited command is missing from the quick chips")
	}
	c.CommandInput = ""
	tt.Frame()
	clickTaskDialogControl(t, tt, "收藏命令")
	clickTaskDialogControl(t, tt, "填入命令栏 "+command)
	if c.CommandInput != command || c.favoritesOpen || len(c.CommandHistory) != 0 {
		t.Fatal("fill should only place the command in the capsule")
	}
	clickTaskDialogControl(t, tt, "收藏命令")
	clickTaskDialogControl(t, tt, "运行 "+command)
	assertPhase1TerminalWrite(t, peer, command+"\r")

	review, err := c.Store.SaveSnippet(t.Context(), core.Snippet{
		Title: "带参数的巡检", Template: "printf '{{service=sshd}}'", Favorite: true, AutoEnter: true, RequireConfirm: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.ReloadAllFromDB(t.Context())
	tt.Frame()
	clickTaskDialogControl(t, tt, "收藏命令")
	clickTaskDialogControl(t, tt, "运行 "+review.Title)
	if !c.SnippetDrawer.RunModalOpen || !c.SnippetDrawer.NeedsDangerConfirmation() || c.SnippetDrawer.ParamValues["service"] != "sshd" {
		t.Fatal("favorite run bypassed the interaction required by its saved snippet")
	}
	c.SnippetDrawer.dismiss()
	tt.Frame()
	clickTaskDialogControl(t, tt, "收藏命令")
	clickTaskDialogControl(t, tt, "取消收藏 "+command)
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	tt.Frame()
	if got := c.FavoriteSnippets(); len(got) != 1 || got[0].ID != review.ID {
		t.Fatalf("unstar changed the wrong command: %+v", got)
	}
	clickTaskDialogControl(t, tt, "管理全部片段…")
	if !c.SnippetDrawer.Open || c.favoritesOpen || c.SnippetDrawer.OnlyFavorites {
		t.Fatal("manage should open the complete library and close the popover")
	}
}

func TestNotificationsStayAboveSessionControls(t *testing.T) {
	c, _ := newPhase1TestController(t)
	c.Toasts = []ToastNotice{{ID: "offset", Kind: ToastInfo, Text: "已收到"}}
	c.Sessions = []*SessionTab{{ID: "toast-session", IsLocal: true, State: SessionConnected}}
	c.StageMode = 0
	tt := newDualWorkspaceTester(c, 1360, 840)
	toast := func() ui.Rect {
		t.Helper()
		r, ok := tt.Find("关闭通知")
		if !ok || r.X+r.W > 1340 {
			t.Fatalf("toast is not aligned to the right: %+v", r)
		}
		return r
	}
	hubToast := toast()
	c.SwitchActiveTab(1)
	tt.Frame()
	if r := toast(); hubToast.Y-r.Y != 52 {
		t.Fatalf("a regular session should lift notices by 52 DIPs: hub=%+v session=%+v", hubToast, r)
	}
	input, ok := tt.Find("命令")
	if r := toast(); !ok || r.Y+r.H > input.Y {
		t.Fatalf("toast overlaps the session command input: toast=%+v input=%+v", r, input)
	}
}

func TestModalBackdropStopsListDrag(t *testing.T) {
	c := &Controller{SettingsOpen: true}
	var offset ui.Point
	refreshes := 0
	tt := ui.NewTesterWith(func(u *ui.Context) {
		p := theme.DarkPalette()
		renderPullRefreshBar(u, p, "drag-test", false, c.hasBlockingOverlay(nil), &offset, func() { refreshes++ })
		renderModalShell(u, p, &c.SettingsOpen, 280, func() {
			ui.Box(u).FillWidth().Height(120)
		}, "测试弹窗")
	}, 500, 500, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	drag := func() {
		tt.Press(250, 3)
		tt.Move(250, 65)
		tt.Release(250, 65)
		tt.Frame()
	}
	drag()
	if offset != (ui.Point{}) || refreshes != 0 {
		t.Fatalf("background drag reached the list: offset=%+v refreshes=%d", offset, refreshes)
	}
	c.SettingsOpen = false
	tt.Frame()
	drag()
	if refreshes != 1 {
		t.Fatalf("pull to refresh did not resume after dismissal: %d", refreshes)
	}
}

func TestTopbarReservesDragSpaceWhenTabsOverflow(t *testing.T) {
	c, _ := newPhase1TestController(t)
	tt := newDualWorkspaceTester(c, 1220, 720)
	titlebar := func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }
	plus := dualControlAt(t, tt, "新建主机", titlebar)
	transfers := dualControlAt(t, tt, "传输队列", titlebar)
	if gap := transfers.X - plus.X - plus.W; gap < 120 {
		t.Fatalf("the short tab strip left only %g DIPs of drag space", gap)
	}
	const last = 24
	for i := 1; i <= last; i++ {
		c.Sessions = append(c.Sessions, &SessionTab{
			ID: fmt.Sprintf("drag-test-%d", i), Title: fmt.Sprintf("测试长会话标签 %d", i), State: SessionConnected,
		})
	}
	tt.Frame()
	tt.Scroll(400, WorkspaceTitleBarHeight/2, 5000, 0)
	tt.Frame()
	plus = dualControlAt(t, tt, "新建主机", titlebar)
	got := dualControlAt(t, tt, "传输队列", titlebar)
	if gap := got.X - plus.X - plus.W; math.Abs(float64(got.X-transfers.X)) > 0.1 || gap < 27 {
		t.Fatalf("overflow moved the utilities or consumed drag space: gap=%g, utilities=%+v (was %+v)", gap, got, transfers)
	}
}

func TestSettingsDismissStopsRedrawingAndReopens(t *testing.T) {
	c, _ := newPhase1TestController(t)
	// Isolate the dialog from unrelated terminal and telemetry redraws.
	tt := ui.NewTesterWith(func(u *ui.Context) {
		c.renderAllModals(u, theme.DarkPalette())
	}, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: false}})
	tt.Frame()
	c.OpenSettingsFromTopBar()
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if !tt.HasText("主题与色彩") {
		t.Fatal("settings did not open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	if c.SettingsOpen || tt.FramePending() {
		t.Fatal("settings kept scheduling frames after the backdrop faded")
	}
	c.OpenSettings()
	tt.Frame()
	tt.Advance(35 * time.Millisecond)
	dialog, ok := tt.AccessByRole(ui.RoleDialog, "设置")
	if !ok || dialog.Bounds.W >= 980 || dialog.Bounds.Y+dialog.Bounds.H/2 <= 400 {
		t.Fatalf("reopen should start a fresh upward entrance: %+v", dialog.Bounds)
	}
	tt.Advance(400 * time.Millisecond)
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
	if c.SettingsPage != settingsTerminal || !tt.HasText("实时终端预览") {
		t.Fatal("reopened panel did not show the selected page")
	}
}

func TestSettingsBackdropPreviewSwitchesModeWithoutScrim(t *testing.T) {
	c, _ := newPhase1TestController(t)
	tt := newDualWorkspaceTester(c, 1220, 740)
	corner := func() uint8 { return tt.Image().RGBAAt(2, 12).R }
	untinted := corner()
	c.OpenSettings()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	wantScrim := ui.RGBA(8, 10, 14, 0.40).Over(c.workspacePalette(true).Chassis).R
	for _, page := range []int{settingsAppearance, settingsTerminal, settingsGeneral, settingsDataSync, settingsMCP, settingsAbout} {
		c.selectSettingsPage(page)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if got := corner(); absPixelDelta(got, wantScrim) > 1 || !c.hasBlockingOverlay(nil) {
			t.Fatalf("settings page %d scrim = %d, want %d, with input still blocked", page, got, wantScrim)
		}
	}
	c.selectSettingsPage(settingsAppearance)
	c.SettingsQuery = "壁纸"
	tt.Frame()
	if got := corner(); absPixelDelta(got, wantScrim) > 1 || !c.hasBlockingOverlay(nil) {
		t.Fatalf("appearance settings scrim = %d, want %d, with input still blocked", got, wantScrim)
	}
	tt.Scroll(610, 495, 0, 100)
	tt.Frame()
	if err := tt.Click("透视预览"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !c.backdropPreviewActive() || c.hasBlockingOverlay(nil) || !c.hasBlockingOverlay(&SessionTab{}) ||
		tt.HasText("窗口材质与背景") || corner() != untinted {
		t.Fatal("preview did not replace the dialog with a nonmodal, scrim-free view")
	}
	c.CmdPaletteOpen = true
	if !c.hasBlockingOverlay(nil) {
		t.Fatal("preview bypassed a different blocking overlay")
	}
	c.CmdPaletteOpen = false
	if err := tt.Click("预览材质"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("壁纸"); err != nil {
		t.Fatal(err)
	}
	if cfg := c.backdropConfig(); cfg.Mode != theme.BackdropWallpaper || cfg.WallpaperPath != theme.DefaultWallpaperPresetID {
		t.Fatalf("preview did not apply the selected mode: %+v", cfg)
	}
	if err := tt.Click("返回设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !c.SettingsOpen || c.BackdropPreview || c.SettingsPage != settingsAppearance || !c.hasBlockingOverlay(nil) || !tt.HasText("窗口材质与背景") {
		t.Fatal("returning from preview did not restore the appearance dialog")
	}
	c.BackdropPreview = true
	c.selectSettingsPage(settingsGeneral)
	if c.BackdropPreview {
		t.Fatal("preview survived leaving the appearance page")
	}
	c.SettingsPage, c.BackdropPreview, c.SettingsOpen = settingsAppearance, true, false
	tt.Frame()
	if c.BackdropPreview || tt.HasText("返回设置") {
		t.Fatal("preview survived closing Settings")
	}
}

func TestWorkspaceThemeWipeTracksTheEffectiveTheme(t *testing.T) {
	c, _ := newPhase1TestController(t)
	tt := ui.NewTester(c.View, 960, 680)
	c.SetDarkMode(false, false)
	tt.Frame()
	if !c.ThemeWipe.Active || c.ThemeWipe.toDark ||
		c.ThemeWipe.fromChassis != c.workspacePalette(true).Chassis {
		t.Fatal("a manual theme switch did not start the wipe from the outgoing palette")
	}
	tt.Advance(theme.DurThemeWipe + 35*time.Millisecond)
	if c.ThemeWipe.Active {
		t.Fatal("the workbench did not finish the theme wipe")
	}
	c.SetDarkMode(true, false)
	c.SetSystemAppearance(true, false)
	if !c.ThemeWipe.Active || !c.ThemeWipe.toDark {
		t.Fatal("a system theme change did not start the same wipe")
	}
	c.SetSystemAppearance(false, true)
	if c.ThemeWipe.Active || c.isDark() {
		t.Fatal("reduced transparency should apply the new theme directly")
	}
}

func TestDetachedChromePinAndDock(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, _, _ := dualTestTabs()
	c.Sessions, c.ActiveTabIdx, c.StageMode = []*SessionTab{left}, 1, 0
	tt := ui.NewTesterWith(func(u *ui.Context) { c.renderDetachedWindowView(u, left) }, 1120, 720,
		ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetTitleBar(ui.TitleBar{Height: WorkspaceTitleBarHeight, Right: 138, Bottom: WorkspaceTitleBarHeight})
	tt.Frame()
	pin := dualControlAt(t, tt, "窗口置顶", func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight })
	clickDualRect(tt, pin)
	if !left.DetachedPinned || !tt.HasText("已置顶") || !tt.HasText("已开启独立窗口置顶") {
		t.Fatal("detached title bar did not display the pin state")
	}
	clickDualRect(tt, dualControlAt(t, tt, "取消置顶", func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }))
	if left.DetachedPinned || !tt.HasText("已取消独立窗口置顶") {
		t.Fatal("the pin button did not clear the detached topmost state")
	}
	clickDualRect(tt, pin)
	dock := dualControlAt(t, tt, "合并回主窗口", func(r ui.Rect) bool { return r.X+r.W < 1120-138 })
	left.closeGuard = &PendingCloseGuardDialog{Title: "确认关闭", ConfirmLabel: "关闭"}
	tt.Frame()
	clickDualRect(tt, dock)
	if !left.DetachedPinned {
		t.Fatal("the backdrop permitted the dock action behind the close guard")
	}
	left.closeGuard = nil
	tt.Frame()
	clickDualRect(tt, dock)
	if left.DetachedPinned || c.ActiveSession() != left {
		t.Fatal("docking should clear the pin and select the same session in the main window")
	}
}

func TestRemoteSearchPrivacyAndCancel(t *testing.T) {
	for _, width := range []int{312, 390, 1200} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			c := &Controller{PrivacyMask: true}
			tab := &SessionTab{ID: "remote-search", RemoteCWD: "/home/operator", SFTPSvc: &mewosftp.Service{},
				ConnCfg: core.Connection{Username: "operator", Host: "private.example"}}
			tt := ui.NewTesterWith(func(u *ui.Context) {
				palette := theme.Apply(u, true)
				c.renderSFTPToolbar(u, palette, tab, false)
				if c.remoteSearch != nil && c.remoteSearch.open {
					c.renderRemoteSearch(u, palette)
				}
			}, width, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tt.Frame()
			if err := tt.Click("搜索远端文件"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			st := c.remoteSearch
			if st == nil || !st.open {
				t.Fatal("toolbar did not open search")
			}
			st.result.Matches = []filesearch.Match{
				{Path: "/home/operator/private.example/192.0.2.44/config.ini", Line: 13, Snippet: "never-show-this"},
			}
			tt.Frame()
			for _, secret := range []string{"operator", "private.example", "192.0.2.44", "never-show-this"} {
				if tt.HasText(secret) {
					t.Errorf("privacy leak: %v", tt.Texts())
				}
			}
			if !tt.HasText("config.ini:13") {
				t.Fatalf("lost file identity: %v", tt.Texts())
			}
			for _, name := range []string{"本层", "8 层", "区分大小写", "搜索", "关闭搜索"} {
				item, ok := tt.AccessByRole(ui.RoleButton, name)
				if !ok || item.Offscreen || item.Bounds.X < 0 || item.Bounds.X+item.Bounds.W > float32(width) {
					t.Errorf("unreachable %q at width %d: %+v", name, width, item.Bounds)
				}
			}
			if err := tt.Click("区分大小写"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if len(st.result.Matches) != 0 || !st.options.CaseSensitive {
				t.Fatal("options retained stale hits")
			}
			st.job, st.cancel = context.WithCancel(t.Context())
			job := st.job
			tt.Frame()
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if st.open || st.job != nil || job.Err() != context.Canceled {
				t.Fatal("closing search left its worker active")
			}
		})
	}
}

func TestSearchHitUsesFocusedSplitAndPreservesEdits(t *testing.T) {
	buf := editor.NewBuffer("one\ntwo\nthree\n")
	target := &SessionTab{ID: "right", Editor: &EditorSession{FilePath: "/app", IsRemote: true, EditBuf: buf, EdState: &editor.State{Buffer: buf}, ShowDiff: true}}
	c := &Controller{Sessions: []*SessionTab{{ID: "left"}, target}, ActiveTabIdx: 1}
	c.OpenSessionInRightSplit(target)
	st := &remoteSearchState{open: true, tab: target}
	target.Editor.EdState.GoTo(editor.Pos{Line: 2})
	c.openSearchHit(st, filesearch.Match{Path: "/app", Line: 1})
	if c.SplitSessionMode || c.ActiveSession() != target || c.StageMode != 2 || target.Editor.EdState.CursorPos().Line != 0 || target.Editor.ShowDiff {
		t.Fatal("the right-hand hit should open in the focused editor on line one")
	}
	target.Editor.EdState.Insert("#")
	c.openSearchHit(st, filesearch.Match{Path: "/other", Line: 3})
	if target.Editor.FilePath != "/app" || !target.Editor.EditBuf.Modified() || target.EditorLoading {
		t.Fatal("dirty editor was replaced")
	}
}

func TestDesktopLanguageRoundTrip(t *testing.T) {
	defer desktopEnglish.Store(false)
	c, _ := p3Controller(t)
	open := func(c *Controller) *ui.Tester {
		c.openSettingsPage(settingsGeneral)
		tt := ui.NewTesterWith(c.View, 1240, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		tt.Frame()
		return tt
	}
	tt := open(c)
	clickSettingsControl(t, tt, "English")
	tt.Frame()
	if c.DesktopLanguage() != "en" || !tt.HasText("Language") {
		t.Fatalf("language change: %v", tt.Texts())
	}
	for i, label := range []string{"Appearance", "Terminal", "General", "Data & sync", "MCP & audit", "About"} {
		clickSettingsControl(t, tt, label)
		tt.Frame()
		if c.SettingsPage != i {
			t.Fatalf("did not open %s: %d", label, c.SettingsPage)
		}
		for _, text := range tt.Texts() {
			if text != "简体中文" && strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				t.Errorf("%s: untranslated text %q", label, text)
			}
		}
	}
	tt.Key(ui.Ctrl, ui.KeyK)
	tt.Frame()
	tt.Type("reconnect")
	tt.Frame()
	if !tt.HasText("Reconnect automatically") {
		t.Fatalf("search in English: %v", tt.Texts())
	}
	clickSettingsControl(t, tt, "Reconnect automatically")
	tt.Frame()
	if c.Prefs.AutoReconnect {
		t.Fatal("reconnect preference did not switch off")
	}
	if nativeIPDisplay("广播 IP（AS 归属 US / 定位 JP）", true) != "Announced IP" {
		t.Fatal("masking in English exposed IP details")
	}
	tab := &SessionTab{}
	tab.Metrics.Route.ConnectionPath = "经跳板机：host（代理：other）"
	if path := c.serverRoutePath(tab); path != "Jump: ••• (via proxy)" {
		t.Fatalf("masked route: %q", path)
	}
	c.Close()
	again := newBackdropTestController(t, c.DataDir)
	tt = open(again)
	if !tt.HasText("Language") || again.DesktopLanguage() != "en" || again.Prefs.AutoReconnect {
		t.Fatal("lost language setting")
	}
	clickSettingsControl(t, tt, "简体中文")
	tt.Frame()
	if !tt.HasText("界面语言") || again.DesktopLanguage() != "zh-Hans" {
		t.Fatal("could not return to Chinese")
	}
}

func TestServerTablesSortAndFill(t *testing.T) {
	tab := richTelemetrySession()
	d := tab.Metrics.Detail
	d.TopCPU = []core.ProcessMetric{
		{PID: 1101, User: "root", CPUPct: 9.1, MemPct: 28, Command: "Zulu"},
		{PID: 201, User: "alice", CPUPct: 100, MemPct: 2.5, Command: "alpha"},
		{PID: 3500, User: "ben", CPUPct: 12.5, MemPct: 15, Command: "baker"},
	}
	d.TopMemory = slices.Clone(d.TopCPU)
	d.BlockDevices = []core.BlockDeviceInfo{
		{Name: "nvme1n1", Size: "128G", Type: "disk", Model: "Flash", Mount: "/var"},
		{Name: "sda", Size: "1.5T", Type: "part", Model: "Archive", Mount: "/data"},
		{Name: "sdb", Size: "950M", Type: "rom", Model: "Unknown"},
	}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true, ServerInfoPanel: serverProcessesTab}
	tt := newTaskDialogTester(1140, 830, c.renderServerInfoModal)
	tt.Frame()
	check := func(first, second string) {
		t.Helper()
		a, okA := tt.Find(first)
		b, okB := tt.Find(second)
		if !okA || !okB || a.Y >= b.Y {
			t.Fatalf("expected %s above %s: %+v %+v", first, second, a, b)
		}
	}
	check("alpha", "Zulu")
	clickTaskDialogControl(t, tt, "按 CPU")
	check("Zulu", "alpha")
	clickTaskDialogControl(t, tt, "按内存")
	check("Zulu", "alpha")
	clickTaskDialogControl(t, tt, "按内存")
	check("alpha", "Zulu")
	clickTaskDialogControl(t, tt, "PID")
	check("201", "1101")
	clickTaskDialogControl(t, tt, "PID")
	check("3500", "201")
	clickTaskDialogControl(t, tt, "进程名")
	check("alpha", "Zulu")
	clickTaskDialogControl(t, tt, "进程名")
	check("Zulu", "alpha")
	leftAligned := func(title, value string) {
		t.Helper()
		header, ok := tt.Find(title)
		cell, found := tt.Find(value)
		if !ok || !found || header.W == 0 || cell.W == 0 || math.Abs(float64(header.X-cell.X)) > 0.6 {
			t.Fatalf("%s and %s should share the left edge: %+v / %+v", title, value, header, cell)
		}
	}
	for _, pair := range [][2]string{{"PID", "1101"}, {"用户", "alice"}, {"CPU %", "9.1%"}, {"内存 %", "28.0%"}, {"进程名", "alpha"}} {
		leftAligned(pair[0], pair[1])
	}
	if opHead, ok := tt.Find("操作"); !ok {
		t.Fatal("action column header not found")
	} else if endTxt, ok := tt.Find("结束"); !ok {
		t.Fatal("process end label not found")
	} else if endBtn, ok := tt.AccessByRole(ui.RoleButton, "结束进程 1101"); !ok {
		t.Fatal("process end button not found")
	} else {
		if math.Abs(float64((endTxt.X+endTxt.W/2)-(endBtn.Bounds.X+endBtn.Bounds.W/2))) > 1.0 {
			t.Fatalf("end label %+v not horizontally centered inside button %+v", endTxt, endBtn.Bounds)
		}
		if math.Abs(float64((opHead.X+opHead.W/2)-(endBtn.Bounds.X+endBtn.Bounds.W/2))) > 1.0 {
			t.Fatalf("action header %+v not centered over action button %+v", opHead, endBtn.Bounds)
		}
	}
	// Verify the active sorted column header ("按 CPU") keeps dark surface contrast (no solid accent fill covering text).
	clickTaskDialogControl(t, tt, "按 CPU")
	if cpuHead, ok := tt.AccessByRole(ui.RoleButton, "按 CPU"); !ok {
		t.Fatal("CPU sort header button not found")
	} else {
		if !cpuHead.Checked && !cpuHead.Selected {
			t.Fatalf("CPU sort header should expose active selected state: %+v", cpuHead)
		}
		img := tt.Image()
		b := cpuHead.Bounds
		darkBg, accentInk := 0, 0
		for y := int(b.Y) + 2; y < int(b.Y+b.H)-2; y++ {
			for x := int(b.X) + 2; x < int(b.X+b.W)-2; x++ {
				px := img.RGBAAt(x, y)
				if px.R < 60 && px.G < 60 && px.B < 70 {
					darkBg++
				}
				if px.G > 130 || px.B > 150 {
					accentInk++
				}
			}
		}
		if darkBg < 200 || accentInk < 15 {
			t.Fatalf("sorted CPU header lost background/text contrast (darkBg=%d, accentInk=%d, bounds=%+v)", darkBg, accentInk, b)
		}
	}
	if r, ok := tt.Find("操作"); !ok || r.X < 850 || r.X+r.W > 922 {
		t.Fatalf("process table did not fill the section: %+v", r)
	}
	clickTaskDialogControl(t, tt, "按用户排序")
	check("alice", "root")
	clickTaskDialogControl(t, tt, "按用户排序")
	check("root", "alice")
	clickTaskDialogControl(t, tt, "存储挂载")
	clickTaskDialogControl(t, tt, "容量")
	check("1.5T", "128G")
	check("128G", "950M")
	for _, pair := range [][2]string{{"设备", "nvme1n1"}, {"容量", "1.5T"}, {"类型", "disk"}, {"型号", "Flash"}} {
		leftAligned(pair[0], pair[1])
	}
	mount, ok := tt.Find("/data")
	head, found := tt.Find("按挂载点排序")
	if !ok || !found || math.Abs(float64(head.X+8-mount.X)) > 0.6 || head.X+head.W < 911 || head.X+head.W > 922 {
		t.Fatalf("mount column alignment: %+v / %+v", head, mount)
	}
	clickTaskDialogControl(t, tt, "容量")
	check("950M", "1.5T")
	clickTaskDialogControl(t, tt, "进程与服务")
	check("root", "alice")
}

func TestProcessTableEndsOnlyConfirmedChild(t *testing.T) {
	if os.Getenv("MEWOSSH_TEST_SLEEPER") == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	ctx, cancel := context.WithCancel(t.Context())
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessTableEndsOnlyConfirmedChild$")
	child.Env = append(os.Environ(), "MEWOSSH_TEST_SLEEPER=1")
	if err := child.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = child.Wait(); close(done) }()
	defer func() { cancel(); <-done }()
	pid := fmt.Sprint(child.Process.Pid)
	c, queue := p3Controller(t)
	tab := &SessionTab{ID: "local-process", IsLocal: true, State: SessionConnected}
	c.Sessions = []*SessionTab{tab}
	c.ActiveTabIdx, c.ServerInfoModalOpen, c.ServerInfoPanel = 1, true, serverProcessesTab
	tt := newTaskDialogTester(1140, 830, func(u *ui.Context, p theme.Palette) {
		c.renderServerInfoModalWithProbes(u, p, serverInfoProbes{})
	})
	defer func() { c.ServerInfoModalOpen = false; tt.Frame() }()
	clickTaskDialogControl(t, tt, "筛选进程")
	tt.Type(pid)
	tt.Frame()
	p3Apply(t, queue)
	tt.Frame()
	clickTaskDialogControl(t, tt, "结束进程 "+pid)
	requireTaskDialogTexts(t, tt, "结束进程？", "PID "+pid, "本机", "确认结束")
	clickTaskDialogControl(t, tt, "取消")
	select {
	case <-done:
		t.Fatal("child exited before confirmation")
	default:
	}
	clickTaskDialogControl(t, tt, "结束进程 "+pid)
	clickTaskDialogControl(t, tt, "确认结束")
	p3Apply(t, queue)
	tt.Frame()
	requireTaskDialogTexts(t, tt, "已结束进程 "+pid)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("child still alive")
	}
	p3Apply(t, queue)
	tt.Frame()
	if slices.Contains(tt.Texts(), "结束进程 "+pid) {
		t.Fatal("stale row after refresh")
	}
}

func TestServerProcessSortBeforePagination(t *testing.T) {
	tab := richTelemetrySession()
	list := &monitor.ProcessList{}
	for i := 1; i <= 18; i++ {
		list.Items = append(list.Items, monitor.Process{ProcessMetric: core.ProcessMetric{
			PID: 1000 + i, User: "operator", Command: fmt.Sprintf("job-%02d", i), CPUPct: float64(i), MemPct: float64(19 - i),
		}})
	}
	list.Items[17].CPUUnknown = true
	v := &serverInfoView{processes: processTable{requested: true, list: list}}
	c := &Controller{}
	tt := newTaskDialogTester(760, 590, func(u *ui.Context, p theme.Palette) {
		ui.Column(u).Fill().Children(func() { c.renderProcessTable(u, p, tab, v) })
	})
	requireTaskDialogTexts(t, tt, "1–8 / 18", "job-17")
	clickTaskDialogControl(t, tt, "下一页")
	requireTaskDialogTexts(t, tt, "9–16 / 18", "job-09")
	clickTaskDialogControl(t, tt, "CPU %")
	requireTaskDialogTexts(t, tt, "1–8 / 18", "job-01")
	if tt.HasText("job-18") {
		t.Fatal("missing CPU sorted as zero")
	}
	clickTaskDialogControl(t, tt, "筛选进程")
	tt.Type("JOB-18")
	tt.Frame()
	requireTaskDialogTexts(t, tt, "job-18")
	if tt.HasText("下一页") || tt.HasText("job-01") {
		t.Fatal("filter applied to the current page only")
	}
}

func TestServerTableSortEndpointAndLogin(t *testing.T) {
	tab := richTelemetrySession()
	d := tab.Metrics.Detail
	d.ListeningPorts = []core.ListeningPortInfo{
		{Proto: "TCP", LocalAddr: "127.0.0.1", Port: 9090, Process: "proxy", PID: 121},
		{Proto: "UDP", LocalAddr: "127.0.0.1", Port: 53, Process: "dns", PID: 9},
	}
	d.LoggedInUsers = []core.LoggedInUser{
		{User: "alex", TTY: "tty1", LoginAt: "2026-01-05 12:20"},
		{User: "xena", TTY: "tty2", LoginAt: "2026-02-05 12:10"},
	}
	c := &Controller{}
	v := &serverInfoView{}
	tt := newTaskDialogTester(760, 1800, func(u *ui.Context, p theme.Palette) {
		ui.Column(u).Fill().Children(func() {
			c.renderServerNetwork(u, p, tab, v)
			c.renderServerProcesses(u, p, tab, v)
		})
	})
	order := func(title, a, b string) {
		t.Helper()
		clickTaskDialogControl(t, tt, title)
		r1, ok1 := tt.Find(a)
		r2, ok2 := tt.Find(b)
		if !ok1 || !ok2 || r1.Y >= r2.Y || r1.X != r2.X {
			t.Fatalf("%s: bad order or alignment: %+v %+v", title, r1, r2)
		}
	}
	order("按地址:端口排序", "127.0.0.1:53", "127.0.0.1:9090")
	order("按进程排序", "dns", "proxy")
	order("按登录时间排序", "xena", "alex")
	order("按登录时间排序", "alex", "xena")
}

func TestMacOSTrafficLightTopBarAdaptation(t *testing.T) {
	macBar := ui.TitleBar{
		Height: float32(14 + 2*MacOSTrafficLightY),
		Left:   80,
		Bottom: float32(14 + MacOSTrafficLightY),
	}
	macSequoiaBar := ui.TitleBar{
		Height: float32(12 + 2*MacOSTrafficLightY),
		Left:   76,
		Bottom: float32(12 + MacOSTrafficLightY),
	}

	t.Run("desktop clears traffic lights and aligns tabs with sidebar", func(t *testing.T) {
		for _, bar := range []ui.TitleBar{macBar, macSequoiaBar} {
			c, _ := p3Controller(t)
			c.ShowWing = true
			tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tt.SetTitleBar(bar)
			tt.Frame()

			toggle, ok := tt.AccessByRole(ui.RoleButton, "切换侧边栏")
			if !ok || toggle.Bounds.X < bar.Left+10 {
				t.Fatalf("sidebar toggle collides with macOS traffic lights (bar=%+v): %+v", bar, toggle)
			}
			lightCenter := float32(MacOSTrafficLightY) + (bar.Bottom-float32(MacOSTrafficLightY))/2
			if center := toggle.Bounds.Y + toggle.Bounds.H/2; math.Abs(float64(center-lightCenter)) > 1.0 {
				t.Fatalf("sidebar toggle center %.1f not aligned with macOS traffic lights center %.1f (bar=%+v)", center, lightCenter, bar)
			}
			hubTab, ok := tt.Find("工作台")
			if !ok || hubTab.X < 210 || hubTab.X > 260 {
				t.Fatalf("hub tab should align cleanly near the 220px sidebar boundary, got %+v", hubTab)
			}
			if center := hubTab.Y + hubTab.H/2; math.Abs(float64(center-lightCenter)) > 1.5 {
				t.Fatalf("hub tab center %.1f not aligned with macOS traffic lights center %.1f", center, lightCenter)
			}

			// Entering macOS full screen clears the traffic-light inset cleanly.
			tt.SetTitleBar(ui.TitleBar{})
			tt.Frame()
			toggleFS, ok := tt.AccessByRole(ui.RoleButton, "切换侧边栏")
			if !ok || toggleFS.Bounds.X >= bar.Left {
				t.Fatalf("full screen did not reclaim macOS traffic-light space: %+v", toggleFS)
			}
		}
	})

	t.Run("compact clears traffic lights at 125% zoom", func(t *testing.T) {
		c, _ := p3Controller(t)
		c.Prefs.UIZoom = 1.25
		tt := ui.NewTesterWith(c.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		zoomedBar := ui.TitleBar{Height: WorkspaceTitleBarHeight / 1.25, Left: 78 / 1.25, Bottom: 32 / 1.25}
		tt.SetTitleBar(zoomedBar)
		tt.Frame()

		nav, ok := tt.AccessByRole(ui.RoleButton, "导航")
		if !ok || nav.Bounds.X < zoomedBar.Left {
			t.Fatalf("compact nav button collides with macOS traffic lights: %+v", nav)
		}
		if center := nav.Bounds.Y + nav.Bounds.H/2; math.Abs(float64(center-zoomedBar.Height/2)) > 1.5 {
			t.Fatalf("compact nav center %.1f not aligned with macOS title bar center %.1f", center, zoomedBar.Height/2)
		}
	})

	t.Run("detached window clears traffic lights", func(t *testing.T) {
		c, _ := p3Controller(t)
		tab := &SessionTab{ID: "det-mac", Title: "mac-server", State: SessionConnected}
		tt := ui.NewTesterWith(func(u *ui.Context) {
			c.renderDetachedWindowView(u, tab)
		}, 960, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		tt.SetTitleBar(macBar)
		tt.Frame()

		title, ok := tt.Find("mac-server")
		if !ok || title.X < macBar.Left+10 {
			t.Fatalf("detached title collides with macOS traffic lights: %+v", title)
		}
		if center := title.Y + title.H/2; math.Abs(float64(center-macBar.Height/2)) > 2 {
			t.Fatalf("detached title center %.1f not aligned with macOS title bar center %.1f", center, macBar.Height/2)
		}
	})
}

func TestSegmentedPillsPreserveSelectedTextContrast(t *testing.T) {
	c, _ := p3Controller(t)
	c.Prefs.FollowSystemTheme = false
	c.Prefs.Dark = true
	c.ActiveTabIdx = 0
	c.HubSection = 1 // 密钥与凭据
	c.KeysSubTab = 0

	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	activeBtn, ok := tt.AccessByRole(ui.RoleButton, "SSH 密钥 (0)")
	if !ok {
		t.Fatal("active segmented pill button not found")
	}
	if !activeBtn.Checked && !activeBtn.Selected {
		t.Fatalf("active segmented pill lost selected/checked accessibility state: %+v", activeBtn)
	}

	img := tt.Image()
	b := activeBtn.Bounds
	x0, y0 := int(b.X)+2, int(b.Y)+2
	x1, y1 := int(b.X+b.W)-2, int(b.Y+b.H)-2
	darkBgPixels, brightGlyphPixels := 0, 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			if px.G < 80 {
				darkBgPixels++
			}
			if px.G > 140 {
				brightGlyphPixels++
			}
		}
	}
	if darkBgPixels < 200 || brightGlyphPixels < 20 {
		t.Fatalf("active segmented pill has broken fill/text contrast (darkBg=%d, brightGlyph=%d, bounds=%+v)",
			darkBgPixels, brightGlyphPixels, b)
	}
}
