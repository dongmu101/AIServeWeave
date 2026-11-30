ALTER TABLE users ADD COLUMN signup_ip VARCHAR(64) NOT NULL DEFAULT '';
COMMENT ON COLUMN users.signup_ip IS '自助注册的来源 IP，以其他方式创建的用户为空';
