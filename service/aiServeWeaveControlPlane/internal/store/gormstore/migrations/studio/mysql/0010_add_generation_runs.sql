ALTER TABLE studio_flow_runs
 ADD COLUMN kind VARCHAR(16) NOT NULL DEFAULT '' COMMENT '生成运行的媒体种类：image 图像、video 视频；编排运行为空',
 ADD INDEX idx_studio_flow_runs_kind (tenant_id, user_id, kind, created_at);
