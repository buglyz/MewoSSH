package theme

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	customFontFixture = "../../../assets/fonts/JetBrainsMono-Regular.ttf"
	testNerdFace      = "JetBrainsMono Nerd Font Mono"
	testTerminalStack = testNerdFace + ", HarmonyOS Sans, HarmonyOS Sans SC, monospace"
)

func TestCustomFontsConfigValueAndLabels(t *testing.T) {
	base := CustomFontsConfig{UseMonoInTerm: true}
	if base.HasAny() {
		t.Fatal("terminal preference alone should not select a font")
	}
	cfg := base
	for _, tc := range []struct {
		slot  FontSlot
		label string
	}{
		{FontSlotSans, "自定义无衬线"},
		{FontSlotSerif, "自定义衬线"},
		{FontSlotMono, "自定义等宽"},
	} {
		if got := tc.slot.Label(); got != tc.label {
			t.Errorf("%q label = %q, want %q", tc.slot, got, tc.label)
		}
		path := string(tc.slot) + ".ttf"
		cfg = cfg.WithPath(tc.slot, path)
		if !cfg.HasSlot(tc.slot) || cfg.PathFor(tc.slot) != path || base.HasSlot(tc.slot) {
			t.Fatalf("WithPath did not set %q on the copy only: %+v", tc.slot, cfg)
		}
	}
	if !cfg.HasAny() || cfg.WithPath(FontSlotMono, "").HasSlot(FontSlotMono) {
		t.Fatal("slot presence did not follow the saved path")
	}
	data, err := json.Marshal(cfg)
	const want = `{"sans_path":"sans.ttf","serif_path":"serif.ttf","mono_path":"mono.ttf","use_mono_in_term":true}`
	if err != nil || string(data) != want {
		t.Fatalf("marshal = %s, %v; want %s", data, err, want)
	}
	var restored CustomFontsConfig
	if err := json.Unmarshal(data, &restored); err != nil || restored != cfg {
		t.Fatalf("round trip = %+v, %v; want %+v", restored, err, cfg)
	}
}

func TestCustomFontManagerImportAndReload(t *testing.T) {
	dataDir := t.TempDir()
	manager := NewCustomFontManager(dataDir)
	data := readFontFixture(t)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	wantPath := filepath.Join(dataDir, "fonts", hash+".ttf")
	// Identical bytes with a different name and extension still use one copy.
	renamed := filepath.Join(t.TempDir(), "private-font.otf")
	if err := os.WriteFile(renamed, data, 0o600); err != nil {
		t.Fatal(err)
	}

	slots := []struct {
		slot  FontSlot
		alias string
	}{
		{FontSlotSans, "Mewo Custom Sans " + hash[:8]},
		{FontSlotSerif, "Mewo Custom Serif " + hash[:8]},
		{FontSlotMono, "Mewo Custom Mono " + hash[:8]},
	}
	var cfg CustomFontsConfig
	for _, tc := range slots {
		path, alias, err := manager.ImportSlot(tc.slot, customFontFixture)
		if err != nil || path != wantPath || alias != tc.alias {
			t.Fatalf("ImportSlot(%q) = %q, %q, %v; want %q, %q", tc.slot, path, alias, err, wantPath, tc.alias)
		}
		cfg = cfg.WithPath(tc.slot, path)
	}
	stamp := time.Date(2020, 1, 2, 3, 4, 6, 0, time.UTC)
	if err := os.Chtimes(wantPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh := NewCustomFontManager(dataDir)
	for _, tc := range slots {
		path, alias, err := manager.ImportSlot(tc.slot, renamed)
		if err != nil || path != wantPath || alias != tc.alias {
			t.Fatalf("re-import of %q = %q, %q, %v; want %q, %q", tc.slot, path, alias, err, wantPath, tc.alias)
		}
		if got, err := fresh.EnsureLoaded(tc.slot, path); err != nil || got != tc.alias {
			t.Errorf("fresh EnsureLoaded(%q) = %q, %v; want %q", tc.slot, got, err, tc.alias)
		}
	}
	if info, err := os.Stat(wantPath); err != nil || !info.ModTime().Equal(before.ModTime()) {
		t.Fatalf("re-import rewrote the managed copy: %v, %v", info, err)
	}
	entries, err := os.ReadDir(filepath.Dir(wantPath))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(wantPath) {
		t.Fatalf("expected one managed copy, got %v, %v", entries, err)
	}
	if stored, err := os.ReadFile(wantPath); err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("managed copy differs from the fixture: %v", err)
	}

	resolved := fresh.EnsureAll(cfg)
	if resolved.SansAlias != slots[0].alias || resolved.SerifAlias != slots[1].alias ||
		resolved.MonoAlias != slots[2].alias || len(resolved.Errors) != 0 {
		t.Fatalf("EnsureAll = %+v", resolved)
	}
	registered := make(map[string]bool)
	for _, family := range ui.FontFamilies() {
		registered[family.Name] = family.Registered
	}
	for _, tc := range slots {
		if !registered[tc.alias] {
			t.Errorf("%q was not registered in mygo", tc.alias)
		}
	}
}

func TestCustomFontFilenameMatchesHeader(t *testing.T) {
	for _, tc := range []struct{ header, ext string }{
		{"\x00\x01\x00\x00", ".ttf"},
		{"true", ".ttf"},
		{"ttcf", ".ttf"},
		{"OTTO", ".otf"},
	} {
		name, err := customFontFilename([]byte(tc.header))
		if err != nil || filepath.Ext(name) != tc.ext {
			t.Errorf("header %q: filename = %q, %v; want %s extension", tc.header, name, err, tc.ext)
		}
	}
}

func TestCustomFontManagerRejectsInvalidImports(t *testing.T) {
	dir := t.TempDir()
	manager := NewCustomFontManager(dir)
	reject := func(path, want string) {
		t.Helper()
		if saved, alias, err := manager.ImportSlot(FontSlotSans, path); saved != "" || alias != "" ||
			err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ImportSlot(%s) = %q, %q, %v; want error %q", filepath.Base(path), saved, alias, err, want)
		}
	}
	for _, tc := range []struct{ name, data, want string }{
		{"text.ttf", "not a font", "仅支持 .ttf / .otf 字体文件"},
		{"png.ttf", "\x89PNG\r\n\x1a\n", "仅支持 .ttf / .otf 字体文件"},
		{"header-only.ttf", "\x00\x01\x00\x00", "字体文件无法加载"},
	} {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		reject(path, tc.want)
	}
	reject(dir, "请选择一个字体文件")

	large, err := os.CreateTemp(dir, "large-*.ttf")
	if err != nil {
		t.Fatal(err)
	}
	err = large.Truncate(maxCustomFontFileSize + 1)
	closeErr := large.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create oversized font: %v, %v", err, closeErr)
	}
	reject(large.Name(), "32 MiB")
	if _, err := os.Stat(filepath.Join(dir, "fonts")); !os.IsNotExist(err) {
		t.Fatalf("rejected imports should not create a font library: %v", err)
	}
	if alias, err := manager.EnsureLoaded(FontSlotMono, customFontFixture); err == nil || alias != "" {
		t.Fatalf("EnsureLoaded should reject an unmanaged path: %q, %v", alias, err)
	}
}

func TestCustomFontManagerEnsureAllFallbackAndRepair(t *testing.T) {
	manager := NewCustomFontManager(t.TempDir())
	path, mono, err := manager.ImportSlot(FontSlotMono, customFontFixture)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	broken := filepath.Join(dir, "broken.ttf")
	if err := os.WriteFile(broken, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := CustomFontsConfig{
		SansPath: filepath.Join(dir, "missing.ttf"), SerifPath: broken, MonoPath: path, UseMonoInTerm: true,
	}
	resolved := manager.EnsureAll(cfg)
	if resolved.SansAlias != "" || resolved.SerifAlias != "" || resolved.MonoAlias != mono ||
		len(resolved.Errors) != 2 || resolved.Errors[FontSlotSans] == "" || resolved.Errors[FontSlotSerif] == "" {
		t.Fatalf("partial EnsureAll = %+v", resolved)
	}
	if resolved.UIFamily(FontCustomSans) != UIFont || resolved.UIFamily(FontCustomSerif) != UIFont ||
		resolved.TerminalFamily(cfg.UseMonoInTerm, testNerdFace) != mono+", "+testTerminalStack {
		t.Fatalf("a failed UI slot should fall back without affecting terminal fonts: %+v", resolved)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	resolved = manager.EnsureAll(cfg)
	if resolved.MonoAlias != "" || resolved.Errors[FontSlotMono] == "" ||
		resolved.CodeFamily(FontHarmony) != MonoFont || resolved.TerminalFamily(true, testNerdFace) != testTerminalStack {
		t.Fatalf("the removed mono font should fall back even after a cache hit: %+v", resolved)
	}

	// A changed file with a valid magic and unchanged byte count is no longer
	// the font that its managed filename identifies.
	changed := readFontFixture(t)
	changed[len(changed)-1] ^= 1
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2020, 1, 2, 3, 4, 6, 0, time.UTC)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if alias, err := manager.EnsureLoaded(FontSlotMono, path); err == nil || alias != "" {
		t.Fatalf("expected the modified managed copy to be rejected, got %q, %v", alias, err)
	}
	if saved, alias, err := manager.ImportSlot(FontSlotMono, customFontFixture); err != nil || saved != path || alias != mono {
		t.Fatalf("re-import of a damaged managed copy = %q, %q, %v; want %q, %q", saved, alias, err, path, mono)
	}
	if repaired, err := os.ReadFile(path); err != nil || bytes.Equal(repaired, changed) ||
		!bytes.Equal(repaired, readFontFixture(t)) {
		t.Fatalf("re-import did not repair the managed copy: %v", err)
	}
}

func TestCustomFontManagerConcurrentImportAndLoad(t *testing.T) {
	dir := t.TempDir()
	manager := NewCustomFontManager(dir)
	var wg sync.WaitGroup
	for _, slot := range []FontSlot{FontSlotSans, FontSlotSerif, FontSlotMono} {
		for range 3 {
			wg.Go(func() {
				path, alias, err := manager.ImportSlot(slot, customFontFixture)
				if err != nil {
					t.Error(err)
					return
				}
				if got, err := manager.EnsureLoaded(slot, path); err != nil || got != alias {
					t.Errorf("concurrent EnsureLoaded(%q) = %q, %v; want %q", slot, got, err, alias)
				}
			})
		}
	}
	wg.Wait()
	if entries, err := os.ReadDir(filepath.Join(dir, "fonts")); err != nil || len(entries) != 1 {
		t.Fatalf("concurrent imports did not share one file: %v, %v", entries, err)
	}
}

func TestResolvedCustomFontFamilies(t *testing.T) {
	fonts := ResolvedCustomFonts{
		SansAlias: "Mewo Custom Sans abcd0000", SerifAlias: "Mewo Custom Serif abcd0000", MonoAlias: "Mewo Custom Mono abcd0000",
	}
	var empty ResolvedCustomFonts
	for _, tc := range []struct {
		choice FontChoice
		wantUI string
	}{
		{FontCustomSans, fonts.SansAlias + ", " + UIFont},
		{FontCustomSerif, fonts.SerifAlias + ", " + UIFont},
		{FontCode, fonts.MonoAlias + ", " + UIFont},
		{FontSystem, FontSystem.Family()},
		{FontHarmony, UIFont},
	} {
		if got := fonts.UIFamily(tc.choice); got != tc.wantUI || !strings.Contains(got, "HarmonyOS Sans, ") {
			t.Errorf("UIFamily(%q) = %q; want %q with CJK fallback", tc.choice, got, tc.wantUI)
		}
		if got := fonts.CodeFamily(tc.choice); got != fonts.MonoAlias+", "+MonoFont || !strings.Contains(got, "HarmonyOS Sans, ") {
			t.Errorf("CodeFamily(%q) = %q; want custom mono with CJK fallback", tc.choice, got)
		}
		if got := empty.UIFamily(tc.choice); got != tc.choice.Family() {
			t.Errorf("empty UIFamily(%q) = %q; want %q", tc.choice, got, tc.choice.Family())
		}
		if got := empty.CodeFamily(tc.choice); got != tc.choice.CodeFamily() {
			t.Errorf("empty CodeFamily(%q) = %q; want %q", tc.choice, got, tc.choice.CodeFamily())
		}
	}
	for _, tc := range []struct {
		fonts ResolvedCustomFonts
		use   bool
		want  string
	}{
		{fonts, true, fonts.MonoAlias + ", " + testTerminalStack},
		{fonts, false, testTerminalStack},
		{empty, true, testTerminalStack},
		{empty, false, testTerminalStack},
	} {
		if got := tc.fonts.TerminalFamily(tc.use, testNerdFace); got != tc.want {
			t.Errorf("TerminalFamily(%v) = %q; want %q", tc.use, got, tc.want)
		}
	}
}

func TestApplyPaletteWithCustomFontFamilies(t *testing.T) {
	p := WorkspacePalette(true, SchemeJade)
	fonts := ResolvedCustomFonts{SansAlias: "Mewo Custom Sans abcd0000", MonoAlias: "Mewo Custom Mono abcd0000"}
	ui.NewTester(func(c *ui.Context) {
		for _, choice := range []FontChoice{FontHarmony, FontSystem, FontCode, FontCustomSans, FontCustomSerif, ""} {
			if got := ApplyWorkspace(c, true, SchemeJade, choice); got != p || c.Theme().Font != choice.Family() ||
				ContextMono(c) != choice.CodeFamily() || ContextMonoWithFontFamily(c, "") != ContextMono(c) {
				t.Errorf("legacy font %q: UI = %q, mono = %q", choice, c.Theme().Font, ContextMono(c))
			}
		}
		for _, choice := range []FontChoice{FontCustomSans, FontCustomSerif} {
			if choice.Family() != UIFont || choice.CodeFamily() != MonoFont {
				t.Errorf("unresolved %q should use the built-in font stacks", choice)
			}
		}
		uiStack, codeStack := fonts.UIFamily(FontCustomSans), fonts.CodeFamily(FontCustomSans)
		if got := ApplyPaletteWithFontFamily(c, p, uiStack); got != p || c.Theme().Font != uiStack ||
			ContextMonoWithFontFamily(c, codeStack) != codeStack {
			t.Errorf("custom font stacks: UI = %q, mono = %q", c.Theme().Font, ContextMonoWithFontFamily(c, codeStack))
		}
		ApplyPaletteWithFontFamily(c, p, codeStack)
		if got := ContextMono(c); got != codeStack {
			t.Errorf("ContextMono with a mono theme = %q; want %q", got, codeStack)
		}
		ApplyPaletteWithFontFamily(c, p, "")
		if c.Theme().Font != UIFont || ContextMono(c) != MonoFont {
			t.Errorf("empty UI stack: UI = %q, mono = %q", c.Theme().Font, ContextMono(c))
		}
	}, 32, 32)
}

func readFontFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(customFontFixture)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
