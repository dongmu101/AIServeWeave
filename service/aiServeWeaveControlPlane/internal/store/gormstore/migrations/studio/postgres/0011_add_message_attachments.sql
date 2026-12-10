ALTER TABLE studio_messages ADD COLUMN attachments TEXT NOT NULL DEFAULT '';
COMMENT ON COLUMN studio_messages.attachments IS '用户消息的附件 JSON 数组（标识、文件名、类型、大小、种类），没有附件时为空';
