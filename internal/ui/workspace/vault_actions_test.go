package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

func TestVaultProtectionAndUnlockControls(t *testing.T) {
	ctx := context.Background()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dispatch := make(chan func(), 16)
	c.postUITest = func(fn func()) { dispatch <- fn }
	assets.RegisterFonts()
	c.SwitchHubSection(1)
	c.KeysSubTab = 2
	tester := ui.NewTester(c.View, 1150, 800)
	frame := func() {
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		tester.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	deliver := func() {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for c.VaultBusy {
			select {
			case done := <-dispatch:
				done()
				frame()
			case <-timer.C:
				t.Fatal("the vault action did not finish")
			}
		}
	}
	frame()
	c.VaultNewPassInput = "fixture-encryption-passphrase"
	click("启用主密码")
	if !c.VaultBusy {
		t.Fatal("enabling password protection did not start")
	}
	deliver()
	meta, ok, err := c.Store.LoadVaultMeta(ctx)
	if err != nil || !ok || meta.Mode != vault.ModeMasterPassword || c.VaultNewPassInput != "" {
		t.Fatalf("the new protection did not persist or did not clear the entry field: %s (%v)", meta.Mode, err)
	}
	c.Vault.Lock()
	frame()
	c.VaultPassInput = "wrong-fixture"
	click("解锁")
	deliver()
	if !c.Vault.IsLocked() || !strings.Contains(c.VaultErrorMsg, "主密码错误") {
		t.Fatalf("bad unlock did not retain the lock and display the cause: %q", c.VaultErrorMsg)
	}
	c.VaultPassInput = "fixture-encryption-passphrase"
	click("解锁")
	deliver()
	if c.Vault.IsLocked() || c.VaultPassInput != "" {
		t.Fatal("valid unlock did not open the vault and clear the entry field")
	}
	click("恢复静默加密")
	deliver()
	meta, ok, err = c.Store.LoadVaultMeta(ctx)
	if err != nil || !ok || meta.Mode != vault.ModeDeviceSilent {
		t.Fatalf("device protection was not restored: %s (%v)", meta.Mode, err)
	}
}
