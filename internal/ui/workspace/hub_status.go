package workspace

import (
	"strconv"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func (c *Controller) renderHubStatus(u *ui.Context, p theme.Palette) {
	state, signal, tone, lock := trUI("已解锁"), p.Live, p.LiveSoft, theme.IconUnlock
	if c.Vault.IsLocked() {
		state, signal, tone, lock = trUI("已锁定"), p.Vermilion, p.VermilionSoft, theme.IconLock
	}
	ui.Column(u.Key("hub-bottom-status")).FillWidth().Shrink(0).Padding(9).Gap(8).
		Radius(10).Background(p.Island).Border(1, p.BorderIsland).Transition(theme.TransSurface()).Children(func() {
		ui.Text(u, trUI("状态")).Padding(0, 2).FontSize(11.5).FontWeight(600).TextColor(p.TextSecondary)
		ui.Row(u).FillWidth().Padding(0, 2, 6, 2).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
			ui.Icon(u, lock).FontSize(13).TextColor(p.TextMuted)
			ui.Text(u, trUI("保险箱")).Grow(1).FontSize(11.5).TextColor(p.TextSecondary)
			ui.Row(u).Padding(2, 5).Gap(4).Radius(5).Background(tone).AlignItems(ui.Center).Children(func() {
				ui.Box(u).Size(4, 4).Radius(2).Background(signal)
				ui.Text(u, state).FontSize(10.5).FontWeight(500).TextColor(signal).SingleLine()
			})
		})
		ui.Row(u).FillWidth().Gap(6).Children(func() {
			if hubStatusMetric(u, p, "hub-status-keys", trUI("密钥"), trUI("查看密钥与凭据"), theme.IconKey, len(c.SSHKeys), c.HubSection == 1) {
				c.SwitchHubSection(1)
			}
			if hubStatusMetric(u, p, "hub-status-tunnels", trUI("活跃隧道"), trUI("查看端口转发"), theme.IconRoute, c.ActiveTunnelCount(), c.HubSection == 2) {
				c.SwitchHubSection(2)
			}
		})
	})
}

func hubStatusMetric(u *ui.Context, p theme.Palette, key, label, action string, icon *ui.SVG, count int, active bool) bool {
	b := ui.ButtonBase(u.Key(key)).Grow(1).MinWidth(0).MinHeight(52).Radius(6).Padding(6, 7).
		Label(action).Tooltip(action).AccessSelected(active).Transition(theme.TransSettingsControl())
	applyCardPressMicro(u, b, b.Pressed(), p.Accent)
	bg := p.SubSheet
	switch {
	case active || b.Pressed():
		bg = p.AccentSoft
	case b.Hovered() || b.FocusVisible():
		bg = p.Dock
	}
	b.Background(bg).Children(func() {
		ui.Column(u).FillWidth().Gap(1).Children(func() {
			ui.Row(u).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(u, strconv.Itoa(count)).Grow(1).FontFeatures("tnum").FontWeight(600).FontSize(16).TextColor(p.TextPrimary).SingleLine()
				ui.Icon(u, icon).FontSize(11).TextColor(p.TextMuted)
			})
			ui.Text(u, label).FontSize(10.5).TextColor(p.TextSecondary).SingleLine()
		})
	})
	return b.Clicked()
}
