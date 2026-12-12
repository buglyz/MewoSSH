package workspace

import (
	_ "embed"
	"time"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func renderConnectingStage(u *ui.Context, p theme.Palette, tab *SessionTab) {
	ui.Column(u.Key("connect-stage-" + tab.ID)).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).
		Padding(16).Children(func() {
		ui.Column(u.Key("connect-card-"+tab.ID)).FillWidth().MaxWidth(378).Padding(18, 22).Gap(14).
			Radius(12).Background(p.SubSheet).Border(1, p.BorderIsland).AlignItems(ui.Center).
			Transition(theme.TransModalPanel()).Children(func() {
			renderConnectingScene(u, p)
			ui.Text(u, tab.StepText).FillWidth().FontSize(13.5).FontWeight(600).TextAlign(ui.Center).
				TextColor(p.TextPrimary).ContentTransition(ui.ContentTransition{})
			renderThinTrack(u, p.BorderSubtle, p.Live, tab.ConnectProgress, 4)
			abort := assetAction(u, p, "abort-dial-"+tab.ID, trUI("取消连接"), false, false, false)
			if tab.CancelDial == nil {
				abort.Disabled(true).Opacity(0.58)
			} else if abort.Clicked() {
				tab.CancelDial()
			}
		})
	})
}

//go:embed connect_cat.webp
var connectCatImage []byte

func decodeConnectCat() *ui.Bitmap {
	bitmap, err := ui.DecodeBitmap(connectCatImage)
	if err != nil {
		panic("decode embedded connection illustration: " + err.Error())
	}
	return bitmap
}

const (
	connectingSceneWidth  = 320
	connectingSceneHeight = 140
	connectingSceneLoop   = 2600 * time.Millisecond
)

func renderConnectingScene(u *ui.Context, palette theme.Palette) {
	reduceMotion := u.Preferences().ReduceMotion
	art := ui.Box(u.Key("connect-scene")).FillWidth().MaxWidth(connectingSceneWidth).Height(connectingSceneHeight)
	// Let the scene own the decoded pixels and mipmaps just while dialing.
	connectCat := *ui.Local(art, "illustration", decodeConnectCat)
	started := *ui.Local(art, "started", u.Now)
	art.Draw(func(p *ui.Painter, r ui.Rect) {
		w, h := connectCat.Size()
		fit := min(r.W/float32(w), r.H/float32(h))
		if fit <= 0 {
			return
		}
		imageW, imageH := float32(w)*fit, float32(h)*fit
		bounds := ui.Rect{X: r.X + (r.W-imageW)/2, Y: r.Y + (r.H-imageH)/2, W: imageW, H: imageH}
		p.Image(connectCat, bounds, ui.Contain)
		if reduceMotion {
			return
		}

		// Paint only while visible; the SSH state and progress are independent.
		p.AnimationFrameRate(30)
		phase := float32(p.Now().Sub(started)%connectingSceneLoop) / float32(connectingSceneLoop)
		paintConnectSignal(p, bounds, palette.Live, phase)
	})
}

// Signal coordinates are relative to the source illustration, including
// the curve of the patch cable and the server's existing LED.
func paintConnectSignal(p *ui.Painter, r ui.Rect, live ui.Color, phase float32) {
	scale := r.W / connectingSceneWidth
	dot := func(x, y, diameter float32, color ui.Color) {
		d := diameter * scale
		p.Fill(ui.Rect{X: r.X + r.W*x/1900 - d/2, Y: r.Y + r.H*y/828 - d/2, W: d, H: d}, color, d/2)
	}
	core := live.Mix(ui.RGB(215, 255, 245), 0.56)
	for i := 1; i >= 0; i-- {
		t := (phase - 0.04 - float32(i)*0.055) / 0.66
		if t <= 0 || t >= 1 {
			continue
		}
		fade := min(t*10, (1-t)*10, 1) * (1 - float32(i)*0.55)
		s := 1 - t
		a, b, c, d := s*s*s, 3*s*s*t, 3*s*t*t, t*t*t
		x := 924*a + 1115*b + 1420*c + 1526*d
		y := 745*a + 812*b + 787*c + 692*d
		dot(x, y, 8, live.Alpha(fade*0.23))
		dot(x, y, 3.5-float32(i)*0.8, core.Alpha(fade))
	}
	if arrival := max(0, min((phase-0.67)/0.08, (0.94-phase)/0.19)); arrival > 0 {
		dot(1736, 617, 13, live.Alpha(arrival*0.22))
		dot(1736, 617, 5.5, live.Alpha(arrival*0.55))
		dot(1736, 617, 3, core.Alpha(arrival*0.88))
	}
}
