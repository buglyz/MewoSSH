package audit

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockAuditFile(f *os.File, exclusive bool) error {
	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	// All readers and writers contend on byte zero, even on an empty file.
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}
