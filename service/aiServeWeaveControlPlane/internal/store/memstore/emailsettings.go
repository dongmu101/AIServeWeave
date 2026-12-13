package memstore

import (
	"context"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// GetEmailSettings implements store.EmailSettings.
//
// GetEmailSettings 实现 store.EmailSettings。
func (s *Store) GetEmailSettings(_ context.Context) (model.EmailSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.emailSettings == nil {
		return model.EmailSettings{}, store.ErrNotFound
	}
	return *s.emailSettings, nil
}

// PutEmailSettings implements store.EmailSettings.
//
// PutEmailSettings 实现 store.EmailSettings。
func (s *Store) PutEmailSettings(_ context.Context, row *model.EmailSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row.ID = model.EmailSettingsRowID
	if s.emailSettings != nil {
		row.CreatedAt = s.emailSettings.CreatedAt
	}
	saved := *row
	s.emailSettings = &saved
	return nil
}

// DeleteEmailSettings implements store.EmailSettings.
//
// DeleteEmailSettings 实现 store.EmailSettings。
func (s *Store) DeleteEmailSettings(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.emailSettings == nil {
		return store.ErrNotFound
	}
	s.emailSettings = nil
	return nil
}
