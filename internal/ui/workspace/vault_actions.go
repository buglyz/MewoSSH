package workspace

import (
	"context"

	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

func renderVaultPasswordInput(u *ui.Context, p theme.Palette, key, label string, value *string) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).FontWeight(500).TextColor(p.TextSecondary)
		ui.TextInputBase(u.Key(key), value).Label(label).Password().Placeholder(trUI("输入主密码")).
			PlaceholderColor(p.TextMuted).Height(36).FillWidth().Padding(0, 11).
			Radius(8).Background(p.SubSheet).Border(1, p.BorderStrong)
	})
}

func (c *Controller) runVaultAction(loading, success string, worker func() (vault.Meta, error)) {
	if c.VaultBusy {
		return
	}
	c.VaultBusy, c.VaultErrorMsg = true, ""
	wasLocked := c.Vault.IsLocked()
	toast := c.PushToast(ToastLoading, loading)
	go func() {
		meta, err := worker()
		c.PostUI(func() {
			c.VaultBusy = false
			if meta.Mode != "" {
				c.VaultCfg = meta
				c.VaultNewPassInput, c.VaultPassInput = "", ""
			}
			if err != nil {
				c.VaultErrorMsg = vault.SanitizeLogText(err.Error())
				c.FinishToast(toast, ToastError, c.VaultErrorMsg)
			} else {
				c.VaultNewPassInput, c.VaultPassInput = "", ""
				c.FinishToast(toast, ToastSuccess, success)
				if wasLocked && !c.Vault.IsLocked() && c.syncContext != nil {
					c.RefreshSyncStateAsync()
				}
			}
			c.RefreshTrayMenu()
		})
	}()
}

func (c *Controller) unlockVault() {
	meta, pass := c.VaultCfg, c.VaultPassInput
	c.runVaultAction(trUI("正在解锁保险箱…"), trUI("保险箱已解锁"), func() (vault.Meta, error) {
		if meta.Mode == vault.ModeDeviceSilent {
			return vault.Meta{}, c.Vault.UnlockWithDevice(meta, c.DataDir)
		}
		return vault.Meta{}, c.Vault.UnlockWithPassword(meta, pass)
	})
}

func (c *Controller) switchVaultMode(mode vault.Mode) {
	pass, idleSec := c.VaultNewPassInput, c.VaultCfg.LockTimeoutSec
	c.runVaultAction(trUI("正在更新保险箱保护…"), trUI("已更新保险箱保护"), func() (vault.Meta, error) {
		persist := func(meta vault.Meta) error { return c.Store.SaveVaultMeta(context.Background(), meta) }
		if mode == vault.ModeMasterPassword {
			return c.Vault.SwitchToMasterPassword(pass, c.DataDir, idleSec, persist)
		}
		return c.Vault.SwitchToDeviceMode(c.DataDir, persist)
	})
}

func (c *Controller) saveVaultIdleTimeout(seconds int) {
	meta := c.VaultCfg
	if meta.LockTimeoutSec == seconds {
		return
	}
	meta.LockTimeoutSec = seconds
	c.runVaultAction(trUI("正在保存闲置锁定…"), trUI("已保存闲置锁定"), func() (vault.Meta, error) {
		err := c.Store.SaveVaultMeta(context.Background(), meta)
		if err != nil {
			return vault.Meta{}, err
		}
		return meta, nil
	})
}
