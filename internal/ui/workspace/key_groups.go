package workspace

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

const allKeyGroups = "*"

type keyGroupDraft struct {
	Open, Removing, Busy bool
	ID, Name, Err        string
}

type keyGroupMove struct {
	Open, Busy          bool
	KeyID, GroupID, Err string
}

type assetChoice struct {
	id, label string
}

func renderAssetSelect(u *ui.Context, p theme.Palette, key, label, fallback string, value *string, choices []assetChoice, disabled bool) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
		selectBox := ui.SelectBase(u.Key(key), value)
		caption := fallback
		for _, choice := range choices {
			if choice.id == *value {
				caption = choice.label
				break
			}
		}
		btn := applyPressMicro(u, selectBox.Trigger.Label(label).Height(36).Padding(0, 11).Radius(8).
			Background(p.SubSheet).Border(1, p.BorderStrong).FillWidth().AlignItems(ui.Center).
			Disabled(disabled || len(choices) == 0))
		fg := p.TextPrimary
		if disabled || len(choices) == 0 {
			fg = p.TextMuted
		} else if btn.Hovered() || btn.Focused() || selectBox.Open() {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			ui.Text(u, caption).FontSize(12).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(u, "▾").FontSize(12).TextColor(p.TextSecondary)
		})
		selectBox.Popup(func(panel ui.Element) {
			panel.Padding(4).Radius(9).Background(p.Dock).Border(1, p.BorderStrong).Transition(theme.TransPopover())
			panel.Children(func() {
				ui.Scroll(u).MaxHeight(216).FillWidth().Children(func() {
					ui.Column(u).FillWidth().Gap(2).Children(func() {
						for _, choice := range choices {
							item := selectBox.Item(choice.id).Height(30).Padding(0, 9).Radius(6).FillWidth().AlignItems(ui.Center)
							if choice.id == *value {
								item.Background(p.RowSelect)
							} else if item.Highlighted() {
								item.Background(p.Hover)
							}
							item.Children(func() {
								ui.Text(u, choice.label).FontSize(12).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
						}
					})
				})
			})
		})
	})
}

func assetAction(u *ui.Context, p theme.Palette, key, label string, primary, danger, busy bool) ui.Element {
	bg, fg := p.SubSheet, p.TextPrimary
	if primary {
		bg, fg = p.InvertBg, p.InvertFg
	} else if danger {
		fg = p.Vermilion
	}
	btn := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Label(label).Height(controlSize(u, 30)).Padding(0, 11).Gap(6).
		Radius(7).Background(bg).Border(1, p.BorderSubtle).AlignItems(ui.Center).Disabled(busy))
	if busy {
		btn.Opacity(0.58)
	} else if btn.Hovered() || btn.Focused() {
		if danger {
			btn.Background(p.VermilionSoft)
		} else if !primary {
			btn.Background(p.Hover)
		} else {
			btn.Opacity(0.88)
		}
	}
	btn.Children(func() {
		if busy && (primary || danger) {
			ui.Spinner(u).FontSize(11).TextColor(fg)
		}
		ui.Text(u, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn
}

func (c *Controller) keyGroupForNewKey() string {
	if c.KeyGroupView == allKeyGroups {
		return ""
	}
	for _, group := range c.SSHKeyGroups {
		if group.ID == c.KeyGroupView {
			return group.ID
		}
	}
	return ""
}

func (c *Controller) keyGroupName(id string) string {
	for _, group := range c.SSHKeyGroups {
		if group.ID == id {
			return group.Name
		}
	}
	return trUI("未分组")
}

func (c *Controller) keyGroupChoices(all bool) []assetChoice {
	choices := make([]assetChoice, 0, len(c.SSHKeyGroups)+2)
	if all {
		choices = append(choices, assetChoice{allKeyGroups, trUI("全部分组")})
	}
	choices = append(choices, assetChoice{"", trUI("未分组")})
	for _, group := range c.SSHKeyGroups {
		choices = append(choices, assetChoice{group.ID, group.Name})
	}
	return choices
}

// The storage layer returns the committed key metadata. Preserve the same
// ordering as ListSSHKeys without re-reading other hosts or secrets.
func (c *Controller) addManagedKeys(keys ...core.SSHKeyRecord) {
	if len(keys) == 0 {
		return
	}
	c.SSHKeys = append(c.SSHKeys, keys...)
	slices.SortFunc(c.SSHKeys, func(a, b core.SSHKeyRecord) int {
		if a.CreatedAt != b.CreatedAt {
			return cmp.Compare(b.CreatedAt, a.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	c.selectManagedKey(keys[len(keys)-1].ID)
}

func (c *Controller) selectManagedKey(id string) {
	for i, key := range c.SSHKeys {
		if key.ID == id {
			c.SelectedKey = i
			if c.KeyGroupView != allKeyGroups {
				c.KeyGroupView = key.GroupID
			}
			return
		}
	}
}

func (c *Controller) renderSidebarKeyGroups(u *ui.Context, p theme.Palette, done func()) {
	if c.Vault.IsLocked() {
		return
	}
	counts := make(map[string]int, len(c.SSHKeyGroups)+1)
	for _, key := range c.SSHKeys {
		counts[key.GroupID]++
	}
	counts[allKeyGroups] = len(c.SSHKeys)

	ui.Column(u.Key("sidebar-key-groups")).FillWidth().Gap(2).Transition(theme.TransCollapseVertical()).Children(func() {
		ui.Row(u).Padding(0, 8, 4, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(u, trUI("密钥分组")).FontSize(11).FontWeight(500).TextColor(p.TextMuted).Grow(1)
			add := applyPressMicro(u, ui.ButtonBase(u.Key("sidebar-key-group-add")).
				MinWidth(controlSize(u, 20)).MinHeight(controlSize(u, 20)).
				Padding(2, 4).Radius(4).Label(trUI("新建密钥分组")).Tooltip(trUI("新建密钥分组")))
			if add.Pressed() || add.Hovered() || add.FocusVisible() {
				add.Background(p.Hover)
			}
			add.Children(func() { ui.Icon(u, theme.IconFolderPlus).FontSize(12).TextColor(p.TextSecondary) })
			if add.Clicked() {
				c.KeysSubTab = 0
				c.KeyGroupEdit = keyGroupDraft{Open: true}
				done()
			}
		})
		for _, group := range c.keyGroupChoices(true) {
			icon := theme.IconFolder
			if group.id == allKeyGroups || group.id == "" {
				icon = nil
			}
			active := c.KeysSubTab == 0 && c.KeyGroupView == group.id
			renderBraunTrayNavRow(u, p, "key-nav-"+group.id, icon, group.label, fmt.Sprintf("%d", counts[group.id]), active, func() {
				c.KeysSubTab, c.KeyGroupView = 0, group.id
				done()
			})
		}
	})
}

func (c *Controller) renderKeyGroupBar(u *ui.Context, p theme.Palette) {
	ui.Row(u).Gap(8).AlignItems(ui.End).FillWidth().Wrap().Children(func() {
		ui.Column(u).Width(235).MinWidth(0).Children(func() {
			renderAssetSelect(u, p, "key-groups-filter", trUI("筛选分组"), trUI("全部分组"), &c.KeyGroupView, c.keyGroupChoices(true), false)
		})
		if assetAction(u, p, "key-group-create", trUI("新建分组"), false, false, false).Clicked() {
			c.KeyGroupEdit = keyGroupDraft{Open: true}
		}
		for _, group := range c.SSHKeyGroups {
			if group.ID != c.KeyGroupView {
				continue
			}
			if assetAction(u, p, "key-group-rename", trUI("重命名"), false, false, false).Clicked() {
				c.KeyGroupEdit = keyGroupDraft{Open: true, ID: group.ID, Name: group.Name}
			}
			if assetAction(u, p, "key-group-remove", trUI("删除分组"), false, true, false).Clicked() {
				c.KeyGroupEdit = keyGroupDraft{Open: true, Removing: true, ID: group.ID, Name: group.Name}
			}
			break
		}
	})
}

func renderAssetDialogHeader(u *ui.Context, p theme.Palette, key, title string, busy bool, close func()) {
	ui.Row(u).Height(48).Padding(0, 20).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).AlignItems(ui.Center).Children(func() {
		ui.Text(u, title).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if closeButton(u, p, key, trUI("关闭"), 28).Disabled(busy).Clicked() && !busy {
			close()
		}
	})
}

func (c *Controller) renderKeyGroupModals(u *ui.Context, p theme.Palette) {
	edit := &c.KeyGroupEdit
	if edit.Open {
		open := &edit.Open
		if edit.Busy {
			busyOpen := true
			open = &busyOpen
		}
		renderModalShell(u, p, open, 400, func() {
			ui.Column(u).FillWidth().Children(func() {
				title, action := trUI("新建密钥分组"), trUI("保存")
				if edit.Removing {
					title, action = trUI("删除分组 · ")+edit.Name, trUI("删除分组")
				} else if edit.ID != "" {
					title = trUI("重命名分组")
				}
				renderAssetDialogHeader(u, p, "key-group-edit-x", title, edit.Busy, func() { edit.Open = false })
				ui.Column(u).Padding(16, 20).Gap(8).FillWidth().Children(func() {
					if edit.Removing {
						ui.Text(u, trUI("组内密钥将移到「未分组」，主机绑定保持不变。")).FontSize(12).TextColor(p.TextSecondary)
					} else {
						renderFormInputRow(u, p, "key-group-name", trUI("分组名称"), trUI("例如：生产环境"), &edit.Name, false)
					}
					if edit.Err != "" {
						ui.Text(u, edit.Err).FontSize(11.5).TextColor(p.Vermilion)
					}
				})
				ui.Row(u).Padding(0, 20, 16, 20).Gap(8).Justify(ui.End).Children(func() {
					if assetAction(u, p, "key-group-cancel", trUI("取消"), false, false, edit.Busy).Clicked() {
						edit.Open = false
					}
					if assetAction(u, p, "key-group-save", action, !edit.Removing, edit.Removing, edit.Busy).Clicked() {
						c.saveKeyGroup()
					}
				})
			})
		})
	}
	move := &c.KeyGroupMove
	if move.Open {
		open := &move.Open
		if move.Busy {
			busyOpen := true
			open = &busyOpen
		}
		renderModalShell(u, p, open, 400, func() {
			ui.Column(u).FillWidth().Children(func() {
				renderAssetDialogHeader(u, p, "key-group-move-x", trUI("移动密钥"), move.Busy, func() { move.Open = false })
				ui.Column(u).Padding(16, 20).Gap(8).FillWidth().Children(func() {
					renderAssetSelect(u, p, "key-group-move-to", trUI("目标分组"), trUI("未分组"), &move.GroupID, c.keyGroupChoices(false), move.Busy)
					if move.Err != "" {
						ui.Text(u, move.Err).FontSize(11.5).TextColor(p.Vermilion)
					}
				})
				ui.Row(u).Padding(0, 20, 16, 20).Gap(8).Justify(ui.End).Children(func() {
					if assetAction(u, p, "key-group-move-save", trUI("确认移动"), true, false, move.Busy).Clicked() {
						c.saveKeyGroupMove()
					}
				})
			})
		})
	}
}

func (c *Controller) saveKeyGroup() {
	draft := c.KeyGroupEdit
	draft.Name = strings.TrimSpace(draft.Name)
	if !draft.Removing {
		if draft.Name == "" {
			c.KeyGroupEdit.Err = trUI("请输入分组名称")
			return
		}
		for _, group := range c.SSHKeyGroups {
			if group.ID != draft.ID && strings.EqualFold(group.Name, draft.Name) {
				c.KeyGroupEdit.Err = trUI("已有同名分组")
				return
			}
		}
	}
	c.KeyGroupEdit.Busy, c.KeyGroupEdit.Err = true, ""
	go func() {
		ctx := context.Background()
		group := core.SSHKeyGroup{ID: draft.ID, Name: draft.Name}
		var err error
		if draft.Removing {
			err = c.Store.DeleteSSHKeyGroup(ctx, group.ID)
		} else {
			group, err = c.Store.SaveSSHKeyGroup(ctx, group)
		}
		var groups []core.SSHKeyGroup
		if err == nil {
			groups, err = c.Store.ListSSHKeyGroups(ctx)
		}
		c.PostUI(func() {
			c.KeyGroupEdit.Busy = false
			if err != nil {
				c.KeyGroupEdit.Err = vault.SanitizeLogText(err.Error())
				return
			}
			c.KeyGroupEdit.Open = false
			c.KeyGroupView = group.ID
			if draft.Removing {
				c.KeyGroupView = ""
				for i := range c.SSHKeys {
					if c.SSHKeys[i].GroupID == draft.ID {
						c.SSHKeys[i].GroupID = ""
					}
				}
			}
			c.SSHKeyGroups = groups
			c.PushToast(ToastSuccess, trUI("已更新密钥分组"))
		})
	}()
}

func (c *Controller) saveKeyGroupMove() {
	draft := c.KeyGroupMove
	c.KeyGroupMove.Busy, c.KeyGroupMove.Err = true, ""
	go func() {
		ctx := context.Background()
		err := c.Store.MoveSSHKey(ctx, draft.KeyID, draft.GroupID)
		c.PostUI(func() {
			c.KeyGroupMove.Busy = false
			if err != nil {
				c.KeyGroupMove.Err = vault.SanitizeLogText(err.Error())
				return
			}
			c.KeyGroupMove.Open = false
			for i := range c.SSHKeys {
				if c.SSHKeys[i].ID == draft.KeyID {
					c.SSHKeys[i].GroupID = draft.GroupID
					break
				}
			}
			c.selectManagedKey(draft.KeyID)
			c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已移到「%s」"), c.keyGroupName(draft.GroupID)))
		})
	}()
}
