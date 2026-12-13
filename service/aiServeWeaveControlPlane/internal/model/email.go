package model

import "time"

// Email providers. / 邮件服务商。
const (
	EmailProviderBrevo = "brevo"
	EmailProviderSMTP  = "smtp"
)

// EmailSettingsRowID is the id of the single email_settings row.
//
// EmailSettingsRowID 是 email_settings 唯一一行的 id。
const EmailSettingsRowID = 1

// EmailSettings is how the platform sends mail, saved by a platform
// operator. SecretCiphertext holds the Brevo API key or the SMTP password,
// sealed with the email master key; it may be empty for an SMTP relay that
// needs no login. Enabled turns sign-up email verification on.
//
// EmailSettings 是平台发送邮件的方式，由平台运维保存。SecretCiphertext 存放 Brevo API Key
// 或 SMTP 密码，以邮件主密钥加密；不需要登录的 SMTP 中继可以为空。Enabled 开启注册邮箱验证。
type EmailSettings struct {
	ID               int64     `gorm:"primaryKey;autoIncrement:false"`
	Enabled          bool      `gorm:"not null"`
	Provider         string    `gorm:"size:16;not null"`
	SenderEmail      string    `gorm:"size:255;not null"`
	SenderName       string    `gorm:"size:128;not null"`
	SMTPHost         string    `gorm:"column:smtp_host;size:255;not null"`
	SMTPPort         int64     `gorm:"column:smtp_port;not null"`
	SMTPUsername     string    `gorm:"column:smtp_username;size:255;not null"`
	SMTPSecurity     string    `gorm:"column:smtp_security;size:16;not null"`
	SecretCiphertext string    `gorm:"type:text;not null"`
	SecretLast4      string    `gorm:"size:8;not null"`
	UpdatedBy        string    `gorm:"size:40;not null"`
	CreatedAt        time.Time `gorm:"not null;autoCreateTime:false"`
	UpdatedAt        time.Time `gorm:"not null;autoUpdateTime:false"`
}

// TableName pins the table name.
//
// TableName 钉死表名。
func (EmailSettings) TableName() string { return "email_settings" }
