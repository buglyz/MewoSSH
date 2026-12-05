package ssh_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/storage"
	"mewossh/internal/tunnel"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"
)

type synthSSHServer struct {
	ln       net.Listener
	hostKey  gossh.Signer
	rootDir  string
	totpSeed string
	wantPub  gossh.PublicKey
}

func startSynthServer(t *testing.T, wantPub gossh.PublicKey, totpSeed, sftpRoot string) *synthSSHServer {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := gossh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	srv := &synthSSHServer{
		ln:       ln,
		hostKey:  hostSigner,
		rootDir:  sftpRoot,
		totpSeed: totpSeed,
		wantPub:  wantPub,
	}

	cfg := &gossh.ServerConfig{
		PublicKeyCallback: func(conn gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			if wantPub != nil && bytes.Equal(key.Marshal(), wantPub.Marshal()) {
				if totpSeed != "" {
					// Require partial auth or fallback to keyboard-interactive in separate step:
					// for single-method simplicity, if totpSeed is set we test KeyboardInteractive directly.
					return nil, errors.New("proceed to keyboard-interactive")
				}
				return &gossh.Permissions{}, nil
			}
			return nil, errors.New("unauthorized public key")
		},
		KeyboardInteractiveCallback: func(conn gossh.ConnMetadata, client gossh.KeyboardInteractiveChallenge) (*gossh.Permissions, error) {
			if totpSeed == "" {
				return nil, errors.New("keyboard-interactive disabled")
			}
			ans, err := client("bastion", "2FA Verification", []string{"Verification code: "}, []bool{false})
			if err != nil || len(ans) != 1 {
				return nil, errors.New("challenge failed")
			}
			expected, err := mewossh.GenerateTOTP(totpSeed, time.Now())
			if err != nil || ans[0] != expected {
				return nil, fmt.Errorf("invalid totp %q != %q", ans[0], expected)
			}
			return &gossh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(hostSigner)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(c, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func (s *synthSSHServer) addrPort() (string, int) {
	h, pStr, _ := net.SplitHostPort(s.ln.Addr().String())
	p, _ := strconv.Atoi(pStr)
	return h, p
}

func (s *synthSSHServer) handleConn(raw net.Conn, cfg *gossh.ServerConfig) {
	sc, chans, reqs, err := gossh.NewServerConn(raw, cfg)
	if err != nil {
		_ = raw.Close()
		return
	}
	defer sc.Close()
	go serveTestReverseForwards(sc, reqs)

	for newCh := range chans {
		switch newCh.ChannelType() {
		case "direct-tcpip":
			var d struct {
				DestHost string
				DestPort uint32
				OrigHost string
				OrigPort uint32
			}
			if err := gossh.Unmarshal(newCh.ExtraData(), &d); err != nil {
				_ = newCh.Reject(gossh.Prohibited, "bad payload")
				continue
			}
			up, err := net.DialTimeout("tcp", net.JoinHostPort(d.DestHost, fmt.Sprintf("%d", d.DestPort)), 5*time.Second)
			if err != nil {
				_ = newCh.Reject(gossh.ConnectionFailed, err.Error())
				continue
			}
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				_ = up.Close()
				continue
			}
			go gossh.DiscardRequests(chReqs)
			go func() {
				defer ch.Close()
				defer up.Close()
				go func() {
					_, _ = io.Copy(ch, up)
					_ = ch.CloseWrite()
				}()
				_, _ = io.Copy(up, ch)
			}()

		case "session":
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				continue
			}
			go func(c gossh.Channel, in <-chan *gossh.Request) {
				for req := range in {
					switch req.Type {
					case "subsystem":
						if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" && s.rootDir != "" {
							_ = req.Reply(true, nil)
							srv, err := pkgsftp.NewServer(c, pkgsftp.WithServerWorkingDirectory(s.rootDir))
							if err == nil {
								_ = srv.Serve()
							}
							_ = c.Close()
							return
						}
						_ = req.Reply(false, nil)
					case "exec":
						_ = req.Reply(true, nil)
						_, _ = c.Write([]byte("Linux 6.8.0\n---MEWO_SEC---\n12400.5 0\n---MEWO_SEC---\n0.42 0.38 0.31 1/200 999\n---MEWO_SEC---\ncpu  1200 0 400 8400 0 0 0 0\n---MEWO_SEC---\nMemTotal: 8000000 kB\nMemAvailable: 5000000 kB\n---MEWO_SEC---\neth0: 1048576 10 0 0 0 0 0 0 524288 8 0 0 0 0 0 0\n---MEWO_SEC---\n/dev/sda1 100000 55000 45000 55% /\n---MEWO_SEC---\nPID USER %CPU %MEM COMMAND\n1420 root 12.5 3.2 nginx\n"))
						_, _ = c.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
						_ = c.Close()
						return
					default:
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
					}
				}
			}(ch, chReqs)
		default:
			_ = newCh.Reject(gossh.UnknownChannelType, "unsupported")
		}
	}
}

// A minimal loopback SSH server implementation of tcpip-forward for exercising -R.
func serveTestReverseForwards(sc *gossh.ServerConn, reqs <-chan *gossh.Request) {
	type bind struct {
		Host string
		Port uint32
	}
	listeners := make(map[bind]net.Listener)
	defer func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}()
	for req := range reqs {
		var b bind
		if gossh.Unmarshal(req.Payload, &b) != nil || b.Host != "127.0.0.1" {
			_ = req.Reply(false, nil)
			continue
		}
		switch req.Type {
		case "tcpip-forward":
			ln, err := net.Listen("tcp", net.JoinHostPort(b.Host, strconv.Itoa(int(b.Port))))
			if err != nil {
				_ = req.Reply(false, nil)
				continue
			}
			var response []byte
			if b.Port == 0 {
				b.Port = uint32(ln.Addr().(*net.TCPAddr).Port)
				response = binary.BigEndian.AppendUint32(nil, b.Port)
			}
			listeners[b] = ln
			_ = req.Reply(true, response)
			go func() {
				for {
					in, err := ln.Accept()
					if err != nil {
						return
					}
					go func() {
						defer in.Close()
						src := in.RemoteAddr().(*net.TCPAddr)
						payload := gossh.Marshal(struct {
							DestAddr   string
							DestPort   uint32
							SourceAddr string
							SourcePort uint32
						}{b.Host, b.Port, src.IP.String(), uint32(src.Port)})
						ch, inReqs, err := sc.OpenChannel("forwarded-tcpip", payload)
						if err != nil {
							return
						}
						defer ch.Close()
						go gossh.DiscardRequests(inReqs)
						go func() {
							_, _ = io.Copy(ch, in)
							_ = ch.CloseWrite()
						}()
						_, _ = io.Copy(in, ch)
					}()
				}
			}()
		case "cancel-tcpip-forward":
			if ln := listeners[b]; ln != nil {
				_ = ln.Close()
				delete(listeners, b)
				_ = req.Reply(true, nil)
			} else {
				_ = req.Reply(false, nil)
			}
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func TestEndToEndMultiHopSFTPTunnelAndHostKeyBlocker(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := storage.Open(ctx, filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	// Generate Ed25519 client keypair
	gen, err := mewossh.GenerateKeyPair("ed25519", "ops@test", "")
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	signer, _, _, _, err := mewossh.ParsePrivateKeyAny(gen.PrivatePEM, nil)
	if err != nil {
		t.Fatalf("ParsePrivateKeyAny: %v", err)
	}

	totpSeed := "JBSWY3DPEHPK3PXP"
	sftpRoot := filepath.Join(tmp, "remote_fs")
	if err := os.MkdirAll(sftpRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	bastionSrv := startSynthServer(t, signer.PublicKey(), totpSeed, "")
	targetSrv := startSynthServer(t, signer.PublicKey(), "", sftpRoot)

	bHost, bPort := bastionSrv.addrPort()
	tHost, tPort := targetSrv.addrPort()

	// 1. TOFU auto-persist on first unseen hosts, reject on mismatch!
	var mismatchTriggered bool
	verifier := mewossh.NewHostKeyVerifier(st, func(ctx context.Context, p mewossh.HostKeyPrompt) (mewossh.HostKeyDecision, error) {
		if p.Mismatch {
			mismatchTriggered = true
			return mewossh.HostKeyReject, nil
		}
		return mewossh.HostKeyTrustPersist, nil
	})

	chain := []mewossh.ResolvedHop{
		{
			Conn:       core.Connection{Name: "hk-bastion", Host: bHost, Port: bPort, Username: "secadmin", AuthType: core.AuthKey},
			PrivateKey: gen.PrivatePEM,
			TOTPSeed:   totpSeed,
		},
		{
			Conn:       core.Connection{Name: "prod-api-01", Host: tHost, Port: tPort, Username: "ops", AuthType: core.AuthKey},
			PrivateKey: gen.PrivatePEM,
		},
	}

	res, err := mewossh.DialChain(ctx, chain, verifier, nil)
	if err != nil {
		t.Fatalf("2-hop DialChain with TOTP failed: %v", err)
	}
	defer res.CloseAll()

	// 2. SFTP Upload, Breakpoint .mewopart Resume Download & Remote Conflict Detection
	sftpSvc, err := mewosftp.NewService(res.Client)
	if err != nil {
		t.Fatalf("sftp.NewService: %v", err)
	}
	defer sftpSvc.Close()

	localSrc := filepath.Join(tmp, "nginx.conf")
	initialText := "worker_processes auto;\nkeepalive_timeout 65;\n"
	if err := os.WriteFile(localSrc, []byte(initialText), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteConf := "nginx.conf"
	if err := sftpSvc.UploadFile(ctx, localSrc, remoteConf, nil); err != nil {
		t.Fatalf("UploadFile failed: %v", err)
	}

	// Simulate interrupted .mewopart partial download & verify resume
	dlDest := filepath.Join(tmp, "downloaded.conf")
	if err := os.WriteFile(dlDest+".mewopart", []byte(initialText[:12]), 0o644); err != nil {
		t.Fatal(err)
	}
	resumed, err := sftpSvc.DownloadFile(ctx, remoteConf, dlDest, nil)
	if err != nil || !resumed {
		t.Fatalf("expected resumed download, got resumed=%v err=%v", resumed, err)
	}
	dlBytes, _ := os.ReadFile(dlDest)
	if string(dlBytes) != initialText {
		t.Fatalf("resumed content mismatch: %q != %q", string(dlBytes), initialText)
	}

	// Remote Editor mtime conflict detection
	snap, err := sftpSvc.LoadRemoteTextFile(remoteConf)
	if err != nil {
		t.Fatalf("LoadRemoteTextFile: %v", err)
	}
	// Simulate external concurrent edit changing mtime & content
	extTime := snap.ModTime.Add(5 * time.Second)
	_ = os.WriteFile(filepath.Join(sftpRoot, "nginx.conf"), []byte("worker_processes 8;\n"), 0o644)
	_ = os.Chtimes(filepath.Join(sftpRoot, "nginx.conf"), extTime, extTime)

	_, err = sftpSvc.SaveRemoteTextFile(snap, "worker_processes 16;\n", false)
	var conflictErr *mewosftp.RemoteConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("expected RemoteConflictError on concurrent edit, got %v", err)
	}
	if _, err := sftpSvc.SaveRemoteTextFile(snap, "worker_processes 16;\n", true); err != nil {
		t.Fatalf("force SaveRemoteTextFile failed: %v", err)
	}

	// 3. Built-in -D Dynamic SOCKS5 Tunnel over the 2-hop SSH connection
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("PONG-OVER-SOCKS5"))
	}()

	tunMgr := tunnel.NewManager()
	defer tunMgr.StopAll()

	// Pick free local port for SOCKS5
	probeLn, _ := net.Listen("tcp", "127.0.0.1:0")
	_, socksPortStr, _ := net.SplitHostPort(probeLn.Addr().String())
	socksPort, _ := strconv.Atoi(socksPortStr)
	_ = probeLn.Close()

	rule := core.PortForwardRule{
		ID:       "tun_socks",
		Name:     "Test-SOCKS5",
		Kind:     "D",
		BindAddr: "127.0.0.1",
		BindPort: socksPort,
	}
	if err := tunMgr.Start(rule, res.Client); err != nil {
		t.Fatalf("Start SOCKS5 tunnel failed: %v", err)
	}

	sd, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", socksPortStr), nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	tunConn, err := sd.Dial("tcp", echoLn.Addr().String())
	if err != nil {
		t.Fatalf("SOCKS5 dial through 2-hop SSH failed: %v", err)
	}
	gotEcho, _ := io.ReadAll(tunConn)
	_ = tunConn.Close()
	if string(gotEcho) != "PONG-OVER-SOCKS5" {
		t.Fatalf("SOCKS5 payload mismatch: %q", string(gotEcho))
	}

	// 4. Agentless POSIX Monitor Probe over SSH
	var monState monitor.SampleState
	metrics, err := monitor.CollectOnce(ctx, res.Client, &monState)
	if err != nil || !strings.Contains(metrics.OSRelease, "Linux") || len(metrics.Processes) == 0 {
		t.Fatalf("CollectOnce failed: %+v (%v)", metrics, err)
	}

	// 5. MITM Host Key Mismatch Blocker Verification
	evilTarget := startSynthServer(t, signer.PublicKey(), "", sftpRoot)
	// Spoof stored known_hosts entry for evilTarget's address with old fingerprint
	eHost, ePort := evilTarget.addrPort()
	_ = st.UpsertKnownHost(ctx, core.KnownHostRecord{
		HostPort:          fmt.Sprintf("%s:%d", eHost, ePort),
		KeyType:           "ssh-ed25519",
		FingerprintSHA256: "SHA256:OLD_TRUSTED_FINGERPRINT",
		PublicKeyBase64:   "OLD_KEY",
	})
	_, err = mewossh.DialChain(ctx, []mewossh.ResolvedHop{{
		Conn:       core.Connection{Name: "evil-target", Host: eHost, Port: ePort, Username: "ops", AuthType: core.AuthKey},
		PrivateKey: gen.PrivatePEM,
	}}, verifier, nil)
	if err == nil || !mismatchTriggered {
		t.Fatalf("expected MITM mismatch blocker to reject connection, got err=%v mismatchTriggered=%v", err, mismatchTriggered)
	}
}

func TestLocalAndRemoteForwardPayloadPortAllocationAndCleanup(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := startSynthServer(t, signer.PublicKey(), "", "")
	client, err := gossh.Dial("tcp", srv.ln.Addr().String(), &gossh.ClientConfig{
		User: "test", Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)},
		HostKeyCallback: gossh.FixedHostKey(srv.hostKey.PublicKey()), Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			in, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				_, _ = io.Copy(in, in)
			}()
		}
	}()
	m := tunnel.NewManager()
	defer m.StopAll()
	for _, kind := range []string{"L", "R"} {
		t.Run(kind, func(t *testing.T) {
			rule := core.PortForwardRule{ID: kind, Kind: kind, BindAddr: "127.0.0.1",
				TargetHost: "127.0.0.1", TargetPort: target.Addr().(*net.TCPAddr).Port}
			if err := m.Start(rule, client); err != nil {
				t.Fatal(err)
			}
			stats := m.Stats(rule.ID)
			if !stats.Active || strings.HasSuffix(stats.BoundAddr, ":0") {
				t.Fatalf("listener did not report its assigned port: %+v", stats)
			}
			in, err := net.DialTimeout("tcp", stats.BoundAddr, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			_ = in.SetDeadline(time.Now().Add(3 * time.Second))
			payload := []byte("round trip over -" + kind)
			if _, err := in.Write(payload); err != nil {
				t.Fatal(err)
			}
			reply := make([]byte, len(payload))
			if _, err := io.ReadFull(in, reply); err != nil || !bytes.Equal(reply, payload) {
				t.Fatalf("round trip %q (%v)", reply, err)
			}
			m.Stop(rule.ID)
			if _, err := in.Read(reply); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("active stream still open after stop: %v", err)
			}
			if m.Stats(rule.ID).Active {
				t.Fatal("rule still active after stop")
			}
			if reopened, err := net.DialTimeout("tcp", stats.BoundAddr, time.Second); err == nil {
				_ = reopened.Close()
				t.Fatal("listener still reachable after stop")
			}
		})
	}
}
