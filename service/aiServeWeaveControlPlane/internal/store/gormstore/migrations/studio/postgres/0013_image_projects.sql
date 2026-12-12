CREATE TABLE IF NOT EXISTS studio_image_projects (
 id VARCHAR(40) NOT NULL,
 tenant_id VARCHAR(40) NOT NULL,
 user_id VARCHAR(40) NOT NULL,
 name VARCHAR(200) NOT NULL,
 cover VARCHAR(40) NOT NULL,
 version BIGINT NOT NULL,
 document TEXT NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY (id, version)
);
CREATE INDEX IF NOT EXISTS idx_image_projects_owner ON studio_image_projects (tenant_id, user_id, updated_at);
COMMENT ON TABLE studio_image_projects IS '图片工程版本';
COMMENT ON COLUMN studio_image_projects.id IS '工程标识';
COMMENT ON COLUMN studio_image_projects.tenant_id IS '所属租户';
COMMENT ON COLUMN studio_image_projects.user_id IS '所属成员';
COMMENT ON COLUMN studio_image_projects.name IS '工程名';
COMMENT ON COLUMN studio_image_projects.version IS '工程版本';
COMMENT ON COLUMN studio_image_projects.document IS '图层与素材引用 JSON';
COMMENT ON COLUMN studio_image_projects.updated_at IS '保存时间';
COMMENT ON COLUMN studio_image_projects.cover IS '封面素材';
