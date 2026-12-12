//go:build darwin

package workspace

import (
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
)

func applyNativeWindowTopmost(w *mygo.Window, on bool) bool {
	if w == nil || w.IsDestroyed() {
		return false
	}
	w.SetAlwaysOnTop(on)
	return true
}

// applyNativeWindowBackdrop binds macOS native behind-window vibrancy
// (NSVisualEffectView) and macOS 26 Liquid Glass (NSGlassEffectView) directly
// via AppKit. Clear Liquid Glass keeps active appearance so it stays clear
// instead of frosting opaque while inactive.
func applyNativeWindowBackdrop(w *mygo.Window, mode theme.BackdropMode, _ theme.BackdropConfig, _ bool) {
	if w == nil || w.IsDestroyed() {
		return
	}
	material := theme.ResolveVibrancy(mode, "darwin")
	w.SetVibrancy(material)
	_ = w.SetVibrancyTint("")
	w.SetActiveAppearance(material == mygo.VibrancyGlassClear)
	w.Invalidate()
}
