// Package studioretention periodically deletes Studio data that has aged out
// or lost its owner: flow runs past Config.StudioRunRetention (30 days by
// default), conversations idle past Config.StudioConversationRetention (off
// by default), collaboration rooms idle past Config.StudioCollabRetention
// (30 days by default), and what belonged to users who were deleted.
// It copies responseturnretention's shape rather than abstracting over it,
// the same choice usageretention's doc comment explains.
//
// studioretention 包定时删除过期或失去所有者的 Studio 数据：超过
// Config.StudioRunRetention（默认 30 天）的编排运行、闲置超过
// Config.StudioConversationRetention（默认关闭）的对话、闲置超过
// Config.StudioCollabRetention（默认 30 天）的协作房间，以及已删除用户的数据。
// 它复制 responseturnretention 的形状而不是为之抽象，理由与 usageretention 的文档注释
// 所述相同。
package studioretention

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// Store is the persistence surface Studio retention needs.
//
// Store 是 Studio 保留期清理所需要的持久化接口。
type Store interface {
	store.StudioRetention
	store.CollabRooms
}

// abandonedRoom is how long a deleted collaboration room waits for the nodes
// holding its workspaces before it is forgotten.
//
// abandonedRoom 是已删除的协作房间等待保存其工作区的节点的最长时间，超过后不再记录它。
const abandonedRoom = 30 * 24 * time.Hour

// Config sets the retention windows. Runs and CollabRooms must be positive; a
// zero Conversations keeps conversations.
//
// Config 设置保留期。Runs 与 CollabRooms 必须为正；Conversations 为零时保留对话。
type Config struct {
	CollabRooms   time.Duration
	Runs          time.Duration
	Conversations time.Duration
}

// Retention periodically deletes aged-out and orphaned Studio data.
//
// Retention 定时删除过期与孤儿 Studio 数据。
type Retention struct {
	store  Store
	cfg    Config
	clock  runtime.Clock
	logger *slog.Logger
}

// New builds a Retention. A nil clock defaults to the system clock; a nil
// logger discards.
//
// New 构造一个 Retention。clock 为 nil 时使用系统时钟；logger 为 nil 时丢弃日志。
func New(store Store, cfg Config, clock runtime.Clock, logger *slog.Logger) *Retention {
	if clock == nil {
		clock = runtime.NewSystemClock()
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Retention{store: store, cfg: cfg, clock: clock, logger: logger}
}

// RunOnce runs every cleanup once. One failing does not stop the others;
// their errors are joined.
//
// RunOnce 把每项清理各执行一次。一项失败不影响其他项；错误合并返回。
func (r *Retention) RunOnce(ctx context.Context) error {
	now := r.clock.Now()
	var errs []error

	before := now.Add(-r.cfg.Runs)
	runs, err := r.store.DeleteStudioRunsBefore(ctx, before)
	if err != nil {
		errs = append(errs, err)
	}
	if runs > 0 {
		r.logger.Info("studio run retention cleanup", slog.Time("before", before), slog.Int64("runs_deleted", runs))
	}

	if r.cfg.Conversations > 0 {
		before := now.Add(-r.cfg.Conversations)
		conversations, err := r.store.DeleteStudioConversationsBefore(ctx, before)
		if err != nil {
			errs = append(errs, err)
		}
		if conversations > 0 {
			r.logger.Info("studio conversation retention cleanup", slog.Time("before", before), slog.Int64("conversations_deleted", conversations))
		}
	}

	rooms, err := r.store.ExpireCollabRooms(ctx, now.Add(-r.cfg.CollabRooms), now.Add(-abandonedRoom), now)
	if err != nil {
		errs = append(errs, err)
	}
	if rooms > 0 {
		r.logger.Info("collaboration room retention cleanup", slog.Int64("rooms_deleted", rooms))
	}

	orphans, err := r.store.DeleteOrphanStudioData(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	if orphans.Conversations > 0 || orphans.Flows > 0 || orphans.Generations > 0 {
		r.logger.Info("studio orphan cleanup", slog.Int64("conversations_deleted", orphans.Conversations), slog.Int64("flows_deleted", orphans.Flows), slog.Int64("generations_deleted", orphans.Generations))
	}
	return errors.Join(errs...)
}

// Run calls RunOnce once per interval until ctx is done.
//
// Run 每隔 interval 调用一次 RunOnce，直到 ctx 结束。
func (r *Retention) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.RunOnce(ctx); err != nil {
				r.logger.Error("studio retention cleanup failed", slog.Any("error", err))
			}
		}
	}
}
