ALTER TABLE alipay_purchases ADD COLUMN purpose VARCHAR(16) NOT NULL DEFAULT '';
CREATE INDEX idx_alipay_purchases_purpose_created ON alipay_purchases (purpose, created_at);
COMMENT ON COLUMN alipay_purchases.purpose IS '购买用途：credits 到账后自动兑换为点数，presale 用于预售，空表示旧版 Console 创建';
