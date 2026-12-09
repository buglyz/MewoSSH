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

var registerOnce sync.Once

// RegisterFonts registers embedded interface, editor, and terminal faces globally.
func RegisterFonts() {
	registerOnce.Do(func() {
		// mygo lists each registered family only under the name it was given.
		for _, fam := range []string{"HarmonyOS Sans", "HarmonyOS Sans SC"} {
			_ = ui.RegisterFont(harmonyRegularTTF, fam)
			_ = ui.RegisterFont(harmonyBoldTTF, fam)
		}
		_ = ui.RegisterFont(jbMonoRegularTTF, "JetBrains Mono")
		_ = ui.RegisterFont(jbNerdMonoRegularTTF, TerminalFontName)
	})
}
