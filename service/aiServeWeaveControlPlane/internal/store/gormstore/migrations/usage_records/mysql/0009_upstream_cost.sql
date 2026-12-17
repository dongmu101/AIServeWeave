ALTER TABLE usage_records ADD COLUMN upstream_cost_micro BIGINT NULL COMMENT '上游估算成本（微美元），未知时为空';
