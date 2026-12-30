package tunnelwire

import (
	"reflect"
	"strings"
	"testing"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/runtime"
)

func TestAgentRunRoundTrips(t *testing.T) {
	req := runtime.AgentRunRequest{RoomID: "crm_1a", Member: "开发", TurnID: "ctn_1", Model: "m", System: "s", Prompt: "p", Members: []string{"开发", "b"}, Tasks: []int{1, 2}, Code: "abc"}
	b, err := MarshalAgentRunRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := UnmarshalAgentRunRequest(b); err != nil || !reflect.DeepEqual(got, req) {
		t.Fatalf("got %+v, %v", got, err)
	}
	digest := strings.Repeat("a", 64)
	for _, e := range []runtime.AgentEvent{
		{Text: "hi"}, {Done: true}, {Usage: &runtime.Usage{PromptTokens: 3, CompletionTokens: 1, TotalTokens: 4}},
		{Action: &collab.Action{Type: collab.ActionAddTask, Title: "t", Text: "x", To: "b", DependsOn: []int{-1, 3}}},
		{Action: &collab.Action{Type: collab.ActionTake, Task: -2}},
		{Action: &collab.Action{Type: collab.ActionAttach, File: &collab.File{ID: "attachment-1", Name: "报告.md", Kind: collab.FileAttachment, Size: 5, SHA256: digest}}},
	} {
		b, err := MarshalAgentEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := UnmarshalAgentEvent(b); err != nil || !reflect.DeepEqual(got, e) {
			t.Fatalf("got %+v, %v; want %+v", got, err, e)
		}
	}
	ref := runtime.AgentFileRef{RoomID: "crm_1", Member: "b", Name: "code~开发.bundle", Size: 9, SHA256: digest}
	b, err = MarshalAgentFileRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := UnmarshalAgentFileRef(b); err != nil || got != ref {
		t.Fatalf("got %+v, %v", got, err)
	}
	b, _ = MarshalAgentWorkspaceRef("crm_1")
	if got, err := UnmarshalAgentWorkspaceRef(b); err != nil || got != "crm_1" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestAgentPayloadsNameNoPathOrForeignRoom(t *testing.T) {
	for _, room := range []string{"", "crm_", "cnv_1", "crm_../x", "crm_A", "crm_1 --label", "crm_" + strings.Repeat("1", 40)} {
		if _, err := MarshalAgentWorkspaceRef(room); err == nil {
			t.Errorf("room %q accepted", room)
		}
		if _, err := MarshalAgentFileRef(runtime.AgentFileRef{RoomID: room, Member: "a", Name: "x"}); err == nil {
			t.Errorf("room %q accepted for a file", room)
		}
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", `a\b`, "-rf", "a\nb", strings.Repeat("x", 301)} {
		if _, err := MarshalAgentFileRef(runtime.AgentFileRef{RoomID: "crm_1", Member: "a", Name: name}); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if _, err := MarshalAgentFileRef(runtime.AgentFileRef{RoomID: "crm_1", Member: "a", Name: "x", Size: collab.MaxFileBytes + 1}); err == nil {
		t.Error("an oversized file was accepted")
	}
	if _, err := MarshalAgentEvent(runtime.AgentEvent{Action: &collab.Action{Type: "shell"}}); err == nil {
		t.Error("an unknown action was accepted")
	}
	if _, err := UnmarshalAgentEvent(nil); err == nil {
		t.Error("an empty event was accepted")
	}
}
