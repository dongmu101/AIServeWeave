CREATE INDEX IF NOT EXISTS idx_studio_flow_runs_created ON studio_flow_runs (created_at, id);
CREATE INDEX IF NOT EXISTS idx_studio_conversations_updated ON studio_conversations (updated_at, id);
