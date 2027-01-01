package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

const hostedOwnNode = nodeaccess.TenantNodePrefix + "tnt_1.0123456789abcdef0123456789abcdef"

var fakeMP4 = append([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), bytes.Repeat([]byte("v"), 4096)...)

// hostedNode stands in for an Agent's hosted provider account behind the
// real tunnel dispatcher: what it receives crossed the tunnel, and what it
// answers crosses it back.
//
// hostedNode 替代 Agent 上的托管供应商账号，位于真实的隧道派发器之后：它收到的内容经过了
// 隧道，它的答复也会再经过一次。
type hostedNode struct {
	runtime.WorkflowRuntime
	runtime.InferenceRuntime

	mu        sync.Mutex
	submitted []runtime.VideoRequest
	cancelled []string
	opened    int

	submitErr error
	statuses  []runtime.WorkflowStatus
	openFails int
}

func (n *hostedNode) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: "ali", Kind: runtime.KindQwen, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", MaxConcurrent: 8}
}
func (n *hostedNode) Probe(context.Context) (runtime.ProbeResult, error)   { panic("unused") }
func (n *hostedNode) Health(context.Context) (runtime.HealthReport, error) { panic("unused") }
func (n *hostedNode) Discover(context.Context) (runtime.Discovery, error) {
	panic("unused")
}
func (n *hostedNode) Close() error { return nil }

func (n *hostedNode) Submit(_ context.Context, req runtime.WorkflowRequest) (runtime.WorkflowRun, error) {
	var video runtime.VideoRequest
	if err := json.Unmarshal(req.Template, &video); err != nil {
		return runtime.WorkflowRun{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.submitted = append(n.submitted, video)
	return runtime.WorkflowRun{ID: "task-1", RuntimeID: "ali"}, n.submitErr
}

func (n *hostedNode) Status(context.Context, string) (runtime.WorkflowStatus, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	status := n.statuses[0]
	if len(n.statuses) > 1 {
		n.statuses = n.statuses[1:]
	}
	return status, nil
}

func (n *hostedNode) Cancel(_ context.Context, id string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cancelled = append(n.cancelled, id)
	return &runtime.RuntimeError{Code: runtime.ErrorCancelUnsupported, Message: "running", Cause: runtime.ErrCancelUnsupported}
}

func (n *hostedNode) OpenArtifact(_ context.Context, ref runtime.ArtifactRef) (runtime.Artifact, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.opened++; n.opened <= n.openFails || ref != runtime.VideoArtifact("task-1") {
		return runtime.Artifact{}, &runtime.RuntimeError{Code: runtime.ErrorUpstream, Message: "lost"}
	}
	return runtime.Artifact{Ref: ref, ContentType: "video/mp4", Size: int64(len(fakeMP4)), Body: io.NopCloser(bytes.NewReader(fakeMP4))}, nil
}

func (n *hostedNode) Rerank(_ context.Context, req runtime.RerankRequest) (runtime.RerankResponse, error) {
	return runtime.RerankResponse{Model: req.Model, Results: []runtime.RerankResult{{Index: 0, Score: 1}}, Usage: runtime.Usage{PromptTokens: 9, TotalTokens: 9}}, nil
}

type oneImage struct{ events []runtime.ImageEvent }

func (s *oneImage) Recv() (runtime.ImageEvent, error) {
	if len(s.events) == 0 {
		return runtime.ImageEvent{}, io.EOF
	}
	event := s.events[0]
	s.events = s.events[1:]
	return event, nil
}
func (s *oneImage) Close() error    { return nil }
func (s *oneImage) Committed() bool { return true }

func (n *hostedNode) GenerateImage(context.Context, runtime.ImageRequest) (runtime.Stream[runtime.ImageEvent], error) {
	usage := &runtime.Usage{PromptTokens: 11, CompletionTokens: 22, TotalTokens: 33, Details: map[string]int64{pricing.MeterImage: 1}}
	return &oneImage{events: []runtime.ImageEvent{{Meta: &runtime.ImageMeta{ContentType: "image/png", Size: int64(len(fakePNG)), Usage: usage}}, {Data: fakePNG}}}, nil
}

func (n *hostedNode) submissions() []runtime.VideoRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]runtime.VideoRequest(nil), n.submitted...)
}

type hostedSink func(*v1.AgentFrame) error

func (s hostedSink) Headers(contentType string, size int64) error {
	return s(gatewaytest.HeaderFrame(contentType, size))
}
func (s hostedSink) Data(b []byte) error { return s(gatewaytest.DataFrame(b)) }

func (n *hostedNode) connect(t *testing.T, h *gatewaytest.Harness, nodeID string) {
	t.Helper()
	dispatcher, err := tunnel.NewDispatcher(tunnel.DispatchConfig{Manager: imageManager{rt: n}, Clock: runtime.NewSystemClock(), Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	handler := func(class v1.SlotClass) gatewaytest.SlotHandler {
		return func(header *v1.RequestHeaders, chunks [][]byte, reply func(*v1.AgentFrame) error) error {
			body := make(chan []byte, len(chunks))
			for _, chunk := range chunks {
				body <- chunk
			}
			close(body)
			err := dispatcher.Handle(context.Background(), &tunnel.Request{ID: "hosted", Class: class, Headers: header, Body: body}, hostedSink(reply))
			var rerr *runtime.RuntimeError
			if errors.As(err, &rerr) {
				return &gatewaytest.WireError{Code: string(rerr.Code), Message: rerr.Message, Retryable: rerr.Retryable}
			}
			return err
		}
	}
	model := func(id string, caps ...runtime.Capability) runtime.Model {
		set := runtime.CapabilitySet{}
		for _, c := range caps {
			set[c] = runtime.CapabilityEvidence{Level: runtime.SupportSupported}
		}
		return runtime.Model{ID: id, Capabilities: set}
	}
	snap := runtime.Snapshot{Descriptor: n.Descriptor(), State: runtime.StateHealthy, Discovery: runtime.Discovery{Models: []runtime.Model{
		model("wan2.7-t2v", runtime.CapabilityVideoGeneration), model("wan2.7-i2v", runtime.CapabilityVideoGeneration),
		model("wan3.0-video-prime", runtime.CapabilityVideoGeneration), model("happywan", runtime.CapabilityVideoGeneration),
		model("qwen-image-2.0", runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit), model("qwen3-rerank", runtime.CapabilityRerank),
	}}}
	h.ConnectWithLabels(t, nodeID, "ali", nil, snap, repeatHandler(handler(v1.SlotClass_SLOT_CLASS_INFERENCE), 4)...)
	h.OpenSlot(nodeID, v1.SlotClass_SLOT_CLASS_BULK, nodeID+"-bulk", handler(v1.SlotClass_SLOT_CLASS_BULK))
	h.OpenSlot(nodeID, v1.SlotClass_SLOT_CLASS_BULK, nodeID+"-bulk-2", handler(v1.SlotClass_SLOT_CLASS_BULK))
}

func repeatHandler(h gatewaytest.SlotHandler, n int) []gatewaytest.SlotHandler {
	out := make([]gatewaytest.SlotHandler, n)
	for i := range out {
		out[i] = h
	}
	return out
}

// pollClock runs the 15-second video poll at once and everything else in
// real time.
//
// pollClock 让 15 秒的视频轮询立即到期，其他计时保持真实时间。
type pollClock struct{ runtime.Clock }

func (c pollClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	if d == 15*time.Second {
		d = time.Millisecond
	}
	return c.Clock.NewTimer(d)
}

type pricedFlowStore struct {
	*fakeFlowStore
	prices map[string][]httpapi.StudioPriceItem
}

func (s pricedFlowStore) ModelPrices(_ context.Context, _ httpapi.StudioOwner, models []string) (map[string][]httpapi.StudioPriceItem, error) {
	out := map[string][]httpapi.StudioPriceItem{}
	for _, m := range models {
		if items, ok := s.prices[m]; ok {
			out[m] = items
		}
	}
	return out, nil
}

type fixedArk httpapi.ArkCredential

func (a fixedArk) Ark(context.Context, string) (httpapi.ArkCredential, error) {
	return httpapi.ArkCredential(a), nil
}

type hostedFixture struct {
	t      *testing.T
	front  *httpapi.Server
	h      *gatewaytest.Harness
	ledger *fakeUsageLedger
}

func newHostedFixture(t *testing.T, cfg httpapi.Config) *hostedFixture {
	t.Helper()
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	storage, err := objectstore.NewLocal(objectstore.LocalConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ledger := &fakeUsageLedger{}
	cfg.UsageLedgerClient, cfg.UsageLedgerFlushInterval = ledger, 5*time.Millisecond
	cfg.FileRegistry, cfg.StudioSessions, cfg.ArtifactStorage = projectFileRegistry{}, acceptingSessions(), storage
	cfg.Clock, cfg.Logger = pollClock{runtime.NewSystemClock()}, slog.New(slog.DiscardHandler)
	if cfg.StudioFlows == nil {
		cfg.StudioFlows = newFakeFlowStore()
	}
	front := httpapi.New(scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock}), cfg)
	t.Cleanup(front.Close)
	return &hostedFixture{t: t, front: front, h: h, ledger: ledger}
}

func (f *hostedFixture) call(method, path, contentType string, body io.Reader) (int, []byte) {
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Authorization", "Bearer "+goodSession)
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	f.front.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

type hostedRun struct {
	ID, Status string
	ErrorCode  string `json:"error_code"`
	Steps      []struct {
		Outputs map[string]string
	}
}

// generate starts a generation and waits for it to end.
// generate 启动一次生成并等待其结束。
func (f *hostedFixture) generate(contentType string, body io.Reader) hostedRun {
	f.t.Helper()
	code, raw := f.call(http.MethodPost, "/studio/v1/generations", contentType, body)
	if code != http.StatusAccepted {
		f.t.Fatalf("generation = %d %s", code, raw)
	}
	var run hostedRun
	for range 500 {
		if err := json.Unmarshal(raw, &run); err != nil {
			f.t.Fatal(err)
		}
		if run.Status != "running" && run.Status != "pending" {
			return run
		}
		time.Sleep(5 * time.Millisecond)
		_, raw = f.call(http.MethodGet, "/studio/v1/runs/"+run.ID, "", nil)
	}
	f.t.Fatalf("the run did not end: %s", raw)
	return run
}

// records waits for the ledger to hold want records, then a little longer so
// an unexpected extra one shows.
//
// records 等待账本有 want 条记录，再多等片刻，使意外多出的记录能显现。
func (f *hostedFixture) records(want int) []httpapi.UsageRecord {
	f.t.Helper()
	if want > 0 {
		gatewaytest.WaitFor(f.t, "usage records", func() bool { return len(f.ledger.snapshot()) >= want })
	}
	time.Sleep(20 * time.Millisecond)
	got := f.ledger.snapshot()
	if len(got) != want {
		f.t.Fatalf("usage records = %+v, want %d", got, want)
	}
	return got
}

const videoJSON = `{"kind":"video","params":{"model":"wan2.7-t2v","prompt":"a fox"}}`

func succeededVideo() []runtime.WorkflowStatus {
	return []runtime.WorkflowStatus{{State: runtime.WorkflowPending}, {State: runtime.WorkflowRunning},
		{State: runtime.WorkflowSucceeded, Usage: &runtime.Usage{Details: map[string]int64{"video_second": 5, "video_second.720p": 5}}}}
}

func TestHostedVideoRunsOnItsNodeAndIsLedgered(t *testing.T) {
	f := newHostedFixture(t, httpapi.Config{})
	node := &hostedNode{statuses: succeededVideo(), openFails: 1}
	node.connect(t, f.h, "platform")
	run := f.generate("application/json", strings.NewReader(videoJSON))
	if run.Status != "succeeded" {
		t.Fatalf("run = %+v", run)
	}
	submitted := node.submissions()
	if len(submitted) != 1 || submitted[0].Resolution != "720p" || submitted[0].Duration != 5 || submitted[0].Prompt != "a fox" {
		t.Fatalf("submitted = %+v, want one request with its defaults spelled out", submitted)
	}
	record := f.records(1)[0]
	if record.NodeID != "platform" || record.Model != "wan2.7-t2v" || record.Endpoint != httpapi.UsageEndpointVideoGeneration ||
		record.Details["video_second.720p"] != 5 || record.TotalTokens != 0 || record.TenantID != "tnt_1" || record.UserID != "usr_1" {
		t.Fatalf("record = %+v", record)
	}
	var id string
	for _, step := range run.Steps {
		if step.Outputs["video"] != "" {
			id = step.Outputs["video"]
		}
	}
	if code, got := f.call(http.MethodGet, "/studio/v1/runs/"+run.ID+"/artifacts/"+id, "", nil); code != http.StatusOK || !bytes.Equal(got, fakeMP4) {
		t.Fatalf("artifact %q = %d, %d bytes", id, code, len(got))
	}
}

// The tenant's own account serves the model, so the platform's never sees
// the request, even when the own one fails.
//
// 租户自有账号能提供该模型，因此平台账号从不会收到请求，哪怕自有账号失败。
func TestHostedVideoPrefersTheTenantsOwnAccount(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"works", nil}, {"is busy", &runtime.RuntimeError{Code: runtime.ErrorRateLimited, Retryable: true, Message: "busy"}}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHostedFixture(t, httpapi.Config{})
			own, platform := &hostedNode{statuses: succeededVideo(), submitErr: tc.err}, &hostedNode{statuses: succeededVideo()}
			own.connect(t, f.h, hostedOwnNode)
			platform.connect(t, f.h, "platform")
			run := f.generate("application/json", strings.NewReader(videoJSON))
			if len(own.submissions()) != 1 || len(platform.submissions()) != 0 {
				t.Fatalf("own = %d, platform = %d submissions", len(own.submissions()), len(platform.submissions()))
			}
			if tc.err != nil {
				if run.Status != "failed" || run.ErrorCode != "rate_limited" {
					t.Fatalf("run = %+v", run)
				}
				f.records(0)
				return
			}
			if run.Status != "succeeded" || f.records(1)[0].NodeID != hostedOwnNode {
				t.Fatalf("run = %+v, records = %+v", run, f.ledger.snapshot())
			}
		})
	}
}

// A creation whose fate is unknown may already be a paid video, so it is not
// sent to the second node; one that was certainly refused is.
//
// 结果未知的创建可能已经是一段付费视频，因此不再发给第二个节点；确定被拒绝的才会。
func TestHostedVideoCreationIsNotRepeated(t *testing.T) {
	for _, tc := range []struct {
		code runtime.ErrorCode
		want int
	}{{runtime.ErrorTimeout, 1}, {runtime.ErrorUpstream, 1}, {runtime.ErrorRateLimited, 2}} {
		t.Run(string(tc.code), func(t *testing.T) {
			f := newHostedFixture(t, httpapi.Config{})
			err := &runtime.RuntimeError{Code: tc.code, Retryable: true, Message: "x"}
			one, two := &hostedNode{submitErr: err}, &hostedNode{submitErr: err}
			one.connect(t, f.h, "one")
			two.connect(t, f.h, "two")
			if run := f.generate("application/json", strings.NewReader(videoJSON)); run.Status != "failed" {
				t.Fatalf("run = %+v", run)
			}
			if got := len(one.submissions()) + len(two.submissions()); got != tc.want {
				t.Fatalf("the task was created %d times, want %d", got, tc.want)
			}
			f.records(0)
		})
	}
}

func TestHostedVideoFailureIsNotCharged(t *testing.T) {
	for summary, want := range map[string]string{
		runtime.VideoContentRejected: "content_rejected", runtime.VideoInputRejected + ": InvalidParameter": "invalid_input", "InternalError": "video_generation_failed",
	} {
		t.Run(want, func(t *testing.T) {
			f := newHostedFixture(t, httpapi.Config{})
			node := &hostedNode{statuses: []runtime.WorkflowStatus{{State: runtime.WorkflowFailed, ErrorSummary: summary}}}
			node.connect(t, f.h, "platform")
			if run := f.generate("application/json", strings.NewReader(videoJSON)); run.Status != "failed" || run.ErrorCode != want {
				t.Fatalf("run = %+v", run)
			}
			f.records(0)
		})
	}
}

// What the all-in-one models take reaches the node as it was asked for.
// 全能模型接受的设置按请求原样到达节点。
func TestHostedVideoCarriesTheSettingsOfAllInOneModels(t *testing.T) {
	for params, want := range map[string]runtime.VideoRequest{
		`"model":"happywan","duration":-1,"ratio":"adaptive","resolution":"480p","generate_audio":false`: {Model: "happywan", Duration: -1, Ratio: "adaptive", Resolution: "480p", Silent: true},
		`"model":"wan3.0-video-prime"`: {Model: "wan3.0-video-prime", Duration: 5, Resolution: "720p"},
		`"model":"wan3.0-video-prime","reference_video_urls":["https://x.test/v"],"reference_audio_urls":["https://x.test/a"]`: {Model: "wan3.0-video-prime", Duration: 5, Resolution: "720p",
			ReferenceVideos: []string{"https://x.test/v"}, ReferenceAudios: []string{"https://x.test/a"}},
	} {
		f := newHostedFixture(t, httpapi.Config{})
		node := &hostedNode{statuses: succeededVideo()}
		node.connect(t, f.h, "platform")
		if run := f.generate("application/json", strings.NewReader(`{"kind":"video","params":{"prompt":"a fox",`+params+`}}`)); run.Status != "succeeded" {
			t.Fatalf("%s: run = %+v", params, run)
		}
		want.Prompt = "a fox"
		if got := node.submissions(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s\n got %+v\nwant %+v", params, got, want)
		}
	}
}

func TestHostedVideoRefusesSettingsBeforeAnythingIsPaid(t *testing.T) {
	f := newHostedFixture(t, httpapi.Config{})
	node := &hostedNode{statuses: succeededVideo()}
	node.connect(t, f.h, "platform")
	for params, field := range map[string]string{
		`"resolution":"480p"`:                         "params.resolution",
		`"duration":-1`:                               "params.duration",
		`"ratio":"adaptive"`:                          "params.ratio",
		`"output_format":"mov"`:                       "params.output_format",
		`"generate_audio":false`:                      "params.generate_audio",
		`"reference_audio_urls":["asset://x"]`:        "params.reference_audio_urls",
		`"reference_image_urls":["https://x.test/a"]`: "params.reference_images",
		`"model":"wan2.7-i2v"`:                        "inputs.first_frame",
		`"model":"wan2.7-i2v","reference_video_urls":["https://x.test/a"]`: "inputs.first_frame",
		`"model":"happywan","duration":46`:                                 "params.duration",
		`"model":"wan3.0-video-prime","reference_video_urls":["https://x.test/1","https://x.test/2","https://x.test/3","https://x.test/4","https://x.test/5","https://x.test/6"]`: "params.reference_video_urls",
	} {
		base := `"model":"wan2.7-t2v",`
		if strings.Contains(params, `"model"`) {
			base = ""
		}
		code, raw := f.call(http.MethodPost, "/studio/v1/generations", "application/json",
			strings.NewReader(`{"kind":"video","params":{`+base+`"prompt":"a fox",`+params+`}}`))
		var refusal struct {
			Error  struct{ Code string }
			Issues []struct{ Field string }
		}
		_ = json.Unmarshal(raw, &refusal)
		if code != http.StatusBadRequest || refusal.Error.Code != "invalid_params" || len(refusal.Issues) != 1 || refusal.Issues[0].Field != field {
			t.Errorf("%s = %d %s, want invalid_params on %s", params, code, raw, field)
		}
	}
	if n := len(node.submissions()); n != 0 {
		t.Fatalf("%d refused requests reached the node", n)
	}
}

func TestHostedVideoInlinesItsFirstFrame(t *testing.T) {
	f := newHostedFixture(t, httpapi.Config{})
	node := &hostedNode{statuses: succeededVideo()}
	node.connect(t, f.h, "platform")
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("request", `{"kind":"video","params":{"model":"wan2.7-i2v","prompt":"it waves","ratio":"adaptive"}}`)
	part, _ := mw.CreateFormFile("first_frame", "a.png")
	_, _ = part.Write(fakePNG)
	_ = mw.Close()
	if run := f.generate(mw.FormDataContentType(), &form); run.Status != "succeeded" {
		t.Fatalf("run = %+v", run)
	}
	got := node.submissions()
	if len(got) != 1 || !strings.HasPrefix(got[0].FirstFrame, "data:image/png;base64,") || got[0].Ratio != "" {
		t.Fatalf("submitted = %+v", got)
	}
}

func TestStoppedHostedVideoIsCancelled(t *testing.T) {
	f := newHostedFixture(t, httpapi.Config{})
	node := &hostedNode{statuses: []runtime.WorkflowStatus{{State: runtime.WorkflowRunning}}}
	node.connect(t, f.h, "platform")
	code, raw := f.call(http.MethodPost, "/studio/v1/generations", "application/json", strings.NewReader(videoJSON))
	var run hostedRun
	if err := json.Unmarshal(raw, &run); err != nil || code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	gatewaytest.WaitFor(t, "the task", func() bool { return len(node.submissions()) == 1 })
	if code, raw := f.call(http.MethodPost, "/studio/v1/runs/"+run.ID+"/cancel", "application/json", nil); code >= 300 {
		t.Fatalf("cancel = %d %s", code, raw)
	}
	gatewaytest.WaitFor(t, "the cancellation", func() bool {
		node.mu.Lock()
		defer node.mu.Unlock()
		return len(node.cancelled) == 1 && node.cancelled[0] == "task-1"
	})
	f.records(0)
}

func TestHostedImageAndRerankAreLedgered(t *testing.T) {
	f := newHostedFixture(t, httpapi.Config{Verifier: acceptingVerifier()})
	node := &hostedNode{}
	node.connect(t, f.h, "platform")
	if run := f.generate("application/json", strings.NewReader(`{"kind":"image","params":{"model":"qwen-image-2.0","prompt":"a fox"}}`)); run.Status != "succeeded" {
		t.Fatalf("run = %+v", run)
	}
	record := f.records(1)[0]
	if record.Endpoint != httpapi.UsageEndpointImageGeneration || record.Details[pricing.MeterImage] != 1 || record.PromptTokens != 0 || record.NodeID != "platform" {
		t.Fatalf("record = %+v, want one image and no tokens", record)
	}
	post := func(path, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+goodKey)
		w := httptest.NewRecorder()
		f.front.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
	}
	post("/v1/images/generations", `{"model":"qwen-image-2.0","prompt":"a fox"}`)
	post("/v1/rerank", `{"model":"qwen3-rerank","query":"q","documents":["a"]}`)
	byEndpoint := map[string]httpapi.UsageRecord{}
	for _, r := range f.records(3)[1:] {
		byEndpoint[r.Endpoint] = r
	}
	if r := byEndpoint[httpapi.UsageEndpointImageGeneration]; r.Details[pricing.MeterImage] != 1 || r.KeyID == "" {
		t.Errorf("image record = %+v", r)
	}
	if r := byEndpoint[httpapi.UsageEndpointRerank]; r.PromptTokens != 9 || r.NodeID != "platform" {
		t.Errorf("rerank record = %+v", r)
	}
}

func TestStudioMediaCatalogs(t *testing.T) {
	store := pricedFlowStore{fakeFlowStore: newFakeFlowStore(), prices: map[string][]httpapi.StudioPriceItem{
		"wan2.7-t2v":     {{Meter: "video_second", SaleMicroPerM: 700}, {Meter: "video_second.1080p", SaleMicroPerM: 900}},
		"qwen-image-2.0": {{Meter: "image", SaleMicroPerM: 300}},
		"seedance":       {{Meter: "output", SaleMicroPerM: 50}},
	}}
	type model struct {
		ID, Source, Unit string
		Output           *int64           `json:"output_micro_per_m"`
		Second           map[string]int64 `json:"second_micro_per_m"`
		Image            *int64           `json:"image_micro_per_m"`
		Billed           bool
		Profile          *runtime.VideoProfile
	}
	catalog := func(f *hostedFixture, path string) (map[string]model, string) {
		code, raw := f.call(http.MethodGet, "/studio/v1/"+path, "", nil)
		var out struct{ Data []model }
		if err := json.Unmarshal(raw, &out); err != nil || code != http.StatusOK {
			t.Fatalf("%s = %d %s", path, code, raw)
		}
		byID := map[string]model{}
		for _, m := range out.Data {
			byID[m.ID] = m
		}
		return byID, string(raw)
	}
	t.Run("platform", func(t *testing.T) {
		f := newHostedFixture(t, httpapi.Config{StudioFlows: store, Ark: fixedArk{Configured: true, Source: httpapi.ArkSourcePlatform, Models: []string{"seedance"}}})
		(&hostedNode{}).connect(t, f.h, "platform")
		videos, raw := catalog(f, "video-models")
		wan, ark := videos["wan2.7-t2v"], videos["seedance"]
		if wan.Unit != "second" || wan.Source != "platform" || wan.Second["720p"] != 700 || wan.Second["1080p"] != 900 || wan.Profile == nil || wan.Profile.MaxDuration != 15 {
			t.Errorf("wan = %+v", wan)
		}
		if unpriced := videos["wan2.7-i2v"]; unpriced.Unit != "second" || unpriced.Second != nil {
			t.Errorf("unpriced model = %+v", unpriced)
		}
		if ark.Unit != "token" || ark.Output == nil || *ark.Output != 50 || ark.Profile != nil {
			t.Errorf("ark = %+v", ark)
		}
		if !strings.Contains(raw, `"available":true`) || !strings.Contains(raw, `"source":"platform","free_form":false`) {
			t.Error(raw)
		}
		images, raw := catalog(f, "image-models")
		if m := images["qwen-image-2.0"]; !m.Billed || m.Image == nil || *m.Image != 300 || !strings.Contains(raw, `"default_available":false,"billed":true`) {
			t.Errorf("image models = %s", raw)
		}
		if _, listed := images["wan2.7-t2v"]; listed {
			t.Error("a video model is listed as an image model")
		}
	})
	t.Run("own account", func(t *testing.T) {
		f := newHostedFixture(t, httpapi.Config{StudioFlows: store})
		(&hostedNode{}).connect(t, f.h, hostedOwnNode)
		(&hostedNode{}).connect(t, f.h, "platform")
		videos, raw := catalog(f, "video-models")
		if m := videos["wan2.7-t2v"]; m.Source != "tenant" || m.Second != nil || !strings.Contains(raw, `"available":true`) {
			t.Errorf("video models = %s", raw)
		}
		if images, raw := catalog(f, "image-models"); images["qwen-image-2.0"].Billed || images["qwen-image-2.0"].Image != nil {
			t.Errorf("image models = %s", raw)
		}
	})
}
