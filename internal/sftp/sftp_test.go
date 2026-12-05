package sftp_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	mewosftp "mewossh/internal/sftp"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

func startLoopbackSFTP(t *testing.T, rootDir string) *mewosftp.Service {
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
								srv, err := pkgsftp.NewServer(ch, pkgsftp.WithServerWorkingDirectory(rootDir))
								if err == nil {
									_ = srv.Serve()
								}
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
