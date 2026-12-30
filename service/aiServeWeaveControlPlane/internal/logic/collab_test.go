package logic_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
)

func newCollabService(t *testing.T) (*logic.Service, *memstore.Store, *fakeClock, store.StudioOwner) {
	t.Helper()
	st, clock := memstore.New(), newFakeClock()
	o := store.StudioOwner{TenantID: model.NewID(model.PrefixTenant), UserID: model.NewID(model.PrefixUser)}
	if err := st.CreateTenant(t.Context(), &model.Tenant{ID: o.TenantID, Name: "t", Status: model.StatusActive, MaxConcurrent: 7}); err != nil {
		t.Fatal(err)
	}
	// A second owner, so the first may be deleted.
	// 第二个所有者，使第一个可以被删除。
	if err := st.CreateUser(t.Context(), &model.User{ID: model.NewID(model.PrefixUser), TenantID: o.TenantID, Email: "b@example.test", Role: model.RoleOwner, Status: model.StatusActive}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateUser(t.Context(), &model.User{ID: o.UserID, TenantID: o.TenantID, Email: "a@example.test", Role: model.RoleOwner, Status: model.StatusActive}); err != nil {
		t.Fatal(err)
	}
	return logic.New(st, clock), st, clock, o
}

var collabPlaces = []collab.Placement{{NodeID: "n", RuntimeID: "r"}}

var collabRoom = collab.Create{Name: "计算器", Goal: "写一个计算器", Members: []collab.NewMember{{Name: "dev", Model: "m"}, {Name: "qa", Model: "m"}}}

// A claim hands over the room, what the member has not seen and what the
// tenant may consume; a repeated finish is answered, not applied again.
//
// 认领交出房间、成员未看过的内容与租户能消费的范围；重复的结束请求得到答复而不会再次生效。
func TestCollabTurnClaimAndFinish(t *testing.T) {
	s, _, _, o := newCollabService(t)
	ctx := t.Context()
	room, err := s.CreateCollabRoom(ctx, o, collabRoom)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimCollabTurn(ctx, "gw-1", time.Minute, collabPlaces)
	if err != nil || claim == nil {
		t.Fatalf("ClaimCollabTurn = %v, %v", claim, err)
	}
	if a := claim.Assignment; claim.UserID != o.UserID || claim.Verification.TenantID != o.TenantID || claim.Verification.Limits.MaxConcurrent != 7 ||
		a.Turn.Member != "dev" || len(a.Events) != 1 || a.Events[0].Text != collabRoom.Goal {
		t.Fatalf("claim = %+v", claim)
	}
	if again, err := s.ClaimCollabTurn(ctx, "gw-2", time.Minute, collabPlaces); err != nil || again != nil {
		t.Fatalf("a second claim = %v, %v, want none", again, err)
	}
	id, turn := room.Room.ID, claim.Assignment.Turn.ID
	if _, err := s.RenewCollabTurn(ctx, o, id, turn, collab.TurnRequest{Replica: "gw-2", LeaseSeconds: 60}); !errors.Is(err, collab.ErrTurnLost) {
		t.Errorf("another replica's renewal = %v, want ErrTurnLost", err)
	}
	stray := collab.Outcome{Status: collab.TurnSucceeded, Actions: []collab.Action{{Type: collab.ActionAttach, File: &collab.File{ID: "outbox-1", Name: "a", Kind: collab.FileAttachment, SHA256: strings.Repeat("0", 64)}}}}
	if _, err := s.FinishCollabTurn(ctx, o, id, turn, collab.TurnRequest{Replica: "gw-1", Outcome: &stray}); !errors.Is(err, logic.ErrInvalidInput) {
		t.Errorf("a file the Gateway never stored = %v, want ErrInvalidInput", err)
	}
	done := collab.TurnRequest{Replica: "gw-1", Outcome: &collab.Outcome{Status: collab.TurnSucceeded, PromptTokens: 10, Actions: []collab.Action{{Type: collab.ActionSend, To: "qa", Text: "请测试"}}}}
	for range 2 {
		if r, err := s.FinishCollabTurn(ctx, o, id, turn, done); err != nil || r.Status != collab.TurnSucceeded {
			t.Fatalf("FinishCollabTurn = %+v, %v", r, err)
		}
	}
	got, err := s.GetCollabRoom(ctx, o, id)
	if err != nil || got.Room.TokensUsed != 10 || len(got.Turns) != 1 || got.Turns[0].Member != "qa" {
		t.Fatalf("after finishing twice: %+v, %v", got, err)
	}

	line, err := s.CollabTimeline(ctx, o, id, 1, 0, 0)
	if err != nil || line.Version != got.Room.Version || len(line.Events) != int(line.Seq)-1 {
		t.Errorf("CollabTimeline = %+v, %v", line, err)
	}
	if line, err = s.CollabTimeline(ctx, o, id, line.Seq, 0, 0); err != nil || len(line.Events) != 0 {
		t.Errorf("a caught-up CollabTimeline = %+v, %v", line, err)
	}
	if line, err = s.CollabTimeline(ctx, o, id, -1, 0, 1); err != nil || len(line.Events) != 1 || line.Events[0].Seq != line.Seq {
		t.Errorf("the newest event = %+v, %v", line, err)
	}
}

// A turn whose replica went away: started ones are not run again, others are.
// 副本消失的回合：已开始的不再运行，其余的会重新运行。
func TestCollabTurnTakenOver(t *testing.T) {
	for _, started := range []bool{false, true} {
		s, _, clock, o := newCollabService(t)
		ctx := t.Context()
		room, err := s.CreateCollabRoom(ctx, o, collabRoom)
		if err != nil {
			t.Fatal(err)
		}
		first, err := s.ClaimCollabTurn(ctx, "gw-1", time.Minute, collabPlaces)
		if err != nil || first == nil {
			t.Fatal(first, err)
		}
		if _, err := s.RenewCollabTurn(ctx, o, room.Room.ID, first.Assignment.Turn.ID, collab.TurnRequest{Replica: "gw-1", LeaseSeconds: 60, NodeID: "n", RuntimeID: "r", Started: started}); err != nil {
			t.Fatal(err)
		}
		clock.Advance(2 * time.Minute)
		second, err := s.ClaimCollabTurn(ctx, "gw-2", time.Minute, collabPlaces)
		if err != nil || (second == nil) != started {
			t.Fatalf("started=%v: the other replica's claim = %v, %v", started, second, err)
		}
		r, err := s.FinishCollabTurn(ctx, o, room.Room.ID, first.Assignment.Turn.ID, collab.TurnRequest{Replica: "gw-1", Outcome: &collab.Outcome{Status: collab.TurnSucceeded}})
		if started && (err != nil || r.Status != collab.TurnInterrupted) || !started && !errors.Is(err, collab.ErrTurnLost) {
			t.Errorf("started=%v: the late finish = %+v, %v", started, r, err)
		}
	}
}

// A tenant or user that may run nothing pauses the room at the next claim.
// 不能再运行任何内容的租户或用户，其房间在下次认领时暂停。
func TestCollabRoomPausesWithoutAccess(t *testing.T) {
	s, st, _, o := newCollabService(t)
	ctx := t.Context()
	room, err := s.CreateCollabRoom(ctx, o, collabRoom)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, o.TenantID, o.UserID, time.Now(), model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	if claim, err := s.ClaimCollabTurn(ctx, "gw-1", time.Minute, collabPlaces); err != nil || claim != nil {
		t.Fatalf("claim for a deleted user = %v, %v", claim, err)
	}
	got, err := s.GetCollabRoom(ctx, o, room.Room.ID)
	if err != nil || got.Room.Status != collab.RoomPaused || got.Room.Reason != collab.ReasonAccess {
		t.Errorf("room = %+v, %v, want paused for access", got.Room, err)
	}
}
