package workspace

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/terminal"
)

func (c *Controller) OpenSnippetsModal() { c.openSnippetsFor(nil) }

func (c *Controller) openSnippetsFor(owner *SessionTab) {
	if c.SnippetDrawer.Busy {
		return
	}
	if c.SnippetDrawer.Open && c.snippetOwner != owner {
		// The library is shared, but it only presents in the window that opened it.
		if previous := c.snippetOwner; !tabUsesMainWindow(previous) {
			previous.DetachedWin.Invalidate()
		} else if c.Win != nil {
			c.Win.Invalidate()
		}
	}
	c.snippetOwner = owner
	c.ShowTransfers, c.CmdPaletteOpen = false, false
	c.HelpPopoverHosts, c.HelpPopoverKeys, c.HelpPopoverTunnel = false, false, false
	c.SnippetDrawer.toggleFavorite = c.ToggleSnippetFavoriteAsync
	c.SnippetDrawer.Open = true
}

func (c *Controller) toggleSnippetsModal(owner *SessionTab) {
	if c.SnippetDrawer.Open && c.snippetsWindowOwner() == owner {
		if !c.SnippetDrawer.Busy {
			c.SnippetDrawer.dismiss()
			c.snippetOwner = nil
		}
		return
	}
	c.openSnippetsFor(owner)
}

func (c *Controller) snippetsWindowOwner() *SessionTab {
	if tabUsesMainWindow(c.snippetOwner) {
		return nil
	}
	return c.snippetOwner
}

func (c *Controller) SaveSnippetAsync(sn core.Snippet) {
	c.changeSnippetsAsync(trUI("保存片段"), trUI("已保存片段"), true, func(ctx context.Context) error {
		_, err := c.Store.SaveSnippet(ctx, sn)
		return err
	})
}

func (c *Controller) DeleteSnippetAsync(id string) {
	c.changeSnippetsAsync(trUI("删除片段"), trUI("已删除片段"), false, func(ctx context.Context) error {
		return c.Store.DeleteSnippet(ctx, id)
	})
}

// ToggleSnippetFavoriteAsync saves only the selected snippet's favorite flag.
func (c *Controller) ToggleSnippetFavoriteAsync(id string, favorite bool) {
	if id == "" {
		return
	}
	action, success := trUI("收藏命令"), trUI("已收藏命令")
	if !favorite {
		action, success = trUI("取消收藏"), trUI("已取消收藏")
	}
	c.changeSnippetsAsync(action, success, false, func(ctx context.Context) error {
		return c.Store.SetSnippetFavorite(ctx, id, favorite)
	})
}

// QuickBookmarkCommandAsync toggles an existing command or adds it to 常用.
// Bookmarking only saves the command; the capsule keeps its current input.
func (c *Controller) QuickBookmarkCommandAsync(cmd string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	for _, sn := range c.Snippets {
		if strings.TrimSpace(sn.Template) == cmd {
			c.ToggleSnippetFavoriteAsync(sn.ID, !sn.Favorite)
			return
		}
	}
	title := strings.Join(strings.Fields(cmd), " ")
	if runes := []rune(title); len(runes) > 32 {
		title = string(runes[:31]) + "…"
	}
	c.changeSnippetsAsync(trUI("收藏命令"), trUI("已收藏命令"), false, func(ctx context.Context) error {
		_, err := c.Store.SaveSnippet(ctx, core.Snippet{
			Category: trUI("常用"), Title: title, Template: cmd, Favorite: true, AutoEnter: true,
		})
		return err
	})
}

// FavoriteSnippets returns a snapshot in the same order as the snippet library.
func (c *Controller) FavoriteSnippets() []core.Snippet {
	return slices.Collect(c.eachFavoriteSnippet)
}

func (c *Controller) eachFavoriteSnippet(yield func(core.Snippet) bool) {
	for _, sn := range c.Snippets {
		if sn.Favorite && !yield(sn) {
			return
		}
	}
}

func (c *Controller) changeSnippetsAsync(action, success string, closeEditor bool, change func(context.Context) error) {
	st := &c.SnippetDrawer
	if st.Busy {
		return
	}
	st.Busy, st.FormError = true, ""
	owner := c.snippetOwner
	toast := c.PushToast(ToastLoading, trUI("正在")+action+"…")
	go func() {
		ctx := context.Background()
		err := change(ctx)
		var snippets []core.Snippet
		var reloadErr error
		if err == nil {
			snippets, reloadErr = c.Store.ListSnippets(ctx)
		}
		c.PostTabUI(owner, func() {
			st.Busy = false
			if err != nil {
				st.FormError = action + trUI("失败")
				if !c.PrivacyMask {
					st.FormError += "：" + vault.SanitizeLogText(err.Error())
				}
				c.FinishToast(toast, ToastError, st.FormError)
				return
			}
			// The sync engine compares the persisted snippet payload (including
			// favorite) against its baseline. Queue the usual auto-sync path.
			if c.canAutoSync() {
				c.syncAutoQueued = true
			}
			if closeEditor {
				st.EditorOpen = false
			}
			if reloadErr != nil {
				st.FormError = success + trUI("，列表刷新失败")
				c.FinishToast(toast, ToastError, st.FormError)
				return
			}
			c.Snippets = snippets
			c.FinishToast(toast, ToastSuccess, success)
		})
	}()
}

func (c *Controller) snippetTargets(active *SessionTab) []SnippetTargetSession {
	targets := make([]SnippetTargetSession, 0, len(c.Sessions))
	for _, tab := range c.Sessions {
		endpoint := "local"
		if !tab.IsLocal {
			endpoint = c.maskEndpoint(tab.ConnCfg.Username, tab.ConnCfg.Host, tab.ConnCfg.Port)
		}
		targets = append(targets, SnippetTargetSession{
			ID: tab.ID, Title: c.displaySessionName(tab), Endpoint: endpoint,
			Connected:   snippetTerminal(tab) != nil,
			InBroadcast: c.BroadcastMode && tab.InBroadcast,
			IsActive:    tab == active,
		})
	}
	return targets
}

func snippetTerminal(tab *SessionTab) *terminal.Terminal {
	if tab.State == SessionConnected {
		if term := tab.PrimaryTerminal(); term != nil {
			select {
			case <-term.Done():
			default:
				return term
			}
		}
	}
	return nil
}

func (c *Controller) ExecuteSnippetOnSessions(renderedCmd string, autoEnter bool, targetSessionIDs []string) {
	if strings.TrimSpace(renderedCmd) == "" {
		return
	}
	payload := []byte(renderedCmd)
	if autoEnter && !strings.HasSuffix(renderedCmd, "\r") && !strings.HasSuffix(renderedCmd, "\n") {
		payload = append(payload, '\r')
	}
	selected := make(map[string]bool, len(targetSessionIDs))
	for _, id := range targetSessionIDs {
		if id != "" {
			selected[id] = true
		}
	}
	sent := 0
	for _, tab := range c.Sessions {
		if selected[tab.ID] {
			if term := snippetTerminal(tab); term != nil {
				// Send enqueues on MyGo's terminal FIFO. Its worker does the
				// actual PTY/SSH write, in order with typed input and other sends.
				term.Send(payload)
				sent++
			}
		}
	}
	c.PostTabUI(c.snippetOwner, func() {
		if sent == 0 {
			c.PushToast(ToastError, trUI("没有已连接的目标会话"))
			return
		}
		if c.Vault != nil {
			c.Vault.TouchActivity()
		}
		c.CommandHistory = append(c.CommandHistory, renderedCmd)
		if len(c.CommandHistory) > 100 {
			c.CommandHistory = c.CommandHistory[len(c.CommandHistory)-100:]
		}
		c.CommandHistIdx = -1
		c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已发送至 %d 个会话"), sent))
	})
}
