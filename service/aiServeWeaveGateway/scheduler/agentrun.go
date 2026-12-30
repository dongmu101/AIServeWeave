package scheduler

import (
	"context"
	"io"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
)

// AgentCandidates returns the runtimes that can run a collaboration turn with
// model for ctx's caller, best first.
//
// AgentCandidates 返回能为 ctx 上的调用方以 model 运行协作回合的运行时，最优的在前。
func (s *Scheduler) AgentCandidates(ctx context.Context, model string) []Candidate {
	ctx, admitted := admitModel(ctx, model)
	if !admitted {
		return nil
	}
	candidates := s.candidates(ctx, model, runtime.CapabilityAgentRun)
	s.metrics.Selection(runtime.CapabilityAgentRun, len(candidates))
	return candidates
}

// AgentRuntimes returns every runtime this replica reaches that can run
// collaboration turns, whoever asks. It decides which turns to claim; who may
// use which runtime is decided when a turn is dispatched.
//
// AgentRuntimes 返回本副本能到达且能运行协作回合的每一个运行时，不论调用方是谁。它用于决定
// 认领哪些回合；谁能使用哪个运行时，在派发回合时决定。
func (s *Scheduler) AgentRuntimes() []Candidate {
	return s.pickBy(context.Background(), routing.Target{}, PolicyLeastLoad, affinity{}, func(snap *runtime.Snapshot) bool {
		return snap.Discovery.Capabilities.Require(runtime.CapabilityAgentRun) == nil
	})
}

// RunAgent runs a collaboration turn on c. Which node is not up to the
// scheduler: the member's workspace is there.
//
// RunAgent 在 c 上运行一个协作回合。在哪个节点运行不由调度器决定：成员的工作区就在那里。
func (s *Scheduler) RunAgent(ctx context.Context, c Candidate, req runtime.AgentRunRequest) (runtime.Stream[runtime.AgentEvent], error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return nil, ErrModelNotAllowed
	}
	if !s.candidateAllowed(ctx, c) {
		return nil, ErrNodeNotAllowed
	}
	req.Model = c.Model
	stream, err := s.server.Runtime(c.NodeID, c.RuntimeID).RunAgent(ctx, req)
	s.breakers.record(c, err, s.clock.Now())
	s.metrics.Dispatch(c, err)
	return stream, err
}

// PutAgentFile streams body into a member's inbox on c.
// PutAgentFile 把 body 流式写入成员在 c 上的收件目录。
func (s *Scheduler) PutAgentFile(ctx context.Context, c Candidate, ref runtime.AgentFileRef, body io.Reader) error {
	if !s.candidateAllowed(ctx, c) {
		return ErrNodeNotAllowed
	}
	err := s.server.Runtime(c.NodeID, c.RuntimeID).PutAgentFile(ctx, ref, body)
	s.breakers.record(c, err, s.clock.Now())
	s.metrics.Dispatch(c, err)
	return err
}

// OpenAgentFile opens a file the member attached during its last turn on c.
// OpenAgentFile 打开成员上一个回合在 c 上附带的文件。
func (s *Scheduler) OpenAgentFile(ctx context.Context, c Candidate, ref runtime.AgentFileRef) (runtime.Artifact, error) {
	file, err := s.server.Runtime(c.NodeID, c.RuntimeID).OpenAgentFile(ctx, ref)
	s.breakers.record(c, err, s.clock.Now())
	s.metrics.Dispatch(c, err)
	return file, err
}

// DeleteAgentWorkspaces removes a deleted room's workspaces from a node. Like
// a job's recovery it needs no caller: the room is gone.
//
// DeleteAgentWorkspaces 从节点清除已删除房间的工作区。与 job 恢复一样不需要调用方：房间已经
// 不在了。
func (s *Scheduler) DeleteAgentWorkspaces(ctx context.Context, nodeID, runtimeID, roomID string) error {
	return s.server.Runtime(nodeID, runtimeID).DeleteAgentWorkspaces(ctx, roomID)
}
