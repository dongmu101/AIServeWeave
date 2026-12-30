CREATE TABLE IF NOT EXISTS collab_members (
 room_id VARCHAR(40) NOT NULL COMMENT '所属协作房间标识',
 name VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '成员名，房间内唯一',
 ordinal BIGINT NOT NULL COMMENT '成员顺序，从 0 开始',
 role TEXT NOT NULL COMMENT '用户给出的角色说明',
 model VARCHAR(256) NOT NULL COMMENT '成员使用的模型对外名',
 node_id VARCHAR(128) NOT NULL DEFAULT '' COMMENT '工作区所在节点标识，尚未放置时为空',
 runtime_id VARCHAR(128) NOT NULL DEFAULT '' COMMENT '工作区所在运行时标识，尚未放置时为空',
 wake VARCHAR(16) NOT NULL DEFAULT '' COMMENT '欠成员的回合的原因，没有时为空',
 read_seq BIGINT NOT NULL DEFAULT 0 COMMENT '成员已看过的最后一个事件编号',
 asking BOOLEAN NOT NULL DEFAULT FALSE COMMENT '是否在等用户答复',
 nudged BOOLEAN NOT NULL DEFAULT FALSE COMMENT '是否已因房间停滞而多得一个回合',
 restore BOOLEAN NOT NULL DEFAULT FALSE COMMENT '是否需要把最后的代码放回新工作区',
 stall VARCHAR(64) NOT NULL DEFAULT '' COMMENT '停下的原因代码，正常时为空',
 code VARCHAR(64) NOT NULL DEFAULT '' COMMENT '最后一份代码快照的摘要',
 code_file VARCHAR(64) NOT NULL DEFAULT '' COMMENT '最后一份代码快照的文件标识',
 PRIMARY KEY (room_id, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='协作房间的成员';
