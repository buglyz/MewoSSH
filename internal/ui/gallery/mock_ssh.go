package gallery

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var ipv4Pattern = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)

// RedactText masks sensitive business IPv4s and usernames with equal-width bullets
// while preserving loopback 127.x.x.x addresses for local tunnel troubleshooting.
func RedactText(s string, mask bool) string {
	if !mask {
		return s
	}
	out := ipv4Pattern.ReplaceAllStringFunc(s, func(ip string) string {
		parts := strings.Split(ip, ".")
		if len(parts) != 4 || parts[0] == "127" {
			return ip
		}
		return parts[0] + "." + strings.Repeat("•", len(parts[1])) + "." + strings.Repeat("•", len(parts[2])) + "." + parts[3]
	})
	for _, u := range []string{"secadmin@", "postgres@", "deploy@", "ubuntu@", "ops@"} {
		name := strings.TrimSuffix(u, "@")
		out = strings.ReplaceAll(out, u, strings.Repeat("•", len(name))+"@")
	}
	return out
}

func redactStreamText(s string, mask bool) string {
	return RedactText(s, mask)
}

type SimSSHConn struct {
	mu          sync.Mutex
	pr          *io.PipeReader
	pw          *io.PipeWriter
	lineBuf     bytes.Buffer
	host        string
	cwd         string
	baseBanner  string
	privacyMask bool
	darkMode    bool
	onCWD       func(string)
}

func NewSimSSHConn(host, initialDir, banner string, onCWD func(string)) *SimSSHConn {
	pr, pw := io.Pipe()
	s := &SimSSHConn{
		pr:         pr,
		pw:         pw,
		host:       host,
		cwd:        initialDir,
		baseBanner: banner,
		darkMode:   true,
		onCWD:      onCWD,
	}
	go s.repaintLocked()
	return s
}

func (s *SimSSHConn) SetVisualMode(dark, privacyMask bool) {
	s.mu.Lock()
	changed := s.darkMode != dark || s.privacyMask != privacyMask
	s.darkMode = dark
	s.privacyMask = privacyMask
	s.mu.Unlock()
	if changed {
		go s.repaintLocked()
	}
}

func (s *SimSSHConn) repaintLocked() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.pw.Write([]byte("\x1b[2J\x1b[H"))
	body := s.adaptColors(redactStreamText(s.baseBanner, s.privacyMask))
	_, _ = s.pw.Write([]byte(body))
	s.writePrompt()
}

func (s *SimSSHConn) adaptColors(in string) string {
	if s.darkMode {
		return in
	}
	// Acid-free paper proof-ink ANSI mapping (>= 5.4:1 contrast on #FAF9F5)
	r := strings.NewReplacer(
		"\x1b[38;2;45;212;191m", "\x1b[38;2;15;118;110m",
		"\x1b[38;2;244;244;245m", "\x1b[38;2;24;24;27m",
		"\x1b[38;2;161;161;170m", "\x1b[38;2;82;82;91m",
		"\x1b[38;2;113;113;122m", "\x1b[38;2;104;104;115m",
		"\x1b[38;2;229;77;46m", "\x1b[38;2;185;48;22m",
		"\x1b[38;2;234;179;8m", "\x1b[38;2;161;98;7m",
	)
	return r.Replace(in)
}

func (s *SimSSHConn) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *SimSSHConn) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, b := range p {
		switch b {
		case '\r', '\n':
			cmd := strings.TrimSpace(s.lineBuf.String())
			s.lineBuf.Reset()
			_, _ = s.pw.Write([]byte("\r\n"))
			s.handleCommand(cmd)
			s.writePrompt()
		case 0x7f, 0x08:
			if s.lineBuf.Len() > 0 {
				raw := s.lineBuf.Bytes()
				s.lineBuf.Truncate(len(raw) - 1)
				_, _ = s.pw.Write([]byte("\b \b"))
			}
		case 0x03:
			s.lineBuf.Reset()
			_, _ = s.pw.Write([]byte("^C\r\n"))
			s.writePrompt()
		case 0x0c:
			_, _ = s.pw.Write([]byte("\x1b[2J\x1b[H"))
			s.writePrompt()
		default:
			if b >= 32 {
				s.lineBuf.WriteByte(b)
				_, _ = s.pw.Write([]byte{b})
			}
		}
	}
	return len(p), nil
}

func (s *SimSSHConn) Close() error {
	_ = s.pw.Close()
	return s.pr.Close()
}

func (s *SimSSHConn) Resize(cols, rows int) error {
	return nil
}

func (s *SimSSHConn) SendLine(cmd string) {
	_, _ = s.Write([]byte(cmd + "\r"))
}

func (s *SimSSHConn) writePrompt() {
	osc7 := fmt.Sprintf("\x1b]7;file://%s%s\x07", s.host, s.cwd)
	user := "ops"
	if s.privacyMask {
		user = "•••"
	}
	prompt := fmt.Sprintf("%s\x1b[38;2;45;212;191m%s@%s\x1b[0m \x1b[38;2;161;161;170m%s\x1b[0m \x1b[38;2;229;77;46m❯\x1b[0m ", osc7, user, s.host, s.cwd)
	_, _ = s.pw.Write([]byte(s.adaptColors(prompt)))
}

func (s *SimSSHConn) handleCommand(cmd string) {
	switch {
	case cmd == "":
		return
	case cmd == "pwd":
		_, _ = s.pw.Write([]byte(s.cwd + "\r\n"))
	case strings.HasPrefix(cmd, "cd "):
		target := strings.TrimSpace(strings.TrimPrefix(cmd, "cd "))
		if target == ".." {
			idx := strings.LastIndex(s.cwd, "/")
			if idx > 0 {
				s.cwd = s.cwd[:idx]
			} else {
				s.cwd = "/"
			}
		} else if strings.HasPrefix(target, "/") {
			s.cwd = target
		} else {
			s.cwd = strings.TrimRight(s.cwd, "/") + "/" + target
		}
		if s.onCWD != nil {
			s.onCWD(s.cwd)
		}
	case cmd == "ls" || cmd == "ls -la" || cmd == "ll":
		out := "\x1b[38;2;113;113;122mdrwxr-xr-x   4.0K  14:22  \x1b[38;2;244;244;245m\x1b[1mupstreams/\x1b[0m\r\n" +
			"\x1b[38;2;113;113;122m-rw-r--r--   2.4K  15:08  \x1b[38;2;244;244;245mapi-gateway.conf\x1b[0m\r\n" +
			"\x1b[38;2;113;113;122m-rw-r--r--   1.8K  21:15  \x1b[38;2;244;244;245mdocker-compose.yml\x1b[0m\r\n" +
			"\x1b[38;2;113;113;122m-rwxr-xr-x   920B  09:40  \x1b[38;2;45;212;191mreload-graceful.sh\x1b[0m\r\n"
		_, _ = s.pw.Write([]byte(s.adaptColors(redactStreamText(out, s.privacyMask))))
	case strings.HasPrefix(cmd, "df"):
		out := "\x1b[38;2;161;161;170mFILESYSTEM       SIZE   USED  AVAIL  USE%  MOUNTED\x1b[0m\r\n" +
			"/dev/nvme0n1p1   160G    68G    85G   45%  /\r\n" +
			"/dev/nvme1n1     500G   312G   188G   63%  /data/postgres\r\n"
		_, _ = s.pw.Write([]byte(s.adaptColors(out)))
	default:
		msg := fmt.Sprintf("\x1b[38;2;45;212;191m✓\x1b[0m %s \x1b[38;2;113;113;122m(11ms · %s)\x1b[0m\r\n", cmd, s.host)
		_, _ = s.pw.Write([]byte(s.adaptColors(redactStreamText(msg, s.privacyMask))))
	}
}

func PrimaryBanner() string {
	return "\x1b[38;2;113;113;122mSSH-2.0-OpenSSH_9.6p1 · Ubuntu 24.04.2 LTS (x86_64)\x1b[0m\r\n" +
		"\x1b[38;2;113;113;122mLast login: Sat Dec  5 15:24 from 10.24.0.2 (via hk-bastion)\x1b[0m\r\n\r\n" +
		"\x1b[38;2;45;212;191mops@prod-api-01\x1b[0m \x1b[38;2;161;161;170m/etc/nginx/conf.d\x1b[0m \x1b[38;2;229;77;46m❯\x1b[0m docker ps\r\n" +
		"\x1b[38;2;161;161;170mNAMES               STATUS              PORTS\x1b[0m\r\n" +
		"\x1b[38;2;244;244;245mmewo-api-gateway\x1b[0m    \x1b[38;2;45;212;191mUp 14d (healthy)\x1b[0m    10.24.0.18:443->8443/tcp\r\n" +
		"\x1b[38;2;244;244;245morder-worker-pool\x1b[0m   \x1b[38;2;45;212;191mUp 14d (healthy)\x1b[0m    127.0.0.1:9090->9090/tcp\r\n" +
		"\x1b[38;2;244;244;245mredis-cluster-01\x1b[0m    \x1b[38;2;45;212;191mUp 41 days\x1b[0m          127.0.0.1:6379->6379/tcp\r\n\r\n" +
		"\x1b[38;2;45;212;191mops@prod-api-01\x1b[0m \x1b[38;2;161;161;170m/etc/nginx/conf.d\x1b[0m \x1b[38;2;229;77;46m❯\x1b[0m tail -n 3 /var/log/api.log\r\n" +
		"\x1b[38;2;113;113;122m15:28:41\x1b[0m  \x1b[38;2;45;212;191m200\x1b[0m  POST /v2/handshake    \x1b[38;2;161;161;170m3.8ms  10.24.0.18:8443\x1b[0m\r\n" +
		"\x1b[38;2;113;113;122m15:28:43\x1b[0m  \x1b[38;2;45;212;191m200\x1b[0m  GET  /v2/sftp/stat    \x1b[38;2;161;161;170m1.4ms  10.24.0.18:8443\x1b[0m\r\n" +
		"\x1b[38;2;113;113;122m15:28:44\x1b[0m  \x1b[38;2;234;179;8m429\x1b[0m  POST /v2/webhooks     \x1b[38;2;234;179;8mburst_cap zone=api_burst\x1b[0m\r\n"
}

func SecondaryBanner() string {
	return "\x1b[38;2;113;113;122mSSH-2.0-OpenSSH_9.6p1 · prod-worker-02 (10.24.0.19)\x1b[0m\r\n\r\n" +
		"\x1b[38;2;45;212;191mops@prod-worker-02\x1b[0m \x1b[38;2;161;161;170m/etc/nginx/conf.d\x1b[0m \x1b[38;2;229;77;46m❯\x1b[0m journalctl -u worker\r\n" +
		"\x1b[38;2;113;113;122m15:28:12\x1b[0m  worker[4821]  \x1b[38;2;45;212;191mINFO\x1b[0m   peer=10.24.0.19  q=4  p99=5.9ms\r\n" +
		"\x1b[38;2;113;113;122m15:28:20\x1b[0m  worker[4821]  \x1b[38;2;45;212;191mINFO\x1b[0m   wal_checkpoint=9184420  ok\r\n" +
		"\x1b[38;2;113;113;122m15:28:35\x1b[0m  worker[4821]  \x1b[38;2;234;179;8mWARN\x1b[0m   rate_limit 82% of 60r/s cap\r\n"
}

// BuildTerminalThemes returns seamless Island-matched Light & Dark Ghostty themes
// for any named Ghostty palette so terminal ANSI colors update live with zero nested box.
func BuildTerminalThemes(darkScheme, lightScheme string) (lightTh, darkTh *terminal.Theme) {
	if darkScheme == "" {
		darkScheme = "Catppuccin Mocha"
	}
	if lightScheme == "" {
		lightScheme = "Catppuccin Latte"
	}
	darkTh, _ = terminal.GhosttyTheme(darkScheme)
	if darkTh == nil {
		darkTh, _ = terminal.GhosttyTheme("Catppuccin Mocha")
	}
	if darkTh != nil {
		cp := *darkTh
		cp.Background = ui.Hex("#18181B")
		cp.Foreground = ui.Hex("#F4F4F5")
		cp.Cursor = ui.Hex("#E54D2E")
		cp.CursorText = ui.Hex("#18181B")
		darkTh = &cp
	}
	lightTh, _ = terminal.GhosttyTheme(lightScheme)
	if lightTh == nil {
		lightTh, _ = terminal.GhosttyTheme("Catppuccin Latte")
	}
	if lightTh != nil {
		cp := *lightTh
		cp.Background = ui.Hex("#FAF9F5")
		cp.Foreground = ui.Hex("#18181B")
		cp.Cursor = ui.Hex("#D94326")
		cp.CursorText = ui.Hex("#FAF9F5")
		lightTh = &cp
	}
	return lightTh, darkTh
}

func NewTerminalInstance(conn io.ReadWriteCloser) (*terminal.Terminal, error) {
	lightTheme, darkTheme := BuildTerminalThemes("Catppuccin Mocha", "Catppuccin Latte")
	return terminal.New(terminal.Options{
		Conn:            conn,
		Font:            terminal.Font{Family: theme.MonoFont, Size: 12.5, LineHeight: 1.35},
		Theme:           lightTheme,
		DarkTheme:       darkTheme,
		Cursor:          terminal.CursorBlock,
		NoBlink:         true,
		Padding:         terminal.Padding{X: 18, Y: 14},
		MinimumContrast: 4.8,
		NoExitMessage:   true,
	})
}

const nginxOriginal = `# prod-api-01:/etc/nginx/conf.d/api-gateway.conf
limit_req_zone $binary_remote_addr zone=api:20m rate=60r/s;

upstream mewo_backend {
    least_conn;
    server 10.24.0.18:8443 max_fails=2 fail_timeout=5s;
    server 10.24.0.19:8443 max_fails=2 fail_timeout=5s;
    keepalive 64;
}

server {
    listen 443 ssl http2;
    server_name api.mewossh.internal;

    location /v2/ {
        limit_req zone=api_burst burst=80 nodelay;
        proxy_http_version 1.1;
        proxy_read_timeout 30s;
        proxy_pass https://mewo_backend;
    }
}
`

const nginxModified = `# prod-api-01:/etc/nginx/conf.d/api-gateway.conf
limit_req_zone $binary_remote_addr zone=api:32m rate=120r/s;

upstream mewo_backend {
    least_conn;
    server 10.24.0.18:8443 max_fails=2 fail_timeout=5s;
    server 10.24.0.19:8443 max_fails=2 fail_timeout=5s;
    server 10.24.0.20:8443 max_fails=2 fail_timeout=5s;
    keepalive 128;
}

server {
    listen 443 ssl http2;
    server_name api.mewossh.internal;

    location /v2/ {
        limit_req zone=api_burst burst=160 nodelay;
        proxy_http_version 1.1;
        proxy_read_timeout 45s;
        proxy_pass https://mewo_backend;
    }
}
`

type RemoteEditorModel struct {
	Path     string
	ModePerm string
	Encoding string
	OrigBuf  *editor.Buffer
	EditBuf  *editor.Buffer
	Editor   *editor.State
	Diff     *editor.DiffState
	ShowDiff bool
}

func NewRemoteEditorModel() *RemoteEditorModel {
	orig := editor.NewBuffer(nginxOriginal)
	curr := editor.NewBuffer(nginxOriginal)
	lang := editor.LanguageForText("api-gateway.conf", nginxModified)
	orig.SetLanguage(lang)
	curr.SetLanguage(lang)
	curr.Set(nginxModified)
	codeFont := ui.Font{Family: theme.MonoFont, Size: 12.5, LineHeight: 1.45}
	return &RemoteEditorModel{
		Path:     "/etc/nginx/conf.d/api-gateway.conf",
		ModePerm: "0644",
		Encoding: "UTF-8 · LF",
		OrigBuf:  orig,
		EditBuf:  curr,
		ShowDiff: true,
		Editor: &editor.State{
			Buffer:     curr,
			DiffBase:   orig,
			Font:       codeFont,
			LineHeight: 1.45,
			SoftWrap:   true,
		},
		Diff: &editor.DiffState{
			Old:         orig,
			New:         curr,
			Font:        codeFont,
			LineHeight:  1.45,
			Layout:      editor.DiffSplit,
			Indicators:  editor.DiffClassic,
			Wrap:        true,
			Editable:    true,
			HunkActions: true,
		},
	}
}
