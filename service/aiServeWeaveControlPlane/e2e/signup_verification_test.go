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

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

// fakeBrevo answers POST /v3/smtp/email like Brevo and keeps each text body.
type fakeBrevo struct {
	mu     sync.Mutex
	bodies []string
}

func (f *fakeBrevo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v3/smtp/email" || r.Header.Get("api-key") != "xkeysib-e2e" {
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

func TestSignupWithBrevoVerificationCode(t *testing.T) {
	brevo := &fakeBrevo{}
	server := httptest.NewServer(brevo)
	defer server.Close()
	sender, err := mailer.NewBrevo(mailer.BrevoConfig{APIKey: "xkeysib-e2e", SenderEmail: "no-reply@example.com", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewBrevo: %v", err)
	}
	h := buildHarness(t, harnessOpts{signupMailer: sender})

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
	sender, err := mailer.NewBrevo(mailer.BrevoConfig{APIKey: "wrong-key", SenderEmail: "no-reply@example.com", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewBrevo: %v", err)
	}
	h := buildHarness(t, harnessOpts{signupMailer: sender})
	if status := h.call(http.MethodPost, "/admin/v1/auth/signup/code", "", types.SignupCodeRequest{Email: "a@example.com"}, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("send code status = %d, want 503", status)
	}
}
