package gormstore

import (
	"context"
	"reflect"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// collabExpireBatch bounds the rooms one retention query names.
// collabExpireBatch 限制一次保留期查询所列的房间数。
const collabExpireBatch = 100

func collabRooms(db *gorm.DB, owner store.StudioOwner) *gorm.DB {
	return db.Model(&collab.Room{}).Where("tenant_id = ? AND user_id = ? AND status <> ?", owner.TenantID, owner.UserID, collab.RoomDeleted)
}

// CreateCollabRoom implements store.CollabRooms. The count is not locked: a
// user creating rooms in parallel may end a few over the limit.
//
// CreateCollabRoom 实现 store.CollabRooms。计数不加锁：并行创建房间的用户可能略微超出上限。
func (s *Store) CreateCollabRoom(ctx context.Context, st *collab.State, maxPerUser int) error {
	return translate(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := collabRooms(tx, store.StudioOwner{TenantID: st.Room.TenantID, UserID: st.Room.UserID}).Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(maxPerUser) {
			return store.ErrStudioLimit
		}
		if err := tx.Create(&st.Room).Error; err != nil {
			return err
		}
		return saveCollab(tx, collab.State{}, st)
	}))
}

// ListCollabRooms implements store.CollabRooms.
//
// ListCollabRooms 实现 store.CollabRooms。
func (s *Store) ListCollabRooms(ctx context.Context, owner store.StudioOwner, limit int) ([]collab.Room, error) {
	out := []collab.Room{}
	err := collabRooms(s.db.WithContext(ctx), owner).Order("updated_at DESC, id").Limit(limit).Find(&out).Error
	return out, translate(err)
}

// CollabRoom implements store.CollabRooms.
//
// CollabRoom 实现 store.CollabRooms。
func (s *Store) CollabRoom(ctx context.Context, owner store.StudioOwner, id string) (collab.Room, error) {
	var room collab.Room
	err := collabRooms(s.db.WithContext(ctx), owner).Where("id = ?", id).Take(&room).Error
	return room, translate(err)
}

// CollabState implements store.CollabRooms.
//
// CollabState 实现 store.CollabRooms。
func (s *Store) CollabState(ctx context.Context, owner store.StudioOwner, id string) (st collab.State, err error) {
	// One transaction, so the parts belong to the same version of the room.
	// 用一个事务，使各部分属于房间的同一版本。
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return loadCollab(tx, collabRooms(tx, owner).Where("id = ?", id).Clauses(clause.Locking{Strength: "SHARE"}), &st)
	})
	return st, translate(err)
}

func loadCollab(tx, room *gorm.DB, st *collab.State) error {
	if err := room.Take(&st.Room).Error; err != nil {
		return err
	}
	st.Members, st.Tasks, st.Turns = []collab.Member{}, []collab.Task{}, []collab.Turn{}
	of := func() *gorm.DB { return tx.Where("room_id = ?", st.Room.ID) }
	if err := of().Order("ordinal").Find(&st.Members).Error; err != nil {
		return err
	}
	if err := of().Order("number").Find(&st.Tasks).Error; err != nil {
		return err
	}
	return of().Where("status IN ?", []collab.TurnStatus{collab.TurnQueued, collab.TurnRunning}).Order("created_at, id").Find(&st.Turns).Error
}

// UpdateCollabRoom implements store.CollabRooms.
//
// UpdateCollabRoom 实现 store.CollabRooms。
func (s *Store) UpdateCollabRoom(ctx context.Context, owner store.StudioOwner, id string, change func(*collab.State) error) (st collab.State, err error) {
	var refused error
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		st, refused = collab.State{}, nil
		if err := loadCollab(tx, collabRooms(tx, owner).Where("id = ?", id).Clauses(clause.Locking{Strength: "UPDATE"}), &st); err != nil {
			return err
		}
		before := cloneCollab(st)
		if refused = change(&st); refused != nil {
			return refused
		}
		if !reflect.DeepEqual(before.Room, st.Room) {
			if err := tx.Save(&st.Room).Error; err != nil {
				return err
			}
		}
		return saveCollab(tx, before, &st)
	})
	if refused != nil {
		return st, refused
	}
	return st, translate(err)
}

// cloneCollab copies the parts of st a change edits in place.
// cloneCollab 复制 st 中会被就地修改的部分。
func cloneCollab(st collab.State) collab.State {
	st.Room.Placements = slices.Clone(st.Room.Placements)
	st.Members, st.Tasks, st.Turns = slices.Clone(st.Members), slices.Clone(st.Tasks), slices.Clone(st.Turns)
	for i := range st.Tasks {
		st.Tasks[i].Declined = slices.Clone(st.Tasks[i].Declined)
	}
	return st
}

// saveCollab writes what differs between before and st, except the room row.
// saveCollab 写入 before 与 st 之间的差异，不含房间自己的行。
func saveCollab(tx *gorm.DB, before collab.State, st *collab.State) error {
	put := func(v any) error { return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(v).Error }
	for i := range st.Members {
		if i >= len(before.Members) || !reflect.DeepEqual(before.Members[i], st.Members[i]) {
			if err := put(&st.Members[i]); err != nil {
				return err
			}
		}
	}
	for i := range st.Tasks {
		if i >= len(before.Tasks) || !reflect.DeepEqual(before.Tasks[i], st.Tasks[i]) {
			if err := put(&st.Tasks[i]); err != nil {
				return err
			}
		}
	}
	for _, t := range st.Closed {
		if t.Status == "" {
			if err := tx.Where("id = ?", t.ID).Delete(&collab.Turn{}).Error; err != nil {
				return err
			}
		} else if err := put(&t); err != nil {
			return err
		}
	}
	for i := range st.Turns {
		if !slices.ContainsFunc(before.Turns, func(t collab.Turn) bool { return reflect.DeepEqual(t, st.Turns[i]) }) {
			if err := put(&st.Turns[i]); err != nil {
				return err
			}
		}
	}
	if len(st.Events) > 0 {
		if err := tx.CreateInBatches(st.Events, 100).Error; err != nil {
			return err
		}
	}
	if len(st.Stale) > 0 {
		return releaseCollabFiles(tx.Where("id IN ?", st.Stale), st.Room)
	}
	return nil
}

// releaseCollabFiles marks the room's files, narrowed by q, for the pending
// file cleanup.
//
// releaseCollabFiles 把房间中由 q 限定的文件标记给 pending 文件清理。
func releaseCollabFiles(q *gorm.DB, room collab.Room) error {
	return q.Model(&model.File{}).Where("tenant_id = ? AND biz_type = ? AND biz_id = ?", room.TenantID, model.FileBizCollabRoom, room.ID).
		Update("status", model.FileStatusPending).Error
}

// CollabTurn implements store.CollabRooms.
//
// CollabTurn 实现 store.CollabRooms。
func (s *Store) CollabTurn(ctx context.Context, owner store.StudioOwner, roomID, turnID string) (collab.Turn, error) {
	var t collab.Turn
	err := s.db.WithContext(ctx).Where("id = ? AND room_id = ? AND tenant_id = ? AND user_id = ?", turnID, roomID, owner.TenantID, owner.UserID).Take(&t).Error
	return t, translate(err)
}

// CollabEvents implements store.CollabRooms.
//
// CollabEvents 实现 store.CollabRooms。
func (s *Store) CollabEvents(ctx context.Context, roomID string, q store.CollabEventQuery) ([]collab.Event, error) {
	db := s.db.WithContext(ctx).Where("room_id = ? AND seq > ?", roomID, q.After)
	if q.Before > 0 {
		db = db.Where("seq < ?", q.Before)
	}
	if q.FilesOnly {
		db = db.Where("kind = ?", collab.EventFile)
	}
	order := "seq"
	if q.Newest {
		order = "seq DESC"
	}
	out := []collab.Event{}
	if err := db.Order(order).Limit(q.Limit).Find(&out).Error; err != nil {
		return nil, translate(err)
	}
	if q.Newest {
		slices.Reverse(out)
	}
	return out, nil
}

// DueCollabRooms implements store.CollabRooms.
//
// DueCollabRooms 实现 store.CollabRooms。
func (s *Store) DueCollabRooms(ctx context.Context, now, unreached time.Time, places []collab.Placement, userMax, tenantMax, limit int) ([]store.CollabDue, error) {
	db := s.db.WithContext(ctx)
	var running []struct {
		TenantID string
		UserID   string
		N        int
	}
	if err := db.Model(&collab.Turn{}).Select("tenant_id, user_id, COUNT(*) AS n").Where("status = ?", collab.TurnRunning).
		Group("tenant_id, user_id").Scan(&running).Error; err != nil {
		return nil, translate(err)
	}
	// The ids are never empty, so an empty string keeps NOT IN well formed.
	// 标识从不为空，因此用空串保证 NOT IN 的写法有效。
	tenants, users, perTenant := []string{""}, []string{""}, map[string]int{}
	for _, r := range running {
		if perTenant[r.TenantID] += r.N; perTenant[r.TenantID] >= tenantMax && !slices.Contains(tenants, r.TenantID) {
			tenants = append(tenants, r.TenantID)
		}
		if r.N >= userMax {
			users = append(users, r.UserID)
		}
	}
	reached := db.Where("t.due_at <= ?", unreached)
	if len(places) > 0 {
		pairs := [][]any{{"", ""}}
		for _, p := range places {
			pairs = append(pairs, []any{p.NodeID, p.RuntimeID})
		}
		reached = reached.Or("(m.node_id, m.runtime_id) IN ?", pairs)
	}
	out := []store.CollabDue{}
	err := db.Table("collab_turns AS t").Select("t.room_id, t.tenant_id, t.user_id").
		Joins("JOIN collab_members AS m ON m.room_id = t.room_id AND m.name = t.member").
		Where("t.due_at <= ?", now).
		Where(db.Where("t.status = ?", collab.TurnRunning).
			Or(db.Where("t.status = ? AND t.tenant_id NOT IN ? AND t.user_id NOT IN ?", collab.TurnQueued, tenants, users).Where(reached))).
		Order("t.due_at, t.id").Limit(limit).Scan(&out).Error
	return out, translate(err)
}

// DeleteCollabRoom implements store.CollabRooms.
//
// DeleteCollabRoom 实现 store.CollabRooms。
func (s *Store) DeleteCollabRoom(ctx context.Context, owner store.StudioOwner, id string, now time.Time) error {
	return translate(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var room collab.Room
		if err := collabRooms(tx, owner).Where("id = ?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&room).Error; err != nil {
			return err
		}
		if err := releaseCollabFiles(tx, room); err != nil {
			return err
		}
		for _, table := range []any{&collab.Member{}, &collab.Task{}, &collab.Event{}, &collab.Turn{}} {
			if err := tx.Where("room_id = ?", id).Delete(table).Error; err != nil {
				return err
			}
		}
		if len(room.Placements) == 0 {
			return tx.Delete(&room).Error
		}
		return tx.Model(&room).Updates(map[string]any{"status": collab.RoomDeleted, "goal": "", "name": "", "updated_at": now}).Error
	}))
}

// DeletedCollabRooms implements store.CollabRooms.
//
// DeletedCollabRooms 实现 store.CollabRooms。
func (s *Store) DeletedCollabRooms(ctx context.Context, after string, limit int) ([]collab.Room, error) {
	out := []collab.Room{}
	err := s.db.WithContext(ctx).Where("status = ? AND id > ?", collab.RoomDeleted, after).Order("id").Limit(limit).Find(&out).Error
	return out, translate(err)
}

// PurgeCollabRoom implements store.CollabRooms.
//
// PurgeCollabRoom 实现 store.CollabRooms。
func (s *Store) PurgeCollabRoom(ctx context.Context, id string, at collab.Placement) error {
	return translate(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rooms []collab.Room
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ?", id, collab.RoomDeleted).Find(&rooms).Error; err != nil || len(rooms) == 0 {
			return err
		}
		room := rooms[0]
		room.Placements = slices.DeleteFunc(room.Placements, func(p collab.Placement) bool { return p == at })
		if len(room.Placements) == 0 {
			return tx.Delete(&room).Error
		}
		return tx.Model(&room).Select("placements").Updates(&room).Error
	}))
}

// ExpireCollabRooms implements store.CollabRooms.
//
// ExpireCollabRooms 实现 store.CollabRooms。
func (s *Store) ExpireCollabRooms(ctx context.Context, idle, abandon, now time.Time) (int64, error) {
	db := s.db.WithContext(ctx)
	if err := db.Where("status = ? AND updated_at < ?", collab.RoomDeleted, abandon).Delete(&collab.Room{}).Error; err != nil {
		return 0, translate(err)
	}
	var total int64
	drain := func(where func() *gorm.DB) error {
		for {
			var rooms []collab.Room
			if err := where().Select("id", "tenant_id", "user_id").Where("status <> ?", collab.RoomDeleted).Order("id").Limit(collabExpireBatch).Find(&rooms).Error; err != nil {
				return translate(err)
			}
			for _, r := range rooms {
				if err := s.DeleteCollabRoom(ctx, store.StudioOwner{TenantID: r.TenantID, UserID: r.UserID}, r.ID, now); err != nil {
					return err
				}
				total++
			}
			if len(rooms) < collabExpireBatch {
				return nil
			}
		}
	}
	if err := drain(func() *gorm.DB { return db.Where("updated_at < ?", idle) }); err != nil {
		return total, err
	}
	orphans, err := orphanStudioOwners(db, collab.Room{}.TableName(), "status <> 'deleted'")
	if err != nil {
		return total, translate(err)
	}
	for _, o := range orphans {
		if err := drain(func() *gorm.DB { return db.Where("tenant_id = ? AND user_id = ?", o.TenantID, o.UserID) }); err != nil {
			return total, err
		}
	}
	return total, nil
}

var _ store.CollabRooms = (*Store)(nil)
