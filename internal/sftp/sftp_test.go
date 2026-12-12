package sftp_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mewosftp "mewossh/internal/sftp"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

func startLoopbackSFTP(t *testing.T, rootDir string) *mewosftp.Service {
	return serveLoopbackSFTP(t, func(ch gossh.Channel) {
		srv, err := pkgsftp.NewServer(ch, pkgsftp.WithServerWorkingDirectory(rootDir))
		if err == nil {
			_ = srv.Serve()
		}
	})
}
func serveLoopbackSFTP(t *testing.T, serve func(gossh.Channel)) *mewosftp.Service {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := gossh.NewSignerFromKey(hostPriv)

	srvCfg := &gossh.ServerConfig{NoClientAuth: true}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sc, chans, reqs, err := gossh.NewServerConn(c, srvCfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sc.Close()
				go gossh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(gossh.UnknownChannelType, "unsupported")
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range chReqs {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								serve(ch)
								_ = ch.Close()
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(raw)
		}
	}()

	cli, err := gossh.Dial("tcp", ln.Addr().String(), &gossh.ClientConfig{
		User:            "ops",
		HostKeyCallback: gossh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh dial: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	svc, err := mewosftp.NewService(cli)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func TestSFTPWritebackProtectsOriginalAndDetectsSameSecondChange(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "settings.ini")
	stamp := time.Now().Truncate(time.Second).Add(-time.Second)
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(dest, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dest, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	wantFile := func(want string) {
		t.Helper()
		got, err := os.ReadFile(dest)
		if err != nil || string(got) != want {
			t.Fatalf("实际文件 = %q, want %q (%v)", got, want, err)
		}
	}
	put("port=80\r\n")
	svc := startLoopbackSFTP(t, root)
	snap, err := svc.LoadRemoteTextFile("settings.ini")
	if err != nil {
		t.Fatal(err)
	}
	put("port=81\r\n")
	_, err = svc.SaveRemoteTextFile(snap, "port=82\n", false)
	var conflict *mewosftp.TextConflictError
	if !errors.As(err, &conflict) || conflict.LatestContent != "port=81\r\n" {
		t.Fatalf("同秒写入应保留原文件并返回差异，得到 %v", err)
	}
	wantFile("port=81\r\n")
	snap.Content = conflict.LatestContent
	if _, err := svc.SaveRemoteTextFile(snap, "port=82\n", false); err != nil {
		t.Fatal(err)
	}
	wantFile("port=82\r\n")

	if err := pkgsftp.SetSFTPExtensions(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pkgsftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
	})
	legacy := startLoopbackSFTP(t, root)
	snap, err = legacy.LoadRemoteTextFile("settings.ini")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.SaveRemoteTextFile(snap, "port=83\n", false); err == nil {
		t.Fatal("服务器不支持原子替换时应返回失败")
	}
	wantFile("port=82\r\n")
	source := filepath.Join(t.TempDir(), "replacement.ini")
	if err := os.WriteFile(source, []byte("port=84"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := legacy.UploadFile(context.Background(), source, "settings.ini", nil); err == nil {
		t.Fatal("旧服务器上传覆盖应保留已有目标")
	}
	wantFile("port=82\r\n")
	if err := legacy.UploadFile(context.Background(), source, "new.ini", nil); err != nil {
		t.Fatalf("缺少 POSIX 替换扩展仍应允许新建：%v", err)
	}
	if err := legacy.RenameRemote("new.ini", "settings.ini"); err == nil {
		t.Fatal("普通重命名错误地覆盖了已有文件")
	}
	wantFile("port=82\r\n")
}

func TestLocalEditorWritebackAndCopyTargets(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "settings.ini")
	if err := os.WriteFile(name, []byte("port=80\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := mewosftp.LoadLocalTextFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("port=81\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = mewosftp.SaveLocalTextFile(snap, "port=82\n")
	var conflict *mewosftp.TextConflictError
	if !errors.As(err, &conflict) || conflict.LatestContent != "port=81\r\n" {
		t.Fatalf("应返回本机文件冲突，得到 %v", err)
	}
	snap.Content = conflict.LatestContent
	if _, err := mewosftp.SaveLocalTextFile(snap, "port=82\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "port=82\r\n" {
		t.Fatalf("保存后实际文件 = %q (%v)", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings (1).ini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := mewosftp.NextAvailableLocalPath(name); err != nil || filepath.Base(got) != "settings (2).ini" {
		t.Fatalf("副本路径未避开已有副本，得到 %q (%v)", got, err)
	}
	for _, name := range []string{".", "..", "../config", "nested/config", "bad\x00file"} {
		if mewosftp.LocalEntryName(name) {
			t.Fatalf("将 %q 错误接受为单个本地文件名", name)
		}
	}
}

func TestRecursiveDirectoryTreeConflictResolutionAndShellQuote(t *testing.T) {
	if got := mewosftp.ShellQuotePOSIX("/tmp/my shot's 1.png"); got != `'/tmp/my shot'\''s 1.png'` {
		t.Fatalf("unexpected ShellQuotePOSIX: %s", got)
	}

	tmp := t.TempDir()
	remoteRoot := filepath.Join(tmp, "remote")
	localSrc := filepath.Join(tmp, "src_bundle")
	localDst := filepath.Join(tmp, "dst_bundle")
	_ = os.MkdirAll(remoteRoot, 0o755)
	_ = os.MkdirAll(filepath.Join(localSrc, "conf", "sub"), 0o755)

	_ = os.WriteFile(filepath.Join(localSrc, "README.md"), []byte("# Release v1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(localSrc, "conf", "sub", "app.yaml"), []byte("port: 8080\n"), 0o644)

	svc := startLoopbackSFTP(t, remoteRoot)
	ctx := context.Background()

	// 1. Initial recursive UploadTree
	upProg, err := svc.UploadTree(ctx, localSrc, "release", mewosftp.TransferOptions{}, nil, nil)
	if err != nil {
		t.Fatalf("UploadTree failed: %v", err)
	}
	if upProg.TotalFiles != 2 || upProg.DoneFiles != 2 {
		t.Fatalf("expected 2 uploaded files, got %+v", upProg)
	}

	// 2. Re-upload into existing remote tree with ConflictRename + applyAll
	var prompts int
	_, err = svc.UploadTree(ctx, localSrc, "release", mewosftp.TransferOptions{}, func(ctx context.Context, p mewosftp.ConflictPrompt) (mewosftp.ConflictAction, bool, error) {
		prompts++
		return mewosftp.ConflictRename, true, nil
	}, nil)
	if err != nil {
		t.Fatalf("second UploadTree with ConflictRename failed: %v", err)
	}
	if prompts != 1 {
		t.Fatalf("expected applyAll to prompt exactly once, prompted %d times", prompts)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "release", "README (1).md")); err != nil {
		t.Fatalf("expected auto-renamed remote file README (1).md: %v", err)
	}

	// 3. Recursive DownloadTree back to localDst
	dlProg, err := svc.DownloadTree(ctx, "release", localDst, mewosftp.TransferOptions{}, nil, nil)
	if err != nil {
		t.Fatalf("DownloadTree failed: %v", err)
	}
	if dlProg.DoneFiles != 4 {
		t.Fatalf("expected 4 downloaded files (2 original + 2 renamed), got %+v", dlProg)
	}
	rawYAML, err := os.ReadFile(filepath.Join(localDst, "conf", "sub", "app.yaml"))
	if err != nil || string(rawYAML) != "port: 8080\n" {
		t.Fatalf("downloaded nested file mismatch: %q (%v)", rawYAML, err)
	}
}

func TestCreateDirectoryAndFileDoNotReplaceExistingEntries(t *testing.T) {
	root := t.TempDir()
	svc := startLoopbackSFTP(t, root)
	if err := svc.MkdirRemote("部署配置"); err != nil {
		t.Fatal(err)
	}
	if err := svc.MkdirRemote("部署配置"); err == nil {
		t.Fatal("duplicate mkdir should fail")
	}
	entries, err := svc.ListRemoteDir(".")
	if err != nil || len(entries) != 2 || entries[1].Name != "部署配置" || !entries[1].IsDir {
		t.Fatalf("directory did not round-trip through SFTP: %+v (%v)", entries, err)
	}
	if err := svc.CreateEmptyRemoteFile("部署配置/config.ini"); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "部署配置", "config.ini")
	if err := os.WriteFile(dest, []byte("port=8080"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateEmptyRemoteFile("部署配置/config.ini"); err == nil {
		t.Fatal("new file with a duplicate name should fail")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "port=8080" {
		t.Fatalf("existing configuration was modified: %q (%v)", got, err)
	}
}

func TestTransferResumeVerifiesEveryPrefixAndOffset(t *testing.T) {
	root, local := t.TempDir(), t.TempDir()
	svc := startLoopbackSFTP(t, root)
	content := bytes.Repeat([]byte("0123456789ABCDEF"), 88001)
	put := func(file string, b []byte) {
		t.Helper()
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(file string) {
		t.Helper()
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("wrong result: %s size=%d %v", file, len(got), err)
		}
	}
	source := filepath.Join(local, "source")
	put(source, content)
	for _, stale := range []bool{false, true} {
		part := bytes.Clone(content[:600003])
		if stale {
			part[340000] ^= 1
		}
		restore := mewosftp.TransferOptions{Resume: true, KeepPartOnCancel: true}
		put(filepath.Join(root, "data.mewopart"), part)
		put(filepath.Join(root, "data"), []byte("original"))
		resumed, err := svc.UploadFileOpts(t.Context(), source, "data", restore, nil)
		if err != nil || resumed == stale {
			t.Fatalf("upload with stale=%v resumed=%v: %v", stale, resumed, err)
		}
		check(filepath.Join(root, "data"))
		dst := filepath.Join(local, "out")
		put(dst+".mewopart", part)
		resumed, err = svc.DownloadFile(t.Context(), "data", dst, nil)
		if err != nil || resumed == stale {
			t.Fatalf("download with stale=%v resumed=%v: %v", stale, resumed, err)
		}
		check(dst)
	}
}

type gatedFiles struct {
	pkgsftp.FileReader
	once             sync.Once
	started, release chan struct{}
}
type gatedReader struct {
	io.ReaderAt
	gate *gatedFiles
}

func (g *gatedFiles) Fileread(r *pkgsftp.Request) (io.ReaderAt, error) {
	f, err := g.FileReader.Fileread(r)
	if err != nil || r.Filepath != "/stalled" {
		return f, err
	}
	return &gatedReader{f, g}, nil
}
func (r *gatedReader) ReadAt(p []byte, off int64) (int, error) {
	r.gate.once.Do(func() { close(r.gate.started) })
	<-r.gate.release
	return r.ReaderAt.ReadAt(p, off)
}

func TestCancelBlockedDownloadPreservesBrowserAndSibling(t *testing.T) {
	h := pkgsftp.InMemHandler()
	gate := &gatedFiles{FileReader: h.FileGet, started: make(chan struct{}), release: make(chan struct{})}
	defer close(gate.release)
	h.FileGet = gate
	svc := serveLoopbackSFTP(t, func(ch gossh.Channel) {
		server := pkgsftp.NewRequestServer(ch, h)
		defer server.Close()
		_ = server.Serve()
	})
	if _, err := svc.WriteRemoteBytes("/stalled", bytes.Repeat([]byte("a"), 130000), false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteRemoteBytes("/working", []byte("visible"), false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dst := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := svc.DownloadFile(ctx, "/stalled", dst, nil); done <- err }()
	select {
	case <-gate.started:
	case err := <-done:
		t.Fatalf("returned too early: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("no read")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked on response")
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "original" {
		t.Fatal("original was replaced")
	}
	if _, err := svc.ListRemoteDir("/"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DownloadFile(t.Context(), "/working", dst+".ok", nil); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(dst + ".ok"); err != nil || string(data) != "visible" {
		t.Fatal("sibling download failed")
	}
}

func TestUploadTreeReportsBeforeScanEndsAndCanCancel(t *testing.T) {
	root, local := t.TempDir(), t.TempDir()
	svc := startLoopbackSFTP(t, root)
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(local, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, err := svc.UploadTree(ctx, local, "test", mewosftp.TransferOptions{}, nil, func(p mewosftp.TreeProgress) {
		if p.DoneFiles == 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || p.TotalFiles != 1 || p.DoneFiles != 1 || p.TransferredBytes != 1 {
		t.Fatalf("%+v err=%v", p, err)
	}
}

func TestFollowTextAppendSplitRuneAndTruncate(t *testing.T) {
	root := t.TempDir()
	svc := startLoopbackSFTP(t, root)
	name := "test.log"
	file := filepath.Join(root, name)
	runeBytes := []byte("测")
	if err := os.WriteFile(file, append([]byte("ready\n"), runeBytes[0]), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	step := 0
	err := svc.FollowText(ctx, name, func(text string, reset bool) {
		switch step {
		case 0:
			if text != "ready\n" || !reset {
				t.Fatalf("initial: %q, reset=%t", text, reset)
			}
			f, e := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
			if e != nil {
				t.Fatal(e)
			}
			_, e = f.Write(append(runeBytes[1:], []byte("试\n")...))
			closeErr := f.Close()
			if e != nil || closeErr != nil {
				t.Fatalf("append: %v / %v", e, closeErr)
			}
		case 1:
			if text != "测试\n" || reset {
				t.Fatalf("append: %q, reset=%t", text, reset)
			}
			if err := os.WriteFile(file, []byte("new\n"), 0600); err != nil {
				t.Fatal(err)
			}
		case 2:
			if text != "new\n" || !reset {
				t.Fatalf("truncate: %q, reset=%t", text, reset)
			}
			cancel()
		}
		step++
	})
	if !errors.Is(err, context.Canceled) || step != 3 {
		t.Fatalf("follow ended after %d reads: %v", step, err)
	}
	if err := os.WriteFile(file, []byte{'a', 0, 'b'}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.FollowText(t.Context(), name, func(string, bool) { t.Fatal("binary data reached viewer") }); !errors.Is(err, mewosftp.ErrBinaryFile) {
		t.Fatalf("expected binary rejection: %v", err)
	}
}
