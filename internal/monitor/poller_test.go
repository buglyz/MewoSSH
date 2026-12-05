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
