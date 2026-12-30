package logic

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// Collaboration room limits. The running-turn limits are checked before a
// claim, not under a lock shared by rooms, so replicas claiming at the same
// instant may pass them by a few turns; quota and billing still apply to
// every turn.
//
// 协作房间的上限。运行中回合的上限在认领前检查，并没有跨房间的锁，因此同一时刻认领的多个
// 副本可能略微超出；每个回合仍受配额与计费约束。
const (
	MaxCollabRoomsPerUser          = 100
	MaxCollabRunningTurnsPerUser   = 8
	MaxCollabRunningTurnsPerTenant = 20
	MaxCollabEventPage             = 500
	// maxCollabFiles bounds the file events read for one turn; the newest
	// are kept.
	// maxCollabFiles 限制一个回合读取的文件事件数，保留最新的。
	maxCollabFiles = 1000
	// collabClaimTries is how many due rooms one claim looks at.
	// collabClaimTries 是一次认领所查看的到期房间数。
	collabClaimTries = 16
	// collabDeletedPage is how many deleted rooms one listing returns.
	// collabDeletedPage 是一次列出的已删除房间数。
	collabDeletedPage = 100
)

// translateCollab keeps the rules' own refusals and maps the store's.
// translateCollab 保留规则自己的拒绝，并映射存储层的错误。
func translateCollab(err error) error {
	switch {
	case errors.Is(err, collab.ErrInvalid):
		return ErrInvalidInput
	case errors.Is(err, collab.ErrNotFound):
		return ErrNotFound
	}
	return translate(err)
}

func validCollab(owner store.StudioOwner, roomID string) bool {
	return validStudioOwner(owner) && validStudioID(roomID, collab.PrefixRoom)
}

func newTurnID() string { return model.NewID(collab.PrefixTurn) }

// CreateCollabRoom opens a room.
// CreateCollabRoom 开设一个房间。
func (s *Service) CreateCollabRoom(ctx context.Context, owner store.StudioOwner, c collab.Create) (collab.State, error) {
	if !validStudioOwner(owner) {
		return collab.State{}, ErrInvalidInput
	}
	st, err := collab.New(model.NewID(collab.PrefixRoom), owner.TenantID, owner.UserID, c, newTurnID, s.now())
	if err != nil {
		return collab.State{}, translateCollab(err)
	}
	if err := s.store.CreateCollabRoom(ctx, st, MaxCollabRoomsPerUser); err != nil {
		return collab.State{}, translateCollab(err)
	}
	return *st, nil
}

// now is the clock at the precision both databases keep.
// now 是两种数据库都能保存的精度下的当前时间。
func (s *Service) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// ListCollabRooms lists the owner's rooms, most recently updated first.
// ListCollabRooms 列出所有者的房间，按最近更新倒序。
func (s *Service) ListCollabRooms(ctx context.Context, owner store.StudioOwner) ([]collab.Room, error) {
	if !validStudioOwner(owner) {
		return nil, ErrInvalidInput
	}
	rooms, err := s.store.ListCollabRooms(ctx, owner, MaxCollabRoomsPerUser)
	return rooms, translateCollab(err)
}

// GetCollabRoom reads a room with its members, tasks and open turns.
// GetCollabRoom 读取房间及其成员、任务与打开的回合。
func (s *Service) GetCollabRoom(ctx context.Context, owner store.StudioOwner, id string) (collab.State, error) {
	if !validCollab(owner, id) {
		return collab.State{}, ErrInvalidInput
	}
	st, err := s.store.CollabState(ctx, owner, id)
	return st, translateCollab(err)
}

// CollabTimeline reads part of a room's events: those after after, or the
// newest ones before before when after is negative.
//
// CollabTimeline 读取房间的一段事件：after 之后的事件；after 为负时是 before 之前最新的
// 事件。
func (s *Service) CollabTimeline(ctx context.Context, owner store.StudioOwner, id string, after, before int64, limit int) (collab.Timeline, error) {
	if !validCollab(owner, id) || before < 0 || limit < 0 || limit > MaxCollabEventPage {
		return collab.Timeline{}, ErrInvalidInput
	}
	if limit == 0 {
		limit = MaxCollabEventPage
	}
	room, err := s.store.CollabRoom(ctx, owner, id)
	if err != nil {
		return collab.Timeline{}, translateCollab(err)
	}
	out := collab.Timeline{Version: room.Version, Seq: room.Seq, Events: []collab.Event{}}
	if after >= room.Seq {
		return out, nil
	}
	// Events written since the room was read wait for the next call, so
	// Version is never older than what is shown with it.
	// 读取房间之后写入的事件留给下一次调用，因此 Version 不会比一同展示的内容更旧。
	q := store.CollabEventQuery{After: max(after, 0), Before: room.Seq + 1, Newest: after < 0, Limit: limit}
	if before > 0 {
		q.Before = min(q.Before, before)
	}
	out.Events, err = s.store.CollabEvents(ctx, id, q)
	return out, translateCollab(err)
}

// CommandCollabRoom carries out the user's command.
// CommandCollabRoom 执行用户的命令。
func (s *Service) CommandCollabRoom(ctx context.Context, owner store.StudioOwner, id string, c collab.Command) (collab.State, error) {
	if !validCollab(owner, id) {
		return collab.State{}, ErrInvalidInput
	}
	st, err := s.store.UpdateCollabRoom(ctx, owner, id, func(st *collab.State) error {
		st.NewID = newTurnID
		return st.Do(c, s.now())
	})
	return st, translateCollab(err)
}

// DeleteCollabRoom deletes the room.
// DeleteCollabRoom 删除房间。
func (s *Service) DeleteCollabRoom(ctx context.Context, owner store.StudioOwner, id string) error {
	if !validCollab(owner, id) {
		return ErrInvalidInput
	}
	return translateCollab(s.store.DeleteCollabRoom(ctx, owner, id, s.now()))
}

// CollabClaim is a claimed turn and what its tenant may consume, checked at
// the moment of the claim: a turn has no request whose credential could carry
// it.
//
// CollabClaim 是一个已认领的回合，以及认领时刻校验过的其租户能消费的范围：回合没有可以携带
// 它的请求凭据。
type CollabClaim struct {
	Assignment   collab.Assignment
	Verification Verification
	UserID       string
}

// ClaimCollabTurn gives replica one due turn, or none (nil). On its way it
// ends the turns whose replica went away, and pauses the rooms of a user who
// may no longer run anything. places are the runtimes replica reaches.
//
// ClaimCollabTurn 交给 replica 一个到期的回合，没有时返回 nil。途中会结束失去副本的回合，
// 并暂停已不能运行任何内容的用户的房间。places 是 replica 能到达的运行时。
func (s *Service) ClaimCollabTurn(ctx context.Context, replica string, lease time.Duration, places []collab.Placement) (*CollabClaim, error) {
	reachable := map[collab.Placement]bool{{}: len(places) > 0}
	for _, p := range places {
		if p.NodeID == "" || p.RuntimeID == "" || !fitsColumn(p.NodeID, 128) || !fitsColumn(p.RuntimeID, 128) {
			return nil, ErrInvalidInput
		}
		reachable[p] = true
	}
	if !validCollabLease(replica, lease) || len(places) > collab.MaxClaimPlaces {
		return nil, ErrInvalidInput
	}
	due, err := s.store.DueCollabRooms(ctx, s.now(), s.now().Add(-collab.UnreachedAfter), places, MaxCollabRunningTurnsPerUser, MaxCollabRunningTurnsPerTenant, collabClaimTries)
	if err != nil {
		return nil, translate(err)
	}
	for _, d := range due {
		owner := store.StudioOwner{TenantID: d.TenantID, UserID: d.UserID}
		verification, pause, err := s.collabAccess(ctx, owner)
		if err != nil {
			return nil, err
		}
		var turn collab.Turn
		claimed := false
		st, err := s.store.UpdateCollabRoom(ctx, owner, d.RoomID, func(st *collab.State) error {
			st.NewID, claimed = newTurnID, false
			now := s.now()
			st.Expire(now)
			if pause != "" {
				st.Pause(pause, now)
				return nil
			}
			var err error
			if turn, err = st.Claim(replica, lease, func(at collab.Placement) bool { return reachable[at] }, now); err == nil {
				claimed = true
			} else if !errors.Is(err, collab.ErrNotFound) && !errors.Is(err, collab.ErrState) {
				return err
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, translateCollab(err)
		}
		if !claimed {
			continue
		}
		out := &CollabClaim{Verification: verification, UserID: d.UserID, Assignment: collab.Assignment{State: st, Turn: turn}}
		q := store.CollabEventQuery{After: turn.FromSeq, Before: st.Room.Seq + 1, Newest: true, Limit: collab.MaxPromptEvents}
		// The turn is claimed whatever happens below: a failed read leaves
		// it to its lease, unstarted, and it is queued again.
		// 无论下面发生什么，回合都已被认领：读取失败时它未开始，等租约过期后重新排队。
		if out.Assignment.Events, err = s.store.CollabEvents(ctx, st.Room.ID, q); err != nil {
			return nil, translate(err)
		}
		q.FilesOnly, q.Limit = true, maxCollabFiles
		if out.Assignment.Files, err = s.store.CollabEvents(ctx, st.Room.ID, q); err != nil {
			return nil, translate(err)
		}
		return out, nil
	}
	return nil, nil
}

func validCollabLease(replica string, lease time.Duration) bool {
	return replica != "" && len(replica) <= maxStudioReplicaBytes && validLease(lease)
}

// collabAccess decides whether owner may run a turn now, or why the room must
// pause.
//
// collabAccess 判断 owner 此刻能否运行回合，或房间须因何暂停。
func (s *Service) collabAccess(ctx context.Context, owner store.StudioOwner) (Verification, string, error) {
	user, err := s.store.GetUser(ctx, owner.TenantID, owner.UserID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return Verification{}, "", translate(err)
	}
	if err != nil || user.Status != model.StatusActive {
		return Verification{}, collab.ReasonAccess, nil
	}
	v, err := s.VerifyTenant(ctx, owner.TenantID)
	switch {
	case errors.Is(err, ErrNotFound):
		return Verification{}, collab.ReasonAccess, nil
	case err != nil:
		return Verification{}, "", err
	case v.BillingBlocked:
		return Verification{}, collab.ReasonBalance, nil
	}
	return v, "", nil
}

// RenewCollabTurn extends a held turn's lease.
// RenewCollabTurn 延长所持回合的租约。
func (s *Service) RenewCollabTurn(ctx context.Context, owner store.StudioOwner, roomID, turnID string, r collab.TurnRequest) (collab.TurnReply, error) {
	lease := time.Duration(r.LeaseSeconds) * time.Second
	if !validCollab(owner, roomID) || !validCollabLease(r.Replica, lease) || (r.NodeID == "") != (r.RuntimeID == "") || !fitsColumn(r.NodeID, 128) || !fitsColumn(r.RuntimeID, 128) {
		return collab.TurnReply{}, ErrInvalidInput
	}
	out := collab.TurnReply{Status: collab.TurnRunning}
	_, err := s.store.UpdateCollabRoom(ctx, owner, roomID, func(st *collab.State) (err error) {
		st.NewID = newTurnID
		out.Cancel, err = st.Renew(turnID, r.Replica, collab.Placement{NodeID: r.NodeID, RuntimeID: r.RuntimeID}, r.Started, lease, s.now())
		return err
	})
	return out, translateCollab(err)
}

// ReleaseCollabTurn puts back a turn that never ran.
// ReleaseCollabTurn 放回一个从未运行的回合。
func (s *Service) ReleaseCollabTurn(ctx context.Context, owner store.StudioOwner, roomID, turnID string, r collab.TurnRequest) (collab.TurnReply, error) {
	if !validCollab(owner, roomID) || r.Code == "" || !fitsColumn(r.Code, 64) {
		return collab.TurnReply{}, ErrInvalidInput
	}
	_, err := s.store.UpdateCollabRoom(ctx, owner, roomID, func(st *collab.State) error {
		st.NewID = newTurnID
		return st.Release(turnID, r.Replica, r.Code, r.Counted, s.now())
	})
	return collab.TurnReply{Status: collab.TurnQueued}, translateCollab(err)
}

// FinishCollabTurn applies a turn's outcome. Repeating it after the turn
// ended changes nothing and reports how it ended, which differs from the
// outcome when the lease had lapsed first.
//
// FinishCollabTurn 使回合的结果生效。回合结束后重复提交不会改变任何内容，只报告它如何结束；
// 若租约先行过期，则与提交的结果不同。
func (s *Service) FinishCollabTurn(ctx context.Context, owner store.StudioOwner, roomID, turnID string, r collab.TurnRequest) (collab.TurnReply, error) {
	if !validCollab(owner, roomID) || r.Outcome == nil || !validActionFiles(r.Outcome.Actions) {
		return collab.TurnReply{}, ErrInvalidInput
	}
	_, err := s.store.UpdateCollabRoom(ctx, owner, roomID, func(st *collab.State) error {
		st.NewID = newTurnID
		return st.Finish(turnID, r.Replica, *r.Outcome, s.now())
	})
	if errors.Is(err, collab.ErrTurnLost) {
		if t, getErr := s.store.CollabTurn(ctx, owner, roomID, turnID); getErr == nil && t.FinishedAt != nil && t.ReplicaID == r.Replica {
			return collab.TurnReply{Status: t.Status}, nil
		}
	}
	return collab.TurnReply{Status: r.Outcome.Status}, translateCollab(err)
}

// validActionFiles checks that every attached file is one the Gateway stored:
// an outbox name that slipped through would point at nothing.
//
// validActionFiles 检查每个附带文件都是 Gateway 已存储的：漏过来的发件目录名不指向任何内容。
func validActionFiles(actions []collab.Action) bool {
	return !slices.ContainsFunc(actions, func(a collab.Action) bool {
		return a.File != nil && !strings.HasPrefix(a.File.ID, collab.PrefixFile)
	})
}

// DeletedCollabRooms lists deleted rooms whose workspaces are to be removed.
// DeletedCollabRooms 列出工作区待清除的已删除房间。
func (s *Service) DeletedCollabRooms(ctx context.Context, after string) ([]collab.Room, error) {
	rooms, err := s.store.DeletedCollabRooms(ctx, after, collabDeletedPage)
	return rooms, translateCollab(err)
}

// PurgeCollabRoom records that a deleted room's workspaces at one place are
// gone.
//
// PurgeCollabRoom 记录已删除房间在某处的工作区已清除。
func (s *Service) PurgeCollabRoom(ctx context.Context, id string, at collab.Placement) error {
	if !validStudioID(id, collab.PrefixRoom) || at.NodeID == "" || at.RuntimeID == "" {
		return ErrInvalidInput
	}
	return translateCollab(s.store.PurgeCollabRoom(ctx, id, at))
}
