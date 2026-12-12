//go:build !windows && !darwin

package workspace

import (
	"runtime"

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

func applyNativeWindowBackdrop(w *mygo.Window, mode theme.BackdropMode, _ theme.BackdropConfig, _ bool) {
	if w == nil || w.IsDestroyed() {
		return
	}
	w.SetVibrancy(theme.ResolveVibrancy(mode, runtime.GOOS))
}
