CREATE TABLE IF NOT EXISTS studio_image_projects (
 id VARCHAR(40) NOT NULL COMMENT '工程标识',
 tenant_id VARCHAR(40) NOT NULL COMMENT '所属租户',
 user_id VARCHAR(40) NOT NULL COMMENT '所属成员',
 name VARCHAR(200) NOT NULL COMMENT '工程名',
 cover VARCHAR(40) NOT NULL COMMENT '封面素材',
 version BIGINT NOT NULL COMMENT '工程版本',
 document MEDIUMTEXT NOT NULL COMMENT '图层与素材引用 JSON',
 updated_at DATETIME(6) NOT NULL COMMENT '保存时间',
 PRIMARY KEY (id, version),
 INDEX idx_image_projects_owner (tenant_id, user_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='图片工程版本';
