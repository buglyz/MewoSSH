package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

func requireSyncRepo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testSyncRepo(t *testing.T) (*Store, *vault.EnvelopeVault) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(t.Context(), filepath.Join(dir, "test.db"))
	requireSyncRepo(t, err)
	t.Cleanup(func() { _ = s.Close() })
	v := vault.New()
	_, err = v.InitDeviceMode(dir)
	requireSyncRepo(t, err)
	t.Cleanup(v.Lock)
	return s, v
}

func TestSyncSchemaV4BacksUpV3(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "schema3.db")
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	requireSyncRepo(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Execute(ctx, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`)
	requireSyncRepo(t, err)
	for i, schema := range []string{schemaV1, schemaV2, schemaV3} {
		for _, stmt := range splitSQLStatements(schema) {
			_, err = db.Execute(ctx, stmt)
			requireSyncRepo(t, err)
		}
		_, err = db.Execute(ctx, `INSERT INTO schema_migrations VALUES(?,1)`, i+1)
		requireSyncRepo(t, err)
	}
	_, err = db.Execute(ctx, `INSERT INTO folders(id,name,created_at) VALUES('fld_old','Legacy',10)`)
	requireSyncRepo(t, err)
	requireSyncRepo(t, db.Close())

	updated, err := Open(ctx, path)
	requireSyncRepo(t, err)
	t.Cleanup(func() { _ = updated.Close() })
	ver, err := updated.SchemaVersion(ctx)
	if err != nil || ver != 5 {
		t.Fatalf("migrated schema = %d: %v", ver, err)
	}
	folders, err := updated.ListFolders(ctx)
	if err != nil || len(folders) != 1 || folders[0].ID != "fld_old" {
		t.Fatalf("v3 folder missing after migration: %v", err)
	}
	requireSyncRepo(t, updated.SaveSyncState(ctx, SyncState{Backend: "s3", ServerRev: 2}))
	requireSyncRepo(t, updated.Close())
	reopen, err := Open(ctx, path)
	requireSyncRepo(t, err)
	t.Cleanup(func() { _ = reopen.Close() })
	state, err := reopen.LoadSyncState(ctx)
	if err != nil || state.Backend != "s3" || state.ServerRev != 2 {
		t.Fatalf("sync state lost on reopen: %+v (%v)", state, err)
	}

	backup, err := sqlite.Open(ctx, path+".bak.v3", sqlite.OpenOptions{ReadOnly: true})
	requireSyncRepo(t, err)
	t.Cleanup(func() { _ = backup.Close() })
	old := &Store{db: backup}
	ver, err = old.SchemaVersion(ctx)
	if err != nil || ver != 3 {
		t.Fatalf("backup schema = %d: %v", ver, err)
	}
	original, err := old.ListFolders(ctx)
	if err != nil || !reflect.DeepEqual(original, folders) {
		t.Fatalf("pre-migration backup lacks original data: %v", err)
	}
	tables, err := backup.Query(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'sync_%'`)
	requireSyncRepo(t, err)
	if len(tables.Values) != 0 {
		t.Fatal("pre-migration backup contains v4 tables")
	}
}

func entityByID(entities []SyncEntity, typ, id string) (SyncEntity, bool) {
	for _, e := range entities {
		if e.EntityType == typ && e.EntityID == id {
			return e, true
		}
	}
	return SyncEntity{}, false
}

func collectSyncRepo(t *testing.T, s *Store, v *vault.EnvelopeVault) []SyncEntity {
	t.Helper()
	out, err := s.CollectSyncableEntities(t.Context(), v)
	requireSyncRepo(t, err)
	return out
}

func TestSyncRepoRoundTripPortableEntities(t *testing.T) {
	ctx := t.Context()
	a, va := testSyncRepo(t)
	b, vb := testSyncRepo(t)
	group, err := a.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{ID: "key_group", Name: "Team"})
	requireSyncRepo(t, err)
	folder, err := a.SaveFolder(ctx, core.Folder{ID: "fld_team", Name: "<Team>", SortOrder: 9})
	requireSyncRepo(t, err)
	key, err := a.CreateSSHKey(ctx, va, core.SSHKeyRecord{GroupID: group.ID, Name: "Key", Algorithm: "Ed25519"},
		[]byte("sensitive-fixture-private-key"), []byte("key-passphrase-fixture"))
	requireSyncRepo(t, err)
	proxy, err := a.SaveProxyWithPassword(ctx, va, core.ProxyConfig{Host: "proxy.internal", Protocol: "socks5", Port: 1080}, []byte("proxy-pass-fixture"))
	requireSyncRepo(t, err)
	conn, err := a.SaveConnectionWithCredentials(ctx, va, core.Connection{FolderID: folder.ID, Name: "Test host",
		Host: "192.0.2.45", Username: "test-user", KeyID: key.ID, ProxyID: proxy.ID, AllowMCP: true, Favorite: true,
		JumpChain: []string{"me@gateway:22"}, Tags: []string{"staging", "team"}},
		[]byte("ssh-password-fixture"), []byte("totp-fixture"))
	requireSyncRepo(t, err)
	requireSyncRepo(t, a.UpsertKnownHost(ctx, core.KnownHostRecord{HostPort: "node.internal:22", KeyType: "ssh-ed25519", FingerprintSHA256: "fixture-fingerprint"}))
	_, err = a.SavePortForward(ctx, core.PortForwardRule{ConnectionID: conn.ID, Kind: "L", BindPort: 2222, TargetHost: "private-forward", TargetPort: 22, AutoStart: true})
	requireSyncRepo(t, err)
	_, err = a.SaveSnippet(ctx, core.Snippet{ID: "snippet_custom", Title: "Read", Template: "echo test", RequireConfirm: true, Favorite: true})
	requireSyncRepo(t, err)
	_, err = a.PutSecret(ctx, va, "ai_local", core.SecretAIAPIKey, []byte("ai-api-key-fixture"))
	requireSyncRepo(t, err)
	for _, kind := range []core.SecretKind{core.SecretSyncAccessToken, core.SecretSyncRefreshToken,
		core.SecretSyncKeyMaterial, core.SecretSyncS3Secret, core.SecretSyncWebDAVPass} {
		_, err = a.PutSecret(ctx, va, string(kind), kind, []byte("device-only-fixture"))
		requireSyncRepo(t, err)
	}
	// Remote data cannot overwrite a reserved local credential by choosing its ID.
	_, err = b.PutSecret(ctx, vb, "reserved", core.SecretSyncKeyMaterial, []byte("my-local-key-material"))
	requireSyncRepo(t, err)
	reserved := []byte(`{"id":"reserved","kind":"password","plaintext":"eHl6"}`)
	if err := b.ApplySyncedEntity(ctx, vb, "secret", "reserved", false, reserved); err == nil {
		t.Fatal("applied a portable secret over a local sync key")
	}

	source := collectSyncRepo(t, a, va)
	changes := make([]SyncChange, 0, len(source))
	gotTypes := make(map[string]bool)
	for _, e := range source {
		gotTypes[e.EntityType] = true
		if e.EntityType == "secret" {
			var sec DecryptedSecretRecord
			requireSyncRepo(t, json.Unmarshal(e.Payload, &sec))
			if strings.HasPrefix(string(sec.Kind), "sync_") || string(sec.Plaintext) == "device-only-fixture" {
				t.Fatal("collected local sync infrastructure credentials")
			}
		}
		changes = append(changes, SyncChange{Entity: &e})
	}
	if len(gotTypes) != 9 {
		t.Fatalf("collected %d entity types", len(gotTypes))
	}
	requireSyncRepo(t, b.CommitSyncChanges(ctx, vb, nil, changes))
	target := collectSyncRepo(t, b, vb)
	if len(source) != len(target) {
		t.Fatalf("entity count changed: %d -> %d", len(source), len(target))
	}
	for i, ent := range source {
		if dst := target[i]; keyMismatch(ent, dst) || !bytes.Equal(ent.Payload, dst.Payload) {
			t.Fatalf("canonical record did not round-trip: %s", ent.EntityType)
		}
	}
	secret, err := b.GetSecret(ctx, vb, key.PrivateKeySecretID, core.SecretPrivateKey)
	if err != nil || string(secret) != "sensitive-fixture-private-key" {
		t.Fatalf("receiving vault cannot open synced private key: %v", err)
	}
	if _, err := b.GetSecret(ctx, va, key.PrivateKeySecretID, core.SecretPrivateKey); !errors.Is(err, vault.ErrCorruptSecretAAD) {
		t.Fatal("remote key was not re-encrypted under the receiving Vault")
	}

	requireSyncRepo(t, a.DeleteConnection(ctx, conn.ID))
	tomb, ok := entityByID(collectSyncRepo(t, a, va), "connection", conn.ID)
	if !ok || !tomb.Deleted || len(tomb.Payload) != 0 {
		t.Fatal("missing canonical soft-delete tombstone")
	}
	requireSyncRepo(t, b.ApplySyncedEntity(ctx, vb, tomb.EntityType, tomb.EntityID, tomb.Deleted, tomb.Payload))
	if e, ok := entityByID(collectSyncRepo(t, b, vb), tomb.EntityType, tomb.EntityID); !ok || !e.Deleted {
		t.Fatal("deleted connection did not remain as a tombstone")
	}
}

func keyMismatch(a, b SyncEntity) bool {
	return a.EntityType != b.EntityType || a.EntityID != b.EntityID || a.Deleted != b.Deleted
}

func TestSyncRepoMetadataConflictsAndGuard(t *testing.T) {
	ctx := t.Context()
	s, v := testSyncRepo(t)
	state, err := s.LoadSyncState(ctx)
	if err != nil || state.Backend != "off" || state.ServerRev != 0 {
		t.Fatalf("default state: %+v %v", state, err)
	}

	c, err := s.SaveConnection(ctx, core.Connection{ID: "test_conn", Name: "old", Host: "fixture"})
	requireSyncRepo(t, err)
	before, ok := entityByID(collectSyncRepo(t, s, v), "connection", c.ID)
	if !ok {
		t.Fatal("missing connection")
	}
	c.Name = "new"
	_, err = s.SaveConnection(ctx, c)
	requireSyncRepo(t, err)
	next := SyncState{Backend: "mewocloud", ServerRev: 5}
	err = s.CommitSyncChanges(ctx, v, &next, []SyncChange{{Before: &before, Entity: &before}})
	if !errors.Is(err, ErrSyncLocalChanged) {
		t.Fatalf("expected local edit guard: %v", err)
	}
	state, err = s.LoadSyncState(ctx)
	requireSyncRepo(t, err)
	conns, err := s.ListConnections(ctx)
	requireSyncRepo(t, err)
	if state.ServerRev != 0 || len(conns) != 1 || conns[0].Name != "new" {
		t.Fatal("failed guard overwrote the cursor or local edit")
	}

	m := SyncEntityMeta{EntityType: "connection", EntityID: c.ID, BaseRev: 4, ContentHash: "opaque", Dirty: true, UpdatedAt: 6}
	requireSyncRepo(t, s.UpsertSyncEntityMeta(ctx, m))
	all, err := s.ListSyncEntityMeta(ctx)
	if err != nil || !reflect.DeepEqual(all, []SyncEntityMeta{m}) {
		t.Fatalf("sync baseline did not round-trip: %v", err)
	}
	requireSyncRepo(t, s.DeleteSyncEntityMeta(ctx, m.EntityType, m.EntityID))
	all, err = s.ListSyncEntityMeta(ctx)
	if err != nil || len(all) != 0 {
		t.Fatalf("metadata wasn't removed: %v", err)
	}
	conflict := SyncConflict{ID: "conf_1", EntityType: m.EntityType, EntityID: m.EntityID, RemoteRev: 6,
		CreatedAt: 12, LocalJSON: `{"ciphertext":"local"}`, RemoteJSON: `{"ciphertext":"remote"}`}
	requireSyncRepo(t, s.SaveSyncConflict(ctx, conflict))
	got, err := s.ListSyncConflicts(ctx)
	if err != nil || !reflect.DeepEqual(got, []SyncConflict{conflict}) {
		t.Fatalf("sync conflict did not round-trip: %v", err)
	}
	if err := s.ResetSyncTracking(ctx); !errors.Is(err, ErrSyncConflictsPending) {
		t.Fatalf("detach didn't protect unresolved conflicts: %v", err)
	}
	requireSyncRepo(t, s.DeleteSyncConflict(ctx, conflict.ID))
	requireSyncRepo(t, s.SaveSyncConflict(ctx, conflict))
	requireSyncRepo(t, s.ClearSyncConflicts(ctx))
	requireSyncRepo(t, s.ResetSyncTracking(ctx))
}

func TestSyncPortableTerminalPreferences(t *testing.T) {
	ctx := t.Context()
	source, sourceVault := testSyncRepo(t)
	target, targetVault := testSyncRepo(t)
	const private = "device-local-config-fixture"
	requireSyncRepo(t, source.SetPreference(ctx, SyncUIPreferenceKey, map[string]any{
		"term_font_size": 16, "term_cursor_blink": true, "local_default_dir": private, "term_dark_scheme": private, "privacy_mask": false,
	}))
	requireSyncRepo(t, source.SetPreference(ctx, "sync_config", map[string]any{"endpoint": private}))
	requireSyncRepo(t, target.SetPreference(ctx, SyncUIPreferenceKey, map[string]any{"local_default_dir": "target-only", "privacy_mask": true}))
	all := collectSyncRepo(t, source, sourceVault)
	preference, ok := entityByID(all, "preference", SyncUIPreferenceKey)
	if !ok || bytes.Contains(preference.Payload, []byte(private)) || bytes.Contains(preference.Payload, []byte("privacy_mask")) {
		t.Fatal("portable terminal preference is missing or contains a device-only setting")
	}
	if _, exists := entityByID(all, "preference", "sync_config"); exists {
		t.Fatal("destination settings entered the portable sync inventory")
	}

	// A target row with only local settings is absent from the sync view,
	// but accepting a cloud preference must preserve those local values.
	absent := SyncEntity{EntityType: "preference", EntityID: SyncUIPreferenceKey}
	requireSyncRepo(t, target.CommitSyncChanges(ctx, targetVault, nil, []SyncChange{{Before: &absent, Entity: &preference}}))
	received, ok := entityByID(collectSyncRepo(t, target, targetVault), "preference", SyncUIPreferenceKey)
	if !ok || !bytes.Equal(received.Payload, preference.Payload) {
		t.Fatalf("portable settings did not round-trip: %s != %s", received.Payload, preference.Payload)
	}
	var raw map[string]any
	_, err := target.GetPreference(ctx, SyncUIPreferenceKey, &raw)
	requireSyncRepo(t, err)
	if raw["local_default_dir"] != "target-only" || raw["privacy_mask"] != true || raw["term_font_size"] != float64(16) {
		t.Fatal("the merge did not preserve the receiving device's local settings")
	}
	requireSyncRepo(t, target.ApplySyncedEntity(ctx, targetVault, "preference", SyncUIPreferenceKey, true, nil))
	if _, ok := entityByID(collectSyncRepo(t, target, targetVault), "preference", SyncUIPreferenceKey); ok {
		t.Fatal("a preference tombstone was re-collected as a live record")
	}
	raw = nil
	_, err = target.GetPreference(ctx, SyncUIPreferenceKey, &raw)
	requireSyncRepo(t, err)
	if raw["local_default_dir"] != "target-only" || raw["privacy_mask"] != true || raw["term_font_size"] != nil {
		t.Fatal("a preference tombstone removed device-local data")
	}
}
