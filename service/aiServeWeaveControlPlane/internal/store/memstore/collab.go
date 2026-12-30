package memstore

import (
	"context"
	"slices"
	"strings"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// collabRoom is one room as memstore keeps it. state.Turns holds the open
// turns, as a loaded State does.
type collabRoom struct {
	state  collab.State
	ended  map[string]collab.Turn
	events []collab.Event
}

func copyCollab(st collab.State) collab.State {
	st.Room.Placements = slices.Clone(st.Room.Placements)
	st.Members, st.Tasks, st.Turns = slices.Clone(st.Members), slices.Clone(st.Tasks), slices.Clone(st.Turns)
	for i := range st.Tasks {
		st.Tasks[i].Declined = slices.Clone(st.Tasks[i].Declined)
		st.Tasks[i].DependsOn = slices.Clone(st.Tasks[i].DependsOn)
	}
	st.NewID, st.Events, st.Closed, st.Stale = nil, nil, nil, nil
	return st
}

// collabOf reads owner's room. Callers hold s.mu.
func (s *Store) collabOf(owner store.StudioOwner, id string) (*collabRoom, error) {
	r := s.collabRooms[id]
	if r == nil || r.state.Room.Status == collab.RoomDeleted || r.state.Room.TenantID != owner.TenantID || r.state.Room.UserID != owner.UserID {
		return nil, store.ErrNotFound
	}
	return r, nil
}

func (s *Store) saveCollab(r *collabRoom, st *collab.State) {
	r.events = append(r.events, st.Events...)
	for _, t := range st.Closed {
		if t.Status != "" {
			r.ended[t.ID] = t
		}
	}
	s.releaseCollabFiles(st.Room, func(id string) bool { return slices.Contains(st.Stale, id) })
	r.state = copyCollab(*st)
}

func (s *Store) releaseCollabFiles(room collab.Room, match func(string) bool) {
	for id, f := range s.files {
		if f.TenantID == room.TenantID && f.BizType == model.FileBizCollabRoom && f.BizID == room.ID && match(id) {
			f.Status = model.FileStatusPending
			s.files[id] = f
		}
	}
}

// CreateCollabRoom implements store.CollabRooms.
func (s *Store) CreateCollabRoom(_ context.Context, st *collab.State, maxPerUser int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.collabRooms {
		if r.state.Room.UserID == st.Room.UserID && r.state.Room.TenantID == st.Room.TenantID && r.state.Room.Status != collab.RoomDeleted {
			n++
		}
	}
	if n >= maxPerUser {
		return store.ErrStudioLimit
	}
	if s.collabRooms[st.Room.ID] != nil {
		return store.ErrConflict
	}
	if s.collabRooms == nil {
		s.collabRooms = map[string]*collabRoom{}
	}
	r := &collabRoom{ended: map[string]collab.Turn{}}
	s.saveCollab(r, st)
	s.collabRooms[st.Room.ID] = r
	return nil
}

// ListCollabRooms implements store.CollabRooms.
func (s *Store) ListCollabRooms(_ context.Context, owner store.StudioOwner, limit int) ([]collab.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []collab.Room{}
	for id := range s.collabRooms {
		if r, err := s.collabOf(owner, id); err == nil {
			out = append(out, copyCollab(r.state).Room)
		}
	}
	slices.SortFunc(out, func(a, b collab.Room) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out[:min(limit, len(out))], nil
}

// CollabRoom implements store.CollabRooms.
func (s *Store) CollabRoom(ctx context.Context, owner store.StudioOwner, id string) (collab.Room, error) {
	st, err := s.CollabState(ctx, owner, id)
	return st.Room, err
}

// CollabState implements store.CollabRooms.
func (s *Store) CollabState(_ context.Context, owner store.StudioOwner, id string) (collab.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.collabOf(owner, id)
	if err != nil {
		return collab.State{}, err
	}
	return copyCollab(r.state), nil
}

// UpdateCollabRoom implements store.CollabRooms.
func (s *Store) UpdateCollabRoom(_ context.Context, owner store.StudioOwner, id string, change func(*collab.State) error) (collab.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.collabOf(owner, id)
	if err != nil {
		return collab.State{}, err
	}
	st := copyCollab(r.state)
	if err := change(&st); err != nil {
		return st, err
	}
	s.saveCollab(r, &st)
	return st, nil
}

// CollabTurn implements store.CollabRooms.
func (s *Store) CollabTurn(_ context.Context, owner store.StudioOwner, roomID, turnID string) (collab.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.collabOf(owner, roomID)
	if err != nil {
		return collab.Turn{}, err
	}
	if t := r.state.Turn(turnID); t != nil {
		return *t, nil
	}
	if t, ok := r.ended[turnID]; ok {
		return t, nil
	}
	return collab.Turn{}, store.ErrNotFound
}

// CollabEvents implements store.CollabRooms.
func (s *Store) CollabEvents(_ context.Context, roomID string, q store.CollabEventQuery) ([]collab.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []collab.Event{}
	if r := s.collabRooms[roomID]; r != nil {
		for _, e := range r.events {
			if e.Seq > q.After && (q.Before <= 0 || e.Seq < q.Before) && (!q.FilesOnly || e.Kind == collab.EventFile) {
				out = append(out, e)
			}
		}
	}
	if len(out) > q.Limit {
		if q.Newest {
			return out[len(out)-q.Limit:], nil
		}
		return out[:q.Limit], nil
	}
	return out, nil
}

// DueCollabRooms implements store.CollabRooms.
func (s *Store) DueCollabRooms(_ context.Context, now, unreached time.Time, places []collab.Placement, userMax, tenantMax, limit int) ([]store.CollabDue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	users, tenants := map[string]int{}, map[string]int{}
	var turns []collab.Turn
	for _, r := range s.collabRooms {
		for _, t := range r.state.Turns {
			if t.Status == collab.TurnRunning {
				users[t.UserID]++
				tenants[t.TenantID]++
			}
			m := r.state.Member(t.Member)
			at := collab.Placement{NodeID: m.NodeID, RuntimeID: m.RuntimeID}
			reached := slices.Contains(places, at) || at == (collab.Placement{}) && len(places) > 0 || !t.DueAt.After(unreached)
			if !t.DueAt.After(now) && (reached || t.Status == collab.TurnRunning) {
				turns = append(turns, t)
			}
		}
	}
	slices.SortFunc(turns, func(a, b collab.Turn) int { return a.DueAt.Compare(b.DueAt) })
	out := []store.CollabDue{}
	for _, t := range turns {
		if t.Status == collab.TurnQueued && (users[t.UserID] >= userMax || tenants[t.TenantID] >= tenantMax) {
			continue
		}
		if len(out) < limit {
			out = append(out, store.CollabDue{RoomID: t.RoomID, TenantID: t.TenantID, UserID: t.UserID})
		}
	}
	return out, nil
}

// DeleteCollabRoom implements store.CollabRooms.
func (s *Store) DeleteCollabRoom(_ context.Context, owner store.StudioOwner, id string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteCollab(owner, id, now)
}

func (s *Store) deleteCollab(owner store.StudioOwner, id string, now time.Time) error {
	r, err := s.collabOf(owner, id)
	if err != nil {
		return err
	}
	s.releaseCollabFiles(r.state.Room, func(string) bool { return true })
	if len(r.state.Room.Placements) == 0 {
		delete(s.collabRooms, id)
		return nil
	}
	room := r.state.Room
	room.Status, room.Name, room.Goal, room.UpdatedAt = collab.RoomDeleted, "", "", now
	s.collabRooms[id] = &collabRoom{state: collab.State{Room: room}, ended: map[string]collab.Turn{}}
	return nil
}

// DeletedCollabRooms implements store.CollabRooms.
func (s *Store) DeletedCollabRooms(_ context.Context, after string, limit int) ([]collab.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []collab.Room{}
	for id, r := range s.collabRooms {
		if r.state.Room.Status == collab.RoomDeleted && id > after {
			out = append(out, copyCollab(r.state).Room)
		}
	}
	slices.SortFunc(out, func(a, b collab.Room) int { return strings.Compare(a.ID, b.ID) })
	return out[:min(limit, len(out))], nil
}

// PurgeCollabRoom implements store.CollabRooms.
func (s *Store) PurgeCollabRoom(_ context.Context, id string, at collab.Placement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.collabRooms[id]
	if r == nil || r.state.Room.Status != collab.RoomDeleted {
		return nil
	}
	r.state.Room.Placements = slices.DeleteFunc(slices.Clone(r.state.Room.Placements), func(p collab.Placement) bool { return p == at })
	if len(r.state.Room.Placements) == 0 {
		delete(s.collabRooms, id)
	}
	return nil
}

// ExpireCollabRooms implements store.CollabRooms.
func (s *Store) ExpireCollabRooms(_ context.Context, idle, abandon, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for id, r := range s.collabRooms {
		room := r.state.Room
		if room.Status == collab.RoomDeleted {
			if room.UpdatedAt.Before(abandon) {
				delete(s.collabRooms, id)
			}
			continue
		}
		u, ok := s.users[room.UserID]
		if room.UpdatedAt.Before(idle) || !ok || u.TenantID != room.TenantID {
			if err := s.deleteCollab(store.StudioOwner{TenantID: room.TenantID, UserID: room.UserID}, id, now); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

var _ store.CollabRooms = (*Store)(nil)
