package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	fontImportFixture  = "../../../assets/fonts/JetBrainsMono-Regular.ttf"
	defaultNerdStack   = assets.TerminalFontName + ", HarmonyOS Sans, HarmonyOS Sans SC, monospace"
	terminalMonoSwitch = "终端同步使用自定义等宽"
)

func TestAppPreferencesCustomFontsJSON(t *testing.T) {
	want := AppPreferences{
		Font: theme.FontCustomSans,
		CustomFonts: theme.CustomFontsConfig{
			SansPath: "fonts/sans.ttf", SerifPath: "fonts/serif.otf", MonoPath: "fonts/mono.ttf", UseMonoInTerm: true,
		},
		Backdrop: &defaultBackdropConfig,
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got AppPreferences
	if err := json.Unmarshal(data, &got); err != nil || got != want {
		t.Fatalf("preference round trip = %+v, %v; want %+v", got, err, want)
	}
	data, err = json.Marshal(AppPreferences{Font: theme.FontHarmony})
	if err != nil || strings.Contains(string(data), `"custom_fonts"`) {
		t.Fatalf("unused font settings should be omitted: %s, %v", data, err)
	}
}

func fontTestController(t *testing.T) (*Controller, <-chan func()) {
	t.Helper()
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	posted := make(chan func(), 16)
	c.postUITest = func(fn func()) { posted <- fn }
	return c, posted
}

func importFontForTest(t *testing.T, c *Controller, posted <-chan func(), slot theme.FontSlot, src string) {
	t.Helper()
	before := c.Prefs
	c.ImportCustomFontAsync(slot, src)
	if !c.customFontBusy[slot] || c.Prefs != before || len(c.Toasts) == 0 || c.Toasts[0].Kind != ToastLoading {
		t.Fatal("import should show progress before applying any change to preferences")
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for c.customFontBusy[slot] {
		select {
		case apply := <-posted:
			apply()
		case <-timeout.C:
			t.Fatalf("no UI completion for %s", slot)
		}
	}
}

func TestImportCustomFontAsyncUpdatesWorkspaceAndPersists(t *testing.T) {
	c, posted := fontTestController(t)
	src, err := filepath.Abs(fontImportFixture)
	if err != nil {
		t.Fatal(err)
	}
	ed := &EditorSession{EdState: &editor.State{}, DiffState: &editor.DiffState{}}
	tab := &SessionTab{ID: "font-previews", IsLocal: true, Title: "本机终端", Editor: ed, State: SessionDisconnected}
	c.Sessions = append(c.Sessions, tab)

	importFontForTest(t, c, posted, theme.FontSlotSans, src)
	sans := c.resolvedCustomFonts.SansAlias
	sansPath := c.Prefs.CustomFonts.SansPath
	if c.Prefs.Font != theme.FontCustomSans || !strings.HasPrefix(sans, "Mewo Custom Sans ") ||
		filepath.Dir(sansPath) != filepath.Join(c.DataDir, "fonts") || c.uiFontFamily() != sans+", "+theme.UIFont {
		t.Fatalf("custom sans preference and font family were not applied: %+v, %q", c.Prefs, c.uiFontFamily())
	}
	if !slices.ContainsFunc(ui.FontFamilies(), func(f ui.FontFamily) bool { return f.Registered && f.Name == sans }) {
		t.Fatalf("mygo did not register the neutral alias %q", sans)
	}
	importFontForTest(t, c, posted, theme.FontSlotSerif, src)
	importFontForTest(t, c, posted, theme.FontSlotMono, src)
	serif, mono := c.resolvedCustomFonts.SerifAlias, c.resolvedCustomFonts.MonoAlias
	wantUI, wantCode := serif+", "+theme.UIFont, mono+", "+theme.MonoFont
	if !strings.HasPrefix(serif, "Mewo Custom Serif ") || !strings.HasPrefix(mono, "Mewo Custom Mono ") ||
		c.Prefs.Font != theme.FontCustomSerif || c.uiFontFamily() != wantUI || c.codeFontFamily() != wantCode ||
		ed.EdState.Font.Family != wantCode || ed.DiffState.Font.Family != wantCode {
		t.Fatalf("UI, editor and diff did not use their custom font stacks: UI=%q code=%q", c.uiFontFamily(), c.codeFontFamily())
	}
	initialFont := c.terminalFont()
	if initialFont.Family != defaultNerdStack {
		t.Fatalf("import alone changed terminal font to %q", initialFont.Family)
	}

	c.OpenSettings()
	tester := ui.NewTesterWith(func(u *ui.Context) {
		c.View(u)
		if u.Theme().Font != wantUI {
			t.Errorf("main window uses %q, want %q", u.Theme().Font, wantUI)
		}
	}, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ui.NewTester(func(u *ui.Context) {
		c.renderDetachedWindowView(u, tab)
		if u.Theme().Font != wantUI {
			t.Errorf("detached window uses %q, want %q", u.Theme().Font, wantUI)
		}
	}, 1120, 720)
	if _, found := tester.AccessByRole(ui.RoleSwitch, terminalMonoSwitch); found || !tester.HasText("已导入 3 项") {
		t.Fatal("the font disclosure should start collapsed and report the imported slots")
	}
	clickSettingsControl(t, tester, "本机自定义字体")
	for _, label := range []string{"自定义无衬线", "自定义衬线", "自定义等宽", "已导入"} {
		if _, ok := tester.Find(label); !ok {
			t.Errorf("settings are missing %q: %v", label, tester.Texts())
		}
	}
	clickSettingsControl(t, tester, terminalMonoSwitch)
	font := c.terminalFont()
	if !c.Prefs.CustomFonts.UseMonoInTerm || font.Family != mono+", "+defaultNerdStack ||
		font.Size != initialFont.Size || font.CellWidth != initialFont.CellWidth || font.LineHeight != initialFont.LineHeight ||
		!slices.Equal(font.Features, initialFont.Features) {
		t.Fatalf("terminal sync changed the fallback or grid contract: %+v", font)
	}

	// Replacement errors leave the selected font usable and reveal no source path.
	saved := c.Prefs.CustomFonts
	missing := filepath.Join(t.TempDir(), filepath.Base(src))
	importFontForTest(t, c, posted, theme.FontSlotSerif, missing)
	tester.Frame()
	if c.Toasts[0].Kind != ToastError || !tester.HasText("导入自定义衬线失败") || c.Prefs.CustomFonts != saved || c.uiFontFamily() != wantUI {
		t.Fatal("failed replacement did not keep the previous selection and show an error")
	}
	texts := tester.Texts()
	for _, a := range tester.AccessAll() {
		texts = append(texts, a.Name, a.Value, a.Description)
	}
	for _, txt := range texts {
		for _, private := range []string{"jetbrains", "Mewo Custom", src, missing, saved.SansPath, saved.SerifPath, saved.MonoPath} {
			if strings.Contains(strings.ToLower(txt), strings.ToLower(private)) {
				t.Errorf("font identity leaked in the settings: %q", txt)
			}
		}
	}

	c.Close()
	reopened, err := NewController(context.Background(), c.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Prefs.CustomFonts != saved || reopened.uiFontFamily() != wantUI ||
		reopened.codeFontFamily() != wantCode || reopened.terminalFont().Family != font.Family {
		t.Fatalf("saved fonts were not resolved on restart: %+v", reopened.Prefs)
	}
}

func TestClearCustomFontResetsHarmony(t *testing.T) {
	c, posted := fontTestController(t)
	importFontForTest(t, c, posted, theme.FontSlotSans, fontImportFixture)
	managed := c.Prefs.CustomFonts.SansPath
	c.OpenSettings()
	tester := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickSettingsControl(t, tester, "本机自定义字体")
	clickSettingsControl(t, tester, "清除自定义无衬线")
	if c.Prefs.Font != theme.FontHarmony || c.uiFontFamily() != theme.UIFont ||
		c.Prefs.CustomFonts.HasSlot(theme.FontSlotSans) || c.resolvedCustomFonts.SansAlias != "" {
		t.Fatalf("clearing the active slot did not restore HarmonyOS Sans: %+v", c.Prefs)
	}
	if _, err := os.Stat(managed); err != nil {
		t.Fatalf("clear should leave the shared managed copy intact: %v", err)
	}
	if tester.HasText("清除自定义无衬线") || !tester.HasText("未导入") {
		t.Fatal("cleared slot still appears imported")
	}
}

func TestCustomMonoSwitchUpdatesAnOpenTerminal(t *testing.T) {
	c, posted := fontTestController(t)
	conn, peer := net.Pipe()
	defer peer.Close()
	tab := &SessionTab{ID: "font-sync", Title: "本机终端", IsLocal: true}
	term, err := terminal.New(c.buildTerminalOptions(tab, conn, ""))
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	tab.Term = term
	c.Sessions = append(c.Sessions, tab)
	view := ui.NewTester(func(u *ui.Context) {
		terminal.View(u.Key("font-sync-term"), term).Fill()
	}, 520, 130)
	before, _ := term.Size()
	term.Feed([]byte("ongoing session"))
	// A fixture with a different advance makes a live font change observable
	// from the existing terminal's grid, without inspecting private fields.
	importFontForTest(t, c, posted, theme.FontSlotMono, "../../../assets/fonts/HarmonyOS_Sans_SC_Regular.ttf")

	c.OpenSettings()
	settings := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickSettingsControl(t, settings, "本机自定义字体")
	clickSettingsControl(t, settings, terminalMonoSwitch)
	view.Frame()
	if cols, _ := term.Size(); cols == before || !strings.Contains(term.Text(), "ongoing session") {
		t.Fatalf("terminal sync should change the open grid and keep its contents: columns %d → %d, text %q", before, cols, term.Text())
	}
	clickSettingsControl(t, settings, terminalMonoSwitch)
	view.Frame()
	if cols, _ := term.Size(); cols != before {
		t.Fatalf("turning off sync should restore the original grid: want %d columns, got %d", before, cols)
	}
}

func TestMissingSavedCustomFontShowsRecovery(t *testing.T) {
	c, posted := fontTestController(t)
	importFontForTest(t, c, posted, theme.FontSlotSans, fontImportFixture)
	c.Close()
	if err := os.Remove(c.Prefs.CustomFonts.SansPath); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewController(context.Background(), c.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.OpenSettings()
	tester := ui.NewTesterWith(reopened.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if reopened.uiFontFamily() != theme.UIFont || !tester.HasText("加载失败") || !tester.HasText("导入自定义无衬线") {
		t.Fatal("missing saved font should fall back with a visible way to re-import")
	}
}

func TestCustomFontSettingsLayout(t *testing.T) {
	c, posted := fontTestController(t)
	slots := [...]theme.FontSlot{theme.FontSlotSans, theme.FontSlotSerif, theme.FontSlotMono}
	for _, slot := range slots {
		importFontForTest(t, c, posted, slot, fontImportFixture)
	}
	c.OpenSettings()
	c.SettingsQuery = "自定义字体"
	for _, viewport := range [][2]int{{1200, 800}, {420, 760}} {
		w, h := viewport[0], viewport[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			tester := ui.NewTesterWith(c.View, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			modal, ok := tester.AccessByRole(ui.RoleDialog, "设置")
			if !ok {
				t.Fatal("settings modal is missing")
			}
			if control, found := tester.AccessByRole(ui.RoleSwitch, terminalMonoSwitch); found && (control.Offscreen || control.Bounds.H < 36) {
				// The disclosure is expanded by search. Bring all three slots
				// and the terminal option into the same compact viewport.
				r := modal.Bounds
				tester.Scroll(r.X+r.W*0.75, r.Y+r.H*0.6, 0, 140)
				tester.Frame()
			}
			actionBounds := func(name string, role ui.Role) ui.Rect {
				t.Helper()
				a, found := tester.AccessByRole(role, name)
				r, m := a.Bounds, modal.Bounds
				if !found || a.Offscreen || r.W < 36 || r.H < 20 ||
					r.X < m.X || r.X+r.W > m.X+m.W || r.Y < m.Y || r.Y+r.H > m.Y+m.H {
					t.Fatalf("%q is clipped or outside the settings: bounds=%+v modal=%+v", name, r, m)
				}
				return r
			}
			var bottom float32
			for _, slot := range slots {
				importBtn := actionBounds("导入"+slot.Label(), ui.RoleButton)
				clearBtn := actionBounds("清除"+slot.Label(), ui.RoleButton)
				if importBtn.Y < bottom || importBtn.X+importBtn.W > clearBtn.X || importBtn.Y != clearBtn.Y {
					t.Fatalf("%s actions overlap or misalign: import=%+v clear=%+v", slot, importBtn, clearBtn)
				}
				bottom = clearBtn.Y + clearBtn.H
			}
			if toggle := actionBounds(terminalMonoSwitch, ui.RoleSwitch); toggle.Y < bottom {
				t.Fatalf("terminal toggle overlaps the font slots: %+v", toggle)
			}
		})
	}
}
