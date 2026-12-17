ALTER TABLE usage_records ADD COLUMN upstream_cost_micro BIGINT NULL;
COMMENT ON COLUMN usage_records.upstream_cost_micro IS '上游估算成本（微美元），未知时为空';
