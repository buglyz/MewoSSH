//go:build ignore

// Rebuild the MyGo bundle's PNG from the canonical artwork with go generate ./assets.
package main

import (
	"image/png"
	"log"
	"os"

	"mewossh/assets"
)

func main() {
	out, err := os.Create("mewossh_icon.png")
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(out, assets.AppLogo().Image(1024, 1024, nil)); err != nil {
		log.Fatal(err)
	}
	if err := out.Close(); err != nil {
		log.Fatal(err)
	}
}
