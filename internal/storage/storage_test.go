package storage

import (
	"bytes"
	"context"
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

func TestSchemaV1ToV2UpgradeFoldersKeyRefsAndIdempotentImport(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "legacy_v1.db")

	// Seed a real Schema v1 database before opening with v2 Store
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
	_ = rawDB.Close()

	// Reopen via Store -> must create .bak.v1 and migrate cleanly to v2
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open v1->v2 failed: %v", err)
	}
	defer st.Close()

	if _, err := os.Stat(dbPath + ".bak.v1"); err != nil {
		t.Fatalf("expected pre-migration backup %s.bak.v1: %v", dbPath, err)
	}
	ver, err := st.SchemaVersion(ctx)
	if err != nil || ver != 2 {
		t.Fatalf("expected schema version 2, got %d (%v)", ver, err)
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
