CREATE TABLE IF NOT EXISTS collab_rooms (
 id VARCHAR(40) NOT NULL,
 tenant_id VARCHAR(40) NOT NULL,
 user_id VARCHAR(40) NOT NULL,
 name VARCHAR(200) NOT NULL,
 goal TEXT NOT NULL,
 status VARCHAR(16) NOT NULL,
 reason VARCHAR(32) NOT NULL DEFAULT '',
 token_limit BIGINT NOT NULL,
 tokens_used BIGINT NOT NULL DEFAULT 0,
 silent_turns BIGINT NOT NULL DEFAULT 0,
 reviewer VARCHAR(128) NOT NULL DEFAULT '',
 reviewed BOOLEAN NOT NULL DEFAULT FALSE,
 last_done_by VARCHAR(128) NOT NULL DEFAULT '',
 placements TEXT NULL,
 seq BIGINT NOT NULL,
 version BIGINT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_collab_rooms_owner ON collab_rooms (tenant_id, user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_collab_rooms_status ON collab_rooms (status, updated_at);
COMMENT ON TABLE collab_rooms IS '协作房间';
COMMENT ON COLUMN collab_rooms.id IS '协作房间标识';
COMMENT ON COLUMN collab_rooms.tenant_id IS '所属租户标识';
COMMENT ON COLUMN collab_rooms.user_id IS '创建房间的用户标识';
COMMENT ON COLUMN collab_rooms.name IS '房间名称';
COMMENT ON COLUMN collab_rooms.goal IS '用户给出的目标';
COMMENT ON COLUMN collab_rooms.status IS '房间状态：active、waiting、paused、done、deleted';
COMMENT ON COLUMN collab_rooms.reason IS '等待或暂停的原因代码';
COMMENT ON COLUMN collab_rooms.token_limit IS '房间的 Token 用量上限';
COMMENT ON COLUMN collab_rooms.tokens_used IS '房间已用的 Token 数';
COMMENT ON COLUMN collab_rooms.silent_turns IS '用户上次发言以来结束的回合数';
COMMENT ON COLUMN collab_rooms.reviewer IS '负责复核的成员名，未指定时为空';
COMMENT ON COLUMN collab_rooms.reviewed IS '全部任务是否已经复核';
COMMENT ON COLUMN collab_rooms.last_done_by IS '最后完成任务的成员名';
COMMENT ON COLUMN collab_rooms.placements IS '曾创建过工作区的节点与运行时 JSON，删除房间后据此清理';
COMMENT ON COLUMN collab_rooms.seq IS '最后一个事件的编号';
COMMENT ON COLUMN collab_rooms.version IS '房间版本号，内容变化时递增';
COMMENT ON COLUMN collab_rooms.created_at IS '创建时间';
COMMENT ON COLUMN collab_rooms.updated_at IS '最后更新时间';
