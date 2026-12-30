package tunnelwire

import (
	"strings"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/collab"
	"AIServeWeave/common/runtime"
)

// The bounds both ends of the tunnel hold a collaboration request to.
// 隧道两端对协作请求共同执行的上限。
const (
	maxAgentSystemBytes = 64 << 10
	maxAgentPromptBytes = 512 << 10
)

func validRoomID(id string) bool {
	if !strings.HasPrefix(id, collab.PrefixRoom) || len(id) > 40 {
		return false
	}
	for _, c := range id[len(collab.PrefixRoom):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return len(id) > len(collab.PrefixRoom)
}

func validAgentRun(r runtime.AgentRunRequest) bool {
	return validRoomID(r.RoomID) && collab.ValidName(r.Member) && r.TurnID != "" && len(r.TurnID) <= 40 && r.Model != "" && len(r.Model) <= 256 &&
		len(r.System) <= maxAgentSystemBytes && r.Prompt != "" && len(r.Prompt) <= maxAgentPromptBytes &&
		len(r.Code) <= 64 && len(r.Members) <= collab.MaxMembers && len(r.Tasks) <= collab.MaxTasks
}

// MarshalAgentRunRequest encodes req as an AGENT_RUN request payload.
// MarshalAgentRunRequest 把 req 编码为 AGENT_RUN 请求载荷。
func MarshalAgentRunRequest(req runtime.AgentRunRequest) ([]byte, error) {
	if !validAgentRun(req) {
		return nil, protocolError("encode agent run request", nil)
	}
	pb := &tunnelv1.AgentRunRequest{RoomId: req.RoomID, Member: req.Member, TurnId: req.TurnID, Model: req.Model,
		SystemPrompt: req.System, Prompt: req.Prompt, Members: req.Members, Code: req.Code}
	for _, n := range req.Tasks {
		pb.Tasks = append(pb.Tasks, int32(n))
	}
	return marshalPayload(pb, "agent run request")
}

// UnmarshalAgentRunRequest decodes an AGENT_RUN request payload.
// UnmarshalAgentRunRequest 解码 AGENT_RUN 请求载荷。
func UnmarshalAgentRunRequest(b []byte) (runtime.AgentRunRequest, error) {
	var pb tunnelv1.AgentRunRequest
	if err := unmarshalPayload(b, &pb, "agent run request"); err != nil {
		return runtime.AgentRunRequest{}, err
	}
	req := runtime.AgentRunRequest{RoomID: pb.GetRoomId(), Member: pb.GetMember(), TurnID: pb.GetTurnId(), Model: pb.GetModel(),
		System: pb.GetSystemPrompt(), Prompt: pb.GetPrompt(), Members: pb.GetMembers(), Code: pb.GetCode()}
	for _, n := range pb.GetTasks() {
		req.Tasks = append(req.Tasks, int(n))
	}
	if !validAgentRun(req) {
		return runtime.AgentRunRequest{}, protocolError("decode agent run request", nil)
	}
	return req, nil
}

// MarshalAgentEvent encodes one AGENT_RUN stream event.
// MarshalAgentEvent 编码一个 AGENT_RUN 流事件。
func MarshalAgentEvent(e runtime.AgentEvent) ([]byte, error) {
	pb := &tunnelv1.AgentRunEvent{}
	switch {
	case e.Action != nil:
		if err := e.Action.Validate(); err != nil {
			return nil, protocolError("encode agent action", err)
		}
		a := &tunnelv1.AgentAction{Type: string(e.Action.Type), To: e.Action.To, Task: int32(e.Action.Task), Title: e.Action.Title, Text: e.Action.Text}
		for _, d := range e.Action.DependsOn {
			a.DependsOn = append(a.DependsOn, int32(d))
		}
		if f := e.Action.File; f != nil {
			a.File = &tunnelv1.AgentFile{Id: f.ID, Name: f.Name, Kind: f.Kind, Size: f.Size, Sha256: f.SHA256}
		}
		pb.Event = &tunnelv1.AgentRunEvent_Action{Action: a}
	case e.Usage != nil:
		pb.Event = &tunnelv1.AgentRunEvent_Usage{Usage: usageToProto(e.Usage)}
	case e.Done:
		pb.Event = &tunnelv1.AgentRunEvent_Done{Done: &tunnelv1.AgentRunDone{}}
	default:
		pb.Event = &tunnelv1.AgentRunEvent_Text{Text: e.Text}
	}
	return marshalPayload(pb, "agent run event")
}

// UnmarshalAgentEvent decodes one AGENT_RUN stream event. An action's shape is
// checked again: the Agent is a different machine.
//
// UnmarshalAgentEvent 解码一个 AGENT_RUN 流事件。动作的形状会再检查一次：Agent 是另一台
// 机器。
func UnmarshalAgentEvent(b []byte) (runtime.AgentEvent, error) {
	var pb tunnelv1.AgentRunEvent
	if err := unmarshalPayload(b, &pb, "agent run event"); err != nil {
		return runtime.AgentEvent{}, err
	}
	switch e := pb.GetEvent().(type) {
	case *tunnelv1.AgentRunEvent_Text:
		return runtime.AgentEvent{Text: e.Text}, nil
	case *tunnelv1.AgentRunEvent_Usage:
		return runtime.AgentEvent{Usage: usageFromProto(e.Usage)}, nil
	case *tunnelv1.AgentRunEvent_Done:
		return runtime.AgentEvent{Done: true}, nil
	case *tunnelv1.AgentRunEvent_Action:
		a := collab.Action{Type: collab.ActionType(e.Action.GetType()), To: e.Action.GetTo(), Task: int(e.Action.GetTask()),
			Title: e.Action.GetTitle(), Text: e.Action.GetText()}
		for _, d := range e.Action.GetDependsOn() {
			a.DependsOn = append(a.DependsOn, int(d))
		}
		if f := e.Action.GetFile(); f != nil {
			a.File = &collab.File{ID: f.GetId(), Name: f.GetName(), Kind: f.GetKind(), Size: f.GetSize(), SHA256: f.GetSha256()}
		}
		if err := a.Validate(); err != nil {
			return runtime.AgentEvent{}, protocolError("decode agent action", err)
		}
		return runtime.AgentEvent{Action: &a}, nil
	default:
		return runtime.AgentEvent{}, protocolError("decode agent run event", nil)
	}
}

func validAgentFile(r runtime.AgentFileRef) bool {
	return validRoomID(r.RoomID) && collab.ValidName(r.Member) && r.Name != "" && len(r.Name) <= 300 && r.Name[0] != '.' && r.Name[0] != '-' &&
		!strings.ContainsAny(r.Name, "/\\\x00\n\r") && r.Size >= 0 && r.Size <= collab.MaxFileBytes
}

// MarshalAgentFileRef encodes an AGENT_FILE_PUT or AGENT_FILE_OPEN request.
// MarshalAgentFileRef 编码 AGENT_FILE_PUT 或 AGENT_FILE_OPEN 请求。
func MarshalAgentFileRef(ref runtime.AgentFileRef) ([]byte, error) {
	if !validAgentFile(ref) {
		return nil, protocolError("encode agent file reference", nil)
	}
	return marshalPayload(&tunnelv1.AgentFileRef{RoomId: ref.RoomID, Member: ref.Member, Name: ref.Name, Size: ref.Size, Sha256: ref.SHA256}, "agent file reference")
}

// UnmarshalAgentFileRef decodes an AGENT_FILE_PUT or AGENT_FILE_OPEN request.
// UnmarshalAgentFileRef 解码 AGENT_FILE_PUT 或 AGENT_FILE_OPEN 请求。
func UnmarshalAgentFileRef(b []byte) (runtime.AgentFileRef, error) {
	var pb tunnelv1.AgentFileRef
	if err := unmarshalPayload(b, &pb, "agent file reference"); err != nil {
		return runtime.AgentFileRef{}, err
	}
	ref := runtime.AgentFileRef{RoomID: pb.GetRoomId(), Member: pb.GetMember(), Name: pb.GetName(), Size: pb.GetSize(), SHA256: pb.GetSha256()}
	if !validAgentFile(ref) {
		return runtime.AgentFileRef{}, protocolError("decode agent file reference", nil)
	}
	return ref, nil
}

// MarshalAgentWorkspaceRef encodes an AGENT_WORKSPACE_DELETE request.
// MarshalAgentWorkspaceRef 编码 AGENT_WORKSPACE_DELETE 请求。
func MarshalAgentWorkspaceRef(roomID string) ([]byte, error) {
	if !validRoomID(roomID) {
		return nil, protocolError("encode agent workspace reference", nil)
	}
	return marshalPayload(&tunnelv1.AgentWorkspaceRef{RoomId: roomID}, "agent workspace reference")
}

// UnmarshalAgentWorkspaceRef decodes an AGENT_WORKSPACE_DELETE request.
// UnmarshalAgentWorkspaceRef 解码 AGENT_WORKSPACE_DELETE 请求。
func UnmarshalAgentWorkspaceRef(b []byte) (string, error) {
	var pb tunnelv1.AgentWorkspaceRef
	if err := unmarshalPayload(b, &pb, "agent workspace reference"); err != nil {
		return "", err
	}
	if !validRoomID(pb.GetRoomId()) {
		return "", protocolError("decode agent workspace reference", nil)
	}
	return pb.GetRoomId(), nil
}
