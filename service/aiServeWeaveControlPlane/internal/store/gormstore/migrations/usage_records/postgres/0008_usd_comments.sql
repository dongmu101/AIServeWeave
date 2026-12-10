COMMENT ON COLUMN usage_records.cost_micro IS '本次请求的计费金额，单位为微美元';
COMMENT ON COLUMN usage_records.base_cost_micro IS '应用价格倍率前的基础费用，单位为微美元';
COMMENT ON COLUMN usage_records.charged IS '是否实际扣费，未记录扣费结果时为 NULL';
