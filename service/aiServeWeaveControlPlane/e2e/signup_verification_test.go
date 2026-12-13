package e2e_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

// fakeBrevo answers POST /v3/smtp/email like Brevo and keeps each text body.
type fakeBrevo struct {
	mu     sync.Mutex
	bodies []string
}

func (f *fakeBrevo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v3/smtp/email" || r.Header.Get("api-key") != "xkeysib-e2e-0001" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"Key not found"}`))
		return
	}
	var body struct {
		TextContent string `json:"textContent"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.bodies = append(f.bodies, body.TextContent)
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"messageId":"<e2e@relay>"}`))
}

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

func (f *fakeBrevo) lastCode(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		t.Fatal("Brevo received no email")
	}
	return sixDigits.FindString(f.bodies[len(f.bodies)-1])
}

// configureBrevo saves enabled Brevo settings through the operator API and
// returns the operator's token.
func configureBrevo(t *testing.T, h *harness, key string) string {
	t.Helper()
	operator := bootstrapPlatformOperator(h, "ops@example.com")
	req := types.PutEmailSettingsRequest{Enabled: true, Provider: "brevo", SenderEmail: "no-reply@example.com", SenderName: "AISW", Secret: &key}
	var saved types.EmailSettings
	if status := h.call(http.MethodPut, "/operator/v1/email", operator, req, &saved); status != http.StatusOK {
		t.Fatalf("saving email settings status = %d, want 200", status)
	}
	if !saved.Enabled || !saved.HasSecret || saved.SecretLast4 != key[len(key)-4:] {
		t.Fatalf("saved settings = %+v", saved)
	}
	return operator
}

func signupOptions(t *testing.T, h *harness) bool {
	t.Helper()
	var options types.SignupOptionsResponse
	if status := h.call(http.MethodGet, "/admin/v1/auth/signup/options", "", nil, &options); status != http.StatusOK {
		t.Fatalf("signup options status = %d", status)
	}
	return options.EmailVerification
}

func TestSignupWithBrevoVerificationCode(t *testing.T) {
	brevo := &fakeBrevo{}
	server := httptest.NewServer(brevo)
	defer server.Close()
	h := buildHarness(t, harnessOpts{brevoURL: server.URL})

	if signupOptions(t, h) {
		t.Fatal("verification is on before any settings were saved")
	}
	operator := configureBrevo(t, h, "xkeysib-e2e-0001")
	if !signupOptions(t, h) {
		t.Fatal("verification is off after enabling it")
	}

	// The operator's test email goes through the same fake Brevo.
	if status := h.call(http.MethodPost, "/operator/v1/email/test", operator, types.TestEmailRequest{To: "ops@example.com"}, nil); status != http.StatusNoContent {
		t.Fatalf("test email status = %d, want 204", status)
	}
	var read types.EmailSettingsResponse
	if status := h.call(http.MethodGet, "/operator/v1/email", operator, nil, &read); status != http.StatusOK || !read.Available || read.Settings == nil || read.Settings.Provider != "brevo" {
		t.Fatalf("reading email settings = %d %+v", status, read)
	}

	const email = "new-owner@example.com"
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup/code", "", types.SignupCodeRequest{Email: email}, nil); status != http.StatusNoContent {
		t.Fatalf("send code status = %d, want 204", status)
	}

	// A second send inside the cooldown is refused with Retry-After.
	resp, err := http.Post(h.base+"/admin/v1/auth/signup/code", "application/json", bytes.NewReader([]byte(`{"email":"`+email+`"}`)))
	if err != nil {
		t.Fatalf("second send: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("second send = %d Retry-After %q, want 429 and 60", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	signup := types.SignupRequest{TenantName: "New Co", Email: email, Password: "long-enough-password"}
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup", "", signup, nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("signup without a code status = %d, want 422", status)
	}
	signup.VerificationCode = brevo.lastCode(t)
	var created types.CreateTenantResponse
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup", "", signup, &created); status != http.StatusCreated {
		t.Fatalf("signup with the code status = %d, want 201", status)
	}
	if !strings.EqualFold(created.Owner.Email, email) {
		t.Errorf("owner email = %q", created.Owner.Email)
	}
	if status := h.call(http.MethodPost, "/admin/v1/auth/login", "", types.LoginRequest{Email: email, Password: signup.Password}, nil); status != http.StatusOK {
		t.Fatalf("login status = %d, want 200", status)
	}
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup/code", "", types.SignupCodeRequest{Email: email}, nil); status != http.StatusConflict {
		t.Fatalf("send code for a registered address status = %d, want 409", status)
	}

	// Deleting the settings turns verification off again.
	if status := h.call(http.MethodDelete, "/operator/v1/email", operator, nil, nil); status != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", status)
	}
	if signupOptions(t, h) {
		t.Fatal("verification is still on after deleting the settings")
	}
}

func TestSignupCodeRouteWithoutEmailConfigured(t *testing.T) {
	h := newHarness(t)
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup/code", "", types.SignupCodeRequest{Email: "a@example.com"}, nil); status != http.StatusNotFound {
		t.Fatalf("send code status = %d, want 404", status)
	}
	signup := types.SignupRequest{TenantName: "Plain Co", Email: "plain@example.com", Password: "long-enough-password"}
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup", "", signup, nil); status != http.StatusCreated {
		t.Fatalf("signup status = %d, want 201", status)
	}
}

func TestSignupCodeProviderRefusalIs503(t *testing.T) {
	server := httptest.NewServer(&fakeBrevo{})
	defer server.Close()
	h := buildHarness(t, harnessOpts{brevoURL: server.URL})
	operator := configureBrevo(t, h, "xkeysib-wrong-0000")
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup/code", "", types.SignupCodeRequest{Email: "a@example.com"}, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("send code status = %d, want 503", status)
	}
	if status := h.call(http.MethodPost, "/operator/v1/email/test", operator, types.TestEmailRequest{To: "ops@example.com"}, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("test email status = %d, want 503", status)
	}
}

func TestEmailSettingsRefusals(t *testing.T) {
	h := newHarness(t)
	operator := bootstrapPlatformOperator(h, "ops@example.com")
	bad := types.PutEmailSettingsRequest{Provider: "smtp", SenderEmail: "no-reply@example.com", SMTPHost: "smtp.example.com:25", SMTPPort: 25, SMTPSecurity: "none"}
	if status := h.call(http.MethodPut, "/operator/v1/email", operator, bad, nil); status != http.StatusBadRequest {
		t.Fatalf("invalid settings status = %d, want 400", status)
	}
	if status := h.call(http.MethodGet, "/operator/v1/email", "", nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("anonymous read status = %d, want 401", status)
	}
	_, tenantToken := bootstrap(h, "Tenant Co", "owner@example.com")
	if status := h.call(http.MethodGet, "/operator/v1/email", tenantToken, nil, nil); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("tenant read status = %d, want 401 or 403", status)
	}
}
