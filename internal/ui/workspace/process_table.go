package workspace

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/monitor"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

type processTable struct {
	requested bool
	sampledAt int64
	cancel    context.CancelFunc
	list      *monitor.ProcessList
	confirm   *monitor.Process
	ending    int
	message   string
	failed    bool

	order, renderedOrder serverOrder
	query, filter        string
	page                 int
	masked               bool
	rows                 []serverRow
}

func (s *processTable) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	*s = processTable{}
}

func (key serverRouteViewKey) processTarget() monitor.ProcessTarget {
	if key.tab.IsLocal {
		return monitor.ProcessTarget{Local: true}
	}
	if key.canCollect() && key.dial.Client != nil && key.dial.Client.Conn != nil {
		return monitor.ProcessTarget{Client: key.dial.Client}
	}
	return monitor.ProcessTarget{}
}

func (c *Controller) loadProcessTable(key serverRouteViewKey, s *processTable) {
	target := key.processTarget()
	if s.cancel != nil || !target.Local && target.Client == nil {
		return
	}
	s.requested = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go func() {
		list, err := target.List(ctx)
		c.postServerInfo(ctx, key, func() {
			cancel()
			s.cancel = nil
			if err != nil {
				s.failed = true
				s.message = trUI("进程列表读取失败，请刷新重试")
				return
			}
			s.list = &list
			s.sampledAt = time.Now().Unix()
			s.rows = nil
		})
	}()
}

func (c *Controller) endServerProcess(key serverRouteViewKey, s *processTable, proc monitor.Process) {
	target := key.processTarget()
	if s.cancel != nil || !c.ServerInfoModalOpen || key.tab != c.ActiveSession() || key.dial != key.tab.DialRes || !target.CanEnd(proc) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.ending, s.message = cancel, proc.PID, ""
	go func() {
		err := target.End(ctx, proc)
		c.postServerInfo(ctx, key, func() {
			cancel()
			s.cancel, s.ending = nil, 0
			s.failed = err != nil
			switch {
			case err == nil:
				s.message = fmt.Sprintf(trUI("已结束进程 %d"), proc.PID)
			case errors.Is(err, monitor.ErrProcessChanged):
				s.message = trUI("进程已退出或发生变化，已取消操作")
			case errors.Is(err, monitor.ErrProcessDenied):
				s.message = trUI("权限不足或进程受保护")
			case errors.Is(err, monitor.ErrProcessPending):
				s.message = trUI("已请求退出，进程仍在运行")
			default:
				s.message = trUI("未确认进程退出，请刷新查看")
			}
			c.loadProcessTable(key, s)
		})
	}()
}

func (c *Controller) renderEndProcess(u *ui.Context, p theme.Palette, key serverRouteViewKey, s *processTable) {
	proc := *s.confirm
	host := trUI("本机")
	if !key.tab.IsLocal {
		host = c.displaySessionName(key.tab)
		addr := c.maskEndpoint(key.tab.ConnCfg.Username, key.tab.ConnCfg.Host, key.tab.ConnCfg.Port)
		if host != addr {
			host = firstServerValue(host, trUI("SSH 远端")) + " · " + addr
		}
	}
	open := true
	sp := flatSettingsPalette(p)
	renderModalShell(u.Key("confirm-process"), p, &open, 418, func() {
		ui.Column(u).FillWidth().Padding(18).Gap(12).Children(func() {
			ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(u, theme.IconAlert).FontSize(18).TextColor(p.Vermilion)
				ui.Text(u, trUI("结束进程？")).FontSize(16).FontWeight(600).TextColor(p.TextPrimary)
			})
			ui.Column(u).FillWidth().Background(p.SubSheet).Radius(8).Padding(12).Gap(6).Children(func() {
				ui.Text(u, vault.RedactDisplay(proc.Command, c.PrivacyMask)).FillWidth().FontSize(14).FontWeight(600).SingleLine().TruncateMiddle().TextColor(p.TextPrimary)
				ui.Text(u, fmt.Sprintf("PID %d", proc.PID)).FontSize(12).TextColor(p.TextSecondary)
				ui.Text(u, host).FillWidth().FontSize(12).SingleLine().TruncateMiddle().Tooltip(host).TextColor(p.TextSecondary)
			})
			ui.Text(u, trUI("未保存的更改可能会丢失。")).FontSize(13).TextColor(p.TextSecondary)
			ui.Row(u).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if settingsButton(u, sp, "cancel-process", trUI("取消"), settingsNeutral, nil, false, false).AutoFocus().Clicked() {
					open = false
				}
				if settingsButton(u, sp, "confirm-end", trUI("确认结束"), settingsDanger, nil, false, s.cancel != nil).Clicked() {
					open = false
					c.endServerProcess(key, s, proc)
				}
			})
		})
	}, trUI("结束进程"))
	if !open {
		s.confirm = nil
	}
}

func processPercent(value float64, unknown bool) serverCell {
	if unknown {
		return serverCell{}
	}
	return serverCell{fmt.Sprintf("%.1f%%", value), value}
}

func processRows(processes []monitor.Process, mask bool, filter string, cols []serverColumn, order serverOrder) []serverRow {
	rows := make([]serverRow, 0, len(processes))
	for i := range processes {
		proc := &processes[i]
		user := serverIPDisplay(proc.User, mask)
		name := vault.RedactDisplay(proc.Command, mask)
		pid := strconv.Itoa(proc.PID)
		if filter != "" && !strings.Contains(strings.ToLower(pid+" "+user+" "+name), filter) {
			continue
		}
		rows = append(rows, serverRow{cells: []serverCell{
			{pid, float64(proc.PID)}, textValue(user), processPercent(proc.CPUPct, proc.CPUUnknown), processPercent(proc.MemPct, proc.MemoryUnknown), textValue(name),
		}, process: proc})
	}
	order.sort(rows, cols)
	return rows
}

// Older and limited hosts may only have ranked samples. They carry no
// start identity, so these remain view-only until a full query succeeds.
func rankedProcesses(tab *SessionTab, order serverOrder) []monitor.Process {
	m := tab.Metrics
	d := serverDetail(m)
	ranked := d.TopCPU
	if (order.column == 3 || len(ranked) == 0) && len(d.TopMemory) > 0 {
		ranked = d.TopMemory
	}
	items := make([]monitor.Process, 0, len(ranked))
	for _, proc := range ranked {
		items = append(items, monitor.Process{ProcessMetric: proc, CPUUnknown: tab.IsLocal && runtime.GOOS == "windows"})
	}
	if len(items) == 0 {
		for _, proc := range m.Processes {
			items = append(items, monitor.Process{ProcessMetric: core.ProcessMetric{PID: proc.PID, User: proc.User, CPUPct: proc.CPUPct, MemPct: proc.MemPct, Command: proc.Command}})
		}
	}
	return items
}

func (c *Controller) renderProcessTable(u *ui.Context, p theme.Palette, tab *SessionTab, v *serverInfoView) {
	s := &v.processes
	key := serverRouteViewKey{tab, tab.DialRes}
	if !s.requested {
		c.loadProcessTable(key, s)
	}
	d := serverDetail(tab.Metrics)
	target := key.processTarget()
	if !s.order.active {
		s.order.selectColumn(2, serverUsage)
		if tab.IsLocal && runtime.GOOS == "windows" {
			s.order.selectColumn(3, serverUsage)
		}
	}
	cols := []serverColumn{{"PID", 70, serverNumber}, {trUI("用户"), 96, serverText}, {"CPU %", 82, serverUsage}, {trUI("内存 %"), 86, serverUsage}, {trUI("进程名"), 160, serverText}, {trUI("操作"), 66, serverAction}}
	ui.Column(u).FillWidth().MinWidth(0).Padding(12, 14).Gap(9).Radius(theme.RadiusGroup).Background(p.SubSheet).Children(func() {
		ui.Row(u).FillWidth().AlignItems(ui.Center).Wrap().Gap(10).Children(func() {
			total := serverCount(d.TotalProcesses, d.HasProcessCounts || d.TotalProcesses > 0)
			if s.list != nil {
				total = strconv.Itoa(len(s.list.Items))
				if s.list.HasCounts {
					d.HasProcessCounts = true
					d.RunningProcesses, d.ZombieProcesses = s.list.Running, s.list.Zombies
				}
				if s.list.Truncated {
					total += "+"
				}
			}
			for _, item := range []serverInfoRow{{trUI("总进程"), total}, {trUI("运行中"), serverCount(d.RunningProcesses, d.HasProcessCounts)}, {trUI("僵尸进程"), serverCount(d.ZombieProcesses, d.HasProcessCounts)}} {
				if item.value == "—" && item.label != trUI("总进程") {
					continue
				}
				ui.Row(u).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(u, item.label).FontSize(12).TextColor(p.TextSecondary)
					ui.Text(u, item.value).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
				})
			}
			if s.cancel != nil {
				ui.Spinner(u).FontSize(13).TextColor(p.Accent)
			}
			ui.Spacer(u)
			ui.Row(u).Width(194).Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(p.Island).Border(1, p.BorderSubtle).Radius(7).Children(func() {
				ui.Icon(u, theme.IconSearch).FontSize(13).TextColor(p.TextMuted)
				ui.TextInputBase(u.Key("process-search"), &s.query).Label(trUI("筛选进程")).Placeholder(trUI("名称、PID 或用户")).FontSize(12).Grow(1).MinWidth(0).TextColor(p.TextPrimary).PlaceholderColor(p.TextMuted)
				if s.query != "" && closeButton(u, p, "clear-proc-search", trUI("清除搜索"), 20).Clicked() {
					s.query = ""
				}
			})
		})
		if s.message != "" {
			color := p.Live
			if s.failed {
				color = p.Vermilion
			}
			ui.Text(u, s.message).FontSize(12).TextColor(color)
		}
		filter := strings.ToLower(strings.TrimSpace(s.query))
		if s.order != s.renderedOrder || filter != s.filter || s.masked != c.PrivacyMask {
			s.page = 0
			s.rows = nil
			s.renderedOrder, s.filter, s.masked = s.order, filter, c.PrivacyMask
		}
		if s.list == nil {
			s.rows = processRows(rankedProcesses(tab, s.order), c.PrivacyMask, filter, cols, s.order)
		} else if s.rows == nil {
			s.rows = processRows(s.list.Items, c.PrivacyMask, filter, cols, s.order)
		}
		const perPage = 8
		n := len(s.rows)
		pages := max(1, (n+perPage-1)/perPage)
		s.page = max(0, min(s.page, pages-1))
		start := s.page * perPage
		end := min(start+perPage, n)
		renderServerTable(u, p, "srv-procs", cols, s.rows[start:end], &s.order, func(proc *monitor.Process) {
			enabled := target.CanEnd(*proc) && s.cancel == nil && s.list != nil
			b := ui.ButtonBase(u.Key(proc.PID)).Height(min(controlSize(u, 26), 38)).FillWidth().Radius(6).Justify(ui.Start).AlignItems(ui.Center).Label(fmt.Sprintf(trUI("结束进程 %d"), proc.PID)).Disabled(!enabled)
			ink := p.TextMuted
			if enabled {
				ink = p.TextSecondary
				if b.Hovered() || b.Focused() {
					ink = p.Vermilion
					b.Background(p.Hover)
				}
			}
			b.Children(func() {
				if s.ending == proc.PID {
					ui.Spinner(u).FontSize(13).TextColor(p.Accent)
				} else {
					ui.Text(u, trUI("结束")).FontSize(12).TextColor(ink)
				}
			})
			if b.Clicked() && enabled {
				selected := *proc
				s.confirm = &selected
			}
		})
		if n == 0 && s.cancel == nil {
			label := trUI("暂无进程数据")
			if filter != "" {
				label = trUI("没有匹配的进程")
			}
			renderServerQuiet(u, p, label)
		}
		if pages > 1 {
			ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(u, fmt.Sprintf("%d–%d / %d", start+1, end, n)).FontSize(12).TextColor(p.TextSecondary)
				ui.Spacer(u)
				if renderServerAction(u, p, "prev-page", trUI("上一页"), nil, s.page == 0, false).Clicked() {
					s.page--
				}
				if renderServerAction(u, p, "next-page", trUI("下一页"), nil, s.page == pages-1, false).Clicked() {
					s.page++
				}
			})
		}
	})
}
