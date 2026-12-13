package sync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"mewossh/internal/vault"
)

type MewoCloudProvider struct {
	base        *url.URL
	client      *http.Client
	eventClient *http.Client
	mu          sync.RWMutex
	refreshMu   sync.Mutex
	session     AuthSession
	onRefresh   func(context.Context, AuthSession) error
}

var _ RemoteProvider = (*MewoCloudProvider)(nil)

func NewMewoCloudProvider(endpoint string, client *http.Client) (*MewoCloudProvider, error) {
	u, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	// Accept either the server origin (possibly behind a path prefix) or an
	// already-versioned API base.
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/api/v1") {
		base := atPath(u, "api/v1")
		u = &base
	}
	return &MewoCloudProvider{base: u, client: remoteClient(client, false), eventClient: remoteClient(client, true)}, nil
}

func (p *MewoCloudProvider) SetSession(session AuthSession) {
	p.mu.Lock()
	p.session = session
	p.mu.Unlock()
}

func (p *MewoCloudProvider) Session() AuthSession {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.session
}

// SetRefreshCallback installs a persistence hook for the rotated session.
// Concurrent 401s share one refresh; the original request is retried once.
// The hook should store the new tokens in the local Vault.
func (p *MewoCloudProvider) SetRefreshCallback(fn func(context.Context, AuthSession) error) {
	p.mu.Lock()
	p.onRefresh = fn
	p.mu.Unlock()
}

func (p *MewoCloudProvider) request(ctx context.Context, method, route, op, token string, encoded []byte, stream bool, query url.Values) (*http.Response, error) {
	u := atPath(p.base, route)
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(encoded))
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	if encoded != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := p.client
	if stream {
		client = p.eventClient
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, transportError(ctx, op, err)
	}
	return res, nil
}

func (p *MewoCloudProvider) requestAuth(ctx context.Context, method, route, op string, encoded []byte, stream bool, query url.Values) (*http.Response, error) {
	s := p.Session()
	res, err := p.request(ctx, method, route, op, s.AccessToken, encoded, stream, query)
	if err != nil || res.StatusCode != http.StatusUnauthorized || s.RefreshToken == "" {
		return res, err
	}
	res.Body.Close()
	if err := p.refreshExpired(ctx, s); err != nil {
		return nil, err
	}
	return p.request(ctx, method, route, op, p.Session().AccessToken, encoded, stream, query)
}

func (p *MewoCloudProvider) json(ctx context.Context, method, route, op string, auth bool, status int, in, out any, query ...url.Values) error {
	var b []byte
	if in != nil {
		var err error
		b, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	var res *http.Response
	var err error
	var params url.Values
	if len(query) > 0 {
		params = query[0]
	}
	if auth {
		res, err = p.requestAuth(ctx, method, route, op, b, false, params)
	} else {
		res, err = p.request(ctx, method, route, op, "", b, false, params)
	}
	if err != nil {
		return err
	}
	if res.StatusCode != status {
		return cloudHTTPError(res, op)
	}
	limit := int64(maxResponseBytes)
	if method == http.MethodGet && strings.HasPrefix(route, "snapshots/") {
		limit = maxSnapshotJSONBytes
	}
	return readJSON(ctx, res, op, out, limit)
}

func cloudHTTPError(res *http.Response, op string) *HTTPError {
	defer res.Body.Close()
	err := &HTTPError{StatusCode: res.StatusCode, operation: op}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&body) == nil {
		err.Code = body.Error.Code
		err.ServerMessage = vault.SanitizeLogText(body.Error.Message)
	}
	return err
}

func (p *MewoCloudProvider) GetAuthConfig(ctx context.Context) (AuthConfig, error) {
	var out AuthConfig
	err := p.json(ctx, http.MethodGet, "auth/config", "MewoCloud 登录配置", false, http.StatusOK, nil, &out)
	return out, err
}

func (p *MewoCloudProvider) SendEmailCode(ctx context.Context, email, purpose string, captcha *CaptchaPayload) (EmailCodeResponse, error) {
	var out EmailCodeResponse
	body := struct {
		Email   string          `json:"email"`
		Purpose string          `json:"purpose"`
		Captcha *CaptchaPayload `json:"captcha,omitempty"`
	}{email, purpose, captcha}
	err := p.json(ctx, http.MethodPost, "auth/email/send-code", "MewoCloud 发送验证码", false, http.StatusOK, body, &out)
	return out, err
}

func (p *MewoCloudProvider) VerifyEmailCode(ctx context.Context, email, code, purpose string) (EmailVerifyResponse, error) {
	var out EmailVerifyResponse
	body := map[string]string{"email": email, "code": code, "purpose": purpose}
	err := p.json(ctx, http.MethodPost, "auth/email/verify", "MewoCloud 验证邮箱", false, http.StatusOK, body, &out)
	return out, err
}

func (p *MewoCloudProvider) CreateCaptchaChallenge(ctx context.Context, purpose string) (CaptchaChallenge, error) {
	var out CaptchaChallenge
	err := p.json(ctx, http.MethodPost, "auth/captcha/challenge", "MewoCloud 创建安全验证", false, http.StatusCreated,
		map[string]string{"purpose": purpose}, &out)
	if err == nil && !safeSegment(out.ChallengeID) {
		return CaptchaChallenge{}, ErrInvalidRemote
	}
	return out, err
}

func (p *MewoCloudProvider) GetCaptchaStatus(ctx context.Context, challengeID string) (CaptchaStatus, error) {
	var out CaptchaStatus
	err := p.json(ctx, http.MethodGet, "auth/captcha/status", "MewoCloud 安全验证", false, http.StatusOK, nil, &out,
		url.Values{"challenge": {challengeID}})
	return out, err
}

func (p *MewoCloudProvider) GetBillingPlan(ctx context.Context) (BillingPlanInfo, error) {
	var out BillingPlanInfo
	err := p.json(ctx, http.MethodGet, "billing/plan", "MewoCloud 套餐", true, http.StatusOK, nil, &out)
	return out, err
}

type deviceRequest struct {
	DeviceName string `json:"device_name"`
	OS         string `json:"os"`
}

type loginRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	RememberMe bool   `json:"remember_me"`
	deviceRequest
	AuthOptions
}

func (p *MewoCloudProvider) Register(ctx context.Context, email, password, displayName, deviceName, os string) (AuthSession, error) {
	return p.RegisterWithOptions(ctx, email, password, displayName, deviceName, os, AuthOptions{})
}

func (p *MewoCloudProvider) RegisterWithOptions(ctx context.Context, email, password, displayName, deviceName, os string, opts AuthOptions) (AuthSession, error) {
	body := struct {
		loginRequest
		DisplayName string `json:"display_name"`
	}{loginRequest{email, password, true, deviceRequest{deviceName, os}, opts}, displayName}
	return p.startSession(ctx, "auth/register", "MewoCloud 注册", http.StatusCreated, body)
}

func (p *MewoCloudProvider) Login(ctx context.Context, email, password, deviceName, os string) (AuthSession, error) {
	return p.LoginWithOptions(ctx, email, password, deviceName, os, AuthOptions{})
}

func (p *MewoCloudProvider) LoginWithOptions(ctx context.Context, email, password, deviceName, os string, opts AuthOptions) (AuthSession, error) {
	return p.startSession(ctx, "auth/login", "MewoCloud 登录", http.StatusOK,
		loginRequest{email, password, true, deviceRequest{deviceName, os}, opts})
}

func (p *MewoCloudProvider) ExchangeDesktopCode(ctx context.Context, code, verifier, deviceName, os string) (AuthSession, error) {
	body := struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		deviceRequest
	}{code, verifier, deviceRequest{deviceName, os}}
	return p.startSession(ctx, "auth/desktop/exchange", "MewoCloud 桌面授权", http.StatusOK, body)
}

func (p *MewoCloudProvider) readSession(ctx context.Context, route, op string, status int, body any) (AuthSession, error) {
	var session AuthSession
	if err := p.json(ctx, http.MethodPost, route, op, false, status, body, &session); err != nil {
		return AuthSession{}, err
	}
	if session.AccessToken == "" || session.RefreshToken == "" || session.DeviceID == "" {
		return AuthSession{}, ErrInvalidRemote
	}
	return session, nil
}

func (p *MewoCloudProvider) startSession(ctx context.Context, route, op string, status int, body any) (AuthSession, error) {
	session, err := p.readSession(ctx, route, op, status, body)
	if err == nil {
		p.SetSession(session)
	}
	return session, err
}

func (p *MewoCloudProvider) refresh(ctx context.Context, token string) (AuthSession, error) {
	body := struct {
		Token string `json:"refresh_token"`
	}{token}
	return p.readSession(ctx, "auth/refresh", "MewoCloud 刷新登录", http.StatusOK, body)
}

func (p *MewoCloudProvider) Refresh(ctx context.Context, refreshToken string) (AuthSession, error) {
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	session, err := p.refresh(ctx, refreshToken)
	if err == nil {
		p.SetSession(session)
	}
	return session, err
}

func (p *MewoCloudProvider) refreshExpired(ctx context.Context, stale AuthSession) error {
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	current := p.Session()
	if current.AccessToken != stale.AccessToken || current.RefreshToken != stale.RefreshToken {
		if current.AccessToken == "" || current.DeviceID != stale.DeviceID || current.User.ID != stale.User.ID {
			return ErrUnauthorized
		}
		return nil
	}
	next, err := p.refresh(ctx, stale.RefreshToken)
	if err != nil {
		return err
	}
	if next.DeviceID != stale.DeviceID && stale.DeviceID != "" ||
		next.User.ID != stale.User.ID && stale.User.ID != "" {
		return ErrInvalidRemote
	}
	p.mu.Lock()
	if p.session != current {
		p.mu.Unlock()
		return ErrUnauthorized
	}
	p.session = next
	hook := p.onRefresh
	p.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, next); err != nil {
			return errors.New("sync: 登录已刷新，本地凭据保存失败")
		}
	}
	return nil
}

func (p *MewoCloudProvider) Logout(ctx context.Context) error {
	if err := p.json(ctx, http.MethodPost, "auth/logout", "MewoCloud 退出登录", true, http.StatusNoContent, nil, nil); err != nil {
		return err
	}
	p.SetSession(AuthSession{})
	return nil
}

func (p *MewoCloudProvider) Me(ctx context.Context) (AccountInfo, error) {
	var out AccountInfo
	err := p.json(ctx, http.MethodGet, "auth/me", "MewoCloud 账号", true, http.StatusOK, nil, &out)
	return out, err
}

func (p *MewoCloudProvider) ListDevices(ctx context.Context) ([]DeviceInfo, error) {
	var out struct {
		Devices []DeviceInfo `json:"devices"`
	}
	err := p.json(ctx, http.MethodGet, "devices", "MewoCloud 设备列表", true, http.StatusOK, nil, &out)
	return out.Devices, err
}

func (p *MewoCloudProvider) RevokeDevice(ctx context.Context, id string) error {
	if !safeSegment(id) {
		return ErrRemoteNotFound
	}
	return p.json(ctx, http.MethodDelete, "devices/"+id, "MewoCloud 撤销设备", true, http.StatusNoContent, nil, nil)
}

type envelopeResponse struct {
	Envelope KeyEnvelope `json:"envelope"`
}

func (p *MewoCloudProvider) GetKeyEnvelope(ctx context.Context) (KeyEnvelope, error) {
	var out envelopeResponse
	err := p.json(ctx, http.MethodGet, "vault/key-envelope", "MewoCloud 下载密钥信封", true, http.StatusOK, nil, &out)
	return out.Envelope, err
}

func (p *MewoCloudProvider) PutKeyEnvelope(ctx context.Context, env KeyEnvelope, expectedVersion int64) (KeyEnvelope, error) {
	body := struct {
		Envelope        KeyEnvelope `json:"envelope"`
		ExpectedVersion int64       `json:"expected_version"`
	}{env, expectedVersion}
	var out envelopeResponse
	err := p.json(ctx, http.MethodPut, "vault/key-envelope", "MewoCloud 上传密钥信封", true, http.StatusOK, body, &out)
	return out.Envelope, err
}

func (p *MewoCloudProvider) Pull(ctx context.Context, sinceRev int64, limit int) (PullResponse, error) {
	body := struct {
		SinceRev int64 `json:"since_rev"`
		Limit    int   `json:"limit"`
	}{sinceRev, limit}
	var out PullResponse
	err := p.json(ctx, http.MethodPost, "sync/pull", "MewoCloud 拉取", true, http.StatusOK, body, &out)
	return out, err
}

func (p *MewoCloudProvider) GetSyncStatus(ctx context.Context, clientRev int64) (SyncStatus, error) {
	var status SyncStatus
	query := url.Values{"client_rev": {strconv.FormatInt(clientRev, 10)}}
	err := p.json(ctx, http.MethodGet, "sync/status", "MewoCloud 同步状态", true, http.StatusOK, nil, &status, query)
	return status, err
}

func (p *MewoCloudProvider) Push(ctx context.Context, records []PushRecord) (PushResponse, error) {
	body := struct {
		Records []PushRecord `json:"records"`
	}{records}
	var out PushResponse
	err := p.json(ctx, http.MethodPost, "sync/push", "MewoCloud 推送", true, http.StatusOK, body, &out)
	return out, err
}

func (p *MewoCloudProvider) ListSnapshots(ctx context.Context) ([]SnapshotMeta, error) {
	var out struct {
		Snapshots []SnapshotMeta `json:"snapshots"`
	}
	err := p.json(ctx, http.MethodGet, "snapshots", "MewoCloud 快照列表", true, http.StatusOK, nil, &out)
	return out.Snapshots, err
}

func (p *MewoCloudProvider) CreateSnapshot(ctx context.Context, req CreateSnapshotRequest) (SnapshotMeta, error) {
	var out struct {
		Snapshot SnapshotMeta `json:"snapshot"`
	}
	err := p.json(ctx, http.MethodPost, "snapshots", "MewoCloud 创建快照", true, http.StatusCreated, req, &out)
	return out.Snapshot, err
}

func (p *MewoCloudProvider) GetSnapshot(ctx context.Context, id string) (SnapshotPayload, error) {
	if !safeSegment(id) {
		return SnapshotPayload{}, ErrRemoteNotFound
	}
	var out SnapshotPayload
	err := p.json(ctx, http.MethodGet, "snapshots/"+id, "MewoCloud 下载快照", true, http.StatusOK, nil, &out)
	return out, err
}

func (p *MewoCloudProvider) DeleteSnapshot(ctx context.Context, id string) error {
	if !safeSegment(id) {
		return ErrRemoteNotFound
	}
	return p.json(ctx, http.MethodDelete, "snapshots/"+id, "MewoCloud 删除快照", true, http.StatusNoContent, nil, nil)
}

// SubscribeEvents opens one SSE stream. The channel closes on disconnect or
// cancellation; the caller can pull and resubscribe to recover missed events.
func (p *MewoCloudProvider) SubscribeEvents(ctx context.Context) (<-chan SyncEvent, error) {
	const op = "MewoCloud 同步通知"
	res, err := p.requestAuth(ctx, http.MethodGet, "sync/events", op, nil, true, nil)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, &HTTPError{StatusCode: res.StatusCode, operation: op}
	}
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if mediaType != "text/event-stream" {
		res.Body.Close()
		return nil, ErrInvalidRemote
	}
	out := make(chan SyncEvent, 1)
	go func() {
		defer close(out)
		defer res.Body.Close()
		scan := bufio.NewScanner(res.Body)
		var name string
		var data strings.Builder
		for scan.Scan() {
			line := scan.Text()
			if line == "" {
				if name == "sync_changed" && data.Len() > 0 {
					var ev SyncEvent
					if json.Unmarshal([]byte(data.String()), &ev) == nil && ev.ServerRev >= 0 &&
						(ev.ServerRev > 0 || ev.EventType != "" || ev.SnapshotID != "") {
						select {
						case out <- ev:
						case <-ctx.Done():
							return
						}
					}
				}
				name = ""
				data.Reset()
				continue
			}
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				if data.Len()+len(value)+1 > 64<<10 {
					return
				}
				data.WriteString(value)
				data.WriteByte('\n')
			}
		}
	}()
	return out, nil
}
