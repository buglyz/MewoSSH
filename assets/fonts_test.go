package assets

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/font/sfnt"
)

func TestRegisterFonts(t *testing.T) {
	start := time.Now()
	RegisterFonts()
	t.Logf("RegisterFonts first call: %s", time.Since(start))

	registeredFamilies := func() []string {
		var names []string
		for _, family := range ui.FontFamilies() {
			if family.Registered {
				names = append(names, family.Name)
			}
		}
		return names
	}
	families := registeredFamilies()
	for _, name := range []string{"HarmonyOS Sans", "HarmonyOS Sans SC", "JetBrains Mono", "JetBrainsMono Nerd Font Mono"} {
		if !slices.Contains(families, name) {
			t.Errorf("family %q was not registered; registered families: %v", name, families)
		}
	}

	start = time.Now()
	RegisterFonts()
	t.Logf("RegisterFonts repeat call: %s", time.Since(start))
	if got := registeredFamilies(); !slices.Equal(got, families) {
		t.Errorf("repeat registration changed families from %v to %v", families, got)
	}
}

func TestEmbeddedFonts(t *testing.T) {
	for _, face := range []struct {
		name, symbols string
		data          []byte
	}{
		{"HarmonyOS Sans SC Regular", "中文连接", harmonyRegularTTF},
		{"HarmonyOS Sans SC Bold", "中文连接", harmonyBoldTTF},
		{"JetBrains Mono", "┌─┐", jbMonoRegularTTF},
		{TerminalFontName, "┌─┐\ue0b0\uf09b\ue73c", jbNerdMonoRegularTTF},
	} {
		t.Run(face.name, func(t *testing.T) {
			if len(face.data) < 4 {
				t.Fatalf("font payload is truncated: %d bytes", len(face.data))
			}
			switch magic := string(face.data[:4]); magic {
			case "\x00\x01\x00\x00", "OTTO":
			default:
				t.Fatalf("unexpected font signature %q", magic)
			}
			font, err := sfnt.Parse(face.data)
			if err != nil {
				t.Fatal(err)
			}
			var buf sfnt.Buffer
			checkGlyph := func(r rune) {
				t.Helper()
				if glyph, err := font.GlyphIndex(&buf, r); err != nil || glyph == 0 {
					t.Errorf("missing glyph for %U: index=%d, err=%v", r, glyph, err)
				}
			}
			for r := ' '; r <= '~'; r++ {
				checkGlyph(r)
			}
			for _, r := range face.symbols {
				checkGlyph(r)
			}
		})
	}
}
