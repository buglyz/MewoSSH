package workspace

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"mewossh/assets"
	"mewossh/internal/audit"
	"mewossh/internal/core"
	"mewossh/internal/mcp"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestMCPClientSnippetsMatchTransportAndTarget(t *testing.T) {
	st := MCPSettingsState{
		ExecutablePath: `C:\Program Files\Private Agent\mewossh.exe`,
		DataDir:        `D:\私有资料\工作台 数据`,
	}
	decode := func(text string) mcpServerConfig {
		t.Helper()
		var cfg struct{ MCPServers map[string]mcpServerConfig }
		if err := json.Unmarshal([]byte(text), &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg.MCPServers["mewossh"]
	}
	if got := decode(BuildMCPClientSnippet(st.ExecutablePath)); got.Command != st.ExecutablePath ||
		!slices.Equal(got.Args, []string{"mcp", "serve"}) {
		t.Fatalf("generic stdio = %+v", got)
	}
	if got := decode(st.clientSnippet(false)); got.Command != st.ExecutablePath ||
		!slices.Equal(got.Args, []string{"mcp", "serve", "--data-dir", st.DataDir}) {
		t.Fatalf("profile stdio = %+v", got)
	}
	for _, format := range []int{mcpSnippetJSON, mcpSnippetTOML} {
		st.TargetClient = format
		preview := st.clientSnippet(true)
		if !strings.Contains(preview, "mewossh.exe") || !strings.Contains(preview, "资料目录") ||
			strings.Contains(preview, "Private Agent") || strings.Contains(preview, "私有资料") {
			t.Fatalf("preview format %d did not keep placeholders and hide local directories", format)
		}
	}
	toml := st.clientSnippet(false)
	if !strings.Contains(toml, "[mcp_servers.mewossh]") || !strings.Contains(toml, "--data-dir") ||
		!strings.Contains(toml, "Private Agent") {
		t.Fatalf("Codex TOML = %q", toml)
	}

	st.TargetClient, st.UseSSE, st.SSEEndpoint = mcpSnippetSSE, true, "http://[::1]:19420/sse"
	if st.clientSnippet(false) != "" {
		t.Fatal("an SSE stdio bridge needs a command")
	}
	st.SSEBridge = "mcp-remote"
	if got := decode(st.clientSnippet(false)); got.Command != st.SSEBridge ||
		!slices.Equal(got.Args, []string{st.SSEEndpoint, "--transport", "sse-only"}) {
		t.Fatalf("SSE bridge = %+v", got)
	}
	if preview := st.clientSnippet(true); strings.Contains(preview, st.SSEEndpoint) || strings.Contains(preview, st.SSEBridge) {
		t.Fatal("SSE preview exposed the bridge's details")
	}
	for _, address := range []string{"https://public.example.test/sse", "http://user:secret@localhost:19420/sse"} {
		st.SSEEndpoint = address
		if st.clientSnippet(false) != "" {
			t.Fatalf("accepted unsupported SSE address %q", address)
		}
	}
}

func TestMCPSettingsPageDesktopAndCompact(t *testing.T) {
	for _, size := range [][2]int{{1360, 880}, {420, 760}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			const login, host, dir = "private-operator", "private-edge.example.test", "Private Agent Home"
			st := MCPSettingsState{Settings: mcp.DefaultSettings(), ExecutablePath: `C:\Private Agent Home\mewossh.exe`,
				DataDir: `D:\Private Agent Home\profile`}
			clients := []mcp.ClientInfo{
				{ID: mcp.ClientClaudeCode, Name: "Claude Code", Format: "json", Status: mcp.StatusNotInstalled, Detected: true,
					ConfigPath: `C:\Users\Private Agent Home\.claude.json`},
				{ID: mcp.ClientCodex, Name: "Codex CLI", Format: "toml", Status: mcp.StatusNeedsUpdate},
				{ID: mcp.ClientAntigravity, Name: "Antigravity", Format: "json", Status: mcp.StatusInstalled},
				{ID: mcp.ClientCursor, Name: "Cursor", Format: "json", Status: mcp.StatusInvalidFile,
					Error: "invalid JSON in " + dir},
			}
			hosts := []core.Connection{{ID: "gateway", Name: "预发网关", Username: login, Host: host, Port: 2222, JumpChain: []string{"bastion"}}}
			saves, refreshes, tests, bulk := 0, 0, 0, 0
			var imported, removed mcp.ClientID
			var snippet string
			cb := MCPSettingsCallbacks{
				PrivacyMask: true, Hosts: hosts,
				OnUpdateSettings: func(next mcp.Settings) { saves++; st.Settings = next },
				OnToggleHostMCP: func(id string, allow bool) {
					if id != "gateway" || !allow {
						t.Fatalf("host callback = %q, %v", id, allow)
					}
					hosts[0].AllowMCP = allow
				},
				OnSetAllHostsMCP: func(allow bool) { bulk++; hosts[0].AllowMCP = allow },
				OnSelfTest: func() {
					tests++
					st.SelfTestDone = true
					st.SelfTestResult = mcp.SelfTestResult{OK: true, ProtocolVersion: mcp.ProtocolVersion, ToolCount: 18,
						ResourceCount: 3, PromptCount: 4, LatencyMs: 2, ApprovedHosts: 1}
				},
				OnRefreshClients:  func() { refreshes++; st.Clients, st.ClientsLoaded = clients, true },
				OnInstallClient:   func(id mcp.ClientID) { imported = id },
				OnUninstallClient: func(id mcp.ClientID) { removed = id },
				OnCopyMCPConfig:   func(config string) { snippet = config },
			}
			tt, scroll := newAIAndMCPSettingsTester(size[0], size[1], func(u *ui.Context, p theme.Palette) {
				RenderMCPSettingsPage(u, p, &st, cb)
			})
			click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, size[1], label) }
			top := func() { scroll.Y = 0; tt.Frame() }

			requireTaskDialogTexts(t, tt, "MCP 与审计", "服务总开关", "本地 MCP 未启用", "能力授权范围",
				"已勾选 1 / 4 项", "已授权 0 / 1 台主机", "高危", "跳板", "•••@•••:2222")
			requireSettingsBounds(t, tt, size[0], "自检服务", "权限与主机", "审计日志", "全部允许", "全部关闭")
			assertSettingsHiddenText(t, tt, host, login, "AI 助手")
			_ = tt.Click("允许执行远端 SSH 命令")
			if saves != 0 {
				t.Fatal("the disabled command permission accepted a click")
			}
			click("启用本地 MCP")
			click("允许执行远端 SSH 命令")
			click("允许 MCP 访问 预发网关")
			requireTaskDialogTexts(t, tt, "已授权 1 / 1 台主机")
			click("全部关闭")
			click("自检服务")
			if saves != 2 || !st.Settings.AllowExec || hosts[0].AllowMCP || bulk != 1 || tests != 1 {
				t.Fatalf("permissions/writes = %+v / %d, bulk=%d tests=%d", st.Settings, saves, bulk, tests)
			}
			requireTaskDialogTexts(t, tt, "自检通过", "18 个工具 · 3 项资源 · 4 个模板")

			top()
			click("一键接入")
			requireTaskDialogTexts(t, tt, "一键导入到本机 Agent", "Claude Code", "Codex CLI", "Antigravity", "Cursor",
				"已接入 1 / 4", "已检测", "需更新", "请先修复原配置", "…/.claude.json")
			requireSettingsBounds(t, tt, size[0], "重新检测", "一键导入 Claude Code", "更新配置 Codex CLI")
			assertSettingsHiddenText(t, tt, dir)
			click("一键导入 Claude Code")
			if imported != mcp.ClientClaudeCode || refreshes != 1 {
				t.Fatalf("import/detection = %q/%d", imported, refreshes)
			}
			click("更新配置 Codex CLI")
			click("移除 Codex CLI")
			if imported != mcp.ClientCodex || removed != mcp.ClientCodex {
				t.Fatalf("update/remove = %q/%q", imported, removed)
			}
			if r, ok := tt.Find("查看配置"); ok && r.Y+32 > float32(size[1]) {
				scroll.Y += r.Y - 30
				tt.Frame()
			}
			preview, _ := tt.Find("查看配置")
			copy, _ := tt.Find("复制配置")
			if preview.Y != copy.Y || preview.H <= 0 || preview.H != copy.H || preview.X+preview.W > copy.X {
				t.Fatalf("manual config actions do not share an aligned row: %+v / %+v", preview, copy)
			}
			click("查看配置")
			requireTaskDialogTexts(t, tt, "mcp.json", "mewossh.exe", "资料目录")
			assertSettingsHiddenText(t, tt, dir)
			click("TOML（Codex）")
			requireTaskDialogTexts(t, tt, "config.toml", "[mcp_servers.mewossh]")
			click("复制配置")
			if snippet != mcp.FormatClientSnippet(mcp.ClientCodex, st.ExecutablePath, st.DataDir) || !tt.HasText("已复制") {
				t.Fatal("copy did not return a usable Codex configuration")
			}
			click("SSE 桥接")
			st.SSEEndpoint, st.SSEBridge = "http://[::1]:19420/sse", "private-sse-bridge"
			tt.Frame()
			requireTaskDialogTexts(t, tt, "本机 SSE 桥接地址", "已安装的 SSE → stdio 桥接命令")
			assertSettingsHiddenText(t, tt, st.SSEEndpoint, st.SSEBridge)
			click("收起配置")

			top()
			click("工具与能力")
			requireTaskDialogTexts(t, tt, "MCP 工具列表", "18 个工具", "MCP 资源与运维模板", "需命令权限", "需文件权限", "可用", "未开启")
			for _, tool := range mcp.CatalogTools() {
				requireTaskDialogTexts(t, tt, tool.Name)
			}
			for _, resource := range mcp.CatalogResources() {
				requireTaskDialogTexts(t, tt, resource.URI)
			}
			for _, prompt := range mcp.CatalogPrompts() {
				requireTaskDialogTexts(t, tt, prompt.Name)
			}
			click("只读")
			if tt.HasText("run_command") || !tt.HasText("list_sessions") {
				t.Fatal("read-only filter did not isolate read-only tools")
			}
			click("写入 / 执行")
			if !tt.HasText("run_command") || tt.HasText("list_sessions") {
				t.Fatal("write/execute filter did not isolate write tools")
			}
			top()
			click("一键接入")
			if refreshes != 1 {
				t.Fatal("returning to the initialized client tab repeated detection")
			}
		})
	}
}

func TestMCPAuditFiltersAndClipboardPrivacy(t *testing.T) {
	const ip, host, username, token = "192.0.2.52", "edge.example.test", "private-operator", "sk-demo-fixture-token"
	st := MCPSettingsState{
		AuditVerify: audit.VerifyResult{Valid: true, Count: 2},
		AuditEntries: []audit.Entry{
			{Seq: 2, Source: "mcp", Action: "exec", Host: host, Summary: "切换目标 " + username + "@" + host,
				Error: "该会话未开启 MCP 访问", Timestamp: "2026-12-07T01:02:03Z"},
			{Seq: 1, Source: "mcp", Action: "exec", Host: ip, Summary: "\x1b[31m查看运行状态 " + token,
				Timestamp: "2026-12-07T00:04:07Z"},
		},
	}
	var copied, refreshedHost string
	var refreshes int
	cb := MCPSettingsCallbacks{
		PrivacyMask: true,
		Hosts:       []core.Connection{{Host: host, Username: username}},
		OnRefreshAudit: func(host string) {
			refreshedHost = host
			refreshes++
		},
		OnCopyAudit: func(text string) { copied = text },
	}
	tt, scroll := newAIAndMCPSettingsTester(420, 760, func(u *ui.Context, p theme.Palette) {
		RenderMCPSettingsPage(u, p, &st, cb)
	})
	click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, 760, label) }
	click("审计日志")
	requireTaskDialogTexts(t, tt, "哈希链完整 · 2 条记录", "切换目标", "查看运行状态", "01:02:03 UTC")
	requireSettingsBounds(t, tt, 420, "按主机筛选", "刷新并校验", "复制日志")
	assertSettingsHiddenText(t, tt, ip, host, username, token, "\x1b")
	click("已拦截")
	if tt.HasText("查看运行状态") || !tt.HasText("切换目标") {
		t.Fatal("result filter did not isolate the blocked entry")
	}
	click("复制日志")
	if !st.CopiedAudit || !strings.Contains(copied, "#2 · 已拦截") || strings.Contains(copied, "#1 ·") {
		t.Fatalf("clipboard did not use only the visible entries: %q", copied)
	}
	for _, private := range []string{ip, host, username, token, "\x1b"} {
		if strings.Contains(copied, private) {
			t.Fatal("clipboard exposed a private audit value")
		}
	}
	click("允许")
	if !tt.HasText("查看运行状态") || tt.HasText("切换目标") || st.CopiedAudit {
		t.Fatal("allowed filter did not reset copied state and select the allowed entry")
	}
	click("复制日志")
	if !strings.Contains(copied, "#1 · 允许") || strings.Contains(copied, token) || strings.Contains(copied, "\x1b") {
		t.Fatal("audit copy did not sanitize credentials and ANSI escapes")
	}
	click("全部")
	st.AuditHostFilter = host
	tt.Frame()
	assertSettingsHiddenText(t, tt, host)
	click("刷新并校验")
	if refreshes != 2 || refreshedHost != host || tt.HasText("查看运行状态") {
		t.Fatalf("host filter = %q after %d refreshes", refreshedHost, refreshes)
	}
	if !auditEntryBlocked(audit.Entry{Source: "ai", Action: "tool_permission", Error: aiPermissionDenied}) {
		t.Fatal("legacy permission denial stopped matching the blocked filter")
	}
}

func TestMCPAuditPagination(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"desktop", 1200, 800}, {"compact", 420, 760}} {
		t.Run(size.name, func(t *testing.T) {
			entries := make([]audit.Entry, 0, 15)
			for i := 15; i >= 1; i-- {
				errMsg := ""
				if i%3 == 0 {
					errMsg = "该会话未开启 MCP 访问"
				}
				entries = append(entries, audit.Entry{
					Seq:       uint64(i),
					Source:    "mcp",
					Action:    "exec",
					Host:      "prod.example.test",
					Summary:   fmt.Sprintf("audit-cmd-%02d", i),
					Error:     errMsg,
					Timestamp: "2026-12-12T10:00:00Z",
				})
			}
			st := MCPSettingsState{
				Subtab:       mcpAuditTab,
				AuditVerify:  audit.VerifyResult{Valid: true, Count: len(entries)},
				AuditEntries: entries,
			}
			var copied string
			cb := MCPSettingsCallbacks{
				OnCopyAudit: func(text string) { copied = text },
			}
			tt, scroll := newAIAndMCPSettingsTester(size.w, size.h, func(u *ui.Context, p theme.Palette) {
				RenderMCPSettingsPage(u, p, &st, cb)
			})
			click := func(label string) { clickAIAndMCPSettings(t, tt, scroll, size.h, label) }

			// Page 1 shows the first 6 newest entries (#15..#10), not #9.
			if !tt.HasText("audit-cmd-15") || !tt.HasText("audit-cmd-10") || tt.HasText("audit-cmd-09") {
				t.Fatalf("audit page 1 mismatch: %v", tt.Texts())
			}
			if prev, ok := tt.AccessByRole(ui.RoleButton, "上一页"); !ok || !prev.Disabled {
				t.Fatalf("上一页 should be disabled on page 1: %+v", prev)
			}

			click("下一页")
			if st.AuditPage != 1 || tt.HasText("audit-cmd-10") || !tt.HasText("audit-cmd-09") || !tt.HasText("audit-cmd-04") || tt.HasText("audit-cmd-03") {
				t.Fatalf("audit page 2 mismatch (page=%d): %v", st.AuditPage, tt.Texts())
			}

			click("下一页")
			if st.AuditPage != 2 || !tt.HasText("audit-cmd-03") || !tt.HasText("audit-cmd-01") || tt.HasText("audit-cmd-04") {
				t.Fatalf("audit page 3 mismatch (page=%d): %v", st.AuditPage, tt.Texts())
			}
			if next, ok := tt.AccessByRole(ui.RoleButton, "下一页"); !ok || !next.Disabled {
				t.Fatalf("下一页 should be disabled on the last page: %+v", next)
			}

			// Copying exports all matching verified entries, not just the visible page.
			scroll.Y = 0
			tt.Frame()
			click("复制日志")
			if !strings.Contains(copied, "#15 ·") || !strings.Contains(copied, "#1 ·") {
				t.Fatalf("copy should include all filtered entries: %q", copied)
			}

			// Changing result filter resets back to page 1 (5 blocked entries fit on 1 page -> hides pager).
			click("已拦截")
			if st.AuditPage != 0 || !tt.HasText("audit-cmd-15") || tt.HasText("audit-cmd-14") || tt.HasText("下一页") {
				t.Fatalf("changing filter did not reset pagination: page=%d texts=%v", st.AuditPage, tt.Texts())
			}
		})
	}
}

func newAIAndMCPSettingsTester(w, h int, render func(*ui.Context, theme.Palette)) (*ui.Tester, *ui.ScrollState) {
	assets.RegisterFonts()
	scroll := new(ui.ScrollState)
	tt := ui.NewTesterWith(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ui.Row(u).Fill().Justify(ui.Center).Background(p.Island).Children(func() {
			ui.Scroll(u.Key("mcp-settings-test-scroll")).TrackScroll(scroll).
				Width(min(638, float32(w))).FillHeight().Children(func() {
				ui.Column(u).FillWidth().Padding(8, 14).Children(func() { render(u, p) })
			})
		})
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	return tt, scroll
}

func clickAIAndMCPSettings(t *testing.T, tt *ui.Tester, scroll *ui.ScrollState, h int, label string) {
	t.Helper()
	if r, ok := tt.Find(label); ok && (r.Y < 0 || r.Y+r.H > float32(h)) {
		scroll.Y = max(0, scroll.Y+r.Y-12)
		tt.Frame()
	}
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v; rendered: %v", label, err, tt.Texts())
	}
}

func requireSettingsBounds(t *testing.T, tt *ui.Tester, w int, labels ...string) {
	t.Helper()
	x := float32(w)/2 - min(610, float32(w-28))/2
	for _, label := range labels {
		if r, ok := tt.Find(label); !ok || r.W <= 0 || r.X < x-1 || r.X+r.W > float32(w)-x+1 {
			t.Errorf("%q overflows the settings pane: %+v", label, r)
		}
	}
}

func assertSettingsHiddenText(t *testing.T, tt *ui.Tester, hidden ...string) {
	t.Helper()
	for _, text := range hidden {
		if tt.HasText(text) {
			t.Error("private text was visible in the rendered frame")
		}
		for _, a := range tt.AccessAll() {
			if strings.Contains(a.Name, text) || strings.Contains(a.Value, text) ||
				strings.Contains(a.Description, text) || strings.Contains(a.Placeholder, text) {
				t.Error("private text was exposed to assistive technology")
			}
		}
	}
}
