package assets

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed fonts/HarmonyOS_Sans_SC_Regular.ttf
var harmonyRegularTTF []byte

//go:embed fonts/HarmonyOS_Sans_SC_Medium.ttf
var harmonyMediumTTF []byte

//go:embed fonts/HarmonyOS_Sans_SC_Bold.ttf
var harmonyBoldTTF []byte

//go:embed fonts/JetBrainsMono-Regular.ttf
var jbMonoRegularTTF []byte

var registerOnce sync.Once

// RegisterFonts registers embedded HarmonyOS Sans (Regular/Medium/Bold) globally
// under both "HarmonyOS Sans" and "HarmonyOS Sans SC", with JetBrains Mono kept
// only as a glyph fallback for special box-drawing / terminal symbols.
func RegisterFonts() {
	registerOnce.Do(func() {
		for _, fam := range []string{"HarmonyOS Sans", "HarmonyOS Sans SC"} {
			_ = ui.RegisterFont(harmonyRegularTTF, fam)
			_ = ui.RegisterFont(harmonyMediumTTF, fam)
			_ = ui.RegisterFont(harmonyBoldTTF, fam)
		}
		_ = ui.RegisterFont(jbMonoRegularTTF, "JetBrains Mono")
	})
}
