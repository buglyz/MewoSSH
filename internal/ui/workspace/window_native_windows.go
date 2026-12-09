//go:build windows

package workspace

import (
	"math"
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
	dwmsbtNone                = 1
	wcaAccentPolicy           = 19
	accentDisabled            = 0
	accentAcrylicBlurBehind   = 4
)

var (
	windowUser32                 = syscall.NewLazyDLL("user32.dll")
	windowDWMAPI                 = syscall.NewLazyDLL("dwmapi.dll")
	procSetWindowPos             = windowUser32.NewProc("SetWindowPos")
	procGetWindowLongPtr         = windowUser32.NewProc("GetWindowLongPtrW")
	procGetWindowLong            = windowUser32.NewProc("GetWindowLongW")
	procSetCompositionAttribute  = windowUser32.NewProc("SetWindowCompositionAttribute")
	procDwmSetWindowAttribute    = windowDWMAPI.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClient = windowDWMAPI.NewProc("DwmExtendFrameIntoClientArea")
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

func applyNativeWindowBackdrop(w *mygo.Window, mode theme.BackdropMode, cfg theme.BackdropConfig, dark bool) {
	if w == nil || w.IsDestroyed() {
		return
	}
	mygo.RunOnMain(func() {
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
		switch material {
		case mygo.VibrancyNone:
			setWindowAccent(hwnd, accentPolicy{state: accentDisabled})
			w.SetVibrancy(mygo.VibrancyNone)
		case mygo.VibrancyMica, mygo.VibrancyTabbed:
			setWindowAccent(hwnd, accentPolicy{state: accentDisabled})
			w.SetVibrancy(material)
			extendBackdropFrame(hwnd)
			refreshBackdropFrame(hwnd)
		case mygo.VibrancyAcrylic:
			// Keep MyGo's premultiplied DirectComposition surface active,
			// then replace the transient DWM backdrop with live accent blur.
			w.SetVibrancy(mygo.VibrancyAcrylic)
			if setDWMAttribute(hwnd, dwmwaSystemBackdropType, dwmsbtNone) {
				extendBackdropFrame(hwnd)
				if !setWindowAccent(hwnd, accentPolicy{
					state: accentAcrylicBlurBehind, flags: 2, gradientColor: acrylicGradientColor(cfg, dark),
				}) {
					// If the accent API is unavailable, retain the system material.
					w.SetVibrancy(mygo.VibrancyAcrylic)
				}
			}
			refreshBackdropFrame(hwnd)
		}
	})
}

func setDWMAttribute(hwnd, attr uintptr, value int32) bool {
	hr, _, _ := procDwmSetWindowAttribute.Call(hwnd, attr, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return int32(hr) >= 0
}

type accentPolicy struct {
	state, flags, gradientColor, animationID uint32
}

func setWindowAccent(hwnd uintptr, policy accentPolicy) bool {
	if procSetCompositionAttribute.Find() != nil {
		return false
	}
	data := struct {
		attribute uint32
		data      unsafe.Pointer
		size      uintptr
	}{wcaAccentPolicy, unsafe.Pointer(&policy), unsafe.Sizeof(policy)}
	ok, _, _ := procSetCompositionAttribute.Call(hwnd, uintptr(unsafe.Pointer(&data)))
	return ok != 0
}

func acrylicGradientColor(cfg theme.BackdropConfig, dark bool) uint32 {
	opacity := float64(cfg.Normalized().ChassisOpacity)
	alpha := max(1, uint32(math.Round(min(0.68, max(0.04, 0.06+opacity*0.54))*255)))
	// ACCENT_POLICY uses AABBGGRR. Zero alpha would disable the blur.
	rgb := uint32(0xF7F5F4)
	if dark {
		rgb = 0x171514
	}
	return alpha<<24 | rgb
}

func extendBackdropFrame(hwnd uintptr) {
	margins := [4]int32{-1, -1, -1, -1}
	procDwmExtendFrameIntoClient.Call(hwnd, uintptr(unsafe.Pointer(&margins)))
}

func refreshBackdropFrame(hwnd uintptr) {
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}
