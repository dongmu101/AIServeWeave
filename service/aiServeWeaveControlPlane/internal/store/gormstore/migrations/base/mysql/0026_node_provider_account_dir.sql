ALTER TABLE node_providers
    ADD COLUMN account_dir VARCHAR(1024) NOT NULL DEFAULT '' COMMENT 'codex 或 claude 运行时在节点上的登录目录，为空表示使用 Agent 自己的登录',
    MODIFY COLUMN key_ciphertext TEXT NOT NULL COMMENT '加密后的 API Key，没有 Key 的运行时为空',
    COMMENT = '经控制面下发到节点的运行时配置';
