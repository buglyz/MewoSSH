package workspace

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"mewossh/internal/ai/safety"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

type tailViewer struct {
	tab                      *SessionTab
	path, query, filter, err string
	pattern                  *regexp.Regexp
	cancel                   context.CancelFunc
	loaded, paused           bool
	rows, visible            []string
	list                     ui.ListState
}

func (c *Controller) closeTail() {
	if v := c.tail; v != nil {
		v.cancel()
		c.tail = nil
	}
}

func (c *Controller) followLog(tab *SessionTab, path string) {
	svc := tab.SFTPSvc
	if svc == nil {
		c.PushToast(ToastError, trUI("SFTP 通道未就绪"))
		return
	}
	c.closeTail()
	ctx, cancel := context.WithCancel(context.Background())
	v := &tailViewer{tab: tab, path: path, cancel: cancel}
	c.tail = v
	go func() {
		defer cancel()
		err := svc.FollowText(ctx, path, func(text string, reset bool) {
			text = safety.StripANSI(text)
			c.PostTabUI(tab, func() {
				if c.tail == v && tab.SFTPSvc == svc {
					v.append(text, reset)
				}
			})
		})
		if err != nil && ctx.Err() == nil {
			c.PostTabUI(tab, func() {
				if c.tail == v {
					v.err = trUI(vault.SanitizeLogText(err.Error()))
				}
			})
		}
	}()
}

// Keep a frozen view while paused; the live buffer continues to advance.
func (v *tailViewer) append(text string, reset bool) {
	if reset {
		v.rows = nil
	}
	if n := len(v.rows); n > 0 {
		text = v.rows[n-1] + text
		v.rows = v.rows[:n-1]
	}
	v.rows = append(v.rows, strings.Split(text, "\n")...)
	bytes := 0
	for i := len(v.rows) - 1; i >= 0; i-- {
		line := v.rows[i]
		if len(line) > 4096 {
			j := len(line) - 4096
			for !utf8.RuneStart(line[j]) {
				j++
			}
			v.rows[i] = "…" + line[j:]
		}
		bytes += len(v.rows[i])
		if len(v.rows)-i > 2000 || bytes > 512<<10 {
			v.rows = v.rows[i+1:]
			break
		}
	}
	v.loaded = true
	if !v.paused {
		v.showLatest()
	}
}

func (v *tailViewer) showLatest() {
	v.visible = append(v.visible[:0], v.rows...)
	if n := len(v.visible); n > 0 && v.visible[n-1] == "" {
		v.visible = v.visible[:n-1]
	}
	v.list.ScrollToEnd()
}

func (v *tailViewer) spans(line string, p theme.Palette) []ui.Span {
	if v.filter != v.query {
		v.pattern = nil
		v.filter = v.query
		if v.query != "" {
			v.pattern, _ = regexp.Compile("(?i)" + regexp.QuoteMeta(v.query))
		}
	}
	if v.pattern == nil {
		return []ui.Span{{Text: line}}
	}
	var spans []ui.Span
	start := 0
	for _, hit := range v.pattern.FindAllStringIndex(line, 128) {
		spans = append(spans, ui.Span{Text: line[start:hit[0]]}, ui.Span{Text: line[hit[0]:hit[1]], Color: p.Accent, Weight: 700})
		start = hit[1]
	}
	return append(spans, ui.Span{Text: line[start:]})
}

func (c *Controller) renderTail(u *ui.Context, p theme.Palette) {
	v := c.tail
	open := true
	_, h := u.Size()
	sp := flatSettingsPalette(p)
	renderModalShell(u.Key("live-log"), p, &open, 900, func() {
		ui.Column(u).FillWidth().Height(min(610, h-28)).Padding(14).Gap(10).Children(func() {
			ui.Row(u).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
				ui.Icon(u, theme.IconActivity).FontSize(16).TextColor(p.Accent)
				ui.Text(u, trUI("实时日志")).FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				display := c.displayFileLabel(v.tab, v.path)
				ui.Text(u, display).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(display).Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextSecondary)
				if closeButton(u, p, "close-tail", trUI("关闭日志"), 32).Clicked() {
					open = false
				}
			})
			ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Row(u).Grow(1).MinWidth(0).Height(34).AlignItems(ui.Center).Gap(6).Padding(0, 9).Radius(7).Border(1, p.BorderSubtle).Background(p.SubSheet).Children(func() {
					ui.Icon(u, theme.IconSearch).FontSize(14).TextColor(p.TextMuted)
					ui.TextInputBase(u.Key("log-search"), &v.query).Label(trUI("高亮关键词")).Placeholder(trUI("高亮关键词")).Grow(1).MinWidth(0)
				})
				text, icon := trUI("暂停滚动"), theme.IconPause
				if v.paused {
					text, icon = trUI("回到最新"), theme.IconPlay
				}
				if settingsButton(u, sp, "pause-log", text, settingsNeutral, icon, false, !v.loaded).Clicked() {
					v.paused = !v.paused
					if !v.paused {
						v.showLatest()
					}
				}
			})
			if v.err != "" {
				ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(u, c.displayFileLabel(v.tab, v.err)).Grow(1).MinWidth(0).TextColor(p.Vermilion).FontSize(12)
					if settingsButton(u, sp, "retry", trUI("重试"), settingsNeutral, theme.IconRefresh, false, false).Clicked() {
						c.followLog(v.tab, v.path)
					}
				})
			} else if !v.loaded {
				ui.Spinner(u).FontSize(16).TextColor(p.Accent)
			}
			ui.List(u.Key("log-lines"), &v.list, len(v.visible), func(i int) {
				line := strings.TrimRight(v.visible[i], "\r")
				line, _ = safety.SanitizeContext(line, c.PrivacyMask)
				if c.PrivacyMask {
					line = c.displayFileLabel(v.tab, line)
				}
				ui.RichText(u, v.spans(line, p)...).FillWidth().MinHeight(22).Padding(2, 8).Font(theme.ContextMono(u)).FontSize(12.5).LineHeight(1.4).TextColor(p.TextPrimary).Selectable()
			}).Background(p.SubSheet).FillWidth().Grow(1).MinHeight(0).Radius(7).Clip()
			if v.loaded {
				ui.Text(u, fmt.Sprintf(trUI("缓冲区 · %d 行"), len(v.visible))).FontSize(11).TextColor(p.TextMuted)
			}
		})
	}, trUI("实时日志"))
	if !open {
		c.closeTail()
	}
}
