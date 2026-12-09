package theme

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// BackdropMode is the saved background material for the workbench.
type BackdropMode string

const (
	BackdropSolid            BackdropMode = "solid"
	BackdropAuto             BackdropMode = "auto"
	BackdropMica             BackdropMode = "mica"
	BackdropMicaAlt          BackdropMode = "mica-alt"
	BackdropAcrylic          BackdropMode = "acrylic"
	BackdropMacUnderWindow   BackdropMode = "mac-under-window"
	BackdropMacSidebar       BackdropMode = "mac-sidebar"
	BackdropMacHUD           BackdropMode = "mac-hud"
	BackdropLiquidGlass      BackdropMode = "liquid-glass"
	BackdropLiquidGlassClear BackdropMode = "liquid-glass-clear"
	BackdropWallpaper        BackdropMode = "wallpaper"
)

// BackdropOption describes a material offered in appearance settings.
type BackdropOption struct {
	Mode        BackdropMode
	Label       string
	Description string
}

// NormalizeBackdrop uses the opaque workbench for an absent or unknown mode.
func NormalizeBackdrop(mode BackdropMode) BackdropMode {
	switch mode {
	case BackdropSolid, BackdropAuto, BackdropMica, BackdropMicaAlt, BackdropAcrylic,
		BackdropMacUnderWindow, BackdropMacSidebar, BackdropMacHUD,
		BackdropLiquidGlass, BackdropLiquidGlassClear, BackdropWallpaper:
		return mode
	default:
		return BackdropSolid
	}
}

// SupportedBackdropsForOS lists the workbench materials in picker order.
// A Windows host offers native materials once its build supports them.
func SupportedBackdropsForOS(goos string) []BackdropOption {
	options := []BackdropOption{{BackdropSolid, "纯色", "不透明的工作台配色"}}
	platform := backdropPlatform(goos)
	if platform == "windows" {
		options = append(options, BackdropOption{BackdropAuto, "自动", "使用 Acrylic 虚化窗口后方内容"})
	} else if platform == "darwin" {
		options = append(options, BackdropOption{BackdropAuto, "自动", "按平台选择窗口材质"})
	}
	switch platform {
	case "windows":
		options = append(options,
			BackdropOption{BackdropMica, "Mica", "淡染桌面壁纸色调"},
			BackdropOption{BackdropMicaAlt, "Mica Alt", "更明显的桌面壁纸色调"},
			BackdropOption{BackdropAcrylic, "Acrylic", "虚化窗口后方内容"},
		)
	case "darwin":
		options = append(options,
			BackdropOption{BackdropMacUnderWindow, "窗口底层", "柔化窗口后方内容"},
			BackdropOption{BackdropMacSidebar, "侧栏", "随明暗外观调整的半透明底色"},
			BackdropOption{BackdropMacHUD, "HUD", "深色半透明底色"},
			BackdropOption{BackdropLiquidGlass, "液态玻璃", "磨砂底色与折射边缘"},
			BackdropOption{BackdropLiquidGlassClear, "透明液态玻璃", "更多透出窗口后方内容"},
		)
	}
	return append(options, BackdropOption{BackdropWallpaper, "壁纸", "使用内置壁纸或本机图片"})
}

// ResolveVibrancy picks a native window material. Windows Auto uses live
// Acrylic blur; on macOS MyGo resolves the Glass modes to Popover and HUD
// respectively before version 26.
func ResolveVibrancy(mode BackdropMode, goos string) mygo.Vibrancy {
	switch backdropPlatform(goos) {
	case "windows":
		switch mode {
		case BackdropMicaAlt:
			return mygo.VibrancyTabbed
		case BackdropMica:
			return mygo.VibrancyMica
		case BackdropAuto, BackdropAcrylic, BackdropLiquidGlass, BackdropLiquidGlassClear:
			return mygo.VibrancyAcrylic
		}
	case "darwin":
		switch mode {
		case BackdropAuto, BackdropMacUnderWindow:
			return mygo.VibrancyUnderWindow
		case BackdropMacSidebar:
			return mygo.VibrancySidebar
		case BackdropMacHUD:
			return mygo.VibrancyHUD
		case BackdropLiquidGlass:
			return mygo.VibrancyGlass
		case BackdropLiquidGlassClear:
			return mygo.VibrancyGlassClear
		}
	}
	return mygo.VibrancyNone
}

// IsWindowBlur reports whether the mode resolves to a native window material.
func IsWindowBlur(mode BackdropMode, goos string) bool {
	return ResolveVibrancy(mode, goos) != mygo.VibrancyNone
}

func backdropPlatform(goos string) string {
	if goos == "windows" && !windowsBackdropsAvailable {
		return ""
	}
	return goos
}

// Probe before the UI starts. A cross-platform Windows catalog refers to
// a Windows version that supports native backdrops.
var windowsBackdropsAvailable = runtime.GOOS != "windows" || probeWindowsBackdrops()

func probeWindowsBackdrops() bool {
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return false
	}
	// Read the OS build from a system PE resource. This also works with
	// CGO disabled and keeps platform-specific imports out of this file.
	dll, err := pe.Open(filepath.Join(root, "System32", "ntdll.dll"))
	if err != nil {
		return false
	}
	defer dll.Close()
	section := dll.Section(".rsrc")
	if section == nil {
		return false
	}
	data, err := section.Data()
	return err == nil && windowsResourceSupportsBackdrops(data)
}

const windowsVersionInfoKey = "V\x00S\x00_\x00V\x00E\x00R\x00S\x00I\x00O\x00N\x00_\x00I\x00N\x00F\x00O\x00\x00\x00"

func windowsResourceSupportsBackdrops(data []byte) bool {
	key := bytes.Index(data, []byte(windowsVersionInfoKey))
	if key < 0 {
		return false
	}
	// VS_FIXEDFILEINFO follows the UTF-16 key at the next DWORD boundary.
	value := (key + len(windowsVersionInfoKey) + 3) &^ 3
	if len(data)-value < 16 || binary.LittleEndian.Uint32(data[value:]) != 0xFEEF04BD {
		return false
	}
	major := binary.LittleEndian.Uint32(data[value+8:]) >> 16
	build := binary.LittleEndian.Uint32(data[value+12:]) >> 16
	// MyGo uses DWMWA_SYSTEMBACKDROP_TYPE, available from Windows 11 22H2.
	return major > 10 || major == 10 && build >= 22621
}

// WallpaperFit controls how the image is placed behind the workbench.
type WallpaperFit string

const (
	FitCover   WallpaperFit = "cover"
	FitContain WallpaperFit = "contain"
	FitTile    WallpaperFit = "tile"
)

// BackdropConfig stores the material and wallpaper settings for AppPreferences.
type BackdropConfig struct {
	Mode              BackdropMode      `json:"mode"`
	WallpaperPath     string            `json:"wallpaper_path,omitempty"`
	WallpaperFit      WallpaperFit      `json:"wallpaper_fit"`
	WallpaperBlur     float32           `json:"wallpaper_blur"` // DIP
	WallpaperDim      float32           `json:"wallpaper_dim"`
	WallpaperOpacity  float32           `json:"wallpaper_opacity"`
	ChassisOpacity    float32           `json:"chassis_opacity"`
	ChassisOpacitySet bool              `json:"chassis_opacity_set,omitempty"` // Distinguishes fully clear from a legacy unset opacity.
	IslandOpacity     float32           `json:"island_opacity"`
	TerminalOpacity   float32           `json:"terminal_opacity"`
	GlassIsland       bool              `json:"glass_island"` // Enables the glass plugin over wallpaper.
	HostWallpapers    map[string]string `json:"host_wallpapers,omitempty"`
	HostBannerColors  map[string]string `json:"host_banner_colors,omitempty"`
}

const (
	maxWallpaperBlur   = 36
	minChassisOpacity  = 0.0
	minIslandOpacity   = 0.12
	minTerminalOpacity = 0.20
)

// DefaultBackdropConfig starts the workbench in its opaque mode.
func DefaultBackdropConfig() BackdropConfig {
	return (BackdropConfig{}).Normalized()
}

// Normalized clamps settings for rendering and fills unset material defaults.
// Saved opacity preferences survive mode changes, including a fully clear chassis.
func (cfg BackdropConfig) Normalized() BackdropConfig {
	cfg.Mode = NormalizeBackdrop(cfg.Mode)
	switch cfg.WallpaperFit {
	case FitCover, FitContain, FitTile:
	default:
		cfg.WallpaperFit = FitCover
	}
	chassis, island := float32(0.08), float32(0.58)
	switch cfg.Mode {
	case BackdropSolid:
		// Solid doesn't paint translucent surfaces. Keep unset values so
		// choosing the first material picks its own defaults.
		chassis, island = 0, 0
	case BackdropWallpaper:
		chassis, island = 0.20, 0.62
	}
	opacity := func(value, lo, fallback float32) float32 {
		if value == 0 {
			return fallback
		}
		return clampBackdropValue(value, lo, 1, fallback)
	}
	cfg.WallpaperBlur = clampBackdropValue(cfg.WallpaperBlur, 0, maxWallpaperBlur, 0)
	cfg.WallpaperDim = clampBackdropValue(cfg.WallpaperDim, 0, 0.90, 0)
	cfg.WallpaperOpacity = opacity(cfg.WallpaperOpacity, 0.10, 1)
	// Preserve a clamped zero across successive normalizations.
	if cfg.ChassisOpacity < minChassisOpacity {
		cfg.ChassisOpacitySet = true
	}
	if cfg.ChassisOpacity == 0 && !cfg.ChassisOpacitySet {
		cfg.ChassisOpacity = chassis
	}
	cfg.ChassisOpacity = clampBackdropValue(cfg.ChassisOpacity, minChassisOpacity, 1, chassis)
	cfg.IslandOpacity = opacity(cfg.IslandOpacity, minIslandOpacity, island)
	cfg.TerminalOpacity = opacity(cfg.TerminalOpacity, minTerminalOpacity, 0.64)
	return cfg
}

func clampBackdropValue(value, lo, hi, nanDefault float32) float32 {
	if value != value { // NaN
		return nanDefault
	}
	return min(max(value, lo), hi)
}

// WithSurfaceOpacity adjusts the chassis and island surfaces in active
// materials. It leaves text, controls and semantic accents at their base colors.
func (p Palette) WithSurfaceOpacity(chassisAlpha, islandAlpha float32, active bool) Palette {
	if !active {
		return p
	}
	chassisAlpha = clampBackdropValue(chassisAlpha, minChassisOpacity, 1, 1)
	islandAlpha = clampBackdropValue(islandAlpha, minIslandOpacity, 1, 1)
	p.Chassis = surfaceAlpha(p.Chassis, chassisAlpha)
	p.Island = surfaceAlpha(p.Island, islandAlpha)
	p.SubSheet = surfaceAlpha(p.SubSheet, islandAlpha*0.72)
	p.Dock = surfaceAlpha(p.Dock, min(0.92, islandAlpha+0.14))
	translucency := 1 - islandAlpha
	p.BorderIsland = surfaceAlpha(p.BorderIsland, min(1, float32(p.BorderIsland.A)/255+0.22*translucency))
	p.BorderSubtle = surfaceAlpha(p.BorderSubtle, min(1, float32(p.BorderSubtle.A)/255+0.12*translucency))
	return p
}

func surfaceAlpha(color ui.Color, alpha float32) ui.Color {
	color.A = uint8(alpha*255 + 0.5)
	return color
}

var (
	IconImage    = svg(`<rect x="3" y="3" width="18" height="18" rx="2.5"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m3 17 5-5 4 4 3-3 6 6"/>`)
	IconLayers   = svg(`<path d="m12 3 9 5-9 5-9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 16 9 5 9-5"/>`)
	IconFocus    = svg(`<path d="M8 3H5a2 2 0 0 0-2 2v3m13-5h3a2 2 0 0 1 2 2v3m0 8v3a2 2 0 0 1-2 2h-3m-8 0H5a2 2 0 0 1-2-2v-3"/><circle cx="12" cy="12" r="3"/>`)
	IconImport   = svg(`<path d="M9 7V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2h-8a2 2 0 0 1-2-2v-2"/><path d="M3 12h12m-3-3 3 3-3 3"/>`)
	IconSparkles = svg(`<path d="m9 3 2 6 6 2-6 2-2 6-2-6-6-2 6-2Z"/><path d="M19 2v6m-3-3h6m-4 10v6m-3-3h6"/>`)
)
