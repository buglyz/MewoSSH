package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/storage"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/vault"
)

const syncDefaultIntervalSec = 60
const lastSyncPreferenceKey = "mewossh.sync.last_result"

// LastSyncRecord is profile-local and independent of the active sync cursor.
type LastSyncRecord struct {
	AtMS            int64  `json:"at_ms"`
	Backend         string `json:"backend"`
	Outcome         string `json:"outcome"`
	ServerRev       int64  `json:"server_rev"`
	PushedCount     int    `json:"pushed_count"`
	PulledCount     int    `json:"pulled_count"`
	ConflictCount   int    `json:"conflict_count"`
	SnapshotCreated bool   `json:"snapshot_created"`
	SnapshotID      string `json:"snapshot_id,omitempty"`
	Summary         string `json:"summary"`
}

func newLastSyncRecord(backend mewosync.BackendMode, rev int64, result *mewosync.SyncResult, err error) LastSyncRecord {
	r := LastSyncRecord{AtMS: time.Now().UnixMilli(), Backend: string(backend), ServerRev: rev, Outcome: "success"}
	if result != nil {
		r.ServerRev = max(rev, result.ServerRevAfter)
		r.PushedCount, r.PulledCount, r.ConflictCount = result.PushedCount, result.PulledCount, result.ConflictCount
		r.SnapshotCreated = result.SnapshotCreated
		if result.Snapshot != nil && len(result.Snapshot.ID) <= 256 &&
			strings.Trim(result.Snapshot.ID, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-") == "" {
			r.SnapshotID = vault.SanitizeLogText(result.Snapshot.ID)
		}
	}
	switch {
	case errors.Is(err, mewosync.ErrPendingConflicts), err == nil && r.ConflictCount > 0:
		r.Outcome = "conflict"
	case err != nil:
		r.Outcome = "error"
	}
	// Never persist arbitrary server diagnostics, endpoint URLs or user labels.
	r.Summary = vault.SanitizeLogText(r.summary())
	return r
}

func (r LastSyncRecord) summary() string {
	s := fmt.Sprintf(trUI("推送 %d 项，拉取 %d 项"), r.PushedCount, r.PulledCount)
	switch {
	case r.Outcome == "error":
		return s + trUI("，同步未完成")
	case r.ConflictCount > 0:
		return s + fmt.Sprintf(trUI("，待合并 %d 项"), r.ConflictCount)
	case r.SnapshotCreated:
		return s + trUI("，已创建快照")
	}
	return s
}

// LoadSyncState hydrates the profile before the native event loop. The remote
// refresh runs separately, after the window can receive PostUI updates.
func (c *Controller) LoadSyncState(ctx context.Context) {
	var last LastSyncRecord
	if found, err := c.Store.GetPreference(ctx, lastSyncPreferenceKey, &last); err != nil {
		c.SyncSettings.StatusText, c.SyncSettings.StatusIsError = trUI("读取最近同步记录失败"), true
	} else if found && last.AtMS > c.SyncSettings.LastSyncRecord.AtMS {
		c.SyncSettings.LastSyncRecord = last
	}
	cfg := mewosync.SyncConfig{Backend: mewosync.BackendOff, SyncIntervalSec: syncDefaultIntervalSec}
	if _, err := c.Store.GetPreference(ctx, mewosync.ConfigPreferenceKey, &cfg); err != nil {
		c.SyncSettings.StatusText, c.SyncSettings.StatusIsError = trUI("读取同步设置失败"), true
		return
	}
	if cfg.Backend == "" {
		cfg.Backend = mewosync.BackendOff
	}
	if cfg.SyncIntervalSec <= 0 {
		cfg.SyncIntervalSec = syncDefaultIntervalSec
	}
	c.SyncSettings.DeviceName, _ = os.Hostname()
	if c.SyncSettings.DeviceName == "" {
		c.SyncSettings.DeviceName = "MewoSSH"
	}
	c.applySyncConfig(cfg)
	remote, err := c.newSyncRemote(ctx, cfg)
	e := mewosync.NewEngine(c.Store, c.Vault, cfg, remote)
	c.installSyncRemote(e, remote)
	report, readErr := c.inspectSync(ctx, cfg, e, nil)
	c.applySyncReport(report)
	if err = errors.Join(err, readErr); err != nil {
		c.SyncSettings.StatusText, c.SyncSettings.StatusIsError = syncActionError(err), true
	}
}

func (c *Controller) applySyncConfig(cfg mewosync.SyncConfig) {
	st := &c.SyncSettings
	if c.syncCfg.Backend != cfg.Backend {
		st.SnapshotNotice = ""
	}
	c.syncCfg = cfg
	st.Backend, st.AutoSync, st.SyncIntervalSec = SyncBackendChoice(cfg.Backend), cfg.AutoSync, cfg.SyncIntervalSec
	st.S3Endpoint, st.S3Region, st.S3Bucket = cfg.S3.Endpoint, cfg.S3.Region, cfg.S3.Bucket
	st.S3Prefix, st.S3AccessKey, st.S3PathStyle = cfg.S3.Prefix, cfg.S3.AccessKeyID, cfg.S3.PathStyle
	st.WebDAVURL, st.WebDAVUser = cfg.WebDAV.Endpoint, cfg.WebDAV.Username
	st.WebDAVConfigured = cfg.WebDAV.Endpoint != ""
	st.S3HasSecret, st.WebDAVHasPass = cfg.S3.SecretID != "", cfg.WebDAV.SecretID != ""
}

func (c *Controller) installSyncRemote(e *mewosync.Engine, remote mewosync.RemoteProvider) {
	if c.syncRemote != remote {
		c.ProPlanModal.plan = mewosync.BillingPlanInfo{}
		st := &c.SyncSettings
		st.Devices, st.Snapshots, st.SnapshotPage = nil, nil, 0
		st.RemoteServerRev, st.RemoteUpdatedAtText, st.HasRemoteUpdate, st.RemoteStatusKnown = 0, "", false, false
		if remote == nil {
			st.SnapshotNotice = ""
		}
	}
	c.syncEngine, c.syncRemote = e, remote
	st := &c.SyncSettings
	st.SignedIn, st.UserEmail = false, ""
	if cloud, ok := remote.(*mewosync.MewoCloudProvider); ok {
		s := cloud.Session()
		st.SignedIn, st.UserEmail = s.AccessToken != "", s.User.Email
	}
}

func (c *Controller) readSyncSecret(ctx context.Context, id string, kind core.SecretKind) (string, error) {
	if id == "" {
		return "", nil
	}
	b, err := c.Store.GetSecret(ctx, c.Vault, id, kind)
	defer clear(b)
	return string(b), err
}

func (c *Controller) putSyncSecret(ctx context.Context, id string, kind core.SecretKind, value string) (string, error) {
	b := []byte(value)
	defer clear(b)
	return c.Store.PutSecret(ctx, c.Vault, id, kind, b)
}

type sealedSyncWrappingKey struct {
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// A wrapping key belongs to the destination configuration. It survives
// detaching the sync cursor/DEK and stays out of portable asset backups.
func (c *Controller) readSyncWrappingKey(ctx context.Context, id string) (string, error) {
	var entry sealedSyncWrappingKey
	found, err := c.Store.GetPreference(ctx, id, &entry)
	if !found || err != nil {
		return "", err
	}
	raw, err := c.Vault.Open(id, core.SecretSyncKeyMaterial, entry.Nonce, entry.Ciphertext)
	defer clear(raw)
	return string(raw), err
}

func (c *Controller) saveSyncWrappingKey(ctx context.Context, id, value string) error {
	raw := []byte(value)
	defer clear(raw)
	nonce, ciphertext, err := c.Vault.Seal(id, core.SecretSyncKeyMaterial, raw)
	if err != nil {
		return err
	}
	return c.Store.SetPreference(ctx, id, sealedSyncWrappingKey{Nonce: nonce, Ciphertext: ciphertext})
}

func (c *Controller) newSyncRemote(ctx context.Context, cfg mewosync.SyncConfig) (mewosync.RemoteProvider, error) {
	if c.Vault.IsLocked() {
		return nil, nil
	}
	switch cfg.Backend {
	case mewosync.BackendMewoCloud:
		m := cfg.MewoCloud
		if m.AccessTokenSecretID == "" || m.RefreshTokenSecretID == "" {
			return nil, nil
		}
		access, err := c.readSyncSecret(ctx, m.AccessTokenSecretID, core.SecretSyncAccessToken)
		if err != nil {
			return nil, err
		}
		refresh, err := c.readSyncSecret(ctx, m.RefreshTokenSecretID, core.SecretSyncRefreshToken)
		if err != nil {
			return nil, err
		}
		cloud, err := mewosync.NewMewoCloudProvider(normalizeSyncServer(m.Endpoint), nil)
		if err != nil {
			return nil, err
		}
		cloud.SetSession(mewosync.AuthSession{AccessToken: access, RefreshToken: refresh, DeviceID: m.DeviceID,
			User: mewosync.AccountUser{ID: m.UserID, Email: m.UserEmail}})
		c.bindSyncRefresh(cloud, m)
		return cloud, nil
	case mewosync.BackendS3:
		s := cfg.S3
		if s.Bucket == "" || s.SecretID == "" {
			return nil, nil
		}
		key, err := c.readSyncSecret(ctx, s.SecretID, core.SecretSyncS3Secret)
		if err != nil {
			return nil, err
		}
		s.SecretKey = key
		provider, err := mewosync.NewS3Provider(s, cfg.DeviceID, nil)
		if err != nil {
			return nil, err
		}
		return provider, nil
	case mewosync.BackendWebDAV:
		w := cfg.WebDAV
		if w.Endpoint == "" {
			return nil, nil
		}
		pass, err := c.readSyncSecret(ctx, w.SecretID, core.SecretSyncWebDAVPass)
		if err != nil {
			return nil, err
		}
		w.Password = pass
		provider, err := mewosync.NewWebDAVProvider(w, cfg.DeviceID, nil)
		if err != nil {
			return nil, err
		}
		return provider, nil
	default:
		return nil, nil
	}
}

func (c *Controller) bindSyncRefresh(cloud *mewosync.MewoCloudProvider, cfg mewosync.MewoCloudConfig) {
	cloud.SetRefreshCallback(func(ctx context.Context, next mewosync.AuthSession) error {
		// Persist the rotated refresh token first; an older access token can
		// still be renewed from it if the second write fails. Stopping a
		// stream after the server rotates it must not discard the new token.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := c.putSyncSecret(ctx, cfg.RefreshTokenSecretID, core.SecretSyncRefreshToken, next.RefreshToken); err != nil {
			return err
		}
		_, err := c.putSyncSecret(ctx, cfg.AccessTokenSecretID, core.SecretSyncAccessToken, next.AccessToken)
		return err
	})
}

type syncReport struct {
	state    storage.SyncState
	hasState bool
	pending  int

	initialized, unlocked bool
	conflictsRead         bool
	conflictCount         int
	conflicts             []SyncConflictViewItem

	syncInventory
	localSnapshotsRead bool
	localSnapshots     []SyncSnapshotView
}

type syncInventory struct {
	statusChecked, statusKnown bool
	status                     mewosync.SyncStatus
	devicesRead, snapshotsRead bool
	devices                    []SyncDeviceView
	snapshots                  []SyncSnapshotView
}

func (c *Controller) inspectSync(ctx context.Context, cfg mewosync.SyncConfig, e *mewosync.Engine, remote mewosync.RemoteProvider) (syncReport, error) {
	return c.inspectSyncWithKey(ctx, cfg, e, remote, e.KeyStatus)
}

func (c *Controller) prepareAndInspectSync(ctx context.Context, cfg mewosync.SyncConfig, e *mewosync.Engine,
	remote mewosync.RemoteProvider, accountPassword string) (syncReport, error) {
	return c.inspectSyncWithKey(ctx, cfg, e, remote, func(ctx context.Context) (bool, bool, error) {
		return c.prepareSyncKey(ctx, cfg, e, accountPassword)
	})
}

func (c *Controller) inspectSyncWithKey(ctx context.Context, cfg mewosync.SyncConfig, e *mewosync.Engine,
	remote mewosync.RemoteProvider, probe func(context.Context) (bool, bool, error)) (syncReport, error) {
	var r syncReport
	remoteCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	locked := c.Vault.IsLocked()
	var keyErr error
	keyVerified := false
	if remote != nil && !locked {
		// Preparation may attach the destination, so read the cursor afterwards.
		r.initialized, r.unlocked, keyErr = probe(remoteCtx)
		keyVerified = keyErr == nil && r.unlocked
	}
	var err error
	r.state, err = c.Store.LoadSyncState(ctx)
	if err != nil {
		return r, err
	}
	r.hasState = true
	associated := r.state.Backend == string(cfg.Backend) && cfg.Backend != mewosync.BackendOff
	if remote == nil || locked {
		r.initialized = associated
		if associated && !locked {
			r.unlocked, keyErr = e.HasCachedKey(ctx)
		}
	} else if associated && errors.Is(keyErr, mewosync.ErrRemoteUnavailable) {
		// The cached key can still protect and resolve an already-reviewed
		// local conflict while the destination is temporarily offline.
		r.initialized = true
		r.unlocked, _ = e.HasCachedKey(ctx)
	}
	var metaErr error
	if r.unlocked {
		r.pending, metaErr = e.PendingLocalChanges(ctx)
	} else {
		meta, err := c.Store.ListSyncEntityMeta(ctx)
		metaErr = err
		for _, m := range meta {
			if m.Dirty {
				r.pending++
			}
		}
	}
	r.conflicts, r.conflictCount, err = c.readSyncConflicts(ctx, e, locked)
	conflictErr := err
	r.conflictsRead = err == nil
	local, localErr := e.ListLocalSnapshots(ctx)
	r.localSnapshotsRead = localErr == nil
	for _, snapshot := range local {
		view := syncSnapshotView(snapshot.SnapshotMeta, snapshot.Label)
		view.CloudMirrorID = snapshot.CloudMirrorID
		r.localSnapshots = append(r.localSnapshots, view)
	}
	r.syncInventory, err = c.readSyncInventory(remoteCtx, e, remote, r.state.ServerRev, r.unlocked, keyVerified)
	return r, errors.Join(keyErr, metaErr, conflictErr, localErr, err)
}

func (c *Controller) readSyncConflicts(ctx context.Context, e *mewosync.Engine, locked bool) ([]SyncConflictViewItem, int, error) {
	if locked {
		rows, err := c.Store.ListSyncConflicts(ctx)
		return nil, len(rows), err
	}
	rows, err := e.ListConflicts(ctx)
	items := make([]SyncConflictViewItem, 0, len(rows))
	for _, row := range rows {
		item := syncConflictPreview(row)
		item.Diffs = mewosync.ComputeEntityFieldDiffs(row.EntityType, row.LocalJSON, row.RemoteJSON)
		items = append(items, item)
	}
	slices.SortStableFunc(items, func(a, b SyncConflictViewItem) int {
		switch {
		case a.EntityType == b.EntityType:
			return 0
		case a.EntityType == "ssh_key_group":
			return -1
		case b.EntityType == "ssh_key_group":
			return 1
		default:
			return 0
		}
	})
	return items, len(rows), err
}

func (c *Controller) readSyncInventory(ctx context.Context, e *mewosync.Engine, remote mewosync.RemoteProvider, clientRev int64,
	unlocked, keyVerified bool) (syncInventory, error) {
	var r syncInventory
	if remote == nil {
		return r, nil
	}
	cloud, isCloud := remote.(*mewosync.MewoCloudProvider)
	var (
		wg          sync.WaitGroup
		status      mewosync.SyncStatus
		statusErr   error
		devices     []mewosync.DeviceInfo
		deviceErr   error
		snapshots   []mewosync.SnapshotMeta
		snapshotErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		status, statusErr = inspectRemoteSyncStatus(ctx, remote, clientRev)
	}()
	if isCloud {
		wg.Add(1)
		go func() {
			defer wg.Done()
			devices, deviceErr = cloud.ListDevices(ctx)
		}()
	}
	if unlocked || isCloud {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch {
			case unlocked && keyVerified:
				raw, err := remote.ListSnapshots(ctx)
				if err != nil {
					snapshotErr = err
					return
				}
				decrypted, err := e.DecryptSnapshotLabels(ctx, raw)
				if err != nil {
					// If the remote key envelope rotated concurrently, re-verify via Engine.ListSnapshots.
					snapshots, snapshotErr = e.ListSnapshots(ctx)
					return
				}
				snapshots = decrypted
			case unlocked:
				snapshots, snapshotErr = e.ListSnapshots(ctx)
			default:
				snapshots, snapshotErr = remote.ListSnapshots(ctx)
			}
		}()
	}
	wg.Wait()

	r.status, r.statusChecked, r.statusKnown = status, true, statusErr == nil
	if isCloud {
		r.devicesRead = deviceErr == nil
		for _, d := range devices {
			r.devices = append(r.devices, SyncDeviceView{ID: d.ID, Name: d.Name, OS: d.OS,
				LastSeen: syncDate(d.LastSeenAt), Current: d.Current || d.ID == cloud.Session().DeviceID})
		}
	}
	if unlocked || isCloud {
		r.snapshotsRead = snapshotErr == nil
		for _, s := range snapshots {
			label := trUI("加密快照")
			if unlocked {
				label = s.Label
			}
			r.snapshots = append(r.snapshots, syncSnapshotView(s, label))
		}
	}
	return r, errors.Join(statusErr, deviceErr, snapshotErr)
}

func inspectRemoteSyncStatus(ctx context.Context, remote mewosync.RemoteProvider, clientRev int64) (mewosync.SyncStatus, error) {
	if cloud, ok := remote.(*mewosync.MewoCloudProvider); ok {
		status, err := cloud.GetSyncStatus(ctx, clientRev)
		if !errors.Is(err, mewosync.ErrRemoteNotFound) {
			return status, err
		}
	}
	pull, err := remote.Pull(ctx, clientRev, 1)
	if err != nil {
		return mewosync.SyncStatus{}, err
	}
	result := mewosync.SyncStatus{ServerRev: pull.ServerRev, HasNewerVersion: pull.ServerRev > clientRev}
	// A limited pull may contain an earlier head, or no records at all.
	// Only use the record time when it actually describes the remote head.
	for _, row := range pull.Records {
		if row.Rev == pull.ServerRev && row.UpdatedAtMS > 0 {
			at := time.UnixMilli(row.UpdatedAtMS)
			result.UpdatedAt = &at
		}
	}
	return result, nil
}

func syncSnapshotView(s mewosync.SnapshotMeta, label string) SyncSnapshotView {
	return SyncSnapshotView{ID: s.ID, Label: label, ServerRev: s.ServerRev, EntityCount: int(s.EntityCount),
		SizeText: mewosftp.FormatIECBytes(s.SizeBytes), CreatedAt: syncDate(s.CreatedAt)}
}

func (c *Controller) applySyncReport(r syncReport) {
	st := &c.SyncSettings
	if r.hasState {
		c.syncBinding = SyncBackendChoice(r.state.Backend)
		st.Associated = c.syncBinding != "" && c.syncBinding != SyncBackendOff
		st.ServerRev, st.PendingChanges = r.state.ServerRev, r.pending
		st.LastSyncText = ""
		if r.state.LastSyncAt > 0 {
			st.LastSyncText = syncDate(time.UnixMilli(r.state.LastSyncAt))
		}
		st.EnvelopeInitialized, st.SyncUnlocked = r.initialized, r.unlocked && c.syncRemote != nil
		if r.state.LastError != "" && st.Backend != SyncBackendOff && st.LastSyncRecord.AtMS == 0 && st.StatusText == "" {
			st.StatusText, st.StatusIsError = trUI("上次同步未完成"), true
		}
	}
	if r.conflictsRead {
		st.ConflictCount, c.SyncConflict.Items = r.conflictCount, r.conflicts
	}
	if r.localSnapshotsRead {
		st.LocalSnapshots, st.LocalSnapshotReady = r.localSnapshots, !c.Vault.IsLocked()
	}
	c.applySyncInventory(r.syncInventory)
}

func (c *Controller) applySyncInventory(r syncInventory) {
	st := &c.SyncSettings
	if r.statusChecked {
		st.RemoteStatusKnown, st.RemoteServerRev, st.HasRemoteUpdate = r.statusKnown, 0, false
		st.RemoteUpdatedAtText = ""
		if r.statusKnown {
			st.RemoteServerRev, st.HasRemoteUpdate = r.status.ServerRev, r.status.HasNewerVersion
			if r.status.UpdatedAt != nil && !r.status.UpdatedAt.IsZero() {
				st.RemoteUpdatedAtText = r.status.UpdatedAt.Local().Format("2006-01-02 15:04:05")
			}
		}
	}
	if r.devicesRead {
		st.Devices = r.devices
	}
	if r.snapshotsRead {
		st.Snapshots = r.snapshots
	}
}

func syncDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("01-02 15:04")
}

type syncTerminalPreferences struct {
	FontSize    float32 `json:"term_font_size"`
	MinContrast float32 `json:"term_min_contrast"`
	CursorStyle string  `json:"term_cursor_style"`
	CursorBlink bool    `json:"term_cursor_blink"`
}

func (c *Controller) syncTerminalPreferences() syncTerminalPreferences {
	p := c.Prefs
	return syncTerminalPreferences{p.TermFontSize, p.TermMinContrast, p.TermCursorStyle, p.TermCursorBlink}
}

func (c *Controller) readSyncTerminalPreferences(ctx context.Context) (syncTerminalPreferences, error) {
	p := syncTerminalPreferences{FontSize: defaultTerminalFontSize, MinContrast: 4.8}
	_, err := c.Store.GetPreference(ctx, storage.SyncUIPreferenceKey, &p)
	return p, err
}

func (c *Controller) applySyncTerminalPreferences(p syncTerminalPreferences) {
	c.Prefs.TermFontSize = clampTerminalFontSize(p.FontSize)
	c.Prefs.TermMinContrast = max(1, p.MinContrast)
	c.Prefs.TermCursorStyle, c.Prefs.TermCursorBlink = p.CursorStyle, p.CursorBlink
	terms := c.workspaceTerminals()
	c.applyTerminalAppearance(terms...)
	for _, term := range terms {
		term.Feed(c.terminalCursorDECSCUSR())
	}
	c.applyEditorFont()
	c.updateWindowAppearance()
}

func syncConflictPreview(conflict storage.SyncConflict) SyncConflictViewItem {
	item := SyncConflictViewItem{ID: conflict.ID, EntityType: conflict.EntityType, RemoteRev: conflict.RemoteRev}
	localLabel, localHost, localUser, localText, localAt := syncConflictVersion(conflict.EntityType, conflict.LocalJSON)
	remoteLabel, remoteHost, remoteUser, remoteText, remoteAt := syncConflictVersion(conflict.EntityType, conflict.RemoteJSON)
	item.remoteHost, item.remoteUser = remoteHost, remoteUser
	item.EntityLabel, item.labelHost, item.labelUser = localLabel, localHost, localUser
	if item.EntityLabel == "" {
		item.EntityLabel, item.labelHost, item.labelUser = remoteLabel, remoteHost, remoteUser
	}
	if item.EntityLabel == "" {
		item.EntityLabel = syncEntityLabel(conflict.EntityType)
	}
	item.LocalSummary, item.RemoteSummary, item.LocalUpdatedAt, item.RemoteUpdatedAt = localText, remoteText, localAt, remoteAt
	return item
}

func syncConflictVersion(kind, preview string) (label, host, user, summary, at string) {
	var record storage.SyncEntity
	if json.Unmarshal([]byte(preview), &record) != nil {
		return "", "", "", "", ""
	}
	if record.UpdatedAt > 0 {
		at = syncDate(time.UnixMilli(record.UpdatedAt))
	}
	if record.Deleted {
		return "", "", "", trUI("已删除"), at
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(record.Payload, &fields) != nil {
		return "", "", "", "", at
	}
	str := func(key string) string {
		var value string
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	num := func(key string) int {
		var value int
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	addr := func(addr, portKey string) string {
		if p := num(portKey); p > 0 {
			return net.JoinHostPort(strings.Trim(addr, "[]"), strconv.Itoa(p))
		}
		return addr
	}
	label = str("name")
	switch kind {
	case "connection", "proxy":
		host, user = str("host"), str("username")
		target := addr(host, "port")
		if user != "" {
			target = user + "@" + target
		}
		summary = trUI("主机地址：") + target
		if kind == "connection" {
			summary += trUI("\n认证：") + str("auth_type")
		} else {
			summary += trUI("\n协议：") + str("protocol")
		}
	case "snippet":
		label = str("title")
		summary = mewosync.SyncCommandPreview(str("template"))
	case "port_forward":
		host = str("target_host")
		bind := str("bind_addr")
		summary = str("kind") + trUI("  ·  监听地址：") + addr(bind, "bind_port") + trUI("\n主机地址：") + addr(host, "target_port")
		if bind != "" && strings.Contains(strings.ToLower(label), strings.ToLower(bind)) {
			host = bind
		}
	case "known_host":
		summary = trUI("主机地址：") + str("host_port") + "\n" + str("fingerprint_sha256")
	case "secret":
		summary = trUI("凭据类型：") + str("kind")
	case "ssh_key":
		summary = str("algorithm") + "  " + str("fingerprint_sha256")
	case "preference":
		label, summary = trUI("终端偏好"), trUI("终端字号、对比度和光标")
	default:
		summary = label
	}
	// Include renamed titles in the side-by-side comparison.
	if label != "" && summary != label {
		if host != "" && strings.EqualFold(label, host) {
			summary = fmt.Sprintf(trUI("主机：%s\n%s"), label, summary)
		} else if host == "" && user == "" {
			summary = label + "\n" + summary
		}
	}
	return
}
