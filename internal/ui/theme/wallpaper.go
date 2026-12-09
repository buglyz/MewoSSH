package theme

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	maxWallpaperFileSize = 25 << 20 // 25 MiB
	maxWallpaperPixels   = 64 << 20 // Bound decoder allocations before downscaling.
	defaultWallpaperDim  = 2560
	wallpaperCacheLimit  = 4
)

// WallpaperManager imports images into a private wallpaper library and caches
// processed bitmaps. Its file and bitmap operations may run concurrently.
type WallpaperManager struct {
	dir      string
	importMu sync.Mutex
	cacheMu  sync.Mutex
	cache    []wallpaperCacheEntry // Oldest access first, most recent last.
}

type wallpaperCacheKey struct {
	path    string
	blur    int
	modTime time.Time
}

type wallpaperCacheEntry struct {
	key    wallpaperCacheKey
	bitmap *ui.Bitmap
	size   image.Point
}

// NewWallpaperManager uses the wallpapers directory under dataDir.
func NewWallpaperManager(dataDir string) *WallpaperManager {
	return &WallpaperManager{dir: filepath.Join(dataDir, "wallpapers")}
}

// ImportFile saves a content-addressed copy without altering the source.
// File type is determined from the image data, regardless of its filename.
func (m *WallpaperManager) ImportFile(srcPath string) (string, error) {
	info, err := wallpaperFileInfo(srcPath)
	if err != nil {
		return "", err
	}
	if info.Size() > maxWallpaperFileSize {
		return "", fmt.Errorf("wallpaper %q exceeds the 25 MiB limit", srcPath)
	}
	file, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	// Bound the read even if the file has grown since Stat.
	data, err := io.ReadAll(io.LimitReader(file, maxWallpaperFileSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxWallpaperFileSize {
		return "", fmt.Errorf("wallpaper %q exceeds the 25 MiB limit", srcPath)
	}
	ext, err := wallpaperImageExtension(bytes.NewReader(data))
	if err != nil {
		return "", err
	}

	dst := filepath.Join(m.dir, fmt.Sprintf("%x%s", sha256.Sum256(data), ext))
	m.importMu.Lock()
	defer m.importMu.Unlock()
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", err
	}
	exists, err := managedWallpaperExists(dst)
	if err != nil {
		return "", err
	}
	if !exists {
		if err := saveWallpaper(dst, data); err != nil {
			return "", err
		}
	}
	return dst, nil
}

func wallpaperFileInfo(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("wallpaper %q is not a regular file", path)
	}
	return info, nil
}

func wallpaperImageExtension(r io.Reader) (string, error) {
	cfg, format, err := image.DecodeConfig(r)
	if err != nil {
		return "", fmt.Errorf("read wallpaper image header: %w", err)
	}
	var ext string
	switch format {
	case "png", "gif", "webp":
		ext = "." + format
	case "jpeg":
		ext = ".jpg"
	default:
		return "", fmt.Errorf("unsupported wallpaper image format %q", format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxWallpaperPixels/cfg.Height {
		return "", fmt.Errorf("wallpaper image dimensions %d×%d exceed the supported range", cfg.Width, cfg.Height)
	}
	return ext, nil
}

func managedWallpaperExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("wallpaper destination %q is not a regular file", path)
	}
	return true, nil
}

func saveWallpaper(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		// A concurrent import may already have published these same bytes.
		if exists, _ := managedWallpaperExists(dst); !exists {
			return err
		}
	}
	return nil
}

// DecodeAndProcess loads a wallpaper as premultiplied RGBA. A nonpositive
// maxDim uses 2560 pixels, and animated GIFs are shown as their first frame.
func (m *WallpaperManager) DecodeAndProcess(path string, blurRadius float32, maxDim int) (*image.RGBA, error) {
	if _, err := wallpaperFileInfo(path); err != nil {
		return nil, err
	}
	return decodeWallpaper(path, blurRadius, maxDim)
}

func decodeWallpaper(path string, blurRadius float32, maxDim int) (*image.RGBA, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if _, err := wallpaperImageExtension(file); err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return nil, fmt.Errorf("decode wallpaper: %w", err)
	}
	if maxDim <= 0 {
		maxDim = defaultWallpaperDim
	}
	bounds := src.Bounds()
	size := bounds.Size()
	if longest := max(size.X, size.Y); longest > maxDim {
		scale := float64(maxDim) / float64(longest)
		size.X = max(1, int(math.Round(float64(size.X)*scale)))
		size.Y = max(1, int(math.Round(float64(size.Y)*scale)))
	}
	rgba := image.NewRGBA(image.Rectangle{Max: size})
	if size == bounds.Size() {
		draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)
	} else {
		draw.BiLinear.Scale(rgba, rgba.Bounds(), src, bounds, draw.Src, nil)
	}
	if radius := clampBackdropValue(blurRadius, 0, maxWallpaperBlur, 0); radius > 0.5 {
		blurWallpaper(rgba, float64(radius))
	}
	return rgba, nil
}

func blurWallpaper(rgba *image.RGBA, sigma float64) {
	// A box of radius r has variance r*(r+1)/3. Pick three neighboring
	// box widths whose combined variance is closest to sigma².
	small := (int(math.Sqrt(4*sigma*sigma+1)) - 1) / 2
	variance := float64(small*(small+1)) / 3
	step := float64(2*(small+1)) / 3
	largePasses := int(math.Round((sigma*sigma - 3*variance) / step))
	if small == 0 {
		largePasses = max(1, largePasses)
	}
	work := image.NewRGBA(rgba.Bounds())
	for pass := range 3 {
		radius := small
		if pass < largePasses {
			radius++
		}
		if radius > 0 {
			boxBlurAxis(work, rgba, radius, false)
			boxBlurAxis(rgba, work, radius, true)
		}
	}
}

// boxBlurAxis walks a sliding window over packed premultiplied RGBA pixels.
// Edge pixels repeat outside the image, so work stays O(width × height),
// including when the radius is larger than the row or column.
func boxBlurAxis(dst, src *image.RGBA, radius int, vertical bool) {
	length, lines := src.Rect.Dx(), src.Rect.Dy()
	step, lineStep := 4, src.Stride
	if vertical {
		length, lines = lines, length
		step, lineStep = lineStep, step
	}
	if length == 1 {
		copy(dst.Pix, src.Pix)
		return
	}
	window := 2*radius + 1
	inside := min(radius, length-1)
	for line := range lines {
		first := line * lineStep
		last := first + (length-1)*step
		var sum [4]int
		for c := range sum {
			sum[c] = (radius+1)*int(src.Pix[first+c]) + (radius-inside)*int(src.Pix[last+c])
		}
		for i := 1; i <= inside; i++ {
			for c := range sum {
				sum[c] += int(src.Pix[first+i*step+c])
			}
		}
		for i := range length {
			at := first + i*step
			out := first + max(0, i-radius)*step
			in := first + min(length-1, i+radius+1)*step
			for c := range sum {
				dst.Pix[at+c] = uint8((sum[c] + window/2) / window)
				sum[c] += int(src.Pix[in+c]) - int(src.Pix[out+c])
			}
		}
	}
}

// BitmapFor returns a shared bitmap and its intrinsic size after downscaling.
// The blur is rounded to whole pixels. Call from a worker: even a cache hit
// checks the file's modification time. Consumers should treat bitmaps as immutable.
func (m *WallpaperManager) BitmapFor(path string, blurRadius float32) (*ui.Bitmap, image.Point, error) {
	if path == "" {
		return nil, image.Point{}, fmt.Errorf("wallpaper path is empty")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, image.Point{}, err
	}
	blur := 0
	if radius := clampBackdropValue(blurRadius, 0, maxWallpaperBlur, 0); radius > 0.5 {
		blur = int(math.Round(float64(radius)))
	}

	// Serialize cache misses to avoid decoding the same image twice or
	// allocating multiple large decode buffers at the same time.
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	info, err := wallpaperFileInfo(path)
	if err != nil {
		return nil, image.Point{}, err
	}
	key := wallpaperCacheKey{path, blur, info.ModTime()}
	for i, entry := range m.cache {
		if entry.key == key {
			copy(m.cache[i:], m.cache[i+1:])
			m.cache[len(m.cache)-1] = entry
			return entry.bitmap, entry.size, nil
		}
	}
	rgba, err := decodeWallpaper(path, float32(blur), defaultWallpaperDim)
	if err != nil {
		return nil, image.Point{}, err
	}
	entry := wallpaperCacheEntry{key, ui.NewBitmap(rgba), rgba.Bounds().Size()}
	if len(m.cache) == wallpaperCacheLimit {
		copy(m.cache, m.cache[1:])
		m.cache[len(m.cache)-1] = entry
	} else {
		m.cache = append(m.cache, entry)
	}
	return entry.bitmap, entry.size, nil
}

// ClearCache releases the manager's references to processed bitmaps.
func (m *WallpaperManager) ClearCache() {
	m.cacheMu.Lock()
	m.cache = nil
	m.cacheMu.Unlock()
}

// ListSaved returns managed wallpaper paths in filename order.
func (m *WallpaperManager) ListSaved() ([]string, error) {
	entries, err := os.ReadDir(m.dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		ext := filepath.Ext(name)
		switch ext {
		case ".png", ".jpg", ".gif", ".webp":
			hash := strings.TrimSuffix(name, ext)
			if len(hash) != sha256.Size*2 {
				continue
			}
			if _, err := hex.DecodeString(hash); err == nil {
				paths = append(paths, filepath.Join(m.dir, name))
			}
		}
	}
	return paths, nil
}

// ResolveHostWallpaper uses the connection override, then its group's
// override, then the global wallpaper. An empty override inherits the next one.
func ResolveHostWallpaper(cfg BackdropConfig, connID, groupName string) string {
	if connID != "" {
		if path := cfg.HostWallpapers[connID]; path != "" {
			return path
		}
	}
	if groupName != "" {
		if path := cfg.HostWallpapers["group:"+groupName]; path != "" {
			return path
		}
	}
	return cfg.WallpaperPath
}
