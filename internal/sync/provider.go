package sync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"mewossh/internal/vault"
)

// RemoteProvider transports opaque envelopes, ciphertext records and snapshots.
// Account management and SSE are MewoCloud-specific capabilities.
type RemoteProvider interface {
	GetKeyEnvelope(context.Context) (KeyEnvelope, error)
	PutKeyEnvelope(context.Context, KeyEnvelope, int64) (KeyEnvelope, error)
	Pull(ctx context.Context, sinceRev int64, limit int) (PullResponse, error)
	Push(context.Context, []PushRecord) (PushResponse, error)
	ListSnapshots(context.Context) ([]SnapshotMeta, error)
	CreateSnapshot(context.Context, CreateSnapshotRequest) (SnapshotMeta, error)
	GetSnapshot(ctx context.Context, snapshotID string) (SnapshotPayload, error)
	DeleteSnapshot(ctx context.Context, snapshotID string) error
}

var (
	ErrRemoteNotFound    = errors.New("sync: 远端记录不存在")
	ErrRemoteUnavailable = errors.New("sync: 远端服务暂不可用")
	ErrUnauthorized      = errors.New("sync: 远端认证已失效")
	ErrRemoteConflict    = errors.New("sync: 远端版本已变更")
	ErrNoStrongETag      = errors.New("sync: 存储端需要提供强 ETag 以保护并发写入")
	ErrConditionalPUT    = errors.New("sync: 存储端不支持条件写入，请使用支持 If-Match 和 If-None-Match 的服务")
	ErrInvalidRemote     = errors.New("sync: 远端响应格式或版本无效")
	ErrResponseSize      = errors.New("sync: 远端响应超过大小限制")
)

const (
	maxResponseBytes       = 32 << 20
	maxSnapshotCipherBytes = 50 << 20 // MewoCloud v1's decoded snapshot limit
	maxSnapshotJSONBytes   = 4*((maxSnapshotCipherBytes+2)/3) + (64 << 10)
	pullPageBytes          = 8 << 20
	pageLimit              = 200
	casAttempts            = 4
	envelopeObject         = "envelope.json"
	manifestObject         = "manifest.json"
)

type HTTPError struct {
	StatusCode    int
	Code          string
	ServerMessage string // untrusted; never include in Error() or display it verbatim
	operation     string
}

func (e *HTTPError) Error() string {
	return vault.SanitizeLogText(fmt.Sprintf("sync: %s HTTP %d", e.operation, e.StatusCode))
}

func (e *HTTPError) Is(target error) bool {
	switch target {
	case ErrRemoteNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized
	case ErrRemoteConflict:
		return e.StatusCode == http.StatusConflict || e.StatusCode == http.StatusPreconditionFailed
	case ErrRemoteUnavailable:
		return e.StatusCode == http.StatusBadGateway || e.StatusCode == http.StatusServiceUnavailable || e.StatusCode == http.StatusGatewayTimeout
	default:
		return false
	}
}

func transportError(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s: %w", ErrRemoteUnavailable, vault.SanitizeLogText(operation), context.DeadlineExceeded)
	}
	// net/http errors include raw URLs; server/transport text may echo headers
	// or credentials. Keep diagnostics to the operation and status/cause class.
	return fmt.Errorf("%w: %s", ErrRemoteUnavailable, vault.SanitizeLogText(operation+" 网络请求失败"))
}

func newDefaultRemoteTransport(streaming bool) http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok || base == nil {
		// Respect custom RoundTrippers installed on http.DefaultTransport (e.g. test hooks).
		return http.DefaultTransport
	}
	tr := base.Clone()
	tr.Proxy = systemProxyForRequest
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = 30 * time.Second
	tr.IdleConnTimeout = 60 * time.Second
	if streaming {
		// Keep SSE isolated on its own connection pool without gzip buffering
		// so a long-lived or dropped stream cannot stall RPC calls over HTTP/2.
		tr.DisableCompression = true
	}
	return tr
}

func remoteClient(client *http.Client, streaming bool) *http.Client {
	if client == nil {
		client = &http.Client{
			Timeout:   45 * time.Second,
			Transport: newDefaultRemoteTransport(streaming),
		}
	}
	c := *client
	if streaming {
		c.Timeout = 0 // context controls the lifetime of a successful SSE stream
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func parseEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("sync: 请输入有效的 HTTP(S) 服务地址")
	}
	return u, nil
}

func objectPrefix(prefix string) (string, error) {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return "", nil
	}
	for _, part := range strings.Split(prefix, "/") {
		if !safeSegment(part) {
			return "", errors.New("sync: 存储目录前缀无效")
		}
	}
	return prefix, nil
}

func safeSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00\r\n")
}

func atPath(base *url.URL, suffix string) url.URL {
	u := *base
	u.Path = strings.TrimRight(base.Path, "/") + "/" + strings.TrimLeft(suffix, "/")
	u.RawPath = ""
	return u
}

func readBody(ctx context.Context, res *http.Response, operation string, limit int64) ([]byte, error) {
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, transportError(ctx, operation, err)
	}
	if int64(len(b)) > limit {
		return nil, ErrResponseSize
	}
	return b, nil
}

func readJSON(ctx context.Context, res *http.Response, operation string, dst any, limit int64) error {
	if dst == nil {
		res.Body.Close()
		return nil
	}
	b, err := readBody(ctx, res, operation, limit)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dst); err != nil || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return ErrInvalidRemote
	}
	return nil
}

type objectStore interface {
	get(ctx context.Context, key string) (data []byte, etag string, err error)
	put(ctx context.Context, key string, data []byte, etag string) error
	delete(ctx context.Context, key string) error
}

func objectLimit(key string) int {
	if strings.HasPrefix(key, "snapshots/") {
		return maxSnapshotJSONBytes
	}
	return maxResponseBytes
}

func objectCondition(req *http.Request, etag string) {
	if etag == "" {
		req.Header.Set("If-None-Match", "*")
	} else {
		req.Header.Set("If-Match", etag)
	}
}

func strongETag(etag string) bool {
	return len(etag) >= 2 && etag[0] == '"' && etag[len(etag)-1] == '"' &&
		!strings.ContainsAny(etag[1:len(etag)-1], "\"\r\n")
}

func objectID() (string, error) {
	nonce, err := randomBytes(16)
	return hex.EncodeToString(nonce), err
}

func validObjectID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

type entityKey struct{ kind, id string }

type manifestHead struct {
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	Rev        int64  `json:"rev"`
	Blob       string `json:"blob"`
}

type objectManifest struct {
	ServerRev int64          `json:"server_rev"`
	Records   []manifestHead `json:"records"`
	Snapshots []SnapshotMeta `json:"snapshots"`
}

// objectProvider shares the manifest transaction between S3 and WebDAV.
// Immutable blob names prevent a losing writer from replacing data referenced
// by the winner. A read can continue using its original manifest generation.
type objectProvider struct {
	objects  objectStore
	deviceID string
}

func getObjectJSON[T any](ctx context.Context, store objectStore, key string) (T, string, error) {
	var out T
	b, tag, err := store.get(ctx, key)
	if err != nil {
		return out, "", err
	}
	if err := json.Unmarshal(b, &out); err != nil || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return out, "", ErrInvalidRemote
	}
	return out, tag, nil
}

func putObjectJSON(ctx context.Context, store objectStore, key string, val any, etag string) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	if len(b) > objectLimit(key) {
		return ErrResponseSize
	}
	return store.put(ctx, key, b, etag)
}

func (p *objectProvider) GetKeyEnvelope(ctx context.Context) (KeyEnvelope, error) {
	e, _, err := getObjectJSON[KeyEnvelope](ctx, p.objects, envelopeObject)
	return e, err
}

func (p *objectProvider) PutKeyEnvelope(ctx context.Context, env KeyEnvelope, expectedVersion int64) (KeyEnvelope, error) {
	current, tag, err := getObjectJSON[KeyEnvelope](ctx, p.objects, envelopeObject)
	if err != nil && !errors.Is(err, ErrRemoteNotFound) {
		return KeyEnvelope{}, err
	}
	if current.KeyVersion != expectedVersion || env.KeyVersion <= expectedVersion {
		return KeyEnvelope{}, ErrRemoteConflict
	}
	if err == nil && !strongETag(tag) {
		return KeyEnvelope{}, ErrNoStrongETag
	}
	env.UpdatedAt = time.Now().UTC()
	if err := putObjectJSON(ctx, p.objects, envelopeObject, env, tag); err != nil {
		return KeyEnvelope{}, err
	}
	return env, nil
}

func (p *objectProvider) readManifest(ctx context.Context, writing bool) (objectManifest, string, error) {
	m, tag, err := getObjectJSON[objectManifest](ctx, p.objects, manifestObject)
	if errors.Is(err, ErrRemoteNotFound) {
		return objectManifest{}, "", nil
	}
	if err != nil {
		return objectManifest{}, "", err
	}
	if writing && !strongETag(tag) {
		return objectManifest{}, "", ErrNoStrongETag
	}
	if m.ServerRev < 0 {
		return objectManifest{}, "", ErrInvalidRemote
	}
	seen := make(map[entityKey]bool, len(m.Records))
	revs := make(map[int64]bool, len(m.Records))
	for _, h := range m.Records {
		k := entityKey{h.EntityType, h.EntityID}
		if k.kind == "" || k.id == "" || h.Rev <= 0 || h.Rev > m.ServerRev ||
			!validObjectID(h.Blob) || seen[k] || revs[h.Rev] {
			return objectManifest{}, "", ErrInvalidRemote
		}
		seen[k], revs[h.Rev] = true, true
	}
	return m, tag, nil
}

func (p *objectProvider) readRecord(ctx context.Context, h manifestHead) (SyncRecord, error) {
	r, _, err := getObjectJSON[SyncRecord](ctx, p.objects, "records/"+h.Blob+".json")
	if err != nil {
		return SyncRecord{}, err
	}
	if r.EntityType != h.EntityType || r.EntityID != h.EntityID || r.Rev != h.Rev {
		return SyncRecord{}, ErrInvalidRemote
	}
	return r, nil
}

func (p *objectProvider) Pull(ctx context.Context, sinceRev int64, limit int) (PullResponse, error) {
	m, _, err := p.readManifest(ctx, false)
	if err != nil {
		return PullResponse{}, err
	}
	if limit <= 0 || limit > pageLimit {
		limit = pageLimit
	}
	slices.SortFunc(m.Records, func(a, b manifestHead) int {
		switch {
		case a.Rev < b.Rev:
			return -1
		case a.Rev > b.Rev:
			return 1
		default:
			return 0
		}
	})
	out := PullResponse{ServerRev: m.ServerRev, Records: []SyncRecord{}}
	size := 0
	for _, h := range m.Records {
		if h.Rev <= sinceRev {
			continue
		}
		if len(out.Records) == limit || size >= pullPageBytes {
			out.HasMore = true
			break
		}
		r, err := p.readRecord(ctx, h)
		if err != nil {
			return PullResponse{}, err
		}
		size += len(r.CiphertextB64) + len(r.NonceB64) + len(r.EntityID) + 256
		if size > pullPageBytes && len(out.Records) > 0 {
			out.HasMore = true
			break
		}
		out.Records = append(out.Records, r)
	}
	return out, nil
}

func (p *objectProvider) Push(ctx context.Context, records []PushRecord) (PushResponse, error) {
	for attempt := 0; attempt < casAttempts; attempt++ {
		m, tag, err := p.readManifest(ctx, true)
		if err != nil {
			return PushResponse{}, err
		}
		out := PushResponse{ServerRev: m.ServerRev, Accepted: []PushAccepted{}, Conflicts: []PushConflict{}}
		index := make(map[entityKey]int, len(m.Records))
		for i, h := range m.Records {
			index[entityKey{h.EntityType, h.EntityID}] = i
		}
		seen := make(map[entityKey]bool, len(records))
		for _, r := range records {
			k := entityKey{r.EntityType, r.EntityID}
			if k.kind == "" || k.id == "" || r.BaseRev < 0 || seen[k] {
				return PushResponse{}, errors.New("sync: 推送记录标识或版本无效")
			}
			seen[k] = true
			i, exists := index[k]
			var head manifestHead
			if exists {
				head = m.Records[i]
			}
			if head.Rev != r.BaseRev {
				conflict := PushConflict{EntityType: k.kind, EntityID: k.id, ClientBaseRev: r.BaseRev}
				if exists {
					latest, err := p.readRecord(ctx, head)
					if err != nil {
						return PushResponse{}, err
					}
					conflict.ServerRecord = &latest
				}
				out.Conflicts = append(out.Conflicts, conflict)
				continue
			}
			if m.ServerRev == math.MaxInt64 {
				return PushResponse{}, ErrInvalidRemote
			}
			m.ServerRev++
			id, err := objectID()
			if err != nil {
				return PushResponse{}, err
			}
			wire := SyncRecord{EntityType: k.kind, EntityID: k.id, Rev: m.ServerRev, Deleted: r.Deleted,
				UpdatedAtMS: r.UpdatedAtMS, DeviceID: p.deviceID, NonceB64: r.NonceB64,
				CiphertextB64: r.CiphertextB64, ContentHash: r.ContentHash}
			if err := putObjectJSON(ctx, p.objects, "records/"+id+".json", wire, ""); err != nil {
				return PushResponse{}, err
			}
			h := manifestHead{EntityType: k.kind, EntityID: k.id, Rev: wire.Rev, Blob: id}
			if exists {
				m.Records[i] = h
			} else {
				m.Records = append(m.Records, h)
			}
			out.Accepted = append(out.Accepted, PushAccepted{EntityType: k.kind, EntityID: k.id, NewRev: h.Rev})
		}
		if len(out.Accepted) == 0 {
			return out, nil
		}
		err = putObjectJSON(ctx, p.objects, manifestObject, m, tag)
		if errors.Is(err, ErrRemoteConflict) {
			continue // re-read heads and re-evaluate base revisions
		}
		if err != nil {
			return PushResponse{}, err
		}
		out.ServerRev = m.ServerRev
		return out, nil
	}
	return PushResponse{}, ErrRemoteConflict
}

func (p *objectProvider) ListSnapshots(ctx context.Context) ([]SnapshotMeta, error) {
	m, _, err := p.readManifest(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotMeta, 0, len(m.Snapshots))
	now := time.Now()
	for i := len(m.Snapshots) - 1; i >= 0; i-- {
		snap := m.Snapshots[i]
		if snap.ExpiresAt.After(now) {
			out = append(out, snap)
		}
	}
	// The manifest's append order breaks ties on clocks with coarse precision.
	slices.SortStableFunc(out, func(a, b SnapshotMeta) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

func (p *objectProvider) CreateSnapshot(ctx context.Context, req CreateSnapshotRequest) (SnapshotMeta, error) {
	id, err := objectID()
	if err != nil {
		return SnapshotMeta{}, err
	}
	ct, err := base64.StdEncoding.DecodeString(req.CiphertextB64)
	if err != nil {
		return SnapshotMeta{}, ErrIntegrity
	}
	now := time.Now().UTC()
	meta := SnapshotMeta{ID: id, Label: req.Label, ServerRev: req.ServerRev, SizeBytes: int64(len(ct)),
		EntityCount: req.EntityCount, DeviceID: p.deviceID, CreatedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour)}
	payload := SnapshotPayload{Snapshot: meta, NonceB64: req.NonceB64, CiphertextB64: req.CiphertextB64}
	if err := putObjectJSON(ctx, p.objects, "snapshots/"+id+".json", payload, ""); err != nil {
		return SnapshotMeta{}, err
	}
	for range casAttempts {
		m, tag, err := p.readManifest(ctx, true)
		if err != nil {
			return SnapshotMeta{}, err
		}
		m.Snapshots = append(m.Snapshots, meta)
		var pruned []SnapshotMeta
		if req.AutoPrune {
			// Update the inventory atomically. Only the CAS winner removes blobs.
			pruned = slices.DeleteFunc(slices.Clone(m.Snapshots), func(s SnapshotMeta) bool { return s.ExpiresAt.After(now) })
			m.Snapshots = slices.DeleteFunc(m.Snapshots, func(s SnapshotMeta) bool { return !s.ExpiresAt.After(now) })
			slices.SortStableFunc(m.Snapshots, func(a, b SnapshotMeta) int { return a.CreatedAt.Compare(b.CreatedAt) })
			const keep = 20
			if n := len(m.Snapshots) - keep; n > 0 {
				pruned = append(pruned, m.Snapshots[:n]...)
				m.Snapshots = m.Snapshots[n:]
			}
		}
		err = putObjectJSON(ctx, p.objects, manifestObject, m, tag)
		if !errors.Is(err, ErrRemoteConflict) {
			if err != nil {
				return SnapshotMeta{}, err
			}
			for _, s := range pruned {
				// The new history is already committed. A failed cleanup
				// leaves an unreferenced encrypted blob, not an invalid list.
				_ = p.objects.delete(ctx, "snapshots/"+s.ID+".json")
			}
			return meta, nil
		}
	}
	return SnapshotMeta{}, ErrRemoteConflict
}

func (p *objectProvider) GetSnapshot(ctx context.Context, id string) (SnapshotPayload, error) {
	if !validObjectID(id) {
		return SnapshotPayload{}, ErrRemoteNotFound
	}
	m, _, err := p.readManifest(ctx, false)
	if err != nil {
		return SnapshotPayload{}, err
	}
	for _, meta := range m.Snapshots {
		if meta.ID == id && meta.ExpiresAt.After(time.Now()) {
			payload, _, err := getObjectJSON[SnapshotPayload](ctx, p.objects, "snapshots/"+id+".json")
			if err != nil {
				return SnapshotPayload{}, err
			}
			if payload.Snapshot != meta {
				return SnapshotPayload{}, ErrInvalidRemote
			}
			return payload, nil
		}
	}
	return SnapshotPayload{}, ErrRemoteNotFound
}

func (p *objectProvider) DeleteSnapshot(ctx context.Context, id string) error {
	if !validObjectID(id) {
		return ErrRemoteNotFound
	}
	for range casAttempts {
		m, tag, err := p.readManifest(ctx, true)
		if err != nil {
			return err
		}
		n := len(m.Snapshots)
		m.Snapshots = slices.DeleteFunc(m.Snapshots, func(s SnapshotMeta) bool { return s.ID == id })
		if len(m.Snapshots) != n {
			err = putObjectJSON(ctx, p.objects, manifestObject, m, tag)
			if errors.Is(err, ErrRemoteConflict) {
				continue
			}
			if err != nil {
				return err
			}
		}
		return p.objects.delete(ctx, "snapshots/"+id+".json")
	}
	return ErrRemoteConflict
}
