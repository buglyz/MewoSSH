package workspace

import (
	"errors"
	"io"
	"net"
	"slices"
	"time"

	"mewossh/internal/core"
)

func paneLayout(n *PaneNode, active, zoom string) *core.PaneLayout {
	if n == nil {
		return nil
	}
	if !n.IsSplit {
		return &core.PaneLayout{Active: n.ID == active, Zoomed: n.ID == zoom}
	}
	return &core.PaneLayout{Vertical: n.Axis == SplitVertical, Percent: n.Pct, Left: paneLayout(n.Left, active, zoom), Right: paneLayout(n.Right, active, zoom)}
}

func clampPanePercent(v float32) float32 {
	if v > 0 && v < 100 {
		return v
	}
	return 50
}

// The PTYs are constructed by the worker. Reattach them in left-to-right
// order only if the complete saved geometry fits the PTYs actually opened.
func applyPaneLayout(tab *SessionTab) {
	layout := tab.pendingLayout
	tab.pendingLayout = nil
	if layout == nil || tab.RootPane == nil {
		return
	}
	leaves := tab.RootPane.AllLeaves()
	i := 0
	var active, zoom string
	var build func(*core.PaneLayout, int) *PaneNode
	build = func(node *core.PaneLayout, depth int) *PaneNode {
		if node == nil || depth >= maxPanesPerTab || i >= len(leaves) {
			return nil
		}
		if node.Left == nil && node.Right == nil {
			leaf := leaves[i]
			i++
			if node.Active {
				active = leaf.ID
			}
			if node.Zoomed {
				zoom = leaf.ID
			}
			return leaf
		}
		a, b := build(node.Left, depth+1), build(node.Right, depth+1)
		if a == nil || b == nil {
			return nil
		}
		axis := SplitHorizontal
		if node.Vertical {
			axis = SplitVertical
		}
		return &PaneNode{ID: a.ID + "_branch", IsSplit: true, Axis: axis, Pct: clampPanePercent(node.Percent), Left: a, Right: b}
	}
	if root := build(layout, 0); root != nil && i == len(leaves) {
		tab.RootPane, tab.ActivePaneID, tab.ZoomedPaneID = root, active, zoom
		tab.Term = tab.ActiveLeaf().Term
	}
}

func (tab *SessionTab) rememberPaneLayout() {
	if tab.RootPane != nil {
		tab.pendingLayout = paneLayout(tab.RootPane, tab.ActivePaneID, tab.ZoomedPaneID)
		tab.restorePanes = tab.RootPane.LeafCount()
	}
}

func (c *Controller) captureWorkspace() core.WorkspaceSnapshot {
	snap := core.WorkspaceSnapshot{ActiveTabIdx: c.ActiveTabIdx, ShowWing: c.ShowWing, SftpRightSide: c.SftpRightSide, StageMode: c.StageMode, Tabs: make([]core.SnapshotTab, 0, len(c.Sessions))}
	if c.SplitSessionMode && c.RightSplitSession() != nil {
		snap.RightTabIdx = c.sessionTabIndex(c.RightSplitSession())
		snap.FocusRight, snap.SplitPercent = c.SplitFocusRight, c.DualSessionSplitPct
	}
	for _, tab := range c.Sessions {
		layout, count := tab.pendingLayout, tab.restorePanes
		if tab.RootPane != nil {
			layout = paneLayout(tab.RootPane, tab.ActivePaneID, tab.ZoomedPaneID)
			count = tab.RootPane.LeafCount()
		}
		snap.Tabs = append(snap.Tabs, core.SnapshotTab{IsLocal: tab.IsLocal, ConnectionID: tab.ConnCfg.ID, LocalCWD: tab.LocalCWD, RemoteCWD: tab.RemoteCWD, PaneCount: max(1, count), Panes: layout})
	}
	return snap
}

func transientDialError(err error) bool {
	var network *net.OpError
	return errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

var reconnectDelays = [...]time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}

func (c *Controller) stopReconnect(tab *SessionTab) {
	if tab.reconnect != nil {
		tab.reconnect.Stop()
		tab.reconnect = nil
	}
	tab.reconnectAt = time.Time{}
}

func (c *Controller) scheduleReconnect(tab *SessionTab) {
	if !c.Prefs.AutoReconnect || tab.IsLocal || tab.retries >= len(reconnectDelays) || c.Vault.IsLocked() || c.Quitting {
		return
	}
	delay := reconnectDelays[tab.retries]
	tab.retries++
	deadline := time.Now().Add(delay)
	tab.reconnectAt = deadline
	tab.reconnect = time.AfterFunc(delay, func() {
		c.PostTabUI(tab, func() {
			if tab.reconnect == nil || tab.reconnectAt != deadline {
				return
			}
			c.stopReconnect(tab)
			if !c.Prefs.AutoReconnect || tab.State != SessionDisconnected || c.Quitting || c.Vault.IsLocked() || !slices.Contains(c.Sessions, tab) {
				return
			}
			c.redial(tab)
		})
	})
}

func (c *Controller) redial(tab *SessionTab) {
	tab.rememberPaneLayout()
	c.closeSessionResources(tab)
	tab.DialRes, tab.RootPane, tab.PTY, tab.Term = nil, nil, nil, nil
	c.startSSHDial(tab, trUI("正在重新建立 SSH 连接…"))
}
