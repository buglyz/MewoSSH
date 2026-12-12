package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"
)

func TestBackdropPreferencesRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c := newBackdropTestController(t, dir)
	if c.backdropConfig().Mode != theme.BackdropSolid || !c.Prefs.KeepAwakeOnTransfer || c.Prefs.RestoreTabsOnLaunch {
		t.Fatalf("unexpected defaults: %+v", c.Prefs)
	}

	cfg := theme.DefaultBackdropConfig()
	cfg.Mode, cfg.WallpaperPath, cfg.WallpaperFit = theme.BackdropWallpaper, "wallpaper.png", theme.FitTile
	cfg.WallpaperBlur, cfg.WallpaperDim, cfg.WallpaperOpacity, cfg.GlassIsland = 14, 0.4, 0.72, true
	cfg.ChassisOpacity, cfg.IslandOpacity, cfg.TerminalOpacity = 0.63, 0.8, 0.75
	cfg.HostWallpapers = map[string]string{"server-1": "host.webp", "group:生产": "prod.png"}
	cfg.HostBannerColors = map[string]string{"group:生产": "#DD694E"}
	c.Prefs.KeepAwakeOnTransfer, c.Prefs.RestoreTabsOnLaunch = false, true
	c.SetBackdropConfig(cfg)
	data, err := json.Marshal(c.Prefs)
	if err != nil {
		t.Fatal(err)
	}
	var decoded AppPreferences
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Prefs, decoded) {
		t.Fatalf("JSON round trip: got %+v, want %+v", decoded, c.Prefs)
	}
	c.Close()

	reopened := newBackdropTestController(t, dir)
	if !reflect.DeepEqual(reopened.backdropConfig(), cfg) || reopened.Prefs.KeepAwakeOnTransfer || !reopened.Prefs.RestoreTabsOnLaunch {
		t.Fatalf("settings reload: %+v; backdrop: %+v", reopened.Prefs, reopened.backdropConfig())
	}
	if err := reopened.Store.SetPreference(ctx, "ui_prefs", map[string]any{
		"backdrop": map[string]any{"mode": "unknown", "wallpaper_blur": 99, "wallpaper_fit": "unknown"},
	}); err != nil {
		t.Fatal(err)
	}
	reopened.Close()
	legacy := newBackdropTestController(t, dir)
	got := legacy.backdropConfig()
	if got.Mode != theme.BackdropSolid || got.WallpaperFit != theme.FitCover || got.WallpaperBlur != 36 ||
		!legacy.Prefs.KeepAwakeOnTransfer || legacy.Prefs.RestoreTabsOnLaunch {
		t.Fatalf("legacy or invalid preferences were not normalized: %+v; %+v", legacy.Prefs, got)
	}
}

func TestBackdropModesKeepTheSameTerminal(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	posted := make(chan func(), 32)
	c.postUITest = func(fn func()) { posted <- fn }
	tab := newBackdropTestTerminal(t, c)
	c.Sessions, c.ActiveTabIdx, c.StageMode, c.ShowWing = []*SessionTab{tab}, 1, 0, false
	term := tab.PrimaryTerminal()
	term.Feed([]byte("kept across material changes\r\n"))

	tt := ui.NewTesterWith(c.View, 1000, 660, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	terminalPixel := func() color.RGBA { return tt.Image().RGBAAt(480, 340) }
	base := c.workspacePalette(true)
	if got := terminalPixel(); got != rgbaColor(base.Island) {
		t.Fatalf("solid terminal background = %v, want %v", got, base.Island)
	}

	cfg := theme.BackdropConfig{Mode: theme.BackdropAuto, TerminalOpacity: 0.52}
	c.SetBackdropConfig(cfg)
	tt.SetVibrancy(true)
	tt.Advance(theme.DurSurface + time.Millisecond)
	expectedNative := theme.ResolveVibrancy(theme.BackdropAuto, runtime.GOOS)
	if c.ResolvedVibrancy() != expectedNative {
		t.Fatalf("resolved auto backdrop %q, want %q", c.ResolvedVibrancy(), expectedNative)
	}
	if got := tt.Image().RGBAAt(2, 5).A; expectedNative != mygo.VibrancyNone && got > 24 {
		t.Fatalf("native chassis alpha = %d, want near-clear", got)
	}
	if expectedNative != mygo.VibrancyNone {
		cfg := c.backdropConfig()
		want := ui.RGBA(0, 0, 0, cfg.TerminalOpacity+(1-cfg.TerminalOpacity)*cfg.ChassisOpacity).A
		if got := terminalPixel().A; absPixelDelta(got, want) > 1 {
			t.Fatalf("native terminal alpha = %d, want %d with no island tint underneath", got, want)
		}
	}

	cfg.Mode, cfg.WallpaperPath = theme.BackdropWallpaper, backdropTestPNG(t)
	cfg.WallpaperBlur, cfg.WallpaperDim, cfg.WallpaperOpacity = 6, 0.14, 0.72
	cfg.GlassIsland, cfg.ChassisOpacity, cfg.IslandOpacity = true, 0.28, 0.55
	cfg.HostBannerColors = map[string]string{"group:production": "#DA5637"}
	cfg.HostWallpapers = map[string]string{"group:production": cfg.WallpaperPath}
	cfg.WallpaperPath = filepath.Join(t.TempDir(), "unused-global.png")
	tab.ConnCfg = core.Connection{ID: "production", GroupName: "production"}
	c.SetBackdropConfig(cfg)
	tt.Frame()
	waitBackdropActions(t, posted, func() bool {
		c.wallpaper.mu.Lock()
		defer c.wallpaper.mu.Unlock()
		return c.wallpaper.ready.bitmap != nil
	})
	tt.Frame()
	tt.Advance(theme.DurSurface + time.Millisecond)
	if got := c.wallpaper.ready.request.path; got != cfg.HostWallpapers["group:production"] {
		t.Fatalf("active host wallpaper path = %q", got)
	}
	if got := terminalPixel(); got.A != 255 || got == rgbaColor(base.Island) {
		t.Fatalf("wallpaper/terminal composition = %v", got)
	}
	if got := tt.Image().RGBAAt(480, 44); got != (color.RGBA{0xda, 0x56, 0x37, 255}) {
		t.Fatalf("expected the server-group stripe at the session island's top, got %v", got)
	}

	texel := terminalPixel()
	cfg.GlassIsland = false
	c.SetBackdropConfig(cfg)
	tt.Frame()
	tt.Advance(theme.DurSurface + time.Millisecond)
	if terminalPixel() == texel {
		t.Fatal("switching Glass off did not change the visible terminal backdrop")
	}

	term.Feed([]byte("\x1b]11;#113355\x07"))
	tt.Frame()
	if got := terminalPixel(); got != (color.RGBA{0x11, 0x33, 0x55, 255}) {
		t.Fatalf("OSC 11 background was obscured: %v", got)
	}
	term.Feed([]byte("\x1b]111\x07"))
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, ReduceTransparency: true})
	c.SetSystemAppearance(false, true)
	if got := terminalPixel(); got != rgbaColor(base.Island) || c.ResolvedVibrancy() != mygo.VibrancyNone {
		t.Fatalf("reduced-transparency terminal background = %v", got)
	}
	c.SetSystemAppearance(false, false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	c.SetBackdropConfig(theme.DefaultBackdropConfig())
	tt.Frame()
	tt.Advance(theme.DurSurface + time.Millisecond)
	if got := terminalPixel(); got != rgbaColor(base.Island) || tab.PrimaryTerminal() != term ||
		!strings.Contains(term.Text(), "kept across material changes") {
		t.Fatalf("switching to Solid altered the running terminal: color %v, output %q", got, term.Text())
	}
}

func TestBackdropWallpaperPainterFitsAndOpacity(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 4))
	red, green, black := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255}, color.RGBA{0, 0, 0, 255}
	for y := range 4 {
		for x := range 8 {
			col := red
			if x >= 4 {
				col = green
			}
			src.SetRGBA(x, y, col)
		}
	}
	packed := packWallpaperTiles(src)
	for _, tc := range []struct {
		name string
		fit  theme.WallpaperFit
		img  *image.RGBA
		a    float32
		want map[image.Point]color.RGBA
	}{
		{"cover", theme.FitCover, src, 1, map[image.Point]color.RGBA{{1, 1}: red, {62, 1}: green}},
		{"contain", theme.FitContain, src, 1, map[image.Point]color.RGBA{{1, 1}: black, {2, 32}: red, {61, 32}: green}},
		{"tile", theme.FitTile, packed, 1, map[image.Point]color.RGBA{{1, 10}: red, {6, 10}: green, {9, 10}: red}},
		{"opacity", theme.FitCover, src, 0.5, map[image.Point]color.RGBA{{1, 1}: {128, 0, 0, 255}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bitmap := wallpaperImage{bitmap: ui.NewBitmap(tc.img), size: tc.img.Bounds().Size()}
			view := ui.NewTester(func(u *ui.Context) {
				ui.Box(u.Key("picture")).Fill().Background(ui.RGB(0, 0, 0)).Draw(func(p *ui.Painter, r ui.Rect) {
					paintWallpaper(p, r, bitmap, tc.fit, tc.a)
				})
			}, 64, 64)
			got := view.Image()
			for pt, want := range tc.want {
				if col := got.RGBAAt(pt.X, pt.Y); col != want {
					t.Errorf("pixel %v = %v, want %v", pt, col, want)
				}
			}
		})
	}
}

func TestBackdropWallpaperPaintOrder(t *testing.T) {
	photo := ui.RGB(228, 146, 57)
	foreground := ui.RGB(40, 165, 199)
	src := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := range 4 {
		for x := range 8 {
			src.SetRGBA(x, y, rgbaColor(photo))
		}
	}
	wallpaper := wallpaperImage{bitmap: ui.NewBitmap(src), size: src.Bounds().Size()}
	for _, tc := range []struct {
		name                            string
		base                            theme.Palette
		fit                             theme.WallpaperFit
		opacity, dim, chassis, wantTint float32
	}{
		{"full cover", theme.DarkPalette(), theme.FitCover, 1, 0, 0, 0},
		{"contain letterbox", theme.DarkPalette(), theme.FitContain, 1, 0.24, 0.04, 0},
		{"faded light wallpaper", theme.LightPalette(), theme.FitCover, 0.64, 0.22, 0.95, 0.10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := (theme.BackdropConfig{
				Mode: theme.BackdropWallpaper, WallpaperFit: tc.fit,
				WallpaperOpacity: tc.opacity, WallpaperDim: tc.dim,
				ChassisOpacity: tc.chassis, ChassisOpacitySet: true,
			}).Normalized()
			b := windowBackdrop{cfg: cfg, wallpaper: true, image: wallpaper}
			p := tc.base.WithSurfaceOpacity(cfg.ChassisOpacity, cfg.IslandOpacity, b.active())
			if b.rootColor(tc.base, p) != ui.Transparent || b.innerSurface(p) != ui.Transparent {
				t.Fatal("loaded wallpaper should have clear root and nested surfaces")
			}
			clicks := 0
			tt := ui.NewTester(func(u *ui.Context) {
				u.Root().Background(ui.Transparent)
				ui.Column(u).Fill().Background(b.rootColor(tc.base, p)).Children(func() {
					b.renderWallpaper(u, p)
					ui.Box(u).Size(16, 16).Background(foreground).OnClick(func() { clicks++ })
				})
			}, 64, 64)
			dim := ui.RGB(0, 0, 0)
			if !p.Dark {
				dim = ui.RGB(255, 255, 255)
			}
			overlay := func(c ui.Color) ui.Color {
				return tc.base.Chassis.Alpha(tc.wantTint).Over(dim.Alpha(tc.dim).Over(c))
			}
			shot := tt.Image()
			samples := map[image.Point]ui.Color{
				{8, 8}:   foreground,
				{32, 32}: overlay(photo.Alpha(tc.opacity).Over(tc.base.Chassis)),
			}
			if tc.fit == theme.FitContain {
				samples[image.Pt(32, 4)] = overlay(tc.base.Chassis)
			}
			for at, want := range samples {
				got := shot.RGBAAt(at.X, at.Y)
				if got.A != 255 || absPixelDelta(got.R, want.R) > 2 ||
					absPixelDelta(got.G, want.G) > 2 || absPixelDelta(got.B, want.B) > 2 {
					t.Errorf("pixel %v = %v, want %v", at, got, want)
				}
			}
			tt.ClickAt(8, 8)
			if clicks != 1 {
				t.Fatalf("background intercepted a foreground click: %d clicks", clicks)
			}
		})
	}
}

func absPixelDelta(got, want uint8) int { return max(int(got)-int(want), int(want)-int(got)) }

func TestBackdropNativeIslandKeepsMaterialVisible(t *testing.T) {
	base := theme.DarkPalette()
	for _, alpha := range []float32{0.08, 0} {
		cfg := (theme.BackdropConfig{Mode: theme.BackdropMica, ChassisOpacity: alpha, ChassisOpacitySet: true}).Normalized()
		b := windowBackdrop{cfg: cfg, blur: true}
		p := base.WithSurfaceOpacity(cfg.ChassisOpacity, cfg.IslandOpacity, b.active())
		tt := ui.NewTester(func(u *ui.Context) {
			u.Root().Background(ui.Transparent)
			ui.Column(u).Fill().Background(b.rootColor(base, p)).Padding(12).Children(func() {
				b.island(u, p, false).Children(func() {
					ui.Box(u).Fill().Background(b.innerSurface(p))
				})
			})
		}, 100, 100)
		shot := tt.Image()
		if got := shot.RGBAAt(4, 50).A; got != p.Chassis.A {
			t.Errorf("chassis alpha = %d, want %d", got, p.Chassis.A)
		}
		expected := ui.RGBA(0, 0, 0, cfg.IslandOpacity+(1-cfg.IslandOpacity)*alpha).A
		if got := shot.RGBAAt(50, 50).A; absPixelDelta(got, expected) > 1 {
			t.Errorf("island alpha over %.2f chassis = %d, want %d (one island tint)", alpha, got, expected)
		}
	}
	loading := windowBackdrop{wallpaper: true}
	if loading.active() || loading.rootColor(base, base) != base.Chassis || loading.innerSurface(base) != base.Island {
		t.Fatal("an unready wallpaper should keep the solid workspace")
	}
}

func TestBackdropSettingsExposeWallpaperAndTransparency(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	c.OpenSettings()
	c.SettingsQuery = "壁纸"
	tt := ui.NewTesterWith(c.View, 1220, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickSettingsControl(t, tt, "壁纸")
	cfg := c.backdropConfig()
	if cfg.Mode != theme.BackdropWallpaper || cfg.WallpaperPath != theme.DefaultWallpaperPresetID ||
		!cfg.GlassIsland || cfg.WallpaperBlur != 14 || cfg.WallpaperDim != 0.20 || !tt.HasText("选择壁纸…") {
		t.Fatalf("the wallpaper action was not exposed after choosing the mode: %v", tt.Texts())
	}
	if err := tt.Click("深海暮蓝"); err != nil || c.backdropConfig().WallpaperPath != "preset://deep-fjord" {
		t.Fatalf("the preset swatch did not select the wallpaper: %v", err)
	}
	slider, ok := tt.AccessByRole(ui.RoleSlider, "外壳透明度")
	if !ok || slider.Offscreen {
		t.Fatal("wallpaper mode should expose the chassis transparency slider")
	}
	r := slider.Bounds
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if c.backdropConfig().ChassisOpacity == 0.20 {
		t.Fatal("chassis slider did not commit its new value")
	}
	clickSettingsControl(t, tt, "清除壁纸")
	if c.backdropConfig().WallpaperPath != "" || !tt.HasText("未选择壁纸") {
		t.Fatal("the clear action should unset the wallpaper without changing the material")
	}
	clickSettingsControl(t, tt, "纯色")
	if c.backdropConfig().Mode != theme.BackdropSolid || tt.HasText("选择壁纸…") {
		t.Fatal("Solid settings retained wallpaper-only controls")
	}
}

func TestBackdropPreviewReturnsToTheSettingsSection(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	c.OpenSettings()
	c.SettingsQuery = "壁纸"
	tt := ui.NewTesterWith(c.View, 420, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickSettingsControl(t, tt, "透视预览")
	if !c.backdropPreviewActive() || !tt.HasText("透视预览模式：当前窗口材质为 纯色") {
		t.Fatal("the settings preview did not expose the current material")
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, "设置"); ok {
		t.Fatal("the live backdrop should not be obscured by the settings dialog")
	}
	clickSettingsControl(t, tt, "返回设置")
	if !c.SettingsOpen || c.BackdropPreview || c.SettingsQuery != "壁纸" || !tt.HasText("窗口材质与背景") {
		t.Fatal("returning should restore the same material section")
	}
}

func TestBackdropNativeMaterialCanPrepareWallpaperWithoutSwitchingMode(t *testing.T) {
	if !theme.IsWindowBlur(theme.BackdropAuto, runtime.GOOS) {
		t.Skip("native window materials are unavailable on this platform")
	}
	c := newBackdropTestController(t, t.TempDir())
	c.OpenSettings()
	c.SettingsQuery = "壁纸"
	tt := ui.NewTesterWith(c.View, 1220, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickSettingsControl(t, tt, "自动")
	if !tt.HasText("选择壁纸…") || !tt.HasText("壁纸模糊强度") || !tt.HasText("遮罩强度") {
		t.Fatal("the material section did not expose the saved wallpaper controls")
	}
	clickSettingsControl(t, tt, "深海暮蓝")
	if cfg := c.backdropConfig(); cfg.Mode != theme.BackdropAuto || cfg.WallpaperPath != "preset://deep-fjord" {
		t.Fatalf("preparing the wallpaper changed the active material: %+v", cfg)
	}
}

func TestBackdropPresetLoadsThroughWallpaperSlot(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	posted := make(chan func(), 8)
	c.postUITest = func(fn func()) { posted <- fn }
	c.setBackdropMode(theme.BackdropWallpaper)
	tt := ui.NewTester(c.View, 1000, 660)
	req := wallpaperRequest{path: theme.DefaultWallpaperPresetID, blur: 14}
	for i, slot := range []*wallpaperSlot{&c.wallpaper, &c.wallpaperPreview} {
		if i == 1 {
			c.wallpaperFor(slot, req, nil)
		}
		waitBackdropActions(t, posted, func() bool { return slot.ready.request == req })
		if ready := slot.ready; ready.err != nil || ready.bitmap == nil || ready.size != image.Pt(2560, 1440) {
			t.Fatalf("preset did not load: %+v", ready)
		}
	}
	if c.wallpaper.ready.bitmap != c.wallpaperPreview.ready.bitmap {
		t.Fatal("the preview and the window decoded separate copies of the same preset")
	}
	tt.Frame()
	tt.Advance(theme.DurSurface + time.Millisecond)
	shot := tt.Image()
	if got, other := shot.RGBAAt(3, 5), shot.RGBAAt(830, 5); got == rgbaColor(c.workspacePalette(true).Chassis) || got == other {
		t.Fatalf("the loaded preset wasn't painted behind the title bar: %v and %v", got, other)
	}
}

func TestBackdropTerminalOpacityInDetachedAndDualViews(t *testing.T) {
	if !theme.IsWindowBlur(theme.BackdropAuto, runtime.GOOS) {
		t.Skip("native window materials are unavailable on this platform")
	}
	c := newBackdropTestController(t, t.TempDir())
	left, right, _ := dualTestTabs()
	c.Sessions, c.ActiveTabIdx, c.StageMode, c.ShowWing = []*SessionTab{left, right}, 1, 0, false
	c.SplitSessionMode, c.SplitRightSessionID = true, right.ID
	c.SetBackdropConfig(theme.BackdropConfig{
		Mode: theme.BackdropAuto, TerminalOpacity: 0.20, IslandOpacity: 0.86, ChassisOpacitySet: true,
	})
	for _, tc := range []struct {
		name   string
		view   func(*ui.Context)
		points []image.Point
	}{
		{"dual", c.View, []image.Point{{300, 360}, {900, 360}}},
		{"detached", func(u *ui.Context) { c.renderDetachedWindowView(u, left) }, []image.Point{{600, 360}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTesterWith(tc.view, 1200, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tt.SetVibrancy(true)
			tt.Advance(theme.DurSurface + time.Millisecond)
			shot := tt.Image()
			for _, pt := range tc.points {
				if got := shot.RGBAAt(pt.X, pt.Y).A; absPixelDelta(got, 51) > 1 {
					t.Errorf("terminal alpha at %v = %d, want 51 (20%%)", pt, got)
				}
			}
		})
	}
}

func TestFocusModeShortcutAndExitKeepSidebarPreference(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	tab := newBackdropTestTerminal(t, c)
	c.Sessions, c.ActiveTabIdx, c.StageMode = []*SessionTab{tab}, 1, 0
	tt := ui.NewTesterWith(c.View, 1220, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	assertFocused := func(want bool) {
		t.Helper()
		tt.Frame()
		if c.FocusMode != want || !c.ShowWing || tt.HasText("工作台") == want ||
			tt.HasText("服务器信息") == want || tt.HasText("退出专注") != want {
			t.Fatalf("focused=%v wing=%v; wanted focus %v: %v", c.FocusMode, c.ShowWing, want, tt.Texts())
		}
	}
	assertFocused(false)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyZ)
	assertFocused(true)
	tt.KeyRepeat(ui.Ctrl|ui.Shift, ui.KeyZ)
	assertFocused(true)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyZ)
	assertFocused(false)
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyZ)
	assertFocused(true)
	tt.Key(0, ui.KeyEscape)
	assertFocused(false)
	if err := tt.Click("专注模式"); err != nil {
		t.Fatal(err)
	}
	assertFocused(true)
	if err := tt.Click("退出专注模式"); err != nil {
		t.Fatal(err)
	}
	assertFocused(false)
}

func TestTransferWakeLockFollowsPreferenceAndShutsDown(t *testing.T) {
	c := newBackdropTestController(t, t.TempDir())
	c.setKeepAwakeOnTransfer(false)
	c.acquireTransferWakeLock()()
	if c.KeepAwake.Count() != 0 {
		t.Fatal("disabled transfers held a wake lock")
	}
	c.setKeepAwakeOnTransfer(true)
	upload, download := c.acquireTransferWakeLock(), c.acquireTransferWakeLock()
	if got := c.KeepAwake.Count(); got != 2 {
		t.Fatalf("concurrent transfers hold %d wake references, want 2", got)
	}
	upload()
	upload()
	if got := c.KeepAwake.Count(); got != 1 {
		t.Fatalf("releasing one transfer twice left %d references, want 1", got)
	}
	c.Close()
	download()
	c.acquireTransferWakeLock()()
	if c.KeepAwake.Active() {
		t.Fatal("a transfer outlived shutdown's wake-lock cleanup")
	}
}

func TestWorkspaceSnapshotRestoresLocalAndSavedRemotePanes(t *testing.T) {
	ctx := context.Background()
	dir, localCWD := t.TempDir(), t.TempDir()
	c := newBackdropTestController(t, dir)
	cn := startBackdropLoopback(t, c)
	remote := &SessionTab{ID: "remote", ConnCfg: cn, LocalCWD: localCWD, RemoteCWD: "/", restorePanes: 3}
	local := &SessionTab{ID: "local", IsLocal: true, LocalCWD: localCWD, RemoteCWD: localCWD}
	local.RootPane = NewLeafPane("local-1", nil, nil)
	addRestoredPane(local.RootPane, NewLeafPane("local-2", nil, nil))
	c.Sessions = []*SessionTab{local, {ID: "deleted", ConnCfg: core.Connection{ID: "deleted"}}, remote}
	c.ShowWing, c.SftpRightSide, c.ActiveTabIdx, c.StageMode = false, true, 3, 0
	c.Prefs.RestoreTabsOnLaunch = true
	c.SavePrefsAsync()
	c.SaveWorkspaceSnapshotAsync()
	c.Close()

	reopened := newBackdropTestController(t, dir)
	snap, ok, err := reopened.Store.LoadWorkspaceSnapshot(ctx)
	if err != nil || !ok || !reopened.Prefs.RestoreTabsOnLaunch || len(snap.Tabs) != 3 ||
		snap.ActiveTabIdx != 3 || snap.ShowWing || !snap.SftpRightSide || snap.Tabs[0].PaneCount != 2 {
		t.Fatalf("unexpected saved snapshot: %+v; found=%v, %v", snap, ok, err)
	}
	posted := make(chan func(), 128)
	reopened.postUITest = func(fn func()) { posted <- fn }
	reopened.RestoreWorkspaceTabs()
	waitBackdropActions(t, posted, func() bool {
		return len(reopened.Sessions) == 2 && reopened.Sessions[1].State != SessionConnecting && !reopened.Sessions[1].remoteFilePane.loading
	})
	gotLocal, gotRemote := reopened.Sessions[0], reopened.ActiveSession()
	if !gotLocal.IsLocal || gotLocal.LocalCWD != localCWD || gotLocal.RemoteCWD != localCWD || gotLocal.RootPane.LeafCount() != 2 {
		t.Fatalf("local snapshot was not restored: %s / %s, %d panes", gotLocal.LocalCWD, gotLocal.RemoteCWD, gotLocal.RootPane.LeafCount())
	}
	if gotRemote != reopened.Sessions[1] || gotRemote.ConnCfg.ID != cn.ID || gotRemote.State != SessionConnected ||
		gotRemote.RemoteCWD != "/" || gotRemote.LocalCWD != localCWD || gotRemote.RootPane.LeafCount() != 3 || gotRemote.SFTPSvc == nil ||
		reopened.ShowWing || !reopened.SftpRightSide || reopened.StageMode != 0 {
		t.Fatalf("remote snapshot was not restored: active=%d, state=%v / %s, %d panes", reopened.ActiveTabIdx,
			reopened.Sessions[1].State, reopened.Sessions[1].ErrorMsg, reopened.Sessions[1].RootPane.LeafCount())
	}
	reopened.CloseTabForce(2)
	reopened.CloseTabForce(1)
	reopened.Close()
	empty := newBackdropTestController(t, dir)
	snap, ok, err = empty.Store.LoadWorkspaceSnapshot(ctx)
	if err != nil || !ok || len(snap.Tabs) != 0 || snap.ActiveTabIdx != 0 {
		t.Fatalf("closing the last tab retained stale sessions: %+v; %v", snap, err)
	}
}

func newBackdropTestController(t *testing.T, dir string) *Controller {
	t.Helper()
	c, err := NewController(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func newBackdropTestTerminal(t *testing.T, c *Controller) *SessionTab {
	t.Helper()
	in, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	tab := &SessionTab{ID: "material-test-session", Title: "主题测试终端", State: SessionConnected}
	term, err := terminal.New(c.buildTerminalOptions(tab, in, ""))
	if err != nil {
		_ = in.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	tab.Term, tab.ActivePaneID = term, "material-test-pane"
	tab.RootPane = NewLeafPane(tab.ActivePaneID, term, nil)
	return tab
}

func backdropTestPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := range 80 {
		for x := range 120 {
			img.SetRGBA(x, y, color.RGBA{uint8(35 + x), uint8(150 + y), 160, 255})
		}
	}
	path := filepath.Join(t.TempDir(), "material.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := png.Encode(f, img)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("write wallpaper: %v, close: %v", writeErr, closeErr)
	}
	return path
}

func rgbaColor(c ui.Color) color.RGBA { return color.RGBA{c.R, c.G, c.B, c.A} }

func waitBackdropActions(t *testing.T, posted <-chan func(), ready func() bool) {
	t.Helper()
	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	for !ready() {
		select {
		case fn := <-posted:
			fn()
		case <-timeout.C:
			t.Fatal("background work did not reach the UI")
		}
	}
}

func startBackdropLoopback(t *testing.T, c *Controller) core.Connection {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	server := &gossh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go serveIndependentTestConnection(raw, server, &independentSSHFixture{})
		}
	}()
	ctx := context.Background()
	pub := signer.PublicKey()
	if err := c.Store.UpsertKnownHost(ctx, core.KnownHostRecord{
		HostPort: listener.Addr().String(), KeyType: pub.Type(), FingerprintSHA256: gossh.FingerprintSHA256(pub),
		PublicKeyBase64: base64.StdEncoding.EncodeToString(pub.Marshal()),
	}); err != nil {
		t.Fatal(err)
	}
	cn, err := c.Store.SaveConnection(ctx, core.Connection{
		Name: "恢复测试", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Username: "fixture",
		AuthType: core.AuthPassword, InitialDir: "/original",
	})
	if err != nil {
		t.Fatal(err)
	}
	return cn
}
