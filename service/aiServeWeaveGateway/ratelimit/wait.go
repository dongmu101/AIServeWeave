package ratelimit

import (
	"context"
	"errors"
	"sync"
	"time"

	"AIServeWeave/common/quota"
	"AIServeWeave/common/runtime"
)

const (
	DefaultTenantWait    = 10 * time.Second
	DefaultTenantWaiters = 8
	maxReplicaWaiters    = 128
	remoteReleasePoll    = 250 * time.Millisecond
)

// WithConcurrencyWait retries only a full tenant's concurrency check. The
// underlying limiter remains the sole authority across Gateway replicas.
// 只在租户并发满时短暂排队。跨副本准入仍由原限流器原子判定。
func WithConcurrencyWait(base Limiter, wait time.Duration, perTenant int) Limiter {
	if wait <= 0 || perTenant <= 0 {
		return base
	}
	return &waitingLimiter{base: base, wait: wait, perTenant: perTenant, lanes: make(map[string]*tenantLane)}
}

type waitingLimiter struct {
	base      Limiter
	wait      time.Duration
	perTenant int
	mu        sync.Mutex
	lanes     map[string]*tenantLane
	total     int
}

type tenantLane struct {
	waiters  int
	head     chan struct{}
	released chan struct{}
}

func (l *waitingLimiter) join(tenant string) *tenantLane {
	l.mu.Lock()
	defer l.mu.Unlock()
	lane := l.lanes[tenant]
	if l.total >= maxReplicaWaiters || (lane != nil && lane.waiters >= l.perTenant) {
		return nil
	}
	if lane == nil {
		lane = &tenantLane{head: make(chan struct{}, 1), released: make(chan struct{}, 1)}
		l.lanes[tenant] = lane
	}
	l.total++
	lane.waiters++
	return lane
}

func (l *waitingLimiter) leave(tenant string, lane *tenantLane) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	lane.waiters--
	if lane.waiters == 0 {
		delete(l.lanes, tenant)
	}
}

func concurrencyFull(err error) bool {
	var rejected *RejectedError
	return errors.As(err, &rejected) && rejected.Reason == ReasonConcurrency
}

func (l *waitingLimiter) Acquire(ctx context.Context, tenant string, limits quota.Limits) (Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lease, err := l.base.Acquire(ctx, tenant, limits)
	if concurrencyFull(err) {
		lease, err = l.await(ctx, tenant, limits, err)
	}
	if err != nil || limits.MaxConcurrent <= 0 {
		return lease, err
	}
	return &notifyingLease{Lease: lease, owner: l, tenant: tenant}, nil
}

func (l *waitingLimiter) await(ctx context.Context, tenant string, limits quota.Limits, full error) (Lease, error) {
	lane := l.join(tenant)
	if lane == nil {
		return nil, full
	}
	defer l.leave(tenant, lane)
	start := time.Now()
	defer func() { runtime.RecordRequestTiming(ctx, runtime.RequestTiming{QueueWait: time.Since(start)}) }()
	waitCtx, cancel := context.WithTimeout(ctx, l.wait)
	defer cancel()

	// Only the head retries. A local release wakes it immediately, a release
	// on another replica is discovered by polling the shared quota.
	// 只有队首重试。本副本归还名额时立即唤醒，其他副本释放的名额由轮询发现。
	select {
	case lane.head <- struct{}{}:
		defer func() { <-lane.head }()
	case <-waitCtx.Done():
		return nil, waitError(ctx, full)
	}
	tick := time.NewTicker(remoteReleasePoll)
	defer tick.Stop()
	for waitCtx.Err() == nil {
		lease, err := l.base.Acquire(waitCtx, tenant, limits)
		if waitCtx.Err() != nil {
			if lease != nil {
				lease.Release(context.WithoutCancel(ctx), 0)
			}
			break
		}
		if !concurrencyFull(err) {
			return lease, err
		}
		select {
		case <-waitCtx.Done():
		case <-lane.released:
		case <-tick.C:
		}
	}
	return nil, waitError(ctx, full)
}

func waitError(ctx context.Context, full error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return full
}

type notifyingLease struct {
	Lease
	owner  *waitingLimiter
	tenant string
}

func (l *notifyingLease) Release(ctx context.Context, tokens int) {
	l.Lease.Release(ctx, tokens)
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	if lane := l.owner.lanes[l.tenant]; lane != nil {
		select {
		case lane.released <- struct{}{}:
		default:
		}
	}
}
