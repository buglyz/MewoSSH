package assets

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

var (
	iconOnce   sync.Once
	appIconBuf []byte
	trayBuf    []byte
)

// AppIconPNG returns a crisp 256x256 pure-Go rasterized application icon PNG.
func AppIconPNG() []byte {
	iconOnce.Do(initIcons)
	return appIconBuf
}

// TrayIconPNG returns a crisp 32x32 pure-Go rasterized system tray icon PNG.
func TrayIconPNG() []byte {
	iconOnce.Do(initIcons)
	return trayBuf
}

func initIcons() {
	appIconBuf = renderBrandPNG(256)
	trayBuf = renderBrandPNG(32)
}

func renderBrandPNG(size int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	fSize := float64(size)

	bgCol := color.RGBA{R: 24, G: 24, B: 27, A: 255}       // #18181B Obsidian
	rimCol := color.RGBA{R: 52, G: 52, B: 60, A: 255}      // Subtle Titanium Rim
	fgCol := color.RGBA{R: 244, G: 244, B: 245, A: 255}    // #F4F4F5 Prompt Chevron
	vermCol := color.RGBA{R: 229, G: 77, B: 46, A: 255}    // #E54D2E Signal Vermilion Cursor

	radius := fSize * 0.22
	pad := fSize * 0.06
	strokeW := math.Max(1.6, fSize*0.085)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			sd := sdRoundRect(px-fSize/2, py-fSize/2, fSize/2-pad, fSize/2-pad, radius)
			if sd > 0.7 {
				continue
			}
			alpha := clamp01(0.7 - sd)
			col := bgCol
			if sd > -math.Max(1.0, fSize*0.025) {
				col = rimCol
			}

			// Terminal chevron '>'
			d1 := distSegment(px, py, fSize*0.28, fSize*0.33, fSize*0.48, fSize*0.50)
			d2 := distSegment(px, py, fSize*0.48, fSize*0.50, fSize*0.28, fSize*0.67)
			dChev := math.Min(d1, d2)
			if dChev < strokeW*0.55 {
				t := clamp01(strokeW*0.55 - dChev + 0.5)
				col = blendRGBA(col, fgCol, t)
			}

			// Vermilion cursor bar '_'
			dCur := distSegment(px, py, fSize*0.54, fSize*0.67, fSize*0.73, fSize*0.67)
			if dCur < strokeW*0.55 {
				t := clamp01(strokeW*0.55 - dCur + 0.5)
				col = blendRGBA(col, vermCol, t)
			}

			col.A = uint8(float64(col.A) * alpha)
			img.SetRGBA(x, y, col)
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func sdRoundRect(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - r
}

func distSegment(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	l2 := vx*vx + vy*vy
	t := 0.0
	if l2 > 0 {
		t = clamp01((wx*vx + wy*vy) / l2)
	}
	dx := px - (ax + t*vx)
	dy := py - (ay + t*vy)
	return math.Hypot(dx, dy)
}

func blendRGBA(a, b color.RGBA, t float64) color.RGBA {
	return color.RGBA{
		R: uint8(float64(a.R)*(1-t) + float64(b.R)*t),
		G: uint8(float64(a.G)*(1-t) + float64(b.G)*t),
		B: uint8(float64(a.B)*(1-t) + float64(b.B)*t),
		A: 255,
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
