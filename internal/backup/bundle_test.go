package backup

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

func TestMWBEncryptedBundleExportTamperAndRestore(t *testing.T) {
	ctx := context.Background()
	srcDir := t.TempDir()
	srcStore, err := storage.Open(ctx, filepath.Join(srcDir, "src.db"))
	if err != nil {
		t.Fatalf("open src store: %v", err)
	}
	defer srcStore.Close()

	srcVault := vault.New()
	if _, err := srcVault.InitDeviceMode(srcDir); err != nil {
		t.Fatalf("init src vault: %v", err)
	}

	fld, err := srcStore.SaveFolder(ctx, core.Folder{Name: "生产核心集群"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}
	group, err := srcStore.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "部署"})
	if err != nil {
		t.Fatal(err)
	}
	asset, err := srcStore.CreateSSHKey(ctx, srcVault, core.SSHKeyRecord{Name: "部署密钥", GroupID: group.ID, Algorithm: "Ed25519"}, []byte("private-key-fixture"), nil)
	if err != nil {
		t.Fatal(err)
	}
	pwSecID, err := srcStore.PutSecret(ctx, srcVault, "", core.SecretPassword, []byte("Prod-Root-P@ss!"))
	if err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	syncKinds := []core.SecretKind{core.SecretSyncAccessToken, core.SecretSyncRefreshToken,
		core.SecretSyncKeyMaterial, core.SecretSyncS3Secret, core.SecretSyncWebDAVPass}
	for _, kind := range syncKinds {
		if _, err := srcStore.PutSecret(ctx, srcVault, string(kind), kind, []byte("local-sync-fixture")); err != nil {
			t.Fatal(err)
		}
	}
	_, err = srcStore.SaveConnection(ctx, core.Connection{
		FolderID:           fld.ID,
		GroupName:          "生产核心",
		Name:               "prod-gw-01",
		Host:               "10.88.1.12",
		Port:               2222,
		Username:           "ops",
		AuthType:           core.AuthPassword,
		CredentialSecretID: pwSecID,
		Tags:               []string{"k8s", "gateway"},
		Favorite:           true,
	})
	if err != nil {
		t.Fatalf("SaveConnection: %v", err)
	}

	bundlePass := "Backup-Pass-2026!"
	mwbBytes, err := ExportBundle(ctx, srcStore, srcVault, bundlePass)
	if err != nil {
		t.Fatalf("ExportBundle failed: %v", err)
	}
	if !bytes.HasPrefix(mwbBytes, []byte("MWB1")) {
		t.Fatalf("missing MWB1 header")
	}

	// Prepare clean destination store & independent vault DEK
	dstDir := t.TempDir()
	dstStore, err := storage.Open(ctx, filepath.Join(dstDir, "dst.db"))
	if err != nil {
		t.Fatalf("open dst store: %v", err)
	}
	defer dstStore.Close()
	dstVault := vault.New()
	if _, err := dstVault.InitDeviceMode(dstDir); err != nil {
		t.Fatalf("init dst vault: %v", err)
	}

	// 1. Reject wrong passphrase
	if _, err := ImportBundle(ctx, dstStore, dstVault, mwbBytes, "wrong-pass"); !errors.Is(err, ErrBadPass) {
		t.Fatalf("expected ErrBadPass on wrong password, got %v", err)
	}

	// 2. Reject 1-byte tampered ciphertext
	tampered := append([]byte(nil), mwbBytes...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, err := ImportBundle(ctx, dstStore, dstVault, tampered, bundlePass); !errors.Is(err, ErrBadPass) {
		t.Fatalf("expected ErrBadPass on tampered GCM tag, got %v", err)
	}

	// 3. Valid restore re-encrypts secrets under destination Vault DEK
	stats, err := ImportBundle(ctx, dstStore, dstVault, mwbBytes, bundlePass)
	if err != nil {
		t.Fatalf("ImportBundle failed: %v", err)
	}
	if stats.Connections != 1 || stats.Folders != 1 || stats.SSHKeys != 1 || stats.SSHKeyGroups != 1 {
		t.Fatalf("unexpected import stats: %+v", stats)
	}
	keys, err := dstStore.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].ID != asset.ID || keys[0].GroupID != group.ID {
		t.Fatalf("restored group assignment mismatch: %+v (%v)", keys, err)
	}
	groups, err := dstStore.ListSSHKeyGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0] != group {
		t.Fatalf("restored groups mismatch: %+v (%v)", groups, err)
	}

	conns, err := dstStore.ListConnections(ctx)
	if err != nil || len(conns) != 1 || !conns[0].Favorite || len(conns[0].Tags) != 2 {
		t.Fatalf("restored connections mismatch: %+v (%v)", conns, err)
	}
	restoredSecret, err := dstStore.GetSecret(ctx, dstVault, pwSecID, core.SecretPassword)
	if err != nil || string(restoredSecret) != "Prod-Root-P@ss!" {
		t.Fatalf("restored secret mismatch: %q (%v)", restoredSecret, err)
	}
	for _, kind := range syncKinds {
		if _, err := dstStore.GetSecret(ctx, dstVault, string(kind), kind); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("backup carried local-only sync credential %s", kind)
		}
	}
}
