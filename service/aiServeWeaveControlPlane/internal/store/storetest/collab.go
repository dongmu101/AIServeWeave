package storetest

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// CollabRooms checks the collaboration room contract: owner scoping, a
// change written whole or not at all, one winner among concurrent claims, the
// running-turn limits, events, files handed to the cleanup, and deletion that
// remembers workspaces until they are gone.
//
// CollabRooms 检查协作房间契约：按所有者限定、改动要么整体写入要么完全不写入、并发认领
// 只有一个胜出、运行中回合的上限、事件、交给清理的文件，以及在工作区清除之前仍记得它们的
// 删除。
func CollabRooms(t *testing.T, st store.Store) {
	ctx := t.Context()
	at := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	owner := store.StudioOwner{TenantID: model.NewID(model.PrefixTenant), UserID: model.NewID(model.PrefixUser)}
	other := store.StudioOwner{TenantID: owner.TenantID, UserID: model.NewID(model.PrefixUser)}
	for _, o := range []store.StudioOwner{owner, other} {
		if err := st.CreateUser(ctx, &model.User{ID: o.UserID, TenantID: o.TenantID, Email: o.UserID + "@example.test", PasswordHash: "x", Role: model.RoleOwner, Status: model.StatusActive, CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	anywhere := func(collab.Placement) bool { return true }
	newID := func() string { return model.NewID(collab.PrefixTurn) }
	create := func(o store.StudioOwner, max int) (string, error) {
		room, err := collab.New(model.NewID(collab.PrefixRoom), o.TenantID, o.UserID, collab.Create{Name: "房间", Goal: "写一个计算器",
			Members: []collab.NewMember{{Name: "Dev", Role: "写代码", Model: "m"}, {Name: "测试", Role: "测试", Model: "m"}}}, newID, at)
		if err != nil {
			t.Fatal(err)
		}
		return room.Room.ID, st.CreateCollabRoom(ctx, room, max)
	}
	id, err := create(owner, 2)
	if err != nil {
		t.Fatal(err)
	}
	second, err := create(owner, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(owner, 2); !errors.Is(err, store.ErrStudioLimit) {
		t.Fatalf("a third room = %v, want ErrStudioLimit", err)
	}
	update := func(room string, f func(*collab.State) error) collab.State {
		t.Helper()
		out, err := st.UpdateCollabRoom(ctx, owner, room, func(s *collab.State) error { s.NewID = newID; return f(s) })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Scoping. 归属。
	if _, err := st.CollabState(ctx, other, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's CollabState = %v, want ErrNotFound", err)
	}
	if _, err := st.UpdateCollabRoom(ctx, other, id, func(*collab.State) error { return nil }); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's UpdateCollabRoom = %v, want ErrNotFound", err)
	}
	if err := st.DeleteCollabRoom(ctx, other, id, at); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's DeleteCollabRoom = %v, want ErrNotFound", err)
	}
	if rooms, err := st.ListCollabRooms(ctx, owner, 10); err != nil || len(rooms) != 2 {
		t.Fatalf("ListCollabRooms = %d rooms, %v", len(rooms), err)
	}

	// A refused change leaves nothing behind. 被拒绝的改动不留下任何内容。
	refusal := errors.New("no")
	if _, err := st.UpdateCollabRoom(ctx, owner, id, func(s *collab.State) error {
		s.NewID = newID
		if err := s.Do(collab.Command{Type: collab.CommandMessage, Text: "x"}, at); err != nil {
			return err
		}
		return refusal
	}); !errors.Is(err, refusal) {
		t.Fatalf("refused change = %v", err)
	}
	if room, err := st.CollabRoom(ctx, owner, id); err != nil || room.Seq != 1 {
		t.Fatalf("after a refused change seq = %d, %v, want 1", room.Seq, err)
	}

	// Concurrent claims: one winner. 并发认领：只有一个胜出。
	var wg sync.WaitGroup
	claims := make(chan collab.Turn, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var turn collab.Turn
			_, err := st.UpdateCollabRoom(ctx, owner, id, func(s *collab.State) (err error) {
				turn, err = s.Claim(strings.Repeat("r", i+1), time.Minute, anywhere, at)
				return err
			})
			switch {
			case err == nil:
				claims <- turn
			case !errors.Is(err, collab.ErrNotFound):
				t.Errorf("claim = %v", err)
			}
		}()
	}
	wg.Wait()
	close(claims)
	turn, ok := <-claims
	if _, more := <-claims; !ok || more {
		t.Fatalf("claims won = %v then %v, want exactly one", ok, more)
	}

	// The limits count running turns; a lapsed one is always due.
	// 上限统计运行中的回合；失效的回合始终到期。
	here := []collab.Placement{{NodeID: "node-1", RuntimeID: "rt"}, {NodeID: "node-2", RuntimeID: "rt"}}
	due := func(now time.Time, user, tenant int, places ...collab.Placement) []string {
		t.Helper()
		rows, err := st.DueCollabRooms(ctx, now, now.Add(-10*time.Minute), places, user, tenant, 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			if r.TenantID == owner.TenantID {
				if r.UserID != owner.UserID {
					t.Errorf("due room %s has owner %s", r.RoomID, r.UserID)
				}
				ids = append(ids, r.RoomID)
			}
		}
		return ids
	}
	if got := due(at, 2, 2, here...); !reflect.DeepEqual(got, []string{second}) {
		t.Errorf("due below the limits = %v, want the queued room", got)
	}
	if got := due(at, 1, 2, here...); got != nil {
		t.Errorf("due at the user limit = %v, want none", got)
	}
	if got := due(at, 2, 1, here...); got != nil {
		t.Errorf("due at the tenant limit = %v, want none", got)
	}
	if got := due(at.Add(time.Hour), 1, 1, here...); !reflect.DeepEqual(got, []string{id}) {
		t.Errorf("due after the lease = %v, want the lapsed room", got)
	}

	if got := due(at, 2, 2); got != nil {
		t.Errorf("due for a replica that reaches no node = %v, want none", got)
	}
	if got := due(at.Add(30*time.Minute), 2, 2); len(got) != 2 {
		t.Errorf("due after half an hour unreached = %v, want both rooms", got)
	}

	// Files of two turns: the older snapshot is handed to the cleanup.
	// 两个回合的文件：较旧的快照交给清理。
	files := map[string]bool{}
	file := func(kind string) *collab.File {
		f := &collab.File{ID: model.NewID(collab.PrefixFile), Name: strings.Repeat("a", 8) + ".bundle", Kind: kind, Size: 3, SHA256: strings.Repeat("0", 64)}
		if err := st.RegisterFile(ctx, &model.File{ID: f.ID, TenantID: owner.TenantID, Storage: model.FileStorageDeployment, ObjectKey: f.ID, BizType: model.FileBizCollabRoom, BizID: id, Kind: kind, Status: model.FileStatusReady, CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		files[f.ID] = true
		return f
	}
	pending := func() (out []string) {
		t.Helper()
		rows, err := st.ListFiles(ctx, store.FileFilter{Before: at.Add(time.Hour), BizType: model.FileBizCollabRoom, Status: model.FileStatusPending})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if files[r.ID] {
				out = append(out, r.ID)
			}
		}
		return out
	}
	snapshot := file(collab.FileSnapshot)
	placement := collab.Placement{NodeID: "node-1", RuntimeID: "rt"}
	note := file(collab.FileAttachment)
	state := update(id, func(s *collab.State) error {
		if _, err := s.Renew(turn.ID, turn.ReplicaID, placement, true, time.Minute, at); err != nil {
			return err
		}
		return s.Finish(turn.ID, turn.ReplicaID, collab.Outcome{Status: collab.TurnSucceeded, Text: "开始", PromptTokens: 5, Actions: []collab.Action{
			{Type: collab.ActionAddTask, Title: "实现", To: "Dev"},
			{Type: collab.ActionAddTask, Title: "测试", DependsOn: []int{-1}, Text: "全部测试"},
			{Type: collab.ActionAttach, File: snapshot},
			{Type: collab.ActionAttach, File: note, Text: "说明"},
		}}, at)
	})
	loaded, err := st.CollabState(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	normal := func(s collab.State) collab.State {
		s.NewID, s.Events, s.Closed, s.Stale = nil, nil, nil, nil
		s.Room.CreatedAt, s.Room.UpdatedAt = s.Room.CreatedAt.UTC(), s.Room.UpdatedAt.UTC()
		for i := range s.Tasks {
			s.Tasks[i].UpdatedAt = s.Tasks[i].UpdatedAt.UTC()
			if len(s.Tasks[i].DependsOn) == 0 {
				s.Tasks[i].DependsOn = nil
			}
			if len(s.Tasks[i].Declined) == 0 {
				s.Tasks[i].Declined = nil
			}
		}
		for i := range s.Turns {
			s.Turns[i].DueAt, s.Turns[i].CreatedAt = s.Turns[i].DueAt.UTC(), s.Turns[i].CreatedAt.UTC()
		}
		return s
	}
	if got, want := normal(loaded), normal(state); !reflect.DeepEqual(got, want) {
		t.Fatalf("the room read back differs:\n got %+v\nwant %+v", got, want)
	}
	if m := loaded.Member("Dev"); m == nil || m.NodeID != "node-1" || m.CodeFile != snapshot.ID || len(loaded.Tasks) != 2 || loaded.Tasks[1].DependsOn[0] != 1 || len(loaded.Turns) != 1 {
		t.Fatalf("after the first turn: %+v", loaded)
	}
	// The next turn is Dev's again, on the node that holds its workspace.
	// 下一个回合仍属于 Dev，位于保存其工作区的节点。
	if got := due(at, 9, 9, here[1]); slices.Contains(got, id) {
		t.Errorf("due for a replica without the member's node = %v", got)
	}
	if got := due(at, 9, 9, here[0]); !slices.Contains(got, id) {
		t.Errorf("due for a replica with the member's node = %v", got)
	}
	if ended, err := st.CollabTurn(ctx, owner, id, turn.ID); err != nil || ended.Status != collab.TurnSucceeded || ended.FinishedAt == nil || ended.ReplicaID != turn.ReplicaID {
		t.Errorf("the ended turn = %+v, %v", ended, err)
	}
	if got := pending(); got != nil {
		t.Errorf("pending files after one snapshot = %v, want none", got)
	}
	newer := file(collab.FileSnapshot)
	update(id, func(s *collab.State) error {
		next, err := s.Claim("r", time.Minute, anywhere, at)
		if err != nil {
			return err
		}
		return s.Finish(next.ID, "r", collab.Outcome{Status: collab.TurnSucceeded, Actions: []collab.Action{{Type: collab.ActionAttach, File: newer}}}, at)
	})
	if got := pending(); !reflect.DeepEqual(got, []string{snapshot.ID}) {
		t.Errorf("pending files after a second snapshot = %v, want the first", got)
	}

	// Events. 事件。
	events := func(q store.CollabEventQuery) []collab.Event {
		t.Helper()
		out, err := st.CollabEvents(ctx, id, q)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := events(store.CollabEventQuery{Limit: 100})
	for i, e := range all {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
	if got := events(store.CollabEventQuery{After: 1, Limit: 2}); len(got) != 2 || got[0].Seq != 2 {
		t.Errorf("after 1 = %+v", got)
	}
	if got := events(store.CollabEventQuery{Before: 5, Newest: true, Limit: 2}); len(got) != 2 || got[0].Seq != 3 || got[1].Seq != 4 {
		t.Errorf("newest two before 5 = %+v", got)
	}
	if got := events(store.CollabEventQuery{FilesOnly: true, Limit: 100}); len(got) != 3 || got[0].File == nil || *got[0].File != *snapshot {
		t.Errorf("file events = %+v", got)
	}

	// Pausing takes queued turns back. 暂停收回排队的回合。
	paused := update(id, func(s *collab.State) error { return s.Do(collab.Command{Type: collab.CommandPause}, at) })
	if loaded, err = st.CollabState(ctx, owner, id); err != nil || len(loaded.Turns) != 0 || loaded.Room.Status != collab.RoomPaused || loaded.Room.Version != paused.Room.Version {
		t.Errorf("after a pause: %+v, %v", loaded, err)
	}

	// Deletion. 删除。
	if err := st.DeleteCollabRoom(ctx, owner, second, at); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteCollabRoom(ctx, owner, id, at); err != nil {
		t.Fatal(err)
	}
	if got := pending(); len(got) != len(files) {
		t.Errorf("pending files after deletion = %d, want all %d", len(got), len(files))
	}
	if _, err := st.CollabRoom(ctx, owner, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a deleted room = %v, want ErrNotFound", err)
	}
	if got := events(store.CollabEventQuery{Limit: 1}); len(got) != 0 {
		t.Errorf("events of a deleted room = %+v", got)
	}
	left := func() (out []collab.Room) {
		t.Helper()
		rows, err := st.DeletedCollabRooms(ctx, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.TenantID == owner.TenantID {
				out = append(out, r)
			}
		}
		return out
	}
	if got := left(); len(got) != 1 || got[0].ID != id || !reflect.DeepEqual(got[0].Placements, []collab.Placement{placement}) || got[0].Goal != "" {
		t.Fatalf("rooms with workspaces left = %+v, want the placed one", got)
	}
	if err := st.PurgeCollabRoom(ctx, id, collab.Placement{NodeID: "elsewhere", RuntimeID: "rt"}); err != nil || len(left()) != 1 {
		t.Errorf("purging another place = %v", err)
	}
	for range 2 {
		if err := st.PurgeCollabRoom(ctx, id, placement); err != nil || len(left()) != 0 {
			t.Errorf("purging = %v, left %v", err, left())
		}
	}

	// Retention: idle rooms and rooms of users who are gone.
	// 保留期：闲置的房间与已不存在的用户的房间。
	idle, err := create(owner, 5)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := create(owner, 5)
	if err != nil {
		t.Fatal(err)
	}
	update(kept, func(s *collab.State) error {
		return s.Do(collab.Command{Type: collab.CommandMessage, Text: "hi"}, at.Add(48*time.Hour))
	})
	ghost := store.StudioOwner{TenantID: owner.TenantID, UserID: model.NewID(model.PrefixUser)}
	orphan, err := create(ghost, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateCollabRoom(ctx, ghost, orphan, func(s *collab.State) error {
		s.NewID = newID
		return s.Do(collab.Command{Type: collab.CommandMessage, Text: "hi"}, at.Add(48*time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ExpireCollabRooms(ctx, at.Add(24*time.Hour), at, at.Add(50*time.Hour)); err != nil || n != 2 {
		t.Errorf("ExpireCollabRooms = %d, %v, want 2", n, err)
	}
	if _, err := st.CollabRoom(ctx, owner, idle); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the idle room = %v, want ErrNotFound", err)
	}
	if _, err := st.CollabRoom(ctx, owner, kept); err != nil {
		t.Errorf("the active room = %v", err)
	}
}
