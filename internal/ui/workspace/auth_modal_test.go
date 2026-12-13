package workspace

import (
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"mewossh/assets"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestAuthModalModeValidationAndDismissal(t *testing.T) {
	assets.RegisterFonts()
	sizes := append(slices.Clone(syncTestSizes), struct {
		name          string
		width, height int
	}{"short-compact", 390, 520}, struct {
		name          string
		width, height int
	}{"split-threshold", 640, 600})
	for _, size := range sizes {
		t.Run(size.name, func(t *testing.T) {
			c := &Controller{ShowTransfers: true}
			c.OpenAuthModal(false)
			st := &c.SyncSettings.AuthModal
			tt := ui.NewTesterWith(func(u *ui.Context) {
				p := theme.Apply(u, true)
				ui.Box(u).Fill().Background(p.Chassis)
				c.RenderAuthModalOverlay(u, p)
			}, size.width, size.height, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			panel, ok := tt.AccessByRole(ui.RoleDialog, "登录 MewoCloud")
			r := panel.Bounds
			if !ok || r.W <= 0 || r.W > 720 || size.width >= 744 && r.W != 720 ||
				math.Abs(float64(r.X*2+r.W-float32(size.width))) > 0.5 || math.Abs(float64(r.Y*2+r.H-float32(size.height))) > 0.5 || c.ShowTransfers {
				t.Fatalf("login dialog is not centered over the workspace: %+v", panel)
			}
			for _, label := range []string{"在浏览器中登录", "取消", "登录账号", "还没有账号？前往注册"} {
				button, ok := tt.AccessByRole(ui.RoleButton, label)
				b := button.Bounds
				if !ok || button.Offscreen || b.X < r.X || b.X+b.W > r.X+r.W || b.Y < r.Y || b.Y+b.H > r.Y+r.H {
					t.Fatalf("auth action %q falls outside its dialog: %+v in %+v", label, b, r)
				}
			}
			_, brand := tt.Find("零知识端到端加密云同步")
			_, confirm := tt.AccessByRole(ui.RoleTextField, "确认密码")
			if brand != (size.width >= 640) || confirm {
				t.Fatal("login should show the showcase only in split layout and have no confirmation field")
			}
			if size.width >= 640 {
				left, _ := tt.Find("MewoSSH")
				right, _ := tt.AccessByRole(ui.RoleTextField, "邮箱")
				if left.X+left.W >= right.Bounds.X {
					t.Fatalf("auth brand and fields are not in separate columns: %+v %+v", left, right.Bounds)
				}
			}
			assertSettingsHiddenText(t, tt, defaultSyncServerURL, "服务器地址", "网页地址")

			fillAuthTestField(t, tt, "邮箱", "Display <name@example.test>")
			if !tt.HasText("请输入有效的邮箱地址") {
				t.Fatal("email should be validated as it is edited")
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("name@example.test")
			if st.FieldError != "" {
				t.Fatal("corrected email did not clear the field error")
			}
			p3Must(t, tt.Click("登录账号"))
			if st.FieldError != "请输入密码" || !tt.Focused("密码") {
				t.Fatal("submitting without a password should focus it and show the error")
			}
			fillAuthTestField(t, tt, "密码", "old-login-draft")
			st.ServerError = "测试失败"
			tt.Frame()
			p3Must(t, tt.Click("还没有账号？前往注册"))
			if !st.RegisterMode || st.Password != "" || st.FieldError != "" || st.ServerError != "" || st.Email != "name@example.test" {
				t.Fatalf("mode=%t, password cleared=%t, email retained=%t, field=%q, server=%q",
					st.RegisterMode, st.Password == "", st.Email == "name@example.test", st.FieldError, st.ServerError)
			}
			if _, ok := tt.AccessByRole(ui.RoleDialog, "注册 MewoCloud 账号"); !ok ||
				!tt.HasText("已有账号？前往登录") || tt.HasText("登录账号") {
				t.Fatal("registration was not mounted as its own form")
			}
			if size.width >= 640 {
				panel, _ := tt.AccessByRole(ui.RoleDialog, "注册 MewoCloud 账号")
				headline, ok := tt.Find("零知识端到端加密云同步")
				if !ok || headline.W <= 0 || headline.H <= 0 || headline.Y < panel.Bounds.Y ||
					headline.Y+headline.H > panel.Bounds.Y+panel.Bounds.H {
					t.Fatalf("register showcase is outside the dialog: %+v", headline)
				}
			}
			password, _ := tt.AccessByRole(ui.RoleTextField, "密码")
			tt.ClickAt(password.Bounds.X+10, password.Bounds.Y+10)
			tt.Key(ui.Cmd, ui.KeyZ)
			if st.Password != "" {
				t.Fatal("undo restored a password from the other mode")
			}
			fillAuthTestField(t, tt, "密码", "短密码")
			if !tt.HasText("密码至少需要 8 个字符") {
				t.Fatal("short registration password should show feedback")
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("eight-or-more")
			fillAuthTestField(t, tt, "确认密码", "does-not-match")
			if !tt.HasText("两次输入的密码不一致") {
				t.Fatal("confirmation should be checked while editing")
			}
			tt.Key(0, ui.KeyEnter)
			if st.Busy || st.FieldError != "两次输入的密码不一致" {
				t.Fatal("invalid confirmation must not start a submission")
			}
			p3Must(t, tt.Click("已有账号？前往登录"))
			if st.RegisterMode || st.Password != "" || st.ConfirmPassword != "" || st.Email != "name@example.test" {
				t.Fatal("returning to login did not preserve only the safe draft")
			}
			tt.Key(0, ui.KeyEscape)
			if c.IsAuthModalOpen() || st.Password != "" || st.ConfirmPassword != "" || st.FieldError != "" {
				t.Fatal("Escape should clear the account draft and close the dialog")
			}

			c.SyncSettings.BrowserLoginUnavailable = true
			c.OpenAuthModal(true)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, "在浏览器中登录"); ok {
				t.Fatal("browser authorization was offered on an unsupported launch")
			}
			p3Must(t, tt.Click("取消"))
			if c.IsAuthModalOpen() {
				t.Fatal("cancel did not close the account dialog")
			}
		})
	}
}

func TestAuthModalNetworkErrorRetainsEmailForRetry(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	routeP3Cloud(t, srv.URL)
	c, posted := p3Controller(t)
	c.OpenSyncSettingsPage()
	c.OpenAuthModal(false)
	p3Apply(t, posted)
	tt := ui.NewTesterWith(c.View, 920, 620, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	fillAuthTestField(t, tt, "邮箱", p3Email)
	fillAuthTestField(t, tt, "密码", "local-only-password-fixture")
	tt.Key(0, ui.KeyEnter)
	p3WaitForJob(t, c, posted)
	tt.Frame()
	st := &c.SyncSettings.AuthModal
	if !st.Open || st.Busy || st.Email != p3Email || st.Password != "" ||
		!tt.HasText("无法连接云端服务，请稍后重试") {
		t.Fatal("connection failure should leave the modal ready for a safe retry")
	}
}

func fillAuthTestField(t *testing.T, tt *ui.Tester, label, value string) {
	t.Helper()
	field, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok || field.Offscreen || field.Disabled {
		t.Fatalf("%q is not editable in the account dialog: %+v", label, field)
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	if !tt.Focused(label) {
		t.Fatalf("%q did not receive keyboard focus", label)
	}
	tt.Type(value)
}
