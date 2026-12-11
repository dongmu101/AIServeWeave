package gormstore

import "testing"

func TestRequestLogsNamespaceIsRegisteredForBothDialects(t *testing.T) {
	tests := []struct {
		name    string
		dialect string
	}{
		{name: "postgres includes request_logs", dialect: "postgres"},
		{name: "mysql includes request_logs", dialect: "mysql"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := migrationNamespaces(tt.dialect)
			found := false
			for _, g := range groups {
				if g == "request_logs" {
					found = true
				}
			}
			if !found {
				t.Fatalf("migrationNamespaces(%q) = %v, want it to include \"request_logs\"", tt.dialect, groups)
			}
		})
	}
}

func TestLoadRequestLogsMigrationsParsesEmbeddedSQL(t *testing.T) {
	for _, dialect := range []string{"postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			files, err := loadMigrations("request_logs", dialect)
			if err != nil {
				t.Fatalf("loadMigrations(request_logs, %s) error = %v, want nil", dialect, err)
			}
			// 0001 creates the table; 0002 adds the plain (created_at, id) index
			// that the operator cross-tenant search and the retention sweep
			// need, since neither filters by tenant_id; 0003 adds the failure
			// fields (model, error code, message and detail); 0004 converts the
			// table to daily partitions on created_at; 0005 widens tenant_id to
			// hold UUIDv7 ids; 0006 adds schema comments; 0007 adds request timings.
			//
			// 0001 建表；0002 补上一个纯 (created_at, id) 索引，供跨租户的
			// 运维检索与保留期清理使用——两者都不按 tenant_id 过滤；0003 增加
			// 失败字段（模型、错误码、错误信息与详情）；0004 把表转换为按 created_at
			// 按天分区；0005 加宽 tenant_id 以容纳 UUIDv7 id；0006 添加表和字段注释；0007 添加请求耗时。
			if len(files) != 7 {
				t.Fatalf("loadMigrations(request_logs, %s) returned %d files, want 7", dialect, len(files))
			}
		})
	}
}
