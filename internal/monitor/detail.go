package monitor

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

const (
	detailTimeout = 6 * time.Second
	detailMarker  = "---MEWO_DET---"
	detailProbe   = `
export LC_ALL=C
sec() { printf '%s %s\n' '---MEWO_DET---' "$1"; }
kv() { if [ -n "$2" ]; then printf '%s\t%s\n' "$1" "$2"; fi; }
sec system
if [ -r /proc/cpuinfo ]; then
  cores=$(lscpu -p=CORE,SOCKET 2>/dev/null | awk -F, '$1 ~ /^[0-9]+$/ {a[$1 FS $2]=1} END {for (k in a) n++; if (n) print n}')
  if [ -z "$cores" ]; then
    cores=$(awk -F: '/^physical id[ \t]*:/ {socket=$2} /^core id[ \t]*:/ {a[socket ":" $2]=1} END {for (k in a) n++; if (n) print n}' /proc/cpuinfo)
  fi
  kv physical_cores "$cores"
  kv mhz "$(awk -F: '/^cpu MHz[ \t]*:/ {gsub(/^[ \t]+/, "", $2); print $2 " MHz"; exit}' /proc/cpuinfo)"
  cache=""
  for p in /sys/devices/system/cpu/cpu0/cache/index*; do
    [ -r "$p/level" ] && [ -r "$p/size" ] || continue
    read -r level < "$p/level"
    read -r size < "$p/size"
    case "$level" in 2|3) cache="$cache L$level $size";; esac
  done
  if [ -z "$cache" ]; then cache=$(awk -F: '/^cache size[ \t]*:/ {print $2; exit}' /proc/cpuinfo); fi
  kv cache "$cache"
else
  kv physical_cores "$(sysctl -n hw.physicalcpu 2>/dev/null)"
fi
if [ -r /sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq ] &&
   ! grep -q '^cpu MHz[[:space:]]*:' /proc/cpuinfo 2>/dev/null; then
  kv mhz "$(awk 'NR==1 && $1>0 {printf "%.0f MHz", $1/1000}' /sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq)"
fi
virt=$(systemd-detect-virt 2>/dev/null)
if [ -f /.dockerenv ]; then
  virt=docker
elif [ -f /run/.containerenv ]; then
  virt=podman
elif { [ -z "$virt" ] || [ "$virt" = none ]; } && [ -r /sys/class/dmi/id/product_name ]; then
  read -r product < /sys/class/dmi/id/product_name
  case "$product" in *KVM*|*QEMU*|*VMware*|*VirtualBox*|*"Virtual Machine"*|*HVM*) virt="$product";; esac
fi
kv virt "$virt"
kv timezone "$(date '+%Z (%z)' 2>/dev/null)"
kv time "$(date '+%Y-%m-%d %H:%M:%S %Z (%z)' 2>/dev/null)"
kv congestion "$(cat /proc/sys/net/ipv4/tcp_congestion_control 2>/dev/null)"
kv file_limit "$(ulimit -n 2>/dev/null)"
selinux=$(getenforce 2>/dev/null)
if [ -z "$selinux" ] && [ -r /sys/fs/selinux/enforce ]; then
  read -r enforce < /sys/fs/selinux/enforce
  case "$enforce" in 1) selinux=Enforcing;; 0) selinux=Permissive;; esac
fi
kv selinux "$selinux"
awk '/^(MemAvailable|Buffers|Cached):/ {sub(/:$/, "", $1); printf "%s\t%s\n", $1, $2}' /proc/meminfo 2>/dev/null
sec inodes
df -Pi 2>/dev/null | head -n 16
sec blocks
{ lsblk -d -n -P -o NAME,SIZE,TYPE,MODEL,MOUNTPOINT 2>/dev/null ||
  lsblk -d -n -o NAME,SIZE,TYPE,MODEL 2>/dev/null; } | head -n 16
sec links
ip -s -o link 2>/dev/null | head -n 64
sec addresses
ip -o addr 2>/dev/null | head -n 128
sec netdev
head -n 66 /proc/net/dev 2>/dev/null
sec ports
{ ss -tulnp 2>/dev/null || netstat -tulnp 2>/dev/null; } | head -n 40
sec tcp
if [ -r /proc/net/tcp ] || [ -r /proc/net/tcp6 ]; then
  for f in /proc/net/tcp /proc/net/tcp6; do [ ! -r "$f" ] || cat "$f"; done |
    awk '$1 ~ /^[0-9]+:$/ {a[$4]++} END {print "available"; for (k in a) print k, a[k]}'
fi
sec dns
awk '$1 == "nameserver" {print $2}' /etc/resolv.conf 2>/dev/null | head -n 8
sec gateway
ip route show default 2>/dev/null | head -n 4
ip -6 route show default 2>/dev/null | head -n 4
sec top_cpu
{ ps -eo pid,user,pcpu,pmem,comm --sort=-pcpu 2>/dev/null ||
  ps -eo pid,user,pcpu,pmem,comm 2>/dev/null | sort -k3,3nr; } | head -n 16
sec top_memory
{ ps -eo pid,user,pcpu,pmem,comm --sort=-pmem 2>/dev/null ||
  ps -eo pid,user,pcpu,pmem,comm 2>/dev/null | sort -k4,4nr; } | head -n 16
sec proc_counts
ps -eo stat 2>/dev/null | awk '/^[[:space:]]*STAT[[:space:]]*$/ {ok=1; next} NF {n++; if ($1 ~ /^R/) r++; if ($1 ~ /^Z/) z++} END {if (n || ok) print n+0, r+0, z+0}'
sec services
active=$(systemctl list-units --type=service --state=running --plain --no-legend --no-pager 2>/dev/null) &&
  printf '%s\n' "$active" | awk '$1 ~ /\.service$/ {n++} END {print n+0}'
systemctl list-units --type=service --state=failed --plain --no-legend --no-pager 2>/dev/null | head -n 10
sec users
who 2>/dev/null | head -n 12
sec containers
me_format=$(printf '{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}')
if command -v docker >/dev/null 2>&1 && containers=$(docker ps -a --format "$me_format" 2>/dev/null); then
  printf '%s\n' "$containers" | head -n 16 | awk 'NF {print "Docker\t" $0}'
elif command -v podman >/dev/null 2>&1; then
  podman ps -a --format "$me_format" 2>/dev/null | head -n 16 | awk '{print "Podman\t" $0}'
fi
sec runtimes
version() {
  name=$1; shift
  command -v "$1" >/dev/null 2>&1 || return 0
  kv "$name" "$("$@" 2>&1 | head -n 1)"
}
version Docker docker --version
version Podman podman --version
version Nginx nginx -v
version Python python3 --version
version Node.js node --version
version Go go version
version MySQL mysql --version
version PostgreSQL psql --version
version Redis redis-server --version
version Java java -version
version PHP php -v
sec firewall
fw=$(ufw status 2>/dev/null | awk '/^Status:/ {print; exit}')
if [ -z "$fw" ]; then fw=$(firewall-cmd --state 2>/dev/null | head -n 1); fi
printf '%s\n' "$fw"
sec logins
{ last -n 8 -w 2>/dev/null || last -8 2>/dev/null; } | head -n 8
true
`
	detailEgressProbe = `
sec egress
egress_probe() {
  kv "$1" "$(curl "$2" -fsS --max-time 2 "$3" 2>/dev/null ||
    wget "$2" -qO- -T 2 "$3" 2>/dev/null || true)"
}
egress_probe ipv4 -4 https://api.ipify.org & me_ipv4=$!
egress_probe ipv6 -6 https://api6.ipify.org & me_ipv6=$!
wait "$me_ipv4"
wait "$me_ipv6"
true
`
)

// CollectServerDetail uses its own SSH session and gives up without closing
// the terminal or SFTP transport if the server stalls.
func CollectServerDetail(ctx context.Context, client *gossh.Client) (core.ServerDetailSnapshot, error) {
	if client == nil {
		return core.ServerDetailSnapshot{}, errors.New("未建立 SSH 连接")
	}
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	var output detailOutput
	err := runRemoteProbe(ctx, client, detailProbe+detailEgressProbe, nil, &output)
	if ctx.Err() != nil {
		if ctx.Err() == context.DeadlineExceeded {
			d := ParseServerDetailOutput(output.String(), time.Now())
			if d.ErrorNote == "" {
				d.ErrorNote = "部分服务器详情采集超时"
				return d, ctx.Err()
			}
		}
		return core.ServerDetailSnapshot{}, ctx.Err()
	}
	d := ParseServerDetailOutput(output.String(), time.Now())
	if err != nil && d.ErrorNote == "" {
		d.ErrorNote = "部分服务器详情未采集完成"
	}
	return d, err
}

// Each request owns just its exec channel. Cancellation may race channel open,
// so never dispatch a command after the caller has left the dialog.
func runRemoteProbe(ctx context.Context, client *gossh.Client, command string, input io.Reader, output *detailOutput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		session, err := client.NewSession()
		if err != nil {
			done <- err
			return
		}
		defer session.Close()
		if ctx.Err() != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { _ = session.Close() })
		defer stop()
		session.Stdout, session.Stderr, session.Stdin = output, io.Discard, input
		err = session.Run(command)
		done <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

type detailOutput struct {
	limit int
	mu    sync.Mutex
	buf   bytes.Buffer
}

func (w *detailOutput) Write(data []byte) (int, error) {
	// Keep remote output bounded even if the server ignores the probe command.
	w.mu.Lock()
	defer w.mu.Unlock()
	limit := w.limit
	if limit == 0 {
		limit = 128 << 10
	}
	n := min(len(data), max(0, limit-w.buf.Len()))
	_, _ = w.buf.Write(data[:n])
	return len(data), nil
}

func (w *detailOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// ParseServerDetailOutput accepts the bounded, named sections of the detail
// probe. Missing tools leave only their own fields empty.
func ParseServerDetailOutput(raw string, now time.Time) core.ServerDetailSnapshot {
	d := core.ServerDetailSnapshot{UpdatedAt: now.Unix()}
	sections := make(map[string][]string)
	var section string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if name, ok := strings.CutPrefix(line, detailMarker+" "); ok {
			section = strings.TrimSpace(name)
		} else if section != "" && strings.TrimSpace(line) != "" {
			sections[section] = append(sections[section], line)
		}
	}
	if len(sections) == 0 {
		d.ErrorNote = "当前环境未提供服务器详情"
		return d
	}
	parseDetailSystem(&d, sections["system"])
	d.Inodes = parseDetailInodes(sections["inodes"])
	d.BlockDevices = parseDetailBlocks(sections["blocks"])
	d.Interfaces = parseDetailInterfaces(sections["links"], sections["addresses"], sections["netdev"])
	d.ListeningPorts = parseDetailPorts(sections["ports"])
	d.TCPStates = parseDetailTCP(sections["tcp"])
	for _, raw := range sections["dns"] {
		if ip, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil && !slices.Contains(d.DNSServers, ip.String()) {
			d.DNSServers = append(d.DNSServers, ip.String())
		}
	}
	for _, line := range sections["gateway"] {
		f := strings.Fields(line)
		if len(f) > 2 && f[0] == "default" && f[1] == "via" {
			if ip, err := netip.ParseAddr(f[2]); err == nil {
				d.DefaultGateway = ip.String()
				break
			}
		}
	}
	d.TopCPU = parseDetailProcesses(sections["top_cpu"])
	d.TopMemory = parseDetailProcesses(sections["top_memory"])
	if lines := sections["proc_counts"]; len(lines) != 0 {
		f := strings.Fields(lines[0])
		if len(f) == 3 {
			total, err1 := strconv.Atoi(f[0])
			running, err2 := strconv.Atoi(f[1])
			zombies, err3 := strconv.Atoi(f[2])
			if err1 == nil && err2 == nil && err3 == nil && total >= 0 && running >= 0 && zombies >= 0 && running+zombies <= total {
				d.TotalProcesses, d.RunningProcesses, d.ZombieProcesses = total, running, zombies
				d.HasProcessCounts = true
			}
		}
	}
	for _, line := range sections["services"] {
		if amount, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && amount >= 0 {
			d.ActiveServices, d.HasActiveServices = amount, true
		} else {
			for _, field := range strings.Fields(line) {
				if strings.HasSuffix(field, ".service") {
					d.FailedServices = append(d.FailedServices, field)
					break
				}
			}
		}
	}
	d.LoggedInUsers = parseDetailUsers(sections["users"])
	for _, line := range sections["containers"] {
		if f := strings.SplitN(line, "\t", 5); len(f) >= 4 && f[1] != "" {
			container := core.ContainerSummary{Runtime: f[0], Name: f[1], Image: f[2], Status: f[3]}
			if len(f) > 4 {
				container.Ports = strings.TrimSpace(f[4])
			}
			d.Containers = append(d.Containers, container)
		}
	}
	for _, line := range sections["runtimes"] {
		if name, version, ok := detailPair(line); ok {
			d.Runtimes = append(d.Runtimes, core.RuntimeVersionInfo{Name: name, Version: version})
		}
	}
	if lines := sections["firewall"]; len(lines) > 0 {
		d.FirewallStatus = strings.TrimSpace(lines[0])
	}
	for _, line := range sections["logins"] {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "wtmp begins") && !strings.HasPrefix(line, "wtmp.1 begins") {
			d.RecentLogins = append(d.RecentLogins, line)
		}
	}
	for _, line := range sections["egress"] {
		if family, addr, ok := detailPair(line); ok {
			switch family {
			case "ipv4":
				d.EgressIPv4 = detailEgressAddress(addr, true)
			case "ipv6":
				d.EgressIPv6 = detailEgressAddress(addr, false)
			}
		}
	}
	return d
}

func detailPair(line string) (string, string, bool) {
	key, value, ok := strings.Cut(line, "\t")
	value = strings.TrimSpace(value)
	return key, value, ok && key != "" && value != ""
}

func parseDetailSystem(d *core.ServerDetailSnapshot, lines []string) {
	for _, line := range lines {
		key, value, ok := detailPair(line)
		if !ok {
			continue
		}
		switch key {
		case "physical_cores":
			if count, err := strconv.Atoi(value); err == nil && count > 0 {
				d.CPUPhysicalCores = count
			}
		case "mhz":
			d.CPUMHz = value
		case "cache":
			d.CPUCache = value
		case "virt":
			d.Virtualization = value
		case "timezone":
			d.Timezone = value
		case "time":
			d.SystemTime = value
		case "congestion":
			d.TCPCongestion = value
		case "file_limit":
			d.FileLimit = value
		case "selinux":
			d.SELinuxStatus = value
		case "MemAvailable", "Cached", "Buffers":
			n, err := strconv.ParseUint(value, 10, 54)
			if err == nil {
				switch key {
				case "MemAvailable":
					d.MemAvailableBytes, d.HasMemAvailable = n*1024, true
				case "Cached":
					d.MemCachedBytes, d.HasMemCached = n*1024, true
				case "Buffers":
					d.MemBuffersBytes, d.HasMemBuffers = n*1024, true
				}
			}
		}
	}
}

func parseDetailInodes(lines []string) []core.DiskInodeMetric {
	var out []core.DiskInodeMetric
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		total, err1 := strconv.ParseUint(f[1], 10, 64)
		used, err2 := strconv.ParseUint(f[2], 10, 64)
		pct, err3 := strconv.ParseFloat(strings.TrimSuffix(f[4], "%"), 64)
		if err1 == nil && err2 == nil && total > 0 {
			if err3 != nil || !(pct >= 0 && pct <= 100) {
				pct = 100 * float64(min(used, total)) / float64(total)
			}
			out = append(out, core.DiskInodeMetric{Mount: strings.Join(f[5:], " "), Total: total, Used: used, UsedPct: pct})
		}
	}
	return out
}

var blockPairPattern = regexp.MustCompile(`([A-Z]+)=("(?:\\.|[^"\\])*")`)

func parseDetailBlocks(lines []string) []core.BlockDeviceInfo {
	var out []core.BlockDeviceInfo
	for _, line := range lines {
		var d core.BlockDeviceInfo
		if matches := blockPairPattern.FindAllStringSubmatch(line, -1); len(matches) > 0 {
			for _, pair := range matches {
				value, err := strconv.Unquote(pair[2])
				if err != nil {
					continue
				}
				value = strings.TrimSpace(value)
				switch pair[1] {
				case "NAME":
					d.Name = value
				case "SIZE":
					d.Size = value
				case "TYPE":
					d.Type = value
				case "MODEL":
					d.Model = value
				case "MOUNTPOINT":
					d.Mount = value
				}
			}
		} else if fields := strings.Fields(line); len(fields) >= 3 {
			d.Name, d.Size, d.Type = fields[0], fields[1], fields[2]
			d.Model = strings.Join(fields[3:], " ")
		}
		if d.Name != "" {
			out = append(out, d)
		}
	}
	return out
}

func parseDetailInterfaces(links, addresses, netdev []string) []core.NetInterfaceInfo {
	var out []core.NetInterfaceInfo
	indices := make(map[string]int)
	iface := func(name string) *core.NetInterfaceInfo {
		name, _, _ = strings.Cut(strings.TrimSpace(name), "@")
		if i, ok := indices[name]; ok {
			return &out[i]
		}
		indices[name] = len(out)
		out = append(out, core.NetInterfaceInfo{Name: name})
		return &out[len(out)-1]
	}
	for _, line := range links {
		_, rest, _ := strings.Cut(line, ":")
		name, rest, ok := strings.Cut(rest, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		link := iface(name)
		parts := strings.Split(rest, "\\")
		f := strings.Fields(strings.Join(parts, " "))
		for i := 0; i+1 < len(f); i++ {
			switch f[i] {
			case "state":
				link.State = strings.ToUpper(f[i+1])
			case "mtu":
				link.MTU, _ = strconv.Atoi(f[i+1])
			case "link/ether", "link/loopback", "link/infiniband":
				link.MAC = f[i+1]
			}
		}
		for i := 0; i+1 < len(parts); i++ {
			heading, numbers := strings.TrimSpace(parts[i]), strings.Fields(parts[i+1])
			if len(numbers) == 0 {
				continue
			}
			if n, err := strconv.ParseUint(numbers[0], 10, 64); err == nil {
				switch {
				case strings.HasPrefix(heading, "RX:"):
					link.RxBytes = n
				case strings.HasPrefix(heading, "TX:"):
					link.TxBytes = n
				}
			}
		}
	}
	for _, line := range addresses {
		f := strings.Fields(line)
		if len(f) >= 4 && (f[2] == "inet" || f[2] == "inet6") {
			if strings.HasSuffix(f[3], "\\") {
				f[3] = strings.TrimSuffix(f[3], "\\")
			}
			if prefix, err := netip.ParsePrefix(f[3]); err == nil {
				appendDetailAddr(iface(f[1]), prefix.Addr(), prefix.String())
			}
		}
	}
	for _, line := range netdev {
		name, rest, ok := strings.Cut(line, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 == nil && err2 == nil {
			n := iface(name)
			n.RxBytes, n.TxBytes = rx, tx
		}
	}
	return out
}

func appendDetailAddr(iface *core.NetInterfaceInfo, ip netip.Addr, text string) {
	collection := &iface.IPv4
	if ip.Unmap().Is6() {
		collection = &iface.IPv6
	}
	if !slices.Contains(*collection, text) {
		*collection = append(*collection, text)
	}
}

var ssProcessPattern = regexp.MustCompile(`\("([^"]+)",pid=(\d+)`)

func parseDetailPorts(lines []string) []core.ListeningPortInfo {
	var out []core.ListeningPortInfo
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		proto := strings.ToUpper(f[0])
		if proto != "TCP" && proto != "TCP6" && proto != "UDP" && proto != "UDP6" {
			continue
		}
		udp := strings.HasPrefix(proto, "UDP")
		var addr, process string
		var pid int
		// netstat's second column is the numeric receive queue. ss uses
		// LISTEN / UNCONN there and puts the local address one column later.
		if _, err := strconv.Atoi(f[1]); err == nil {
			if !udp && (len(f) < 6 || f[5] != "LISTEN") {
				continue
			}
			addr = f[3]
			if last := f[len(f)-1]; strings.Contains(last, "/") {
				p, cmd, _ := strings.Cut(last, "/")
				if n, err := strconv.Atoi(p); err == nil {
					pid, process = n, cmd
				}
			}
		} else {
			if (!udp && f[1] != "LISTEN") || (udp && f[1] != "UNCONN") {
				continue
			}
			addr = f[4]
			if m := ssProcessPattern.FindStringSubmatch(line); len(m) != 0 {
				process = m[1]
				pid, _ = strconv.Atoi(m[2])
			}
		}
		if host, port, ok := parseLocalPort(addr); ok {
			out = append(out, core.ListeningPortInfo{Proto: proto, LocalAddr: host, Port: port, Process: process, PID: pid})
		}
	}
	return out
}

func parseLocalPort(endpoint string) (string, int, bool) {
	i := strings.LastIndexByte(endpoint, ':')
	if i <= 0 {
		return "", 0, false
	}
	port, err := strconv.ParseUint(endpoint[i+1:], 10, 16)
	return strings.Trim(endpoint[:i], "[]"), int(port), err == nil && port != 0
}

var tcpStateNames = map[string]string{
	"01": "ESTABLISHED", "02": "SYN_SENT", "03": "SYN_RECV", "04": "FIN_WAIT_1",
	"05": "FIN_WAIT_2", "06": "TIME_WAIT", "07": "CLOSE", "08": "CLOSE_WAIT",
	"09": "LAST_ACK", "0A": "LISTEN", "0B": "CLOSING", "0C": "NEW_SYN_RECV",
}

func parseDetailTCP(lines []string) map[string]int {
	if len(lines) == 0 {
		return nil
	}
	out := make(map[string]int)
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if name := tcpStateNames[strings.ToUpper(f[0])]; name != "" {
			if count, err := strconv.Atoi(f[1]); err == nil && count >= 0 {
				out[name] += count
			}
		}
	}
	return out
}

func parseDetailProcesses(lines []string) []core.ProcessMetric {
	var processes []core.ProcessMetric
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		cpu, err2 := strconv.ParseFloat(f[2], 64)
		mem, err3 := strconv.ParseFloat(f[3], 64)
		if err1 == nil && err2 == nil && err3 == nil && pid > 0 && cpu >= 0 && !math.IsInf(cpu, 0) && mem >= 0 && mem <= 100 {
			processes = append(processes, core.ProcessMetric{PID: pid, User: f[1], CPUPct: cpu, MemPct: mem, Command: strings.Join(f[4:], " ")})
		}
	}
	return processes
}

func parseWindowsPorts(raw string) ([]core.ListeningPortInfo, map[string]int) {
	var ports []core.ListeningPortInfo
	states := make(map[string]int)
	for line := range strings.SplitSeq(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || (f[0] != "TCP" && f[0] != "UDP") {
			continue
		}
		proto := f[0]
		if proto == "TCP" {
			if len(f) < 5 {
				continue
			}
			state := strings.ToUpper(f[3])
			if state == "LISTENING" {
				state = "LISTEN"
			}
			states[state]++
			if state != "LISTEN" {
				continue
			}
		}
		if host, port, ok := parseLocalPort(f[1]); ok {
			pid, _ := strconv.Atoi(f[len(f)-1])
			ports = append(ports, core.ListeningPortInfo{Proto: proto, LocalAddr: host, Port: port, PID: pid})
		}
	}
	return ports, states
}

func parseWindowsTasks(raw string, totalMemory uint64) []core.ProcessMetric {
	var tasks []core.ProcessMetric
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(raw, "\ufeff")))
	reader.FieldsPerRecord, reader.ReuseRecord = -1, true
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(row) < 5 {
			continue
		}
		pid, err := strconv.Atoi(row[1])
		if err != nil || pid < 0 || row[0] == "" {
			continue
		}
		kb := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, row[4])
		kib, _ := strconv.ParseUint(kb, 10, 54)
		task := core.ProcessMetric{PID: pid, Command: row[0], MemBytes: kib * 1024}
		if totalMemory > 0 {
			task.MemPct = 100 * float64(task.MemBytes) / float64(totalMemory)
		}
		tasks = append(tasks, task)
	}
	slices.SortStableFunc(tasks, func(a, b core.ProcessMetric) int {
		if a.MemBytes > b.MemBytes {
			return -1
		}
		if a.MemBytes < b.MemBytes {
			return 1
		}
		return 0
	})
	return tasks
}

func parseDetailUsers(lines []string) []core.LoggedInUser {
	var users []core.LoggedInUser
	for _, line := range lines {
		when, from, hasFrom := strings.Cut(strings.TrimSpace(line), " (")
		f := strings.Fields(when)
		if len(f) < 4 {
			continue
		}
		user := core.LoggedInUser{User: f[0], TTY: f[1], LoginAt: strings.Join(f[2:], " ")}
		if hasFrom {
			user.From = strings.TrimSuffix(from, ")")
		}
		users = append(users, user)
	}
	return users
}

func detailEgressAddress(raw string, ipv4 bool) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err == nil && addr.Zone() == "" && addr.Is4() == ipv4 && !addr.Is4In6() && classifyRoute(addr).PublicIP != "" {
		return addr.String()
	}
	return ""
}

// CollectLocalDetail returns a bounded local sample. The dialog uses the
// progressive form to show native data before slower optional probes finish.
func CollectLocalDetail(ctx context.Context) core.ServerDetailSnapshot {
	ctx, cancel := context.WithTimeout(ctx, localDetailQuickTimeout)
	defer cancel()
	return CollectLocalDetailProgress(ctx, nil)
}

// CollectLocalDetailProgress publishes the native snapshot, then returns the
// enriched snapshot after bounded runtime, network and process queries.
func CollectLocalDetailProgress(ctx context.Context, publish func(core.ServerDetailSnapshot)) core.ServerDetailSnapshot {
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	base := collectLocalDetailBasics()
	if ctx.Err() != nil {
		return base
	}
	if publish != nil {
		publish(base)
	}
	return collectLocalDetailExtras(ctx, base, publish != nil)
}

func localDetailBasics(now time.Time) core.ServerDetailSnapshot {
	d := core.ServerDetailSnapshot{
		UpdatedAt: now.Unix(), Timezone: now.Format("MST (-0700)"),
		SystemTime: now.Format("2006-01-02 15:04:05 MST (-0700)"),
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return d
	}
	for _, iface := range ifaces {
		n := core.NetInterfaceInfo{Name: iface.Name, MAC: iface.HardwareAddr.String(), MTU: iface.MTU, State: "DOWN"}
		if iface.Flags&net.FlagUp != 0 {
			n.State = "UP"
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			switch a := addr.(type) {
			case *net.IPNet:
				if ip, ok := netip.AddrFromSlice(a.IP); ok {
					appendDetailAddr(&n, ip, a.String())
				}
			case *net.IPAddr:
				if ip, ok := netip.AddrFromSlice(a.IP); ok {
					appendDetailAddr(&n, ip, a.String())
				}
			}
		}
		d.Interfaces = append(d.Interfaces, n)
	}
	return d
}

type localEgressResult struct {
	ipv4 bool
	ip   string
}

func collectLocalEgress(ctx context.Context, ipv4 bool) localEgressResult {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	endpoint := "https://api6.ipify.org"
	if ipv4 {
		endpoint = "https://api.ipify.org"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return localEgressResult{ipv4: ipv4}
	}
	response, err := routeHTTPClient(nil).Do(req)
	if err != nil {
		return localEgressResult{ipv4: ipv4}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return localEgressResult{ipv4: ipv4}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 96))
	if err != nil {
		return localEgressResult{ipv4: ipv4}
	}
	return localEgressResult{ipv4: ipv4, ip: detailEgressAddress(string(raw), ipv4)}
}

func (r localEgressResult) apply(d *core.ServerDetailSnapshot) {
	if r.ipv4 {
		d.EgressIPv4 = r.ip
	} else {
		d.EgressIPv6 = r.ip
	}
}
