package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/storage"
	"mewossh/internal/vault"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

const loopbackPassword = "fixture-ssh-password-49"

type observedExec struct{ command, stdin string }

type loopback struct {
	address *net.TCPAddr
	key     gossh.PublicKey
	execs   chan observedExec
}

func startLoopback(t *testing.T, remoteDir string) *loopback {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	remote := &loopback{listener.Addr().(*net.TCPAddr), signer.PublicKey(), make(chan observedExec, 16)}
	config := &gossh.ServerConfig{PasswordCallback: func(c gossh.ConnMetadata, password []byte) (*gossh.Permissions, error) {
		if c.User() != "ops" || string(password) != loopbackPassword {
			return nil, errors.New("authentication rejected")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				conn, channels, requests, err := gossh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go gossh.DiscardRequests(requests)
				for channel := range channels {
					switch channel.ChannelType() {
					case "session":
						ch, reqs, err := channel.Accept()
						if err == nil {
							go remote.serveSession(ch, reqs, remoteDir)
						}
					case "direct-tcpip":
						go remote.forwardLoopback(channel)
					default:
						_ = channel.Reject(gossh.UnknownChannelType, "unsupported channel")
					}
				}
			}()
		}
	}()
	return remote
}

func (r *loopback) forwardLoopback(channel gossh.NewChannel) {
	var target struct {
		Host   string
		Port   uint32
		Origin string
		Source uint32
	}
	if gossh.Unmarshal(channel.ExtraData(), &target) != nil || target.Host != "127.0.0.1" || target.Port != uint32(r.address.Port) {
		_ = channel.Reject(gossh.Prohibited, "fixture only forwards to its own listener")
		return
	}
	upstream, err := net.DialTimeout("tcp", r.address.String(), time.Second)
	if err != nil {
		_ = channel.Reject(gossh.ConnectionFailed, "fixture dial failed")
		return
	}
	defer upstream.Close()
	ch, reqs, err := channel.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	go gossh.DiscardRequests(reqs)
	go func() {
		_, _ = io.Copy(upstream, ch)
		_ = upstream.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(ch, upstream)
}

var markerPattern = regexp.MustCompile(`__mewossh_sudo_[A-Z2-7]+__`)
var tailPattern = regexp.MustCompile(`command -p tail -c ([0-9]+)`)

func (r *loopback) serveSession(ch gossh.Channel, reqs <-chan *gossh.Request, root string) {
	defer ch.Close()
	for req := range reqs {
		var payload struct{ Value string }
		if gossh.Unmarshal(req.Payload, &payload) != nil {
			_ = req.Reply(false, nil)
			continue
		}
		switch req.Type {
		case "subsystem":
			if payload.Value != "sftp" {
				_ = req.Reply(false, nil)
				return
			}
			_ = req.Reply(true, nil)
			sftp, err := pkgsftp.NewServer(ch, pkgsftp.WithServerWorkingDirectory(root))
			if err == nil {
				defer sftp.Close()
				_ = sftp.Serve()
			}
			return
		case "exec":
			if strings.Contains(payload.Value, "reject_exec_fixture") {
				_ = req.Reply(false, nil)
				return
			}
			_ = req.Reply(true, nil)
			stdin, _ := io.ReadAll(ch)
			r.execs <- observedExec{payload.Value, string(stdin)}
			var code uint32
			switch {
			case strings.Contains(payload.Value, "stall_fixture"):
				gossh.DiscardRequests(reqs)
				return
			case strings.Contains(payload.Value, "sudo_reject_fixture"):
				_, _ = io.WriteString(ch.Stderr(), "sudo: authentication failed\n")
				code = 1
			case strings.HasPrefix(payload.Value, "sudo "):
				marker := markerPattern.FindString(payload.Value)
				_, _ = io.WriteString(ch.Stderr(), "sudo: notice\n"+marker[:len(marker)/2])
				_, _ = io.WriteString(ch.Stderr(), marker[len(marker)/2:]+"\n")
				appStdin := string(stdin)
				if strings.HasPrefix(payload.Value, "sudo -S") {
					if !strings.Contains(payload.Value, "sudo_cached_fixture") {
						_, appStdin, _ = strings.Cut(appStdin, "\n") // sudo authenticated.
					}
					if match := tailPattern.FindStringSubmatch(payload.Value); match != nil {
						n, _ := strconv.Atoi(match[1])
						appStdin = appStdin[len(appStdin)-min(n, len(appStdin)):]
					} else if strings.Contains(payload.Value, "</dev/null") {
						appStdin = ""
					}
				}
				_, _ = io.WriteString(ch, appStdin)
				code = 1 // A command's exit 1 is distinct from sudo's startup failure.
			case strings.Contains(payload.Value, "overflow_fixture"):
				_, _ = io.WriteString(ch, strings.Repeat("a", 8192))
				_, _ = io.WriteString(ch.Stderr(), strings.Repeat("b", 8192))
			case strings.Contains(payload.Value, "cd -- /missing"):
				code = 125
			case strings.Contains(payload.Value, "---MEWO_DET---"):
				code = 1 // Detail can be disallowed even when the base probe works.
			case strings.Contains(payload.Value, "---MEWO_SEC---"):
				_, _ = io.WriteString(ch, strings.Join([]string{
					"Linux 6.0 x86_64", "900.00", "1.25 0.75 0.50", "cpu 10 20 30 40",
					"MemTotal: 4096 kB\nMemAvailable: 1024 kB", "", "", "",
					"loopback-host", "Fixture Linux", "2",
				}, "\n---MEWO_SEC---\n"))
			default:
				_, _ = io.WriteString(ch, "fixture-output\n")
				_, _ = io.WriteString(ch.Stderr(), "fixture-error\n")
				if strings.Contains(payload.Value, "exit 17") {
					code = 17
				}
			}
			_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{code}))
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (r *loopback) nextExec(t *testing.T) observedExec {
	t.Helper()
	select {
	case observed := <-r.execs:
		return observed
	case <-time.After(3 * time.Second):
		t.Fatal("SSH fixture received no exec request")
		return observedExec{}
	}
}

func (r *loopback) knownHost() core.KnownHostRecord {
	return core.KnownHostRecord{
		HostPort: r.address.String(), KeyType: r.key.Type(),
		FingerprintSHA256: gossh.FingerprintSHA256(r.key), PublicKeyBase64: base64.StdEncoding.EncodeToString(r.key.Marshal()),
	}
}

func saveLoopbackSession(t *testing.T, s *Service, r *loopback, id, name string) core.Connection {
	t.Helper()
	conn, err := s.store.SaveConnectionWithCredentials(t.Context(), s.vault, core.Connection{
		ID: id, Name: name, Host: r.address.IP.String(), Port: r.address.Port,
		Username: "ops", AuthType: core.AuthPassword, AllowMCP: true,
	}, []byte(loopbackPassword), nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func openProfile(t *testing.T, dir string, opts ServiceOptions) *Service {
	t.Helper()
	s, err := OpenService(t.Context(), dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func writeFixture(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLILoopback(t *testing.T) {
	dataDir, remoteDir := t.TempDir(), t.TempDir()
	remote := startLoopback(t, remoteDir)
	profile := openProfile(t, dataDir, ServiceOptions{})
	target := saveLoopbackSession(t, profile, remote, "target", "Target Host")
	var out, stderr bytes.Buffer
	run := func(t *testing.T, want int, args ...string) string {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if code := Run(t.Context(), dataDir, args, ServiceOptions{}, &out, &stderr); code != want {
			t.Fatalf("%q: got exit %d, want %d (stdout %q, stderr %q)", args, code, want, &out, &stderr)
		}
		return out.String()
	}
	t.Run("session metadata", func(t *testing.T) {
		saveLoopbackSession(t, profile, remote, "jump", "Bastion")
		var sessions []SafeSession
		text := run(t, 0, "sessions", "--json")
		if err := json.Unmarshal([]byte(text), &sessions); err != nil || len(sessions) != 2 || strings.Contains(text, target.CredentialSecretID) || strings.Contains(text, loopbackPassword) {
			t.Fatalf("unexpected session metadata: %s (%v)", text, err)
		}
		var session SafeSession
		if err := json.Unmarshal([]byte(run(t, 0, "session", "tArGeT hOsT", "--json")), &session); err != nil || session.ID != target.ID {
			t.Fatalf("session lookup: %+v (%v)", session, err)
		}
	})
	t.Run("reject unknown and changed keys", func(t *testing.T) {
		run(t, 1, "exec", "target", "--", "pwd")
		if !strings.Contains(stderr.String(), "GUI") || !strings.Contains(stderr.String(), "尚未受信") {
			t.Fatalf("missing host verification instructions: %s", &stderr)
		}
		if _, found, err := profile.store.GetKnownHost(t.Context(), remote.address.String()); err != nil || found {
			t.Fatalf("headless trust changed the store: found=%v err=%v", found, err)
		}
		changed := remote.knownHost()
		changed.FingerprintSHA256 = "SHA256:previous-fixture-key"
		if err := profile.store.UpsertKnownHost(t.Context(), changed); err != nil {
			t.Fatal(err)
		}
		run(t, 1, "exec", "target", "--", "pwd")
		if !strings.Contains(stderr.String(), "GUI") || !strings.Contains(stderr.String(), "已变更") {
			t.Fatalf("missing changed-key instructions: %s", &stderr)
		}
		if got, found, err := profile.store.GetKnownHost(t.Context(), changed.HostPort); err != nil || !found || got.FingerprintSHA256 != changed.FingerprintSHA256 {
			t.Fatalf("headless mismatch overwrote a trusted key: %+v, %v", got, err)
		}
	})
	if err := profile.store.UpsertKnownHost(t.Context(), remote.knownHost()); err != nil {
		t.Fatal(err)
	}
	target.JumpChain = []string{"Bastion"}
	if _, err := profile.store.SaveConnection(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	t.Run("exec over a jump with quoted cwd and JSON", func(t *testing.T) {
		cwd := "/srv/one's site; false"
		var result ExecResult
		text := run(t, 0, "exec", "target", "--cwd", cwd, "--json", "--stdin", "payload", "--", "printf", "%s", "two words")
		if err := json.Unmarshal([]byte(text), &result); err != nil || result.Stdout != "fixture-output\n" || result.Stderr != "fixture-error\n" || result.ExitCode != 0 {
			t.Fatalf("unexpected JSON exec result: %s (%v)", text, err)
		}
		observed := remote.nextExec(t)
		want := "sh -c " + mewosftp.ShellQuotePOSIX("cd -- '/srv/one'\\''s site; false' || exit 125\nprintf '%s' 'two words'")
		if observed.command != want || observed.stdin != "payload" {
			t.Fatalf("remote command %q, stdin %q; want command %q", observed.command, observed.stdin, want)
		}
		run(t, 17, "exec", "target", "--", "printf failed; exit 17")
		if out.String() != "fixture-output\n" || stderr.String() != "fixture-error\n" {
			t.Fatalf("command streams changed: stdout=%q stderr=%q", &out, &stderr)
		}
		remote.nextExec(t)
		run(t, 125, "exec", "target", "--cwd", "/missing", "--", "pwd")
		remote.nextExec(t)
	})
	t.Run("file operations", func(t *testing.T) {
		writeFixture(t, remoteDir, "readme.txt", "你好\nsecond\nthird\n")
		writeFixture(t, remoteDir, "binary.bin", "\x00\xff")
		var entries []mewosftp.FileEntry
		if err := json.Unmarshal([]byte(run(t, 0, "files", "target", ".", "--json")), &entries); err != nil || !slices.ContainsFunc(entries, func(e mewosftp.FileEntry) bool { return e.Name == "readme.txt" }) {
			t.Fatalf("file listing: %+v (%v)", entries, err)
		}
		if got := run(t, 0, "read", "target", "readme.txt", "--max-lines", "2"); got != "你好\nsecond\n" || !strings.Contains(stderr.String(), "截断") {
			t.Fatalf("line limit read: %q, stderr=%q", got, &stderr)
		}
		if got := run(t, 0, "read", "target", "readme.txt", "--max-bytes", "4"); got != "你" {
			t.Fatalf("byte limit split UTF-8: %q", got)
		}
		run(t, 1, "read", "target", "binary.bin")
		if !strings.Contains(stderr.String(), "二进制") {
			t.Fatalf("binary read error: %q", &stderr)
		}

		payload := "a file's contents\x00\xff"
		file := writeFixture(t, t.TempDir(), "payload.bin", payload)
		run(t, 0, "upload", "target", file, "incoming")
		if got, err := os.ReadFile(filepath.Join(remoteDir, "incoming", "payload.bin")); err != nil || string(got) != payload {
			t.Fatalf("upload changed bytes: %q (%v)", got, err)
		}
		dest := t.TempDir()
		missing := filepath.Join(dest, "missing")
		run(t, 1, "download", "target", "incoming/payload.bin", missing)
		if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("download created destination directory: %v", err)
		}
		run(t, 0, "download", "target", "incoming/payload.bin", dest)
		local := filepath.Join(dest, "payload.bin")
		check := func(want string) {
			t.Helper()
			if got, err := os.ReadFile(local); err != nil || string(got) != want {
				t.Fatalf("local file %q (%v), want %q", got, err, want)
			}
		}
		check(payload)
		writeFixture(t, dest, "payload.bin", "keep local")
		run(t, 1, "download", "target", "incoming/payload.bin", dest)
		check("keep local")
		result, err := profile.DownloadFile(t.Context(), TransferFileRequest{
			SessionRef: target.ID, AllowSavedCreds: true, RemotePath: "incoming/payload.bin", LocalPath: dest, Overwrite: true,
		})
		if err != nil || result.Bytes != int64(len(payload)) {
			t.Fatalf("opt-in replacement: %+v (%v)", result, err)
		}
		check(payload)
	})
}

type auditCapture struct {
	events []AuditEvent
	host   string
	limit  int
}

func (a *auditCapture) Record(ev AuditEvent) error {
	a.events = append(a.events, ev)
	return nil
}

func (a *auditCapture) Read(host string, limit int) ([]map[string]any, error) {
	a.host, a.limit = host, limit
	return []map[string]any{{"host": host, "action": "exec"}}, nil
}

func TestExecSudoBoundsAndAudit(t *testing.T) {
	remote := startLoopback(t, t.TempDir())
	audit := &auditCapture{}
	s := openProfile(t, t.TempDir(), ServiceOptions{Audit: audit})
	saveLoopbackSession(t, s, remote, "suite", "Sudo fixture")
	if err := s.store.UpsertKnownHost(t.Context(), remote.knownHost()); err != nil {
		t.Fatal(err)
	}
	req := ExecRequest{Source: "mcp", SessionRef: "suite", OnlyMCP: true, AllowSavedCreds: true, AllowSudo: true,
		RunAs: "ops' user", Command: "sudo_fixture", Stdin: "private-request-input", Env: map[string]string{"MODE": "value'; no"}}
	result, err := s.Exec(t.Context(), req)
	if err != nil || result.ExitCode != 1 || result.Stdout != req.Stdin || result.Stderr != "sudo: notice\n" {
		t.Fatalf("sudo returned %+v (%v)", result, err)
	}
	cmd := remote.nextExec(t)
	marker := markerPattern.FindString(cmd.command)
	if marker == "" || strings.Contains(cmd.command, loopbackPassword) || !strings.HasPrefix(cmd.command, "sudo -S -p '' -u 'ops'\\'' user' -- sh -c ") ||
		cmd.stdin != loopbackPassword+"\n"+req.Stdin {
		t.Fatal("sudo failed to isolate the password on stdin")
	}
	inner := mewosftp.ShellQuotePOSIX("export MODE='value'\\''; no'\nsudo_fixture")
	if want := mewosftp.ShellQuotePOSIX(" | sh -c " + inner); !strings.Contains(cmd.command, want[1:len(want)-1]) {
		t.Fatalf("environment was not POSIX quoted: %q", cmd.command)
	}
	if len(audit.events) != 1 || !slices.Equal(audit.events[0].EnvKeys, []string{"MODE"}) || audit.events[0].StdinBytes != len(req.Stdin) || audit.events[0].ExitCode != 1 {
		t.Fatalf("unexpected exec audit: %+v", audit.events)
	}
	wire, _ := json.Marshal(audit.events)
	for _, private := range []string{loopbackPassword, req.Stdin, req.Env["MODE"], req.Command} {
		if bytes.Contains(wire, []byte(private)) {
			t.Fatal("audit contains private command data")
		}
	}
	// A sudo implementation that skips authentication must not feed the saved
	// password to the application, including when caller stdin is empty.
	for _, input := range []string{"你好\r\nlast byte\x00", ""} {
		req.Command, req.Stdin = "sudo_cached_fixture", input
		result, err := s.Exec(t.Context(), req)
		observed := remote.nextExec(t)
		if err != nil || result.ExitCode != 1 || result.Stdout != input || observed.stdin != loopbackPassword+"\n"+input {
			t.Fatal("cached sudo did not preserve the application input")
		}
	}

	// Without permission to use the saved sudo password, sudo receives only user stdin.
	req.AllowSudo = false
	req.Command = "sudo_reject_fixture"
	result, err = s.Exec(t.Context(), req)
	cmd = remote.nextExec(t)
	if err != nil || result.ExitCode != 126 || !strings.HasPrefix(cmd.command, "sudo -n -u ") || cmd.stdin != req.Stdin {
		t.Fatalf("non-interactive sudo failure: %+v (%v)", result, err)
	}
	req.Command, req.RunAs, req.Stdin = "reject_exec_fixture private-arg", "", "private-stdin"
	_, err = s.Exec(t.Context(), req)
	last := audit.events[len(audit.events)-1]
	if err == nil || !strings.Contains(err.Error(), "未启动命令") || strings.Contains(last.Error, "private-") || strings.Contains(last.Error, req.Env["MODE"]) {
		t.Fatalf("SSH exec rejection did not preserve private inputs: %v, audit=%+v", err, last)
	}

	result, err = s.Exec(t.Context(), ExecRequest{SessionRef: "suite", AllowSavedCreds: true, Command: "overflow_fixture", MaxOutputBytes: 128})
	remote.nextExec(t)
	if err != nil || !result.Truncated || len(result.Stdout)+len(result.Stderr) != 128 {
		t.Fatalf("combined output budget: %d/%d, truncated=%v err=%v", len(result.Stdout), len(result.Stderr), result.Truncated, err)
	}
	result, err = s.Exec(t.Context(), ExecRequest{SessionRef: "suite", AllowSavedCreds: true, Command: "stall_fixture", TimeoutSec: 1})
	remote.nextExec(t)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("command timeout: %+v (%v)", result, err)
	}
}

func TestRouteAuthorization(t *testing.T) {
	disabled := core.Connection{ID: "jump-id", Name: "Nested", Host: "nested.example"}
	middle := core.Connection{ID: "mid", Name: "Middle", AllowMCP: true, JumpChain: []string{disabled.ID}}
	target := core.Connection{ID: "dest", AllowMCP: true, JumpChain: []string{"MIDDLE"}}
	connections := []core.Connection{disabled, middle, target}
	if _, err := resolveRoute(connections, target, true); err == nil || !strings.Contains(err.Error(), "跳板会话未开启 MCP") {
		t.Fatalf("unapproved nested jump: %v", err)
	}
	if route, err := resolveRoute(connections, target, false); err != nil || len(route) != 3 || route[0].ID != disabled.ID || route[2].ID != target.ID {
		t.Fatalf("CLI nested route: %+v (%v)", route, err)
	}
	connections[0].AllowMCP = true
	if route, err := resolveRoute(connections, target, true); err != nil || len(route) != 3 {
		t.Fatalf("approved MCP route: %+v (%v)", route, err)
	}
	connections[0].JumpChain = []string{target.ID}
	if _, err := resolveRoute(connections, target, true); err == nil || !strings.Contains(err.Error(), "循环") {
		t.Fatalf("cyclic route: %v", err)
	}
	target.JumpChain = []string{"ops@unsaved.example:22"}
	if _, err := resolveRoute(connections, target, true); err == nil || !strings.Contains(err.Error(), "已保存") {
		t.Fatalf("unapproved raw jump: %v", err)
	}
	if match, err := matchSession([]core.Connection{{ID: "other", Name: "dest"}, target}, "dest"); err != nil || match.ID != target.ID {
		t.Fatalf("session ID did not take precedence: %+v (%v)", match, err)
	}
}

func TestHeadlessRemoteChangesAndSearch(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	remote := startLoopback(t, dir)
	audit := &auditCapture{}
	s := openProfile(t, t.TempDir(), ServiceOptions{Audit: audit})
	session := saveLoopbackSession(t, s, remote, "files", "SFTP fixture")
	if err := s.store.UpsertKnownHost(ctx, remote.knownHost()); err != nil {
		t.Fatal(err)
	}
	write := WriteFileRequest{
		Source: "mcp", SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true,
		RemotePath: "logs/day/settings.TXT", Content: "first\nPrivate request text – QÜERY\n", CreateDirs: true,
	}
	res, err := s.WriteRemoteTextFile(ctx, write)
	if err != nil || !res.Created || res.Bytes != len(write.Content) || res.RemotePath != write.RemotePath {
		t.Fatalf("create remote text: %+v (%v)", res, err)
	}
	if _, err := s.WriteRemoteTextFile(ctx, write); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing remote file error = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "logs", "day", "settings.TXT")); err != nil || string(got) != write.Content {
		t.Fatalf("write changed UTF-8 data: %q (%v)", got, err)
	}
	for _, test := range []WriteFileRequest{
		{RemotePath: ""},
		{RemotePath: "invalid\x00path"},
		{RemotePath: "invalid", Content: "\xff"},
		{RemotePath: "oversized", Content: strings.Repeat("a", MaxWriteTextBytes+1)},
	} {
		test.SessionRef, test.OnlyMCP, test.AllowSavedCreds = session.ID, true, true
		if _, err := s.WriteRemoteTextFile(ctx, test); err == nil {
			t.Errorf("accepted invalid write path %q or length %d", test.RemotePath, len(test.Content))
		}
	}
	mkdir := MkdirRequest{SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true, RemotePath: "logs/extra/deep"}
	if _, err := s.MkdirRemote(ctx, mkdir); err == nil {
		t.Fatal("created missing ancestors without Parents")
	}
	mkdir.Parents = true
	if got, err := s.MkdirRemote(ctx, mkdir); err != nil || !got.Created {
		t.Fatalf("recursive mkdir: %+v (%v)", got, err)
	}
	if got, err := s.MkdirRemote(ctx, mkdir); err != nil || got.Created {
		t.Fatalf("existing mkdir: %+v (%v)", got, err)
	}
	rename := RenamePathRequest{SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true,
		OldPath: write.RemotePath, NewPath: "logs/day/settings-renamed.TXT"}
	if got, err := s.RenameRemotePath(ctx, rename); err != nil || got.OldPath != rename.OldPath || got.NewPath != rename.NewPath {
		t.Fatalf("remote rename: %+v (%v)", got, err)
	}
	stat := StatPathRequest{SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true, RemotePath: rename.NewPath}
	if got, err := s.StatRemotePath(ctx, stat); err != nil || got.Name != "settings-renamed.TXT" ||
		got.RemotePath != rename.NewPath || got.IsDir || got.Size != int64(len(write.Content)) || got.Mode == "" || got.ModTime == "" {
		t.Fatalf("remote stat: %+v (%v)", got, err)
	}
	stat.RemotePath = "logs"
	if got, err := s.StatRemotePath(ctx, stat); err != nil || !got.IsDir {
		t.Fatalf("directory stat: %+v (%v)", got, err)
	}
	writeFixture(t, dir, "too-large.txt", "QÜERY"+strings.Repeat("z", maxSearchText))
	writeFixture(t, dir, "binary.txt", "QÜERY\x00")
	writeFixture(t, dir, "invalid.txt", "QÜERY\xff")
	writeFixture(t, filepath.Join(dir, "logs", "extra"), "secret.txt", "local note\n"+loopbackPassword+"\n")
	search := SearchRemoteFilesRequest{
		Source: "mcp", SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true,
		RemotePath: ".", NamePattern: "*.txt", ContentQuery: "qüery",
	}
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 1 || found.Truncated ||
		found.Matches[0].Path != rename.NewPath || found.Matches[0].Line != 2 || !strings.HasSuffix(found.Matches[0].Snippet, "QÜERY") {
		t.Fatalf("recursive UTF-8 search: %+v (%v)", found, err)
	}
	search.MaxDepth = 1
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 0 || !found.Truncated {
		t.Fatalf("depth cap: %+v (%v)", found, err)
	}
	search.MaxDepth, search.CaseSensitive = 4, true
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 0 {
		t.Fatalf("case-sensitive search matched uppercase text: %+v (%v)", found, err)
	}
	search.CaseSensitive, search.NamePattern, search.ContentQuery = false, "settings-ren", "first\nprivate"
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 1 || found.Matches[0].Line != 1 {
		t.Fatalf("basename substring / multiline content query: %+v (%v)", found, err)
	}
	search.NamePattern, search.ContentQuery = "*.txt", loopbackPassword
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 0 {
		t.Fatalf("search matched a redacted password: %+v (%v)", found, err)
	}
	search.ContentQuery, search.MaxResults = "", 1
	if found, err := s.SearchRemoteFiles(ctx, search); err != nil || len(found.Matches) != 1 || !found.Truncated {
		t.Fatalf("match count cap: %+v (%v)", found, err)
	}
	search.NamePattern = "[unsupported"
	if _, err := s.SearchRemoteFiles(ctx, search); err == nil {
		t.Fatal("search accepted invalid glob")
	}
	select {
	case exec := <-remote.execs:
		t.Fatalf("SFTP operations triggered shell command: %q", exec.command)
	default:
	}
	deleteReq := DeletePathRequest{SessionRef: session.ID, OnlyMCP: true, AllowSavedCreds: true, RemotePath: "logs"}
	if _, err := s.DeleteRemotePath(ctx, deleteReq); err == nil {
		t.Fatal("deleted nonempty directory without recursion")
	}
	deleteReq.Recursive, deleteReq.RemotePath = true, "logs/../logs"
	if got, err := s.DeleteRemotePath(ctx, deleteReq); err != nil || !got.Deleted || got.RemotePath != "logs" {
		t.Fatalf("recursive delete: %+v (%v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleaned remote path not deleted: %v", err)
	}
	for _, name := range []string{"/", ".", "..", "~", "//etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/var", "/root", "/home",
		"/boot", "/dev", "/proc", "/sys", "/opt", "/srv", "/tmp", "foo/..", "/extra/../etc/", "/C:/", "C:/"} {
		// Use no saved session, so a failed guard cannot issue a deletion.
		bad := DeletePathRequest{SessionRef: "never-dials", RemotePath: name, Recursive: true}
		if _, err := s.DeleteRemotePath(ctx, bad); err == nil || !strings.Contains(err.Error(), "受保护") {
			t.Errorf("delete guard %q: %v", name, err)
		}
	}
	for _, action := range []string{"write_remote_text_file", "stat_remote_path", "mkdir_remote", "rename_remote_path", "delete_remote_path", "search_remote_files"} {
		if !slices.ContainsFunc(audit.events, func(ev AuditEvent) bool { return ev.Action == action && ev.SessionID == session.ID && ev.Error == "" }) {
			t.Errorf("missing successful %s audit", action)
		}
	}
	wire, _ := json.Marshal(audit.events)
	if bytes.Contains(wire, []byte("Private request text")) || bytes.Contains(wire, []byte(loopbackPassword)) {
		t.Fatal("remote input or password appeared in audit")
	}
}

func TestHeadlessSSHHealthUsesAuthorizedRoute(t *testing.T) {
	ctx := t.Context()
	remote := startLoopback(t, t.TempDir())
	audit := &auditCapture{}
	s := openProfile(t, t.TempDir(), ServiceOptions{Audit: audit})
	target := saveLoopbackSession(t, s, remote, "target", "Target health fixture")
	req := TestConnectionRequest{Source: "mcp", SessionRef: target.ID, OnlyMCP: true, AllowSavedCreds: true}
	if result, err := s.TestConnection(ctx, req); err == nil || result.Reachable || !strings.Contains(err.Error(), "指纹尚未受信") {
		t.Fatalf("untrusted host connection: %+v (%v)", result, err)
	}
	if err := s.store.UpsertKnownHost(ctx, remote.knownHost()); err != nil {
		t.Fatal(err)
	}
	jump := saveLoopbackSession(t, s, remote, "jump", "Jump fixture")
	jump.AllowMCP = false
	target.JumpChain = []string{jump.ID}
	for _, row := range []core.Connection{target, jump} {
		if _, err := s.store.SaveConnection(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.TestConnection(ctx, req); err == nil || !strings.Contains(err.Error(), "跳板会话未开启 MCP") {
		t.Fatalf("unapproved ProxyJump: %v", err)
	}
	jump.AllowMCP = true
	if _, err := s.store.SaveConnection(ctx, jump); err != nil {
		t.Fatal(err)
	}
	req.AllowSavedCreds = false
	if result, err := s.TestConnection(ctx, req); err == nil || result.Reachable || !strings.Contains(err.Error(), "禁止使用已保存凭据") {
		t.Fatalf("saved credential gate: %+v (%v)", result, err)
	}
	req.AllowSavedCreds = true
	if result, err := s.TestConnection(ctx, req); err != nil || !result.Reachable || result.SessionID != target.ID ||
		result.Name != target.Name || result.Port != target.Port || !strings.HasPrefix(result.ServerVersion, "SSH-2.0-") {
		t.Fatalf("trusted ProxyJump connection: %+v (%v)", result, err)
	}
	select {
	case exec := <-remote.execs:
		t.Fatalf("connection test executed a command: %q", exec.command)
	default:
	}
	metrics, err := s.GetHostMetrics(ctx, HostMetricsRequest{
		Source: "mcp", SessionRef: target.ID, OnlyMCP: true, AllowSavedCreds: true, IncludeDetail: true,
	})
	if err != nil || metrics.SessionID != target.ID || metrics.Metrics.Hostname != "loopback-host" ||
		metrics.Metrics.MemUsedBytes != 3<<20 || metrics.Metrics.Load1 != 1.25 || metrics.Detail != nil {
		t.Fatalf("optional detail failure lost base metrics: %+v (%v)", metrics, err)
	}
	if base, detail := remote.nextExec(t), remote.nextExec(t); !strings.Contains(base.command, "---MEWO_SEC---") ||
		!strings.Contains(detail.command, "---MEWO_DET---") {
		t.Fatalf("unexpected telemetry probes")
	}
	last := audit.events[len(audit.events)-1]
	if last.Action != "get_host_metrics" || last.Source != "mcp" || last.SessionID != target.ID || last.Error != "" {
		t.Fatalf("missing health audit: %+v", last)
	}
}

func TestVaultMasterPassword(t *testing.T) {
	dir := t.TempDir()
	// Set up the vault with the same storage and envelope calls as the GUI.
	st, err := storage.Open(t.Context(), filepath.Join(dir, "mewossh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v := vault.New()
	defer v.Lock()
	meta, err := v.InitDeviceMode(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveVaultMeta(t.Context(), meta); err != nil {
		t.Fatal(err)
	}
	secretID, err := st.PutSecret(t.Context(), v, "", core.SecretPassword, []byte(loopbackPassword))
	if err != nil {
		t.Fatal(err)
	}
	device := openProfile(t, dir, ServiceOptions{})
	if device.vault.Mode() != vault.ModeDeviceSilent || device.vault.IsLocked() {
		t.Fatal("GUI device vault was not unlocked")
	}
	const master = " master test password "
	if _, err := v.SwitchToMasterPassword(master, dir, 60, func(meta vault.Meta) error {
		return st.SaveVaultMeta(t.Context(), meta)
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEWOSSH_VAULT_PASSWORD", "")
	if _, err := OpenService(t.Context(), dir, ServiceOptions{}); err == nil || err.Error() != "凭据保险箱已设置主密码，请通过 MEWOSSH_VAULT_PASSWORD 提供解锁口令" {
		t.Fatalf("missing master password: %v", err)
	}
	t.Setenv("MEWOSSH_VAULT_PASSWORD", master)
	if _, err := OpenService(t.Context(), dir, ServiceOptions{VaultPassword: "incorrect"}); !errors.Is(err, vault.ErrInvalidPass) {
		t.Fatalf("explicit password did not take precedence: %v", err)
	}
	s := openProfile(t, dir, ServiceOptions{})
	secret, err := s.store.GetSecret(t.Context(), s.vault, secretID, core.SecretPassword)
	if err != nil || string(secret) != loopbackPassword {
		t.Fatalf("GUI credentials did not survive master vault unlock: %v", err)
	}
	clear(secret)
}

func TestCLIHelpUsageAndAudit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "untouched")
	var out, stderr bytes.Buffer
	if _, err := OpenService(t.Context(), "", ServiceOptions{}); err == nil {
		t.Fatal("an empty data directory would open a profile in the working directory")
	}
	for _, arg := range []string{"help", "--help", "-h"} {
		if got := Run(t.Context(), dir, []string{arg}, ServiceOptions{}, &out, &stderr); got != 0 || !strings.Contains(out.String(), "sessions [--json]") {
			t.Fatalf("help exited %d: %s", got, &stderr)
		}
	}
	if got := Run(t.Context(), dir, []string{"exec", "host", "echo"}, ServiceOptions{}, &out, &stderr); got != 2 {
		t.Fatalf("bad usage exit %d", got)
	}
	audit := &auditCapture{}
	out.Reset()
	if got := Run(t.Context(), dir, []string{"audit", "--host", "test", "--limit", "7", "--json"}, ServiceOptions{AuditReader: audit}, &out, &stderr); got != 0 || audit.host != "test" || audit.limit != 7 || !json.Valid(out.Bytes()) {
		t.Fatalf("audit exit %d: stdout=%s, host=%q limit=%d", got, &out, audit.host, audit.limit)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("help, bad usage or audit unexpectedly opened the profile: %v", err)
	}
}
