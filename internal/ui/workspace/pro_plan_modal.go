package workspace

import (
	"context"
	"fmt"
	"time"

	mewosftp "mewossh/internal/sftp"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type ProPlanModal struct {
	Open                 bool
	loading, unavailable bool
	cancel               context.CancelFunc
	plan                 mewosync.BillingPlanInfo
}

func (c *Controller) OpenProPlanModal() {
	st := &c.ProPlanModal
	if st.cancel != nil {
		st.cancel()
	}
	st.Open, st.unavailable = true, false
	if c.CaptureMetrics || c.syncContext == nil || c.Win == nil && c.postUITest == nil {
		return
	}
	// Resolve live limits only on demand. A signed-out user can still see
	// the public tiers, and an offline user can always see the preview.
	ctx, cancel := context.WithCancel(c.syncContext)
	st.cancel, st.loading = cancel, true
	cloud, _ := c.syncRemote.(*mewosync.MewoCloudProvider)
	c.syncWorkers.Add(1)
	go func() {
		defer c.syncWorkers.Done()
		requestCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		var err error
		var plan mewosync.BillingPlanInfo
		if cloud == nil {
			cloud, err = mewosync.NewMewoCloudProvider(defaultSyncServerURL, nil)
		}
		if err == nil {
			plan, err = cloud.GetBillingPlan(requestCtx)
		}
		if ctx.Err() != nil {
			return
		}
		c.PostUI(func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			st.cancel, st.loading, st.unavailable = nil, false, err != nil || len(plan.Tiers) == 0
			if !st.unavailable {
				st.plan = plan
			}
		})
	}()
}

func renderProEntry(u *ui.Context, sp settingsPalette, current string, open func()) {
	label := trUI("查看套餐方案")
	tier := "Free"
	if current == "pro" {
		tier = "Pro"
	}
	button := ui.ButtonBase(u.Key("sync-pro")).Label(label).FillWidth().MinWidth(0).Gap(10).
		Justify(ui.Start).AlignItems(ui.Center).Padding(14, 16).FocusRingColor(sp.Accent)
	settingsRowRule(button, sp, false)
	applyCardPressMicro(u, button, button.Pressed(), sp.Accent)
	if button.Hovered() || button.Pressed() {
		button.Background(sp.AccentSoft)
	}
	button.Children(func() {
		renderSettingsRowInfo(u, sp, "MewoCloud Pro", "", func() {
			renderSettingsPill(u, sp, tier, sp.TextSecondary).FontSize(12)
			renderSettingsPill(u, sp, trUI("即将开放"), sp.Accent).FontSize(12)
		})
		ui.Row(u).Padding(7, 10).Gap(4).Radius(7).Shrink(0).AlignItems(ui.Center).
			Background(sp.AccentSoft).Border(0.5, sp.AccentBorder).Children(func() {
			ui.Text(u, label).FontSize(12).FontWeight(600).TextColor(sp.Accent)
			ui.Icon(u, theme.IconChevronR).FontSize(12).TextColor(sp.Accent)
		})
	})
	if button.Clicked() {
		open()
	}
}

func (c *Controller) renderProPlanModal(u *ui.Context, p theme.Palette) {
	st := &c.ProPlanModal
	if !st.Open {
		return
	}
	sp := flatSettingsPalette(p)
	renderModalShell(u.Key("pro-plan"), p, &st.Open, 588, func() {
		ui.Column(u).FillWidth().MinHeight(0).Gap(14).Padding(18).Children(func() {
			ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(u, "MewoCloud Pro").FontSize(20).FontWeight(650).TextColor(sp.TextPrimary)
				renderSettingsPill(u, sp, trUI("暂未开放售卖"), sp.Warning).FontSize(12)
			})
			renderDialogBody(u, "pro-comparison", 138, func() {
				ui.Column(u).FillWidth().Gap(12).Children(func() {
					monthlyPrice, yearlyPrice := formatProCNYPrices(st.plan)
					ui.Row(u).FillWidth().Padding(12).Gap(10).AlignItems(ui.Center).Wrap().
						Radius(8).Background(sp.AccentSoft).Border(0.5, sp.AccentBorder).Children(func() {
						ui.Text(u, monthlyPrice).FontSize(20).FontWeight(650).TextColor(sp.Accent)
						ui.Text(u, trUI("或")).FontSize(12).TextColor(sp.TextMuted)
						ui.Text(u, yearlyPrice).FontSize(20).FontWeight(650).TextColor(sp.Accent)
					})
					renderPlanComparison(u, sp, st.plan)
					if st.loading {
						ui.Spinner(u.Key("plan-loading")).FontSize(14).TextColor(sp.Accent).AlignSelf(ui.Center)
					} else if st.unavailable {
						ui.Row(u).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(u, trUI("暂时无法获取套餐配额")).Grow(1).MinWidth(0).FontSize(12).TextColor(sp.TextSecondary)
							if settingsButton(u, sp, "retry", trUI("重试"), settingsGhost, nil, false, false).Clicked() {
								c.OpenProPlanModal()
							}
						})
					}
				})
			})
			ui.Row(u).FillWidth().Justify(ui.End).Gap(8).Wrap().Children(func() {
				if settingsButton(u, sp, "close", trUI("关闭"), settingsNeutral, nil, false, false).Clicked() {
					st.Open = false
				}
				if settingsButton(u, sp, "pricing", trUI("前往官网查看完整方案"), settingsPrimary, nil, false, false).Clicked() {
					c.openSyncBrowser(defaultSyncServerURL+"/pricing", "", mygo.Shell.OpenExternal)
				}
			})
		})
	}, "MewoCloud Pro")
	if !st.Open && st.cancel != nil {
		st.cancel()
		st.cancel, st.loading = nil, false
	}
}

func formatProCNYPrices(plan mewosync.BillingPlanInfo) (string, string) {
	monthly, yearly := 3.0, 15.0
	for _, tier := range plan.Tiers {
		if tier.ID == "pro" {
			if tier.MonthlyPriceCNY > 0 {
				monthly = tier.MonthlyPriceCNY
			}
			if tier.YearlyPriceCNY > 0 {
				yearly = tier.YearlyPriceCNY
			}
			break
		}
	}
	fmtNum := func(v float64) string {
		if v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v))
		}
		return fmt.Sprintf("%.2g", v)
	}
	return fmt.Sprintf(trUI("¥%s / 月"), fmtNum(monthly)), fmt.Sprintf(trUI("¥%s / 年"), fmtNum(yearly))
}

func renderPlanComparison(u *ui.Context, sp settingsPalette, plan mewosync.BillingPlanInfo) {
	values := [2][4]string{
		{trUI("基础额度"), trUI("基础额度"), trUI("标准保留"), trUI("标准保留")},
		{trUI("更多设备"), trUI("更高额度"), trUI("延长保留"), trUI("延长保留")},
	}
	for _, tier := range plan.Tiers {
		i := 0
		if tier.ID == "pro" {
			i = 1
		} else if tier.ID != "free" {
			continue
		}
		q := tier.Quotas
		if q.MaxDevices <= 0 {
			values[i][0] = trUI("不限")
		} else {
			values[i][0] = fmt.Sprintf(trUI("%d 台设备"), q.MaxDevices)
		}
		values[i][1] = fmt.Sprintf(trUI("%d 份 / %s"), q.MaxSnapshots, mewosftp.FormatIECBytes(q.MaxSnapshotBytes))
		values[i][2] = fmt.Sprintf(trUI("%d 天"), q.SnapshotRetentionDays)
		values[i][3] = fmt.Sprintf(trUI("%d 天"), q.AuditRetentionDays)
	}
	rows := [][3]string{
		{trUI("套餐权益"), "Free", "Pro"},
		{trUI("设备数"), values[0][0], values[1][0]},
		{trUI("加密快照配额"), values[0][1], values[1][1]},
		{trUI("保留周期"), values[0][2], values[1][2]},
		{trUI("最近同步记录"), trUI("永久保留"), trUI("永久保留")},
		{trUI("云端审计历史"), values[0][3], values[1][3]},
		{trUI("自建 S3/WebDAV"), trUI("支持"), trUI("支持")},
		{trUI("桌面端核心"), trUI("永久免费"), trUI("永久免费")},
	}
	ui.Column(u.Key("tiers")).FillWidth().Radius(8).Clip().Border(0.5, sp.BorderDefault).Children(func() {
		for i, row := range rows {
			line := ui.Row(u.Key(i)).FillWidth().MinWidth(0).AlignItems(ui.Stretch)
			if i == 0 {
				line.Background(sp.ElevatedBg)
			} else {
				line.BorderWidth(0.5, 0, 0, 0).BorderColor(sp.BorderSubtle)
			}
			line.Children(func() {
				for col, value := range row {
					cell := ui.Column(u.Key(col)).Grow(1).Basis(0).MinWidth(0).Padding(10, 6).Justify(ui.Center)
					ink, weight := sp.TextSecondary, 500
					if i == 0 {
						ink, weight = sp.TextPrimary, 600
					}
					if col == 0 {
						cell.Grow(1.18).Padding(10, 12)
					} else if col == 2 {
						cell.Background(sp.AccentSoft)
						ink = sp.Accent
					}
					cell.Children(func() {
						text := ui.Text(u, value).FillWidth().MinWidth(0).FontSize(12).FontWeight(weight).TextColor(ink)
						if col != 0 {
							text.TextAlign(ui.Center)
						}
					})
				}
			})
		}
	})
}
