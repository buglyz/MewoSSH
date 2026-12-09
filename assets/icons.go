package assets

import (
	"bytes"
	_ "embed"
	"image/png"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:generate go run genicon.go

//go:embed mewossh_icon.svg
var appLogoSVG []byte

var (
	appLogo  = ui.MustParseSVG(appLogoSVG)
	appIcon  = sync.OnceValue(func() []byte { return renderIconPNG(256) })
	trayIcon = sync.OnceValue(func() []byte { return renderIconPNG(32) })
)

// AppLogo is the original MewoSSH artwork, drawn in its own colors by ui.Image.
func AppLogo() *ui.SVG { return appLogo }

// AppIconPNG returns the application logo rasterized for the native window.
func AppIconPNG() []byte { return appIcon() }

// TrayIconPNG returns the logo rasterized directly at the tray icon size.
func TrayIconPNG() []byte { return trayIcon() }

func renderIconPNG(size int) []byte {
	var out bytes.Buffer
	if err := png.Encode(&out, appLogo.Image(size, size, nil)); err != nil {
		panic("encode MewoSSH logo: " + err.Error())
	}
	return out.Bytes()
}
