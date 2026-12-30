package tunnelserver

import (
	"context"
	"io"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// RunAgent runs one turn of a collaboration room's member. The turn lives as
// long as the stream: closing it, or losing the node, cancels the turn there.
//
// RunAgent 运行协作房间成员的一个回合。回合与流同寿：关闭流或失去节点，都会在那里取消回合。
func (r *NodeRuntime) RunAgent(ctx context.Context, req runtime.AgentRunRequest) (runtime.Stream[runtime.AgentEvent], error) {
	payload, err := tunnelwire.MarshalAgentRunRequest(req)
	if err != nil {
		return nil, err
	}
	resp, err := r.srv.Dispatch(ctx, r.request(tunnelv1.Operation_OPERATION_AGENT_RUN, payload, nil))
	if err != nil {
		return nil, err
	}
	return newResponseStream(resp, tunnelwire.UnmarshalAgentEvent), nil
}

// PutAgentFile streams body into a member's inbox, read as the tunnel takes it.
// PutAgentFile 把 body 流式写入成员的收件目录，随隧道的消费而读取。
func (r *NodeRuntime) PutAgentFile(ctx context.Context, ref runtime.AgentFileRef, body io.Reader) error {
	payload, err := tunnelwire.MarshalAgentFileRef(ref)
	if err != nil {
		return err
	}
	_, err = r.single(ctx, tunnelv1.Operation_OPERATION_AGENT_FILE_PUT, payload, r.streamBody(body))
	return err
}

// OpenAgentFile opens a file the member attached during its last turn.
// OpenAgentFile 打开成员在上一个回合中附带的文件。
func (r *NodeRuntime) OpenAgentFile(ctx context.Context, ref runtime.AgentFileRef) (runtime.Artifact, error) {
	payload, err := tunnelwire.MarshalAgentFileRef(ref)
	if err != nil {
		return runtime.Artifact{}, err
	}
	return r.openBody(ctx, tunnelv1.Operation_OPERATION_AGENT_FILE_OPEN, payload)
}

// DeleteAgentWorkspaces removes every workspace the node keeps for a room.
// DeleteAgentWorkspaces 删除节点为某个房间保存的全部工作区。
func (r *NodeRuntime) DeleteAgentWorkspaces(ctx context.Context, roomID string) error {
	payload, err := tunnelwire.MarshalAgentWorkspaceRef(roomID)
	if err != nil {
		return err
	}
	_, err = r.single(ctx, tunnelv1.Operation_OPERATION_AGENT_WORKSPACE_DELETE, payload, nil)
	return err
}
