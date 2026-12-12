package monitor

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

const detailFixture = `Last login: this banner is not part of the probe
---MEWO_DET--- system
physical_cores	8
mhz	2400.123 MHz
cache	L2 1024K L3 32768K
virt	kvm
timezone	JST (+0900)
time	2026-12-07 12:34:56 JST (+0900)
congestion	bbr
file_limit	65535
selinux	Enforcing
MemAvailable	16384
Buffers	0
Cached	256
---MEWO_DET--- inodes
Filesystem Inodes IUsed IFree IUse% Mounted on
/dev/vda1 1000 139 861 14% /
/dev/vdb 250 25 225 - /var/space dir
/dev/vdc 0 0 0 - /sys
---MEWO_DET--- blocks
NAME="vda" SIZE="64G" TYPE="disk" MODEL="Fast\x20Disk" MOUNTPOINT="/data disk"
vdb 200G disk Another Disk
---MEWO_DET--- links
2: eth0@if11: <BROADCAST,UP> mtu 1500 state UP mode DEFAULT \    link/ether 52:54:00:11:22:33 brd ff:ff:ff:ff:ff:ff\    RX: bytes packets\    4123 42\    TX: bytes packets\    2488 33
3: eth1: <BROADCAST> mtu 9000 state DOWN \    link/ether 52:54:00:11:22:34
---MEWO_DET--- addresses
2: eth0    inet 10.42.0.2/24 brd 10.42.0.255 scope global eth0
2: eth0    inet 10.42.0.3/24 scope global eth0
2: eth0    inet 10.42.0.3/24 scope global eth0
2: eth0    inet6 2001:db8:123::2/64 scope global \       valid_lft forever
3: eth1    inet6 fe80::4/64\ valid_lft forever
---MEWO_DET--- netdev
eth0: 4815 0 0 0 0 0 0 0 2519 0 0 0 0 0 0 0
---MEWO_DET--- ports
Netid State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
udp   UNCONN 0      0      127.0.0.53%lo:53    0.0.0.0:*    users:(("systemd-resolve",pid=280,fd=7))
tcp   LISTEN 0      4096   [::]:22             [::]:*       users:(("sshd",pid=899,fd=3))
tcp   LISTEN 0      4096   *:443               *:*
tcp6  0  0 :::3306 :::* LISTEN 364/mysqld
udp   0  0 0.0.0.0:67 0.0.0.0:* -
tcp   ESTAB 0 0 10.42.0.2:2222 10.42.0.1:22
---MEWO_DET--- tcp
available
01 13
06 2
08 1
0A 4
0A 1
CC 5
---MEWO_DET--- dns
10.42.0.1
2001:4860:4860::8888
10.42.0.1
malformed
---MEWO_DET--- gateway
default via 10.42.0.1 dev eth0 proto dhcp metric 100
---MEWO_DET--- top_cpu
    PID USER %CPU %MEM COMMAND
 899 root 15.0 0.3 sshd
 120 svc 1.1 9.5 render worker
---MEWO_DET--- top_memory
 120 svc 1.1 9.5 render worker
 899 root 15.0 0.3 sshd
---MEWO_DET--- proc_counts
120 3 0
---MEWO_DET--- services
22
● docker.service loaded failed failed Docker
  example.service loaded failed failed Example
---MEWO_DET--- users
svc pts/0 2026-12-07 12:29 (198.51.100.15)
ops tty1 2026-12-07 10:10
---MEWO_DET--- containers
Docker	postgres	db:16	Up 2 minutes	0.0.0.0:5432->5432/tcp
Podman	worker	task:alpine	Exited (1)	
---MEWO_DET--- runtimes
Docker	Docker version 27.5.1
Python	Python 3.12.6
---MEWO_DET--- firewall
Status: active
---MEWO_DET--- logins
svc pts/0 198.51.100.15 Mon Dec 7 12:29 still logged in
wtmp begins Mon Dec 7 00:00:00 2026
---MEWO_DET--- egress
ipv6	2606:4700::1111
ipv4	8.8.4.4
`

func TestParseServerDetailOutput(t *testing.T) {
	now := time.Unix(1796600000, 0)
	d := ParseServerDetailOutput(strings.ReplaceAll(detailFixture, "\n", "\r\n"), now)
	if d.UpdatedAt != now.Unix() || d.ErrorNote != "" ||
		d.CPUPhysicalCores != 8 || d.CPUMHz != "2400.123 MHz" || d.CPUCache != "L2 1024K L3 32768K" || d.Virtualization != "kvm" ||
		d.Timezone != "JST (+0900)" || d.SystemTime != "2026-12-07 12:34:56 JST (+0900)" || d.TCPCongestion != "bbr" ||
		d.FileLimit != "65535" || d.SELinuxStatus != "Enforcing" || d.MemAvailableBytes != 16*1024*1024 ||
		d.MemBuffersBytes != 0 || !d.HasMemBuffers || d.MemCachedBytes != 256*1024 {
		t.Errorf("system: %+v", d)
	}
	if want := []core.DiskInodeMetric{{Mount: "/", Total: 1000, Used: 139, UsedPct: 14}, {Mount: "/var/space dir", Total: 250, Used: 25, UsedPct: 10}}; !reflect.DeepEqual(d.Inodes, want) {
		t.Errorf("inodes: %+v", d.Inodes)
	}
	if want := []core.BlockDeviceInfo{{Name: "vda", Size: "64G", Type: "disk", Model: "Fast Disk", Mount: "/data disk"},
		{Name: "vdb", Size: "200G", Type: "disk", Model: "Another Disk"}}; !reflect.DeepEqual(d.BlockDevices, want) {
		t.Errorf("block devices: %+v", d.BlockDevices)
	}
	if want := []core.NetInterfaceInfo{
		{Name: "eth0", State: "UP", MTU: 1500, MAC: "52:54:00:11:22:33", RxBytes: 4815, TxBytes: 2519,
			IPv4: []string{"10.42.0.2/24", "10.42.0.3/24"}, IPv6: []string{"2001:db8:123::2/64"}},
		{Name: "eth1", State: "DOWN", MTU: 9000, MAC: "52:54:00:11:22:34", IPv6: []string{"fe80::4/64"}},
	}; !reflect.DeepEqual(d.Interfaces, want) {
		t.Errorf("interfaces: %+v", d.Interfaces)
	}
	if want := []core.ListeningPortInfo{
		{Proto: "UDP", LocalAddr: "127.0.0.53%lo", Port: 53, Process: "systemd-resolve", PID: 280},
		{Proto: "TCP", LocalAddr: "::", Port: 22, Process: "sshd", PID: 899},
		{Proto: "TCP", LocalAddr: "*", Port: 443},
		{Proto: "TCP6", LocalAddr: "::", Port: 3306, Process: "mysqld", PID: 364},
		{Proto: "UDP", LocalAddr: "0.0.0.0", Port: 67},
	}; !reflect.DeepEqual(d.ListeningPorts, want) {
		t.Errorf("ports: %+v", d.ListeningPorts)
	}
	if !reflect.DeepEqual(d.TCPStates, map[string]int{"ESTABLISHED": 13, "TIME_WAIT": 2, "CLOSE_WAIT": 1, "LISTEN": 5}) ||
		!reflect.DeepEqual(d.DNSServers, []string{"10.42.0.1", "2001:4860:4860::8888"}) || d.DefaultGateway != "10.42.0.1" ||
		d.EgressIPv4 != "8.8.4.4" || d.EgressIPv6 != "2606:4700::1111" {
		t.Errorf("routes and TCP counts: %+v", d)
	}
	if !d.HasProcessCounts || d.TotalProcesses != 120 || d.RunningProcesses != 3 || d.ZombieProcesses != 0 ||
		len(d.TopCPU) != 2 || d.TopCPU[0].PID != 899 || len(d.TopMemory) != 2 || d.TopMemory[0].Command != "render worker" ||
		!d.HasActiveServices || d.ActiveServices != 22 || !reflect.DeepEqual(d.FailedServices, []string{"docker.service", "example.service"}) ||
		len(d.LoggedInUsers) != 2 || d.LoggedInUsers[0] != (core.LoggedInUser{User: "svc", TTY: "pts/0", From: "198.51.100.15", LoginAt: "2026-12-07 12:29"}) ||
		d.LoggedInUsers[1].From != "" {
		t.Errorf("processes, systemd and who: %+v", d)
	}
	if len(d.Containers) != 2 || d.Containers[0].Ports != "0.0.0.0:5432->5432/tcp" || d.Containers[1].Runtime != "Podman" ||
		len(d.Runtimes) != 2 || d.Runtimes[1].Version != "Python 3.12.6" ||
		d.FirewallStatus != "Status: active" || len(d.RecentLogins) != 1 || !strings.Contains(d.RecentLogins[0], "198.51.100.15") {
		t.Errorf("containers, runtimes and recent logins: %+v", d)
	}
}

func TestParseServerDetailPartialAndUnavailable(t *testing.T) {
	now := time.Unix(1796600000, 0)
	if d := ParseServerDetailOutput("login banner\ncommand not found", now); d.ErrorNote == "" || d.UpdatedAt != now.Unix() {
		t.Fatalf("unsupported environment: %+v", d)
	}
	raw := "banner\n---MEWO_DET--- system\nphysical_cores\tbad\nMemAvailable\t0\nCached\tbad\n" +
		"---MEWO_DET--- tcp\navailable\n---MEWO_DET--- services\n0\n---MEWO_DET--- egress\nipv4\t192.168.0.1\nipv6\t8.8.8.8\n" +
		"---MEWO_DET--- netdev\neth0: 13 0 0 0 0 0 0 0 24 0 0 0 0 0 0 0\n---MEWO_DET--- proc_counts\n2 3 0\n"
	d := ParseServerDetailOutput(raw, now)
	if d.CPUPhysicalCores != 0 || !d.HasMemAvailable || d.MemAvailableBytes != 0 || d.HasMemCached || d.HasMemBuffers ||
		d.EgressIPv4 != "" || d.EgressIPv6 != "" || d.TCPStates == nil || len(d.TCPStates) != 0 ||
		!d.HasActiveServices || d.ActiveServices != 0 || d.HasProcessCounts ||
		len(d.Interfaces) != 1 || d.Interfaces[0].Name != "eth0" || d.Interfaces[0].TxBytes != 24 {
		t.Fatalf("partial output: %+v", d)
	}
}

func TestParseWindowsDetailCommands(t *testing.T) {
	windowsPorts := "  Proto  Local Address          Foreign Address        State           PID\r\n" +
		"  TCP    127.0.0.1:1234         0.0.0.0:0              LISTENING       200\r\n" +
		"  TCP    [::]:2222              [::]:0                 LISTENING       450\r\n" +
		"  TCP    8.8.8.8:4500           1.1.1.1:443            ESTABLISHED     450\r\n" +
		"  TCP    8.8.8.8:4501           1.1.1.1:443            TIME_WAIT       0\r\n" +
		"  UDP    0.0.0.0:5353           *:*                                    450\r\n"
	ports, counts := parseWindowsPorts(windowsPorts)
	if len(ports) != 3 || ports[0].PID != 200 || ports[1].LocalAddr != "::" || ports[2].Port != 5353 ||
		counts["LISTEN"] != 2 || counts["ESTABLISHED"] != 1 || counts["TIME_WAIT"] != 1 {
		t.Fatalf("Windows ports: %+v, %+v", ports, counts)
	}
	csv := "\"test.exe\",\"200\",\"Console\",\"1\",\"1,024 K\"\r\n" +
		"\"agent.exe\",\"450\",\"Services\",\"0\",\"2,048 K\"\r\n\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n"
	tasks := parseWindowsTasks(csv, 8*1024*1024)
	if len(tasks) != 3 || tasks[0].Command != "agent.exe" || tasks[0].MemBytes != 2*1024*1024 ||
		tasks[0].MemPct != 25 || tasks[1].PID != 200 || tasks[2].PID != 0 {
		t.Fatalf("Windows tasks: %+v", tasks)
	}
}

func TestServerSnapshotOptionalJSON(t *testing.T) {
	snap := core.HostMetricsSnapshot{Route: core.NetworkRouteInfo{PeerIP: "8.8.8.8"}}
	data, err := json.Marshal(snap)
	if err != nil || !strings.Contains(string(data), `"PeerIP":"8.8.8.8"`) ||
		strings.Contains(string(data), `"detail"`) || strings.Contains(string(data), `"purity"`) {
		t.Fatalf("legacy JSON = %s, %v", data, err)
	}
	snap.Detail = &core.ServerDetailSnapshot{MemAvailableBytes: 42}
	snap.Route.Purity = &core.IPPurityReport{Grade: "纯净", Score: 90}
	data, err = json.Marshal(snap)
	if err != nil || !strings.Contains(string(data), `"detail":{"mem_available_bytes":42}`) ||
		!strings.Contains(string(data), `"purity":{"score":90,"grade":"纯净"}`) {
		t.Fatalf("enriched JSON = %s, %v", data, err)
	}
}

func loopbackProbeClient(t *testing.T, reply func(gossh.Channel, string)) *gossh.Client {
	t.Helper()
	pub, pkey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := gossh.NewSignerFromKey(pkey)
	if err != nil {
		t.Fatal(err)
	}
	config := &gossh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(hostKey)
	pinned, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		raw, err := l.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		conn, channels, requests, err := gossh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		defer conn.Close()
		go gossh.DiscardRequests(requests)
		for session := range channels {
			ch, reqs, err := session.Accept()
			if err != nil {
				return
			}
			for req := range reqs {
				var payload struct{ Command string }
				if req.Type != "exec" || gossh.Unmarshal(req.Payload, &payload) != nil {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				reply(ch, payload.Command)
				_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{0}))
				_ = ch.Close()
			}
		}
	}()
	client, err := gossh.Dial("tcp", l.Addr().String(), &gossh.ClientConfig{
		User: "fixture", HostKeyCallback: gossh.FixedHostKey(pinned), Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestCollectServerDetailUsesOneSSHExec(t *testing.T) {
	work := make(chan string, 2)
	client := loopbackProbeClient(t, func(ch gossh.Channel, command string) {
		work <- command
		_, _ = ch.Write([]byte(detailFixture))
	})
	got, err := CollectServerDetail(t.Context(), client)
	if err != nil || got.CPUPhysicalCores != 8 || len(got.ListeningPorts) != 5 || len(work) != 1 {
		t.Fatalf("SSH detail: %+v; %v; exec count %d", got, err, len(work))
	}
	script := <-work
	if !strings.Contains(script, detailMarker) || !strings.Contains(script, "ss -tulnp") || !strings.Contains(script, "api6.ipify.org") {
		t.Fatal("SSH did not receive the complete detail probe")
	}
}

type stalledDetailSSH struct {
	gossh.Conn
	started chan struct{}
	release chan struct{}
}

func (s stalledDetailSSH) OpenChannel(string, []byte) (gossh.Channel, <-chan *gossh.Request, error) {
	close(s.started)
	<-s.release
	return nil, nil, errors.New("channel rejected")
}

func TestCollectServerDetailCancellationDuringChannelOpen(t *testing.T) {
	remote := stalledDetailSSH{started: make(chan struct{}), release: make(chan struct{})}
	defer close(remote.release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := CollectServerDetail(ctx, &gossh.Client{Conn: remote})
		result <- err
	}()
	select {
	case <-remote.started:
	case <-time.After(time.Second):
		t.Fatal("SSH channel wasn't requested")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation yielded %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("collection waited on a stalled SSH channel")
	}
}

func TestCollectLocalDetailNativeBasics(t *testing.T) {
	start := time.Now()
	d := CollectLocalDetail(t.Context())
	if d.UpdatedAt == 0 || d.Timezone == "" || d.SystemTime == "" {
		t.Fatalf("local system clock is missing: %+v", d)
	}
	t.Logf("local snapshot in %v: %d interfaces, %d listening ports, %d processes, %d runtimes",
		time.Since(start).Round(time.Millisecond), len(d.Interfaces), len(d.ListeningPorts), d.TotalProcesses, len(d.Runtimes))
}
