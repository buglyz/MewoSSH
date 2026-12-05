package backup

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/vault"

	"golang.org/x/crypto/argon2"
)

var (
	mwbMagic   = []byte("MWB1")
	mwbAAD     = []byte("MWB1:v1")
	ErrBadFile = errors.New("backup: 不是有效的 MewoSSH .mwb 加密备份文件")
	ErrBadPass = errors.New("backup: 备份解锁口令错误或备份文件已被篡改")
)

const (
	mwbSaltLen  = 16
	mwbNonceLen = 12
	mwbHeader   = 4 + 1 + mwbSaltLen + mwbNonceLen
)

type BundlePayload struct {
	ExportedAt   int64                           `json:"exported_at"`
	AppVersion   string                          `json:"app_version"`
	Folders      []core.Folder                   `json:"folders"`
	Connections  []core.Connection               `json:"connections"`
	SSHKeyGroups []core.SSHKeyGroup              `json:"ssh_key_groups"`
	SSHKeys      []core.SSHKeyRecord             `json:"ssh_keys"`
	KnownHosts   []core.KnownHostRecord          `json:"known_hosts"`
	PortForwards []core.PortForwardRule          `json:"port_forwards"`
	Proxies      []core.ProxyConfig              `json:"proxies"`
	Snippets     []core.Snippet                  `json:"snippets"`
	Secrets      []storage.DecryptedSecretRecord `json:"secrets"`
}

type ImportStats struct {
	Connections  int
	Folders      int
	SSHKeyGroups int
	SSHKeys      int
	PortForwards int
	Proxies      int
	Snippets     int
}

// ExportBundle packs all assets and Vault secrets into an Argon2id + AES-256-GCM .mwb encrypted bundle.
func ExportBundle(ctx context.Context, st *storage.Store, v *vault.EnvelopeVault, passphrase string) ([]byte, error) {
	if len(passphrase) < 4 {
		return nil, errors.New("请设置至少 4 位备份加密口令")
	}
	if v.IsLocked() {
		return nil, vault.ErrVaultLocked
	}

	folders, err := st.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	conns, err := st.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	keyGroups, err := st.ListSSHKeyGroups(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := st.ListSSHKeys(ctx)
	if err != nil {
		return nil, err
	}
	khs, err := st.ListKnownHosts(ctx)
	if err != nil {
		return nil, err
	}
	fwds, err := st.ListPortForwards(ctx)
	if err != nil {
		return nil, err
	}
	prxs, err := st.ListProxies(ctx)
	if err != nil {
		return nil, err
	}
	snips, err := st.ListSnippets(ctx)
	if err != nil {
		return nil, err
	}
	secs, err := st.ListDecryptedSecrets(ctx, v)
	if err != nil {
		return nil, err
	}
	defer func() {
		for i := range secs {
			clear(secs[i].Plaintext)
		}
	}()

	payload := BundlePayload{
		ExportedAt:   time.Now().UnixMilli(),
		AppVersion:   "1.0.0",
		Folders:      folders,
		Connections:  conns,
		SSHKeyGroups: keyGroups,
		SSHKeys:      keys,
		KnownHosts:   khs,
		PortForwards: fwds,
		Proxies:      prxs,
		Snippets:     snips,
		Secrets:      secs,
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	defer clear(rawJSON)

	salt := make([]byte, mwbSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, mwbNonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	key := argon2.IDKey([]byte(passphrase), salt, 3, 64*1024, 4, 32)
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	ciphertext := gcm.Seal(nil, nonce, rawJSON, mwbAAD)
	var out bytes.Buffer
	out.Grow(mwbHeader + len(ciphertext))
	out.Write(mwbMagic)
	out.WriteByte(1)
	out.Write(salt)
	out.Write(nonce)
	out.Write(ciphertext)
	return out.Bytes(), nil
}

// ImportBundle authenticates, decrypts, and merges a .mwb encrypted backup into the local Store & Vault.
func ImportBundle(ctx context.Context, st *storage.Store, v *vault.EnvelopeVault, raw []byte, passphrase string) (ImportStats, error) {
	if v.IsLocked() {
		return ImportStats{}, vault.ErrVaultLocked
	}
	if len(raw) <= mwbHeader || !bytes.Equal(raw[:4], mwbMagic) || raw[4] != 1 {
		return ImportStats{}, ErrBadFile
	}

	salt := raw[5 : 5+mwbSaltLen]
	nonce := raw[5+mwbSaltLen : mwbHeader]
	ciphertext := raw[mwbHeader:]

	key := argon2.IDKey([]byte(passphrase), salt, 3, 64*1024, 4, 32)
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return ImportStats{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ImportStats{}, err
	}

	plainJSON, err := gcm.Open(nil, nonce, ciphertext, mwbAAD)
	if err != nil {
		return ImportStats{}, ErrBadPass
	}
	defer clear(plainJSON)

	var payload BundlePayload
	if err := json.Unmarshal(plainJSON, &payload); err != nil {
		return ImportStats{}, fmt.Errorf("backup json: %w", err)
	}
	defer func() {
		for i := range payload.Secrets {
			clear(payload.Secrets[i].Plaintext)
		}
	}()

	for _, sec := range payload.Secrets {
		if _, err := st.PutSecret(ctx, v, sec.ID, sec.Kind, sec.Plaintext); err != nil {
			return ImportStats{}, err
		}
	}

	var stats ImportStats
	for _, f := range payload.Folders {
		if _, err := st.SaveFolder(ctx, f); err == nil {
			stats.Folders++
		}
	}
	for _, g := range payload.SSHKeyGroups {
		if _, err := st.SaveSSHKeyGroup(ctx, g); err != nil {
			return stats, fmt.Errorf("恢复密钥分组: %w", err)
		}
		stats.SSHKeyGroups++
	}
	// Backups created before groups have no group field. Preserve the local
	// assignment when one of those backups refreshes an existing key.
	var priorKeyGroups map[string]string
	if payload.SSHKeyGroups == nil && len(payload.SSHKeys) > 0 {
		existingKeys, err := st.ListSSHKeys(ctx)
		if err != nil {
			return stats, err
		}
		priorKeyGroups = make(map[string]string, len(existingKeys))
		for _, key := range existingKeys {
			priorKeyGroups[key.ID] = key.GroupID
		}
	}
	for _, k := range payload.SSHKeys {
		if priorKeyGroups != nil {
			k.GroupID = priorKeyGroups[k.ID]
		}
		if _, err := st.SaveSSHKey(ctx, k); err == nil {
			stats.SSHKeys++
		}
	}
	for _, kh := range payload.KnownHosts {
		_ = st.UpsertKnownHost(ctx, kh)
	}
	for _, p := range payload.Proxies {
		if _, err := st.SaveProxy(ctx, p); err == nil {
			stats.Proxies++
		}
	}
	for _, c := range payload.Connections {
		if _, err := st.SaveConnection(ctx, c); err == nil {
			stats.Connections++
		}
	}
	for _, pf := range payload.PortForwards {
		if _, err := st.SavePortForward(ctx, pf); err == nil {
			stats.PortForwards++
		}
	}
	for _, sn := range payload.Snippets {
		if _, err := st.SaveSnippet(ctx, sn); err == nil {
			stats.Snippets++
		}
	}
	return stats, nil
}
