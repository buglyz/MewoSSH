package workspace

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestConnectingViewPreservesPhaseAndCancel(t *testing.T) {
	assets.RegisterFonts()
	for _, w := range []int{1180, 390} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			const initialPhase = "正在建立 SSH 连接…"
			const nextPhase = "认证通过，正在初始化终端与 SFTP 通道..."
			tab := &SessionTab{
				ID: "connecting-test", Title: "演示服务器", State: SessionConnecting,
				StepText: initialPhase, ConnectProgress: 0.25, CancelDial: cancel,
			}
			c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1}
			tester := ui.NewTester(c.View, w, 560)
			settle := func() {
				tester.Frame()
				tester.Advance(300 * time.Millisecond)
				tester.Frame()
			}
			const cancelLabel = "取消连接"
			settle()
			if !tester.HasText(initialPhase) {
				t.Fatalf("initial connection phase missing: %v", tester.Texts())
			}
			tab.StepText, tab.ConnectProgress = nextPhase, 0.82
			settle()
			if !tester.HasText(nextPhase) || tester.HasText(initialPhase) {
				t.Fatalf("the card should follow the current connection phase: %v", tester.Texts())
			}
			if err := tester.Click(cancelLabel); err != nil {
				t.Fatal(err)
			}
			if ctx.Err() != context.Canceled || tab.State != SessionConnecting {
				t.Fatalf("cancel should reach the dial context and leave session state to the worker: context=%v, state=%s", ctx.Err(), tab.State)
			}
			// Apply the terminal state here as the worker would after the dial ends.
			tab.State = SessionDisconnected
			settle()
			if tester.HasText(nextPhase) || tester.HasText(cancelLabel) || !tester.HasText("重新连接") {
				t.Fatalf("the connecting card should yield to the disconnected view: %v", tester.Texts())
			}
		})
	}
}

func TestConnectingSceneMotion(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduced-motion=%t", reduced), func(t *testing.T) {
			builds := 0
			visible := true
			view := func(u *ui.Context) {
				builds++
				if visible {
					renderConnectingScene(u, theme.DarkPalette())
				}
			}
			tester := ui.NewTesterWith(view, connectingSceneWidth, connectingSceneHeight, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: reduced}})
			tester.Frame()
			first := bytes.Clone(tester.Image().Pix)
			firstBuilds := builds
			tester.Advance(950 * time.Millisecond)
			if changed := !bytes.Equal(first, tester.Image().Pix); changed == reduced {
				t.Fatalf("animation pixels changed=%t with reduced motion=%t", changed, reduced)
			}
			if builds != firstBuilds {
				t.Fatalf("paint-only animation rebuilt the view: got %d builds, want %d", builds, firstBuilds)
			}
			visible = false
			tester.Frame()
			tester.Advance(150 * time.Millisecond)
			if tester.FramePending() {
				t.Fatal("removed scene kept requesting frames")
			}
		})
	}
}
