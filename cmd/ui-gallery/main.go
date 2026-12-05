package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/gallery"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	shotsDir := flag.String("shots", "", "Capture multi-state GPU PNG screenshots to directory and exit")
	flag.Parse()

	assets.RegisterFonts()

	app, err := gallery.NewApp()
	if err != nil {
		log.Fatalf("init MewoSSH gallery failed: %v", err)
	}

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "MewoSSH",
			Width:           1360,
			Height:          840,
			MinWidth:        880,
			MinHeight:       540,
			TitleBarStyle:   mygo.TitleBarHidden,
			BackgroundColor: "#111113",
			Content:         ui.View(app.View),
		})
		app.Win = win
		win.OnClosed(func() { app.Close() })

		if *shotsDir != "" {
			go captureShowcase(win, app, *shotsDir)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func captureShowcase(win *mygo.Window, app *gallery.App, outDir string) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		log.Printf("mkdir %s: %v", outDir, err)
		mygo.App.Quit()
		return
	}

	type scene struct {
		file  string
		setup func()
	}

	resetModals := func() {
		app.CmdPaletteOpen = false
		app.HostModalOpen = false
		app.HostKeyModalOpen = false
		app.SnippetModalOpen = false
		app.ImportModalOpen = false
		app.KeyGenModalOpen = false
		app.ChmodModalOpen = false
		app.ShowTransfers = false
		app.VaultLocked = false
	}

	scenes := []scene{
		{
			file: "01-session-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 1
				app.SessionTrayTab = 0
				app.ShowWing = true
				app.StageMode = 1
				app.SftpRightSide = false
				app.DualPaneSFTP = true
				app.SplitTerminal = false
				app.BroadcastMode = false
			},
		},
		{
			file: "02-vault-keys-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 0
				app.HubSection = 1
				app.KeysSubTab = 0
				app.SelectedKey = 0
			},
		},
		{
			file: "03-tunnels-hub-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 0
				app.HubSection = 2
				app.TunnelsSubTab = 0
			},
		},
		{
			file: "04-settings-studio-light.png",
			setup: func() {
				resetModals()
				app.SetVisualState(false, false)
				app.ActiveTab = 0
				app.HubSection = 3
				app.SettingsQuery = ""
			},
		},
		{
			file: "05-new-host-modal-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 0
				app.HubSection = 0
				app.OpenNewHostModal()
				app.HostDraft.TestOK = true
				app.HostDraft.TestStatus = "✓ 握手就绪 · SSH-2.0-OpenSSH_9.6 (19ms)"
			},
		},
		{
			file: "06-hostkey-blocker-modal-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 0
				app.HubSection = 1
				app.KeysSubTab = 1
				app.HostKeyMismatch = true
				app.HostKeyRiskAck = false
				app.HostKeyModalOpen = true
			},
		},
		{
			file: "07-command-palette-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 1
				app.SessionTrayTab = 2
				app.StageMode = 1
				app.SftpRightSide = false
				app.CmdPaletteQuery = ""
				app.CmdPaletteCursor = 0
				app.CmdPaletteOpen = true
			},
		},
		{
			file: "08-snippets-modal-dark.png",
			setup: func() {
				resetModals()
				app.SetVisualState(true, false)
				app.ActiveTab = 1
				app.SessionTrayTab = 1
				app.StageMode = 0
				app.OpenSnippetModal(0)
			},
		},
	}

	time.Sleep(750 * time.Millisecond)

	for _, sc := range scenes {
		setup := sc.setup
		win.Update(setup)
		time.Sleep(450 * time.Millisecond)

		png, err := win.CapturePage()
		if err != nil {
			log.Printf("capture %s failed: %v", sc.file, err)
			continue
		}
		dest := filepath.Join(outDir, sc.file)
		if err := os.WriteFile(dest, png, 0o644); err != nil {
			log.Printf("write %s failed: %v", dest, err)
		} else {
			fmt.Printf("Captured %s (%d bytes)\n", dest, len(png))
		}
	}

	mygo.App.Quit()
}
