//go:build !windows

package monitor

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"mewossh/internal/core"
)

// CollectLocal samples POSIX local host metrics and system info for non-Windows builds.
func CollectLocal(st *SampleState) core.HostMetricsSnapshot {
	now := time.Now()
	cmd := exec.Command("sh", "-c", probeCommand(st))
	if out, err := cmd.CombinedOutput(); err == nil && len(out) > 0 {
		snap := ParseProbeOutput(string(out), st, now)
		if snap.CPUCores == 0 {
			snap.CPUCores = runtime.NumCPU()
		}
		if snap.Hostname == "" {
			snap.Hostname, _ = os.Hostname()
		}
		return snap
	}

	hn, _ := os.Hostname()
	return core.HostMetricsSnapshot{
		Hostname:  hn,
		PrettyOS:  strings.Title(runtime.GOOS),
		OSRelease: runtime.GOOS,
		Arch:      runtime.GOARCH,
		CPUCores:  runtime.NumCPU(),
		UpdatedAt: now.Unix(),
	}
}
