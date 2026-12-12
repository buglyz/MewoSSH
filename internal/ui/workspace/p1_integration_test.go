package workspace

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"mewossh/internal/core"
	mewossh "mewossh/internal/ssh"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func newPhase1TestController(t *testing.T) (*Controller, <-chan func()) {
	t.Helper()
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Windows ConPTY hangs up asynchronously. Wait for the shell to
		// release its working directory before testing removes the profile.
		var exits []<-chan struct{}
		for _, tab := range c.Sessions {
			if tab.IsLocal && tab.RootPane != nil {
				for _, leaf := range tab.RootPane.AllLeaves() {
					if leaf.Term != nil {
						exits = append(exits, leaf.Term.Done())
					}
				}
			}
		}
		c.Close()
		for _, done := range exits {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("local shell still running after test cleanup")
			}
		}
	})
	queue := make(chan func(), 16)
	c.postUITest = func(fn func()) { queue <- fn }
	return c, queue
}

func awaitPhase1UI(t *testing.T, queue <-chan func(), done func() bool) {
	t.Helper()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for !done() {
		select {
		case fn := <-queue:
			fn()
		case <-timer.C:
			t.Fatal("controller did not post completion")
		}
	}
}

func TestPhase1SnippetPersistence(t *testing.T) {
	c, queue := newPhase1TestController(t)
	ctx := context.Background()
	initial, err := c.Store.ListSnippets(ctx)
	if err != nil || !slices.Equal(initial, c.Snippets) || !slices.ContainsFunc(initial, func(sn core.Snippet) bool {
		return sn.ID == "snip_nginx_429" && len(core.ExtractSnippetVars(sn.Template)) > 0
	}) {
		t.Fatalf("startup did not load seeded snippets: %v, %v", c.Snippets, err)
	}
	c.OpenSnippetsModal()
	c.SnippetDrawer.OpenNewEditor()
	c.SaveSnippetAsync(core.Snippet{Category: "巡检", Title: "检查负载", Template: "uptime # {{node=app}}", AutoEnter: true})
	if !c.SnippetDrawer.Busy || !c.SnippetDrawer.EditorOpen {
		t.Fatal("save left the editor before its SQLite result")
	}
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	persisted, err := c.Store.ListSnippets(ctx)
	if err != nil || !slices.Equal(persisted, c.Snippets) || len(persisted) != len(initial)+1 ||
		c.SnippetDrawer.EditorOpen || c.Toasts[0].Kind != ToastSuccess {
		t.Fatalf("save did not refresh the library: %+v, %v, %+v", c.SnippetDrawer, err, c.Toasts)
	}
	idx := slices.IndexFunc(persisted, func(sn core.Snippet) bool { return sn.Title == "检查负载" })
	if idx < 0 || persisted[idx].Template != "uptime # {{node=app}}" || !persisted[idx].AutoEnter {
		t.Fatalf("saved snippet lost its template or options: %+v", persisted)
	}
	c.DeleteSnippetAsync(persisted[idx].ID)
	awaitPhase1UI(t, queue, func() bool { return !c.SnippetDrawer.Busy })
	persisted, err = c.Store.ListSnippets(ctx)
	if err != nil || !slices.Equal(initial, persisted) || !slices.Equal(persisted, c.Snippets) || c.Toasts[0].Kind != ToastSuccess {
		t.Fatalf("delete did not persist and refresh the initial library: %v, %v, %+v", c.Snippets, err, c.Toasts)
	}
}

func phase1PipeTerminal(t *testing.T) (*terminal.Terminal, net.Conn) {
	t.Helper()
	input, peer := net.Pipe()
	term, err := terminal.New(terminal.Options{Conn: input})
	if err != nil {
		input.Close()
		peer.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		peer.Close()
		term.Close()
	})
	return term, peer
}

func assertPhase1TerminalWrite(t *testing.T, peer net.Conn, want string) {
	t.Helper()
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	var buf [256]byte
	n, err := peer.Read(buf[:])
	if got := string(buf[:n]); err != nil || got != want {
		t.Fatalf("terminal wrote %q (err %v), want %q", got, err, want)
	}
}

func TestPhase1ExecuteSnippetOnActivePanes(t *testing.T) {
	inactive, inactivePeer := phase1PipeTerminal(t)
	active, activePeer := phase1PipeTerminal(t)
	local, localPeer := phase1PipeTerminal(t)
	closed := make(chan struct{})
	defer close(closed)
	remote := &SessionTab{
		ID: "remote", State: SessionConnected, Term: inactive, ActivePaneID: "right", InBroadcast: true,
		RootPane: &PaneNode{IsSplit: true, Left: NewLeafPane("left", inactive, nil), Right: NewLeafPane("right", active, nil)},
	}
	c := &Controller{closed: closed, ActiveTabIdx: 1, Sessions: []*SessionTab{
		remote,
		{ID: "local", IsLocal: true, State: SessionConnected, Term: local, InBroadcast: true},
		{ID: "offline", State: SessionDisconnected, Term: inactive},
	}}
	sn := core.Snippet{Template: "echo {{word=default}}", AutoEnter: true}
	c.SnippetDrawer.PrepareRun(sn, c.snippetTargets(remote))
	if ids := c.SnippetDrawer.SelectedTargetIDs(c.snippetTargets(remote)); !slices.Equal(ids, []string{"remote"}) {
		t.Fatalf("disarmed broadcast affected snippet targets: %v", ids)
	}
	c.BroadcastMode = true
	targets := c.snippetTargets(remote)
	c.SnippetDrawer.PrepareRun(sn, targets)
	c.SnippetDrawer.ParamValues["word"] = "mewossh"
	cmd := c.SnippetDrawer.RenderedCommand()
	ids := c.SnippetDrawer.SelectedTargetIDs(targets)
	c.ExecuteSnippetOnSessions(cmd, sn.AutoEnter, append(ids, "remote", "offline", "absent"))
	assertPhase1TerminalWrite(t, activePeer, "echo mewossh\r")
	assertPhase1TerminalWrite(t, localPeer, "echo mewossh\r")
	if !slices.Equal(c.CommandHistory, []string{"echo mewossh"}) || c.Toasts[0].Kind != ToastSuccess ||
		!strings.Contains(c.Toasts[0].Text, "2 个会话") {
		t.Fatalf("unexpected command history or count: %v, %+v", c.CommandHistory, c.Toasts)
	}
	for _, tt := range []struct {
		cmd  string
		auto bool
	}{{"pwd", false}, {"pwd\n", true}, {"pwd\r", true}} {
		c.ExecuteSnippetOnSessions(tt.cmd, tt.auto, []string{"remote"})
		assertPhase1TerminalWrite(t, activePeer, tt.cmd)
	}
	c.ExecuteSnippetOnSessions("date", true, []string{"offline", "absent"})
	if c.Toasts[0].Kind != ToastError || slices.Contains(c.CommandHistory, "date") {
		t.Fatalf("zero connected targets reported success: %+v, %v", c.Toasts, c.CommandHistory)
	}
	_ = inactivePeer.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	var buf [128]byte
	n, err := inactivePeer.Read(buf[:])
	if n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unselected or inactive pane received input: %q, %v", buf[:n], err)
	}
}

func TestPhase1MultiImportToSQLiteAndVault(t *testing.T) {
	c, queue := newPhase1TestController(t)
	ctx := context.Background()
	root := t.TempDir()
	exports := filepath.Join(root, "exports")
	if err := os.Mkdir(exports, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := mewossh.GenerateKeyPair("ed25519", "import-fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	protected, err := mewossh.GenerateKeyPair("ed25519", "protected-fixture", "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "valid.key"), key.PrivatePEM)
	write(filepath.Join(root, "encrypted.key"), protected.PrivatePEM)
	write(filepath.Join(exports, "gateway_connect_config.json"), []byte(`{"name":"服务网关","host":"198.51.100.12","port":2222,"username":"ops","secret_key_path":"../valid.key"}`))
	xsh := "\ufeff[CONNECTION]\r\nName=部署节点\r\nHost=deploy.example.test\r\nPort=2201\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=deployer\r\nMethod=1\r\nUserKey=../encrypted.key\r\n"
	var utf16LE []byte
	for _, ch := range utf16.Encode([]rune(xsh)) {
		utf16LE = binary.LittleEndian.AppendUint16(utf16LE, ch)
	}
	write(filepath.Join(exports, "deploy.xsh"), utf16LE)
	write(filepath.Join(exports, "backup.reg"), []byte(`Windows Registry Editor Version 5.00

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Offsite%20Backup]
"HostName"="2001:db8::31"
"Protocol"="ssh"
"PortNumber"=dword:00000016
"UserName"="backup"
"PublicKeyFile"="../missing.key"
`))
	existing, err := c.Store.SaveConnection(ctx, core.Connection{
		Name: "旧网关", Host: "198.51.100.12", Port: 2222, Username: "ops", Favorite: true, AuthType: core.AuthAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.OpenMultiImportModal()
	if c.MultiImport.Kind != core.ImportSourceAuto {
		t.Fatalf("default import source = %q", c.MultiImport.Kind)
	}
	c.ScanMultiImportPathAsync(exports, c.MultiImport.Kind)
	if !c.MultiImport.Scanning || len(c.MultiImport.Candidates) != 0 {
		t.Fatal("scan did not start as a preview worker")
	}
	awaitPhase1UI(t, queue, func() bool { return !c.MultiImport.Scanning })
	selected := c.MultiImport.SelectedSessions()
	wantSources := []core.ImportSourceKind{core.ImportSourcePuTTYReg, core.ImportSourceXshell, core.ImportSourceFinalShell}
	var sources []core.ImportSourceKind
	for _, s := range selected {
		sources = append(sources, s.Source)
	}
	if c.MultiImport.ErrorMsg != "" || c.MultiImport.FilesScanned != 3 || !slices.Equal(sources, wantSources) {
		t.Fatalf("preview did not detect all three formats: %+v", c.MultiImport)
	}
	if rows, err := c.Store.ListConnections(ctx); err != nil || len(rows) != 1 || rows[0].Name != "旧网关" {
		t.Fatalf("scan wrote to SQLite before confirmation: %v, %v", rows, err)
	}
	c.ConfirmMultiImportAsync(selected)
	if !c.MultiImport.Importing || !c.MultiImport.Open {
		t.Fatal("import did not keep the preview open pending persistence")
	}
	awaitPhase1UI(t, queue, func() bool { return !c.MultiImport.Importing })
	rows, err := c.Store.ListConnections(ctx)
	if err != nil || len(rows) != 3 || len(c.Connections) != 3 || c.MultiImport.Open || c.KeyModal.Open ||
		c.Toasts[0].Kind != ToastSuccess || !strings.Contains(c.Toasts[0].Text, "新增 2 / 更新 1 · 跳过 2 项私钥") {
		t.Fatalf("import result: %v, cached=%d, modal=%+v, notices=%+v, err=%v", rows, len(c.Connections), c.MultiImport, c.Toasts, err)
	}
	if len(c.SSHKeys) != 1 || c.SSHKeys[0].FingerprintSHA256 != key.Fingerprint {
		t.Fatalf("expected only the usable key in the Vault: %+v", c.SSHKeys)
	}
	private, err := c.Store.GetSecret(ctx, c.Vault, c.SSHKeys[0].PrivateKeySecretID, core.SecretPrivateKey)
	defer clear(private)
	if err != nil || !bytes.Equal(private, key.PrivatePEM) {
		t.Fatalf("Vault did not persist the matching private key: %v", err)
	}
	for _, want := range []core.Connection{
		{ID: existing.ID, Favorite: true, Name: "服务网关", Host: "198.51.100.12", Port: 2222, Username: "ops", AuthType: core.AuthKey, KeyID: c.SSHKeys[0].ID},
		{Name: "部署节点", Host: "deploy.example.test", Port: 2201, Username: "deployer", AuthType: core.AuthAgent},
		{Name: "Offsite Backup", Host: "2001:db8::31", Port: 22, Username: "backup", AuthType: core.AuthAgent},
	} {
		if !slices.ContainsFunc(rows, func(got core.Connection) bool {
			return (want.ID == "" || got.ID == want.ID) && got.Favorite == want.Favorite && got.Name == want.Name &&
				got.Host == want.Host && got.Port == want.Port && got.Username == want.Username &&
				got.AuthType == want.AuthType && got.KeyID == want.KeyID
		}) {
			t.Errorf("missing persisted connection %+v in %+v", want, rows)
		}
	}
}

func TestPhase1ModalsFromWorkspaceView(t *testing.T) {
	for _, size := range [][2]int{{1240, 800}, {420, 760}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			c, _ := newPhase1TestController(t)
			c.PrivacyMask = true
			term, _ := phase1PipeTerminal(t)
			c.Sessions = []*SessionTab{
				{ID: "relay", Title: "运维 shell_owner · relay.private.test", State: SessionConnected, Term: term,
					ConnCfg: core.Connection{Host: "relay.private.test", Username: "shell_owner", Port: 2201}},
				{ID: "local", Title: "本机终端", IsLocal: true},
			}
			c.ActiveTabIdx, c.StageMode = 1, 0
			tester := ui.NewTesterWith(c.View, size[0], size[1], ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			tester.Frame()
			tester.Key(ui.Ctrl, ui.KeyJ)
			tester.Frame()
			requireTaskDialogTexts(t, tester, "命令片段", c.Snippets[0].Title)
			tester.Key(ui.Ctrl, ui.KeyJ)
			tester.Frame()
			if c.SnippetDrawer.Open {
				t.Fatal("Ctrl+J did not toggle the library closed")
			}
			clickTaskDialogControl(t, tester, "片段")
			clickTaskDialogControl(t, tester, "运行")
			requireTaskDialogTexts(t, tester, "目标会话", "•••@•••:2201", "local", "已选 1 个会话")
			assertPhase1Masked(t, tester, "relay.private.test", "shell_owner")
			tester.Key(0, ui.KeyEscape)
			c.SwitchActiveTab(0)
			tester.Frame()
			clickTaskDialogControl(t, tester, "导入主机")
			c.MultiImport.ApplyBatchResult(`C:\Users\export_owner\host-config`, core.ImportBatchResult{
				FilesScanned: 3,
				Sessions: []core.ImportedSession{
					{Source: core.ImportSourceFinalShell, Name: "内网巡检", Host: "198.51.100.47", Username: "private_user"},
					{Source: core.ImportSourceXshell, Name: "build.private.test", Host: "build.private.test", Username: "build_user"},
					{Source: core.ImportSourcePuTTYReg, Name: "备份", Host: "2001:db8::52", Username: "backup_user"},
				},
			})
			tester.Frame()
			requireTaskDialogTexts(t, tester, "导入所选主机", "已选 3 台", "•••@198.••.•••.47:22", "•••@•••:22")
			assertPhase1Masked(t, tester, "export_owner", "198.51.100.47", "build.private.test", "2001:db8::52", "private_user", "build_user", "backup_user")
		})
	}
}

func assertPhase1Masked(t *testing.T, tester *ui.Tester, secrets ...string) {
	t.Helper()
	for _, label := range tester.Texts() {
		for _, secret := range secrets {
			if strings.Contains(label, secret) {
				t.Errorf("privacy leak: %q in %q", secret, label)
			}
		}
	}
}
