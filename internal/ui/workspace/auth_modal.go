package workspace

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mewossh/assets"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// AuthModalState is the draft for MewoCloud sign-in and registration.
type AuthModalState struct {
	Open             bool
	RegisterMode     bool
	Email            string
	DisplayName      string
	Password         string
	ConfirmPassword  string
	FieldError       string
	ServerError      string
	Busy             bool
	secretEdit       uint64
	AuthConfig       mewosync.AuthConfig
	NeedsEmailVerify bool
	VerificationCode string
	SendingCode      bool
	configLoading    bool
	cooldownUntil    time.Time
	ctx              context.Context
	cancel           context.CancelFunc
	captcha          *captchaWait
}

func (st *AuthModalState) Reset() {
	if st.cancel != nil {
		st.cancel()
	}
	st.ClearSecrets()
	*st = AuthModalState{secretEdit: st.secretEdit}
}

func (st *AuthModalState) ClearSecrets() {
	st.cancelCaptcha()
	st.Password, st.ConfirmPassword, st.VerificationCode = "", "", ""
	// Replace secret editors so undo cannot recover a password or code.
	st.secretEdit++
}

// OpenAuthModal opens the standalone MewoCloud account dialog.
func (c *Controller) OpenAuthModal(register bool) {
	st := &c.SyncSettings.AuthModal
	if st.Busy || c.SyncSettings.BusyAuth || c.SyncSettings.SignedIn {
		return
	}
	c.ShowTransfers = false
	c.pendingPKCE = syncPKCE{}
	st.Reset()
	st.Open, st.RegisterMode = true, register
	c.loadAuthConfig()
}

func (c *Controller) CloseAuthModal() {
	st := &c.SyncSettings.AuthModal
	if st.Open && !st.Busy {
		c.pendingPKCE = syncPKCE{}
		st.Reset()
	}
}

func (c *Controller) IsAuthModalOpen() bool { return c.SyncSettings.AuthModal.Open }

func validAuthEmail(value string) bool {
	email := strings.TrimSpace(value)
	if len(email) > 254 || strings.ContainsAny(email, "<>") || strings.IndexFunc(email, unicode.IsSpace) >= 0 {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Name == "" && address.Address == email
}

type authField uint8

const (
	authEmail authField = iota
	authPassword
	authConfirm
	authCode
)

func (st *AuthModalState) validate(required bool) (authField, string) {
	switch {
	case (required || st.Email != "") && !validAuthEmail(st.Email):
		return authEmail, trUI("请输入有效的邮箱地址")
	case st.RegisterMode && (required || st.Password != "") && utf8.RuneCountInString(st.Password) < 8:
		return authPassword, trUI("密码至少需要 8 个字符")
	case required && st.Password == "":
		return authPassword, trUI("请输入密码")
	case st.RegisterMode && (required || st.ConfirmPassword != "") && st.ConfirmPassword != st.Password:
		return authConfirm, trUI("两次输入的密码不一致")
	case required && (st.NeedsEmailVerify || st.RegisterMode && st.AuthConfig.EmailVerification.Required || st.VerificationCode != "") &&
		(len(st.VerificationCode) != 6 || strings.Trim(st.VerificationCode, "0123456789") != ""):
		return authCode, trUI("请输入 6 位邮箱验证码")
	default:
		return authEmail, ""
	}
}

// RenderAuthModalOverlay adds the selected account view to the overlay stack.
func (c *Controller) RenderAuthModalOverlay(u *ui.Context, p theme.Palette) {
	st := &c.SyncSettings.AuthModal
	if !st.Open {
		return
	}
	view := authView{
		key: authLogin, title: trUI("登录 MewoCloud"), submit: trUI("登录账号"), loading: trUI("正在登录…"),
		link: trUI("还没有账号？前往注册"),
	}
	if st.RegisterMode {
		view = authView{
			key: authRegister, title: trUI("注册 MewoCloud 账号"), submit: trUI("注册并登录"), loading: trUI("正在注册…"),
			link: trUI("已有账号？前往登录"), register: true,
		}
	} else if st.NeedsEmailVerify {
		view.submit = trUI("验证并登录")
	}
	open := true
	w, _ := u.Size()
	compact := w < 640
	renderModalShell(u.Key("mewocloud-auth"), p, &open, 720, func() {
		build := func() {
			if !compact {
				renderAuthBrand(u, p, false)
			}
			c.renderAuthForm(u.Key(view.key), p, view, compact, &open)
		}
		if compact {
			ui.Column(u).FillWidth().MinWidth(0).MinHeight(0).Padding(8).Children(build)
		} else {
			ui.Row(u).FillWidth().MinWidth(0).MinHeight(0).Padding(12).Gap(10).AlignItems(ui.Stretch).Children(build)
		}
	}, view.title)
	if !open {
		c.CloseAuthModal()
	}
}

type authView struct {
	key, title, submit, loading, link string
	register                          bool
}

func renderAuthBrand(u *ui.Context, p theme.Palette, compact bool) {
	brand := func(size float32) {
		ui.Row(u).AlignItems(ui.Center).Gap(9).Children(func() {
			ui.Image(u, assets.AppLogo()).Size(size, size).Fit(ui.Contain).Shrink(0).Role(ui.RoleNone)
			ui.Text(u, "MewoSSH").FontSize(16).FontWeight(650).TextColor(p.TextPrimary)
		})
	}
	if compact {
		brand(24)
		return
	}
	ui.Column(u.Key("auth-brand")).Width(236).Shrink(0).Padding(22, 18).Gap(16).Radius(10).
		Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
		brand(44)
		ui.Text(u, trUI("零知识端到端加密云同步")).FillWidth().MinWidth(0).FontSize(23).
			FontWeight(650).LineHeight(1.15).TextColor(p.TextPrimary)
		ui.Column(u).FillWidth().MinWidth(0).Gap(10).Children(func() {
			for _, feature := range []string{trUI("一次点击，自动快照同步"), trUI("App 与 Web 版本实时对齐"), trUI("字段级差异对比与无损合并")} {
				ui.Row(u).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Icon(u, theme.IconCheck).FontSize(12).TextColor(p.Accent).Shrink(0)
					ui.Text(u, feature).FontSize(12.5).TextColor(p.TextSecondary).MinWidth(0)
				})
			}
		})
	})
}

func (c *Controller) renderAuthForm(u *ui.Context, p theme.Palette, view authView, compact bool, open *bool) {
	st := &c.SyncSettings.AuthModal
	busy := st.Busy || c.SyncSettings.controlsBusy() || st.SendingCode || st.captcha != nil
	browser := !c.SyncSettings.BrowserLoginUnavailable
	_, height := u.Size()
	compactActions := height < 580
	form := ui.Column(u).MinWidth(0).MinHeight(0).Padding(6, 10).Gap(10)
	if compact {
		form.FillWidth()
	} else {
		form.Grow(1).Basis(0)
	}
	form.Children(func() {
		ui.Row(u).FillWidth().MinWidth(0).Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
			if compact {
				renderAuthBrand(u, p, true)
				ui.Box(u).Grow(1)
			} else {
				ui.Text(u, view.title).FontSize(19).FontWeight(650).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
			}
			if closeButton(u, p, "auth-close", trUI("关闭账号窗口"), 28).Disabled(st.Busy).Clicked() {
				*open = false
			}
		})
		if compact {
			ui.Text(u, view.title).FontSize(18).FontWeight(650).TextColor(p.TextPrimary)
		}

		var email, password, confirm, code ui.Element
		var enter bool
		reserved := float32(166)
		if compact {
			reserved = 190
		}
		if browser && !compactActions {
			reserved += 44
		}
		if st.captcha != nil {
			reserved += 90
		}
		renderDialogBody(u, "auth-fields", reserved, func() {
			ui.Column(u).FillWidth().MinWidth(0).Padding(1, 2).Gap(9).Children(func() {
				email = renderSyncField(u, p, "auth-email", trUI("邮箱"), "", &st.Email, false, c.PrivacyMask, false).
					Disabled(busy).AutoFocus()
				if email.Changed() && !busy {
					st.VerificationCode = ""
					st.cooldownUntil = time.Time{}
				}
				if view.register {
					renderSyncField(u, p, "auth-name", trUI("显示名称（可选）"), "", &st.DisplayName, false, c.PrivacyMask, false).
						Disabled(busy)
				}
				password = renderSyncField(u, p, fmt.Sprintf("auth-password-%d", st.secretEdit), trUI("密码"), "",
					&st.Password, false, true, false).Disabled(busy)
				enter = password.Submitted()
				if view.register {
					confirm = renderSyncField(u, p, fmt.Sprintf("auth-confirm-%d", st.secretEdit), trUI("确认密码"), "",
						&st.ConfirmPassword, false, true, false).Disabled(busy)
					enter = enter || confirm.Submitted()
				}
				verify := view.register || st.NeedsEmailVerify
				if verify {
					ui.Row(u.Key("auth-verification")).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
						ui.Column(u).Grow(1).Basis(0).MinWidth(0).Children(func() {
							code = renderSyncField(u, p, fmt.Sprintf("auth-code-%d", st.secretEdit), trUI("邮箱验证码"),
								"", &st.VerificationCode, false, true, false).Disabled(busy)
							enter = enter || code.Submitted()
						})
						label := trUI("发送验证码")
						left := time.Until(st.cooldownUntil)
						switch {
						case st.SendingCode:
							label = trUI("正在发送…")
						case left > 0:
							label = fmt.Sprintf(trUI("%d 秒后重发"), (left+time.Second-1)/time.Second)
							u.After(min(left, time.Second))
						case !st.cooldownUntil.IsZero():
							label = trUI("重新发送")
						}
						if settingsButton(u, flatSettingsPalette(p), "send", label, settingsNeutral, nil, st.SendingCode,
							busy || st.configLoading || left > 0).Height(34).Clicked() {
							c.submitAuthAction(authSendCode, "")
							if st.FieldError != "" {
								email.Focus()
							}
						}
					})
				}
				if !busy && (email.Changed() || password.Changed() || view.register && confirm.Changed() || verify && code.Changed()) {
					_, st.FieldError = st.validate(false)
					st.ServerError = ""
				}
				if st.FieldError != "" {
					msg := ui.Text(u, st.FieldError).FontSize(12).TextColor(p.Vermilion)
					field, live := st.validate(false)
					if live != st.FieldError {
						field, _ = st.validate(true)
					}
					switch field {
					case authEmail:
						email.Invalid(true).ErrorMessage(msg)
					case authPassword:
						password.Invalid(true).ErrorMessage(msg)
					case authConfirm:
						confirm.Invalid(true).ErrorMessage(msg)
					case authCode:
						code.Invalid(true).ErrorMessage(msg)
					}
				}
				if st.ServerError != "" {
					ui.Text(u, st.ServerError).FillWidth().MinWidth(0).Padding(8, 10).Radius(7).
						Background(p.VermilionSoft).TextColor(p.Vermilion).FontSize(12)
				}
				if browser && compactActions {
					c.renderAuthProviders(u, p, busy)
				}
			})
		})
		if st.captcha != nil {
			c.renderCaptchaWait(u, p)
		}
		ui.Row(u).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			label := view.submit
			if st.Busy {
				label = view.loading
			}
			submit := taskAction(u, p, "auth-submit", label, true, false, st.Busy || st.configLoading, busy || st.configLoading).
				Grow(1).Height(controlSize(u, 36)).Busy(st.Busy)
			if taskAction(u, p, "auth-cancel", trUI("取消"), false, false, false, st.Busy).Height(controlSize(u, 36)).Clicked() {
				*open = false
			}
			if *open && !busy && !st.configLoading && (submit.Clicked() || enter) {
				field, msg := st.validate(true)
				st.FieldError, st.ServerError = msg, ""
				if msg != "" {
					switch field {
					case authEmail:
						email.Focus()
					case authPassword:
						password.Focus()
					case authConfirm:
						confirm.Focus()
					case authCode:
						code.Focus()
					}
					return
				}
				c.submitAuthAction(view.key, "")
			}
		})
		if browser && !compactActions {
			c.renderAuthProviders(u, p, busy)
		}
		ui.Row(u).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			link := ui.ButtonBase(u.Key("auth-change-view")).Label(view.link).Disabled(busy).
				MinHeight(controlSize(u, 28)).AlignItems(ui.Center).FocusRingColor(p.Accent)
			applyPressMicro(u, link)
			link.Children(func() {
				ui.Text(u, view.link).FontSize(12.5).FontWeight(500).TextColor(p.Accent)
			})
			if link.Clicked() {
				c.pendingPKCE = syncPKCE{}
				st.RegisterMode = !view.register
				st.NeedsEmailVerify, st.cooldownUntil = false, time.Time{}
				st.FieldError, st.ServerError = "", ""
				st.ClearSecrets()
			}
			if browser {
				ui.Box(u).Grow(1).MinWidth(0)
				if taskAction(u, p, "auth-browser", trUI("在浏览器中登录"), false, false, false, busy).Clicked() {
					c.StartMewoCloudBrowserLogin()
				}
			}
		})
	})
}

func (c *Controller) renderAuthProviders(u *ui.Context, p theme.Palette, busy bool) {
	sp := flatSettingsPalette(p)
	ui.Row(u.Key("oauth-providers")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		button := func(provider, label string) {
			if settingsButton(u, sp, provider, label, settingsGhost, nil, false, busy).Grow(1).MinWidth(0).Clicked() {
				c.startCloudOAuth(defaultSyncServerURL, "", provider, c.authBrowser())
			}
		}
		button("github", trUI("使用 GitHub 登录"))
		if c.SyncSettings.AuthModal.AuthConfig.OAuth.Google {
			button("google", trUI("使用 Google 登录"))
		}
	})
}

func (c *Controller) renderCaptchaWait(u *ui.Context, p theme.Palette) {
	st := &c.SyncSettings.AuthModal
	sp := flatSettingsPalette(p)
	ui.Column(u.Key("captcha-wait")).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(sp.AccentSoft).Border(0.5, sp.AccentBorder).Children(func() {
		ui.Row(u).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(u).FontSize(12).TextColor(sp.Accent)
			ui.Text(u, trUI("等待极验安全验证…")).FontSize(12).TextColor(sp.TextPrimary)
		})
		ui.Row(u).FillWidth().Gap(8).Children(func() {
			if settingsButton(u, sp, "reopen", trUI("重新打开验证页"), settingsNeutral, nil, false, st.captcha.challengeID == "").Clicked() {
				c.openCaptchaPage()
			}
			if settingsButton(u, sp, "cancel", trUI("取消等待"), settingsGhost, nil, false, false).Clicked() {
				st.cancelCaptcha()
				st.ServerError = ""
			}
		})
	})
}
