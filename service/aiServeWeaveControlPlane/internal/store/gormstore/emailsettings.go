package gormstore

import (
	"context"

	"gorm.io/gorm/clause"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// GetEmailSettings implements store.EmailSettings.
//
// GetEmailSettings 实现 store.EmailSettings。
func (s *Store) GetEmailSettings(ctx context.Context) (model.EmailSettings, error) {
	var row model.EmailSettings
	err := s.db.WithContext(ctx).Where("id = ?", model.EmailSettingsRowID).Take(&row).Error
	return row, translate(err)
}

// PutEmailSettings implements store.EmailSettings. The single row is
// upserted; created_at is left out of the update so it keeps its first value.
//
// PutEmailSettings 实现 store.EmailSettings。唯一的一行以 upsert 写入；更新时不改
// created_at，使其保留首次写入的值。
func (s *Store) PutEmailSettings(ctx context.Context, row *model.EmailSettings) error {
	row.ID = model.EmailSettingsRowID
	return translate(s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"enabled", "provider", "sender_email", "sender_name", "smtp_host", "smtp_port",
			"smtp_username", "smtp_security", "secret_ciphertext", "secret_last4", "updated_by", "updated_at",
		}),
	}).Create(row).Error)
}

// DeleteEmailSettings implements store.EmailSettings.
//
// DeleteEmailSettings 实现 store.EmailSettings。
func (s *Store) DeleteEmailSettings(ctx context.Context) error {
	res := s.db.WithContext(ctx).Where("id = ?", model.EmailSettingsRowID).Delete(&model.EmailSettings{})
	if res.Error != nil {
		return translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return store.ErrNotFound
	}
	return nil
}
