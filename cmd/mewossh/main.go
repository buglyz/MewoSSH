package main

import (
	"context"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"mewossh/assets"
	"mewossh/internal/audit"
	"mewossh/internal/core"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/ui/theme"
	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/plugins/updater"
	updateui "github.com/egoist/mygo/plugins/updater/native"
)

const (
	minWindowWidth  = 390
	minWindowHeight = 520
	appName         = "MewoSSH"
	appVersion      = "2.0.12"
)

var smokeScenes = []string{"default", "splash", "terminal", "connecting", "hosts", "hosts-large", "split", "dual-split", "keys", "keys-dialog",
	"tunnels", "transfers", "settings", "settings-light", "settings-search", "settings-appearance", "settings-terminal", "settings-general",
	"settings-mcp", "settings-mcp-client", "settings-mcp-tools", "settings-mcp-audit", "settings-sync", "settings-auth", "settings-auth-login", "sync-conflicts",
	"about", "settings-about", "settings-pro", "close-prompt", "sftp", "server-info", "server-info-ip",
	"new-host", "host-advanced", "wallpaper", "vibrancy", "snippets", "multi-import"}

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
	// Match MyGo's PathUserData for the desktop without touching mygo.App
	// from the headless entry points.
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, appName)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mewossh")
}

// The OS scheme has one handler. Explicit --data-dir launches remain
// independent development profiles and use direct account sign-in.
func desktopURLMode(smoke bool, dataDir string) bool {
	return !smoke && dataDir == "" && os.Getenv("MYGO_GENERATE") == ""
}

func seedSmokeHosts(ctx context.Context, ctrl *workspace.Controller) error {
	for _, conn := range []core.Connection{
		{Name: "巡检入口", Host: "192.0.2.12", Port: 22, Username: "ops", AuthType: core.AuthAgent, Favorite: true, AllowMCP: true},
		{
			Name: "亚太生产集群 · 容灾数据同步与巡检节点", Host: "2001:db8:7::26", Port: 2222,
			Username: "deploy", AuthType: core.AuthPassword, GroupName: "生产演示", Tags: []string{"同步"},
			JumpChain: []string{"ops@bastion.example.test:2222", "ops@relay.example.test"},
		},
	} {
		if _, err := ctrl.Store.SaveConnection(ctx, conn); err != nil {
			return fmt.Errorf("seed smoke host %q: %w", conn.Name, err)
		}
	}
	ctrl.ReloadAllFromDB(ctx)
	return nil
}

func openInitialSession(ctrl *workspace.Controller, localShell bool, smokeScene string) <-chan struct{} {
	switch smokeScene {
	case "hosts", "hosts-large", "multi-import", "splash":
		return nil
	case "connecting":
		// Preview the connecting view without starting a shell or dialing SSH.
		_, cancel := context.WithCancel(context.Background())
		ctrl.Sessions = []*workspace.SessionTab{{
			ID: "smoke-connecting", Title: "演示服务器",
			ConnCfg: core.Connection{Host: "server.example.test", Port: 22, Username: "operator"},
			State:   workspace.SessionConnecting, ConnectProgress: 0.82,
			StepText: "认证通过，正在初始化终端…", CancelDial: cancel, StopBgCh: make(chan struct{}),
		}}
		ctrl.ActiveTabIdx, ctrl.StageMode = 1, 0
		return nil
	case "dual-split":
		first := ctrl.OpenLocalShellTabAsync("")
		second := ctrl.OpenLocalShellTabAsync("")
		ready := make(chan struct{})
		go func() {
			<-first
			<-second
			close(ready)
		}()
		return ready
	case "terminal", "split", "sftp", "server-info", "server-info-ip", "wallpaper", "vibrancy", "snippets":
		localShell = true
	}
	if localShell {
		return ctrl.OpenLocalShellTabAsync("")
	}
	return nil
}

func prepareSmokeScene(ctrl *workspace.Controller, scene string) error {
	switch scene {
	case "splash":
		ctrl.Splash.Start(false)
	case "terminal", "wallpaper":
		ctrl.StageMode = 0
	case "vibrancy":
		// Exercise Solid → native material on the same window and PTY.
		ctrl.StageMode = 0
		cfg := theme.DefaultBackdropConfig()
		cfg.Mode = theme.BackdropAuto
		cfg.ChassisOpacity, cfg.IslandOpacity, cfg.TerminalOpacity = 0.36, 0.58, 0.64
		ctrl.SetBackdropConfig(cfg)
	case "split":
		if tab := ctrl.ActiveSession(); tab != nil {
			ctrl.SplitSessionPane(tab, workspace.SplitHorizontal)
		}
	case "dual-split":
		ctrl.ToggleDualSessionSplit()
		left, right := ctrl.LeftSplitSession(), ctrl.RightSplitSession()
		if left == nil || right == nil || left.PrimaryTerminal() == nil || right.PrimaryTerminal() == nil {
			return fmt.Errorf("smoke scene %s requires two live local terminals", scene)
		}
		ctrl.StageMode = 0
	case "keys":
		ctrl.ActiveTabIdx = 0
		ctrl.HubSection = 1
	case "tunnels":
		ctrl.ActiveTabIdx = 0
		ctrl.HubSection = 2
		ctrl.TunnelsSub = 0
	case "settings", "settings-light", "settings-search":
		ctrl.OpenSettings()
		if scene == "settings-light" {
			ctrl.Prefs.FollowSystemTheme = false
			ctrl.Prefs.Dark = false
		}
		if scene == "settings-search" {
			ctrl.SettingsQuery = "终端回滚"
		}
	case "settings-appearance", "settings-terminal", "settings-general":
		ctrl.OpenSettings()
		// The three experience pages are the leading settings navigation entries.
		ctrl.SettingsPage = slices.Index([]string{"settings-appearance", "settings-terminal", "settings-general"}, scene)
	case "about", "settings-about":
		ctrl.OpenAboutSettingsPage()
	case "close-prompt":
		ctrl.OpenClosePromptModal()
	case "settings-mcp", "settings-mcp-client", "settings-mcp-tools", "settings-mcp-audit":
		ctrl.OpenMCPSettingsPage()
		ctrl.MCPSettings.Subtab = slices.Index([]string{"settings-mcp", "settings-mcp-client", "settings-mcp-tools", "settings-mcp-audit"}, scene)
		if scene == "settings-mcp-client" {
			ctrl.RefreshMCPClientsAsync()
		}
	case "settings-auth", "settings-auth-login":
		ctrl.SettingsOpen = false
		ctrl.SyncSettings.BrowserLoginUnavailable = false
		ctrl.OpenAuthModal(scene == "settings-auth")
		ctrl.SyncSettings.AuthModal.AuthConfig.OAuth.Google = true
	case "settings-pro":
		ctrl.OpenSyncSettingsPage()
		ctrl.OpenProPlanModal()
	case "settings-sync", "sync-conflicts":
		prepareSyncSmokeScene(ctrl, scene)
	case "keys-dialog":
		ctrl.ActiveTabIdx = 0
		ctrl.HubSection = 1
		ctrl.KeyModal.Open = true
	case "transfers":
		ctrl.ShowTransfers = true
	case "sftp":
		ctrl.StageMode = 1
		ctrl.SftpRightSide = true
	case "server-info", "server-info-ip":
		if tab := ctrl.ActiveSession(); tab == nil || tab.PrimaryTerminal() == nil {
			return fmt.Errorf("smoke scene %s requires a live local terminal", scene)
		}
		ctrl.StageMode = 0
		ctrl.ServerInfoModalOpen = true
		if scene == "server-info-ip" {
			ctrl.ServerInfoPanel = 1
		}
	case "new-host", "host-advanced":
		ctrl.OpenNewHostModal()
		if scene == "host-advanced" {
			ctrl.HostForm.Tab = 2
		}
	case "hosts-large":
		ctrl.Connections = make([]core.Connection, 1000)
		ctrl.ConnMenus = make([]bool, len(ctrl.Connections))
		for i := range ctrl.Connections {
			ctrl.Connections[i] = core.Connection{
				ID: fmt.Sprintf("host-%d", i), Name: fmt.Sprintf("巡检节点 %04d", i+1), Host: fmt.Sprintf("edge-%04d.example.test", i+1),
				Username: "ops", Port: 22, AuthType: core.AuthAgent, GroupName: "演示", Favorite: i < 3,
			}
		}
	case "snippets":
		ctrl.StageMode = 0
		ctrl.OpenSnippetsModal()
	case "multi-import":
		ctrl.OpenMultiImportModal()
		ctrl.MultiImport.ApplyBatchResult("exports/ssh-sessions", core.ImportBatchResult{
			FilesScanned: 3,
			Sessions: []core.ImportedSession{
				{Source: core.ImportSourceFinalShell, Name: "网关巡检", Host: "gateway.example.test", Port: 22, Username: "ops", GroupName: "运维"},
				{Source: core.ImportSourceXshell, Name: "应用部署", Host: "192.0.2.44", Port: 2222, Username: "deploy", GroupName: "应用服务"},
				{Source: core.ImportSourcePuTTYReg, Name: "异地备份", Host: "2001:db8::62", Port: 22, Username: "backup", GroupName: "存储"},
			},
		})
	}
	return nil
}

func prepareSyncSmokeScene(ctrl *workspace.Controller, scene string) {
	conflicts := []workspace.SyncConflictViewItem{
		{ID: "smoke-host", EntityType: "connection", EntityLabel: "生产跳板机",
			LocalSummary: "主机地址：ops@192.0.2.24:22\n认证：密钥", RemoteSummary: "主机地址：ops@198.51.100.46:2222\n认证：密钥",
			LocalUpdatedAt: "12-06 18:24", RemoteUpdatedAt: "12-06 18:27", RemoteRev: 42,
			Diffs: []mewosync.SyncDiffField{
				{Field: "host", Label: "地址", LocalValue: "192.0.2.24", RemoteValue: "198.51.100.46"},
				{Field: "port", Label: "端口", LocalValue: "22", RemoteValue: "2222"},
			}},
		{ID: "smoke-snippet", EntityType: "snippet", EntityLabel: "查看服务日志",
			LocalSummary: "journalctl -u api -n 100", RemoteSummary: "journalctl -u api --since today",
			LocalUpdatedAt: "12-06 18:20", RemoteUpdatedAt: "12-06 18:28", RemoteRev: 43,
			Diffs: []mewosync.SyncDiffField{
				{Field: "template", Label: "命令", LocalValue: "journalctl -u api -n 100", RemoteValue: "journalctl -u api --since today"},
			}},
	}
	ctrl.SyncSettings = workspace.SyncSettingsState{
		Backend: workspace.SyncBackendMewoCloud, AutoSync: true, Associated: true,
		SignedIn: true, UserEmail: "operator@example.test", EnvelopeInitialized: true, SyncUnlocked: true,
		ConflictCount: 1, ServerRev: 43, PendingChanges: 2, LastSyncText: "12-06 18:29",
		LastSyncRecord: workspace.LastSyncRecord{AtMS: time.Date(2026, 12, 6, 18, 29, 0, 0, time.Local).UnixMilli(),
			Backend: "mewocloud", Outcome: "conflict", ServerRev: 43, PushedCount: 2, PulledCount: 5, ConflictCount: 1},
		RemoteServerRev: 43, RemoteStatusKnown: true, RemoteUpdatedAtText: "2026-12-06 18:28:32",
		Devices: []workspace.SyncDeviceView{
			{ID: "smoke-windows", Name: "运维工作站", OS: "Windows", LastSeen: "12-06 18:29", Current: true},
			{ID: "smoke-mac", Name: "出差笔记本", OS: "macOS", LastSeen: "12-06 17:56"},
		},
		Snapshots: []workspace.SyncSnapshotView{
			{ID: "smoke-snapshot", Label: "自动同步 · 2026-12-06 17:45", ServerRev: 41, EntityCount: 38, SizeText: "18 KiB", CreatedAt: "12-06 17:45"},
		},
	}
	if scene == "sync-conflicts" {
		ctrl.SyncSettings.ConflictCount = len(conflicts)
		ctrl.SyncConflict.Items = conflicts
		ctrl.OpenSyncConflictsModal()
	} else {
		ctrl.SyncConflict.Items = conflicts[:1]
		ctrl.OpenSyncSettingsPage()
	}
}

func waitForServerInfoSample(ctrl *workspace.Controller) error {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var sampled bool
		mygo.RunOnMain(func() {
			tab := ctrl.ActiveSession()
			sampled = tab != nil && tab.Metrics.UpdatedAt > 0
		})
		if sampled {
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return fmt.Errorf("server-info smoke: timed out waiting for a local metrics sample")
}

func seedSmokeAudit(path string) error {
	logger := audit.NewLogger(path)
	for _, entry := range []audit.Entry{
		{Source: "cli", Action: "list_remote_files", Host: "192.0.2.12", Summary: "列出应用日志目录"},
		{Source: "mcp", Action: "read_remote_text_file", Host: "192.0.2.12", Summary: "读取服务配置"},
		{Source: "mcp", Action: "exec", Host: "2001:db8:7::26", Summary: "查询服务状态", Error: "该会话未开启 MCP 访问"},
	} {
		if _, err := logger.Append(entry); err != nil {
			return err
		}
	}
	return nil
}

func writeSmokeWallpaper(path string) error {
	const width, height = 1440, 900
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		v := float64(y) / height
		for x := range width {
			u := float64(x) / width
			// Three quiet pools of color with an oblique ridge whose edge
			// makes the blur and refraction easy to see in the smoke shot.
			jade := math.Exp(-6 * ((u-0.78)*(u-0.78) + (v-0.1)*(v-0.1)))
			amber := math.Exp(-28 * ((u-0.1)*(u-0.1) + (v-0.8)*(v-0.8)))
			ridge := math.Exp(-100 * math.Pow(v-0.67+0.38*u+0.07*math.Sin(u*5), 2))
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(15 + 45*jade + 153*amber + 54*ridge),
				G: uint8(25 + 117*jade + 65*amber + 58*ridge),
				B: uint8(53 + 74*jade + 18*amber + 44*ridge), A: 255,
			})
		}
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func main() {
	if handled, code := dispatchSubcommand(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if _, set := os.LookupEnv("GOMEMLIMIT"); !set {
		debug.SetMemoryLimit(56 << 20)
	}
	dataDirFlag := flag.String("data-dir", "", "Custom directory for mewossh.db and device KEK")
	openLocalFlag := flag.Bool("local-shell", false, "Automatically open a local shell tab on launch")
	smokeShotFlag := flag.String("smoke-shot", "", "Capture production app window PNG for verification and exit")
	smokeSceneFlag := flag.String("smoke-scene", "default", "Scene for --smoke-shot ("+strings.Join(smokeScenes, " | ")+")")
	smokeLanguage := flag.String("smoke-language", "", "Language for --smoke-shot (zh-Hans or en)")
	smokeSizeFlag := flag.String("smoke-size", "1360x840", "Smoke content size in DIPs (WIDTHxHEIGHT)")
	flag.Parse()

	smoke := *smokeShotFlag != ""
	smokeScene := ""
	width, height := 1360, 840
	if smoke {
		smokeScene = *smokeSceneFlag
		var err error
		width, height, err = parseSmokeSize(*smokeSizeFlag)
		if err != nil {
			log.Fatal(err)
		}
		if !slices.Contains(smokeScenes, smokeScene) {
			log.Fatalf("unknown smoke scene %q", smokeScene)
		}
	}
	hostsSmoke := smokeScene == "hosts"
	dataDir := *dataDirFlag
	if (smokeScene == "connecting" || smokeScene == "hosts-large" || hostsSmoke || smokeScene == "wallpaper" || smokeScene == "vibrancy" ||
		strings.HasPrefix(smokeScene, "settings-mcp") || smokeScene == "settings-sync" ||
		strings.HasPrefix(smokeScene, "settings-auth") || smokeScene == "sync-conflicts") && dataDir != "" {
		log.Fatalf("--smoke-scene %s uses a disposable profile; omit --data-dir", smokeScene)
	}
	if smoke && dataDir == "" {
		path, err := os.MkdirTemp("", "mewossh-smoke-*")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(path)
		dataDir = path
	}
	var smokeWallpaper string
	if smokeScene == "wallpaper" {
		smokeWallpaper = filepath.Join(dataDir, "smoke-wallpaper.png")
		if err := writeSmokeWallpaper(smokeWallpaper); err != nil {
			log.Fatalf("create smoke wallpaper: %v", err)
		}
	}
	if smokeScene == "settings-mcp-audit" {
		if err := seedSmokeAudit(filepath.Join(dataDir, audit.FileName)); err != nil {
			log.Fatalf("seed smoke audit: %v", err)
		}
	}

	mygo.App.SetName(appName)
	handleURLs := desktopURLMode(smoke, *dataDirFlag)
	browserLoginAvailable := handleURLs
	if handleURLs {
		// On Windows a browser starts a second process with the URL in argv.
		// Forward it to the first process before opening the profile database.
		if !mygo.App.RequestSingleInstanceLock() {
			return
		}
		if err := mygo.App.RegisterURLScheme("mewossh"); err != nil {
			browserLoginAvailable = false
			log.Printf("MewoSSH: register URL scheme: %v", err)
		}
	}
	if mygo.App.Version() == "" {
		mygo.App.SetVersion(appVersion)
	}
	mygo.Use(updateui.New(updater.Options{Icon: assets.AppIconPNG()}))
	assets.RegisterDesktopFonts()

	// Open the profile and read on-disk terminal color schemes before
	// starting the native event loop.
	ctx := context.Background()
	ctrl, startupErr := workspace.NewController(ctx, resolveDataDir(dataDir))
	if startupErr != nil {
		startupErr = fmt.Errorf("启动 MewoSSH 失败：%w", startupErr)
	} else {
		if smoke && *smokeLanguage != "" {
			if *smokeLanguage != "zh-Hans" && *smokeLanguage != "en" {
				log.Fatal("invalid --smoke-language")
			}
			ctrl.Prefs.Language = *smokeLanguage
		}
		ctrl.ApplyDesktopLanguage()
		ctrl.SyncNativeThemeSource()
		ctrl.SyncSettings.BrowserLoginUnavailable = !browserLoginAvailable
		if handleURLs {
			defer mygo.App.OnOpenURL(func(u string) { ctrl.HandleDeepLinkURL(u) })()
			defer mygo.App.OnSecondInstance(func(args []string, _ string) {
				if ctrl.Win == nil || slices.ContainsFunc(args, func(arg string) bool {
					return strings.HasPrefix(strings.ToLower(arg), "mewossh:")
				}) {
					return
				}
				ctrl.ShowMainWindow()
				if slices.ContainsFunc(args, func(arg string) bool {
					return arg == "--local-shell" || arg == "-local-shell" || arg == "--local-shell=true"
				}) {
					ctrl.OpenLocalShellTab()
				}
			})()
		}
		if !smoke {
			defer mygo.App.OnActivate(func(hasVisibleWindows bool) {
				if !hasVisibleWindows && ctrl.Win != nil && !ctrl.Win.IsDestroyed() {
					ctrl.ShowMainWindow()
				}
			})()
		}
		if hostsSmoke || smokeScene == "settings-mcp" {
			startupErr = seedSmokeHosts(ctx, ctrl)
			if startupErr != nil {
				ctrl.Close()
			}
		}
	}
	smokeResult := make(chan error, 1)
	mygo.App.WhenReady(func() {
		if startupErr != nil {
			if !smoke {
				_, _ = mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError,
					Message: "MewoSSH 启动失败", Detail: startupErr.Error()})
			}
			mygo.App.Quit()
			return
		}
		ctrl.CaptureMetrics = smoke
		ctrl.SkipWorkspaceSnapshots = smoke
		if smokeScene == "wallpaper" {
			cfg := theme.DefaultBackdropConfig()
			cfg.Mode, cfg.WallpaperPath = theme.BackdropWallpaper, smokeWallpaper
			cfg.ChassisOpacity, cfg.IslandOpacity, cfg.TerminalOpacity = 0.36, 0.58, 0.64
			cfg.WallpaperBlur, cfg.WallpaperDim, cfg.GlassIsland = 6, 0.12, true
			ctrl.SetBackdropConfig(cfg)
		}
		refreshAppearance := func() {
			ctrl.SetSystemAppearance(mygo.Theme.IsDark(), mygo.Theme.Preferences().ReduceTransparency)
		}
		refreshAppearance()
		ctrl.ThemeWipe.Active = false // The initial palette has no outgoing frame.
		ctrl.StartSplash(smoke)
		stopThemeWatch := mygo.Theme.OnUpdated(refreshAppearance)

		stateKey := "main-workspace"
		if *smokeShotFlag != "" || *dataDirFlag != "" {
			stateKey = ""
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "MewoSSH",
			StateKey:        stateKey,
			Width:           width,
			Height:          height,
			UseContentSize:  smoke,
			MinWidth:        minWindowWidth,
			MinHeight:       minWindowHeight,
			TitleBarStyle:        mygo.TitleBarHidden,
			TrafficLightPosition: &mygo.Point{X: workspace.MacOSTrafficLightX, Y: workspace.MacOSTrafficLightY},
			TitleBarHeight:       workspace.WorkspaceTitleBarHeight,
			Transparent:     true,
			Vibrancy:        ctrl.ResolvedVibrancy(),
			BackgroundColor: ctrl.BackgroundColor(),
			Content:         desktopContent(ctrl),
		})
		_ = win.SetIcon(assets.AppIconPNG())
		ctrl.Win = win
		ctrl.ApplyWindowAppearance()

		var stopUpdaterWatch func()
		if *smokeShotFlag == "" {
			stopUpdaterWatch = ctrl.AttachNativeUpdater()
			ctrl.InitSystemTray(assets.TrayIconPNG())
			ctrl.AttachMainWindowGuards(win)
			ctrl.RefreshSyncStateAsync()
			// Return temporary font, icon and first-frame allocations once the
			// splash has settled, without stalling the native event loop.
			time.AfterFunc(2*time.Second, debug.FreeOSMemory)
		}
		win.OnClosed(func() {
			if stopUpdaterWatch != nil {
				stopUpdaterWatch()
			}
			stopThemeWatch()
			ctrl.Close()
		})

		var initial <-chan struct{}
		if !smoke && ctrl.Prefs.RestoreTabsOnLaunch {
			restored := ctrl.RestoreWorkspaceTabs()
			if *openLocalFlag {
				go func() {
					<-restored
					ctrl.PostUI(ctrl.OpenLocalShellTab)
				}()
			}
		} else {
			initial = openInitialSession(ctrl, *openLocalFlag, smokeScene)
		}

		if smoke {
			capture := func() {
				if err := prepareSmokeScene(ctrl, smokeScene); err != nil {
					smokeResult <- err
					ctrl.Quitting = true
					mygo.App.Quit()
					return
				}
				go func() {
					// Hidden windows may hold the first frame until capture.
					// Start the scene's transitions before the settling interval.
					png, err := win.CapturePage()
					if err == nil && (smokeScene == "server-info" || smokeScene == "server-info-ip") {
						err = waitForServerInfoSample(ctrl)
					}
					if err == nil && smokeScene != "splash" {
						settle := 900 * time.Millisecond
						if smokeScene == "server-info-ip" {
							settle = 3200 * time.Millisecond
						}
						time.Sleep(settle)
						win.Invalidate()
						png, err = win.CapturePage()
					}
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
			if initial == nil {
				capture()
			} else {
				go func() {
					<-initial
					win.Update(capture)
				}()
			}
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
