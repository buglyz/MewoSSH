//go:build windows

package monitor

import (
	"context"
	"strconv"
	"time"
	"unsafe"

	"mewossh/internal/core"

	"golang.org/x/sys/windows"
)

type windowsProcessSample struct {
	pid        int
	start, cpu int64
	working    uint64
	name       string
}

// Copy the fields we need while the variable-sized system buffer (including
// the NTUnicodeString data) is live. No external tasklist process is needed.
func windowsProcessSnapshot() ([]windowsProcessSample, error) {
	for size := uint32(1 << 20); size <= 64<<20; {
		buf := make([]byte, size)
		var used uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &used)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH {
			size = max(size*2, used+64*1024)
			continue
		}
		if err != nil {
			return nil, err
		}
		var items []windowsProcessSample
		for off := uint32(0); off < used && used <= size; {
			if used-off < uint32(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})) {
				return nil, ErrProcessUnavailable
			}
			info := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
			if info.UniqueProcessID != 0 {
				items = append(items, windowsProcessSample{int(info.UniqueProcessID), info.CreateTime, info.KernelTime + info.UserTime,
					uint64(info.WorkingSetSize), info.ImageName.String()})
			}
			if info.NextEntryOffset == 0 {
				return items, nil
			}
			if info.NextEntryOffset > used-off {
				return nil, ErrProcessUnavailable
			}
			off += info.NextEntryOffset
		}
		return nil, ErrProcessUnavailable
	}
	return nil, ErrProcessUnavailable
}

func windowsProcessUser(pid int, cache map[string]string) string {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	var token windows.Token
	if windows.OpenProcessToken(handle, windows.TOKEN_QUERY, &token) != nil {
		return ""
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return ""
	}
	sid := user.User.Sid
	key := sid.String()
	if name, ok := cache[key]; ok {
		return name
	}
	name, _, _, _ := sid.LookupAccount("")
	cache[key] = name
	return name
}

func listLocalProcesses(ctx context.Context) (ProcessList, error) {
	base, err := windowsProcessSnapshot()
	if err != nil {
		return ProcessList{}, err
	}
	started := time.Now()
	prev := make(map[int]windowsProcessSample, len(base))
	for _, s := range base {
		prev[s.pid] = s
	}
	select {
	case <-ctx.Done():
		return ProcessList{}, ctx.Err()
	case <-time.After(300 * time.Millisecond):
	}
	current, err := windowsProcessSnapshot()
	if err != nil {
		return ProcessList{}, err
	}
	// Windows CPU times count 100 ns ticks; scale them to the whole host.
	ticks := time.Since(started).Seconds() * 1e7 * float64(max(1, windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)))
	mem, _ := windowsDetailMemory()
	users := map[string]string{}
	out := ProcessList{Items: make([]Process, 0, len(current))}
	for _, s := range current {
		if ctx.Err() != nil {
			return ProcessList{}, ctx.Err()
		}
		item := Process{ProcessMetric: core.ProcessMetric{PID: s.pid, Command: s.name, MemBytes: s.working, User: windowsProcessUser(s.pid, users)}}
		if s.start > 0 {
			item.Start = strconv.FormatInt(s.start, 10)
		}
		if b, ok := prev[s.pid]; ok && b.start == s.start && s.cpu >= b.cpu {
			item.CPUPct = min(100, 100*float64(s.cpu-b.cpu)/ticks)
		} else {
			item.CPUUnknown = true
		}
		if mem.ullTotalPhys > 0 {
			item.MemPct = 100 * float64(s.working) / float64(mem.ullTotalPhys)
		} else {
			item.MemoryUnknown = true
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

var procIsProcessCritical = modKernel32.NewProc("IsProcessCritical")

func endLocalProcess(ctx context.Context, p Process) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(p.PID))
	if err == windows.ERROR_INVALID_PARAMETER {
		return ErrProcessChanged
	}
	if err != nil {
		return ErrProcessDenied
	}
	defer windows.CloseHandle(h)
	// Check identity and terminate through the very same handle, even if
	// the OS assigns this PID to a new process during confirmation.
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return ErrProcessDenied
	}
	start := uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	if strconv.FormatUint(start, 10) != p.Start {
		return ErrProcessChanged
	}
	var critical int32
	if err := procIsProcessCritical.Find(); err != nil {
		return ErrProcessDenied
	}
	ok, _, _ := procIsProcessCritical.Call(uintptr(h), uintptr(unsafe.Pointer(&critical)))
	if ok == 0 || critical != 0 {
		return ErrProcessDenied
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if windows.TerminateProcess(h, 1) != nil {
		return ErrProcessDenied
	}
	if r, err := windows.WaitForSingleObject(h, 1000); err != nil || r != windows.WAIT_OBJECT_0 {
		return ErrProcessPending
	}
	return nil
}
