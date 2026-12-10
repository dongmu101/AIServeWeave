ALTER TABLE tenants ADD COLUMN claude_prompt_cache_ttl VARCHAR(2) NOT NULL DEFAULT '5m';
COMMENT ON COLUMN tenants.claude_prompt_cache_ttl IS 'Claude 原生 Messages 提示词缓存时长';
