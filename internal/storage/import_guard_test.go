package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"mewossh/internal/core"
)

func TestSSHConfigImportDoesNotMoveLocalCredentialsToAnotherEndpoint(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "import.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manual, err := st.SaveConnection(ctx, core.Connection{GroupName: "本机管理", Name: "service", Host: "old.example", Username: "ops", AuthType: core.AuthPassword,
		CredentialSecretID: "pw-old", TOTPSecretID: "totp-old", ProxyID: "trusted-egress",
		InitialDir: "/data", Favorite: true})
	if err != nil {
		t.Fatal(err)
	}
	_, created, err := st.UpsertImportedConnection(ctx, core.Connection{GroupName: "SSH Config", Name: "service", Host: "new.example", Username: "ops", AuthType: core.AuthAgent})
	if err != nil || !created {
		t.Fatalf("same alias rewrote manually saved credentials: created=%v (%v)", created, err)
	}
	again, created, err := st.UpsertImportedConnection(ctx, core.Connection{GroupName: "SSH Config", Name: "service", Host: "old.example", Username: "ops", AuthType: core.AuthAgent})
	if err != nil || created || again.ID != manual.ID || again.AuthType != core.AuthPassword || again.CredentialSecretID != "pw-old" || again.TOTPSecretID != "totp-old" || again.ProxyID != "trusted-egress" || !again.Favorite || again.InitialDir != "/data" {
		t.Fatalf("same target did not preserve local settings: %+v, new=%v (%v)", again, created, err)
	}
	imported, err := st.SaveConnection(ctx, core.Connection{GroupName: "SSH Config", Name: "relocating", Host: "old-location.example", Username: "ops",
		AuthType: core.AuthPassword, CredentialSecretID: "pw-relocated", TOTPSecretID: "totp-relocated", ProxyID: "trusted-egress"})
	if err != nil {
		t.Fatal(err)
	}
	moved, created, err := st.UpsertImportedConnection(ctx, core.Connection{GroupName: "SSH Config", Name: imported.Name, Host: "new-location.example", Username: "ops", AuthType: core.AuthAgent})
	if err != nil || created || moved.ID != imported.ID || moved.CredentialSecretID != "" || moved.TOTPSecretID != "" || moved.ProxyID != "trusted-egress" {
		t.Fatalf("relocated target inherited old credentials or lost its route: %+v, new=%v (%v)", moved, created, err)
	}
}

func TestSSHKeyDeletionChecksPersistedReferences(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "delete-guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key, err := st.SaveSSHKey(ctx, core.SSHKeyRecord{Name: "key-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := st.SaveConnection(ctx, core.Connection{Name: "host", Host: "localhost", KeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSSHKey(ctx, key.ID); !errors.Is(err, ErrKeyInUse) {
		t.Fatalf("attempted referenced key deletion returned %v", err)
	}
	if err := st.DeleteConnection(ctx, conn.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSSHKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
}
