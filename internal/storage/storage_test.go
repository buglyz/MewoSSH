package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

func TestStoreMigrationsSecretsAndConnections(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "mewossh.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open store failed: %v", err)
	}
	defer st.Close()

	if ver, err := st.SchemaVersion(ctx); err != nil || ver != 5 {
		t.Fatalf("new database schema = %d (%v), want 5", ver, err)
	}
	// Verify seeded snippets exist
	snips, err := st.ListSnippets(ctx)
	if err != nil || len(snips) < 4 {
		t.Fatalf("expected seeded snippets, got %d (%v)", len(snips), err)
	}

	// Init Vault & store secret
	v := vault.New()
	meta, err := v.InitDeviceMode(tmp)
	if err != nil {
		t.Fatalf("InitDeviceMode: %v", err)
	}
	if err := st.SaveVaultMeta(ctx, meta); err != nil {
		t.Fatalf("SaveVaultMeta: %v", err)
	}

	secID, err := st.PutSecret(ctx, v, "", core.SecretPassword, []byte("Sup3rS3cret!"))
	if err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	conn, err := st.SaveConnection(ctx, core.Connection{
		GroupName:          "生产核心",
		Name:               "prod-api-01",
		Host:               "10.24.0.18",
		Port:               22,
		Username:           "ops",
		AuthType:           core.AuthPassword,
		CredentialSecretID: secID,
		JumpChain:          []string{"hk-bastion"},
		MonitorEnabled:     true,
	})
	if err != nil {
		t.Fatalf("SaveConnection: %v", err)
	}

	list, err := st.ListConnections(ctx)
	if err != nil || len(list) != 1 || list[0].ID != conn.ID || len(list[0].JumpChain) != 1 {
		t.Fatalf("unexpected ListConnections: %+v (%v)", list, err)
	}

	plain, err := st.GetSecret(ctx, v, secID, core.SecretPassword)
	if err != nil || !bytes.Equal(plain, []byte("Sup3rS3cret!")) {
		t.Fatalf("GetSecret mismatch: %q (%v)", plain, err)
	}
}

func TestLegacySchemaUpgradePreservesFoldersKeysAndHostReferences(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "legacy_v1.db")

	// Seed a database in the oldest supported format.
	rawDB, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Execute(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range splitSQLStatements(schemaV1) {
		if _, err := rawDB.Execute(ctx, stmt); err != nil {
			t.Fatalf("seed v1 stmt failed: %v", err)
		}
	}
	now := time.Now().UnixMilli()
	_, _ = rawDB.Execute(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`, now)
	_, err = rawDB.Execute(ctx, `INSERT INTO connections (id, group_name, name, host, port, username, auth_type, key_id, updated_at) VALUES ('conn_legacy', '旧版分组', 'legacy-node', '192.168.10.5', 22, 'ubuntu', 'key', 'key_01', ?)`, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Execute(ctx, `INSERT INTO ssh_keys (id, name, algorithm, bits, fingerprint_sha256, public_key, private_key_secret_id, created_at, updated_at) VALUES ('key_01', 'legacy-key', 'Ed25519', 256, 'legacy-fingerprint', 'legacy-public', 'legacy-secret-id', ?, ?)`, now, now)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	// Reopen via Store to migrate and preserve a recovery copy.
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open legacy store failed: %v", err)
	}
	defer st.Close()

	if _, err := os.Stat(dbPath + ".bak.v1"); err != nil {
		t.Fatalf("expected pre-migration backup %s.bak.v1: %v", dbPath, err)
	}
	ver, err := st.SchemaVersion(ctx)
	if err != nil || ver != 5 {
		t.Fatalf("expected schema version 5, got %d (%v)", ver, err)
	}
	keys, err := st.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].GroupID != "" || keys[0].PrivateKeySecretID != "legacy-secret-id" {
		t.Fatalf("legacy key did not migrate into 未分组: %+v (%v)", keys, err)
	}

	// Verify key reference guard query
	refs, err := st.CountKeyReferences(ctx, "key_01")
	if err != nil || len(refs) != 1 || refs[0] != "legacy-node" {
		t.Fatalf("unexpected key references: %+v (%v)", refs, err)
	}

	// Verify idempotent ~/.ssh/config upsert updates in-place instead of duplicating
	_, created1, err := st.UpsertImportedConnection(ctx, core.Connection{
		Name:     "legacy-node",
		Host:     "192.168.10.5",
		Port:     2222,
		Username: "ubuntu",
		AuthType: core.AuthAgent,
	})
	if err != nil || created1 {
		t.Fatalf("expected existing host update (created=false), got created=%v err=%v", created1, err)
	}
	all, _ := st.ListConnections(ctx)
	if len(all) != 1 || all[0].Port != 2222 {
		t.Fatalf("expected 1 deduplicated host on port 2222, got %+v", all)
	}
}

func TestSnippetFavoriteV5MigrationAndPersistence(t *testing.T) {
	ctx := t.Context()
	for _, preexisting := range []bool{false, true} {
		t.Run(map[bool]string{false: "v4", true: "column already exists"}[preexisting], func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "schema4.db")
			raw, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{})
			requireSyncRepo(t, err)
			t.Cleanup(func() { _ = raw.Close() })
			_, err = raw.Execute(ctx, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`)
			requireSyncRepo(t, err)
			for i, schema := range []string{schemaV1, schemaV2, schemaV3, schemaV4} {
				for _, stmt := range splitSQLStatements(schema) {
					_, err = raw.Execute(ctx, stmt)
					requireSyncRepo(t, err)
				}
				_, err = raw.Execute(ctx, `INSERT INTO schema_migrations VALUES (?,1)`, i+1)
				requireSyncRepo(t, err)
			}
			_, err = raw.Execute(ctx, `INSERT INTO snippets(id,title,template,sort_order,updated_at) VALUES ('old','Original','uptime',1,10)`)
			requireSyncRepo(t, err)
			if preexisting {
				_, err = raw.Execute(ctx, schemaV5)
				requireSyncRepo(t, err)
				_, err = raw.Execute(ctx, `UPDATE snippets SET favorite=1 WHERE id='old'`)
				requireSyncRepo(t, err)
			}
			requireSyncRepo(t, raw.Close())

			st, err := Open(ctx, dbPath)
			requireSyncRepo(t, err)
			t.Cleanup(func() { _ = st.Close() })
			if ver, err := st.SchemaVersion(ctx); err != nil || ver != 5 {
				t.Fatalf("upgraded schema = %d (%v)", ver, err)
			}
			if _, err := os.Stat(dbPath + ".bak.v4"); err != nil {
				t.Fatal(err)
			}
			list, err := st.ListSnippets(ctx)
			requireSyncRepo(t, err)
			if len(list) != 1 || list[0].Favorite != preexisting || list[0].Template != "uptime" {
				t.Fatalf("legacy snippet = %+v", list)
			}
			added, err := st.SaveSnippet(ctx, core.Snippet{Title: "New", Template: "whoami", Favorite: true, SortOrder: 9})
			requireSyncRepo(t, err)
			requireSyncRepo(t, st.SetSnippetFavorite(ctx, "old", false))
			requireSyncRepo(t, st.Close())

			reopened, err := Open(ctx, dbPath)
			requireSyncRepo(t, err)
			t.Cleanup(func() { _ = reopened.Close() })
			list, err = reopened.ListSnippets(ctx)
			requireSyncRepo(t, err)
			if len(list) != 2 || list[0] != added || list[1].Favorite || list[1].Title != "Original" {
				t.Fatalf("snippets after reopen = %+v", list)
			}
			requireSyncRepo(t, reopened.SetSnippetFavorite(ctx, "old", true))
			requireSyncRepo(t, reopened.DeleteSnippet(ctx, added.ID))
			if err := reopened.SetSnippetFavorite(ctx, added.ID, false); !errors.Is(err, ErrNotFound) {
				t.Fatalf("toggle deleted snippet = %v", err)
			}
			list, err = reopened.ListSnippets(ctx)
			requireSyncRepo(t, err)
			if len(list) != 1 || !list[0].Favorite || list[0].Template != "uptime" || list[0].UpdatedAt <= 10 {
				t.Fatalf("toggling changed unexpected fields: %+v", list)
			}
		})
	}
}

func TestKeyGroupMoveRenameRemovePreservesEncryptedKeyAndBinding(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "groups.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v := vault.New()
	if _, err := v.InitDeviceMode(dir); err != nil {
		t.Fatal(err)
	}
	group, err := st.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "个人"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSSHKey(ctx, v, core.SSHKeyRecord{Name: "Orphan", GroupID: "missing"}, []byte("orphan"), nil); err == nil {
		t.Fatal("created key belonging to a missing group")
	}
	secrets, err := st.ListDecryptedSecrets(ctx, v)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("failed creation left a vault secret: %v", err)
	}
	private, pass := []byte("private-fixture"), []byte("passphrase-fixture")
	key, err := st.CreateSSHKey(ctx, v, core.SSHKeyRecord{Name: "工控", Algorithm: "Ed25519"}, private, pass)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := st.SaveConnection(ctx, core.Connection{Name: "fixture", Host: "127.0.0.1", AuthType: core.AuthKey, KeyID: key.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MoveSSHKey(ctx, key.ID, group.ID); err != nil {
		t.Fatal(err)
	}
	group.Name = "工作"
	if _, err := st.SaveSSHKeyGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	keys, err := reopened.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].GroupID != group.ID {
		t.Fatalf("move did not persist: %+v (%v)", keys, err)
	}
	groups, err := reopened.ListSSHKeyGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Name != group.Name {
		t.Fatalf("rename did not persist: %+v (%v)", groups, err)
	}
	if err := reopened.DeleteSSHKeyGroup(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	keys, err = reopened.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].ID != key.ID || keys[0].GroupID != "" {
		t.Fatalf("group deletion changed the key: %+v (%v)", keys, err)
	}
	conns, err := reopened.ListConnections(ctx)
	if err != nil || len(conns) != 1 || conns[0].ID != conn.ID || conns[0].KeyID != key.ID {
		t.Fatalf("group deletion changed the host binding: %+v (%v)", conns, err)
	}
	got, err := reopened.GetSecret(ctx, v, key.PrivateKeySecretID, core.SecretPrivateKey)
	if err != nil || !bytes.Equal(got, private) {
		t.Fatalf("private key changed: %v", err)
	}
	got, err = reopened.GetSecret(ctx, v, key.PassphraseSecretID, core.SecretKeyPassphrase)
	if err != nil || !bytes.Equal(got, pass) {
		t.Fatalf("passphrase changed: %v", err)
	}
}
