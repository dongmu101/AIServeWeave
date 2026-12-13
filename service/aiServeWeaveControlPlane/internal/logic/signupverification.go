package logic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"log/slog"
	"time"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
)

var (
	// ErrSignupVerificationOff means this deployment does not mail sign-up
	// codes: no mail provider is configured.
	//
	// ErrSignupVerificationOff 表示本部署不发送注册验证码：没有配置邮件服务商。
	ErrSignupVerificationOff = errors.New("logic: sign-up email verification is not configured")
	// ErrVerificationCode covers a missing, wrong, expired or spent sign-up
	// code alike.
	//
	// ErrVerificationCode 同时覆盖注册验证码缺失、错误、过期与已用。
	ErrVerificationCode = errors.New("logic: invalid or expired verification code")
	// ErrRateLimited is a request refused by a rate bound. A *RetryAfterError
	// wraps it when the wait is known.
	//
	// ErrRateLimited 表示被频率上限拒绝的请求。等待时长已知时由 *RetryAfterError 包装。
	ErrRateLimited = errors.New("logic: rate limited")
)

// RetryAfterError is ErrRateLimited with the wait a caller should observe.
//
// RetryAfterError 是带有调用方应等待时长的 ErrRateLimited。
type RetryAfterError struct {
	Wait time.Duration
}

func (e *RetryAfterError) Error() string { return ErrRateLimited.Error() }

func (e *RetryAfterError) Unwrap() error { return ErrRateLimited }

// WithSignupVerification makes self-service sign-up require a code mailed
// through sender and checked against codes. Without it SignUpTenant ignores
// the code and SendSignupCode returns ErrSignupVerificationOff.
//
// WithSignupVerification 让自助注册必须通过经 sender 发送、由 codes 校验的验证码。没有它时
// SignUpTenant 忽略验证码，SendSignupCode 返回 ErrSignupVerificationOff。
func WithSignupVerification(sender mailer.Sender, codes signupcode.Store) Option {
	return func(s *Service) {
		if sender != nil && codes != nil {
			s.signupMailer, s.signupCodes = sender, codes
		}
	}
}

// SignupVerificationEnabled reports whether sign-up requires a mailed code.
//
// SignupVerificationEnabled 报告注册是否需要邮件验证码。
func (s *Service) SignupVerificationEnabled() bool { return s.signupCodes != nil }

// SendSignupCode mails a fresh sign-up code to email. An address that
// already belongs to a user gets ErrConflict and no email, matching what
// SignUpTenant would answer. A send the provider refuses forgets the code
// and its cooldown, so the person can retry at once.
//
// SendSignupCode 向 email 发送新的注册验证码。已属于某个用户的邮箱得到 ErrConflict 且不发信，
// 与 SignUpTenant 的回答一致。服务商拒绝发送时丢弃该验证码与冷却，此人可以立即重试。
func (s *Service) SendSignupCode(ctx context.Context, email string) error {
	if !s.SignupVerificationEnabled() {
		return ErrSignupVerificationOff
	}
	email, ok := bareEmail(email)
	if !ok {
		return ErrInvalidInput
	}
	if err := s.ownerEmailFree(ctx, email); err != nil {
		return err
	}

	code, err := s.signupCodes.Issue(ctx, email)
	switch {
	case errors.Is(err, signupcode.ErrCooldown):
		return &RetryAfterError{Wait: signupcode.Cooldown}
	case errors.Is(err, signupcode.ErrWindowFull):
		return &RetryAfterError{Wait: signupcode.Window}
	case err != nil:
		slog.Error("issuing a sign-up code failed", slog.String("error", err.Error()))
		return ErrUnavailable
	}

	msg, err := signupCodeMessage(email, code)
	if err == nil {
		err = s.signupMailer.Send(ctx, msg)
	}
	if err != nil {
		// The error names neither the recipient nor the key; see mailer.
		// 错误中既没有收件人也没有 key，见 mailer 包。
		slog.Warn("sending a sign-up code failed", slog.String("error", err.Error()))
		if discardErr := s.signupCodes.Discard(context.WithoutCancel(ctx), email); discardErr != nil {
			slog.Error("discarding an unsent sign-up code failed", slog.String("error", discardErr.Error()))
		}
		return ErrUnavailable
	}
	return nil
}

// checkSignupCode spends code for email when verification is on.
//
// checkSignupCode 在开启验证时为 email 消耗 code。
func (s *Service) checkSignupCode(ctx context.Context, email, code string) error {
	if !s.SignupVerificationEnabled() {
		return nil
	}
	switch err := s.signupCodes.Consume(ctx, email, code); {
	case err == nil:
		return nil
	case errors.Is(err, signupcode.ErrMismatch):
		return ErrVerificationCode
	default:
		slog.Error("checking a sign-up code failed", slog.String("error", err.Error()))
		return ErrUnavailable
	}
}

// signupCodeSubject is bilingual because the sign-up form's language is not
// known here.
//
// signupCodeSubject 是双语的，因为这里不知道注册表单使用的语言。
const signupCodeSubject = "AIServeWeave 注册验证码 / Your sign-up code"

var signupCodeHTML = htmltemplate.Must(htmltemplate.New("signup-code").Parse(`<!doctype html>
<html><body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif;color:#111;line-height:1.6">
<p>您正在注册 AIServeWeave，验证码为：</p>
<p style="font-size:28px;font-weight:600;letter-spacing:6px;margin:16px 0">{{.Code}}</p>
<p>验证码 {{.Minutes}} 分钟内有效，仅可使用一次。如果不是您本人操作，请忽略本邮件。</p>
<hr style="border:none;border-top:1px solid #ddd;margin:24px 0">
<p>Your AIServeWeave sign-up code is <strong>{{.Code}}</strong>.</p>
<p>It expires in {{.Minutes}} minutes and can be used once. If you did not request it, you can ignore this email.</p>
</body></html>`))

// signupCodeMessage renders the sign-up code email.
//
// signupCodeMessage 渲染注册验证码邮件。
func signupCodeMessage(email, code string) (mailer.Message, error) {
	minutes := int(signupcode.TTL / time.Minute)
	var html bytes.Buffer
	if err := signupCodeHTML.Execute(&html, struct {
		Code    string
		Minutes int
	}{code, minutes}); err != nil {
		return mailer.Message{}, err
	}
	text := fmt.Sprintf("您正在注册 AIServeWeave，验证码为：%s\n验证码 %d 分钟内有效，仅可使用一次。如果不是您本人操作，请忽略本邮件。\n\n"+
		"Your AIServeWeave sign-up code is %s.\nIt expires in %d minutes and can be used once. If you did not request it, you can ignore this email.\n",
		code, minutes, code, minutes)
	return mailer.Message{To: email, Subject: signupCodeSubject, HTML: html.String(), Text: text, Tags: []string{"signup-code"}}, nil
}
