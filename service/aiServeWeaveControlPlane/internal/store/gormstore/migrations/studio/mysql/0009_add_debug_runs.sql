ALTER TABLE studio_flow_runs
 ADD COLUMN mode VARCHAR(16) NOT NULL DEFAULT 'full' COMMENT '运行模式：full 完整运行、node 单节点调试、from 从某节点运行',
 ADD COLUMN target_node VARCHAR(64) NOT NULL DEFAULT '' COMMENT '调试运行的目标节点标识，完整运行为空',
 ADD COLUMN draft_definition MEDIUMTEXT NOT NULL DEFAULT ('') COMMENT '单节点调试所用的未保存编排定义 JSON，未使用时为空';
ALTER TABLE studio_flow_run_steps
 ADD COLUMN outputs_truncated BOOLEAN NOT NULL DEFAULT FALSE COMMENT '输出在保存前是否被截断',
 ADD COLUMN source_run_id VARCHAR(40) NOT NULL DEFAULT '' COMMENT '未执行而沿用取值时，取值与文件最初所属的运行标识，否则为空',
 ADD COLUMN request_id VARCHAR(64) NOT NULL DEFAULT '' COMMENT '模型调用的请求号，没有对应请求时为空';
