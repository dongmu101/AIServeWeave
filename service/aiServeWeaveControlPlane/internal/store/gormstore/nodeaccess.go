package gormstore

import (
	"context"

	"gorm.io/gorm/clause"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
)

// ListNodeAccess reads every dedicated node's row, ordered by node id.
//
// ListNodeAccess 按节点 id 顺序读取每台专属节点的行。
func (s *Store) ListNodeAccess(ctx context.Context) ([]model.NodeAccess, error) {
	rows := []model.NodeAccess{}
	err := s.db.WithContext(ctx).Order("node_id").Find(&rows).Error
	return rows, translate(err)
}

// Explicit edits upsert unconditionally. Enrollment only updates permitted
// modes and may insert a missing row, never replace a concurrent binding.
func (s *Store) PutNodeAccess(ctx context.Context, row *model.NodeAccess, replaceModes []string) (bool, error) {
	db := s.db.WithContext(ctx)
	columns := []string{"mode", "tenants_json", "updated_by", "updated_at"}
	if replaceModes == nil {
		err := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.AssignmentColumns(columns),
		}).Create(row).Error
		return err == nil, translate(err)
	}
	// A conditional UPDATE works on both MySQL and PostgreSQL. If no row
	// matched, a conflict on INSERT means another policy must be kept.
	update := db.Model(&model.NodeAccess{}).Where("node_id = ? AND mode IN ?", row.NodeID, replaceModes).
		Select(columns).Updates(row)
	if update.Error != nil || update.RowsAffected > 0 {
		return update.Error == nil, translate(update.Error)
	}
	insert := db.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	return insert.RowsAffected > 0, translate(insert.Error)
}

// DeleteNodeAccess removes one node's row, if there is one.
//
// DeleteNodeAccess 删除某台节点的行（如果存在）。
func (s *Store) DeleteNodeAccess(ctx context.Context, nodeID string) error {
	return translate(s.db.WithContext(ctx).Where("node_id = ?", nodeID).Delete(&model.NodeAccess{}).Error)
}

// ListNodeBilling reads every free node's row, ordered by node id.
//
// ListNodeBilling 按节点 id 顺序读取每台免费节点的行。
func (s *Store) ListNodeBilling(ctx context.Context) ([]model.NodeBilling, error) {
	rows := []model.NodeBilling{}
	err := s.db.WithContext(ctx).Order("node_id").Find(&rows).Error
	return rows, translate(err)
}

// PutNodeBilling inserts or replaces one node's row as a single upsert.
//
// PutNodeBilling 以一次 upsert 插入或替换某台节点的行。
func (s *Store) PutNodeBilling(ctx context.Context, row *model.NodeBilling) error {
	return translate(s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_by", "updated_at"}),
	}).Create(row).Error)
}

// DeleteNodeBilling removes one node's row, if there is one.
//
// DeleteNodeBilling 删除某台节点的行（如果存在）。
func (s *Store) DeleteNodeBilling(ctx context.Context, nodeID string) error {
	return translate(s.db.WithContext(ctx).Where("node_id = ?", nodeID).Delete(&model.NodeBilling{}).Error)
}
