package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	mewosync "mewossh/internal/sync"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/egoist/mygo/ui"
)

func p3Controller(t *testing.T) (*Controller, chan func()) {
	t.Helper()
	c, err := NewController(t.Context(), t.TempDir())
	p3Must(t, err)
	t.Cleanup(c.Close)
	posted := make(chan func(), 64)
	c.postUITest = func(fn func()) { posted <- fn }
	c.PrivacyMask = true
	return c, posted
}

func p3Apply(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case apply := <-posted:
		apply()
	case <-time.After(8 * time.Second):
		t.Fatal("sync worker did not post to the UI")
	}
}

func p3Wait(t *testing.T, c *Controller, posted <-chan func()) {
	t.Helper()
	p3WaitForJob(t, c, posted)
	if c.SyncSettings.StatusIsError {
		t.Fatalf("sync action failed: %s", c.SyncSettings.StatusText)
	}
}

func p3WaitForJob(t *testing.T, c *Controller, posted <-chan func()) {
	t.Helper()
	if !c.SyncSettings.controlsBusy() {
		t.Fatal("sync action did not enter its busy state")
	}
	for c.syncJobCancel != nil {
		p3Apply(t, posted)
	}
}

const (
	p3Email   = "operator@private.example"
	p3Access  = "p3-access-fixture"
	p3Refresh = "p3-refresh-fixture"
)

func p3Session(access, refresh string) mewosync.AuthSession {
	return mewosync.AuthSession{AccessToken: access, RefreshToken: refresh, DeviceID: "p3-desktop",
		User: mewosync.AccountUser{ID: "p3-user", Email: p3Email}}
}

func p3Cloud(t *testing.T, intercept func(http.ResponseWriter, *http.Request) bool) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	var envelope mewosync.KeyEnvelope
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if intercept != nil && intercept(w, r) {
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/vault/key-envelope":
			mu.Lock()
			defer mu.Unlock()
			if envelope.KeyVersion == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			p3JSON(w, http.StatusOK, map[string]any{"envelope": envelope})
		case "PUT /api/v1/vault/key-envelope":
			var in struct {
				ExpectedVersion int64                `json:"expected_version"`
				Envelope        mewosync.KeyEnvelope `json:"envelope"`
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Envelope.KeyVersion != 1 {
				t.Error("invalid initial envelope")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if in.ExpectedVersion != 0 || envelope.KeyVersion != 0 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			envelope = in.Envelope
			p3JSON(w, http.StatusOK, map[string]any{"envelope": envelope})
		case "GET /api/v1/devices":
			p3JSON(w, http.StatusOK, map[string]any{"devices": []mewosync.DeviceInfo{
				{ID: "p3-desktop", Name: "本机", OS: "windows", Current: true},
				{ID: "p3-travel", Name: "笔记本", OS: "darwin"},
			}})
		case "GET /api/v1/sync/status":
			p3JSON(w, http.StatusOK, mewosync.SyncStatus{})
		case "GET /api/v1/snapshots":
			p3JSON(w, http.StatusOK, map[string]any{"snapshots": []mewosync.SnapshotMeta{}})
		case "POST /api/v1/auth/logout":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func p3JSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func TestP3SyncConfigVaultOnly(t *testing.T) {
	const (
		s3Secret    = "p3-s3-secret-fixture"
		davPass     = "p3-webdav-password-fixture"
		loginPass   = "p3-login-password-fixture"
		nextAccess  = "p3-rotated-access-fixture"
		nextRefresh = "p3-rotated-refresh-fixture"
	)
	var rotate atomic.Bool
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/auth/register":
			var in struct{ Password string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Password != loginPass {
				t.Error("registration missed the write-only password")
			}
			p3JSON(w, http.StatusCreated, p3Session(p3Access, p3Refresh))
		case "GET /api/v1/devices":
			if rotate.Load() && r.Header.Get("Authorization") == "Bearer "+p3Access {
				w.WriteHeader(http.StatusUnauthorized)
				return true
			}
			return false
		case "POST /api/v1/auth/refresh":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["refresh_token"] != p3Refresh {
				t.Error("expected the saved refresh token to renew the session")
			}
			p3JSON(w, http.StatusOK, p3Session(nextAccess, nextRefresh))
		default:
			return false
		}
		return true
	})
	c, posted := p3Controller(t)
	objects := p3WebDAV(t)
	switchTo := func(choice SyncBackendChoice) {
		t.Helper()
		c.SetSyncBackend(choice)
		if c.PendingCloseGuard != nil || c.SyncSettings.Backend != choice {
			t.Fatal("switch should select the requested backend immediately")
		}
		p3Wait(t, c, posted)
		if c.SyncSettings.Associated || c.syncCfg.Backend != mewosync.BackendMode(choice) {
			t.Fatal("new destination inherited the old cursor")
		}
	}
	c.SyncSettings.S3SecretInput = s3Secret
	c.SaveS3SyncConfigAsync(objects.URL, "us-east-1", "fixture", "p3", "fixture-access-id", s3Secret, true)
	if c.SyncSettings.S3SecretInput != "" {
		t.Fatal("S3 save retained the write-only input")
	}
	p3Wait(t, c, posted)
	s3ID := c.syncCfg.S3.SecretID
	c.SaveS3SyncConfigAsync(objects.URL, "us-east-1", "fixture", "p3", "fixture-access-id", "", true)
	p3Wait(t, c, posted)
	if !c.SyncSettings.SyncUnlocked || !c.SyncSettings.S3HasSecret || c.syncCfg.S3.SecretID != s3ID || c.syncCfg.S3.SecretKey != "" {
		t.Fatal("saving an empty S3 password did not retain the Vault reference")
	}

	switchTo(SyncBackendWebDAV)
	c.SyncSettings.WebDAVPassInput = davPass
	c.SaveWebDAVSyncConfigAsync(objects.URL+"/dav", "fixture-user", davPass)
	if c.SyncSettings.WebDAVPassInput != "" {
		t.Fatal("WebDAV save retained the write-only input")
	}
	p3Wait(t, c, posted)
	switchTo(SyncBackendMewoCloud)
	c.DirectMewoCloudRegisterAsync(srv.URL, p3Email, loginPass, "P3 Fixture")
	p3Wait(t, c, posted)
	if !c.SyncSettings.SignedIn || !c.SyncSettings.SyncUnlocked || !c.SyncSettings.WebDAVHasPass || len(c.SyncSettings.Devices) != 2 {
		t.Fatal("configuration and account state did not reach the UI")
	}
	rotate.Store(true)
	c.RefreshSyncStateAsync()
	p3Wait(t, c, posted)

	cfg := c.syncCfg
	for _, item := range []struct {
		id, plain string
		kind      core.SecretKind
	}{
		{cfg.S3.SecretID, s3Secret, core.SecretSyncS3Secret},
		{cfg.WebDAV.SecretID, davPass, core.SecretSyncWebDAVPass},
		{cfg.MewoCloud.AccessTokenSecretID, nextAccess, core.SecretSyncAccessToken},
		{cfg.MewoCloud.RefreshTokenSecretID, nextRefresh, core.SecretSyncRefreshToken},
	} {
		p3AssertEncryptedSecret(t, c, item.id, item.kind, item.plain)
	}
	p3AssertPrefsClean(t, c, loginPass, s3Secret, davPass, p3Access, p3Refresh, nextAccess, nextRefresh)
	entities, err := c.Store.CollectSyncableEntities(t.Context(), c.Vault)
	p3Must(t, err)
	for _, entity := range entities {
		if entity.EntityType == "secret" {
			t.Fatal("provider credentials escaped into the portable entity set")
		}
	}

	c.MewoCloudLogoutAsync()
	p3Wait(t, c, posted)
	if c.SyncSettings.SignedIn ||
		c.syncCfg.MewoCloud.AccessTokenSecretID != "" || c.syncCfg.MewoCloud.RefreshTokenSecretID != "" {
		t.Fatal("logout did not clear account drafts and token references")
	}
	rows, err := c.Store.ListDecryptedSecrets(t.Context(), c.Vault)
	p3Must(t, err)
	for _, row := range rows {
		if row.Kind == core.SecretSyncAccessToken || row.Kind == core.SecretSyncRefreshToken {
			t.Fatal("logout left a saved MewoCloud token")
		}
	}
}

func TestP3SyncDirectAuthFromOff(t *testing.T) {
	const password, device, displayName = " p3-account-password-fixture ", "P3 桌面", "P3 工作台"
	for _, test := range []struct {
		name, toast string
		status      int
	}{
		{"login", "已登录", http.StatusOK},
		{"register", "注册成功，已自动登录", http.StatusCreated},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			entered, release := make(chan struct{}, 2), make(chan struct{}, 1)
			srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/"+test.name {
					return false
				}
				requests.Add(1)
				want := map[string]any{"email": p3Email, "password": password, "device_name": device, "os": runtime.GOOS, "remember_me": true}
				if test.name == "register" {
					want["display_name"] = displayName
				}
				var payload map[string]any
				if json.NewDecoder(r.Body).Decode(&payload) != nil || !maps.Equal(payload, want) {
					t.Error("auth request did not contain the exact expected account fields")
				}
				entered <- struct{}{}
				select {
				case <-release:
				case <-r.Context().Done():
					return true
				}
				p3JSON(w, test.status, p3Session(p3Access, p3Refresh))
				return true
			})
			routeP3Cloud(t, srv.URL)
			c, posted := p3Controller(t)
			c.SyncSettings.DeviceName = device
			if c.SyncSettings.Backend != SyncBackendOff {
				t.Fatal("new profile must start with sync disabled")
			}
			c.OpenSyncSettingsPage()
			tt := ui.NewTesterWith(c.View, 920, 620, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			if test.name == "register" {
				p3Must(t, tt.Click("注册账号"))
			} else {
				p3Must(t, tt.Click("登录账号"))
			}
			p3Apply(t, posted) // account capabilities
			tt.Frame()
			fillAuthTestField(t, tt, "邮箱", " "+p3Email+" ")
			if test.name == "register" {
				fillAuthTestField(t, tt, "显示名称（可选）", " "+displayName+" ")
			}
			fillAuthTestField(t, tt, "密码", password)
			if test.name == "register" {
				fillAuthTestField(t, tt, "确认密码", password)
			}
			tt.Key(0, ui.KeyEnter)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("Enter did not submit the modal")
			}
			st, auth := &c.SyncSettings, &c.SyncSettings.AuthModal
			if auth.Password != "" || auth.ConfirmPassword != "" || !auth.Busy {
				t.Fatal("submission retained the password drafts or failed to lock the dialog")
			}
			loading := "正在登录…"
			if test.name == "register" {
				loading = "正在注册…"
			}
			if action, ok := tt.AccessByRole(ui.RoleButton, loading); !ok || !action.Busy || !action.Disabled {
				t.Fatalf("submit action did not enter loading state: %+v", action)
			}
			for role, labels := range map[ui.Role][]string{
				ui.RoleButton: {"关闭账号窗口", "取消"}, ui.RoleTextField: {"邮箱", "密码"},
			} {
				for _, label := range labels {
					if element, ok := tt.AccessByRole(role, label); !ok || !element.Disabled {
						t.Errorf("%q is still enabled during submission", label)
					}
				}
			}
			tt.Key(0, ui.KeyEnter)
			tt.Key(0, ui.KeyEscape)
			tt.ClickAt(5, 5)
			if !c.SettingsOpen || !auth.Open || requests.Load() != 1 {
				t.Fatal("busy auth dialog was dismissed or submitted twice")
			}
			release <- struct{}{}
			p3Wait(t, c, posted)
			tt.Frame()
			if auth.Open || !st.SignedIn || st.Backend != SyncBackendMewoCloud || st.UserEmail != p3Email ||
				!st.SyncUnlocked || !st.EnvelopeInitialized || requests.Load() != 1 {
				t.Fatal("successful auth did not close the modal and prepare sync")
			}
			var cfg mewosync.SyncConfig
			found, err := c.Store.GetPreference(t.Context(), mewosync.ConfigPreferenceKey, &cfg)
			p3Must(t, err)
			if !found || cfg.Backend != mewosync.BackendMewoCloud || cfg.MewoCloud.Endpoint != defaultSyncServerURL || cfg.MewoCloud.WebURL != "" {
				t.Fatal("modal auth must persist the default MewoCloud destination")
			}
			p3AssertPrefsClean(t, c, password, p3Access, p3Refresh)
			if !slices.ContainsFunc(c.Toasts, func(toast ToastNotice) bool { return toast.Kind == ToastSuccess && toast.Text == test.toast }) {
				t.Fatalf("missing auth success toast %q", test.toast)
			}
		})
	}
}

type p3CloudTransport func(*http.Request) (*http.Response, error)

func (f p3CloudTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Route just the fixed production origin to an isolated fixture. Tests never
// send account drafts or requests to the live service.
func routeP3Cloud(t *testing.T, endpoint string) {
	t.Helper()
	prod, err := url.Parse(defaultSyncServerURL)
	p3Must(t, err)
	fixture, err := url.Parse(endpoint)
	p3Must(t, err)
	original := http.DefaultTransport
	http.DefaultTransport = p3CloudTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == prod.Host && req.URL.Scheme == prod.Scheme {
			req = req.Clone(req.Context())
			req.URL.Scheme, req.URL.Host, req.Host = fixture.Scheme, fixture.Host, fixture.Host
		}
		return original.RoundTrip(req)
	})
	t.Cleanup(func() { http.DefaultTransport = original })
}

func TestP3SyncDirectAuthHTTPFeedback(t *testing.T) {
	for _, test := range []struct {
		name, route, message string
		status               int
	}{
		{"registered email", "register", "该邮箱已注册，请直接登录", http.StatusConflict},
		{"incorrect password", "login", "邮箱或密码错误", http.StatusUnauthorized},
		{"invalid login fields", "login", "邮箱或密码格式有误", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			const password = "p3-rejected-password-fixture"
			srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/"+test.route {
					return false
				}
				http.Error(w, p3Email+":"+password, test.status)
				return true
			})
			routeP3Cloud(t, srv.URL)
			c, posted := p3Controller(t)
			c.OpenSyncSettingsPage()
			c.OpenAuthModal(test.route == "register")
			p3Apply(t, posted)
			tt := ui.NewTesterWith(c.View, 920, 620, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			fillAuthTestField(t, tt, "邮箱", p3Email)
			fillAuthTestField(t, tt, "密码", password)
			if test.route == "register" {
				fillAuthTestField(t, tt, "确认密码", password)
			}
			tt.Key(0, ui.KeyEnter)
			p3WaitForJob(t, c, posted)
			tt.Frame()
			st, auth := &c.SyncSettings, &c.SyncSettings.AuthModal
			if !auth.Open || auth.Busy || auth.Password != "" || auth.ConfirmPassword != "" || st.SignedIn || st.Backend != SyncBackendOff {
				t.Fatal("failed auth changed the account state or lost the retry path")
			}
			if auth.ServerError != test.message || !tt.HasText(test.message) {
				t.Fatalf("missing banner for HTTP %d: %q", test.status, auth.ServerError)
			}
			field, _ := tt.AccessByRole(ui.RoleTextField, "密码")
			tt.ClickAt(field.Bounds.X+10, field.Bounds.Y+10)
			tt.Key(ui.Cmd, ui.KeyZ)
			if auth.Password != "" {
				t.Fatal("undo restored the submitted password")
			}
			assertSettingsHiddenText(t, tt, password, defaultSyncServerURL)
		})
	}
}

func TestP3SyncCloudReadyOnSecondDevice(t *testing.T) {
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login" {
			p3JSON(w, http.StatusOK, p3Session(p3Access, p3Refresh))
			return true
		}
		return false
	})
	const password = "shared account password fixture"
	for i := range 2 {
		c, posted := p3Controller(t)
		c.DirectMewoCloudLoginAsync(srv.URL, p3Email, password)
		p3Wait(t, c, posted)
		if !c.SyncSettings.SyncUnlocked || !c.SyncSettings.Associated {
			t.Fatalf("device %d did not open the account envelope automatically", i+1)
		}
		wrap, err := c.readSyncWrappingKey(t.Context(), syncWrappingKeyID(c.syncCfg))
		p3Must(t, err)
		if wrap == "" || strings.Contains(wrap, password) {
			t.Fatal("vault should hold derived wrapping material, not the account password")
		}
	}
}

func TestP3SyncVaultWrappingKeySurvivesDetachment(t *testing.T) {
	dav := p3WebDAV(t)
	c, posted := p3Controller(t)
	c.SaveWebDAVSyncConfigAsync(dav.URL, "", "")
	p3Wait(t, c, posted)
	ctx := t.Context()
	env, err := c.syncRemote.GetKeyEnvelope(ctx)
	p3Must(t, err)
	wrap, err := c.readSyncWrappingKey(ctx, syncWrappingKeyID(c.syncCfg))
	p3Must(t, err)
	if wrap == "" || !c.SyncSettings.SyncUnlocked {
		t.Fatal("anonymous WebDAV did not get a local vault-backed key")
	}
	p3AssertPrefsClean(t, c, wrap)
	var sealed sealedSyncWrappingKey
	found, err := c.Store.GetPreference(ctx, syncWrappingKeyID(c.syncCfg), &sealed)
	p3Must(t, err)
	if !found || len(sealed.Nonce) != 12 || len(sealed.Ciphertext) != len(wrap)+16 ||
		bytes.Contains(sealed.Ciphertext, []byte(wrap)) {
		t.Fatal("the wrapping key is not protected by the vault")
	}
	c.requestDetachSync()
	if c.PendingCloseGuard != nil {
		t.Fatal("detachment should execute without confirmation")
	}
	p3Wait(t, c, posted)
	if c.SyncSettings.Associated || c.SyncSettings.SyncUnlocked || c.SyncSettings.Backend != SyncBackendOff {
		t.Fatal("detaching did not stop and disassociate the original target")
	}
	c.SetSyncBackend(SyncBackendWebDAV)
	p3Wait(t, c, posted)
	reopened, err := c.syncRemote.GetKeyEnvelope(ctx)
	p3Must(t, err)
	if reopened != env || !c.SyncSettings.SyncUnlocked || !c.SyncSettings.Associated {
		t.Fatal("reconnecting this profile did not reopen the original remote data")
	}
}

func TestP3LastSyncSurvivesRestartAndBackendChange(t *testing.T) {
	ctx := t.Context()
	dav := p3WebDAV(t)
	c, posted := p3Controller(t)
	c.SaveWebDAVSyncConfigAsync(dav.URL, "fixture-user", "fixture-password")
	p3Wait(t, c, posted)
	c.SyncNowAsync()
	p3Wait(t, c, posted)
	first := c.SyncSettings.LastSyncRecord
	if first.AtMS == 0 || first.Outcome != "success" || first.Backend != "webdav" || !first.SnapshotCreated || first.SnapshotID == "" {
		t.Fatalf("missing manual sync record: %+v", first)
	}
	c.RefreshSyncStateAsync()
	p3Wait(t, c, posted)
	if c.SyncSettings.LastSyncRecord != first {
		t.Fatal("refresh changed the record")
	}
	dav.Close()
	c.SyncNowAsync()
	p3WaitForJob(t, c, posted)
	last := c.SyncSettings.LastSyncRecord
	if last.Outcome != "error" || last.AtMS < first.AtMS || strings.Contains(last.Summary, dav.URL) {
		t.Fatalf("missing or unsafe failure record: %+v", last)
	}
	c.SetSyncBackend(SyncBackendOff)
	if c.SyncSettings.Backend != SyncBackendOff || c.PendingCloseGuard != nil {
		t.Fatal("switching off should be immediate")
	}
	p3Wait(t, c, posted)
	c.SetSyncBackend(SyncBackendMewoCloud)
	p3Wait(t, c, posted)
	c.syncVaultLocked()
	if c.SyncSettings.LastSyncRecord != last {
		t.Fatal("lost last sync on backend change or vault lock")
	}
	c.Close()
	reopened, err := NewController(ctx, c.DataDir)
	p3Must(t, err)
	defer reopened.Close()
	if reopened.SyncSettings.LastSyncRecord != last || reopened.SyncSettings.Backend != SyncBackendMewoCloud {
		t.Fatal("profile hydration did not restore the last sync independently of backend")
	}
}

func TestP3SyncMissingLegacyKeyPreservesEnvelope(t *testing.T) {
	dav := p3WebDAV(t)
	ctx := t.Context()
	store, vault := p3Store(t)
	cfg := mewosync.SyncConfig{Backend: mewosync.BackendWebDAV, WebDAV: mewosync.WebDAVConfig{Endpoint: dav.URL}}
	remote, err := mewosync.NewWebDAVProvider(cfg.WebDAV, "legacy", dav.Client())
	p3Must(t, err)
	engine := mewosync.NewEngine(store, vault, cfg, remote)
	legacy, err := engine.Initialize(ctx, "legacy passphrase fixture")
	p3Must(t, err)
	before, err := remote.GetKeyEnvelope(ctx)
	p3Must(t, err)

	c, posted := p3Controller(t)
	c.SaveWebDAVSyncConfigAsync(dav.URL, "", "new credential fixture")
	p3WaitForJob(t, c, posted)
	if !c.SyncSettings.EnvelopeInitialized || c.SyncSettings.SyncUnlocked || !c.SyncSettings.StatusIsError {
		t.Fatal("a legacy envelope without its key must remain locked and show feedback")
	}
	after, err := remote.GetKeyEnvelope(ctx)
	p3Must(t, err)
	if before != after {
		t.Fatal("automatic setup overwrote the legacy envelope")
	}
	c.UnlockSyncRecoveryAsync(legacy)
	p3Wait(t, c, posted)
	if !c.SyncSettings.SyncUnlocked {
		t.Fatal("legacy recovery did not preserve and reopen the existing data")
	}
}

func p3AssertPrefsClean(t *testing.T, c *Controller, private ...string) {
	t.Helper()
	var raw json.RawMessage
	found, err := c.Store.GetPreference(t.Context(), mewosync.ConfigPreferenceKey, &raw)
	if err != nil || !found {
		t.Fatalf("sync configuration was not persisted: %v", err)
	}
	for _, value := range private {
		if value == "" || bytes.Contains(raw, []byte(value)) ||
			bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte(value)))) {
			t.Fatal("sync preferences contained a credential")
		}
	}
}

func p3AssertEncryptedSecret(t *testing.T, c *Controller, id string, kind core.SecretKind, plain string) {
	t.Helper()
	p3AssertSecret(t, c.Store, c.Vault, id, kind, plain)
	raw, err := sqlite.Open(t.Context(), c.Store.Path(), sqlite.OpenOptions{})
	p3Must(t, err)
	defer raw.Close()
	rows, err := raw.Query(t.Context(), "SELECT nonce, ciphertext FROM secrets WHERE id=? AND kind=? AND deleted_at=0", id, string(kind))
	p3Must(t, err)
	if len(rows.Values) != 1 {
		t.Fatalf("missing encrypted %s row", kind)
	}
	nonce, nok := rows.Values[0][0].([]byte)
	ciphertext, cok := rows.Values[0][1].([]byte)
	if !nok || !cok || len(nonce) != 12 || len(ciphertext) != len(plain)+16 || bytes.Contains(ciphertext, []byte(plain)) {
		t.Fatalf("%s did not have an AES-GCM Vault record", kind)
	}
}

func TestP3SyncPKCEDeepLink(t *testing.T) {
	launch := make(chan string, 1)
	challenge := make(chan string, 1)
	var exchanges atomic.Int32
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "POST" || r.URL.Path != "/api/v1/auth/desktop/exchange" {
			return false
		}
		exchanges.Add(1)
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("desktop exchange sent invalid JSON")
		}
		want := <-challenge
		hash := sha256.Sum256([]byte(body["code_verifier"])) // RFC 7636 S256
		if body["code"] != "p3-one-time" || body["device_name"] != "P3 客户端" ||
			body["os"] == "" || base64.RawURLEncoding.EncodeToString(hash[:]) != want {
			t.Error("desktop exchange did not match the browser PKCE challenge")
		}
		p3JSON(w, http.StatusOK, p3Session(p3Access, p3Refresh))
		return true
	})
	c, posted := p3Controller(t)
	c.SetSyncBackend(SyncBackendMewoCloud)
	p3Wait(t, c, posted)
	c.SyncSettings.DeviceName = "P3 客户端"
	c.startMewoCloudBrowserLogin(srv.URL+"/api/v1", srv.URL+"/portal", func(target string) error {
		launch <- target
		return nil
	})
	p3Wait(t, c, posted)
	var browser string
	select {
	case browser = <-launch:
	case <-time.After(3 * time.Second):
		t.Fatal("browser URL was not dispatched")
	}
	u, err := url.Parse(browser)
	p3Must(t, err)
	q := u.Query()
	if u.Path != "/portal/auth/desktop" || q.Get("state") == "" || q.Get("code_challenge") == "" ||
		q.Get("device_name") != "P3 客户端" || q.Get("os") == "" || q.Has("code_verifier") {
		t.Fatal("invalid browser authorization request")
	}
	if browser != "" && strings.Contains(browser, c.pendingPKCE.verifier) {
		t.Fatal("the verifier leaked into the browser URL")
	}
	challenge <- q.Get("code_challenge")
	link := func(state string) string {
		return "mewossh://auth/callback?" + url.Values{"state": {state}, "code": {"p3-one-time"}}.Encode()
	}

	// The native shell completion is independent of callback validation.
	p3Apply(t, posted)
	c.HandleDeepLinkURL(link("incorrect-state"))
	p3Apply(t, posted)
	if c.SyncSettings.SignedIn || !c.SyncSettings.StatusIsError || exchanges.Load() != 0 {
		t.Fatal("a callback with the wrong state reached the token exchange")
	}
	c.HandleDeepLinkURL(strings.Replace(link(q.Get("state")), "auth/callback", "foreign/callback", 1))
	c.HandleDeepLinkURL(link(q.Get("state")) + "&state=" + q.Get("state"))
	c.HandleDeepLinkURL(link(q.Get("state")))
	p3Apply(t, posted)
	p3Wait(t, c, posted)
	if !c.SyncSettings.SignedIn || !c.SyncSettings.SyncUnlocked || c.SyncSettings.UserEmail != p3Email || len(c.SyncSettings.Devices) != 2 ||
		c.pendingPKCE != (syncPKCE{}) || exchanges.Load() != 1 {
		t.Fatal("valid callback did not complete exactly one sign-in")
	}
	cfg := c.syncCfg.MewoCloud
	p3AssertEncryptedSecret(t, c, cfg.AccessTokenSecretID, core.SecretSyncAccessToken, p3Access)
	p3AssertEncryptedSecret(t, c, cfg.RefreshTokenSecretID, core.SecretSyncRefreshToken, p3Refresh)
	p3AssertPrefsClean(t, c, p3Access, p3Refresh, q.Get("state"), "p3-one-time")
	c.HandleDeepLinkURL(link(q.Get("state")))
	p3Apply(t, posted)
	if exchanges.Load() != 1 || c.syncJobCancel != nil {
		t.Fatal("replaying a consumed callback started a second exchange")
	}
}

func p3WebDAV(t *testing.T) *httptest.Server {
	t.Helper()
	type object struct {
		body []byte
		tag  string
	}
	var mu sync.Mutex
	objects := map[string]object{}
	revision := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		obj, found := objects[r.URL.Path]
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case "GET":
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", obj.tag)
			_, _ = w.Write(obj.body)
		case "PUT":
			if found && obj.tag != r.Header.Get("If-Match") || !found && r.Header.Get("If-None-Match") != "*" {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			revision++
			objects[r.URL.Path] = object{body: body, tag: fmt.Sprintf("%q", fmt.Sprint(revision))}
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestP3SyncControllerConflictReview(t *testing.T) {
	dav := p3WebDAV(t)
	c, posted := p3Controller(t)
	c.OpenSyncSettingsPage()
	const user, password = "p3-object-user", "p3-webdav-shared-password"
	c.SaveWebDAVSyncConfigAsync(dav.URL, user, password)
	p3Wait(t, c, posted)
	if !c.SyncSettings.SyncUnlocked || !c.SyncSettings.EnvelopeInitialized {
		t.Fatal("saving WebDAV did not prepare sync automatically")
	}
	tt := ui.NewTesterWith(c.View, 1200, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	assertSettingsHiddenText(t, tt, password, "同步口令", "恢复密钥")

	ctx := t.Context()
	const localIP, remoteIP = "192.0.2.31", "198.51.100.49"
	hostA, err := c.Store.SaveConnection(ctx, core.Connection{Name: "跳板入口", Host: localIP, Port: 22, Username: p3Email, AuthType: core.AuthAgent})
	p3Must(t, err)
	hostB, err := c.Store.SaveConnection(ctx, core.Connection{Name: "巡检入口", Host: remoteIP, Port: 22, Username: "ops", AuthType: core.AuthAgent})
	p3Must(t, err)
	snippet, err := c.Store.SaveSnippet(ctx, core.Snippet{Title: "巡检命令", Category: "P3", Template: "uptime"})
	p3Must(t, err)
	c.SyncNowAsync()
	p3Wait(t, c, posted)
	if len(c.Connections) != 2 || c.SyncSettings.ServerRev <= 0 || len(c.SyncSettings.Snapshots) != 1 ||
		!strings.Contains(c.SyncSettings.SnapshotNotice, "自动创建快照") {
		t.Fatal("manual sync did not publish the catalog/status")
	}

	peerController, peerPosted := p3Controller(t)
	peerController.SaveWebDAVSyncConfigAsync(dav.URL, user, password)
	p3Wait(t, peerController, peerPosted)
	if !peerController.SyncSettings.SyncUnlocked {
		t.Fatal("a second WebDAV device could not reopen the envelope")
	}
	peer, engine := peerController.Store, peerController.syncEngine
	p3Must(t, engine.SyncOnce(ctx))
	for _, cn := range []core.Connection{hostA, hostB} {
		cn.Port = 2022
		_, err = c.Store.SaveConnection(ctx, cn)
		p3Must(t, err)
		cn.Port = 2222
		_, err = peer.SaveConnection(ctx, cn)
		p3Must(t, err)
	}
	snippet.Template = "df -h " + p3Email
	_, err = c.Store.SaveSnippet(ctx, snippet)
	p3Must(t, err)
	snippet.Template = "df -h " + remoteIP
	_, err = peer.SaveSnippet(ctx, snippet)
	p3Must(t, err)
	p3Must(t, engine.SyncOnce(ctx))
	c.SyncNowAsync()
	p3Wait(t, c, posted)
	if c.SyncSettings.ConflictCount != 3 || !c.SyncConflict.Open || len(c.SyncSettings.Snapshots) != 1 ||
		len(c.SyncConflict.Items[0].Diffs) == 0 {
		t.Fatalf("manual sync did not open three field-diff comparisons or skipped the wrong snapshot: %+v", c.SyncSettings)
	}

	c.SyncConflict.Open = false
	c.SettingsOpen = false
	tt.Frame()
	p3Must(t, tt.Click("云端同步 · 3 项冲突"))
	if !c.SyncConflict.Open {
		t.Fatal("top bar did not open the conflict review")
	}
	for _, size := range syncTestSizes {
		tt.SetSize(size.width, size.height)
		tt.Frame()
		assertSettingsHiddenText(t, tt, localIP, remoteIP, p3Email, "private.example")
		if !tt.HasText("本地与云端数据差异合并") || !tt.HasText("本地版本") || !tt.HasText("云端版本") || !tt.HasText("本地值") {
			t.Fatalf("%s workspace did not render the conflict dialog", size.name)
		}
	}
	tt.SetSize(1200, 800)
	tt.Frame()
	localPort, localTemplate := 2022, "df -h "+p3Email
	changed := c.SyncConflict.Items[0]
	// Edit via the store while the review is open. Accepting the remote
	// version must first refresh the displayed local version, not erase it.
	changedField := "2044"
	if changed.EntityType == "snippet" {
		localTemplate = "df -h --total"
		changedField = localTemplate
		edit := snippet
		edit.Template = localTemplate
		_, err = c.Store.SaveSnippet(ctx, edit)
	} else {
		localPort = 2044
		edit := hostA
		if edit.Name != changed.EntityLabel {
			edit = hostB
		}
		edit.Port = localPort
		_, err = c.Store.SaveConnection(ctx, edit)
	}
	p3Must(t, err)
	p3Must(t, tt.Click("采用云端"))
	p3WaitForJob(t, c, posted)
	tt.Frame()
	if c.SyncSettings.ConflictCount != 3 || !tt.HasText("本地版本已更新") || !tt.HasText(changedField) {
		t.Fatal("a stale review did not preserve the edit and refresh both sides")
	}
	for i, action := range []string{"保留本地", "采用云端", "保留两份"} {
		item := c.SyncConflict.Items[0]
		p3Must(t, tt.Click(action))
		p3Wait(t, c, posted)
		tt.Frame()
		if c.SyncSettings.ConflictCount != 2-i || c.SyncConflict.BusyID != "" {
			t.Fatal("resolution did not refresh the modal and status")
		}
		p3AssertResolved(t, c, item, i, localPort, localTemplate)
	}
	if !tt.HasText("暂无待处理的同步冲突") {
		t.Fatal("the dialog did not reach its resolved state")
	}
	c.SyncConflict.Open = false
	c.OpenSyncSettingsPage()
	if len(c.SyncSettings.Snapshots) != 2 || len(c.SyncSettings.LocalSnapshots) != 1 ||
		c.SyncSettings.ServerRev != c.SyncSettings.RemoteServerRev || c.SyncSettings.HasRemoteUpdate ||
		!strings.HasPrefix(c.SyncSettings.Snapshots[0].Label, "合并同步 · ") {
		t.Fatal("the final conflict did not complete unified sync, refresh inventory and keep the protection snapshot")
	}
	id := c.SyncSettings.Snapshots[0].ID
	conn := p3Connection(t, c.Store, hostA.ID)
	originalPort := conn.Port
	conn.Port = 2999
	_, err = c.Store.SaveConnection(ctx, conn)
	p3Must(t, err)
	c.requestRestoreSyncSnapshot(id)
	if c.PendingCloseGuard == nil || c.SyncSettings.Syncing {
		t.Fatal("snapshot restoration did not gate the overwrite on confirmation")
	}
	c.PendingCloseGuard.OnConfirm()
	c.PendingCloseGuard = nil
	p3Wait(t, c, posted)
	if p3Connection(t, c.Store, hostA.ID).Port != originalPort {
		t.Fatal("restoring the snapshot did not update SQLite")
	}
	if !slices.ContainsFunc(c.Connections, func(cn core.Connection) bool { return cn.ID == hostA.ID && cn.Port == originalPort }) {
		t.Fatal("restoring the snapshot did not reload the workspace")
	}
	p3AssertPrefsClean(t, c, password)
	keyRows, err := c.Store.ListDecryptedSecrets(ctx, c.Vault)
	p3Must(t, err)
	if !slices.ContainsFunc(keyRows, func(row storage.DecryptedSecretRecord) bool {
		defer clear(row.Plaintext)
		return row.Kind == core.SecretSyncKeyMaterial
	}) {
		t.Fatal("the sync engine did not cache the DEK in the Vault")
	}

	c.Close()
	reopened, err := NewController(ctx, c.DataDir)
	p3Must(t, err)
	t.Cleanup(reopened.Close)
	if !reopened.SyncSettings.SyncUnlocked || !reopened.SyncSettings.EnvelopeInitialized ||
		reopened.SyncSettings.Backend != SyncBackendWebDAV {
		t.Fatal("a restarted profile did not silently load its cached key and saved backend")
	}
}

func p3AssertResolved(t *testing.T, c *Controller, item SyncConflictViewItem, action, localPort int, localTemplate string) {
	t.Helper()
	wantPort, wantTemplate := 2222, "df -h 198.51.100.49"
	if action == 0 {
		wantPort, wantTemplate = localPort, localTemplate
	}
	if item.EntityType == "snippet" {
		if !slices.ContainsFunc(c.Snippets, func(sn core.Snippet) bool { return sn.Title == item.EntityLabel && sn.Template == wantTemplate }) {
			t.Fatal("snippet resolution was not applied to the live catalog")
		}
		if action == 2 && !slices.ContainsFunc(c.Snippets, func(sn core.Snippet) bool {
			return sn.Title == item.EntityLabel && sn.Template == "df -h "+p3Email
		}) {
			t.Fatal("keep both did not preserve the local snippet copy")
		}
		return
	}
	if !slices.ContainsFunc(c.Connections, func(cn core.Connection) bool { return cn.Name == item.EntityLabel && cn.Port == wantPort }) {
		t.Fatal("connection resolution was not applied to the live catalog")
	}
	if action == 2 && !slices.ContainsFunc(c.Connections, func(cn core.Connection) bool { return cn.Name == item.EntityLabel && cn.Port == 2022 }) {
		t.Fatal("keep both did not preserve the local connection copy")
	}
}

func TestP3SyncForwardConflictPrivacy(t *testing.T) {
	item := syncConflictPreview(storage.SyncConflict{ID: "forward-fixture", EntityType: "port_forward",
		LocalJSON: `{"payload":{"kind":"L","name":"edge-listener","bind_addr":"edge-listener","bind_port":8080,"target_host":"ssh-gateway","target_port":22}}`})
	if !strings.Contains(item.LocalSummary, "监听地址：edge-listener:8080") {
		t.Fatal("the fixture did not exercise the actual forward preview")
	}
	masked := syncDisplayText(item.LocalSummary, true)
	if !strings.Contains(masked, "监听地址：•••:8080") || strings.Contains(masked, "edge-listener") ||
		strings.Contains(masked, "ssh-gateway") || item.labelHost != "edge-listener" {
		t.Fatal("the forward preview did not mask its single-label endpoints")
	}
}

func TestP3SyncSSEAutoSync(t *testing.T) {
	var envelope mewosync.KeyEnvelope
	var envelopeMu sync.Mutex
	var pullCount, streamCount atomic.Int32
	var head atomic.Int64
	var snapshots []mewosync.SnapshotMeta
	events := make(chan mewosync.SyncEvent, 16)
	streamClosed := make(chan struct{}, 1)
	server := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/auth/login":
			p3JSON(w, http.StatusOK, p3Session(p3Access, p3Refresh))
		case "GET /api/v1/vault/key-envelope":
			envelopeMu.Lock()
			env := envelope
			envelopeMu.Unlock()
			if env.KeyVersion == 0 {
				w.WriteHeader(http.StatusNotFound)
			} else {
				p3JSON(w, http.StatusOK, map[string]any{"envelope": env})
			}
		case "PUT /api/v1/vault/key-envelope":
			var in struct{ Envelope mewosync.KeyEnvelope }
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Envelope.KeyVersion != 1 {
				t.Error("invalid setup envelope")
				w.WriteHeader(http.StatusBadRequest)
				return true
			}
			envelopeMu.Lock()
			envelope = in.Envelope
			envelopeMu.Unlock()
			p3JSON(w, http.StatusOK, in)
		case "POST /api/v1/sync/pull":
			pullCount.Add(1)
			p3JSON(w, http.StatusOK, mewosync.PullResponse{ServerRev: head.Load()})
		case "POST /api/v1/sync/push":
			var in struct{ Records []mewosync.PushRecord }
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return true
			}
			var out mewosync.PushResponse
			for _, r := range in.Records {
				out.Accepted = append(out.Accepted, mewosync.PushAccepted{EntityID: r.EntityID, EntityType: r.EntityType, NewRev: head.Add(1)})
			}
			out.ServerRev = head.Load()
			p3JSON(w, http.StatusOK, out)
		case "GET /api/v1/sync/status":
			serverRev := head.Load()
			at := time.Date(2026, time.December, 8, 12, 30, 0, 0, time.UTC)
			p3JSON(w, http.StatusOK, mewosync.SyncStatus{ServerRev: serverRev, UpdatedAt: &at,
				HasNewerVersion: r.URL.Query().Get("client_rev") != fmt.Sprint(serverRev)})
		case "POST /api/v1/snapshots":
			var req mewosync.CreateSnapshotRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.AutoPrune {
				t.Error("unified auto sync did not request a rotating snapshot")
				w.WriteHeader(http.StatusBadRequest)
				return true
			}
			s := mewosync.SnapshotMeta{ID: "synced-snapshot", Label: req.Label, ServerRev: req.ServerRev, EntityCount: req.EntityCount}
			envelopeMu.Lock()
			snapshots = append(snapshots, s)
			envelopeMu.Unlock()
			p3JSON(w, http.StatusCreated, map[string]any{"snapshot": s})
		case "GET /api/v1/snapshots":
			envelopeMu.Lock()
			defer envelopeMu.Unlock()
			p3JSON(w, http.StatusOK, map[string]any{"snapshots": snapshots})
		case "GET /api/v1/sync/events":
			if r.Header.Get("Authorization") != "Bearer "+p3Access || r.Header.Get("Accept") != "text/event-stream" {
				t.Error("SSE was missing its authenticated subscription headers")
			}
			streamCount.Add(1)
			defer func() { streamClosed <- struct{}{} }()
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			rc := http.NewResponseController(w)
			_ = rc.Flush()
			for {
				select {
				case event := <-events:
					b, _ := json.Marshal(event)
					_, _ = fmt.Fprintf(w, "event: sync_changed\ndata: %s\n\n", b)
					_ = rc.Flush()
				case <-r.Context().Done():
					return true
				}
			}
		default:
			return false
		}
		return true
	})
	c, posted := p3Controller(t)
	c.DirectMewoCloudLoginAsync(server.URL, p3Email, "p3-password")
	p3Wait(t, c, posted)
	p3Apply(t, posted) // subscribing refreshes status even with auto-sync off
	p3Wait(t, c, posted)
	head.Store(3)
	events <- mewosync.SyncEvent{OriginDeviceID: "p3-peer", ServerRev: 3}
	p3Apply(t, posted)
	p3Wait(t, c, posted)
	if c.SyncSettings.ServerRev != 0 || c.SyncSettings.RemoteServerRev != 3 || !c.SyncSettings.HasRemoteUpdate ||
		c.SyncSettings.RemoteUpdatedAtText == "" || pullCount.Load() != 0 {
		t.Fatal("SSE should refresh the remote badge without pulling when auto-sync is off")
	}
	c.SetSyncAutoSync(true)
	if !c.SyncSettings.AutoSync || c.PendingCloseGuard != nil {
		t.Fatal("auto-sync should switch on immediately")
	}
	p3Wait(t, c, posted)
	if last := c.SyncSettings.LastSyncRecord; last.Outcome != "success" || !last.SnapshotCreated || last.ServerRev != head.Load() {
		t.Fatalf("missing automatic sync record: %+v", last)
	}
	if c.syncSSECancel == nil || !c.SyncSettings.AutoSync || !c.SyncSettings.SyncUnlocked {
		t.Fatal("auto sync did not start after normal login and opt-in")
	}
	if c.SyncSettings.ServerRev != head.Load() || c.SyncSettings.HasRemoteUpdate || len(c.SyncSettings.Snapshots) != 1 {
		t.Fatal("auto-sync did not catch up and show the newly created snapshot")
	}

	idle := func(want int32) {
		t.Helper()
		timer := time.NewTimer(2 * syncEventWindow)
		defer timer.Stop()
		for {
			select {
			case apply := <-posted:
				apply()
			case <-timer.C:
				if got := pullCount.Load(); got != want || c.syncJobCancel != nil || streamCount.Load() != 1 {
					t.Fatalf("expected %d pulls and one live SSE stream; got %d pulls and %d streams", want, got, streamCount.Load())
				}
				return
			}
		}
	}
	events <- mewosync.SyncEvent{OriginDeviceID: "p3-desktop", ServerRev: head.Load() + 1}
	idle(1)
	// A peer snapshot changes history without advancing the data revision.
	envelopeMu.Lock()
	snapshots = append(snapshots, mewosync.SnapshotMeta{ID: "peer-snapshot", Label: snapshots[0].Label, ServerRev: head.Load()})
	envelopeMu.Unlock()
	events <- mewosync.SyncEvent{OriginDeviceID: "p3-peer", ServerRev: head.Load(), EventType: "snapshot_created", SnapshotID: "peer-snapshot"}
	p3Apply(t, posted)
	p3Wait(t, c, posted)
	if len(c.SyncSettings.Snapshots) != 2 || pullCount.Load() != 1 {
		t.Fatal("same-revision snapshot event did not refresh history independently of pull")
	}
	for range 5 {
		events <- mewosync.SyncEvent{OriginDeviceID: "p3-peer", ServerRev: head.Add(1)}
	}
	idle(2)

	c.Close()
	select {
	case <-streamClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("closing the controller left the SSE subscription open")
	}
}

func TestP3SyncControllerBatchStrategies(t *testing.T) {
	ctx := t.Context()
	dav := p3WebDAV(t)
	a, aPosted := p3Controller(t)
	b, bPosted := p3Controller(t)
	a.SaveWebDAVSyncConfigAsync(dav.URL, "fixture-user", "fixture-password")
	p3Wait(t, a, aPosted)
	host, err := a.Store.SaveConnection(ctx, core.Connection{Name: "Gateway", Host: "gateway.test", Port: 22})
	p3Must(t, err)
	savePreference := func(c *Controller, size int, dir string) {
		t.Helper()
		p3Must(t, c.Store.SetPreference(ctx, storage.SyncUIPreferenceKey, map[string]any{
			"term_font_size": size, "local_default_dir": dir,
		}))
	}
	savePreference(a, 14, "a-local-directory")
	a.SyncNowAsync()
	p3Wait(t, a, aPosted)
	first := a.SyncSettings.Snapshots[0]
	a.SyncNowAsync()
	p3Wait(t, a, aPosted)
	if len(a.SyncSettings.Snapshots) != 1 || a.SyncSettings.SnapshotNotice != "本地无新内容，未创建新快照" ||
		len(a.Toasts) == 0 || a.Toasts[0].Kind != ToastInfo {
		t.Fatal("an unchanged sync should report the skip without creating another snapshot")
	}
	b.SaveWebDAVSyncConfigAsync(dav.URL, "fixture-user", "fixture-password")
	p3Wait(t, b, bPosted)
	p3Must(t, b.syncEngine.SyncOnce(ctx))
	makeConflicts := func(localPort, peerPort, localFont, peerFont int) {
		t.Helper()
		host.Port = localPort
		_, err := a.Store.SaveConnection(ctx, host)
		p3Must(t, err)
		host.Port = peerPort
		_, err = b.Store.SaveConnection(ctx, host)
		p3Must(t, err)
		savePreference(a, localFont, "a-local-directory")
		savePreference(b, peerFont, "b-local-directory")
		p3Must(t, b.syncEngine.SyncOnce(ctx))
		a.SyncNowAsync()
		p3Wait(t, a, aPosted)
		if !a.SyncConflict.Open || a.SyncSettings.ConflictCount != 2 ||
			!slices.ContainsFunc(a.SyncConflict.Items, func(item SyncConflictViewItem) bool {
				return item.EntityType == "preference" && len(item.Diffs) == 1 && item.Diffs[0].Label == "终端字号"
			}) {
			t.Fatal("did not get both host and portable terminal preference conflicts")
		}
	}

	makeConflicts(2022, 2222, 16, 18)
	last := a.SyncSettings.LastSyncRecord
	if last.Outcome != "conflict" || last.ConflictCount != 2 {
		t.Fatalf("missing conflict result: %+v", last)
	}
	a.SetSyncBackend(SyncBackendS3)
	p3WaitForJob(t, a, aPosted)
	if !a.SyncSettings.StatusIsError || a.SyncSettings.Backend != SyncBackendWebDAV ||
		a.PendingCloseGuard != nil || a.SyncSettings.LastSyncRecord != last || a.SyncSettings.ConflictCount != 2 {
		t.Fatal("switch failed to protect unmerged records or changed the latest sync result")
	}
	a.requestResolveAllSyncConflicts("use_remote")
	if a.PendingCloseGuard == nil || a.SyncSettings.Syncing || p3Connection(t, a.Store, host.ID).Port != 2022 {
		t.Fatal("batch cloud overwrite was not gated on confirmation")
	}
	a.PendingCloseGuard.OnConfirm()
	a.PendingCloseGuard = nil
	p3Wait(t, a, aPosted)
	st := &a.SyncSettings
	if st.ConflictCount != 0 || st.ServerRev != st.RemoteServerRev || st.HasRemoteUpdate ||
		p3Connection(t, a.Store, host.ID).Port != 2222 || a.Prefs.TermFontSize != 18 ||
		len(st.Snapshots) != 2 || st.Snapshots[1].ID != first.ID || !strings.HasPrefix(st.Snapshots[0].Label, "合并前保护快照") ||
		len(st.LocalSnapshots) != 1 || st.LocalSnapshots[0].CloudMirrorID != st.Snapshots[0].ID {
		t.Fatalf("cloud batch did not protect data, apply preferences, and refresh version/inventory: %+v", st)
	}
	var raw map[string]any
	_, err = a.Store.GetPreference(ctx, storage.SyncUIPreferenceKey, &raw)
	p3Must(t, err)
	if raw["local_default_dir"] != "a-local-directory" {
		t.Fatal("a peer's machine-local preference overwrote this device")
	}
	protectionID := st.Snapshots[0].ID
	a.SyncConflict.Open = false

	makeConflicts(2323, 2424, 20, 19)
	a.ResolveAllSyncConflictsAsync("keep_local")
	p3Wait(t, a, aPosted)
	if st.ConflictCount != 0 || !st.RemoteStatusKnown || st.ServerRev != st.RemoteServerRev ||
		st.HasRemoteUpdate || len(st.Snapshots) != 3 || !strings.HasPrefix(st.Snapshots[0].Label, "合并同步 · ") {
		t.Fatal("batch keep-local did not sync and create a merge snapshot")
	}
	p3Must(t, b.syncEngine.SyncOnce(ctx))
	if p3Connection(t, b.Store, host.ID).Port != 2323 {
		t.Fatal("peer did not receive the batch keep-local result")
	}
	// The history entry still restores its local copy if the server goes
	// offline right before the user confirms the rollback.
	dav.Close()
	a.SetSyncBackend(SyncBackendS3)
	p3Wait(t, a, aPosted)
	if len(st.LocalSnapshots) == 0 || st.LocalSnapshots[0].CloudMirrorID != protectionID {
		t.Fatal("switch pruned the latest local protection snapshot")
	}
	a.requestRestoreSyncSnapshot(protectionID)
	a.PendingCloseGuard.OnConfirm()
	a.PendingCloseGuard = nil
	p3Wait(t, a, aPosted)
	if p3Connection(t, a.Store, host.ID).Port != 2022 || a.Prefs.TermFontSize != 16 {
		t.Fatal("history did not restore the local protection copy while offline")
	}
}

func TestP3SyncStatusFallsBackOnlyForMissingEndpoint(t *testing.T) {
	ctx := t.Context()
	at := time.Date(2026, 12, 8, 12, 30, 0, 0, time.UTC)
	var statusCode atomic.Int32
	statusCode.Store(http.StatusNotFound)
	var pulls atomic.Int32
	server := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/sync/status":
			if r.URL.RawQuery != "client_rev=4" {
				t.Error("sync status did not query the local cursor")
			}
			w.WriteHeader(int(statusCode.Load()))
		case "POST /api/v1/sync/pull":
			pulls.Add(1)
			var body map[string]int
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["since_rev"] != 4 || body["limit"] != 1 {
				t.Error("legacy version fallback should use a single-head pull")
			}
			p3JSON(w, http.StatusOK, mewosync.PullResponse{ServerRev: 5,
				Records: []mewosync.SyncRecord{{Rev: 5, UpdatedAtMS: at.UnixMilli()}}})
		default:
			return false
		}
		return true
	})
	remote, err := mewosync.NewMewoCloudProvider(server.URL, server.Client())
	p3Must(t, err)
	status, err := inspectRemoteSyncStatus(ctx, remote, 4)
	p3Must(t, err)
	if status.ServerRev != 5 || !status.HasNewerVersion || status.UpdatedAt == nil || !status.UpdatedAt.Equal(at) {
		t.Fatalf("fallback status was not derived from the pulled head: %+v", status)
	}
	statusCode.Store(http.StatusUnauthorized)
	if _, err = inspectRemoteSyncStatus(ctx, remote, 4); err == nil || pulls.Load() != 1 {
		t.Fatal("authorization failure was hidden by the legacy fallback")
	}
}
