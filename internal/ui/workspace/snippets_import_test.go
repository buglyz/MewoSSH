package workspace

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mewossh/assets"
	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestSnippetFilterAndParamRendering(t *testing.T) {
	snippets := []core.Snippet{
		{ID: "log", Title: "服务日志", Category: "Ops", Template: "journalctl -n {{lines=200}} -u {{unit=nginx}} # {{unit}}"},
		{ID: "net", Title: "LISTEN", Category: "Network", Template: "ss -tan"},
		{ID: "disk", Title: "剩余空间", Category: "Ops", Template: "df -h"},
	}
	var st SnippetDrawerState
	for _, tc := range []struct {
		name, category, query string
		want                  []string
	}{
		{"all", "", "", []string{"log", "net", "disk"}},
		{"category", "Ops", "", []string{"log", "disk"}},
		{"title", "", " listen ", []string{"net"}},
		{"category text", "", "oPS", []string{"log", "disk"}},
		{"command text", "Ops", "JOURNALctl", []string{"log"}},
		{"different category", "Network", "df -h", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st.ActiveCategory, st.Query = tc.category, tc.query
			var got []string
			for _, sn := range st.FilterSnippets(snippets) {
				got = append(got, sn.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("filtered IDs = %v, want %v", got, tc.want)
			}
		})
	}
	st.PrepareRun(snippets[0], nil)
	if want := map[string]string{"lines": "200", "unit": "nginx"}; !maps.Equal(st.ParamValues, want) {
		t.Fatalf("prefilled values = %v, want %v", st.ParamValues, want)
	}
	if got := st.RenderedCommand(); got != "journalctl -n 200 -u nginx # nginx" {
		t.Fatalf("default render = %q", got)
	}
	delete(st.ParamValues, "lines")
	st.ParamValues["unit"] = "sshd"
	if got := st.RenderedCommand(); got != "journalctl -n 200 -u sshd # sshd" {
		t.Fatalf("fallback and override render = %q", got)
	}
}

func TestSnippetTargetDefaults(t *testing.T) {
	targets := []SnippetTargetSession{
		{ID: "one", Connected: true, InBroadcast: true},
		{ID: "two", Connected: true, InBroadcast: true},
		{ID: "active", Connected: true, IsActive: true},
		{ID: "offline", InBroadcast: true},
	}
	st := SnippetDrawerState{DangerAck: true}
	st.PrepareRun(core.Snippet{Template: "uptime"}, targets)
	if got := st.SelectedTargetIDs(targets); !slices.Equal(got, []string{"one", "two"}) || st.DangerAck {
		t.Fatalf("broadcast defaults = %v, acknowledgment = %t", got, st.DangerAck)
	}
	targets[1].Connected = false
	st.PrepareRun(core.Snippet{Template: "uptime"}, targets)
	st.TargetSessionIDs["offline"], st.TargetSessionIDs["missing"] = true, true
	if got := st.SelectedTargetIDs(targets); !slices.Equal(got, []string{"active"}) {
		t.Fatalf("active fallback = %v", got)
	}
	targets[2].Connected = false
	st.PrepareRun(core.Snippet{Template: "uptime"}, targets)
	if got := st.SelectedTargetIDs(targets); len(got) != 0 {
		t.Fatalf("defaulted to an unintended target: %v", got)
	}
}

func TestSnippetDangerConfirmationGate(t *testing.T) {
	for _, tc := range []struct {
		name, template, preview string
		explicit                bool
	}{
		{"danger after substitution", "{{command=rm -rf /}}", "rm -rf /", false},
		{"explicit confirmation", "uptime", "uptime", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := SnippetDrawerState{}
			cb := SnippetPanelCallbacks{Targets: []SnippetTargetSession{
				{ID: "current", Title: "当前终端", Connected: true, IsActive: true},
				{ID: "second", Title: "备用终端", Connected: true},
			}}
			var calls int
			cb.OnExecute = func(command string, auto bool, ids []string) {
				calls++
				if command != tc.preview || !auto || !slices.Equal(ids, []string{"second"}) {
					t.Errorf("execute = (%q, %t, %v)", command, auto, ids)
				}
			}
			st.PrepareRun(core.Snippet{Title: "测试片段", Template: tc.template, RequireConfirm: tc.explicit, AutoEnter: true}, cb.Targets)
			if !st.NeedsDangerConfirmation() {
				t.Fatal("run did not require acknowledgment")
			}
			tester := newTaskDialogTester(420, 760, func(u *ui.Context, p theme.Palette) {
				cb.Palette = p
				RenderSnippetsModal(u, &st, cb)
			})
			checkBlocked := func() {
				t.Helper()
				tryTaskDialogButton(t, tester, "执行")
				if calls != 0 {
					t.Fatal("execute callback fired while blocked")
				}
			}
			checkBlocked()
			clickTaskDialogControl(t, tester, "我已核对命令和目标会话")
			if !st.DangerAck {
				t.Fatal("acknowledgment did not toggle")
			}
			if !tc.explicit {
				clickTaskDialogControl(t, tester, "参数 command")
				tester.Key(ui.Ctrl, ui.KeyA)
				tester.Type("rm -rf /test-fixture")
				if st.DangerAck || st.RenderedCommand() != "rm -rf /test-fixture" {
					t.Fatal("editing the reviewed command did not reset acknowledgment")
				}
				checkBlocked()
				clickTaskDialogControl(t, tester, "参数 command")
				tester.Key(ui.Ctrl, ui.KeyA)
				tester.Key(0, ui.KeyBackspace)
				clickTaskDialogControl(t, tester, "我已核对命令和目标会话")
			}
			cb.Targets[0].Connected = false
			tester.Frame()
			if st.DangerAck || len(st.SelectedTargetIDs(cb.Targets)) != 0 {
				t.Fatal("disconnected target retained its selection or acknowledgment")
			}
			checkBlocked()
			clickTaskDialogControl(t, tester, "全部已连会话")
			checkBlocked()
			clickTaskDialogControl(t, tester, "我已核对命令和目标会话")
			clickTaskDialogControl(t, tester, "执行")
			if calls != 1 || st.RunModalOpen {
				t.Fatalf("acknowledged run: calls=%d, run open=%t", calls, st.RunModalOpen)
			}
		})
	}
}

func TestRenderSnippetsModalViews(t *testing.T) {
	for _, size := range [][2]int{{1200, 800}, {420, 760}, {390, 760}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			sn := core.Snippet{ID: "log", Title: "实时日志", Category: "运维", Template: "journalctl -n {{lines=100}}", SortOrder: 3}
			st := SnippetDrawerState{Open: true}
			var saved core.Snippet
			var deleted, command string
			cb := SnippetPanelCallbacks{
				Snippets: []core.Snippet{sn, {ID: "disk", Title: "磁盘占用", Category: "巡检", Template: "df -h", AutoEnter: true}},
				Targets: []SnippetTargetSession{
					{ID: "active", Title: "网关", Endpoint: "•••@192.••.••.7:2222", Connected: true, IsActive: true},
					{ID: "off", Title: "维护节点", Endpoint: "•••@•••:22"},
				},
				OnSave: func(s core.Snippet) {
					saved = s
					st.EditorOpen = false
				},
				OnExecute: func(cmd string, auto bool, ids []string) {
					command = cmd
					if auto || !slices.Equal(ids, []string{"active"}) {
						t.Errorf("unexpected paste options: auto=%t, targets=%v", auto, ids)
					}
				},
				OnDelete: func(id string) { deleted = id },
			}
			tester := newTaskDialogTester(size[0], size[1], func(u *ui.Context, p theme.Palette) {
				cb.Palette = p
				RenderSnippetsModal(u, &st, cb)
			})
			requireTaskDialogTexts(t, tester, "命令片段", "全部", "巡检", "运维", sn.Title, "1 个参数", "自动回车")
			clickTaskDialogControl(t, tester, "+ 新建片段")
			clickTaskDialogControl(t, tester, "保存")
			requireTaskDialogTexts(t, tester, "请填写标题")
			if saved != (core.Snippet{}) {
				t.Fatal("empty form reached save callback")
			}
			clickTaskDialogControl(t, tester, "取消")

			clickTaskDialogControl(t, tester, "搜索片段")
			tester.Type("JOURNAL")
			if st.Query != "JOURNAL" || tester.HasText("磁盘占用") {
				t.Fatalf("search did not filter the library: %q, %v", st.Query, tester.Texts())
			}
			clickTaskDialogControl(t, tester, "运行")
			requireTaskDialogTexts(t, tester, "运行 · "+sn.Title, "journalctl -n 100", "已连接", "未连接", "•••@•••:22")
			clickTaskDialogControl(t, tester, "参数 lines")
			tester.Key(ui.Ctrl, ui.KeyA)
			tester.Type("25")
			requireTaskDialogTexts(t, tester, "journalctl -n 25")
			clickTaskDialogControl(t, tester, "仅当前会话")
			clickTaskDialogControl(t, tester, "填入终端")
			if command != "journalctl -n 25" {
				t.Fatalf("paste callback received %q", command)
			}

			clickTaskDialogControl(t, tester, "编辑")
			requireTaskDialogTexts(t, tester, "编辑片段", "{{lines}}", "执行前确认", "发送后自动回车")
			clickTaskDialogControl(t, tester, "编辑命令模板")
			tester.Key(0, ui.KeyEnd)
			tester.Type("\necho {{message=ok}}")
			requireTaskDialogTexts(t, tester, "{{message}}")
			clickTaskDialogControl(t, tester, "执行前确认")
			clickTaskDialogControl(t, tester, "发送后自动回车")
			clickTaskDialogControl(t, tester, "收藏为常用命令")
			clickTaskDialogControl(t, tester, "保存")
			if saved.ID != sn.ID || saved.SortOrder != sn.SortOrder || !saved.RequireConfirm || !saved.AutoEnter || !saved.Favorite ||
				saved.Template != sn.Template+"\necho {{message=ok}}" {
				t.Fatalf("edited snippet = %+v", saved)
			}
			clickTaskDialogControl(t, tester, "删除")
			if deleted != sn.ID {
				t.Fatalf("delete callback received %q", deleted)
			}
		})
	}
}

func TestSnippetFavoriteToggleAndQuickBookmarkPersist(t *testing.T) {
	c, queue := newPhase1TestController(t)
	original, err := c.Store.SaveSnippet(t.Context(), core.Snippet{
		ID: "health-check", Title: "服务健康检查", Category: "巡检", Template: "systemctl status sshd",
		RequireConfirm: true, SortOrder: 17,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.ReloadAllFromDB(t.Context())
	c.OpenSnippetsModal()
	c.SnippetDrawer.Query = "健康检查"
	tester := newTaskDialogTester(420, 760, func(u *ui.Context, p theme.Palette) {
		c.renderSnippetsDialog(u, p, nil)
	})
	clickTaskDialogControl(t, tester, "收藏命令")
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	tester.Frame()
	clickTaskDialogControl(t, tester, "★ 收藏")
	if !c.SnippetDrawer.OnlyFavorites || !tester.HasText(original.Title) || c.Toasts[0].Text != "已收藏命令" {
		t.Fatal("the updated command did not appear in the favorites filter")
	}
	favorites := c.FavoriteSnippets()
	if len(favorites) != 1 || favorites[0].ID != original.ID || favorites[0].Title != original.Title ||
		favorites[0].SortOrder != original.SortOrder || favorites[0].RequireConfirm != original.RequireConfirm {
		t.Fatalf("favorite toggle changed snippet fields: %+v", favorites)
	}
	clickTaskDialogControl(t, tester, "取消收藏")
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	tester.Frame()
	if tester.HasText(original.Title) || c.Toasts[0].Text != "已取消收藏" {
		t.Fatal("unfavorited item stayed in the filter")
	}
	clickTaskDialogControl(t, tester, "全部")
	requireTaskDialogTexts(t, tester, original.Title)
	if c.SnippetDrawer.OnlyFavorites {
		t.Fatal("all category did not restore the unfiltered state")
	}
	cmd := "printf '服务就绪'\n" + strings.Repeat("echo output; ", 10) + "true"
	c.QuickBookmarkCommandAsync("  " + cmd + "  ")
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	saved, err := c.Store.ListSnippets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(saved, func(sn core.Snippet) bool { return sn.Template == cmd })
	if idx < 0 || !saved[idx].Favorite || !saved[idx].AutoEnter || saved[idx].Category != "常用" || len([]rune(saved[idx].Title)) > 32 {
		t.Fatalf("quick bookmark did not persist the command and defaults: %+v", saved)
	}
	c.QuickBookmarkCommandAsync(cmd)
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	after, err := c.Store.ListSnippets(t.Context())
	savedID := saved[idx].ID
	idx = slices.IndexFunc(after, func(sn core.Snippet) bool { return sn.ID == savedID })
	if err != nil || len(after) != len(saved) || idx < 0 || after[idx].Favorite {
		t.Fatalf("quick bookmark duplicated the command instead of toggling it: %+v (%v)", after, err)
	}
}

func TestRenderMultiImportModalAndPrivacyMask(t *testing.T) {
	path := `C:\Users\import_owner\migrations\relay.internal.example`
	result := core.ImportBatchResult{
		FilesScanned: 4,
		Warnings:     []string{path + ": skipped non-SSH session", path + ": encrypted password skipped"},
		Sessions: []core.ImportedSession{
			{Source: core.ImportSourceFinalShell, Name: "日志节点", GroupName: "运维", Host: "198.51.100.17", Port: 2222, Username: "f_owner"},
			{Source: core.ImportSourceXshell, Name: "交换节点", GroupName: "SHELL_USER 专用", Host: "relay.internal.example", Username: "shell_user"},
			{Source: core.ImportSourceTermiusCSV, Name: "2001:db8::a01", GroupName: "机房", Host: "2001:db8::a01", Username: "term_owner"},
			{Source: core.ImportSourcePuTTYReg, Name: "putty_owner@127.0.0.1", Host: "127.0.0.1", Username: "putty_owner"},
		},
	}
	st := MultiImportModalState{Open: true, Scanning: true, ErrorMsg: "stale error"}
	st.ApplyBatchResult(path, result)
	if st.SourcePath != path || st.FilesScanned != result.FilesScanned || st.ErrorMsg != "" || st.Scanning ||
		!slices.Equal(st.Warnings, result.Warnings) || !reflect.DeepEqual(st.SelectedSessions(), result.Sessions) {
		t.Fatalf("batch not applied: %+v", st)
	}
	st.SelectAll(false)
	if got := st.SelectedSessions(); len(got) != 0 {
		t.Fatalf("clear selected %d sessions", len(got))
	}
	st.SelectAll(true)
	if !reflect.DeepEqual(st.SelectedSessions(), result.Sessions) {
		t.Fatal("select all changed the batch")
	}
	st.ErrorMsg = "open " + path + ": access denied"
	var confirmed [][]core.ImportedSession
	cb := MultiImportCallbacks{
		PrivacyMask: true,
		OnConfirmImport: func(selected []core.ImportedSession) {
			confirmed = append(confirmed, selected)
			st.Importing = true
		},
	}
	tester := newTaskDialogTester(420, 760, func(u *ui.Context, p theme.Palette) {
		cb.Palette = p
		RenderMultiImportModal(u, &st, cb)
	})
	requireTaskDialogTexts(t, tester, "FinalShell", "Xshell", "Termius", "PuTTY", "日志节点", "交换节点",
		"•••@198.••.•••.17:2222", "•••@•••:22", "已选 4 台", "导入操作失败，请重试")
	clickTaskDialogControl(t, tester, "2 条导入提示")
	requireTaskDialogTexts(t, tester, "已跳过 1 条非 SSH 会话", "已跳过 1 条凭据")
	for _, txt := range tester.Texts() {
		for _, secret := range []string{"import_owner", "198.51.100.17", "relay.internal.example", "2001:db8::a01",
			"127.0.0.1", "f_owner", "shell_user", "term_owner", "putty_owner"} {
			if strings.Contains(strings.ToLower(txt), secret) {
				t.Errorf("privacy mode exposed %q in %q", secret, txt)
			}
		}
	}
	clickTaskDialogControl(t, tester, "清空选择")
	requireTaskDialogTexts(t, tester, "已选 0 台")
	tryTaskDialogButton(t, tester, "导入所选主机")
	if len(confirmed) != 0 {
		t.Fatal("empty selection reached confirm callback")
	}
	clickTaskDialogControl(t, tester, "交换节点")
	clickTaskDialogControl(t, tester, "导入所选主机")
	if len(confirmed) != 1 || !reflect.DeepEqual(confirmed[0], result.Sessions[1:2]) {
		t.Fatalf("import callback received %v", confirmed)
	}
	tryTaskDialogButton(t, tester, "导入所选主机")
	tester.Key(0, ui.KeyEscape)
	if !st.Open || len(confirmed) != 1 {
		t.Fatal("pending import was dismissed or submitted again")
	}
}

func TestMultiImportSourceActions(t *testing.T) {
	st := MultiImportModalState{Open: true}
	var pickedFile, pickedDirectory core.ImportSourceKind
	var scanned, closed int
	cb := MultiImportCallbacks{
		OnPickFile:      func(kind core.ImportSourceKind) { pickedFile = kind },
		OnPickDirectory: func(kind core.ImportSourceKind) { pickedDirectory = kind },
		OnScanLocalSSH:  func() { scanned++; st.Scanning = true },
		OnClose:         func() { closed++ },
	}
	tester := newTaskDialogTester(390, 760, func(u *ui.Context, p theme.Palette) {
		cb.Palette = p
		RenderMultiImportModal(u, &st, cb)
	})
	clickTaskDialogControl(t, tester, "选择文件")
	for _, choice := range []struct {
		label string
		kind  core.ImportSourceKind
	}{
		{"SSH Config", core.ImportSourceSSHConfig}, {"FinalShell", core.ImportSourceFinalShell},
		{"Xshell", core.ImportSourceXshell}, {"MobaXterm", core.ImportSourceMobaXterm},
		{"SecureCRT", core.ImportSourceSecureCRT}, {"Tabby", core.ImportSourceTabby},
		{"WindTerm", core.ImportSourceWindTerm}, {"PuTTY", core.ImportSourcePuTTYReg},
		{"Termius", core.ImportSourceTermiusJSON},
	} {
		clickTaskDialogControl(t, tester, choice.label)
		if st.Kind != choice.kind {
			t.Fatalf("%s selected %q, want %q", choice.label, st.Kind, choice.kind)
		}
	}
	requireTaskDialogTexts(t, tester, "Termius 本地数据库已加密", "CSV、JSON", "~/.ssh/config")
	clickTaskDialogControl(t, tester, "选择目录")
	if pickedFile != core.ImportSourceAuto || pickedDirectory != core.ImportSourceTermiusJSON {
		t.Fatalf("picker kinds = %q, %q", pickedFile, pickedDirectory)
	}
	clickTaskDialogControl(t, tester, "扫描 ~/.ssh/config")
	requireTaskDialogTexts(t, tester, "正在扫描…")
	tryTaskDialogButton(t, tester, "扫描 ~/.ssh/config")
	if scanned != 1 {
		t.Fatalf("scan requests = %d", scanned)
	}
	st.ApplyBatchResult("~/.ssh/config", core.ImportBatchResult{})
	tester.Frame()
	requireTaskDialogTexts(t, tester, "未发现可导入主机", "已扫描 0 个文件")
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.Open || closed != 1 {
		t.Fatalf("close: open=%t, calls=%d", st.Open, closed)
	}
}

func TestMultiImportTermiusSelectsCSVJSONAndSSHConfig(t *testing.T) {
	root := t.TempDir()
	for _, fixture := range []struct {
		name, data, host string
		source           core.ImportSourceKind
	}{
		{"hosts.CSV", "Address,Name\ncsv.example.test,CSV\n", "csv.example.test", core.ImportSourceTermiusCSV},
		{"export.json", `{"hosts":[{"label":"JSON","address":"json.example.test"}]}`, "json.example.test", core.ImportSourceTermiusJSON},
		{"sshconfig", "Host demo\n HostName config.example.test\n", "config.example.test", core.ImportSourceSSHConfig},
	} {
		path := filepath.Join(root, fixture.name)
		if err := os.WriteFile(path, []byte(fixture.data), 0o600); err != nil {
			t.Fatal(err)
		}
		batch, err := readMultiImportBatch(path, core.ImportSourceTermiusJSON)
		if err != nil || len(batch.Sessions) != 1 || batch.Sessions[0].Source != fixture.source || batch.Sessions[0].Host != fixture.host {
			t.Fatalf("%s: %+v (%v)", fixture.name, batch, err)
		}
	}
	batch, err := readMultiImportBatch(root, core.ImportSourceTermiusJSON)
	if err != nil || batch.FilesScanned != 3 || len(batch.Sessions) != 3 {
		t.Fatalf("mixed Termius export folder: %+v (%v)", batch, err)
	}
}

func newTaskDialogTester(w, h int, view func(*ui.Context, theme.Palette)) *ui.Tester {
	assets.RegisterFonts()
	tester := ui.NewTester(func(u *ui.Context) { view(u, theme.Apply(u, true)) }, w, h)
	tester.Advance(theme.DurSurface)
	tester.Frame()
	return tester
}

func clickTaskDialogControl(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("click %q: %v; rendered: %v", label, err, tester.Texts())
	}
	tester.Advance(theme.DurSurface)
	tester.Frame()
}

func tryTaskDialogButton(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	rect, ok := tester.Find(label)
	if !ok {
		t.Fatalf("missing button %q", label)
	}
	tester.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tester.Frame()
}

func requireTaskDialogTexts(t *testing.T, tester *ui.Tester, want ...string) {
	t.Helper()
	for _, label := range want {
		if !tester.HasText(label) {
			t.Errorf("missing %q in %v", label, tester.Texts())
		}
	}
}
