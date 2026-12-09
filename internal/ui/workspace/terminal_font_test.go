package workspace

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"net"
	"reflect"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalWheelZoomUpdatesPanesAndPersists(t *testing.T) {
	assets.RegisterFonts()
	ctx := context.Background()
	dir := t.TempDir()
	c, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.StageMode, c.Prefs.UIZoom = 0, 1.25
	newTab := func(id string, local bool) *SessionTab {
		t.Helper()
		left, right := net.Pipe()
		t.Cleanup(func() { _ = right.Close() })
		tab := &SessionTab{ID: id, Title: id, IsLocal: local, State: SessionConnected, StopBgCh: make(chan struct{})}
		term, err := terminal.New(c.buildTerminalOptions(tab, left, ""))
		if err != nil {
			_ = left.Close()
			t.Fatal(err)
		}
		tab.Term = term
		tab.RootPane = NewLeafPane(id+"-pane", term, nil)
		c.Sessions = append(c.Sessions, tab)
		return tab
	}
	local := newTab("本机终端", true)
	remote := newTab("远端会话", false)
	c.ActiveTabIdx = 1
	opts := ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}
	main := ui.NewTesterWith(c.View, 1100, 540, opts)
	detached := ui.NewTesterWith(func(u *ui.Context) { c.renderDetachedWindowView(u, remote) }, 1100, 540, opts)
	localCols, _ := local.Term.Size()
	remoteCols, _ := remote.Term.Size()

	var history bytes.Buffer
	for i := range 80 {
		fmt.Fprintf(&history, "scrollback %02d\r\n", i)
	}
	local.Term.Feed(history.Bytes())
	main.Frame()
	pixels := func() []byte {
		img := main.Image()
		r := image.Rect(280, 125, 500, 290)
		area := make([]byte, 0, r.Dx()*r.Dy()*4)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			i := img.PixOffset(r.Min.X, y)
			area = append(area, img.Pix[i:i+r.Dx()*4]...)
		}
		return area
	}
	before := pixels()
	main.Wheel(510, 210, 0, -120)
	main.Frame()
	if c.Prefs.TermFontSize != defaultTerminalFontSize || bytes.Equal(before, pixels()) {
		t.Fatal("ordinary wheel should scroll terminal output without changing the font size")
	}

	detached.HoldModifiers(ui.Cmd)
	detached.Wheel(510, 210, 0, -120)
	detached.HoldModifiers(0)
	main.Frame()
	detached.Frame()
	if got := c.Prefs.TermFontSize; got != defaultTerminalFontSize+terminalFontSizeStep {
		t.Fatalf("modified wheel in the detached terminal gave size %v", got)
	}
	if cols, _ := local.Term.Size(); cols >= localCols {
		t.Fatalf("open local pane did not enlarge with remote terminal: columns %d, before %d", cols, localCols)
	}
	if cols, _ := remote.Term.Size(); cols >= remoteCols {
		t.Fatalf("remote pane did not enlarge: columns %d, before %d", cols, remoteCols)
	}
	main.HoldModifiers(ui.Cmd)
	main.Wheel(510, 210, 0, -120)
	main.HoldModifiers(0)
	const want = defaultTerminalFontSize + 2*terminalFontSizeStep
	if c.Prefs.TermFontSize != want || c.Prefs.UIZoom != 1.25 {
		t.Fatalf("zoom in the local terminal changed the wrong preference: %+v", c.Prefs)
	}
	fresh := newTab("下一终端", false)
	ui.NewTesterWith(func(u *ui.Context) { c.renderDetachedWindowView(u, fresh) }, 1100, 540, opts)
	detached.Frame()
	freshCols, _ := fresh.Term.Size()
	currentCols, _ := remote.Term.Size()
	if freshCols != currentCols || freshCols >= remoteCols {
		t.Fatalf("new pane has %d columns, existing pane has %d (was %d)", freshCols, currentCols, remoteCols)
	}
	c.Close()
	reopened, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.buildTerminalOptions(nil, nil, "").Font.Size; got != want {
		t.Fatalf("reopened terminal defaults to %v DIP; want %v", got, want)
	}
	if !reopened.zoomTerminalFont(terminal.Zoom{Steps: 100}) || reopened.Prefs.TermFontSize != terminalFontSizeMax {
		t.Fatal("font zoom should stop at its upper limit")
	}
	if !reopened.zoomTerminalFont(terminal.Zoom{Steps: -100}) || reopened.Prefs.TermFontSize != terminalFontSizeMin {
		t.Fatal("font zoom should stop at its lower limit")
	}
	if !reopened.zoomTerminalFont(terminal.Zoom{Reset: true}) || reopened.Prefs.TermFontSize != defaultTerminalFontSize {
		t.Fatal("reset should restore the standard terminal font size")
	}
}

func TestTerminalNerdFontGlyphsAndGrid(t *testing.T) {
	assets.RegisterFonts()
	c := &Controller{}
	c.Prefs.Font, c.Prefs.TermFontSize = theme.FontSystem, 14.5
	tab := &SessionTab{}
	left, right := net.Pipe()
	defer right.Close()
	opts := c.buildTerminalOptions(tab, left, "")
	if opts.Font.Size != 14.5 || opts.Font.Family == c.editorFont().Family {
		t.Fatalf("terminal should use its own face and the saved size, got %+v", opts.Font)
	}
	term, err := terminal.New(opts)
	if err != nil {
		left.Close()
		t.Fatal(err)
	}
	defer term.Close()

	const width, height = 520, 130
	fonts := ui.Font{Family: opts.Font.Family, Size: opts.Font.Size, Features: "tnum"}
	latin := ui.Shape("M", fonts)
	if len(latin) != 1 || latin[0].Advance <= 0 {
		t.Fatalf("failed to shape Latin text: %v", latin)
	}
	cell := int(math.Ceil(float64(latin[0].Advance) - 0.05))
	tester := ui.NewTesterWith(func(u *ui.Context) { terminal.View(u, term).Fill() }, width, height, ui.TesterOptions{Dark: true})
	term.Feed([]byte("\x1b[?25l\x1b[38;2;250;85;245mM\ue0b0\uf09b\ue73c中文\r\n\x1b[1m\uf09b\ue73c\x1b[0m"))
	tester.Frame()
	if cols, _ := term.Size(); cols != (width-2*int(opts.Padding.X))/cell {
		t.Fatalf("terminal grid uses %d columns; the font's natural advance is %.2f DIP", cols, latin[0].Advance)
	}

	// Sample glyph silhouettes, not IDs from the source file: the Windows
	// renderer must show distinct PUA icons rather than repeated missing boxes.
	img := tester.Image()
	metrics := fonts.Metrics()
	line := int(math.Ceil(float64((metrics.Ascent+metrics.Descent+metrics.LineGap)*opts.Font.LineHeight) - 0.05))
	ink := func(column, row, span int) []image.Point {
		var points []image.Point
		for y := range line {
			for x := range cell * span {
				color := img.RGBAAt(int(opts.Padding.X)+column*cell+x, int(opts.Padding.Y)+row*line+y)
				if color.R > 125 && color.B > 125 && int(color.B)-int(color.G) > 50 {
					points = append(points, image.Pt(x, y))
				}
			}
		}
		return points
	}
	for _, pair := range [][2][]image.Point{
		{ink(0, 0, 1), ink(1, 0, 1)}, // ASCII and Powerline.
		{ink(2, 0, 1), ink(3, 0, 1)}, // Two Nerd Font glyphs.
		{ink(4, 0, 2), ink(6, 0, 2)}, // Distinct full-width CJK glyphs.
		{ink(0, 1, 1), ink(1, 1, 1)}, // The same icons also survive ANSI bold.
	} {
		if len(pair[0]) == 0 || len(pair[1]) == 0 || reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("expected two visible, distinct glyphs: %v and %v", pair[0], pair[1])
		}
	}
}

func TestTerminalCursorCompactHeightAndStyle(t *testing.T) {
	c, _ := newPhase1TestController(t)
	left, right := net.Pipe()
	defer right.Close()
	tab := &SessionTab{ID: "cursor-preview", IsLocal: true, State: SessionConnected}
	opts := c.buildTerminalOptions(tab, left, "")
	if opts.Font.LineHeight != 1.0 || opts.Cursor != terminal.CursorBar || !opts.NoBlink {
		t.Fatalf("initial cursor = %v, no blink = %t, line height = %v", opts.Cursor, opts.NoBlink, opts.Font.LineHeight)
	}
	// Use a distinct cursor color to measure the cursor independently of #.
	dark := *opts.DarkTheme
	dark.Cursor = ui.RGB(255, 0, 255)
	opts.DarkTheme = &dark
	term, err := terminal.New(opts)
	if err != nil {
		_ = left.Close()
		t.Fatal(err)
	}
	tab.Term, tab.RootPane = term, NewLeafPane("cursor-pane", term, nil)
	c.Sessions = append(c.Sessions, tab)
	term.Feed([]byte("#"))
	tt := ui.NewTesterWith(func(u *ui.Context) { terminal.View(u, term).Fill() }, 180, 90, ui.TesterOptions{Dark: true})
	cursorBounds := func() image.Rectangle {
		tt.Frame()
		img := tt.Image()
		var bounds image.Rectangle
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				if img.RGBAAt(x, y) == (color.RGBA{R: 255, B: 255, A: 255}) {
					bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		return bounds
	}
	compact := cursorBounds()
	oldFont := opts.Font
	oldFont.LineHeight = 1.35
	term.SetFont(oldFont)
	tall := cursorBounds()
	if compact.Dx() < 1 || compact.Dx() > 3 || compact.Dy() < 10 ||
		compact.Dx() != tall.Dx() || 5*compact.Dy() > 4*tall.Dy() {
		t.Fatalf("rendered bar = %v at 1.0 line height and %v at 1.35; want a crisp bar at least 20%% shorter", compact.Size(), tall.Size())
	}
	t.Logf("rendered bar: %v px (previous line height: %v px)", compact.Size(), tall.Size())
	term.SetFont(opts.Font)
	for _, tc := range []struct {
		style string
		blink bool
		shape terminal.CursorStyle
		seq   string
	}{
		{"underline", true, terminal.CursorUnderline, "\x1b[3 q"},
		{"block", false, terminal.CursorBlock, "\x1b[2 q"},
		{"bar", false, terminal.CursorBar, "\x1b[6 q"},
	} {
		c.SetTerminalCursor(tc.style, tc.blink)
		next := c.buildTerminalOptions(nil, nil, "")
		if c.Prefs.TermCursorStyle != tc.style || c.Prefs.TermCursorBlink != tc.blink ||
			next.Cursor != tc.shape || next.NoBlink != !tc.blink || string(c.terminalCursorDECSCUSR()) != tc.seq {
			t.Fatalf("cursor preference %q blinking=%t did not reach new terminal options and DECSCUSR", tc.style, tc.blink)
		}
		live := cursorBounds()
		ok := false
		switch tc.shape {
		case terminal.CursorUnderline:
			ok = live.Dy() == compact.Dx() && live.Dx() > live.Dy()
		case terminal.CursorBlock:
			ok = live.Dy() == compact.Dy() && live.Dx() > compact.Dx()
		case terminal.CursorBar:
			ok = live.Size() == compact.Size()
		}
		if !ok {
			t.Fatalf("open pane did not render cursor %q: %v px", tc.style, live.Size())
		}
	}
}

func TestTerminalWorkspacePreferencesPersist(t *testing.T) {
	c, _ := newPhase1TestController(t)
	conn := core.Connection{}
	for _, tc := range []struct{ preference, dial int }{{0, 30}, {60, 60}, {-1, 0}} {
		if tc.preference != 0 {
			c.SetSSHKeepAliveSec(tc.preference)
		}
		if got := c.sshConnectionForDial(conn).KeepAliveSec; got != tc.dial {
			t.Fatalf("keepalive %d dialed with %d, want %d", tc.preference, got, tc.dial)
		}
	}
	if got := c.sshConnectionForDial(core.Connection{KeepAliveSec: 15}).KeepAliveSec; got != 15 {
		t.Fatalf("host keepalive override = %d, want 15", got)
	}

	tab := &SessionTab{ID: "sftp-policy"}
	prompted := false
	c.postUITest = func(fn func()) {
		fn()
		if dlg := c.PendingConflict; dlg != nil {
			prompted = true
			c.PendingConflict = nil
			dlg.ReplyCh <- conflictReply{action: mewosftp.ConflictRename}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, tc := range []struct {
		policy string
		action mewosftp.ConflictAction
		ask    bool
	}{
		{"", mewosftp.ConflictRename, true},
		{"overwrite", mewosftp.ConflictOverwrite, false},
		{" Skip ", mewosftp.ConflictSkip, false},
	} {
		if tc.policy != "" {
			c.SetSFTPConflictPolicy(tc.policy)
		}
		prompted = false
		got, all, err := c.sftpConflictPrompt(tab)(ctx, mewosftp.ConflictPrompt{Direction: "upload", RelPath: "existing.txt"})
		if got != tc.action || all != !tc.ask || prompted != tc.ask || err != nil {
			t.Fatalf("SFTP policy %q: action=%v, all=%t, prompted=%t, err=%v", tc.policy, got, all, prompted, err)
		}
	}
	c.SetTerminalCursor(" Underline ", true)
	c.SetTerminalFontSize(9.5)
	if c.settingsSavedAt.IsZero() {
		t.Fatal("queued preference saves did not update the settings confirmation time")
	}
	c.Close()
	reopened, err := NewController(context.Background(), c.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	opts := reopened.buildTerminalOptions(nil, nil, "")
	if opts.Font.Size != 9.5 || opts.Cursor != terminal.CursorUnderline || opts.NoBlink ||
		reopened.effectiveSSHKeepAliveSec() != -1 || reopened.effectiveSFTPConflictPolicy() != "skip" {
		t.Fatalf("updated workspace preferences did not survive reopening: %+v", reopened.Prefs)
	}
}

func TestTopbarSyncButtonBorderMatchesSearch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		width  int
		height float32
	}{
		{"desktop", 1220, 28},
		{"compact", 420, compactControlSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			c.SyncSettings.Backend, c.SyncSettings.SignedIn = SyncBackendMewoCloud, true
			tt := newDualWorkspaceTester(c, tc.width, 560)
			inTopbar := func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }
			search := dualControlAt(t, tt, "搜索", inTopbar)
			sync := dualControlAt(t, tt, c.syncIndicator(), inTopbar)
			if tc.name == "desktop" {
				if label, ok := tt.Find("同步"); !ok || label.W <= 0 || label.H <= 0 {
					t.Fatal("desktop sync button is missing its visible label")
				}
			}
			if search.H != tc.height || sync.H != search.H || sync.Y != search.Y {
				t.Fatalf("search = %+v, sync = %+v; want %g-DIP buttons on the same row", search, sync, tc.height)
			}

			p := c.workspacePalette(c.isDark())
			img := tt.Image()
			near := func(got color.RGBA, want ui.Color) bool {
				return max(absPixelDelta(got.R, want.R), absPixelDelta(got.G, want.G), absPixelDelta(got.B, want.B)) <= 1
			}
			for _, r := range []ui.Rect{search, sync} {
				x, y := int(r.X+r.W/2), int(r.Y)
				border, inset := img.RGBAAt(x, y), img.RGBAAt(x, y+1)
				if !near(border, p.BorderSubtle.Over(p.Chassis)) || !near(inset, p.Chassis) {
					t.Fatalf("button %+v border / inset pixels = %v / %v; want a 1px subtle border", r, border, inset)
				}
			}

			clickDualRect(tt, search)
			if !c.CmdPaletteOpen {
				t.Fatal("search did not open the command palette")
			}
			c.CmdPaletteOpen = false
			tt.Frame()
			clickDualRect(tt, sync)
			if !c.SettingsOpen || c.SettingsPage != settingsDataSync {
				t.Fatal("sync did not open the sync settings")
			}
		})
	}
}
