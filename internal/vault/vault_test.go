package vault

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"mewossh/internal/core"
)

func TestEnvelopeVaultDeviceAndMasterPassword(t *testing.T) {
	dir := t.TempDir()
	v := New()

	meta, err := v.InitDeviceMode(dir)
	if err != nil {
		t.Fatalf("InitDeviceMode failed: %v", err)
	}
	if v.IsLocked() || meta.Mode != ModeDeviceSilent {
		t.Fatalf("expected unlocked silent device vault")
	}

	// Seal a private key secret with AAD binding
	nonce, ct, err := v.Seal("sec-001", core.SecretPrivateKey, []byte("OPENSSH-PRIVATE-KEY-PAYLOAD"))
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	// Verify AAD rejects cross-ID or cross-kind ciphertext swapping
	if _, err := v.Open("sec-002", core.SecretPrivateKey, nonce, ct); err == nil {
		t.Fatalf("expected AAD mismatch failure on swapped secretID")
	}
	if _, err := v.Open("sec-001", core.SecretPassword, nonce, ct); err == nil {
		t.Fatalf("expected AAD mismatch failure on swapped SecretKind")
	}

	// Switch to Argon2id Master Password WITHOUT re-encrypting sec-001
	pwMeta, err := v.SwitchToMasterPassword("Correct-Horse-Battery-99!", dir, 0, func(Meta) error { return nil })
	if err != nil {
		t.Fatalf("SwitchToMasterPassword failed: %v", err)
	}
	v.Lock()
	if !v.IsLocked() {
		t.Fatalf("expected vault to be locked")
	}

	// Reject wrong password
	if err := v.UnlockWithPassword(pwMeta, "wrong-password"); err == nil {
		t.Fatalf("expected error on wrong master password")
	}

	// Unlock with correct password and read original secret intact
	if err := v.UnlockWithPassword(pwMeta, "Correct-Horse-Battery-99!"); err != nil {
		t.Fatalf("UnlockWithPassword failed: %v", err)
	}
	got, err := v.Open("sec-001", core.SecretPrivateKey, nonce, ct)
	if err != nil {
		t.Fatalf("Open after password unlock failed: %v", err)
	}
	if !bytes.Equal(got, []byte("OPENSSH-PRIVATE-KEY-PAYLOAD")) {
		t.Fatalf("decrypted payload mismatch: %q", got)
	}
}

func TestRedactionAndSanitize(t *testing.T) {
	got := RedactDisplay("ops@103.42.18.84 -> 127.0.0.1:5432", true, "ops")
	want := "•••@103.••.••.84 -> 127.0.0.1:5432"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	san := SanitizeLogText("dial socks5://admin:s3cr3t!@10.0.0.2:1080 failed")
	if san != "dial socks5://admin:[REDACTED]@10.0.0.2:1080 failed" {
		t.Fatalf("unexpected sanitized log: %q", san)
	}
}

func TestVaultIdleTimeoutAndExponentialBackoff(t *testing.T) {
	dir := t.TempDir()
	v := New()
	now := time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	v.SetClock(func() time.Time { return now })

	if _, err := v.InitDeviceMode(dir); err != nil {
		t.Fatal(err)
	}
	meta, err := v.SwitchToMasterPassword("Master-Key-99!", dir, 0, func(Meta) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// Use fast Argon2 cost in unit test for rapid multi-attempt verification
	meta.Argon2Time = 1
	meta.Argon2Memory = 8 * 1024

	// Idle auto-lock triggers after 5m
	now = now.Add(4 * time.Minute)
	if v.CheckIdleTimeout(5*time.Minute) || v.IsLocked() {
		t.Fatalf("should not lock before idle timeout")
	}
	now = now.Add(2 * time.Minute)
	if !v.CheckIdleTimeout(5*time.Minute) || !v.IsLocked() {
		t.Fatalf("expected Vault to auto-lock after exceeding idle timeout")
	}

	// Exponential backoff after 3 consecutive failed attempts
	metaFast, err := func() (Meta, error) {
		v2 := New()
		_, _ = v2.InitDeviceMode(t.TempDir())
		return v2.SwitchToMasterPassword("Master-Key-99!", t.TempDir(), 0, func(Meta) error { return nil })
	}()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := v.UnlockWithPassword(metaFast, "bad-pass"); !errors.Is(err, ErrInvalidPass) {
			t.Fatalf("attempt %d expected ErrInvalidPass, got %v", i+1, err)
		}
	}
	// 4th immediate attempt should hit cooldown
	if err := v.UnlockWithPassword(metaFast, "Master-Key-99!"); !errors.Is(err, ErrVaultCooldown) {
		t.Fatalf("expected ErrVaultCooldown during backoff window, got %v", err)
	}
	// Advance clock past 1s cooldown -> succeeds!
	now = now.Add(2 * time.Second)
	if err := v.UnlockWithPassword(metaFast, "Master-Key-99!"); err != nil {
		t.Fatalf("expected unlock after cooldown elapsed, got %v", err)
	}
}
