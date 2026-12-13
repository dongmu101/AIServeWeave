CREATE TABLE IF NOT EXISTS email_settings (
 id BIGINT NOT NULL PRIMARY KEY,
 enabled BOOLEAN NOT NULL,
 provider VARCHAR(16) NOT NULL,
 sender_email VARCHAR(255) NOT NULL,
 sender_name VARCHAR(128) NOT NULL,
 smtp_host VARCHAR(255) NOT NULL,
 smtp_port BIGINT NOT NULL,
 smtp_username VARCHAR(255) NOT NULL,
 smtp_security VARCHAR(16) NOT NULL,
 secret_ciphertext TEXT NOT NULL,
 secret_last4 VARCHAR(8) NOT NULL,
 updated_by VARCHAR(40) NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL
);
COMMENT ON TABLE email_settings IS '运维保存的平台邮件发送设置';
COMMENT ON COLUMN email_settings.id IS '单行记录标识，固定为 1';
COMMENT ON COLUMN email_settings.enabled IS '是否开启注册邮箱验证';
COMMENT ON COLUMN email_settings.provider IS '邮件服务商：brevo 或 smtp';
COMMENT ON COLUMN email_settings.sender_email IS '发件人地址';
COMMENT ON COLUMN email_settings.sender_name IS '发件人名称';
COMMENT ON COLUMN email_settings.smtp_host IS 'SMTP 主机，Brevo 时为空';
COMMENT ON COLUMN email_settings.smtp_port IS 'SMTP 端口，Brevo 时为 0';
COMMENT ON COLUMN email_settings.smtp_username IS 'SMTP 登录名，无需登录时为空';
COMMENT ON COLUMN email_settings.smtp_security IS 'SMTP 加密方式：starttls、tls 或 none，Brevo 时为空';
COMMENT ON COLUMN email_settings.secret_ciphertext IS '主密钥加密的 Brevo API Key 或 SMTP 密码，无密钥时为空';
COMMENT ON COLUMN email_settings.secret_last4 IS '密钥末四位';
COMMENT ON COLUMN email_settings.updated_by IS '最后保存的运维标识';
COMMENT ON COLUMN email_settings.created_at IS '创建时间';
COMMENT ON COLUMN email_settings.updated_at IS '最后更新时间';
