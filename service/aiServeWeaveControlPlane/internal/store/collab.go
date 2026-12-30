package store

import (
	"context"
	"time"

	"AIServeWeave/common/collab"
)

// CollabEventQuery selects part of a room's timeline, always returned oldest
// first. After and Before are exclusive event numbers; a zero Before has no
// upper bound. Newest keeps the last Limit matches rather than the first.
//
// CollabEventQuery 选择房间时间线的一段，返回时总是最旧的在前。After 与 Before 是不含端点
// 的事件编号；Before 为零表示没有上界。Newest 保留最后 Limit 条而不是最前 Limit 条。
type CollabEventQuery struct {
	After     int64
	Before    int64
	FilesOnly bool
	Newest    bool
	Limit     int
}

// CollabDue is a room with a turn that needs attention.
// CollabDue 是一个有回合需要处理的房间。
type CollabDue struct {
	RoomID   string
	TenantID string
	UserID   string
}

// CollabRooms persists collaboration rooms. What may happen to a room is
// decided by package collab; a store only loads a room whole, under its lock
// when it is to change, and writes back what changed. Methods taking an owner
// treat another owner's room, and a deleted one, as ErrNotFound.
//
// CollabRooms 持久化协作房间。房间可以发生什么由 collab 包决定；存储层只负责整体装载房间
// （要修改时持有其锁）并写回改动。带 owner 的方法把其他所有者的房间与已删除的房间都视为
// ErrNotFound。
type CollabRooms interface {
	// CreateCollabRoom inserts a new room unless its owner already has
	// maxPerUser rooms (ErrStudioLimit).
	//
	// CreateCollabRoom 插入新房间；所有者已有 maxPerUser 个房间时返回 ErrStudioLimit。
	CreateCollabRoom(ctx context.Context, s *collab.State, maxPerUser int) error
	// ListCollabRooms reads the owner's rooms, most recently updated first.
	// ListCollabRooms 读取所有者的房间，按最近更新倒序。
	ListCollabRooms(ctx context.Context, owner StudioOwner, limit int) ([]collab.Room, error)
	// CollabRoom reads the room's own row alone.
	// CollabRoom 只读取房间自己的行。
	CollabRoom(ctx context.Context, owner StudioOwner, id string) (collab.Room, error)
	// CollabState reads the room with its members, tasks and open turns.
	// CollabState 读取房间及其成员、任务与打开的回合。
	CollabState(ctx context.Context, owner StudioOwner, id string) (collab.State, error)
	// UpdateCollabRoom applies change to the room under its lock, in one
	// transaction, and returns the result. An error from change is returned
	// as it is and nothing is written.
	//
	// UpdateCollabRoom 在一个事务中持有房间的锁并应用 change，返回结果。change 返回的错误
	// 原样返回，且什么都不写入。
	UpdateCollabRoom(ctx context.Context, owner StudioOwner, id string, change func(*collab.State) error) (collab.State, error)
	// CollabTurn reads one turn of the room, ended or not.
	// CollabTurn 读取房间的一个回合，无论是否已结束。
	CollabTurn(ctx context.Context, owner StudioOwner, roomID, turnID string) (collab.Turn, error)
	// CollabEvents reads part of a room's timeline. The caller has already
	// checked who owns the room.
	//
	// CollabEvents 读取房间时间线的一段。调用方已确认房间归属。
	CollabEvents(ctx context.Context, roomID string, q CollabEventQuery) ([]collab.Event, error)
	// DueCollabRooms lists rooms with a turn due at now, the longest due
	// first: running turns whose lease passed, and queued turns whose user
	// and tenant have fewer than userMax and tenantMax turns running, and
	// whose member's node is one of places. With any places, members without
	// a node are included; a turn due since before unreached is included
	// wherever its member is.
	//
	// DueCollabRooms 列出在 now 时有回合到期的房间，到期最久的在前：租约已过的运行中回合，
	// 以及其用户与租户运行中的回合分别少于 userMax、tenantMax，且其成员的节点在 places 之中的
	// 排队回合。places 非空时也包含尚无节点的成员；早于 unreached 就已到期的回合不论成员在哪
	// 都包含在内。
	DueCollabRooms(ctx context.Context, now, unreached time.Time, places []collab.Placement, userMax, tenantMax, limit int) ([]CollabDue, error)
	// DeleteCollabRoom removes the room and hands its files to the pending
	// file cleanup. A room with workspaces on nodes keeps its row, status
	// deleted, until PurgeCollabRoom has been told they are gone.
	//
	// DeleteCollabRoom 删除房间，并把其文件交给 pending 文件清理。节点上仍有工作区的房间
	// 保留自己的行、状态为 deleted，直到 PurgeCollabRoom 得知工作区已清除。
	DeleteCollabRoom(ctx context.Context, owner StudioOwner, id string, now time.Time) error
	// DeletedCollabRooms lists deleted rooms with workspaces left to remove,
	// by id, after the given one.
	//
	// DeletedCollabRooms 按 id 列出给定 id 之后、仍有工作区待清除的已删除房间。
	DeletedCollabRooms(ctx context.Context, after string, limit int) ([]collab.Room, error)
	// PurgeCollabRoom records that the deleted room has no workspace at the
	// placement any more, and drops the row after the last one. A room
	// already gone is not an error.
	//
	// PurgeCollabRoom 记录已删除的房间在该位置不再有工作区，最后一个清除后删除该行。房间
	// 已不存在不算错误。
	PurgeCollabRoom(ctx context.Context, id string, at collab.Placement) error
	// ExpireCollabRooms deletes, as DeleteCollabRoom does, rooms not updated
	// since idle and rooms whose owner no longer exists, and forgets deleted
	// rooms not updated since abandon, whose nodes never came back. It
	// returns how many rooms were deleted.
	//
	// ExpireCollabRooms 按 DeleteCollabRoom 的方式删除自 idle 起未更新的房间与所有者已不
	// 存在的房间，并忘掉自 abandon 起未更新、节点再未回来的已删除房间。返回删除的房间数。
	ExpireCollabRooms(ctx context.Context, idle, abandon, now time.Time) (int64, error)
}
