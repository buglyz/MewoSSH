package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestSettingsApplyCloseAndPersist(t *testing.T) {
	assets.RegisterFonts()
	ctx := context.Background()
	dir := t.TempDir()
	c, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	edit := &EditorSession{EdState: &editor.State{}, DiffState: &editor.DiffState{}}
	c.Sessions = append(c.Sessions, &SessionTab{ID: "settings-check", Editor: edit, StopBgCh: make(chan struct{})})
	var seen ui.Theme
	tester := ui.NewTester(func(u *ui.Context) {
		c.View(u)
		seen = *u.Theme()
	}, 860, 540)
	settle := func() {
		tester.Frame()
		tester.Advance(270 * time.Millisecond)
		tester.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	tester.Key(ui.Ctrl, ui.KeyComma)
	settle()
	if !c.SettingsOpen || !tester.HasText("工作台配色") {
		t.Fatalf("settings did not open: %v", tester.Texts())
	}
	click("冰川")
	click("JetBrains Mono")
	click("125%")
	click("浅色")
	want := theme.WorkspacePalette(false, theme.SchemeGlacier)
	if seen.Background != want.Island || seen.Dark || !strings.HasPrefix(seen.Font, "JetBrains Mono") {
		t.Fatalf("visible theme did not change: %#v", seen)
	}
	opts := c.buildTerminalOptions(nil, nil, "")
	if opts.Theme.Background != want.Island || opts.Theme.Cursor != want.Accent ||
		opts.Cursor != terminal.CursorBar || !strings.HasPrefix(opts.Font.Family, "JetBrains Mono") ||
		edit.EdState.Font.Family != opts.Font.Family || edit.DiffState.Font.Family != opts.Font.Family {
		t.Fatal("editor, diff and terminal did not adopt workspace appearance")
	}
	click("终端")
	click("Solarized Light")
	solarized, err := terminal.GhosttyTheme("iTerm2 Solarized Light")
	if err != nil {
		t.Fatal(err)
	}
	light, _ := c.buildTerminalThemes()
	if light.Background != solarized.Background || light.Background == want.Island {
		t.Fatal("light terminal theme did not change")
	}
	click("常规")
	click("隐藏界面中的主机地址和用户名")
	click("关于")
	if !tester.HasText("SSH 与 SFTP 远程工作台") {
		t.Fatal("about page did not open")
	}
	click("关闭设置")
	if c.SettingsOpen {
		t.Fatal("settings close button did not dismiss")
	}
	c.Close()

	reopened, err := NewController(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Prefs != c.Prefs || !reopened.PrivacyMask {
		t.Fatalf("preference readback = %+v; want %+v", reopened.Prefs, c.Prefs)
	}
}

func TestSharedCloseDismissesTransfersAndAuth(t *testing.T) {
	c, err := NewController(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.ShowTransfers = true
	tester := ui.NewTester(c.View, 1050, 680)
	settle := func() {
		tester.Frame()
		tester.Advance(270 * time.Millisecond)
		tester.Frame()
	}
	settle()
	if err := tester.Click("关闭传输队列"); err != nil {
		t.Fatal(err)
	}
	settle()
	if c.ShowTransfers {
		t.Fatal("transfer popover did not close")
	}
	reply := make(chan authReply, 1)
	c.PendingAuth = &PendingAuthDialog{PromptLabel: "密码", ReplyCh: reply}
	settle()
	if err := tester.Click("取消身份验证"); err != nil {
		t.Fatal(err)
	}
	settle()
	select {
	case out := <-reply:
		if out.ok || c.PendingAuth != nil {
			t.Fatal("closing auth must reject the pending authentication")
		}
	default:
		t.Fatal("auth close did not release the waiter")
	}
}
