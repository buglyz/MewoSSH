package workspace

import (
	"fmt"
	"slices"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

type SnippetDrawerState struct {
	Open               bool
	Query              string
	ActiveCategory     string // "" means all categories.
	OnlyFavorites      bool
	EditorOpen         bool
	EditingID          string
	FormCategory       string
	FormTitle          string
	FormTemplate       string
	FormRequireConfirm bool
	FormAutoEnter      bool
	FormFavorite       bool
	FormError          string
	Busy               bool

	RunModalOpen     bool
	RunningSnippet   *core.Snippet
	ParamValues      map[string]string
	TargetSessionIDs map[string]bool
	DangerAck        bool

	editBase       core.Snippet // Preserve ordering and other non-form fields on save.
	toggleFavorite func(id string, favorite bool)
}

type SnippetTargetSession struct {
	ID string
	// Title and Endpoint are display strings. The caller passes both
	// through its display redaction when PrivacyMask is on.
	Title       string
	Endpoint    string
	Connected   bool
	InBroadcast bool
	IsActive    bool
}

// SnippetPanelCallbacks are invoked on the UI thread. Queue I/O in the
// controller and apply completion on the UI thread. OnSave owns Busy,
// FormError and leaving the editor when persistence succeeds.
// OnExecute receives the reviewed command after the run view returns to the library.
type SnippetPanelCallbacks struct {
	ToggleShortcut   string
	Palette          theme.Palette
	Snippets         []core.Snippet
	Targets          []SnippetTargetSession
	OnSave           func(sn core.Snippet)
	OnDelete         func(id string)
	OnToggleFavorite func(id string, favorite bool)
	OnExecute        func(renderedCmd string, autoEnter bool, targetSessionIDs []string)
	OnClose          func()
}

func (st *SnippetDrawerState) OpenNewEditor() {
	st.OpenEditEditor(core.Snippet{Category: st.ActiveCategory, Favorite: st.OnlyFavorites})
}

func (st *SnippetDrawerState) OpenEditEditor(sn core.Snippet) {
	st.leaveRun()
	st.Open, st.EditorOpen = true, true
	st.editBase, st.EditingID = sn, sn.ID
	st.FormCategory, st.FormTitle, st.FormTemplate = sn.Category, sn.Title, sn.Template
	st.FormRequireConfirm, st.FormAutoEnter = sn.RequireConfirm, sn.AutoEnter
	st.FormFavorite = sn.Favorite
	st.FormError = ""
}

func (st *SnippetDrawerState) PrepareRun(sn core.Snippet, targets []SnippetTargetSession) {
	st.Open, st.RunModalOpen, st.EditorOpen = true, true, false
	st.RunningSnippet = &sn
	st.ParamValues = make(map[string]string)
	for _, v := range core.ExtractSnippetVars(sn.Template) {
		st.ParamValues[v.Name] = v.Default
	}

	broadcast := make(map[string]bool)
	for _, target := range targets {
		if target.Connected && target.InBroadcast && target.ID != "" {
			broadcast[target.ID] = true
		}
	}
	if len(broadcast) > 1 {
		st.TargetSessionIDs = broadcast
		st.DangerAck = false
	} else {
		st.selectRunTargets(targets, false)
	}
}

func (st *SnippetDrawerState) RenderedCommand() string {
	if st.RunningSnippet == nil {
		return ""
	}
	return core.RenderSnippet(st.RunningSnippet.Template, st.ParamValues)
}

func (st *SnippetDrawerState) NeedsDangerConfirmation() bool {
	return st.RunningSnippet != nil &&
		(st.RunningSnippet.RequireConfirm || core.IsDangerousCommand(st.RenderedCommand()))
}

func (st *SnippetDrawerState) SelectedTargetIDs(targets []SnippetTargetSession) []string {
	var ids []string
	for _, target := range targets {
		if target.Connected && target.ID != "" && st.TargetSessionIDs[target.ID] && !slices.Contains(ids, target.ID) {
			ids = append(ids, target.ID)
		}
	}
	return ids
}

func (st *SnippetDrawerState) FilterSnippets(snippets []core.Snippet) []core.Snippet {
	query := strings.ToLower(strings.TrimSpace(st.Query))
	var matches []core.Snippet
	for _, sn := range snippets {
		if st.OnlyFavorites && !sn.Favorite {
			continue
		}
		if st.ActiveCategory != "" && strings.TrimSpace(sn.Category) != st.ActiveCategory {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(sn.Title), query) ||
			strings.Contains(strings.ToLower(sn.Category), query) || strings.Contains(strings.ToLower(sn.Template), query) {
			matches = append(matches, sn)
		}
	}
	return matches
}

func (st *SnippetDrawerState) selectRunTargets(targets []SnippetTargetSession, allConnected bool) {
	st.TargetSessionIDs = make(map[string]bool)
	for _, target := range targets {
		if target.ID != "" && target.Connected && (allConnected || target.IsActive) {
			st.TargetSessionIDs[target.ID] = true
			if !allConnected {
				break
			}
		}
	}
	st.DangerAck = false
}

func (st *SnippetDrawerState) leaveRun() {
	st.RunModalOpen, st.DangerAck = false, false
	st.RunningSnippet, st.ParamValues, st.TargetSessionIDs = nil, nil, nil
}

func (st *SnippetDrawerState) dismiss() {
	st.Open, st.EditorOpen, st.FormError = false, false, ""
	st.leaveRun()
}

// RenderSnippetsModal shows the library, editor or run preview in one dialog.
func RenderSnippetsModal(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks) {
	if st == nil || !st.Open {
		return
	}
	// The workbench binds its storage action when it opens the dialog.
	if cb.OnToggleFavorite == nil {
		cb.OnToggleFavorite = st.toggleFavorite
	}
	open := &st.Open
	if st.Busy {
		// Keep a pending save/delete on screen, including on backdrop/Escape.
		stayOpen := true
		open = &stayOpen
	}
	dismiss := func() {
		st.dismiss()
		if cb.OnClose != nil {
			cb.OnClose()
		}
	}
	renderModalShell(u.Key("snippets-modal"), cb.Palette, open, 780, func() {
		if !st.Open {
			return
		}
		// The window shortcut behind the dialog is suspended while it is open.
		binding, ok := chords[cb.ToggleShortcut]
		if !ok {
			binding = chords["Ctrl+J"]
		}
		u.OnWindowShortcut(binding.mods, binding.key, func() {
			if !st.Busy && !u.ShortcutRepeated() {
				dismiss()
			}
		})
		ui.Column(u).FillWidth().Children(func() {
			switch {
			case st.EditorOpen:
				renderSnippetEditor(u, st, cb)
			case st.RunModalOpen && st.RunningSnippet != nil:
				renderSnippetRun(u, st, cb)
			default:
				renderSnippetLibrary(u, st, cb)
			}
		})
	}, trUI("命令片段"))
	if !st.Open {
		dismiss()
	}
}

func renderSnippetLibrary(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks) {
	p, compact := cb.Palette, compactWorkspace(u)
	headerHeight := controlSize(u, 36) + 16
	ui.Row(u).Height(headerHeight).Padding(0, 16).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
		ui.Text(u, trUI("命令片段")).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary).Grow(1)
		if !compact {
			ui.Row(u).Width(260).Children(func() { renderSnippetSearch(u, p, &st.Query) })
		}
		if taskAction(u, p, "snippets-new", trUI("+ 新建片段"), true, false, false, st.Busy || cb.OnSave == nil).Clicked() {
			st.OpenNewEditor()
		}
		if closeButton(u, p, "snippets-close", trUI("关闭命令片段"), 28).Disabled(st.Busy).Clicked() {
			st.Open = false
		}
	})
	if compact {
		searchHeight := controlSize(u, 34) + 12
		headerHeight += searchHeight
		ui.Column(u).Height(searchHeight).Padding(10, 16, 0, 16).FillWidth().Children(func() {
			renderSnippetSearch(u, p, &st.Query)
		})
	}

	filterHeight := controlSize(u, 26) + 16
	renderSnippetCategories(u, st, cb, filterHeight)
	renderDialogBody(u, "snippets-library-list", headerHeight+filterHeight, func() {
		ui.Column(u).Padding(8, 16, 14, 16).Gap(7).FillWidth().Children(func() {
			if st.Busy {
				ui.Row(u).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Spinner(u.Key("snippets-library-busy")).FontSize(12).TextColor(p.Live)
					ui.Text(u, trUI("正在更新片段…")).FontSize(12).TextColor(p.TextSecondary)
				})
			}
			if st.FormError != "" {
				ui.Text(u, st.FormError).FontSize(12).TextColor(p.Vermilion)
			}
			snippets := st.FilterSnippets(cb.Snippets)
			if len(snippets) == 0 {
				empty := trUI("没有匹配的片段")
				if st.OnlyFavorites && strings.TrimSpace(st.Query) == "" {
					empty = trUI("还没有收藏的命令")
				} else if len(cb.Snippets) == 0 {
					empty = trUI("还没有命令片段")
				}
				ui.Text(u, empty).Padding(14, 0).FontSize(12).TextColor(p.TextSecondary)
				return
			}
			occurrences := make(map[string]int)
			for i, sn := range snippets {
				occurrences[sn.ID]++
				key := struct {
					id string
					n  int
				}{sn.ID, occurrences[sn.ID]}
				ui.Column(u.Key(key)).Padding(10, 12).Gap(7).FillWidth().Radius(8).Background(p.SubSheet).
					Transition(theme.TransListItem(i)).Children(func() {
					renderSnippetRow(u, st, cb, sn, compact)
				})
			}
		})
	})
}

func renderSnippetSearch(u *ui.Context, p theme.Palette, query *string) {
	ui.Row(u).Height(controlSize(u, 34)).Padding(0, 10).Gap(7).AlignItems(ui.Center).FillWidth().
		Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong).Children(func() {
		ui.Icon(u, theme.IconSearch).FontSize(13).TextColor(p.TextMuted)
		ui.TextInputBase(u.Key("snippets-search"), query).Label(trUI("搜索片段")).
			Placeholder(trUI("搜索片段")).PlaceholderColor(p.TextMuted).Grow(1).MinWidth(0)
	})
}

func renderSnippetCategories(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks, height float32) {
	p := cb.Palette
	var categories []string
	seen := map[string]bool{"": true}
	for _, sn := range cb.Snippets {
		category := strings.TrimSpace(sn.Category)
		if !seen[category] {
			categories = append(categories, category)
			seen[category] = true
		}
	}
	slices.Sort(categories)
	ui.ScrollHorizontal(u.Key("snippets-categories")).Height(height).FillWidth().Children(func() {
		ui.Row(u).Padding(5, 16, 0, 16).Gap(5).Children(func() {
			if renderSnippetCategory(u, p, "category:", trUI("全部"), !st.OnlyFavorites && st.ActiveCategory == "") {
				st.ActiveCategory, st.OnlyFavorites = "", false
			}
			if renderSnippetCategory(u, p, "category-favorites", trUI("★ 收藏"), st.OnlyFavorites) {
				st.ActiveCategory, st.OnlyFavorites = "", true
			}
			for _, category := range categories {
				if renderSnippetCategory(u, p, "category:"+category, category, !st.OnlyFavorites && category == st.ActiveCategory) {
					st.ActiveCategory, st.OnlyFavorites = category, false
				}
			}
		})
	})
}

func renderSnippetCategory(u *ui.Context, p theme.Palette, key, label string, active bool) bool {
	pill := applyPressMicro(u, ui.ButtonBase(u.Key(key)).Label(label).AccessSelected(active).
		MinWidth(controlSize(u, 0)).Height(controlSize(u, 26)).Padding(0, 10).Radius(7).AlignItems(ui.Center))
	ink := p.TextSecondary
	if active {
		pill.Background(p.AccentSoft)
		ink = p.Accent
	} else if pill.Hovered() {
		pill.Background(p.Hover)
	}
	pill.Children(func() {
		ui.Text(u, label).MaxWidth(168).SingleLine().Ellipsis("…").FontSize(11.5).TextColor(ink)
	})
	return pill.Clicked()
}

func renderSnippetRow(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks, sn core.Snippet, compact bool) {
	p := cb.Palette
	details := func() {
		ui.Text(u, sn.Title).FontWeight(600).FontSize(13).TextColor(p.TextPrimary).
			MinWidth(0).SingleLine().Ellipsis("…")
		ui.Row(u).FillWidth().Gap(4).Wrap().Children(func() {
			category := strings.TrimSpace(sn.Category)
			if category == "" {
				category = trUI("未分类")
			}
			renderTaskBadge(u, category, p.Dock, p.TextSecondary)
			if sn.RequireConfirm {
				renderTaskBadge(u, trUI("需确认"), p.VermilionSoft, p.Vermilion)
			}
			if sn.AutoEnter {
				renderTaskBadge(u, trUI("自动回车"), p.LiveSoft, p.Live)
			}
			if n := len(core.ExtractSnippetVars(sn.Template)); n > 0 {
				renderTaskBadge(u, fmt.Sprintf(trUI("%d 个参数"), n), p.AccentSoft, p.Accent)
			}
		})
		ui.Text(u, sn.Template).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary).
			FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
	}
	actions := func() {
		ui.Row(u).Gap(5).Shrink(0).Children(func() {
			renderSnippetFavoriteButton(u, p, sn, st.Busy, cb.OnToggleFavorite)
			if taskAction(u, p, "run", trUI("运行"), true, false, false, st.Busy || cb.OnExecute == nil).Clicked() {
				st.PrepareRun(sn, cb.Targets)
			}
			if taskAction(u, p, "edit", trUI("编辑"), false, false, false, st.Busy || cb.OnSave == nil).Clicked() {
				st.OpenEditEditor(sn)
			}
			if taskAction(u, p, "delete", trUI("删除"), false, true, false, st.Busy || cb.OnDelete == nil || sn.ID == "").Clicked() {
				cb.OnDelete(sn.ID)
			}
		})
	}
	if compact {
		details()
		actions()
		return
	}
	ui.Row(u).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
		ui.Column(u).Grow(1).MinWidth(0).Gap(6).Children(details)
		actions()
	})
}

func renderSnippetFavoriteButton(u *ui.Context, p theme.Palette, sn core.Snippet, busy bool, toggle func(string, bool)) {
	label, star, ink := trUI("收藏命令"), "☆", p.TextSecondary
	if sn.Favorite {
		label, star, ink = trUI("取消收藏"), "★", p.Accent
	}
	size := controlSize(u, 30)
	button := applyPressMicro(u, ui.ButtonBase(u.Key("snippet-fav-"+sn.ID)).Label(label).Tooltip(label).AccessSelected(sn.Favorite).
		Size(size, size).Shrink(0).Radius(7).AlignItems(ui.Center).Justify(ui.Center).
		Disabled(busy || sn.ID == "" || toggle == nil))
	if button.Pressed() || sn.Favorite {
		button.Background(p.AccentSoft)
	} else if button.Hovered() || button.FocusVisible() {
		button.Background(p.Hover)
	}
	button.Children(func() { ui.Text(u, star).FontSize(16).TextColor(ink) })
	if button.Clicked() {
		toggle(sn.ID, !sn.Favorite)
	}
}

func renderSnippetEditor(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks) {
	p := cb.Palette
	title := trUI("新建片段")
	if st.EditingID != "" {
		title = trUI("编辑片段")
	}
	renderAssetDialogHeader(u, p, "snippet-editor-close", title, st.Busy, func() { st.Open = false })
	renderDialogBody(u, "snippet-editor-body", 48+taskFooterHeight(u), func() {
		ui.Column(u.Key("snippet-form:"+st.EditingID)).Padding(14, 16).Gap(12).FillWidth().Disabled(st.Busy).
			Children(func() {
				renderFormInputRow(u, p, "snippet-category", trUI("分类"), "", &st.FormCategory, false)
				renderFormInputRow(u, p, "snippet-title", trUI("标题"), "", &st.FormTitle, false)
				ui.Column(u).Gap(5).FillWidth().Children(func() {
					ui.Text(u, trUI("命令模板")).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
					ui.TextAreaBase(u.Key("snippet-template"), &st.FormTemplate).Label(trUI("编辑命令模板")).
						Placeholder("journalctl -n {{lines=100}}").PlaceholderColor(p.TextMuted).
						Height(112).FillWidth().Padding(8, 10).Radius(8).Background(p.SubSheet).
						Border(1, p.BorderStrong).Font(theme.ContextMono(u)).FontSize(12)
				})
				if vars := core.ExtractSnippetVars(st.FormTemplate); len(vars) > 0 {
					ui.Row(u).Wrap().FillWidth().Gap(5).Children(func() {
						for _, v := range vars {
							renderTaskBadge(u, "{{"+v.Name+"}}", p.AccentSoft, p.Accent).Font(theme.ContextMono(u))
						}
					})
				}
				renderPrefSwitchCompact(u, p, "snippet-confirm", trUI("执行前确认"), st.FormRequireConfirm, func() {
					st.FormRequireConfirm = !st.FormRequireConfirm
				})
				renderPrefSwitchCompact(u, p, "snippet-auto-enter", trUI("发送后自动回车"), st.FormAutoEnter, func() {
					st.FormAutoEnter = !st.FormAutoEnter
				})
				renderPrefSwitchCompact(u, p, "snippet-favorite", trUI("收藏为常用命令"), st.FormFavorite, func() {
					st.FormFavorite = !st.FormFavorite
				})
				if st.FormError != "" {
					ui.Text(u, st.FormError).FontSize(12).TextColor(p.Vermilion)
				}
			})
	})
	renderTaskFooter(u, p, func() {
		ui.Box(u).Grow(1)
		if taskAction(u, p, "snippet-edit-back", trUI("取消"), false, false, false, st.Busy).Clicked() {
			st.EditorOpen, st.FormError = false, ""
		}
		if taskAction(u, p, "snippet-save", trUI("保存"), true, false, st.Busy, cb.OnSave == nil).Clicked() {
			sn := st.editBase
			sn.ID = st.EditingID
			sn.Category, sn.Title = strings.TrimSpace(st.FormCategory), strings.TrimSpace(st.FormTitle)
			sn.Template = st.FormTemplate
			switch {
			case sn.Title == "":
				st.FormError = trUI("请填写标题")
			case strings.TrimSpace(sn.Template) == "":
				st.FormError = trUI("请填写命令模板")
			default:
				st.FormError = ""
				sn.RequireConfirm, sn.AutoEnter, sn.Favorite = st.FormRequireConfirm, st.FormAutoEnter, st.FormFavorite
				cb.OnSave(sn)
			}
		}
	})
}

func renderSnippetRun(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks) {
	p, sn := cb.Palette, *st.RunningSnippet
	for id, selected := range st.TargetSessionIDs {
		if selected && !slices.ContainsFunc(cb.Targets, func(target SnippetTargetSession) bool {
			return id != "" && target.ID == id && target.Connected
		}) {
			delete(st.TargetSessionIDs, id)
			st.DangerAck = false
		}
	}
	renderAssetDialogHeader(u, p, "snippet-run-close", trUI("运行 · ")+sn.Title, st.Busy, func() { st.Open = false })
	height := 48 + taskFooterHeight(u)
	if st.NeedsDangerConfirmation() {
		height += snippetDangerHeight + 8
	}
	renderDialogBody(u, "snippet-run-body:"+sn.ID, height, func() {
		ui.Column(u).Padding(14, 16).Gap(12).FillWidth().Disabled(st.Busy).Children(func() {
			for _, v := range core.ExtractSnippetVars(sn.Template) {
				renderSnippetParamField(u, p, st, v)
			}
			ui.Column(u).Gap(6).FillWidth().Children(func() {
				ui.Text(u, trUI("命令预览")).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(u, st.RenderedCommand()).FillWidth().MinWidth(0).MinHeight(36).Padding(9, 10).
					Radius(8).Border(1, p.BorderSubtle).Background(p.SubSheet).
					Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
			})
			renderSnippetTargets(u, st, cb)
		})
	})

	confirm := st.NeedsDangerConfirmation()
	if confirm {
		renderSnippetDangerAck(u, p, st, core.IsDangerousCommand(st.RenderedCommand()))
	}
	renderTaskFooter(u, p, func() {
		ids, cmd := st.SelectedTargetIDs(cb.Targets), st.RenderedCommand()
		ui.Text(u, fmt.Sprintf(trUI("已选 %d 个会话"), len(ids))).FontSize(12).TextColor(p.TextSecondary).Grow(1)
		if taskAction(u, p, "snippet-run-back", trUI("取消"), false, false, false, st.Busy).Clicked() {
			st.leaveRun()
			return
		}
		action := trUI("填入终端")
		if sn.AutoEnter {
			action = trUI("执行")
		}
		blocked := len(ids) == 0 || strings.TrimSpace(cmd) == "" || confirm && !st.DangerAck || cb.OnExecute == nil
		if taskAction(u, p, "snippet-execute", action, true, false, st.Busy, blocked).Clicked() && !blocked && !st.Busy {
			st.leaveRun()
			cb.OnExecute(cmd, sn.AutoEnter, ids)
		}
	})
}

func renderSnippetParamField(u *ui.Context, p theme.Palette, st *SnippetDrawerState, v core.TemplateVar) {
	value, ok := st.ParamValues[v.Name]
	if !ok {
		value = v.Default
	}
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, v.Name).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary)
		ui.TextInputBase(u.Key("arg:"+v.Name), &value).Label(trUI("参数 ")+v.Name).
			Placeholder(v.Default).PlaceholderColor(p.TextMuted).Height(controlSize(u, 36)).
			FillWidth().Padding(0, 11).Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong).
			Font(theme.ContextMono(u)).FontSize(12).OnChange(func() {
			if !st.RunModalOpen {
				return
			}
			if st.ParamValues == nil {
				st.ParamValues = make(map[string]string)
			}
			st.ParamValues[v.Name] = value
			st.DangerAck = false
		})
	})
}

func renderSnippetTargets(u *ui.Context, st *SnippetDrawerState, cb SnippetPanelCallbacks) {
	p := cb.Palette
	ui.Column(u).Gap(6).FillWidth().Children(func() {
		ui.Text(u, trUI("目标会话")).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
		if len(cb.Targets) == 0 {
			ui.Text(u, trUI("暂无可选会话")).FontSize(12).TextColor(p.TextSecondary)
			return
		}
		ui.Row(u).Gap(6).Wrap().Children(func() {
			if taskAction(u, p, "snippet-target-active", trUI("仅当前会话"), false, false, false,
				!slices.ContainsFunc(cb.Targets, func(target SnippetTargetSession) bool {
					return target.Connected && target.IsActive && target.ID != ""
				})).Clicked() {
				st.selectRunTargets(cb.Targets, false)
			}
			if taskAction(u, p, "snippet-target-all", trUI("全部已连会话"), false, false, false,
				!slices.ContainsFunc(cb.Targets, func(target SnippetTargetSession) bool {
					return target.Connected && target.ID != ""
				})).Clicked() {
				st.selectRunTargets(cb.Targets, true)
			}
		})
		for _, target := range cb.Targets {
			// Session IDs are unique. Endpoint and title are already display-safe.
			checked := target.Connected && st.TargetSessionIDs[target.ID]
			row := applyPressMicro(u, ui.ButtonBase(u.Key("target:"+target.ID)).Role(ui.RoleCheckBox).
				Label(target.Title).Checked(checked).Disabled(!target.Connected || target.ID == "").DimDisabled(false).
				MinHeight(controlSize(u, 40)).Padding(5, 10).Gap(8).AlignItems(ui.Center).FillWidth().Radius(7))
			if checked {
				row.Background(p.RowSelect)
			} else if row.Hovered() {
				row.Background(p.Hover)
			} else {
				row.Background(p.SubSheet)
			}
			row.Children(func() {
				renderCheckSquare(u, p, checked, p.Live)
				ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ink := p.TextPrimary
					if !target.Connected {
						ink = p.TextSecondary
					}
					ui.Text(u, target.Title).FontSize(12).FontWeight(500).TextColor(ink).SingleLine().Ellipsis("…")
					if target.Endpoint != "" {
						ui.Text(u, target.Endpoint).Font(theme.ContextMono(u)).FontSize(11).TextColor(p.TextSecondary).
							SingleLine().TruncateMiddle().Tooltip(target.Endpoint)
					}
				})
				if target.Connected {
					renderTaskBadge(u, trUI("已连接"), p.LiveSoft, p.Live)
				} else {
					renderTaskBadge(u, trUI("未连接"), p.Dock, p.TextMuted)
				}
			})
			if row.Clicked() && target.Connected && target.ID != "" && !st.Busy {
				if checked {
					delete(st.TargetSessionIDs, target.ID)
				} else {
					if st.TargetSessionIDs == nil {
						st.TargetSessionIDs = make(map[string]bool)
					}
					st.TargetSessionIDs[target.ID] = true
				}
				st.DangerAck = false
			}
		}
	})
}

const snippetDangerHeight float32 = 48

func renderSnippetDangerAck(u *ui.Context, p theme.Palette, st *SnippetDrawerState, dangerous bool) {
	label := trUI("我已核对命令和目标会话")
	ui.Column(u).Padding(0, 16, 8, 16).FillWidth().Children(func() {
		ack := applyPressMicro(u, ui.ButtonBase(u.Key("snippet-danger-ack")).Role(ui.RoleCheckBox).
			Checked(st.DangerAck).Label(label).Disabled(st.Busy).Height(snippetDangerHeight).
			Padding(0, 10).Gap(8).AlignItems(ui.Center).FillWidth().Radius(8).
			Background(p.VermilionSoft).Border(1, p.Vermilion).FocusRingColor(p.Vermilion))
		ack.Children(func() {
			renderCheckSquare(u, p, st.DangerAck, p.Vermilion)
			ui.Column(u).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := trUI("执行前确认")
				if dangerous {
					title = trUI("高危命令")
				}
				ui.Text(u, title).FontSize(11.5).FontWeight(600).TextColor(p.Vermilion)
				ui.Text(u, label).FontSize(12).TextColor(p.TextPrimary)
			})
		})
		if ack.Clicked() {
			st.DangerAck = !st.DangerAck
		}
	})
}

func taskAction(u *ui.Context, p theme.Palette, key, label string, primary, danger, busy, disabled bool) ui.Element {
	btn := assetAction(u, p, key, label, primary, danger, busy).DimDisabled(false)
	if disabled && !busy {
		btn.Disabled(true).Opacity(0.54)
	}
	return btn
}

func taskFooterHeight(u *ui.Context) float32 { return controlSize(u, 30) + 16 }

func renderTaskFooter(u *ui.Context, p theme.Palette, build func()) {
	ui.Row(u).Height(taskFooterHeight(u)).Padding(0, 16).Gap(7).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(build)
}

func renderTaskBadge(u *ui.Context, label string, bg, fg ui.Color) ui.Element {
	var text ui.Element
	ui.Row(u).MaxWidth(144).MinWidth(0).Padding(2, 6).AlignItems(ui.Center).Radius(5).Background(bg).Children(func() {
		text = ui.Text(u, label).MinWidth(0).SingleLine().Ellipsis("…").FontSize(11).TextColor(fg)
	})
	return text
}
