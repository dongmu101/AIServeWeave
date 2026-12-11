ALTER TABLE request_logs
  ADD COLUMN queue_wait_ms BIGINT NULL,
  ADD COLUMN claude_cli_ms BIGINT NULL;
