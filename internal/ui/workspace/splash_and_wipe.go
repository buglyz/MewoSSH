package workspace

import (
	"math"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// SplashState owns the one-shot startup overlay for a workspace window.
type SplashState struct {
	Active    bool
	startedAt time.Time
	duration  time.Duration
}

// Start arms the splash for the first UI frame. Skip is used for smoke shots.
func (s *SplashState) Start(skip bool) {
	*s = SplashState{Active: !skip, duration: theme.DurSplash}
}

func (c *Controller) StartSplash(skip bool) {
	c.Splash.Start(skip)
	if !c.firstLaunch {
		c.Splash.duration = theme.DurSurface
	}
}

// Dismiss removes the splash on the next view build.
func (s *SplashState) Dismiss() { s.Active = false }

// Render draws the startup overlay above the ready workspace and reports
// whether it still covers the window. Keep the workspace mounted below it.
func (s *SplashState) Render(u *ui.Context, p theme.Palette) bool {
	if !s.Active {
		return false
	}
	if u.Preferences().ReduceMotion {
		s.Dismiss()
		return false
	}
	progress := overlayProgress(u.Now(), &s.startedAt, s.duration)
	if progress >= 1 {
		s.Dismiss()
		return false
	}

	arrival := ui.EaseOut(overlayPhase(progress, 0, 0.45))
	dissolve := ui.EaseInOut(overlayPhase(progress, 0.72, 1))
	scale := 0.84 + 0.16*arrival + 0.035*dissolve
	background := p.Chassis
	background.A = 255
	ui.Overlay(u, func() {
		cover := ui.ButtonBase(u.Key("startup-splash")).Absolute().Top(0).Left(0).Fill().ZIndex(120).
			Modal().AutoFocus().Label(trUI("跳过启动动画")).
			Background(background).Opacity(1-dissolve).
			OnClick(s.Dismiss).OnShortcut(0, ui.KeyEscape, s.Dismiss)
		cover.Children(func() {
			ui.Column(u.Key("splash-brand")).AlignItems(ui.Center).Gap(10).Scale(scale, scale).Children(func() {
				ui.Image(u, assets.AppLogo()).Size(88, 88).Fit(ui.Contain).Role(ui.RoleNone).
					Draw(func(pt *ui.Painter, r ui.Rect) { paintSplashAura(pt, r, p) })
				ui.Text(u, "MewoSSH").FontSize(25).FontWeight(700).TextColor(p.TextPrimary).SingleLine()
				ui.Box(u).Size(76, 2).MarginTop(6).Draw(func(pt *ui.Painter, r ui.Rect) {
					paintSplashSheen(pt, r, p.Accent, progress)
				})
			})
		})
	})
	u.AnimationFrame()
	return true
}

func paintSplashAura(pt *ui.Painter, mark ui.Rect, p theme.Palette) {
	const radius = 144
	aura := ui.Rect{X: mark.X + mark.W/2 - radius, Y: mark.Y + mark.H/2 - radius, W: 2 * radius, H: 2 * radius}
	strength := float32(0.16)
	if !p.Dark {
		strength = 0.10
	}
	pt.FillRadialGradient(aura, ui.RadialGradient{Radius: radius, Stops: []ui.GradientStop{
		{At: 0, Color: p.Accent.Alpha(strength)},
		{At: 0.55, Color: p.Accent.Alpha(strength * 0.28)},
		{At: 1, Color: p.Accent.Alpha(0)},
	}}, 0)
}

func paintSplashSheen(pt *ui.Painter, r ui.Rect, accent ui.Color, progress float32) {
	rounding := r.H / 2
	pt.Fill(r, accent.Alpha(0.14), rounding)
	if progress <= 0.18 || progress >= 0.68 {
		return
	}
	const width = 32
	t := ui.EaseInOut(overlayPhase(progress, 0.18, 0.68))
	sheen := ui.Rect{X: r.X - width + (r.W+width)*t, Y: r.Y, W: width, H: r.H}
	clear := accent.Alpha(0)
	pt.Clip(r, rounding, func() {
		pt.FillGradient(sheen, ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{At: 0, Color: clear},
			{At: 0.5, Color: accent.Alpha(0.90)},
			{At: 1, Color: clear},
		}}, rounding)
	})
}

// ThemeWipeState reveals the live workspace after a light/dark theme switch.
type ThemeWipeState struct {
	Active                              bool
	startedAt                           time.Time
	duration                            time.Duration
	fromChassis, fromIsland, fromAccent ui.Color
	toDark                              bool
}

// Trigger records the outgoing palette. Apply the new theme immediately and
// pass its palette to Render so the wipe reveals the live destination.
func (s *ThemeWipeState) Trigger(from theme.Palette, toDark, reduceMotion bool) {
	*s = ThemeWipeState{}
	if reduceMotion || from.Dark == toDark {
		return
	}
	s.Active = true
	s.duration = theme.DurThemeWipe
	s.fromChassis, s.fromIsland, s.fromAccent = from.Chassis, from.Island, from.Accent
	s.toDark = toDark
}

// Render places the wipe above the window's content and overlays, while
// keeping pointer and keyboard input on the live UI underneath.
func (s *ThemeWipeState) Render(u *ui.Context, p theme.Palette) {
	if !s.Active {
		return
	}
	if u.Preferences().ReduceMotion || p.Dark != s.toDark {
		s.Active = false
		return
	}
	progress := overlayProgress(u.Now(), &s.startedAt, s.duration)
	if progress >= 1 {
		s.Active = false
		return
	}

	veil := s.fromChassis.Mix(s.fromIsland, 0.22)
	veil.A = 255
	rim := s.fromAccent.MixOklab(p.Accent, 0.65)
	strength := float32(0.22)
	if s.toDark {
		strength = 0.30
	}
	ui.Overlay(u, func() {
		ui.Box(u.Key("theme-wipe")).Absolute().Top(0).Left(0).Fill().ZIndex(115).
			IgnoreInput(true).AccessHidden(true).Draw(func(pt *ui.Painter, r ui.Rect) {
			paintThemeWipe(pt, r, veil, rim.Alpha(strength), progress)
		})
	})
	u.AnimationFrame()
}

func paintThemeWipe(pt *ui.Painter, r ui.Rect, veil, rim ui.Color, progress float32) {
	sweep := ui.EaseInOut(progress)
	diagonal := float32(math.Hypot(float64(r.W), float64(r.H)))
	radius := diagonal * 1.08 * sweep
	if radius < 0.5/pt.Scale() {
		pt.Fill(r, veil, 0)
		return
	}
	fade := 1 - ui.EaseInOut(overlayPhase(sweep, 0.85, 1))
	if radius < diagonal {
		cx, cy := r.X+r.W, r.Y
		var mask ui.Path
		mask.MoveTo(r.X, r.Y).LineTo(cx, cy).LineTo(cx, r.Y+r.H).LineTo(r.X, r.Y+r.H).Close()
		// Only the lower-left quarter of the circle can meet the viewport.
		// Keeping just that sector saves mask area; even-odd punches out its
		// intersection with the viewport, and the clip drops the excess.
		const k = 0.55228475
		mask.MoveTo(cx, cy).LineTo(cx, cy+radius).
			CubeTo(cx-k*radius, cy+radius, cx-radius, cy+k*radius, cx-radius, cy).
			Close().FillRule(ui.EvenOdd)
		pt.Clip(r, 0, func() { pt.FillPath(&mask, veil.Alpha(fade)) })
	}
	const glow = 8
	if radius-glow < diagonal {
		// A gradient band draws the soft rim without another moving path mask.
		edge := radius + glow
		rim = rim.Alpha(fade * ui.EaseOut(overlayPhase(progress, 0.04, 0.24)))
		pt.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 1}, Radius: edge,
			Stops: []ui.GradientStop{
				{At: max(0, (radius-glow)/edge), Color: rim.Alpha(0)},
				{At: max(0, (radius-1.2)/edge), Color: rim.Alpha(0.48)},
				{At: radius / edge, Color: rim},
				{At: (radius + 1.6) / edge, Color: rim.Alpha(0.42)},
				{At: 1, Color: rim.Alpha(0)},
			},
		}, 0)
	}
}

func overlayProgress(now time.Time, startedAt *time.Time, duration time.Duration) float32 {
	if startedAt.IsZero() {
		*startedAt = now
	}
	elapsed := now.Sub(*startedAt)
	if elapsed >= duration {
		return 1
	}
	return max(0, float32(elapsed)/float32(duration))
}

func overlayPhase(progress, start, end float32) float32 {
	return min(1, max(0, (progress-start)/(end-start)))
}
