// Package sync implements MewoSSH's zero-knowledge, revision-based asset sync.
package sync

import "time"

type BackendMode string

const (
	BackendOff       BackendMode = "off"
	BackendMewoCloud BackendMode = "mewocloud"
	BackendS3        BackendMode = "s3"
	BackendWebDAV    BackendMode = "webdav"
)

const ConfigPreferenceKey = "sync_config"

// SyncConfig can be saved as a preference. Credentials belong in the local
// Vault; the runtime-only fields on provider configs are omitted from JSON.
type SyncConfig struct {
	Backend         BackendMode     `json:"backend"`
	DeviceID        string          `json:"device_id,omitempty"`
	AutoSync        bool            `json:"auto_sync,omitempty"`
	SyncIntervalSec int             `json:"sync_interval_sec,omitempty"`
	MewoCloud       MewoCloudConfig `json:"mewocloud"`
	S3              S3Config        `json:"s3"`
	WebDAV          WebDAVConfig    `json:"webdav"`
}

type MewoCloudConfig struct {
	Endpoint             string `json:"endpoint"`
	WebURL               string `json:"web_url,omitempty"`
	UserID               string `json:"user_id,omitempty"`
	UserEmail            string `json:"user_email,omitempty"`
	DeviceID             string `json:"device_id,omitempty"`
	AccessTokenSecretID  string `json:"access_token_secret_id,omitempty"`
	RefreshTokenSecretID string `json:"refresh_token_secret_id,omitempty"`
}

type S3Config struct {
	Endpoint     string `json:"endpoint,omitempty"` // empty selects the AWS regional endpoint
	Region       string `json:"region,omitempty"`   // e.g. auto for R2
	Bucket       string `json:"bucket"`
	Prefix       string `json:"prefix,omitempty"`
	PathStyle    bool   `json:"path_style,omitempty"`
	AccessKeyID  string `json:"access_key_id"`
	SecretID     string `json:"secret_id,omitempty"`
	SecretKey    string `json:"-"`
	SessionToken string `json:"-"`
}

type WebDAVConfig struct {
	Endpoint    string `json:"endpoint"`
	Prefix      string `json:"prefix,omitempty"`
	Username    string `json:"username,omitempty"`
	SecretID    string `json:"secret_id,omitempty"`
	Password    string `json:"-"`
	BearerToken string `json:"-"`
}

type KeyEnvelope struct {
	KeyVersion            int64     `json:"key_version"`
	KDF                   string    `json:"kdf"`
	SaltB64               string    `json:"salt_b64"`
	Argon2Time            uint32    `json:"argon2_time"`
	Argon2MemoryKiB       uint32    `json:"argon2_memory_kib"`
	Argon2Threads         uint8     `json:"argon2_threads"`
	WrappedDEKB64         string    `json:"wrapped_dek_b64"`
	DEKNonceB64           string    `json:"dek_nonce_b64"`
	RecoveryWrappedDEKB64 string    `json:"recovery_wrapped_dek_b64"`
	RecoveryNonceB64      string    `json:"recovery_nonce_b64"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type SyncRecord struct {
	EntityType    string `json:"entity_type"`
	EntityID      string `json:"entity_id"`
	Rev           int64  `json:"rev"`
	Deleted       bool   `json:"deleted"`
	UpdatedAtMS   int64  `json:"updated_at_ms"`
	DeviceID      string `json:"device_id"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
	ContentHash   string `json:"content_hash"`
}

type PushRecord struct {
	EntityType    string `json:"entity_type"`
	EntityID      string `json:"entity_id"`
	BaseRev       int64  `json:"base_rev"`
	Deleted       bool   `json:"deleted"`
	UpdatedAtMS   int64  `json:"updated_at_ms"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
	ContentHash   string `json:"content_hash"`
}

type PushAccepted struct {
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	NewRev     int64  `json:"new_rev"`
}

type PushConflict struct {
	EntityType    string      `json:"entity_type"`
	EntityID      string      `json:"entity_id"`
	ClientBaseRev int64       `json:"client_base_rev"`
	ServerRecord  *SyncRecord `json:"server_record"`
}

type PullResponse struct {
	ServerRev int64        `json:"server_rev"`
	HasMore   bool         `json:"has_more"`
	Records   []SyncRecord `json:"records"`
}

type PushResponse struct {
	ServerRev int64          `json:"server_rev"`
	Accepted  []PushAccepted `json:"accepted"`
	Conflicts []PushConflict `json:"conflicts"`
}

type SnapshotMeta struct {
	ID          string    `json:"id"`
	Label       string    `json:"label"`
	ServerRev   int64     `json:"server_rev"`
	SizeBytes   int64     `json:"size_bytes"`
	EntityCount int64     `json:"entity_count"`
	DeviceID    string    `json:"device_id"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type CreateSnapshotRequest struct {
	Label         string `json:"label"`
	ServerRev     int64  `json:"server_rev"`
	EntityCount   int64  `json:"entity_count"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
	AutoPrune     bool   `json:"auto_prune,omitempty"`
}

type SyncStatus struct {
	ServerRev           int64      `json:"server_rev"`
	UpdatedAt           *time.Time `json:"updated_at"`
	UpdatedByDeviceID   string     `json:"updated_by_device_id"`
	UpdatedByDeviceName string     `json:"updated_by_device_name"`
	RecordCount         int        `json:"record_count"`
	SnapshotCount       int        `json:"snapshot_count"`
	LatestSnapshotID    string     `json:"latest_snapshot_id"`
	LatestSnapshotRev   int64      `json:"latest_snapshot_rev"`
	LatestSnapshotLabel string     `json:"latest_snapshot_label"`
	LatestSnapshotAt    *time.Time `json:"latest_snapshot_at"`
	HasNewerVersion     bool       `json:"has_newer_version"`
}

type SyncResult struct {
	ServerRevBefore       int64         `json:"server_rev_before"`
	ServerRevAfter        int64         `json:"server_rev_after"`
	UpdatedAt             time.Time     `json:"updated_at"`
	LocalChanges          int           `json:"local_changes"`
	PulledCount           int           `json:"pulled_count"`
	PushedCount           int           `json:"pushed_count"`
	ConflictCount         int           `json:"conflict_count"`
	HasNewVersion         bool          `json:"has_new_version"`
	SnapshotCreated       bool          `json:"snapshot_created"`
	SnapshotSkippedReason string        `json:"snapshot_skipped_reason,omitempty"`
	Snapshot              *SnapshotMeta `json:"snapshot,omitempty"`
}

type SyncDiffField struct {
	Field       string `json:"field"`
	Label       string `json:"label"`
	LocalValue  string `json:"local_value"`
	RemoteValue string `json:"remote_value"`
}

type SnapshotPayload struct {
	Snapshot      SnapshotMeta `json:"snapshot"`
	NonceB64      string       `json:"nonce_b64"`
	CiphertextB64 string       `json:"ciphertext_b64"`
}

type DeviceInfo struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	OS         string    `json:"os"`
	LastSeenAt time.Time `json:"last_seen_at"`
	CreatedAt  time.Time `json:"created_at"`
	Current    bool      `json:"current"`
}

type AccountUser struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at"`
}

type AccountInfo struct {
	User     AccountUser `json:"user"`
	DeviceID string      `json:"device_id"`
}

type AuthSession struct {
	AccessToken      string      `json:"access_token"`
	RefreshToken     string      `json:"refresh_token"`
	ExpiresInSec     int         `json:"expires_in_sec"`
	DeviceID         string      `json:"device_id"`
	User             AccountUser `json:"user"`
	RememberMe       *bool       `json:"remember_me,omitempty"`
	SessionExpiresAt *time.Time  `json:"session_expires_at,omitempty"`
}

type SyncEvent struct {
	ServerRev      int64      `json:"server_rev"`
	OriginDeviceID string     `json:"origin_device_id"`
	EventType      string     `json:"event_type,omitempty"`
	SnapshotID     string     `json:"snapshot_id,omitempty"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

type ConflictResolution string

const (
	ResolveKeepLocal ConflictResolution = "keep_local"
	ResolveUseRemote ConflictResolution = "use_remote"
	ResolveKeepBoth  ConflictResolution = "keep_both"
)
