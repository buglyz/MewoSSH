package main

import (
	"log"
	"os"
	"runtime/debug"
	"time"

	"mewossh/internal/ui/workspace"

	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

// The working set includes code and shared DirectWrite / GPU driver pages,
// not just the Go heap. Allow for scrollback and glyphs per extra terminal.
const (
	singleTerminalWS = 68 << 20
	extraTerminalWS  = 24 << 20
)

// A zero budget lets Windows manage residency during memory-intensive work.
func desktopBudget(c *workspace.Controller) (terminals int, budget uintptr) {
	unrestricted := c.VaultBusy || c.BackupModal.Busy ||
		c.ImportingKeyBusy || c.KeyModal.Busy || c.SyncSettings.BusyUnlock || c.SyncSettings.Syncing
	for _, tab := range c.Sessions {
		if tab.State == workspace.SessionConnected {
			terminals += max(1, tab.RootPane.LeafCount())
		}
		editing := tab.Editor != nil && (c.StageMode == 2 || tab.Editor.Saving)
		if tab.State == workspace.SessionConnecting || tab.EditorLoading || editing {
			unrestricted = true
		}
	}
	if unrestricted {
		return terminals, 0
	}
	return terminals, singleTerminalWS + uintptr(max(0, terminals-1))*extraTerminalWS
}

type workingSet struct {
	minimum, maximum uintptr
	flags            uint32
	applied          uintptr
}

func (ws workingSet) limits(budget uintptr) (uintptr, uint32, bool) {
	if budget == ws.applied || ws.maximum == 0 || ws.flags&windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE != 0 {
		return 0, 0, false // No query result, or the host already enforces a hard limit.
	}
	if budget == 0 {
		// The default soft maximum may be tiny. Disable the hard ceiling
		// without evicting the working set just as a heavy task begins.
		return max(ws.maximum, ws.applied), ws.flags, true
	}
	if budget <= ws.minimum {
		return 0, 0, false
	}
	flags := ws.flags&^windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE | windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE
	return budget, flags, true
}

func (ws *workingSet) update(budget uintptr) {
	maximum, flags, change := ws.limits(budget)
	if !change {
		return
	}
	if err := windows.SetProcessWorkingSetSizeEx(windows.CurrentProcess(), ws.minimum, maximum, flags); err != nil {
		log.Printf("MewoSSH: set desktop working set: %v", err)
		ws.maximum = 0 // Avoid retrying a denied request every frame.
		return
	}
	ws.applied = budget
}

func desktopContent(c *workspace.Controller) *ui.Content {
	// Leave explicit runtime tuning and CLI/MCP processes alone.
	if _, set := os.LookupEnv("GOGC"); !set {
		debug.SetGCPercent(55)
	}
	var ws workingSet
	windows.GetProcessWorkingSetSizeEx(windows.CurrentProcess(), &ws.minimum, &ws.maximum, &ws.flags)
	// Hidden launches may not paint a frame until the window is shown.
	// Apply the normal hub budget before allocating the native surface.
	_, initialBudget := desktopBudget(c)
	ws.update(initialBudget)

	// Observe pane lifetimes on the main thread, including reconnects. A burst
	// of closes gets one collection after the old view has been unmounted.
	var previous int
	var release *time.Timer
	return ui.View(func(u *ui.Context) {
		c.View(u)
		count, budget := desktopBudget(c)
		ws.update(budget)
		if count < previous {
			if release != nil {
				release.Stop()
			}
			release = time.AfterFunc(time.Second, debug.FreeOSMemory)
		}
		previous = count
	})
}
