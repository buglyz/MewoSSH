//go:build windows

package workspace

import (
	"syscall"
	"unsafe"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
)

const (
	hwndTopmost   = ^uintptr(0)
	hwndNotopmost = ^uintptr(1)
	gwlExStyle    = ^uintptr(19) // -20
	wsExTopmost   = 0x00000008

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040

	dwmwaUseImmersiveDarkMode = 20
	dwmwaSystemBackdropType   = 38
)

var (
	windowUser32              = syscall.NewLazyDLL("user32.dll")
	windowDWMAPI              = syscall.NewLazyDLL("dwmapi.dll")
	procSetWindowPos          = windowUser32.NewProc("SetWindowPos")
	procGetWindowLongPtr      = windowUser32.NewProc("GetWindowLongPtrW")
	procGetWindowLong         = windowUser32.NewProc("GetWindowLongW")
	procDwmSetWindowAttribute = windowDWMAPI.NewProc("DwmSetWindowAttribute")
	procDwmGetWindowAttribute = windowDWMAPI.NewProc("DwmGetWindowAttribute")
)

func applyNativeWindowTopmost(w *mygo.Window, on bool) bool {
	if w == nil || w.IsDestroyed() {
		return false
	}
	var verified bool
	mygo.RunOnMain(func() {
		w.SetAlwaysOnTop(on)
		hwnd := w.NativeHandle()
		if hwnd == 0 {
			return
		}
		after := hwndNotopmost
		if on {
			after = hwndTopmost
		}
		procSetWindowPos.Call(hwnd, after, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
		getStyle := procGetWindowLongPtr
		if unsafe.Sizeof(hwnd) == 4 {
			getStyle = procGetWindowLong // GetWindowLongPtrW is a macro on 32-bit Windows.
		}
		style, _, err := getStyle.Call(hwnd, gwlExStyle)
		verified = (style != 0 || err == syscall.Errno(0)) && (style&wsExTopmost != 0) == on
	})
	return verified
}

// applyNativeWindowBackdrop enables Windows 11 native DWM system backdrops
// (DWMSBT_MAINWINDOW / DWMSBT_TABBEDWINDOW / DWMSBT_TRANSIENTWINDOW) directly
// through MyGo's SetVibrancy without overwriting DWMWA_SYSTEMBACKDROP_TYPE
// with legacy Windows 10 accent composition hacks.
func applyNativeWindowBackdrop(w *mygo.Window, mode theme.BackdropMode, _ theme.BackdropConfig, dark bool) {
	if w == nil || w.IsDestroyed() {
		return
	}
	mygo.RunOnMain(func() {
		if w.IsDestroyed() {
			return
		}
		hwnd := w.NativeHandle()
		if hwnd == 0 {
			return
		}

		var darkMode int32
		if dark {
			darkMode = 1
		}
		if !setDWMAttribute(hwnd, dwmwaUseImmersiveDarkMode, darkMode) {
			setDWMAttribute(hwnd, 19, darkMode)
		}

		material := theme.ResolveVibrancy(mode, "windows")
		w.SetVibrancy(material)
		refreshBackdropFrame(hwnd)
		w.Invalidate()
	})
}

func setDWMAttribute(hwnd, attr uintptr, value int32) bool {
	hr, _, _ := procDwmSetWindowAttribute.Call(hwnd, attr, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return int32(hr) >= 0
}

func getDWMAttribute(hwnd, attr uintptr) (int32, bool) {
	var value int32
	hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, attr, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return value, int32(hr) >= 0
}

func refreshBackdropFrame(hwnd uintptr) {
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}
