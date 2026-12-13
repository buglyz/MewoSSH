package assets

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

// TerminalFontName is the fixed, single-cell Nerd Fonts face used by the terminal.
const TerminalFontName = "JetBrainsMono Nerd Font Mono"

// Keep these TTFs raw: the Windows installer's solid LZMA compresses them
// better than pre-deflated data, and registration can use them in place.
//
//go:embed fonts/HarmonyOS_Sans_SC_Regular.ttf
var harmonyRegularTTF []byte

//go:embed fonts/HarmonyOS_Sans_SC_Bold.ttf
var harmonyBoldTTF []byte

//go:embed fonts/JetBrainsMono-Regular.ttf
var jbMonoRegularTTF []byte

//go:embed fonts/JetBrainsMonoNerdFontMono-Regular.ttf
var jbNerdMonoRegularTTF []byte

var desktopOnce, scAliasOnce sync.Once

// RegisterDesktopFonts loads each embedded face once. All desktop stacks use
// HarmonyOS Sans first; the SC name remains a system fallback in those stacks.
func RegisterDesktopFonts() {
	desktopOnce.Do(func() {
		_ = ui.RegisterFont(harmonyRegularTTF, "HarmonyOS Sans")
		_ = ui.RegisterFont(harmonyBoldTTF, "HarmonyOS Sans")
		_ = ui.RegisterFont(jbMonoRegularTTF, "JetBrains Mono")
		_ = ui.RegisterFont(jbNerdMonoRegularTTF, TerminalFontName)
	})
}

// RegisterFonts also exposes the legacy named alias for family pickers and
// gallery callers. MyGo lists only names explicitly passed to RegisterFont.
func RegisterFonts() {
	RegisterDesktopFonts()
	scAliasOnce.Do(func() {
		_ = ui.RegisterFont(harmonyRegularTTF, "HarmonyOS Sans SC")
		_ = ui.RegisterFont(harmonyBoldTTF, "HarmonyOS Sans SC")
	})
}
