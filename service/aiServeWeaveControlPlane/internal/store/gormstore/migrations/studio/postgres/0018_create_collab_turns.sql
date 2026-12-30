CREATE TABLE IF NOT EXISTS collab_turns (
 id VARCHAR(40) NOT NULL,
 room_id VARCHAR(40) NOT NULL,
 tenant_id VARCHAR(40) NOT NULL,
 user_id VARCHAR(40) NOT NULL,
 member VARCHAR(128) NOT NULL,
 wake VARCHAR(16) NOT NULL,
 status VARCHAR(16) NOT NULL,
 due_at TIMESTAMPTZ NOT NULL,
 attempts BIGINT NOT NULL DEFAULT 0,
 replica_id VARCHAR(128) NOT NULL DEFAULT '',
 started BOOLEAN NOT NULL DEFAULT FALSE,
 placed BOOLEAN NOT NULL DEFAULT FALSE,
 cancel BOOLEAN NOT NULL DEFAULT FALSE,
 from_seq BIGINT NOT NULL DEFAULT 0,
 error_code VARCHAR(64) NOT NULL DEFAULT '',
 request_id VARCHAR(64) NOT NULL DEFAULT '',
 prompt_tokens BIGINT NOT NULL DEFAULT 0,
 completion_tokens BIGINT NOT NULL DEFAULT 0,
 created_at TIMESTAMPTZ NOT NULL,
 started_at TIMESTAMPTZ NULL,
 finished_at TIMESTAMPTZ NULL,
 PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_collab_turns_room ON collab_turns (room_id, created_at);
CREATE INDEX IF NOT EXISTS idx_collab_turns_due ON collab_turns (status, due_at);
CREATE INDEX IF NOT EXISTS idx_collab_turns_tenant ON collab_turns (tenant_id, status);
COMMENT ON TABLE collab_turns IS '协作成员的回合';
COMMENT ON COLUMN collab_turns.id IS '协作回合标识';
COMMENT ON COLUMN collab_turns.room_id IS '所属协作房间标识';
COMMENT ON COLUMN collab_turns.tenant_id IS '所属租户标识';
COMMENT ON COLUMN collab_turns.user_id IS '房间所有者的用户标识';
COMMENT ON COLUMN collab_turns.member IS '运行回合的成员名';
COMMENT ON COLUMN collab_turns.wake IS '得到回合的原因';
COMMENT ON COLUMN collab_turns.status IS '回合状态：queued、running、succeeded、failed、canceled、interrupted';
COMMENT ON COLUMN collab_turns.due_at IS '排队回合可认领的时间，或运行回合租约的到期时间';
COMMENT ON COLUMN collab_turns.attempts IS '未能开始的次数';
COMMENT ON COLUMN collab_turns.replica_id IS '执行回合的 Gateway 副本标识';
COMMENT ON COLUMN collab_turns.started IS '是否已通知节点运行';
COMMENT ON COLUMN collab_turns.placed IS '是否由本回合为成员选定节点';
COMMENT ON COLUMN collab_turns.cancel IS '用户是否已要求停止';
COMMENT ON COLUMN collab_turns.from_seq IS '回合之前成员已看过的最后一个事件编号';
COMMENT ON COLUMN collab_turns.error_code IS '失败时的错误代码';
COMMENT ON COLUMN collab_turns.request_id IS '用量账目中的请求标识';
COMMENT ON COLUMN collab_turns.prompt_tokens IS '输入 Token 数';
COMMENT ON COLUMN collab_turns.completion_tokens IS '输出 Token 数';
COMMENT ON COLUMN collab_turns.created_at IS '排队时间';
COMMENT ON COLUMN collab_turns.started_at IS '认领时间，尚未认领时为空';
COMMENT ON COLUMN collab_turns.finished_at IS '结束时间，未结束时为空';
