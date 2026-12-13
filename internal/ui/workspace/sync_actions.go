package workspace

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/storage"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
)

type syncPKCE struct {
	verifier, state, serverURL, webURL, deviceName string
	expires                                        time.Time
}

type syncJobKind uint8

const (
	syncJobActivity syncJobKind = iota
	syncJobOnce
	syncJobAuth
	syncJobUnlock
	syncJobConflict
	syncJobInventory
)

func (c *Controller) syncSettingsCallbacks() SyncSettingsCallbacks {
	return SyncSettingsCallbacks{
		PrivacyMask: c.PrivacyMask, OnChangeBackend: c.SetSyncBackend,
		OnOpenAuth: c.OpenAuthModal, OnLogout: c.MewoCloudLogoutAsync, OnOpenWebConsole: c.OpenMewoCloudWebConsole,
		OnOpenProPlan: c.OpenProPlanModal, CurrentPlan: c.ProPlanModal.plan.CurrentPlan,
		OnSaveS3Config: c.SaveS3SyncConfigAsync, OnSaveWebDAVConfig: c.SaveWebDAVSyncConfigAsync,
		OnOpenConflicts: c.OpenSyncConflictsModal, OnToggleAutoSync: c.SetSyncAutoSync, OnDetach: c.requestDetachSync,
		OnSyncNow:         c.SyncNowAsync,
		OnRestoreSnapshot: c.requestRestoreSyncSnapshot, OnRevokeDevice: c.RevokeSyncDeviceAsync,
	}
}

func (c *Controller) OpenSyncSettingsPage() { c.openSettingsPage(settingsDataSync) }

func (c *Controller) OpenSyncConflictsModal() {
	c.ShowTransfers = false
	c.SyncConflict.Open = true
	if c.SyncConflict.BusyID == "" {
		c.SyncConflict.ErrorMsg = ""
		if c.SyncSettings.ConflictCount > 0 && !c.SyncSettings.SyncUnlocked {
			switch {
			case c.Vault != nil && c.Vault.IsLocked():
				c.SyncConflict.ErrorMsg = trUI("请先解锁保险箱")
			case c.SyncSettings.Backend == SyncBackendOff:
				c.SyncConflict.ErrorMsg = trUI("请先启用原同步后端")
			case c.SyncSettings.Backend == SyncBackendMewoCloud && !c.SyncSettings.SignedIn:
				c.SyncConflict.ErrorMsg = trUI("请先登录 MewoCloud")
			default:
				c.SyncConflict.ErrorMsg = trUI("请先在「数据与同步」中重试同步")
			}
		}
	}
}

func (c *Controller) syncCanStart() bool {
	return c.syncContext != nil && c.syncContext.Err() == nil && c.syncJobCancel == nil
}

// One foreground sync job owns configuration and engine changes. Workers take
// UI snapshots before starting, and return a delta to be applied on the UI.
func (c *Controller) runSyncJob(kind syncJobKind, loading, success string, stopAuto bool,
	work func(context.Context) (apply func(), err error), feedback ...func() (ToastKind, string)) bool {
	if !c.syncCanStart() {
		return false
	}
	var stopped <-chan struct{}
	if stopAuto {
		stopped = c.stopSyncSSEWatcher()
	}
	ctx, cancel := context.WithCancel(c.syncContext)
	c.syncJobCancel = cancel
	st := &c.SyncSettings
	st.BusyAuth = kind == syncJobAuth
	st.BusyUnlock = kind == syncJobUnlock
	st.Syncing = kind == syncJobActivity || kind == syncJobOnce || kind == syncJobConflict
	st.CheckingStatus = kind == syncJobInventory
	if !st.CheckingStatus {
		st.StatusText, st.StatusIsError = "", false
		st.needsDetach = false
	}
	toast := ""
	if loading != "" {
		toast = c.PushToast(ToastLoading, loading)
	}
	c.syncWorkers.Add(1)
	go func() {
		if stopped != nil {
			<-stopped
		}
		apply, err := work(ctx)
		c.syncWorkers.Done() // no worker waits for a posted frame during Close
		if c.syncContext.Err() != nil {
			return
		}
		c.PostUI(func() {
			if c.syncContext.Err() != nil {
				return
			}
			canceled := ctx.Err() != nil
			cancel()
			c.syncJobCancel = nil
			st.BusyAuth, st.BusyUnlock, st.Syncing = false, false, false
			st.CheckingStatus = false
			c.SyncConflict.BusyID = ""
			if apply != nil {
				apply()
			}
			if c.Vault.IsLocked() {
				c.clearSyncVaultView()
			} else if _, cloud := c.syncRemote.(*mewosync.MewoCloudProvider); cloud && errors.Is(err, mewosync.ErrUnauthorized) {
				c.stopSyncSSEWatcher()
				c.installSyncRemote(c.syncEngine, nil)
				st.SyncUnlocked = false
			}
			switch {
			case canceled:
				c.DismissToast(toast)
			case err != nil:
				c.syncFailure(toast, err)
			case toast != "":
				kind, text := ToastSuccess, success
				if len(feedback) > 0 {
					kind, text = feedback[0]()
				}
				c.FinishToast(toast, kind, text)
			}
			if c.syncRefreshNeeded {
				c.syncRefreshNeeded = false
				c.RefreshSyncStateAsync()
			}
			if c.canWatchSync() {
				c.startSyncSSEWatcher()
				c.runQueuedAutoSync()
			} else {
				c.stopSyncSSEWatcher()
			}
		})
	}()
	return true
}

func syncActionError(err error) string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) && len(joined.Unwrap()) > 0 {
		return syncActionError(joined.Unwrap()[0])
	}
	switch {
	case errors.Is(err, storage.ErrSyncConflictsPending), errors.Is(err, mewosync.ErrPendingConflicts):
		return trUI("请先处理待解决的同步冲突")
	case errors.Is(err, vault.ErrVaultLocked):
		return trUI("请先解锁保险箱")
	case errors.Is(err, mewosync.ErrSyncKeyLocked):
		return trUI("本机缺少原同步凭据，请在已同步的设备上继续使用")
	case errors.Is(err, mewosync.ErrUnauthorized):
		return trUI("MewoCloud 登录已失效，请重新登录")
	case errors.Is(err, context.DeadlineExceeded):
		return trUI("同步请求超时，请重试")
	case err != nil && strings.HasPrefix(err.Error(), "sync: "):
		return vault.SanitizeLogText(strings.TrimPrefix(err.Error(), "sync: "))
	default:
		return trUI("同步操作失败，请重试")
	}
}

func (c *Controller) syncFailure(toast string, err error) {
	msg := syncDisplayText(syncActionError(err), c.PrivacyMask)
	c.SyncSettings.StatusText, c.SyncSettings.StatusIsError = msg, true
	c.SyncSettings.needsDetach = errors.Is(err, mewosync.ErrDestinationChanged)
	c.FinishToast(toast, ToastError, msg)
}

func (c *Controller) syncDestinationAllowed(backend SyncBackendChoice) bool {
	return c.syncBinding == "" || c.syncBinding == SyncBackendOff || c.syncBinding == backend
}

func (c *Controller) SetSyncBackend(choice SyncBackendChoice) {
	if !c.syncCanStart() || choice == c.SyncSettings.Backend {
		return
	}
	switch choice {
	case SyncBackendOff, SyncBackendMewoCloud, SyncBackendS3, SyncBackendWebDAV:
	default:
		return
	}
	reset := choice != SyncBackendOff && !c.syncDestinationAllowed(choice)
	c.switchSyncBackend(choice, reset, trUI("正在切换同步后端…"), trUI("已切换同步后端"))
}

func (c *Controller) switchSyncBackend(choice SyncBackendChoice, reset bool, loading, success string) {
	c.pendingPKCE = syncPKCE{}
	c.SyncSettings.clearSyncDrafts()
	cfg := c.syncCfg
	cfg.Backend = mewosync.BackendMode(choice)
	// Move the selection on tap. The committed config stays intact until the
	// worker succeeds; roll the selection back if the conflict guard fires.
	c.SyncSettings.Backend = choice
	c.runSyncJob(syncJobActivity, loading, success, true, func(ctx context.Context) (func(), error) {
		revert := func() { c.SyncSettings.Backend = SyncBackendChoice(c.syncCfg.Backend) }
		if cfg.DeviceID == "" && (choice == SyncBackendS3 || choice == SyncBackendWebDAV) {
			cfg.DeviceID = storage.NewID("dev")
		}
		if reset {
			if err := c.Store.ResetSyncTracking(ctx); err != nil {
				return revert, err
			}
		}
		apply, err := c.saveSyncTarget(ctx, cfg, "", "")
		if apply == nil {
			return revert, err
		}
		return apply, err
	})
}

func (c *Controller) SetSyncAutoSync(enabled bool) {
	if !c.syncCanStart() || enabled == c.syncCfg.AutoSync || c.syncCfg.Backend == mewosync.BackendOff {
		return
	}
	cfg := c.syncCfg
	cfg.AutoSync = enabled
	msg := trUI("已关闭自动同步")
	if enabled {
		msg = trUI("已开启自动同步")
	}
	c.SyncSettings.AutoSync = enabled
	c.runSyncJob(syncJobActivity, trUI("正在保存同步设置…"), msg, !enabled, func(ctx context.Context) (func(), error) {
		if err := c.Store.SetPreference(ctx, mewosync.ConfigPreferenceKey, cfg); err != nil {
			return func() { c.SyncSettings.AutoSync = c.syncCfg.AutoSync }, err
		}
		return func() {
			c.syncCfg.AutoSync, c.SyncSettings.AutoSync = enabled, enabled
			c.syncAutoQueued = enabled
		}, nil
	})
}

func (c *Controller) requestDetachSync() {
	if !c.syncCanStart() || !c.SyncSettings.Associated {
		return
	}
	c.switchSyncBackend(SyncBackendOff, true, trUI("正在解除同步关联…"), trUI("已解除同步关联"))
}

func normalizeSyncServer(server string) string {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		server = defaultSyncServerURL
	}
	return strings.TrimSuffix(server, "/api/v1")
}

func syncWebURL(server, web string) string {
	if web = strings.TrimRight(strings.TrimSpace(web), "/"); web != "" {
		return web
	}
	return normalizeSyncServer(server)
}

func (c *Controller) cloudLoginProblem(server, web string) error {
	switch {
	case !c.syncCanStart() || c.SyncSettings.SignedIn:
		return errors.New(trUI("sync: 请等待当前操作完成"))
	case c.Vault.IsLocked():
		return vault.ErrVaultLocked
	case !validAIBaseURL(server) || !validAIBaseURL(syncWebURL(server, web)):
		return errors.New(trUI("sync: MewoCloud 连接配置无效"))
	case !c.syncDestinationAllowed(SyncBackendMewoCloud) ||
		c.syncBinding == SyncBackendMewoCloud && normalizeSyncServer(c.syncCfg.MewoCloud.Endpoint) != server:
		return mewosync.ErrDestinationChanged
	default:
		return nil
	}
}

func (c *Controller) StartMewoCloudBrowserLogin() {
	c.startMewoCloudBrowserLogin(defaultSyncServerURL, "", mygo.Shell.OpenExternal)
}

func (c *Controller) startMewoCloudBrowserLogin(server, web string, open func(string) error) {
	c.startCloudOAuth(server, web, "", open)
}

func (c *Controller) startCloudOAuth(server, web, provider string, open func(string) error) {
	if provider != "" && provider != "github" && provider != "google" {
		return
	}
	server = normalizeSyncServer(server)
	if err := c.cloudLoginProblem(server, web); err != nil {
		c.reportCloudAuthFailure(err, c.IsAuthModalOpen())
		return
	}
	st := &c.SyncSettings.AuthModal
	st.ClearSecrets()
	st.FieldError, st.ServerError = "", ""
	fromModal, edit := st.Open, st.secretEdit
	device := c.SyncSettings.DeviceName
	c.pendingPKCE = syncPKCE{}
	// Publish the pending request before opening the browser so a fast callback can match it.
	c.runSyncJob(syncJobAuth, "", "", true, func(ctx context.Context) (func(), error) {
		verifier, challenge, state, err := mewosync.GeneratePKCE()
		if err != nil {
			return nil, err
		}
		query := url.Values{"state": {state}, "code_challenge": {challenge}, "device_name": {device}, "os": {runtime.GOOS}}
		next := "/auth/desktop?" + query.Encode()
		target := syncWebURL(server, web) + next
		if provider != "" {
			target = server + "/api/v1/auth/oauth/" + provider + "/start?" + url.Values{"next": {next}}.Encode()
		}
		return func() {
			if c.Vault.IsLocked() || fromModal && (!st.Open || st.secretEdit != edit) {
				return
			}
			c.pendingPKCE = syncPKCE{verifier: verifier, state: state, serverURL: server, webURL: web,
				deviceName: device, expires: time.Now().Add(10 * time.Minute)}
			c.openSyncBrowser(target, state, open)
		}, nil
	})
}

func (c *Controller) openSyncBrowser(target, pendingState string, open func(string) error) {
	toast := c.PushToast(ToastLoading, trUI("正在打开浏览器…"))
	// MyGo dispatches its platform shell call to the native main thread.
	// Don't make profile shutdown wait on that dispatch.
	go func() {
		err := open(target)
		if c.syncContext.Err() != nil {
			return
		}
		c.PostUI(func() {
			if pendingState != "" && c.pendingPKCE.state != pendingState {
				c.DismissToast(toast)
				return
			}
			if err != nil {
				if pendingState != "" {
					c.pendingPKCE = syncPKCE{}
				}
				if pendingState != "" && c.IsAuthModalOpen() {
					c.SyncSettings.AuthModal.ServerError = trUI("无法打开浏览器，请使用邮箱登录")
					c.DismissToast(toast)
				} else {
					c.syncFailure(toast, errors.New(trUI("sync: 打开浏览器失败")))
				}
			} else if pendingState != "" {
				c.FinishToast(toast, ToastInfo, trUI("请在浏览器完成授权"))
			} else {
				c.DismissToast(toast)
			}
		})
	}()
}

func (c *Controller) HandleDeepLinkURL(rawURL string) {
	if len(rawURL) > 8192 {
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "mewossh" || u.Host != "auth" ||
		u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return
	}
	if u.EscapedPath() == "/captcha" {
		if len(query["challenge"]) == 1 && len(query["ticket"]) == 1 {
			c.PostUI(func() {
				if c.acceptCaptchaTicket(query.Get("challenge"), query.Get("ticket")) {
					c.ShowMainWindow()
				}
			})
		}
		return
	}
	if u.EscapedPath() != "/callback" || len(query["state"]) != 1 || len(query["code"]) != 1 || query.Get("code") == "" {
		return
	}
	c.PostUI(func() {
		p := c.pendingPKCE
		if p.state == "" || !c.syncCanStart() {
			return
		}
		if time.Now().After(p.expires) {
			c.pendingPKCE = syncPKCE{}
			c.syncFailure("", errors.New(trUI("sync: 浏览器授权已过期，请重新登录")))
			return
		}
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(p.state)) != 1 {
			c.syncFailure("", errors.New(trUI("sync: 浏览器授权状态不匹配，请返回原授权页面")))
			return
		}
		fromModal := c.IsAuthModalOpen()
		if err := c.cloudLoginProblem(p.serverURL, p.webURL); err != nil {
			c.reportCloudAuthFailure(err, fromModal)
			return
		}
		c.pendingPKCE = syncPKCE{} // consume before sending the one-time code
		c.ShowMainWindow()
		if !fromModal {
			c.OpenSyncSettingsPage()
		}
		c.runMewoCloudAuth(p.serverURL, p.webURL, "", trUI("已登录"), fromModal,
			func(ctx context.Context, cloud *mewosync.MewoCloudProvider) (mewosync.AuthSession, error) {
				return cloud.ExchangeDesktopCode(ctx, query.Get("code"), p.verifier, p.deviceName, runtime.GOOS)
			})
	})
}

func (c *Controller) DirectMewoCloudLoginAsync(serverURL, email, password string) {
	c.directMewoCloudAuth(serverURL, email, password, "", false, false, mewosync.AuthOptions{})
}

func (c *Controller) DirectMewoCloudRegisterAsync(serverURL, email, password, displayName string) {
	c.directMewoCloudAuth(serverURL, email, password, displayName, true, false, mewosync.AuthOptions{})
}

func (c *Controller) directMewoCloudAuth(server, email, password, name string, register, fromModal bool, opts mewosync.AuthOptions) {
	server = normalizeSyncServer(server)
	if err := c.cloudLoginProblem(server, ""); err != nil {
		c.reportCloudAuthFailure(err, fromModal)
		return
	}
	c.pendingPKCE = syncPKCE{}
	device := c.SyncSettings.DeviceName
	success := trUI("已登录")
	if register {
		success = trUI("注册成功，已自动登录")
	}
	c.runMewoCloudAuth(server, "", password, success, fromModal, func(ctx context.Context, cloud *mewosync.MewoCloudProvider) (mewosync.AuthSession, error) {
		if register {
			return cloud.RegisterWithOptions(ctx, email, password, name, device, runtime.GOOS, opts)
		}
		return cloud.LoginWithOptions(ctx, email, password, device, runtime.GOOS, opts)
	})
}

func cloudAuthError(err error) string {
	var status *mewosync.HTTPError
	if errors.As(err, &status) {
		switch status.Code {
		case "email_not_verified", "email_verification_required":
			return trUI("请先验证邮箱")
		case "captcha_required":
			return trUI("请重试并完成安全验证")
		case "captcha_failed":
			return trUI("安全验证失败，请重试")
		case "cooldown_active":
			return trUI("验证码已发送，请稍后重试")
		case "invalid_verification_code", "verification_code_expired":
			return trUI("验证码有误或已过期")
		case "verification_attempts_exceeded":
			return trUI("尝试次数过多，请重新发送验证码")
		case "email_delivery_failed":
			return trUI("验证码发送失败，请重试")
		}
		switch status.StatusCode {
		case http.StatusConflict:
			return trUI("该邮箱已注册，请直接登录")
		case http.StatusUnauthorized:
			return trUI("邮箱或密码错误")
		case http.StatusBadRequest:
			return trUI("邮箱或密码格式有误")
		default:
			return trUI("登录服务暂不可用，请稍后重试")
		}
	}
	switch {
	case errors.Is(err, vault.ErrVaultLocked), errors.Is(err, mewosync.ErrDestinationChanged):
		return syncActionError(err)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, mewosync.ErrRemoteUnavailable):
		return trUI("无法连接云端服务，请稍后重试")
	default:
		return trUI("登录未完成，请稍后重试")
	}
}

func (c *Controller) reportCloudAuthFailure(err error, fromModal bool) {
	message := cloudAuthError(err)
	if fromModal {
		st := &c.SyncSettings.AuthModal
		st.ServerError = message
		var status *mewosync.HTTPError
		if errors.As(err, &status) {
			switch status.Code {
			case "email_not_verified", "email_verification_required", "invalid_verification_code":
				st.NeedsEmailVerify = true
			case "captcha_required", "captcha_failed":
				st.AuthConfig.Geetest.Enabled = true
			case "cooldown_active":
				st.cooldownUntil = time.Now().Add(time.Minute)
			}
		}
		c.SyncSettings.needsDetach = errors.Is(err, mewosync.ErrDestinationChanged)
	} else {
		c.syncFailure("", fmt.Errorf("sync: %s", message))
	}
}

func (c *Controller) runMewoCloudAuth(server, web, accountPassword, success string, fromModal bool,
	auth func(context.Context, *mewosync.MewoCloudProvider) (mewosync.AuthSession, error)) {
	cfg := c.syncCfg
	bound := c.syncBinding == SyncBackendMewoCloud
	st := &c.SyncSettings.AuthModal
	loadingToast := ""
	if !fromModal {
		loadingToast = c.PushToast(ToastLoading, trUI("正在连接 MewoCloud…"))
	}
	started := c.runSyncJob(syncJobAuth, "", "", true, func(ctx context.Context) (func(), error) {
		fail := func(err error) (func(), error) {
			interrupted := ctx.Err() != nil
			return func() {
				st.Busy = false
				c.DismissToast(loadingToast)
				if c.Vault.IsLocked() {
					c.reportCloudAuthFailure(vault.ErrVaultLocked, fromModal)
				} else if !interrupted {
					c.reportCloudAuthFailure(err, fromModal)
					// Keep the masked password for the second step of the same login.
					var status *mewosync.HTTPError
					if fromModal && st.Open && !st.RegisterMode && st.NeedsEmailVerify && errors.As(err, &status) &&
						(status.Code == "email_not_verified" || status.Code == "email_verification_required" || status.Code == "invalid_verification_code") {
						st.Password = accountPassword
					}
				}
			}, nil
		}
		cloud, err := mewosync.NewMewoCloudProvider(server, nil)
		if err != nil {
			return fail(err)
		}
		session, err := auth(ctx, cloud)
		if err != nil {
			return fail(err)
		}
		old := cfg.MewoCloud
		if bound && old.UserID != "" && old.UserID != session.User.ID {
			_ = cloud.Logout(ctx)
			return fail(mewosync.ErrDestinationChanged)
		}
		next := mewosync.MewoCloudConfig{Endpoint: server, WebURL: web, UserID: session.User.ID,
			UserEmail: session.User.Email, DeviceID: session.DeviceID}
		next.AccessTokenSecretID, err = c.putSyncSecret(ctx, "", core.SecretSyncAccessToken, session.AccessToken)
		if err == nil {
			next.RefreshTokenSecretID, err = c.putSyncSecret(ctx, "", core.SecretSyncRefreshToken, session.RefreshToken)
		}
		cfg.Backend, cfg.MewoCloud = mewosync.BackendMewoCloud, next
		if err == nil {
			err = c.Store.SetPreference(ctx, mewosync.ConfigPreferenceKey, cfg)
		}
		if err != nil {
			_ = c.deleteSyncTokens(next)
			_ = cloud.Logout(ctx)
			return fail(err)
		}
		c.bindSyncRefresh(cloud, next)
		_ = c.deleteSyncTokens(old)
		e := mewosync.NewEngine(c.Store, c.Vault, cfg, cloud)
		report, err := c.prepareAndInspectSync(ctx, cfg, e, cloud, accountPassword)
		return func() {
			c.applySyncConfig(cfg)
			c.installSyncRemote(e, cloud)
			c.applySyncReport(report)
			st.Reset()
			if !c.Vault.IsLocked() && !errors.Is(err, mewosync.ErrUnauthorized) {
				c.FinishToast(loadingToast, ToastSuccess, success)
			} else {
				c.DismissToast(loadingToast)
			}
		}, err
	})
	if started && fromModal {
		st.Busy = true
	} else if !started {
		c.DismissToast(loadingToast)
	}
}

// Use a different vault-protected wrapping key per destination.
func syncWrappingKeyID(cfg mewosync.SyncConfig) string {
	parts := []string{string(cfg.Backend)}
	switch cfg.Backend {
	case mewosync.BackendMewoCloud:
		parts = append(parts, normalizeSyncServer(cfg.MewoCloud.Endpoint), cfg.MewoCloud.UserID)
	case mewosync.BackendS3:
		s := cfg.S3
		region := ""
		if s.Endpoint == "" {
			region = s.Region
		}
		parts = append(parts, s.Endpoint, s.Bucket, s.Prefix, region, fmt.Sprint(s.PathStyle))
	case mewosync.BackendWebDAV:
		w := cfg.WebDAV
		parts = append(parts, w.Endpoint, w.Username, w.Prefix)
	}
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "mewossh.sync.wrap." + base64.RawURLEncoding.EncodeToString(digest[:])
}

func syncCredentialKey(credential string, cfg mewosync.SyncConfig) string {
	if credential == "" {
		return ""
	}
	password := []byte(credential)
	defer clear(password)
	mac := hmac.New(sha256.New, password)
	// The envelope adds its own Argon2id salt. This domain separates wrapping
	// material from the login credential and from keys for other backends.
	domain := "mewossh.sync.wrap.v1\x00" + string(cfg.Backend)
	if cfg.Backend == mewosync.BackendMewoCloud {
		domain += "\x00" + cfg.MewoCloud.UserID
	}
	mac.Write([]byte(domain))
	out := mac.Sum(nil)
	defer clear(out)
	return base64.RawURLEncoding.EncodeToString(out)
}

func (c *Controller) prepareSyncKey(ctx context.Context, cfg mewosync.SyncConfig, e *mewosync.Engine,
	accountPassword string) (initialized, unlocked bool, err error) {
	id := syncWrappingKeyID(cfg)
	candidate := syncCredentialKey(accountPassword, cfg)
	var saved string
	if candidate != "" {
		saved, err = c.readSyncWrappingKey(ctx, id)
		if err != nil {
			return false, false, err
		}
		// Keep a first password-derived key even if the envelope endpoint is
		// temporarily unavailable. An existing usable key survives rotation.
		if saved == "" {
			if err := c.saveSyncWrappingKey(ctx, id, candidate); err != nil {
				return false, false, err
			}
			saved = candidate
		}
	}
	initialized, unlocked, err = e.KeyStatus(ctx)
	if err != nil || unlocked {
		return initialized, unlocked, err
	}
	if candidate == "" {
		saved, err = c.readSyncWrappingKey(ctx, id)
		if err != nil {
			return initialized, false, err
		}
		var credential string
		switch cfg.Backend {
		case mewosync.BackendS3:
			credential, err = c.readSyncSecret(ctx, cfg.S3.SecretID, core.SecretSyncS3Secret)
		case mewosync.BackendWebDAV:
			credential, err = c.readSyncSecret(ctx, cfg.WebDAV.SecretID, core.SecretSyncWebDAVPass)
		}
		if err != nil {
			return initialized, false, err
		}
		candidate = syncCredentialKey(credential, cfg)
	}
	if !initialized {
		state, err := c.Store.LoadSyncState(ctx)
		if err != nil {
			return false, false, err
		}
		if state.Backend != string(mewosync.BackendOff) {
			// A missing envelope on a previously bound target is data loss,
			// not a new destination. Never replace it with another DEK.
			return false, false, errors.New(trUI("sync: 远端同步凭据缺失，请检查原同步服务"))
		}
		if saved == "" {
			saved = candidate
			if saved == "" {
				// Browser authorization and anonymous WebDAV provide no
				// shared secret. Protect their wrapping key with this vault.
				saved = rand.Text()
			}
			if err := c.saveSyncWrappingKey(ctx, id, saved); err != nil {
				return false, false, err
			}
		}
		if _, err := e.Initialize(ctx, saved); !errors.Is(err, mewosync.ErrRemoteConflict) {
			return err == nil, err == nil, err
		}
		// Another device created the envelope first. Try opening it; never
		// replace it or resubmit creation with a new key.
	}
	for _, material := range []string{saved, candidate} {
		if material == "" {
			continue
		}
		err := e.UnlockWithPassphrase(ctx, material)
		if err == nil {
			if material != saved {
				err = c.saveSyncWrappingKey(ctx, id, material)
			}
			return true, true, err
		}
		if !errors.Is(err, mewosync.ErrUnlockFailed) {
			return true, false, err
		}
		if saved == candidate {
			break
		}
	}
	return true, false, mewosync.ErrSyncKeyLocked
}

func (c *Controller) deleteSyncTokens(cfg mewosync.MewoCloudConfig) error {
	ctx := context.Background()
	return errors.Join(c.Store.DeleteSecret(ctx, cfg.AccessTokenSecretID, core.SecretSyncAccessToken),
		c.Store.DeleteSecret(ctx, cfg.RefreshTokenSecretID, core.SecretSyncRefreshToken))
}

func (c *Controller) MewoCloudLogoutAsync() {
	cloud, ok := c.syncRemote.(*mewosync.MewoCloudProvider)
	if !ok {
		return
	}
	c.SyncSettings.clearSyncDrafts()
	cfg := c.syncCfg
	old := cfg.MewoCloud
	cfg.MewoCloud.AccessTokenSecretID, cfg.MewoCloud.RefreshTokenSecretID = "", ""
	cfg.MewoCloud.UserEmail, cfg.MewoCloud.DeviceID = "", ""
	c.runSyncJob(syncJobAuth, trUI("正在退出 MewoCloud…"), trUI("已退出 MewoCloud"), true, func(ctx context.Context) (func(), error) {
		if err := cloud.Logout(ctx); err != nil && !errors.Is(err, mewosync.ErrUnauthorized) {
			return nil, err
		}
		return c.saveSyncTarget(ctx, cfg, old.AccessTokenSecretID, core.SecretSyncAccessToken,
			func() error { return c.Store.DeleteSecret(ctx, old.RefreshTokenSecretID, core.SecretSyncRefreshToken) })
	})
}

func (c *Controller) OpenMewoCloudWebConsole() {
	target := syncWebURL(c.syncCfg.MewoCloud.Endpoint, c.syncCfg.MewoCloud.WebURL)
	if !validAIBaseURL(target) {
		c.syncFailure("", errors.New(trUI("sync: 无法打开 MewoCloud 控制台")))
		return
	}
	c.openSyncBrowser(target+"/console", "", mygo.Shell.OpenExternal)
}

func (c *Controller) saveSyncTarget(ctx context.Context, cfg mewosync.SyncConfig, oldID string, kind core.SecretKind,
	after ...func() error) (func(), error) {
	remote, err := c.newSyncRemote(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := c.Store.SetPreferenceRemovingSecret(ctx, mewosync.ConfigPreferenceKey, cfg, oldID, kind); err != nil {
		return nil, err
	}
	for _, fn := range after {
		err = errors.Join(err, fn())
	}
	e := mewosync.NewEngine(c.Store, c.Vault, cfg, remote)
	report, readErr := c.prepareAndInspectSync(ctx, cfg, e, remote, "")
	return func() {
		c.applySyncConfig(cfg)
		c.installSyncRemote(e, remote)
		c.applySyncReport(report)
	}, errors.Join(err, readErr)
}

func (c *Controller) SaveS3SyncConfigAsync(endpoint, region, bucket, prefix, accessKey, secretKey string, pathStyle bool) {
	c.SyncSettings.takeSecret(&c.SyncSettings.S3SecretInput)
	if !c.syncCanStart() {
		return
	}
	old := c.syncCfg.S3
	next := mewosync.S3Config{Endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"), Region: strings.TrimSpace(region),
		Bucket: strings.TrimSpace(bucket), Prefix: strings.Trim(strings.TrimSpace(prefix), "/"), AccessKeyID: strings.TrimSpace(accessKey), PathStyle: pathStyle}
	if !c.syncDestinationAllowed(SyncBackendS3) || c.syncBinding == SyncBackendS3 &&
		(old.Endpoint != next.Endpoint || old.Bucket != next.Bucket || old.Prefix != next.Prefix ||
			old.PathStyle != next.PathStyle || old.Endpoint == "" && old.Region != next.Region) {
		c.syncFailure("", mewosync.ErrDestinationChanged)
		return
	}
	if old.Endpoint == next.Endpoint && old.AccessKeyID == next.AccessKeyID {
		next.SecretID = old.SecretID
	}
	if secretKey == "" && next.SecretID == "" {
		c.syncFailure("", errors.New(trUI("sync: 请输入 S3 Secret Access Key")))
		return
	}
	cfg := c.syncCfg
	cfg.Backend, cfg.S3 = mewosync.BackendS3, next
	c.saveSyncObjectConfig(cfg, next.SecretID, old.SecretID, core.SecretSyncS3Secret, secretKey, trUI("已保存 S3 配置"))
}

func (c *Controller) SaveWebDAVSyncConfigAsync(endpoint, user, password string) {
	c.SyncSettings.takeSecret(&c.SyncSettings.WebDAVPassInput)
	if !c.syncCanStart() {
		return
	}
	old := c.syncCfg.WebDAV
	next := mewosync.WebDAVConfig{Endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"), Username: strings.TrimSpace(user), Prefix: old.Prefix}
	if !validAIBaseURL(next.Endpoint) {
		c.syncFailure("", errors.New(trUI("sync: 请输入有效的 WebDAV 地址")))
		return
	}
	if !c.syncDestinationAllowed(SyncBackendWebDAV) || c.syncBinding == SyncBackendWebDAV &&
		(old.Endpoint != next.Endpoint || old.Username != next.Username) {
		c.syncFailure("", mewosync.ErrDestinationChanged)
		return
	}
	if old.Endpoint == next.Endpoint && old.Username == next.Username {
		next.SecretID = old.SecretID
	}
	cfg := c.syncCfg
	cfg.Backend, cfg.WebDAV = mewosync.BackendWebDAV, next
	c.saveSyncObjectConfig(cfg, next.SecretID, old.SecretID, core.SecretSyncWebDAVPass, password, trUI("已保存 WebDAV 配置"))
}

func (c *Controller) saveSyncObjectConfig(cfg mewosync.SyncConfig, secretID, oldID string, kind core.SecretKind, value, success string) {
	if c.Vault.IsLocked() {
		c.syncFailure("", vault.ErrVaultLocked)
		return
	}
	if cfg.DeviceID == "" {
		cfg.DeviceID = storage.NewID("dev")
	}
	c.pendingPKCE = syncPKCE{}
	c.runSyncJob(syncJobActivity, trUI("正在保存同步配置…"), success, true, func(ctx context.Context) (func(), error) {
		id := secretID
		if value != "" {
			var err error
			id, err = c.putSyncSecret(ctx, "", kind, value)
			if err != nil {
				return nil, err
			}
		}
		switch kind {
		case core.SecretSyncS3Secret:
			cfg.S3.SecretID = id
		case core.SecretSyncWebDAVPass:
			cfg.WebDAV.SecretID = id
		}
		if id == oldID {
			oldID = ""
		}
		apply, err := c.saveSyncTarget(ctx, cfg, oldID, kind)
		if apply == nil && value != "" {
			_ = c.Store.DeleteSecret(context.Background(), id, kind)
		}
		return apply, err
	})
}

// These actions allow an existing installation to reopen a legacy envelope.
func (c *Controller) UnlockSyncPassphraseAsync(passphrase string) {
	c.runEngineAction(syncJobUnlock, trUI("正在准备同步…"), trUI("同步已就绪"), false, true,
		func(ctx context.Context, e *mewosync.Engine) error { return e.UnlockWithPassphrase(ctx, passphrase) })
}

func (c *Controller) UnlockSyncRecoveryAsync(recoveryKey string) {
	c.runEngineAction(syncJobUnlock, trUI("正在准备同步…"), trUI("同步已就绪"), false, true,
		func(ctx context.Context, e *mewosync.Engine) error { return e.UnlockWithRecoveryKey(ctx, recoveryKey) })
}

func (c *Controller) SyncNowAsync() { c.syncNow(false) }

func (c *Controller) syncNow(automatic bool) {
	loading, success := trUI("正在同步…"), trUI("同步完成")
	if automatic {
		loading, success = "", ""
	}
	if automatic && !c.SyncSettings.SyncUnlocked {
		return
	}
	prepare := !c.SyncSettings.SyncUnlocked
	cfg := c.syncCfg
	if !c.requireSyncEngine() {
		return
	}
	c.runSyncEngineJob(syncJobOnce, loading, success, true, true, func(ctx context.Context, e *mewosync.Engine) (*mewosync.SyncResult, error) {
		if prepare {
			keyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, _, err := c.prepareSyncKey(keyCtx, cfg, e, "")
			cancel()
			if err != nil {
				return nil, err
			}
		}
		res, err := e.SyncWithSnapshot(ctx, "")
		return &res, err
	})
}

func (c *Controller) requestRestoreSyncSnapshot(id string) {
	if id == "" || !c.syncCanStart() {
		return
	}
	c.PendingCloseGuard = &PendingCloseGuardDialog{Title: trUI("恢复快照？"),
		Message:      trUI("快照中的记录将写回此设备。快照创建之后新增的记录会保留。"),
		ConfirmLabel: trUI("恢复快照"), OnConfirm: func() { c.RestoreSyncSnapshotAsync(id) }}
}

func (c *Controller) RestoreSyncSnapshotAsync(id string) {
	if id != "" {
		for _, backup := range c.SyncSettings.LocalSnapshots {
			if backup.CloudMirrorID == id {
				id = backup.ID
				break
			}
		}
	}
	if mewosync.IsLocalSnapshotID(id) {
		if !c.syncCanStart() {
			return
		}
		if c.Vault.IsLocked() {
			c.syncFailure("", vault.ErrVaultLocked)
			return
		}
		c.runSyncEngineJob(syncJobActivity, trUI("正在恢复保护快照…"), trUI("已恢复保护快照"), true, false,
			func(ctx context.Context, e *mewosync.Engine) (*mewosync.SyncResult, error) {
				return nil, e.RestoreSnapshot(ctx, id)
			})
		return
	}
	c.runEngineAction(syncJobActivity, trUI("正在恢复加密快照…"), trUI("已恢复快照"), true, false,
		func(ctx context.Context, e *mewosync.Engine) error { return e.RestoreSnapshot(ctx, id) })
}

func (c *Controller) RevokeSyncDeviceAsync(id string) {
	cloud, ok := c.syncRemote.(*mewosync.MewoCloudProvider)
	if !ok || id == "" || id == cloud.Session().DeviceID {
		return
	}
	c.runEngineAction(syncJobActivity, trUI("正在撤销设备授权…"), trUI("已撤销设备授权"), false, true,
		func(ctx context.Context, _ *mewosync.Engine) error { return cloud.RevokeDevice(ctx, id) })
}

func (c *Controller) ResolveSyncConflictAsync(id, action string) {
	resolution := mewosync.ConflictResolution(action)
	switch resolution {
	case mewosync.ResolveKeepLocal, mewosync.ResolveUseRemote, mewosync.ResolveKeepBoth:
	default:
		return
	}
	if id == "" {
		return
	}
	c.resolveSyncConflictsAsync(id, func(ctx context.Context, e *mewosync.Engine) error {
		return e.ResolveConflict(ctx, id, resolution)
	})
}

func (c *Controller) requestResolveAllSyncConflicts(action string) {
	if action == string(mewosync.ResolveUseRemote) {
		if !c.syncCanStart() || len(c.SyncConflict.Items) == 0 {
			return
		}
		c.PendingCloseGuard = &PendingCloseGuardDialog{
			Title: trUI("采用全部云端版本？"), ConfirmLabel: trUI("以云端为准"),
			Message:   fmt.Sprintf(trUI("将先保存保护快照，再采用这 %d 项差异的云端版本。"), len(c.SyncConflict.Items)),
			OnConfirm: func() { c.ResolveAllSyncConflictsAsync(action) },
		}
		return
	}
	c.ResolveAllSyncConflictsAsync(action)
}

func (c *Controller) ResolveAllSyncConflictsAsync(action string) {
	resolution := mewosync.ConflictResolution(action)
	if resolution != mewosync.ResolveKeepLocal && resolution != mewosync.ResolveUseRemote {
		return
	}
	c.resolveSyncConflictsAsync("all", func(ctx context.Context, e *mewosync.Engine) error {
		_, err := e.ResolveAllConflicts(ctx, resolution)
		return err
	})
}

func (c *Controller) resolveSyncConflictsAsync(busyID string, resolve func(context.Context, *mewosync.Engine) error) {
	if !c.requireSyncEngine() {
		return
	}
	if c.runSyncEngineJob(syncJobConflict, trUI("正在合并差异…"), trUI("已合并当前差异"), true, true,
		func(ctx context.Context, e *mewosync.Engine) (*mewosync.SyncResult, error) {
			if err := resolve(ctx, e); err != nil {
				return nil, err
			}
			remaining, err := c.Store.ListSyncConflicts(ctx)
			if err != nil || len(remaining) != 0 {
				return nil, err
			}
			res, err := e.SyncWithSnapshot(ctx, trUI("合并同步 · ")+syncDate(time.Now()))
			if err != nil {
				err = fmt.Errorf(trUI("sync: 差异已合并，同步未完成：%w"), err)
			}
			return &res, err
		}) {
		c.SyncConflict.BusyID, c.SyncConflict.ErrorMsg = busyID, ""
	}
}

func (c *Controller) requireSyncEngine() bool {
	if !c.syncCanStart() {
		return false
	}
	if c.Vault.IsLocked() {
		c.syncFailure("", vault.ErrVaultLocked)
		return false
	}
	if c.syncRemote == nil {
		err := mewosync.ErrSyncDisabled
		if c.syncCfg.Backend != mewosync.BackendOff {
			err = errors.New(trUI("sync: 请先登录或保存同步后端配置"))
		}
		c.syncFailure("", err)
		return false
	}
	return true
}

func (c *Controller) runEngineAction(kind syncJobKind, loading, success string, reload, inventory bool,
	action func(context.Context, *mewosync.Engine) error) bool {
	if !c.requireSyncEngine() {
		return false
	}
	return c.runSyncEngineJob(kind, loading, success, reload, inventory,
		func(ctx context.Context, e *mewosync.Engine) (*mewosync.SyncResult, error) {
			return nil, action(ctx, e)
		})
}

func (c *Controller) runSyncEngineJob(kind syncJobKind, loading, success string, reload, inventory bool,
	action func(context.Context, *mewosync.Engine) (*mewosync.SyncResult, error)) bool {
	cfg, e, remote := c.syncCfg, c.syncEngine, c.syncRemote
	if e == nil {
		e = mewosync.NewEngine(c.Store, c.Vault, cfg, remote)
	}
	beforeRev := c.SyncSettings.ServerRev
	beforePrefs := c.syncTerminalPreferences()
	toastKind := ToastSuccess
	return c.runSyncJob(kind, loading, success, false, func(ctx context.Context) (func(), error) {
		var beforeDiskPrefs syncTerminalPreferences
		var prefsErr error
		if reload {
			beforeDiskPrefs, prefsErr = c.readSyncTerminalPreferences(ctx)
		}
		result, actionErr := action(ctx, e)
		var last LastSyncRecord
		var recordErr error
		if kind == syncJobOnce || kind == syncJobConflict && result != nil {
			last = newLastSyncRecord(cfg.Backend, beforeRev, result, actionErr)
			// Finishing a job during shutdown or vault lock still records the
			// outcome. The foreground worker serializes these writes.
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			recordErr = c.Store.SetPreference(writeCtx, lastSyncPreferenceKey, last)
			cancel()
		}
		var inspectRemote mewosync.RemoteProvider
		if inventory || errors.Is(actionErr, mewosync.ErrSyncKeyLocked) || errors.Is(actionErr, mewosync.ErrRemoteNotFound) {
			inspectRemote = remote
		}
		report, readErr := c.inspectSync(ctx, cfg, e, inspectRemote)
		var catalog workspaceCatalog
		var catalogErr error
		var afterDiskPrefs syncTerminalPreferences
		reloadCatalog := reload && (kind != syncJobOnce || report.hasState && report.state.ServerRev != beforeRev)
		if reloadCatalog {
			// A pull may have committed before a push failed. Reload committed
			// records on either outcome, with all DB reads on this worker.
			catalog, catalogErr = c.readWorkspaceCatalog(ctx)
			if prefsErr == nil {
				afterDiskPrefs, prefsErr = c.readSyncTerminalPreferences(ctx)
			}
		}
		err := errors.Join(actionErr, recordErr, readErr, catalogErr, prefsErr)
		return func() {
			if last.AtMS > 0 {
				c.SyncSettings.LastSyncRecord = last
			}
			c.applySyncReport(report)
			if errors.Is(actionErr, mewosync.ErrSyncKeyLocked) {
				c.SyncSettings.SyncUnlocked = false
			}
			if kind == syncJobConflict && actionErr != nil {
				c.SyncConflict.ErrorMsg = syncActionError(actionErr)
			}
			if reloadCatalog && catalogErr == nil {
				c.applyWorkspaceCatalog(catalog)
			}
			if reloadCatalog && prefsErr == nil && afterDiskPrefs != beforeDiskPrefs && c.syncTerminalPreferences() == beforePrefs {
				c.applySyncTerminalPreferences(afterDiskPrefs)
			}
			if result != nil {
				c.SyncSettings.SnapshotNotice = result.SnapshotSkippedReason
				switch {
				case result.ConflictCount > 0:
					toastKind, success = ToastInfo, fmt.Sprintf(trUI("发现 %d 项数据差异，请核对并合并"), result.ConflictCount)
					if kind == syncJobOnce && loading != "" {
						c.OpenSyncConflictsModal()
					}
				case result.SnapshotCreated:
					c.SyncSettings.SnapshotNotice = fmt.Sprintf(trUI("已同步至版本 #%d 并自动创建快照"), result.ServerRevAfter)
					success = trUI("同步完成并已自动创建快照")
				case result.SnapshotSkippedReason != "":
					toastKind, success = ToastInfo, trUI("同步完成 · ")+result.SnapshotSkippedReason
				}
			}
		}, err
	}, func() (ToastKind, string) { return toastKind, success })
}

// RefreshSyncStateAsync resumes persisted sync when the window attaches or the
// local Vault unlocks. Calls during another action coalesce with its completion.
func (c *Controller) RefreshSyncStateAsync() {
	if c.Vault.IsLocked() || (c.syncCfg.Backend == mewosync.BackendOff && len(c.SyncSettings.LocalSnapshots) == 0) {
		return
	}
	if !c.syncCanStart() {
		c.syncRefreshNeeded = true
		return
	}
	cfg := c.syncCfg
	c.runSyncJob(syncJobActivity, "", "", true, func(ctx context.Context) (func(), error) {
		remote, err := c.newSyncRemote(ctx, cfg)
		e := mewosync.NewEngine(c.Store, c.Vault, cfg, remote)
		report, readErr := c.prepareAndInspectSync(ctx, cfg, e, remote, "")
		return func() {
			c.installSyncRemote(e, remote)
			c.applySyncReport(report)
		}, errors.Join(err, readErr)
	})
}

func (c *Controller) syncVaultLocked() {
	c.pendingPKCE = syncPKCE{}
	c.SyncSettings.clearSyncDrafts()
	c.SyncSettings.AuthModal.Reset()
	c.stopSyncSSEWatcher()
	if c.syncJobCancel != nil {
		c.syncJobCancel()
	}
	c.clearSyncVaultView()
}

func (c *Controller) clearSyncVaultView() {
	c.installSyncRemote(nil, nil)
	c.SyncSettings.SyncUnlocked = false
	c.SyncSettings.LocalSnapshotReady = false
	c.SyncConflict.Items = nil
	if c.SyncConflict.Open {
		c.SyncConflict.ErrorMsg = trUI("请先解锁保险箱")
	}
}

func (c *Controller) syncIndicator() (label string) {
	switch {
	case c.SyncSettings.ConflictCount > 0:
		return fmt.Sprintf(trUI("云端同步 · %d 项冲突"), c.SyncSettings.ConflictCount)
	case c.SyncSettings.Syncing:
		return trUI("云端同步 · 进行中")
	case c.SyncSettings.StatusIsError:
		return trUI("云端同步 · 需检查")
	case c.SyncSettings.Backend == SyncBackendMewoCloud && !c.SyncSettings.SignedIn:
		return trUI("云端同步 · 待登录")
	case c.SyncSettings.HasRemoteUpdate:
		return fmt.Sprintf(trUI("云端同步 · 新版本 #%d"), c.SyncSettings.RemoteServerRev)
	case c.SyncSettings.PendingChanges > 0:
		return fmt.Sprintf(trUI("云端同步 · %d 项待同步"), c.SyncSettings.PendingChanges)
	case c.SyncSettings.SyncUnlocked && c.SyncSettings.LastSyncText != "":
		return trUI("云端同步 · 已同步")
	default:
		return trUI("云端同步")
	}
}
