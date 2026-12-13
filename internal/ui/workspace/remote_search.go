package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"mewossh/internal/filesearch"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

type remoteSearchState struct {
	tab                  *SessionTab
	open, focus, stopped bool
	root                 string
	options, previous    filesearch.Options
	result               filesearch.Result
	message              string
	list                 ui.ListState
	job                  context.Context
	cancel               context.CancelFunc
}

func (s *remoteSearchState) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.job, s.cancel = nil, nil
}

func (c *Controller) openRemoteSearch(tab *SessionTab) {
	if tab == nil || tab.IsLocal || c.hasBlockingOverlay(tab) {
		return
	}
	if tab.SFTPSvc == nil {
		c.PushToast(ToastInfo, trUI("SFTP 通道未就绪"))
		return
	}
	root := tab.RemoteCWD
	if root == "" {
		root = "."
	}
	if c.remoteSearch == nil || c.remoteSearch.tab != tab || c.remoteSearch.root != root {
		c.remoteSearch = &remoteSearchState{
			tab: tab, root: root,
			options: filesearch.Options{MaxDepth: 4, MaxResults: 200, AllLines: true, SkipInaccessible: true},
		}
	}
	c.remoteSearch.open, c.remoteSearch.focus = true, true
}

func (s *remoteSearchState) empty() bool {
	return s.options.NamePattern == "" && s.options.ContentQuery == ""
}

func (c *Controller) startRemoteSearch(s *remoteSearchState) {
	if !s.open || s.job != nil || s.empty() {
		return
	}
	s.previous, s.stopped = s.options, false
	s.result, s.message, s.list = filesearch.Result{}, "", ui.ListState{}
	svc := s.tab.SFTPSvc
	if svc == nil {
		s.message = trUI("SFTP 通道未就绪")
		return
	}
	plan, err := filesearch.New(s.options)
	if err != nil {
		s.message = trUI(err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	s.job, s.cancel = ctx, cancel
	go func() {
		defer cancel()
		var found filesearch.Result
		err := svc.WithTransfer(ctx, func(job context.Context, ftp *mewosftp.Service) error {
			var searchErr error
			found, searchErr = plan.Run(job, ftp, s.root, filesearch.View{})
			return searchErr
		})
		c.PostTabUI(s.tab, func() {
			if c.remoteSearch != s || s.job != ctx || !s.open {
				return
			}
			s.stop()
			if svc != s.tab.SFTPSvc {
				return
			}
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				s.message = trUI("搜索超时，请缩小范围后重试")
			case err != nil:
				s.message = trUI("搜索失败：") + trUI(vault.SanitizeLogText(err.Error()))
			default:
				s.result = found
			}
		})
	}()
}

func (c *Controller) openSearchHit(s *remoteSearchState, m filesearch.Match) {
	tab := s.tab
	if !m.IsDir && tab.EditorLoading {
		return
	}
	// Both sides of a dual session are terminal-only. Keep the focused
	// session active when switching to its file browser or editor.
	if c.SplitSessionMode && tabUsesMainWindow(tab) && c.FocusedSession() == tab {
		c.CloseDualSessionSplit()
	}
	if m.IsDir {
		tab.SFTPFilter, tab.PathEditMode, tab.sftpLocalSide = "", false, false
		c.StageMode = 1
		c.readSFTPDirectory(tab, m.Path, true, false)
	} else {
		c.OpenFileInEditorAt(tab, mewosftp.FileEntry{Name: m.Name, FullPath: m.Path, SizeBytes: m.Size}, true, m.Line, 1)
	}
	s.open = false
}

func (c *Controller) renderRemoteSearch(u *ui.Context, p theme.Palette) {
	s := c.remoteSearch
	sp := flatSettingsPalette(p)
	_, h := u.Size()
	renderModalShell(u.Key("remote-search-"+s.tab.ID), p, &s.open, 654, func() {
		ui.Column(u).FillWidth().Height(min(552, h-28)).Children(func() {
			ui.Row(u).FillWidth().Height(52).Padding(0, 12, 0, 18).Gap(9).AlignItems(ui.Center).Children(func() {
				ui.Icon(u, theme.IconSearch).FontSize(17).TextColor(p.Accent)
				ui.Text(u, trUI("搜索远端文件")).FontWeight(600).FontSize(15).TextColor(p.TextPrimary)
				dir := c.displayFileLabel(s.tab, s.root)
				ui.Text(u, dir).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary)
				if closeButton(u, p, "close-search", trUI("关闭搜索"), 32).Clicked() {
					s.open = false
				}
			})
			submit := false
			ui.Column(u).FillWidth().Padding(0, 16, 12, 16).Gap(9).Children(func() {
				field := func(key, label, hint string, value *string) ui.Element {
					var input ui.Element
					box := ui.Row(u.Key(key)).FillWidth().Height(controlSize(u, 38)).AlignItems(ui.Center).
						Padding(0, 11).Gap(10).Radius(8).Background(p.SubSheet).Border(1, p.BorderSubtle)
					box.Children(func() {
						ui.Text(u, label).Width(38).FontSize(12).FontWeight(500).TextColor(p.TextSecondary).OnClick(func() { input.Focus() })
						input = ui.TextInputBase(u.Key(key+"-value"), value).Label(label).Placeholder(hint).
							PlaceholderColor(p.TextMuted).CaretWidth(slimTextCaretWidth).Grow(1).MinWidth(0).FontSize(13)
						if input.Focused() {
							box.Border(1, p.Accent)
						}
						input.OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter {
								return false
							}
							*value = k.Text()
							c.startRemoteSearch(s)
							return true
						})
					})
					return input
				}
				name := field("name", trUI("文件名"), trUI("名称或通配符，如 *.conf"), &s.options.NamePattern)
				if s.focus {
					name.Focus()
					s.focus = false
				}
				field("content", trUI("内容"), trUI("输入要查找的文字"), &s.options.ContentQuery)
				ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					depths := []int{1, 4, 8}
					idx := slices.Index(depths, s.options.MaxDepth)
					renderSettingsFlatSegmented(u, sp, "depth", []string{trUI("本层"), trUI("4 层"), trUI("8 层")}, idx, false, func(i int) { s.options.MaxDepth = depths[i] })
					sensitive := s.options.CaseSensitive
					b := applyPressMicro(u, ui.ButtonBase(u.Key("case")).Label(trUI("区分大小写")).Tooltip(trUI("区分大小写")).AccessSelected(sensitive).Size(36, 34).Radius(7).Center())
					ink := p.TextSecondary
					if sensitive {
						b.Background(p.AccentSoft)
						ink = p.Accent
					} else if b.Hovered() {
						b.Background(p.Hover)
					}
					b.Children(func() { ui.Text(u, "Aa").FontSize(14).FontWeight(600).TextColor(ink) })
					if b.Clicked() {
						s.options.CaseSensitive = !sensitive
					}
					ui.Box(u).Grow(1)
					if s.job != nil {
						if settingsButton(u, sp, "cancel", trUI("停止"), settingsNeutral, nil, false, false).Clicked() {
							s.stop()
							s.stopped = true
						}
					} else if settingsButton(u, sp, "submit", trUI("搜索"), settingsPrimary, theme.IconSearch, false, s.empty()).Clicked() {
						submit = true
					}
				})
			})
			if s.previous != s.options {
				s.previous, s.stopped = s.options, false
				s.stop()
				s.message = ""
				s.result = filesearch.Result{}
			}
			if submit {
				c.startRemoteSearch(s)
			}
			ui.Box(u).FillWidth().Height(1).Background(p.BorderSubtle)
			matches := s.result.Matches
			ui.Row(u).FillWidth().Height(38).AlignItems(ui.Center).Gap(7).Padding(0, 18).Children(func() {
				label, ink := trUI("输入文件名或内容后按 Enter"), p.TextSecondary
				switch {
				case s.job != nil:
					ui.Spinner(u).FontSize(14).TextColor(p.Accent)
					label = trUI("正在搜索…")
				case s.message != "":
					label = c.displayFileLabel(s.tab, s.message)
					ink = p.Vermilion
				case s.stopped:
					label = trUI("已停止搜索")
				case matches != nil:
					label = fmt.Sprintf(trUI("%d 条结果"), len(matches))
					if len(matches) == 0 {
						label = trUI("未找到匹配项")
					}
					if s.result.Truncated {
						label += trUI(" · 已达范围上限")
					}
					if s.result.Skipped > 0 {
						label += fmt.Sprintf(trUI(" · 跳过 %d 项"), s.result.Skipped)
					}
				case s.options.ContentQuery != "":
					label = fmt.Sprintf(trUI("搜索 %d KiB 以内的文本文件"), filesearch.MaxText>>10)
				}
				ui.Text(u, label).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(label).FontSize(12).TextColor(ink)
			})
			ui.List(u.Key("matches"), &s.list, len(matches), func(i int) {
				m := matches[i]
				location := c.displayFileLabel(s.tab, m.Path)
				if m.Line > 0 {
					location += fmt.Sprintf(":%d", m.Line)
				}
				row := ui.ButtonBase(u.Key(i)).Label(location).Height(54).FillWidth().Padding(0, 17).
					Gap(10).AlignItems(ui.Center).Disabled(s.tab.EditorLoading && !m.IsDir)
				if row.Hovered() || row.Focused() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					icon := theme.IconFile
					if m.IsDir {
						icon = theme.IconFolder
					}
					ui.Icon(u, icon).FontSize(16).TextColor(p.Accent)
					ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(u, location).FillWidth().SingleLine().TruncateMiddle().Tooltip(location).FontSize(13).FontWeight(500).TextColor(p.TextPrimary)
						if m.Snippet != "" && !c.PrivacyMask {
							ui.Text(u, strings.TrimSpace(m.Snippet)).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").FillWidth()
						}
					})
					ui.Icon(u, theme.IconChevronR).FontSize(14).TextColor(p.TextMuted)
				})
				if row.Clicked() {
					c.openSearchHit(s, m)
				}
			}).FillWidth().Grow(1).MinHeight(0)
		})
	}, trUI("搜索远端文件"))
	if !s.open {
		s.stop()
	}
}
