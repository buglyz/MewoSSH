package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

func resolveDataDir(override string) string {
	if override != "" {
		return override
	}
	// Portable mode support: if portable.flag sits next to the executable, store DB in ./data
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		if _, err := os.Stat(filepath.Join(exeDir, "portable.flag")); err == nil {
			return filepath.Join(exeDir, "data")
		}
	}
	if dir, err := mygo.App.Path(mygo.PathUserData); err == nil && dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mewossh")
}

func main() {
	dataDirFlag := flag.String("data-dir", "", "Custom directory for mewossh.db and device KEK")
	openLocalFlag := flag.Bool("local-shell", false, "Automatically open a local shell tab on launch")
	smokeShotFlag := flag.String("smoke-shot", "", "Capture production app window PNG for verification and exit")
	smokeSceneFlag := flag.String("smoke-scene", "default", "Scene for --smoke-shot (default | split | keys | keys-dialog | tunnels | transfers | settings | about | sftp | server-info)")
	flag.Parse()

	mygo.App.SetName("MewoSSH")
	if mygo.App.Version() == "" {
		mygo.App.SetVersion("1.0.0")
	}
	mygo.Use(updater.Plugin)
	assets.RegisterFonts()

	mygo.App.WhenReady(func() {
		dataDir := resolveDataDir(*dataDirFlag)
		ctrl, err := workspace.NewController(context.Background(), dataDir)
		if err != nil {
			log.Fatalf("init MewoSSH workspace failed: %v", err)
		}
		ctrl.CaptureMetrics = *smokeShotFlag != ""

		stateKey := "main-workspace"
		if *smokeShotFlag != "" || *dataDirFlag != "" {
			stateKey = ""
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "MewoSSH",
			StateKey:        stateKey,
			Width:           1360,
			Height:          840,
			MinWidth:        860,
			MinHeight:       540,
			TitleBarStyle:   mygo.TitleBarHidden,
			BackgroundColor: ctrl.BackgroundColor(),
			Content:         ui.View(ctrl.View),
		})
		_ = win.SetIcon(assets.AppIconPNG())
		ctrl.Win = win

		if *smokeShotFlag == "" {
			ctrl.InitSystemTray(assets.TrayIconPNG())
			ctrl.AttachMainWindowGuards(win)
		}
		win.OnClosed(func() { ctrl.Close() })

		restored := false
		if *smokeShotFlag == "" {
			restored = ctrl.RestoreLastWorkspace()
		}
		if !restored && (*openLocalFlag || len(ctrl.Connections) == 0) {
			ctrl.OpenLocalShellTab()
		}

		if *smokeShotFlag != "" {
			switch *smokeSceneFlag {
			case "split":
				if tab := ctrl.ActiveSession(); tab != nil {
					ctrl.SplitSessionPane(tab, workspace.SplitHorizontal)
				}
			case "keys":
				ctrl.ActiveTabIdx = 0
				ctrl.HubSection = 1
			case "tunnels":
				ctrl.ActiveTabIdx = 0
				ctrl.HubSection = 2
				ctrl.TunnelsSub = 1
			case "settings":
				ctrl.OpenSettings()
			case "about":
				ctrl.OpenSettings()
				ctrl.SettingsPage = 4
			case "keys-dialog":
				ctrl.ActiveTabIdx = 0
				ctrl.HubSection = 1
				ctrl.KeyModal.Open = true
			case "transfers":
				ctrl.ShowTransfers = true
			case "sftp":
				ctrl.StageMode = 1
				ctrl.SftpRightSide = true
			case "server-info":
				ctrl.ServerInfoModalOpen = true
			}
			go func() {
				time.Sleep(900 * time.Millisecond)
				if png, err := win.CapturePage(); err == nil {
					_ = os.MkdirAll(filepath.Dir(*smokeShotFlag), 0o755)
					_ = os.WriteFile(*smokeShotFlag, png, 0o644)
					fmt.Printf("Smoke screenshot saved: %s (%d bytes)\n", *smokeShotFlag, len(png))
				}
				ctrl.Quitting = true
				mygo.App.Quit()
			}()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
