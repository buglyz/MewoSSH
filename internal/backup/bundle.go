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
	"slices"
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
	ExportedAt int64  `json:"exported_at"`
	AppVersion string `json:"app_version"`
	storage.BackupAssets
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

// ExportBundle packs assets and portable Vault secrets into an Argon2id + AES-256-GCM .mwb encrypted bundle.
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
	secs = omitSyncCredentials(secs)
	defer func() {
		for i := range secs {
			clear(secs[i].Plaintext)
		}
	}()

	payload := BundlePayload{
		ExportedAt: time.Now().UnixMilli(),
		AppVersion: "2.0.1",
		BackupAssets: storage.BackupAssets{
			Folders: folders, Connections: conns, SSHKeyGroups: keyGroups, SSHKeys: keys,
			KnownHosts: khs, PortForwards: fwds, Proxies: prxs, Snippets: snips, Secrets: secs,
		},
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
	payload.Secrets = omitSyncCredentials(payload.Secrets)
	defer func() {
		for i := range payload.Secrets {
			clear(payload.Secrets[i].Plaintext)
		}
	}()

	if err := st.RestoreBackup(ctx, v, payload.BackupAssets); err != nil {
		return ImportStats{}, err
	}
	return ImportStats{
		Folders: len(payload.Folders), SSHKeyGroups: len(payload.SSHKeyGroups), SSHKeys: len(payload.SSHKeys),
		Proxies: len(payload.Proxies), Connections: len(payload.Connections),
		PortForwards: len(payload.PortForwards), Snippets: len(payload.Snippets),
	}, nil
}

// A restored profile gets its own authorization and sync-key cache. The
// portable bundle still carries SSH, proxy and other asset credentials.
func omitSyncCredentials(secrets []storage.DecryptedSecretRecord) []storage.DecryptedSecretRecord {
	return slices.DeleteFunc(secrets, func(secret storage.DecryptedSecretRecord) bool {
		switch secret.Kind {
		case core.SecretSyncAccessToken, core.SecretSyncRefreshToken, core.SecretSyncKeyMaterial,
			core.SecretSyncS3Secret, core.SecretSyncWebDAVPass:
			clear(secret.Plaintext)
			return true
		}
		return false
	})
}
