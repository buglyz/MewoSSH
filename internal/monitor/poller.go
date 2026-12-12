package monitor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

const liveProbe = `uname -srm 2>/dev/null; echo "---MEWO_SEC---"; ` +
	`cat /proc/uptime 2>/dev/null; echo "---MEWO_SEC---"; ` +
	`cat /proc/loadavg 2>/dev/null; echo "---MEWO_SEC---"; ` +
	`head -n 1 /proc/stat 2>/dev/null; echo "---MEWO_SEC---"; ` +
	`cat /proc/meminfo 2>/dev/null; echo "---MEWO_SEC---"; ` +
	`cat /proc/net/dev 2>/dev/null; echo "---MEWO_SEC---"; `
const storageProbe = `df -Pk 2>/dev/null | head -n 12; echo "---MEWO_SEC---"; ` +
	`ps -eo pid,user,pcpu,pmem,comm 2>/dev/null | head -n 10; echo "---MEWO_SEC---"; `
const identityProbe = `(hostname 2>/dev/null || uname -n 2>/dev/null); echo "---MEWO_SEC---"; ` +
	`((. /etc/os-release 2>/dev/null && printf '%s\n' "${PRETTY_NAME:-$NAME}") || sw_vers -productName 2>/dev/null || uname -s 2>/dev/null); echo "---MEWO_SEC---"; ` +
	`(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null) | head -n 1`
const probeScript = liveProbe + storageProbe + identityProbe

type SampleState struct {
	PrevCPUTotal uint64
	PrevCPUIdle  uint64
	PrevNetRx    uint64
	PrevNetTx    uint64
	PrevTime     time.Time
	Failures     int
	Unsupported  bool
	hardware     *hostHardware
	lastStorage  time.Time
	savedStorage core.HostMetricsSnapshot
}

// RefreshSlowFields includes storage, identity and process samples in the next probe.
func (st *SampleState) RefreshSlowFields() { st.lastStorage = time.Time{} }

// CollectOnce runs one agentless POSIX command. Static hardware fields are read once per session.
// After 2 consecutive failures on restricted shells/appliances, it silently degrades to Unsupported.
func CollectOnce(ctx context.Context, client *gossh.Client, st *SampleState) (core.HostMetricsSnapshot, error) {
	if st != nil && st.Unsupported {
		return core.HostMetricsSnapshot{Unsupported: true}, nil
	}
	sess, err := client.NewSession()
	if err != nil {
		return core.HostMetricsSnapshot{}, err
	}
	defer sess.Close()

	done := make(chan struct{})
	var raw []byte
	var runErr error
	command := probeCommand(st)
	fast := st != nil && time.Since(st.lastStorage) < 18*time.Second
	if fast {
		command = liveProbe
	}
	go func() {
		raw, runErr = sess.CombinedOutput(command)
		close(done)
	}()

	select {
	case <-ctx.Done():
		_ = sess.Close()
		return core.HostMetricsSnapshot{}, ctx.Err()
	case <-done:
	}

	if runErr != nil {
		if st != nil {
			st.Failures++
			if st.Failures >= 2 {
				st.Unsupported = true
				return core.HostMetricsSnapshot{Unsupported: true}, nil
			}
		}
		return core.HostMetricsSnapshot{}, runErr
	}

	snap := ParseProbeOutput(string(raw), st, time.Now())
	if st != nil {
		if fast {
			cached := &st.savedStorage
			snap.DiskMount, snap.DiskUsedBytes, snap.DiskTotalBytes, snap.DiskUsedPct = cached.DiskMount, cached.DiskUsedBytes, cached.DiskTotalBytes, cached.DiskUsedPct
			snap.Disks, snap.Processes = cached.Disks, cached.Processes
			snap.Hostname, snap.PrettyOS, snap.CPUCores = cached.Hostname, cached.PrettyOS, cached.CPUCores
		} else if snap.MemTotalBytes != 0 || snap.OSRelease != "" {
			st.savedStorage = snap
			st.lastStorage = time.Now()
		}
	}
	if snap.MemTotalBytes == 0 && snap.OSRelease == "" && st != nil {
		st.Failures++
		if st.Failures >= 2 {
			st.Unsupported = true
			snap.Unsupported = true
		}
	} else if st != nil {
		st.Failures = 0
	}
	return snap, nil
}

// ParseProbeOutput parses the "---MEWO_SEC---" delimited POSIX probe output in pure Go memory.
func ParseProbeOutput(output string, st *SampleState, now time.Time) core.HostMetricsSnapshot {
	secs := strings.Split(output, "---MEWO_SEC---")
	get := func(i int) string {
		if i < len(secs) {
			return strings.TrimSpace(secs[i])
		}
		return ""
	}

	var snap core.HostMetricsSnapshot
	snap.UpdatedAt = now.Unix()

	// Kernel & Arch from uname -srm
	unameFields := strings.Fields(get(0))
	if len(unameFields) >= 3 {
		snap.Arch = unameFields[len(unameFields)-1]
		snap.OSRelease = strings.Join(unameFields[:len(unameFields)-1], " ")
	} else {
		snap.OSRelease = get(0)
	}

	// Uptime
	if upFields := strings.Fields(get(1)); len(upFields) > 0 {
		if f, err := strconv.ParseFloat(upFields[0], 64); err == nil {
			snap.UptimeSec = int64(f)
		}
	}

	// Loadavg
	if lf := strings.Fields(get(2)); len(lf) >= 3 {
		var e1, e2, e3 error
		snap.Load1, e1 = strconv.ParseFloat(lf[0], 64)
		snap.Load5, e2 = strconv.ParseFloat(lf[1], 64)
		snap.Load15, e3 = strconv.ParseFloat(lf[2], 64)
		snap.LoadAvailable = e1 == nil && e2 == nil && e3 == nil
	}

	// CPU delta from /proc/stat: cpu user nice system idle iowait irq softirq steal
	if cf := strings.Fields(get(3)); len(cf) >= 5 && cf[0] == "cpu" {
		var total, idle uint64
		for i := 1; i < min(len(cf), 9); i++ {
			v, _ := strconv.ParseUint(cf[i], 10, 64)
			total += v
			if i == 4 || i == 5 { // idle + iowait
				idle += v
			}
		}
		if st != nil && st.PrevCPUTotal > 0 && total > st.PrevCPUTotal && idle >= st.PrevCPUIdle {
			dTotal := float64(total - st.PrevCPUTotal)
			dIdle := float64(idle - st.PrevCPUIdle)
			if dTotal > 0 {
				snap.CPUPercent = max(0, min(100, (1.0-dIdle/dTotal)*100.0))
				snap.CPUAvailable = true
			}
		}
		if st != nil {
			st.PrevCPUTotal = total
			st.PrevCPUIdle = idle
		}
	}

	// Memory & Swap from /proc/meminfo
	var memTotalKB, memAvailKB, memFreeKB, buffersKB, cachedKB uint64
	var haveMemAvail bool
	var swapTotalKB, swapFreeKB uint64
	for _, line := range strings.Split(get(4), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		val, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(f[0], ":") {
		case "MemTotal":
			memTotalKB = val
		case "MemAvailable":
			memAvailKB = val
			haveMemAvail = true
		case "MemFree":
			memFreeKB = val
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		case "SwapTotal":
			swapTotalKB = val
		case "SwapFree":
			swapFreeKB = val
		}
	}
	if memTotalKB > 0 {
		if !haveMemAvail {
			memAvailKB = memFreeKB + buffersKB + cachedKB
		}
		snap.MemTotalBytes = memTotalKB * 1024
		if memTotalKB > memAvailKB {
			snap.MemUsedBytes = (memTotalKB - memAvailKB) * 1024
		}
	}
	if swapTotalKB > 0 {
		snap.SwapTotalBytes = swapTotalKB * 1024
		if swapTotalKB > swapFreeKB {
			snap.SwapUsedBytes = (swapTotalKB - swapFreeKB) * 1024
		}
	}

	// Network interface delta from /proc/net/dev
	var rxSum, txSum uint64
	for _, line := range strings.Split(get(5), "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		iface := strings.TrimSpace(line[:idx])
		if iface == "lo" {
			continue
		}
		f := strings.Fields(line[idx+1:])
		if len(f) >= 9 {
			rx, rxErr := strconv.ParseUint(f[0], 10, 64)
			tx, txErr := strconv.ParseUint(f[8], 10, 64)
			if rxErr != nil || txErr != nil {
				continue
			}
			snap.NetAvailable = true
			rxSum += rx
			txSum += tx
			if snap.NetInterface == "" {
				snap.NetInterface = iface
			}
		}
	}
	applyNetworkCounters(&snap, st, now, rxSum, txSum)

	// Disk mounts from df -Pk
	for _, line := range strings.Split(get(6), "\n") {
		df := strings.Fields(line)
		if len(df) < 6 || strings.EqualFold(df[0], "Filesystem") || strings.HasPrefix(df[0], "map") {
			continue
		}
		fsName := df[0]
		mount := strings.Join(df[5:], " ")
		if isVirtualFS(fsName, mount) {
			continue
		}
		totalKB, err1 := strconv.ParseUint(df[1], 10, 64)
		usedKB, err2 := strconv.ParseUint(df[2], 10, 64)
		if err1 != nil || err2 != nil || totalKB == 0 {
			continue
		}
		pctStr := strings.TrimSuffix(df[4], "%")
		pct, _ := strconv.ParseFloat(pctStr, 64)
		if pct == 0 && usedKB > 0 {
			pct = float64(usedKB) / float64(totalKB) * 100.0
		}
		mnt := core.DiskMountSnapshot{
			Mount:      mount,
			Filesystem: fsName,
			UsedBytes:  usedKB * 1024,
			TotalBytes: totalKB * 1024,
			UsedPct:    pct,
		}
		if len(snap.Disks) < 6 {
			snap.Disks = append(snap.Disks, mnt)
		}
		if snap.DiskMount == "" || mnt.Mount == "/" {
			snap.DiskMount = mnt.Mount
			snap.DiskUsedBytes = mnt.UsedBytes
			snap.DiskTotalBytes = mnt.TotalBytes
			snap.DiskUsedPct = mnt.UsedPct
		}
	}

	// Processes from ps -eo pid,user,pcpu,pmem,comm
	for i, line := range strings.Split(get(7), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		if i == 0 && strings.EqualFold(f[0], "PID") {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		cpuPct, _ := strconv.ParseFloat(f[2], 64)
		memPct, _ := strconv.ParseFloat(f[3], 64)
		snap.Processes = append(snap.Processes, core.ProcessSnapshot{
			PID:     pid,
			User:    f[1],
			CPUPct:  cpuPct,
			MemPct:  memPct,
			Command: strings.Join(f[4:], " "),
		})
	}

	// Static server identity fields
	snap.Hostname = firstLine(get(8))
	snap.PrettyOS = strings.Trim(firstLine(get(9)), `"'`)
	if cores, err := strconv.Atoi(firstLine(get(10))); err == nil && cores > 0 {
		snap.CPUCores = cores
	}
	var hw hostHardware
	if len(secs) > 11 {
		hw = parseHostHardware(get(11))
		if st != nil {
			st.hardware = &hw
		}
	} else if st != nil && st.hardware != nil {
		hw = *st.hardware
	}
	hw.apply(&snap)

	return snap
}

func applyNetworkCounters(snap *core.HostMetricsSnapshot, st *SampleState, now time.Time, rx, tx uint64) {
	if !snap.NetAvailable {
		if st != nil {
			st.PrevTime = time.Time{}
		}
		return
	}
	snap.NetRxTotal, snap.NetTxTotal = rx, tx
	if st == nil {
		return
	}
	if !st.PrevTime.IsZero() && now.After(st.PrevTime) && rx >= st.PrevNetRx && tx >= st.PrevNetTx {
		dt := now.Sub(st.PrevTime).Seconds()
		snap.NetRxBps = uint64(float64(rx-st.PrevNetRx) / dt)
		snap.NetTxBps = uint64(float64(tx-st.PrevNetTx) / dt)
		snap.NetRateReady = true
	}
	st.PrevNetRx, st.PrevNetTx, st.PrevTime = rx, tx, now
}

func isVirtualFS(fsName, mount string) bool {
	lower := strings.ToLower(fsName)
	for _, p := range []string{"tmpfs", "devtmpfs", "squashfs", "overlay", "udev", "efivarfs", "cgroup", "proc", "sysfs", "nsfs", "shm"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return strings.HasPrefix(mount, "/snap/") || strings.HasPrefix(mount, "/run") || strings.HasPrefix(mount, "/dev") || strings.HasPrefix(mount, "/sys") || strings.HasPrefix(mount, "/proc")
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}

// FormatUptime formats seconds into a concise human-readable Chinese duration string.
func FormatUptime(sec int64) string {
	if sec <= 0 {
		return "--"
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	}
	return fmt.Sprintf("%d 分钟", max(1, mins))
}
