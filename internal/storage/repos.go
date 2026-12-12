package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

var (
	ErrNotFound = errors.New("storage: 记录不存在")
	ErrKeyInUse = errors.New("密钥仍被主机引用")
)

type DecryptedSecretRecord struct {
	ID        string          `json:"id"`
	Kind      core.SecretKind `json:"kind"`
	Plaintext []byte          `json:"plaintext"`
	UpdatedAt int64           `json:"updated_at"`
}

// --- Vault Meta & Isolated Encrypted Secrets ---

func (s *Store) LoadVaultMeta(ctx context.Context) (vault.Meta, bool, error) {
	rows, err := s.db.Query(ctx, `SELECT mode, wrapped_dek, dek_nonce, argon2_salt, argon2_time, argon2_memory, argon2_threads, lock_timeout_sec FROM vault_meta WHERE id = 1`)
	if err != nil {
		return vault.Meta{}, false, err
	}
	if len(rows.Values) == 0 {
		return vault.Meta{}, false, nil
	}
	r := rows.Values[0]
	return vault.Meta{
		Mode:           vault.Mode(asString(r[0])),
		WrappedDEK:     asBytes(r[1]),
		DEKNonce:       asBytes(r[2]),
		Argon2Salt:     asBytes(r[3]),
		Argon2Time:     uint32(asInt64(r[4])),
		Argon2Memory:   uint32(asInt64(r[5])),
		Argon2Threads:  uint8(asInt64(r[6])),
		LockTimeoutSec: int(asInt64(r[7])),
	}, true, nil
}

func (s *Store) SaveVaultMeta(ctx context.Context, m vault.Meta) error {
	_, err := s.db.Execute(ctx, `
		INSERT INTO vault_meta (id, mode, wrapped_dek, dek_nonce, argon2_salt, argon2_time, argon2_memory, argon2_threads, lock_timeout_sec)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			mode=excluded.mode,
			wrapped_dek=excluded.wrapped_dek,
			dek_nonce=excluded.dek_nonce,
			argon2_salt=excluded.argon2_salt,
			argon2_time=excluded.argon2_time,
			argon2_memory=excluded.argon2_memory,
			argon2_threads=excluded.argon2_threads,
			lock_timeout_sec=excluded.lock_timeout_sec
	`, string(m.Mode), m.WrappedDEK, m.DEKNonce, m.Argon2Salt, int64(m.Argon2Time), int64(m.Argon2Memory), int64(m.Argon2Threads), int64(m.LockTimeoutSec))
	return err
}

func (s *Store) PutSecret(ctx context.Context, v *vault.EnvelopeVault, secretID string, kind core.SecretKind, plaintext []byte) (string, error) {
	if secretID == "" {
		secretID = NewID("sec")
	}
	stmt, err := encryptedSecretStatement(v, secretID, kind, plaintext)
	if err != nil {
		return "", err
	}
	_, err = s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return secretID, err
}

func encryptedSecretStatement(v *vault.EnvelopeVault, secretID string, kind core.SecretKind, plaintext []byte) (sqlite.Statement, error) {
	nonce, ct, err := v.Seal(secretID, kind, plaintext)
	if err != nil {
		return sqlite.Statement{}, err
	}
	now := time.Now().UnixMilli()
	return sqlite.Statement{SQL: `
		INSERT INTO secrets (id, kind, cipher_version, nonce, ciphertext, updated_at, deleted_at)
		VALUES (?, ?, 1, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, nonce=excluded.nonce, ciphertext=excluded.ciphertext, updated_at=excluded.updated_at, deleted_at=0
	`, Args: []any{secretID, string(kind), nonce, ct, now}}, nil
}

func (s *Store) GetSecret(ctx context.Context, v *vault.EnvelopeVault, secretID string, expectedKind core.SecretKind) ([]byte, error) {
	if secretID == "" {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT nonce, ciphertext FROM secrets WHERE id = ? AND deleted_at = 0`, secretID)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, ErrNotFound
	}
	r := rows.Values[0]
	return v.Open(secretID, expectedKind, asBytes(r[0]), asBytes(r[1]))
}

// DeleteSecret removes the specified encrypted record without decrypting it.
func (s *Store) DeleteSecret(ctx context.Context, secretID string, kind core.SecretKind) error {
	stmt := deleteSecretStatement(secretID, kind)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return err
}

func deleteSecretStatement(secretID string, kind core.SecretKind) sqlite.Statement {
	return sqlite.Statement{SQL: `DELETE FROM secrets WHERE id = ? AND kind = ?`, Args: []any{secretID, string(kind)}}
}

func (s *Store) ListDecryptedSecrets(ctx context.Context, v *vault.EnvelopeVault) ([]DecryptedSecretRecord, error) {
	rows, err := s.db.Query(ctx, `SELECT id, kind, nonce, ciphertext, updated_at FROM secrets WHERE deleted_at = 0`)
	if err != nil {
		return nil, err
	}
	out := make([]DecryptedSecretRecord, 0, len(rows.Values))
	for _, r := range rows.Values {
		id := asString(r[0])
		kind := core.SecretKind(asString(r[1]))
		pt, err := v.Open(id, kind, asBytes(r[2]), asBytes(r[3]))
		if err != nil {
			return nil, err
		}
		out = append(out, DecryptedSecretRecord{
			ID:        id,
			Kind:      kind,
			Plaintext: pt,
			UpdatedAt: asInt64(r[4]),
		})
	}
	return out, nil
}

// --- Folders & Connections ---

func (s *Store) ListFolders(ctx context.Context) ([]core.Folder, error) {
	rows, err := s.db.Query(ctx, `SELECT id, parent_id, name, sort_order, created_at FROM folders ORDER BY sort_order ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	out := make([]core.Folder, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.Folder{
			ID:        asString(r[0]),
			ParentID:  asString(r[1]),
			Name:      asString(r[2]),
			SortOrder: int(asInt64(r[3])),
			CreatedAt: asInt64(r[4]),
		})
	}
	return out, nil
}

func (s *Store) SaveFolder(ctx context.Context, f core.Folder) (core.Folder, error) {
	f, stmt := folderStatement(f)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return f, err
}

func folderStatement(f core.Folder) (core.Folder, sqlite.Statement) {
	now := time.Now().UnixMilli()
	if f.ID == "" {
		f.ID = NewID("fld")
	}
	if f.CreatedAt == 0 {
		f.CreatedAt = now
	}
	return f, sqlite.Statement{SQL: `
		INSERT INTO folders (id, parent_id, name, sort_order, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET parent_id=excluded.parent_id, name=excluded.name, sort_order=excluded.sort_order
	`, Args: []any{f.ID, f.ParentID, f.Name, int64(f.SortOrder), f.CreatedAt}}
}

func (s *Store) DeleteFolder(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `UPDATE connections SET folder_id = '', updated_at = ? WHERE folder_id = ?`, Args: []any{now, id}},
		{SQL: `UPDATE folders SET parent_id = '' WHERE parent_id = ?`, Args: []any{id}},
		{SQL: `DELETE FROM folders WHERE id = ?`, Args: []any{id}},
	})
	return err
}

func (s *Store) ListConnections(ctx context.Context) ([]core.Connection, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, folder_id, group_name, name, host, port, username, auth_type, credential_secret_id, key_id,
		       totp_secret_id, totp_prompt_hint, jump_chain_json, proxy_id, tags_json, favorite, sort_order,
		       initial_dir, keep_alive_sec, allow_legacy_crypto, monitor_enabled, allow_mcp, last_connected_at, updated_at
		FROM connections WHERE deleted_at = 0
		ORDER BY favorite DESC, sort_order ASC, last_connected_at DESC, updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	out := make([]core.Connection, 0, len(rows.Values))
	for _, r := range rows.Values {
		var jumps []string
		_ = json.Unmarshal([]byte(asString(r[12])), &jumps)
		var tags []string
		_ = json.Unmarshal([]byte(asString(r[14])), &tags)
		out = append(out, core.Connection{
			ID:                 asString(r[0]),
			FolderID:           asString(r[1]),
			GroupName:          asString(r[2]),
			Name:               asString(r[3]),
			Host:               asString(r[4]),
			Port:               int(asInt64(r[5])),
			Username:           asString(r[6]),
			AuthType:           core.AuthMethod(asString(r[7])),
			CredentialSecretID: asString(r[8]),
			KeyID:              asString(r[9]),
			TOTPSecretID:       asString(r[10]),
			TOTPPromptHint:     asString(r[11]),
			JumpChain:          jumps,
			ProxyID:            asString(r[13]),
			Tags:               tags,
			Favorite:           asInt64(r[15]) != 0,
			SortOrder:          int(asInt64(r[16])),
			InitialDir:         asString(r[17]),
			KeepAliveSec:       int(asInt64(r[18])),
			AllowLegacyCrypto:  asInt64(r[19]) != 0,
			MonitorEnabled:     asInt64(r[20]) != 0,
			AllowMCP:           asInt64(r[21]) != 0,
			LastConnectedAt:    asInt64(r[22]),
			UpdatedAt:          asInt64(r[23]),
		})
	}
	return out, nil
}

func (s *Store) SaveConnection(ctx context.Context, c core.Connection) (core.Connection, error) {
	if c.ID == "" && c.KeepAliveSec == 0 {
		c.KeepAliveSec = 15
	}
	c, stmt := connectionStatement(c)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return c, err
}

func connectionStatement(c core.Connection) (core.Connection, sqlite.Statement) {
	if c.ID == "" {
		c.ID = NewID("conn")
	}
	if c.GroupName == "" {
		c.GroupName = "默认分组"
	}
	if c.Port <= 0 {
		c.Port = 22
	}
	c.UpdatedAt = time.Now().UnixMilli()
	jumpJSON, _ := json.Marshal(c.JumpChain)
	if len(jumpJSON) == 0 {
		jumpJSON = []byte("[]")
	}
	tagsJSON, _ := json.Marshal(c.Tags)
	if len(tagsJSON) == 0 {
		tagsJSON = []byte("[]")
	}

	stmt := sqlite.Statement{SQL: `
		INSERT INTO connections (
			id, folder_id, group_name, name, host, port, username, auth_type, credential_secret_id, key_id,
			totp_secret_id, totp_prompt_hint, jump_chain_json, proxy_id, tags_json, favorite, sort_order,
			initial_dir, keep_alive_sec, allow_legacy_crypto, monitor_enabled, allow_mcp, last_connected_at, updated_at, deleted_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET
			folder_id=excluded.folder_id,
			group_name=excluded.group_name,
			name=excluded.name,
			host=excluded.host,
			port=excluded.port,
			username=excluded.username,
			auth_type=excluded.auth_type,
			credential_secret_id=excluded.credential_secret_id,
			key_id=excluded.key_id,
			totp_secret_id=excluded.totp_secret_id,
			totp_prompt_hint=excluded.totp_prompt_hint,
			jump_chain_json=excluded.jump_chain_json,
			proxy_id=excluded.proxy_id,
			tags_json=excluded.tags_json,
			favorite=excluded.favorite,
			sort_order=excluded.sort_order,
			initial_dir=excluded.initial_dir,
			keep_alive_sec=excluded.keep_alive_sec,
			allow_legacy_crypto=excluded.allow_legacy_crypto,
			monitor_enabled=excluded.monitor_enabled,
			allow_mcp=excluded.allow_mcp,
			last_connected_at=excluded.last_connected_at,
			updated_at=excluded.updated_at,
			deleted_at=0
	`, Args: []any{
		c.ID, c.FolderID, c.GroupName, c.Name, c.Host, int64(c.Port), c.Username, string(c.AuthType),
		c.CredentialSecretID, c.KeyID, c.TOTPSecretID, c.TOTPPromptHint, string(jumpJSON),
		c.ProxyID, string(tagsJSON), boolToInt(c.Favorite), int64(c.SortOrder),
		c.InitialDir, int64(c.KeepAliveSec), boolToInt(c.AllowLegacyCrypto),
		boolToInt(c.MonitorEnabled), boolToInt(c.AllowMCP), c.LastConnectedAt, c.UpdatedAt,
	}}
	return c, stmt
}

// UpsertImportedConnection updates imported aliases and deduplicates matching
// endpoints. A new endpoint never inherits this machine's saved credentials.
func (s *Store) UpsertImportedConnection(ctx context.Context, c core.Connection) (core.Connection, bool, error) {
	existing, err := s.ListConnections(ctx)
	if err != nil {
		return core.Connection{}, false, err
	}
	port := c.Port
	if port <= 0 {
		port = 22
	}
	var best core.Connection
	rank := 0
	for _, ex := range existing {
		sameAlias := strings.EqualFold(strings.TrimSpace(ex.Name), strings.TrimSpace(c.Name))
		sameHostUser := strings.EqualFold(ex.Host, c.Host) && ex.Username == c.Username
		sameTarget := sameHostUser && ex.Port == port
		switch {
		case sameTarget && sameAlias:
			best, rank = ex, 3
		case sameTarget && rank < 2:
			best, rank = ex, 2
		case sameAlias && rank < 1 && (sameHostUser || ex.GroupName == "SSH Config"):
			best, rank = ex, 1
		}
		if rank == 3 {
			break
		}
	}
	if rank != 0 {
		c.ID, c.FolderID, c.GroupName = best.ID, best.FolderID, best.GroupName
		c.Favorite, c.Tags, c.SortOrder = best.Favorite, best.Tags, best.SortOrder
		c.InitialDir, c.KeepAliveSec = best.InitialDir, best.KeepAliveSec
		c.MonitorEnabled, c.AllowMCP = best.MonitorEnabled, best.AllowMCP
		if c.ProxyID == "" {
			c.ProxyID = best.ProxyID
		}
		if rank >= 2 {
			c.LastConnectedAt, c.AllowLegacyCrypto = best.LastConnectedAt, best.AllowLegacyCrypto
			if c.CredentialSecretID == "" && c.KeyID == "" {
				c.AuthType, c.CredentialSecretID, c.KeyID = best.AuthType, best.CredentialSecretID, best.KeyID
			}
			if c.TOTPSecretID == "" {
				c.TOTPSecretID, c.TOTPPromptHint = best.TOTPSecretID, best.TOTPPromptHint
			}
		}
		saved, err := s.SaveConnection(ctx, c)
		return saved, false, err
	}
	saved, sErr := s.SaveConnection(ctx, c)
	return saved, true, sErr
}

func (s *Store) TouchConnectionConnected(ctx context.Context, id string) error {
	return s.TouchConnectionAt(ctx, id, time.Now().UnixMilli())
}

func (s *Store) TouchConnectionAt(ctx context.Context, id string, now int64) error {
	_, err := s.db.Execute(ctx, `UPDATE connections SET last_connected_at = ?, updated_at = MAX(updated_at, ?) WHERE id = ? AND last_connected_at <= ? AND deleted_at=0`, now, now, id, now)
	return err
}

func (s *Store) DeleteConnection(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Execute(ctx, `UPDATE connections SET deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	return err
}

// --- SSH Keys ---

func (s *Store) ListSSHKeys(ctx context.Context) ([]core.SSHKeyRecord, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, name, algorithm, bits, fingerprint_sha256, public_key, private_key_secret_id, passphrase_secret_id, created_at, updated_at, COALESCE(group_id, '')
		FROM ssh_keys WHERE deleted_at = 0 ORDER BY created_at DESC, id
	`)
	if err != nil {
		return nil, err
	}
	out := make([]core.SSHKeyRecord, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.SSHKeyRecord{
			ID:                 asString(r[0]),
			Name:               asString(r[1]),
			Algorithm:          asString(r[2]),
			Bits:               int(asInt64(r[3])),
			FingerprintSHA256:  asString(r[4]),
			PublicKey:          asString(r[5]),
			PrivateKeySecretID: asString(r[6]),
			PassphraseSecretID: asString(r[7]),
			CreatedAt:          asInt64(r[8]),
			UpdatedAt:          asInt64(r[9]),
			GroupID:            asString(r[10]),
		})
	}
	return out, nil
}

func (s *Store) SaveSSHKey(ctx context.Context, k core.SSHKeyRecord) (core.SSHKeyRecord, error) {
	k, stmt := sshKeyStatement(k, false)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return k, err
}

// CreateSSHKey saves metadata, private key and optional passphrase atomically.
func (s *Store) CreateSSHKey(ctx context.Context, v *vault.EnvelopeVault, k core.SSHKeyRecord, private, passphrase []byte) (core.SSHKeyRecord, error) {
	k.ID, k.PrivateKeySecretID, k.PassphraseSecretID = "", NewID("sec"), ""
	secret, err := encryptedSecretStatement(v, k.PrivateKeySecretID, core.SecretPrivateKey, private)
	if err != nil {
		return k, err
	}
	stmts := []sqlite.Statement{secret}
	if len(passphrase) > 0 {
		k.PassphraseSecretID = NewID("sec")
		pass, err := encryptedSecretStatement(v, k.PassphraseSecretID, core.SecretKeyPassphrase, passphrase)
		if err != nil {
			return k, err
		}
		stmts = append(stmts, pass)
	}
	k, stmt := sshKeyStatement(k, false)
	_, err = s.db.Transaction(ctx, append(stmts, stmt))
	return k, err
}

func sshKeyStatement(k core.SSHKeyRecord, legacyWithoutGroup bool) (core.SSHKeyRecord, sqlite.Statement) {
	now := time.Now().UnixMilli()
	if k.ID == "" {
		k.ID = NewID("key")
	}
	if k.CreatedAt == 0 {
		k.CreatedAt = now
	}
	k.UpdatedAt = now
	groupUpdate := "group_id=excluded.group_id, "
	if legacyWithoutGroup {
		k.GroupID, groupUpdate = "", ""
	}
	return k, sqlite.Statement{SQL: `
		INSERT INTO ssh_keys (id, name, algorithm, bits, fingerprint_sha256, public_key, private_key_secret_id, passphrase_secret_id, created_at, updated_at, group_id, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), 0)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, algorithm=excluded.algorithm, bits=excluded.bits, fingerprint_sha256=excluded.fingerprint_sha256,
			public_key=excluded.public_key, private_key_secret_id=excluded.private_key_secret_id,
			passphrase_secret_id=excluded.passphrase_secret_id, updated_at=excluded.updated_at, ` + groupUpdate + `deleted_at=0
	`, Args: []any{k.ID, k.Name, k.Algorithm, int64(k.Bits), k.FingerprintSHA256, k.PublicKey, k.PrivateKeySecretID, k.PassphraseSecretID, k.CreatedAt, k.UpdatedAt, k.GroupID}}
}

func (s *Store) DeleteSSHKey(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	res, err := s.db.Execute(ctx, `
		UPDATE ssh_keys SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at = 0
			AND NOT EXISTS (SELECT 1 FROM connections WHERE deleted_at = 0 AND key_id = ?)
	`, now, now, id, id)
	if err != nil || res.Changes > 0 {
		return err
	}
	refs, err := s.CountKeyReferences(ctx, id)
	if err == nil && len(refs) > 0 {
		return ErrKeyInUse
	}
	return err
}

func (s *Store) CountKeyReferences(ctx context.Context, keyID string) ([]string, error) {
	if keyID == "" {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT name FROM connections WHERE deleted_at = 0 AND key_id = ? ORDER BY name ASC`, keyID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, r := range rows.Values {
		names = append(names, asString(r[0]))
	}
	return names, nil
}

// --- Known Hosts ---

func (s *Store) GetKnownHost(ctx context.Context, hostPort string) (core.KnownHostRecord, bool, error) {
	rows, err := s.db.Query(ctx, `SELECT host_port, key_type, fingerprint_sha256, public_key_base64, first_seen_at, updated_at FROM known_hosts WHERE host_port = ?`, hostPort)
	if err != nil {
		return core.KnownHostRecord{}, false, err
	}
	if len(rows.Values) == 0 {
		return core.KnownHostRecord{}, false, nil
	}
	r := rows.Values[0]
	return core.KnownHostRecord{
		HostPort:          asString(r[0]),
		KeyType:           asString(r[1]),
		FingerprintSHA256: asString(r[2]),
		PublicKeyBase64:   asString(r[3]),
		FirstSeenAt:       asInt64(r[4]),
		UpdatedAt:         asInt64(r[5]),
	}, true, nil
}

func (s *Store) ListKnownHosts(ctx context.Context) ([]core.KnownHostRecord, error) {
	rows, err := s.db.Query(ctx, `SELECT host_port, key_type, fingerprint_sha256, public_key_base64, first_seen_at, updated_at FROM known_hosts ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]core.KnownHostRecord, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.KnownHostRecord{
			HostPort:          asString(r[0]),
			KeyType:           asString(r[1]),
			FingerprintSHA256: asString(r[2]),
			PublicKeyBase64:   asString(r[3]),
			FirstSeenAt:       asInt64(r[4]),
			UpdatedAt:         asInt64(r[5]),
		})
	}
	return out, nil
}

func (s *Store) UpsertKnownHost(ctx context.Context, kh core.KnownHostRecord) error {
	stmt := knownHostStatement(kh)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return err
}

func knownHostStatement(kh core.KnownHostRecord) sqlite.Statement {
	now := time.Now().UnixMilli()
	if kh.FirstSeenAt == 0 {
		kh.FirstSeenAt = now
	}
	kh.UpdatedAt = now
	return sqlite.Statement{SQL: `
		INSERT INTO known_hosts (host_port, key_type, fingerprint_sha256, public_key_base64, first_seen_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_port) DO UPDATE SET
			key_type=excluded.key_type,
			fingerprint_sha256=excluded.fingerprint_sha256,
			public_key_base64=excluded.public_key_base64,
			updated_at=excluded.updated_at
	`, Args: []any{kh.HostPort, kh.KeyType, kh.FingerprintSHA256, kh.PublicKeyBase64, kh.FirstSeenAt, kh.UpdatedAt}}
}

func (s *Store) DeleteKnownHost(ctx context.Context, hostPort string) error {
	_, err := s.db.Execute(ctx, `DELETE FROM known_hosts WHERE host_port = ?`, hostPort)
	return err
}

// --- Port Forwards, Proxies, Snippets & Preferences ---

func (s *Store) ListPortForwards(ctx context.Context) ([]core.PortForwardRule, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, connection_id, name, kind, bind_addr, bind_port, target_host, target_port, auto_start, standalone, updated_at
		FROM port_forwards WHERE deleted_at = 0 ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	out := make([]core.PortForwardRule, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.PortForwardRule{
			ID:           asString(r[0]),
			ConnectionID: asString(r[1]),
			Name:         asString(r[2]),
			Kind:         asString(r[3]),
			BindAddr:     asString(r[4]),
			BindPort:     int(asInt64(r[5])),
			TargetHost:   asString(r[6]),
			TargetPort:   int(asInt64(r[7])),
			AutoStart:    asInt64(r[8]) != 0,
			Standalone:   asInt64(r[9]) != 0,
			UpdatedAt:    asInt64(r[10]),
		})
	}
	return out, nil
}

func (s *Store) SavePortForward(ctx context.Context, pf core.PortForwardRule) (core.PortForwardRule, error) {
	pf, stmt := portForwardStatement(pf)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return pf, err
}

func portForwardStatement(pf core.PortForwardRule) (core.PortForwardRule, sqlite.Statement) {
	if pf.ID == "" {
		pf.ID = NewID("tun")
	}
	if pf.BindAddr == "" {
		pf.BindAddr = "127.0.0.1"
	}
	pf.UpdatedAt = time.Now().UnixMilli()
	return pf, sqlite.Statement{SQL: `
		INSERT INTO port_forwards (id, connection_id, name, kind, bind_addr, bind_port, target_host, target_port, auto_start, standalone, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET
			connection_id=excluded.connection_id, name=excluded.name, kind=excluded.kind,
			bind_addr=excluded.bind_addr, bind_port=excluded.bind_port,
			target_host=excluded.target_host, target_port=excluded.target_port,
			auto_start=excluded.auto_start, standalone=excluded.standalone, updated_at=excluded.updated_at, deleted_at=0
	`, Args: []any{pf.ID, pf.ConnectionID, pf.Name, pf.Kind, pf.BindAddr, int64(pf.BindPort), pf.TargetHost, int64(pf.TargetPort), boolToInt(pf.AutoStart), boolToInt(pf.Standalone), pf.UpdatedAt}}
}

func (s *Store) DeletePortForward(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Execute(ctx, `UPDATE port_forwards SET deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	return err
}

func (s *Store) ListProxies(ctx context.Context) ([]core.ProxyConfig, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, protocol, host, port, username, password_secret_id, updated_at FROM proxies WHERE deleted_at = 0 ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]core.ProxyConfig, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.ProxyConfig{
			ID:               asString(r[0]),
			Name:             asString(r[1]),
			Protocol:         asString(r[2]),
			Host:             asString(r[3]),
			Port:             int(asInt64(r[4])),
			Username:         asString(r[5]),
			PasswordSecretID: asString(r[6]),
			UpdatedAt:        asInt64(r[7]),
		})
	}
	return out, nil
}

func (s *Store) SaveProxy(ctx context.Context, p core.ProxyConfig) (core.ProxyConfig, error) {
	p, stmt := proxyStatement(p)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return p, err
}

func proxyStatement(p core.ProxyConfig) (core.ProxyConfig, sqlite.Statement) {
	if p.ID == "" {
		p.ID = NewID("prx")
	}
	p.UpdatedAt = time.Now().UnixMilli()
	stmt := sqlite.Statement{SQL: `
		INSERT INTO proxies (id, name, protocol, host, port, username, password_secret_id, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, protocol=excluded.protocol, host=excluded.host, port=excluded.port, username=excluded.username, password_secret_id=excluded.password_secret_id, updated_at=excluded.updated_at, deleted_at=0
	`, Args: []any{p.ID, p.Name, p.Protocol, p.Host, int64(p.Port), p.Username, p.PasswordSecretID, p.UpdatedAt}}
	return p, stmt
}

func (s *Store) DeleteProxy(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Execute(ctx, `UPDATE proxies SET deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	return err
}

func (s *Store) ListSnippets(ctx context.Context) ([]core.Snippet, error) {
	rows, err := s.db.Query(ctx, `SELECT id, category, title, template, require_confirm, auto_enter, sort_order, updated_at, favorite FROM snippets WHERE deleted_at = 0 ORDER BY favorite DESC, sort_order ASC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]core.Snippet, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, core.Snippet{
			ID:             asString(r[0]),
			Category:       asString(r[1]),
			Title:          asString(r[2]),
			Template:       asString(r[3]),
			RequireConfirm: asInt64(r[4]) != 0,
			AutoEnter:      asInt64(r[5]) != 0,
			SortOrder:      int(asInt64(r[6])),
			UpdatedAt:      asInt64(r[7]),
			Favorite:       asInt64(r[8]) != 0,
		})
	}
	return out, nil
}

func (s *Store) SaveSnippet(ctx context.Context, sn core.Snippet) (core.Snippet, error) {
	sn, stmt := snippetStatement(sn)
	_, err := s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return sn, err
}

func snippetStatement(sn core.Snippet) (core.Snippet, sqlite.Statement) {
	if sn.ID == "" {
		sn.ID = NewID("snip")
	}
	sn.UpdatedAt = time.Now().UnixMilli()
	return sn, sqlite.Statement{SQL: `
		INSERT INTO snippets (id, category, title, template, require_confirm, auto_enter, sort_order, updated_at, favorite, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET category=excluded.category, title=excluded.title, template=excluded.template, require_confirm=excluded.require_confirm, auto_enter=excluded.auto_enter, sort_order=excluded.sort_order, updated_at=excluded.updated_at, favorite=excluded.favorite, deleted_at=0
	`, Args: []any{sn.ID, sn.Category, sn.Title, sn.Template, boolToInt(sn.RequireConfirm), boolToInt(sn.AutoEnter), int64(sn.SortOrder), sn.UpdatedAt, boolToInt(sn.Favorite)}}
}

// SetSnippetFavorite updates only the favorite flag on a live snippet.
func (s *Store) SetSnippetFavorite(ctx context.Context, id string, fav bool) error {
	value := boolToInt(fav)
	res, err := s.db.Execute(ctx, `UPDATE snippets SET updated_at=CASE WHEN favorite != ? THEN ? ELSE updated_at END, favorite=? WHERE id=? AND deleted_at=0`,
		value, time.Now().UnixMilli(), value, id)
	if err == nil && res.Changes == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) DeleteSnippet(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.Execute(ctx, `UPDATE snippets SET deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	return err
}

func (s *Store) SaveWorkspaceSnapshot(ctx context.Context, snap core.WorkspaceSnapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	_, err = s.db.Execute(ctx, `
		INSERT INTO workspace_snapshots (id, payload_json, updated_at) VALUES ('last', ?, ?)
		ON CONFLICT(id) DO UPDATE SET payload_json=excluded.payload_json, updated_at=excluded.updated_at
	`, string(raw), now)
	return err
}

func (s *Store) LoadWorkspaceSnapshot(ctx context.Context) (core.WorkspaceSnapshot, bool, error) {
	rows, err := s.db.Query(ctx, `SELECT payload_json FROM workspace_snapshots WHERE id = 'last'`)
	if err != nil {
		return core.WorkspaceSnapshot{}, false, err
	}
	if len(rows.Values) == 0 {
		return core.WorkspaceSnapshot{}, false, nil
	}
	var snap core.WorkspaceSnapshot
	if err := json.Unmarshal([]byte(asString(rows.Values[0][0])), &snap); err != nil {
		return core.WorkspaceSnapshot{}, false, err
	}
	return snap, true, nil
}

func (s *Store) GetPreference(ctx context.Context, key string, dest any) (bool, error) {
	rows, err := s.db.Query(ctx, `SELECT value_json FROM preferences WHERE key = ?`, key)
	if err != nil {
		return false, err
	}
	if len(rows.Values) == 0 {
		return false, nil
	}
	return true, json.Unmarshal([]byte(asString(rows.Values[0][0])), dest)
}

func (s *Store) SetPreference(ctx context.Context, key string, val any) error {
	return s.SetPreferenceRemovingSecret(ctx, key, val, "", "")
}

// SetPreferenceRemovingSecret commits a new preference and drops its old
// credential in the same transaction, so a failed edit leaves the old usable.
func (s *Store) SetPreferenceRemovingSecret(ctx context.Context, key string, val any, oldSecretID string, kind core.SecretKind) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	stmt := sqlite.Statement{SQL: `
		INSERT INTO preferences (key, value_json, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at
	`, Args: []any{key, string(raw), time.Now().UnixMilli()}}
	if oldSecretID == "" {
		_, err = s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	} else {
		_, err = s.db.Transaction(ctx, []sqlite.Statement{stmt, deleteSecretStatement(oldSecretID, kind)})
	}
	return err
}
