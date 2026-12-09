package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

const mergeSnapshotKind = core.SecretKind("sync_merge_snapshot")

type localMergeSnapshot struct {
	Snapshot   LocalSnapshotMeta `json:"snapshot"`
	Nonce      []byte            `json:"nonce"`
	Ciphertext []byte            `json:"ciphertext"`
}

type LocalSnapshotMeta struct {
	SnapshotMeta
	CloudMirrorID string `json:"cloud_mirror_id,omitempty"`
}

func IsLocalSnapshotID(id string) bool {
	return strings.HasPrefix(id, storage.LocalSyncSnapshotPrefix)
}

func (e *Engine) protectBeforeMerge(ctx context.Context, dek []byte, rev int64, view syncView, upload bool) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("sync: 保护快照创建失败，本地记录已保留：%w", err)
		}
	}()
	data, count, err := snapshotData(view)
	if err != nil {
		return err
	}
	defer clear(data)
	now := time.Now()
	label := "合并前保护快照 · " + now.Format("2006-01-02 15:04")
	var mirror SnapshotMeta
	if upload {
		mirror, err = e.uploadSnapshot(ctx, dek, rev, label, data, count, true)
		if err != nil && !errors.Is(err, ErrRemoteUnavailable) {
			return err
		}
	}
	// Keep an independent copy in the profile Vault even if the cloud has
	// accepted a mirror. Recovery then survives rotation and detachment.
	id := storage.NewID(strings.TrimSuffix(storage.LocalSyncSnapshotPrefix, "_"))
	nonce, ct, err := e.vault.Seal(id, mergeSnapshotKind, data)
	if err != nil {
		return err
	}
	meta := LocalSnapshotMeta{SnapshotMeta: SnapshotMeta{ID: id, Label: label, ServerRev: rev,
		EntityCount: count, SizeBytes: int64(len(ct)), CreatedAt: now.UTC()}, CloudMirrorID: mirror.ID}
	payload := localMergeSnapshot{Snapshot: meta, Nonce: nonce, Ciphertext: ct}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return e.store.SaveLocalSyncSnapshot(ctx, id, raw)
}

func (e *Engine) ListLocalSnapshots(ctx context.Context) ([]LocalSnapshotMeta, error) {
	rows, err := e.store.ListLocalSyncSnapshotMetadata(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]LocalSnapshotMeta, 0, len(rows))
	for _, raw := range rows {
		var meta LocalSnapshotMeta
		if json.Unmarshal(raw, &meta) != nil || !IsLocalSnapshotID(meta.ID) {
			return nil, ErrIntegrity
		}
		out = append(out, meta)
	}
	return out, nil
}

func (e *Engine) restoreLocalSnapshot(ctx context.Context, id string) error {
	if e.vault == nil || e.vault.IsLocked() {
		return vault.ErrVaultLocked
	}
	raw, err := e.store.ReadLocalSyncSnapshot(ctx, id)
	if err != nil {
		return err
	}
	var backup localMergeSnapshot
	if json.Unmarshal(raw, &backup) != nil || backup.Snapshot.ID != id {
		return ErrIntegrity
	}
	data, err := e.vault.Open(id, mergeSnapshotKind, backup.Nonce, backup.Ciphertext)
	if err != nil {
		return err
	}
	defer clear(data)
	key, err := e.readCache(ctx)
	if err != nil && !errors.Is(err, ErrSyncKeyLocked) {
		return err
	}
	defer clear(key.DEK)
	return e.applySnapshot(ctx, key.DEK, data, backup.Snapshot.EntityCount)
}
