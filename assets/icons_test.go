package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"
)

func TestRuntimeIconsKeepTheAttachedLogo(t *testing.T) {
	if unsupported := AppLogo().Unsupported(); len(unsupported) != 0 {
		t.Fatalf("logo uses unsupported SVG features: %v", unsupported)
	}
	for _, tc := range []struct {
		name string
		size int
		data []byte
	}{{"window", 256, AppIconPNG()}, {"tray", 32, TrayIconPNG()}} {
		t.Run(tc.name, func(t *testing.T) {
			img, err := png.Decode(bytes.NewReader(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			if want := image.Rect(0, 0, tc.size, tc.size); img.Bounds() != want {
				t.Fatalf("logo bounds = %v, want %v", img.Bounds(), want)
			}
			for _, point := range []struct {
				x, y int // Coordinates in the original 512×512 SVG.
				want color.NRGBA
			}{
				{0, 0, color.NRGBA{}},
				{256, 64, color.NRGBA{0x16, 0x18, 0x1D, 0xFF}},
				{288, 224, color.NRGBA{0xEC, 0xEF, 0xF4, 0xFF}},
				{304, 312, color.NRGBA{0x10, 0xB9, 0x81, 0xFF}},
			} {
				got := color.NRGBAModel.Convert(img.At(point.x*tc.size/512, point.y*tc.size/512))
				if got != point.want {
					t.Errorf("logo pixel at (%d, %d) = %v, want %v", point.x, point.y, got, point.want)
				}
			}
		})
	}
}

func TestBundleLogoMatchesTheCanonicalSVG(t *testing.T) {
	f, err := os.Open("mewossh_icon.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	configured, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := png.Decode(bytes.NewReader(renderIconPNG(1024)))
	if err != nil {
		t.Fatal(err)
	}
	want := image.NewRGBA(expected.Bounds())
	draw.Draw(want, want.Bounds(), expected, want.Bounds().Min, draw.Src)
	got := image.NewRGBA(configured.Bounds())
	draw.Draw(got, got.Bounds(), configured, got.Bounds().Min, draw.Src)
	if got.Bounds() != want.Bounds() || !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("bundle logo is stale; run go generate ./assets")
	}
}
