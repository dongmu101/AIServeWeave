ALTER TABLE usage_records
    MODIFY COLUMN cache_prefix INTEGER NOT NULL DEFAULT 0 COMMENT '前缀诊断：0 未诊断，-1 无历史，-2 相同，-3 仅追加，-4 系统提示变化，-5 工具定义变化，正数为首条变化消息序号',
    MODIFY COLUMN cache_savings_micro BIGINT NULL COMMENT '估算缓存净节省（微美元），可为负，未估算时为空',
    MODIFY COLUMN cache_miss_cost_micro BIGINT NULL COMMENT '普通输入部分的估算采购成本（微美元），未估算时为空',
    ALGORITHM=INPLACE, LOCK=NONE;
