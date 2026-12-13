package logic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// Limits on saved email settings. / 已保存邮件设置的上限。
const (
	MaxEmailSecretBytes  = 512
	MaxEmailSenderName   = 128
	MaxSMTPHostBytes     = 255
	MaxSMTPUsernameBytes = 255
	EmailTestSendTimeout = 20 * time.Second
)

// EmailConfig turns platform email on: an operator may save how mail is
// sent, and self-service sign-up then asks for a mailed code while the saved
// settings are enabled.
//
// EmailConfig 开启平台邮件：运维可以保存发信方式，保存的设置启用时，自助注册要求邮件验证码。
type EmailConfig struct {
	// Secrets seals the Brevo API key or SMTP password.
	// Secrets 加密 Brevo API Key 或 SMTP 密码。
	Secrets *ProviderSecrets
	// Codes keeps sign-up codes.
	// Codes 保存注册验证码。
	Codes signupcode.Store
	// BrevoBaseURL overrides Brevo's API base, for tests.
	// BrevoBaseURL 覆盖 Brevo 接口基址，用于测试。
	BrevoBaseURL string
	// NewSender builds the sender for saved settings; nil uses the mailer
	// package.
	// NewSender 按已保存的设置构建发送器；为 nil 时使用 mailer 包。
	NewSender func(EmailSenderSettings) (mailer.Sender, error)
}

// EmailSenderSettings is everything a sender needs, the secret in clear.
//
// EmailSenderSettings 是构建发送器所需的全部内容，其中密钥为明文。
type EmailSenderSettings struct {
	Provider     string
	SenderEmail  string
	SenderName   string
	Secret       string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPSecurity string
	BrevoBaseURL string
}

// WithEmail turns platform email on. Without it the operator endpoints
// report the feature off and sign-up needs no code.
//
// WithEmail 开启平台邮件。没有它时运维接口报告未开启，注册也不需要验证码。
func WithEmail(cfg EmailConfig) Option {
	if cfg.NewSender == nil {
		cfg.NewSender = newMailSender
	}
	return func(s *Service) {
		if cfg.Secrets != nil && cfg.Codes != nil {
			s.email = &cfg
		}
	}
}

func newMailSender(in EmailSenderSettings) (mailer.Sender, error) {
	switch in.Provider {
	case model.EmailProviderBrevo:
		return mailer.NewBrevo(mailer.BrevoConfig{APIKey: in.Secret, SenderEmail: in.SenderEmail, SenderName: in.SenderName, BaseURL: in.BrevoBaseURL})
	case model.EmailProviderSMTP:
		return mailer.NewSMTP(mailer.SMTPConfig{
			Host: in.SMTPHost, Port: in.SMTPPort, Username: in.SMTPUsername, Password: in.Secret,
			Security: in.SMTPSecurity, SenderEmail: in.SenderEmail, SenderName: in.SenderName,
		})
	default:
		return nil, errors.New("logic: unknown email provider")
	}
}

// Codes a refused email settings call carries. / 邮件设置调用被拒时携带的错误码。
const (
	EmailInvalid        = "invalid_email_settings"
	EmailSecretRequired = "secret_required"
)

// EmailError is a refused email settings save. It unwraps to
// ErrInvalidInput. Field names the first offending field.
//
// EmailError 是一次被拒的邮件设置保存，Unwrap 为 ErrInvalidInput。Field 指出第一个出问题的字段。
type EmailError struct {
	Code  string
	Field string
}

func (e *EmailError) Error() string { return "email: " + e.Code + " (" + e.Field + ")" }

func (e *EmailError) Unwrap() error { return ErrInvalidInput }

// EmailInput is one save. A nil Secret keeps the saved one, provided it
// would still go to the same place: the same provider and, for SMTP, the
// same host and username.
//
// EmailInput 是一次保存。Secret 为 nil 表示保留已保存的密钥，前提是它仍发往同一处：服务商相同，
// SMTP 还要求主机与登录名相同。
type EmailInput struct {
	Enabled      bool
	Provider     string
	SenderEmail  string
	SenderName   string
	Secret       *string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPSecurity string
}

// EmailView is the saved settings without the secret.
//
// EmailView 是不含密钥的已保存设置。
type EmailView struct {
	Enabled      bool
	Provider     string
	SenderEmail  string
	SenderName   string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPSecurity string
	HasSecret    bool
	SecretLast4  string
	UpdatedBy    string
	UpdatedAt    time.Time
}

// EmailStatus answers a read: whether email may be configured, and what is
// saved.
//
// EmailStatus 是读取的答复：能否配置邮件，以及已保存的内容。
type EmailStatus struct {
	Available bool
	Settings  *EmailView
}

func emailAAD() []byte { return []byte("aisw-email-settings/v1") }

func emailView(row model.EmailSettings) EmailView {
	return EmailView{
		Enabled: row.Enabled, Provider: row.Provider, SenderEmail: row.SenderEmail, SenderName: row.SenderName,
		SMTPHost: row.SMTPHost, SMTPPort: int(row.SMTPPort), SMTPUsername: row.SMTPUsername, SMTPSecurity: row.SMTPSecurity,
		HasSecret: row.SecretCiphertext != "", SecretLast4: row.SecretLast4, UpdatedBy: row.UpdatedBy, UpdatedAt: row.UpdatedAt,
	}
}

// GetEmailSettings reports the platform's email settings, without the
// secret. Only a platform operator may read them.
//
// GetEmailSettings 报告平台的邮件设置（不含密钥）。只有平台运维可以读取。
func (s *Service) GetEmailSettings(ctx context.Context, actor Actor) (EmailStatus, error) {
	if !isPlatformActor(actor) {
		return EmailStatus{}, ErrForbidden
	}
	if s.email == nil {
		return EmailStatus{}, nil
	}
	out := EmailStatus{Available: true}
	row, err := s.store.GetEmailSettings(ctx)
	switch {
	case err == nil:
		view := emailView(row)
		out.Settings = &view
	case !errors.Is(err, store.ErrNotFound):
		return EmailStatus{}, translate(err)
	}
	return out, nil
}

// PutEmailSettings validates in and saves it. It does not send anything;
// SendTestEmail checks the saved settings.
//
// PutEmailSettings 校验 in 并保存。它不发送任何邮件；用 SendTestEmail 检查已保存的设置。
func (s *Service) PutEmailSettings(ctx context.Context, actor Actor, in EmailInput) (EmailView, error) {
	if !isPlatformActor(actor) {
		return EmailView{}, ErrForbidden
	}
	if s.email == nil {
		return EmailView{}, ErrNotFound
	}
	row, verr := checkEmailInput(in)
	if verr != nil {
		return EmailView{}, verr
	}
	needsSecret := row.Provider == model.EmailProviderBrevo || row.SMTPUsername != ""

	var secret string
	switch {
	case !needsSecret:
	case in.Secret != nil:
		secret = strings.TrimSpace(*in.Secret)
		if !validEmailSecret(row.Provider, secret) {
			return EmailView{}, &EmailError{Code: EmailInvalid, Field: "secret"}
		}
	default:
		// Keeping the secret is allowed only while it goes to the same
		// place; otherwise a save could send it to a new host.
		// 只有密钥仍发往同一处时才允许保留，否则一次保存就能把它发往新的主机。
		saved, err := s.store.GetEmailSettings(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return EmailView{}, &EmailError{Code: EmailSecretRequired, Field: "secret"}
		}
		if err != nil {
			return EmailView{}, translate(err)
		}
		if saved.SecretCiphertext == "" || saved.Provider != row.Provider ||
			(row.Provider == model.EmailProviderSMTP && (saved.SMTPHost != row.SMTPHost || saved.SMTPUsername != row.SMTPUsername)) {
			return EmailView{}, &EmailError{Code: EmailSecretRequired, Field: "secret"}
		}
		plain, err := s.email.Secrets.openWith(emailAAD(), saved.SecretCiphertext)
		if err != nil {
			// A changed master key: the saved secret cannot be kept.
			// 主密钥变了：已保存的密钥无法保留。
			return EmailView{}, &EmailError{Code: EmailSecretRequired, Field: "secret"}
		}
		secret = plain
	}
	if secret != "" {
		ciphertext, err := s.email.Secrets.sealWith(emailAAD(), secret)
		if err != nil {
			return EmailView{}, ErrUnavailable
		}
		row.SecretCiphertext, row.SecretLast4 = ciphertext, last4(secret)
		if row.Provider == model.EmailProviderSMTP {
			// A password's tail says more than an API key's.
			// 密码的末尾比 API Key 的末尾泄露得更多。
			row.SecretLast4 = ""
		}
	}

	now := s.clock.Now().UTC()
	row.UpdatedBy, row.CreatedAt, row.UpdatedAt = actor.UserID, now, now
	if err := s.store.PutEmailSettings(ctx, &row); err != nil {
		return EmailView{}, translate(err)
	}
	where := row.SMTPHost
	if row.Provider == model.EmailProviderBrevo {
		where = "api.brevo.com"
	}
	s.audit(ctx, model.PlatformScope, actor.UserID, model.ActionEmailSettingsUpdate, model.PlatformScope,
		fmt.Sprintf("provider=%s host=%s sender=%s enabled=%t", row.Provider, where, row.SenderEmail, row.Enabled), actor.IP)
	return emailView(row), nil
}

// DeleteEmailSettings removes the saved settings; sign-up then needs no code.
//
// DeleteEmailSettings 删除已保存的设置；此后注册不再需要验证码。
func (s *Service) DeleteEmailSettings(ctx context.Context, actor Actor) error {
	if !isPlatformActor(actor) {
		return ErrForbidden
	}
	if s.email == nil {
		return ErrNotFound
	}
	if err := s.store.DeleteEmailSettings(ctx); err != nil {
		return translate(err)
	}
	s.audit(ctx, model.PlatformScope, actor.UserID, model.ActionEmailSettingsDelete, model.PlatformScope, "", actor.IP)
	return nil
}

// SendTestEmail sends one message to `to` with the saved settings, enabled
// or not. A refusal from the provider is ErrUnavailable; the log keeps only
// the provider's status or reply code.
//
// SendTestEmail 用已保存的设置（无论是否启用）向 to 发送一封邮件。服务商拒绝时返回
// ErrUnavailable；日志只保留服务商的状态码或应答码。
func (s *Service) SendTestEmail(ctx context.Context, actor Actor, to string) error {
	if !isPlatformActor(actor) {
		return ErrForbidden
	}
	if s.email == nil {
		return ErrNotFound
	}
	to, ok := bareEmail(to)
	if !ok {
		return ErrInvalidInput
	}
	row, err := s.store.GetEmailSettings(ctx)
	if err != nil {
		return translate(err)
	}
	sender, err := s.senderFor(row)
	if err != nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(ctx, EmailTestSendTimeout)
	defer cancel()
	err = sender.Send(sendCtx, mailer.Message{
		To: to, Subject: "AIServeWeave 测试邮件 / Test email",
		Text: "这是一封来自 AIServeWeave 运维平台的测试邮件，说明邮件发送设置可用。\n\nThis is a test email from the AIServeWeave operations console. Email delivery works.\n",
		HTML: "<p>这是一封来自 AIServeWeave 运维平台的测试邮件，说明邮件发送设置可用。</p><p>This is a test email from the AIServeWeave operations console. Email delivery works.</p>",
		Tags: []string{"test"},
	})
	if err != nil {
		slog.Warn("sending a test email failed", slog.String("provider", row.Provider), slog.String("error", err.Error()))
		return ErrUnavailable
	}
	s.audit(ctx, model.PlatformScope, actor.UserID, model.ActionEmailTestSend, model.PlatformScope, "provider="+row.Provider, actor.IP)
	return nil
}

// senderFor opens row's secret and builds its sender.
//
// senderFor 解密 row 的密钥并构建其发送器。
func (s *Service) senderFor(row model.EmailSettings) (mailer.Sender, error) {
	var secret string
	if row.SecretCiphertext != "" {
		plain, err := s.email.Secrets.openWith(emailAAD(), row.SecretCiphertext)
		if err != nil {
			slog.Error("opening the saved email secret failed; save the email settings again")
			return nil, ErrUnavailable
		}
		secret = plain
	}
	sender, err := s.email.NewSender(EmailSenderSettings{
		Provider: row.Provider, SenderEmail: row.SenderEmail, SenderName: row.SenderName, Secret: secret,
		SMTPHost: row.SMTPHost, SMTPPort: int(row.SMTPPort), SMTPUsername: row.SMTPUsername, SMTPSecurity: row.SMTPSecurity,
		BrevoBaseURL: s.email.BrevoBaseURL,
	})
	if err != nil {
		slog.Error("building the email sender failed", slog.String("error", err.Error()))
		return nil, ErrUnavailable
	}
	return sender, nil
}

// signupSender returns the sender sign-up codes go through, or nil when
// sign-up verification is off: no email feature, nothing saved, or saved
// but disabled.
//
// signupSender 返回注册验证码所用的发送器；注册验证关闭时（没有邮件功能、未保存，或已保存但
// 未启用）返回 nil。
func (s *Service) signupSender(ctx context.Context) (mailer.Sender, error) {
	if s.email == nil {
		return nil, nil
	}
	row, err := s.store.GetEmailSettings(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if !row.Enabled {
		return nil, nil
	}
	return s.senderFor(row)
}

// SignupVerificationEnabled reports whether sign-up currently requires a
// mailed code.
//
// SignupVerificationEnabled 报告注册当前是否需要邮件验证码。
func (s *Service) SignupVerificationEnabled(ctx context.Context) (bool, error) {
	if s.email == nil {
		return false, nil
	}
	row, err := s.store.GetEmailSettings(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		return false, ErrUnavailable
	}
	return row.Enabled, nil
}

// checkEmailInput validates and normalizes everything but the secret.
//
// checkEmailInput 校验并规范化除密钥以外的全部内容。
func checkEmailInput(in EmailInput) (model.EmailSettings, error) {
	invalid := func(field string) (model.EmailSettings, error) {
		return model.EmailSettings{}, &EmailError{Code: EmailInvalid, Field: field}
	}
	row := model.EmailSettings{Enabled: in.Enabled, Provider: in.Provider}
	sender, ok := bareEmail(in.SenderEmail)
	if !ok {
		return invalid("sender_email")
	}
	row.SenderEmail = sender
	name := strings.TrimSpace(in.SenderName)
	if utf8.RuneCountInString(name) > MaxEmailSenderName || !printableText(name) {
		return invalid("sender_name")
	}
	row.SenderName = name

	switch in.Provider {
	case model.EmailProviderBrevo:
		return row, nil
	case model.EmailProviderSMTP:
	default:
		return invalid("provider")
	}
	host := strings.ToLower(strings.TrimSpace(in.SMTPHost))
	if !validSMTPHost(host) {
		return invalid("smtp_host")
	}
	if in.SMTPPort < 1 || in.SMTPPort > 65535 {
		return invalid("smtp_port")
	}
	switch in.SMTPSecurity {
	case mailer.SMTPStartTLS, mailer.SMTPTLS, mailer.SMTPNone:
	default:
		return invalid("smtp_security")
	}
	username := strings.TrimSpace(in.SMTPUsername)
	if len(username) > MaxSMTPUsernameBytes || !printableText(username) {
		return invalid("smtp_username")
	}
	if username != "" && in.SMTPSecurity == mailer.SMTPNone {
		// A password is never sent in the clear. / 密码绝不以明文发送。
		return invalid("smtp_security")
	}
	row.SMTPHost, row.SMTPPort, row.SMTPSecurity, row.SMTPUsername = host, int64(in.SMTPPort), in.SMTPSecurity, username
	return row, nil
}

// validSMTPHost accepts a DNS name or an IP address, nothing with a scheme,
// port, path or space.
//
// validSMTPHost 接受 DNS 名称或 IP 地址，不接受带协议、端口、路径或空格的值。
func validSMTPHost(host string) bool {
	if host == "" || len(host) > MaxSMTPHostBytes {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validEmailSecret checks a Brevo key (printable ASCII) or an SMTP password
// (any text without control characters).
//
// validEmailSecret 检查 Brevo Key（可打印 ASCII）或 SMTP 密码（不含控制字符的任意文本）。
func validEmailSecret(provider, secret string) bool {
	if secret == "" || len(secret) > MaxEmailSecretBytes {
		return false
	}
	if provider == model.EmailProviderBrevo {
		return printableASCII(secret)
	}
	return utf8.ValidString(secret) && printableText(secret)
}

func printableText(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
