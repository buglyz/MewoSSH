package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSyncCrypto(t *testing.T) {
	env, dek, recovery, err := CreateKeyEnvelope("correct-passphrase-fixture")
	must(t, err)
	defer clear(dek)
	if !strings.HasPrefix(recovery, "MEWO-") ||
		len(strings.ReplaceAll(recovery, "-", "")) != 44 {
		t.Fatal("expected a grouped 200-bit recovery key")
	}
	fromPass, err := UnlockWithPassphrase(env, "correct-passphrase-fixture")
	must(t, err)
	recoveryInput := strings.ToLower(strings.ReplaceAll(recovery, "-", ""))
	fromRecovery, err := UnlockWithRecoveryKey(env, " "+recoveryInput+" ")
	must(t, err)
	if !bytes.Equal(fromPass, dek) || !bytes.Equal(fromRecovery, dek) {
		t.Fatal("unlocked key differs from the original DEK")
	}
	clear(fromPass)
	clear(fromRecovery)
	if _, err := UnlockWithPassphrase(env, "wrong-passphrase-fixture"); !errors.Is(err, ErrUnlockFailed) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	otherRecovery, err := GenerateRecoveryKey()
	must(t, err)
	if _, err := UnlockWithRecoveryKey(env, otherRecovery); !errors.Is(err, ErrUnlockFailed) {
		t.Fatalf("wrong recovery key: %v", err)
	}
	bad := env
	bad.Argon2MemoryKiB = ^uint32(0)
	if _, err := UnlockWithPassphrase(bad, "wrong-passphrase-fixture"); !errors.Is(err, ErrBadEnvelope) {
		t.Fatalf("unbounded Argon2 parameters: %v", err)
	}

	plain := []byte(`{"hostname":"private-test.invalid","secret":"fixture-credential"}`)
	nonce, ct, hash, err := EncryptEntity(dek, "connection", "conn_abc", plain)
	must(t, err)
	nonce2, ct2, hash2, err := EncryptEntity(dek, "connection", "conn_abc", plain)
	must(t, err)
	nb, err := base64.StdEncoding.DecodeString(nonce)
	must(t, err)
	decodedHash, err := hex.DecodeString(hash)
	must(t, err)
	if len(nb) != 12 || len(decodedHash) != sha256.Size || nonce == nonce2 || ct == ct2 || hash != hash2 || hash == sha256Hex(plain) {
		t.Fatal("expected random GCM nonces with a stable keyed content hash")
	}
	opened, err := DecryptEntity(dek, "connection", "conn_abc", nonce, ct)
	if err != nil || !bytes.Equal(opened, plain) {
		t.Fatalf("record decryption failed: %v", err)
	}
	for _, tc := range []struct{ typ, id, nonce, ct string }{
		{"proxy", "conn_abc", nonce, ct},
		{"connection", "conn_other", nonce, ct},
		{"connection", "conn_abc", nonce[:4], ct},
		{"connection", "conn_abc", nonce2, ct},
	} {
		if _, err := DecryptEntity(dek, tc.typ, tc.id, tc.nonce, tc.ct); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("AAD/nonce mismatch passed: %v", err)
		}
	}
	b, err := base64.StdEncoding.DecodeString(ct)
	must(t, err)
	b[0] ^= 1
	if _, err := DecryptEntity(dek, "connection", "conn_abc", nonce, base64.StdEncoding.EncodeToString(b)); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("ciphertext tampering passed: %v", err)
	}
	if _, _, _, err := EncryptEntity(dek[:16], "connection", "conn_abc", plain); err == nil {
		t.Fatal("accepted a key shorter than 256 bits")
	}
	verifier, challenge, state, err := GeneratePKCE()
	must(t, err)
	digest := sha256.Sum256([]byte(verifier))
	if len(verifier) != 43 || len(state) != 43 || state == verifier ||
		challenge != base64.RawURLEncoding.EncodeToString(digest[:]) {
		t.Fatal("invalid PKCE S256 verifier, challenge or state")
	}
}

func TestMewoCloudV1WireContract(t *testing.T) {
	const (
		old        = "test-expired-token"
		next       = "test-replacement-token"
		oldRefresh = "test-refresh-token"
		now        = "2026-12-06T12:00:00Z"
	)
	var refreshes atomic.Int32
	var persisted atomic.Int32
	var wrongRequests atomic.Int32
	var meRequests atomic.Int32
	key := KeyEnvelope{KeyVersion: 1, KDF: "argon2id", SaltB64: "c2FsdA==", Argon2Time: 3, Argon2MemoryKiB: 65536, Argon2Threads: 4,
		WrappedDEKB64: "d3JhcA==", DEKNonceB64: "bm9uY2U=", RecoveryWrappedDEKB64: "d3JhcA==", RecoveryNonceB64: "bm9uY2U="}
	key.UpdatedAt, _ = time.Parse(time.RFC3339, now)
	wireKey, err := json.Marshal(key)
	must(t, err)
	user := fmt.Sprintf(`{"id":"usr_test","email":"local@example.test","display_name":"Test","created_at":%q}`, now)
	session := func(token, refresh string) string {
		return fmt.Sprintf(`{"access_token":%q,"refresh_token":%q,"expires_in_sec":300,"device_id":"dev_test","user":%s}`, token, refresh, user)
	}
	wireRecord := `{"entity_type":"connection","entity_id":"opaque_1","rev":8,"deleted":false,"updated_at_ms":1796550000000,"device_id":"dev_test","nonce_b64":"bm9uY2U=","ciphertext_b64":"Y3Q=","content_hash":"hash"}`
	meta := fmt.Sprintf(`{"id":"snap_test","label":"opaque","server_rev":9,"size_bytes":2,"entity_count":1,"device_id":"dev_test","created_at":%q,"expires_at":"2027-01-05T12:00:00Z"}`, now)
	type endpoint struct {
		body, reply string
		status      int
		auth        bool
	}
	routes := map[string]endpoint{
		"POST /auth/register":         {`{"email":"local@example.test","password":"login-fixture","display_name":"Test","device_name":"local-device","os":"windows","remember_me":true}`, strings.TrimSuffix(session(old, oldRefresh), "}") + `,"remember_me":true,"session_expires_at":"2027-01-05T12:00:00Z"}`, 201, false},
		"POST /auth/login":            {`{"email":"local@example.test","password":"login-fixture","device_name":"local-device","os":"windows","remember_me":true}`, session(old, oldRefresh), 200, false},
		"POST /auth/desktop/exchange": {`{"code":"one-time","code_verifier":"verifier","device_name":"local-device","os":"windows"}`, session(old, oldRefresh), 200, false},
		"POST /auth/refresh":          {`{"refresh_token":"test-refresh-token"}`, session(next, "rotated-fixture"), 200, false},
		"POST /auth/logout":           {"", "", 204, true},
		"GET /auth/me":                {"", `{"device_id":"dev_test","user":` + user + `}`, 200, true},
		"GET /devices":                {"", fmt.Sprintf(`{"devices":[{"id":"dev_remote","name":"Other","os":"darwin","last_seen_at":%q,"created_at":%q,"current":false}]}`, now, now), 200, true},
		"DELETE /devices/dev_remote":  {"", "", 204, true},
		"GET /vault/key-envelope":     {"", `{"envelope":` + string(wireKey) + `}`, 200, true},
		"GET /sync/status":            {"", fmt.Sprintf(`{"server_rev":9,"updated_at":%q,"updated_by_device_id":"dev_remote","updated_by_device_name":"Other","record_count":24,"snapshot_count":3,"latest_snapshot_id":"snap_test","latest_snapshot_rev":9,"latest_snapshot_label":"opaque","latest_snapshot_at":%q,"has_newer_version":true}`, now, now), 200, true},
		"PUT /vault/key-envelope":     {`{"expected_version":0,"envelope":` + string(wireKey) + `}`, `{"envelope":` + string(wireKey) + `}`, 200, true},
		"POST /sync/pull":             {`{"since_rev":3,"limit":200}`, `{"server_rev":8,"has_more":false,"records":[` + wireRecord + `]}`, 200, true},
		"POST /sync/push": {`{"records":[{"entity_type":"connection","entity_id":"opaque_1","base_rev":3,"deleted":false,"updated_at_ms":1796550000000,"nonce_b64":"bm9uY2U=","ciphertext_b64":"Y3Q=","content_hash":"hash"}]}`,
			`{"server_rev":8,"accepted":[],"conflicts":[{"entity_type":"connection","entity_id":"opaque_1","client_base_rev":3,"server_record":` + wireRecord + `}]}`, 200, true},
		"GET /snapshots":              {"", `{"snapshots":[` + meta + `]}`, 200, true},
		"POST /snapshots":             {`{"label":"opaque","server_rev":9,"entity_count":1,"nonce_b64":"bm9uY2U=","ciphertext_b64":"Y3Q=","auto_prune":true}`, `{"snapshot":` + meta + `}`, 201, true},
		"GET /snapshots/snap_test":    {"", `{"snapshot":` + meta + `,"nonce_b64":"bm9uY2U=","ciphertext_b64":"Y3Q="}`, 200, true},
		"DELETE /snapshots/snap_test": {"", "", 204, true},
		"GET /sync/events": {"", ": keepalive\n\nevent: unrelated\ndata: {}\n\nevent: sync_changed\ndata: {\"server_rev\":9,\ndata: \"origin_device_id\":\"dev_remote\"}\n\n" +
			"event: sync_changed\ndata: {\"server_rev\":0,\"snapshot_id\":\"snap_test\",\"event_type\":\"snapshot_created\",\"updated_at\":\"" + now + "\",\"future_field\":true}\n\n", 200, true},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, ok := strings.CutPrefix(r.URL.Path, "/nested/api/v1")
		want, exists := routes[r.Method+" "+route]
		if !ok || !exists {
			wrongRequests.Add(1)
			http.NotFound(w, r)
			return
		}
		if (route == "/sync/status" && r.URL.RawQuery != "client_rev=8") || (route != "/sync/status" && r.URL.RawQuery != "") {
			wrongRequests.Add(1)
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		if route == "/auth/me" && r.Header.Get("Authorization") == "Bearer "+old {
			meRequests.Add(1)
			http.Error(w, `{"error":{"code":"expired","message":"`+old+`"}}`, http.StatusUnauthorized)
			return
		}
		token := r.Header.Get("Authorization")
		if want.auth && token != "Bearer "+next || !want.auth && token != "" {
			wrongRequests.Add(1)
			http.Error(w, "wrong auth", http.StatusUnauthorized)
			return
		}
		var gotJSON, wantJSON any
		b, readErr := io.ReadAll(r.Body)
		if readErr != nil || (want.body != "" && (r.Header.Get("Content-Type") != "application/json" ||
			json.Unmarshal(b, &gotJSON) != nil || json.Unmarshal([]byte(want.body), &wantJSON) != nil || !reflect.DeepEqual(gotJSON, wantJSON))) ||
			(want.body == "" && len(b) != 0) {
			wrongRequests.Add(1)
			http.Error(w, "bad JSON request", http.StatusBadRequest)
			return
		}
		if route == "/auth/refresh" {
			refreshes.Add(1)
		}
		if route == "/sync/events" {
			if r.Header.Get("Accept") != "text/event-stream" {
				wrongRequests.Add(1)
			}
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(want.status)
		_, _ = io.WriteString(w, want.reply)
	}))
	t.Cleanup(srv.Close)

	p, err := NewMewoCloudProvider(srv.URL+"/nested/api/v1/", srv.Client())
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := p.Register(ctx, "local@example.test", "login-fixture", "Test", "local-device", "windows")
	if err != nil || s.DeviceID != "dev_test" || s.User.Email != "local@example.test" || s.ExpiresInSec != 300 {
		t.Fatalf("register response: %v", err)
	}
	if s.RememberMe == nil || !*s.RememberMe || s.SessionExpiresAt == nil || s.SessionExpiresAt.Format(time.RFC3339) != "2027-01-05T12:00:00Z" {
		t.Fatal("register lost remembered-session metadata")
	}
	_, err = p.Login(ctx, "local@example.test", "login-fixture", "local-device", "windows")
	must(t, err)
	_, err = p.ExchangeDesktopCode(ctx, "one-time", "verifier", "local-device", "windows")
	must(t, err)
	p.SetRefreshCallback(func(_ context.Context, s AuthSession) error {
		if s.RefreshToken != "rotated-fixture" {
			return errors.New("expected rotated refresh token")
		}
		persisted.Add(1)
		return nil
	})
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := p.Me(ctx)
			if err != nil || info.DeviceID != "dev_test" || info.User.ID != "usr_test" {
				t.Errorf("authenticated request after 401: %v", err)
			}
		}()
	}
	wg.Wait()
	if refreshes.Load() != 1 || persisted.Load() != 1 || meRequests.Load() == 0 || p.Session().AccessToken != next {
		t.Fatal("automatic refresh did not coalesce or persist the new session")
	}
	if _, err := p.Refresh(ctx, oldRefresh); err != nil || refreshes.Load() != 2 {
		t.Fatalf("explicit refresh: %v", err)
	}
	devices, err := p.ListDevices(ctx)
	if err != nil || len(devices) != 1 || devices[0].ID != "dev_remote" || devices[0].LastSeenAt.IsZero() {
		t.Fatalf("list devices: %v", err)
	}
	must(t, p.RevokeDevice(ctx, "dev_remote"))
	got, err := p.PutKeyEnvelope(ctx, key, 0)
	if err != nil || got != key {
		t.Fatalf("put envelope: %v", err)
	}
	got, err = p.GetKeyEnvelope(ctx)
	if err != nil || got != key {
		t.Fatalf("get envelope: %v", err)
	}
	delta, err := p.Pull(ctx, 3, 200)
	if err != nil || delta.HasMore || delta.ServerRev != 8 || len(delta.Records) != 1 || delta.Records[0].Rev != 8 {
		t.Fatalf("pull: %v", err)
	}
	r := delta.Records[0]
	result, err := p.Push(ctx, []PushRecord{{EntityType: r.EntityType, EntityID: r.EntityID, BaseRev: 3,
		UpdatedAtMS: r.UpdatedAtMS, NonceB64: r.NonceB64, CiphertextB64: r.CiphertextB64, ContentHash: r.ContentHash}})
	if err != nil || len(result.Conflicts) != 1 || result.Conflicts[0].ServerRecord == nil || *result.Conflicts[0].ServerRecord != r {
		t.Fatalf("push conflict: %v", err)
	}
	status, err := p.GetSyncStatus(ctx, 8)
	if err != nil || status.ServerRev != 9 || status.UpdatedAt == nil || !status.UpdatedAt.Equal(key.UpdatedAt) ||
		status.UpdatedByDeviceID != "dev_remote" || status.UpdatedByDeviceName != "Other" ||
		status.RecordCount != 24 || status.SnapshotCount != 3 || status.LatestSnapshotID != "snap_test" ||
		status.LatestSnapshotRev != 9 || status.LatestSnapshotLabel != "opaque" || status.LatestSnapshotAt == nil ||
		!status.LatestSnapshotAt.Equal(key.UpdatedAt) || !status.HasNewerVersion {
		t.Fatalf("sync status: %+v, %v", status, err)
	}
	snapshot, err := p.CreateSnapshot(ctx, CreateSnapshotRequest{Label: "opaque", ServerRev: 9, EntityCount: 1, NonceB64: "bm9uY2U=", CiphertextB64: "Y3Q=", AutoPrune: true})
	if err != nil || snapshot.ID != "snap_test" {
		t.Fatalf("create snapshot: %v", err)
	}
	snapshots, err := p.ListSnapshots(ctx)
	if err != nil || len(snapshots) != 1 || snapshots[0] != snapshot {
		t.Fatalf("list snapshots: %v", err)
	}
	body, err := p.GetSnapshot(ctx, snapshot.ID)
	if err != nil || body.Snapshot != snapshot || body.CiphertextB64 != "Y3Q=" {
		t.Fatalf("get snapshot: %v", err)
	}
	must(t, p.DeleteSnapshot(ctx, snapshot.ID))
	updates, err := p.SubscribeEvents(ctx)
	must(t, err)
	select {
	case got := <-updates:
		if got != (SyncEvent{ServerRev: 9, OriginDeviceID: "dev_remote"}) {
			t.Fatalf("unexpected SSE payload: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case got := <-updates:
		if got.ServerRev != 0 || got.SnapshotID != "snap_test" || got.EventType != "snapshot_created" || got.UpdatedAt == nil || !got.UpdatedAt.Equal(key.UpdatedAt) {
			t.Fatalf("unexpected snapshot event: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, open := <-updates; open {
		t.Fatal("SSE channel did not close when server disconnected")
	}
	must(t, p.Logout(ctx))
	if p.Session() != (AuthSession{}) || wrongRequests.Load() != 0 {
		t.Fatal("logout left a session or mock observed a wire contract violation")
	}
}

type testRoundTripper func(*http.Request) (*http.Response, error)

func (fn testRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSyncTransportDoesNotExposeCredentials(t *testing.T) {
	const secret = "fixture-sensitive-error-data"
	ctx := t.Context()
	failed := &http.Client{Transport: testRoundTripper(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("%s leaked in transport for %s", secret, r.URL)
	})}
	p, err := NewWebDAVProvider(WebDAVConfig{Endpoint: "http://dav.example.test", Username: "webdav-test", Password: secret}, "", failed)
	must(t, err)
	if _, err := p.GetKeyEnvelope(ctx); err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "dav.example.test") {
		t.Fatal("raw transport details escaped into a WebDAV error")
	}
	var follow, login atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		follow.Add(1)
		http.Error(w, secret, http.StatusBadRequest)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login.Add(1)
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = io.WriteString(w, secret)
	}))
	defer server.Close()
	cloud, err := NewMewoCloudProvider(server.URL, server.Client())
	must(t, err)
	if _, err := cloud.Login(ctx, "mock@example.test", secret, "device", "windows"); err == nil ||
		strings.Contains(err.Error(), secret) || follow.Load() != 0 || login.Load() != 1 {
		t.Fatal("credentials exposed by a redirected login")
	}
	cfg := SyncConfig{Backend: BackendS3, S3: S3Config{SecretKey: secret, SessionToken: secret},
		WebDAV: WebDAVConfig{Password: secret, BearerToken: secret}}
	wire, err := json.Marshal(cfg)
	must(t, err)
	if bytes.Contains(wire, []byte(secret)) {
		t.Fatal("runtime provider credentials escaped into preferences")
	}
}

func TestS3SigV4AWSReference(t *testing.T) {
	// AWS's published GET /test.txt example, including its Range header.
	req, err := http.NewRequest(http.MethodGet, "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	must(t, err)
	req.Header.Set("Range", "bytes=0-9")
	signV4(req, S3Config{Region: "us-east-1", AccessKeyID: "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}, nil, time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date," +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if req.Header.Get("Authorization") != want {
		t.Fatal("SigV4 signature does not match the AWS known-answer vector")
	}
}

type testObject struct {
	body []byte
	tag  string
}

type objectMock struct {
	mu          sync.Mutex
	objects     map[string]testObject
	collections map[string]bool
	beforeCAS   func(context.Context, string)
	generation  int
	conflict    atomic.Int32
	weakTags    atomic.Bool
}

func (m *objectMock) handler(webDAV bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key := r.URL.Path
		if webDAV {
			user, pass, basic := r.BasicAuth()
			if (!basic || user != "dav-user" || pass != "dav-password-fixture") &&
				r.Header.Get("Authorization") != "Bearer dav-bearer-fixture" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		} else {
			stamp, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
			if err != nil || r.Header.Get("X-Amz-Content-Sha256") != sha256Hex(b) ||
				r.Header.Get("X-Amz-Security-Token") != "temporary-s3-token" ||
				!strings.Contains(r.URL.EscapedPath(), "test%2B%20prefix") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			cfg := testS3Config()
			check := r.Clone(r.Context())
			signV4(check, cfg, b, stamp)
			if check.Header.Get("Authorization") != r.Header.Get("Authorization") ||
				(!strings.HasPrefix(key, "/api/test-bucket/") && !strings.HasPrefix(r.Host, "test-bucket.")) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPut && strings.HasSuffix(key, "/manifest.json") && r.Header.Get("If-Match") != "" {
			m.mu.Lock()
			gate := m.beforeCAS
			m.mu.Unlock()
			if gate != nil {
				gate(r.Context(), r.Header.Get("If-Match"))
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		old, exists := m.objects[key]
		switch r.Method {
		case "MKCOL":
			if !webDAV {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			dir := strings.TrimSuffix(key, "/")
			if m.collections[dir] {
				w.WriteHeader(http.StatusMethodNotAllowed)
			} else if !m.collections[path.Dir(dir)] {
				w.WriteHeader(http.StatusConflict)
			} else {
				m.collections[dir] = true
				w.WriteHeader(http.StatusCreated)
			}
		case http.MethodGet:
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			tag := old.tag
			if m.weakTags.Load() {
				tag = "W/" + tag
			}
			w.Header().Set("ETag", tag)
			_, _ = w.Write(old.body)
		case http.MethodPut:
			if webDAV && !m.collections[path.Dir(key)] {
				w.WriteHeader(http.StatusConflict)
				return
			}
			tag, create := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
			if (tag == "") == (create == "") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if tag != "" && (!exists || tag != old.tag) || create == "*" && exists {
				m.conflict.Add(1)
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			m.generation++
			m.objects[key] = testObject{body: b, tag: fmt.Sprintf("\"v%d\"", m.generation)}
			if webDAV {
				w.WriteHeader(http.StatusCreated)
			} else {
				w.WriteHeader(http.StatusOK)
			}
		case http.MethodDelete:
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(m.objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func testS3Config() S3Config {
	return S3Config{Region: "us-east-1", Bucket: "test-bucket", Prefix: "test+ prefix",
		PathStyle: true, AccessKeyID: "testing-access-id", SecretKey: "s3-signing-fixture", SessionToken: "temporary-s3-token"}
}

func testObjectProvider(t *testing.T, mode BackendMode) (func(string) RemoteProvider, *objectMock) {
	t.Helper()
	m := &objectMock{objects: make(map[string]testObject), collections: map[string]bool{"/dav": true}}
	server := httptest.NewServer(m.handler(mode == BackendWebDAV))
	t.Cleanup(server.Close)
	return func(deviceID string) RemoteProvider {
		t.Helper()
		if mode == BackendS3 {
			cfg := testS3Config()
			cfg.Endpoint = server.URL + "/api"
			p, err := NewS3Provider(cfg, deviceID, server.Client())
			must(t, err)
			return p
		}
		cfg := WebDAVConfig{Endpoint: server.URL + "/dav", Prefix: "test/client sync", Username: "dav-user", Password: "dav-password-fixture"}
		if deviceID == "bearer" {
			cfg.BearerToken = "dav-bearer-fixture"
		}
		p, err := NewWebDAVProvider(cfg, deviceID, server.Client())
		must(t, err)
		return p
	}, m
}

func TestS3VirtualHostedStyle(t *testing.T) {
	m := &objectMock{objects: make(map[string]testObject)}
	server := httptest.NewServer(m.handler(false))
	defer server.Close()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if !strings.HasPrefix(address, "test-bucket.") {
			return nil, errors.New("expected virtual-hosted bucket address")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	defer transport.CloseIdleConnections()
	cfg := testS3Config()
	cfg.Endpoint, cfg.PathStyle = server.URL+"/api", false
	p, err := NewS3Provider(cfg, "s3-virtual", &http.Client{Transport: transport})
	must(t, err)
	if _, err := p.GetKeyEnvelope(t.Context()); !errors.Is(err, ErrRemoteNotFound) {
		t.Fatalf("virtual-host style route/signature: %v", err)
	}
	_, err = p.PutKeyEnvelope(t.Context(), KeyEnvelope{KeyVersion: 1}, 0)
	must(t, err)
	if _, err := p.GetKeyEnvelope(t.Context()); err != nil {
		t.Fatalf("read from virtual-hosted bucket: %v", err)
	}
}

func TestObjectProviderRoundTripAndManifestCAS(t *testing.T) {
	for _, mode := range []BackendMode{BackendS3, BackendWebDAV} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			newProvider, server := testObjectProvider(t, mode)
			a, b := newProvider("first"), newProvider("bearer")
			if _, err := a.GetKeyEnvelope(ctx); !errors.Is(err, ErrRemoteNotFound) {
				t.Fatalf("fresh envelope: %v", err)
			}
			env, dek, _, err := CreateKeyEnvelope("object-password-fixture")
			must(t, err)
			defer clear(dek)
			saved, err := a.PutKeyEnvelope(ctx, env, 0)
			must(t, err)
			got, err := b.GetKeyEnvelope(ctx)
			if err != nil || got != saved {
				t.Fatalf("remote envelope round-trip: %v", err)
			}
			if _, err := b.PutKeyEnvelope(ctx, env, 0); !errors.Is(err, ErrRemoteConflict) {
				t.Fatalf("stale envelope create was accepted: %v", err)
			}
			// Test the wire transport, independent of the engine's entity encoder.
			put := func(body string, rev int64) PushRecord {
				t.Helper()
				n, ct, h, err := EncryptEntity(dek, "connection", "opaque1", []byte(body))
				must(t, err)
				return PushRecord{EntityType: "connection", EntityID: "opaque1", BaseRev: rev,
					NonceB64: n, CiphertextB64: ct, ContentHash: h, UpdatedAtMS: 1796550000000}
			}
			out, err := a.Push(ctx, []PushRecord{put("initial-credential", 0)})
			if err != nil || len(out.Accepted) != 1 || out.Accepted[0].NewRev != 1 {
				t.Fatalf("initial push: %v", err)
			}
			release := make(chan struct{})
			var waiting atomic.Int32
			server.mu.Lock()
			server.beforeCAS = func(ctx context.Context, _ string) {
				if waiting.Add(1) == 2 {
					close(release)
				}
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			server.mu.Unlock()
			type result struct {
				out PushResponse
				err error
			}
			results := make(chan result, 2)
			for i, p := range []RemoteProvider{a, b} {
				rec := put(fmt.Sprintf("winner-or-loser-%d", i), 1)
				go func() {
					out, err := p.Push(ctx, []PushRecord{rec})
					results <- result{out, err}
				}()
			}
			var accepted, conflicts, rejected int
			for range 2 {
				r := <-results
				must(t, r.err)
				accepted += len(r.out.Accepted)
				conflicts += len(r.out.Conflicts)
				for _, c := range r.out.Conflicts {
					if c.ServerRecord == nil || c.ServerRecord.Rev != 2 || c.ClientBaseRev != 1 {
						t.Fatal("CAS conflict did not return the committed head")
					}
				}
			}
			rejected = int(server.conflict.Load())
			if waiting.Load() != 2 || accepted != 1 || conflicts != 1 || rejected != 1 {
				t.Fatalf("CAS should allow one winning manifest: accepted=%d conflict=%d HTTP 412=%d", accepted, conflicts, rejected)
			}
			delta, err := b.Pull(ctx, 0, 1)
			if err != nil || len(delta.Records) != 1 || delta.HasMore || delta.ServerRev != 2 {
				t.Fatalf("pull last committed record: %v", err)
			}
			r := delta.Records[0]
			cleartext, err := DecryptEntity(dek, r.EntityType, r.EntityID, r.NonceB64, r.CiphertextB64)
			if err != nil || !strings.HasPrefix(string(cleartext), "winner-or-loser-") || r.DeviceID == "" {
				t.Fatalf("invalid committed ciphertext or origin device: %v", err)
			}
			server.weakTags.Store(true)
			if _, err := a.Push(ctx, []PushRecord{put("weak-writer", 2)}); !errors.Is(err, ErrNoStrongETag) {
				t.Fatalf("provider allowed an unsafe overwrite with a weak tag: %v", err)
			}
			server.weakTags.Store(false)

			n, c, _, err := EncryptEntity(dek, "snapshot", "wire-fixture", []byte("snapshot-test-data"))
			must(t, err)
			meta, err := a.CreateSnapshot(ctx, CreateSnapshotRequest{Label: "opaque", ServerRev: 2, EntityCount: 1, NonceB64: n, CiphertextB64: c})
			must(t, err)
			snaps, err := b.ListSnapshots(ctx)
			if err != nil || len(snaps) != 1 || snaps[0] != meta {
				t.Fatalf("snapshot list: %v", err)
			}
			payload, err := b.GetSnapshot(ctx, meta.ID)
			if err != nil || payload.CiphertextB64 != c || payload.NonceB64 != n {
				t.Fatalf("snapshot payload: %v", err)
			}
			must(t, a.DeleteSnapshot(ctx, meta.ID))
			if _, err := b.GetSnapshot(ctx, meta.ID); !errors.Is(err, ErrRemoteNotFound) {
				t.Fatalf("deleted snapshot still visible: %v", err)
			}
		})
	}
}

func engineStore(t *testing.T) (*storage.Store, *vault.EnvelopeVault) {
	t.Helper()
	dir := t.TempDir()
	s, err := storage.Open(t.Context(), filepath.Join(dir, "data.db"))
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	v := vault.New()
	meta, err := v.InitDeviceMode(dir)
	must(t, err)
	must(t, s.SaveVaultMeta(t.Context(), meta))
	t.Cleanup(v.Lock)
	return s, v
}

func syncConn(t *testing.T, s *storage.Store, id string) (core.Connection, bool) {
	t.Helper()
	all, err := s.ListConnections(t.Context())
	must(t, err)
	for _, c := range all {
		if c.ID == id {
			return c, true
		}
	}
	return core.Connection{}, false
}

func renameConn(t *testing.T, s *storage.Store, id, name string) {
	t.Helper()
	c, found := syncConn(t, s, id)
	if !found {
		t.Fatal("connection not found for local edit")
	}
	c.Name = name
	_, err := s.SaveConnection(t.Context(), c)
	must(t, err)
}

func oneConflict(t *testing.T, e *Engine, typ string) storage.SyncConflict {
	t.Helper()
	rows, err := e.ListConflicts(t.Context())
	must(t, err)
	if len(rows) != 1 || rows[0].EntityType != typ {
		t.Fatalf("expected exactly one %s conflict, got %d", typ, len(rows))
	}
	return rows[0]
}

func TestEngineTwoDevicesConflictsAndTombstones(t *testing.T) {
	ctx := t.Context()
	newProvider, remote := testObjectProvider(t, BackendS3)
	ra, rb := newProvider("device_a"), newProvider("device_b")
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendS3}
	a, b := NewEngine(as, av, cfg, ra), NewEngine(bs, bv, cfg, rb)
	const (
		addr     = "hidden-ssh.private.test"
		ip       = "192.0.2.120"
		user     = "sensitive-ssh-user"
		connID   = user + "@" + addr + ":22"
		knownID  = addr + ":22"
		password = "protected-ssh-password"
		private  = "protected-private-key"
		otp      = "protected-totp-seed"
		apiKey   = "protected-ai-key"
	)
	f, err := as.SaveFolder(ctx, core.Folder{ID: "fld_shared", Name: "Shared"})
	must(t, err)
	key, err := as.CreateSSHKey(ctx, av, core.SSHKeyRecord{Name: "Private"}, []byte(private), nil)
	must(t, err)
	c, err := as.SaveConnectionWithCredentials(ctx, av, core.Connection{ID: connID, Name: "Origin",
		Host: ip, Username: user, FolderID: f.ID, KeyID: key.ID, JumpChain: []string{"ext@" + addr}}, []byte(password), []byte(otp))
	must(t, err)
	snippet, err := as.SaveSnippet(ctx, core.Snippet{ID: "favorite-command", Title: "Daily check", Template: "uptime", Favorite: true})
	must(t, err)
	_, err = as.PutSecret(ctx, av, "ai_secret", core.SecretAIAPIKey, []byte(apiKey))
	must(t, err)
	_, err = as.PutSecret(ctx, av, "vault-local-token", core.SecretSyncRefreshToken, []byte("local-only-refresh-token"))
	must(t, err)
	must(t, as.UpsertKnownHost(ctx, core.KnownHostRecord{HostPort: knownID, FingerprintSHA256: "test-host-fingerprint", KeyType: "ssh-ed25519"}))
	recovery, err := a.Initialize(ctx, "sync-only-passphrase-fixture")
	must(t, err)
	must(t, a.SyncOnce(ctx))
	if err := b.SyncOnce(ctx); !errors.Is(err, ErrSyncKeyLocked) {
		t.Fatalf("unpaired device did not require an unlock: %v", err)
	}
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))
	checkFavorite := func(store *storage.Store, want bool) {
		t.Helper()
		snippets, err := store.ListSnippets(ctx)
		must(t, err)
		if !slices.ContainsFunc(snippets, func(s core.Snippet) bool {
			return s.ID == snippet.ID && s.Favorite == want && s.Title == snippet.Title && s.Template == snippet.Template
		}) {
			t.Fatalf("snippet favorite=%t did not round-trip", want)
		}
	}
	checkFavorite(bs, true)
	must(t, bs.SetSnippetFavorite(ctx, snippet.ID, false))
	must(t, b.SyncOnce(ctx))
	must(t, a.SyncOnce(ctx))
	checkFavorite(as, false)
	onB, ok := syncConn(t, bs, c.ID)
	if !ok || onB.Host != ip || onB.Username != user || onB.KeyID != key.ID || onB.FolderID != f.ID {
		t.Fatal("connection and references did not arrive on device B")
	}
	gotPassword, err := bs.GetSecret(ctx, bv, c.CredentialSecretID, core.SecretPassword)
	if err != nil || string(gotPassword) != password {
		t.Fatalf("sync did not re-wrap password on device B: %v", err)
	}
	if _, err := bs.GetSecret(ctx, bv, "vault-local-token", core.SecretSyncRefreshToken); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("local sync token crossed to the second device")
	}
	if _, found, err := bs.GetKnownHost(ctx, knownID); err != nil || !found {
		t.Fatalf("known host missing on the second device: %v", err)
	}

	// Simulate a new process reopening its device Vault, without entering the
	// Sync Passphrase or retaining the original Engine's in-memory key.
	bv.Lock()
	meta, haveVault, err := bs.LoadVaultMeta(ctx)
	must(t, err)
	if !haveVault {
		t.Fatal("local Vault meta missing")
	}
	bv = vault.New()
	t.Cleanup(bv.Lock)
	must(t, bv.UnlockWithDevice(meta, filepath.Dir(bs.Path())))
	b = NewEngine(bs, bv, cfg, rb)
	must(t, b.SyncOnce(ctx))

	renameConn(t, as, c.ID, "A edit")
	renameConn(t, bs, c.ID, "B edit")
	must(t, a.SyncOnce(ctx))
	must(t, b.SyncOnce(ctx))
	conf := oneConflict(t, b, "connection")
	if !strings.Contains(conf.LocalJSON, "B edit") || !strings.Contains(conf.RemoteJSON, "A edit") {
		t.Fatal("conflict preview lost one side")
	}
	if err := b.Detach(ctx); !errors.Is(err, ErrPendingConflicts) {
		t.Fatalf("detach discarded a pending conflict: %v", err)
	}
	must(t, b.ResolveConflict(ctx, conf.ID, ResolveKeepBoth))
	must(t, b.SyncOnce(ctx))
	must(t, a.SyncOnce(ctx))
	all, err := as.ListConnections(ctx)
	must(t, err)
	var copyID string
	for _, conn := range all {
		if conn.Name == "B edit" && conn.ID != c.ID {
			copyID = conn.ID
		}
	}
	if len(all) != 2 || copyID == "" {
		t.Fatal("Keep Both did not sync a new entity ID")
	}
	if original, _ := syncConn(t, as, c.ID); original.Name != "A edit" {
		t.Fatal("Keep Both overwrote the remote version under the original ID")
	}

	renameConn(t, as, c.ID, "next A edit")
	renameConn(t, bs, c.ID, "keep B edit")
	must(t, a.SyncOnce(ctx))
	must(t, b.SyncOnce(ctx))
	conf = oneConflict(t, b, "connection")
	must(t, b.ResolveConflict(ctx, conf.ID, ResolveKeepLocal))
	must(t, b.SyncOnce(ctx))
	must(t, a.SyncOnce(ctx))
	if got, _ := syncConn(t, as, c.ID); got.Name != "keep B edit" {
		t.Fatal("Keep Local did not push at the new common revision")
	}

	_, err = as.PutSecret(ctx, av, c.CredentialSecretID, core.SecretPassword, []byte("secret-A-wins"))
	must(t, err)
	_, err = bs.PutSecret(ctx, bv, c.CredentialSecretID, core.SecretPassword, []byte("secret-B-other"))
	must(t, err)
	must(t, a.SyncOnce(ctx))
	must(t, b.SyncOnce(ctx))
	conf = oneConflict(t, b, "secret")
	rawConflicts, err := bs.ListSyncConflicts(ctx)
	must(t, err)
	if len(rawConflicts) != 1 || !strings.Contains(conf.RemoteJSON, "password") {
		t.Fatal("missing credential conflict")
	}
	for _, sensitive := range []string{"secret-A-wins", "secret-B-other", base64.StdEncoding.EncodeToString([]byte("secret-A-wins")), base64.StdEncoding.EncodeToString([]byte("secret-B-other"))} {
		if strings.Contains(rawConflicts[0].LocalJSON+rawConflicts[0].RemoteJSON+conf.LocalJSON+conf.RemoteJSON, sensitive) {
			t.Fatal("password exposed by conflict storage or preview")
		}
	}
	must(t, b.ResolveConflict(ctx, conf.ID, ResolveUseRemote))
	gotPassword, err = bs.GetSecret(ctx, bv, c.CredentialSecretID, core.SecretPassword)
	if err != nil || string(gotPassword) != "secret-A-wins" {
		t.Fatalf("Use Remote did not re-encrypt the winning credential: %v", err)
	}

	label := "before delete: " + addr
	snap, err := b.CreateSnapshot(ctx, label)
	must(t, err)
	snapshots, err := a.ListSnapshots(ctx)
	if err != nil || len(snapshots) != 1 || snapshots[0].Label != label || snapshots[0].ID != snap.ID {
		t.Fatalf("encrypted snapshot label round trip: %v", err)
	}

	// Soft delete (connections) and hard deletes in the legacy repositories
	// both propagate. The latter use the durable per-record baseline.
	must(t, as.DeleteConnection(ctx, c.ID))
	must(t, as.DeleteFolder(ctx, f.ID))
	must(t, as.DeleteKnownHost(ctx, knownID))
	must(t, as.DeleteSecret(ctx, "ai_secret", core.SecretAIAPIKey))
	must(t, a.SyncOnce(ctx))
	must(t, b.SyncOnce(ctx))
	if _, found := syncConn(t, bs, c.ID); found {
		t.Fatal("connection tombstone was not applied")
	}
	if _, found := syncConn(t, bs, copyID); !found {
		t.Fatal("deleting the original affected the conflict copy")
	}
	folders, err := bs.ListFolders(ctx)
	if err != nil || len(folders) != 0 {
		t.Fatalf("hard-deleted folder still present: %v", err)
	}
	if _, found, err := bs.GetKnownHost(ctx, knownID); err != nil || found {
		t.Fatalf("hard-deleted known host still present: %v", err)
	}
	if _, err := bs.GetSecret(ctx, bv, "ai_secret", core.SecretAIAPIKey); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("hard-deleted credential still present")
	}
	after, err := bs.SaveSnippet(ctx, core.Snippet{ID: "after_capture", Title: "Keep new", Template: "whoami"})
	must(t, err)
	must(t, b.RestoreSnapshot(ctx, snap.ID))
	if _, found := syncConn(t, as, c.ID); found {
		t.Fatal("local snapshot restore unexpectedly changed the remote")
	}
	must(t, b.SyncOnce(ctx))
	must(t, a.SyncOnce(ctx))
	if conn, found := syncConn(t, as, c.ID); !found || conn.FolderID != f.ID {
		t.Fatal("snapshot did not revive the connection and folder")
	}
	snippets, err := bs.ListSnippets(ctx)
	must(t, err)
	if !slices.ContainsFunc(snippets, func(s core.Snippet) bool { return s.ID == after.ID }) {
		t.Fatal("snapshot merge removed an item created after capture")
	}

	start, err := as.LoadSyncState(ctx)
	must(t, err)
	must(t, a.SyncOnce(ctx))
	end, err := as.LoadSyncState(ctx)
	must(t, err)
	if start.ServerRev != end.ServerRev || end.LastError != "" || end.LastSyncAt == 0 {
		t.Fatal("an unchanged sync wrote back applied data or failed to record success")
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	for name, obj := range remote.objects {
		for _, plain := range []string{addr, ip, user, password, private, otp, apiKey, "local-only-refresh-token",
			"sync-only-passphrase-fixture", recovery, base64.StdEncoding.EncodeToString([]byte(password))} {
			if strings.Contains(name, plain) || bytes.Contains(obj.body, []byte(plain)) {
				t.Fatal("private fixture data found in the remote object namespace")
			}
		}
	}
}

type wrappedProvider struct {
	RemoteProvider
	beforePush func() error
	pullLimit  int
}

func (p *wrappedProvider) Push(ctx context.Context, records []PushRecord) (PushResponse, error) {
	if p.beforePush != nil {
		if err := p.beforePush(); err != nil {
			return PushResponse{}, err
		}
	}
	return p.RemoteProvider.Push(ctx, records)
}

func (p *wrappedProvider) Pull(ctx context.Context, sinceRev int64, limit int) (PullResponse, error) {
	if p.pullLimit > 0 {
		limit = p.pullLimit
	}
	return p.RemoteProvider.Pull(ctx, sinceRev, limit)
}

func TestEngineOptimisticPushConflictKeepsPullCursor(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendWebDAV)
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendWebDAV}
	remoteA := &wrappedProvider{RemoteProvider: newProvider("device_a")}
	a, b := NewEngine(as, av, cfg, remoteA), NewEngine(bs, bv, cfg, newProvider("bearer"))
	c, err := as.SaveConnection(ctx, core.Connection{Host: "fixture.local", Name: "Before"})
	must(t, err)
	recovery, err := a.Initialize(ctx, "sync-test-credential")
	must(t, err)
	must(t, a.SyncOnce(ctx))
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))
	state, err := as.LoadSyncState(ctx)
	must(t, err)
	renameConn(t, as, c.ID, "A stale update")
	renameConn(t, bs, c.ID, "B concurrent head")
	_, err = bs.SaveSnippet(ctx, core.Snippet{ID: "concurrent_remote", Title: "Unseen", Template: "uptime"})
	must(t, err)
	_, err = as.SaveSnippet(ctx, core.Snippet{ID: "accepted_local", Title: "Also pushed", Template: "ls"})
	must(t, err)
	remoteA.beforePush = func() error {
		remoteA.beforePush = nil
		return b.SyncOnce(ctx) // released after A's pull, before its optimistic push
	}
	must(t, a.SyncOnce(ctx))
	conf := oneConflict(t, a, "connection")
	if !strings.Contains(conf.RemoteJSON, "B concurrent head") {
		t.Fatal("push conflict lost the committed remote head")
	}
	persisted, err := as.LoadSyncState(ctx)
	must(t, err)
	if state.ServerRev != persisted.ServerRev {
		t.Fatal("cursor skipped a concurrent remote write")
	}
	must(t, a.SyncOnce(ctx))
	snips, err := as.ListSnippets(ctx)
	must(t, err)
	if !slices.ContainsFunc(snips, func(s core.Snippet) bool { return s.ID == "concurrent_remote" }) {
		t.Fatal("concurrent remote record was skipped on the next pull")
	}
}

func TestEnginePaginatedPullReordersKeyGroupDependency(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendS3)
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendS3}
	a := NewEngine(as, av, cfg, newProvider("device_a"))
	b := NewEngine(bs, bv, cfg, &wrappedProvider{RemoteProvider: newProvider("device_b"), pullLimit: 1})
	group, err := as.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "First name"})
	must(t, err)
	key, err := as.CreateSSHKey(ctx, av, core.SSHKeyRecord{Name: "Test key", GroupID: group.ID}, []byte("fixture-key"), nil)
	must(t, err)
	recovery, err := a.Initialize(ctx, "test-pagination")
	must(t, err)
	must(t, a.SyncOnce(ctx))
	group.Name = "Renamed after key creation"
	_, err = as.SaveSSHKeyGroup(ctx, group)
	must(t, err)
	must(t, a.SyncOnce(ctx))
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))
	keys, err := bs.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].ID != key.ID || keys[0].GroupID != group.ID {
		t.Fatalf("key applied before its later-page group: %v", err)
	}
	groups, err := bs.ListSSHKeyGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0] != group {
		t.Fatalf("latest key group missing after paginated pull: %v", err)
	}
}

func TestEngineConflictOnMissingKeyGroupKeepsKey(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendS3)
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendS3}
	a := NewEngine(as, av, cfg, newProvider("device_a"))
	b := NewEngine(bs, bv, cfg, newProvider("device_b"))
	group, err := as.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "Shared group"})
	must(t, err)
	recovery, err := a.Initialize(ctx, "group-fixture-passphrase")
	must(t, err)
	must(t, a.SyncOnce(ctx))
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))
	must(t, bs.DeleteSSHKeyGroup(ctx, group.ID))
	group.Name = "Remotely renamed"
	_, err = as.SaveSSHKeyGroup(ctx, group)
	must(t, err)
	key, err := as.CreateSSHKey(ctx, av, core.SSHKeyRecord{Name: "Remote key", GroupID: group.ID}, []byte("key-bytes-fixture"), nil)
	must(t, err)
	must(t, a.SyncOnce(ctx))
	must(t, b.SyncOnce(ctx))
	conflicts, err := b.ListConflicts(ctx)
	must(t, err)
	byType := make(map[string]storage.SyncConflict)
	for _, c := range conflicts {
		byType[c.EntityType] = c
	}
	if len(conflicts) != 2 || byType["ssh_key_group"].ID == "" || byType["ssh_key"].ID == "" {
		t.Fatal("missing group or dependent key conflict")
	}
	if err := b.ResolveConflict(ctx, byType["ssh_key"].ID, ResolveUseRemote); !errors.Is(err, ErrSyncKeyGroupMissing) {
		t.Fatalf("dependent resolution should wait for the group's decision: %v", err)
	}
	must(t, b.ResolveConflict(ctx, byType["ssh_key_group"].ID, ResolveKeepLocal))
	must(t, b.ResolveConflict(ctx, byType["ssh_key"].ID, ResolveUseRemote))
	must(t, b.SyncOnce(ctx))
	must(t, a.SyncOnce(ctx))
	for _, store := range []*storage.Store{as, bs} {
		keys, err := store.ListSSHKeys(ctx)
		if err != nil || len(keys) != 1 || keys[0].ID != key.ID || keys[0].GroupID != "" {
			t.Fatalf("resolution should keep the key ungrouped: %v", err)
		}
	}
	pt, err := bs.GetSecret(ctx, bv, key.PrivateKeySecretID, core.SecretPrivateKey)
	if err != nil || string(pt) != "key-bytes-fixture" {
		t.Fatalf("dependent conflict lost private key material: %v", err)
	}
}

func TestS3RejectsMissingConditionalWriteCapability(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			requests.Add(1)
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("conditional write was retried without protection")
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<Error><Code>NotImplemented</Code><Message>credential-echo-fixture</Message></Error>")
		}
	}))
	t.Cleanup(server.Close)
	cfg := testS3Config()
	cfg.Endpoint = server.URL
	p, err := NewS3Provider(cfg, "dev", server.Client())
	must(t, err)
	_, err = p.PutKeyEnvelope(t.Context(), KeyEnvelope{KeyVersion: 1}, 0)
	if !errors.Is(err, ErrConditionalPUT) || requests.Load() != 1 || strings.Contains(err.Error(), "credential-echo-fixture") {
		t.Fatalf("unsupported conditional write was not safely rejected: %v", err)
	}
}

type uncertainPushProvider struct {
	RemoteProvider
	dropAck bool
}

func (p *uncertainPushProvider) Push(ctx context.Context, records []PushRecord) (PushResponse, error) {
	out, err := p.RemoteProvider.Push(ctx, records)
	if err == nil && p.dropAck {
		p.dropAck = false
		return PushResponse{}, context.DeadlineExceeded
	}
	return out, err
}

func TestEngineLostPushAcknowledgmentProtectsHardDeletion(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendWebDAV)
	s, v := engineStore(t)
	remote := &uncertainPushProvider{RemoteProvider: newProvider("dev")}
	a := NewEngine(s, v, SyncConfig{Backend: BackendWebDAV}, remote)
	_, err := a.Initialize(ctx, "test-uncertain-push")
	must(t, err)
	must(t, a.SyncOnce(ctx))
	group, err := s.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "New group"})
	must(t, err)
	remote.dropAck = true
	if err := a.SyncOnce(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected lost push acknowledgment: %v", err)
	}
	must(t, s.DeleteSSHKeyGroup(ctx, group.ID))
	must(t, a.SyncOnce(ctx))
	conf := oneConflict(t, a, "ssh_key_group")
	if !strings.Contains(conf.LocalJSON, `"deleted":true`) || !strings.Contains(conf.RemoteJSON, "New group") {
		t.Fatal("ambiguous write resurrected hard-deleted local data")
	}
	must(t, a.ResolveConflict(ctx, conf.ID, ResolveKeepLocal))
	must(t, a.SyncOnce(ctx))
	groups, err := s.ListSSHKeyGroups(ctx)
	if err != nil || len(groups) != 0 {
		t.Fatalf("hard deletion was not preserved: %v", err)
	}
}

func TestUnifiedSyncSnapshotLifecycle(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendWebDAV)
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendWebDAV}
	remote := &snapshotTestProvider{RemoteProvider: newProvider("device_a")}
	a, b := NewEngine(as, av, cfg, remote), NewEngine(bs, bv, cfg, newProvider("device_b"))
	host, err := as.SaveConnection(ctx, core.Connection{Name: "Initial", Host: "fixture.test"})
	must(t, err)
	folder, err := as.SaveFolder(ctx, core.Folder{Name: "Before hard deletion"})
	must(t, err)
	recovery, err := a.Initialize(ctx, "unified-sync-fixture")
	must(t, err)
	pending, err := a.PendingLocalChanges(ctx)
	must(t, err)
	first, err := a.SyncWithSnapshot(ctx, "")
	must(t, err)
	if pending < 2 || first.LocalChanges != pending || first.PushedCount != pending ||
		first.PulledCount != 0 || first.ConflictCount != 0 || first.ServerRevBefore != 0 ||
		first.ServerRevAfter != int64(pending) || !first.HasNewVersion || first.UpdatedAt.IsZero() ||
		!first.SnapshotCreated || first.Snapshot == nil || !strings.HasPrefix(first.Snapshot.Label, "自动同步 · ") ||
		first.Snapshot.ServerRev != first.ServerRevAfter || len(remote.created) != 1 || !remote.created[0].AutoPrune ||
		strings.Contains(remote.created[0].Label, "自动同步") {
		t.Fatalf("invalid initial unified sync: %+v, pending=%d, requests=%d", first, pending, len(remote.created))
	}
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))
	pending, err = a.PendingLocalChanges(ctx)
	must(t, err)
	noop, err := a.SyncWithSnapshot(ctx, "ignored label")
	must(t, err)
	if pending != 0 || noop.LocalChanges != 0 || noop.PushedCount != 0 || noop.HasNewVersion ||
		noop.SnapshotCreated || noop.SnapshotSkippedReason != "本地无新内容，未创建新快照" || len(remote.created) != 1 {
		t.Fatalf("unchanged sync requested a snapshot: %+v", noop)
	}

	renameConn(t, as, host.ID, "Edited")
	must(t, as.DeleteFolder(ctx, folder.ID))
	_, err = as.SaveSnippet(ctx, core.Snippet{Title: "Added", Template: "uptime"})
	must(t, err)
	pending, err = a.PendingLocalChanges(ctx)
	must(t, err)
	if pending != 3 {
		t.Fatalf("one add, one edit and one hard deletion must count as 3 changes, got %d", pending)
	}
	next, err := a.SyncWithSnapshot(ctx, "计划内同步")
	must(t, err)
	if next.Snapshot == nil || next.Snapshot.Label != "计划内同步" || next.LocalChanges != 3 || next.PushedCount != 3 {
		t.Fatalf("changed sync did not create the labelled snapshot: %+v", next)
	}
	pull, err := b.SyncWithSnapshot(ctx, "")
	must(t, err)
	if pull.PulledCount != 3 || pull.LocalChanges != 0 || pull.PushedCount != 0 ||
		pull.ServerRevAfter != next.ServerRevAfter || !pull.HasNewVersion || pull.SnapshotCreated ||
		pull.SnapshotSkippedReason != noSnapshotChanges {
		t.Fatalf("pull-only sync did not skip snapshot: %+v", pull)
	}
	list, err := b.ListSnapshots(ctx)
	must(t, err)
	if len(list) != 2 {
		t.Fatalf("expected exactly two changeset snapshots, got %d", len(list))
	}
	state, err := bs.LoadSyncState(ctx)
	must(t, err)
	if state.LastError != "" || state.LastSyncAt != pull.UpdatedAt.UnixMilli() {
		t.Fatalf("last sync state = %+v", state)
	}
}

type snapshotTestProvider struct {
	RemoteProvider
	created     []CreateSnapshotRequest
	snapshotErr error
	envelopeErr error
}

func (p *snapshotTestProvider) CreateSnapshot(ctx context.Context, req CreateSnapshotRequest) (SnapshotMeta, error) {
	p.created = append(p.created, req)
	if p.snapshotErr != nil {
		return SnapshotMeta{}, p.snapshotErr
	}
	return p.RemoteProvider.CreateSnapshot(ctx, req)
}

func (p *snapshotTestProvider) GetKeyEnvelope(ctx context.Context) (KeyEnvelope, error) {
	if p.envelopeErr != nil {
		return KeyEnvelope{}, p.envelopeErr
	}
	return p.RemoteProvider.GetKeyEnvelope(ctx)
}

func TestResolveAllConflictsProtectsDataAndDependencies(t *testing.T) {
	ctx := t.Context()
	newProvider, _ := testObjectProvider(t, BackendWebDAV)
	as, av := engineStore(t)
	bs, bv := engineStore(t)
	cfg := SyncConfig{Backend: BackendWebDAV}
	rb := &snapshotTestProvider{RemoteProvider: newProvider("device_b")}
	a, b := NewEngine(as, av, cfg, newProvider("device_a")), NewEngine(bs, bv, cfg, rb)
	group, err := as.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "Baseline"})
	must(t, err)
	original, err := as.SaveConnection(ctx, core.Connection{Name: "Baseline", Host: "gateway.test"})
	must(t, err)
	recovery, err := a.Initialize(ctx, "batch-protection-fixture")
	must(t, err)
	first, err := a.SyncWithSnapshot(ctx, "")
	must(t, err)
	must(t, b.UnlockWithRecoveryKey(ctx, recovery))
	must(t, b.SyncOnce(ctx))

	must(t, bs.DeleteSSHKeyGroup(ctx, group.ID))
	renameConn(t, bs, original.ID, "保留的本地差异")
	renameConn(t, as, original.ID, "远端新名称")
	group.Name = "Remote group"
	_, err = as.SaveSSHKeyGroup(ctx, group)
	must(t, err)
	key, err := as.CreateSSHKey(ctx, av, core.SSHKeyRecord{Name: "Remote key", GroupID: group.ID}, []byte("group-key-fixture"), nil)
	must(t, err)
	must(t, a.SyncOnce(ctx))
	result, err := b.SyncWithSnapshot(ctx, "")
	must(t, err)
	if result.LocalChanges != 2 || result.ConflictCount != 3 || result.SnapshotCreated ||
		result.SnapshotSkippedReason != snapshotNeedsMerge || len(rb.created) != 0 {
		t.Fatalf("snapshot was not gated on conflict resolution: %+v", result)
	}

	rb.snapshotErr = &HTTPError{StatusCode: http.StatusConflict, operation: "test safety snapshot"}
	if n, err := b.ResolveAllConflicts(ctx, ResolveUseRemote); !errors.Is(err, ErrRemoteConflict) || n != 0 {
		t.Fatalf("must abort overwrite if remote rejects protection: %d, %v", n, err)
	}
	conflicts, err := b.ListConflicts(ctx)
	must(t, err)
	if local, _ := syncConn(t, bs, original.ID); len(conflicts) != 3 || local.Name != "保留的本地差异" {
		t.Fatal("a failed safety upload partially overwrote local data")
	}
	rb.snapshotErr = nil
	n, err := b.ResolveAllConflicts(ctx, ResolveUseRemote)
	must(t, err)
	keys, err := bs.ListSSHKeys(ctx)
	must(t, err)
	if remote, _ := syncConn(t, bs, original.ID); n != 3 || len(keys) != 1 || keys[0].ID != key.ID ||
		keys[0].GroupID != group.ID || remote.Name != "远端新名称" {
		t.Fatal("batch did not resolve by applying the group before the dependent key")
	}
	if len(rb.created) != 2 || !rb.created[1].AutoPrune {
		t.Fatal("the batch safety snapshot did not request rotation")
	}
	list, err := b.ListSnapshots(ctx)
	must(t, err)
	if len(list) != 2 || list[1].ID != first.Snapshot.ID || !strings.HasPrefix(list[0].Label, "合并前保护快照 · ") {
		t.Fatalf("merge protection lost snapshot history: %+v", list)
	}
	backups, err := b.ListLocalSnapshots(ctx)
	must(t, err)
	if len(backups) != 1 || backups[0].CloudMirrorID != list[0].ID {
		t.Fatal("successful cloud protection did not retain its local recovery copy")
	}
	must(t, b.RestoreSnapshot(ctx, backups[0].ID))
	if restored, _ := syncConn(t, bs, original.ID); restored.Name != "保留的本地差异" {
		t.Fatal("protection snapshot does not contain the pre-merge version")
	}
}

func TestResolveAllConflictsOfflineRecovery(t *testing.T) {
	for _, endpointFails := range []string{"snapshot upload", "key probe"} {
		t.Run(endpointFails, func(t *testing.T) {
			ctx := t.Context()
			newProvider, _ := testObjectProvider(t, BackendWebDAV)
			as, av := engineStore(t)
			bs, bv := engineStore(t)
			cfg := SyncConfig{Backend: BackendWebDAV}
			rb := &snapshotTestProvider{RemoteProvider: newProvider("device_b")}
			a, b := NewEngine(as, av, cfg, newProvider("device_a")), NewEngine(bs, bv, cfg, rb)
			host, err := as.SaveConnection(ctx, core.Connection{Name: "Base", Host: "fixture.test"})
			must(t, err)
			recovery, err := a.Initialize(ctx, "offline-recovery-fixture")
			must(t, err)
			must(t, a.SyncOnce(ctx))
			must(t, b.UnlockWithRecoveryKey(ctx, recovery))
			must(t, b.SyncOnce(ctx))
			const localName = "local-before-offline-merge"
			renameConn(t, bs, host.ID, localName)
			renameConn(t, as, host.ID, "Cloud value")
			must(t, a.SyncOnce(ctx))
			must(t, b.SyncOnce(ctx))
			if endpointFails == "key probe" {
				rb.envelopeErr = ErrRemoteUnavailable
			} else {
				rb.snapshotErr = ErrRemoteUnavailable
			}
			n, err := b.ResolveAllConflicts(ctx, ResolveUseRemote)
			must(t, err)
			snapshots, err := b.ListLocalSnapshots(ctx)
			must(t, err)
			if n != 1 || len(snapshots) != 1 || !IsLocalSnapshotID(snapshots[0].ID) {
				t.Fatalf("offline merge did not keep a profile snapshot: %d, %v", n, snapshots)
			}
			raw, err := bs.ReadLocalSyncSnapshot(ctx, snapshots[0].ID)
			must(t, err)
			if bytes.Contains(raw, []byte(localName)) {
				t.Fatal("profile snapshot contains plaintext data")
			}
			must(t, b.Detach(ctx))
			b = NewEngine(bs, bv, SyncConfig{Backend: BackendOff}, nil)
			must(t, b.RestoreSnapshot(ctx, snapshots[0].ID))
			if restored, _ := syncConn(t, bs, host.ID); restored.Name != localName {
				t.Fatal("offline profile backup did not restore after detachment")
			}
		})
	}
}

func TestObjectProviderAutoPrunesOldestSnapshots(t *testing.T) {
	for _, backend := range []BackendMode{BackendS3, BackendWebDAV} {
		t.Run(string(backend), func(t *testing.T) {
			newProvider, _ := testObjectProvider(t, backend)
			p := newProvider("device_a")
			ctx := t.Context()
			req := CreateSnapshotRequest{Label: "opaque", NonceB64: "bm9uY2U=", CiphertextB64: "Y3Q="}
			old, err := p.CreateSnapshot(ctx, req)
			must(t, err)
			for range 20 {
				_, err := p.CreateSnapshot(ctx, req)
				must(t, err)
			}
			before, err := p.ListSnapshots(ctx)
			must(t, err)
			if len(before) != 21 {
				t.Fatalf("manual snapshots unexpectedly pruned history: %d", len(before))
			}
			req.AutoPrune = true
			newest, err := p.CreateSnapshot(ctx, req)
			must(t, err)
			after, err := p.ListSnapshots(ctx)
			must(t, err)
			if len(after) != 20 || after[0].ID != newest.ID || after[19].ID != before[18].ID {
				t.Fatal("automatic rotation did not retain the newest 20 snapshots")
			}
			if _, err := p.GetSnapshot(ctx, old.ID); !errors.Is(err, ErrRemoteNotFound) {
				t.Fatalf("oldest snapshot survived rotation: %v", err)
			}
		})
	}
}

func TestComputeEntityFieldDiffs(t *testing.T) {
	const local = `{"entity_type":"connection","payload":{"name":"Same","host":"local.test","port":22,"jump_chain":["bastion"],"allow_mcp":false,"password":"private-old"}}`
	const remote = `{"entity_type":"connection","payload":{"name":"Same","host":"peer.test","port":2222,"jump_chain":["relay"],"allow_mcp":true,"password":"private-new"}}`
	want := []SyncDiffField{{"host", "地址", "local.test", "peer.test"}, {"port", "端口", "22", "2222"},
		{"jump_chain", "跳板链", "bastion", "relay"}, {"allow_mcp", "允许 MCP", "否", "是"}}
	if got := ComputeEntityFieldDiffs("connection", local, remote); !reflect.DeepEqual(got, want) {
		t.Fatalf("connection diffs = %+v, want %+v", got, want)
	}
	diffs := ComputeEntityFieldDiffs("secret",
		`{"payload":{"kind":"private_key","plaintext":"private-fixture-one"}}`,
		`{"deleted":true,"payload":{"kind":"password","plaintext":"private-fixture-two"}}`)
	if len(diffs) != 2 || diffs[0].RemoteValue != "已删除" || strings.Contains(fmt.Sprint(diffs), "private-fixture") {
		t.Fatalf("secret preview should expose only state and credential type: %+v", diffs)
	}
	diffs = ComputeEntityFieldDiffs("snippet",
		`{"payload":{"template":"sshpass -p embedded-password ssh user@host"}}`,
		`{"payload":{"template":"curl -H 'Authorization: Bearer protected-token' example.test","favorite":false}}`)
	if len(diffs) != 1 || strings.Contains(fmt.Sprint(diffs), "embedded-password") || strings.Contains(fmt.Sprint(diffs), "protected-token") {
		t.Fatalf("snippet leaked a credential: %+v", diffs)
	}
	diffs = ComputeEntityFieldDiffs("preference", `{"payload":{"value":{"term_font_size":14,"token":"old"}}}`, `{"payload":{"value":{"term_font_size":17,"token":"new"}}}`)
	if len(diffs) != 1 || diffs[0].Label != "终端字号" || diffs[0].RemoteValue != "17" {
		t.Fatalf("preference diffs should be scoped to display fields: %+v", diffs)
	}
}
