package scheduler_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

// chatCapableSnapshot describes one runtime instance that supports chat,
// chat streaming and embeddings for model.
func chatCapableSnapshot(runtimeID, model string) runtime.Snapshot {
	return runtime.Snapshot{
		Descriptor: runtime.Descriptor{ID: runtimeID, Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:11434", MaxConcurrent: 4},
		State:      runtime.StateHealthy,
		Discovery: runtime.Discovery{
			Models: []runtime.Model{{
				ID: model,
				Capabilities: runtime.CapabilitySet{
					runtime.CapabilityChat:       {Level: runtime.SupportSupported},
					runtime.CapabilityChatStream: {Level: runtime.SupportSupported},
					runtime.CapabilityEmbeddings: {Level: runtime.SupportSupported},
				},
			}},
		},
	}
}

// connectNode wires up nodeID with a Control stream reporting snap and
// slots parked equal to len(handlers), each answered by the corresponding
// handler.
func connectNode(t *testing.T, h *gatewaytest.Harness, nodeID, runtimeID string, snap runtime.Snapshot, handlers ...gatewaytest.SlotHandler) {
	t.Helper()
	c := h.Connect(nodeID, runtimeID)
	c.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Full:       true,
		ReportedAt: timestamppb.New(h.Clock.Now()),
		Snapshots:  tunnelwire.SnapshotsToProto([]runtime.Snapshot{snap}),
	}}})
	for i, handle := range handlers {
		h.OpenSlot(nodeID, tunnelv1.SlotClass_SLOT_CLASS_INFERENCE, fmt.Sprintf("%s-slot-%d", nodeID, i), handle)
	}
	gatewaytest.WaitFor(t, "slots to park on "+nodeID, func() bool {
		return gatewaytest.IdleCount(h, nodeID) == len(handlers)
	})
	gatewaytest.WaitFor(t, "inventory to arrive on "+nodeID, func() bool {
		info, _ := h.Srv.Node(nodeID)
		return len(info.Runtimes) == 1
	})
}

// chatHandler answers Chat, ChatStream and Embed with a response tagged
// with source, so a test can tell which node actually served the request.
// count, if non-nil, is incremented once per request this handler answers.
func chatHandler(source string, count *atomic.Int32) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if count != nil {
			count.Add(1)
		}
		switch req.GetOperation() {
		case tunnelv1.Operation_OPERATION_CHAT:
			payload, err := tunnelwire.MarshalChatResponse(runtime.ChatResponse{
				ID:           "chat-1",
				Message:      runtime.ChatMessage{Role: "assistant", Content: "served by " + source},
				FinishReason: "stop",
			})
			if err != nil {
				return err
			}
			return reply(gatewaytest.DataFrame(payload))
		case tunnelv1.Operation_OPERATION_CHAT_STREAM:
			payload, err := tunnelwire.MarshalChatEvent(runtime.ChatEvent{
				ID:    "chat-1",
				Delta: runtime.ChatMessageDelta{Role: "assistant", Content: "served by " + source},
			})
			if err != nil {
				return err
			}
			return reply(gatewaytest.DataFrame(payload))
		case tunnelv1.Operation_OPERATION_EMBED:
			payload, err := tunnelwire.MarshalEmbeddingResponse(runtime.EmbeddingResponse{
				Data: []runtime.Embedding{{Index: 0, Vector: []float32{1}}},
			})
			if err != nil {
				return err
			}
			return reply(gatewaytest.DataFrame(payload))
		case tunnelv1.Operation_OPERATION_RERANK:
			payload, err := tunnelwire.MarshalRerankResponse(runtime.RerankResponse{
				Results: []runtime.RerankResult{{Index: 0, Score: 1}},
			})
			if err != nil {
				return err
			}
			return reply(gatewaytest.DataFrame(payload))
		}
		return errors.New("unsupported operation")
	}
}

// failingHandler always answers with a retryable wire error, simulating a
// node whose Control is up but whose backend rejects Serve — the
// "接受 Control 但拒绝 Serve" fault tunnel/README.md phase 7 lists.
func failingHandler(count *atomic.Int32) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if count != nil {
			count.Add(1)
		}
		return &gatewaytest.WireError{Code: "upstream_error", Message: "backend down", Retryable: true}
	}
}

// nonRetryableHandler always answers with a non-retryable wire error.
func nonRetryableHandler(count *atomic.Int32) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if count != nil {
			count.Add(1)
		}
		return &gatewaytest.WireError{Code: "protocol_error", Message: "bad request", Retryable: false}
	}
}

// streamThenFailHandler delivers one ChatEvent, then ends the stream with a
// retryable wire error — simulating the backend dying mid-stream, after the
// response has already been committed to the caller.
func streamThenFailHandler(count *atomic.Int32) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if count != nil {
			count.Add(1)
		}
		payload, err := tunnelwire.MarshalChatEvent(runtime.ChatEvent{
			ID:    "chat-1",
			Delta: runtime.ChatMessageDelta{Role: "assistant", Content: "first"},
		})
		if err != nil {
			return err
		}
		if err := reply(gatewaytest.DataFrame(payload)); err != nil {
			return err
		}
		return &gatewaytest.WireError{Code: "upstream_error", Message: "backend died mid-stream", Retryable: true}
	}
}

func TestChatPicksTheMoreIdleNode(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var lessIdleCount, moreIdleCount atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", &lessIdleCount))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		chatHandler("node-b", &moreIdleCount), chatHandler("node-b", &moreIdleCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{
		Model:    "qwen3:8b",
		Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if candidate.NodeID != "node-b" {
		t.Errorf("candidate.NodeID = %q, want node-b (2 idle slots vs 1)", candidate.NodeID)
	}
	if resp.Message.Content != "served by node-b" {
		t.Errorf("content = %q, want %q", resp.Message.Content, "served by node-b")
	}
	if lessIdleCount.Load() != 0 {
		t.Errorf("the less-idle node was contacted %d times, want 0", lessIdleCount.Load())
	}
}

// TestChatPicksTheLessQueuedNodeWhenIdleTies covers the P2 realtime-
// utilization ranking signal (STATUS.md): when two candidates report the
// same idle slot count, pickBy prefers the one with less reported queue
// occupancy instead of leaving the tie to inflight alone — this is the
// signal a single-job-at-a-time backend like ComfyUI needs because its idle
// count alone cannot tell a busy instance from a free one (see the
// necessity assessment in
// docs/superpowers/specs/2026-09-16-p2-realtime-utilization-necessity-design.md).
//
// TestChatPicksTheLessQueuedNodeWhenIdleTies 覆盖 P2 实时利用率排序信号
// （STATUS.md）：两个候选上报相同的空闲槽数时，pickBy 优先选择上报队列占用更低的
// 那个，而不是把平局完全留给 inflight——这正是 ComfyUI 这种同一时间只跑一个任务的
// 后端所需要的信号，因为单靠它的空闲槽数无法区分忙碌实例和空闲实例（详见必要性
// 评估文档 docs/superpowers/specs/2026-09-16-p2-realtime-utilization-necessity-design.md）。
func TestChatPicksTheLessQueuedNodeWhenIdleTies(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var busyCount, freeCount atomic.Int32

	busySnap := chatCapableSnapshot("backend-1", "qwen3:8b")
	busySnap.Health = runtime.HealthReport{QueueRunning: 1, QueuePending: 3}
	freeSnap := chatCapableSnapshot("backend-1", "qwen3:8b")

	connectNode(t, h, "node-busy", "backend-1", busySnap, chatHandler("node-busy", &busyCount))
	connectNode(t, h, "node-free", "backend-1", freeSnap, chatHandler("node-free", &freeCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{
		Model:    "qwen3:8b",
		Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if candidate.NodeID != "node-free" {
		t.Errorf("candidate.NodeID = %q, want node-free (equal idle, lower queue occupancy)", candidate.NodeID)
	}
	if resp.Message.Content != "served by node-free" {
		t.Errorf("content = %q, want %q", resp.Message.Content, "served by node-free")
	}
	if busyCount.Load() != 0 {
		t.Errorf("the busier node was contacted %d times, want 0", busyCount.Load())
	}
}

// TestChatExcludesANodeUnderOperatorMaintenance covers STATUS.md's P01: a
// node_id the Registry has put under maintenance must not receive new
// dispatch, even though its Control stream stays up and it would otherwise
// be the only capable node.
func TestChatExcludesANodeUnderOperatorMaintenance(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var maintenanceCount, healthyCount atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", &maintenanceCount))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-b", &healthyCount))

	h.Srv.SetRoster(&tunnelv1.GatewayRoster{Version: 1, MaintenanceNodeIds: []string{"node-a"}})
	gatewaytest.WaitFor(t, "node-a to report maintenance", func() bool {
		info, _ := h.Srv.Node("node-a")
		return info.Maintenance
	})

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	for i := range 5 {
		resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{
			Model:    "qwen3:8b",
			Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}},
		})
		if err != nil {
			t.Fatalf("call %d: Chat: %v", i+1, err)
		}
		if candidate.NodeID != "node-b" {
			t.Errorf("call %d: candidate.NodeID = %q, want node-b (node-a is under maintenance)", i+1, candidate.NodeID)
		}
		if resp.Message.Content != "served by node-b" {
			t.Errorf("call %d: content = %q, want %q", i+1, resp.Message.Content, "served by node-b")
		}
		gatewaytest.WaitFor(t, "node-b's slot to re-park", func() bool {
			return gatewaytest.IdleCount(h, "node-b") == 1
		})
	}
	if maintenanceCount.Load() != 0 {
		t.Errorf("the maintenance node was contacted %d times, want 0", maintenanceCount.Load())
	}
	if healthyCount.Load() != 5 {
		t.Errorf("the healthy node was contacted %d times, want 5", healthyCount.Load())
	}
}

func TestChatReturnsErrNoCapableNodeForAnUnknownModel(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", nil))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	_, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "does-not-exist"})
	if !errors.Is(err, scheduler.ErrNoCapableNode) {
		t.Errorf("err = %v, want ErrNoCapableNode", err)
	}
}

func TestChatRetriesOnARetryableFailure(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var failingCount, workingCount atomic.Int32
	// node-a has more idle capacity, so it is tried first and fails.
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		failingHandler(&failingCount), failingHandler(&failingCount))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-b", &workingCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if candidate.NodeID != "node-b" || resp.Message.Content != "served by node-b" {
		t.Errorf("Chat did not fail over to node-b: candidate=%+v content=%q", candidate, resp.Message.Content)
	}
	if failingCount.Load() != 1 {
		t.Errorf("the failing node was contacted %d times, want 1", failingCount.Load())
	}
}

func TestChatDoesNotRetryANonRetryableFailure(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var failingCount, workingCount atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		nonRetryableHandler(&failingCount), nonRetryableHandler(&failingCount))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-b", &workingCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	_, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err == nil {
		t.Fatal("Chat succeeded, want the non-retryable error")
	}
	if candidate.NodeID != "node-a" {
		t.Errorf("candidate.NodeID = %q, want node-a", candidate.NodeID)
	}
	if workingCount.Load() != 0 {
		t.Errorf("node-b was contacted %d times after a non-retryable failure, want 0", workingCount.Load())
	}
}

func TestChatStreamRetriesBeforeTheFirstEventButNotAfter(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var failingCount, workingCount atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		failingHandler(&failingCount), failingHandler(&failingCount))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), streamThenFailHandler(&workingCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	stream, candidate, err := sched.ChatStream(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	defer stream.Close()
	if candidate.NodeID != "node-b" {
		t.Fatalf("candidate.NodeID = %q, want node-b (node-a should have failed and been retried)", candidate.NodeID)
	}
	if failingCount.Load() != 1 {
		t.Errorf("node-a was contacted %d times, want 1", failingCount.Load())
	}

	first, err := stream.Recv()
	if err != nil {
		t.Fatalf("first Recv: %v", err)
	}
	if first.Delta.Content != "first" {
		t.Errorf("first event content = %q, want %q", first.Delta.Content, "first")
	}
	if !stream.Committed() {
		t.Error("Committed() is false after the first event was delivered")
	}

	if _, err := stream.Recv(); err == nil {
		t.Error("second Recv succeeded, want the scripted mid-stream failure")
	}
	if workingCount.Load() != 1 {
		t.Errorf("node-b was contacted %d times, want 1 (no retry once committed)", workingCount.Load())
	}
}

func TestChatStreamEmptyResponseIsNotAnError(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
			return nil
		})

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	stream, _, err := sched.ChatStream(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	defer stream.Close()
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("Recv = %v, want io.EOF", err)
	}
}

func TestEmbedDispatches(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "nomic-embed"), chatHandler("node-a", nil))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	resp, candidate, err := sched.Embed(context.Background(), runtime.EmbeddingRequest{Model: "nomic-embed", Input: []string{"x"}})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if candidate.NodeID != "node-a" {
		t.Errorf("candidate.NodeID = %q, want node-a", candidate.NodeID)
	}
	if len(resp.Data) != 1 {
		t.Errorf("Data = %v, want one embedding", resp.Data)
	}
}

func TestRerankDispatches(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	snap := chatCapableSnapshot("backend-1", "rerank-1")
	snap.Discovery.Models[0].Capabilities[runtime.CapabilityRerank] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
	connectNode(t, h, "node-a", "backend-1", snap, chatHandler("node-a", nil))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	resp, candidate, err := sched.Rerank(context.Background(), runtime.RerankRequest{Model: "rerank-1", Query: "q", Documents: []string{"a"}})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if candidate.NodeID != "node-a" {
		t.Errorf("candidate.NodeID = %q, want node-a", candidate.NodeID)
	}
	if len(resp.Results) != 1 {
		t.Errorf("Results = %v, want one result", resp.Results)
	}
}

// transcribeHandler answers OPERATION_AUDIO_TRANSCRIBE with the audio bytes
// it received, tagged with source, so a test can tell which node served the
// request and that the bytes survived DataChunk framing.
func transcribeHandler(source string) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if req.GetOperation() != tunnelv1.Operation_OPERATION_AUDIO_TRANSCRIBE {
			return errors.New("unsupported operation")
		}
		var joined []byte
		for _, chunk := range body {
			joined = append(joined, chunk...)
		}
		payload, err := tunnelwire.MarshalAudioTranscriptionResponse(runtime.AudioTranscriptionResponse{
			Text: "served by " + source + ": " + string(joined),
		})
		if err != nil {
			return err
		}
		return reply(gatewaytest.DataFrame(payload))
	}
}

// connectTranscriptionNode wires up nodeID with a bulk slot, since
// AUDIO_TRANSCRIBE travels on SLOT_CLASS_BULK (tunnelserver's classFor) —
// unlike connectNode's inference-only slots, which a transcription request
// would never be dispatched to.
func connectTranscriptionNode(t *testing.T, h *gatewaytest.Harness, nodeID, runtimeID, model string) {
	t.Helper()
	snap := chatCapableSnapshot(runtimeID, model)
	snap.Discovery.Models[0].Capabilities[runtime.CapabilityAudioTranscription] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}

	c := h.Connect(nodeID, runtimeID)
	c.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Full:       true,
		ReportedAt: timestamppb.New(h.Clock.Now()),
		Snapshots:  tunnelwire.SnapshotsToProto([]runtime.Snapshot{snap}),
	}}})
	h.OpenSlot(nodeID, tunnelv1.SlotClass_SLOT_CLASS_BULK, nodeID+"-bulk-0", transcribeHandler(nodeID))
	gatewaytest.WaitFor(t, "bulk slot to park on "+nodeID, func() bool {
		info, _ := h.Srv.Node(nodeID)
		return info.IdleSlots[tunnelv1.SlotClass_SLOT_CLASS_BULK] == 1
	})
	gatewaytest.WaitFor(t, "inventory to arrive on "+nodeID, func() bool {
		info, _ := h.Srv.Node(nodeID)
		return len(info.Runtimes) == 1
	})
}

func TestTranscribeDispatchesToACandidateAndStreamsTheAudio(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectTranscriptionNode(t, h, "node-a", "backend-1", "whisper-1")

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	candidates := sched.TranscriptionCandidates(context.Background(), "whisper-1")
	if len(candidates) != 1 {
		t.Fatalf("TranscriptionCandidates = %v, want 1", candidates)
	}

	resp, err := sched.Transcribe(context.Background(), candidates[0],
		runtime.AudioTranscriptionRequest{Model: "whisper-1", Filename: "clip.mp3", Task: runtime.AudioTaskTranscribe},
		strings.NewReader("fake audio"))
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if resp.Text != "served by node-a: fake audio" {
		t.Errorf("Text = %q, want the Agent's echo tagged with node-a", resp.Text)
	}
}

func TestTranscriptionCandidatesEmptyForAModelWithoutTheCapability(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	// chatCapableSnapshot's model never advertises CapabilityAudioTranscription.
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", nil))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	if candidates := sched.TranscriptionCandidates(context.Background(), "qwen3:8b"); len(candidates) != 0 {
		t.Errorf("TranscriptionCandidates = %v, want none for a model never discovered as transcription-capable", candidates)
	}
}

func TestModelsAggregatesAcrossNodesAndDeduplicates(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", nil))
	connectNode(t, h, "node-b", "backend-1", chatCapableSnapshot("backend-1", "gemma3:27b"), chatHandler("node-b", nil))
	// A second node also serving qwen3:8b must not produce a duplicate entry.
	connectNode(t, h, "node-c", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-c", nil))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	models := sched.Models(context.Background())
	if len(models) != 2 {
		t.Fatalf("Models = %v, want 2 distinct models", models)
	}
	if models[0].ID != "gemma3:27b" || models[1].ID != "qwen3:8b" {
		t.Errorf("Models = %v, want [gemma3:27b qwen3:8b] sorted", models)
	}
}

// flakyThenWorkingHandler answers the first failThreshold requests with a
// retryable upstream error, then answers every request after that as a
// normal chatHandler would — simulating a node that comes back after being
// briefly broken.
func flakyThenWorkingHandler(source string, failThreshold int32, count *atomic.Int32) gatewaytest.SlotHandler {
	working := chatHandler(source, nil)
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		n := count.Add(1)
		if n <= failThreshold {
			return &gatewaytest.WireError{Code: "upstream_error", Message: "backend down", Retryable: true}
		}
		return working(req, body, reply)
	}
}

// backpressureHandler always answers with a backpressure wire error, the
// congestion signal that must never trip a breaker.
func backpressureHandler(count *atomic.Int32) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if count != nil {
			count.Add(1)
		}
		return &gatewaytest.WireError{Code: "backpressure", Message: "no idle slot", Retryable: true}
	}
}

func TestChatSkipsANodeAfterItsBreakerTrips(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var failCount atomic.Int32
	// A single node so the breaker's effect is unambiguous: once it trips,
	// there is nothing else candidates() could have picked instead.
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), failingHandler(&failCount))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, FailureThreshold: 2})
	for i := range 2 {
		_, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
		if err == nil {
			t.Fatalf("call %d: Chat succeeded, want the scripted upstream_error", i+1)
		}
	}
	if got := failCount.Load(); got != 2 {
		t.Fatalf("node-a was contacted %d times before the trip, want exactly 2", got)
	}

	_, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if !errors.Is(err, scheduler.ErrModelUnavailable) {
		t.Fatalf("Chat after the trip = %v, want ErrModelUnavailable (the only candidate should be excluded, but the model still exists)", err)
	}
	if got := failCount.Load(); got != 2 {
		t.Errorf("node-a was contacted again after tripping (count=%d), want it skipped entirely", got)
	}
}

func TestChatRecoversAfterTheCooldownOnceAProbeSucceeds(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var count atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"),
		flakyThenWorkingHandler("node-a", 2, &count))

	sched := scheduler.New(h.Srv, scheduler.Config{
		Clock: h.Clock, FailureThreshold: 2, BaseCooldown: 10 * time.Second, MaxCooldown: time.Minute,
	})
	// The node has one slot, which re-parks asynchronously after each reply;
	// wait for it between sequential calls so a call never races ahead and
	// sees a spurious "no idle slot" instead of what the breaker decided.
	waitForSlot := func() {
		t.Helper()
		gatewaytest.WaitFor(t, "node-a's slot to re-park", func() bool { return gatewaytest.IdleCount(h, "node-a") == 1 })
	}
	waitForSlot()
	for range 2 {
		if _, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"}); err == nil {
			t.Fatal("Chat succeeded before the handler was scripted to recover")
		}
		waitForSlot()
	}

	// Breaker is open now; too early to probe.
	if _, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"}); !errors.Is(err, scheduler.ErrModelUnavailable) {
		t.Fatalf("Chat during the cooldown = %v, want ErrModelUnavailable", err)
	}

	h.Clock.Advance(10 * time.Second)
	resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("Chat after the cooldown elapsed: %v", err)
	}
	if candidate.NodeID != "node-a" || resp.Message.Content != "served by node-a" {
		t.Errorf("recovered call did not reach node-a: candidate=%+v content=%q", candidate, resp.Message.Content)
	}
	waitForSlot()

	// Fully recovered: further calls must not be excluded again.
	if _, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"}); err != nil {
		t.Errorf("Chat after recovery: %v, want success", err)
	}
}

func TestChatBackpressureNeverTripsTheBreaker(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var count atomic.Int32
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), backpressureHandler(&count))

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, FailureThreshold: 2})
	for i := range 10 {
		// Ready follows ResponseEnd asynchronously. Only the handler should return backpressure here.
		gatewaytest.WaitFor(t, "node-a's slot to re-park", func() bool { return gatewaytest.IdleCount(h, "node-a") == 1 })
		_, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
		var rtErr *runtime.RuntimeError
		if !errors.As(err, &rtErr) || rtErr.Code != runtime.ErrorBackpressure {
			t.Fatalf("call %d: err = %v, want a backpressure RuntimeError (breaker must never intercept it)", i+1, err)
		}
	}
	if got := count.Load(); got != 10 {
		t.Errorf("node-a was contacted %d times, want all 10 (backpressure must never exclude the node)", got)
	}
}

func TestCandidatesExcludeAnUnhealthyRuntimeAndReadmitItOnRecovery(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var count atomic.Int32
	unhealthy := chatCapableSnapshot("backend-1", "qwen3:8b")
	unhealthy.State = runtime.StateUnhealthy

	c := h.Connect("node-a", "backend-1")
	c.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Full:       true,
		ReportedAt: timestamppb.New(h.Clock.Now()),
		Snapshots:  tunnelwire.SnapshotsToProto([]runtime.Snapshot{unhealthy}),
	}}})
	h.OpenSlot("node-a", tunnelv1.SlotClass_SLOT_CLASS_INFERENCE, "node-a-slot-0", chatHandler("node-a", &count))
	gatewaytest.WaitFor(t, "slot to park on node-a", func() bool { return gatewaytest.IdleCount(h, "node-a") == 1 })
	gatewaytest.WaitFor(t, "inventory to arrive on node-a", func() bool {
		info, _ := h.Srv.Node("node-a")
		return len(info.Runtimes) == 1
	})

	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	if _, _, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"}); !errors.Is(err, scheduler.ErrModelUnavailable) {
		t.Fatalf("Chat against an unhealthy runtime = %v, want ErrModelUnavailable", err)
	}
	if got := count.Load(); got != 0 {
		t.Errorf("the unhealthy node was contacted %d times, want 0", got)
	}

	healthy := chatCapableSnapshot("backend-1", "qwen3:8b")
	c.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Full:       true,
		ReportedAt: timestamppb.New(h.Clock.Now()),
		Snapshots:  tunnelwire.SnapshotsToProto([]runtime.Snapshot{healthy}),
	}}})
	gatewaytest.WaitFor(t, "node-a to report healthy", func() bool {
		info, _ := h.Srv.Node("node-a")
		return len(info.Runtimes) == 1 && info.Runtimes[0].State == runtime.StateHealthy
	})

	resp, candidate, err := sched.Chat(context.Background(), runtime.ChatRequest{Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("Chat after recovery: %v", err)
	}
	if candidate.NodeID != "node-a" || resp.Message.Content != "served by node-a" {
		t.Errorf("recovered call did not reach node-a: candidate=%+v content=%q", candidate, resp.Message.Content)
	}
}

func TestChatLogsDispatchDecisionWithRequestID(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler("node-a", nil))
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, Logger: logger})

	ctx := reqid.WithValue(context.Background(), "sched-req-id")
	if _, _, err := sched.Chat(ctx, runtime.ChatRequest{Model: "qwen3:8b"}); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	if !strings.Contains(buf.String(), "sched-req-id") {
		t.Errorf("scheduler log = %q, want it to contain the ctx request_id", buf.String())
	}
}
func TestRestrictedClaudeAccountStopsDispatchUntilCleared(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	client := h.Connect("node-a", "claude-a")
	snapshot := chatCapableSnapshot("claude-a", "sonnet")
	snapshot.Descriptor.Kind = runtime.KindClaude
	snapshot.Discovery.Models[0].Capabilities = runtime.CapabilitySet{runtime.CapabilityMessages: {Level: runtime.SupportSupported}}
	client.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Full: true, ReportedAt: timestamppb.New(h.Clock.Now()), Snapshots: tunnelwire.SnapshotsToProto([]runtime.Snapshot{snapshot}),
	}}})
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	candidates := func() []scheduler.Candidate { return sched.MessagesCandidates(t.Context(), "sonnet") }
	gatewaytest.WaitFor(t, "Claude discovery", func() bool { return len(candidates()) == 1 })
	target := candidates()[0]
	send := func(id, status string) {
		client.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_CliUsage{CliUsage: tunnelwire.CLIUsageReportToProto([]cliusagestatus.Account{{RuntimeID: id, Kind: runtime.KindClaude, Status: status}})}})
		gatewaytest.WaitFor(t, "CLI status", func() bool {
			info, _ := h.Srv.Node("node-a")
			return len(info.CLIUsage) == 1 && info.CLIUsage[0].Status == status && info.CLIUsage[0].RuntimeID == id
		})
	}
	send("claude-b", "restricted")
	if len(candidates()) != 1 {
		t.Fatal("sibling login blocked")
	}
	send("claude-a", "restricted")
	if len(candidates()) != 0 {
		t.Fatal("held account was still a candidate")
	}
	if _, err := sched.MessagesContinue(t.Context(), target, runtime.MessagesRequest{Model: "sonnet"}); !errors.Is(err, scheduler.ErrModelUnavailable) {
		t.Fatalf("continuation: %v", err)
	}
	send("claude-a", "pending")
	if len(candidates()) != 1 {
		t.Fatal("held account not readmitted")
	}
}

// Both candidates drop the tunnel after receiving the complete request.
// Neither has returned its first event, but inference may already be running.
func TestMessagesLostTunnelDispatchCount(t *testing.T) {
	for _, tc := range []struct {
		kind runtime.Kind
		want int32
	}{
		{runtime.KindClaude, 1}, {runtime.KindAntigravity, 1}, {runtime.KindCodex, 1}, {runtime.KindGeminiCLI, 1}, {runtime.KindAnthropic, 2},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			var calls atomic.Int32
			for _, node := range []string{"node-a", "node-b", "node-c"} {
				snap := chatCapableSnapshot("backend", "sonnet")
				snap.Descriptor.Kind = tc.kind
				snap.Discovery.Models[0].Capabilities = runtime.CapabilitySet{runtime.CapabilityMessages: {Level: runtime.SupportSupported}}
				connectNode(t, h, node, "backend", snap)
				ready := make(chan *gatewaytest.AgentSlot, 1)
				ready <- h.OpenSlot(node, tunnelv1.SlotClass_SLOT_CLASS_INFERENCE, node+"-slot", func(_ *tunnelv1.RequestHeaders, _ [][]byte, _ func(*tunnelv1.AgentFrame) error) error {
					calls.Add(1)
					(<-ready).Stream.Break(io.ErrUnexpectedEOF)
					return nil
				})
				gatewaytest.WaitFor(t, "slot ready", func() bool { return gatewaytest.IdleCount(h, node) == 1 })
			}
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, _, err := sched.MessagesStart(ctx, runtime.MessagesRequest{Model: "sonnet", TenantID: "tenant", KeyID: "key", JSON: []byte("{\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"max_tokens\":16}")})
			if !errors.Is(err, tunnelserver.ErrSlotClosed) || calls.Load() != tc.want {
				t.Fatalf("dispatches=%d want=%d error=%v", calls.Load(), tc.want, err)
			}
		})
	}
}

func TestManagedCLIDispatchThroughTunnel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		kind      runtime.Kind
		operation string
		code      runtime.ErrorCode
		status    int32
		second    bool
	}{
		{"codex-chat", runtime.KindCodex, "chat", runtime.ErrorRateLimited, 429, false},
		{"codex-stream", runtime.KindCodex, "stream", runtime.ErrorUpstream, 503, false},
		{"codex-image", runtime.KindCodex, "image", runtime.ErrorRateLimited, 429, false},
		{"agy-stream", runtime.KindAntigravity, "stream", runtime.ErrorRateLimited, 429, false},
		{"agy-saturation", runtime.KindAntigravity, "chat", runtime.ErrorBackpressure, 0, true},
		{"gemini-image", runtime.KindGeminiCLI, "image", runtime.ErrorRateLimited, 429, false},
		{"gemini-overload", runtime.KindGeminiCLI, "image", runtime.ErrorUpstream, 503, false},
		{"gemini-saturation", runtime.KindGeminiCLI, "image", runtime.ErrorBackpressure, 429, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			var calls atomic.Int32
			snap := chatCapableSnapshot("cli", "model")
			snap.Descriptor.Kind = tc.kind
			snap.Discovery.Models[0].Capabilities[runtime.CapabilityImageGeneration] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
			handler := func(_ *tunnelv1.RequestHeaders, _ [][]byte, _ func(*tunnelv1.AgentFrame) error) error {
				n := calls.Add(1)
				// Deliberately omit Kind and set the legacy retry flag.
				return &gatewaytest.WireError{Code: string(tc.code), StatusCode: tc.status, Message: "SECRET /private", Retryable: true, RetryAfter: time.Minute / time.Duration(n)}
			}
			connectNode(t, h, "node-a", "cli", snap, handler, handler)
			connectNode(t, h, "node-b", "cli", snap, handler)
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
			run := func() error {
				var err error
				switch tc.operation {
				case "chat":
					_, _, err = sched.Chat(t.Context(), runtime.ChatRequest{Model: "model"})
				case "stream":
					_, _, err = sched.ChatStream(t.Context(), runtime.ChatRequest{Model: "model"})
				case "image":
					_, _, _, err = sched.GenerateImage(t.Context(), runtime.ImageRequest{Model: "model", Prompt: "test"})
				}
				return err
			}
			var re *runtime.RuntimeError
			err := run()
			if !errors.As(err, &re) || re.Kind != tc.kind || re.Code != tc.code || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("first: %v", err)
			}
			want := int32(1)
			if tc.second {
				want = 2
			}
			if calls.Load() != want {
				t.Fatalf("dispatches=%d, want %d", calls.Load(), want)
			}
			if tc.code == runtime.ErrorRateLimited {
				if re.RetryAfter != time.Minute {
					t.Fatalf("initial wait=%v", re.RetryAfter)
				}
				if err = run(); !errors.As(err, &re) || calls.Load() != 2 || re.RetryAfter != 30*time.Second {
					t.Fatalf("second: %v calls=%d", err, calls.Load())
				}
				if err = run(); !errors.As(err, &re) || calls.Load() != 2 || re.Operation != "schedule" || re.RetryAfter != 30*time.Second {
					t.Fatalf("all cooling: %+v calls=%d", re, calls.Load())
				}
			}
		})
	}
}

func TestOpenAIImageFailureDoesNotReplay(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var calls atomic.Int32
	snap := chatCapableSnapshot("openai", "gpt-image-2")
	snap.Descriptor.Kind = runtime.KindOpenAI
	snap.Discovery.Models[0].Capabilities = runtime.CapabilitySet{runtime.CapabilityImageGeneration: {Level: runtime.SupportSupported}}
	handle := func(_ *tunnelv1.RequestHeaders, _ [][]byte, _ func(*tunnelv1.AgentFrame) error) error {
		calls.Add(1)
		return &gatewaytest.WireError{Code: string(runtime.ErrorUpstream), StatusCode: 503, Retryable: true}
	}
	connectNode(t, h, "first", "openai", snap, handle)
	connectNode(t, h, "second", "openai", snap, handle)
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	_, _, _, err := sched.GenerateImage(t.Context(), runtime.ImageRequest{Model: "gpt-image-2", Prompt: "sky"})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("result %v, dispatched %d times", err, calls.Load())
	}
}
