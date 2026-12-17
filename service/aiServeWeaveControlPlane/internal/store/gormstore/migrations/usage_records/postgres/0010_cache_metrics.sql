ALTER TABLE usage_records
  ADD COLUMN cache_prefix INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN cache_savings_micro BIGINT NULL,
  ADD COLUMN cache_miss_cost_micro BIGINT NULL;
