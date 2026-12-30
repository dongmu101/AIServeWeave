CREATE TABLE IF NOT EXISTS collab_tasks (
 room_id VARCHAR(40) NOT NULL,
 number BIGINT NOT NULL,
 title VARCHAR(200) NOT NULL,
 body TEXT NOT NULL,
 status VARCHAR(16) NOT NULL,
 block VARCHAR(64) NOT NULL DEFAULT '',
 assignee VARCHAR(128) NOT NULL DEFAULT '',
 asked VARCHAR(128) NOT NULL DEFAULT '',
 declined TEXT NULL,
 depends_on TEXT NULL,
 created_by VARCHAR(128) NOT NULL,
 result TEXT NOT NULL,
 version BIGINT NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY (room_id, number)
);
COMMENT ON TABLE collab_tasks IS '协作房间任务板上的任务';
COMMENT ON COLUMN collab_tasks.room_id IS '所属协作房间标识';
COMMENT ON COLUMN collab_tasks.number IS '任务编号，房间内从 1 递增';
COMMENT ON COLUMN collab_tasks.title IS '任务标题';
COMMENT ON COLUMN collab_tasks.body IS '任务说明';
COMMENT ON COLUMN collab_tasks.status IS '任务状态：open、doing、blocked、done';
COMMENT ON COLUMN collab_tasks.block IS '阻塞的原因代码';
COMMENT ON COLUMN collab_tasks.assignee IS '负责的成员名，未指定时为空';
COMMENT ON COLUMN collab_tasks.asked IS '正为之保留任务的成员名';
COMMENT ON COLUMN collab_tasks.declined IS '未认领该任务的成员名 JSON';
COMMENT ON COLUMN collab_tasks.depends_on IS '所依赖的任务编号 JSON';
COMMENT ON COLUMN collab_tasks.created_by IS '创建者的成员名，用户创建时为 human';
COMMENT ON COLUMN collab_tasks.result IS '完成结果';
COMMENT ON COLUMN collab_tasks.version IS '任务版本号，防止覆盖他人的修改';
COMMENT ON COLUMN collab_tasks.updated_at IS '最后更新时间';
