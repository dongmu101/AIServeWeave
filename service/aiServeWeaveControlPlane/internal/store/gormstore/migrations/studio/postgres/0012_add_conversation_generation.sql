ALTER TABLE studio_conversations ADD COLUMN generation TEXT NOT NULL DEFAULT '';
COMMENT ON COLUMN studio_conversations.generation IS '对话的生成参数 JSON 对象（温度、最大输出长度），未设置时为空，表示用模型默认';
