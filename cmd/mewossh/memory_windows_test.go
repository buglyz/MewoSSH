package main

import (
	"testing"

	"mewossh/internal/ui/workspace"

	"golang.org/x/sys/windows"
)

func TestDesktopBudgetFollowsTerminalLifetime(t *testing.T) {
	c := &workspace.Controller{}
	check := func(phase string, wantCount int, wantBudget uintptr) {
		t.Helper()
		if n, budget := desktopBudget(c); n != wantCount || budget != wantBudget {
			t.Fatalf("%s: terminals=%d WS=%d, want %d/%d", phase, n, budget, wantCount, wantBudget)
		}
	}
	c.Splash.Active = true
	check("startup", 0, 68<<20)
	c.Splash.Active = false
	check("hub", 0, 68<<20)
	tab := &workspace.SessionTab{State: workspace.SessionConnecting}
	c.Sessions = []*workspace.SessionTab{tab}
	check("authenticating", 0, 0)
	tab.State = workspace.SessionConnected
	check("single SSH", 1, 68<<20)
	tab.RootPane = &workspace.PaneNode{IsSplit: true, Left: &workspace.PaneNode{}, Right: &workspace.PaneNode{}}
	check("split", 2, 92<<20)
	c.Sessions = append(c.Sessions, &workspace.SessionTab{State: workspace.SessionConnected, IsLocal: true})
	check("split plus local", 3, 116<<20)
	c.Sessions = c.Sessions[:1]
	tab.RootPane = tab.RootPane.Left
	check("single again", 1, 68<<20)
	tab.EditorLoading = true
	check("opening file", 1, 0)
	tab.EditorLoading = false
	tab.Editor = &workspace.EditorSession{}
	c.StageMode = 2
	check("editing", 1, 0)
	c.StageMode = 0
	check("back to terminal", 1, 68<<20)
	c.VaultBusy = true
	check("key derivation", 1, 0)
	c.VaultBusy = false
	tab.State = workspace.SessionDisconnected
	check("dropped", 0, 68<<20)
}

func TestWorkingSetRespectsHostLimits(t *testing.T) {
	const soft = windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE | windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE
	const hard = windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE | windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE
	for _, ws := range []workingSet{
		{}, // failed query
		{minimum: 80 << 20, maximum: 120 << 20, flags: soft},
		{minimum: 1 << 20, maximum: 40 << 20, flags: hard},
		{minimum: 1 << 20, maximum: 128 << 20, flags: hard},
		{minimum: 1 << 20, maximum: 128 << 20, flags: soft, applied: singleTerminalWS},
	} {
		if _, _, change := ws.limits(singleTerminalWS); change {
			t.Errorf("unexpected policy change for %+v", ws)
		}
	}
	ws := workingSet{minimum: 1 << 20, maximum: 128 << 20, flags: soft}
	if limit, flags, change := ws.limits(singleTerminalWS); !change || limit != singleTerminalWS || flags != hard {
		t.Fatalf("new limit=%d flags=%d change=%v", limit, flags, change)
	}
	ws.applied = singleTerminalWS
	if limit, flags, change := ws.limits(0); !change || limit != ws.maximum || flags != soft {
		t.Fatalf("restore limit=%d flags=%d change=%v", limit, flags, change)
	}
	ws.maximum = 2 << 20
	if limit, flags, change := ws.limits(0); !change || limit < singleTerminalWS || flags != soft {
		t.Fatal("disabling the hard limit would trim active pages")
	}
}
