package logic_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
)

func smtpInput(password *string) logic.EmailInput {
	return logic.EmailInput{
		Enabled: true, Provider: model.EmailProviderSMTP, SenderEmail: "no-reply@example.com", SenderName: "AISW",
		Secret: password, SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPUsername: "mailer", SMTPSecurity: mailer.SMTPStartTLS,
	}
}

func ptr(s string) *string { return &s }

func TestEmailSettingsSMTPRoundTrip(t *testing.T) {
	f := newEmailService(t)
	ctx := context.Background()

	status, err := f.svc.GetEmailSettings(ctx, platformOperator)
	if err != nil || !status.Available || status.Settings != nil {
		t.Fatalf("GetEmailSettings before saving = %+v, %v", status, err)
	}
	view, err := f.svc.PutEmailSettings(ctx, platformOperator, smtpInput(ptr("pass word")))
	if err != nil {
		t.Fatalf("PutEmailSettings: %v", err)
	}
	if !view.HasSecret || view.SecretLast4 != "" || view.SMTPHost != "smtp.example.com" || view.SMTPPort != 587 {
		t.Errorf("view = %+v", view)
	}

	// A test email goes through a sender built from the saved settings.
	if err := f.svc.SendTestEmail(ctx, platformOperator, "ops@example.com"); err != nil {
		t.Fatalf("SendTestEmail: %v", err)
	}
	built := f.built[len(f.built)-1]
	if built.Provider != model.EmailProviderSMTP || built.Secret != "pass word" || built.SMTPUsername != "mailer" || built.SMTPSecurity != mailer.SMTPStartTLS {
		t.Errorf("sender built from %+v", built)
	}
	if f.sender.sent[len(f.sender.sent)-1].To != "ops@example.com" {
		t.Error("the test email went elsewhere")
	}

	// Saving again without a password keeps it while host and username stay.
	if _, err := f.svc.PutEmailSettings(ctx, platformOperator, smtpInput(nil)); err != nil {
		t.Fatalf("PutEmailSettings keeping the password: %v", err)
	}
	_ = f.svc.SendTestEmail(ctx, platformOperator, "ops@example.com")
	if f.built[len(f.built)-1].Secret != "pass word" {
		t.Error("the kept password changed")
	}

	// A new host needs the password retyped.
	moved := smtpInput(nil)
	moved.SMTPHost = "evil.example.net"
	var refused *logic.EmailError
	if _, err := f.svc.PutEmailSettings(ctx, platformOperator, moved); !errors.As(err, &refused) || refused.Code != logic.EmailSecretRequired {
		t.Fatalf("new host without password = %v, want secret_required", err)
	}
	// So does switching to Brevo.
	brevo := logic.EmailInput{Provider: model.EmailProviderBrevo, SenderEmail: "no-reply@example.com"}
	if _, err := f.svc.PutEmailSettings(ctx, platformOperator, brevo); !errors.As(err, &refused) || refused.Code != logic.EmailSecretRequired {
		t.Fatalf("provider switch without key = %v, want secret_required", err)
	}

	if err := f.svc.DeleteEmailSettings(ctx, platformOperator); err != nil {
		t.Fatalf("DeleteEmailSettings: %v", err)
	}
	if err := f.svc.SendTestEmail(ctx, platformOperator, "ops@example.com"); !errors.Is(err, logic.ErrNotFound) {
		t.Fatalf("SendTestEmail after delete = %v, want ErrNotFound", err)
	}
	if err := f.svc.DeleteEmailSettings(ctx, platformOperator); !errors.Is(err, logic.ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
}

func TestEmailSettingsSMTPRelayWithoutLogin(t *testing.T) {
	f := newEmailService(t)
	in := smtpInput(nil)
	in.SMTPUsername, in.SMTPSecurity, in.SMTPPort = "", mailer.SMTPNone, 25
	view, err := f.svc.PutEmailSettings(context.Background(), platformOperator, in)
	if err != nil {
		t.Fatalf("PutEmailSettings: %v", err)
	}
	if view.HasSecret {
		t.Error("a relay without login has a secret")
	}
}

func TestEmailSettingsValidation(t *testing.T) {
	f := newEmailService(t)
	cases := map[string]func(*logic.EmailInput){
		"provider":             func(in *logic.EmailInput) { in.Provider = "ses" },
		"sender_email":         func(in *logic.EmailInput) { in.SenderEmail = "AISW <a@example.com>" },
		"sender_name":          func(in *logic.EmailInput) { in.SenderName = "a\r\nBcc: x" },
		"smtp_host scheme":     func(in *logic.EmailInput) { in.SMTPHost = "smtp://smtp.example.com" },
		"smtp_host port":       func(in *logic.EmailInput) { in.SMTPHost = "smtp.example.com:587" },
		"smtp_port":            func(in *logic.EmailInput) { in.SMTPPort = 0 },
		"smtp_security":        func(in *logic.EmailInput) { in.SMTPSecurity = "ssl" },
		"login in clear":       func(in *logic.EmailInput) { in.SMTPSecurity = mailer.SMTPNone },
		"control in password":  func(in *logic.EmailInput) { in.Secret = ptr("a\nb") },
		"missing new password": func(in *logic.EmailInput) { in.Secret = nil },
	}
	for name, mutate := range cases {
		in := smtpInput(ptr("password"))
		mutate(&in)
		if _, err := f.svc.PutEmailSettings(context.Background(), platformOperator, in); !errors.Is(err, logic.ErrInvalidInput) {
			t.Errorf("%s: PutEmailSettings = %v, want ErrInvalidInput", name, err)
		}
	}
	brevo := logic.EmailInput{Provider: model.EmailProviderBrevo, SenderEmail: "a@example.com", Secret: ptr("key with space")}
	if _, err := f.svc.PutEmailSettings(context.Background(), platformOperator, brevo); !errors.Is(err, logic.ErrInvalidInput) {
		t.Errorf("Brevo key with a space = %v, want ErrInvalidInput", err)
	}
}

func TestEmailSettingsArePlatformOnly(t *testing.T) {
	f := newEmailService(t)
	tenantOwner := logic.Actor{UserID: "usr_1", TenantID: "tnt_1", Role: model.RoleOwner}
	if _, err := f.svc.GetEmailSettings(context.Background(), tenantOwner); !errors.Is(err, logic.ErrForbidden) {
		t.Errorf("tenant read = %v", err)
	}
	if _, err := f.svc.PutEmailSettings(context.Background(), tenantOwner, smtpInput(ptr("p"))); !errors.Is(err, logic.ErrForbidden) {
		t.Errorf("tenant write = %v", err)
	}
	if err := f.svc.SendTestEmail(context.Background(), tenantOwner, "a@example.com"); !errors.Is(err, logic.ErrForbidden) {
		t.Errorf("tenant test send = %v", err)
	}
}

func TestEmailFeatureOffWithoutWithEmail(t *testing.T) {
	svc := logic.New(memstore.New(), newFakeClock())
	status, err := svc.GetEmailSettings(context.Background(), platformOperator)
	if err != nil || status.Available {
		t.Fatalf("GetEmailSettings = %+v, %v", status, err)
	}
	if _, err := svc.PutEmailSettings(context.Background(), platformOperator, smtpInput(ptr("p"))); !errors.Is(err, logic.ErrNotFound) {
		t.Fatalf("PutEmailSettings = %v, want ErrNotFound", err)
	}
}

func TestDisabledSettingsNeedNoCode(t *testing.T) {
	f := newVerificationFixture(t)
	ctx := context.Background()
	in := logic.EmailInput{Enabled: false, Provider: model.EmailProviderBrevo, SenderEmail: "no-reply@example.com"}
	if _, err := f.svc.PutEmailSettings(ctx, platformOperator, in); err != nil {
		t.Fatalf("disabling: %v", err)
	}
	if err := f.svc.SendSignupCode(ctx, "hal@example.com"); !errors.Is(err, logic.ErrSignupVerificationOff) {
		t.Fatalf("SendSignupCode while disabled = %v, want ErrSignupVerificationOff", err)
	}
	if _, _, err := f.svc.SignUpTenant(ctx, "Acme", "hal@example.com", signupPassword, "", ""); err != nil {
		t.Fatalf("SignUpTenant while disabled: %v", err)
	}
	// The Brevo key survived the disabling save, and a test still works.
	if err := f.svc.SendTestEmail(ctx, platformOperator, "ops@example.com"); err != nil {
		t.Fatalf("SendTestEmail while disabled: %v", err)
	}
	if got := f.built[len(f.built)-1].Secret; !strings.HasPrefix(got, "xkeysib-") {
		t.Errorf("kept key = %q", got)
	}
}

func TestTestEmailProviderFailureIsUnavailable(t *testing.T) {
	f := newVerificationFixture(t)
	f.sender.fail = errors.New("mailer: SMTP auth answered 535")
	if err := f.svc.SendTestEmail(context.Background(), platformOperator, "ops@example.com"); !errors.Is(err, logic.ErrUnavailable) {
		t.Fatalf("SendTestEmail = %v, want ErrUnavailable", err)
	}
	if err := f.svc.SendTestEmail(context.Background(), platformOperator, "not an address"); !errors.Is(err, logic.ErrInvalidInput) {
		t.Fatalf("SendTestEmail to a bad address = %v, want ErrInvalidInput", err)
	}
}
