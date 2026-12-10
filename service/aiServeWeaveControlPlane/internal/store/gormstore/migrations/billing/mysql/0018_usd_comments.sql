ALTER TABLE tenant_billing
    MODIFY COLUMN balance_micro BIGINT NOT NULL COMMENT '当前余额，单位为微美元',
    MODIFY COLUMN usage_acc_micro BIGINT NOT NULL DEFAULT 0 COMMENT '待封账的用量扣费合计，单位为微美元',
    MODIFY COLUMN last_ledger_at DATETIME(6) NULL COMMENT '最近一笔已落账的美元流水时间',
    MODIFY COLUMN gift_balance_micro BIGINT NOT NULL DEFAULT 0 COMMENT '当前余额中赠送美元的部分，单位为微美元',
    MODIFY COLUMN usage_acc_gift_micro BIGINT NOT NULL DEFAULT 0 COMMENT '待封账用量中从赠送美元扣除的部分，单位为微美元',
    COMMENT = '租户计费模式、美元余额与待封账用量', ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE credit_packages
    MODIFY COLUMN credits_micro BIGINT NOT NULL COMMENT '固定充值包发放的美元，单位为微美元',
    MODIFY COLUMN credits_per_minor_unit_micro BIGINT NOT NULL COMMENT '每个货币最小单位兑换的微美元',
    COMMENT = '可购买的固定美元包与自定义充值规则', ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE model_prices
    MODIFY COLUMN input_micro_per_m_tok BIGINT NOT NULL COMMENT '每百万输入 Token 的价格，单位为微美元',
    MODIFY COLUMN output_micro_per_m_tok BIGINT NOT NULL COMMENT '每百万输出 Token 的价格，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE checkout_orders
    MODIFY COLUMN credits_micro BIGINT NOT NULL COMMENT '订单对应的美元，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE credit_ledger
    MODIFY COLUMN id VARCHAR(40) NOT NULL COMMENT '美元流水标识',
    MODIFY COLUMN amount_micro BIGINT NOT NULL COMMENT '本次余额变动额，单位为微美元',
    MODIFY COLUMN balance_after_micro BIGINT NOT NULL COMMENT '变动后余额，单位为微美元',
    MODIFY COLUMN gift_amount_micro BIGINT NOT NULL DEFAULT 0 COMMENT '本次变动中赠送美元的部分，单位为微美元',
    MODIFY COLUMN gift_balance_after_micro BIGINT NOT NULL DEFAULT 0 COMMENT '变动后余额中赠送美元的部分，单位为微美元',
    COMMENT = '租户美元余额的资金流水', ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE usage_charges
    MODIFY COLUMN cost_micro BIGINT NOT NULL COMMENT '该请求的费用，单位为微美元',
    MODIFY COLUMN charged BOOLEAN NOT NULL COMMENT '是否实际扣费',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE refund_requests
    MODIFY COLUMN credits_micro BIGINT NOT NULL COMMENT '退款对应的美元，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE account_purchases
    MODIFY COLUMN price_micro BIGINT NOT NULL COMMENT '早期美元购买价格，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE alipay_purchases
    MODIFY COLUMN purpose VARCHAR(16) NOT NULL DEFAULT '' COMMENT '购买用途：credits 到账后自动兑换为美元，presale 用于预售，空表示旧版 Console 创建',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE alipay_redemptions
    MODIFY COLUMN credits_micro BIGINT NOT NULL COMMENT '本次兑换对应的美元，单位为微美元',
    COMMENT = '支付宝额度兑换美元或账号预售商品的处理记录', ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE catalog_prices
    MODIFY COLUMN price_micro_per_m BIGINT NOT NULL COMMENT '每百万计量单位的价格，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;

ALTER TABLE billing_settings
    MODIFY COLUMN signup_grant_micro BIGINT NOT NULL COMMENT '自助注册租户获赠的美元，单位为微美元',
    ALGORITHM=INPLACE, LOCK=NONE;
