package gallery

import (
	"fmt"
	"strings"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

type ServerEntry struct {
	ID         string
	Group      string
	Name       string
	User       string
	IP         string
	Port       int
	Bastion    string // "" if direct
	TopoRoute  string
	Auth       string
	Latency    string
	OS         string
	Connected  bool
	SessionTab int // 1..3 when Connected
	AllowMCP   bool
	MenuOpen   bool
}

type SftpItem struct {
	Name     string
	IsParent bool
	IsDir    bool
	IsCode   bool
	IsExec   bool
	Size     string
	Perm     string
	Octal    int
	Modified string
	MenuOpen bool
}

type TunnelItem struct {
	Name     string
	Kind     string // L / R / D
	Local    string
	ViaHost  string
	Target   string
	Route    string
	Conns    int
	Rate     string
	Active   bool
	ErrState string // "" or port conflict diagnostic
}

type ProxyEntry struct {
	Name     string
	Protocol string // SOCKS5 / HTTP CONNECT
	Endpoint string
	Auth     string
	UsedBy   int
	Healthy  bool
}

type SSHKeyEntry struct {
	Name        string
	Algo        string
	Bits        string
	Fingerprint string
	PubKey      string
	BoundHosts  int
	Created     string
	Passphrase  bool
}

type KnownHostEntry struct {
	Host        string
	Algo        string
	Fingerprint string
	FirstSeen   string
	Status      string // "已信任" or "指纹变更告警"
	Mismatch    bool
}

type SnippetEntry struct {
	Title    string
	Category string
	Template string
	Vars     []SnippetVar
	Danger   bool
}

type SnippetVar struct {
	Key     string
	Label   string
	Default string
}

type ProcessEntry struct {
	PID     int
	User    string
	CPU     string
	Mem     string
	Command string
}

type TransferTask struct {
	ID       string
	Title    string
	Host     string
	Meta     string
	Progress float32
	Done     bool
	Paused   bool
}

type SSHConfigCandidate struct {
	Alias    string
	Endpoint string
	Jump     string
	Identity string
	Selected bool
}

type HostFormDraft struct {
	EditingIdx int // -1 for new
	Tab        int // 0: 基础认证, 1: 跳板与代理, 2: 环境与隧道, 3: 安全与 MCP
	Name       string
	Group      string
	Host       string
	Port       string
	User       string
	AuthType   int // 0: SSH 密钥, 1: 密码 + TOTP, 2: SSH Agent
	KeyName    string
	Bastion    string
	Proxy      string
	InitDir    string
	KeepAlive  bool
	AutoTOTP   bool
	AllowMCP   bool
	TestStatus string
	TestOK     bool
}

type ChmodDraft struct {
	FileIdx int
	Name    string
	Bits    [9]bool // rwx for Owner, Group, Public
}

type PaletteItem struct {
	Kind     string // 主机 / 片段 / 隧道 / 系统
	Title    string
	Subtitle string
	Shortcut string
	Run      func()
}

type App struct {
	Win *mygo.Window

	Dark             bool
	PrivacyMask      bool
	ShowWing         bool
	ActiveTab        int // 0: 基座中心 (Hub), 1: prod-api-01, 2: prod-worker-02, 3: hk-bastion
	HubSection       int // 0: 主机名录, 1: 密钥与保险箱, 2: 端口转发总控, 3: 偏好与主题
	HomeFilter       string
	SessionTrayTab   int // 0: 体征与隧道, 1: 快捷片段, 2: 进程诊断
	StageMode        int // 0: 终端, 1: 分屏 SFTP, 2: 配置 Diff
	SftpRightSide    bool
	DualPaneSFTP     bool
	SplitTerminal    bool
	BroadcastMode    bool
	BroadcastTargets [3]bool
	ShowTransfers    bool
	TransferTab      int // 0: 进行中, 1: 已完成
	SelectedAsset    int

	// Vault & Security state
	VaultLocked   bool
	VaultPinInput string
	VaultHint     string
	KeysSubTab    int // 0: SSH 密钥对, 1: 已知主机指纹 known_hosts
	SelectedKey   int
	TunnelsSubTab int // 0: 端口转发隧道, 1: 出站代理库

	// Search & live Terminal Studio settings
	SearchQuery      string
	SettingsQuery    string
	ProcessQuery     string
	CommandInput     string
	CurrentCWD       string
	SelectedFile     string
	SavedToast       string
	ActionBanner     string
	TermFindOpen     bool
	TermFindQuery    string
	TermDarkScheme   string
	TermLightScheme  string
	TermFontSize     float32
	TermMinContrast  float32
	DecoupleTermDark bool // Keep dark terminal inside light UI if desired
	SyncEnabled      bool
	SyncEndpoint     string
	MCPServerGate    int // 0: 关闭, 1: 仅只读诊断, 2: 读写授权

	// Native Modals (ui.DialogBase)
	CmdPaletteOpen    bool
	CmdPaletteQuery   string
	CmdPaletteCursor  int
	HostModalOpen     bool
	HostDraft         HostFormDraft
	HostKeyModalOpen  bool
	HostKeyMismatch   bool // false: TOFU first-connect; true: MITM/Reinstall key-changed blocker
	HostKeyRiskAck    bool
	SnippetModalOpen  bool
	ActiveSnippetIdx  int
	SnippetVarInputs  [2]string
	ImportModalOpen   bool
	KeyGenModalOpen   bool
	NewKeyName        string
	NewKeyAlgo        int // 0: Ed25519, 1: RSA-4096
	ChmodModalOpen    bool
	ChmodState        ChmodDraft

	RightSplitWidth  float32
	BottomDockHeight float32
	TermSplitPct     float32

	Conn1   *SimSSHConn
	Conn2   *SimSSHConn
	Term1   *terminal.Terminal
	Term2   *terminal.Terminal
	EditorM *RemoteEditorModel

	Servers       []ServerEntry
	RemoteList    []SftpItem
	LocalList     []SftpItem
	Tunnels       []TunnelItem
	Proxies       []ProxyEntry
	SSHKeys       []SSHKeyEntry
	KnownHosts    []KnownHostEntry
	Snippets      []SnippetEntry
	Processes     []ProcessEntry
	Transfers     []TransferTask
	ImportItems   []SSHConfigCandidate
	CPUHistory    []float32
}

func NewApp() (*App, error) {
	a := &App{
		Dark:             true,
		ShowWing:         true,
		ActiveTab:        1,
		HubSection:       0,
		HomeFilter:       "全部主机",
		SessionTrayTab:   0,
		StageMode:        1,
		DualPaneSFTP:     true,
		BroadcastTargets: [3]bool{true, true, false},
		SelectedAsset:    0,
		RightSplitWidth:  476,
		BottomDockHeight: 248,
		TermSplitPct:     50,
		CurrentCWD:       "/etc/nginx/conf.d",
		SelectedFile:     "api-gateway.conf",
		TermDarkScheme:   "Catppuccin Mocha",
		TermLightScheme:  "Catppuccin Latte",
		TermFontSize:     12.5,
		TermMinContrast:  4.8,
		SyncEnabled:      true,
		SyncEndpoint:     "s3://r2.mewossh-vault.internal/prod-team.mwb",
		MCPServerGate:    1,
		NewKeyName:       "ops-ed25519-2026",
		EditorM:          NewRemoteEditorModel(),
		CPUHistory:       []float32{19, 21, 18, 24, 29, 26, 22, 27, 34, 31, 25, 24, 28, 35, 32, 27, 25, 28, 30, 28.4},
	}

	a.Conn1 = NewSimSSHConn("prod-api-01", "/etc/nginx/conf.d", PrimaryBanner(), func(dir string) {
		if a.Win != nil {
			a.Win.Update(func() { a.CurrentCWD = dir })
		} else {
			a.CurrentCWD = dir
		}
	})
	a.Conn2 = NewSimSSHConn("prod-worker-02", "/etc/nginx/conf.d", SecondaryBanner(), nil)

	t1, err := NewTerminalInstance(a.Conn1)
	if err != nil {
		return nil, err
	}
	t2, err := NewTerminalInstance(a.Conn2)
	if err != nil {
		return nil, err
	}
	a.Term1 = t1
	a.Term2 = t2

	a.Servers = []ServerEntry{
		{ID: "s1", Group: "生产核心", Name: "prod-api-01", User: "ops", IP: "103.42.18.84", Port: 22, Bastion: "hk-bastion", TopoRoute: "vpc-prod:22", Auth: "Ed25519 · TOTP", Latency: "18ms", OS: "Ubuntu 24.04", Connected: true, SessionTab: 1, AllowMCP: false},
		{ID: "s2", Group: "生产核心", Name: "prod-worker-02", User: "ops", IP: "103.42.18.85", Port: 22, Bastion: "hk-bastion", TopoRoute: "vpc-prod:22", Auth: "Ed25519 · TOTP", Latency: "21ms", OS: "Ubuntu 24.04", Connected: true, SessionTab: 2, AllowMCP: false},
		{ID: "s3", Group: "生产核心", Name: "prod-pg-primary", User: "postgres", IP: "10.24.1.19", Port: 2222, Bastion: "hk-bastion", TopoRoute: "vpc-db:2222", Auth: "Ed25519 · Vault", Latency: "24ms", OS: "Debian 12", Connected: false, SessionTab: 0, AllowMCP: false},
		{ID: "s4", Group: "边缘跳板", Name: "hk-bastion", User: "secadmin", IP: "45.207.31.12", Port: 58222, Bastion: "", TopoRoute: "公网直连 :58222", Auth: "Agent · TOTP", Latency: "11ms", OS: "Alpine 3.20", Connected: true, SessionTab: 3, AllowMCP: false},
		{ID: "s5", Group: "边缘跳板", Name: "sg-relay-04", User: "deploy", IP: "156.238.94.60", Port: 22, Bastion: "", TopoRoute: "跨境专线 :22", Auth: "Ed25519 · SOCKS5", Latency: "44ms", OS: "Ubuntu 22.04", Connected: false, SessionTab: 0, AllowMCP: true},
		{ID: "s6", Group: "预发环境", Name: "staging-k8s-03", User: "ubuntu", IP: "192.168.50.33", Port: 22, Bastion: "", TopoRoute: "内网直连 :22", Auth: "RSA-4096", Latency: "3ms", OS: "Ubuntu 24.04", Connected: false, SessionTab: 0, AllowMCP: true},
	}

	a.RemoteList = []SftpItem{
		{Name: "..", IsParent: true, IsDir: true, Size: "—", Perm: "drwxr-xr-x", Octal: 0o755, Modified: "上级"},
		{Name: "upstreams", IsDir: true, Size: "4.0 KiB", Perm: "drwxr-xr-x", Octal: 0o755, Modified: "14:22"},
		{Name: "ssl-certs", IsDir: true, Size: "4.0 KiB", Perm: "drwx------", Octal: 0o700, Modified: "11-28"},
		{Name: "api-gateway.conf", IsCode: true, Size: "2.4 KiB", Perm: "-rw-r--r--", Octal: 0o644, Modified: "15:08"},
		{Name: "docker-compose.yml", IsCode: true, Size: "1.8 KiB", Perm: "-rw-r--r--", Octal: 0o644, Modified: "昨天"},
		{Name: "reload-graceful.sh", IsExec: true, Size: "920 B", Perm: "-rwxr-xr-x", Octal: 0o755, Modified: "12-01"},
		{Name: "access.error.log", Size: "472 KiB", Perm: "-rw-r-----", Octal: 0o640, Modified: "15:28"},
	}

	a.LocalList = []SftpItem{
		{Name: "..", IsParent: true, IsDir: true, Size: "—", Perm: "local", Octal: 0o755, Modified: "上级"},
		{Name: "dist-release-v2.4", IsDir: true, Size: "128 MiB", Perm: "dir", Octal: 0o755, Modified: "15:20"},
		{Name: "deploy-manifests", IsDir: true, Size: "64 KiB", Perm: "dir", Octal: 0o755, Modified: "11:05"},
		{Name: "api-gateway.conf.bak", IsCode: true, Size: "2.3 KiB", Perm: "file", Octal: 0o644, Modified: "14:55"},
		{Name: "jvm-oom-1205.hprof", Size: "2.10 GiB", Perm: "dump", Octal: 0o644, Modified: "15:26"},
	}

	a.Tunnels = []TunnelItem{
		{Name: "PG-Primary", Kind: "L", Local: "127.0.0.1:15432", ViaHost: "hk-bastion", Target: "10.24.1.19:5432", Route: ":15432 ▸ 10.24.1.19:5432", Conns: 6, Rate: "1.8 MiB/s", Active: true},
		{Name: "SOCKS5-Mesh", Kind: "D", Local: "127.0.0.1:10808", ViaHost: "hk-bastion", Target: "动态 SOCKS5 出口", Route: ":10808 ▸ dynamic", Conns: 14, Rate: "6.4 MiB/s", Active: true},
		{Name: "Grafana-Ops", Kind: "L", Local: "127.0.0.1:13000", ViaHost: "prod-api-01", Target: "127.0.0.1:3000", Route: ":13000 ▸ 127.0.0.1:3000", Conns: 0, Rate: "—", Active: false},
		{Name: "Webhook-Dev", Kind: "R", Local: "0.0.0.0:19000", ViaHost: "sg-relay-04", Target: "127.0.0.1:8080", Route: "远端 :19000 ◂ :8080", Conns: 2, Rate: "120 KiB/s", Active: true},
		{Name: "Legacy-MySQL", Kind: "L", Local: "127.0.0.1:3306", ViaHost: "hk-bastion", Target: "10.24.1.28:3306", Route: ":3306 ▸ 10.24.1.28:3306", Conns: 0, Rate: "—", Active: false, ErrState: "端口 :3306 冲突"},
	}

	a.Proxies = []ProxyEntry{
		{Name: "HK-Corp-SOCKS5", Protocol: "SOCKS5", Endpoint: "127.0.0.1:7890", Auth: "无认证 (本机代理)", UsedBy: 2, Healthy: true},
		{Name: "SG-ZeroTrust-GW", Protocol: "HTTP CONNECT", Endpoint: "proxy.corp.internal:8443", Auth: "Vault 凭据 #2", UsedBy: 1, Healthy: true},
	}

	a.SSHKeys = []SSHKeyEntry{
		{Name: "prod-ops-ed25519", Algo: "Ed25519", Bits: "256-bit", Fingerprint: "SHA256:k9Xm4vR2pL8qW5nJ3tF7cH1yB6dZ0sA4eG9uI2oP5kM", PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJ9kXm4vR2pL8qW5nJ3tF7cH1yB6dZ0s ops@mewossh", BoundHosts: 3, Created: "2026-03-14", Passphrase: true},
		{Name: "bastion-yubikey-piv", Algo: "ECDSA-SK", Bits: "FIDO2", Fingerprint: "SHA256:v7Qp1zL9nK4mW2xR8tB5cN3fH6jY0dS4aE8uO1iP7wQ", PubKey: "sk-ecdsa-sha2-nistp256@openssh.com AAAAInNrLWVjZHNhLXNoYTItbmlzdHAyNTY= secadmin@bastion", BoundHosts: 1, Created: "2026-05-02", Passphrase: true},
		{Name: "deploy-ci-ed25519", Algo: "Ed25519", Bits: "256-bit", Fingerprint: "SHA256:m2Tr8bN5vK1xL9pQ4wZ7cF3hJ6yD0sA5eG2uI8oP3nR", PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM2Tr8bN5vK1xL9pQ4wZ7cF3hJ6yD0sA deploy@sg-relay", BoundHosts: 1, Created: "2026-08-19", Passphrase: false},
		{Name: "legacy-k8s-rsa4096", Algo: "RSA", Bits: "4096-bit", Fingerprint: "SHA256:r5Wz9pL3kM7nQ2vX8tB4cF1hJ6yD0sA9eG4uI2oP8mK", PubKey: "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAACAQDr5Wz9pL3kM7nQ2vX8tB4cF1hJ6yD0sA9e ubuntu@k8s", BoundHosts: 1, Created: "2025-11-08", Passphrase: false},
	}

	a.KnownHosts = []KnownHostEntry{
		{Host: "45.207.31.12:58222 (hk-bastion)", Algo: "Ed25519", Fingerprint: "SHA256:9fK3mP8xV2qL7nW4rT1bC6hJ0yD5sA8eG3uI9oP2kLw", FirstSeen: "2026-02-10", Status: "已信任 · TOFU"},
		{Host: "103.42.18.84:22 (prod-api-01)", Algo: "Ed25519", Fingerprint: "SHA256:4dR7nL2pQ9xK5mW8vT3bC1hJ6yF0sA2eG7uI4oP9nMx", FirstSeen: "2026-03-14", Status: "已信任 · TOFU"},
		{Host: "103.42.18.85:22 (prod-worker-02)", Algo: "Ed25519", Fingerprint: "SHA256:8sT2kM6pL4xQ9nW3vR7bC5hJ1yF0dA6eG2uI8oP3kVz", FirstSeen: "2026-03-14", Status: "已信任 · TOFU"},
		{Host: "10.24.1.19:2222 (prod-pg-primary)", Algo: "Ed25519", Fingerprint: "SHA256:2wP9mK5qL7xR3nW8vT4bC6hJ1yF0dA5eG9uI2oP7mQr", FirstSeen: "2026-04-01", Status: "已信任 · TOFU"},
		{Host: "192.168.50.33:22 (staging-k8s-03)", Algo: "Ed25519", Fingerprint: "SHA256:7xL4nQ8pM2kR9vW5tB3cF6hJ1yD0sA4eG8uI3oP6nTy", FirstSeen: "2026-11-29", Status: "指纹变更告警", Mismatch: true},
	}

	a.Snippets = []SnippetEntry{
		{
			Title:    "追踪网关高频 429 / 5xx 请求",
			Category: "Nginx 排障",
			Template: "tail -n {{lines}} /var/log/nginx/{{service}}.log | grep -E ' 429 | 50[0-4] '",
			Vars: []SnippetVar{
				{Key: "service", Label: "日志服务名", Default: "api"},
				{Key: "lines", Label: "回溯行数", Default: "200"},
			},
		},
		{
			Title:    "校验配置并平滑热重载服务",
			Category: "发布变更",
			Template: "nginx -t && systemctl reload {{service}} && systemctl status {{service}} --no-pager",
			Vars: []SnippetVar{
				{Key: "service", Label: "Systemd 单元", Default: "nginx"},
			},
			Danger: true,
		},
		{
			Title:    "统计指定端口 TCP 状态分布",
			Category: "网络诊断",
			Template: "ss -tan '( sport = :{{port}} )' | awk 'NR>1 {++s[$1]} END {for(k in s) print k, s[k]}'",
			Vars: []SnippetVar{
				{Key: "port", Label: "监听端口", Default: "8443"},
			},
		},
		{
			Title:    "扫描当前目录体积 Top 10",
			Category: "磁盘清理",
			Template: "du -xhd1 . | sort -hr | head -n 10",
		},
	}

	a.Processes = []ProcessEntry{
		{PID: 1420, User: "www-data", CPU: "14.2%", Mem: "1.8 GiB", Command: "nginx: worker process (api-gateway)"},
		{PID: 4821, User: "ops", CPU: "8.6%", Mem: "6.4 GiB", Command: "mewo-api-gateway --config /etc/nginx/conf.d"},
		{PID: 2094, User: "redis", CPU: "3.1%", Mem: "2.9 GiB", Command: "redis-server 127.0.0.1:6379 [cluster]"},
		{PID: 882, User: "root", CPU: "1.4%", Mem: "412 MiB", Command: "containerd-shim-runc-v2 -namespace moby"},
		{PID: 5190, User: "ops", CPU: "0.8%", Mem: "94 MiB", Command: "otelcol-contrib --config /etc/otel/config.yaml"},
	}

	a.Transfers = []TransferTask{
		{ID: "xf1", Title: "↑ dist-release-v2.4/", Host: "prod-api-01", Meta: "184 / 210 文件 · 99.8 / 128 MiB · 34.2 MiB/s", Progress: 0.78},
		{ID: "xf2", Title: "↓ jvm-oom-1205.hprof", Host: "prod-worker-02", Meta: "断点续传 · 1.41 / 2.10 GiB · 14.4 MiB/s", Progress: 0.67},
		{ID: "xf3", Title: "↑ api-gateway.conf", Host: "prod-api-01", Meta: "原子写回完成 · 2.4 KiB · 校验一致", Progress: 1.0, Done: true},
	}

	a.ImportItems = []SSHConfigCandidate{
		{Alias: "prod-redis-sentinel", Endpoint: "ops@10.24.2.41:22", Jump: "ProxyJump hk-bastion", Identity: "~/.ssh/id_ed25519", Selected: true},
		{Alias: "jp-edge-ingress", Endpoint: "deploy@172.104.88.19:22022", Jump: "直连 (Direct)", Identity: "~/.ssh/id_ed25519", Selected: true},
		{Alias: "dev-gpu-runner", Endpoint: "ubuntu@192.168.50.88:22", Jump: "直连 (Direct)", Identity: "~/.ssh/id_rsa", Selected: false},
	}

	a.resetNewHostDraft()
	return a, nil
}

func (a *App) SetVisualState(dark, privacy bool) {
	a.Dark = dark
	a.PrivacyMask = privacy
	a.Conn1.SetVisualMode(dark, privacy)
	a.Conn2.SetVisualMode(dark, privacy)
	if a.Win != nil {
		if dark {
			a.Win.SetBackgroundColor("#111113")
		} else {
			a.Win.SetBackgroundColor("#E4E2DC")
		}
	}
}

func (a *App) ApplyTerminalPreferences() {
	lightTh, darkTh := BuildTerminalThemes(a.TermDarkScheme, a.TermLightScheme)
	if a.DecoupleTermDark {
		lightTh = darkTh
	}
	f := terminal.Font{Family: theme.MonoFont, Size: a.TermFontSize, LineHeight: 1.35}
	for _, t := range []*terminal.Terminal{a.Term1, a.Term2} {
		if t == nil {
			continue
		}
		t.SetTheme(lightTh, darkTh)
		t.SetFont(f)
		t.SetMinimumContrast(a.TermMinContrast)
	}
}

func (a *App) Close() {
	if a.Term1 != nil {
		_ = a.Term1.Close()
	}
	if a.Term2 != nil {
		_ = a.Term2.Close()
	}
}

func (a *App) maskEndpoint(user, ip string, port int) string {
	raw := fmt.Sprintf("%s@%s", user, ip)
	if port != 22 {
		raw = fmt.Sprintf("%s@%s:%d", user, ip, port)
	}
	return RedactText(raw, a.PrivacyMask)
}

func (a *App) broadcastCount() int {
	n := 0
	for _, b := range a.BroadcastTargets {
		if b {
			n++
		}
	}
	return n
}

func (a *App) broadcastHostList() string {
	names := []string{"prod-api-01", "prod-worker-02", "hk-bastion"}
	var out []string
	for i, b := range a.BroadcastTargets {
		if b {
			out = append(out, names[i])
		}
	}
	if len(out) == 0 {
		return "未勾选目标"
	}
	return strings.Join(out, ", ")
}

func (a *App) activeServer() ServerEntry {
	switch a.ActiveTab {
	case 2:
		return a.Servers[1]
	case 3:
		return a.Servers[3]
	default:
		return a.Servers[0]
	}
}

func (a *App) navigateParentDir() {
	idx := strings.LastIndex(a.CurrentCWD, "/")
	if idx > 0 {
		a.CurrentCWD = a.CurrentCWD[:idx]
	} else {
		a.CurrentCWD = "/"
	}
}

func (a *App) dispatchCommand(cmd string) {
	if a.BroadcastMode {
		if a.BroadcastTargets[0] {
			a.Conn1.SendLine(cmd)
		}
		if a.BroadcastTargets[1] {
			a.Conn2.SendLine(cmd)
		}
		return
	}
	if a.ActiveTab == 2 {
		a.Conn2.SendLine(cmd)
	} else {
		a.Conn1.SendLine(cmd)
	}
}

func (a *App) resetNewHostDraft() {
	a.HostDraft = HostFormDraft{
		EditingIdx: -1,
		Tab:        0,
		Name:       "prod-cache-04",
		Group:      "生产核心",
		Host:       "10.24.0.44",
		Port:       "22",
		User:       "ops",
		AuthType:   0,
		KeyName:    "prod-ops-ed25519",
		Bastion:    "hk-bastion",
		Proxy:      "直连 (不使用代理)",
		InitDir:    "/etc/redis",
		KeepAlive:  true,
		AutoTOTP:   true,
		AllowMCP:   false,
	}
}

func (a *App) OpenNewHostModal() {
	a.resetNewHostDraft()
	a.HostModalOpen = true
}

func (a *App) OpenEditHostModal(idx int) {
	if idx < 0 || idx >= len(a.Servers) {
		return
	}
	s := a.Servers[idx]
	bastion := s.Bastion
	if bastion == "" {
		bastion = "直连 (无跳板机)"
	}
	a.HostDraft = HostFormDraft{
		EditingIdx: idx,
		Tab:        0,
		Name:       s.Name,
		Group:      s.Group,
		Host:       s.IP,
		Port:       fmt.Sprintf("%d", s.Port),
		User:       s.User,
		AuthType:   0,
		KeyName:    "prod-ops-ed25519",
		Bastion:    bastion,
		Proxy:      "直连 (不使用代理)",
		InitDir:    a.CurrentCWD,
		KeepAlive:  true,
		AutoTOTP:   strings.Contains(s.Auth, "TOTP"),
		AllowMCP:   s.AllowMCP,
	}
	a.HostModalOpen = true
}

func (a *App) SaveHostDraft() {
	name := strings.TrimSpace(a.HostDraft.Name)
	host := strings.TrimSpace(a.HostDraft.Host)
	user := strings.TrimSpace(a.HostDraft.User)
	if name == "" || host == "" {
		a.HostDraft.TestOK = false
		a.HostDraft.TestStatus = "请填写主机名称与地址"
		return
	}
	if user == "" {
		user = "root"
	}
	port := 22
	_, _ = fmt.Sscanf(strings.TrimSpace(a.HostDraft.Port), "%d", &port)
	if port <= 0 || port > 65535 {
		port = 22
	}
	bastion := a.HostDraft.Bastion
	topo := fmt.Sprintf("直连 :%d", port)
	if bastion == "直连 (无跳板机)" {
		bastion = ""
	} else if bastion != "" {
		topo = fmt.Sprintf("vpc-node:%d", port)
	}
	auth := "Ed25519"
	if a.HostDraft.AuthType == 1 {
		auth = "Vault 密码"
	} else if a.HostDraft.AuthType == 2 {
		auth = "SSH Agent"
	}
	if a.HostDraft.AutoTOTP {
		auth += " · TOTP"
	}

	if a.HostDraft.EditingIdx >= 0 && a.HostDraft.EditingIdx < len(a.Servers) {
		s := &a.Servers[a.HostDraft.EditingIdx]
		s.Name = name
		s.Group = a.HostDraft.Group
		s.IP = host
		s.Port = port
		s.User = user
		s.Bastion = bastion
		s.TopoRoute = topo
		s.Auth = auth
		s.AllowMCP = a.HostDraft.AllowMCP
		a.ActionBanner = "已保存主机配置：" + name
	} else {
		a.Servers = append([]ServerEntry{{
			ID:        fmt.Sprintf("s%d", len(a.Servers)+1),
			Group:     a.HostDraft.Group,
			Name:      name,
			User:      user,
			IP:        host,
			Port:      port,
			Bastion:   bastion,
			TopoRoute: topo,
			Auth:      auth,
			Latency:   "19ms",
			OS:        "Ubuntu 24.04",
			AllowMCP:  a.HostDraft.AllowMCP,
		}}, a.Servers...)
		a.SelectedAsset = 0
		a.ActionBanner = "已新建主机资产：" + name
	}
	a.HostModalOpen = false
}

func (a *App) OpenSnippetModal(idx int) {
	if idx < 0 || idx >= len(a.Snippets) {
		return
	}
	sn := a.Snippets[idx]
	if len(sn.Vars) == 0 && !sn.Danger {
		a.ActiveTab = 1
		a.dispatchCommand(sn.Template)
		a.ActionBanner = "已发送快捷片段：" + sn.Title
		return
	}
	a.ActiveSnippetIdx = idx
	a.SnippetVarInputs = [2]string{}
	for i := 0; i < len(sn.Vars) && i < 2; i++ {
		a.SnippetVarInputs[i] = sn.Vars[i].Default
	}
	a.SnippetModalOpen = true
}

func (a *App) RenderedSnippetCommand() string {
	if a.ActiveSnippetIdx < 0 || a.ActiveSnippetIdx >= len(a.Snippets) {
		return ""
	}
	sn := a.Snippets[a.ActiveSnippetIdx]
	cmd := sn.Template
	for i := 0; i < len(sn.Vars) && i < 2; i++ {
		val := strings.TrimSpace(a.SnippetVarInputs[i])
		if val == "" {
			val = sn.Vars[i].Default
		}
		cmd = strings.ReplaceAll(cmd, "{{"+sn.Vars[i].Key+"}}", val)
	}
	return cmd
}

func (a *App) OpenChmodModal(idx int) {
	if idx < 0 || idx >= len(a.RemoteList) || a.RemoteList[idx].IsParent {
		return
	}
	it := a.RemoteList[idx]
	oct := it.Octal
	if oct == 0 {
		oct = 0o644
	}
	var bits [9]bool
	for b := 0; b < 9; b++ {
		shift := uint(8 - b)
		bits[b] = (oct & (1 << shift)) != 0
	}
	a.ChmodState = ChmodDraft{
		FileIdx: idx,
		Name:    it.Name,
		Bits:    bits,
	}
	a.ChmodModalOpen = true
}

func (d *ChmodDraft) Octal() int {
	val := 0
	for b := 0; b < 9; b++ {
		if d.Bits[b] {
			val |= 1 << uint(8-b)
		}
	}
	return val
}

func (d *ChmodDraft) Symbolic(isDir bool) string {
	prefix := "-"
	if isDir {
		prefix = "d"
	}
	chars := []byte("rwxrwxrwx")
	for b := 0; b < 9; b++ {
		if !d.Bits[b] {
			chars[b] = '-'
		}
	}
	return prefix + string(chars)
}

func (a *App) ApplyChmodDraft() {
	idx := a.ChmodState.FileIdx
	if idx >= 0 && idx < len(a.RemoteList) {
		it := &a.RemoteList[idx]
		it.Octal = a.ChmodState.Octal()
		it.Perm = a.ChmodState.Symbolic(it.IsDir)
		it.IsExec = !it.IsDir && (it.Octal&0o111) != 0
		a.ActionBanner = fmt.Sprintf("已更新 %s 权限为 %04o (%s)", it.Name, it.Octal, it.Perm)
	}
	a.ChmodModalOpen = false
}

func (a *App) BuildPaletteItems() []PaletteItem {
	var items []PaletteItem
	q := strings.ToLower(strings.TrimSpace(a.CmdPaletteQuery))
	match := func(kind, title, sub string) bool {
		if q == "" {
			return true
		}
		if strings.HasPrefix(q, "@") {
			return kind == "主机" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, "#") {
			return kind == "片段" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ":") {
			return kind == "隧道" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		if strings.HasPrefix(q, ">") {
			return kind == "系统" && strings.Contains(strings.ToLower(title+" "+sub), strings.TrimSpace(q[1:]))
		}
		return strings.Contains(strings.ToLower(kind+" "+title+" "+sub), q)
	}

	for i, srv := range a.Servers {
		idx := i
		s := srv
		sub := a.maskEndpoint(s.User, s.IP, s.Port) + " · " + s.Group
		if match("主机", s.Name, sub) {
			items = append(items, PaletteItem{
				Kind:     "主机",
				Title:    "连接 " + s.Name,
				Subtitle: sub,
				Shortcut: s.Latency,
				Run: func() {
					a.SelectedAsset = idx
					if s.SessionTab > 0 {
						a.ActiveTab = s.SessionTab
					} else {
						a.ActiveTab = 1
					}
				},
			})
		}
	}

	for i, sn := range a.Snippets {
		idx := i
		s := sn
		if match("片段", s.Title, s.Template) {
			items = append(items, PaletteItem{
				Kind:     "片段",
				Title:    s.Title,
				Subtitle: s.Template,
				Shortcut: "#" + s.Category,
				Run: func() {
					a.OpenSnippetModal(idx)
				},
			})
		}
	}

	for i := range a.Tunnels {
		idx := i
		t := &a.Tunnels[idx]
		state := "已停止"
		if t.Active {
			state = "运行中"
		}
		if match("隧道", t.Name, t.Route) {
			items = append(items, PaletteItem{
				Kind:     "隧道",
				Title:    "切换隧道 -" + t.Kind + " " + t.Name,
				Subtitle: RedactText(t.Route, a.PrivacyMask),
				Shortcut: state,
				Run: func() {
					t.Active = !t.Active
				},
			})
		}
	}

	sysActions := []PaletteItem{
		{
			Kind: "系统", Title: "新建远程 SSH 主机配置", Subtitle: "支持多级 ProxyJump 跳板、TOTP 与密钥绑定", Shortcut: "Ctrl+N",
			Run: func() { a.OpenNewHostModal() },
		},
		{
			Kind: "系统", Title: "切换昼夜材质主题 (暗曜碳钛 / 原铝校样)", Subtitle: "保持无内框悬浮主画板对比度", Shortcut: "Theme",
			Run: func() { a.SetVisualState(!a.Dark, a.PrivacyMask) },
		},
		{
			Kind: "系统", Title: "开关全局投屏隐私快门", Subtitle: "全屏业务 IP 与账号等宽圆点掩码", Shortcut: "Privacy",
			Run: func() { a.SetVisualState(a.Dark, !a.PrivacyMask) },
		},
		{
			Kind: "系统", Title: "打开密钥库与 Vault 保险箱中心", Subtitle: "管理 Ed25519/FIDO2 密钥与 known_hosts 指纹", Shortcut: "Vault",
			Run: func() { a.ActiveTab = 0; a.HubSection = 1 },
		},
		{
			Kind: "系统", Title: "打开主机指纹变更阻断安全演练", Subtitle: "预览 TOFU 首次信任与高危 MITM 拦截弹窗", Shortcut: "Security",
			Run: func() { a.HostKeyMismatch = true; a.HostKeyRiskAck = false; a.HostKeyModalOpen = true },
		},
		{
			Kind: "系统", Title: "打开可搜索偏好设置与终端主题工坊", Subtitle: "独立解耦 UI 材质与 Ghostty 终端配色", Shortcut: "Ctrl+,",
			Run: func() { a.ActiveTab = 0; a.HubSection = 3 },
		},
	}
	for _, act := range sysActions {
		if match(act.Kind, act.Title, act.Subtitle) {
			items = append(items, act)
		}
	}
	return items
}
