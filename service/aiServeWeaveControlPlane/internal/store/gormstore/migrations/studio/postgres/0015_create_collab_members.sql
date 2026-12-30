CREATE TABLE IF NOT EXISTS collab_members (
 room_id VARCHAR(40) NOT NULL,
 name VARCHAR(128) NOT NULL,
 ordinal BIGINT NOT NULL,
 role TEXT NOT NULL,
 model VARCHAR(256) NOT NULL,
 node_id VARCHAR(128) NOT NULL DEFAULT '',
 runtime_id VARCHAR(128) NOT NULL DEFAULT '',
 wake VARCHAR(16) NOT NULL DEFAULT '',
 read_seq BIGINT NOT NULL DEFAULT 0,
 asking BOOLEAN NOT NULL DEFAULT FALSE,
 nudged BOOLEAN NOT NULL DEFAULT FALSE,
 restore BOOLEAN NOT NULL DEFAULT FALSE,
 stall VARCHAR(64) NOT NULL DEFAULT '',
 code VARCHAR(64) NOT NULL DEFAULT '',
 code_file VARCHAR(64) NOT NULL DEFAULT '',
 PRIMARY KEY (room_id, name)
);
COMMENT ON TABLE collab_members IS '协作房间的成员';
COMMENT ON COLUMN collab_members.room_id IS '所属协作房间标识';
COMMENT ON COLUMN collab_members.name IS '成员名，房间内唯一';
COMMENT ON COLUMN collab_members.ordinal IS '成员顺序，从 0 开始';
COMMENT ON COLUMN collab_members.role IS '用户给出的角色说明';
COMMENT ON COLUMN collab_members.model IS '成员使用的模型对外名';
COMMENT ON COLUMN collab_members.node_id IS '工作区所在节点标识，尚未放置时为空';
COMMENT ON COLUMN collab_members.runtime_id IS '工作区所在运行时标识，尚未放置时为空';
COMMENT ON COLUMN collab_members.wake IS '欠成员的回合的原因，没有时为空';
COMMENT ON COLUMN collab_members.read_seq IS '成员已看过的最后一个事件编号';
COMMENT ON COLUMN collab_members.asking IS '是否在等用户答复';
COMMENT ON COLUMN collab_members.nudged IS '是否已因房间停滞而多得一个回合';
COMMENT ON COLUMN collab_members.restore IS '是否需要把最后的代码放回新工作区';
COMMENT ON COLUMN collab_members.stall IS '停下的原因代码，正常时为空';
COMMENT ON COLUMN collab_members.code IS '最后一份代码快照的摘要';
COMMENT ON COLUMN collab_members.code_file IS '最后一份代码快照的文件标识';
