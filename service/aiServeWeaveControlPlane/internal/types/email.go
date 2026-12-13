package types

import "time"

// EmailSettings is the platform's saved email settings, without the secret.
// HasSecret says whether a Brevo key or SMTP password is saved; SecretLast4
// is set only for a Brevo key.
//
// EmailSettings 是平台已保存的邮件设置，不含密钥。HasSecret 表示是否保存了 Brevo Key 或
// SMTP 密码；SecretLast4 只对 Brevo Key 设置。
type EmailSettings struct {
	Enabled      bool      `json:"enabled"`
	Provider     string    `json:"provider"`
	SenderEmail  string    `json:"sender_email"`
	SenderName   string    `json:"sender_name"`
	SMTPHost     string    `json:"smtp_host"`
	SMTPPort     int       `json:"smtp_port"`
	SMTPUsername string    `json:"smtp_username"`
	SMTPSecurity string    `json:"smtp_security"`
	HasSecret    bool      `json:"has_secret"`
	SecretLast4  string    `json:"secret_last4"`
	UpdatedBy    string    `json:"updated_by"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// EmailSettingsResponse answers GET /operator/v1/email. Available is false
// only on a control plane built without platform email; Settings is null
// until something is saved.
//
// EmailSettingsResponse 回答 GET /operator/v1/email。只有未开启平台邮件的控制面 Available
// 为 false；保存之前 Settings 为 null。
type EmailSettingsResponse struct {
	Available bool           `json:"available"`
	Settings  *EmailSettings `json:"settings"`
}

// PutEmailSettingsRequest saves the platform's email settings. An omitted
// secret keeps the saved one while the provider (and for SMTP the host and
// username) stay the same.
//
// PutEmailSettingsRequest 保存平台的邮件设置。省略 secret 时，只要服务商（SMTP 还有主机与
// 登录名）不变就保留已保存的密钥。
type PutEmailSettingsRequest struct {
	Enabled      bool    `json:"enabled"`
	Provider     string  `json:"provider"`
	SenderEmail  string  `json:"sender_email"`
	SenderName   string  `json:"sender_name"`
	Secret       *string `json:"secret,omitempty"`
	SMTPHost     string  `json:"smtp_host"`
	SMTPPort     int     `json:"smtp_port"`
	SMTPUsername string  `json:"smtp_username"`
	SMTPSecurity string  `json:"smtp_security"`
}

// TestEmailRequest sends a test message to To with the saved settings.
//
// TestEmailRequest 用已保存的设置向 To 发送一封测试邮件。
type TestEmailRequest struct {
	To string `json:"to"`
}

// EmailErrorResponse is a refused save: Code is invalid_email_settings or
// secret_required, and Field the first offending field.
//
// EmailErrorResponse 是一次被拒的保存：Code 为 invalid_email_settings 或 secret_required，
// Field 是第一个出问题的字段。
type EmailErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	Field string `json:"field"`
}

// SignupOptionsResponse answers GET /admin/v1/auth/signup/options: whether
// sign-up currently asks for a mailed code.
//
// SignupOptionsResponse 回答 GET /admin/v1/auth/signup/options：注册当前是否要求邮件验证码。
type SignupOptionsResponse struct {
	EmailVerification bool `json:"email_verification"`
}
