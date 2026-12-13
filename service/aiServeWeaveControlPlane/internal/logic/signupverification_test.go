package logic_test

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
)

// recordingSender keeps every message, or refuses them all while fail is set.
type recordingSender struct {
	mu   sync.Mutex
	sent []mailer.Message
	fail error
}

func (r *recordingSender) Send(_ context.Context, msg mailer.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.sent = append(r.sent, msg)
	return nil
}

var mailedCode = regexp.MustCompile(`\b\d{6}\b`)

func (r *recordingSender) lastCode(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sent) == 0 {
		t.Fatal("no message was sent")
	}
	code := mailedCode.FindString(r.sent[len(r.sent)-1].Text)
	if code == "" {
		t.Fatal("the message holds no code")
	}
	return code
}

type verificationFixture struct {
	svc    *logic.Service
	sender *recordingSender
	clock  *fakeClock
	// built records the settings each sender was built from.
	built []logic.EmailSenderSettings
}

var platformOperator = logic.Actor{UserID: "op_test", TenantID: model.PlatformScope, Role: model.RolePlatformOperator, IP: "10.0.0.9"}

// newEmailService returns a service with platform email on and nothing saved.
func newEmailService(t *testing.T) *verificationFixture {
	t.Helper()
	clock := newFakeClock()
	f := &verificationFixture{sender: &recordingSender{}, clock: clock}
	secrets, err := logic.NewProviderSecrets(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	f.svc = logic.New(memstore.New(), clock, logic.WithEmail(logic.EmailConfig{
		Secrets: secrets,
		Codes:   signupcode.NewMemory(clock),
		NewSender: func(in logic.EmailSenderSettings) (mailer.Sender, error) {
			f.built = append(f.built, in)
			return f.sender, nil
		},
	}))
	return f
}

// newVerificationFixture saves enabled Brevo settings.
func newVerificationFixture(t *testing.T) *verificationFixture {
	t.Helper()
	f := newEmailService(t)
	key := "xkeysib-0123456789abcdef"
	if _, err := f.svc.PutEmailSettings(context.Background(), platformOperator, logic.EmailInput{
		Enabled: true, Provider: model.EmailProviderBrevo, SenderEmail: "no-reply@example.com", SenderName: "AISW", Secret: &key,
	}); err != nil {
		t.Fatalf("PutEmailSettings: %v", err)
	}
	return f
}

const signupPassword = "long-enough-password"

func TestSignupWithMailedCode(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()

	if err := f.svc.SendSignupCode(ctx, " Ann@Example.com "); err != nil {
		t.Fatalf("SendSignupCode: %v", err)
	}
	msg := f.sender.sent[0]
	if msg.To != "ann@example.com" {
		t.Errorf("recipient = %q, want the normalized address", msg.To)
	}
	if msg.Subject == "" || msg.HTML == "" || msg.Text == "" {
		t.Errorf("message is incomplete: %+v", msg)
	}
	code := f.sender.lastCode(t)
	if !strings.Contains(msg.HTML, code) {
		t.Error("the HTML part does not hold the code")
	}

	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "ann@example.com", signupPassword, "", "10.0.0.1"); !errors.Is(err, logic.ErrVerificationCode) {
		t.Fatalf("SignUpTenant without a code = %v, want ErrVerificationCode", err)
	}
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "ann@example.com", signupPassword, code, "10.0.0.1"); err != nil {
		t.Fatalf("SignUpTenant with the code: %v", err)
	}
	if err := f.svc.SendSignupCode(ctx, "ann@example.com"); !errors.Is(err, logic.ErrConflict) {
		t.Fatalf("SendSignupCode for a registered address = %v, want ErrConflict", err)
	}
	if len(f.sender.sent) != 1 {
		t.Errorf("sent %d messages, want 1", len(f.sender.sent))
	}
}

func TestSignupCodeIsSpentOnlyAfterOtherChecks(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	if err := f.svc.SendSignupCode(ctx, "bob@example.com"); err != nil {
		t.Fatalf("SendSignupCode: %v", err)
	}
	code := f.sender.lastCode(t)
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "bob@example.com", "short", code, ""); !errors.Is(err, logic.ErrInvalidInput) {
		t.Fatalf("short password = %v, want ErrInvalidInput", err)
	}
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "bob@example.com", signupPassword, code, ""); err != nil {
		t.Fatalf("SignUpTenant after a refused attempt: %v", err)
	}
}

func TestSignupWrongCodes(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	if err := f.svc.SendSignupCode(ctx, "cat@example.com"); err != nil {
		t.Fatalf("SendSignupCode: %v", err)
	}
	code := f.sender.lastCode(t)
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	for i := 0; i < signupcode.MaxAttempts; i++ {
		if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "cat@example.com", signupPassword, wrong, ""); !errors.Is(err, logic.ErrVerificationCode) {
			t.Fatalf("wrong code = %v, want ErrVerificationCode", err)
		}
	}
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "cat@example.com", signupPassword, code, ""); !errors.Is(err, logic.ErrVerificationCode) {
		t.Fatalf("right code after the attempts ran out = %v, want ErrVerificationCode", err)
	}
}

func TestSignupCodeExpires(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	if err := f.svc.SendSignupCode(ctx, "dan@example.com"); err != nil {
		t.Fatalf("SendSignupCode: %v", err)
	}
	code := f.sender.lastCode(t)
	f.clock.Advance(signupcode.TTL)
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "dan@example.com", signupPassword, code, ""); !errors.Is(err, logic.ErrVerificationCode) {
		t.Fatalf("expired code = %v, want ErrVerificationCode", err)
	}
}

func TestSendSignupCodeCooldown(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	if err := f.svc.SendSignupCode(ctx, "eve@example.com"); err != nil {
		t.Fatalf("SendSignupCode: %v", err)
	}
	err := f.svc.SendSignupCode(ctx, "eve@example.com")
	var wait *logic.RetryAfterError
	if !errors.Is(err, logic.ErrRateLimited) || !errors.As(err, &wait) || wait.Wait != signupcode.Cooldown {
		t.Fatalf("second send = %v, want RetryAfterError{%v}", err, signupcode.Cooldown)
	}
	f.clock.Advance(signupcode.Cooldown)
	if err := f.svc.SendSignupCode(ctx, "eve@example.com"); err != nil {
		t.Fatalf("send after the cooldown: %v", err)
	}
}

func TestSendSignupCodeProviderFailure(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	f.sender.fail = errors.New("mailer: Brevo answered HTTP 401 (unauthorized)")
	if err := f.svc.SendSignupCode(ctx, "fay@example.com"); !errors.Is(err, logic.ErrUnavailable) {
		t.Fatalf("SendSignupCode with a failing provider = %v, want ErrUnavailable", err)
	}
	// The failed send left no cooldown behind.
	f.sender.fail = nil
	if err := f.svc.SendSignupCode(ctx, "fay@example.com"); err != nil {
		t.Fatalf("retry after a failed send: %v", err)
	}
}

func TestSendSignupCodeRefusesBadAddress(t *testing.T) {
	f := newVerificationFixture(t)
	for _, email := range []string{"", "not-an-address", "Ann <ann@example.com>"} {
		if err := f.svc.SendSignupCode(context.Background(), email); !errors.Is(err, logic.ErrInvalidInput) {
			t.Errorf("SendSignupCode(%q) = %v, want ErrInvalidInput", email, err)
		}
	}
	if len(f.sender.sent) != 0 {
		t.Errorf("sent %d messages for invalid addresses", len(f.sender.sent))
	}
}

func TestSignupWithoutVerificationIgnoresTheCode(t *testing.T) {
	svc := logic.New(memstore.New(), newFakeClock())
	if enabled, err := svc.SignupVerificationEnabled(context.Background()); err != nil || enabled {
		t.Fatal("verification is on without WithEmail")
	}
	if err := svc.SendSignupCode(context.Background(), "gus@example.com"); !errors.Is(err, logic.ErrSignupVerificationOff) {
		t.Fatalf("SendSignupCode = %v, want ErrSignupVerificationOff", err)
	}
	if _, _, err := svc.SignUpTenant(context.Background(), "Acme", "gus@example.com", signupPassword, "", ""); err != nil {
		t.Fatalf("SignUpTenant without verification: %v", err)
	}
}
