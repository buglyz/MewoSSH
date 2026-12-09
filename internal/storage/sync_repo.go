package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

type SyncState struct {
	Backend    string
	ServerRev  int64
	DeviceID   string
	LastSyncAt int64
	LastError  string
}

type SyncEntityMeta struct {
	EntityType  string
	EntityID    string
	BaseRev     int64
	ContentHash string // fingerprint of the last acknowledged version
	Dirty       bool
	UpdatedAt   int64
}

type SyncConflict struct {
	ID         string
	EntityType string
	EntityID   string
	LocalJSON  string
	RemoteJSON string
	RemoteRev  int64
	CreatedAt  int64
}

// SyncEntity uses the SQLite primary key. The sync engine derives a separate
// opaque wire ID, since a local key (notably known_hosts.host_port) may be private.
type SyncEntity struct {
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	Deleted    bool            `json:"deleted"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	UpdatedAt  int64           `json:"updated_at_ms,omitempty"`
	rowToken   string
}

var ErrSyncLocalChanged = errors.New("storage: 同步期间本地记录已更改，请重试")
var ErrSyncConflictsPending = errors.New("storage: 请先处理待解决的同步冲突")

func (s *Store) LoadSyncState(ctx context.Context) (SyncState, error) {
	rows, err := s.db.Query(ctx, `SELECT backend, server_rev, device_id, last_sync_at, last_error FROM sync_state WHERE id=1`)
	if err != nil {
		return SyncState{}, err
	}
	if len(rows.Values) == 0 {
		return SyncState{Backend: "off"}, nil
	}
	r := rows.Values[0]
	return SyncState{asString(r[0]), asInt64(r[1]), asString(r[2]), asInt64(r[3]), asString(r[4])}, nil
}

func syncStateStatement(state SyncState) sqlite.Statement {
	if state.Backend == "" {
		state.Backend = "off"
	}
	return sqlite.Statement{SQL: `
		INSERT INTO sync_state (id, backend, server_rev, device_id, last_sync_at, last_error)
		VALUES (1, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET backend=excluded.backend, server_rev=excluded.server_rev,
			device_id=excluded.device_id, last_sync_at=excluded.last_sync_at, last_error=excluded.last_error
	`, Args: []any{state.Backend, state.ServerRev, state.DeviceID, state.LastSyncAt, vault.SanitizeLogText(state.LastError)}}
}

func (s *Store) SaveSyncState(ctx context.Context, state SyncState) error {
	stmt := syncStateStatement(state)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return err
}

func (s *Store) ListSyncEntityMeta(ctx context.Context) ([]SyncEntityMeta, error) {
	rows, err := s.db.Query(ctx, `SELECT entity_type, entity_id, base_rev, content_hash, dirty, updated_at
		FROM sync_entity_meta ORDER BY entity_type, entity_id`)
	if err != nil {
		return nil, err
	}
	out := make([]SyncEntityMeta, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, SyncEntityMeta{asString(r[0]), asString(r[1]), asInt64(r[2]), asString(r[3]), asInt64(r[4]) != 0, asInt64(r[5])})
	}
	return out, nil
}

func syncMetaStatement(m SyncEntityMeta) sqlite.Statement {
	return sqlite.Statement{SQL: `
		INSERT INTO sync_entity_meta (entity_type, entity_id, base_rev, content_hash, dirty, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(entity_type, entity_id) DO UPDATE SET base_rev=excluded.base_rev,
			content_hash=excluded.content_hash, dirty=excluded.dirty, updated_at=excluded.updated_at
	`, Args: []any{m.EntityType, m.EntityID, m.BaseRev, m.ContentHash, boolToInt(m.Dirty), m.UpdatedAt}}
}

func (s *Store) UpsertSyncEntityMeta(ctx context.Context, m SyncEntityMeta) error {
	stmt := syncMetaStatement(m)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return err
}

func (s *Store) DeleteSyncEntityMeta(ctx context.Context, entityType, entityID string) error {
	_, err := s.db.Execute(ctx, `DELETE FROM sync_entity_meta WHERE entity_type=? AND entity_id=?`, entityType, entityID)
	return err
}

// ListSyncConflicts returns the stored conflict envelopes. The sync engine
// opens them for presentation and resolution.
func (s *Store) ListSyncConflicts(ctx context.Context) ([]SyncConflict, error) {
	rows, err := s.db.Query(ctx, `SELECT id, entity_type, entity_id, local_json, remote_json, remote_rev, created_at
		FROM sync_conflicts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	out := make([]SyncConflict, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, SyncConflict{asString(r[0]), asString(r[1]), asString(r[2]), asString(r[3]), asString(r[4]), asInt64(r[5]), asInt64(r[6])})
	}
	return out, nil
}

func syncConflictStatement(c SyncConflict) sqlite.Statement {
	return sqlite.Statement{SQL: `
		INSERT INTO sync_conflicts (id, entity_type, entity_id, local_json, remote_json, remote_rev, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET local_json=excluded.local_json, remote_json=excluded.remote_json,
			remote_rev=excluded.remote_rev
	`, Args: []any{c.ID, c.EntityType, c.EntityID, c.LocalJSON, c.RemoteJSON, c.RemoteRev, c.CreatedAt}}
}

func (s *Store) SaveSyncConflict(ctx context.Context, c SyncConflict) error {
	stmt := syncConflictStatement(c)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return err
}

func (s *Store) DeleteSyncConflict(ctx context.Context, id string) error {
	_, err := s.db.Execute(ctx, `DELETE FROM sync_conflicts WHERE id=?`, id)
	return err
}

func (s *Store) ClearSyncConflicts(ctx context.Context) error {
	_, err := s.db.Execute(ctx, `DELETE FROM sync_conflicts`)
	return err
}

// Local encrypted merge backups use their own IDs in workspace_snapshots;
// session layout still reads and writes only the row named "last".
const LocalSyncSnapshotPrefix = "sync_merge_"

func (s *Store) SaveLocalSyncSnapshot(ctx context.Context, id string, payload []byte) error {
	_, err := s.db.Execute(ctx, `INSERT INTO workspace_snapshots (id, payload_json, updated_at) VALUES (?, ?, ?)`,
		id, string(payload), time.Now().UnixMilli())
	return err
}

func (s *Store) ReadLocalSyncSnapshot(ctx context.Context, id string) ([]byte, error) {
	rows, err := s.db.Query(ctx, `SELECT payload_json FROM workspace_snapshots WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, ErrNotFound
	}
	return asBytes(rows.Values[0][0]), nil
}

func (s *Store) ListLocalSyncSnapshotMetadata(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := s.db.Query(ctx, `SELECT json_extract(payload_json,'$.snapshot')
		FROM workspace_snapshots WHERE id GLOB ? ORDER BY updated_at DESC`, LocalSyncSnapshotPrefix+"*")
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(rows.Values))
	for _, row := range rows.Values {
		out = append(out, asBytes(row[0]))
	}
	return out, nil
}

// ResetSyncTracking is used after an explicit change of sync destination.
// The CHECK guard keeps the original association intact if conflicts remain.
func (s *Store) ResetSyncTracking(ctx context.Context) error {
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `INSERT INTO sync_state(id) SELECT 0 WHERE EXISTS(SELECT 1 FROM sync_conflicts)`},
		{SQL: `DELETE FROM sync_entity_meta`},
		{SQL: `DELETE FROM sync_state`},
		{SQL: `DELETE FROM secrets WHERE kind=?`, Args: []any{core.SecretSyncKeyMaterial}},
	})
	var sqlErr *sqlite.Error
	if errors.As(err, &sqlErr) && sqlErr.ExtendedCode == 275 {
		return ErrSyncConflictsPending
	}
	return err
}

// The field lists describe both the canonical payload and its exact SQLite
// upsert. Bookkeeping timestamps are carried separately, so touching an
// updated_at column (or seeding a built-in snippet) doesn't change its content.
type syncTable struct {
	entity, table, key, fields string
	updated, softDelete        bool
}

var syncTables = []syncTable{
	{"folder", "folders", "id", "id parent_id name sort_order created_at", false, false},
	{"ssh_key_group", "ssh_key_groups", "id", "id name", false, false},
	{"secret", "secrets", "id", "id kind", true, true},
	{"proxy", "proxies", "id", "id name protocol host port username password_secret_id", true, true},
	{"ssh_key", "ssh_keys", "id", "id group_id name algorithm bits fingerprint_sha256 public_key private_key_secret_id passphrase_secret_id created_at", true, true},
	{"connection", "connections", "id", "id folder_id group_name name host port username auth_type credential_secret_id key_id totp_secret_id totp_prompt_hint jump_chain proxy_id tags favorite sort_order initial_dir keep_alive_sec allow_legacy_crypto monitor_enabled allow_mcp last_connected_at", true, true},
	{"known_host", "known_hosts", "host_port", "host_port key_type fingerprint_sha256 public_key_base64 first_seen_at", true, false},
	{"port_forward", "port_forwards", "id", "id connection_id name kind bind_addr bind_port target_host target_port auto_start standalone", true, true},
	{"snippet", "snippets", "id", "id category title template require_confirm auto_enter sort_order favorite", true, true},
	{"preference", "preferences", "key", "", true, false},
}

// Allowlist the portable credential kinds; provider credentials and the cached
// Sync DEK must never be collected (even if a new local-only kind is added).
func syncableSecret(kind core.SecretKind) bool {
	switch kind {
	case core.SecretPassword, core.SecretPrivateKey, core.SecretKeyPassphrase,
		core.SecretTOTPSeed, core.SecretProxyPassword, core.SecretAIAPIKey:
		return true
	default:
		return false
	}
}

const portableSecretSQL = "kind IN ('password','private_key','key_passphrase','totp_seed','proxy_password','ai_api_key')"

func syncTableFor(entityType string) (syncTable, error) {
	for _, t := range syncTables {
		if t.entity == entityType {
			return t, nil
		}
	}
	return syncTable{}, errors.New("storage: 不支持的同步实体类型")
}

func IsSyncableEntityType(entityType string) bool {
	_, err := syncTableFor(entityType)
	return err == nil
}

func syncFieldType(field string) byte {
	switch field {
	case "favorite", "allow_legacy_crypto", "monitor_enabled", "allow_mcp",
		"auto_start", "standalone", "require_confirm", "auto_enter":
		return 'b'
	case "sort_order", "port", "created_at", "first_seen_at", "bits",
		"last_connected_at", "keep_alive_sec", "bind_port", "target_port":
		return 'i'
	case "jump_chain", "tags":
		return 'a'
	default:
		return 's'
	}
}

func (t syncTable) payloadSQL() string {
	if t.entity == "preference" {
		return "json_object('key',key,'value'," + portableUIPreferenceJSON("value_json") + ")"
	}
	var fields []string
	for _, f := range strings.Fields(t.fields) {
		if t.entity == "snippet" && f == "favorite" {
			continue // Omit false to keep pre-v5 sync baselines valid.
		}
		expr := f
		switch syncFieldType(f) {
		case 'b':
			expr = "json(CASE WHEN " + f + " != 0 THEN 'true' ELSE 'false' END)"
		case 'a':
			col := f + "_json"
			expr = "json(CASE WHEN json_valid(" + col + ") AND substr(ltrim(" + col + "),1,1)='[' THEN " + col + " ELSE 'null' END)"
		}
		if t.entity == "ssh_key" && f == "group_id" {
			expr = "COALESCE(group_id,'')"
		}
		fields = append(fields, "'"+f+"'", expr)
	}
	payload := "json_object(" + strings.Join(fields, ",") + ")"
	if t.entity == "snippet" {
		return "json_patch(" + payload + `,CASE WHEN favorite != 0 THEN '{"favorite":true}' ELSE '{}' END)`
	}
	return payload
}

func (t syncTable) timesSQL() (updated, deleted string) {
	updated, deleted = "0", "0"
	if t.updated {
		updated = "updated_at"
	} else if t.entity == "folder" {
		updated = "created_at"
	}
	if t.softDelete {
		deleted = "deleted_at"
	}
	return updated, deleted
}

// Exact comparison, including the vault ciphertext for a secret, detects an
// edit that arrives between collection and the sync transaction.
func (t syncTable) rowTokenSQL(payload, updated, deleted string) string {
	extra := ""
	if t.entity == "secret" {
		extra = ",cipher_version,hex(nonce),hex(ciphertext)"
	}
	return "json_array(" + payload + "," + updated + "," + deleted + extra + ")"
}

func (s *Store) CollectSyncableEntities(ctx context.Context, v *vault.EnvelopeVault) ([]SyncEntity, error) {
	queries := make([]string, 0, len(syncTables))
	for i, t := range syncTables {
		payload := t.payloadSQL()
		updated, deleted := t.timesSQL()
		secret, where := "NULL,NULL,0", ""
		if t.entity == "secret" {
			secret, where = "nonce,ciphertext,cipher_version", " WHERE "+portableSecretSQL
		} else if t.entity == "preference" {
			where = " WHERE " + portableUIPreferenceSQL
		}
		queries = append(queries, fmt.Sprintf("SELECT %d,'%s',%s,%s,%s,%s,%s,%s FROM %s%s",
			i, t.entity, t.key, updated, deleted, payload, t.rowTokenSQL(payload, updated, deleted), secret, t.table, where))
	}
	// One SQLite read snapshot, including rows that have been soft-deleted.
	rows, err := s.db.Query(ctx, strings.Join(queries, " UNION ALL ")+" ORDER BY 1,3")
	if err != nil {
		return nil, err
	}
	out := make([]SyncEntity, 0, len(rows.Values))
	for _, r := range rows.Values {
		e := SyncEntity{EntityType: asString(r[1]), EntityID: asString(r[2]), UpdatedAt: asInt64(r[3]),
			Deleted: asInt64(r[4]) > 0, rowToken: asString(r[6])}
		if !e.Deleted {
			e.Payload = json.RawMessage(asString(r[5]))
			if e.EntityType == "secret" {
				if v == nil {
					return nil, vault.ErrVaultLocked
				}
				if asInt64(r[9]) != 1 {
					return nil, errors.New("storage: 不支持的本地凭据加密版本")
				}
				var sec DecryptedSecretRecord
				if err := json.Unmarshal(e.Payload, &sec); err != nil {
					return nil, errors.New("storage: 本地凭据格式无效")
				}
				pt, err := v.Open(e.EntityID, sec.Kind, asBytes(r[7]), asBytes(r[8]))
				if err != nil {
					return nil, err
				}
				sec.Plaintext = pt
				e.Payload, err = json.Marshal(sec)
				clear(pt)
				if err != nil {
					return nil, err
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func syncGuard(t syncTable, e SyncEntity) sqlite.Statement {
	updated, deleted := t.timesSQL()
	scope := ""
	if t.entity == "preference" {
		scope = " AND " + portableUIPreferenceSQL
	}
	// id=0 violates sync_state's CHECK only when the row changed. All guards
	// run before any writes under BEGIN IMMEDIATE, including dependency changes.
	return sqlite.Statement{SQL: "INSERT INTO sync_state(id) SELECT 0 WHERE COALESCE((SELECT " +
		t.rowTokenSQL(t.payloadSQL(), updated, deleted) + " FROM " + t.table + " WHERE " + t.key + "=?" + scope + "),'') != ?",
		Args: []any{e.EntityID, e.rowToken}}
}

func decodeSyncFields(t syncTable, e SyncEntity) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	var id string
	if e.EntityID == "" || json.Unmarshal(e.Payload, &fields) != nil ||
		json.Unmarshal(fields[t.key], &id) != nil || id != e.EntityID {
		return nil, errors.New("storage: 同步记录标识或内容无效")
	}
	return fields, nil
}

func syncValue(field string, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || (bytes.Equal(raw, []byte("null")) && syncFieldType(field) != 'a') {
		return nil, errors.New("storage: 同步记录缺少字段")
	}
	switch syncFieldType(field) {
	case 'b':
		var v bool
		err := json.Unmarshal(raw, &v)
		return boolToInt(v), err
	case 'i':
		var v int64
		err := json.Unmarshal(raw, &v)
		return v, err
	case 'a':
		var v []string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		canonical, err := json.Marshal(v)
		return string(canonical), err
	default:
		var v string
		err := json.Unmarshal(raw, &v)
		return v, err
	}
}

func syncWrite(t syncTable, v *vault.EnvelopeVault, e SyncEntity) (sqlite.Statement, error) {
	if e.EntityID == "" {
		return sqlite.Statement{}, errors.New("storage: 同步记录缺少标识")
	}
	at := e.UpdatedAt
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	if t.entity == "preference" {
		return syncWriteUIPreference(t, e, at)
	}
	if e.Deleted {
		where := " WHERE " + t.key + "=?"
		if !t.softDelete {
			return sqlite.Statement{SQL: "DELETE FROM " + t.table + where, Args: []any{e.EntityID}}, nil
		}
		if t.entity == "secret" {
			where += " AND " + portableSecretSQL
		}
		return sqlite.Statement{SQL: "UPDATE " + t.table + " SET deleted_at=?,updated_at=?" + where + " AND deleted_at=0",
			Args: []any{at, at, e.EntityID}}, nil
	}

	fields, err := decodeSyncFields(t, e)
	if err != nil {
		return sqlite.Statement{}, err
	}
	if t.entity == "secret" {
		var sec DecryptedSecretRecord
		if json.Unmarshal(e.Payload, &sec) != nil || fields["plaintext"] == nil || !syncableSecret(sec.Kind) {
			return sqlite.Statement{}, errors.New("storage: 同步凭据的类型或内容无效")
		}
		defer clear(sec.Plaintext)
		if v == nil {
			return sqlite.Statement{}, vault.ErrVaultLocked
		}
		nonce, ct, err := v.Seal(e.EntityID, sec.Kind, sec.Plaintext)
		if err != nil {
			return sqlite.Statement{}, err
		}
		return sqlite.Statement{SQL: `
			INSERT INTO secrets(id,kind,cipher_version,nonce,ciphertext,updated_at,deleted_at)
			VALUES (?,?,1,?,?,?,0)
			ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,cipher_version=1,nonce=excluded.nonce,
				ciphertext=excluded.ciphertext,updated_at=excluded.updated_at,deleted_at=0
		`, Args: []any{e.EntityID, string(sec.Kind), nonce, ct, at}}, nil
	}

	var cols, params, updates []string
	var args []any
	add := func(col, param string, value any) {
		cols, params, args = append(cols, col), append(params, param), append(args, value)
		if col != t.key {
			updates = append(updates, col+"=excluded."+col)
		}
	}
	for _, f := range strings.Fields(t.fields) {
		raw := fields[f]
		if t.entity == "snippet" && f == "favorite" && raw == nil {
			raw = json.RawMessage("false")
		}
		val, err := syncValue(f, raw)
		if err != nil {
			return sqlite.Statement{}, fmt.Errorf("storage: 同步字段 %s 格式无效", f)
		}
		col, param := f, "?"
		if syncFieldType(f) == 'a' {
			col += "_json"
		}
		if t.entity == "ssh_key" && f == "group_id" {
			param = "NULLIF(?,'')"
		}
		add(col, param, val)
	}
	if t.updated {
		add("updated_at", "?", at)
	}
	if t.softDelete {
		add("deleted_at", "?", int64(0))
	}
	return sqlite.Statement{SQL: "INSERT INTO " + t.table + "(" + strings.Join(cols, ",") + ") VALUES (" +
		strings.Join(params, ",") + ") ON CONFLICT(" + t.key + ") DO UPDATE SET " + strings.Join(updates, ","),
		Args: args}, nil
}

func (s *Store) ApplySyncedEntity(ctx context.Context, v *vault.EnvelopeVault, entityType, entityID string, deleted bool, payload []byte) error {
	e := SyncEntity{EntityType: entityType, EntityID: entityID, Deleted: deleted, Payload: payload}
	return s.CommitSyncChanges(ctx, v, nil, []SyncChange{{Entity: &e}})
}

// SyncChange groups a record, its baseline, and its conflict transition.
// Before is the collected local row, or an identity-only SyncEntity to assert
// the row was absent. Push acknowledgments don't modify the underlying row.
type SyncChange struct {
	Before           *SyncEntity
	Entity           *SyncEntity
	Meta             *SyncEntityMeta
	Conflict         *SyncConflict
	DeleteConflictID string
}

// CommitSyncChanges applies dependency-ordered entity writes, bookkeeping and
// (when supplied) the pull cursor as one SQLite transaction.
func (s *Store) CommitSyncChanges(ctx context.Context, v *vault.EnvelopeVault, state *SyncState, changes []SyncChange) error {
	var guards, groups, writes, deletes, bookkeeping []sqlite.Statement
	for _, c := range changes {
		if e := c.Before; e != nil {
			t, err := syncTableFor(e.EntityType)
			if err != nil {
				return err
			}
			guards = append(guards, syncGuard(t, *e))
		}
		if e := c.Entity; e != nil {
			t, err := syncTableFor(e.EntityType)
			if err != nil {
				return err
			}
			if e.EntityType == "secret" {
				// Never overwrite a non-portable local secret, even if a synced
				// payload or user backup happened to use its ID.
				guards = append(guards, sqlite.Statement{SQL: `INSERT INTO sync_state(id) SELECT 0
					WHERE EXISTS(SELECT 1 FROM secrets WHERE id=? AND NOT (` + portableSecretSQL + `))`, Args: []any{e.EntityID}})
			}
			stmt, err := syncWrite(t, v, *e)
			if err != nil {
				return err
			}
			switch {
			case e.EntityType == "ssh_key_group" && !e.Deleted:
				groups = append(groups, stmt)
			case e.EntityType == "ssh_key_group":
				deletes = append(deletes, stmt)
			default:
				writes = append(writes, stmt)
			}
		}
		if m := c.Meta; m != nil {
			bookkeeping = append(bookkeeping, syncMetaStatement(*m))
		}
		if c.DeleteConflictID != "" {
			bookkeeping = append(bookkeeping, sqlite.Statement{SQL: `DELETE FROM sync_conflicts WHERE id=?`, Args: []any{c.DeleteConflictID}})
		}
		if c.Conflict != nil {
			bookkeeping = append(bookkeeping, syncConflictStatement(*c.Conflict))
		}
	}
	if state != nil {
		bookkeeping = append(bookkeeping, syncStateStatement(*state))
	}
	stmts := append(guards, groups...)
	stmts = append(stmts, writes...)
	stmts = append(stmts, deletes...)
	stmts = append(stmts, bookkeeping...)
	_, err := s.db.Transaction(ctx, stmts)
	var sqlErr *sqlite.Error
	if len(guards) > 0 && errors.As(err, &sqlErr) && sqlErr.ExtendedCode == 275 { // SQLITE_CONSTRAINT_CHECK
		return ErrSyncLocalChanged
	}
	return err
}
