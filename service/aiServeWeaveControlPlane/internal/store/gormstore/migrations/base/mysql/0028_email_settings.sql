CREATE TABLE IF NOT EXISTS email_settings (
 id BIGINT NOT NULL COMMENT '单行记录标识，固定为 1',
 enabled BOOLEAN NOT NULL COMMENT '是否开启注册邮箱验证',
 provider VARCHAR(16) NOT NULL COMMENT '邮件服务商：brevo 或 smtp',
 sender_email VARCHAR(255) NOT NULL COMMENT '发件人地址',
 sender_name VARCHAR(128) NOT NULL COMMENT '发件人名称',
 smtp_host VARCHAR(255) NOT NULL COMMENT 'SMTP 主机，Brevo 时为空',
 smtp_port BIGINT NOT NULL COMMENT 'SMTP 端口，Brevo 时为 0',
 smtp_username VARCHAR(255) NOT NULL COMMENT 'SMTP 登录名，无需登录时为空',
 smtp_security VARCHAR(16) NOT NULL COMMENT 'SMTP 加密方式：starttls、tls 或 none，Brevo 时为空',
 secret_ciphertext TEXT NOT NULL COMMENT '主密钥加密的 Brevo API Key 或 SMTP 密码，无密钥时为空',
 secret_last4 VARCHAR(8) NOT NULL COMMENT '密钥末四位',
 updated_by VARCHAR(40) NOT NULL COMMENT '最后保存的运维标识',
 created_at DATETIME(6) NOT NULL COMMENT '创建时间',
 updated_at DATETIME(6) NOT NULL COMMENT '最后更新时间',
 PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运维保存的平台邮件发送设置';
