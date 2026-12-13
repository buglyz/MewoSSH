package workspace

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestSettingsModalFixedSizeAcrossAllPages(t *testing.T) {
	routeP3Cloud(t, p3Cloud(t, nil).URL)
	assets.RegisterFonts()
	for _, size := range []struct {
		w, h int
	}{{1200, 800}, {920, 620}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			c, posted := p3Controller(t)
			c.PrivacyMask = false
			tt := ui.NewTesterWith(func(u *ui.Context) {
				for len(posted) > 0 {
					(<-posted)()
				}
				c.View(u)
			}, size.w, size.h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			bounds := func() ui.Rect {
				t.Helper()
				dialog, ok := tt.AccessByRole(ui.RoleDialog, "设置")
				if !ok || dialog.Offscreen || dialog.Bounds.W <= 0 || dialog.Bounds.H <= 0 {
					t.Fatal("settings dialog is missing or has no visible area")
				}
				return dialog.Bounds
			}
			field := func(label string) ui.AccessInfo {
				t.Helper()
				input, ok := tt.AccessByRole(ui.RoleTextField, label)
				if !ok || input.Offscreen {
					t.Fatalf("expected a visible %q field", label)
				}
				return input
			}
			click("设置")
			want := bounds()
			wantW, wantH := float32(min(980, size.w-24)), float32(min(710, size.h-26))
			if want.W != wantW || want.H != wantH {
				t.Fatalf("settings dialog = %g×%g, want %g×%g", want.W, want.H, wantW, wantH)
			}
			check := func(state string) {
				t.Helper()
				if got := bounds(); got.W != want.W || got.H != want.H {
					t.Errorf("%s: dialog size = %g×%g, want %g×%g", state, got.W, got.H, want.W, want.H)
				}
			}
			for i, label := range []string{"外观", "终端", "常规", "数据与同步", "MCP 与审计", "关于"} {
				click(label)
				if c.SettingsPage != i {
					t.Fatalf("%q did not select its settings page", label)
				}
				check(label)
			}

			click("搜索设置")
			tt.Type("同步")
			for _, label := range []string{"本地数据与备份", "导出备份 (.mwb)", "云端同步", "登录账号"} {
				if !tt.HasText(label) {
					t.Fatalf("unified sync search result is missing %q", label)
				}
			}
			check("搜索同步")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("字体")
			if !tt.HasText("字体与显示比例") || !tt.HasText("导入自定义无衬线") || tt.HasText("工作台配色") {
				t.Fatal("font search should show the matching section and expand its local font slots")
			}
			check("搜索字体")

			click("数据与同步")
			check("数据与同步")
			click("注册账号")
			if dialog, ok := tt.AccessByRole(ui.RoleDialog, "注册 MewoCloud 账号"); !ok || dialog.Bounds.W != 720 ||
				dialog.Bounds.X*2+dialog.Bounds.W != float32(size.w) {
				t.Fatalf("registration should use its own centered dialog: %+v", dialog)
			}
			field("确认密码")
			tt.Key(0, ui.KeyEscape)
			if !c.SettingsOpen || c.IsAuthModalOpen() {
				t.Fatal("Escape should dismiss only the account dialog")
			}
			check("关闭注册弹窗")
			tt.Key(0, ui.KeyEscape)
			if c.SettingsOpen {
				t.Fatal("Escape should dismiss settings")
			}
			click("设置")
			check("重新打开设置")

			click("外观")
			click("自定义强调色")
			tt.Type("#BAD")
			tt.Key(0, ui.KeyEnter)
			if !tt.HasText("请输入 6 位十六进制颜色") {
				t.Fatal("invalid accent did not expand the color editor with its error")
			}
			check("自定义强调色 · 展开错误")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("#3355EE")
			click("应用颜色")
			if !tt.HasText("恢复强调色") {
				t.Fatal("applying the custom accent did not reveal its reset action")
			}
			check("自定义强调色 · 已应用")

			click("数据与同步")
			c.SyncSettings.Backend, c.SyncSettings.SignedIn = SyncBackendMewoCloud, true
			for i := range 24 {
				c.SyncSettings.Devices = append(c.SyncSettings.Devices, SyncDeviceView{ID: fmt.Sprint(i), Name: fmt.Sprintf("设备 %02d", i), OS: "Windows"})
				c.SyncSettings.Snapshots = append(c.SyncSettings.Snapshots, SyncSnapshotView{ID: fmt.Sprint(i), Label: fmt.Sprintf("快照 %02d", i)})
			}
			tt.Frame()
			check("云端同步 · 快照列表")
			if !tt.HasText("快照 00") || tt.HasText("快照 23") || !tt.HasText("下一页") {
				t.Fatalf("snapshots should paginate on page 1: %v", tt.Texts())
			}
			const last = "设备 23"
			if end, ok := tt.Access(last); !ok || !end.Offscreen {
				t.Fatal("the end of the long device list should start outside the viewport")
			}
			tt.Scroll(want.X+want.W*0.75, want.Y+want.H*0.5, 0, 10000)
			check("云端同步 · 滚至列表末尾")
			end, ok := tt.Access(last)
			if !ok || end.Offscreen || end.Bounds.Y+end.Bounds.H > want.Y+want.H {
				t.Fatalf("the last device did not scroll into the dialog: %+v", end)
			}
			click("关于")
			click("数据与同步")
			check("云端同步 · 返回列表")
			if restored, ok := tt.Access(last); !ok || restored.Bounds != end.Bounds {
				t.Fatalf("the sync scroll position changed: %v, want %v", restored.Bounds, end.Bounds)
			}
		})
	}
}

func TestCompactSettingsNavigationFitsSixPages(t *testing.T) {
	c, _ := p3Controller(t)
	c.OpenSettings()
	tt := ui.NewTesterWith(c.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	labels := [...]string{"外观", "终端", "常规", "数据与同步", "MCP 与审计", "关于"}
	if len(settingsPages) != len(labels) {
		t.Fatalf("settings has %d pages, want six", len(settingsPages))
	}
	var first, previous ui.Rect
	for i, label := range labels {
		item, ok := tt.AccessByRole(ui.RoleButton, label)
		r := item.Bounds
		if !ok || item.Offscreen || item.Disabled || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > 420 {
			t.Fatalf("compact page %q is not reachable: %+v", label, item)
		}
		switch i {
		case 0:
			first = r
		case 3:
			if r.X != first.X || r.Y < first.Y+first.H {
				t.Fatalf("the bottom row should start below the first column: %+v / %+v", first, r)
			}
		default:
			if r.Y != previous.Y || r.X < previous.X+previous.W {
				t.Fatalf("page %q is out of order in its row: %+v / %+v", label, previous, r)
			}
		}
		previous = r
	}
	clickSettingsControl(t, tt, "MCP 与审计")
	if c.SettingsPage != settingsMCP {
		t.Fatal("compact navigation did not open MCP settings")
	}
}

func TestSettingsSearchShowsCaretOnlyAfterFocus(t *testing.T) {
	c, _ := p3Controller(t)
	tt := ui.NewTester(c.View, 920, 620)
	settle := func() { tt.Frame(); tt.Advance(280 * time.Millisecond); tt.Frame() }
	assertCaret := func(when string, want bool) {
		t.Helper()
		settle()
		_, visible := tt.TextCaret()
		if focused := tt.Focused("搜索设置"); visible != want || focused != want {
			var target string
			for _, el := range tt.AccessAll() {
				if el.Focused {
					target = el.Name
				}
			}
			t.Fatalf("%s: search focus=%t, caret=%t, want %t; focused %q", when, focused, visible, want, target)
		}
	}
	settle()
	p3Must(t, tt.Click("设置"))
	assertCaret("opening settings", false)
	if !tt.Focused("关闭设置") {
		t.Fatal("Close should be the first focus target")
	}
	tt.Key(0, ui.KeyTab)
	assertCaret("tabbing from Close to Search", true)
	tt.Type("强调色")
	settle()
	if !tt.HasText("工作台配色") || c.SettingsQuery != "强调色" {
		t.Fatalf("focused search no longer filters settings: %q", c.SettingsQuery)
	}
	p3Must(t, tt.Click("清除设置搜索"))
	assertCaret("clearing search", false)
	tt.Key(ui.Ctrl, ui.KeyK)
	assertCaret("using Ctrl+K", true)
	if c.CmdPaletteOpen {
		t.Fatal("the workbench command palette intercepted Ctrl+K in Settings")
	}
	tt.Key(0, ui.KeyTab)
	p3Must(t, tt.Click("搜索设置"))
	assertCaret("clicking search", true)
	tt.Type("终端")
	p3Must(t, tt.Click("常规"))
	assertCaret("selecting a page", false)
	p3Must(t, tt.Click("搜索设置"))
	tt.Type("同步")
	c.OpenMCPSettingsPage()
	assertCaret("opening another page while search is focused", false)
	tt.Key(0, ui.KeyEscape)
	settle()
	tt.Key(ui.Ctrl, ui.KeyComma)
	assertCaret("reopening settings", false)
	if !c.SettingsOpen || c.SettingsQuery != "" {
		t.Fatal("reopening settings retained the search query")
	}
}

func TestSettingsModalOpenSpringAndInternalAnimations(t *testing.T) {
	assets.RegisterFonts()
	dataDir := t.TempDir()
	c, err := NewController(t.Context(), dataDir)
	p3Must(t, err)
	t.Cleanup(c.Close)
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: false}})
	click := func(label string) {
		t.Helper()
		p3Must(t, tt.Click(label))
	}
	bounds := func() ui.Rect {
		t.Helper()
		dialog, ok := tt.AccessByRole(ui.RoleDialog, "设置")
		if !ok || dialog.Offscreen {
			t.Fatalf("expected a visible Settings dialog: %+v", dialog)
		}
		return dialog.Bounds
	}
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("%q is missing or clipped: %+v", label, r)
		}
		return r
	}
	want := ui.Rect{X: 110, Y: 45, W: 980, H: 710}
	click("设置") // The gear uses OpenSettingsFromTopBar.
	if !c.SettingsOpen || !c.settingsOpenFromTopBar {
		t.Fatal("the gear did not select the top-bar spring origin")
	}
	tt.Advance(20 * time.Millisecond)
	first := bounds()
	tt.Advance(35 * time.Millisecond)
	second := bounds()
	if first.W >= second.W || first.H >= second.H || first.W >= want.W || first.H >= want.H ||
		first.X+first.W/2 <= want.X+want.W/2 || first.Y+first.H/2 >= want.Y+want.H/2 {
		t.Fatalf("expected a spring expanding from above-right: first=%+v second=%+v settled=%+v", first, second, want)
	}
	tt.Advance(320 * time.Millisecond)
	if got := bounds(); got != want || !tt.Focused("关闭设置") {
		t.Fatalf("settled Settings = %+v, close focused=%t; want %+v", got, tt.Focused("关闭设置"), want)
	}

	page := func(label string, index int, section string) {
		t.Helper()
		prev := c.SettingsPage
		click(label)
		tt.Advance(35 * time.Millisecond)
		early := find(section)
		tt.Advance(210 * time.Millisecond)
		settled := find(section)
		if c.SettingsPage != index || bounds() != want || settled.X < want.X || settled.X+settled.W > want.X+want.W {
			t.Fatalf("%q did not settle inside Settings: page=%d section=%+v", label, c.SettingsPage, settled)
		}
		if index > prev && early.Y <= settled.Y || index < prev && early.Y >= settled.Y {
			t.Fatalf("%q entered in the wrong direction: early=%+v settled=%+v", label, early, settled)
		}
	}
	page("外观", settingsAppearance, "主题与色彩")
	page("终端", settingsTerminal, "实时终端预览")
	page("常规", settingsGeneral, "窗口与后台驻留")
	if c.Prefs.PinnedNavBar || tt.HasText("导航栏样式") {
		t.Fatal("navigation style should start collapsed")
	}
	const tray = "关闭主窗口时"
	collapsedY := find(tray).Y
	click("常驻导航栏")
	tt.Advance(50 * time.Millisecond)
	expandingY := find(tray).Y
	tt.Advance(190 * time.Millisecond)
	expandedY := find(tray).Y
	if !(collapsedY < expandingY && expandingY < expandedY) {
		t.Fatalf("the following row jumped during reveal: %.1f → %.1f → %.1f", collapsedY, expandingY, expandedY)
	}
	if !c.Prefs.PinnedNavBar || !tt.HasText("已常驻") || !tt.HasText("导航栏样式") {
		t.Fatal("enabling persistent navigation did not reveal its style")
	}
	find("展开侧栏")
	click("精简图标栏")
	tt.Advance(240 * time.Millisecond)
	if c.Prefs.PinnedNavBarStyle != "rail" {
		t.Fatalf("selected navigation style = %q, want rail", c.Prefs.PinnedNavBarStyle)
	}
	click("常驻导航栏")
	if c.Prefs.PinnedNavBar || tt.HasText("导航栏样式") {
		t.Fatal("collapsed navigation style remained interactive")
	}
	tt.Advance(50 * time.Millisecond)
	if closingY := find(tray).Y; !(collapsedY < closingY && closingY < expandedY) {
		t.Fatalf("the following row jumped during collapse: %.1f → %.1f → %.1f", expandedY, closingY, collapsedY)
	}
	tt.Key(ui.Ctrl, ui.KeyK)
	tt.Type("rail")
	find("常驻导航栏")
	click("清除设置搜索")
	click("常驻导航栏")
	tt.Advance(240 * time.Millisecond)
	if style, ok := tt.AccessByRole(ui.RoleButton, "精简图标栏"); !ok || !style.Checked || style.Offscreen {
		t.Fatalf("reopening the style row should retain rail: %+v", style)
	}

	page("终端", settingsTerminal, "实时终端预览")
	page("MCP 与审计", settingsMCP, "服务总开关")
	click("工具与能力")
	tt.Advance(35 * time.Millisecond)
	toolsIn := find("MCP 工具列表")
	tt.Advance(210 * time.Millisecond)
	if tools := find("MCP 工具列表"); c.MCPSettings.Subtab != mcpToolsTab || toolsIn.X <= tools.X {
		t.Fatalf("the MCP tools tab did not slide in from the right: early=%+v settled=%+v", toolsIn, tools)
	}

	click("搜索设置")
	click("关闭设置")
	if c.SettingsOpen || c.settingsOpenFromTopBar || tt.Focused("搜索设置") || tt.HasText("工具与能力") {
		t.Fatal("closing Settings left live content, search focus or the opening origin behind")
	}
	tt.Advance(60 * time.Millisecond)
	fading := tt.Image().RGBAAt(500, 66)
	tt.Advance(280 * time.Millisecond)
	if fading == tt.Image().RGBAAt(500, 66) {
		t.Fatal("the closing dialog did not paint a fading snapshot")
	}
	tt.Key(ui.Ctrl, ui.KeyComma)
	tt.Advance(20 * time.Millisecond)
	if byShortcut := bounds(); c.settingsOpenFromTopBar || byShortcut.Y+byShortcut.H/2 <= want.Y+want.H/2 {
		t.Fatalf("the shortcut should spring up from below: %+v", byShortcut)
	}

	c.Close()
	reopened, err := NewController(t.Context(), dataDir)
	p3Must(t, err)
	t.Cleanup(reopened.Close)
	if !reopened.Prefs.PinnedNavBar || reopened.effectivePinnedNavBarStyle() != "rail" {
		t.Fatal("pinned navigation and rail style did not survive a restart")
	}
	reopened.openSettingsPage(settingsGeneral)
	compact := ui.NewTesterWith(reopened.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	for _, label := range []string{"展开侧栏", "精简图标栏"} {
		if style, ok := compact.AccessByRole(ui.RoleButton, label); !ok || style.Offscreen || style.Bounds.W < 60 {
			t.Fatalf("compact navigation style %q is clipped: %+v", label, style)
		}
	}
}

func TestPressFeedbackAndReducedMotion(t *testing.T) {
	for _, card := range []bool{false, true} {
		tt := ui.NewTester(func(u *ui.Context) {
			ui.Box(u).Fill().Center().Background(ui.Hex("#111111")).Children(func() {
				b := ui.ButtonBase(u.Key("press-target")).Label("Target").Size(300, 44).Background(ui.Hex("#FFFFFF"))
				if card {
					applyCardPressMicro(u, b, b.Pressed(), ui.Hex("#FFFFFF"))
				} else {
					applyPressMicro(u, b)
				}
			})
		}, 340, 80)
		width := func() int {
			img, n := tt.Image(), 0
			for x := 0; x < 340; x++ {
				if img.RGBAAt(x, 40).R > 120 {
					n++
				}
			}
			return n
		}
		rest := width()
		tt.Press(170, 40)
		tt.Advance(155 * time.Millisecond)
		pressed := width()
		scale := 0.965
		if card {
			scale = 0.988
		}
		if rest != 300 || math.Abs(float64(pressed)-scale*float64(rest)) > 1.5 {
			t.Fatalf("card=%t, resting/pressed painted widths: %d/%d", card, rest, pressed)
		}
		tt.Release(170, 40)
		tt.Advance(300 * time.Millisecond)
		if width() != rest {
			t.Fatal("release did not spring back to the original width")
		}
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		tt.Press(170, 40)
		tt.Advance(155 * time.Millisecond)
		if width() != rest {
			t.Fatal("reduced motion should retain the pressed color without scaling")
		}
	}
}

func TestSettingsControlsSpringBetweenSelections(t *testing.T) {
	assets.RegisterFonts()
	var sp settingsPalette
	var on bool
	var active int
	tt := ui.NewTester(func(u *ui.Context) {
		sp = flatSettingsPalette(theme.Apply(u, true))
		sp.Accent = ui.Hex("#284943") // Keep the track darker than either knob color.
		ui.Column(u).Width(320).Padding(12).Gap(12).AlignItems(ui.Start).Children(func() {
			renderSettingsFlatSegmented(u, sp, "test-segments", []string{"First", "Second", "Third"}, active, false, func(i int) { active = i })
			if renderSettingsFlatSwitch(u, sp, "test-switch", "Switch", on, false, false).Clicked() {
				on = !on
			}
		})
	}, 320, 120)
	read := func(role ui.Role, name string) ui.Rect {
		t.Helper()
		el, ok := tt.AccessByRole(role, name)
		if !ok || el.Offscreen {
			t.Fatalf("missing %q: %+v", name, el)
		}
		return el.Bounds
	}
	// Scan away from the labels so the paint check measures the moving plate.
	center := func(x0, x1, y int, matches func(color.RGBA) bool) float64 {
		t.Helper()
		img := tt.Image()
		var sum, count int
		for x := x0; x < x1; x++ {
			if matches(img.RGBAAt(x, y)) {
				sum, count = sum+x, count+1
			}
		}
		if count == 0 {
			t.Fatalf("no moving highlight at y=%d in [%d, %d)", y, x0, x1)
		}
		return float64(sum) / float64(count)
	}
	first, third := read(ui.RoleButton, "First"), read(ui.RoleButton, "Third")
	assertLabelPainted := func(rect ui.Rect) {
		t.Helper()
		img := tt.Image()
		for y := int(rect.Y + 5); y < int(rect.Y+rect.H-5); y++ {
			for x := int(rect.X + 5); x < int(rect.X+rect.W-5); x++ {
				if img.RGBAAt(x, y).R > 160 {
					return
				}
			}
		}
		t.Fatalf("the selection plate covers the label at %+v", rect)
	}
	pillX := func() float64 {
		return center(int(first.X), int(third.X+third.W), int(first.Y+first.H-4),
			func(c color.RGBA) bool { return c == rgbaColor(sp.CardBg) })
	}
	pillStart := pillX()
	assertLabelPainted(first)
	p3Must(t, tt.Click("Third"))
	tt.Advance(45 * time.Millisecond)
	pillMid := pillX()
	tt.Advance(230 * time.Millisecond)
	if end := pillX(); !(pillStart < pillMid && pillMid < end && end > float64(third.X)) {
		t.Fatalf("pill centers = %.1f → %.1f → %.1f", pillStart, pillMid, end)
	}
	assertLabelPainted(third)

	track := read(ui.RoleSwitch, "Switch")
	knobX := func() float64 {
		return center(int(track.X), int(track.X+track.W), int(track.Y+track.H/2), func(c color.RGBA) bool { return c.R >= 96 })
	}
	knobStart := knobX()
	p3Must(t, tt.Click("Switch"))
	tt.Advance(45 * time.Millisecond)
	knobMid := knobX()
	tt.Advance(230 * time.Millisecond)
	if end := knobX(); !on || !(knobStart < knobMid && knobMid < end) || end-knobStart != 16 {
		t.Fatalf("switch knob centers = %.1f → %.1f → %.1f, on=%t", knobStart, knobMid, end, on)
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	p3Must(t, tt.Click("Switch"))
	if end := knobX(); on || end != knobStart {
		t.Fatalf("reduced motion should move the knob directly to %.1f, got %.1f", knobStart, end)
	}
}

func TestThemeFollowsSystemAndPersistsCustomAccent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var current ui.Theme
	tt := ui.NewTester(func(u *ui.Context) { c.View(u); current = *u.Theme() }, 920, 620)
	settle := func() { tt.Frame(); tt.Advance(280 * time.Millisecond); tt.Frame() }
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	c.SetSystemDark(true)
	c.OpenSettings()
	settle()
	click("跟随系统")
	click("琥珀")
	click("自定义强调色")
	tt.Type("#BAD")
	tt.Key(0, ui.KeyEnter)
	settle()
	if !tt.HasText("请输入 6 位十六进制颜色") || c.Prefs.AccentColor.A != 0 {
		t.Fatal("invalid color should be rejected visibly")
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("#3355EE")
	click("应用颜色")
	check := func(dark bool) {
		t.Helper()
		want := theme.WorkspacePalette(dark, theme.SchemeAmber).WithCustomAccent(ui.Hex("#3355EE"))
		if current.Dark != dark || current.Background != want.Island || current.Accent != want.Accent {
			t.Fatalf("appearance did not update: dark=%v, background=%v, accent=%v", current.Dark, current.Background, current.Accent)
		}
		light, night := c.buildTerminalThemes()
		active := light
		if dark {
			active = night
		}
		if active.Background != want.Island || active.Cursor != want.Accent {
			t.Fatal("terminal following workbench did not use the effective palette")
		}
	}
	check(true)
	c.SetSystemDark(false)
	settle()
	check(false)
	c.SetPrivacyMask(true)
	settle()
	if !c.Prefs.FollowSystemTheme {
		t.Fatal("changing privacy preferences changed the appearance mode")
	}
	c.Close()
	reopened, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !reopened.Prefs.FollowSystemTheme || reopened.Prefs.AccentColor != ui.Hex("#3355EE") || reopened.Prefs.ColorScheme != theme.SchemeAmber {
		t.Fatalf("theme and custom accent did not persist: %+v", reopened.Prefs)
	}
	reopened.OpenSettings()
	tt = ui.NewTester(reopened.View, 420, 680)
	settle()
	clickSettingsControl(t, tt, "恢复强调色")
	if reopened.Prefs.AccentColor.A != 0 || reopened.workspacePalette(false).Accent != theme.WorkspacePalette(false, theme.SchemeAmber).Accent {
		t.Fatal("reset did not restore the active preset accent")
	}
}

func TestThemeBackdropSlidersReachFullEffectiveTransparency(t *testing.T) {
	c, _ := p3Controller(t)
	cfg := theme.DefaultBackdropConfig()
	cfg.Mode = theme.BackdropWallpaper
	c.SetBackdropConfig(cfg)
	tt := ui.NewTesterWith(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ui.Scroll(u).Fill().Children(func() { c.renderBackdropSettings(u, p) })
	}, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	set := func(label string, key ui.Key) {
		t.Helper()
		slider, ok := tt.AccessByRole(ui.RoleSlider, label)
		if !ok || slider.Offscreen {
			t.Fatalf("no visible slider for %s", label)
		}
		r := slider.Bounds
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Key(0, key)
		tt.Frame()
	}
	set("外壳透明度", ui.KeyEnd)
	set("浮岛透明度", ui.KeyEnd)
	set("终端背景透明度", ui.KeyEnd)
	cfg = c.backdropConfig()
	if !cfg.ChassisOpacitySet || cfg.ChassisOpacity != 0 ||
		cfg.IslandOpacity < 0.1199 || cfg.IslandOpacity > 0.1201 ||
		cfg.TerminalOpacity < 0.1999 || cfg.TerminalOpacity > 0.2001 {
		t.Fatalf("sliders did not reach 100%% / 88%% / 80%% transparency: %+v", cfg)
	}
	for _, label := range []string{"外壳透明度", "浮岛透明度", "终端背景透明度"} {
		set(label, ui.KeyHome)
	}
	cfg = c.backdropConfig()
	if cfg.ChassisOpacity != 1 || cfg.IslandOpacity != 1 || cfg.TerminalOpacity != 1 {
		t.Fatalf("sliders did not return to opaque: %+v", cfg)
	}
}

func TestSettingsApplyCloseAndPersist(t *testing.T) {
	assets.RegisterFonts()
	ctx := context.Background()
	dir := t.TempDir()
	c, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	edit := &EditorSession{EdState: &editor.State{}, DiffState: &editor.DiffState{}}
	c.Sessions = append(c.Sessions, &SessionTab{ID: "settings-check", Editor: edit, StopBgCh: make(chan struct{})})
	var seen ui.Theme
	tester := ui.NewTester(func(u *ui.Context) {
		c.View(u)
		seen = *u.Theme()
	}, 860, 540)
	settle := func() {
		tester.Frame()
		tester.Advance(270 * time.Millisecond)
		tester.Frame()
	}
	click := func(label string) {
		t.Helper()
		clickSettingsControl(t, tester, label)
		settle()
	}
	tester.Key(ui.Ctrl, ui.KeyComma)
	settle()
	if !c.SettingsOpen || !tester.HasText("工作台配色") {
		t.Fatalf("settings did not open: %v", tester.Texts())
	}
	click("冰川")
	click("代码等宽")
	click("125%")
	click("浅色")
	want := theme.WorkspacePalette(false, theme.SchemeGlacier)
	if seen.Background != want.Island || seen.Dark || !strings.HasPrefix(seen.Font, "JetBrains Mono") {
		t.Fatalf("visible theme did not change: %#v", seen)
	}
	opts := c.buildTerminalOptions(nil, nil, "")
	if opts.Theme.Background != want.Island || opts.Theme.Cursor != want.Accent || opts.Cursor != terminal.CursorBar {
		t.Fatal("terminal did not adopt the workspace colors and cursor")
	}
	if wantCode := theme.FontCode.CodeFamily(); edit.EdState.Font.Family != wantCode || edit.DiffState.Font.Family != wantCode {
		t.Fatal("editor and diff did not adopt the selected interface font")
	}
	if !strings.HasPrefix(opts.Font.Family, assets.TerminalFontName+",") {
		t.Fatal("changing the interface font displaced the terminal's Nerd Font")
	}
	click("终端")
	click("增大字号")
	click("增大字号")
	if c.terminalFont().Size != 14.5 || edit.EdState.Font.Size != 14.5 || edit.DiffState.Font.Size != 14.5 {
		t.Fatal("the new size did not take effect in the terminal, editor and diff")
	}
	click("Solarized Light")
	solarized, err := terminal.GhosttyTheme("iTerm2 Solarized Light")
	if err != nil {
		t.Fatal(err)
	}
	light, _ := c.buildTerminalThemes()
	if light.Background != solarized.Background || light.Background == want.Island {
		t.Fatal("light terminal theme did not change")
	}
	click("常规")
	click("隐藏界面中的主机地址和用户名")
	click("关于")
	if !tester.HasText("SSH 与 SFTP 远程工作台") {
		t.Fatal("about page did not open")
	}
	click("关闭设置")
	if c.SettingsOpen {
		t.Fatal("settings close button did not dismiss")
	}
	c.Close()

	reopened, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Prefs != c.Prefs || !reopened.PrivacyMask {
		t.Fatalf("preference readback = %+v; want %+v", reopened.Prefs, c.Prefs)
	}
	if got := reopened.terminalFont(); got.Size != 14.5 || got.Family != opts.Font.Family {
		t.Fatalf("reopened terminal font = %+v; want %s at 14.5 DIP", got, opts.Font.Family)
	}
}

func TestSettingsTerminalPreviewAndConnectionDefaults(t *testing.T) {
	assets.RegisterFonts()
	c, _ := p3Controller(t)
	c.SetDarkMode(false, true)
	c.openSettingsPage(settingsTerminal)
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: false}})
	tt.Advance(280 * time.Millisecond)
	previewColor := func(name string) color.RGBA {
		t.Helper()
		label := fmt.Sprintf("prod-tokyo-01 · %s · %.1f pt", name, c.Prefs.TermFontSize)
		chrome, ok := tt.Find(label)
		if !ok || !tt.HasText("docker ps") || !tt.HasText("mewo-api") || !tt.HasText("127.0.0.1:9000/tcp") {
			t.Fatalf("terminal preview is missing %q or the sample output: %v", label, tt.Texts())
		}
		return tt.Image().RGBAAt(int(chrome.X+1), int(chrome.Y+chrome.H+12))
	}
	checkPreview := func(name string, dark bool) {
		t.Helper()
		tt.Advance(280 * time.Millisecond)
		if got, want := previewColor(name), rgbaColor(c.terminalTheme(dark).Background); got != want {
			t.Fatalf("%s preview background = %v, want %v", name, got, want)
		}
	}
	checkPreview("跟随界面", true)
	clickSettingsControl(t, tt, "Mocha")
	checkPreview("Mocha", true)
	clickSettingsControl(t, tt, "Latte")
	tt.Advance(110 * time.Millisecond)
	if mid := previewColor("Latte"); mid == rgbaColor(c.terminalTheme(true).Background) || mid == rgbaColor(c.terminalTheme(false).Background) {
		t.Fatalf("expected an intermediate preview color on the way from Mocha to Latte, got %v", mid)
	}
	checkPreview("Latte", false)
	clickSettingsControl(t, tt, "深色预览")
	checkPreview("Mocha", true)
	clickSettingsControl(t, tt, "块状")
	if c.effectiveTermCursorStyle() != "block" {
		t.Fatal("the block segment did not update the terminal")
	}
	clickSettingsControl(t, tt, "下划线")
	if c.effectiveTermCursorStyle() != "underline" {
		t.Fatal("the underline segment did not update the terminal")
	}
	blink := c.Prefs.TermCursorBlink
	clickSettingsControl(t, tt, "光标闪烁")
	if c.Prefs.TermCursorBlink == blink || c.effectiveTermCursorStyle() != "underline" {
		t.Fatal("the blink switch did not preserve the selected style")
	}
	clickSettingsControl(t, tt, "9.5 pt")
	if c.Prefs.TermFontSize != 9.5 {
		t.Fatalf("9.5 pt preset = %.1f", c.Prefs.TermFontSize)
	}
	if dec, ok := tt.AccessByRole(ui.RoleButton, "减小字号"); !ok || !dec.Disabled {
		t.Fatal("the stepper must stop at the 9.5 pt preset")
	}

	clickSettingsControl(t, tt, "常规")
	clickSettingsControl(t, tt, "60 秒")
	if got := c.effectiveSSHKeepAliveSec(); got != 60 {
		t.Fatalf("SSH keepalive = %d, want 60", got)
	}
	clickSettingsControl(t, tt, "关闭")
	if got := c.effectiveSSHKeepAliveSec(); got > 0 {
		t.Fatalf("SSH keepalive is still enabled: %d", got)
	}
	clickSettingsControl(t, tt, "覆盖")
	if got := c.effectiveSFTPConflictPolicy(); got != "overwrite" {
		t.Fatalf("SFTP conflict policy = %q, want overwrite", got)
	}
	clickSettingsControl(t, tt, "跳过")
	if got := c.effectiveSFTPConflictPolicy(); got != "skip" {
		t.Fatalf("SFTP conflict policy = %q, want skip", got)
	}
}

func TestSettingsTerminalPreviewPaintsCursorStyleAndBlink(t *testing.T) {
	assets.RegisterFonts()
	c, _ := p3Controller(t)
	c.SetTerminalCursor("block", true)
	mode := 0
	tt := ui.NewTester(func(u *ui.Context) {
		sp := flatSettingsPalette(theme.Apply(u, true))
		ui.Column(u).FillWidth().Children(func() { c.renderSettingsTerminalPreview(u, sp, true, &mode) })
	}, 670, 230)
	ink := rgbaColor(c.terminalTheme(true).Cursor)
	cursorPixels := func() int {
		n, shot := 0, tt.Image()
		for y := 35; y < shot.Bounds().Dy(); y++ {
			for x := range shot.Bounds().Dx() {
				if shot.RGBAAt(x, y) == ink {
					n++
				}
			}
		}
		return n
	}
	block := cursorPixels()
	tt.Advance(551 * time.Millisecond)
	hidden := cursorPixels()

	c.SetTerminalCursor("underline", false)
	tt.Frame()
	underline := cursorPixels()
	tt.Advance(551 * time.Millisecond)
	if !(block > underline && underline > hidden) || cursorPixels() != underline {
		t.Fatalf("cursor pixels: block=%d, blink off=%d, underline=%d, steady underline=%d",
			block, hidden, underline, cursorPixels())
	}
}

func TestSettingsSearchAcrossSectionsAndSavedStatus(t *testing.T) {
	c, _ := p3Controller(t)
	c.OpenSettings()
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	for _, tc := range []struct{ q, want, excluded string }{
		{"cursor", "终端光标样式", "深色时"},
		{"keepalive", "SSH 心跳保活间隔", "窗口与后台驻留"},
		{"导航栏样式", "常驻导航栏", "SSH 心跳保活间隔"},
		{"主机授权", "打开权限与主机", "打开审计日志"},
		{"codex", "打开一键接入", "打开工具与能力"},
		{"tools", "打开工具与能力", "打开一键接入"},
		{"audit", "打开审计日志", "打开权限与主机"},
		{"快捷键", "Ctrl+Shift+Z", "检查更新"},
	} {
		c.SettingsQuery = tc.q
		tt.Frame()
		if !tt.HasText(tc.want) || tt.HasText(tc.excluded) {
			t.Errorf("%q did not filter settings by section: %v", tc.q, tt.Texts())
		}
	}
	c.SettingsQuery = "audit"
	tt.Frame()
	clickSettingsControl(t, tt, "打开审计日志")
	if c.SettingsPage != settingsMCP || c.MCPSettings.Subtab != mcpAuditTab || c.SettingsQuery != "" {
		t.Fatal("audit result did not navigate to the matching subtab")
	}
	if !tt.HasText("自动保存") {
		t.Fatal("idle settings should display the autosave status")
	}
	c.prefsReceipt.Store(&preferenceReceipt{revision: c.prefsRevision, savedAt: tt.Now()})
	tt.Frame()
	if !tt.HasText("已保存") {
		t.Fatal("settings should show the recent preference save")
	}
	tt.Advance(2*time.Second + time.Millisecond)
	if !tt.HasText("自动保存") {
		t.Fatal("the saved status did not return to idle")
	}
}

// Scroll the settings pane to the control's measured position. The fixed
// header and sidebar stay outside the scroll region.
func clickSettingsControl(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	err := tt.Click(label)
	if err == nil {
		return
	}
	r, found := tt.Find(label)
	dialog, open := tt.AccessByRole(ui.RoleDialog, "设置")
	if found && open && (r.W <= 0 || r.H <= 0) {
		box := dialog.Bounds
		x, y := box.X+box.W*0.76, box.Y+box.H*0.57
		tt.Scroll(x, y, 0, r.Y-y)
		tt.Frame()
		err = tt.Click(label)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestSharedCloseDismissesTransfersAndAuth(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.ShowTransfers = true
	tester := ui.NewTester(c.View, 1050, 680)
	settle := func() {
		tester.Frame()
		tester.Advance(270 * time.Millisecond)
		tester.Frame()
	}
	settle()
	if err := tester.Click("关闭传输队列"); err != nil {
		t.Fatal(err)
	}
	settle()
	if c.ShowTransfers {
		t.Fatal("transfer popover did not close")
	}
	reply := make(chan authReply, 1)
	c.PendingAuth = &PendingAuthDialog{PromptLabel: "密码", ReplyCh: reply}
	settle()
	if err := tester.Click("取消身份验证"); err != nil {
		t.Fatal(err)
	}
	settle()
	select {
	case out := <-reply:
		if out.ok || c.PendingAuth != nil {
			t.Fatal("closing auth must reject the pending authentication")
		}
	default:
		t.Fatal("auth close did not release the waiter")
	}
}

func TestSettingsSaveReceiptAndScrollback(t *testing.T) {
	c, posted := p3Controller(t)
	c.OpenSettings()
	tt := ui.NewTesterWith(c.View, 390, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	// A stale receipt must not acknowledge the newer snapshot.
	c.prefsRevision = 2
	c.prefsReceipt.Store(&preferenceReceipt{revision: 1, savedAt: tt.Now()})
	tt.Frame()
	if tt.HasText("已保存") || !tt.HasText("保存中…") {
		t.Fatalf("stale receipt: %v", tt.Texts())
	}
	// Make the preference serializer fail without closing or damaging the database.
	size := c.Prefs.TermFontSize
	c.Prefs.TermFontSize = float32(math.NaN())
	c.SavePrefsAsync()
	c.Prefs.TermFontSize = size
	p3Apply(t, posted)
	tt.Frame()
	if tt.HasText("已保存") || !tt.HasText("保存设置失败") {
		t.Fatalf("failed write not reported: %v", tt.Texts())
	}
	clickSettingsControl(t, tt, "重试保存设置")
	if c.prefsRevision != 4 {
		t.Fatal("failed save could not be retried")
	}
	c.SettingsQuery = "scrollback"
	tt.Frame()
	if c.scrollbackMiB() != 10 || !tt.HasText("终端回滚容量") {
		t.Fatalf("default scrollback: %v", tt.Texts())
	}
	clickSettingsControl(t, tt, "2 MiB")
	clickSettingsControl(t, tt, "5 MiB")
	if got := c.buildTerminalOptions(&SessionTab{}, nil, "").Scrollback; got != 5<<20 {
		t.Fatalf("effective terminal buffer: %d", got)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if receipt := c.prefsReceipt.Load(); receipt != nil && receipt.revision == c.prefsRevision {
			if receipt.savedAt.IsZero() {
				t.Fatal("preferences could not be written")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no write receipt")
		}
		time.Sleep(time.Millisecond * 5)
	}
	var prefs AppPreferences
	ok, err := c.Store.GetPreference(t.Context(), "ui_prefs", &prefs)
	if err != nil || !ok || prefs.TermScrollbackMiB != 5 {
		t.Fatalf("latest preference missing: %d (%v)", prefs.TermScrollbackMiB, err)
	}
	c.SettingsQuery = "no-such-setting"
	tt.Frame()
	clickSettingsControl(t, tt, "清空搜索")
	if c.SettingsQuery != "" || !tt.HasText("主题与色彩") {
		t.Fatal("empty search did not restore the page")
	}
}

func TestSettingsAccentSwatchAndReset(t *testing.T) {
	c, _ := p3Controller(t)
	c.OpenSettings()
	tt := ui.NewTesterWith(c.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	clickSettingsControl(t, tt, "选择强调色")
	tt.Frame()
	clickSettingsControl(t, tt, "#B48CF5")
	if c.Prefs.AccentColor != ui.Hex("#B48CF5") {
		t.Fatalf("swatch did not apply: %v", tt.Texts())
	}
	tt.Frame()
	clickSettingsControl(t, tt, "恢复强调色")
	if c.Prefs.AccentColor.A != 0 {
		t.Fatal("accent override still active")
	}
}

func TestSettingsAtMinimumWidthAndHighZoom(t *testing.T) {
	c, _ := p3Controller(t)
	c.Prefs.UIZoom = 1.25
	c.Prefs.FollowSystemTheme = true
	c.OpenSettings()
	tt := ui.NewTesterWith(c.View, 390, 650, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	checkRow := func(labels ...string) {
		t.Helper()
		tt.Frame()
		var prev ui.Rect
		for i, label := range labels {
			item, ok := tt.AccessByRole(ui.RoleButton, label)
			r := item.Bounds
			if !ok || item.Offscreen || r.W < 24 || i > 0 && (r.Y != prev.Y || r.X < prev.X+prev.W) {
				t.Fatalf("%s: %v not aligned with %v", label, r, prev)
			}
			prev = r
		}
	}
	checkRow("跟随系统", "深色", "浅色")
	c.SettingsQuery = "scrollback"
	checkRow("2 MiB", "5 MiB", "10 MiB", "20 MiB")
}

func TestSettingsTerminalFontSizePresetsSingleLine(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"desktop", 1200, 800}, {"compact", 420, 760}} {
		t.Run(size.name, func(t *testing.T) {
			c, _ := p3Controller(t)
			c.openSettingsPage(settingsTerminal)
			tt := ui.NewTesterWith(c.View, size.w, size.h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			// Scroll to bring the font size presets into view.
			tt.Scroll(float32(size.w)*0.65, float32(size.h)*0.5, 0, 420)
			tt.Frame()
			var prev ui.Rect
			for i, label := range []string{"9.5 pt", "10.5 pt", "12.5 pt", "14.0 pt"} {
				btn, ok := tt.AccessByRole(ui.RoleButton, label)
				if !ok || btn.Bounds.W <= 0 {
					t.Fatalf("missing font preset %q", label)
				}
				if i > 0 {
					if btn.Bounds.Y != prev.Y {
						t.Fatalf("font preset %q wrapped onto another line: y=%.1f, prev y=%.1f", label, btn.Bounds.Y, prev.Y)
					}
					if btn.Bounds.X < prev.X+prev.W {
						t.Fatalf("font preset %q overlapped previous preset: %+v vs %+v", label, btn.Bounds, prev)
					}
				}
				prev = btn.Bounds
			}
		})
	}
}

func TestSettingsGeneralHidesWorkspacesButton(t *testing.T) {
	c, _ := p3Controller(t)
	c.openSettingsPage(settingsGeneral)
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "工作区"); ok {
		t.Fatal("General settings header must not render the 工作区 button")
	}
}
