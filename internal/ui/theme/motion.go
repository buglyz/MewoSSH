package theme

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Unified motion timing & easing constants across the entire application.
const (
	DurInstant   = 90 * time.Millisecond
	DurMicro     = 130 * time.Millisecond
	DurFast      = 160 * time.Millisecond
	DurNormal    = 200 * time.Millisecond
	DurDrawer    = 220 * time.Millisecond
	DurSurface   = 240 * time.Millisecond
	DurThemeWipe = 440 * time.Millisecond
	DurSplash    = 820 * time.Millisecond
)

var (
	AnimMicro = ui.Animation{
		Duration: DurMicro,
		Ease:     ui.EaseOut,
		Oklab:    true,
	}
	AnimNormal = ui.Animation{
		Duration: DurNormal,
		Ease:     ui.EaseOut,
		Oklab:    true,
	}
	AnimSurface = ui.Animation{
		Duration:  DurSurface,
		Ease:      ui.EaseInOut,
		Oklab:     true,
		NonMotion: true,
	}
	AnimSettingsSpring = ui.Animation{
		Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.12},
		Oklab:  true,
	}
	AnimSettingsControl = ui.Animation{
		Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.16},
		Oklab:  true,
	}
	AnimPress = ui.Animation{
		Spring: ui.SpringOptions{Duration: DurMicro, Bounce: 0.02},
	}
)

// TransSurface smoothly crossfades background, border, and shadow colors on theme switch.
func TransSurface() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:  DurSurface,
		Ease:      ui.EaseInOut,
		Colors:    true,
		Shadows:   true,
		Animation: &AnimSurface,
	}
}

// TransMicro provides consistent hover, active, selection, and layout transitions for interactive controls.
func TransMicro() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:  DurMicro,
		Ease:      ui.EaseOut,
		Colors:    true,
		Shadows:   true,
		Position:  true,
		Size:      true,
		Animation: &AnimMicro,
	}
}

// TransPage animates route, module, tab, and stage switches with directional slide + crossfade.
func TransPage(dir float32) ui.ElementTransition {
	dx := float32(10)
	if dir < 0 {
		dx = -10
	} else if dir == 0 {
		dx = 0
	}
	return ui.ElementTransition{
		Duration:     DurNormal,
		ExitDuration: DurMicro,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Enter:        &ui.Motion{X: dx, Y: 4, Opacity: 0},
		Exit:         &ui.Motion{X: -dx / 2, Opacity: 0},
	}
}

// TransModalBackdrop fades modal backdrops smoothly on open and close.
func TransModalBackdrop() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurFast,
		ExitDuration: DurMicro,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// TransModalPanel scales and fades dialogs on open and close.
func TransModalPanel() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurNormal,
		ExitDuration: DurMicro,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{Scale: 0.94, Y: 14, Opacity: 0},
		Exit:         &ui.Motion{Scale: 0.97, Y: 8, Opacity: 0},
	}
}

func TransSettingsBackdrop() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     200 * time.Millisecond,
		ExitDuration: 150 * time.Millisecond,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

func TransSettingsPage(dir float32) ui.ElementTransition {
	dy := 12 * dir
	return ui.ElementTransition{
		Duration:     210 * time.Millisecond,
		ExitDuration: 110 * time.Millisecond,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Enter:        &ui.Motion{Y: dy, Opacity: 0},
		Exit:         &ui.Motion{Y: -dy / 2, Opacity: 0},
	}
}

func TransSettingsSubtab(dir float32) ui.ElementTransition {
	dx := 14 * dir
	return ui.ElementTransition{
		Duration:     200 * time.Millisecond,
		ExitDuration: 100 * time.Millisecond,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Enter:        &ui.Motion{X: dx, Opacity: 0},
		Exit:         &ui.Motion{X: -dx / 2, Opacity: 0},
	}
}

func TransSettingsControl() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:  150 * time.Millisecond,
		Ease:      ui.EaseOut,
		Colors:    true,
		Shadows:   true,
		Animation: &AnimMicro,
	}
}

func TransSettingsReveal() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     200 * time.Millisecond,
		ExitDuration: 140 * time.Millisecond,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Height:       true,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, Y: -6, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Y: -4, Opacity: 0},
	}
}

// TransPopover scales + fades anchored popovers, help cards, and context menus.
func TransPopover() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurFast,
		ExitDuration: DurInstant,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{Scale: 0.96, Y: -5, Opacity: 0, Flip: true},
		Exit:         &ui.Motion{Scale: 0.98, Y: -3, Opacity: 0, Flip: true},
	}
}

// TransSidebarWidth animates left sidebar drawer collapse and expand.
func TransSidebarWidth() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurDrawer,
		ExitDuration: DurFast,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Width:        true,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, X: -12, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, X: -12, Opacity: 0},
	}
}

// TransCollapseVertical animates banners, pull-to-refresh bars, and folder trees.
func TransCollapseVertical() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurFast,
		ExitDuration: DurMicro,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Height:       true,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, Y: -6, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Y: -4, Opacity: 0},
	}
}

// TransToastBottomRight lifts new toasts into the stack and repositions the rest.
func TransToastBottomRight() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurNormal,
		ExitDuration: DurMicro,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Position:     true,
		Enter:        &ui.Motion{X: 6, Y: 12, Opacity: 0},
		Exit:         &ui.Motion{X: 4, Y: 8, Opacity: 0},
	}
}

// TransDrawerRight slides a right-aligned drawer by its own width.
func TransDrawerRight() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurDrawer,
		ExitDuration: DurFast,
		Ease:         ui.EaseOut,
		ExitEase:     ui.EaseIn,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{XPercent: 100, Opacity: 1},
		Exit:         &ui.Motion{XPercent: 100, Opacity: 1},
	}
}

// TransListItem animates list/table rows on insert, filter, reorder, and delete.
func TransListItem(index int) ui.ElementTransition {
	capped := index
	if capped > 8 {
		capped = 8
	}
	anim := ui.Animation{
		Duration: DurFast,
		Delay:    time.Duration(capped) * 12 * time.Millisecond,
		Ease:     ui.EaseOut,
		Oklab:    true,
	}
	return ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: DurMicro,
		ExitDelay:    -1,
		ExitEase:     ui.EaseIn,
		Position:     true,
		Colors:       true,
		Enter:        &ui.Motion{Y: 6, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	}
}
