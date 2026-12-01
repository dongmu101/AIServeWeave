ALTER TABLE studio_flow_runs ADD COLUMN kind VARCHAR(16) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_studio_flow_runs_kind ON studio_flow_runs (tenant_id, user_id, kind, created_at);
COMMENT ON COLUMN studio_flow_runs.kind IS '生成运行的媒体种类：image 图像、video 视频；编排运行为空';
