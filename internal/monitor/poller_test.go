package monitor

import (
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
)

func TestTelemetryDistinguishesMissingAndZero(t *testing.T) {
	probe := func(stat, load, network string) string {
		return strings.Join([]string{
			"Linux 6.0 x86_64", "100 100", load, stat, "MemTotal: 1024 kB\nMemAvailable: 512 kB", network,
			"/dev/sda 1024 512 512 50% /", "", "remote", "Linux", "2", "",
		}, "---MEWO_SEC---")
	}
	net := "eth0: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0"
	t0 := time.Unix(100, 0)
	var st SampleState
	initial := ParseProbeOutput(probe("cpu 100 0 0 900 0 0 0 0 20 0", "0.00 0.00 0.00", net), &st, t0)
	if initial.CPUAvailable || initial.NetRateReady || !initial.LoadAvailable || !initial.NetAvailable {
		t.Fatalf("first probe should expose totals and load without claiming interval data: %+v", initial)
	}
	idle := ParseProbeOutput(probe("cpu 100 0 0 1000 0 0 0 0 20 0", "0.00 0.00 0.00", net), &st, t0.Add(time.Second))
	if !idle.CPUAvailable || idle.CPUPercent != 0 || !idle.NetRateReady || idle.NetRxBps != 0 || idle.NetTxBps != 0 {
		t.Fatalf("known zero is a valid reading: %+v", idle)
	}
	missing := ParseProbeOutput(probe("", "", ""), &st, t0.Add(2*time.Second))
	if missing.CPUAvailable || missing.NetAvailable || missing.NetRateReady || missing.LoadAvailable {
		t.Fatalf("empty sources must render as missing: %+v", missing)
	}
	recovered := ParseProbeOutput(probe("cpu 110 0 0 1000 0 0 0 0 30 0", "1.00 0.00 0.00", net), &st, t0.Add(3*time.Second))
	if recovered.NetRateReady {
		t.Fatal("network rate must wait for an uninterrupted pair of readings")
	}
}

func TestNetworkCounterResetDoesNotUnderflow(t *testing.T) {
	t0 := time.Unix(100, 0)
	st := SampleState{PrevTime: t0, PrevNetRx: 1024, PrevNetTx: 2048}
	snap := core.HostMetricsSnapshot{NetAvailable: true}
	applyNetworkCounters(&snap, &st, t0.Add(time.Second), 10, 20)
	if snap.NetRateReady || snap.NetRxTotal != 10 || snap.NetTxTotal != 20 {
		t.Fatalf("reset counters must still expose their totals: %+v", snap)
	}
	snap = core.HostMetricsSnapshot{NetAvailable: true}
	applyNetworkCounters(&snap, &st, t0.Add(3*time.Second), 110, 420)
	if !snap.NetRateReady || snap.NetRxBps != 50 || snap.NetTxBps != 200 {
		t.Fatalf("counter deltas resumed with a new baseline: %+v", snap)
	}
}

func TestHardwareProbeCPUModels(t *testing.T) {
	tests := []struct {
		name, output, model, cores, ids, device string
	}{
		{
			name:   "Linux x86 keeps the full model and removes duplicates",
			output: "cpu-model\tAMD EPYC 9R14\ncpu-model\tAMD EPYC 9R14\nsystem-vendor\tQEMU\nsystem-model\tStandard PC",
			model:  "AMD EPYC 9R14", device: "QEMU Standard PC",
		},
		{
			name:   "OCI-style ARM identifies the core without inventing the processor SKU",
			output: "cpu-model\tAArch64 Processor rev 1 (aarch64)\ncpu-part\t0x41 0xd0c\ncpu-part\t0x41 0xd0c\nsystem-vendor\tOracleCloud\nsystem-model\tVirtual Machine",
			cores:  "Arm Neoverse-N1", device: "OracleCloud Virtual Machine",
		},
		{
			name:   "mixed ARM cores and non-Arm implementer never alias",
			output: "cpu-part\t0x41 0xd05\ncpu-part\t0x41 0xd0b\ncpu-part\t0x7f 0xd0b\ncpu-part\t0x7f nonsense\nsystem-model\tTo be filled by O.E.M.\ndevice-model\tGeneric arm64 board",
			cores:  "Arm Cortex-A55 / Arm Cortex-A76", ids: "0x7f:0xd0b", device: "Generic arm64 board",
		},
		{
			name:   "minimal host may not report a model",
			output: "cpu-model\tUnknown\nsystem-model\tDefault string\nsystem-vendor\tTo be filled by O.E.M.",
		},
		{
			name:   "Darwin keeps cpu brand and hardware identifier",
			output: "cpu-model\tApple M3 Pro\ndevice-model\tMac15,6", model: "Apple M3 Pro", device: "Mac15,6",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseHostHardware(tt.output)
			want := hostHardware{model: tt.model, coreModels: tt.cores, identifiers: tt.ids, system: tt.device}
			if got != want {
				t.Fatalf("parsed hardware %+v, want %+v", got, want)
			}
		})
	}
}

func TestHardwareProbeReusesStaticIdentityWithoutHidingLiveValues(t *testing.T) {
	source := func(cores, uptime string) string {
		return strings.Join([]string{"Linux 6.8 aarch64", uptime, "", "", "", "", "", "", "fixture", "Ubuntu", cores}, "---MEWO_SEC---")
	}
	var st SampleState
	if probeCommand(&st) == probeScript {
		t.Fatal("first probe must request hardware")
	}
	first := ParseProbeOutput(source("4", "12")+"---MEWO_SEC---cpu-part\t0x41 0xd0c", &st, time.Unix(100, 0))
	if first.CPUCoreModels != "Arm Neoverse-N1" || first.CPUCores != 4 {
		t.Fatalf("first hardware sample: %+v", first)
	}
	if probeCommand(&st) != probeScript {
		t.Fatal("later samples should not reread static hardware fields")
	}
	later := ParseProbeOutput(source("6", "15"), &st, time.Unix(103, 0))
	if later.CPUCoreModels != first.CPUCoreModels || later.CPUCores != 6 || later.UptimeSec != 15 {
		t.Fatalf("later sample must keep hardware and update live fields: %+v", later)
	}
}

func TestTopLevelSamplesLeaveServerDetailToOnDemandProbe(t *testing.T) {
	st := &SampleState{}
	for _, command := range []string{probeCommand(st), probeScript} {
		for _, expensive := range []string{detailMarker, "ss -tulnp", "docker ps", "netstat", "api.ipify.org", "lsblk", "systemctl"} {
			if strings.Contains(command, expensive) {
				t.Errorf("background probe contains on-demand work: %s", expensive)
			}
		}
	}
	got := ParseProbeOutput("Linux 6.8.1 x86_64", st, time.Unix(100, 0))
	if got.Detail != nil || got.Route.Purity != nil {
		t.Fatal("a vitals sample should not attach rich detail or do public IP lookups")
	}
	probe := strings.Join([]string{"", "", "", "", "", "", "/dev/vdb 1000 100 900 10% /var/space dir"}, "---MEWO_SEC---")
	got = ParseProbeOutput(probe, st, time.Unix(101, 0))
	if len(got.Disks) != 1 || got.Disks[0].Mount != "/var/space dir" {
		t.Fatalf("capacity and inode data must join on the full mount path: %+v", got.Disks)
	}
}
