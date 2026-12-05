package storage

import (
	"context"
	"path/filepath"
	"testing"

	"mewossh/internal/core"
	"mewossh/internal/vault"
)

func TestRestoreBackupRollsBackSecretsAndAssetsOnForeignKeyFailure(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(ctx, filepath.Join(dir, "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v := vault.New()
	if _, err := v.InitDeviceMode(dir); err != nil {
		t.Fatal(err)
	}
	group, err := st.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "本地分组"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateSSHKey(ctx, v, core.SSHKeyRecord{Name: "原密钥", GroupID: group.ID}, []byte("original-key-fixture"), nil)
	if err != nil {
		t.Fatal(err)
	}
	update := key
	update.Name, update.GroupID = "备份密钥", "missing-group"
	data := BackupAssets{
		SSHKeyGroups: []core.SSHKeyGroup{},
		SSHKeys:      []core.SSHKeyRecord{update},
		Folders:      []core.Folder{{ID: "restore-folder", Name: "导入文件夹"}},
		Secrets: []DecryptedSecretRecord{{ID: key.PrivateKeySecretID, Kind: core.SecretPrivateKey,
			Plaintext: []byte("restored-key-fixture")}},
	}
	if err := st.RestoreBackup(ctx, v, data); err == nil {
		t.Fatal("missing group should fail the entire restore")
	}
	got, err := st.GetSecret(ctx, v, key.PrivateKeySecretID, core.SecretPrivateKey)
	if err != nil || string(got) != "original-key-fixture" {
		t.Fatalf("failed restore altered the original key material: %v", err)
	}
	folders, err := st.ListFolders(ctx)
	if err != nil || len(folders) != 0 {
		t.Fatalf("failed restore left a folder: %+v (%v)", folders, err)
	}
	data.SSHKeyGroups, data.SSHKeys[0].GroupID = nil, ""
	if err := st.RestoreBackup(ctx, v, data); err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].GroupID != group.ID || keys[0].Name != update.Name {
		t.Fatalf("legacy backup restore lost existing group assignment: %+v (%v)", keys, err)
	}
	got, err = st.GetSecret(ctx, v, key.PrivateKeySecretID, core.SecretPrivateKey)
	if err != nil || string(got) != "restored-key-fixture" {
		t.Fatalf("successful restore failed to update encrypted material: %v", err)
	}
}
