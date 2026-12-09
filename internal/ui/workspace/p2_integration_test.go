package workspace

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mewossh/internal/audit"
	"mewossh/internal/core"
	"mewossh/internal/mcp"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestPhase2MCPHostAuthorizationPersistsAndSelfTests(t *testing.T) {
	c, queue := newPhase1TestController(t)
	ctx := t.Context()
	initial := []core.Connection{
		{ID: "stage", Name: "预发服务器", Host: "stage.example.test", Port: 2222, Username: "stage-ops", AuthType: core.AuthAgent},
		{ID: "gateway", Name: "入口网关", Host: "192.0.2.31", Port: 22, Username: "gateway-ops", AuthType: core.AuthAgent},
	}
	for _, conn := range initial {
		if _, err := c.Store.SaveConnection(ctx, conn); err != nil {
			t.Fatal(err)
		}
	}
	c.ReloadAllFromDB(ctx)
	// A newer update on disk must survive changing only the authorization.
	latest := initial[0]
	latest.Tags = []string{"keep-this-update"}
	if _, err := c.Store.SaveConnection(ctx, latest); err != nil {
		t.Fatal(err)
	}
	assertStored := func(stage, gateway bool) {
		t.Helper()
		rows, err := c.Store.ListConnections(ctx)
		if err != nil || len(rows) != 2 || len(c.Connections) != 2 {
			t.Fatalf("host readback = %+v, %v; controller has %d hosts", rows, err, len(c.Connections))
		}
		for _, conn := range rows {
			want := gateway
			if conn.ID == "stage" {
				want = stage
				if !slices.Equal(conn.Tags, latest.Tags) || conn.Host != latest.Host || conn.Port != latest.Port {
					t.Fatalf("authorization changed an unrelated persisted field: %+v", conn)
				}
			}
			pos := slices.IndexFunc(c.Connections, func(uiConn core.Connection) bool { return uiConn.ID == conn.ID })
			if pos < 0 || conn.AllowMCP != want || c.Connections[pos].AllowMCP != want {
				t.Fatalf("host %s permission: SQLite=%t, view index=%d, want=%t", conn.ID, conn.AllowMCP, pos, want)
			}
		}
	}
	tt, scroll := newAIAndMCPSettingsTester(420, 760, func(u *ui.Context, p theme.Palette) {
		RenderMCPSettingsPage(u, p, &c.MCPSettings, c.mcpSettingsCallbacks())
	})
	click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, 760, label) }
	wait := func(done func() bool) { awaitPhase1UI(t, queue, done); tt.Frame() }

	click("启用本地 MCP")
	wait(func() bool { return !c.MCPSettings.BusySave })
	click("允许执行远端 SSH 命令")
	wait(func() bool { return !c.MCPSettings.BusySave })
	saved, err := mcp.LoadSettings(ctx, c.Store)
	if err != nil || !saved.Enabled || !saved.AllowExec || saved.AllowSudo {
		t.Fatalf("MCP settings on disk = %+v, %v", saved, err)
	}

	click("允许 MCP 访问 预发服务器")
	if c.MCPSettings.BusyHostID != "stage" {
		t.Fatal("the target host did not enter its save state")
	}
	c.SetAllHostsMCPAccessAsync(false)
	if c.MCPSettings.BusyAllHosts {
		t.Fatal("bulk save overlapped a pending single-host change")
	}
	wait(func() bool { return c.MCPSettings.BusyHostID == "" })
	assertStored(true, false)
	requireTaskDialogTexts(t, tt, "已授权 1 / 2 台主机")

	click("全部允许")
	if !c.MCPSettings.BusyAllHosts {
		t.Fatal("bulk grant did not enter its save state")
	}
	wait(func() bool { return !c.MCPSettings.BusyAllHosts })
	assertStored(true, true)

	click("自检服务")
	requireTaskDialogTexts(t, tt, "自检中…")
	wait(func() bool { return !c.MCPSettings.SelfTestBusy })
	result := c.MCPSettings.SelfTestResult
	if !c.MCPSettings.SelfTestDone || !result.OK || result.ProtocolVersion != mcp.ProtocolVersion ||
		!result.Enabled || result.ApprovedHosts != 2 || result.ToolCount != 18 || result.ResourceCount != 3 || result.PromptCount != 4 {
		t.Fatalf("live MCP self-test = %+v", result)
	}
	requireTaskDialogTexts(t, tt, "自检通过", "18 个工具 · 3 项资源 · 4 个模板", "已授权 2 台主机")

	click("全部关闭")
	wait(func() bool { return !c.MCPSettings.BusyAllHosts })
	assertStored(false, false)
	if c.MCPSettings.SelfTestDone || tt.HasText("自检通过") {
		t.Fatal("revoking MCP access left a stale self-test result")
	}
	click("允许 MCP 访问 入口网关")
	wait(func() bool { return c.MCPSettings.BusyHostID == "" })
	assertStored(false, true)
	click("允许 MCP 访问 入口网关")
	wait(func() bool { return c.MCPSettings.BusyHostID == "" })
	assertStored(false, false)
}

func TestPhase2MCPClientImportLifecycle(t *testing.T) {
	c, queue := newPhase1TestController(t)
	home := t.TempDir()
	target := mcp.InstallTarget{
		HomeDir: home, AppDataDir: filepath.Join(home, "Roaming"), GOOS: "windows",
		ExecutablePath: filepath.Join(home, "MewoSSH 1", "mewossh.exe"), DataDir: c.DataDir,
	}
	c.MCPSettings.mcpInstallTargetOverride = &target
	c.PrivacyMask = true
	fixtures := []struct {
		id       mcp.ClientID
		name     string
		path     string
		original string
		kept     string
		managed  string
	}{
		{mcp.ClientCodex, "Codex CLI", filepath.Join(home, ".codex", "config.toml"),
			"# keep the Codex comment\n[mcp_servers.other]\ncommand = \"other-agent\"\n",
			"# keep the Codex comment", "[mcp_servers.mewossh]"},
		{mcp.ClientClaudeCode, "Claude Code", filepath.Join(home, ".claude.json"),
			`{"theme":"dark","mcpServers":{"other":{"command":"other-agent"}}}`, `"theme": "dark"`, `"mewossh":`},
	}
	invalidPath := filepath.Join(home, ".cursor", "mcp.json")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, fixture := range fixtures {
		write(fixture.path, fixture.original)
	}
	write(invalidPath, "{invalid")
	c.OpenMCPClientImportPage()
	if !c.SettingsOpen || c.SettingsPage != settingsMCP || c.MCPSettings.Subtab != mcpClientTab || !c.MCPSettings.ClientsLoading {
		t.Fatal("import entry point did not open and scan the local Agent tab")
	}
	awaitPhase1UI(t, queue, func() bool { return !c.MCPSettings.ClientsLoading })
	list := c.MCPSettings.Clients
	if !c.MCPSettings.ClientsLoaded || len(list) != 7 {
		t.Fatalf("client detection = %+v", list)
	}
	for _, client := range list {
		rel, err := filepath.Rel(home, client.ConfigPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("client %q was inspected outside the fixture home", client.ID)
		}
	}
	status := func(id mcp.ClientID, want mcp.InstallStatus) mcp.ClientInfo {
		t.Helper()
		for _, info := range c.MCPSettings.Clients {
			if info.ID == id {
				if info.Status != want {
					t.Fatalf("%s status = %q, want %q: %s", id, info.Status, want, info.Error)
				}
				return info
			}
		}
		t.Fatalf("%s missing from detection results", id)
		return mcp.ClientInfo{}
	}
	status(mcp.ClientCursor, mcp.StatusInvalidFile)
	tt, scroll := newAIAndMCPSettingsTester(1360, 880, func(u *ui.Context, p theme.Palette) {
		RenderMCPSettingsPage(u, p, &c.MCPSettings, c.mcpSettingsCallbacks())
	})
	click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, 880, label) }
	waitWrite := func(id mcp.ClientID) {
		t.Helper()
		if c.MCPSettings.BusyClientID != id {
			t.Fatalf("%s did not enter its write state", id)
		}
		awaitPhase1UI(t, queue, func() bool { return c.MCPSettings.BusyClientID == "" })
		tt.Frame()
		if c.MCPSettings.ClientStatusErr {
			t.Fatalf("client write failed: %s (%s)", c.MCPSettings.ClientStatusMsg, c.MCPSettings.clientDetail)
		}
	}
	for i, f := range fixtures {
		if found := status(f.id, mcp.StatusNotInstalled); !found.Detected || found.ConfigPath != f.path {
			t.Fatalf("client %s not detected from the fixture file: %+v", f.id, found)
		}

		click("一键导入 " + f.name)
		waitWrite(f.id)
		got := status(f.id, mcp.StatusInstalled)
		if got.CurrentCommand != target.ExecutablePath || !slices.Equal(got.CurrentArgs, []string{"mcp", "serve", "--data-dir", target.DataDir}) {
			t.Fatalf("installed launch config = %q %q", got.CurrentCommand, got.CurrentArgs)
		}
		requireTaskDialogTexts(t, tt, "已导入到 "+f.name, "备份：")
		assertSettingsHiddenText(t, tt, home)
		installed := read(f.path)
		backup := f.path + ".mewossh.bak"
		if !strings.Contains(installed, f.managed) || !strings.Contains(installed, "other-agent") ||
			!strings.Contains(installed, f.kept) || read(backup) != f.original {
			t.Fatalf("%s install did not preserve the original configuration and backup", f.name)
		}

		target.ExecutablePath = filepath.Join(home, fmt.Sprintf("MewoSSH update %d", i), "mewossh.exe")
		click("重新检测")
		awaitPhase1UI(t, queue, func() bool { return !c.MCPSettings.ClientsLoading })
		tt.Frame()
		status(f.id, mcp.StatusNeedsUpdate)
		click("更新配置 " + f.name)
		waitWrite(f.id)
		if updated := status(f.id, mcp.StatusInstalled); updated.CurrentCommand != target.ExecutablePath || read(backup) != installed {
			t.Fatalf("%s update did not change only the profile command or back up the prior file", f.name)
		}

		click("移除 " + f.name)
		waitWrite(f.id)
		status(f.id, mcp.StatusNotInstalled)
		if after := read(f.path); strings.Contains(after, f.managed) || !strings.Contains(after, "other-agent") || !strings.Contains(after, f.kept) {
			t.Fatalf("%s uninstall did not remove only the managed entry: %s", f.name, after)
		}
		requireTaskDialogTexts(t, tt, "已从 "+f.name+" 移除 MewoSSH MCP")
	}
	if read(invalidPath) != "{invalid" {
		t.Fatal("detecting an invalid configuration wrote to it")
	}
}

func TestPhase2MCPAuditVerifiesFilteredSnapshot(t *testing.T) {
	const allowedHost, deniedHost, secret = "192.0.2.31", "edge-private.example.test", "sk-demo-audit-fixture"
	c, queue := newPhase1TestController(t)
	c.PrivacyMask = true
	for _, entry := range []audit.Entry{
		{Source: "mcp", Host: allowedHost, Action: "exec", Summary: "读取运行状态"},
		{Source: "mcp", Host: deniedHost, Action: "exec", Summary: "拒绝主机操作 " + secret, Error: "该会话未开启 MCP 访问"},
	} {
		if _, err := c.AuditLog.Append(entry); err != nil {
			t.Fatal(err)
		}
	}
	c.OpenMCPSettingsPage()
	c.SettingsQuery = "audit"
	tt := ui.NewTesterWith(c.View, 1360, 840, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickTaskDialogControl(t, tt, "打开审计日志")
	wait := func() { awaitPhase1UI(t, queue, func() bool { return !c.MCPSettings.AuditLoading }); tt.Frame() }
	wait()
	requireTaskDialogTexts(t, tt, "哈希链完整 · 2 条记录", "读取运行状态", "拒绝主机操作")
	assertSettingsHiddenText(t, tt, allowedHost, deniedHost, secret)
	clickTaskDialogControl(t, tt, "已拦截")
	if tt.HasText("读取运行状态") || !tt.HasText("拒绝主机操作") {
		t.Fatal("blocked filter did not show only the denial")
	}
	clickTaskDialogControl(t, tt, "允许")
	if tt.HasText("拒绝主机操作") || !tt.HasText("读取运行状态") {
		t.Fatal("allowed filter did not show only the allowed operation")
	}
	clickTaskDialogControl(t, tt, "全部")

	clickTaskDialogControl(t, tt, "按主机筛选")
	tt.Type(allowedHost)
	tt.Key(0, ui.KeyEnter)
	wait()
	st := &c.MCPSettings
	if !st.AuditVerify.Valid || st.AuditVerify.Count != 2 || len(st.AuditEntries) != 1 || st.AuditEntries[0].Host != allowedHost {
		t.Fatalf("host-filtered verified snapshot: %+v, %+v", st.AuditVerify, st.AuditEntries)
	}
	assertSettingsHiddenText(t, tt, allowedHost, secret)

	path := c.auditPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte(secret), []byte("tampered"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	clickTaskDialogControl(t, tt, "刷新并校验")
	wait()
	requireTaskDialogTexts(t, tt, "检测到篡改 · 第 #2 条", "读取运行状态")
	if st.AuditVerify.Valid || st.AuditVerify.BrokenAtSeq != 2 || len(st.AuditEntries) != 1 || st.AuditEntries[0].Seq != 1 {
		t.Fatalf("the host query should verify the full chain and keep only the valid prefix: %+v / %+v", st.AuditVerify, st.AuditEntries)
	}
	c.RefreshAuditLogAsync(deniedHost)
	wait()
	if len(st.AuditEntries) != 0 || st.AuditVerify.BrokenAtSeq != 2 {
		t.Fatalf("the tampered entry passed the verification gate: %+v / %+v", st.AuditVerify, st.AuditEntries)
	}
	assertSettingsHiddenText(t, tt, allowedHost, deniedHost, secret, "tampered")
}
