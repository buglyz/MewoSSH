package workspace

import (
	"image"
	"image/draw"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type wallpaperRequest struct {
	path string
	blur float32
	tile bool
}

type wallpaperImage struct {
	request wallpaperRequest
	bitmap  *ui.Bitmap
	size    image.Point
	err     error
}

// Each window (and the settings preview) keeps just its latest request. A
// running decode can finish, but a superseded result never replaces the image.
type wallpaperSlot struct {
	mu      sync.Mutex
	wanted  wallpaperRequest
	ready   wallpaperImage
	loading bool
}

func (c *Controller) wallpaperFor(slot *wallpaperSlot, req wallpaperRequest, tab *SessionTab) wallpaperImage {
	if c.Wallpapers == nil {
		return wallpaperImage{}
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	slot.wanted = req
	if req.path == "" {
		slot.ready = wallpaperImage{}
		return slot.ready
	}
	if slot.ready.request != req && !slot.loading {
		slot.loading = true
		go c.loadWallpaper(slot, req, tab)
	}
	// Keep the previous blur visible while the same image is being processed.
	// Presets can also cross over without flashing the solid window.
	if slot.ready.request == req ||
		(slot.ready.bitmap != nil && slot.ready.request.tile == req.tile &&
			(slot.ready.request.path == req.path ||
				strings.HasPrefix(slot.ready.request.path, "preset://") && strings.HasPrefix(req.path, "preset://"))) {
		return slot.ready
	}
	return wallpaperImage{}
}

func (c *Controller) loadWallpaper(slot *wallpaperSlot, req wallpaperRequest, tab *SessionTab) {
	var bitmap *ui.Bitmap
	var size image.Point
	var err error
	if strings.HasPrefix(req.path, "preset://") {
		bitmap, size, err = c.Wallpapers.PresetBitmapFor(req.path, req.blur)
	} else {
		bitmap, size, err = c.Wallpapers.BitmapFor(req.path, req.blur)
	}
	if err == nil && req.tile && min(size.X, size.Y) < 128 {
		// Pack small repeated images into a larger texture once, off the UI
		// thread. Even a 1 px tile then takes a bounded grid of draws,
		// without changing its period or its pixels.
		var rgba *image.RGBA
		blur := float32(0)
		if req.blur > 0.5 {
			blur = float32(math.Round(float64(req.blur)))
		}
		rgba, err = c.Wallpapers.DecodeAndProcess(req.path, blur, 0)
		if err == nil {
			pattern := packWallpaperTiles(rgba)
			bitmap, size = ui.NewBitmap(pattern), pattern.Bounds().Size()
		}
	}
	select {
	case <-c.closed:
		return
	default:
	}
	c.PostTabUI(tab, func() {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		slot.loading = false
		switch {
		case slot.wanted == req:
			slot.ready = wallpaperImage{request: req, bitmap: bitmap, size: size, err: err}
		case slot.wanted.path != "" && slot.ready.request != slot.wanted:
			slot.loading = true
			go c.loadWallpaper(slot, slot.wanted, tab)
		}
	})
}

func packWallpaperTiles(src *image.RGBA) *image.RGBA {
	const minSide = 128
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	target := image.NewRGBA(image.Rect(0, 0, ((minSide+w-1)/w)*w, ((minSide+h-1)/h)*h))
	for y := 0; y < target.Rect.Dy(); y += h {
		for x := 0; x < target.Rect.Dx(); x += w {
			draw.Draw(target, image.Rect(x, y, x+w, y+h), src, src.Bounds().Min, draw.Src)
		}
	}
	return target
}

type windowBackdrop struct {
	cfg       theme.BackdropConfig
	blur      bool
	wallpaper bool
	image     wallpaperImage
}

func (c *Controller) applyWindowBackdrop(u *ui.Context, tab *SessionTab, detached bool) windowBackdrop {
	cfg := c.backdropConfig()
	reduce := u.Preferences().ReduceTransparency
	path := cfg.WallpaperPath
	if tab != nil && !tab.IsLocal {
		path = theme.ResolveHostWallpaper(cfg, tab.ConnCfg.ID, tab.ConnCfg.GroupName)
	}
	b := windowBackdrop{
		cfg: cfg,
		// DComp can be unavailable on Windows even if the OS knows the
		// material. MyGo reports whether the window actually shows it.
		blur:      !reduce && theme.IsWindowBlur(cfg.Mode, runtime.GOOS) && u.Vibrancy(),
		wallpaper: !reduce && cfg.Mode == theme.BackdropWallpaper && path != "",
	}
	slot, redraw := &c.wallpaper, (*SessionTab)(nil)
	if detached {
		slot, redraw = &tab.wallpaper, tab
	}
	if b.wallpaper {
		b.image = c.wallpaperFor(slot, wallpaperRequest{path, cfg.WallpaperBlur, cfg.WallpaperFit == theme.FitTile}, redraw)
	} else {
		c.wallpaperFor(slot, wallpaperRequest{}, redraw)
	}
	if b.blur {
		// Set only the frame clear color; widget themes and popup
		// surfaces keep their normal opaque colors.
		u.Root().Background(ui.Transparent)
	}
	return b
}

func (b windowBackdrop) active() bool { return b.blur || b.loaded() }

func (b windowBackdrop) loaded() bool {
	return b.wallpaper && b.image.bitmap != nil && b.image.err == nil
}

func (b windowBackdrop) rootColor(base, p theme.Palette) ui.Color {
	if b.loaded() {
		return ui.Transparent
	}
	if b.blur {
		return p.Chassis
	}
	return base.Chassis
}

// innerSurface keeps nested panes from painting the island tint again.
func (b windowBackdrop) innerSurface(p theme.Palette) ui.Color {
	if b.active() {
		return ui.Transparent
	}
	return p.Island
}

func (b windowBackdrop) renderWallpaper(u *ui.Context, p theme.Palette) {
	if !b.loaded() {
		return
	}
	backing := p.Chassis
	backing.A = 255
	// MyGo paints absolute children over in-flow siblings of the same
	// z-index. Drawing on the root keeps the wallpaper behind all content.
	u.Root().Draw(func(pt *ui.Painter, r ui.Rect) {
		if b.cfg.WallpaperFit == theme.FitContain || b.cfg.WallpaperOpacity < 1 {
			pt.Fill(r, backing, 0)
		}
		paintWallpaper(pt, r, b.image, b.cfg.WallpaperFit, b.cfg.WallpaperOpacity)
		if b.cfg.WallpaperDim > 0 {
			dim := ui.RGB(0, 0, 0)
			if !p.Dark {
				dim = ui.RGB(255, 255, 255)
			}
			pt.Fill(r, dim.Alpha(b.cfg.WallpaperDim), 0)
		}
		if b.cfg.ChassisOpacity > 0.05 {
			pt.Fill(r, backing.Alpha(min(0.10, b.cfg.ChassisOpacity*0.4)), 0)
		}
	})
}

func paintWallpaper(p *ui.Painter, r ui.Rect, frame wallpaperImage, fit theme.WallpaperFit, alpha float32) {
	if r.W <= 0 || r.H <= 0 || frame.bitmap == nil {
		return
	}
	w, h := float32(frame.size.X), float32(frame.size.Y)
	opts := ui.ImageOptions{Tint: ui.RGBA(255, 255, 255, alpha)}
	switch fit {
	case theme.FitTile:
		// Repeat on whole device pixels, including on scaled displays.
		scale := p.Scale()
		stepX, stepY := w/scale, h/scale
		p.Clip(r, 0, func() {
			for y := float32(0); y < r.H; y += stepY {
				for x := float32(0); x < r.W; x += stepX {
					p.ImageRegion(frame.bitmap, ui.Rect{}, ui.Rect{X: r.X + x, Y: r.Y + y, W: stepX, H: stepY}, opts)
				}
			}
		})
	case theme.FitContain:
		scale := min(r.W/w, r.H/h)
		dw, dh := w*scale, h*scale
		p.ImageRegion(frame.bitmap, ui.Rect{}, ui.Rect{X: r.X + (r.W-dw)/2, Y: r.Y + (r.H-dh)/2, W: dw, H: dh}, opts)
	default: // FitCover, centered crop with no uncovered edge.
		scale := max(r.W/w, r.H/h)
		sw, sh := r.W/scale, r.H/scale
		p.ImageRegion(frame.bitmap, ui.Rect{X: (w - sw) / 2, Y: (h - sh) / 2, W: sw, H: sh}, r, opts)
	}
}

func (b windowBackdrop) island(u *ui.Context, p theme.Palette, terminal bool) ui.Element {
	e := ui.Column(u.Key("workspace-island")).Fill().Radius(theme.RadiusSurface).Clip().Border(1, p.BorderIsland)
	if b.loaded() && b.cfg.GlassIsland {
		if terminal {
			// The terminal applies its own tint. Keep only the glass optics
			// underneath it so the island and terminal opacities don't stack.
			return e.Material(glass.Glass{Style: glass.Clear, Clarity: 1})
		}
		return e.Material(glass.Glass{Style: glass.Regular, Clarity: 0.42, Tint: p.Island})
	}
	if b.active() && terminal {
		return e.Background(ui.Transparent)
	}
	return e.Background(p.Island)
}

func (c *Controller) sessionStageShowsTerminal(tab *SessionTab, narrow bool) bool {
	return tab != nil && tab.State == SessionConnected && (c.StageMode == 0 || c.StageMode == 1 && !narrow)
}

func (c *Controller) terminalSurface(p theme.Palette, b windowBackdrop) ui.Color {
	bg := p.Island
	if th := c.selectedTerminalTheme(p.Dark); th != nil {
		bg = th.Background
	}
	bg.A = 255
	if b.active() {
		bg.A = uint8(b.cfg.TerminalOpacity*255 + 0.5)
	}
	return bg
}

func (c *Controller) renderTerminalSurface(u *ui.Context, p theme.Palette, tab *SessionTab, b windowBackdrop) {
	ui.Column(u.Key("terminal-surface-" + tab.ID)).Fill().Background(c.terminalSurface(p, b)).Children(func() {
		if tab.RootPane == nil {
			if tab.Term != nil {
				terminal.View(u.Key("term-"+tab.ID), tab.Term).Fill().AutoFocus()
			}
			return
		}
		// The shared surface paints the terminal theme once, including in
		// splits. Ghostty still paints cell colors and explicit OSC 11 fills.
		p.Island = ui.Transparent
		c.renderPaneTree(u, p, tab)
	})
}

func parseRGBHex(raw string) (ui.Color, bool) {
	hex := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	value, err := strconv.ParseUint(hex, 16, 24)
	if len(hex) != 6 || err != nil {
		return ui.Color{}, false
	}
	return ui.RGB(uint8(value>>16), uint8(value>>8), uint8(value)), true
}

func (b windowBackdrop) hostBanner(tab *SessionTab) (ui.Color, bool) {
	if tab == nil || tab.IsLocal {
		return ui.Color{}, false
	}
	colors := b.cfg.HostBannerColors
	if id := tab.ConnCfg.ID; id != "" {
		if col, ok := parseRGBHex(colors[id]); ok {
			return col, true
		}
	}
	if group := tab.ConnCfg.GroupName; group != "" {
		return parseRGBHex(colors["group:"+group])
	}
	return ui.Color{}, false
}

func (c *Controller) chooseWallpaper() {
	if c.wallpaperImporting || c.Win == nil || c.Wallpapers == nil {
		return
	}
	c.wallpaperImporting = true
	win, mgr := c.Win, c.Wallpapers
	blur := c.backdropConfig().WallpaperBlur
	go func() {
		// v0.11.1 calls the native OpenFile UI through Dialog.Open.
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: trUI("选择壁纸"),
			Filters: []mygo.FileFilter{{Name: trUI("图片"), Extensions: []string{"png", "jpg", "jpeg", "webp", "gif"}}},
		})
		if err != nil || len(paths) == 0 {
			c.PostUI(func() {
				c.wallpaperImporting = false
				if err != nil {
					c.PushToast(ToastError, trUI("打开图片选择器失败"))
				}
			})
			return
		}
		c.PostUI(func() {
			tid := c.PushToast(ToastLoading, trUI("正在导入壁纸…"))
			go func() {
				path, err := mgr.ImportFile(paths[0])
				if err == nil {
					// Validate the full decode before replacing the current
					// selection; ImportFile itself validates just the header.
					_, _, err = mgr.BitmapFor(path, blur)
				}
				c.PostUI(func() {
					c.wallpaperImporting = false
					if err != nil {
						msg := vault.RedactDisplay(vault.SanitizeLogText(err.Error()), c.PrivacyMask)
						c.FinishToast(tid, ToastError, trUI("导入壁纸失败：")+msg)
						return
					}
					cfg := c.backdropConfig()
					cfg.WallpaperPath = path
					c.SetBackdropConfig(cfg)
					c.FinishToast(tid, ToastSuccess, trUI("已导入壁纸"))
				})
			}()
		})
	}()
}
