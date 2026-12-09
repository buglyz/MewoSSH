//go:build windows

package monitor

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"mewossh/internal/core"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const localDetailQuickTimeout = 140 * time.Millisecond

var procLocalProcessorInfo = modKernel32.NewProc("GetLogicalProcessorInformationEx")

func collectLocalDetailBasics() core.ServerDetailSnapshot {
	d := localDetailBasics(time.Now())
	if mem, ok := windowsDetailMemory(); ok {
		d.MemAvailableBytes, d.HasMemAvailable = mem.ullAvailPhys, true
	}
	d.CPUPhysicalCores = windowsPhysicalCores()
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		if mhz, _, err := key.GetIntegerValue("~MHz"); err == nil && mhz > 0 {
			d.CPUMHz = fmt.Sprintf("%d MHz", mhz)
		}
		_ = key.Close()
	}
	windowsDetailRoutes(&d)
	return d
}

func windowsDetailMemory() (memoryStatusEx, bool) {
	var mem memoryStatusEx
	mem.dwLength = uint32(unsafe.Sizeof(mem))
	ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem)))
	return mem, ok != 0
}

func windowsPhysicalCores() int {
	if procLocalProcessorInfo.Find() != nil {
		return 0
	}
	const relationProcessorCore = 0
	var size uint32
	_, _, _ = procLocalProcessorInfo.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&size)))
	if size < 8 {
		return 0
	}
	buf := make([]byte, size)
	ok, _, _ := procLocalProcessorInfo.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return 0
	}
	cores := 0
	for records := buf[:size]; len(records) >= 8; {
		length := int(binary.LittleEndian.Uint32(records[4:]))
		if length < 8 || length > len(records) {
			break
		}
		if binary.LittleEndian.Uint32(records) == relationProcessorCore {
			cores++
		}
		records = records[length:]
	}
	return cores
}

func windowsDetailRoutes(d *core.ServerDetailSnapshot) {
	size := uint32(15 << 10)
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_UNICAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_ANYCAST
	get := func(buf []byte) (*windows.IpAdapterAddresses, error) {
		root := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		return root, windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, root, &size)
	}
	root, err := get(make([]byte, size))
	if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
		root, err = get(make([]byte, size))
	}
	if err != nil {
		return
	}
	var gw4, gw6 string
	var metric4, metric6 uint32
	for a := root; a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for dns := a.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			if ip := dns.Address.IP(); ip != nil && !slices.Contains(d.DNSServers, ip.String()) {
				d.DNSServers = append(d.DNSServers, ip.String())
			}
		}
		for gateway := a.FirstGatewayAddress; gateway != nil; gateway = gateway.Next {
			if ip := gateway.Address.IP(); ip != nil {
				if ip.To4() != nil {
					if gw4 == "" || a.Ipv4Metric < metric4 {
						gw4, metric4 = ip.String(), a.Ipv4Metric
					}
				} else if gw6 == "" || a.Ipv6Metric < metric6 {
					gw6, metric6 = ip.String(), a.Ipv6Metric
				}
			}
		}
	}
	d.DefaultGateway = firstRoutePart(gw4, gw6)
}

func collectLocalDetailExtras(ctx context.Context, d core.ServerDetailSnapshot, includeEgress bool) core.ServerDetailSnapshot {
	var processes []core.ProcessMetric
	commands := []struct{ name, exe, arg string }{
		{"Go", "go", "version"}, {"Node.js", "node", "--version"}, {"Python", "python", "--version"},
		{"Docker", "docker", "--version"}, {"Git", "git", "--version"}, {"PowerShell", "pwsh", "--version"},
	}
	n := 2 + len(commands)
	if includeEgress {
		n += 2
	}
	ready := make(chan func(*core.ServerDetailSnapshot), n)
	go func() {
		output, err := windowsSystemDetailCommand(ctx, "netstat.exe", "-ano")
		ready <- func(d *core.ServerDetailSnapshot) {
			if err == nil {
				d.ListeningPorts, d.TCPStates = parseWindowsPorts(output)
			}
		}
	}()
	go func() {
		output, err := windowsSystemDetailCommand(ctx, "tasklist.exe", "/FO", "CSV", "/NH")
		ready <- func(d *core.ServerDetailSnapshot) {
			if err == nil {
				mem, _ := windowsDetailMemory()
				processes = parseWindowsTasks(output, mem.ullTotalPhys)
				d.TotalProcesses = len(processes)
				d.TopMemory = processes[:min(15, len(processes))]
			}
		}
	}()
	for _, runtime := range commands {
		go func() {
			var version string
			if path, err := exec.LookPath(runtime.exe); err == nil && !strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/microsoft/windowsapps/") {
				if out, err := windowsDetailCommand(ctx, time.Second, path, runtime.arg); err == nil {
					version = firstLine(out)
				}
			}
			ready <- func(d *core.ServerDetailSnapshot) {
				if version != "" {
					d.Runtimes = append(d.Runtimes, core.RuntimeVersionInfo{Name: runtime.name, Version: version})
				}
			}
		}()
	}
	if includeEgress {
		for _, ipv4 := range []bool{true, false} {
			go func() {
				ready <- collectLocalEgress(ctx, ipv4).apply
			}()
		}
	}
probes:
	for range n {
		select {
		case apply := <-ready:
			apply(&d)
		case <-ctx.Done():
			break probes
		}
	}
	pidNames := make(map[int]string, len(processes))
	for _, task := range processes {
		pidNames[task.PID] = task.Command
	}
	for i := range d.ListeningPorts {
		d.ListeningPorts[i].Process = pidNames[d.ListeningPorts[i].PID]
	}
	slices.SortFunc(d.Runtimes, func(a, b core.RuntimeVersionInfo) int { return strings.Compare(a.Name, b.Name) })
	return d
}

func windowsSystemDetailCommand(ctx context.Context, name string, args ...string) (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return windowsDetailCommand(ctx, 2*time.Second, filepath.Join(dir, name), args...)
}

func windowsDetailCommand(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = 45 * time.Millisecond
	output, err := cmd.Output()
	if err == nil && !utf8.Valid(output) {
		wide := make([]uint16, len(output))
		if n, err := windows.MultiByteToWideChar(windows.GetACP(), 0, &output[0], int32(len(output)), &wide[0], int32(len(wide))); err == nil {
			return windows.UTF16ToString(wide[:n]), nil
		}
	}
	return string(output), err
}
