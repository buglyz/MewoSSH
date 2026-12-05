package storage

import (
	"context"
	"path/filepath"
	"testing"

	"mewossh/internal/core"
	"mewossh/internal/vault"
)

func TestCredentialWriteFollowsObjectTransaction(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, filepath.Join(dir, "mewossh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := vault.New()
	if _, err := v.InitDeviceMode(dir); err != nil {
		t.Fatal(err)
	}
	conn, err := s.SaveConnectionWithCredentials(ctx, v, core.Connection{
		Name: "original", Host: "localhost", Port: 2222, AuthType: core.AuthPassword,
	}, []byte("saved"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Execute(ctx, `CREATE TRIGGER reject_host_update BEFORE UPDATE ON connections
		WHEN NEW.name = 'rejected' BEGIN SELECT RAISE(ABORT, 'fixture error'); END`); err != nil {
		t.Fatal(err)
	}
	conn.Name = "rejected"
	if _, err := s.SaveConnectionWithCredentials(ctx, v, conn, []byte("new value"), nil); err == nil {
		t.Fatal("fixture should reject the host update")
	}
	pw, err := s.GetSecret(ctx, v, conn.CredentialSecretID, core.SecretPassword)
	if err != nil || string(pw) != "saved" {
		t.Fatalf("host save failure failed to preserve the previous credential: %v", err)
	}

	p, err := s.SaveProxyWithPassword(ctx, v, core.ProxyConfig{Host: "localhost", Protocol: "socks5", Port: 1080}, []byte("proxy fixture"))
	if err != nil {
		t.Fatal(err)
	}
	p.Name = "renamed"
	updated, err := s.SaveProxyWithPassword(ctx, v, p, nil)
	if err != nil || updated.PasswordSecretID != p.PasswordSecretID || p.PasswordSecretID == "" {
		t.Fatalf("proxy edit lost its credential: %v", err)
	}
	pw, err = s.GetSecret(ctx, v, p.PasswordSecretID, core.SecretProxyPassword)
	if err != nil || string(pw) != "proxy fixture" {
		t.Fatalf("existing proxy credential cannot be read back: %v", err)
	}
}
