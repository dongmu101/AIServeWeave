package memstore

import (
	"context"
	"time"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// DeleteStudioRunsBefore implements store.StudioRetention.
func (s *Store) DeleteStudioRunsBefore(_ context.Context, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for id, r := range s.studioRuns {
		if !r.CreatedAt.Before(before) || (r.Status == model.StudioRunRunning && !r.LeaseUntil.Before(before)) {
			continue
		}
		delete(s.studioRuns, id)
		delete(s.studioRunSteps, id)
		n++
	}
	return n, nil
}

// DeleteStudioConversationsBefore implements store.StudioRetention.
func (s *Store) DeleteStudioConversationsBefore(_ context.Context, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for id, c := range s.studioConversations {
		if c.UpdatedAt.Before(before) {
			delete(s.studioConversations, id)
			delete(s.studioMessages, id)
			n++
		}
	}
	return n, nil
}

// DeleteOrphanStudioData implements store.StudioRetention.
func (s *Store) DeleteOrphanStudioData(_ context.Context) (store.StudioOrphanResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	orphan := func(tenantID, userID string) bool {
		u, ok := s.users[userID]
		return !ok || u.TenantID != tenantID
	}
	var result store.StudioOrphanResult
	for id, c := range s.studioConversations {
		if orphan(c.TenantID, c.UserID) {
			delete(s.studioConversations, id)
			delete(s.studioMessages, id)
			result.Conversations++
		}
	}
	for id, f := range s.studioFlows {
		if !orphan(f.TenantID, f.UserID) {
			continue
		}
		for runID, r := range s.studioRuns {
			if r.FlowID == id {
				delete(s.studioRuns, runID)
				delete(s.studioRunSteps, runID)
			}
		}
		delete(s.studioFlowVersions, id)
		delete(s.studioFlows, id)
		result.Flows++
	}
	for runID, r := range s.studioRuns {
		if r.Kind != "" && orphan(r.TenantID, r.UserID) {
			delete(s.studioRuns, runID)
			delete(s.studioRunSteps, runID)
			result.Generations++
		}
	}
	return result, nil
}

var _ store.StudioRetention = (*Store)(nil)
