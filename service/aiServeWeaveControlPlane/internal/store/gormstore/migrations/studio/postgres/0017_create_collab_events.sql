CREATE TABLE IF NOT EXISTS collab_events (
 room_id VARCHAR(40) NOT NULL,
 seq BIGINT NOT NULL,
 kind VARCHAR(16) NOT NULL,
 sender VARCHAR(128) NOT NULL DEFAULT '',
 recipient VARCHAR(128) NOT NULL DEFAULT '',
 task_number BIGINT NOT NULL DEFAULT 0,
 detail VARCHAR(64) NOT NULL DEFAULT '',
 text TEXT NOT NULL,
 turn_id VARCHAR(40) NOT NULL DEFAULT '',
 file TEXT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY (room_id, seq)
);
COMMENT ON TABLE collab_events IS '协作房间的时间线，写入后不修改';
COMMENT ON COLUMN collab_events.room_id IS '所属协作房间标识';
COMMENT ON COLUMN collab_events.seq IS '事件编号，房间内从 1 递增';
COMMENT ON COLUMN collab_events.kind IS '事件类型：message、file、question、task、turn、rejected、room';
COMMENT ON COLUMN collab_events.sender IS '发出者的成员名，用户为 human，系统为空';
COMMENT ON COLUMN collab_events.recipient IS '接收者的成员名，发给所有人时为空';
COMMENT ON COLUMN collab_events.task_number IS '相关任务编号，没有时为 0';
COMMENT ON COLUMN collab_events.detail IS '同类事件中的具体类别';
COMMENT ON COLUMN collab_events.text IS '事件正文';
COMMENT ON COLUMN collab_events.turn_id IS '产生事件的回合标识';
COMMENT ON COLUMN collab_events.file IS '文件描述 JSON，仅 file 事件有值';
COMMENT ON COLUMN collab_events.created_at IS '发生时间';
