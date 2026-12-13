package workspace

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	mewosync "mewossh/internal/sync"

	"github.com/egoist/mygo"
)

const (
	authLogin    = "login"
	authRegister = "register"
	authSendCode = "send_code"
)

type captchaWait struct {
	action, challengeID string
	ctx                 context.Context
	cancel              context.CancelFunc
}

func (st *AuthModalState) cancelCaptcha() {
	if st.captcha != nil {
		st.captcha.cancel()
		st.captcha = nil
	}
}

// Bind all public authentication requests to this opening of the modal.
// Smoke scenes and detached render tests have no live UI dispatcher.
func (c *Controller) loadAuthConfig() {
	if c.syncContext == nil {
		return
	}
	st := &c.SyncSettings.AuthModal
	ctx, cancel := context.WithCancel(c.syncContext)
	st.ctx, st.cancel = ctx, cancel
	if c.CaptureMetrics || c.Win == nil && c.postUITest == nil {
		return
	}
	st.configLoading = true
	c.syncWorkers.Add(1)
	go func() {
		defer c.syncWorkers.Done()
		requestCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		var config mewosync.AuthConfig
		cloud, err := mewosync.NewMewoCloudProvider(defaultSyncServerURL, nil)
		if err == nil {
			config, err = cloud.GetAuthConfig(requestCtx)
		}
		if ctx.Err() != nil {
			return
		}
		c.PostUI(func() {
			if ctx.Err() != nil {
				return
			}
			st.configLoading = false
			if err == nil {
				st.AuthConfig = config
			} else if !errors.Is(err, mewosync.ErrRemoteNotFound) {
				st.ServerError = cloudAuthError(err)
			}
		})
	}()
}

func (c *Controller) authBrowser() func(string) error {
	if c.openAuthURL != nil {
		return c.openAuthURL
	}
	return mygo.Shell.OpenExternal
}

func (c *Controller) submitAuthAction(action, ticket string) {
	st := &c.SyncSettings.AuthModal
	if !st.Open || st.Busy || st.SendingCode || st.configLoading || st.captcha != nil {
		return
	}
	if action == authSendCode {
		if time.Now().Before(st.cooldownUntil) {
			return
		}
		if !validAuthEmail(st.Email) {
			st.FieldError = trUI("请输入有效的邮箱地址")
			return
		}
	} else if _, msg := st.validate(true); msg != "" {
		st.FieldError = msg
		return
	}
	st.FieldError, st.ServerError = "", ""
	if err := c.cloudLoginProblem(defaultSyncServerURL, ""); err != nil {
		c.reportCloudAuthFailure(err, true)
		return
	}
	c.pendingPKCE = syncPKCE{}
	if st.AuthConfig.Geetest.Enabled && ticket == "" {
		c.beginCaptcha(action)
		return
	}
	var captcha *mewosync.CaptchaPayload
	if ticket != "" {
		captcha = &mewosync.CaptchaPayload{Ticket: ticket}
	}
	email := strings.TrimSpace(st.Email)
	if action == authSendCode {
		purpose := authRegister
		if !st.RegisterMode {
			purpose = authLogin
		}
		c.sendAuthCode(email, purpose, captcha)
		return
	}
	opts := mewosync.AuthOptions{VerificationCode: st.VerificationCode, Captcha: captcha}
	password := st.Password
	st.ClearSecrets()
	c.directMewoCloudAuth(defaultSyncServerURL, email, password, strings.TrimSpace(st.DisplayName), action == authRegister, true, opts)
}

func (c *Controller) sendAuthCode(email, purpose string, captcha *mewosync.CaptchaPayload) {
	st := &c.SyncSettings.AuthModal
	ctx := st.ctx
	st.SendingCode = true
	c.syncWorkers.Add(1)
	go func() {
		defer c.syncWorkers.Done()
		var response mewosync.EmailCodeResponse
		cloud, err := mewosync.NewMewoCloudProvider(defaultSyncServerURL, nil)
		if err == nil {
			response, err = cloud.SendEmailCode(ctx, email, purpose, captcha)
		}
		if ctx.Err() != nil {
			return
		}
		c.PostUI(func() {
			if ctx.Err() != nil {
				return
			}
			st.SendingCode = false
			if err != nil {
				c.reportCloudAuthFailure(err, true)
				return
			}
			if !response.Sent || response.DeliveryStatus == "failed" {
				st.ServerError = trUI("验证码发送失败，请重试")
				return
			}
			cooldown := response.CooldownSec
			if cooldown <= 0 {
				cooldown = 60
			}
			st.cooldownUntil = time.Now().Add(time.Duration(cooldown) * time.Second)
			st.NeedsEmailVerify = true
			c.PushToast(ToastSuccess, trUI("验证码已发送"))
		})
	}()
}

func (c *Controller) beginCaptcha(action string) {
	st := &c.SyncSettings.AuthModal
	ctx, cancel := context.WithTimeout(st.ctx, 3*time.Minute)
	wait := &captchaWait{action: action, ctx: ctx, cancel: cancel}
	st.captcha = wait
	c.syncWorkers.Add(1)
	go func() {
		defer c.syncWorkers.Done()
		cloud, err := mewosync.NewMewoCloudProvider(defaultSyncServerURL, nil)
		var challenge mewosync.CaptchaChallenge
		if err == nil {
			challenge, err = cloud.CreateCaptchaChallenge(ctx, action)
		}
		if err != nil {
			c.finishCaptchaError(wait, err)
			return
		}
		id := challenge.ChallengeID
		c.PostUI(func() {
			if st.captcha == wait && ctx.Err() == nil {
				wait.challengeID = id
				c.openCaptchaPage()
			}
		})
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				c.finishCaptchaError(wait, ctx.Err())
				return
			case <-ticker.C:
				status, err := cloud.GetCaptchaStatus(ctx, id)
				switch {
				case ctx.Err() != nil:
					c.finishCaptchaError(wait, ctx.Err())
					return
				case errors.Is(err, mewosync.ErrRemoteUnavailable):
					continue
				case err != nil:
					c.finishCaptchaError(wait, err)
					return
				case status.Status == "expired" || status.Status == "failed":
					c.finishCaptchaError(wait, context.DeadlineExceeded)
					return
				case status.Status == "verified" && strings.TrimSpace(status.Ticket) != "":
					c.PostUI(func() {
						if st.captcha == wait {
							c.acceptCaptchaTicket(id, status.Ticket)
						}
					})
					return
				}
			}
		}
	}()
}

func (c *Controller) openCaptchaPage() {
	st := &c.SyncSettings.AuthModal
	wait := st.captcha
	if wait == nil || wait.challengeID == "" {
		return
	}
	target := syncWebURL(defaultSyncServerURL, "") + "/auth/captcha?" + url.Values{"challenge": {wait.challengeID}}.Encode()
	open := c.authBrowser()
	st.ServerError = ""
	// Native shell dispatch may await the main thread; don't join it at shutdown.
	go func() {
		if wait.ctx.Err() == nil && open(target) != nil {
			c.PostUI(func() {
				if st.captcha == wait {
					st.ServerError = trUI("无法打开浏览器，请重新打开验证页")
				}
			})
		}
	}()
}

func (c *Controller) finishCaptchaError(wait *captchaWait, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	c.PostUI(func() {
		st := &c.SyncSettings.AuthModal
		if st.captcha == wait {
			st.cancelCaptcha()
			if errors.Is(err, context.DeadlineExceeded) {
				st.ServerError = trUI("安全验证已过期，请重试")
			} else {
				c.reportCloudAuthFailure(err, true)
			}
		}
	})
}

// Both the polling worker and the URL handler rendezvous here on the UI
// thread. Consume the wait before dispatch so a racing callback is harmless.
func (c *Controller) acceptCaptchaTicket(id, ticket string) bool {
	st := &c.SyncSettings.AuthModal
	wait := st.captcha
	if !st.Open || wait == nil || id == "" || wait.challengeID != id || strings.TrimSpace(ticket) == "" {
		return false
	}
	if wait.ctx.Err() != nil {
		st.cancelCaptcha()
		st.ServerError = trUI("安全验证已过期，请重试")
		return false
	}
	st.cancelCaptcha()
	c.submitAuthAction(wait.action, ticket)
	return true
}
