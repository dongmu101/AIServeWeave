ALTER TABLE usage_records
    MODIFY COLUMN cost_micro BIGINT NOT NULL DEFAULT 0 COMMENT '本次请求的计费金额，单位为微美元',
    MODIFY COLUMN base_cost_micro BIGINT NOT NULL DEFAULT 0 COMMENT '应用价格倍率前的基础费用，单位为微美元',
    MODIFY COLUMN charged BOOLEAN NULL COMMENT '是否实际扣费，未记录扣费结果时为 NULL',
    ALGORITHM=INPLACE, LOCK=NONE;
