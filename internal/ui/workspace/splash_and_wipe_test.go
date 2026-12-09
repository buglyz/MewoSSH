package workspace

import (
	"testing"
	"time"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestSplashCoversAndDissolvesIntoWorkspace(t *testing.T) {
	var splash SplashState
	splash.Start(false)
	p := theme.DarkPalette()
	live := theme.LightPalette().Chassis
	covering, frames := false, 0
	tt := ui.NewTester(func(u *ui.Context) {
		frames++
		ui.Box(u).Fill().Background(live)
		covering = splash.Render(u, p)
	}, 640, 400)

	shot := tt.Image()
	if !covering || !tt.HasText("MewoSSH") {
		t.Fatal("splash did not render the wordmark")
	}
	if a, b := shot.RGBAAt(4, 4), shot.RGBAAt(635, 395); a != rgbaColor(p.Chassis) || b != a {
		t.Fatalf("splash did not cover the full viewport: %v, %v", a, b)
	}
	if got := shot.RGBAAt(398, 176); got == rgbaColor(p.Chassis) {
		t.Fatal("the mark's accent aura did not paint")
	}
	tt.Advance(theme.DurSplash * 86 / 100)
	if got := tt.Image().RGBAAt(4, 4); !covering || got.R <= p.Chassis.R || got.R >= live.R {
		t.Fatalf("splash did not dissolve into the live view: %v, active = %t", got, covering)
	}

	tt.Advance(theme.DurSplash*14/100 + 35*time.Millisecond)
	if got := tt.Image().RGBAAt(4, 4); splash.Active || covering || tt.HasText("MewoSSH") || got != rgbaColor(live) {
		t.Fatalf("splash remained after completion: %v, active = %t", got, splash.Active)
	}
	settled := frames
	tt.Advance(time.Second)
	if frames != settled {
		t.Fatalf("finished splash scheduled %d idle frames", frames-settled)
	}
}

func TestSplashDismissesWithoutClickThrough(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dismiss func(*ui.Tester)
	}{
		{"click", func(tt *ui.Tester) { tt.ClickAt(10, 10) }},
		{"Escape", func(tt *ui.Tester) { tt.Key(0, ui.KeyEscape) }},
		{"Space", func(tt *ui.Tester) { tt.Key(0, ui.KeySpace) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var splash SplashState
			splash.Start(false)
			clicks := 0
			tt := ui.NewTester(func(u *ui.Context) {
				ui.ButtonBase(u.Key("workspace-action")).Fill().OnClick(func() { clicks++ })
				splash.Render(u, theme.DarkPalette())
			}, 480, 320)
			tc.dismiss(tt)
			if splash.Active || tt.HasText("MewoSSH") || clicks != 0 {
				t.Fatalf("dismissal left splash active or reached the workspace: active = %t, clicks = %d", splash.Active, clicks)
			}
			tt.ClickAt(10, 10)
			if clicks != 1 {
				t.Fatalf("workspace was still blocked after dismissal: %d clicks", clicks)
			}
		})
	}
}

func TestSplashSkipsForSmokeAndReducedMotion(t *testing.T) {
	for _, skip := range []bool{true, false} {
		var splash SplashState
		splash.Start(skip)
		covering := true
		tt := ui.NewTesterWith(func(u *ui.Context) {
			covering = splash.Render(u, theme.LightPalette())
		}, 300, 200, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: !skip}})
		if splash.Active || covering || tt.HasText("MewoSSH") {
			t.Fatalf("splash shown with skip = %t, reduce motion = %t", skip, !skip)
		}
	}
}

func TestThemeWipeRevealsLiveThemeDiagonally(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to theme.Palette
	}{
		{"dark to light", theme.DarkPalette(), theme.LightPalette()},
		{"light to dark", theme.LightPalette(), theme.DarkPalette()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const w, h = 320, 240
			live, updated := tc.to.Chassis, tc.to.Island
			var wipe ThemeWipeState
			// Even a translucent outgoing material starts with a full veil.
			wipe.Trigger(tc.from.WithSurfaceOpacity(0.08, 0.58, true), tc.to.Dark, false)
			frames, clicks, dialogOpen := 0, 0, true
			tt := ui.NewTester(func(u *ui.Context) {
				frames++
				ui.Box(u).Fill().Background(live)
				ui.DialogBase(u, &dialogOpen, func(back, panel ui.Element) {
					back.Background(live)
					panel.Size(160, 120).Background(live).OnClick(func() {
						clicks++
						live = updated
					})
				})
				wipe.Render(u, tc.to)
			}, w, h)
			wantVeil := rgbaColor(tc.from.Chassis.Mix(tc.from.Island, 0.22))
			shot := tt.Image()
			if a, b := shot.RGBAAt(w-6, 5), shot.RGBAAt(5, h-6); !wipe.Active || a != wantVeil || b != a {
				t.Fatalf("initial veil: top-right %v, bottom-left %v, want %v", a, b, wantVeil)
			}

			tt.Advance(theme.DurThemeWipe/2 + time.Millisecond)
			shot = tt.Image()
			if a, b := shot.RGBAAt(w-6, 5), shot.RGBAAt(5, h-6); a != rgbaColor(live) || b != wantVeil {
				t.Fatalf("mid-wipe pixels: top-right %v, bottom-left %v; expected live and old theme", a, b)
			}
			// This part of the dialog is still behind the veil.
			tt.ClickAt(96, 153)
			if got := tt.Image().RGBAAt(w-6, 5); !wipe.Active || !dialogOpen || clicks != 1 || got != rgbaColor(updated) {
				t.Fatalf("wipe interrupted dialog input or obscured the live result: %d clicks, pixel %v", clicks, got)
			}

			tt.Advance(theme.DurThemeWipe / 3)
			if got := tt.Image().RGBAAt(5, h-6); got != rgbaColor(updated) {
				t.Fatalf("the reveal did not reach the far corner: %v", got)
			}
			tt.Advance(theme.DurThemeWipe/6 + 35*time.Millisecond)
			if wipe.Active || tt.Image().RGBAAt(5, h-6) != rgbaColor(updated) {
				t.Fatal("wipe remained active after its duration")
			}
			settled := frames
			tt.Advance(time.Second)
			if frames != settled {
				t.Fatalf("finished wipe scheduled %d idle frames", frames-settled)
			}
		})
	}
}

func TestThemeWipeSkipsOrStopsForReducedMotion(t *testing.T) {
	var wipe ThemeWipeState
	from, to := theme.DarkPalette(), theme.LightPalette()
	wipe.Trigger(from, to.Dark, true)
	if wipe.Active {
		t.Fatal("wipe started despite reduced motion")
	}
	wipe.Trigger(from, from.Dark, false)
	if wipe.Active {
		t.Fatal("wipe started without a light/dark change")
	}
	wipe.Trigger(from, to.Dark, false)
	tt := ui.NewTester(func(u *ui.Context) {
		ui.Box(u).Fill().Background(to.Chassis)
		wipe.Render(u, to)
	}, 280, 180)
	tt.Advance(90 * time.Millisecond)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if got := tt.Image().RGBAAt(5, 170); wipe.Active || got != rgbaColor(to.Chassis) {
		t.Fatalf("changing reduced motion did not finish the wipe: active = %t, pixel %v", wipe.Active, got)
	}
}
