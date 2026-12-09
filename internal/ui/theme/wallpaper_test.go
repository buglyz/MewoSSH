package theme

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
)

func writeWallpaperBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeWallpaperImage(t *testing.T, path string, img image.Image, encode func(io.Writer, image.Image) error) {
	t.Helper()
	var data bytes.Buffer
	if err := encode(&data, img); err != nil {
		t.Fatal(err)
	}
	writeWallpaperBytes(t, path, data.Bytes())
}

func TestWallpaperManagerImportDeduplicates(t *testing.T) {
	dir := t.TempDir()
	manager := NewWallpaperManager(dir)
	if saved, err := manager.ListSaved(); err != nil || len(saved) != 0 {
		t.Fatalf("new library contains %v, err=%v", saved, err)
	}
	first := filepath.Join(dir, "original.PNG")
	writeWallpaperImage(t, first, image.NewRGBA(image.Rect(0, 0, 12, 8)), png.Encode)
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "same-image.jpg")
	writeWallpaperBytes(t, second, data)

	stored, err := manager.ImportFile(first)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "wallpapers", fmt.Sprintf("%x.png", sha256.Sum256(data)))
	if stored != want {
		t.Fatalf("stored path = %q, want %q", stored, want)
	}
	now := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(stored, now, now); err != nil {
		t.Fatal(err)
	}
	if got, err := manager.ImportFile(second); err != nil || got != stored {
		t.Fatalf("duplicate import = %q, %v; want %q", got, err, stored)
	}
	stat, err := os.Stat(stored)
	if err != nil {
		t.Fatal(err)
	}
	if !stat.ModTime().Equal(now) {
		t.Error("duplicate import replaced the managed file")
	}
	gotBytes, err := os.ReadFile(stored)
	if err != nil || !bytes.Equal(gotBytes, data) {
		t.Fatalf("managed bytes differ from source, err=%v", err)
	}
	writeWallpaperBytes(t, filepath.Join(filepath.Dir(stored), ".import-in-progress"), data)
	writeWallpaperBytes(t, filepath.Join(filepath.Dir(stored), "unmanaged.png"), data)
	if got, err := manager.ListSaved(); err != nil || !slices.Equal(got, []string{stored}) {
		t.Errorf("managed files = %v, err=%v", got, err)
	}
}

func TestWallpaperManagerImportFormats(t *testing.T) {
	const tinyWebP = "UklGRhwAAABXRUJQVlA4TBAAAAAvAUAAAAdQ0Chj/wMR0f8A"
	dir := t.TempDir()
	manager := NewWallpaperManager(dir)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for _, tt := range []struct {
		ext    string
		encode func(io.Writer, image.Image) error
	}{
		{".png", png.Encode},
		{".jpg", func(w io.Writer, im image.Image) error { return jpeg.Encode(w, im, nil) }},
		{".gif", func(w io.Writer, im image.Image) error { return gif.Encode(w, im, nil) }},
		{".webp", nil},
	} {
		t.Run(tt.ext, func(t *testing.T) {
			src := filepath.Join(dir, "image"+tt.ext+".dat")
			if tt.encode == nil {
				data, err := base64.StdEncoding.DecodeString(tinyWebP)
				if err != nil {
					t.Fatal(err)
				}
				writeWallpaperBytes(t, src, data)
			} else {
				writeWallpaperImage(t, src, img, tt.encode)
			}
			stored, err := manager.ImportFile(src)
			if err != nil || filepath.Ext(stored) != tt.ext {
				t.Fatalf("import %q = %q, %v", tt.ext, stored, err)
			}
			rgba, err := manager.DecodeAndProcess(stored, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := rgba.Bounds().Size(); got != image.Pt(2, 2) {
				t.Errorf("decoded size = %v", got)
			}
		})
	}
	if got, err := manager.ListSaved(); err != nil || len(got) != 4 || !slices.IsSorted(got) {
		t.Errorf("saved images = %v, err=%v", got, err)
	}
}

func TestWallpaperManagerRejectsInvalidImports(t *testing.T) {
	dir := t.TempDir()
	manager := NewWallpaperManager(dir)
	oversize := filepath.Join(dir, "oversized.png")
	file, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	truncateErr := file.Truncate((25 << 20) + 1)
	closeErr := file.Close()
	if truncateErr != nil || closeErr != nil {
		t.Fatalf("create oversized fixture: %v, %v", truncateErr, closeErr)
	}
	bmpPath := filepath.Join(dir, "bitmap.png")
	writeWallpaperImage(t, bmpPath, image.NewRGBA(image.Rect(0, 0, 2, 2)), bmp.Encode)
	textPath := filepath.Join(dir, "text.jpg")
	writeWallpaperBytes(t, textPath, []byte("not an image"))
	for _, tt := range []struct {
		path, errorText string
	}{
		{oversize, "25 MiB"},
		{bmpPath, "unsupported wallpaper image format"},
		{textPath, "image header"},
		{dir, "regular file"},
		{filepath.Join(dir, "missing.png"), ""},
	} {
		if got, err := manager.ImportFile(tt.path); got != "" || err == nil || !strings.Contains(err.Error(), tt.errorText) {
			t.Errorf("ImportFile(%q) = %q, %v; want error containing %q", tt.path, got, err, tt.errorText)
		}
	}
	if got, err := manager.ListSaved(); err != nil || len(got) != 0 {
		t.Errorf("rejected imports left managed files = %v, err=%v", got, err)
	}
}

func TestWallpaperDecodeAndProcessDownscales(t *testing.T) {
	dir := t.TempDir()
	manager := NewWallpaperManager(dir)
	src := filepath.Join(dir, "wide.png")
	writeWallpaperImage(t, src, image.NewRGBA(image.Rect(0, 0, 3200, 80)), png.Encode)
	for _, tt := range []struct {
		maxDim int
		want   image.Point
	}{{800, image.Pt(800, 20)}, {0, image.Pt(2560, 64)}, {4000, image.Pt(3200, 80)}} {
		rgba, err := manager.DecodeAndProcess(src, 0, tt.maxDim)
		if err != nil {
			t.Fatal(err)
		}
		if got := rgba.Bounds().Size(); got != tt.want {
			t.Errorf("maxDim=%d: size = %v, want %v", tt.maxDim, got, tt.want)
		}
	}
	bitmap, size, err := manager.BitmapFor(src, 0)
	if err != nil {
		t.Fatal(err)
	}
	w, h := bitmap.Size()
	if want := image.Pt(2560, 64); size != want || image.Pt(w, h) != want {
		t.Errorf("bitmap size = %v, natural size = %v; want %v", image.Pt(w, h), size, want)
	}
}

func TestWallpaperBlurSoftensCheckerboard(t *testing.T) {
	dir := t.TempDir()
	manager := NewWallpaperManager(dir)
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			v := uint8((x/16 + y/16) % 2 * 255)
			img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	src := filepath.Join(dir, "checkerboard.png")
	writeWallpaperImage(t, src, img, png.Encode)
	raw, err := manager.DecodeAndProcess(src, 0.5, 0)
	if err != nil {
		t.Fatal(err)
	}
	soft, err := manager.DecodeAndProcess(src, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw.Pix, img.Pix) || soft.Bounds() != raw.Bounds() {
		t.Fatal("blur threshold or image bounds changed")
	}
	for _, edge := range [][2]image.Point{{{15, 8}, {16, 8}}, {{8, 15}, {8, 16}}} {
		a, b := edge[0], edge[1]
		left, right := soft.RGBAAt(a.X, a.Y), soft.RGBAAt(b.X, b.Y)
		if left.R == 0 || right.R == 255 || left.R >= right.R || left.A != 255 || right.A != 255 {
			t.Errorf("edge at %v did not soften: %v, %v", edge, left, right)
		}
	}
	if center := soft.RGBAAt(4, 4); center != (color.RGBA{A: 255}) {
		t.Errorf("blur changed a distant uniform area: %v", center)
	}
}

func TestWallpaperBlurOfThinTransparentImage(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "strip.png")
	img := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	writeWallpaperImage(t, src, img, png.Encode)
	soft, err := NewWallpaperManager(dir).DecodeAndProcess(src, 36, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := soft.RGBAAt(1, 0); got.A == 0 || got.A >= 128 || got.R != got.A || got.G != 0 || got.B != 0 {
		t.Errorf("expected premultiplied red across the transparent edge, got %v", got)
	}
}

func TestWallpaperBitmapCache(t *testing.T) {
	manager, src := wallpaperBitmapFixture(t)
	first := mustWallpaperBitmap(t, manager, src, 2.1)
	if same := mustWallpaperBitmap(t, manager, src, 2.4); same != first {
		t.Error("same blur bucket missed the cached bitmap")
	}
	if other := mustWallpaperBitmap(t, manager, src, 3); other == first {
		t.Error("different blur bucket reused the cached bitmap")
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	newTime := info.ModTime().Add(time.Hour)
	if err := os.Chtimes(src, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	reloaded := mustWallpaperBitmap(t, manager, src, 2)
	if reloaded == first {
		t.Error("changed modification time reused a stale bitmap")
	}
	manager.ClearCache()
	if rebuilt := mustWallpaperBitmap(t, manager, src, 2); rebuilt == reloaded {
		t.Error("ClearCache kept the cached bitmap")
	}
}

func TestWallpaperBitmapCacheEvictsLeastRecentlyUsed(t *testing.T) {
	manager, src := wallpaperBitmapFixture(t)
	first := mustWallpaperBitmap(t, manager, src, 0)
	second := mustWallpaperBitmap(t, manager, src, 1)
	mustWallpaperBitmap(t, manager, src, 2)
	mustWallpaperBitmap(t, manager, src, 3)
	mustWallpaperBitmap(t, manager, src, 0)
	mustWallpaperBitmap(t, manager, src, 4)
	if len(manager.cache) != 4 {
		t.Fatalf("cache holds %d bitmaps, want 4", len(manager.cache))
	}
	if got := mustWallpaperBitmap(t, manager, src, 0); got != first {
		t.Error("recently used bitmap was evicted")
	}
	if got := mustWallpaperBitmap(t, manager, src, 1); got == second {
		t.Error("least recently used bitmap was retained")
	}
}

func TestWallpaperManagerConcurrentImportAndBitmap(t *testing.T) {
	manager, src := wallpaperBitmapFixture(t)
	start := make(chan struct{})
	var workers sync.WaitGroup
	var results [6]struct {
		path   string
		bitmap *ui.Bitmap
		err    error
	}
	for i := range results {
		workers.Go(func() {
			<-start
			result := &results[i]
			result.path, result.err = manager.ImportFile(src)
			if result.err == nil {
				result.bitmap, _, result.err = manager.BitmapFor(result.path, 2)
			}
		})
	}
	close(start)
	workers.Wait()
	for i, result := range results {
		if result.err != nil || result.bitmap == nil || result.path != results[0].path || result.bitmap != results[0].bitmap {
			t.Errorf("worker %d returned a different import or bitmap: %+v", i, result)
		}
	}
	if files, err := manager.ListSaved(); err != nil || !slices.Equal(files, []string{results[0].path}) {
		t.Errorf("concurrent imports saved %v, err=%v", files, err)
	}
}

func wallpaperBitmapFixture(t *testing.T) (*WallpaperManager, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "source.png")
	writeWallpaperImage(t, path, image.NewRGBA(image.Rect(0, 0, 24, 12)), png.Encode)
	return NewWallpaperManager(dir), path
}

func mustWallpaperBitmap(t *testing.T, manager *WallpaperManager, path string, radius float32) *ui.Bitmap {
	t.Helper()
	bitmap, size, err := manager.BitmapFor(path, radius)
	if err != nil || bitmap == nil || size != image.Pt(24, 12) {
		t.Fatalf("BitmapFor(%g) = %v, %v, %v", radius, bitmap, size, err)
	}
	return bitmap
}

func TestResolveHostWallpaper(t *testing.T) {
	cfg := BackdropConfig{
		WallpaperPath: "global.png",
		HostWallpapers: map[string]string{
			"conn-1":     "host.png",
			"conn-2":     "",
			"prod":       "connection-named-prod.png",
			"group:prod": "production.png",
		},
	}
	for _, tt := range []struct {
		connID, group, want string
	}{
		{"conn-1", "prod", "host.png"},
		{"conn-2", "prod", "production.png"},
		{"new", "prod", "production.png"},
		{"prod", "", "connection-named-prod.png"},
		{"new", "dev", "global.png"},
		{"", "", "global.png"},
	} {
		if got := ResolveHostWallpaper(cfg, tt.connID, tt.group); got != tt.want {
			t.Errorf("ResolveHostWallpaper(%q, %q) = %q, want %q", tt.connID, tt.group, got, tt.want)
		}
	}
	if got := ResolveHostWallpaper(BackdropConfig{}, "conn-1", "prod"); got != "" {
		t.Errorf("empty configuration resolved a wallpaper %q", got)
	}
}
