ALTER TABLE studio_flow_runs ADD INDEX idx_studio_flow_runs_created (created_at, id), ALGORITHM=INPLACE, LOCK=NONE;
ALTER TABLE studio_conversations ADD INDEX idx_studio_conversations_updated (updated_at, id), ALGORITHM=INPLACE, LOCK=NONE;
