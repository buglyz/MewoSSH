package theme

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Unified motion timing & easing constants across the entire application.
const (
	DurMicro   = 130 * time.Millisecond
	DurNormal  = 190 * time.Millisecond
	DurSurface = 240 * time.Millisecond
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
		Colors:       true,
		Enter:        &ui.Motion{X: dx, Y: 4, Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// TransModalBackdrop fades modal backdrops smoothly on open and close.
func TransModalBackdrop() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     180 * time.Millisecond,
		ExitDuration: 130 * time.Millisecond,
		Ease:         ui.EaseOut,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// TransModalPanel scales + fades dialogs and drawers on open and close.
func TransModalPanel() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurNormal,
		ExitDuration: 135 * time.Millisecond,
		Ease:         ui.EaseOut,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{Scale: 0.95, Y: 8, Opacity: 0},
		Exit:         &ui.Motion{Scale: 0.97, Y: 5, Opacity: 0},
	}
}

// TransPopover scales + fades anchored popovers, help cards, and context menus.
func TransPopover() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     165 * time.Millisecond,
		ExitDuration: 120 * time.Millisecond,
		Ease:         ui.EaseOut,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{Scale: 0.95, Y: -6, Opacity: 0, Flip: true},
		Exit:         &ui.Motion{Scale: 0.97, Y: -4, Opacity: 0, Flip: true},
	}
}

// TransSidebarWidth animates left sidebar drawer collapse and expand.
func TransSidebarWidth() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     200 * time.Millisecond,
		ExitDuration: 155 * time.Millisecond,
		Ease:         ui.EaseOut,
		Width:        true,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, X: -12, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, X: -12, Opacity: 0},
	}
}

// TransCollapseVertical animates banners, pull-to-refresh bars, folder trees, and toasts.
func TransCollapseVertical() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     170 * time.Millisecond,
		ExitDuration: 130 * time.Millisecond,
		Ease:         ui.EaseOut,
		Height:       true,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, Y: -6, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Y: -4, Opacity: 0},
	}
}

// TransListItem animates list/table rows on insert, filter, reorder, and delete.
func TransListItem(index int) ui.ElementTransition {
	capped := index
	if capped > 8 {
		capped = 8
	}
	anim := ui.Animation{
		Duration: 165 * time.Millisecond,
		Delay:    time.Duration(capped) * 12 * time.Millisecond,
		Ease:     ui.EaseOut,
		Oklab:    true,
	}
	return ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 125 * time.Millisecond,
		ExitDelay:    -1,
		ExitEase:     ui.EaseIn,
		Position:     true,
		Colors:       true,
		Enter:        &ui.Motion{Y: 6, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	}
}
