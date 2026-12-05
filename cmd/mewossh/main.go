package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

const (
	minWindowWidth  = 390
	minWindowHeight = 520
)

func parseSmokeSize(value string) (width, height int, err error) {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(value)), "x")
	width, wErr := strconv.Atoi(w)
	height, hErr := strconv.Atoi(h)
	if !ok || wErr != nil || hErr != nil || width < minWindowWidth || height < minWindowHeight || width > 4096 || height > 4096 {
		return 0, 0, fmt.Errorf("invalid --smoke-size %q; use WIDTHxHEIGHT, for example 420x760", value)
	}
	return width, height, nil
}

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
	smokeSceneFlag := flag.String("smoke-scene", "default", "Scene for --smoke-shot (default | terminal | split | keys | keys-dialog | tunnels | transfers | settings | about | sftp | server-info | new-host)")
	smokeSizeFlag := flag.String("smoke-size", "1360x840", "Smoke window size in DIPs (WIDTHxHEIGHT)")
	flag.Parse()

	smoke := *smokeShotFlag != ""
	width, height := 1360, 840
	if smoke {
		var err error
		width, height, err = parseSmokeSize(*smokeSizeFlag)
		if err != nil {
			log.Fatal(err)
		}
		switch *smokeSceneFlag {
		case "default", "terminal", "split", "keys", "keys-dialog", "tunnels", "transfers", "settings", "about", "sftp", "server-info", "new-host":
		default:
			log.Fatalf("unknown smoke scene %q", *smokeSceneFlag)
		}
	}
	dataDir := *dataDirFlag
	if smoke && dataDir == "" {
		path, err := os.MkdirTemp("", "mewossh-smoke-*")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(path)
		dataDir = path
	}

	mygo.App.SetName("MewoSSH")
	if mygo.App.Version() == "" {
		mygo.App.SetVersion("1.0.0")
	}
	mygo.Use(updater.Plugin)
	assets.RegisterFonts()

	smokeResult := make(chan error, 1)
	var startupErr error
	mygo.App.WhenReady(func() {
		ctrl, err := workspace.NewController(context.Background(), resolveDataDir(dataDir))
		if err != nil {
			startupErr = fmt.Errorf("启动 MewoSSH 失败：%w", err)
			if !smoke {
				_, _ = mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError,
					Message: "MewoSSH 启动失败", Detail: err.Error()})
			}
			mygo.App.Quit()
			return
		}
		ctrl.CaptureMetrics = *smokeShotFlag != ""

		stateKey := "main-workspace"
		if *smokeShotFlag != "" || *dataDirFlag != "" {
			stateKey = ""
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "MewoSSH",
			StateKey:        stateKey,
			Width:           width,
			Height:          height,
			MinWidth:        minWindowWidth,
			MinHeight:       minWindowHeight,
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
			case "terminal":
				ctrl.StageMode = 0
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
			case "new-host":
				ctrl.OpenNewHostModal()
			}
			go func() {
				time.Sleep(900 * time.Millisecond)
				png, err := win.CapturePage()
				if err == nil {
					err = os.MkdirAll(filepath.Dir(*smokeShotFlag), 0o755)
				}
				if err == nil {
					err = os.WriteFile(*smokeShotFlag, png, 0o644)
				}
				smokeResult <- err
				win.Update(func() { ctrl.Quitting = true })
				mygo.App.Quit()
			}()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	if startupErr != nil {
		log.Fatal(startupErr)
	}
	if smoke {
		select {
		case err := <-smokeResult:
			if err != nil {
				log.Fatalf("capture failed: %v", err)
			}
		default:
			log.Fatal("window closed before the smoke capture completed")
		}
	}
}
