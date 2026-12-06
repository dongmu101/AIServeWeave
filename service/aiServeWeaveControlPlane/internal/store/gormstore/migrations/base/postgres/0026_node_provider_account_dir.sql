ALTER TABLE node_providers ADD COLUMN account_dir VARCHAR(1024) NOT NULL DEFAULT '';
COMMENT ON COLUMN node_providers.account_dir IS 'codex 或 claude 运行时在节点上的登录目录，为空表示使用 Agent 自己的登录';
COMMENT ON TABLE node_providers IS '经控制面下发到节点的运行时配置';
COMMENT ON COLUMN node_providers.key_ciphertext IS '加密后的 API Key，没有 Key 的运行时为空';
