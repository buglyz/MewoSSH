package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mewosync "mewossh/internal/sync"

	"github.com/egoist/mygo/ui"
)

func TestAuthModalVerifyLoginAndRetry(t *testing.T) {
	var login, sent atomic.Int32
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/auth/config":
			fmt.Fprint(w, `{"oauth":{"github":true,"google":true},"email_verification":{"required":true}}`)
		case "POST /api/v1/auth/login":
			var req struct {
				mewosync.AuthOptions
				Email, Password string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Email != p3Email || req.Password != "login-fixture" {
				t.Error("login draft was lost")
			}
			if login.Add(1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":{"code":"email_not_verified","message":"private-server-text"}}`)
			} else {
				if req.VerificationCode != "003812" {
					t.Error("login did not submit the six-digit verification code")
				}
				p3JSON(w, http.StatusOK, p3Session(p3Access, p3Refresh))
			}
		case "POST /api/v1/auth/email/send-code":
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || in["email"] != p3Email || in["purpose"] != "login" {
				t.Error("unexpected destination or purpose")
			}
			if sent.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprint(w, `{"error":{"code":"email_delivery_failed","message":"private-server-text"}}`)
			} else {
				fmt.Fprint(w, `{"sent":true,"delivery_status":"sent","cooldown_sec":60,"dev_code":"private-dev-code"}`)
			}
		default:
			return false
		}
		return true
	})
	routeP3Cloud(t, srv.URL)
	c, posted := p3Controller(t)
	c.OpenAuthModal(false)
	p3Apply(t, posted)
	tt := ui.NewTesterWith(c.View, 1040, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	st := &c.SyncSettings.AuthModal
	if !tt.HasText("使用 Google 登录") || !tt.HasText("使用 GitHub 登录") || tt.HasText("邮箱验证码") {
		t.Fatal("provider configuration was not applied to login")
	}
	fillAuthTestField(t, tt, "邮箱", p3Email)
	fillAuthTestField(t, tt, "密码", "login-fixture")
	p3Must(t, tt.Click("登录账号"))
	p3WaitForJob(t, c, posted)
	tt.Frame()
	if !st.NeedsEmailVerify || !tt.HasText("邮箱验证码") || st.RegisterMode || st.Password == "" {
		t.Fatal("unverified login did not open an inline second step")
	}
	p3Must(t, tt.Click("发送验证码"))
	p3Apply(t, posted)
	tt.Frame()
	if !tt.HasText("验证码发送失败，请重试") || st.SendingCode {
		t.Fatal("failed delivery should offer an immediate retry")
	}
	p3Must(t, tt.Click("发送验证码"))
	p3Apply(t, posted)
	tt.Frame()
	if label, ok := tt.AccessByRole(ui.RoleButton, "60 秒后重发"); !ok || !label.Disabled {
		t.Fatal("resend cooldown was not visible and disabled")
	}
	c.submitAuthAction(authSendCode, "")
	if sent.Load() != 2 || st.SendingCode {
		t.Fatal("cooldown allowed another request")
	}
	st.cooldownUntil = time.Now().Add(-time.Second)
	tt.Frame()
	if !tt.HasText("重新发送") {
		t.Fatal("resend did not become available")
	}
	fillAuthTestField(t, tt, "邮箱验证码", "003812")
	assertSettingsHiddenText(t, tt, p3Email, "private-server-text", "private-dev-code", "login-fixture", "003812")
	p3Must(t, tt.Click("验证并登录"))
	p3Wait(t, c, posted)
	if !c.SyncSettings.SignedIn || st.Open || st.VerificationCode != "" || st.Password != "" || login.Load() != 2 {
		t.Fatal("login did not resume and clear the second step")
	}
	p3AssertPrefsClean(t, c, "login-fixture", "003812", "private-dev-code")
}

func TestCaptchaContinuationAndCancellation(t *testing.T) {
	var created, sent, registered, polls atomic.Int32
	srv := p3Cloud(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/auth/config":
			fmt.Fprint(w, `{"geetest":{"enabled":true},"email_verification":{"required":true}}`)
		case "POST /api/v1/auth/captcha/challenge":
			var in map[string]string
			n := created.Add(1)
			if json.NewDecoder(r.Body).Decode(&in) != nil || (n < 4 && in["purpose"] != "send_code") || (n == 4 && in["purpose"] != "register") {
				t.Error("unexpected captcha purpose")
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"challenge_id":"id-%d","expires_in_sec":300,"verify_url":"https://foreign.example"}`, n)
		case "GET /api/v1/auth/captcha/status":
			polls.Add(1)
			if r.URL.Query().Get("challenge") != "id-4" {
				t.Error("canceled challenge was polled")
			}
			fmt.Fprint(w, `{"status":"verified","ticket":"poll-ticket"}`)
		case "POST /api/v1/auth/email/send-code":
			var in struct {
				Purpose string
				Captcha mewosync.CaptchaPayload
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Purpose != "register" || in.Captcha.Ticket != "deep-ticket" {
				t.Error("email code did not consume its own captcha ticket")
			}
			sent.Add(1)
			fmt.Fprint(w, `{"sent":true,"cooldown_sec":60}`)
		case "POST /api/v1/auth/register":
			var in mewosync.AuthOptions
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Captcha == nil || in.Captcha.Ticket != "poll-ticket" || in.VerificationCode != "003812" {
				t.Error("registration did not resume with the polled ticket and email code")
			}
			registered.Add(1)
			p3JSON(w, http.StatusCreated, p3Session(p3Access, p3Refresh))
		default:
			return false
		}
		return true
	})
	routeP3Cloud(t, srv.URL)
	c, posted := p3Controller(t)
	browser := make(chan string, 8)
	c.openAuthURL = func(target string) error { browser <- target; return nil }
	c.OpenAuthModal(true)
	p3Apply(t, posted)
	st := &c.SyncSettings.AuthModal
	st.Email = p3Email
	tt := ui.NewTesterWith(c.View, 1000, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	checkURL := func(id string) {
		t.Helper()
		select {
		case got := <-browser:
			if got != defaultSyncServerURL+"/auth/captcha?challenge="+id {
				t.Fatal("incorrect browser target")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("captcha browser did not launch")
		}
	}
	begin := func(id string) *captchaWait {
		t.Helper()
		p3Must(t, tt.Click("发送验证码"))
		p3Apply(t, posted)
		tt.Frame()
		checkURL(id)
		if !tt.HasText("等待极验安全验证…") || !tt.HasText("取消等待") || !tt.HasText("重新打开验证页") {
			t.Fatal("waiting and recovery actions missing")
		}
		return st.captcha
	}
	wait := begin("id-1")
	p3Must(t, tt.Click("重新打开验证页"))
	checkURL("id-1")
	p3Must(t, tt.Click("取消等待"))
	if st.captcha != nil || wait.ctx.Err() == nil {
		t.Fatal("inline cancel left the poll alive")
	}
	wait = begin("id-2")
	tt.Key(0, ui.KeyEscape)
	if st.Open || wait.ctx.Err() == nil {
		t.Fatal("dismissing auth left the poll alive")
	}
	c.OpenAuthModal(true)
	p3Apply(t, posted)
	st.Email = p3Email
	tt.Frame()
	wait = begin("id-3")
	c.HandleDeepLinkURL("mewossh://auth/captcha?challenge=id-2&ticket=old")
	p3Apply(t, posted)
	if st.captcha != wait || st.SendingCode {
		t.Fatal("foreign challenge resumed the request")
	}
	link := "mewossh://auth/captcha?challenge=id-3&ticket=deep-ticket"
	c.HandleDeepLinkURL(link + "&ticket=duplicate")
	c.HandleDeepLinkURL(link)
	p3Apply(t, posted)
	if !st.SendingCode || wait.ctx.Err() == nil {
		t.Fatal("deep link did not atomically consume the pending action")
	}
	p3Apply(t, posted)
	c.HandleDeepLinkURL(link)
	p3Apply(t, posted)
	if sent.Load() != 1 || st.captcha != nil {
		t.Fatal("one-time ticket was replayed")
	}
	st.Password, st.ConfirmPassword = "register-fixture", "register-fixture"
	tt.Frame()
	p3Must(t, tt.Click("注册并登录"))
	if st.FieldError != "请输入 6 位邮箱验证码" || st.captcha != nil {
		t.Fatal("invalid email code should be rejected before captcha")
	}
	fillAuthTestField(t, tt, "邮箱验证码", "003812")
	p3Must(t, tt.Click("注册并登录"))
	p3Apply(t, posted)
	checkURL("id-4")
	p3Apply(t, posted)
	p3Wait(t, c, posted)
	if registered.Load() != 1 || polls.Load() != 1 || !c.SyncSettings.SignedIn || st.Open {
		t.Fatal("polling failed to resume registration")
	}
	p3AssertPrefsClean(t, c, "deep-ticket", "poll-ticket", "register-fixture", "003812")
}

func TestModalOAuthRoutesUseDesktopPKCE(t *testing.T) {
	for _, provider := range []string{"github", "google"} {
		t.Run(provider, func(t *testing.T) {
			c, posted := p3Controller(t)
			c.SyncSettings.AuthModal.Open = true
			c.SyncSettings.AuthModal.AuthConfig.OAuth.Google = true
			browser := make(chan string, 1)
			c.openAuthURL = func(target string) error { browser <- target; return nil }
			tt := ui.NewTesterWith(c.View, 1024, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			label := "使用 GitHub 登录"
			if provider == "google" {
				label = "使用 Google 登录"
			}
			p3Must(t, tt.Click(label))
			p3Wait(t, c, posted)
			p3Apply(t, posted)
			raw := <-browser
			u, err := url.Parse(raw)
			p3Must(t, err)
			next, err := url.Parse(u.Query().Get("next"))
			p3Must(t, err)
			q := next.Query()
			if u.Path != "/api/v1/auth/oauth/"+provider+"/start" || next.IsAbs() || next.Path != "/auth/desktop" || q.Get("state") == "" ||
				q.Get("state") != c.pendingPKCE.state || q.Get("code_challenge") == "" || strings.Contains(raw, c.pendingPKCE.verifier) {
				t.Fatal("OAuth entry did not preserve the desktop PKCE return path")
			}
			c.CloseAuthModal()
			if c.pendingPKCE.state != "" {
				t.Fatal("closing did not invalidate the PKCE transaction")
			}
		})
	}
}
