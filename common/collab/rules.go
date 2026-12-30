package collab

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// claimBackoff is how long a turn that could not start waits before it may be
// claimed again: 5s, 10s, 20s, up to a minute.
//
// claimBackoff 是未能开始的回合再次可被认领之前等待的时长：5 秒、10 秒、20 秒，至多一分钟。
func claimBackoff(attempts int) time.Duration {
	return min(5*time.Second<<min(attempts, 4), time.Minute)
}

// uncountedWait is how long a turn waits after a refusal that is nobody's
// fault, such as a busy node.
//
// uncountedWait 是回合在并非任何人过错的拒绝（例如节点繁忙）之后等待的时长。
const uncountedWait = 15 * time.Second

// settle decides what happens next after any change: it asks idle members to
// take unassigned work, one member per task and one task per member; tells
// assignees their work is ready; asks for a review once everything is done;
// queues the turns that are owed; and otherwise says why the room stopped.
//
// settle 在任何改动之后决定接下来发生什么：请空闲成员认领未指定的任务，每个任务只问一人、
// 每人只问一个；告知指定成员其任务已就绪；全部完成后请人复核；把欠下的回合排入队列；否则
// 说明房间为何停下。
func (s *State) settle(now time.Time) {
	r := &s.Room
	if r.Status != RoomActive {
		s.unqueue()
		return
	}
	switch {
	case r.TokensUsed >= r.TokenLimit:
		s.stop(RoomPaused, ReasonTokens, now)
		return
	case r.SilentTurns >= MaxSilentTurns:
		s.stop(RoomPaused, ReasonTurnLimit, now)
		return
	}
	s.offer(now)
	if s.quiet() {
		s.nudge(now)
		s.offer(now)
	}
	if s.quiet() && s.finishOrReview(now) {
		return
	}
	for i := range s.Members {
		m := &s.Members[i]
		if m.Wake == "" || m.Stall != "" || s.turnOf(m.Name) != nil {
			continue
		}
		s.Turns = append(s.Turns, Turn{ID: s.NewID(), RoomID: r.ID, TenantID: r.TenantID, UserID: r.UserID, Member: m.Name,
			Wake: m.Wake, Status: TurnQueued, DueAt: now, CreatedAt: now})
		m.Wake = ""
	}
}

// offer matches ready work to members that are free to take it.
// offer 把就绪的任务与有空的成员配对。
func (s *State) offer(now time.Time) {
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if t.Status != TaskOpen || t.Asked != "" || !s.ready(t) {
			continue
		}
		if t.Assignee != "" {
			// A stalled assignee is told once the user starts it again.
			// 停下的指定成员在用户让它重新开始之后才会被告知。
			if m := s.Member(t.Assignee); m != nil && m.Stall == "" {
				t.Asked = m.Name
				m.wake(WakeAssigned)
			}
			continue
		}
		left := false
		for j := range s.Members {
			m := &s.Members[j]
			if slices.Contains(t.Declined, m.Name) {
				continue
			}
			left = true
			if s.free(m) {
				t.Asked = m.Name
				m.wake(WakeOffer)
				break
			}
		}
		if !left {
			t.set(TaskBlocked, now)
			t.Block = BlockDeclined
			s.taskEvent(t, "", string(TaskBlocked), t.Block, "", now)
		}
	}
}

// free reports whether m can be asked to take a task: it has no turn, owes no
// one anything and holds no other work.
//
// free 报告能否请 m 认领任务：它没有回合、没有待办的唤醒，也没有占着其他任务。
func (s *State) free(m *Member) bool {
	return m.Stall == "" && !m.Asking && m.Wake == "" && s.turnOf(m.Name) == nil && !slices.ContainsFunc(s.Tasks, func(t Task) bool { return holds(&t, m.Name) })
}

// holds reports whether t is unfinished work in name's hands.
// holds 报告 t 是否是 name 手上未完成的任务。
func holds(t *Task, name string) bool {
	return t.Status == TaskDoing && t.Assignee == name || t.Status == TaskOpen && t.Asked == name
}

func (m *Member) wake(w Wake) {
	// The first reason stands: whatever else happened is in the unread events.
	// 保留第一个原因：其余发生的事都在未读事件里。
	if m.Wake == "" {
		m.Wake = w
	}
}

// quiet reports whether nothing is running and nobody is owed a turn.
// quiet 报告是否没有任何运行中的内容，也没有人等着得到回合。
func (s *State) quiet() bool {
	for i := range s.Turns {
		if s.Turns[i].open() {
			return false
		}
	}
	return !slices.ContainsFunc(s.Members, func(m Member) bool { return m.Wake != "" && m.Stall == "" })
}

// nudge gives a member that still holds work one more turn when the whole
// room has gone quiet, and blocks that work if the last such turn changed
// nothing.
//
// nudge 在整个房间都安静下来时，再给仍占着任务的成员一个回合；如果上一次这样的回合什么都
// 没改变，则阻塞这些任务。
func (s *State) nudge(now time.Time) {
	for i := range s.Members {
		m := &s.Members[i]
		if m.Stall != "" || m.Asking {
			continue
		}
		held := false
		for j := range s.Tasks {
			t := &s.Tasks[j]
			if !holds(t, m.Name) {
				continue
			}
			held = true
			if m.Nudged {
				s.block(t, m.Name, BlockNoProgress, now)
			}
		}
		if held && !m.Nudged {
			m.wake(WakeContinue)
		}
		m.Nudged = held && !m.Nudged
	}
}

func (s *State) block(t *Task, member, why string, now time.Time) {
	t.Assignee, t.Asked = member, ""
	t.set(TaskBlocked, now)
	t.Block = why
	s.taskEvent(t, "", string(TaskBlocked), why, "", now)
}

func (s *State) taskEvent(t *Task, from, detail, text, turn string, now time.Time) {
	s.event(Event{Kind: EventTask, From: from, To: t.Assignee, Task: t.Number, Detail: detail, Text: text, TurnID: turn}, now)
}

// finishOrReview settles a quiet room: it ends, is reviewed, or waits for the
// user. It reports whether the room stopped.
//
// finishOrReview 处理安静的房间：结束、复核，或等待用户。返回房间是否停下。
func (s *State) finishOrReview(now time.Time) bool {
	r := &s.Room
	if slices.ContainsFunc(s.Members, func(m Member) bool { return m.Asking }) {
		s.stop(RoomWaiting, ReasonQuestion, now)
		return true
	}
	// A stopped member holds the room up only while something depends on it:
	// once its tasks went to others, the rest can finish without it.
	// 停下的成员只有在仍被依赖时才会拖住房间：任务改派给别人后，其余部分可以照常完成。
	if slices.ContainsFunc(s.Members, func(m Member) bool {
		return m.Stall != "" && (len(s.Tasks) == 0 || r.Reviewer == m.Name && !r.Reviewed)
	}) {
		s.stop(RoomWaiting, ReasonBlocked, now)
		return true
	}
	if len(s.Tasks) == 0 {
		s.stop(RoomWaiting, ReasonIdle, now)
		return true
	}
	if slices.ContainsFunc(s.Tasks, func(t Task) bool { return t.Status != TaskDone }) {
		s.stop(RoomWaiting, ReasonBlocked, now)
		return true
	}
	if r.Reviewed {
		s.stop(RoomDone, "", now)
		return true
	}
	for i := range s.Members {
		if m := &s.Members[i]; m.Name != r.LastDoneBy && m.Stall == "" {
			r.Reviewer = m.Name
			m.wake(WakeReview)
			return false
		}
	}
	s.stop(RoomWaiting, ReasonBlocked, now)
	return true
}

func (s *State) stop(status RoomStatus, reason string, now time.Time) {
	s.Room.Status, s.Room.Reason = status, reason
	s.event(Event{Kind: EventRoom, Detail: string(status), Text: reason}, now)
	s.unqueue()
}

// unqueue takes back the turns nobody has claimed, keeping why they were owed.
// unqueue 收回尚未被认领的回合，保留欠下它们的原因。
func (s *State) unqueue() {
	s.Turns = slices.DeleteFunc(s.Turns, func(t Turn) bool {
		if t.Status != TurnQueued {
			return false
		}
		if m := s.Member(t.Member); m != nil {
			m.Wake = t.Wake
		}
		t.Status = "" // the row is removed
		s.Closed = append(s.Closed, t)
		return true
	})
}

func (s *State) touch(now time.Time) {
	s.Room.Version++
	s.Room.UpdatedAt = now
}

// UnreachedAfter is how long a due turn may wait for a replica that reaches
// its member's node before the wait counts as a failed start.
//
// UnreachedAfter 是到期的回合等待能够到其成员节点的副本的最长时间，超过后计为一次未能
// 开始。
const UnreachedAfter = time.Minute

// Claim gives replica a due turn until lease passes, returning it and what the
// member has not been shown yet: every event after FromSeq. reach reports
// whether replica can reach a member's node; the zero Placement stands for a
// member that has none yet. A turn no replica has reached for a while is put
// off, and after MaxStartAttempts such waits its member stops.
//
// Claim 把一个到期的回合交给 replica，直到 lease 过期；返回该回合，成员尚未看过的内容是
// FromSeq 之后的全部事件。reach 报告 replica 能否到达成员的节点；零值 Placement 表示尚无
// 节点的成员。一段时间内没有副本能到达的回合会被推迟，这样的等待达到 MaxStartAttempts 次
// 后其成员停下。
func (s *State) Claim(replica string, lease time.Duration, reach func(Placement) bool, now time.Time) (Turn, error) {
	if s.Room.Status != RoomActive {
		return Turn{}, ErrState
	}
	for i := 0; i < len(s.Turns); i++ {
		t := &s.Turns[i]
		if t.Status != TurnQueued || t.DueAt.After(now) {
			continue
		}
		m := s.Member(t.Member)
		if at := (Placement{NodeID: m.NodeID, RuntimeID: m.RuntimeID}); !reach(at) {
			if now.Sub(t.DueAt) < UnreachedAfter {
				continue
			}
			if t.Attempts++; t.Attempts >= MaxStartAttempts {
				_ = s.end(t, TurnFailed, "node_unavailable", now)
				i = -1
			} else {
				t.DueAt, t.ErrorCode = now.Add(claimBackoff(t.Attempts)), "node_unavailable"
			}
			continue
		}
		t.Status, t.ReplicaID, t.Started, t.Cancel, t.ErrorCode, t.DueAt = TurnRunning, replica, false, false, "", now.Add(lease)
		t.FromSeq, m.ReadSeq = m.ReadSeq, s.Room.Seq
		at := now
		t.StartedAt = &at
		s.touch(now)
		return *t, nil
	}
	return Turn{}, ErrNotFound
}

func (s *State) held(id, replica string) (*Turn, error) {
	t := s.Turn(id)
	if t == nil || t.Status != TurnRunning || t.ReplicaID != replica {
		return nil, ErrTurnLost
	}
	return t, nil
}

// Renew extends a turn's lease and records where it runs. started is set once,
// just before the node is told to run it. It reports whether the user has
// asked for the turn to stop.
//
// Renew 延长回合的租约，并记录其运行位置。started 只在通知节点运行之前设置一次。返回用户
// 是否已要求停止该回合。
func (s *State) Renew(id, replica string, at Placement, started bool, lease time.Duration, now time.Time) (bool, error) {
	t, err := s.held(id, replica)
	if err != nil {
		return false, err
	}
	t.DueAt = now.Add(lease)
	if at.NodeID != "" {
		m := s.Member(t.Member)
		if m.NodeID != at.NodeID || m.RuntimeID != at.RuntimeID {
			m.NodeID, m.RuntimeID, t.Placed = at.NodeID, at.RuntimeID, true
			s.touch(now)
		}
		if !slices.Contains(s.Room.Placements, at) {
			s.Room.Placements = append(s.Room.Placements, at)
		}
	}
	t.Started = t.Started || started
	return t.Cancel, nil
}

// Release puts back a turn that certainly never ran. counted is false for a
// wait the member is not to blame for, such as the tenant's rate limit; after
// MaxStartAttempts counted ones the member stops with code, which the queued
// turn shows until then.
//
// Release 放回一个必然没有运行过的回合。counted 为 false 表示等待与成员无关，例如租户的
// 限流；计数的释放达到 MaxStartAttempts 次后，成员以 code 停下，在此之前排队的回合显示它。
func (s *State) Release(id, replica, code string, counted bool, now time.Time) error {
	t, err := s.held(id, replica)
	if err != nil {
		return err
	}
	s.unplace(t)
	if t.Cancel {
		return s.end(t, TurnCanceled, "canceled", now)
	}
	if counted {
		if t.Attempts++; t.Attempts >= MaxStartAttempts {
			return s.end(t, TurnFailed, code, now)
		}
	}
	wait := uncountedWait
	if counted {
		wait = claimBackoff(t.Attempts)
	}
	s.requeue(t, now.Add(wait))
	t.ErrorCode = code
	s.settle(now)
	s.touch(now)
	return nil
}

// unplace undoes the node this turn chose for its member, where nothing ran.
// unplace 撤销该回合为其成员选定、但什么都没有运行过的节点。
func (s *State) unplace(t *Turn) {
	if t.Placed {
		m := s.Member(t.Member)
		m.NodeID, m.RuntimeID, t.Placed = "", "", false
	}
}

func (s *State) requeue(t *Turn, due time.Time) {
	s.unplace(t)
	s.Member(t.Member).ReadSeq = t.FromSeq
	t.Status, t.ReplicaID, t.StartedAt, t.Started, t.DueAt = TurnQueued, "", nil, false, due
}

// Expire deals with turns whose replica stopped renewing them: one that never
// started is queued again, one that did is interrupted and waits for the user.
//
// Expire 处理副本已停止续租的回合：从未开始的重新排队，已开始的记为中断并等待用户。
func (s *State) Expire(now time.Time) bool {
	changed := false
	for i := 0; i < len(s.Turns); i++ {
		t := &s.Turns[i]
		if t.Status != TurnRunning || t.DueAt.After(now) {
			continue
		}
		changed = true
		switch {
		case t.Cancel:
			_ = s.end(t, TurnCanceled, "canceled", now)
			i = -1
		case t.Started:
			_ = s.end(t, TurnInterrupted, "interrupted", now)
			i = -1
		default:
			s.requeue(t, now)
			s.settle(now)
			s.touch(now)
		}
	}
	return changed
}

// Outcome is how a turn ended. Actions count only when Status is succeeded:
// a turn takes effect whole or not at all.
//
// Outcome 是回合的结束方式。只有 Status 为 succeeded 时 Actions 才算数：回合要么整体生效，
// 要么完全不生效。
type Outcome struct {
	Status           TurnStatus `json:"status"`
	ErrorCode        string     `json:"error_code,omitempty"`
	Text             string     `json:"text,omitempty"`
	RequestID        string     `json:"request_id,omitempty"`
	PromptTokens     int64      `json:"prompt_tokens"`
	CompletionTokens int64      `json:"completion_tokens"`
	Actions          []Action   `json:"actions,omitempty"`
}

// Finish applies a turn's outcome. The caller has already answered a repeat of
// a turn that ended, so an unknown turn here is one that was lost.
//
// Finish 使回合的结果生效。对已结束回合的重复提交由调用方先行答复，因此这里未知的回合就是
// 已经丢失的回合。
func (s *State) Finish(id, replica string, o Outcome, now time.Time) error {
	t, err := s.held(id, replica)
	if err != nil {
		return err
	}
	if o.Status != TurnSucceeded && o.Status != TurnFailed && o.Status != TurnCanceled && o.Status != TurnInterrupted ||
		o.PromptTokens < 0 || o.CompletionTokens < 0 || len(o.Actions) > MaxActionsPerTurn || !validText(o.Text, MaxTextBytes) || len(o.ErrorCode) > 64 || len(o.RequestID) > 64 {
		return ErrInvalid
	}
	t.RequestID, t.PromptTokens, t.CompletionTokens = o.RequestID, o.PromptTokens, o.CompletionTokens
	s.Room.TokensUsed += o.PromptTokens + o.CompletionTokens
	s.Room.SilentTurns++
	if o.Status != TurnSucceeded {
		if o.ErrorCode == "" {
			o.ErrorCode = string(o.Status)
		}
		return s.end(t, o.Status, o.ErrorCode, now)
	}
	m := s.Member(t.Member)
	m.Restore = false
	done := s.apply(t, m, o.Actions, now)
	if done > 0 {
		m.Nudged = false
	}
	// Whatever it was asked to take and did not goes to the next member.
	// 被询问而没有认领的任务交给下一位成员。
	for i := range s.Tasks {
		if tk := &s.Tasks[i]; tk.Status == TaskOpen && tk.Asked == m.Name && tk.Assignee == "" {
			tk.Asked = ""
			tk.Declined = append(tk.Declined, m.Name)
			tk.Version++
		}
	}
	s.close(t, TurnSucceeded, "", now)
	s.event(Event{Kind: EventTurn, From: t.Member, Detail: string(TurnSucceeded), Text: strings.TrimSpace(o.Text), TurnID: id}, now)
	if t.Wake == WakeReview && s.Room.Reviewer == m.Name && s.allDone() {
		s.Room.Reviewed = true
	}
	s.drop(id)
	s.settle(now)
	s.touch(now)
	return nil
}

func (s *State) allDone() bool {
	return !slices.ContainsFunc(s.Tasks, func(t Task) bool { return t.Status != TaskDone })
}

// end closes a turn that did not succeed: its member stops, its unfinished
// work is blocked, and it will be shown the same events again if the user
// starts it once more.
//
// end 结束一个没有成功的回合：其成员停下，未完成的任务转为阻塞；用户让它重新开始时，它会
// 重新看到同样的事件。
func (s *State) end(t *Turn, status TurnStatus, code string, now time.Time) error {
	id := t.ID
	m := s.Member(t.Member)
	m.Stall, m.ReadSeq, m.Nudged = code, t.FromSeq, false
	s.close(t, status, code, now)
	s.event(Event{Kind: EventTurn, From: t.Member, Detail: string(status), Text: code, TurnID: id}, now)
	for i := range s.Tasks {
		tk := &s.Tasks[i]
		switch {
		case !holds(tk, m.Name):
		case tk.Assignee == m.Name:
			s.block(tk, m.Name, code, now)
		default:
			tk.Asked = "" // only asked: someone else may take it 仅被询问：可以由别人认领
		}
	}
	s.drop(id)
	s.settle(now)
	s.touch(now)
	return nil
}

func (s *State) close(t *Turn, status TurnStatus, code string, now time.Time) {
	at := now
	t.Status, t.ErrorCode, t.FinishedAt = status, code, &at
	s.Closed = append(s.Closed, *t)
}

func (s *State) drop(id string) {
	s.Turns = slices.DeleteFunc(s.Turns, func(t Turn) bool { return t.ID == id })
}

// apply carries out a turn's actions in order and returns how many took
// effect. One the room does not allow is recorded as rejected, and the member
// sees that on its next turn; the rest still apply.
//
// apply 按顺序执行回合的动作，返回生效的数量。房间不允许的动作记为被拒绝，成员在下一回合
// 会看到；其余动作照常生效。
func (s *State) apply(t *Turn, m *Member, actions []Action, now time.Time) int {
	var added []int
	real := func(n int) int {
		if n < 0 && -n <= len(added) {
			return added[-n-1]
		}
		return n
	}
	done := 0
	for _, a := range actions {
		a.Task = real(a.Task)
		deps := make([]int, 0, len(a.DependsOn))
		for _, d := range a.DependsOn {
			deps = append(deps, real(d))
		}
		a.DependsOn = deps
		if err := s.act(t, m, a, &added, now); err != nil {
			s.event(Event{Kind: EventRejected, From: m.Name, Task: max(a.Task, 0), Detail: string(a.Type), Text: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "), TurnID: t.ID}, now)
			if a.Type == ActionAddTask {
				added = append(added, 0) // keeps later relative numbers right 保持之后的相对编号正确
			}
			continue
		}
		done++
	}
	return done
}

func (s *State) act(turn *Turn, m *Member, a Action, added *[]int, now time.Time) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if a.To != "" && s.Member(a.To) == nil {
		return fmt.Errorf("%w: no member is called %s", ErrInvalid, a.To)
	}
	if a.To == m.Name && a.Type != ActionAddTask {
		return fmt.Errorf("%w: a member cannot address itself", ErrInvalid)
	}
	var t *Task
	switch a.Type {
	case ActionTake, ActionHandoff, ActionDone, ActionDrop:
		if t = s.task(a.Task); t == nil {
			return fmt.Errorf("%w: no such task", ErrInvalid)
		}
		mine := t.Assignee == m.Name && t.Status != TaskDone && t.Status != TaskBlocked
		free := t.Status == TaskOpen && t.Assignee == "" && (t.Asked == "" || t.Asked == m.Name)
		if !mine && !free {
			return fmt.Errorf("%w: task %d is not yours to change", ErrInvalid, t.Number)
		}
		if !s.ready(t) && a.Type != ActionDrop && a.Type != ActionHandoff {
			return fmt.Errorf("%w: task %d waits for another task", ErrInvalid, t.Number)
		}
	}
	switch a.Type {
	case ActionSend:
		s.event(Event{Kind: EventMessage, From: m.Name, To: a.To, Text: a.Text, TurnID: turn.ID}, now)
		s.wakeAddressed(a.To)
	case ActionAttach:
		if a.File.Kind == FileSnapshot {
			if m.CodeFile != "" && m.CodeFile != a.File.ID {
				s.Stale = append(s.Stale, m.CodeFile)
			}
			m.Code, m.CodeFile = strings.TrimSuffix(clip(a.File.Name, 60), ".bundle"), a.File.ID
			a.To = ""
		}
		s.event(Event{Kind: EventFile, From: m.Name, To: a.To, Text: a.Text, File: a.File, TurnID: turn.ID}, now)
		s.wakeAddressed(a.To)
	case ActionAskHuman:
		m.Asking = true
		s.event(Event{Kind: EventQuestion, From: m.Name, To: Human, Text: a.Text, TurnID: turn.ID}, now)
	case ActionAddTask:
		n, err := s.addTask(m.Name, a.Title, a.Text, a.To, a.DependsOn, turn.ID, now)
		if err != nil {
			return err
		}
		*added = append(*added, n)
	case ActionTake:
		t.Assignee, t.Asked = m.Name, m.Name
		t.set(TaskDoing, now)
		s.taskEvent(t, m.Name, string(TaskDoing), a.Text, turn.ID, now)
	case ActionHandoff:
		s.assign(t, a.To, now)
		s.taskEvent(t, m.Name, "handoff", a.Text, turn.ID, now)
	case ActionDone:
		t.Assignee, t.Asked, t.Result = m.Name, "", a.Text
		t.set(TaskDone, now)
		s.Room.LastDoneBy = m.Name
		s.taskEvent(t, m.Name, string(TaskDone), a.Text, turn.ID, now)
	case ActionDrop:
		t.Assignee, t.Asked = "", ""
		if !slices.Contains(t.Declined, m.Name) {
			t.Declined = append(t.Declined, m.Name)
		}
		t.set(TaskOpen, now)
		s.taskEvent(t, m.Name, "dropped", a.Text, turn.ID, now)
	}
	return nil
}

func (s *State) wakeAddressed(to string) {
	if m := s.Member(to); m != nil {
		m.wake(WakeMessage)
	}
}

// assign makes to responsible for t; settle tells it once t is ready.
// assign 让 to 负责 t；t 就绪后由 settle 告知。
func (s *State) assign(t *Task, to string, now time.Time) {
	t.Assignee, t.Asked, t.Declined = to, "", nil
	t.set(TaskOpen, now)
}

func (s *State) addTask(by, title, body, to string, deps []int, turn string, now time.Time) (int, error) {
	if len(s.Tasks) >= MaxTasks {
		return 0, fmt.Errorf("%w: the board is full", ErrInvalid)
	}
	slices.Sort(deps)
	deps = slices.Compact(deps)
	for _, d := range deps {
		if s.task(d) == nil {
			return 0, fmt.Errorf("%w: it depends on a task that does not exist", ErrInvalid)
		}
	}
	number := 1
	for i := range s.Tasks {
		number = max(number, s.Tasks[i].Number+1)
	}
	s.Tasks = append(s.Tasks, Task{RoomID: s.Room.ID, Number: number, Title: strings.TrimSpace(title), Body: body, Status: TaskOpen,
		Assignee: to, DependsOn: deps, CreatedBy: by, Version: 1, UpdatedAt: now})
	s.Room.Reviewed, s.Room.Reviewer = false, ""
	s.taskEvent(&s.Tasks[len(s.Tasks)-1], by, "added", title, turn, now)
	return number, nil
}

// CommandType is what the user does to a room.
// CommandType 是用户对房间做的操作。
type CommandType string

const (
	CommandMessage     CommandType = "message"
	CommandFile        CommandType = "file"
	CommandAddTask     CommandType = "add_task"
	CommandPause       CommandType = "pause"
	CommandResume      CommandType = "resume"
	CommandRetryMember CommandType = "retry_member"
	CommandRetryTask   CommandType = "retry_task"
)

// Command is one thing the user does. Version, for retry_task, is the task
// version the user was looking at. Stop, for pause, also stops the turns that
// are running. Move, for retry_member, gives the member a new workspace on
// another node. TokenLimit, for resume, raises the room's limit.
//
// Command 是用户的一个操作。retry_task 的 Version 是用户看到的任务版本。pause 的 Stop 表示
// 同时停止运行中的回合。retry_member 的 Move 表示让成员在别的节点得到新的工作区。resume 的
// TokenLimit 提高房间的上限。
type Command struct {
	Type       CommandType `json:"type"`
	To         string      `json:"to,omitempty"`
	Text       string      `json:"text,omitempty"`
	Title      string      `json:"title,omitempty"`
	DependsOn  []int       `json:"depends_on,omitempty"`
	Task       int         `json:"task,omitempty"`
	Version    int64       `json:"version,omitempty"`
	File       *File       `json:"file,omitempty"`
	Stop       bool        `json:"stop,omitempty"`
	Move       bool        `json:"move,omitempty"`
	TokenLimit int64       `json:"token_limit,omitempty"`
}

// Do carries out the user's command. Anything the user says resets the silent
// turn count, and wakes a waiting or finished room; a paused one stays paused
// until it is resumed.
//
// Do 执行用户的命令。用户的任何发言都会清零无人发言的回合计数，并唤醒等待中或已结束的
// 房间；暂停的房间保持暂停，直到用户继续。
func (s *State) Do(c Command, now time.Time) error {
	if c.To != "" && s.Member(c.To) == nil {
		return ErrNotFound
	}
	if !validText(c.Text, MaxTextBytes) {
		return ErrInvalid
	}
	speaks := true
	switch c.Type {
	case CommandMessage:
		if strings.TrimSpace(c.Text) == "" {
			return ErrInvalid
		}
		s.event(Event{Kind: EventMessage, From: Human, To: c.To, Text: c.Text}, now)
		s.hear(c.To)
	case CommandFile:
		if c.File == nil || c.File.Validate() != nil {
			return ErrInvalid
		}
		s.event(Event{Kind: EventFile, From: Human, To: c.To, Text: c.Text, File: c.File}, now)
		if speaks = c.To != ""; speaks {
			s.hear(c.To)
		}
	case CommandAddTask:
		if !validTitle(c.Title) {
			return ErrInvalid
		}
		if _, err := s.addTask(Human, c.Title, c.Text, c.To, c.DependsOn, "", now); err != nil {
			return err
		}
	case CommandPause:
		if s.Room.Status != RoomActive && s.Room.Status != RoomWaiting {
			return ErrState
		}
		if c.Stop {
			for i := range s.Turns {
				if s.Turns[i].Status == TurnRunning {
					s.Turns[i].Cancel = true
				}
			}
		}
		s.stop(RoomPaused, ReasonUser, now)
		s.touch(now)
		return nil
	case CommandResume:
		if s.Room.Status != RoomPaused {
			return ErrState
		}
		if c.TokenLimit != 0 {
			if c.TokenLimit < s.Room.TokenLimit || c.TokenLimit > MaxTokenLimit {
				return ErrInvalid
			}
			s.Room.TokenLimit = c.TokenLimit
		}
		// Work the user stopped starts again with the room; work that failed
		// on its own still waits for its own retry.
		// 用户停下的工作随房间一起继续；自行失败的工作仍需单独重试。
		for i := range s.Members {
			if s.Members[i].Stall == "canceled" {
				s.retry(&s.Members[i], now)
			}
		}
		s.event(Event{Kind: EventRoom, From: Human, Detail: "resumed"}, now)
		s.Room.Status, s.Room.Reason = RoomActive, ""
	case CommandRetryMember:
		m := s.Member(c.To)
		if m == nil {
			return ErrNotFound
		}
		if m.Stall == "" || s.turnOf(m.Name) != nil {
			return ErrState
		}
		if c.Move {
			// Everything it was ever sent goes to the new workspace.
			// 曾经发给它的一切都会送到新的工作区。
			m.NodeID, m.RuntimeID, m.ReadSeq, m.Restore = "", "", 0, true
		}
		s.retry(m, now)
	case CommandRetryTask:
		t := s.task(c.Task)
		if t == nil {
			return ErrNotFound
		}
		if c.Version != 0 && c.Version != t.Version {
			return ErrStale
		}
		if t.Status == TaskDoing && s.turnOf(t.Assignee) != nil {
			return ErrState
		}
		if m := s.Member(c.To); m != nil && m.Stall != "" {
			// Giving work to a stopped member is starting it again.
			// 把任务交给停下的成员，就是让它重新开始。
			s.retry(m, now)
		}
		s.assign(t, c.To, now)
		s.Room.Reviewed, s.Room.Reviewer = false, ""
		s.event(Event{Kind: EventTask, From: Human, To: c.To, Task: t.Number, Detail: "reopened", Text: c.Text}, now)
	default:
		return ErrInvalid
	}
	if speaks {
		s.Room.SilentTurns = 0
		if s.Room.Status == RoomWaiting || s.Room.Status == RoomDone {
			s.Room.Status, s.Room.Reason = RoomActive, ""
		}
	}
	s.settle(now)
	s.touch(now)
	return nil
}

// hear wakes whoever the user is talking to: the member named, else everyone
// waiting for an answer, else the first member, so a user is never ignored.
//
// hear 唤醒用户说话的对象：指名的成员，否则是等待答复的每个成员，再否则是第一个成员，因此
// 用户的话不会无人理会。
func (s *State) hear(to string) {
	heard := false
	for i := range s.Members {
		m := &s.Members[i]
		if to == "" && !m.Asking || to != "" && m.Name != to {
			continue
		}
		m.Asking = false
		m.wake(WakeMessage)
		heard = true
	}
	if !heard {
		s.Members[0].wake(WakeMessage)
	}
}

// retry starts a stopped member again with the work it had.
// retry 让停下的成员带着原有的任务重新开始。
func (s *State) retry(m *Member, now time.Time) {
	for i := range s.Tasks {
		if t := &s.Tasks[i]; t.Status == TaskBlocked && t.Assignee == m.Name && t.Block == m.Stall {
			s.assign(t, m.Name, now)
			t.Asked = m.Name
		}
	}
	m.Stall, m.Nudged = "", false
	if s.Room.Reviewer == m.Name && !s.Room.Reviewed && len(s.Tasks) > 0 && s.allDone() {
		m.Wake = WakeReview
	} else {
		m.Wake = WakeRetry
	}
}

// Pause stops the room for a reason the user must resolve outside it, such as
// an exhausted balance.
//
// Pause 因用户须在房间之外解决的原因（例如余额耗尽）而停下房间。
func (s *State) Pause(reason string, now time.Time) {
	if s.Room.Status == RoomActive {
		s.stop(RoomPaused, reason, now)
		s.touch(now)
	}
}
