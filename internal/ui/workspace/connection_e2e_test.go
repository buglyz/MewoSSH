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
	"slices"
	"strconv"
	"strings"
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
}
