package theme

import (
	"fmt"
	"image"
	"math"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
)

const DefaultWallpaperPresetID = "preset://jade-aurora"

// WallpaperPreset identifies a built-in wallpaper and its small picker sample.
type WallpaperPreset struct {
	ID, Label string
	Swatch    *ui.Bitmap
}

type meshGlow struct {
	x, y, spreadX, spreadY float64
	color                  uint32
}

type wallpaperMesh struct {
	id, label string
	from, to  uint32
	glows     [3]meshGlow
}

var wallpaperMeshes = [...]wallpaperMesh{
	{DefaultWallpaperPresetID, "极光青玉", 0x07182C, 0x132E50, [3]meshGlow{
		{0.15, 0.82, 0.32, 0.31, 0x245D80},
		{0.52, 0.34, 0.36, 0.28, 0x137B75},
		{0.81, 0.12, 0.21, 0.25, 0x80D3A8},
	}},
	{"preset://deep-fjord", "深海暮蓝", 0x080C2A, 0x10294D, [3]meshGlow{
		{0.91, 0.84, 0.39, 0.32, 0x0A647B},
		{0.28, 0.51, 0.31, 0.27, 0x245CB0},
		{0.11, 0.15, 0.25, 0.19, 0x7277B5},
	}},
	{"preset://amber-mist", "暖雾琥珀", 0x221524, 0x482A3A, [3]meshGlow{
		{0.11, 0.85, 0.37, 0.33, 0x784562},
		{0.49, 0.43, 0.38, 0.30, 0xAD5846},
		{0.79, 0.25, 0.27, 0.31, 0xE7B16B},
	}},
	{"preset://obsidian-glow", "曜石微光", 0x0C1020, 0x1D1731, [3]meshGlow{
		{0.24, 0.15, 0.29, 0.28, 0x36466A},
		{0.68, 0.75, 0.31, 0.31, 0x4E3467},
		{0.88, 0.92, 0.19, 0.21, 0x87748F},
	}},
}

var wallpaperSwatches = sync.OnceValue(func() []WallpaperPreset {
	options := make([]WallpaperPreset, 0, len(wallpaperMeshes))
	for _, mesh := range wallpaperMeshes {
		options = append(options, WallpaperPreset{mesh.id, mesh.label, ui.NewBitmap(mesh.render(64, 36))})
	}
	return options
})

func WallpaperPresets() []WallpaperPreset { return slices.Clone(wallpaperSwatches()) }

// PresetBitmapFor generates a built-in 2560×1440 wallpaper and shares it
// across windows through the manager's bounded bitmap cache. Call from a worker.
func (m *WallpaperManager) PresetBitmapFor(id string, blurRadius float32) (*ui.Bitmap, image.Point, error) {
	for _, mesh := range wallpaperMeshes {
		if mesh.id != id {
			continue
		}
		blur := 0
		if radius := clampBackdropValue(blurRadius, 0, maxWallpaperBlur, 0); radius > 0.5 {
			blur = int(math.Round(float64(radius)))
		}
		key := wallpaperCacheKey{path: id, blur: blur}
		m.cacheMu.Lock()
		defer m.cacheMu.Unlock()
		for i, entry := range m.cache {
			if entry.key == key {
				copy(m.cache[i:], m.cache[i+1:])
				m.cache[len(m.cache)-1] = entry
				return entry.bitmap, entry.size, nil
			}
		}
		img := mesh.render(defaultWallpaperDim, defaultWallpaperDim*9/16)
		if blur > 0 {
			blurWallpaper(img, float64(blur))
		}
		entry := wallpaperCacheEntry{key, ui.NewBitmap(img), img.Bounds().Size()}
		if len(m.cache) == wallpaperCacheLimit {
			copy(m.cache, m.cache[1:])
			m.cache[len(m.cache)-1] = entry
		} else {
			m.cache = append(m.cache, entry)
		}
		return entry.bitmap, entry.size, nil
	}
	return nil, image.Point{}, fmt.Errorf("unknown wallpaper preset %q", id)
}

func (mesh wallpaperMesh) render(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rgb := func(hex uint32) [3]float32 {
		return [3]float32{float32(uint8(hex >> 16)), float32(uint8(hex >> 8)), float32(uint8(hex))}
	}
	start, end := rgb(mesh.from), rgb(mesh.to)
	var gx, gy [3][]float32
	var colors [3][3]float32
	// Gaussian lobes separate into two axes. Precompute them once per
	// column and row rather than calling Exp at every output pixel.
	axis := func(n int, center, spread float64) []float32 {
		values := make([]float32, n)
		for i := range values {
			d := (float64(i)/float64(n-1) - center) / spread
			values[i] = float32(math.Exp(-d * d))
		}
		return values
	}
	for i, g := range mesh.glows {
		gx[i], gy[i], colors[i] = axis(w, g.x, g.spreadX), axis(h, g.y, g.spreadY), rgb(g.color)
	}
	// Subpixel ordered dithering keeps long, shallow gradients smooth.
	dither := [4][4]float32{{0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}}
	for y := range h {
		v := 0.57 * float32(y) / float32(h-1)
		for x := range w {
			t := 0.43*float32(x)/float32(w-1) + v
			var weights [3]float32
			for i := range weights {
				weights[i] = gx[i][x] * gy[i][y]
			}
			k := y*img.Stride + x*4
			for ch := range start {
				value := start[ch] + (end[ch]-start[ch])*t
				for i, weight := range weights {
					value += (colors[i][ch] - value) * weight
				}
				img.Pix[k+ch] = uint8(value + dither[y&3][x&3]/16)
			}
			img.Pix[k+3] = 255
		}
	}
	return img
}
