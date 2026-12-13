package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudAuthV1(t *testing.T) {
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if r.Method == "POST" && json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("expected a JSON request")
		}
		if r.URL.Path != "/api/v1/billing/plan" && r.Header.Get("Authorization") != "" {
			t.Error("public authentication request sent a bearer token")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/auth/config":
			fmt.Fprint(w, `{"geetest":{"enabled":true,"captcha_id":"test"},"oauth":{"github":true,"google":true},"email_verification":{"required":true,"smtp_configured":true,"cooldown_sec":60},"billing":{"sales_open":false}}`)
		case "POST /api/v1/auth/email/verify":
			if in["purpose"] != "register" || in["code"] != "001234" || in["email"] != "tester@example.test" {
				t.Error("email verification payload mismatch")
			}
			fmt.Fprint(w, `{"verified":true,"email_verification_token":"verified-fixture"}`)
		case "POST /api/v1/auth/register":
			captcha, _ := in["captcha"].(map[string]any)
			if in["email_verification_token"] != "verified-fixture" || captcha["ticket"] != "ticket-fixture" ||
				in["verification_code"] != nil || in["remember_me"] != true {
				t.Error("registration lost its ticket, token or session preferences")
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","device_id":"test"}`)
		case "GET /api/v1/billing/plan":
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Error("billing request omitted the session")
			}
			fmt.Fprint(w, `{"current_plan":"free","plan_status":"active","tiers":[{"id":"pro","monthly_price_cny":3,"yearly_price_cny":15,"quotas":{"max_devices":0,"max_snapshot_bytes":5368709120}}]}`)
		case "POST /api/v1/auth/login":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"code":"email_not_verified","message":"private://user:sensitive@host"}}`)
		default:
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p, err := NewMewoCloudProvider(srv.URL, srv.Client())
	must(t, err)
	cfg, err := p.GetAuthConfig(ctx)
	must(t, err)
	if !cfg.Geetest.Enabled || !cfg.OAuth.GitHub || !cfg.OAuth.Google || !cfg.EmailVerification.Required || cfg.EmailVerification.CooldownSec != 60 {
		t.Fatal("incorrect auth config")
	}
	verify, err := p.VerifyEmailCode(ctx, "tester@example.test", "001234", "register")
	must(t, err)
	if !verify.Verified {
		t.Fatal("email verification not acknowledged")
	}
	_, err = p.RegisterWithOptions(ctx, "tester@example.test", "fixture", "tester", "desktop", "windows", AuthOptions{
		EmailVerificationToken: verify.EmailVerificationToken, Captcha: &CaptchaPayload{Ticket: "ticket-fixture"},
	})
	must(t, err)
	plan, err := p.GetBillingPlan(ctx)
	must(t, err)
	if plan.CurrentPlan != "free" || len(plan.Tiers) != 1 || plan.Tiers[0].Quotas.MaxSnapshotBytes != 5<<30 || plan.Tiers[0].MonthlyPriceCNY != 3 || plan.Tiers[0].YearlyPriceCNY != 15 {
		t.Fatal("incorrect plan limits")
	}
	_, err = p.Login(ctx, "tester@example.test", "fixture", "test", "windows")
	var failure *HTTPError
	if !errors.As(err, &failure) || failure.Code != "email_not_verified" || failure.StatusCode != http.StatusForbidden ||
		!strings.Contains(failure.ServerMessage, "[REDACTED]") || strings.Contains(err.Error(), "private") {
		t.Fatal("structured failure missing or exposed untrusted diagnostic text")
	}
}
