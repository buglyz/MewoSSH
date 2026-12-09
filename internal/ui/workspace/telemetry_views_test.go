package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"
)

func TestServerInfoSectionsRefreshAndPrivacy(t *testing.T) {
	tab := &SessionTab{
		Title: "prod.private.example", State: SessionConnected, RTTText: "19ms",
		ConnCfg: core.Connection{Username: "svc", Host: "prod.private.example", Port: 2222},
		Metrics: core.HostMetricsSnapshot{
			Hostname: "host.private.example", PrettyOS: "Ubuntu", UpdatedAt: 100,
			CPUAvailable: true, MemUsedBytes: 1024, MemTotalBytes: 2048,
			NetAvailable: true, NetRateReady: true,
			Disks: []core.DiskMountSnapshot{{Mount: "/", Filesystem: "/dev/sda1", UsedBytes: 1024, TotalBytes: 8192}},
		},
		metricRefresh: make(chan struct{}, 1),
	}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true, PrivacyMask: true}
	tester := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		if c.ServerInfoModalOpen {
			c.renderServerInfoModal(u, p)
		}
	}, 860, 540)
	tester.SetZoom(1.5)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	for _, s := range tester.Texts() {
		if strings.Contains(s, ".private.example") || strings.Contains(s, "svc@") {
			t.Fatalf("unmasked server details: %q", s)
		}
	}
	if text := c.formatServerSummaryText(tab); strings.Contains(text, ".private.example") || !strings.Contains(text, "•••@•••:2222") {
		t.Fatalf("copied data must use the same privacy mode: %q", text)
	}
	tester.Click("存储挂载")
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("/dev/sda1") {
		t.Fatal("storage tab should display the sampled filesystem")
	}
	tester.Click("网络与端口")
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("累计接收") || !tester.HasText("握手延迟") {
		t.Fatal("network tab should display totals and SSH handshake latency")
	}
	tester.Click("刷新")
	tester.Frame()
	if !tab.RefreshingVitals || len(tab.metricRefresh) != 1 || canRefreshMetrics(tab) {
		t.Fatal("refresh must queue a single sample and disable the action until it finishes")
	}
	tester.Click("关闭")
	tester.Frame()
	if c.ServerInfoModalOpen {
		t.Fatal("footer close action must dismiss the server information")
	}
}

type telemetryPeerConn struct {
	gossh.Conn
	peer net.Addr
}

func (c telemetryPeerConn) RemoteAddr() net.Addr { return c.peer }

func (c telemetryPeerConn) OpenChannel(string, []byte) (gossh.Channel, <-chan *gossh.Request, error) {
	return nil, nil, errors.New("detail channel unavailable in peer fixture")
}

func TestServerInfoAutomaticallyLooksUpSSHPeer(t *testing.T) {
	const peerIP = "10.43.17.9"
	tab := &SessionTab{ID: "ssh", State: SessionConnected, ConnCfg: core.Connection{Host: "fixture.example.test"},
		DialRes: &mewossh.DialResult{Client: &gossh.Client{Conn: telemetryPeerConn{peer: &net.TCPAddr{IP: net.ParseIP(peerIP), Port: 22}}}},
	}
	queue := make(chan func(), 8)
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true,
		postUITest: func(fn func()) { queue <- fn }}
	tester := newTaskDialogTester(880, 720, c.renderServerInfoModal)
	if !tab.Metrics.Route.LookupPending || tab.Metrics.Route.PeerIP != peerIP {
		t.Fatalf("route lookup did not start with the live peer address: %+v", tab.Metrics.Route)
	}
	requireTaskDialogTexts(t, tester, "正在查询线路…", "系统与连接", "连接方式", "服务器 IP", "IPv4")
	// A normal metric sample can arrive while the route request is running.
	tab.Metrics = core.HostMetricsSnapshot{UpdatedAt: 100, PrettyOS: "Ubuntu"}
	tester.Frame()
	if !tab.Metrics.Route.LookupPending {
		t.Fatal("sampling cleared the pending route state")
	}
	awaitPhase1UI(t, queue, func() bool { return !tab.Metrics.Route.LookupPending })
	if route := tab.Metrics.Route; route.PeerIP != peerIP || route.IPVersion != "IPv4" || route.LookupNote != "内网地址" || route.ConnectionPath != "直连" {
		t.Fatalf("private route snapshot = %+v", route)
	}
	tab.Metrics = core.HostMetricsSnapshot{UpdatedAt: 101, PrettyOS: "Ubuntu"}
	tester.Frame()
	clickTaskDialogControl(t, tester, "IP 线路与纯净度")
	requireTaskDialogTexts(t, tester, "IP 线路", "内网地址", peerIP)
	if tab.Metrics.Route.LookupPending || tab.Metrics.Route.PeerIP != peerIP {
		t.Fatal("sampling restarted a completed lookup")
	}
}

func TestServerInfoRoutePrivacyInOverviewNetworkAndClipboard(t *testing.T) {
	const ip, hop, proxy = "2001:db8::883", "jump.private.example", "proxy.private.example"
	const providerLine = "AS31898 · Oracle Cloud · 美国 圣何塞"
	tab := &SessionTab{ID: "route", State: SessionConnected,
		ConnCfg: core.Connection{Host: "ssh.private.example", JumpChain: []string{hop}},
		Metrics: core.HostMetricsSnapshot{Route: core.NetworkRouteInfo{PeerIP: ip, IPVersion: "IPv6",
			ConnectionPath: "经跳板机：" + hop + "（代理：" + proxy + "）", LineSummary: providerLine}},
	}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true}
	tester := newTaskDialogTester(900, 760, c.renderServerInfoModal)
	requireTaskDialogTexts(t, tester, "系统与连接", "连接方式", "服务器 IP", "IP 线路", providerLine, "IPv6", ip, hop, proxy)
	clickTaskDialogControl(t, tester, "IP 线路与纯净度")
	requireTaskDialogTexts(t, tester, "连接方式", "SSH 对端 IP", "IP 线路", providerLine, "IPv6")
	c.PrivacyMask = true
	tester.Frame()
	assertMasked := func(text string) {
		t.Helper()
		for _, secret := range []string{ip, hop, proxy, "ssh.private.example", "AS31898", "Oracle Cloud", "圣何塞"} {
			if strings.Contains(text, secret) {
				t.Errorf("masked server information exposed %q", secret)
			}
		}
	}
	requireTaskDialogTexts(t, tester, "经跳板机：•••（经代理）", "IPv6", "已隐藏")
	assertMasked(strings.Join(tester.Texts(), "\n"))
	clickTaskDialogControl(t, tester, "复制信息")
	clipboard := tester.Clipboard()
	assertMasked(clipboard)
	for _, want := range []string{"连接方式: 经跳板机：•••（经代理）", "服务器 IP: ••• · IPv6", "IP 线路: 已隐藏"} {
		if !strings.Contains(clipboard, want) {
			t.Errorf("clipboard is missing %q: %s", want, clipboard)
		}
	}
	clickTaskDialogControl(t, tester, "概览")
	assertMasked(strings.Join(tester.Texts(), "\n"))
}

func TestTelemetryRefreshRetriesUnresolvedServerPeer(t *testing.T) {
	sshConn := &telemetryPeerConn{}
	tab := &SessionTab{ID: "ssh", State: SessionConnected, ConnCfg: core.Connection{Host: "fixture.example.test"},
		DialRes: &mewossh.DialResult{Client: &gossh.Client{Conn: sshConn}}}
	queue := make(chan func(), 8)
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true,
		postUITest: func(fn func()) { queue <- fn }}
	tester := newTaskDialogTester(880, 720, c.renderServerInfoModal)
	awaitPhase1UI(t, queue, func() bool { return !tab.Metrics.Route.LookupPending })
	if tab.Metrics.Route.PeerIP != "" || tab.Metrics.Route.LookupNote == "" {
		t.Fatalf("unresolved route: %+v", tab.Metrics.Route)
	}
	sshConn.peer = &net.TCPAddr{IP: net.ParseIP("10.5.0.6"), Port: 22}
	tester.Frame()
	clickTaskDialogControl(t, tester, "刷新")
	awaitPhase1UI(t, queue, func() bool { return !tab.Metrics.Route.LookupPending })
	if tab.Metrics.Route.PeerIP != "10.5.0.6" {
		t.Fatalf("refresh did not retry the missing peer: %+v", tab.Metrics.Route)
	}
}

func TestTelemetryRelayUsesDestinationInsteadOfProxySocket(t *testing.T) {
	c := &Controller{Proxies: []core.ProxyConfig{{ID: "proxy", Name: "测试代理"}},
		Connections: []core.Connection{{ID: "jump", Name: "中转节点", Host: "jump.example.test", ProxyID: "proxy"}}}
	tab := &SessionTab{ConnCfg: core.Connection{Name: "目标节点", Host: "10.11.12.13", JumpChain: []string{"jump"}},
		DialRes: &mewossh.DialResult{Client: &gossh.Client{Conn: telemetryPeerConn{
			peer: &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 1080},
		}}}}
	path, relayed := c.serverConnectionPath(tab.ConnCfg)
	if !relayed || path != "经跳板机：中转节点 → 目标节点（代理：测试代理）" || serverRoutePeer(tab, relayed) != "10.11.12.13" {
		t.Fatalf("wrong connection path/peer: %s / %s", path, serverRoutePeer(tab, relayed))
	}
}

func TestServerInfoHardwareFromCompactSession(t *testing.T) {
	assets.RegisterFonts()
	model := "AMD Ryzen Threadripper PRO 9995WX 96-Cores"
	tab := &SessionTab{
		ID: "srv-compact", Title: "工作服务器", State: SessionConnected, RemoteCWD: "/srv/a-very-long-project-directory",
		Metrics: core.HostMetricsSnapshot{
			CPUModel: model, CPUCores: 192, Arch: "x86_64", SystemModel: "Example Workstation Model", UpdatedAt: 100,
		},
	}
	for _, scale := range []float32{1, 1.25, 1.5} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1}
			const width, height = 390, 640
			tester := ui.NewTester(func(u *ui.Context) {
				p := theme.Apply(u, true)
				c.renderCompactSessionHeader(u, p, tab, false)
				if c.ServerInfoModalOpen {
					c.renderServerInfoModal(u, p)
				}
			}, width, height)
			tester.SetZoom(scale)
			settle := func() {
				tester.Frame()
				tester.Advance(250 * time.Millisecond)
				tester.Frame()
			}
			settle()
			if err := tester.Click("服务器信息"); err != nil {
				t.Fatal(err)
			}
			settle()
			for _, text := range []string{"CPU 型号", model, "逻辑处理器", "192", "x86_64", "Example Workstation Model", "复制信息", "关闭"} {
				r, ok := tester.Find(text)
				if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > width+0.5 || r.Y+r.H > height+0.5 {
					t.Fatalf("%q outside viewport: %+v; visible text: %v", text, r, tester.Texts())
				}
			}
			if err := tester.Click("关闭"); err != nil {
				t.Fatal(err)
			}
			settle()
			if c.ServerInfoModalOpen {
				t.Fatal("footer close did not dismiss the compact dialog")
			}
		})
	}
}

func TestServerInfoHardwareKeepsARMIdentificationAndUnknownModelSeparate(t *testing.T) {
	c := &Controller{}
	tab := &SessionTab{Metrics: core.HostMetricsSnapshot{
		CPUCoreModels: "Arm Neoverse-N1", CPUIdentifiers: "0x7f:0xd0b", Arch: "aarch64",
		SystemModel: "Example Virtual Machine", CPUCores: 4, UpdatedAt: 100,
	}}
	copyText := c.formatServerSummaryText(tab)
	for _, want := range []string{"CPU 核心型号: Arm Neoverse-N1", "CPU 标识: 0x7f:0xd0b", "CPU 架构: aarch64", "逻辑处理器: 4", "设备型号: Example Virtual Machine"} {
		if !strings.Contains(copyText, want) {
			t.Fatalf("copied server details missing %q: %s", want, copyText)
		}
	}
	if strings.Contains(copyText, "CPU 型号:") {
		t.Fatal("a core name is not a reported CPU product model")
	}
	tab.Metrics.CPUCoreModels = ""
	if got := c.serverHardwareRows(tab.Metrics)[0].value; got != "系统未提供" {
		t.Fatalf("expected explicit missing model, got %q", got)
	}
}

func richTelemetrySession() *SessionTab {
	return &SessionTab{
		ID: "rich-details", Title: "fixture.remote.test", State: SessionConnected, RTTText: "28ms",
		ConnCfg: core.Connection{Host: "fixture.remote.test", Username: "ops"},
		Metrics: core.HostMetricsSnapshot{
			Hostname: "fixture.remote.test", PrettyOS: "Debian 13", OSRelease: "Linux 6.12.1",
			CPUModel: "AMD EPYC 9R14", CPUCores: 16, Arch: "x86_64", SystemModel: "KVM Machine",
			CPUAvailable: true, CPUPercent: 31.5, MemTotalBytes: 16 << 30, MemUsedBytes: 6 << 30,
			DiskMount: "/", DiskUsedPct: 40, DiskTotalBytes: 64 << 30, DiskUsedBytes: 26 << 30,
			Disks:         []core.DiskMountSnapshot{{Mount: "/", Filesystem: "/dev/vda1", UsedBytes: 26 << 30, TotalBytes: 64 << 30, UsedPct: 40}},
			LoadAvailable: true, Load1: 1.3, Load5: 1.2, Load15: 1.1, UptimeSec: 350234,
			NetAvailable: true, NetRateReady: true, NetRxBps: 155000, NetTxBps: 45678, NetRxTotal: 7 << 30, NetTxTotal: 2 << 30,
			UpdatedAt: 1796600000,
			Route:     richTelemetryRoute("8.8.4.4"),
			Detail: &core.ServerDetailSnapshot{
				CPUPhysicalCores: 8, CPUMHz: "2400 MHz", CPUCache: "L2 1 MiB / L3 32 MiB", Virtualization: "kvm", TCPCongestion: "bbr",
				Timezone: "Asia/Tokyo", SystemTime: "2026-12-07 12:34:56 JST (+0900)", FileLimit: "65535", SELinuxStatus: "Enforcing",
				MemAvailableBytes: 10 << 30, MemCachedBytes: 2 << 30, HasMemBuffers: true,
				Inodes:       []core.DiskInodeMetric{{Mount: "/", UsedPct: 14, Total: 1000, Used: 140}},
				BlockDevices: []core.BlockDeviceInfo{{Name: "vda", Size: "64G", Type: "disk", Model: "Virtual Disk", Mount: "/"}},
				TCPStates:    map[string]int{"ESTABLISHED": 5, "LISTEN": 1, "TIME_WAIT": 2},
				DNSServers:   []string{"2001:4860:4860::8844"}, DefaultGateway: "10.42.0.1",
				EgressIPv4: "8.8.8.8", EgressIPv6: "2606:4700::1111",
				Interfaces:       []core.NetInterfaceInfo{{Name: "eth0", State: "UP", MTU: 1500, MAC: "52:54:00:11:22:33", IPv4: []string{"10.42.0.2/24"}, IPv6: []string{"2001:db8:123::2/64"}}},
				ListeningPorts:   []core.ListeningPortInfo{{Proto: "TCP", LocalAddr: "2001:db8:123::2", Port: 22, Process: "sshd", PID: 522}},
				HasProcessCounts: true, TotalProcesses: 102, RunningProcesses: 5, ZombieProcesses: 1,
				TopCPU:         []core.ProcessMetric{{PID: 522, User: "root", CPUPct: 10.5, MemPct: 1.1, Command: "sshd"}},
				TopMemory:      []core.ProcessMetric{{PID: 871, User: "ops", CPUPct: 1.1, MemPct: 24.4, Command: "pgworker"}},
				ActiveServices: 15, FailedServices: []string{"fixture.service"},
				LoggedInUsers:  []core.LoggedInUser{{User: "ops", TTY: "pts/0", From: "login.private.test", LoginAt: "2026-12-07 11:20"}},
				Containers:     []core.ContainerSummary{{Name: "billing-db", Image: "postgres:16", Status: "Up 21 hours", Runtime: "Docker", Ports: "0.0.0.0:5432->5432/tcp"}},
				Runtimes:       []core.RuntimeVersionInfo{{Name: "Python", Version: "Python 3.12.6"}},
				FirewallStatus: "running", RecentLogins: []string{"ops pts/0 198.51.100.33 Mon Dec 7 09:52"},
				UpdatedAt: 1796600000,
			},
		},
	}
}

func richTelemetryRoute(ip string) core.NetworkRouteInfo {
	return core.NetworkRouteInfo{
		PeerIP: ip, PublicIP: ip, IPVersion: "IPv4", ConnectionPath: "直连",
		ASN: "AS4809", ISP: "China Telecom", Organization: "Example Network",
		Country: "Japan", CountryCode: "JP", City: "Osaka", Region: "Kansai", Location: "Osaka, Japan",
		LineSummary: "AS4809 · China Telecom CN2 · Osaka, Japan", ReverseDNS: "egress.private.test",
		BGPPrefix: "8.8.4.0/24", Timezone: "Asia/Tokyo", RIR: "ARIN",
		Purity: &core.IPPurityReport{
			TargetIP: ip, Source: "ipapi.is · DNSBL", CheckedAt: 1796600000, Grade: "注意", Score: 57,
			IsVPN: true, UsageType: "商业宽带", ASNCountry: "US", NativeIPHint: "广播 IP（AS 归属 US / 定位 JP）",
			AbuseScore: "0.0004 · 极低", KnownRisks: []string{"vpn", "tor"},
			DNSBLChecked: 3, DNSBLListed: 1, DNSBLResults: []core.DNSBLResult{
				{Label: "Spamhaus ZEN", Checked: true, Listed: true}, {Label: "Barracuda", Checked: true}, {Label: "SpamCop", Checked: true},
				{Label: "SORBS"}, {Label: "DroneBL"},
			},
		},
	}
}

func TestServerInfoSevenTabs(t *testing.T) {
	tab := richTelemetrySession()
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true}
	tester := newTaskDialogTester(1140, 830, c.renderServerInfoModal)
	var navY float32
	for idx, label := range serverTabs {
		r, ok := tester.Find(label)
		if !ok || r.W == 0 || idx > 0 && r.Y != navY {
			t.Fatalf("%q should appear in the single pill strip: %+v", label, r)
		}
		navY = r.Y
	}
	requireTaskDialogTexts(t, tester, "CPU", "31.5%", "物理内存", "6.0 GiB", "磁盘占用", "实时网络", "系统与连接", "57/100 · 注意")
	clickTaskDialogControl(t, tester, "查看完整 IP 体检 →")
	if c.ServerInfoPanel != serverIPTab {
		t.Fatal("overview link did not select the dedicated IP tab")
	}
	requireTaskDialogTexts(t, tester, "纯净度评分", "注意", "商业宽带", "广播 IP（AS 归属 US / 定位 JP）", "ipapi.is · DNSBL",
		"China Telecom CN2", "Kansai", "egress.private.test", "8.8.4.0/24", "代理 · 未提供",
		"Tor · 未检出", "VPN · 命中", "0.0004 · 极低", "3/5 已核实 · 1 命中",
		"Spamhaus ZEN · 命中", "Barracuda · 未命中", "SORBS · 未核实")
	for _, page := range []struct {
		tab  int
		want []string
	}{
		{serverHardwareTab, []string{"AMD EPYC 9R14", "物理核心", "2400 MHz", "L3 32 MiB", "kvm", "Buffers", "bbr", "65535", "Enforcing"}},
		{serverStorageTab, []string{"/dev/vda1", "Inode 占用", "14%  (140 / 1000)", "Virtual Disk", "交换空间"}},
		{serverNetworkTab, []string{"累计接收", "28ms", "ESTABLISHED 5", "CLOSE_WAIT 0", "10.42.0.1", "2001:4860:4860::8844", "52:54:00:11:22:33", "[2001:db8:123::2]:22", "sshd"}},
		{serverProcessesTab, []string{"总进程", "僵尸进程", "按 CPU", "按内存", "sshd", "fixture.service", "login.private.test"}},
		{serverEnvironmentTab, []string{"billing-db", "postgres:16", "0.0.0.0:5432->5432/tcp", "Python 3.12.6", "running", "198.51.100.33"}},
	} {
		clickTaskDialogControl(t, tester, serverTabs[page.tab])
		requireTaskDialogTexts(t, tester, page.want...)
		if page.tab == serverProcessesTab {
			clickTaskDialogControl(t, tester, "按内存")
			requireTaskDialogTexts(t, tester, "pgworker", "24.4%")
			if tester.HasText("sshd") {
				t.Fatal("memory order still shows the CPU list")
			}
		}
	}
	c.PrivacyMask = true
	tester.Frame()
	for _, page := range []int{serverEnvironmentTab, serverNetworkTab, serverProcessesTab, serverIPTab} {
		clickTaskDialogControl(t, tester, serverTabs[page])
		text := strings.Join(tester.Texts(), "\n")
		for _, private := range []string{"0.0.0.0:5432", "198.51.100.33", "2001:db8:123::2", "2001:4860:4860::8844", "10.42.0.1", "login.private.test", "egress.private.test", "Osaka", "Kansai", "Asia/Tokyo", "归属 US", "8.8.4.0/24"} {
			if strings.Contains(text, private) {
				t.Errorf("%s exposes %q in privacy mode", serverTabs[page], private)
			}
		}
	}
	clickTaskDialogControl(t, tester, "复制信息")
	clipboard := tester.Clipboard()
	for _, want := range []string{"IP 纯净度: 57/100 · 注意", "虚拟化: kvm", "TCP 拥塞算法: bbr", "监听端口: 1", "出口 IPv6: •••"} {
		if !strings.Contains(clipboard, want) {
			t.Errorf("missing %q in %q", want, clipboard)
		}
	}
	for _, value := range []string{"8.8.4.4", "8.8.8.8", "2606:4700::1111", "Osaka", "egress.private.test", "10.42.0.1", "2001:4860:4860::8844"} {
		if strings.Contains(clipboard, value) {
			t.Errorf("clipboard exposes %q", value)
		}
	}
}

func TestServerInfoLocalAndCustomIPQueries(t *testing.T) {
	const input = "输入任意 IPv4 / IPv6 查询纯净度"
	const ipv4, ipv6, customIP = "9.9.9.9", "2620:fe::fe", "2606:4700::1234"
	type request struct {
		ip    string
		force bool
	}
	requests := make(chan request, 12)
	uiQueue := make(chan func(), 20)
	var details atomic.Int32
	probes := serverInfoProbes{
		local: func(ctx context.Context, update func(core.ServerDetailSnapshot)) core.ServerDetailSnapshot {
			id := details.Add(1)
			d := core.ServerDetailSnapshot{UpdatedAt: int64(id), CPUMHz: "2800 MHz"}
			update(d)
			d.EgressIPv4, d.EgressIPv6 = ipv4, ipv6
			return d
		},
		purity: func(ctx context.Context, ip string, force bool) core.NetworkRouteInfo {
			requests <- request{ip, force}
			if ip == "" {
				info := richTelemetryRoute(ipv4)
				info.EgressIPv4 = ipv4
				return info
			}
			return richTelemetryRoute(ip)
		},
	}
	tab := &SessionTab{IsLocal: true, ID: "local", State: SessionConnected}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true,
		ServerInfoPanel: serverIPTab, postUITest: func(fn func()) { uiQueue <- fn }}
	tester := newTaskDialogTester(1100, 880, func(u *ui.Context, p theme.Palette) { c.renderServerInfoModalWithProbes(u, p, probes) })
	awaitRequest := func(want request) {
		t.Helper()
		select {
		case got := <-requests:
			if got != want {
				t.Fatalf("query = %+v, want %+v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing query %+v", want)
		}
	}
	awaitRender := func(done func() bool) {
		t.Helper()
		awaitPhase1UI(t, uiQueue, func() bool {
			tester.Frame()
			return done()
		})
	}
	awaitRequest(request{})
	awaitRender(func() bool { return !tab.Metrics.Route.LookupPending && tab.Metrics.Route.EgressIPv6 == ipv6 })
	requireTaskDialogTexts(t, tester, "本机出口 IPv4", ipv4, "本机出口 IPv6", ipv6, "测本服务器")
	clickTaskDialogControl(t, tester, input)
	tester.Type("invalid.example")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	requireTaskDialogTexts(t, tester, "请输入有效的 IPv4 或 IPv6 地址")
	select {
	case r := <-requests:
		t.Fatalf("invalid target reached the provider: %+v", r)
	default:
	}

	c.PrivacyMask = true
	tester.Frame()
	tester.Key(ui.Ctrl, ui.KeyA)
	tester.Type(customIP)
	tester.Key(0, ui.KeyEnter)
	awaitRequest(request{ip: customIP})
	awaitRender(func() bool { return !tester.HasText("正在查询线路…") })
	if strings.Contains(strings.Join(tester.Texts(), "\n"), customIP) {
		t.Fatal("private query showed the address in the input or score")
	}
	clickTaskDialogControl(t, tester, "复制信息")
	if got := tester.Clipboard(); strings.Contains(got, customIP) || !strings.Contains(got, "检测目标: •••") {
		t.Fatalf("private custom target in clipboard: %q", got)
	}

	c.PrivacyMask = false
	tester.Frame()
	clickTaskDialogControl(t, tester, "测出口 IPv6")
	awaitRequest(request{ip: ipv6})
	awaitRender(func() bool { return !tester.HasText("正在查询线路…") })
	clickTaskDialogControl(t, tester, "复制信息")
	if got := tester.Clipboard(); !strings.Contains(got, "检测目标: "+ipv6) || !strings.Contains(got, "本机出口 IP: "+ipv4) || tab.Metrics.Route.Purity.TargetIP != ipv4 {
		t.Fatalf("egress retest overwrote the server identity: %q; %+v", got, tab.Metrics.Route)
	}

	clickTaskDialogControl(t, tester, "刷新")
	awaitRequest(request{ip: ipv6, force: true})
	awaitRender(func() bool { return tab.Metrics.Detail.UpdatedAt == 2 && !tester.HasText("正在查询线路…") })
	clickTaskDialogControl(t, tester, "测本服务器")
	awaitRequest(request{force: true})
	awaitRender(func() bool { return !tab.Metrics.Route.LookupPending })
	clickTaskDialogControl(t, tester, "复制信息")
	if got := tester.Clipboard(); !strings.Contains(got, "检测目标: "+ipv4) {
		t.Fatalf("server retest did not clear the custom selection: %s", got)
	}
}

func TestServerInfoNarrowTabStripScrolls(t *testing.T) {
	tab := richTelemetrySession()
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true}
	tester := newTaskDialogTester(390, 640, c.renderServerInfoModal)
	tabRect, _ := tester.Find("概览")
	tester.Scroll(tabRect.X+tabRect.W/2, tabRect.Y+tabRect.H/2, 900, 0)
	tester.Frame()
	clickTaskDialogControl(t, tester, "容器与环境")
	if c.ServerInfoPanel != serverEnvironmentTab || !tester.HasText("billing-db") {
		t.Fatal("the final tab should stay reachable by horizontal scrolling")
	}
	if r, ok := tester.Find("复制信息"); !ok || r.W == 0 || r.X+r.W > 390 || r.Y+r.H > 640 {
		t.Fatalf("footer action outside narrow dialog: %+v", r)
	}
}

func TestServerInfoCancelsSupersededAndClosedQueries(t *testing.T) {
	const input = "输入任意 IPv4 / IPv6 查询纯净度"
	const slowIP, fastIP = "1.1.1.1", "1.0.0.1"
	var (
		started  = make(chan struct{}, 2)
		canceled = make(chan struct{}, 2)
		queue    = make(chan func(), 12)
	)
	probes := serverInfoProbes{purity: func(ctx context.Context, ip string, _ bool) core.NetworkRouteInfo {
		if ip == slowIP {
			started <- struct{}{}
			select {
			case <-ctx.Done():
				canceled <- struct{}{}
			case <-t.Context().Done():
			}
			return richTelemetryRoute(slowIP)
		}
		return richTelemetryRoute(fastIP)
	}}
	tab := &SessionTab{ID: "query-order", State: SessionConnected}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true,
		ServerInfoPanel: serverIPTab, postUITest: func(fn func()) { queue <- fn }}
	tester := newTaskDialogTester(1100, 800, func(u *ui.Context, p theme.Palette) { c.renderServerInfoModalWithProbes(u, p, probes) })
	wait := func(ch <-chan struct{}, event string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("query did not %s", event)
		}
	}
	query := func(ip string) {
		t.Helper()
		clickTaskDialogControl(t, tester, input)
		tester.Key(ui.Ctrl, ui.KeyA)
		tester.Type(ip)
		tester.Key(0, ui.KeyEnter)
		tester.Frame()
	}
	query(slowIP)
	wait(started, "start")
	query(fastIP)
	wait(canceled, "cancel after another query")
	awaitPhase1UI(t, queue, func() bool {
		tester.Frame()
		return tester.HasText("纯净度评分") && tester.HasText(fastIP) && !tester.HasText("正在查询线路…")
	})
	clickTaskDialogControl(t, tester, "复制信息")
	if got := tester.Clipboard(); !strings.Contains(got, "检测目标: "+fastIP) || strings.Contains(got, slowIP) {
		t.Fatalf("older response took over: %q", got)
	}
	query(slowIP)
	wait(started, "start again")
	clickTaskDialogControl(t, tester, "关闭")
	wait(canceled, "cancel on dismissal")
}
