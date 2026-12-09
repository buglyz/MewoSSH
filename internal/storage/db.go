package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

type Store struct {
	db   *sqlite.DB
	path string
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = io.ReadFull(rand.Reader, b)
	return prefix + "_" + hex.EncodeToString(b)
}

func Open(ctx context.Context, dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{
		BusyTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: dbPath}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Path() string { return s.path }

const schemaV1 = `
CREATE TABLE IF NOT EXISTS connections (
    id TEXT PRIMARY KEY,
    group_name TEXT NOT NULL DEFAULT '默认分组',
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL DEFAULT 'root',
    auth_type TEXT NOT NULL DEFAULT 'key',
    credential_secret_id TEXT NOT NULL DEFAULT '',
    key_id TEXT NOT NULL DEFAULT '',
    totp_secret_id TEXT NOT NULL DEFAULT '',
    totp_prompt_hint TEXT NOT NULL DEFAULT '',
    jump_chain_json TEXT NOT NULL DEFAULT '[]',
    proxy_id TEXT NOT NULL DEFAULT '',
    initial_dir TEXT NOT NULL DEFAULT '',
    keep_alive_sec INTEGER NOT NULL DEFAULT 15,
    allow_legacy_crypto INTEGER NOT NULL DEFAULT 0,
    monitor_enabled INTEGER NOT NULL DEFAULT 1,
    allow_mcp INTEGER NOT NULL DEFAULT 0,
    last_connected_at INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS ssh_keys (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    algorithm TEXT NOT NULL,
    bits INTEGER NOT NULL,
    fingerprint_sha256 TEXT NOT NULL,
    public_key TEXT NOT NULL,
    private_key_secret_id TEXT NOT NULL,
    passphrase_secret_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS secrets (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    cipher_version INTEGER NOT NULL DEFAULT 1,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS known_hosts (
    host_port TEXT PRIMARY KEY,
    key_type TEXT NOT NULL,
    fingerprint_sha256 TEXT NOT NULL,
    public_key_base64 TEXT NOT NULL,
    first_seen_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS port_forwards (
    id TEXT PRIMARY KEY,
    connection_id TEXT NOT NULL,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    bind_addr TEXT NOT NULL DEFAULT '127.0.0.1',
    bind_port INTEGER NOT NULL,
    target_host TEXT NOT NULL DEFAULT '',
    target_port INTEGER NOT NULL DEFAULT 0,
    auto_start INTEGER NOT NULL DEFAULT 0,
    standalone INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS proxies (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL,
    username TEXT NOT NULL DEFAULT '',
    password_secret_id TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS snippets (
    id TEXT PRIMARY KEY,
    category TEXT NOT NULL DEFAULT '常用排障',
    title TEXT NOT NULL,
    template TEXT NOT NULL,
    require_confirm INTEGER NOT NULL DEFAULT 0,
    auto_enter INTEGER NOT NULL DEFAULT 1,
    sort_order INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS vault_meta (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    mode TEXT NOT NULL,
    wrapped_dek BLOB NOT NULL,
    dek_nonce BLOB NOT NULL,
    argon2_salt BLOB,
    argon2_time INTEGER NOT NULL DEFAULT 3,
    argon2_memory INTEGER NOT NULL DEFAULT 65536,
    argon2_threads INTEGER NOT NULL DEFAULT 4,
    lock_timeout_sec INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS preferences (
    key TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
`

const currentSchemaVersion = 5

const schemaV2 = `
CREATE TABLE IF NOT EXISTS folders (
    id TEXT PRIMARY KEY,
    parent_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

ALTER TABLE connections ADD COLUMN folder_id TEXT NOT NULL DEFAULT '';
ALTER TABLE connections ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE connections ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0;
ALTER TABLE connections ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS workspace_snapshots (
    id TEXT PRIMARY KEY,
    payload_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
`

const schemaV3 = `
CREATE TABLE ssh_key_groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL
);
ALTER TABLE ssh_keys ADD COLUMN group_id TEXT REFERENCES ssh_key_groups(id) ON DELETE SET NULL;
CREATE INDEX ssh_keys_by_group ON ssh_keys (group_id);
`

const schemaV4 = `
CREATE TABLE sync_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    backend TEXT NOT NULL DEFAULT 'off',
    server_rev INTEGER NOT NULL DEFAULT 0,
    device_id TEXT NOT NULL DEFAULT '',
    last_sync_at INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE sync_entity_meta (
    entity_type TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    base_rev INTEGER NOT NULL DEFAULT 0,
    content_hash TEXT NOT NULL DEFAULT '',
    dirty INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (entity_type, entity_id)
);

CREATE TABLE sync_conflicts (
    id TEXT PRIMARY KEY,
    entity_type TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    local_json TEXT NOT NULL,
    remote_json TEXT NOT NULL,
    remote_rev INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
`

const schemaV5 = `ALTER TABLE snippets ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0`

func (s *Store) SchemaVersion(ctx context.Context) (int64, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`)
	if err != nil {
		return 0, err
	}
	if len(rows.Values) > 0 && len(rows.Values[0]) > 0 {
		return asInt64(rows.Values[0][0]), nil
	}
	return 0, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.Execute(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}

	curVer, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if curVer >= currentSchemaVersion {
		return nil
	}

	// Backup existing non-empty database file before running any incremental schema upgrade
	if st, err := os.Stat(s.path); err == nil && st.Size() > 0 && curVer > 0 {
		if err := copyFile(s.path, fmt.Sprintf("%s.bak.v%d", s.path, curVer)); err != nil {
			return fmt.Errorf("保存数据库升级前备份失败: %w", err)
		}
	}

	now := time.Now().UnixMilli()
	if curVer < 1 {
		var stmts []sqlite.Statement
		for _, chunk := range splitSQLStatements(schemaV1) {
			stmts = append(stmts, sqlite.Statement{SQL: chunk})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`,
			Args: []any{now},
		})
		if _, err := s.db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("apply schema v1: %w", err)
		}
		if err := s.seedDefaultSnippets(ctx); err != nil {
			return err
		}
	}

	if curVer < 2 {
		var stmts []sqlite.Statement
		for _, chunk := range splitSQLStatements(schemaV2) {
			stmts = append(stmts, sqlite.Statement{SQL: chunk})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO schema_migrations (version, applied_at) VALUES (2, ?)`,
			Args: []any{now},
		})
		if _, err := s.db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("apply schema v2: %w", err)
		}
	}

	if curVer < 3 {
		var stmts []sqlite.Statement
		for _, chunk := range splitSQLStatements(schemaV3) {
			stmts = append(stmts, sqlite.Statement{SQL: chunk})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO schema_migrations (version, applied_at) VALUES (3, ?)`,
			Args: []any{now},
		})
		if _, err := s.db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("apply schema v3: %w", err)
		}
	}

	if curVer < 4 {
		var stmts []sqlite.Statement
		for _, chunk := range splitSQLStatements(schemaV4) {
			stmts = append(stmts, sqlite.Statement{SQL: chunk})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO schema_migrations (version, applied_at) VALUES (4, ?)`,
			Args: []any{now},
		})
		if _, err := s.db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("apply schema v4: %w", err)
		}
	}
	if curVer < 5 {
		cols, err := s.db.Query(ctx, `SELECT 1 FROM pragma_table_info('snippets') WHERE name = 'favorite' COLLATE NOCASE`)
		if err != nil {
			return fmt.Errorf("inspect schema for v5: %w", err)
		}
		var stmts []sqlite.Statement
		if len(cols.Values) == 0 {
			stmts = append(stmts, sqlite.Statement{SQL: schemaV5})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO schema_migrations (version, applied_at) VALUES (5, ?)`,
			Args: []any{now},
		})
		if _, err := s.db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("apply schema v5: %w", err)
		}
	}

	return nil
}

func splitSQLStatements(script string) []string {
	var out []string
	start := 0
	for i := 0; i < len(script); i++ {
		if script[i] == ';' {
			stmt := trimASCII(script[start:i])
			if stmt != "" {
				out = append(out, stmt)
			}
			start = i + 1
		}
	}
	if tail := trimASCII(script[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func trimASCII(s string) string {
	i, j := 0, len(s)
	for i < j && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	for j > i && (s[j-1] == ' ' || s[j-1] == '\t' || s[j-1] == '\r' || s[j-1] == '\n') {
		j--
	}
	return s[i:j]
}

func (s *Store) seedDefaultSnippets(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM snippets WHERE deleted_at = 0`)
	if err != nil {
		return err
	}
	if len(rows.Values) > 0 && asInt64(rows.Values[0][0]) > 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	defaults := []sqlite.Statement{
		{
			SQL:  `INSERT INTO snippets (id, category, title, template, require_confirm, auto_enter, sort_order, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, ?)`,
			Args: []any{"snip_nginx_429", "Nginx 排障", "追踪网关高频 429 / 5xx 请求", "tail -n {{lines=200}} /var/log/nginx/{{service=api}}.log | grep -E ' 429 | 50[0-4] '", 0, now},
		},
		{
			SQL:  `INSERT INTO snippets (id, category, title, template, require_confirm, auto_enter, sort_order, updated_at) VALUES (?, ?, ?, ?, ?, 1, 2, ?)`,
			Args: []any{"snip_reload_svc", "发布变更", "校验配置并平滑热重载服务", "nginx -t && systemctl reload {{service=nginx}} && systemctl status {{service=nginx}} --no-pager", 1, now},
		},
		{
			SQL:  `INSERT INTO snippets (id, category, title, template, require_confirm, auto_enter, sort_order, updated_at) VALUES (?, ?, ?, ?, ?, 1, 3, ?)`,
			Args: []any{"snip_tcp_stat", "网络诊断", "统计指定端口 TCP 状态分布", "ss -tan '( sport = :{{port=8443}} )' | awk 'NR>1 {++s[$1]} END {for(k in s) print k, s[k]}'", 0, now},
		},
		{
			SQL:  `INSERT INTO snippets (id, category, title, template, require_confirm, auto_enter, sort_order, updated_at) VALUES (?, ?, ?, ?, ?, 1, 4, ?)`,
			Args: []any{"snip_disk_top", "磁盘清理", "扫描当前目录体积 Top 10", "du -xhd1 . | sort -hr | head -n 10", 0, now},
		},
	}
	_, err = s.db.Transaction(ctx, defaults)
	return err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case int:
		return int64(x)
	default:
		return 0
	}
}

func asBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		return nil
	}
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
