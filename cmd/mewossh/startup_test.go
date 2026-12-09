package main

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/ui/theme"
	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo/ui"
)

func TestStartupOpensWorkbenchOnFreshProfile(t *testing.T) {
	ctrl, err := workspace.NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	assertInitialWorkbench(t, ctrl, "暂无远程主机")
}

func TestStartupKeepsLegacyProfileWithoutReopeningTerminals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(dir, "mewossh.db")
	st, err := storage.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	conn, err := st.SaveConnection(ctx, core.Connection{
		Name: "旧配置主机", Host: "192.0.2.19", Port: 22, Username: "demo", AuthType: core.AuthAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPreference(ctx, "ui_prefs", map[string]any{"restore_workspace": true, "term_font_size": 14.5}); err != nil {
		t.Fatal(err)
	}
	snapshot := core.WorkspaceSnapshot{
		Tabs: []core.SnapshotTab{
			{IsLocal: true, LocalCWD: dir, PaneCount: 2},
			{ConnectionID: conn.ID, RemoteCWD: "/var/log", PaneCount: 3},
		},
		ActiveTabIdx: 2, StageMode: 2, ShowWing: false, SftpRightSide: true,
	}
	if err := st.SaveWorkspaceSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	ctrl, err := workspace.NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	assertInitialWorkbench(t, ctrl, conn.Name)
	if ctrl.ShowWing || !ctrl.SftpRightSide || ctrl.Prefs.TermFontSize != 14.5 {
		t.Fatal("startup should retain display and terminal preferences from the previous profile")
	}
	ctrl.ShowWing, ctrl.SftpRightSide = true, false
	ctrl.Close()

	reopened, err := workspace.NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	assertInitialWorkbench(t, reopened, conn.Name)
	if !reopened.ShowWing || reopened.SftpRightSide {
		t.Fatal("saved layout preferences should take precedence over the legacy layout")
	}
	if got, found, err := reopened.Store.LoadWorkspaceSnapshot(ctx); err != nil || !found || !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("legacy profile snapshot was changed on startup or shutdown: got %#v, err %v", got, err)
	}
}

func assertInitialWorkbench(t *testing.T, ctrl *workspace.Controller, label string) {
	t.Helper()
	openInitialSession(ctrl, false, "")
	if got := len(ctrl.Sessions); got != 0 || ctrl.ActiveTabIdx != 0 {
		t.Fatalf("normal startup created %d sessions, active index %d", got, ctrl.ActiveTabIdx)
	}
	view := ui.NewTesterWith(ctrl.View, 1300, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	view.Frame()
	if !view.HasText(label) || !view.HasText("工作台") {
		t.Fatalf("startup did not show the host directory: %v", view.Texts())
	}
}

func TestSyncSmokeScenes(t *testing.T) {
	ctrl, err := workspace.NewController(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	ctrl.PrivacyMask = true
	for _, scene := range []string{"settings-sync", "sync-conflicts"} {
		t.Run(scene, func(t *testing.T) {
			ctrl.SettingsOpen, ctrl.SyncConflict.Open = false, false
			if err := prepareSmokeScene(ctrl, scene); err != nil {
				t.Fatal(err)
			}
			for _, size := range [][2]int{{1360, 840}, {420, 760}} {
				tt := ui.NewTesterWith(ctrl.View, size[0], size[1], ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
				tt.Frame()
				want := []string{"云端同步", "当前设备", "出差笔记本", "自动同步 · 2026-12-06 17:45", "核对本地与云端差异"}
				if scene == "sync-conflicts" {
					want = []string{"本地与云端数据差异合并", "生产跳板机", "查看服务日志", "本地版本", "云端版本",
						"全部差异", "以本地为准", "以云端为准", "逐项合并", "本地值", "云端值"}
				}
				for _, label := range want {
					if !tt.HasText(label) {
						t.Errorf("%v smoke scene missing %q", size, label)
					}
				}
				if scene == "settings-sync" {
					if size[0] == 420 {
						tt.Scroll(220, 620, 0, 1400)
					} else {
						tt.Scroll(float32(size[0]/2+80), float32(size[1]/2), 0, 1400)
					}
					tt.Frame()
					if target, ok := tt.AccessByRole(ui.RoleButton, "回滚"); !ok || target.Offscreen || target.Disabled {
						t.Fatalf("%v snapshot restore action is unreachable", size)
					}
				}
				texts := tt.Texts()
				for _, node := range tt.AccessAll() {
					texts = append(texts, node.Name, node.Value, node.Placeholder)
				}
				uiText := strings.Join(texts, "\n")
				for _, secret := range []string{"operator@example.test", "example.test", "192.0.2.24", "198.51.100.46"} {
					if strings.Contains(uiText, secret) {
						t.Fatal("a masked smoke scene exposed a raw account or endpoint")
					}
				}
			}
		})
	}
}

func TestWorkspaceSmokeScenes(t *testing.T) {
	for _, tc := range []struct {
		scene  string
		labels []string
	}{
		{"keys", []string{"生成密钥", "粘贴导入", "SSH 密钥 (0)"}},
		{"tunnels", []string{"新建规则", "暂无转发规则"}},
		{"settings-auth", []string{"注册 MewoCloud 账号", "邮箱", "确认密码"}},
		{"settings-auth-login", []string{"登录 MewoCloud", "邮箱", "还没有账号？前往注册"}},
		{"settings-appearance", []string{"外观", "主题与色彩", "跟随系统", "工作台配色"}},
		{"settings-terminal", []string{"终端", "实时终端预览", "终端配色方案"}},
		{"settings-general", []string{"常规", "窗口与后台驻留", "SSH 心跳保活间隔"}},
		{"settings-about", []string{"软件更新", "快捷键", "Ctrl+Shift+L"}},
		{"splash", []string{"跳过启动动画", "工作台"}},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			if !slices.Contains(smokeScenes, tc.scene) {
				t.Fatal("scene is missing from the startup allowlist")
			}
			ctrl, err := workspace.NewController(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer ctrl.Close()
			ctrl.SkipWorkspaceSnapshots = true
			ctrl.Splash.Start(true)
			if initial := openInitialSession(ctrl, false, tc.scene); initial != nil {
				select {
				case <-initial:
				case <-time.After(6 * time.Second):
					t.Fatal("local terminal did not open")
				}
			}
			if err := prepareSmokeScene(ctrl, tc.scene); err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTesterWith(ctrl.View, 1360, 840,
				ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: tc.scene != "splash"}})
			for _, label := range tc.labels {
				if _, ok := tt.Find(label); !ok {
					t.Errorf("scene missing %q: %v", label, tt.Texts())
				}
			}
			if tc.scene == "splash" {
				tt.Advance(theme.DurSplash + 35*time.Millisecond)
				if _, ok := tt.Find("跳过启动动画"); ok || ctrl.Splash.Active {
					t.Fatal("the splash did not reveal the ready workbench")
				}
			} else if ctrl.Splash.Active {
				t.Fatal("the default smoke path should skip the splash")
			}
		})
	}
}

func TestMCPSmokeScenesOpenTheirTabs(t *testing.T) {
	for _, tc := range []struct {
		scene string
		tab   int
	}{
		{"settings-mcp", 0},
		{"settings-mcp-client", 1},
		{"settings-mcp-tools", 2},
		{"settings-mcp-audit", 3},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			if !slices.Contains(smokeScenes, tc.scene) {
				t.Fatal("scene is missing from the startup allowlist")
			}
			ctrl, err := workspace.NewController(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer ctrl.Close()
			ctrl.SkipWorkspaceSnapshots = true
			ctrl.Splash.Start(true)
			if tc.tab == 0 {
				if err := seedSmokeHosts(t.Context(), ctrl); err != nil {
					t.Fatal(err)
				}
			}
			if err := prepareSmokeScene(ctrl, tc.scene); err != nil {
				t.Fatal(err)
			}
			if !ctrl.SettingsOpen || ctrl.MCPSettings.Subtab != tc.tab {
				t.Fatalf("scene should open Settings on MCP tab %d, got %d", tc.tab, ctrl.MCPSettings.Subtab)
			}
			switch tc.tab {
			case 0:
				tt := ui.NewTesterWith(ctrl.View, 1360, 840, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
				if !tt.HasText("已授权 1 / 2 台主机") {
					t.Fatal("permissions scene should show one of its two demo hosts as authorized")
				}
				host, ok := tt.AccessByRole(ui.RoleSwitch, "允许 MCP 访问 巡检入口")
				if !ok || !host.Checked {
					t.Fatalf("permissions scene is missing the authorized demo host: %+v", host)
				}
			case 2:
				tt := ui.NewTesterWith(ctrl.View, 1360, 840, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
				if !tt.HasText("MCP 工具列表") || !tt.HasText("list_sessions") {
					t.Fatal("tools scene did not render the MCP catalog")
				}
			}
		})
	}
}

func TestDesktopURLModeKeepsIsolatedLaunches(t *testing.T) {
	t.Setenv("MYGO_GENERATE", "")
	if !desktopURLMode(false, "") || desktopURLMode(true, "") || desktopURLMode(false, t.TempDir()) {
		t.Fatal("only the normal desktop profile should own the URL handler")
	}
	t.Setenv("MYGO_GENERATE", "bindings")
	if desktopURLMode(false, "") {
		t.Fatal("generating bindings must not take the lock or register a scheme")
	}
}
