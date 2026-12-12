package theme

import (
	"math"

	"github.com/egoist/mygo/ui"
)

const (
	PrimaryFont = "HarmonyOS Sans"
	UIFont      = "HarmonyOS Sans, HarmonyOS Sans SC, HarmonyOS Sans TC, PingFang SC, Microsoft YaHei UI, system-ui, -apple-system, sans-serif"
	MonoFont    = "HarmonyOS Sans, HarmonyOS Sans SC, JetBrains Mono, Cascadia Mono, Consolas, PingFang SC, Microsoft YaHei UI, monospace"

	RadiusSurface = 14
	RadiusGroup   = 8
)

type ColorScheme string

const (
	SchemeJade    ColorScheme = "jade"
	SchemeGlacier ColorScheme = "glacier"
	SchemeIris    ColorScheme = "iris"
	SchemeAmber   ColorScheme = "amber"
)

type FontChoice string

const (
	FontHarmony     FontChoice = "harmony"
	FontSystem      FontChoice = "system"
	FontCode        FontChoice = "code"
	FontCustomSans  FontChoice = "custom-sans"
	FontCustomSerif FontChoice = "custom-serif"
)

func (f FontChoice) Family() string {
	switch f {
	case FontSystem:
		return "system-ui, -apple-system, Segoe UI, PingFang SC, Microsoft YaHei UI, " + UIFont
	case FontCode:
		return "JetBrains Mono, " + UIFont
	default:
		return UIFont
	}
}

func (f FontChoice) CodeFamily() string {
	if f == FontHarmony || f != FontSystem && f != FontCode {
		return MonoFont
	}
	return f.Family()
}

func ContextMono(c *ui.Context) string {
	if f := c.Theme().Font; f != UIFont {
		return f
	}
	return MonoFont
}

// ContextMonoWithFontFamily uses a resolved code font stack independently of
// the UI font. An empty stack keeps the context's existing behavior.
func ContextMonoWithFontFamily(c *ui.Context, codeFamily string) string {
	if codeFamily != "" {
		return codeFamily
	}
	return ContextMono(c)
}

// Palette implements the "Monolithic Island & Recessed Chassis" visual system:
// Night = Warm Carbon-Titanium (#111113) + Obsidian Sheet (#18181B)
// Day   = Machined Warm Aluminum (#E4E2DC) + Acid-Free Proof Paper (#FAF9F5)
type Palette struct {
	Dark bool

	Chassis    ui.Color // Outer L-shaped recessed frame (titlebar + left tray, zero seam)
	Island     ui.Color // 14px floating main stage sheet (shared 1:1 with terminal & editor)
	SubSheet   ui.Color // Subtle tonal step for split SFTP pane (zero grid lines)
	Dock       ui.Color // Floating command capsule & elevated popovers
	Hover      ui.Color // Gentle hover wash
	TrayActive ui.Color // Selected session pill on the recessed tray
	RowSelect  ui.Color // Selected file/asset row on the island

	BorderIsland ui.Color // 1px crisp perimeter rim of the floating island
	BorderSubtle ui.Color // Hairline internal divider
	BorderStrong ui.Color // Focused input / floating popover rim

	TextPrimary   ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color // Lower emphasis text that remains legible on workbench surfaces.

	// High-contrast monochrome inverted primary CTA (Linear / Raycast style)
	InvertBg ui.Color
	InvertFg ui.Color

	// Strict semantic accents (< 3% screen budget)
	Vermilion     ui.Color // Braun/Leica Signal Vermilion: active tray tick & broadcast safety seal
	VermilionSoft ui.Color
	Live          ui.Color // Calm Jade-Mint: healthy SSH pulse, OSC-7 sync & micro-waveforms
	LiveSoft      ui.Color
	Accent        ui.Color
	AccentSoft    ui.Color
}

func DarkPalette() Palette {
	return Palette{
		Dark:          true,
		Chassis:       ui.Hex("#111113"),
		Island:        ui.Hex("#18181B"),
		SubSheet:      ui.Hex("#151518"),
		Dock:          ui.Hex("#212126"),
		Hover:         ui.RGBA(255, 255, 255, 0.048),
		TrayActive:    ui.RGBA(255, 255, 255, 0.068),
		RowSelect:     ui.RGBA(255, 255, 255, 0.062),
		BorderIsland:  ui.RGBA(255, 255, 255, 0.072),
		BorderSubtle:  ui.RGBA(255, 255, 255, 0.055),
		BorderStrong:  ui.RGBA(255, 255, 255, 0.14),
		TextPrimary:   ui.Hex("#F4F4F5"),
		TextSecondary: ui.Hex("#A1A1AA"),
		TextMuted:     ui.Hex("#9A9AA4"),
		InvertBg:      ui.Hex("#F4F4F5"),
		InvertFg:      ui.Hex("#111113"),
		Vermilion:     ui.Hex("#FF856A"),
		VermilionSoft: ui.RGBA(229, 77, 46, 0.14),
		Live:          ui.Hex("#2DD4BF"),
		LiveSoft:      ui.RGBA(45, 212, 191, 0.13),
		Accent:        ui.Hex("#2DD4BF"),
		AccentSoft:    ui.RGBA(45, 212, 191, 0.13),
	}
}

func LightPalette() Palette {
	return Palette{
		Dark:          false,
		Chassis:       ui.Hex("#E4E2DC"),
		Island:        ui.Hex("#FAF9F5"),
		SubSheet:      ui.Hex("#F2F0EA"),
		Dock:          ui.Hex("#FFFFFF"),
		Hover:         ui.RGBA(24, 24, 27, 0.048),
		TrayActive:    ui.RGBA(255, 255, 255, 0.68),
		RowSelect:     ui.RGBA(24, 24, 27, 0.055),
		BorderIsland:  ui.RGBA(24, 24, 27, 0.085),
		BorderSubtle:  ui.RGBA(24, 24, 27, 0.065),
		BorderStrong:  ui.RGBA(24, 24, 27, 0.16),
		TextPrimary:   ui.Hex("#18181B"),
		TextSecondary: ui.Hex("#52525B"),
		TextMuted:     ui.Hex("#575760"),
		InvertBg:      ui.Hex("#18181B"),
		InvertFg:      ui.Hex("#FAF9F5"),
		Vermilion:     ui.Hex("#A9321B"),
		VermilionSoft: ui.RGBA(217, 67, 38, 0.11),
		Live:          ui.Hex("#0D655D"),
		LiveSoft:      ui.RGBA(15, 118, 110, 0.11),
		Accent:        ui.Hex("#0D655D"),
		AccentSoft:    ui.RGBA(15, 118, 110, 0.11),
	}
}

func WorkspacePalette(dark bool, scheme ColorScheme) Palette {
	p := LightPalette()
	if dark {
		p = DarkPalette()
	}
	switch scheme {
	case SchemeGlacier:
		if dark {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#10141B"), ui.Hex("#171D27"), ui.Hex("#141923"), ui.Hex("#202A39"), ui.Hex("#8DC0FF")
		} else {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#DCE5EF"), ui.Hex("#F6FAFF"), ui.Hex("#EAF1F9"), ui.Hex("#FFFFFF"), ui.Hex("#285B9C")
		}
	case SchemeIris:
		if dark {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#15121B"), ui.Hex("#1D1925"), ui.Hex("#191521"), ui.Hex("#292336"), ui.Hex("#C9AAFF")
		} else {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#E6DFEE"), ui.Hex("#FBF8FF"), ui.Hex("#F0EBF8"), ui.Hex("#FFFFFF"), ui.Hex("#7045A7")
		}
	case SchemeAmber:
		if dark {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#181411"), ui.Hex("#211C18"), ui.Hex("#1B1713"), ui.Hex("#2E251D"), ui.Hex("#F2BD76")
		} else {
			p.Chassis, p.Island, p.SubSheet, p.Dock, p.Accent = ui.Hex("#EAE0D1"), ui.Hex("#FFFBF5"), ui.Hex("#F5EEE3"), ui.Hex("#FFFFFF"), ui.Hex("#8C4D15")
		}
	}
	return p.withAccentStates()
}

func (p Palette) withAccentStates() Palette {
	a := p.Accent
	p.AccentSoft = ui.RGBA(a.R, a.G, a.B, 0.14)
	p.RowSelect = p.AccentSoft
	p.TrayActive = ui.RGBA(a.R, a.G, a.B, 0.10)
	return p
}

// WithCustomAccent preserves the selected hue while adjusting its contrast on
// the palette's surfaces. The original color is kept in preferences so it can
// be rendered appropriately in both light and dark appearance.
func (p Palette) WithCustomAccent(color ui.Color) Palette {
	if color.A == 0 {
		return p
	}
	color = ui.RGB(color.R, color.G, color.B)
	bound, toward := luminance(p.Dock), ui.RGB(255, 255, 255)
	for _, surface := range []ui.Color{p.Chassis, p.Island, p.SubSheet} {
		if p.Dark {
			bound = max(bound, luminance(surface))
		} else {
			bound = min(bound, luminance(surface))
		}
	}
	if !p.Dark {
		toward = ui.RGB(0, 0, 0)
	}
	visible := func(c ui.Color) bool {
		l := luminance(c)
		if p.Dark {
			return (l+0.05)/(bound+0.05) >= 4.5
		}
		return (bound+0.05)/(l+0.05) >= 4.5
	}
	if !visible(color) {
		lo, hi := float32(0), float32(1)
		for range 9 {
			mid := (hi + lo) / 2
			if visible(color.Mix(toward, mid)) {
				hi = mid
			} else {
				lo = mid
			}
		}
		color = color.Mix(toward, hi)
	}
	p.Accent = color
	return p.withAccentStates()
}

func luminance(c ui.Color) float64 {
	linear := func(channel uint8) float64 {
		x := float64(channel) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

func Apply(c *ui.Context, dark bool) Palette {
	return ApplyWorkspace(c, dark, SchemeJade, FontHarmony)
}

func ApplyWorkspace(c *ui.Context, dark bool, scheme ColorScheme, font FontChoice) Palette {
	return ApplyPalette(c, WorkspacePalette(dark, scheme), font)
}

func ApplyPalette(c *ui.Context, p Palette, font FontChoice) Palette {
	return ApplyPaletteWithFontFamily(c, p, font.Family())
}

// ApplyPaletteWithFontFamily applies p with a resolved UI font stack.
// An empty stack uses the default UI font.
func ApplyPaletteWithFontFamily(c *ui.Context, p Palette, uiFamily string) Palette {
	base := ui.LightTheme()
	if p.Dark {
		base = ui.DarkTheme()
	}
	cp := *base.WithAccent(p.Accent)
	cp.Background = p.Island
	cp.Surface = p.SubSheet
	cp.Border = p.BorderSubtle
	cp.Text = p.TextPrimary
	cp.TextMuted = p.TextSecondary
	cp.SurfaceHover = p.Dock
	cp.SurfacePressed = p.RowSelect
	// Pick the stronger of black and white against the solid accent.
	if luminance(p.Accent) >= 0.179 {
		cp.AccentText = ui.RGB(0, 0, 0)
	} else {
		cp.AccentText = ui.RGB(255, 255, 255)
	}
	cp.Focus = p.Accent
	if uiFamily == "" {
		uiFamily = UIFont
	}
	cp.Font = uiFamily
	cp.FontSize = 13
	cp.Radius = 8
	cp.Spacing = 4
	c.SetTheme(&cp)
	return p
}

// Fine 1.45px stroke icons calibrated for 14-15px high-precision instrument UI.
func svg(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	IconGrid       = svg(`<rect width="7" height="7" x="3" y="3" rx="1.5"/><rect width="7" height="7" x="14" y="3" rx="1.5"/><rect width="7" height="7" x="14" y="14" rx="1.5"/><rect width="7" height="7" x="3" y="14" rx="1.5"/>`)
	IconTerminal   = svg(`<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>`)
	IconServer     = svg(`<rect width="20" height="8" x="2" y="2" rx="2"/><rect width="20" height="8" x="2" y="14" rx="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/>`)
	IconFolder     = svg(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	IconFolderUp   = svg(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/><path d="M12 10v6"/><path d="m9 13 3-3 3 3"/>`)
	IconFileCode   = svg(`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/><path d="m10 13-2 2 2 2"/><path d="m14 17 2-2-2-2"/>`)
	IconFile       = svg(`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/>`)
	IconFilter     = svg(`<path d="M3 6h18M6 12h12M9 18h6"/>`)
	IconSearch     = svg(`<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>`)
	IconPlus       = svg(`<path d="M5 12h14"/><path d="M12 5v14"/>`)
	IconClose      = svg(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	IconPause      = svg(`<rect x="14" y="4" width="4" height="16" rx="1"/><rect x="6" y="4" width="4" height="16" rx="1"/>`)
	IconUpload     = svg(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" x2="12" y1="3" y2="15"/>`)
	IconDownload   = svg(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/>`)
	IconRefresh    = svg(`<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>`)
	IconSidebar    = svg(`<rect width="18" height="18" x="3" y="3" rx="2.5"/><path d="M9 3v18"/>`)
	IconSplitRight = svg(`<rect width="18" height="18" x="3" y="3" rx="2.5"/><path d="M14 3v18"/>`)
	IconDockBottom = svg(`<rect width="18" height="18" x="3" y="3" rx="2.5"/><path d="M3 14h18"/>`)
	IconTransfer   = svg(`<path d="m3 16 4 4 4-4"/><path d="M7 20V4"/><path d="m21 8-4-4-4 4"/><path d="M17 4v16"/>`)
	IconEyeOff     = svg(`<path d="M10.733 5.076a10.744 10.744 0 0 1 11.205 6.575 1 1 0 0 1 0 .696 10.747 10.747 0 0 1-1.444 2.49"/><path d="M14.084 14.158a3 3 0 0 1-4.242-4.242"/><path d="M17.479 17.499a10.75 10.75 0 0 1-15.417-5.151 1 1 0 0 1 0-.696 10.75 10.75 0 0 1 4.446-5.143"/><path d="m2 2 20 20"/>`)
	IconEye        = svg(`<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>`)
	IconBroadcast  = svg(`<path d="M4.9 19.1C1 15.2 1 8.8 4.9 4.9"/><path d="M7.8 16.2c-2.3-2.3-2.3-6.1 0-8.5"/><circle cx="12" cy="12" r="2"/><path d="M16.2 7.8c2.3 2.3 2.3 6.1 0 8.5"/><path d="M19.1 4.9C23 8.8 23 15.1 19.1 19"/>`)
	IconKey        = svg(`<path d="m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4"/><path d="m21 2-9.6 9.6"/><circle cx="7.5" cy="15.5" r="5.5"/>`)
	IconSun        = svg(`<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>`)
	IconMoon       = svg(`<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>`)
	IconZap        = svg(`<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>`)
	IconCheck      = svg(`<path d="M20 6 9 17l-5-5"/>`)
	IconSettings   = svg(`<line x1="4" x2="20" y1="6" y2="6"/><line x1="4" x2="20" y1="12" y2="12"/><line x1="4" x2="20" y1="18" y2="18"/><circle cx="9" cy="6" r="2"/><circle cx="15" cy="12" r="2"/><circle cx="10" cy="18" r="2"/>`)
	IconShield     = svg(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/>`)
	IconLock       = svg(`<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>`)
	IconUnlock     = svg(`<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 9.9-1"/>`)
	IconRoute      = svg(`<circle cx="6" cy="19" r="3"/><path d="M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15"/><circle cx="18" cy="5" r="3"/>`)
	IconSnippet    = svg(`<polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/>`)
	IconActivity   = svg(`<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>`)
	IconCopy       = svg(`<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	IconTrash      = svg(`<path d="M3 6h18"/><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/>`)
	IconEdit       = svg(`<path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"/>`)
	IconAlert      = svg(`<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>`)
	IconCommand    = svg(`<path d="M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3"/>`)
	IconPlay       = svg(`<polygon points="6 3 20 12 6 21 6 3"/>`)
	IconStar       = svg(`<polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/>`)
	IconExternal   = svg(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	IconMaximize   = svg(`<polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" x2="14" y1="3" y2="10"/><line x1="3" x2="10" y1="21" y2="14"/>`)
	IconFolderPlus = svg(`<path d="M12 10v6"/><path d="M9 13h6"/><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	IconArchive    = svg(`<rect width="20" height="5" x="2" y="3" rx="1"/><path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>`)
	IconHelp       = svg(`<circle cx="12" cy="12" r="10"/><path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3"/><path d="M12 17h.01"/>`)
	IconInfo       = svg(`<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`)
	IconCpu        = svg(`<rect width="16" height="16" x="4" y="4" rx="2"/><rect width="6" height="6" x="9" y="9" rx="1"/><path d="M15 2v2"/><path d="M15 20v2"/><path d="M2 15h2"/><path d="M2 9h2"/><path d="M20 15h2"/><path d="M20 9h2"/><path d="M9 2v2"/><path d="M9 20v2"/>`)
	IconHardDrive  = svg(`<line x1="22" x2="2" y1="12" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/><line x1="6" x2="6.01" y1="16" y2="16"/><line x1="10" x2="10.01" y1="16" y2="16"/>`)
	IconChevronR   = svg(`<path d="m9 18 6-6-6-6"/>`)
	IconChevronD   = svg(`<path d="m6 9 6 6 6-6"/>`)
)
