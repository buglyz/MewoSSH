package sync

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

var (
	ErrSyncDisabled          = errors.New("sync: 同步尚未启用")
	ErrSyncKeyLocked         = errors.New("sync: 请用同步口令或恢复密钥解锁")
	ErrDestinationChanged    = errors.New("sync: 同步目标已变更，请先解除原同步关联")
	ErrPendingConflicts      = errors.New("sync: 请先处理待解决的同步冲突")
	ErrConflictReviewChanged = errors.New("sync: 本地版本已更新，请核对后重新选择")
	ErrKeepBothKnownHost     = errors.New("sync: 主机指纹按地址唯一，请选择本地或远端指纹")
	ErrKeepBothPreference    = errors.New("sync: 偏好设置只能使用一份，请选择本地或云端")
	ErrSyncKeyGroupMissing   = errors.New("sync: 请先处理此密钥所属分组的同步冲突")
)

const (
	keyCacheID         = "mewossh.sync.dek"
	conflictKey        = core.SecretKind("sync_conflict")
	noSnapshotChanges  = "本地无新内容，未创建新快照"
	snapshotNeedsMerge = "发现本地与云端数据差异，完成合并后将自动创建快照"
	// Keep one push beneath the protocol's bounded HTTP request body and
	// batch-count limits even when syncing unusually large records.
	pushBatchBytes          = 8 << 20
	maxMewoCloudRecordBytes = 256 << 10
	maxSnapshotLabelBytes   = 350 // leaves room for the nonce, tag and encoding within 512 wire bytes
)

// Engine owns a single store and configured remote. The vault must be unlocked
// during a sync; the DEK is opened from it for each operation, not kept alive
// independently of the local vault across operations.
type Engine struct {
	mu       sync.Mutex
	store    *storage.Store
	vault    *vault.EnvelopeVault
	backend  BackendMode
	deviceID string
	remote   RemoteProvider
}

func NewEngine(store *storage.Store, v *vault.EnvelopeVault, cfg SyncConfig, remote RemoteProvider) *Engine {
	return &Engine{store: store, vault: v, backend: cfg.Backend, deviceID: cfg.DeviceID, remote: remote}
}

func (e *Engine) activeState(ctx context.Context) (storage.SyncState, error) {
	switch e.backend {
	case BackendMewoCloud, BackendS3, BackendWebDAV:
		if e.remote == nil {
			return storage.SyncState{}, ErrSyncDisabled
		}
	default:
		return storage.SyncState{}, ErrSyncDisabled
	}
	if e.vault == nil || e.vault.IsLocked() {
		return storage.SyncState{}, vault.ErrVaultLocked
	}
	state, err := e.store.LoadSyncState(ctx)
	if err != nil {
		return state, err
	}
	if state.Backend != string(BackendOff) && state.Backend != string(e.backend) {
		return state, ErrDestinationChanged
	}
	state.Backend = string(e.backend)
	if e.deviceID != "" {
		state.DeviceID = e.deviceID
	}
	if cloud, ok := e.remote.(*MewoCloudProvider); ok && cloud.Session().DeviceID != "" {
		state.DeviceID = cloud.Session().DeviceID
	}
	if state.DeviceID == "" {
		state.DeviceID = storage.NewID("dev")
	}
	return state, nil
}

type cachedKey struct {
	Envelope KeyEnvelope `json:"envelope"`
	DEK      []byte      `json:"dek"`
}

func comparableEnvelope(env KeyEnvelope) KeyEnvelope {
	env.UpdatedAt = time.Time{} // server determines this timestamp
	return env
}

func (e *Engine) readCache(ctx context.Context) (cachedKey, error) {
	b, err := e.store.GetSecret(ctx, e.vault, keyCacheID, core.SecretSyncKeyMaterial)
	if errors.Is(err, storage.ErrNotFound) {
		return cachedKey{}, ErrSyncKeyLocked
	}
	if err != nil {
		return cachedKey{}, err
	}
	defer clear(b)
	var entry cachedKey
	if json.Unmarshal(b, &entry) != nil || len(entry.DEK) != keySize {
		clear(entry.DEK)
		return cachedKey{}, ErrSyncKeyLocked
	}
	return entry, nil
}

func (e *Engine) cacheKey(ctx context.Context, env KeyEnvelope, dek []byte) error {
	old, err := e.readCache(ctx)
	if err == nil {
		same := hmac.Equal(old.DEK, dek)
		clear(old.DEK)
		if !same {
			return ErrDestinationChanged
		}
	} else if !errors.Is(err, ErrSyncKeyLocked) {
		return err
	}
	b, err := json.Marshal(cachedKey{comparableEnvelope(env), dek})
	if err != nil {
		return err
	}
	defer clear(b)
	_, err = e.store.PutSecret(ctx, e.vault, keyCacheID, core.SecretSyncKeyMaterial, b)
	return err
}

func (e *Engine) unlockedKey(ctx context.Context) ([]byte, error) {
	env, err := e.remote.GetKeyEnvelope(ctx)
	if err != nil {
		return nil, err
	}
	return e.cachedKeyForEnvelope(ctx, env)
}

func (e *Engine) cachedKeyForEnvelope(ctx context.Context, env KeyEnvelope) ([]byte, error) {
	entry, err := e.readCache(ctx)
	if err != nil {
		return nil, err
	}
	if entry.Envelope != comparableEnvelope(env) {
		clear(entry.DEK)
		return nil, ErrSyncKeyLocked
	}
	return entry.DEK, nil
}

// HasCachedKey checks the local Vault without contacting the sync destination.
// The cache is checked against the remote envelope before any sync writes.
func (e *Engine) HasCachedKey(ctx context.Context) (bool, error) {
	entry, err := e.readCache(ctx)
	clear(entry.DEK)
	if errors.Is(err, ErrSyncKeyLocked) {
		return false, nil
	}
	return err == nil, err
}

func (e *Engine) KeyStatus(ctx context.Context) (initialized, unlocked bool, err error) {
	if e.remote == nil {
		return false, false, ErrSyncDisabled
	}
	env, err := e.remote.GetKeyEnvelope(ctx)
	if errors.Is(err, ErrRemoteNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	dek, err := e.cachedKeyForEnvelope(ctx, env)
	clear(dek)
	if errors.Is(err, ErrSyncKeyLocked) {
		return true, false, nil
	}
	return true, err == nil, err
}

// Initialize creates the first remote envelope (expected version zero) and
// caches the DEK. Once the envelope is committed, return the recovery key even
// if saving the local cache fails.
func (e *Engine) Initialize(ctx context.Context, passphrase string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.activeState(ctx)
	if err != nil {
		return "", err
	}
	if old, err := e.readCache(ctx); err == nil {
		clear(old.DEK)
		return "", ErrDestinationChanged
	} else if !errors.Is(err, ErrSyncKeyLocked) {
		return "", err
	}
	env, dek, recovery, err := CreateKeyEnvelope(passphrase)
	if err != nil {
		return "", err
	}
	defer clear(dek)
	saved, err := e.remote.PutKeyEnvelope(ctx, env, 0)
	if err != nil {
		return "", err
	}
	if comparableEnvelope(saved) != comparableEnvelope(env) {
		return recovery, ErrInvalidRemote
	}
	if err := e.cacheKey(ctx, saved, dek); err != nil {
		return recovery, err
	}
	return recovery, e.store.SaveSyncState(ctx, state)
}

// UnlockWithPassphrase opens an existing installation's envelope and saves the
// unwrapped DEK only inside the local Vault.
func (e *Engine) UnlockWithPassphrase(ctx context.Context, passphrase string) error {
	return e.unlock(ctx, func(env KeyEnvelope) ([]byte, error) { return UnlockWithPassphrase(env, passphrase) })
}

func (e *Engine) UnlockWithRecoveryKey(ctx context.Context, recoveryKey string) error {
	return e.unlock(ctx, func(env KeyEnvelope) ([]byte, error) { return UnlockWithRecoveryKey(env, recoveryKey) })
}

func (e *Engine) unlock(ctx context.Context, open func(KeyEnvelope) ([]byte, error)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.activeState(ctx)
	if err != nil {
		return err
	}
	env, err := e.remote.GetKeyEnvelope(ctx)
	if err != nil {
		return err
	}
	dek, err := open(env)
	if err != nil {
		return err
	}
	defer clear(dek)
	if err := e.cacheKey(ctx, env, dek); err != nil {
		return err
	}
	return e.store.SaveSyncState(ctx, state)
}

// Detach clears the local sync cursor, baselines and cached key so an explicitly
// chosen new destination starts with a fresh reconciliation. Business records
// and the remote contents are left in place.
func (e *Engine) Detach(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.store.ResetSyncTracking(ctx); errors.Is(err, storage.ErrSyncConflictsPending) {
		return ErrPendingConflicts
	} else {
		return err
	}
}

type entityBody struct {
	ID      string          `json:"id"`
	Deleted bool            `json:"deleted"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func wireID(dek []byte, k entityKey) string {
	return hex.EncodeToString(keyedHash(dek, syncDomain+"entity-id:"+k.kind, []byte(k.id)))
}

func entityPlaintext(e storage.SyncEntity) ([]byte, error) {
	body := entityBody{ID: e.EntityID, Deleted: e.Deleted}
	if !e.Deleted {
		var fields map[string]json.RawMessage
		if json.Unmarshal(e.Payload, &fields) != nil || fields == nil {
			return nil, ErrIntegrity
		}
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, ErrIntegrity
		}
		body.Payload = b
	}
	return json.Marshal(body)
}

func fingerprint(dek []byte, e storage.SyncEntity) (string, error) {
	b, err := entityPlaintext(e)
	if err != nil {
		return "", err
	}
	defer clear(b)
	return contentHash(dek, e.EntityType, wireID(dek, keyOf(e)), b), nil
}

func keyOf(e storage.SyncEntity) entityKey { return entityKey{e.EntityType, e.EntityID} }

func decodeRecord(dek []byte, r SyncRecord) (storage.SyncEntity, string, error) {
	pt, err := DecryptEntity(dek, r.EntityType, r.EntityID, r.NonceB64, r.CiphertextB64)
	if err != nil {
		return storage.SyncEntity{}, "", err
	}
	defer clear(pt)
	var body entityBody
	if json.Unmarshal(pt, &body) != nil || body.ID == "" || body.Deleted != r.Deleted ||
		body.Deleted && len(body.Payload) != 0 ||
		!hmac.Equal([]byte(r.ContentHash), []byte(contentHash(dek, r.EntityType, r.EntityID, pt))) {
		return storage.SyncEntity{}, "", ErrIntegrity
	}
	entity := storage.SyncEntity{EntityType: r.EntityType, EntityID: body.ID, Deleted: body.Deleted, Payload: body.Payload, UpdatedAt: r.UpdatedAtMS}
	if wireID(dek, keyOf(entity)) != r.EntityID {
		return storage.SyncEntity{}, "", ErrIntegrity
	}
	hash, err := fingerprint(dek, entity)
	return entity, hash, err
}

type syncView struct {
	local     map[entityKey]storage.SyncEntity
	meta      map[entityKey]storage.SyncEntityMeta
	conflicts map[entityKey]storage.SyncConflict
}

func (e *Engine) view(ctx context.Context) (syncView, error) {
	var view syncView
	entities, err := e.store.CollectSyncableEntities(ctx, e.vault)
	if err != nil {
		return view, err
	}
	meta, err := e.store.ListSyncEntityMeta(ctx)
	if err != nil {
		return view, err
	}
	conflicts, err := e.store.ListSyncConflicts(ctx)
	if err != nil {
		return view, err
	}
	view.local = make(map[entityKey]storage.SyncEntity, len(entities))
	view.meta = make(map[entityKey]storage.SyncEntityMeta, len(meta))
	view.conflicts = make(map[entityKey]storage.SyncConflict, len(conflicts))
	for _, ent := range entities {
		view.local[keyOf(ent)] = ent
	}
	for _, m := range meta {
		view.meta[entityKey{m.EntityType, m.EntityID}] = m
	}
	for _, c := range conflicts {
		view.conflicts[entityKey{c.EntityType, c.EntityID}] = c
	}
	return view, nil
}

func (v syncView) current(k entityKey) storage.SyncEntity {
	if ent, ok := v.local[k]; ok {
		return ent
	}
	// For hard-deleted legacy rows, the tracked identity supplies a tombstone.
	// Its zero-value row token also asserts that the local row is absent.
	return storage.SyncEntity{EntityType: k.kind, EntityID: k.id, Deleted: true}
}

func (v syncView) keys() map[entityKey]struct{} {
	keys := make(map[entityKey]struct{}, len(v.local)+len(v.meta))
	for k := range v.local {
		keys[k] = struct{}{}
	}
	for k := range v.meta {
		if storage.IsSyncableEntityType(k.kind) {
			keys[k] = struct{}{}
		}
	}
	return keys
}

func (v syncView) pendingChanges(dek []byte) (int, error) {
	count := 0
	for k := range v.keys() {
		m := v.meta[k]
		hash, err := fingerprint(dek, v.current(k))
		if err != nil {
			return 0, err
		}
		if hash != m.ContentHash || m.Dirty {
			count++
		}
	}
	return count, nil
}

func entityMeta(k entityKey, rev int64, hash string, dirty bool, at int64) *storage.SyncEntityMeta {
	return &storage.SyncEntityMeta{EntityType: k.kind, EntityID: k.id, BaseRev: rev, ContentHash: hash, Dirty: dirty, UpdatedAt: at}
}

type conflictEnvelope struct {
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

func (e *Engine) sealConflict(id string, ent storage.SyncEntity) (string, error) {
	b, err := json.Marshal(ent)
	if err != nil {
		return "", err
	}
	defer clear(b)
	n, ct, err := e.vault.Seal(id, conflictKey, b)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(conflictEnvelope{Nonce: n, Ciphertext: ct})
	return string(raw), err
}

func (e *Engine) openConflict(id, raw string) (storage.SyncEntity, error) {
	var enc conflictEnvelope
	if json.Unmarshal([]byte(raw), &enc) != nil {
		return storage.SyncEntity{}, ErrIntegrity
	}
	b, err := e.vault.Open(id, conflictKey, enc.Nonce, enc.Ciphertext)
	if err != nil {
		return storage.SyncEntity{}, err
	}
	defer clear(b)
	var out storage.SyncEntity
	if json.Unmarshal(b, &out) != nil {
		return storage.SyncEntity{}, ErrIntegrity
	}
	return out, nil
}

func referencedGroup(ent storage.SyncEntity) (entityKey, error) {
	if ent.EntityType != "ssh_key" || ent.Deleted {
		return entityKey{}, nil
	}
	var key struct {
		GroupID string `json:"group_id"`
	}
	if json.Unmarshal(ent.Payload, &key) != nil {
		return entityKey{}, ErrIntegrity
	}
	return entityKey{"ssh_key_group", key.GroupID}, nil
}

func (e *Engine) stageIncoming(dek []byte, view syncView, remote storage.SyncEntity, rev int64, remoteHash string) (storage.SyncChange, error) {
	k := keyOf(remote)
	local := view.current(k)
	m, tracked := view.meta[k]
	old := view.conflicts[k]
	localHash, err := fingerprint(dek, local)
	if err != nil {
		return storage.SyncChange{}, err
	}

	ack := entityMeta(k, rev, remoteHash, false, remote.UpdatedAt)
	change := storage.SyncChange{Before: &local}
	_, localRow := view.local[k]
	dirty := m.Dirty || (tracked && m.ContentHash != localHash) || (!tracked && localRow)
	group, err := referencedGroup(remote)
	if err != nil {
		return storage.SyncChange{}, err
	}
	groupMissing := group.id != "" && view.current(group).Deleted
	switch {
	case localHash == remoteHash:
		change.Meta, change.DeleteConflictID = ack, old.ID
	case tracked && m.ContentHash == remoteHash:
		// The remote re-published our common content at a later revision.
		ack.Dirty = dirty
		change.Meta, change.DeleteConflictID = ack, old.ID
	case !dirty && old.ID == "" && !groupMissing:
		change.Entity, change.Meta = &remote, ack
	default:
		c := old
		if c.ID == "" {
			c = storage.SyncConflict{ID: "conf_" + wireID(dek, k), EntityType: k.kind, EntityID: k.id, CreatedAt: time.Now().UnixMilli()}
		}
		c.RemoteRev = rev
		c.LocalJSON, err = e.sealConflict(c.ID+":local", local)
		if err == nil {
			c.RemoteJSON, err = e.sealConflict(c.ID+":remote", remote)
		}
		if err != nil {
			return storage.SyncChange{}, err
		}
		change.Conflict = &c
	}
	return change, nil
}

// PendingLocalChanges compares local records (including tombstones) with their
// last acknowledged contents. It uses the cached sync DEK and needs no network.
func (e *Engine) PendingLocalChanges(ctx context.Context) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vault == nil || e.vault.IsLocked() {
		return 0, vault.ErrVaultLocked
	}
	key, err := e.readCache(ctx)
	if err != nil {
		return 0, err
	}
	defer clear(key.DEK)
	view, err := e.view(ctx)
	if err != nil {
		return 0, err
	}
	return view.pendingChanges(key.DEK)
}

// SyncOnce retains the delta-only entry point for existing callers.
func (e *Engine) SyncOnce(ctx context.Context) error {
	if e.backend == BackendOff || e.backend == "" {
		return nil
	}
	_, err := e.sync(ctx, false, "")
	return err
}

func (e *Engine) SyncWithSnapshot(ctx context.Context, label string) (SyncResult, error) {
	return e.sync(ctx, true, label)
}

func (e *Engine) sync(ctx context.Context, withSnapshot bool, label string) (res SyncResult, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.activeState(ctx)
	if err != nil {
		return res, err
	}
	res.ServerRevBefore = state.ServerRev
	defer func() {
		res.ServerRevAfter = state.ServerRev
		res.HasNewVersion = res.ServerRevAfter > res.ServerRevBefore
		if err != nil && ctx.Err() == nil {
			state.LastError = vault.SanitizeLogText(err.Error())
			_ = e.store.SaveSyncState(ctx, state)
		}
	}()
	dek, err := e.unlockedKey(ctx)
	if err != nil {
		return res, err
	}
	defer clear(dek)
	if res.PulledCount, err = e.pull(ctx, dek, &state); err != nil {
		return res, err
	}
	if withSnapshot {
		view, err := e.view(ctx)
		if err != nil {
			return res, err
		}
		if res.LocalChanges, err = view.pendingChanges(dek); err != nil {
			return res, err
		}
	}
	var pushHead int64
	if res.PushedCount, pushHead, err = e.push(ctx, dek, &state); err != nil {
		return res, err
	}
	// A concurrent writer can leave a hole between the cursor and our accepted
	// records. Pull that gap before naming a snapshot; never jump the cursor.
	if withSnapshot && pushHead > state.ServerRev {
		n, err := e.pull(ctx, dek, &state)
		if err != nil {
			return res, err
		}
		res.PulledCount += n
	}
	if withSnapshot {
		conflicts, err := e.store.ListSyncConflicts(ctx)
		if err != nil {
			return res, err
		}
		res.ConflictCount = len(conflicts)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	state.LastSyncAt, state.LastError = now.UnixMilli(), ""
	if err = e.store.SaveSyncState(ctx, state); err != nil {
		return res, err
	}
	res.UpdatedAt = now
	if !withSnapshot {
		return res, nil
	}
	switch {
	case res.ConflictCount > 0:
		res.SnapshotSkippedReason = snapshotNeedsMerge
	case res.LocalChanges == 0 && res.PushedCount == 0:
		res.SnapshotSkippedReason = noSnapshotChanges
	default:
		if label == "" {
			label = "自动同步 · " + now.Local().Format("2006-01-02 15:04")
		}
		view, err := e.view(ctx)
		if err != nil {
			return res, err
		}
		meta, err := e.createSnapshot(ctx, dek, state.ServerRev, label, view, true)
		if err != nil {
			return res, fmt.Errorf("sync: 数据已同步，快照创建失败：%w", err)
		}
		res.SnapshotCreated, res.Snapshot = true, &meta
	}
	return res, nil
}

func (e *Engine) pull(ctx context.Context, dek []byte, state *storage.SyncState) (int, error) {
	var incoming []SyncRecord
	cursor, highest := state.ServerRev, state.ServerRev
	for {
		page, err := e.remote.Pull(ctx, cursor, pageLimit)
		if err != nil {
			return 0, err
		}
		if page.ServerRev < highest {
			return 0, ErrDestinationChanged // prevents treating a reset remote as an empty delta
		}
		highest = page.ServerRev
		for _, r := range page.Records {
			if r.Rev <= cursor || r.Rev > page.ServerRev {
				return 0, ErrInvalidRemote
			}
			cursor = r.Rev
			if storage.IsSyncableEntityType(r.EntityType) {
				incoming = append(incoming, r)
			}
		}
		if !page.HasMore {
			break
		}
		if len(page.Records) == 0 || cursor >= highest {
			return 0, ErrInvalidRemote
		}
	}

	if highest == state.ServerRev {
		return 0, nil
	}
	// A later page may supersede an earlier version of the same entity.
	// Stage only its latest head, then commit parents before dependent keys.
	latest := make(map[entityKey]int64, len(incoming))
	for _, r := range incoming {
		latest[entityKey{r.EntityType, r.EntityID}] = r.Rev
	}
	view, err := e.view(ctx)
	if err != nil {
		return 0, err
	}
	// A pulled key can depend on a group updated on a later page. If that group
	// needs a decision, preserve the dependent key as a conflict instead of
	// failing the entire transaction with a missing foreign key.
	slices.SortStableFunc(incoming, func(a, b SyncRecord) int {
		if (a.EntityType == "ssh_key_group") == (b.EntityType == "ssh_key_group") {
			return 0
		}
		if a.EntityType == "ssh_key_group" {
			return -1
		}
		return 1
	})
	changes := make([]storage.SyncChange, 0, len(latest))
	for _, r := range incoming {
		if latest[entityKey{r.EntityType, r.EntityID}] != r.Rev {
			continue
		}
		remote, remoteHash, err := decodeRecord(dek, r)
		if err != nil {
			return 0, err
		}
		k := keyOf(remote)
		if r.Rev <= view.meta[k].BaseRev || r.Rev <= view.conflicts[k].RemoteRev {
			continue
		}
		change, err := e.stageIncoming(dek, view, remote, r.Rev, remoteHash)
		if err != nil {
			return 0, err
		}
		changes = append(changes, change)
		if k.kind == "ssh_key_group" && change.Entity != nil {
			view.local[k] = remote
		}
	}
	next := *state
	next.ServerRev = highest
	if err := e.store.CommitSyncChanges(ctx, e.vault, &next, changes); err != nil {
		return 0, err
	}
	*state = next
	return len(changes), nil
}

func sortedKeys(keys map[entityKey]struct{}) []entityKey {
	out := make([]entityKey, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b entityKey) int {
		if c := strings.Compare(a.kind, b.kind); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

type queuedRecord struct {
	key          entityKey
	wire         PushRecord
	baselineHash string
}

func (e *Engine) push(ctx context.Context, dek []byte, state *storage.SyncState) (count int, head int64, err error) {
	view, err := e.view(ctx)
	if err != nil {
		return 0, 0, err
	}
	var batch []queuedRecord
	size := 0
	flush := func() error {
		n, rev, err := e.pushBatch(ctx, dek, state, batch)
		count += n
		head = max(head, rev)
		batch, size = nil, 0
		return err
	}
	for _, k := range sortedKeys(view.keys()) {
		if view.conflicts[k].ID != "" {
			continue
		}
		ent := view.current(k)
		m := view.meta[k]
		pt, err := entityPlaintext(ent)
		if err != nil {
			return count, head, err
		}
		id := wireID(dek, k)
		hash := contentHash(dek, k.kind, id, pt)
		if hash == m.ContentHash && !m.Dirty {
			clear(pt)
			continue
		}
		if e.backend == BackendMewoCloud && len(pt)+16 > maxMewoCloudRecordBytes {
			clear(pt)
			return count, head, errors.New("sync: 单条记录超过 MewoCloud 推送大小限制")
		}
		nonce, ct, err := seal(dek, entityAAD(k.kind, id), pt)
		clear(pt)
		if err != nil {
			return count, head, err
		}
		at := ent.UpdatedAt
		if at <= 0 {
			at = time.Now().UnixMilli()
		}
		r := PushRecord{EntityType: k.kind, EntityID: id, BaseRev: m.BaseRev, Deleted: ent.Deleted,
			UpdatedAtMS: at, NonceB64: nonce, CiphertextB64: ct, ContentHash: hash}
		rsize := len(ct) + len(nonce) + len(id) + len(k.kind) + 256
		if rsize > pushBatchBytes {
			return count, head, errors.New("sync: 单条记录超过推送大小限制")
		}
		if len(batch) >= pageLimit || size+rsize > pushBatchBytes {
			if err := flush(); err != nil {
				return count, head, err
			}
		}
		batch = append(batch, queuedRecord{key: k, wire: r, baselineHash: m.ContentHash})
		size += rsize
	}
	if len(batch) > 0 {
		err = flush()
	}
	return count, head, err
}

func (e *Engine) pushBatch(ctx context.Context, dek []byte, state *storage.SyncState, batch []queuedRecord) (int, int64, error) {
	records := make([]PushRecord, 0, len(batch))
	pending := make(map[entityKey]queuedRecord, len(batch))
	dirty := make([]storage.SyncChange, 0, len(batch))
	for _, q := range batch {
		records = append(records, q.wire)
		pending[entityKey{q.wire.EntityType, q.wire.EntityID}] = q
		dirty = append(dirty, storage.SyncChange{Meta: entityMeta(q.key, q.wire.BaseRev, q.baselineHash, true, q.wire.UpdatedAtMS)})
	}
	// Persist the identity before the request: a timeout can hide a committed
	// push. If that locally new row is then hard-deleted, the next pull must
	// see a local deletion intent instead of quietly resurrecting the row.
	if err := e.store.CommitSyncChanges(ctx, e.vault, nil, dirty); err != nil {
		return 0, 0, err
	}
	out, err := e.remote.Push(ctx, records)
	if err != nil {
		return 0, 0, err
	}
	if out.ServerRev < state.ServerRev {
		return 0, 0, ErrDestinationChanged
	}
	changes := make([]storage.SyncChange, 0, len(batch))
	acceptedRevs := make([]int64, 0, len(out.Accepted))
	for _, a := range out.Accepted {
		wk := entityKey{a.EntityType, a.EntityID}
		q, ok := pending[wk]
		if !ok || a.NewRev <= max(q.wire.BaseRev, state.ServerRev) || a.NewRev > out.ServerRev {
			return 0, 0, ErrInvalidRemote
		}
		delete(pending, wk)
		changes = append(changes, storage.SyncChange{Meta: entityMeta(q.key, a.NewRev, q.wire.ContentHash, false, q.wire.UpdatedAtMS)})
		acceptedRevs = append(acceptedRevs, a.NewRev)
	}
	if len(out.Conflicts) > 0 {
		view, err := e.view(ctx)
		if err != nil {
			return 0, 0, err
		}
		for _, c := range out.Conflicts {
			wk := entityKey{c.EntityType, c.EntityID}
			q, ok := pending[wk]
			if !ok || q.wire.BaseRev != c.ClientBaseRev {
				return 0, 0, ErrInvalidRemote
			}
			delete(pending, wk)
			var remote storage.SyncEntity
			var hash string
			var rev int64
			if r := c.ServerRecord; r != nil {
				if r.EntityType != wk.kind || r.EntityID != wk.id || r.Rev <= 0 || r.Rev == c.ClientBaseRev || r.Rev > out.ServerRev {
					return 0, 0, ErrInvalidRemote
				}
				remote, hash, err = decodeRecord(dek, *r)
				rev = r.Rev
			} else {
				if c.ClientBaseRev == 0 {
					return 0, 0, ErrInvalidRemote
				}
				remote = storage.SyncEntity{EntityType: q.key.kind, EntityID: q.key.id, Deleted: true}
				hash, err = fingerprint(dek, remote)
			}
			if err != nil || keyOf(remote) != q.key {
				return 0, 0, ErrIntegrity
			}
			change, err := e.stageIncoming(dek, view, remote, rev, hash)
			if err != nil {
				return 0, 0, err
			}
			changes = append(changes, change)
		}
	}
	if len(pending) != 0 {
		return 0, 0, ErrInvalidRemote
	}
	slices.Sort(acceptedRevs)
	next := *state
	for i, rev := range acceptedRevs {
		if i > 0 && rev == acceptedRevs[i-1] {
			return 0, 0, ErrInvalidRemote
		}
		if rev == next.ServerRev+1 {
			next.ServerRev = rev
		}
	}
	if err := e.store.CommitSyncChanges(ctx, e.vault, &next, changes); err != nil {
		return 0, 0, err
	}
	*state = next
	return len(out.Accepted), out.ServerRev, nil
}

// ListConflicts opens the conflict rows for display. Secret previews show the
// credential kind and deletion state; decrypted credential values stay private.
func (e *Engine) ListConflicts(ctx context.Context) ([]storage.SyncConflict, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	conflicts, err := e.store.ListSyncConflicts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range conflicts {
		c := &conflicts[i]
		c.LocalJSON, err = e.conflictPreview(c.ID+":local", c.LocalJSON)
		if err == nil {
			c.RemoteJSON, err = e.conflictPreview(c.ID+":remote", c.RemoteJSON)
		}
		if err != nil {
			return nil, err
		}
	}
	return conflicts, nil
}

func (e *Engine) conflictPreview(id, raw string) (string, error) {
	ent, err := e.openConflict(id, raw)
	if err != nil {
		return "", err
	}
	if ent.EntityType == "secret" && !ent.Deleted {
		var preview struct {
			Kind core.SecretKind `json:"kind"`
		}
		if json.Unmarshal(ent.Payload, &preview) != nil {
			return "", ErrIntegrity
		}
		clear(ent.Payload)
		ent.Payload, _ = json.Marshal(preview)
	}
	b, err := json.Marshal(ent)
	return string(b), err
}

func cloneEntity(ent storage.SyncEntity) (storage.SyncEntity, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(ent.Payload, &fields) != nil || fields == nil {
		return storage.SyncEntity{}, ErrIntegrity
	}
	id := storage.NewID("copy")
	fields["id"], _ = json.Marshal(id)
	b, err := json.Marshal(fields)
	return storage.SyncEntity{EntityType: ent.EntityType, EntityID: id, Payload: b, UpdatedAt: time.Now().UnixMilli()}, err
}

func (e *Engine) ResolveConflict(ctx context.Context, id string, choice ConflictResolution) error {
	if id == "" {
		return storage.ErrNotFound
	}
	_, err := e.resolveConflicts(ctx, id, choice)
	return err
}

// ResolveAllConflicts applies one decision to the whole reviewed set. A stale
// preview or a failed safety snapshot leaves all business records unchanged.
func (e *Engine) ResolveAllConflicts(ctx context.Context, choice ConflictResolution) (int, error) {
	switch choice {
	case ResolveKeepLocal, ResolveUseRemote:
		return e.resolveConflicts(ctx, "", choice)
	default:
		return 0, errors.New("sync: 无效的批量冲突处理选项")
	}
}

func (e *Engine) resolveConflicts(ctx context.Context, id string, choice ConflictResolution) (int, error) {
	switch choice {
	case ResolveKeepLocal, ResolveUseRemote, ResolveKeepBoth:
	default:
		return 0, errors.New("sync: 无效的冲突处理选项")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.activeState(ctx)
	if err != nil {
		return 0, err
	}
	view, err := e.view(ctx)
	if err != nil {
		return 0, err
	}
	rows := make([]storage.SyncConflict, 0, len(view.conflicts))
	for _, c := range view.conflicts {
		if id == "" || c.ID == id {
			rows = append(rows, c)
		}
	}
	if len(rows) == 0 {
		if id != "" {
			return 0, storage.ErrNotFound
		}
		return 0, nil
	}
	dek, err := e.unlockedKey(ctx)
	offline := errors.Is(err, ErrRemoteUnavailable)
	if offline && choice == ResolveUseRemote {
		// Resolve only already-captured conflicts. The next sync still
		// validates the destination's envelope before any remote write.
		key, cacheErr := e.readCache(ctx)
		dek, err = key.DEK, cacheErr
	}
	if err != nil {
		return 0, err
	}
	defer clear(dek)
	slices.SortFunc(rows, func(a, b storage.SyncConflict) int {
		if (a.EntityType == "ssh_key_group") != (b.EntityType == "ssh_key_group") {
			if a.EntityType == "ssh_key_group" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	working := syncView{maps.Clone(view.local), maps.Clone(view.meta), maps.Clone(view.conflicts)}
	changes := make([]storage.SyncChange, 0, len(rows))
	for _, c := range rows {
		groupChange, extra, err := e.planConflict(ctx, dek, working, c, choice)
		if err != nil {
			return 0, err
		}
		k := entityKey{c.EntityType, c.EntityID}
		changes = append(changes, extra...)
		changes = append(changes, groupChange)
		if k.kind == "ssh_key_group" {
			if groupChange.Entity != nil {
				working.local[k] = *groupChange.Entity
			}
			working.meta[k] = *groupChange.Meta
			delete(working.conflicts, k)
		}
	}
	if choice == ResolveUseRemote {
		if err := e.protectBeforeMerge(ctx, dek, state.ServerRev, view, id == "" && !offline); err != nil {
			return 0, err
		}
	}
	if err := e.store.CommitSyncChanges(ctx, e.vault, nil, changes); err != nil {
		return 0, err
	}
	return len(rows), nil
}

func (e *Engine) planConflict(ctx context.Context, dek []byte, view syncView, c storage.SyncConflict,
	choice ConflictResolution) (change storage.SyncChange, extra []storage.SyncChange, err error) {
	k := entityKey{c.EntityType, c.EntityID}
	local := view.current(k)
	shown, err := e.openConflict(c.ID+":local", c.LocalJSON)
	if err != nil {
		return change, nil, err
	}
	defer clear(shown.Payload)
	if keyOf(shown) != k {
		return change, nil, ErrIntegrity
	}
	shownHash, err := fingerprint(dek, shown)
	if err != nil {
		return change, nil, err
	}
	localHash, err := fingerprint(dek, local)
	if err != nil {
		return change, nil, err
	}
	if shownHash != localHash {
		// A worker or user edited the record after the conflict was captured.
		// Refresh the preview in a guarded transaction and leave both versions
		// intact until the user reviews the new local version.
		c.LocalJSON, err = e.sealConflict(c.ID+":local", local)
		if err != nil {
			return change, nil, err
		}
		if err := e.store.CommitSyncChanges(ctx, e.vault, nil, []storage.SyncChange{{Before: &local, Conflict: &c}}); err != nil {
			return change, nil, err
		}
		return change, nil, ErrConflictReviewChanged
	}
	remote, err := e.openConflict(c.ID+":remote", c.RemoteJSON)
	if err != nil {
		return change, nil, err
	}
	if keyOf(remote) != k {
		return change, nil, ErrIntegrity
	}
	remoteHash, err := fingerprint(dek, remote)
	if err != nil {
		return change, nil, err
	}
	m := entityMeta(k, c.RemoteRev, remoteHash, false, remote.UpdatedAt)
	change = storage.SyncChange{Before: &local, Meta: m, DeleteConflictID: c.ID}
	switch choice {
	case ResolveKeepLocal:
		m.Dirty = localHash != remoteHash
	case ResolveUseRemote:
		change.Entity = &remote
	case ResolveKeepBoth:
		if !local.Deleted {
			switch k.kind {
			case "known_host":
				return change, nil, ErrKeepBothKnownHost
			case "preference":
				return change, nil, ErrKeepBothPreference
			}
			copy, err := cloneEntity(local)
			if err != nil {
				return change, nil, err
			}
			absent := storage.SyncEntity{EntityType: copy.EntityType, EntityID: copy.EntityID}
			extra = append(extra, storage.SyncChange{Before: &absent, Entity: &copy})
		}
		change.Entity = &remote
	}
	if change.Entity != nil {
		group, err := referencedGroup(remote)
		if err != nil {
			return change, nil, err
		}
		if group.id != "" && view.current(group).Deleted {
			_, tracked := view.meta[group]
			if view.conflicts[group].ID != "" || !tracked {
				return change, nil, ErrSyncKeyGroupMissing
			}
			// The group deletion was chosen independently. Restore the key
			// ungrouped, matching the local DeleteSSHKeyGroup behavior.
			var fields map[string]json.RawMessage
			if json.Unmarshal(remote.Payload, &fields) != nil || fields == nil {
				return change, nil, ErrIntegrity
			}
			fields["group_id"] = json.RawMessage(`""`)
			remote.Payload, err = json.Marshal(fields)
			if err != nil {
				return change, nil, err
			}
			m.Dirty = true
		}
	}
	return change, extra, nil
}

type snapshotBody struct {
	Version  int                  `json:"version"`
	Entities []storage.SyncEntity `json:"entities"`
}

func snapshotLabel(dek []byte, label string) (string, error) {
	if len(label) > maxSnapshotLabelBytes {
		return "", errors.New("sync: 快照名称最多为 350 字节")
	}
	n, ct, err := seal(dek, entityAAD("snapshot_label", "v1"), []byte(label))
	if err != nil {
		return "", err
	}
	nb, _ := base64.StdEncoding.DecodeString(n)
	cb, _ := base64.StdEncoding.DecodeString(ct)
	return "m1." + base64.RawURLEncoding.EncodeToString(append(nb, cb...)), nil
}

func openSnapshotLabel(dek []byte, label string) (string, error) {
	value, ok := strings.CutPrefix(label, "m1.")
	if !ok || len(value) > base64.RawURLEncoding.EncodedLen(maxSnapshotLabelBytes+nonceSize+16) {
		return "", ErrIntegrity
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < nonceSize+16 {
		return "", ErrIntegrity
	}
	pt, err := openCiphertext(dek, entityAAD("snapshot_label", "v1"),
		base64.StdEncoding.EncodeToString(raw[:nonceSize]), base64.StdEncoding.EncodeToString(raw[nonceSize:]))
	defer clear(pt)
	return string(pt), err
}

func (e *Engine) ListSnapshots(ctx context.Context) ([]SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.activeState(ctx); err != nil {
		return nil, err
	}
	dek, err := e.unlockedKey(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(dek)
	out, err := e.remote.ListSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Label, err = openSnapshotLabel(dek, out[i].Label)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DecryptSnapshotLabels decrypts snapshot labels with the locally cached DEK
// after the caller has already verified the remote envelope in the same cycle.
func (e *Engine) DecryptSnapshotLabels(ctx context.Context, list []SnapshotMeta) ([]SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vault == nil || e.vault.IsLocked() {
		return nil, vault.ErrVaultLocked
	}
	entry, err := e.readCache(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(entry.DEK)
	out := slices.Clone(list)
	for i := range out {
		out[i].Label, err = openSnapshotLabel(entry.DEK, out[i].Label)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (e *Engine) CreateSnapshot(ctx context.Context, label string) (SnapshotMeta, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.activeState(ctx)
	if err != nil {
		return SnapshotMeta{}, err
	}
	dek, err := e.unlockedKey(ctx)
	if err != nil {
		return SnapshotMeta{}, err
	}
	defer clear(dek)
	view, err := e.view(ctx)
	if err != nil {
		return SnapshotMeta{}, err
	}
	return e.createSnapshot(ctx, dek, state.ServerRev, label, view, false)
}

func snapshotData(view syncView) ([]byte, int64, error) {
	keys := view.keys()
	data := snapshotBody{Version: 1, Entities: make([]storage.SyncEntity, 0, len(keys))}
	for _, k := range sortedKeys(keys) {
		data.Entities = append(data.Entities, view.current(k))
	}
	b, err := json.Marshal(data)
	if err != nil {
		return nil, 0, err
	}
	if len(b)+16 > maxSnapshotCipherBytes {
		clear(b)
		return nil, 0, errors.New("sync: 快照超过 50 MiB")
	}
	return b, int64(len(data.Entities)), nil
}

func (e *Engine) createSnapshot(ctx context.Context, dek []byte, rev int64, label string, view syncView, autoPrune bool) (SnapshotMeta, error) {
	b, count, err := snapshotData(view)
	if err != nil {
		return SnapshotMeta{}, err
	}
	defer clear(b)
	return e.uploadSnapshot(ctx, dek, rev, label, b, count, autoPrune)
}

func (e *Engine) uploadSnapshot(ctx context.Context, dek []byte, rev int64, label string, data []byte, count int64, autoPrune bool) (SnapshotMeta, error) {
	wireLabel, err := snapshotLabel(dek, label)
	if err != nil {
		return SnapshotMeta{}, err
	}
	nonce, ct, err := seal(dek, entityAAD("snapshot", wireLabel), data)
	if err != nil {
		return SnapshotMeta{}, err
	}
	out, err := e.remote.CreateSnapshot(ctx, CreateSnapshotRequest{Label: wireLabel, ServerRev: rev,
		EntityCount: count, NonceB64: nonce, CiphertextB64: ct, AutoPrune: autoPrune})
	if err == nil {
		if out.ID == "" || out.ServerRev != rev {
			return SnapshotMeta{}, ErrInvalidRemote
		}
		out.Label = label
	}
	return out, err
}

// RestoreSnapshot merges the captured entities and tombstones in one local
// transaction. Entities created after capture stay intact; restored changes
// participate in the next normal sync with the current remote baselines.
func (e *Engine) RestoreSnapshot(ctx context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if IsLocalSnapshotID(id) {
		return e.restoreLocalSnapshot(ctx, id)
	}
	if _, err := e.activeState(ctx); err != nil {
		return err
	}
	dek, err := e.unlockedKey(ctx)
	if err != nil {
		return err
	}
	defer clear(dek)
	snap, err := e.remote.GetSnapshot(ctx, id)
	if err != nil {
		return err
	}
	if snap.Snapshot.ID != id {
		return ErrInvalidRemote
	}
	b, err := DecryptEntity(dek, "snapshot", snap.Snapshot.Label, snap.NonceB64, snap.CiphertextB64)
	if err != nil {
		return err
	}
	defer clear(b)
	return e.applySnapshot(ctx, dek, b, snap.Snapshot.EntityCount)
}

func (e *Engine) applySnapshot(ctx context.Context, dek []byte, b []byte, count int64) error {
	var data snapshotBody
	if json.Unmarshal(b, &data) != nil || data.Version != 1 || int64(len(data.Entities)) != count {
		return ErrIntegrity
	}
	view, err := e.view(ctx)
	if err != nil {
		return err
	}
	seen := make(map[entityKey]bool, len(data.Entities))
	changes := make([]storage.SyncChange, 0, len(data.Entities))
	for _, ent := range data.Entities {
		k := keyOf(ent)
		if seen[k] || k.id == "" || !storage.IsSyncableEntityType(k.kind) {
			return ErrIntegrity
		}
		seen[k] = true
		if view.conflicts[k].ID != "" {
			return ErrPendingConflicts
		}
		local := view.current(k)
		meta, tracked := view.meta[k]
		if local.Deleted && ent.Deleted && !tracked {
			continue
		}
		dirty := true
		if len(dek) > 0 {
			hash, err := fingerprint(dek, ent)
			if err != nil {
				return err
			}
			dirty = hash != meta.ContentHash
		}
		changes = append(changes, storage.SyncChange{Before: &local, Entity: &ent,
			Meta: entityMeta(k, meta.BaseRev, meta.ContentHash, dirty, ent.UpdatedAt)})
	}
	return e.store.CommitSyncChanges(ctx, e.vault, nil, changes)
}
