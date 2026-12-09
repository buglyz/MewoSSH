package theme

import (
	"encoding/binary"
	"encoding/json"
	"image"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestSupportedBackdropsForOS(t *testing.T) {
	solidAndWallpaper := []BackdropMode{BackdropSolid, BackdropWallpaper}
	windows := []BackdropMode{BackdropSolid, BackdropAuto, BackdropMica, BackdropMicaAlt, BackdropAcrylic, BackdropWallpaper}
	if !windowsBackdropsAvailable {
		windows = solidAndWallpaper
	}
	for _, tt := range []struct {
		goos string
		want []BackdropMode
	}{
		{"windows", windows},
		{"darwin", []BackdropMode{BackdropSolid, BackdropAuto, BackdropMacUnderWindow, BackdropMacSidebar, BackdropMacHUD, BackdropLiquidGlass, BackdropLiquidGlassClear, BackdropWallpaper}},
		{"linux", solidAndWallpaper},
		{"freebsd", solidAndWallpaper},
	} {
		t.Run(tt.goos, func(t *testing.T) {
			var got []BackdropMode
			for _, option := range SupportedBackdropsForOS(tt.goos) {
				if option.Label == "" || option.Description == "" {
					t.Errorf("incomplete option: %+v", option)
				}
				got = append(got, option.Mode)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("modes = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveVibrancy(t *testing.T) {
	const none = mygo.VibrancyNone
	for _, tt := range []struct {
		mode    BackdropMode
		windows mygo.Vibrancy
		mac     mygo.Vibrancy
	}{
		{BackdropSolid, none, none},
		{BackdropAuto, mygo.VibrancyAcrylic, mygo.VibrancyUnderWindow},
		{BackdropMica, mygo.VibrancyMica, none},
		{BackdropMicaAlt, mygo.VibrancyTabbed, none},
		{BackdropAcrylic, mygo.VibrancyAcrylic, none},
		{BackdropMacUnderWindow, none, mygo.VibrancyUnderWindow},
		{BackdropMacSidebar, none, mygo.VibrancySidebar},
		{BackdropMacHUD, none, mygo.VibrancyHUD},
		{BackdropLiquidGlass, mygo.VibrancyAcrylic, mygo.VibrancyGlass},
		{BackdropLiquidGlassClear, mygo.VibrancyAcrylic, mygo.VibrancyGlassClear},
		{BackdropWallpaper, none, none},
		{"unknown", none, none},
	} {
		t.Run(string(tt.mode), func(t *testing.T) {
			windows := tt.windows
			if !windowsBackdropsAvailable {
				windows = none
			}
			for _, target := range []struct {
				goos string
				want mygo.Vibrancy
			}{{"windows", windows}, {"darwin", tt.mac}, {"linux", none}} {
				if got := ResolveVibrancy(tt.mode, target.goos); got != target.want {
					t.Errorf("ResolveVibrancy(%q, %q) = %q, want %q", tt.mode, target.goos, got, target.want)
				}
				if got := IsWindowBlur(tt.mode, target.goos); got != (target.want != none) {
					t.Errorf("IsWindowBlur(%q, %q) = %t", tt.mode, target.goos, got)
				}
			}
		})
	}
}

func TestWindowsBackdropBuildThreshold(t *testing.T) {
	for _, tt := range []struct {
		name         string
		major, build uint32
		want         bool
	}{
		{"Windows 10", 10, 19045, false},
		{"Windows 11 21H2", 10, 22000, false},
		{"Windows 11 22H2", 10, 22621, true},
		{"later Windows", 11, 1000, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var resource [92]byte
			copy(resource[6:], windowsVersionInfoKey)
			binary.LittleEndian.PutUint32(resource[40:], 0xFEEF04BD)
			binary.LittleEndian.PutUint32(resource[48:], tt.major<<16)
			binary.LittleEndian.PutUint32(resource[52:], tt.build<<16)
			if got := windowsResourceSupportsBackdrops(resource[:]); got != tt.want {
				t.Errorf("supports backdrops = %t, want %t", got, tt.want)
			}
			if windowsResourceSupportsBackdrops(resource[:48]) {
				t.Error("accepted a truncated version resource")
			}
		})
	}
}

func TestDefaultBackdropConfig(t *testing.T) {
	cfg := DefaultBackdropConfig()
	if cfg.Mode != BackdropSolid || cfg.WallpaperFit != FitCover ||
		cfg.WallpaperOpacity != 1 || cfg.TerminalOpacity != 0.64 || cfg.GlassIsland ||
		cfg.ChassisOpacity != 0 || cfg.ChassisOpacitySet || cfg.IslandOpacity != 0 {
		t.Errorf("unexpected workbench defaults: %+v", cfg)
	}
	for _, tt := range []struct {
		mode            BackdropMode
		chassis, island float32
	}{
		{BackdropAuto, 0.08, 0.58},
		{BackdropMica, 0.08, 0.58},
		{BackdropMacSidebar, 0.08, 0.58},
		{BackdropWallpaper, 0.20, 0.62},
	} {
		next := cfg
		next.Mode = tt.mode
		got := next.Normalized()
		if got.ChassisOpacity != tt.chassis || got.IslandOpacity != tt.island || got.TerminalOpacity != 0.64 {
			t.Errorf("%q opacity defaults = %g, %g, %g; want %g, %g, 0.64",
				tt.mode, got.ChassisOpacity, got.IslandOpacity, got.TerminalOpacity, tt.chassis, tt.island)
		}
	}
}

func TestBackdropConfigNormalized(t *testing.T) {
	cfg := BackdropConfig{
		Mode:             "unrecognized",
		WallpaperFit:     "stretch",
		WallpaperBlur:    float32(math.Inf(1)),
		WallpaperDim:     2,
		WallpaperOpacity: -1,
		ChassisOpacity:   float32(math.Inf(-1)),
		IslandOpacity:    -1,
		TerminalOpacity:  0.1,
	}
	got := cfg.Normalized()
	if got.Mode != BackdropSolid || got.WallpaperFit != FitCover ||
		got.WallpaperBlur != 36 || got.WallpaperDim != 0.90 || got.WallpaperOpacity != 0.10 ||
		got.ChassisOpacity != 0 || !got.ChassisOpacitySet || got.IslandOpacity != 0.12 || got.TerminalOpacity != 0.20 {
		t.Errorf("incorrect normalization: %+v", got)
	}
	if !reflect.DeepEqual(got, got.Normalized()) {
		t.Error("normalization should be idempotent")
	}
	wallpaper := (BackdropConfig{Mode: BackdropWallpaper, IslandOpacity: float32(math.NaN())}).Normalized()
	if wallpaper.IslandOpacity != 0.62 {
		t.Errorf("invalid wallpaper island opacity = %g, want mode default", wallpaper.IslandOpacity)
	}
}

func TestBackdropConfigClearChassisAndLegacyZero(t *testing.T) {
	const legacy = `{"mode":"mica","chassis_opacity":0}`
	var cfg BackdropConfig
	if err := json.Unmarshal([]byte(legacy), &cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Normalized(); got.ChassisOpacity != 0.08 || got.ChassisOpacitySet {
		t.Fatalf("legacy unset chassis opacity = %+v", got)
	}

	cfg.ChassisOpacitySet = true
	data, err := json.Marshal(cfg.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	var reloaded BackdropConfig
	if err := json.Unmarshal(data, &reloaded); err != nil {
		t.Fatal(err)
	}
	reloaded.Mode = BackdropWallpaper
	if got := reloaded.Normalized(); got.ChassisOpacity != 0 || !got.ChassisOpacitySet {
		t.Fatalf("explicit zero after JSON reload and mode change = %+v", got)
	}
}

func TestBackdropConfigJSONRoundTrip(t *testing.T) {
	want := BackdropConfig{
		Mode: BackdropWallpaper, WallpaperPath: "background.webp", WallpaperFit: FitTile,
		WallpaperBlur: 14.25, WallpaperDim: 0.25, WallpaperOpacity: 0.95,
		ChassisOpacity: 0.65, IslandOpacity: 0.75, TerminalOpacity: 0.90, GlassIsland: true,
		HostWallpapers:   map[string]string{"conn-1": "host.png"},
		HostBannerColors: map[string]string{"group:prod": "#B84236"},
	}
	data, err := json.Marshal(want.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	var got BackdropConfig
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}

func TestWallpaperPresetsUseTheBitmapCache(t *testing.T) {
	ids := []string{DefaultWallpaperPresetID, "preset://deep-fjord", "preset://amber-mist", "preset://obsidian-glow"}
	labels := []string{"极光青玉", "深海暮蓝", "暖雾琥珀", "曜石微光"}
	options := WallpaperPresets()
	if len(options) != len(ids) {
		t.Fatalf("got %d presets, want %d", len(options), len(ids))
	}
	for i, opt := range options {
		if opt.ID != ids[i] || opt.Label != labels[i] || opt.Swatch == nil {
			t.Fatalf("preset %d: %+v", i, opt)
		}
	}
	manager := NewWallpaperManager(t.TempDir())
	unblurred, size, err := manager.PresetBitmapFor(DefaultWallpaperPresetID, 0)
	if err != nil || unblurred == nil || size != image.Pt(2560, 1440) {
		t.Fatalf("generated image: %v, %v", size, err)
	}
	blurred, _, err := manager.PresetBitmapFor(DefaultWallpaperPresetID, 14)
	if err != nil || blurred == nil || blurred == unblurred {
		t.Fatalf("blur did not produce a separate bitmap: %v", err)
	}
	cached, _, err := manager.PresetBitmapFor(DefaultWallpaperPresetID, 14.4)
	if err != nil || cached != blurred {
		t.Fatalf("rounded blur cache miss: %v", err)
	}
	if _, _, err := manager.PresetBitmapFor("preset://unknown", 0); err == nil {
		t.Fatal("accepted an unknown preset")
	}
}

func TestWithSurfaceOpacity(t *testing.T) {
	for _, base := range []Palette{DarkPalette(), LightPalette()} {
		if got := base.WithSurfaceOpacity(0.42, 0.84, false); got != base {
			t.Errorf("inactive opacity changed palette (dark=%t)", base.Dark)
		}
		for _, tt := range []struct {
			chassis, island float32
			wantC, wantI    float32
		}{
			{0.08, 0.58, 0.08, 0.58},
			{0.20, 0.62, 0.20, 0.62},
			{0, 0.12, 0, 0.12},
			{-1, 2, 0, 1},
			{2, -1, 1, 0.12},
			{float32(math.NaN()), float32(math.Inf(1)), 1, 1},
		} {
			got := base.WithSurfaceOpacity(tt.chassis, tt.island, true)
			for _, surface := range []struct {
				name      string
				got, from ui.Color
				alpha     float32
			}{
				{"chassis", got.Chassis, base.Chassis, tt.wantC},
				{"island", got.Island, base.Island, tt.wantI},
				{"subsheet", got.SubSheet, base.SubSheet, tt.wantI * 0.72},
				{"dock", got.Dock, base.Dock, min(0.92, tt.wantI+0.14)},
			} {
				want := ui.RGBA(surface.from.R, surface.from.G, surface.from.B, surface.alpha)
				if surface.got != want {
					t.Errorf("%s (dark=%t) = %v, want %v", surface.name, base.Dark, surface.got, want)
				}
			}
			if tt.wantI < 1 && (got.BorderIsland.A <= base.BorderIsland.A || got.BorderSubtle.A <= base.BorderSubtle.A) {
				t.Errorf("rim visibility did not increase (dark=%t)", base.Dark)
			}
			got.Chassis, got.Island, got.SubSheet, got.Dock = base.Chassis, base.Island, base.SubSheet, base.Dock
			got.BorderIsland, got.BorderSubtle = base.BorderIsland, base.BorderSubtle
			if got != base {
				t.Errorf("text, accent, or another non-surface token changed (dark=%t)", base.Dark)
			}
		}
	}
}

func TestBackdropIconsRender(t *testing.T) {
	const size = 16
	icons := []*ui.SVG{IconImage, IconLayers, IconFocus, IconImport, IconSparkles}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Size(float32(size*len(icons)), size).Background(ui.RGB(0, 0, 0)).Children(func() {
			for _, icon := range icons {
				ui.Icon(c, icon).Size(size, size).TextColor(ui.RGB(255, 255, 255))
			}
		})
	}, size*len(icons), size)
	frame := tester.Image()
	for i := range icons {
		var lit int
		for x := i * size; x < (i+1)*size; x++ {
			for y := range size {
				if frame.RGBAAt(x, y).R > 127 {
					lit++
				}
			}
		}
		if lit < 8 || lit > size*size/2 {
			t.Errorf("icon %d painted %d stroke pixels", i, lit)
		}
	}
}
