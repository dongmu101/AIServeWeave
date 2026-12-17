COMMENT ON COLUMN usage_records.cache_prefix IS '前缀诊断：0 未诊断，-1 无历史，-2 相同，-3 仅追加，-4 系统提示变化，-5 工具定义变化，正数为首条变化消息序号';
COMMENT ON COLUMN usage_records.cache_savings_micro IS '估算缓存净节省（微美元），可为负，未估算时为空';
COMMENT ON COLUMN usage_records.cache_miss_cost_micro IS '普通输入部分的估算采购成本（微美元），未估算时为空';
