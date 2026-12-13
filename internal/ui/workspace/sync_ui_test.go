package workspace

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"mewossh/assets"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

var syncTestSizes = []struct {
	name          string
	width, height int
}{
	{"desktop", 1200, 800},
	{"compact", 420, 760},
}

func TestLastSyncRecordDoesNotStoreRemoteDiagnostics(t *testing.T) {
	result := &mewosync.SyncResult{SnapshotCreated: true, Snapshot: &mewosync.SnapshotMeta{
		ID: "https://private.example/snapshot?ticket=raw-secret", Label: "private-label",
	}, SnapshotSkippedReason: "raw-diagnostic"}
	last := newLastSyncRecord(mewosync.BackendMewoCloud, 1, result, fmt.Errorf("sync: raw-secret"))
	if last.SnapshotID != "" || last.Outcome != "error" || strings.Contains(last.Summary, "raw-") || strings.Contains(last.Summary, "private") {
		t.Fatal("snapshot or server content escaped into the permanent result")
	}
}

func TestRenderSyncSettingsPage(t *testing.T) {
	for _, size := range syncTestSizes {
		t.Run(size.name, func(t *testing.T) {
			const (
				email  = "operator@private.example"
				s3URL  = "https://192.168.50.33:9000"
				davURL = "https://dav.private.example/remote.php/dav"
			)
			st := SyncSettingsState{
				Backend:    SyncBackendOff,
				S3Endpoint: s3URL, S3Region: "us-east-1", S3Bucket: "sync-bucket", S3Prefix: "laptop",
				S3AccessKey: "access-fixture", S3HasSecret: true,
				WebDAVURL: davURL, WebDAVUser: email, WebDAVHasPass: true, WebDAVConfigured: true,
			}
			var revoked, restored string
			var authModes []bool
			var console, logout, syncNow, conflicts int
			var savedS3 [6]string
			var pathStyle bool
			var savedDAV [3]string
			cb := SyncSettingsCallbacks{
				OnOpenAuth:        func(register bool) { authModes = append(authModes, register) },
				OnChangeBackend:   func(backend SyncBackendChoice) { st.Backend = backend },
				OnOpenWebConsole:  func() { console++ },
				OnLogout:          func() { logout++ },
				OnRevokeDevice:    func(id string) { revoked = id },
				OnRestoreSnapshot: func(id string) { restored = id },
				OnSyncNow:         func() { syncNow++ },
				OnOpenConflicts:   func() { conflicts++ },
				OnToggleAutoSync:  func(next bool) { st.AutoSync = next },
				OnSaveS3Config: func(endpoint, region, bucket, prefix, access, secret string, style bool) {
					savedS3, pathStyle = [6]string{endpoint, region, bucket, prefix, access, secret}, style
				},
				OnSaveWebDAVConfig: func(url, user, pass string) { savedDAV = [3]string{url, user, pass} },
			}
			tt, scroll := newAIAndMCPSettingsTester(size.width, size.height, func(u *ui.Context, p theme.Palette) {
				RenderSyncSettingsPage(u, p, &st, cb)
			})
			click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, size.height, label) }
			top := func() { scroll.Y = 0; tt.Frame() }
			requireSettingsBounds(t, tt, size.width, "关闭", "MewoCloud", "S3 / R2 / OSS", "WebDAV", "登录账号", "注册账号")
			if tt.HasText("零知识同步密钥") || tt.HasText("立即同步") || !tt.HasText("未连接") {
				t.Fatal("disabled sync still renders encryption or sync actions")
			}

			click("登录账号")
			click("注册账号")
			if !slices.Equal(authModes, []bool{false, true}) {
				t.Fatalf("account card opened the wrong auth modes: %v", authModes)
			}
			click("MewoCloud")
			if st.Backend != SyncBackendMewoCloud || tt.HasText("解除同步关联？") {
				t.Fatal("backend selection should not require confirmation")
			}
			if _, ok := tt.AccessByRole(ui.RoleTextField, "邮箱"); ok {
				t.Fatal("MewoCloud account form was embedded in the page")
			}
			assertSettingsHiddenText(t, tt, defaultSyncServerURL, "服务器地址", "网页地址",
				"零知识同步密钥", "端到端加密 · 全部免费", "恢复密钥", "同步口令")

			cb.PrivacyMask = true
			st.SignedIn, st.UserEmail = true, email
			st.SyncUnlocked, st.EnvelopeInitialized = true, true
			st.ServerRev, st.PendingChanges, st.ConflictCount = 25, 4, 2
			st.RemoteStatusKnown, st.RemoteServerRev = true, 27
			st.RemoteUpdatedAtText, st.HasRemoteUpdate = "2026-12-08 12:30:00", true
			st.LastSyncText = "12-06 18:20"
			st.Devices = []SyncDeviceView{
				{ID: "this-device", Name: "本机", OS: "Windows", Current: true},
				{ID: "other-device", Name: "192.168.99.42", OS: "macOS", LastSeen: "12-06 18:18"},
			}
			st.Snapshots = []SyncSnapshotView{{ID: "snapshot-1", Label: "工作区", ServerRev: 25, EntityCount: 12, SizeText: "8 KiB", CreatedAt: "12-06 18:10"}}
			top()
			assertSettingsHiddenText(t, tt, email, "private.example", "192.168.99.42")
			for _, label := range []string{"当前设备", "历史快照", "自动同步快照（30 天）", "12 项", "待合并 2 项差异",
				"核对本地与云端差异", "本地版本 #25 · 云端版本 #27 · 更新时间 2026-12-08 12:30:00", "192.•••.••.42"} {
				if !tt.HasText(label) {
					t.Errorf("signed-in settings missing %q", label)
				}
			}
			click("打开网页控制台")
			click("退出登录")
			click("立即同步")
			if _, ok := tt.AccessByRole(ui.RoleButton, "创建快照"); ok {
				t.Fatal("snapshot creation must only run from unified sync")
			}
			click("处理冲突")
			click("自动同步")
			if !st.AutoSync {
				t.Fatal("auto-sync was not enabled in one click")
			}
			click("撤销授权")
			click("回滚")
			if console != 1 || logout != 1 || syncNow != 1 || conflicts != 1 || !st.AutoSync ||
				revoked != "other-device" || restored != "snapshot-1" {
				t.Fatalf("signed-in actions: console=%d logout=%d sync=%d conflicts=%d auto=%t revoked=%q restored=%q",
					console, logout, syncNow, conflicts, st.AutoSync, revoked, restored)
			}
			st.ConflictCount = 0
			top()
			if !tt.HasText("云端新版本 #27") {
				t.Fatal("cloud update badge is missing")
			}
			st.ServerRev, st.PendingChanges, st.HasRemoteUpdate = 27, 0, false
			st.SnapshotNotice = "本地无新内容，未创建新快照"
			tt.Frame()
			if !tt.HasText("版本 #27 · 已是最新") || !tt.HasText(st.SnapshotNotice) {
				t.Fatal("an unchanged sync should show the latest version and the skip notice")
			}

			top()
			click("S3 / R2 / OSS")
			if st.Backend != SyncBackendS3 {
				t.Fatal("S3 selection should apply on the first click")
			}
			assertSettingsHiddenText(t, tt, s3URL, "192.168.50.33")
			assertSyncStoredField(t, tt, "Secret Access Key")
			click("路径式寻址")
			click("保存 S3 配置")
			if savedS3 != [6]string{s3URL, "us-east-1", "sync-bucket", "laptop", "access-fixture", ""} || !pathStyle {
				t.Fatal("S3 save did not forward the raw configuration with an unchanged stored key")
			}
			focusSyncTestField(t, tt, scroll, size.height, "Secret Access Key")
			tt.Type("replacement-s3-fixture")
			assertSettingsHiddenText(t, tt, "replacement-s3-fixture")
			tt.SetClipboard("unchanged")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(ui.Cmd, ui.KeyC)
			if tt.Clipboard() != "unchanged" {
				t.Fatal("a write-only S3 key could be copied")
			}
			click("保存 S3 配置")
			if savedS3[5] != "replacement-s3-fixture" || st.S3SecretInput != "" {
				t.Fatal("saving did not consume the S3 replacement key")
			}
			focusSyncTestField(t, tt, scroll, size.height, "Secret Access Key")
			tt.Key(ui.Cmd, ui.KeyZ)
			if st.S3SecretInput != "" {
				t.Fatal("undo restored the submitted key")
			}

			top()
			click("WebDAV")
			assertSettingsHiddenText(t, tt, davURL, "dav.private.example", email)
			assertSyncStoredField(t, tt, "WebDAV 密码")
			focusSyncTestField(t, tt, scroll, size.height, "WebDAV 密码")
			tt.Type("replacement-dav-fixture")
			assertSettingsHiddenText(t, tt, "replacement-dav-fixture")
			click("保存 WebDAV 配置")
			if savedDAV != [3]string{davURL, email, "replacement-dav-fixture"} || st.WebDAVPassInput != "" {
				t.Fatal("WebDAV save did not forward the original URL and consume the replacement password")
			}
		})
	}
}

func TestSettingsCopiesDataFilePath(t *testing.T) {
	c, _ := p3Controller(t)
	c.PrivacyMask = false
	c.openSettingsPage(settingsDataSync)
	tt := ui.NewTesterWith(c.View, 920, 620, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	want := c.Store.Path()
	if path, ok := tt.Find(want); !ok || path.W <= 0 {
		t.Fatal("the local backup section did not show the store path")
	}
	tt.SetClipboard("old clipboard")
	clickSettingsControl(t, tt, "复制路径")
	if got := tt.Clipboard(); got != want {
		t.Fatalf("clipboard = %q, want data file path %q", got, want)
	}
	if len(c.Toasts) == 0 || c.Toasts[0].Kind != ToastSuccess || c.Toasts[0].Text != "已复制数据库路径" {
		t.Fatal("copying the database path did not report success")
	}
}

func TestRenderSyncConflictModal(t *testing.T) {
	for _, size := range syncTestSizes {
		t.Run(size.name, func(t *testing.T) {
			const (
				localIP  = "192.168.50.33"
				remoteIP = "10.24.19.77"
				fqdn     = "staging.private.example"
				short    = "cluster-bastion"
				ipv6     = "2001:db8:22::9"
				email    = "operator@internal.example"
			)
			st := SyncConflictModalState{Open: true, Items: []SyncConflictViewItem{
				{ID: "host-conflict", EntityType: "connection", EntityLabel: fqdn,
					LocalSummary:   "主机地址：" + localIP + "\n邮箱：" + email,
					RemoteSummary:  "目标 " + remoteIP + "\nhost: " + short + ":2222\nssh://" + fqdn + ":22\n" + ipv6,
					LocalUpdatedAt: "12-06 10:00", RemoteUpdatedAt: "12-06 10:03", RemoteRev: 42,
					Diffs: []mewosync.SyncDiffField{
						{Field: "host", Label: "地址", LocalValue: localIP, RemoteValue: short},
						{Field: "username", Label: "用户名", LocalValue: email, RemoteValue: "remote-user"},
					}},
				{ID: "forward-conflict", EntityType: "port_forward", EntityLabel: "跳板转发",
					LocalSummary: "端口 8080", RemoteSummary: "端口 9090", RemoteRev: 43},
			}}
			var resolved [][2]string
			var bulk []string
			var closed int
			cb := SyncConflictCallbacks{
				PrivacyMask:  true,
				OnClose:      func() { closed++ },
				OnResolve:    func(id, action string) { resolved = append(resolved, [2]string{id, action}) },
				OnResolveAll: func(action string) { bulk = append(bulk, action) },
			}
			assets.RegisterFonts()
			tt := ui.NewTesterWith(func(u *ui.Context) {
				cb.Palette = theme.Apply(u, true)
				ui.Box(u).Fill().Background(cb.Palette.Chassis)
				RenderSyncConflictModal(u, &st, cb)
			}, size.width, size.height, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			for _, label := range []string{"本地与云端数据差异合并", "主机", "端口转发", "本地版本", "云端版本", "12-06 10:00", "12-06 10:03", "版本 42",
				"逐项合并", "快照元数据", "字段", "本地值", "云端值", "用户名",
				"192.•••.••.33", "10.••.••.77"} {
				if !tt.HasText(label) {
					t.Errorf("missing conflict detail %q", label)
				}
			}
			assertSettingsHiddenText(t, tt, localIP, remoteIP, fqdn, short, ipv6, email, "internal.example", "remote-user")
			p3Must(t, tt.Click("以本地为准"))
			p3Must(t, tt.Click("以云端为准"))
			if !slices.Equal(bulk, []string{"keep_local", "use_remote"}) {
				t.Fatalf("batch actions = %v", bulk)
			}
			local, _ := tt.Find("本地版本")
			remote, _ := tt.Find("云端版本")
			if size.width == 420 && (remote.Y <= local.Y || remote.X != local.X) ||
				size.width == 1200 && (remote.X <= local.X || remote.Y != local.Y) {
				t.Fatalf("incorrect comparison layout: local %+v, remote %+v", local, remote)
			}
			preview := syncDisplayText(st.Items[0].RemoteSummary, true)
			if r, ok := tt.Find(preview); !ok || r.H < 12*float32(strings.Count(preview, "\n")+1) {
				t.Fatalf("remote preview has too little room for its lines: %+v", r)
			}
			for _, label := range []string{"保留本地", "采用云端", "保留两份"} {
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			var lastCloudAction ui.Rect
			if size.width == 420 {
				tt.Scroll(220, 590, 0, 630)
			}
			for _, action := range tt.AccessAll() {
				if action.Role == ui.RoleButton && action.Name == "采用云端" {
					lastCloudAction = action.Bounds
				}
			}
			if lastCloudAction.W <= 0 || lastCloudAction.H <= 0 {
				t.Fatal("cloud action for the second conflict is offscreen")
			}
			tt.ClickAt(lastCloudAction.X+lastCloudAction.W/2, lastCloudAction.Y+lastCloudAction.H/2)
			want := [][2]string{{"host-conflict", "keep_local"}, {"host-conflict", "use_remote"}, {"host-conflict", "keep_both"},
				{"forward-conflict", "use_remote"}}
			if !slices.Equal(resolved, want) {
				t.Fatalf("resolve calls = %v, want %v", resolved, want)
			}
			st.BusyID, st.ErrorMsg = "host-conflict", "重试 "+remoteIP
			if size.width == 420 {
				tt.Scroll(220, 590, 0, -630)
			}
			tt.Frame()
			action, ok := tt.AccessByRole(ui.RoleButton, "保留本地")
			if !ok || !action.Disabled || !tt.HasText("重试 10.••.••.77") || !tt.HasText("正在处理冲突") {
				t.Fatal("missing busy gate or redacted failure feedback")
			}
			r := action.Bounds
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			if !slices.Equal(resolved, want) {
				t.Fatal("busy conflict submitted another resolution")
			}
			cb.PrivacyMask = false
			st.BusyID = ""
			tt.Frame()
			for _, label := range []string{localIP, remoteIP, fqdn, short, email} {
				if !tt.HasText(label) {
					t.Errorf("missing unmasked detail %q with privacy off", label)
				}
			}
			if err := tt.Click("关闭同步冲突"); err != nil {
				t.Fatal(err)
			}
			if st.Open || closed != 1 {
				t.Fatal("close button did not emit the close intent exactly once")
			}
			st.Open = true
			tt.Frame()
			tt.Key(0, ui.KeyEscape)
			if st.Open || closed != 2 {
				t.Fatal("Escape did not close the dialog and notify the caller")
			}
		})
	}
}

func assertSyncStoredField(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	f, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok || !f.Password || f.Value != "" || !tt.HasText(syncVaultBadge) {
		t.Fatalf("%s must show saved status with a blank password field", label)
	}
}

func focusSyncTestField(t *testing.T, tt *ui.Tester, scroll *ui.ScrollState, height int, label string) {
	t.Helper()
	if r, ok := tt.Find(label); ok && (r.Y < 0 || r.Y+r.H+48 > float32(height)) {
		scroll.Y = max(0, scroll.Y+r.Y-12)
		tt.Frame()
	}
	f, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok || f.Offscreen {
		t.Fatalf("text field %q is outside the viewport", label)
	}
	r := f.Bounds
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	if !tt.Focused(label) {
		t.Fatalf("text field %q did not take focus", label)
	}
}

func TestSyncSnapshotsPagination(t *testing.T) {
	for _, size := range syncTestSizes {
		t.Run(size.name, func(t *testing.T) {
			st := SyncSettingsState{
				Backend:      SyncBackendMewoCloud,
				SignedIn:     true,
				SyncUnlocked: true,
			}
			for i := range 12 {
				st.Snapshots = append(st.Snapshots, SyncSnapshotView{
					ID: fmt.Sprintf("snap-%02d", i), Label: fmt.Sprintf("自动快照 %02d", i),
					ServerRev: int64(30 - i), EntityCount: 8, SizeText: "4 KiB", CreatedAt: "12-12 10:00",
				})
			}
			tt, scroll := newAIAndMCPSettingsTester(size.width, size.height, func(u *ui.Context, p theme.Palette) {
				RenderSyncSettingsPage(u, p, &st, SyncSettingsCallbacks{})
			})
			click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, size.height, label) }

			if !tt.HasText("自动快照 00") || !tt.HasText("自动快照 04") || tt.HasText("自动快照 05") {
				t.Fatalf("page 1 did not slice snapshots to 5 items: %v", tt.Texts())
			}
			if prev, ok := tt.AccessByRole(ui.RoleButton, "上一页"); !ok || !prev.Disabled {
				t.Fatalf("上一页 should be disabled on page 1: %+v", prev)
			}

			click("下一页")
			if st.SnapshotPage != 1 || tt.HasText("自动快照 04") || !tt.HasText("自动快照 05") || !tt.HasText("自动快照 09") || tt.HasText("自动快照 10") {
				t.Fatalf("page 2 snapshot slice mismatch (page=%d): %v", st.SnapshotPage, tt.Texts())
			}

			click("下一页")
			if st.SnapshotPage != 2 || !tt.HasText("自动快照 10") || !tt.HasText("自动快照 11") || tt.HasText("自动快照 09") {
				t.Fatalf("page 3 snapshot slice mismatch (page=%d): %v", st.SnapshotPage, tt.Texts())
			}
			if next, ok := tt.AccessByRole(ui.RoleButton, "下一页"); !ok || !next.Disabled {
				t.Fatalf("下一页 should be disabled on the last page: %+v", next)
			}

			// Shrinking snapshots should clamp the active page cleanly.
			st.Snapshots = st.Snapshots[:3]
			tt.Frame()
			if st.SnapshotPage != 0 || !tt.HasText("自动快照 00") || tt.HasText("下一页") {
				t.Fatalf("shrinking snapshots did not clamp page and hide pager: page=%d texts=%v", st.SnapshotPage, tt.Texts())
			}
		})
	}
}
