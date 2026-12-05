package sftp_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
