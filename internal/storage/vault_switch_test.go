package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"mewossh/internal/core"
	"mewossh/internal/vault"
)

func TestVaultModeWriteFailureLeavesOldModeUnlockableAfterReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "vault-mode.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	v := vault.New()
	device, err := v.InitDeviceMode(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SaveVaultMeta(ctx, device); err != nil {
		t.Fatal(err)
	}
	id, err := st.PutSecret(ctx, v, "", core.SecretPassword, []byte("fixture-credential"))
	if err != nil {
		t.Fatal(err)
	}
	failedCtx, cancel := context.WithCancel(ctx)
	cancel()
	failPersist := func(meta vault.Meta) error { return st.SaveVaultMeta(failedCtx, meta) }
	if _, err := v.SwitchToMasterPassword("fixture-master-pass", dir, 300, failPersist); !errors.Is(err, context.Canceled) || v.Mode() != vault.ModeDeviceSilent {
		t.Fatalf("failed write changed vault state: %v, %s", err, v.Mode())
	}
	reopen := func(wantMode vault.Mode) vault.Meta {
		t.Helper()
		v = vault.New()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st, err = Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		meta, found, err := st.LoadVaultMeta(ctx)
		if err != nil || !found || meta.Mode != wantMode {
			t.Fatalf("unexpected persisted metadata: mode=%s found=%v err=%v", meta.Mode, found, err)
		}
		return meta
	}
	meta := reopen(vault.ModeDeviceSilent)
	if err := v.UnlockWithDevice(meta, dir); err != nil {
		t.Fatalf("failed transition lost the original device key: %v", err)
	}
	persist := func(meta vault.Meta) error { return st.SaveVaultMeta(ctx, meta) }
	if _, err := v.SwitchToMasterPassword("fixture-master-pass", dir, 300, persist); err != nil {
		t.Fatal(err)
	}
	meta = reopen(vault.ModeMasterPassword)
	if meta.LockTimeoutSec != 300 {
		t.Fatalf("idle timeout did not persist: %d", meta.LockTimeoutSec)
	}
	if err := v.UnlockWithPassword(meta, "fixture-master-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SwitchToDeviceMode(dir, failPersist); !errors.Is(err, context.Canceled) || v.Mode() != vault.ModeMasterPassword {
		t.Fatalf("failed reversal changed vault state: %v, %s", err, v.Mode())
	}
	meta = reopen(vault.ModeMasterPassword)
	if err := v.UnlockWithPassword(meta, "fixture-master-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SwitchToDeviceMode(dir, persist); err != nil {
		t.Fatal(err)
	}
	meta = reopen(vault.ModeDeviceSilent)
	if err := v.UnlockWithDevice(meta, dir); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSecret(ctx, v, id, core.SecretPassword)
	if err != nil || string(got) != "fixture-credential" {
		t.Fatalf("credential changed after reopening and unlocking: %v", err)
	}
}
