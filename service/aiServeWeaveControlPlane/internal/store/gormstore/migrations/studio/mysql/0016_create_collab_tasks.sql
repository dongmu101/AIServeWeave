CREATE TABLE IF NOT EXISTS collab_tasks (
 room_id VARCHAR(40) NOT NULL COMMENT '所属协作房间标识',
 number BIGINT NOT NULL COMMENT '任务编号，房间内从 1 递增',
 title VARCHAR(200) NOT NULL COMMENT '任务标题',
 body TEXT NOT NULL COMMENT '任务说明',
 status VARCHAR(16) NOT NULL COMMENT '任务状态：open、doing、blocked、done',
 block VARCHAR(64) NOT NULL DEFAULT '' COMMENT '阻塞的原因代码',
 assignee VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '负责的成员名，未指定时为空',
 asked VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '' COMMENT '正为之保留任务的成员名',
 declined TEXT NULL COMMENT '未认领该任务的成员名 JSON',
 depends_on TEXT NULL COMMENT '所依赖的任务编号 JSON',
 created_by VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '创建者的成员名，用户创建时为 human',
 result TEXT NOT NULL COMMENT '完成结果',
 version BIGINT NOT NULL COMMENT '任务版本号，防止覆盖他人的修改',
 updated_at DATETIME(6) NOT NULL COMMENT '最后更新时间',
 PRIMARY KEY (room_id, number)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='协作房间任务板上的任务';
