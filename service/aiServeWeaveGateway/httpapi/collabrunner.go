package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// Collaboration turn handling on this replica.
//
// 本副本上协作回合的处理参数。
const (
	// collabLease is the lease a turn is held under, renewed every
	// collabRenewEvery, which is also how soon a stop reaches a turn that
	// runs on another replica.
	// collabLease 是持有回合的租约，每 collabRenewEvery 续一次；这也是停止请求到达在其他
	// 副本上运行的回合所需的时间。
	collabLease      = 60 * time.Second
	collabRenewEvery = 10 * time.Second
	// collabPollEvery is how often an idle replica asks for work; a command
	// or a finished turn here asks at once.
	// collabPollEvery 是空闲副本请求工作的间隔；本副本上的命令或回合结束会立即请求。
	collabPollEvery     = 2 * time.Second
	collabClaimErrWait  = 10 * time.Second
	collabConcurrent    = 16
	collabTurnLimit     = 30 * time.Minute
	collabFilesLimit    = 10 * time.Minute // storing what the turn attached 保存回合附带的文件
	collabFinishRetry   = 2 * time.Second
	collabTryCandidates = 3
	collabSweepEvery    = time.Minute
	// collabSweepAfter leaves a deleted room's turns time to notice and stop,
	// so a workspace is not made again after it was removed.
	// collabSweepAfter 为已删除房间的回合留出察觉并停止的时间，使工作区不会在清除后又被
	// 创建。
	collabSweepAfter = 2 * time.Minute
)

var (
	errCollabCanceled = errors.New("collab: turn stopped by the user")
	errCollabLost     = errors.New("collab: turn no longer held by this replica")
	errCollabTimeout  = errors.New("collab: turn ran out of time")
)

// CollabClaim is a claimed turn and the identity it runs under: the room's
// owner, as the control plane verified them at the claim.
//
// CollabClaim 是已认领的回合及其运行身份：房间的所有者，由控制面在认领时校验。
type CollabClaim struct {
	Assignment collab.Assignment
	Identity   Identity
}

// StudioCollabStore keeps collaboration rooms and hands out their turns; the
// control plane client implements it. Besides the Studio storage errors it
// returns collab.ErrStale, collab.ErrState and collab.ErrTurnLost.
//
// StudioCollabStore 保存协作房间并分发其回合，由控制面客户端实现。除 Studio 存储错误外，还会
// 返回 collab.ErrStale、collab.ErrState 与 collab.ErrTurnLost。
type StudioCollabStore interface {
	CreateRoom(ctx context.Context, owner StudioOwner, room collab.Create) (collab.State, error)
	ListRooms(ctx context.Context, owner StudioOwner) ([]collab.Room, error)
	GetRoom(ctx context.Context, owner StudioOwner, id string) (collab.State, error)
	DeleteRoom(ctx context.Context, owner StudioOwner, id string) error
	// RoomEvents reads the events after after, oldest first, or with a
	// negative after the newest ones before before.
	// RoomEvents 读取 after 之后的事件，最旧的在前；after 为负时读取 before 之前最新的事件。
	RoomEvents(ctx context.Context, owner StudioOwner, id string, after, before int64, limit int) (collab.Timeline, error)
	CommandRoom(ctx context.Context, owner StudioOwner, id string, command collab.Command) (collab.State, error)
	// ClaimTurn returns nil when no turn is due.
	// ClaimTurn 在没有到期的回合时返回 nil。
	ClaimTurn(ctx context.Context, req collab.ClaimRequest) (*CollabClaim, error)
	// UpdateTurn does action, one of renew, release and finish.
	// UpdateTurn 执行 action：renew、release 或 finish。
	UpdateTurn(ctx context.Context, owner StudioOwner, roomID, turnID, action string, req collab.TurnRequest) (collab.TurnReply, error)
	DeletedRooms(ctx context.Context, after string) ([]collab.Room, error)
	PurgeRoom(ctx context.Context, id string, at collab.Placement) error
}

// collabRunner claims due turns of collaboration rooms and runs them on the
// nodes, and removes the workspaces of rooms that were deleted. Rooms live in
// the control plane, so any replica may run any turn whose node it reaches.
//
// collabRunner 认领协作房间中到期的回合并在节点上运行，同时清除已删除房间的工作区。房间保存在
// 控制面，因此任何副本都可以运行其节点可达的任何回合。
type collabRunner struct {
	h       *handlers
	store   StudioCollabStore
	replica string
	logger  *slog.Logger

	ctx    context.Context // ends when the replica shuts down 副本关闭时结束
	cancel context.CancelCauseFunc
	wake   chan struct{}
	slots  chan struct{}
	wg     sync.WaitGroup

	mu   sync.Mutex
	live map[string]*collabLive // by turn id
}

// collabLive is a turn running here, with what it has written so far.
// collabLive 是正在这里运行的回合，以及它目前写出的内容。
type collabLive struct {
	room, turn, member string

	mu     sync.Mutex
	text   strings.Builder
	cancel context.CancelCauseFunc
}

func (l *collabLive) write(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if left := collab.MaxTextBytes - l.text.Len(); left > 0 {
		l.text.WriteString(truncateUTF8(s, left))
	}
}

func (l *collabLive) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func newCollabRunner(h *handlers, store StudioCollabStore, replica string, logger *slog.Logger) *collabRunner {
	// A restarted process under the same name must not write to turns its
	// predecessor held.
	// 同名重启的进程不得写入其前任持有的回合。
	if replica == "" {
		replica = "gateway"
	}
	c := &collabRunner{h: h, store: store, replica: truncateUTF8(replica, 96) + "#" + idgen.New()[:12], logger: logger,
		wake: make(chan struct{}, 1), slots: make(chan struct{}, collabConcurrent), live: map[string]*collabLive{}}
	c.ctx, c.cancel = context.WithCancelCause(context.Background())
	return c
}

func (c *collabRunner) start() {
	c.wg.Add(2)
	go c.claims()
	go c.sweeps()
}

// close stops claiming, stops the turns running here and waits until each has
// told the control plane how it ended.
//
// close 停止认领，停止在此运行的回合，并等待每个回合把结束方式告知控制面。
func (c *collabRunner) close() {
	c.cancel(errStudioShutdown)
	c.wg.Wait()
}

// kick asks for work now rather than at the next poll.
// kick 立即请求工作，而不等下一次轮询。
func (c *collabRunner) kick() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// stopRoom stops the room's turns running here without waiting for the next
// renewal to say so.
//
// stopRoom 停止房间在此运行的回合，不必等下一次续租得知。
func (c *collabRunner) stopRoom(room string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.live {
		if l.room == room {
			l.cancel(errCollabCanceled)
		}
	}
}

// liveIn returns the room's turns running here.
// liveIn 返回房间在此运行的回合。
func (c *collabRunner) liveIn(room string) []*collabLive {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*collabLive
	for _, l := range c.live {
		if l.room == room {
			out = append(out, l)
		}
	}
	return out
}

func (c *collabRunner) claims() {
	defer c.wg.Done()
	for {
		select {
		case c.slots <- struct{}{}:
		case <-c.ctx.Done():
			return
		}
		claim, err := c.claim()
		if claim != nil {
			c.wg.Add(1)
			go func() {
				defer c.wg.Done()
				defer func() { <-c.slots; c.kick() }()
				c.runTurn(claim)
			}()
			continue
		}
		<-c.slots
		wait := collabPollEvery
		if err != nil && c.ctx.Err() == nil {
			c.logger.Warn("claiming a collaboration turn failed", slog.Any("error", err))
			wait = collabClaimErrWait
		}
		if !c.pause(wait, c.wake) {
			return
		}
	}
}

func (c *collabRunner) claim() (*CollabClaim, error) {
	req := collab.ClaimRequest{Replica: c.replica, LeaseSeconds: int(collabLease / time.Second), Places: []collab.Placement{}}
	for _, r := range c.h.sched.AgentRuntimes() {
		if at := (collab.Placement{NodeID: r.NodeID, RuntimeID: r.RuntimeID}); len(req.Places) < collab.MaxClaimPlaces {
			req.Places = append(req.Places, at)
		}
	}
	return c.store.ClaimTurn(c.ctx, req)
}

// pause waits for d or early, and reports false when the replica shuts down.
// pause 等待 d 或 early，副本关闭时返回 false。
func (c *collabRunner) pause(d time.Duration, early <-chan struct{}) bool {
	tick, stop := c.h.clock.NewTimer(d)
	defer stop()
	select {
	case <-tick:
	case <-early:
	case <-c.ctx.Done():
		return false
	}
	return true
}

// collabTurn is one claimed turn on its way through this replica.
// collabTurn 是在本副本上处理中的一个已认领回合。
type collabTurn struct {
	c     *collabRunner
	a     collab.Assignment
	owner StudioOwner
	live  *collabLive
	log   *slog.Logger
}

// collabEnd is what became of a turn: it is given back with a reason, or it
// has an outcome. files are what it stored, removed again when the outcome is
// not accepted.
//
// collabEnd 是回合的结局：连同原因交回，或有一个结果。files 是它存下的文件，结果未被接受时
// 再次删除。
type collabEnd struct {
	release string
	counted bool
	outcome collab.Outcome
	files   []collabStored
}

type collabStored struct {
	target  fileTarget
	id, key string
}

func (c *collabRunner) runTurn(claim *CollabClaim) {
	turn := claim.Assignment.Turn
	t := &collabTurn{c: c, a: claim.Assignment, owner: StudioOwner{TenantID: claim.Identity.TenantID, UserID: claim.Identity.UserID},
		log: c.logger.With(slog.String("room_id", turn.RoomID), slog.String("turn_id", turn.ID))}
	id := claim.Identity
	ctx := context.WithValue(context.Background(), identityKey{}, id)
	ctx = withSchedulingAccess(ctx, id.TenantID, id.Accounts, id.Models, id.Nodes)
	ctx = reqid.WithValue(ctx, reqid.New())
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(c.ctx, func() { cancel(errStudioShutdown) })()

	t.live = &collabLive{room: turn.RoomID, turn: turn.ID, member: turn.Member, cancel: cancel}
	c.mu.Lock()
	c.live[turn.ID] = t.live
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.live, turn.ID)
		c.mu.Unlock()
	}()

	stop, done := make(chan struct{}), make(chan struct{})
	go t.hold(cancel, stop, done)
	end := collabEnd{release: "rate_limited"}
	if err := c.h.withQuota(ctx, func(ctx context.Context) { end = t.run(ctx) }); err != nil && errors.Is(context.Cause(ctx), errStudioShutdown) {
		end.release = "shutdown"
	}
	if errors.Is(context.Cause(ctx), errCollabLost) {
		t.log.Warn("a collaboration turn was taken from this replica")
		c.h.metrics.StudioCollabTurn("lost")
		t.discard(end.files)
	} else {
		t.report(end)
	}
	close(stop)
	<-done
}

// update asks the control plane about this turn. The turn's own context is
// not used: how it ended must be said even though it was stopped.
//
// update 就此回合向控制面发出请求。不使用回合自己的 context：即使回合被停止，也必须说明它
// 如何结束。
func (t *collabTurn) update(action string, req collab.TurnRequest) (collab.TurnReply, error) {
	req.Replica = t.c.replica
	return t.c.store.UpdateTurn(context.Background(), t.owner, t.a.Turn.RoomID, t.a.Turn.ID, action, req)
}

func (t *collabTurn) renew(at collab.Placement, started bool) (collab.TurnReply, error) {
	return t.update("renew", collab.TurnRequest{LeaseSeconds: int(collabLease / time.Second), NodeID: at.NodeID, RuntimeID: at.RuntimeID, Started: started})
}

func collabGone(err error) bool {
	return errors.Is(err, collab.ErrTurnLost) || errors.Is(err, ErrStudioNotFound)
}

// hold renews the turn's lease until stop, and cancels the turn when the user
// asks for that or when it is no longer held here.
//
// hold 续租直到 stop；用户要求停止、或回合已不由本副本持有时，取消回合。
func (t *collabTurn) hold(cancel context.CancelCauseFunc, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	lastOK := t.c.h.clock.Now()
	for {
		tick, stopTimer := t.c.h.clock.NewTimer(collabRenewEvery)
		select {
		case <-stop:
			stopTimer()
			return
		case <-tick:
		}
		reply, err := t.renew(collab.Placement{}, false)
		switch now := t.c.h.clock.Now(); {
		case err == nil:
			lastOK = now
			if reply.Cancel {
				cancel(errCollabCanceled)
			}
		case collabGone(err):
			cancel(errCollabLost)
		default:
			t.log.Warn("a collaboration turn's lease was not renewed", slog.Any("error", err))
			if now.Sub(lastOK) >= collabLease {
				cancel(errCollabLost)
			}
		}
	}
}

// run finds the member's node, or one for a member that has none, and runs
// the turn there.
//
// run 找到成员的节点（尚无节点的成员则选一个），并在那里运行回合。
func (t *collabTurn) run(ctx context.Context) collabEnd {
	sched, m := t.c.h.sched, t.a.State.Member(t.a.Turn.Member)
	candidates := sched.AgentCandidates(ctx, m.Model)
	placed := m.NodeID != ""
	if placed {
		candidates = slices.DeleteFunc(candidates, func(c scheduler.Candidate) bool { return c.NodeID != m.NodeID || c.RuntimeID != m.RuntimeID })
	}
	if len(candidates) == 0 {
		return collabEnd{release: "no_capable_node", counted: true}
	}
	end := collabEnd{}
	for i, candidate := range candidates {
		if i == collabTryCandidates {
			break
		}
		end = t.runOn(ctx, candidate, m)
		// Only a turn that certainly never ran may go to another node.
		// 只有必然没有运行过的回合才能换到另一个节点。
		if end.release == "" || ctx.Err() != nil {
			break
		}
	}
	return end
}

func (t *collabTurn) runOn(ctx context.Context, candidate scheduler.Candidate, m *collab.Member) collabEnd {
	sched, turn := t.c.h.sched, t.a.Turn
	at := collab.Placement{NodeID: candidate.NodeID, RuntimeID: candidate.RuntimeID}
	if err := t.place(ctx, at, false); err != nil {
		return t.notRun(ctx, err)
	}
	for _, d := range t.a.Deliveries() {
		if err := t.deliver(ctx, candidate, d); err != nil {
			return t.notRun(ctx, err)
		}
	}
	system, prompt := t.a.Prompt()
	req := runtime.AgentRunRequest{RoomID: turn.RoomID, Member: m.Name, TurnID: turn.ID, Model: m.Model, System: system, Prompt: prompt, Code: m.Code}
	for _, o := range t.a.State.Members {
		req.Members = append(req.Members, o.Name)
	}
	for _, k := range t.a.State.Tasks {
		req.Tasks = append(req.Tasks, k.Number)
	}
	if err := t.place(ctx, at, true); err != nil {
		return t.notRun(ctx, err)
	}
	began := t.c.h.clock.Now()
	runCtx, cancel := context.WithTimeoutCause(ctx, collabTurnLimit, errCollabTimeout)
	defer cancel()
	stream, err := sched.RunAgent(runCtx, candidate, req)
	if err != nil {
		if scheduler.SubmitRetryable(err) || errors.Is(err, scheduler.ErrModelNotAllowed) || errors.Is(err, scheduler.ErrNodeNotAllowed) {
			return t.notRun(ctx, err)
		}
		return collabEnd{outcome: collabFailure(runCtx, err)}
	}
	outcome := collab.Outcome{RequestID: requestIDFrom(ctx)}
	var usage runtime.Usage
	finished := false
	for err == nil {
		var e runtime.AgentEvent
		if e, err = stream.Recv(); err != nil {
			break
		}
		t.live.write(e.Text)
		if e.Action != nil {
			outcome.Actions = append(outcome.Actions, *e.Action)
		}
		if e.Usage != nil {
			usage = *e.Usage
		}
		finished = finished || e.Done
	}
	_ = stream.Close()
	// What the turn used is charged however it ended.
	// 无论回合如何结束，其用量都会计费。
	t.c.h.recordUsageOn(ctx, candidate, usage, t.c.h.clock.Now().Sub(began), UsageEndpointCollab, m.Model)
	outcome.PromptTokens, outcome.CompletionTokens = int64(usage.PromptTokens), int64(usage.CompletionTokens)
	outcome.Text = t.live.String()
	if !finished {
		failure := collabFailure(runCtx, err)
		outcome.Status, outcome.ErrorCode, outcome.Actions = failure.Status, failure.ErrorCode, nil
		return collabEnd{outcome: outcome}
	}
	outcome.Status = collab.TurnSucceeded
	end := collabEnd{outcome: outcome}
	filesCtx, cancelFiles := context.WithTimeout(ctx, collabFilesLimit)
	defer cancelFiles()
	for i := range end.outcome.Actions {
		if a := &end.outcome.Actions[i]; a.Type == collab.ActionAttach && a.File != nil {
			stored, err := t.collect(filesCtx, candidate, m.Name, *a.File)
			if err != nil {
				// The room records the attachment as refused; the rest of the
				// turn stands.
				// 房间把该附件记为被拒绝；回合的其余部分照常生效。
				t.log.Warn("a file attached in a collaboration turn was not stored", slog.Any("error", err))
				a.File = nil
				continue
			}
			a.File.ID = stored.id
			end.files = append(end.files, stored)
		}
	}
	return end
}

// place tells the control plane where the turn is going, before the node is
// told anything, so a workspace is never made that nobody knows of.
//
// place 在通知节点之前告诉控制面回合将去往何处，因此不会出现无人知晓的工作区。
func (t *collabTurn) place(ctx context.Context, at collab.Placement, started bool) error {
	reply, err := t.renew(at, started)
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case collabGone(err):
		t.live.cancel(errCollabLost)
		return errCollabLost
	case err != nil:
		return err
	case reply.Cancel:
		t.live.cancel(errCollabCanceled)
		return errCollabCanceled
	}
	return nil
}

// notRun ends a turn that never reached its member. One the user stopped is
// over all the same: releasing it says so.
//
// notRun 结束一个从未到达其成员的回合。被用户停止的回合同样到此为止：交回即表明这一点。
func (t *collabTurn) notRun(ctx context.Context, err error) collabEnd {
	var re *runtime.RuntimeError
	switch {
	case ctx.Err() != nil:
		return collabEnd{release: "stopped"}
	case errors.Is(err, scheduler.ErrModelNotAllowed), errors.Is(err, scheduler.ErrNodeNotAllowed):
		return collabEnd{outcome: collab.Outcome{Status: collab.TurnFailed, ErrorCode: "model_not_allowed"}}
	case errors.As(err, &re):
		busy := re.Code == runtime.ErrorBackpressure || re.Code == runtime.ErrorRateLimited
		return collabEnd{release: truncateUTF8(string(re.Code), 64), counted: !busy}
	}
	t.log.Warn("a collaboration turn could not start", slog.Any("error", err))
	return collabEnd{release: "not_started", counted: true}
}

// collabFailure says how a turn that began and did not complete ended. One
// whose fate the node can no longer tell is interrupted rather than failed.
//
// collabFailure 说明已开始但未完成的回合如何结束。节点已无法说明其下场的回合记为中断，而不是
// 失败。
func collabFailure(ctx context.Context, err error) collab.Outcome {
	cause := context.Cause(ctx)
	var re *runtime.RuntimeError
	switch {
	case errors.Is(cause, errCollabCanceled):
		return collab.Outcome{Status: collab.TurnCanceled, ErrorCode: "canceled"}
	case errors.Is(cause, errStudioShutdown):
		return collab.Outcome{Status: collab.TurnInterrupted, ErrorCode: "interrupted"}
	case errors.Is(cause, errCollabTimeout):
		return collab.Outcome{Status: collab.TurnFailed, ErrorCode: "turn_timeout"}
	case errors.As(err, &re):
		switch re.Code {
		case runtime.ErrorResponseTooLarge:
			return collab.Outcome{Status: collab.TurnFailed, ErrorCode: "workspace_full"}
		case runtime.ErrorTimeout:
			return collab.Outcome{Status: collab.TurnFailed, ErrorCode: "turn_timeout"}
		case runtime.ErrorConnection, runtime.ErrorClosed:
			return collab.Outcome{Status: collab.TurnInterrupted, ErrorCode: "node_lost"}
		}
		return collab.Outcome{Status: collab.TurnFailed, ErrorCode: truncateUTF8(string(re.Code), 64)}
	}
	return collab.Outcome{Status: collab.TurnFailed, ErrorCode: "incomplete"}
}

// deliver puts one file of the room into the member's inbox. A file no longer
// stored, past its retention or replaced by a newer snapshot, is left out.
//
// deliver 把房间的一个文件放进成员的收件目录。已不在存储中的文件（超过保留期，或已被更新的
// 快照替换）会被略过。
func (t *collabTurn) deliver(ctx context.Context, candidate scheduler.Candidate, d collab.Delivery) error {
	turn := t.a.Turn
	key, ok := studioArtifactKey(t.owner.TenantID, turn.RoomID, d.File.ID)
	if !ok {
		return nil
	}
	body, _, err := t.c.h.files.open(ctx, t.owner.TenantID, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		t.log.Warn("a room's file is no longer stored; the member goes without it", slog.String("file_id", d.File.ID))
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading file %s: %w", d.File.ID, err)
	}
	defer body.Close()
	return t.c.h.sched.PutAgentFile(ctx, candidate, runtime.AgentFileRef{RoomID: turn.RoomID, Member: turn.Member, Name: d.Path, Size: d.File.Size, SHA256: d.File.SHA256}, body)
}

// collect stores a file the member attached, as it described it.
// collect 按成员的描述保存它附带的文件。
func (t *collabTurn) collect(ctx context.Context, candidate scheduler.Candidate, member string, f collab.File) (collabStored, error) {
	target, err := t.c.h.files.writer(ctx, t.owner.TenantID)
	if err != nil {
		return collabStored{}, err
	}
	if target.backend == nil {
		return collabStored{}, errors.New("no storage is configured")
	}
	file, err := t.c.h.sched.OpenAgentFile(ctx, candidate, runtime.AgentFileRef{RoomID: t.a.Turn.RoomID, Member: member, Name: f.ID, Size: f.Size, SHA256: f.SHA256})
	if err != nil {
		return collabStored{}, err
	}
	defer file.Body.Close()
	out := collabStored{target: target, id: collab.PrefixFile + idgen.New()}
	var ok bool
	if out.key, ok = studioArtifactKey(t.owner.TenantID, t.a.Turn.RoomID, out.id); !ok {
		return collabStored{}, errors.New("the file cannot be named in storage")
	}
	written, err := t.c.h.files.put(ctx, target, FileRecord{ID: out.id, TenantID: t.owner.TenantID, ObjectKey: out.key, BizType: fileBizCollabRoom, BizID: t.a.Turn.RoomID,
		Kind: f.Kind, Filename: f.Name, ContentType: "application/octet-stream"}, io.LimitReader(file.Body, collab.MaxFileBytes+1), -1)
	if err != nil {
		return collabStored{}, err
	}
	if written.size != f.Size || written.sha256Hex != f.SHA256 {
		t.discard([]collabStored{out})
		return collabStored{}, errors.New("the file is not the one described")
	}
	return out, nil
}

func (t *collabTurn) discard(files []collabStored) {
	for _, f := range files {
		t.c.h.files.remove(context.Background(), f.target, f.id, f.key)
	}
}

// report gives the turn back or finishes it, retrying until the control plane
// answers or the lease has surely lapsed.
//
// report 交回或结束回合，重试直到控制面答复，或租约必然已经失效。
func (t *collabTurn) report(end collabEnd) {
	action, req, label := "finish", collab.TurnRequest{Outcome: &end.outcome}, string(end.outcome.Status)
	if end.release != "" {
		action, req, label = "release", collab.TurnRequest{Code: end.release, Counted: end.counted}, "released"
	}
	clock := t.c.h.clock
	for deadline := clock.Now().Add(collabLease); ; {
		reply, err := t.update(action, req)
		switch {
		case err == nil:
			if action == "finish" && reply.Status != end.outcome.Status {
				t.log.Warn("a collaboration turn had already ended", slog.String("status", string(reply.Status)))
				t.discard(end.files)
			}
			t.c.h.metrics.StudioCollabTurn(label)
			return
		case collabGone(err):
			t.discard(end.files)
			t.c.h.metrics.StudioCollabTurn("lost")
			return
		case errors.Is(err, ErrStudioInvalid) && action == "finish" && end.outcome.Status == collab.TurnSucceeded:
			// What the member did cannot be recorded, so none of it counts.
			// 成员所做的无法记录，因此全部不算数。
			t.log.Error("a collaboration turn's result was refused", slog.Any("error", err))
			t.discard(end.files)
			end.files, end.outcome.Actions, end.outcome.Text = nil, nil, ""
			end.outcome.Status, end.outcome.ErrorCode, label = collab.TurnFailed, "invalid_result", string(collab.TurnFailed)
			continue
		}
		if clock.Now().After(deadline) {
			t.log.Error("a collaboration turn's end was not saved", slog.Any("error", err))
			t.discard(end.files)
			t.c.h.metrics.StudioCollabTurn("lost")
			return
		}
		tick, _ := clock.NewTimer(collabFinishRetry)
		<-tick
	}
}

func (c *collabRunner) sweeps() {
	defer c.wg.Done()
	for c.pause(collabSweepEvery, nil) {
		c.sweep()
	}
}

// sweep removes the workspaces of deleted rooms from the nodes this replica
// reaches. One that fails stays listed and is tried again.
//
// sweep 从本副本能到达的节点清除已删除房间的工作区。失败的仍在列表中，之后再试。
func (c *collabRunner) sweep() {
	for after := ""; c.ctx.Err() == nil; {
		rooms, err := c.store.DeletedRooms(c.ctx, after)
		if err != nil || len(rooms) == 0 {
			if err != nil && c.ctx.Err() == nil {
				c.logger.Warn("listing deleted collaboration rooms failed", slog.Any("error", err))
			}
			return
		}
		for _, room := range rooms {
			after = room.ID
			if c.h.clock.Now().Sub(room.UpdatedAt) < collabSweepAfter {
				continue
			}
			for _, at := range room.Placements {
				if c.h.sched.DeleteAgentWorkspaces(c.ctx, at.NodeID, at.RuntimeID, room.ID) != nil {
					continue
				}
				if err := c.store.PurgeRoom(c.ctx, room.ID, at); err != nil && c.ctx.Err() == nil {
					c.logger.Warn("recording a removed collaboration workspace failed", slog.String("room_id", room.ID), slog.Any("error", err))
				}
			}
		}
	}
}
