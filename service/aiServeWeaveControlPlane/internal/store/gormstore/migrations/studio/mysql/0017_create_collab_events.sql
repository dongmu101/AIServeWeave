CREATE TABLE IF NOT EXISTS collab_events (
 room_id VARCHAR(40) NOT NULL COMMENT '所属协作房间标识',
 seq BIGINT NOT NULL COMMENT '事件编号，房间内从 1 递增',
 kind VARCHAR(16) NOT NULL COMMENT '事件类型：message、file、question、task、turn、rejected、room',
 sender VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '发出者的成员名，用户为 human，系统为空',
 recipient VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '接收者的成员名，发给所有人时为空',
 task_number BIGINT NOT NULL DEFAULT 0 COMMENT '相关任务编号，没有时为 0',
 detail VARCHAR(64) NOT NULL DEFAULT '' COMMENT '同类事件中的具体类别',
 text TEXT NOT NULL COMMENT '事件正文',
 turn_id VARCHAR(40) NOT NULL DEFAULT '' COMMENT '产生事件的回合标识',
 file TEXT NULL COMMENT '文件描述 JSON，仅 file 事件有值',
 created_at DATETIME(6) NOT NULL COMMENT '发生时间',
 PRIMARY KEY (room_id, seq)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='协作房间的时间线，写入后不修改';
