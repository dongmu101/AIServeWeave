package gormstore

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"

	"AIServeWeave/common/collab"
	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
)

// checkSchemaObjects validates the mapped columns and declared indexes without DDL.
// checkSchemaObjects 校验映射列与声明索引，不执行 DDL。
func checkSchemaObjects(db *gorm.DB, all bool) error {
	models := []any{&model.Tenant{}, &model.User{}, &model.PlatformOperator{}, &model.APIKey{}, &model.AuditLog{}, &revocationOutbox{}, &model.ModelAccess{}, &model.NodeAccess{}, &model.NodeBilling{}, &model.TenantNode{}, &model.AgentInstallCode{}, &model.NodeProvider{}, &model.NodeProviderVersion{}, &model.TenantStorage{}, &model.File{}, &model.ArkCredential{}, &model.EmailSettings{}}
	if all {
		models = append(models, &model.AccountSale{}, &accountSalesLock{}, &model.AccountPresale{}, &model.AlipayPurchase{}, &model.AlipayRedemption{})
		models = append(models, &model.CatalogModel{}, &model.CatalogPrice{}, &model.CatalogPending{}, &model.CatalogSyncState{}, &model.BillingSettings{})
		models = append(models, &model.RouteRevision{}, &model.RouteActive{}, &model.WorkflowTemplateRevision{}, &model.WorkflowTemplateActive{}, &model.APIDoc{})
		models = append(models, &ip.Project{}, &model.StudioConversation{}, &model.StudioMessage{}, &model.StudioFlow{}, &model.StudioFlowVersion{}, &model.StudioFlowRun{}, &model.StudioFlowRunStep{})
		models = append(models, &collab.Room{}, &collab.Member{}, &collab.Task{}, &collab.Event{}, &collab.Turn{})
		if db.Name() == "mysql" {
			models = append(models, &model.Job{}, &model.JobArtifact{})
		}
	}
	for _, value := range models {
		if err := checkModelSchema(db, value); err != nil {
			return err
		}
	}
	if err := checkPartitionLayouts(db, all); err != nil {
		return err
	}
	var row struct {
		Generation          sql.NullInt64
		DeliveredGeneration sql.NullInt64
	}
	if err := db.Table("key_revocation_outbox").Where("id = 1").Take(&row).Error; err != nil {
		return errors.New("revocation outbox singleton is missing or unreadable")
	}
	if !row.Generation.Valid || !row.DeliveredGeneration.Valid || row.Generation.Int64 < 0 || row.DeliveredGeneration.Int64 < 0 || row.DeliveredGeneration.Int64 > row.Generation.Int64 {
		return errors.New("revocation outbox generations are inconsistent")
	}
	return nil
}

func checkModelSchema(db *gorm.DB, value any) error {
	statement := &gorm.Statement{DB: db}
	if err := statement.Parse(value); err != nil {
		return err
	}
	table := statement.Schema.Table
	if db.Name() == "mysql" {
		var engine string
		if err := db.Raw("SELECT engine FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&engine).Error; err != nil || engine != "InnoDB" {
			return fmt.Errorf("schema table %s must use InnoDB", table)
		}
	}
	columns, err := db.Migrator().ColumnTypes(value)
	if err != nil {
		return fmt.Errorf("schema table %s is missing or unreadable", table)
	}
	byName := make(map[string]gorm.ColumnType, len(columns))
	primaryColumns := make(map[string]bool)
	for _, column := range columns {
		byName[column.Name()] = column
		if primary, known := column.PrimaryKey(); known && primary {
			primaryColumns[column.Name()] = true
		}
	}
	if len(primaryColumns) != len(statement.Schema.PrimaryFields) {
		return fmt.Errorf("schema primary key for %s is incompatible", table)
	}
	for _, field := range statement.Schema.Fields {
		if field.DBName == "" {
			continue
		}
		column, found := byName[field.DBName]
		compatible := found
		if found {
			kind := strings.ToLower(column.DatabaseTypeName())
			switch field.DataType {
			case schema.String:
				compatible = strings.Contains(kind, "char") || strings.Contains(kind, "text")
				size := field.Size
				if size == 0 {
					switch field.DBName {
					case "digest":
						size = 64
					case "actor_id":
						size = model.IDSize
					case "description":
						compatible = kind == "text" || kind == "mediumtext" || kind == "longtext"
					default:
						if strings.HasSuffix(field.DBName, "_json") {
							compatible = kind == "text"
							if db.Name() == "mysql" {
								compatible = kind == "mediumtext" || kind == "longtext"
							}
						}
					}
				}
				if length, ok := column.Length(); ok && size > 0 && length < int64(size) {
					compatible = false
				}
			case schema.Int, schema.Uint:
				compatible = compatibleIntegerColumn(table, field.DBName, kind)
			case schema.Time:
				compatible = strings.Contains(kind, "timestamp") || kind == "timestamptz" || kind == "datetime"
			}
			// These SQL-owned models intentionally omit most GORM DDL tags.
			// 这些由固定 SQL 管理的模型刻意省略了大部分 GORM DDL 标签。
			required := field.NotNull || field.PrimaryKey || table == "key_revocation_outbox" ||
				strings.HasPrefix(table, "route_") || strings.HasPrefix(table, "workflow_template_") ||
				(table == "jobs" && field.DBName != "terminal_at") || table == "job_artifacts" || table == "api_docs"
			if nullable, ok := column.Nullable(); ok && nullable && required {
				compatible = false
			}
			if field.PrimaryKey {
				if !primaryColumns[field.DBName] {
					compatible = false
				}
			}
		}
		if !compatible {
			return fmt.Errorf("schema column %s.%s is missing or incompatible; inspect before migration or restore", table, field.DBName)
		}
	}
	indexes, err := readIndexes(db, value, table)
	if err != nil {
		return fmt.Errorf("reading indexes for %s failed", table)
	}
	for _, want := range statement.Schema.ParseIndexes() {
		found := false
		for _, index := range indexes {
			if index.Name() != want.Name || len(index.Columns()) < len(want.Fields) || (want.Class == "UNIQUE" && len(index.Columns()) != len(want.Fields)) {
				continue
			}
			found = true
			for i, field := range want.Fields {
				found = found && index.Columns()[i] == field.DBName
			}
			unique, known := index.Unique()
			if want.Class == "UNIQUE" && (!known || !unique) {
				found = false
			}
			break
		}
		if !found {
			return fmt.Errorf("schema index %s.%s is missing or incompatible", table, want.Name)
		}
	}
	if table == "jobs" {
		for _, want := range []struct {
			name    string
			columns []string
		}{
			{"idx_jobs_tenant_created", []string{"tenant_id", "created_at", "id"}},
			{"idx_jobs_node_runtime", []string{"node_id", "runtime_id", "state"}},
		} {
			found := false
			for _, index := range indexes {
				if index.Name() == want.name && strings.Join(index.Columns(), ",") == strings.Join(want.columns, ",") {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("schema index jobs.%s is missing or incompatible", want.name)
			}
		}
	}
	return nil
}

func compatibleIntegerColumn(table, column, kind string) bool {
	if kind == "bigint" || kind == "int8" {
		return true
	}
	if column != "id" {
		return false
	}
	switch table {
	case "route_actives":
		return strings.Contains(kind, "int")
	case "billing_settings":
		// Billing migration 0016 uses a 32-bit key for the singleton row.
		// 计费迁移 0016 用 32 位整数作为单行设置的主键。
		return kind == "int" || kind == "integer" || kind == "int4"
	default:
		return false
	}
}

// checkPartitionLayouts verifies each time-partitioned table is RANGE
// partitioned on its column and still has its catch-all partition. A base-only
// check covers the partitioned tables of that namespace (audit_logs, files).
//
// checkPartitionLayouts 校验每张按时间分区的表都以规定的列做 RANGE 分区，且兜底分区
// 仍在。只检查 base 时只覆盖该分组中的分区表（audit_logs、files）。
func checkPartitionLayouts(db *gorm.DB, all bool) error {
	for _, table := range partitionedTables {
		if !all && !table.base {
			continue
		}
		layout, err := readPartitionLayout(db, table.name)
		if err != nil {
			return err
		}
		if !layout.partitioned {
			return fmt.Errorf("schema table %s is not partitioned; run the database migration", table.name)
		}
		if layout.column != table.column {
			return fmt.Errorf("schema table %s must be RANGE partitioned on %s", table.name, table.column)
		}
		if _, ok := catchAllPartition(layout.parts); !ok {
			return fmt.Errorf("schema table %s has no catch-all partition; inspect before migration or restore", table.name)
		}
	}
	return nil
}

// readIndexes lists a table's indexes. On PostgreSQL every table is read with
// the query here rather than the driver's: the driver only looks at ordinary
// tables (relkind 'r'), missing a partitioned parent (relkind 'p') whose
// indexes are partitioned indexes, and it does not order a composite index's
// columns, so they come back in whatever order the catalog join yields and a
// correct index can look like it has the wrong column order.
//
// readIndexes 列出一张表的索引。PostgreSQL 上每张表都用这里的查询读取而非驱动的：驱动
// 只查看普通表（relkind 'r'），漏掉索引为分区索引的分区父表（relkind 'p'）；它也不给
// 复合索引的列排序，列按目录连接产出的任意顺序返回，正确的索引也可能看似列顺序不对。
func readIndexes(db *gorm.DB, value any, table string) ([]gorm.Index, error) {
	if db.Name() != "postgres" {
		return db.Migrator().GetIndexes(value)
	}
	var rows []struct {
		IndexName  string
		ColumnName string
		IsUnique   bool
		IsPrimary  bool
	}
	err := db.Raw(`SELECT ci.relname AS index_name, a.attname AS column_name, i.indisunique AS is_unique, i.indisprimary AS is_primary
FROM pg_index i
JOIN pg_class ct ON ct.oid = i.indrelid
JOIN pg_class ci ON ci.oid = i.indexrelid
JOIN pg_attribute a ON a.attrelid = ct.oid AND a.attnum = ANY(i.indkey)
LEFT JOIN pg_constraint con ON con.conindid = i.indexrelid
WHERE con.oid IS NULL AND ct.relkind IN ('r', 'p') AND ct.oid = to_regclass(?)
ORDER BY ci.relname, array_position(i.indkey::int2[], a.attnum)`, table).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	byName := map[string]*migrator.Index{}
	var out []gorm.Index
	for _, row := range rows {
		index, ok := byName[row.IndexName]
		if !ok {
			index = &migrator.Index{
				TableName:       table,
				NameValue:       row.IndexName,
				PrimaryKeyValue: sql.NullBool{Bool: row.IsPrimary, Valid: true},
				UniqueValue:     sql.NullBool{Bool: row.IsUnique, Valid: true},
			}
			byName[row.IndexName] = index
			out = append(out, index)
		}
		index.ColumnList = append(index.ColumnList, row.ColumnName)
	}
	return out, nil
}
