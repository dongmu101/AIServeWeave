package cliagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
)

func collabRuntime(t *testing.T, h http.HandlerFunc, change func(*runtime.Config)) *Runtime {
	t.Helper()
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	image := os.Getenv("AISW_CLAUDE_COLLAB_IMAGE")
	if image == "" {
		image = "aisw-claude-code:local"
	}
	cfg := runtime.Config{ID: "local", Kind: runtime.KindClaudeCodeAgent, BaseURL: server.URL, APIKey: "test-private-key",
		Models: []string{"m"}, AgentImage: image, AgentCollab: true, RequestTimeout: 5 * time.Second}
	if change != nil {
		change(&cfg)
	}
	rt, err := New(cfg, runtime.Dependencies{Clock: runtime.NewSystemClock(), HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt.(*Runtime)
}

func TestWorkspaceNamesAreDerivedAndDistinct(t *testing.T) {
	names := map[string]bool{}
	for _, pair := range [][2]string{{"crm_1", "a"}, {"crm_1", "b"}, {"crm_2", "a"}, {"crm_1a", ""}, {"crm_1", "../a"}} {
		name := workspaceName(pair[0], pair[1])
		if names[name] || strings.ContainsAny(name, "/., ") {
			t.Fatalf("name %q for %v", name, pair)
		}
		names[name] = true
	}
	args := roomArgs("c", "v", "crm_1")
	for _, want := range []string{"--network=none", "--read-only", "--cap-drop=ALL", "--user=1000:1000", "type=volume,src=v,dst=/workspace"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, a := range args {
		if strings.Contains(a, "bind") || strings.Contains(a, "docker.sock") {
			t.Errorf("host mount %s", a)
		}
	}
}

func TestCollaborationIsOffUnlessConfigured(t *testing.T) {
	r := collabRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") }, func(c *runtime.Config) { c.AgentCollab = false })
	ref := runtime.AgentFileRef{RoomID: "crm_1", Member: "a", Name: "x"}
	_, runErr := r.RunAgent(t.Context(), runtime.AgentRunRequest{RoomID: "crm_1", Member: "a", Model: "m"})
	_, openErr := r.OpenAgentFile(t.Context(), ref)
	for _, err := range []error{runErr, openErr, r.PutAgentFile(t.Context(), ref, strings.NewReader(""))} {
		if !errors.Is(err, runtime.ErrCapabilityUnsupported) {
			t.Errorf("err = %v", err)
		}
	}
	if _, ok := r.capabilities()[runtime.CapabilityAgentRun]; ok {
		t.Error("capability advertised")
	}
	native := runtime.Config{ID: "n", Kind: runtime.KindClaudeCodeAgent, AgentMode: runtime.AgentModeNative, BaseURL: "https://x.test", APIKey: "k", Models: []string{"m"}, AgentCollab: true}
	if native.Normalize().Validate() == nil {
		t.Error("native mode accepted collaboration")
	}
}

// step is one model reply: a tool call, or text when tool is empty.
type step struct {
	tool  string
	input map[string]any
	text  string
}

// scriptedModel answers each request with the next step and keeps what the
// CLI sent, whose tool results show what happened in the sandbox.
type scriptedModel struct {
	mu    sync.Mutex
	steps []step
	seen  []string
	block chan struct{}
}

func (m *scriptedModel) load(steps ...step) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps, m.seen = steps, nil
}

func (m *scriptedModel) transcript() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.seen) == 0 {
		return ""
	}
	return m.seen[len(m.seen)-1]
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	m.mu.Lock()
	m.seen = append(m.seen, string(body))
	s := step{text: "finished"}
	if len(m.steps) > 0 {
		s, m.steps = m.steps[0], m.steps[1:]
	}
	id := len(m.seen)
	m.mu.Unlock()
	if s.tool == "BLOCK" {
		close(m.block)
		<-req.Context().Done()
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		b, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
	}
	event("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_%d", id), "type": "message", "role": "assistant", "model": "m",
		"content": []any{}, "stop_reason": nil, "usage": map[string]int{"input_tokens": 10, "output_tokens": 1}}})
	stop := "end_turn"
	if s.tool != "" {
		stop = "tool_use"
		input, _ := json.Marshal(s.input)
		event("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", id), "name": s.tool, "input": map[string]any{}}})
		event("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}})
	} else {
		event("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		event("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "text_delta", "text": s.text}})
	}
	event("content_block_stop", map[string]any{"index": 0})
	event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 5}})
	event("message_stop", map[string]any{})
}

type turnResult struct {
	text    string
	actions []collab.Action
	usage   runtime.Usage
	done    bool
	err     error
}

func runTurnOf(t *testing.T, r *Runtime, req runtime.AgentRunRequest) (out turnResult) {
	t.Helper()
	req.Model, req.TurnID, req.Prompt = "m-agent", "ctn_1", "work"
	if req.Members == nil {
		req.Members = []string{"dev", "test"}
	}
	s, err := r.RunAgent(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for {
		e, err := s.Recv()
		if err != nil {
			if err != io.EOF {
				out.err = err
			}
			return out
		}
		out.text += e.Text
		out.done = out.done || e.Done
		if e.Action != nil {
			out.actions = append(out.actions, *e.Action)
		}
		if e.Usage != nil {
			out.usage = *e.Usage
		}
	}
}

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %s", args, b)
	}
	return strings.TrimSpace(string(b))
}

func requireCollabImage(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_COLLAB_TEST") != "1" {
		t.Skip("requires Docker and an aisw-claude-code image with git and /workspace")
	}
	t.Parallel()
}

func TestCollabContainerPassesWorkBetweenMembers(t *testing.T) {
	requireCollabImage(t)
	model := &scriptedModel{}
	r := collabRuntime(t, model.ServeHTTP, nil)
	room := "crm_" + idgen.New()
	t.Cleanup(func() { _ = r.DeleteAgentWorkspaces(context.Background(), room) })
	if _, err := r.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.capabilities()[runtime.CapabilityAgentRun]; !ok {
		t.Fatal("agent_run not advertised")
	}

	// The human's code arrives before the first turn.
	source := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=h", "-c", "user.email=h@x", "commit", "-q", "--allow-empty", "-m", "human start"}, {"bundle", "create", "-q", "b", "--all"}} {
		if b, err := exec.Command("git", append([]string{"-C", source}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git: %s", b)
		}
	}
	bundle, _ := os.ReadFile(source + "/b")
	put := func(member, name string, data []byte) error {
		sum := sha256.Sum256(data)
		return r.PutAgentFile(t.Context(), runtime.AgentFileRef{RoomID: room, Member: member, Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}, bytes.NewReader(data))
	}
	for _, member := range []string{"dev", "test"} {
		if err := put(member, "code~human.bundle", bundle); err != nil {
			t.Fatal(err)
		}
	}

	bash := func(command string) step {
		return step{tool: "Bash", input: map[string]any{"command": command, "description": "run"}}
	}
	model.load(
		step{tool: "mcp__collab__add_task", input: map[string]any{"title": "写加法", "to": "dev"}},
		step{tool: "mcp__collab__take", input: map[string]any{"task": -1}},
		step{tool: "mcp__collab__take", input: map[string]any{"task": 9}},
		step{tool: "mcp__collab__send", input: map[string]any{"to": "nobody", "text": "x"}},
		bash("git log --format=%s && echo add > add.txt && git add . && git commit -qm 'add it' && echo later > draft.txt && echo report > /workspace/report.md && echo remembered > /workspace/NOTES.md"),
		bash("(node -e \"fetch('https://example.com').then(()=>console.log('net:'+'up'),()=>console.log('net:'+'down'))\"); ls /var/run/docker.sock; env"),
		step{tool: "mcp__collab__attach", input: map[string]any{"path": "/etc/passwd"}},
		step{tool: "mcp__collab__attach", input: map[string]any{"path": "../report.md", "to": "test", "text": "看这个"}},
		step{tool: "mcp__collab__handoff", input: map[string]any{"task": -1, "to": "test", "text": "请测试"}},
	)
	dev := runTurnOf(t, r, runtime.AgentRunRequest{RoomID: room, Member: "dev", System: "you are dev"})
	if dev.err != nil || !dev.done || dev.text != "finished" || dev.usage.TotalTokens != 10*15 {
		t.Fatalf("dev turn %+v\n%s", dev, model.transcript())
	}
	var kinds []string
	files := map[string]collab.File{}
	for _, a := range dev.actions {
		kinds = append(kinds, string(a.Type))
		if a.File != nil {
			files[a.File.Kind] = *a.File
		}
	}
	if !slices.Equal(kinds, []string{"add_task", "take", "attach", "handoff", "attach"}) || files["attachment"].Name != "report.md" || files["snapshot"].Size == 0 {
		t.Fatalf("actions %v files %v", kinds, files)
	}
	log := model.transcript()
	for _, want := range []string{"there is no task 9", "no member is called nobody", "human start", "net:down", "docker.sock': No such file", "only a file inside /workspace"} {
		if !strings.Contains(log, want) {
			t.Errorf("transcript lacks %q", want)
		}
	}
	for _, bad := range []string{"net:up", "test-private-key"} {
		if strings.Contains(log, bad) {
			t.Errorf("transcript contains %q", bad)
		}
	}

	get := func(member string, f collab.File) []byte {
		a, err := r.OpenAgentFile(t.Context(), runtime.AgentFileRef{RoomID: room, Member: member, Name: f.ID, Size: f.Size})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, err := io.ReadAll(a.Body)
		sum := sha256.Sum256(b)
		if err != nil || hex.EncodeToString(sum[:]) != f.SHA256 {
			t.Fatalf("file %s: %v, %d bytes", f.ID, err, len(b))
		}
		return b
	}
	if err := put("test", "code~dev.bundle", get("dev", files["snapshot"])); err != nil {
		t.Fatal(err)
	}
	if err := put("test", "7-report.md", get("dev", files["attachment"])); err != nil {
		t.Fatal(err)
	}
	if err := r.PutAgentFile(t.Context(), runtime.AgentFileRef{RoomID: room, Member: "test", Name: "bad", Size: 3, SHA256: strings.Repeat("0", 64)}, strings.NewReader("abc")); err == nil {
		t.Error("a file with the wrong hash was stored")
	}

	model.load(bash("ls /workspace /workspace/inbox; cat /workspace/inbox/7-report.md; git log --format=%s dev/main; git show dev/uncommitted:draft.txt; git merge -q dev/main && cat add.txt; test -e /workspace/NOTES.md || echo NO-NOTES"))
	test := runTurnOf(t, r, runtime.AgentRunRequest{RoomID: room, Member: "test", Tasks: []int{1}})
	log = model.transcript()
	for _, want := range []string{"7-report.md", "report", "add it", "later", "add", "NO-NOTES"} {
		if !strings.Contains(log, want) {
			t.Errorf("test's transcript lacks %q", want)
		}
	}
	if test.err != nil || len(test.actions) != 1 || test.actions[0].File.Kind != collab.FileSnapshot {
		t.Fatalf("test turn %+v", test)
	}

	// dev's workspace is as it left it, and unchanged code is not sent again.
	model.load(bash("cat /workspace/NOTES.md draft.txt; git status --short"))
	code := strings.TrimSuffix(files["snapshot"].Name, ".bundle")
	again := runTurnOf(t, r, runtime.AgentRunRequest{RoomID: room, Member: "dev", Code: code})
	if again.err != nil || len(again.actions) != 0 || !strings.Contains(model.transcript(), "remembered") {
		t.Fatalf("second dev turn %+v\n%s", again, model.transcript())
	}

	// Deleting the room takes its two volumes and nothing else.
	other := "aisw-collab-test-" + idgen.New()
	dockerOut(t, "volume", "create", "--label", collabLabel+"=1", "--label", collabRoomLabel+"=crm_other", other)
	defer dockerOut(t, "volume", "rm", other)
	if err := r.DeleteAgentWorkspaces(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	left := dockerOut(t, "volume", "ls", "-q")
	if strings.Contains(left, workspaceName(room, "dev")) || strings.Contains(left, workspaceName(room, "test")) || !strings.Contains(left, other) {
		t.Fatalf("volumes left: %s", left)
	}
	if err := r.DeleteAgentWorkspaces(t.Context(), room); err != nil {
		t.Fatalf("deleting again: %v", err)
	}
}

func TestCollabContainerCancelStopsTheSandbox(t *testing.T) {
	requireCollabImage(t)
	model := &scriptedModel{block: make(chan struct{})}
	r := collabRuntime(t, model.ServeHTTP, nil)
	room := "crm_" + idgen.New()
	t.Cleanup(func() { _ = r.DeleteAgentWorkspaces(context.Background(), room) })
	if _, err := r.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	model.load(step{tool: "BLOCK"})
	req := runtime.AgentRunRequest{RoomID: room, Member: "dev", TurnID: "ctn_1", Model: "m-agent", Prompt: "work", Members: []string{"dev", "test"}}
	s, err := r.RunAgent(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-model.block:
	case <-time.After(time.Minute):
		t.Fatal("the turn never reached the model")
	}
	var refused *runtime.RuntimeError
	if _, err := r.RunAgent(t.Context(), req); !errors.As(err, &refused) || refused.Code != runtime.ErrorBackpressure {
		t.Fatalf("second turn of the same member: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if left := dockerOut(t, "ps", "-aq", "--filter", "label="+collabRoomLabel+"="+room); left != "" {
		t.Fatalf("container still there: %s", left)
	}
	model.load()
	if out := runTurnOf(t, r, req); out.err != nil || !out.done {
		t.Fatalf("turn after a cancel: %+v", out)
	}
}

func TestCollabContainerLimits(t *testing.T) {
	requireCollabImage(t)
	model := &scriptedModel{}
	have := len(strings.Fields(dockerOut(t, "volume", "ls", "-q", "--filter", "label="+collabLabel)))
	r := collabRuntime(t, model.ServeHTTP, func(c *runtime.Config) { c.AgentMaxWorkspaces = 1 })
	room := "crm_" + idgen.New()
	t.Cleanup(func() { _ = r.DeleteAgentWorkspaces(context.Background(), room) })
	if have == 0 {
		if err := r.PutAgentFile(t.Context(), runtime.AgentFileRef{RoomID: room, Member: "a", Name: "x"}, strings.NewReader("")); err != nil {
			t.Fatal(err)
		}
	}
	var refused *runtime.RuntimeError
	err := r.PutAgentFile(t.Context(), runtime.AgentFileRef{RoomID: room, Member: "b", Name: "x"}, strings.NewReader(""))
	if !errors.As(err, &refused) || refused.Code != runtime.ErrorBackpressure {
		t.Fatalf("over the limit: %v", err)
	}
}
