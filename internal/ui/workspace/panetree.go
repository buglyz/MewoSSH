package workspace

import (
	"fmt"

	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

const maxPanesPerTab = 4

type SplitAxis int

const (
	SplitHorizontal SplitAxis = iota // Left | Right
	SplitVertical                    // Top / Bottom
)

// PaneNode is a recursive binary split-pane tree supporting up to 4 concurrent terminals per SessionTab.
type PaneNode struct {
	ID      string
	IsSplit bool
	Axis    SplitAxis
	Pct     float32
	Left    *PaneNode
	Right   *PaneNode

	Term *terminal.Terminal
	PTY  *mewossh.PTYConn
}

func NewLeafPane(id string, term *terminal.Terminal, pty *mewossh.PTYConn) *PaneNode {
	return &PaneNode{
		ID:   id,
		Pct:  50,
		Term: term,
		PTY:  pty,
	}
}

func (n *PaneNode) LeafCount() int {
	if n == nil {
		return 0
	}
	if !n.IsSplit {
		return 1
	}
	return n.Left.LeafCount() + n.Right.LeafCount()
}

func (n *PaneNode) AllLeaves() []*PaneNode {
	if n == nil {
		return nil
	}
	if !n.IsSplit {
		return []*PaneNode{n}
	}
	out := n.Left.AllLeaves()
	out = append(out, n.Right.AllLeaves()...)
	return out
}

func (n *PaneNode) FindLeaf(id string) *PaneNode {
	if n == nil {
		return nil
	}
	if !n.IsSplit {
		if n.ID == id {
			return n
		}
		return nil
	}
	if l := n.Left.FindLeaf(id); l != nil {
		return l
	}
	return n.Right.FindLeaf(id)
}

func (n *PaneNode) SplitLeaf(targetID string, axis SplitAxis, newLeaf *PaneNode) bool {
	if n == nil || newLeaf == nil {
		return false
	}
	if !n.IsSplit {
		if n.ID != targetID {
			return false
		}
		existing := &PaneNode{
			ID:   n.ID,
			Pct:  50,
			Term: n.Term,
			PTY:  n.PTY,
		}
		n.ID = n.ID + "_branch"
		n.IsSplit = true
		n.Axis = axis
		n.Pct = 50
		n.Term = nil
		n.PTY = nil
		n.Left = existing
		n.Right = newLeaf
		return true
	}
	return n.Left.SplitLeaf(targetID, axis, newLeaf) || n.Right.SplitLeaf(targetID, axis, newLeaf)
}

func removeLeafNode(root *PaneNode, targetID string) (newRoot *PaneNode, closed *PaneNode) {
	if root == nil {
		return nil, nil
	}
	if !root.IsSplit {
		if root.ID == targetID {
			return nil, root
		}
		return root, nil
	}
	if !root.Left.IsSplit && root.Left.ID == targetID {
		return root.Right, root.Left
	}
	if !root.Right.IsSplit && root.Right.ID == targetID {
		return root.Left, root.Right
	}
	if nr, cl := removeLeafNode(root.Left, targetID); cl != nil {
		root.Left = nr
		return root, cl
	}
	if nr, cl := removeLeafNode(root.Right, targetID); cl != nil {
		root.Right = nr
		return root, cl
	}
	return root, nil
}

func closeLeafResources(leaf *PaneNode) {
	if leaf == nil {
		return
	}
	if leaf.Term != nil {
		_ = leaf.Term.Close()
	}
	if leaf.PTY != nil {
		_ = leaf.PTY.Close()
	}
}

func closeTreeResources(root *PaneNode) {
	for _, lf := range root.AllLeaves() {
		closeLeafResources(lf)
	}
}

func (tab *SessionTab) ActiveLeaf() *PaneNode {
	if tab == nil || tab.RootPane == nil {
		return nil
	}
	if tab.ActivePaneID != "" {
		if lf := tab.RootPane.FindLeaf(tab.ActivePaneID); lf != nil {
			return lf
		}
	}
	leaves := tab.RootPane.AllLeaves()
	if len(leaves) > 0 {
		tab.ActivePaneID = leaves[0].ID
		return leaves[0]
	}
	return nil
}

func (tab *SessionTab) PrimaryTerminal() *terminal.Terminal {
	if lf := tab.ActiveLeaf(); lf != nil && lf.Term != nil {
		return lf.Term
	}
	if tab != nil {
		return tab.Term
	}
	return nil
}

func (c *Controller) TogglePaneZoom(tab *SessionTab) {
	if tab == nil || tab.RootPane == nil || tab.RootPane.LeafCount() <= 1 {
		return
	}
	if tab.ZoomedPaneID != "" {
		tab.ZoomedPaneID = ""
		return
	}
	if lf := tab.ActiveLeaf(); lf != nil {
		tab.ZoomedPaneID = lf.ID
	}
}

func (c *Controller) ClosePaneInTab(tab *SessionTab, paneID string) {
	if tab == nil || tab.RootPane == nil {
		return
	}
	if tab.RootPane.LeafCount() <= 1 {
		return
	}
	nr, closed := removeLeafNode(tab.RootPane, paneID)
	if closed != nil {
		closeLeafResources(closed)
		tab.RootPane = nr
		if tab.ZoomedPaneID == paneID {
			tab.ZoomedPaneID = ""
		}
		if lf := tab.ActiveLeaf(); lf != nil {
			tab.Term = lf.Term
		}
	}
}

// The existing backdrop renderer omits autoFocus for single and detached
// sessions. Dual-session surfaces pass the focus permission for their slot.
func (c *Controller) renderPaneTree(u *ui.Context, p theme.Palette, tab *SessionTab, autoFocus ...bool) {
	allowAutoFocus := len(autoFocus) == 0 || autoFocus[0]
	if tab.RootPane == nil {
		if tab.Term != nil {
			focusPaneTerminal(terminal.View(u.Key("term-"+tab.ID), tab.Term).Fill(), allowAutoFocus)
		}
		return
	}

	totalLeaves := tab.RootPane.LeafCount()
	if tab.ZoomedPaneID != "" && totalLeaves > 1 {
		if zoomed := tab.RootPane.FindLeaf(tab.ZoomedPaneID); zoomed != nil {
			c.renderSinglePaneLeaf(u, p, tab, zoomed, totalLeaves, true, allowAutoFocus)
			return
		}
		tab.ZoomedPaneID = ""
	}
	c.renderPaneNodeRecursive(u, p, tab, tab.RootPane, totalLeaves, allowAutoFocus)
}

func (c *Controller) renderPaneNodeRecursive(u *ui.Context, p theme.Palette, tab *SessionTab, node *PaneNode, totalLeaves int, allowAutoFocus bool) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		c.renderSinglePaneLeaf(u, p, tab, node, totalLeaves, false, allowAutoFocus)
		return
	}

	if node.Axis == SplitVertical {
		ui.SplitVerticalPercent(u, &node.Pct, func() {
			c.renderPaneNodeRecursive(u, p, tab, node.Left, totalLeaves, allowAutoFocus)
		}, func() {
			ui.Column(u).Fill().BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
				c.renderPaneNodeRecursive(u, p, tab, node.Right, totalLeaves, allowAutoFocus)
			})
		}).Fill()
		return
	}

	ui.SplitPercent(u, &node.Pct, func() {
		c.renderPaneNodeRecursive(u, p, tab, node.Left, totalLeaves, allowAutoFocus)
	}, func() {
		ui.Row(u).Fill().BorderWidth(0, 0, 0, 1).BorderColor(p.BorderSubtle).Children(func() {
			c.renderPaneNodeRecursive(u, p, tab, node.Right, totalLeaves, allowAutoFocus)
		})
	}).Fill()
}

func (c *Controller) renderSinglePaneLeaf(u *ui.Context, p theme.Palette, tab *SessionTab, leaf *PaneNode, totalLeaves int, isZoomed, allowAutoFocus bool) {
	if leaf.Term == nil {
		return
	}
	if totalLeaves <= 1 {
		focusPaneTerminal(terminal.View(u.Key("term-"+leaf.ID), leaf.Term).Fill(), allowAutoFocus)
		return
	}

	isFocused := tab.ActivePaneID == leaf.ID || tab.ActivePaneID == ""
	ui.Column(u.Key("pane-wrap-" + leaf.ID)).Fill().Background(p.Island).Children(func() {
		// Micro pane header strip when multiple panes are active
		hdrBg := p.SubSheet
		if isFocused {
			hdrBg = p.Island
		}
		ui.Row(u).Height(24).FillWidth().Padding(0, 10).Gap(6).
			Background(hdrBg).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
			AlignItems(ui.Center).Children(func() {
			dotCol := p.BorderStrong
			if isFocused {
				dotCol = p.Live
			}
			selBtn := ui.ButtonBase(u.Key("pane-sel-" + leaf.ID)).Height(20).Gap(6).AlignItems(ui.Center)
			selBtn.Children(func() {
				ui.Box(u).Size(5.5, 5.5).Radius(99).Background(dotCol)
				dirLabel := leaf.Term.Dir()
				if dirLabel == "" {
					dirLabel = c.displaySessionTabLabel(tab)
				} else if c.PrivacyMask {
					dirLabel = redactEndpointLabel(dirLabel, tab.ConnCfg.Username, tab.ConnCfg.Host)
				}
				ui.Text(u, dirLabel).Font(theme.ContextMono(u)).FontSize(10.5).TextColor(p.TextSecondary).SingleLine()
				if isZoomed {
					ui.Text(u, c.shortcutHint(trUI("· 已放大 (Ctrl+Shift+Enter 还原)"), "Ctrl+Shift+Enter")).FontSize(10).TextColor(p.Live)
				}
			})
			if selBtn.Clicked() {
				tab.ActivePaneID = leaf.ID
				tab.Term = leaf.Term
			}

			ui.Spacer(u)

			zBtn := ui.ButtonBase(u.Key(fmt.Sprintf("pane-zoom-%s", leaf.ID))).Padding(3).Radius(4).Tooltip(c.shortcutHint(trUI("放大/还原此分屏 (Ctrl+Shift+Enter)"), "Ctrl+Shift+Enter"))
			if zBtn.Hovered() {
				zBtn.Background(p.Hover)
			}
			zBtn.Children(func() { ui.Icon(u, theme.IconMaximize).FontSize(10.5).TextColor(p.TextMuted) })
			if zBtn.Clicked() {
				tab.ActivePaneID = leaf.ID
				c.TogglePaneZoom(tab)
			}

			xBtn := closeButton(u, p, "pane-close-"+leaf.ID, trUI("关闭此分屏窗格"), 22)
			if xBtn.Clicked() {
				c.ClosePaneInTab(tab, leaf.ID)
			}
		})

		tv := terminal.View(u.Key("term-"+leaf.ID), leaf.Term).Grow(1).FillWidth()
		if c.SplitSessionMode && tabUsesMainWindow(tab) {
			hasFocus := tv.Focused()
			hadFocus := ui.Local(tv, "had-focus", func() bool { return false })
			if hasFocus && !*hadFocus && !isFocused {
				tab.ActivePaneID, tab.Term = leaf.ID, leaf.Term
				isFocused = true
				u.Services().Invalidate()
			}
			*hadFocus = hasFocus
		}
		focusPaneTerminal(tv, allowAutoFocus && (isFocused || isZoomed))
	})
}

func focusPaneTerminal(view ui.Element, allowAutoFocus bool) {
	wasAllowed := ui.Local(view, "allowed-autofocus", func() bool { return allowAutoFocus })
	if allowAutoFocus {
		if !*wasAllowed {
			// AutoFocus only applies at mount. Refocus once when an already
			// mounted terminal becomes the selected target.
			view.Focus()
		} else {
			view.AutoFocus()
		}
	}
	*wasAllowed = allowAutoFocus
}
