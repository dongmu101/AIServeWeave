package runtime

import (
	"context"
	"io"

	"AIServeWeave/common/collab"
)

// CapabilityAgentRun gates AgentRunner: running one turn of a collaboration
// room's member in a workspace that is kept between turns.
//
// CapabilityAgentRun 为 AgentRunner 提供门禁：在跨回合保留的工作区中运行协作房间成员的
// 一个回合。
const CapabilityAgentRun Capability = "agent_run"

// AgentRunner runs turns of collaboration room members, each member in its own
// persistent workspace that no other member can see. A runtime implements it
// next to its inference interface and advertises CapabilityAgentRun only while
// its operator has enabled it and its sandbox supports it.
//
// AgentRunner 运行协作房间成员的回合，每个成员都有自己的持久工作区，其他成员看不到。
// 运行时在推理接口之外实现它，且只在运维启用、沙箱也支持时才上报 CapabilityAgentRun。
type AgentRunner interface {
	Runtime
	// RunAgent runs one turn. Two turns of one member never overlap: the
	// second is refused with ErrorBackpressure before it does anything.
	// RunAgent 运行一个回合。同一成员的两个回合从不重叠：后一个在做任何事之前就以
	// ErrorBackpressure 被拒绝。
	RunAgent(ctx context.Context, req AgentRunRequest) (Stream[AgentEvent], error)
	// PutAgentFile writes body to the workspace's inbox, checking its size and
	// hash, and replaces a file of the same name.
	// PutAgentFile 把 body 写入工作区的收件目录，检查大小与哈希，并替换同名文件。
	PutAgentFile(ctx context.Context, ref AgentFileRef, body io.Reader) error
	// OpenAgentFile opens a file the member attached during its last turn.
	// OpenAgentFile 打开成员在上一个回合中附带的文件。
	OpenAgentFile(ctx context.Context, ref AgentFileRef) (Artifact, error)
	// DeleteAgentWorkspaces removes every workspace this node keeps for a
	// room. A room with none is not an error.
	// DeleteAgentWorkspaces 删除本节点为某个房间保存的全部工作区。没有工作区不算错误。
	DeleteAgentWorkspaces(ctx context.Context, roomID string) error
}

// AgentRunRequest is one turn. The workspace is derived from RoomID and
// Member; nothing in the request names a path or a container.
//
// AgentRunRequest 是一个回合。工作区由 RoomID 与 Member 推导得出；请求中没有任何内容指明
// 路径或容器。
type AgentRunRequest struct {
	RoomID  string
	Member  string
	TurnID  string
	Model   string
	System  string
	Prompt  string
	Members []string
	Tasks   []int
	// Code is the digest of the member's code the room already has; the same
	// code is not attached again.
	// Code 是房间已有的该成员代码的摘要；相同的代码不会再次附上。
	Code string
}

// AgentEvent is one event of a turn; exactly one field is set. Usage is
// cumulative and authoritative. Done is set on the last event of a turn that
// completed, and a stream that ends without it did not complete.
//
// AgentEvent 是回合的一个事件，恰好设置一个字段。Usage 是累计值且为准。Done 出现在完成的
// 回合的最后一个事件上，没有它就结束的流表示回合没有完成。
type AgentEvent struct {
	Text   string
	Action *collab.Action
	Usage  *Usage
	Done   bool
}

// AgentFileRef names one file of a member's workspace.
// AgentFileRef 指明成员工作区中的一个文件。
type AgentFileRef struct {
	RoomID string
	Member string
	Name   string
	Size   int64
	SHA256 string
}
