package theme

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCustomAccentMaintainsContrastOnWorkspaceSurfaces(t *testing.T) {
	for _, scheme := range []ColorScheme{SchemeJade, SchemeGlacier, SchemeIris, SchemeAmber} {
		for _, dark := range []bool{false, true} {
			base := WorkspacePalette(dark, scheme)
			for _, color := range []ui.Color{ui.Hex("#000000"), ui.Hex("#FFFFFF"), ui.Hex("#999999"), ui.Hex("#1111F9"), ui.Hex("#FED100")} {
				p := base.WithCustomAccent(color)
				for _, bg := range []ui.Color{p.Chassis, p.Island, p.SubSheet, p.Dock} {
					a, b := luminance(p.Accent), luminance(bg)
					if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 4.5 {
						t.Errorf("%s dark=%v, accent %v on %v: contrast %.2f", scheme, dark, p.Accent, bg, ratio)
					}
				}
				if p.Live != base.Live || p.Vermilion != base.Vermilion || p.Island != base.Island {
					t.Fatalf("custom accent changed semantic colors or base surfaces for %s", scheme)
				}
			}
		}
	}
}
