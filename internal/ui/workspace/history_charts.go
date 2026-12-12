package workspace

import (
	"fmt"
	"math"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

type metricPoint struct {
	at     time.Time
	values [5]float64
}
type metricHistory struct {
	points []metricPoint
	window int
}

func (h *metricHistory) add(m core.HostMetricsSnapshot, at time.Time) {
	if m.Unsupported {
		return
	}
	p := metricPoint{at: at, values: [5]float64{-1, -1, -1, -1, -1}}
	if m.CPUAvailable {
		p.values[0] = m.CPUPercent
	}
	if m.MemTotalBytes > 0 {
		p.values[1] = 100 * float64(m.MemUsedBytes) / float64(m.MemTotalBytes)
	}
	if m.DiskTotalBytes > 0 {
		p.values[2] = m.DiskUsedPct
	}
	if m.NetRateReady {
		p.values[3], p.values[4] = float64(m.NetRxBps), float64(m.NetTxBps)
	}
	pts := h.points
	for len(pts) > 0 && (len(pts) >= 400 || at.Sub(pts[0].at) > 15*time.Minute) {
		pts = pts[1:]
	}
	h.points = append(pts, p)
}

func renderHistoryCharts(u *ui.Context, p theme.Palette, tab *SessionTab) {
	h := &tab.history
	renderSettingsFlatSegmented(u, flatSettingsPalette(p), "history-period", []string{trUI("1 分钟"), trUI("5 分钟"), trUI("15 分钟")}, h.window, true, func(i int) { h.window = i })
	if len(h.points) == 0 {
		status := metricStatus(tab)
		if status == "" {
			status = trUI("等待首次采样")
		}
		ui.Text(u, status).FontSize(13).TextColor(p.TextSecondary)
		return
	}
	end := h.points[len(h.points)-1].at
	start := end.Add(-time.Duration([]int{1, 5, 15}[h.window]) * time.Minute)
	points := h.points
	for len(points) > 0 && points[0].at.Before(start) {
		points = points[1:]
	}
	for i, name := range []string{"CPU", trUI("内存"), trUI("磁盘"), trUI("下行"), trUI("上行")} {
		ink := []ui.Color{p.Accent, ui.Hex("#8A91EB"), ui.Hex("#D59038"), p.Live, p.Accent}[i]
		maxValue := 100.0
		format := func(value float64) string {
			if value < 0 {
				return "—"
			}
			if i >= 3 {
				return sampledNetworkRate(true, uint64(value))
			}
			return fmt.Sprintf("%.1f%%", value)
		}
		peak := -1.0
		for _, pt := range points {
			peak = max(peak, pt.values[i])
		}
		if i >= 3 {
			maxValue = max(1, peak)
		}
		ui.Column(u.Key(i)).FillWidth().Padding(12).Gap(7).Background(p.SubSheet).Radius(9).Children(func() {
			ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(u, name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(u, format(points[len(points)-1].values[i])).FontSize(12).TextColor(ink)
				ui.Spacer(u)
				ui.Text(u, trUI("峰值 ")+format(peak)).FontSize(11.5).TextColor(p.TextSecondary)
			})
			ui.Box(u).FillWidth().Height(66).Draw(func(canvas *ui.Painter, r ui.Rect) {
				for j := 0; j < 3; j++ {
					y := r.Y + float32(j)*r.H/2
					canvas.Line(r.X, y, r.X+r.W, y, 1, p.BorderSubtle)
				}
				segment := make([][2]float32, 0, len(points))
				flush := func() {
					if len(segment) > 1 {
						canvas.StrokePolyline(segment, 1.8, ink)
					} else if len(segment) == 1 {
						canvas.Fill(ui.Rect{X: segment[0][0] - 2, Y: segment[0][1] - 2, W: 4, H: 4}, ink, 2)
					}
					segment = segment[:0]
				}
				var last time.Time
				for _, pt := range points {
					v := pt.values[i]
					if v < 0 || math.IsNaN(v) {
						flush()
						continue
					}
					if len(segment) > 0 && pt.at.Sub(last) >= 10*time.Second {
						flush()
					}
					x := r.X + 2 + (r.W-4)*float32(pt.at.Sub(start))/float32(end.Sub(start))
					y := r.Y + 2 + (r.H-4)*(1-float32(min(1, v/maxValue)))
					segment = append(segment, [2]float32{x, y})
					last = pt.at
				}
				flush()
			})
			ui.Row(u).FillWidth().Children(func() {
				ui.Text(u, start.Format("15:04:05")).FontSize(11).TextColor(p.TextMuted)
				ui.Spacer(u)
				ui.Text(u, end.Format("15:04:05")).FontSize(11).TextColor(p.TextMuted)
			})
		})
	}
}
