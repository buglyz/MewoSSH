package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"mewossh/internal/core"

	"github.com/egoist/mygo/ui"
	sftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

type independentSSHFixture struct {
	controller    *Controller
	conn          core.Connection
	holdShell     atomic.Bool
	muteKeepAlive atomic.Bool
	keepAlives    atomic.Int32
	awaitingShell chan struct{}
	actions       chan func()
}

func newIndependentSSHFixture(t *testing.T) *independentSSHFixture {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	server := &gossh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	fixture := &independentSSHFixture{awaitingShell: make(chan struct{}, 1), actions: make(chan func(), 128)}
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go serveIndependentTestConnection(raw, server, fixture)
		}
	}()

	ctx := context.Background()
	localDir := t.TempDir()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.Prefs.LocalDefaultDir = localDir
	c.postUITest = func(fn func()) { fixture.actions <- fn }
	keyPub := signer.PublicKey()
	if err := c.Store.UpsertKnownHost(ctx, core.KnownHostRecord{
		HostPort: ln.Addr().String(), KeyType: keyPub.Type(), FingerprintSHA256: gossh.FingerprintSHA256(keyPub),
		PublicKeyBase64: base64.StdEncoding.EncodeToString(keyPub.Marshal()),
	}); err != nil {
		t.Fatal(err)
	}
	cn, err := c.Store.SaveConnection(ctx, core.Connection{
		Name: "回环测试", Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Username: "fixture",
		AuthType: core.AuthPassword, InitialDir: "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.controller, fixture.conn = c, cn
	return fixture
}

func (f *independentSSHFixture) await(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for !done() {
		select {
		case fn := <-f.actions:
			fn()
		case <-deadline.C:
			t.Fatal("session transition did not complete")
		}
	}
}

func TestIndependentSSHWindowsKeepSeparateLoopbackConnections(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c, cn := f.controller, f.conn
	c.ConnectSSH(cn)
	regular := c.ActiveSession()
	c.ConnectSSHInNewWindow(cn)
	c.ConnectSSHInNewWindow(cn)
	if len(c.Sessions) != 3 || c.ActiveSession() != regular || regular.closeWithWindow {
		t.Fatal("new connection windows should leave the workbench's selected session alone")
	}
	left, right := c.Sessions[1], c.Sessions[2]
	for _, tab := range []*SessionTab{regular, left, right} {
		f.await(t, func() bool { return tab.State != SessionConnecting && !tab.remoteFilePane.loading })
		if tab.State != SessionConnected || tab.PrimaryTerminal() == nil || tab.SFTPSvc == nil {
			t.Fatalf("connection did not set up its own terminal and SFTP: %s", tab.ErrorMsg)
		}
	}
	clients := map[string]bool{}
	for _, tab := range []*SessionTab{regular, left, right} {
		addr := tab.DialRes.Client.LocalAddr().String()
		if clients[addr] {
			t.Fatalf("connection reused an established SSH transport: %s", addr)
		}
		clients[addr] = true
	}
	if !left.closeWithWindow || !right.closeWithWindow || left.ID == right.ID || left.Term == right.Term {
		t.Fatal("separate windows must own different terminal sessions")
	}
	c.ConnectSSH(cn)
	if len(c.Sessions) != 3 || c.ActiveSession() != regular {
		t.Fatal("ordinary connect should keep reusing the saved host's session")
	}

	c.RequestCloseTab(c.sessionTabIndex(left))
	if len(c.Sessions) != 2 || c.sessionTabIndex(left) != 0 {
		t.Fatal("closing one connection window should only remove its own session")
	}
	select {
	case <-left.Term.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("closed terminal remained alive")
	}

	// Cancel one connection after the handshake, while its PTY setup is
	// waiting. The two previously connected siblings must remain usable.
	f.holdShell.Store(true)
	c.ConnectSSHInNewWindow(cn)
	pending := c.Sessions[2]
	select {
	case <-f.awaitingShell:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture never reached the new connection's PTY setup")
	}
	pending.CancelDial()
	f.await(t, func() bool { return pending.State != SessionConnecting })
	if pending.State != SessionDisconnected || pending.ErrorMsg != "已取消连接" || pending.DialRes != nil {
		t.Fatalf("canceled PTY was not discarded: %+v", pending)
	}
	f.holdShell.Store(false)
	c.ReconnectSessionInPlace(pending)
	f.await(t, func() bool { return pending.State != SessionConnecting })
	if pending.State != SessionConnected || c.Sessions[2] != pending || !pending.closeWithWindow {
		t.Fatalf("retry did not reconnect in its original window: %s", pending.ErrorMsg)
	}
	for _, alive := range []*SessionTab{regular, right} {
		if alive.State != SessionConnected {
			t.Fatal("a connected sibling was changed by close or cancel")
		}
		if _, err := alive.SFTPSvc.ListRemoteDir("/"); err != nil {
			t.Fatalf("sibling SSH transport stopped working: %v", err)
		}
	}
}

func TestSameHostMultipleConnectionsInMainWindow(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c, cn := f.controller, f.conn
	c.StageMode = 0
	c.ConnectSSH(cn)
	first := c.ActiveSession()
	if first == nil || c.displaySessionTabLabel(first) != cn.Name {
		t.Fatal("a single connection must retain its original label")
	}
	c.ConnectSSHNewTab(cn)
	second := c.ActiveSession()
	if len(c.Sessions) != 2 || first == second || first.ID == second.ID {
		t.Fatal("new tab did not select an independent session")
	}
	for _, tab := range []*SessionTab{first, second} {
		f.await(t, func() bool { return tab.State != SessionConnecting && !tab.remoteFilePane.loading })
		if tab.State != SessionConnected || tab.DialRes == nil || tab.PTY == nil || tab.SFTPSvc == nil || tab.Term == nil ||
			tab.closeWithWindow || tab.DetachedWin != nil {
			t.Fatalf("expected a live main-window SSH/PTY/SFTP session: %s", tab.ErrorMsg)
		}
	}
	if first.DialRes.Client.LocalAddr().String() == second.DialRes.Client.LocalAddr().String() ||
		first.PTY == second.PTY || first.Term == second.Term || first.SFTPSvc == second.SFTPSvc {
		t.Fatal("same-host tabs shared a transport or a terminal/file channel")
	}
	if l, r := c.displaySessionTabLabel(first), c.displaySessionTabLabel(second); l != "回环测试 #1" || r != "回环测试 #2" {
		t.Fatalf("duplicate labels = %q and %q", l, r)
	}

	tt := newDualWorkspaceTester(c, 1280, 800)
	top := func(r ui.Rect) bool { return r.Y < WorkspaceTitleBarHeight }
	side := func(r ui.Rect) bool { return r.Y >= WorkspaceTitleBarHeight && r.X < workspaceTrayWidth }
	firstTop := dualControlAt(t, tt, "回环测试 #1", top)
	dualControlAt(t, tt, "回环测试 #2", top)
	dualControlAt(t, tt, "回环测试 #1", side)
	secondSide := dualControlAt(t, tt, "回环测试 #2", side)
	clickDualRect(tt, firstTop)
	if c.ActiveSession() != first {
		t.Fatal("top tab did not select the first connection")
	}
	clickDualRect(tt, secondSide)
	if c.ActiveSession() != second {
		t.Fatal("sidebar did not select the second connection")
	}

	c.RequestCloseTab(c.sessionTabIndex(first))
	if len(c.Sessions) != 1 || c.ActiveSession() != second || c.displaySessionTabLabel(second) != cn.Name {
		t.Fatal("closing a sibling changed the remaining connection or left a duplicate suffix")
	}
	select {
	case <-first.Term.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("the closed connection's terminal remained alive")
	}
	if _, err := second.SFTPSvc.ListRemoteDir("/"); err != nil {
		t.Fatalf("the remaining connection lost its SFTP channel: %v", err)
	}

	c.Connections = []core.Connection{cn}
	c.SwitchActiveTab(0)
	tt.Frame()
	clickTaskDialogControl(t, tt, "新建同主机连接 回环测试")
	tab := c.ActiveSession()
	if len(c.Sessions) != 2 || tab == nil || tab == second || tab.DetachedWin != nil || tab.closeWithWindow {
		t.Fatal("the host directory action did not start a new connection in the main window")
	}
	f.await(t, func() bool { return tab.State != SessionConnecting })
	if tab.State != SessionConnected {
		t.Fatal(tab.ErrorMsg)
	}
}

func TestHostDirectoryClickAndKeyboardConnectLoopback(t *testing.T) {
	for _, layout := range []struct {
		name  string
		width int
	}{
		{"table", 1280},
		{"compact", 420},
	} {
		t.Run(layout.name, func(t *testing.T) {
			f := newIndependentSSHFixture(t)
			c := f.controller
			c.ReloadAllFromDB(t.Context())
			tt := newDualWorkspaceTester(c, layout.width, 760)
			label := "连接主机 " + f.conn.Name
			if row, ok := tt.Access(label); !ok || row.Selected || c.SelectedConn != -1 {
				t.Fatal("the directory should open with no selection")
			}
			tt.Key(0, ui.KeyEnter)
			clickTaskDialogControl(t, tt, label)
			if c.SelectedConn != 0 || len(c.Sessions) != 0 {
				t.Fatal("a single click should only select the saved host")
			}
			tt.Advance(time.Second)
			clickTaskDialogControl(t, tt, label)
			clickTaskDialogControl(t, tt, label)
			if len(c.Sessions) != 1 || c.ActiveSession() == nil || c.ActiveSession().ConnCfg.ID != f.conn.ID {
				t.Fatal("a double click did not open the saved host")
			}
			tab := c.ActiveSession()
			f.await(t, func() bool { return tab.State != SessionConnecting })
			if tab.State != SessionConnected || tab.PrimaryTerminal() == nil {
				t.Fatalf("the row did not open a live loopback terminal: %s", tab.ErrorMsg)
			}

			c.SwitchActiveTab(0)
			c.SearchQuery = "没有匹配的主机"
			tt.Frame()
			if c.SelectedConn != -1 {
				t.Fatal("filtering out the selected host should clear it")
			}
			c.SearchQuery = ""
			tt.Frame()
			tt.Key(0, ui.KeyDown)
			tt.Frame()
			if c.SelectedConn != 0 || !tt.Focused(label) {
				t.Fatal("Down should select and focus the first visible host")
			}
			tt.Key(0, ui.KeyEnter)
			if c.ActiveSession() != tab || len(c.Sessions) != 1 {
				t.Fatal("Enter should reopen the selected host's existing session")
			}
			c.SelectedConn = len(c.Connections)
			c.ReloadAllFromDB(t.Context())
			if c.SelectedConn != -1 {
				t.Fatal("reloading an out-of-range selection should leave the directory unselected")
			}
		})
	}
}

func TestHostDirectoryRowPressFillsEntireRowWidth(t *testing.T) {
	f := newIndependentSSHFixture(t)
	c := f.controller
	c.ReloadAllFromDB(t.Context())
	tt := newDualWorkspaceTester(c, 1280, 760)
	rowLabel := "连接主机 " + f.conn.Name
	newTabLabel := "新建同主机连接 " + f.conn.Name
	rowNode, ok := tt.Access(rowLabel)
	if !ok {
		t.Fatalf("missing host row %q", rowLabel)
	}
	newTabNode, ok := tt.Access(newTabLabel)
	if !ok {
		t.Fatalf("missing new-tab button %q", newTabLabel)
	}
	rowRect, newTabRect := rowNode.Bounds, newTabNode.Bounds
	midY := int(rowRect.Y + rowRect.H/2)
	// Hold mouse down on the host row and advance past the list transition so the
	// rendered row background settles completely.
	tt.Press(rowRect.X+120, rowRect.Y+rowRect.H/2)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	img := tt.Image()
	leftMargin := img.RGBAAt(int(rowRect.X)-6, midY)
	gapBeforePlus := img.RGBAAt(int(rowRect.X+rowRect.W)+4, midY)
	rightMargin := img.RGBAAt(int(newTabRect.X+newTabRect.W)+5, midY)
	innerBlank := img.RGBAAt(int(rowRect.X+rowRect.W)-4, midY)
	if leftMargin != gapBeforePlus || leftMargin != rightMargin || leftMargin != innerBlank {
		t.Fatalf("host row press highlight did not fill full row uniformly: left=%v inner=%v gap=%v right=%v",
			leftMargin, innerBlank, gapBeforePlus, rightMargin)
	}
	headerBg := img.RGBAAt(int(rowRect.X)-6, int(rowRect.Y)-10)
	if leftMargin == headerBg {
		t.Fatalf("pressed host row did not visibly tint above header/base: pressed=%v header=%v", leftMargin, headerBg)
	}
}

func serveIndependentTestConnection(raw net.Conn, cfg *gossh.ServerConfig, fixture *independentSSHFixture) {
	holdShell := fixture.holdShell.Load()
	defer raw.Close()
	conn, channels, globals, err := gossh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go func() {
		for request := range globals {
			if request.Type == "keepalive@openssh.com" {
				fixture.keepAlives.Add(1)
				if fixture.muteKeepAlive.Load() {
					continue
				}
			}
			_ = request.Reply(false, nil)
		}
	}()
	for incoming := range channels {
		if incoming.ChannelType() != "session" {
			_ = incoming.Reject(gossh.UnknownChannelType, "session only")
			continue
		}
		ch, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		go func() {
			defer ch.Close()
			for req := range requests {
				switch req.Type {
				case "pty-req", "window-change":
					_ = req.Reply(true, nil)
				case "shell":
					if holdShell {
						fixture.awaitingShell <- struct{}{}
						_ = conn.Wait()
						return
					}
					_ = req.Reply(true, nil)
					_, _ = io.WriteString(ch, "controlled loopback terminal\r\n")
				case "subsystem":
					_ = req.Reply(true, nil)
					srv := sftp.NewRequestServer(ch, sftp.InMemHandler())
					_ = srv.Serve()
					_ = srv.Close()
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}
