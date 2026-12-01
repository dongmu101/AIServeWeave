package gormstore

import (
	"context"
	"time"

	"gorm.io/gorm"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

var (
	// studioRunBatch bounds the runs one retention transaction deletes. A
	// run has up to 50 steps of up to 512 KiB each, so the batch is far
	// smaller than deleteBatchSize. A variable so tests can shrink it.
	// studioRunBatch 限制一个保留期事务删除的运行数。一次运行最多 50 个步骤、每个最多
	// 512 KiB，因此批量远小于 deleteBatchSize。定义为变量以便测试调小。
	studioRunBatch = 200
	// studioConversationBatch bounds the conversations one transaction
	// deletes, each with up to MaxStudioMessagesPerConversation messages.
	// studioConversationBatch 限制一个事务删除的对话数，每个对话最多有
	// MaxStudioMessagesPerConversation 条消息。
	studioConversationBatch = 100
	// studioFlowBatch bounds the orphaned flows one pass of the loop picks.
	// Their runs are deleted in studioRunBatch batches first.
	// studioFlowBatch 限制循环每次选取的孤儿编排数。它们的运行先按 studioRunBatch 分批删除。
	studioFlowBatch = 50
)

// studioOwnerChunk bounds the user ids one existence lookup names.
// studioOwnerChunk 限制一次存在性查询所列的用户 id 数。
const studioOwnerChunk = 500

// orphanStudioOwners returns the distinct owners of table's rows (narrowed by
// the where conditions, if any) that are no longer a user of their tenant. Users are deleted outright, so a missing
// row is the signal. The owners are read first and looked up by value rather
// than joined: on MySQL the users table may carry the server's default
// collation while the Studio tables carry utf8mb4_unicode_ci, and comparing
// the two columns directly is an error.
//
// orphanStudioOwners 返回 table 中（按 where 条件筛选后）已不是其租户用户的行的所有者（去重）。用户是直接删除的，
// 因此行不存在就是信号。先读出所有者再按值查找，而不是做联表：在 MySQL 上 users 表可能是
// 服务器默认的排序规则，而 Studio 表是 utf8mb4_unicode_ci，直接比较这两列会报错。
func orphanStudioOwners(db *gorm.DB, table string, where ...string) ([]store.StudioOwner, error) {
	var owners []store.StudioOwner
	q := db.Table(table)
	for _, w := range where {
		q = q.Where(w)
	}
	if err := q.Distinct("tenant_id", "user_id").Scan(&owners).Error; err != nil {
		return nil, err
	}
	var orphans []store.StudioOwner
	for from := 0; from < len(owners); from += studioOwnerChunk {
		chunk := owners[from:min(from+studioOwnerChunk, len(owners))]
		ids := make([]string, len(chunk))
		for i, o := range chunk {
			ids[i] = o.UserID
		}
		var users []model.User
		if err := db.Select("id", "tenant_id").Where("id IN ?", ids).Find(&users).Error; err != nil {
			return nil, err
		}
		tenantOf := make(map[string]string, len(users))
		for _, u := range users {
			tenantOf[u.ID] = u.TenantID
		}
		for _, o := range chunk {
			if tenant, ok := tenantOf[o.UserID]; !ok || tenant != o.TenantID {
				orphans = append(orphans, o)
			}
		}
	}
	return orphans, nil
}

// deleteInIDBatches picks up to batch ids with pick and hands them to drop,
// until pick returns fewer than batch. It returns the total drop reported.
//
// deleteInIDBatches 用 pick 选出最多 batch 个 id 交给 drop，直到 pick 返回的数量少于
// batch。返回 drop 报告的总数。
func deleteInIDBatches(ctx context.Context, batch int, pick func(limit int) ([]string, error), drop func([]string) (int64, error)) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		ids, err := pick(batch)
		if err != nil {
			return total, translate(err)
		}
		if len(ids) == 0 {
			return total, nil
		}
		n, err := drop(ids)
		total += n
		if err != nil {
			return total, translate(err)
		}
		if len(ids) < batch {
			return total, nil
		}
	}
}

// dropStudioRuns deletes the runs ids and their steps in one transaction.
//
// dropStudioRuns 在一个事务中删除运行 ids 及其步骤。
func dropStudioRuns(db *gorm.DB, ids []string) (int64, error) {
	var n int64
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("run_id IN ?", ids).Delete(&model.StudioFlowRunStep{}).Error; err != nil {
			return err
		}
		res := tx.Where("id IN ?", ids).Delete(&model.StudioFlowRun{})
		n = res.RowsAffected
		return res.Error
	})
	return n, err
}

// dropStudioConversations deletes the conversations ids and their messages in
// one transaction.
//
// dropStudioConversations 在一个事务中删除对话 ids 及其消息。
func dropStudioConversations(db *gorm.DB, ids []string) (int64, error) {
	var n int64
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("conversation_id IN ?", ids).Delete(&model.StudioMessage{}).Error; err != nil {
			return err
		}
		res := tx.Where("id IN ?", ids).Delete(&model.StudioConversation{})
		n = res.RowsAffected
		return res.Error
	})
	return n, err
}

// DeleteStudioRunsBefore implements store.StudioRetention.
//
// DeleteStudioRunsBefore 实现 store.StudioRetention。
func (s *Store) DeleteStudioRunsBefore(ctx context.Context, before time.Time) (int64, error) {
	db := s.db.WithContext(ctx)
	return deleteInIDBatches(ctx, studioRunBatch, func(limit int) ([]string, error) {
		var ids []string
		err := db.Model(&model.StudioFlowRun{}).
			Where("created_at < ? AND (status <> ? OR lease_until < ?)", before, model.StudioRunRunning, before).
			Order("created_at, id").Limit(limit).Pluck("id", &ids).Error
		return ids, err
	}, func(ids []string) (int64, error) { return dropStudioRuns(db, ids) })
}

// DeleteStudioConversationsBefore implements store.StudioRetention.
//
// DeleteStudioConversationsBefore 实现 store.StudioRetention。
func (s *Store) DeleteStudioConversationsBefore(ctx context.Context, before time.Time) (int64, error) {
	db := s.db.WithContext(ctx)
	return deleteInIDBatches(ctx, studioConversationBatch, func(limit int) ([]string, error) {
		var ids []string
		err := db.Model(&model.StudioConversation{}).Where("updated_at < ?", before).
			Order("updated_at, id").Limit(limit).Pluck("id", &ids).Error
		return ids, err
	}, func(ids []string) (int64, error) { return dropStudioConversations(db, ids) })
}

// DeleteOrphanStudioData implements store.StudioRetention. An orphaned
// flow's runs go first, in their own batches, and the flow with its versions
// last, so a flow is never left without the versions its remaining runs name.
//
// DeleteOrphanStudioData 实现 store.StudioRetention。孤儿编排的运行先按各自的批次删除，
// 编排及其版本最后删除，因此编排不会在仍有运行时失去这些运行所指向的版本。
func (s *Store) DeleteOrphanStudioData(ctx context.Context) (store.StudioOrphanResult, error) {
	db := s.db.WithContext(ctx)
	var result store.StudioOrphanResult
	owners, err := orphanStudioOwners(db, model.StudioConversation{}.TableName())
	if err != nil {
		return result, translate(err)
	}
	for _, owner := range owners {
		n, err := deleteInIDBatches(ctx, studioConversationBatch, func(limit int) ([]string, error) {
			var ids []string
			err := db.Model(&model.StudioConversation{}).Where("tenant_id = ? AND user_id = ?", owner.TenantID, owner.UserID).
				Order("id").Limit(limit).Pluck("id", &ids).Error
			return ids, err
		}, func(ids []string) (int64, error) { return dropStudioConversations(db, ids) })
		result.Conversations += n
		if err != nil {
			return result, err
		}
	}
	owners, err = orphanStudioOwners(db, model.StudioFlow{}.TableName())
	if err != nil {
		return result, translate(err)
	}
	for _, owner := range owners {
		n, err := deleteInIDBatches(ctx, studioFlowBatch, func(limit int) ([]string, error) {
			var ids []string
			err := db.Model(&model.StudioFlow{}).Where("tenant_id = ? AND user_id = ?", owner.TenantID, owner.UserID).
				Order("id").Limit(limit).Pluck("id", &ids).Error
			return ids, err
		}, func(flows []string) (int64, error) { return dropStudioFlows(ctx, db, flows) })
		result.Flows += n
		if err != nil {
			return result, err
		}
	}
	// Generation runs belong to no flow, so the flows above do not reach them.
	// 生成运行不属于任何编排，上面按编排的清理碰不到它们。
	owners, err = orphanStudioOwners(db, model.StudioFlowRun{}.TableName(), "kind <> ''")
	if err != nil {
		return result, translate(err)
	}
	for _, owner := range owners {
		n, err := deleteInIDBatches(ctx, studioRunBatch, func(limit int) ([]string, error) {
			var ids []string
			err := db.Model(&model.StudioFlowRun{}).Where("tenant_id = ? AND user_id = ? AND kind <> ''", owner.TenantID, owner.UserID).
				Order("id").Limit(limit).Pluck("id", &ids).Error
			return ids, err
		}, func(ids []string) (int64, error) { return dropStudioRuns(db, ids) })
		result.Generations += n
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

// dropStudioFlows deletes the flows ids: their runs in studioRunBatch
// batches, then the flows with their versions in one transaction.
//
// dropStudioFlows 删除编排 ids：先按 studioRunBatch 分批删除其运行，再在一个事务中删除
// 编排及其版本。
func dropStudioFlows(ctx context.Context, db *gorm.DB, flows []string) (int64, error) {
	if _, err := deleteInIDBatches(ctx, studioRunBatch, func(limit int) ([]string, error) {
		var ids []string
		err := db.Model(&model.StudioFlowRun{}).Where("flow_id IN ?", flows).Order("id").Limit(limit).Pluck("id", &ids).Error
		return ids, err
	}, func(ids []string) (int64, error) { return dropStudioRuns(db, ids) }); err != nil {
		return 0, err
	}
	var n int64
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("flow_id IN ?", flows).Delete(&model.StudioFlowVersion{}).Error; err != nil {
			return err
		}
		res := tx.Where("id IN ?", flows).Delete(&model.StudioFlow{})
		n = res.RowsAffected
		return res.Error
	})
	return n, err
}

var _ store.StudioRetention = (*Store)(nil)
