//go:build windows

package monitor

import (
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestCollectLocalUsesWindowsHardware(t *testing.T) {
	got := CollectLocal(nil)
	if n := windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS); n > 0 && got.CPUCores != int(n) {
		t.Fatalf("logical processors: got %d, want %d", got.CPUCores, n)
	}
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		defer key.Close()
		if value, _, err := key.GetStringValue("ProcessorNameString"); err == nil && got.CPUModel != cleanHardwareValue(value) {
			t.Fatalf("CPU model: got %q, want %q", got.CPUModel, cleanHardwareValue(value))
		}
	}
}
