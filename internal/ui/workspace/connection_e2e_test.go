package workspace

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"

	"github.com/egoist/mygo/ui"
	sftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

func TestWorkspaceSaveConnectAndEditLoopback(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	conf := &gossh.ServerConfig{PasswordCallback: func(_ gossh.ConnMetadata, supplied []byte) (*gossh.Permissions, error) {
		if !bytes.Equal(supplied, []byte("loopback-pass")) {
			return nil, fmt.Errorf("unexpected password")
		}
		return nil, nil
	}}
	conf.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sshAddr := ln.Addr().(*net.TCPAddr)
	servers := make(chan error, 1)
	handlers := sftp.InMemHandler()
	unblock := make(chan struct{})
	releaseSFTP := sync.OnceFunc(func() { close(unblock) })
	defer releaseSFTP()
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			servers <- err
			return
		}
		defer raw.Close()
		sshConn, channels, reqs, err := gossh.NewServerConn(raw, conf)
		if err != nil {
			servers <- err
			return
		}
		defer sshConn.Close()
		go gossh.DiscardRequests(reqs)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(gossh.UnknownChannelType, "session only")
				continue
			}
			ch, reqs, err := incoming.Accept()
			if err != nil {
				servers <- err
				return
			}
			go func() {
				defer ch.Close()
				for req := range reqs {
					switch req.Type {
					case "pty-req", "window-change", "shell":
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
						if req.Type == "shell" {
							_, _ = io.WriteString(ch, "loopback terminal\r\n")
						}
					case "subsystem":
						<-unblock
						_ = req.Reply(true, nil)
						server := sftp.NewRequestServer(ch, handlers)
						_ = server.Serve()
						_ = server.Close()
						return
					default:
						if req.WantReply {
							_ = req.Reply(false, nil)
						}
					}
				}
			}()
		}
	}()

	ctx := context.Background()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Prefs.LocalDefaultDir = t.TempDir()
	dispatch := make(chan func(), 40)
	c.postUITest = func(fn func()) { dispatch <- fn }
	pub := signer.PublicKey()
	if err := c.Store.UpsertKnownHost(ctx, core.KnownHostRecord{HostPort: sshAddr.String(), KeyType: pub.Type(),
		FingerprintSHA256: gossh.FingerprintSHA256(pub), PublicKeyBase64: base64.StdEncoding.EncodeToString(pub.Marshal())}); err != nil {
		t.Fatal(err)
	}
	c.OpenNewHostModal()
	c.HostForm.Name, c.HostForm.Host, c.HostForm.Port = "Loopback fixture", "127.0.0.1", strconv.Itoa(sshAddr.Port)
	c.HostForm.User, c.HostForm.PasswordInput = "tester", "loopback-pass"
	c.HostForm.InitialDir = "/"
	tt := ui.NewTester(c.View, 1180, 760)
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("保存并连接"); err != nil {
		t.Fatal(err)
	}
	wait := func(done func() bool) {
		t.Helper()
		timer := time.NewTimer(8 * time.Second)
		defer timer.Stop()
		for !done() {
			select {
			case action := <-dispatch:
				action()
				tt.Frame()
			case serverErr := <-servers:
				t.Fatal(serverErr)
			case <-timer.C:
				t.Fatalf("workspace workflow timed out: %v", tt.Texts())
			}
		}
	}
	wait(func() bool {
		tab := c.ActiveSession()
		return tab != nil && tab.State != SessionConnecting
	})
	tab := c.ActiveSession()
	if tab.State != SessionConnected || tab.PrimaryTerminal() == nil || tab.SFTPSvc != nil || !tab.remoteFilePane.loading {
		t.Fatal("terminal should be available while SFTP is waiting")
	}
	releaseSFTP()
	wait(func() bool { return !tab.remoteFilePane.loading })
	if tab.State != SessionConnected || tab.PrimaryTerminal() == nil || tab.SFTPSvc == nil {
		t.Fatalf("expected the full SSH and SFTP session: %s", tab.ErrorMsg)
	}
	const remoteFile = "/notes.txt"
	if err := tab.SFTPSvc.CreateEmptyRemoteFile(remoteFile); err != nil {
		t.Fatal(err)
	}
	c.NavigateRemoteDir(tab, "/")
	wait(func() bool {
		return slices.ContainsFunc(tab.RemoteFiles, func(f mewosftp.FileEntry) bool { return f.FullPath == remoteFile })
	})
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	for i := 0; i < 2; i++ {
		if err := tt.Click("notes.txt"); err != nil {
			t.Fatalf("%v; stage=%d host=%d entries=%v visible=%v", err, c.StageMode, c.ActiveTabIdx, tab.RemoteFiles, tt.Texts())
		}
		tt.Frame()
	}
	wait(func() bool { return tab.Editor != nil })
	tab.Editor.EdState.Insert("written through SSH")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyS)
	tt.Frame()
	wait(func() bool { return !tab.Editor.Saving && !tab.Editor.EditBuf.Modified() })
	file, err := tab.SFTPSvc.LoadRemoteTextFile(remoteFile)
	if err != nil || !strings.Contains(file.Content, "written through SSH") {
		t.Fatalf("server readback failed: %q, %v", file.Content, err)
	}

	// Search a nested file over SFTP and open the second matching line.
	if err := tab.SFTPSvc.MkdirRemote("/etc"); err != nil {
		t.Fatal(err)
	}
	const config = "/etc/demo.conf"
	if _, err := tab.SFTPSvc.WriteRemoteBytes(config, []byte("标题\nPort=1\n\nport=2\n"), false); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if c.remoteSearch == nil || !c.remoteSearch.open {
		t.Fatal("remote search shortcut")
	}
	clickSearch := func(target string) {
		t.Helper()
		if err := tt.Click(target); err != nil {
			t.Fatalf("click %s: %v (%v)", target, err, tt.Texts())
		}
		tt.Frame()
	}
	clickSearch("文件名")
	tt.Type("*.conf")
	clickSearch("内容")
	tt.Type("port")
	if st := c.remoteSearch; !st.open || st.options.NamePattern != "*.conf" || st.options.ContentQuery != "port" {
		t.Fatalf("search input: open=%v options=%+v %v", st.open, st.options, tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	st := c.remoteSearch
	if st.job == nil {
		t.Fatalf("search was not submitted: %v", tt.Texts())
	}
	wait(func() bool { return st.job == nil })
	tt.Frame()
	if len(st.result.Matches) != 2 || st.result.Matches[0].Line != 2 || st.result.Matches[1].Line != 4 {
		t.Fatalf("unexpected matches: %+v %v", st.result, tt.Texts())
	}
	clickSearch(config + ":4")
	wait(func() bool { return tab.Editor.FilePath == config })
	if pos := tab.Editor.EdState.CursorPos(); pos.Line != 3 {
		t.Fatalf("search cursor = %v", pos)
	}
	tab.Editor.EdState.Insert("#")
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyS)
	tt.Frame()
	wait(func() bool { return !tab.Editor.Saving && !tab.Editor.EditBuf.Modified() })
	saved, err := tab.SFTPSvc.LoadRemoteTextFile(config)
	if err != nil || saved.Content != "标题\nPort=1\n\n#port=2\n" {
		t.Fatalf("search edit readback: %q, %v", saved.Content, err)
	}

	// A cancelled job can have a result queued for the UI. Restart from
	// the same dialog, then follow a directory hit through the normal browser.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	st = c.remoteSearch
	clickSearch("文件名")
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("etc")
	clickSearch("内容")
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if st.job == nil {
		t.Fatal("expected an active name search")
	}
	clickSearch("停止")
	if st.job != nil || !st.stopped {
		t.Fatal("search job was not stopped")
	}
	clickSearch("搜索")
	wait(func() bool { return st.job == nil })
	tt.Frame()
	if len(st.result.Matches) != 1 || !st.result.Matches[0].IsDir {
		t.Fatalf("name search: %v, %v", st.result, tt.Texts())
	}
	clickSearch("/etc")
	wait(func() bool { return !tab.remoteFilePane.loading })
	if tab.RemoteCWD != "/etc" || c.StageMode != 1 || !slices.ContainsFunc(tab.RemoteFiles, func(f mewosftp.FileEntry) bool { return f.FullPath == config }) {
		t.Fatal("folder result did not navigate")
	}

	const logPath = "/etc/live.log"
	writeLog := func(s string) {
		t.Helper()
		if _, err := tab.SFTPSvc.WriteRemoteBytes(logPath, []byte(s), true); err != nil {
			t.Fatal(err)
		}
	}
	writeLog("first\n")
	c.NavigateRemoteDir(tab, "/etc")
	wait(func() bool {
		return slices.ContainsFunc(tab.RemoteFiles, func(f mewosftp.FileEntry) bool { return f.FullPath == logPath })
	})
	tt.Frame()
	row, ok := tt.Find("live.log")
	if !ok || row.W <= 0 {
		t.Fatalf("missing log file: %v", tt.Texts())
	}
	tt.RightClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	follow, ok := tt.AccessByRole(ui.RoleMenuItem, "实时日志")
	if !ok || follow.Bounds.W <= 0 {
		t.Fatalf("missing follow action: %v", tt.Texts())
	}
	clickDualRect(tt, follow.Bounds)
	if c.tail == nil || c.tail.path != logPath {
		t.Fatal("context menu did not start the requested log")
	}
	wait(func() bool { return c.tail.loaded || c.tail.err != "" })
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("first") {
		t.Fatalf("log did not load: %v", tt.Texts())
	}
	clickSearch("高亮关键词")
	tt.Type("SECOND")
	clickSearch("暂停滚动")
	writeLog("first\nsecond\n")
	wait(func() bool { return len(c.tail.rows) == 3 })
	if !c.tail.paused || len(c.tail.visible) != 1 {
		t.Fatal("paused log moved")
	}
	clickSearch("回到最新")
	if len(c.tail.visible) != 2 || c.tail.pattern == nil || !c.tail.pattern.MatchString("second") {
		t.Fatalf("tail filter: %+v", c.tail)
	}
	if err := tab.SFTPSvc.RenameRemote(logPath, logPath+".1"); err != nil {
		t.Fatal(err)
	}
	writeLog("rotated and longer than before\n")
	wait(func() bool { return len(c.tail.visible) == 1 && strings.HasPrefix(c.tail.visible[0], "rotated") })
	clickSearch("关闭日志")
	if c.tail != nil {
		t.Fatal("log reader still active")
	}
	clickSearch("远端路径收藏")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	clickSearch("收藏当前目录")
	clickSearch("历史")
	clickSearch("/")
	wait(func() bool { return !tab.remoteFilePane.loading })
	if tab.RemoteCWD != "/" || !slices.Contains(c.places(tab).Favorites, "/etc") {
		t.Fatal("places workflow failed")
	}

	// A transfer canceled while awaiting conflict input should not keep a
	// modal or a runtime handle alive. Retry via the original session.
	dest := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(dest, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := mewosftp.FileEntry{Name: "notes.txt", FullPath: remoteFile}
	c.DownloadRemoteFileFromTab(tab, entry, dest)
	wait(func() bool { return c.PendingConflict != nil })
	get := func() (core.TransferItem, bool) {
		c.TransfersMu.Lock()
		defer c.TransfersMu.Unlock()
		item := c.Transfers[0]
		return item, c.transferCtrl[item.ID] != nil
	}
	item, _ := get()
	c.PauseTransfer(item.ID)
	wait(func() bool {
		current, active := get()
		return current.Status == core.TransferPaused && !active && c.PendingConflict == nil
	})
	if got, err := os.ReadFile(dest); err != nil || string(got) != "original" {
		t.Fatal("pause replaced destination")
	}
	c.SetSFTPConflictPolicy("overwrite")
	c.ResumeOrRetryTransfer(item.ID)
	wait(func() bool { current, active := get(); return !active && current.Status == core.TransferDone })
	if got, err := os.ReadFile(dest); err != nil || string(got) != file.Content {
		t.Fatalf("retry result %q: %v", got, err)
	}
	c.StartUploadFileToTab(tab, dest, "/", false, nil)
	wait(func() bool {
		current, active := get()
		return current.ID != item.ID && !active && current.Status == core.TransferDone
	})
	if _, err := tab.SFTPSvc.ListRemoteDir("/"); err != nil {
		t.Fatal(err)
	}
}
