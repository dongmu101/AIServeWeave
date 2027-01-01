package scheduler_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

const ownNode = nodeaccess.TenantNodePrefix + "tenant." + "0123456789abcdef0123456789abcdef"

// hostedSnapshot is a hosted account of kind serving model with chat, images
// and video.
//
// hostedSnapshot 是一个 kind 类托管账号的快照，以聊天、图像与视频提供 model。
func hostedSnapshot(kind runtime.Kind, model string) runtime.Snapshot {
	snap := chatCapableSnapshot("rt", model)
	snap.Descriptor.Kind = kind
	for _, c := range []runtime.Capability{runtime.CapabilityImageGeneration, runtime.CapabilityVideoGeneration} {
		snap.Discovery.Models[0].Capabilities[c] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
	}
	return snap
}

// failing answers every request with err and counts the attempts.
//
// failing 对每个请求都返回 err，并统计尝试次数。
func failing(count *atomic.Int32, err error) gatewaytest.SlotHandler {
	return func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
		count.Add(1)
		return err
	}
}

func repeat(h gatewaytest.SlotHandler, n int) []gatewaytest.SlotHandler {
	out := make([]gatewaytest.SlotHandler, n)
	for i := range out {
		out[i] = h
	}
	return out
}

func asTenant(id string) context.Context {
	return scheduler.WithNodeAccess(context.Background(), id, nodeaccess.Policy{})
}

func TestOwnHostedAccountIsPreferred(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   runtime.Kind
		tenant string
		want   map[string]bool // nodes that may be chosen / 可能被选中的节点
	}{
		{"own account excludes the platform", runtime.KindQwen, "tenant", map[string]bool{ownNode: true}},
		{"another tenant uses the platform", runtime.KindQwen, "other", map[string]bool{"platform": true}},
		{"other backends keep sharing load", runtime.KindOllama, "tenant", map[string]bool{ownNode: true, "platform": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			connectNode(t, h, "platform", "rt", hostedSnapshot(tc.kind, "m"))
			connectNode(t, h, ownNode, "rt", hostedSnapshot(tc.kind, "m"))
			s := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
			for name, candidates := range map[string][]scheduler.Candidate{
				"chat":  s.ChatStreamCandidates(asTenant(tc.tenant), "m"),
				"image": s.ImageCandidates(asTenant(tc.tenant), "m"),
				"video": s.VideoCandidates(asTenant(tc.tenant), "m"),
			} {
				if len(candidates) != len(tc.want) {
					t.Errorf("%s: candidates = %+v, want %v", name, candidates, tc.want)
				}
				for _, c := range candidates {
					if !tc.want[c.NodeID] {
						t.Errorf("%s: %s must not be a candidate", name, c.NodeID)
					}
				}
			}
			if got := s.Models(asTenant(tc.tenant)); len(got) != 1 {
				t.Errorf("Models = %+v", got)
			}
		})
	}
}

// A failing own account must not fall through to the platform, not even once
// its breaker opens; taking the node out of service does hand over.
//
// 自有账号失败时不得转到平台，哪怕它的熔断已经打开；节点下线之后才会交给平台。
func TestFailingOwnAccountNeverReachesThePlatform(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var own, platform atomic.Int32
	down := &gatewaytest.WireError{Code: string(runtime.ErrorConnection), Retryable: true, Message: "down"}
	connectNode(t, h, ownNode, "rt", hostedSnapshot(runtime.KindQwen, "m"), repeat(failing(&own, down), 6)...)
	connectNode(t, h, "platform", "rt", hostedSnapshot(runtime.KindQwen, "m"), chatHandler("platform", &platform))
	s := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, FailureThreshold: 2})
	for range 4 {
		if _, _, err := s.Chat(asTenant("tenant"), runtime.ChatRequest{Model: "m"}); err == nil {
			t.Fatal("request succeeded on a failing own account")
		}
	}
	if own.Load() != 2 || platform.Load() != 0 {
		t.Fatalf("own = %d, platform = %d, want 2 and 0", own.Load(), platform.Load())
	}
	if _, _, err := s.Chat(asTenant("tenant"), runtime.ChatRequest{Model: "m"}); !errors.Is(err, scheduler.ErrModelUnavailable) {
		t.Fatalf("open breaker error = %v, want ErrModelUnavailable", err)
	}
	if got := s.Models(asTenant("other")); len(got) != 1 {
		t.Fatalf("other tenants lost the platform model: %+v", got)
	}
}

func TestOfflineOwnAccountUsesThePlatform(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	snap := hostedSnapshot(runtime.KindQwen, "m")
	snap.State = runtime.StateUnhealthy
	connectNode(t, h, ownNode, "rt", snap)
	connectNode(t, h, "platform", "rt", hostedSnapshot(runtime.KindQwen, "m"), chatHandler("platform", nil))
	s := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	_, chosen, err := s.Chat(asTenant("tenant"), runtime.ChatRequest{Model: "m"})
	if err != nil || chosen.NodeID != "platform" {
		t.Fatalf("chosen %+v, %v", chosen, err)
	}
}

// An image is paid for before its metadata arrives, so a retryable failure
// must not be replayed on a second platform account.
//
// 图像在元数据返回前就已计费，因此可重试的失败也不得在第二个平台账号上重放。
func TestHostedImageIsNeverReplayed(t *testing.T) {
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	var calls atomic.Int32
	down := &gatewaytest.WireError{Code: string(runtime.ErrorConnection), Retryable: true, Message: "lost"}
	connectNode(t, h, "one", "rt", hostedSnapshot(runtime.KindQwen, "m"), failing(&calls, down))
	connectNode(t, h, "two", "rt", hostedSnapshot(runtime.KindQwen, "m"), failing(&calls, down))
	s := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	if _, _, _, err := s.GenerateImage(asTenant("tenant"), runtime.ImageRequest{Model: "m", Prompt: "p"}); err == nil {
		t.Fatal("no error")
	}
	if calls.Load() != 1 {
		t.Fatalf("image was requested %d times", calls.Load())
	}
}
