package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestAcceptanceFontMotionSidebarCleanupAndKeyDragImport(t *testing.T) {
	// 1. Verify global HarmonyOS Sans font stack configuration
	if !strings.HasPrefix(theme.UIFont, "HarmonyOS Sans") {
		t.Fatalf("UIFont must lead with HarmonyOS Sans, got %q", theme.UIFont)
	}
	if !strings.HasPrefix(theme.MonoFont, "HarmonyOS Sans") {
		t.Fatalf("MonoFont must lead with HarmonyOS Sans, got %q", theme.MonoFont)
	}

	ctx := context.Background()
	dataDir := t.TempDir()

	ctrl, err := NewController(ctx, dataDir)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}
	defer ctrl.Close()

	fld, _ := ctrl.Store.SaveFolder(ctx, core.Folder{Name: "香港集群"})
	_, _ = ctrl.Store.SaveConnection(ctx, core.Connection{
		FolderID:  fld.ID,
		GroupName: "生产核心",
		Name:      "hk-edge-gw",
		Host:      "103.42.18.84",
		Port:      2222,
		Username:  "secops",
		AuthType:  core.AuthAgent,
		Tags:      []string{"edge", "prod"},
		Favorite:  true,
	})
	if _, err := ctrl.Store.SaveConnection(ctx, core.Connection{
		Name: "imported.example.test", Host: "imported.example.test", Port: 22, Username: "deploy", AuthType: core.AuthAgent,
	}); err != nil {
		t.Fatal(err)
	}
	_ = ctrl.Store.UpsertKnownHost(ctx, core.KnownHostRecord{
		HostPort:          "103.42.18.84:2222",
		KeyType:           "ssh-ed25519",
		FingerprintSHA256: "SHA256:testfingerprint123456",
		PublicKeyBase64:   "AAAA",
	})
	_, _ = ctrl.Store.SaveProxy(ctx, core.ProxyConfig{
		Name:     "HK-SOCKS5",
		Protocol: "socks5",
		Host:     "103.42.18.84",
		Port:     1080,
	})
	_, _ = ctrl.Store.SavePortForward(ctx, core.PortForwardRule{
		Name:       "PG-Primary",
		Kind:       "L",
		BindAddr:   "0.0.0.0",
		BindPort:   15432,
		TargetHost: "103.42.18.84",
		TargetPort: 5432,
	})
	ctrl.ReloadAllFromDB(ctx)

	tester := ui.NewTester(ctrl.View, 1360, 840)

	// 2. Traverse routes with animated transitions & theme crossfades (zero duplicate Key panics)
	for sec := 0; sec < 3; sec++ {
		ctrl.SwitchHubSection(sec)
		tester.Frame()
		tester.Advance(100 * time.Millisecond)
		tester.Frame()
	}
	// Smooth Light/Dark theme switch transition check
	ctrl.SetAppearance(false, false)
	tester.Frame()
	tester.Advance(150 * time.Millisecond)
	tester.Frame()
	ctrl.SetAppearance(true, false)
	tester.Frame()

	// Verify Hub Sidebar Status Card is pinned to the bottom-left (Y > 640 in 840px window)
	ctrl.SwitchHubSection(0)
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	statusRect, okStatus := tester.Find("保险箱")
	if !okStatus || statusRect.Y < 640 || statusRect.X > 220 {
		t.Fatalf("expected Hub status card pinned at bottom-left, got found=%v rect=%+v", okStatus, statusRect)
	}

	// 3. Verify Drag-and-Drop SSH Key Import: hover highlight, leave restore, invalid rejection & valid import
	ctrl.SwitchHubSection(1)
	ctrl.KeysSubTab = 0
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()

	// Locate drop zone via its text
	dzRect, found := tester.Find("拖拽私钥文件至此导入 (OpenSSH / PEM / .ppk)")
	if !found {
		t.Fatalf("expected key drop zone in Key Vault view, rendered texts: %v", tester.Texts())
	}
	cx, cy := dzRect.X+dzRect.W/2, dzRect.Y+dzRect.H/2

	// Drag enter highlights drop zone
	tester.DragFiles(cx, cy)
	tester.Frame()
	if !tester.HasText("松开鼠标立即导入私钥文件") {
		t.Fatalf("expected drag-enter highlight prompt on key drop zone")
	}
	// Drag leave restores resting state
	tester.DragFilesOut()
	tester.Frame()
	if tester.HasText("松开鼠标立即导入私钥文件") {
		t.Fatalf("expected drag-leave to restore resting key drop zone")
	}

	// Drop unsupported file -> must reject with explicit error status
	badFile := filepath.Join(dataDir, "not_a_key.txt")
	_ = os.WriteFile(badFile, []byte("hello world not a private key"), 0o600)
	tester.DropFiles(cx, cy, badFile)
	tester.Frame()
	deadline := time.Now().Add(2 * time.Second)
	for ctrl.ImportingKeyBusy && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	tester.Frame()
	if !ctrl.KeyDropIsError || !strings.Contains(ctrl.KeyDropStatus, "不支持的文件格式") {
		t.Fatalf("expected unsupported format error on bad file drop, got err=%v status=%q", ctrl.KeyDropIsError, ctrl.KeyDropStatus)
	}

	// Drop valid generated Ed25519 private key -> must import & refresh SSHKeys list!
	gen, err := mewossh.GenerateKeyPair("ed25519", "dragged-key", "")
	if err != nil {
		t.Fatal(err)
	}
	goodKeyPath := filepath.Join(dataDir, "prod_ed25519")
	_ = os.WriteFile(goodKeyPath, gen.PrivatePEM, 0o600)
	tester.DropFiles(cx, cy, goodKeyPath)
	tester.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for ctrl.ImportingKeyBusy && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	tester.Frame()
	if ctrl.KeyDropIsError || len(ctrl.SSHKeys) != 1 || ctrl.SSHKeys[0].Name != "prod_ed25519" {
		t.Fatalf("expected valid key drop to import prod_ed25519, got keys=%+v status=%q", ctrl.SSHKeys, ctrl.KeyDropStatus)
	}

	// 4. Privacy Mask zero-IP-leak check across views
	ctrl.SetAppearance(true, true)
	for _, sec := range []int{0, 1, 2} {
		ctrl.SwitchHubSection(sec)
		if sec == 1 {
			ctrl.KeysSubTab = 1
		}
		for sub := 0; sub <= 1; sub++ {
			if sec == 2 {
				ctrl.TunnelsSub = sub
			}
			tester.Frame()
			tester.Advance(220 * time.Millisecond)
			tester.Frame()
			for _, txt := range tester.Texts() {
				if strings.Contains(txt, "103.42.18.84") || strings.Contains(txt, "imported.example.test") {
					t.Fatalf("PRIVACY LEAK in HubSection=%d sub=%d: %q", sec, sub, txt)
				}
			}
		}
	}

	// 5. Verify Sidebar Cleanup: ZERO "体征", "片段", or "进程" entries in Session Sidebar or Command Palette
	var localSample monitor.SampleState
	liveSnap := monitor.CollectLocal(&localSample)
	if liveSnap.CPUCores <= 0 || liveSnap.MemTotalBytes == 0 {
		t.Fatalf("expected CollectLocal to return real host CPU/RAM metrics, got %+v", liveSnap)
	}
	liveSnap.Hostname = "103.42.18.84" // Verify PrivacyMask also redacts hostname in Server Info!

	orig := editor.NewBuffer("server_name example.com;\n")
	curr := editor.NewBuffer("server_name example.com;\n")
	edSt := &editor.State{Buffer: curr, DiffBase: orig}
	edSt.Insert("# modified unsaved line\n")
	ctrl.Sessions = append(ctrl.Sessions, &SessionTab{
		ID:       "sess_guard_test",
		Title:    "hk-edge-gw",
		State:    SessionConnected,
		ConnCfg:  core.Connection{Name: "hk-edge-gw", Host: "103.42.18.84", Port: 2222, Username: "secops"},
		Metrics:  liveSnap,
		StopBgCh: make(chan struct{}),
		Editor: &EditorSession{
			FilePath:    "/etc/nginx/nginx.conf",
			DisplayName: "nginx.conf",
			IsRemote:    true,
			OrigBuf:     orig,
			EditBuf:     curr,
			EdState:     edSt,
			DiffState:   &editor.DiffState{Old: orig, New: curr},
		},
	})
	ctrl.SwitchActiveTab(1)
	ctrl.StageMode = 2
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()

	for _, txt := range tester.Texts() {
		if txt == "体征" || txt == "片段" || txt == "进程" || strings.Contains(txt, "主机体征") || strings.Contains(txt, "进程诊断") {
			t.Fatalf("expected unused sidebar entries (体征/片段/进程) to be completely removed, found %q", txt)
		}
	}

	// Verify Session bottom-left Performance Switcher + Server Info at very bottom
	perfRect, okPerf := tester.Find("性能占用")
	srvRect, okSrv := tester.Find("服务器信息")
	if !okPerf || !okSrv {
		t.Fatalf("expected bottom-left 性能占用 and 服务器信息 cards in Session sidebar, perf=%v srv=%v", okPerf, okSrv)
	}
	if perfRect.Y < 560 || srvRect.Y <= perfRect.Y {
		t.Fatalf("expected 性能占用 at bottom-left and 服务器信息 below it at very bottom, got perf=%+v srv=%+v", perfRect, srvRect)
	}

	// Switch across 核心 -> 存储 -> 网络 tabs
	for tabIdx := 0; tabIdx <= 2; tabIdx++ {
		ctrl.SwitchPerfPanelTab(tabIdx)
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
		tester.Frame()
	}

	// Click 服务器信息 at the bottom to open Server Info Modal & verify PrivacyMask redaction
	tester.Click("服务器信息")
	tester.Frame()
	tester.Advance(200 * time.Millisecond)
	tester.Frame()
	if !ctrl.ServerInfoModalOpen || !tester.HasText("系统与硬件") {
		t.Fatalf("expected clicking 服务器信息 to open Server Info detail modal")
	}
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "103.42.18.84") {
			t.Fatalf("PRIVACY LEAK inside Server Info modal: %q", txt)
		}
	}
	ctrl.ServerInfoModalOpen = false
	tester.Frame()

	// 6. Command Palette modal scale+fade & Close Guard check
	tester.Key(ui.Ctrl, ui.KeyK)
	tester.Frame()
	if !ctrl.CmdPaletteOpen {
		t.Fatalf("expected Ctrl+K to open Command Palette")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if ctrl.CmdPaletteOpen {
		t.Fatalf("expected Escape to dismiss Command Palette")
	}

	ctrl.RequestCloseTab(1)
	tester.Frame()
	if ctrl.PendingCloseGuard == nil {
		t.Fatalf("expected PendingCloseGuard modal when closing tab with modified editor buffer")
	}
}
