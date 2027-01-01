// Package qwen adapts Alibaba Cloud Model Studio (百炼, DashScope) to the
// runtime contracts. Its kind stays "qwen", the name configurations already
// use.
//
// Chat, embeddings and the model list go through the OpenAI-compatible API
// with the official OpenAI Go SDK, which is what Alibaba Cloud documents for
// Go. There is no official DashScope SDK for Go, so rerank, image and video
// generation call the native API over net/http.
//
// The key decides who pays: an operator's key on a platform node is billed
// to the tenants that use it, a tenant's own key on the tenant's own node is
// billed by Alibaba Cloud to that tenant. The adapter does not know which it
// holds; the control plane tells them apart by the node.
//
// Package qwen 把阿里云百炼（Model Studio，DashScope）适配为运行时契约。kind 仍为配置里
// 已经使用的 "qwen"。
//
// 对话、向量与模型列表通过 OpenAI 兼容接口，使用 OpenAI 官方 Go SDK，这是阿里云为 Go
// 给出的方式。没有官方的 Go 版 DashScope SDK，因此重排、图像与视频生成用 net/http 调用
// 原生接口。
//
// 由谁付费取决于 Key：平台节点上的运维 Key 向使用它的租户计费；租户自有节点上的租户
// Key 由阿里云向该租户收费。适配器不知道自己持有哪一种，由控制面按节点区分。
package qwen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/openai/openai-go/v3"

	"AIServeWeave/common/mediafetch"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/internal/oaibase"
)

// compatiblePath ends the base URL Alibaba Cloud documents for its
// OpenAI-compatible API. The native APIs live beside it, so a base URL
// without it (a proxy, say) leaves their address unknown.
//
// compatiblePath 是阿里云文档给出的 OpenAI 兼容接口 base URL 的结尾。原生接口与它并列，
// 因此不含它的 base URL（例如代理）无法推出原生接口地址。
const compatiblePath = "/compatible-mode/v1"

// Runtime is the Model Studio adapter. It is safe for concurrent use.
// Runtime 是百炼适配器，可安全并发使用。
type Runtime struct {
	cfg  runtime.Config
	base *oaibase.Base
	// http carries the key and never follows a redirect; download carries
	// nothing and reaches only public https hosts.
	// http 携带 Key 且从不跟随重定向；download 不携带任何凭据，只访问公网 https 主机。
	http, download *http.Client
	// root is the host root of the native APIs, or "" when unknown.
	// root 是原生接口的主机根地址，未知时为 ""。
	root string
	// shared says base_url is one of the shared DashScope domains.
	// shared 表示 base_url 是共用的 DashScope 域名之一。
	shared bool

	chat       openai.ChatCompletionService
	embeddings openai.EmbeddingService
	models     openai.ModelService
}

var (
	_ runtime.InferenceRuntime = (*Runtime)(nil)
	_ runtime.ImageRuntime     = (*Runtime)(nil)
	_ runtime.WorkflowRuntime  = (*Runtime)(nil)
)

// New builds the adapter. It performs no network I/O.
// New 构建适配器，不进行任何网络 I/O。
func New(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
	if cfg.Kind == "" {
		cfg.Kind = runtime.KindQwen
	}
	cfg = cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	base, err := oaibase.NewWithOptions(cfg, runtime.KindQwen, deps, oaibase.Options{VersionedBaseURL: true, RefuseRedirects: true})
	if err != nil {
		return nil, err
	}
	client := http.Client{}
	if deps.HTTPClient != nil {
		client = *deps.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r := &Runtime{cfg: cfg, base: base, http: &client, download: mediafetch.NewClient()}
	if root, ok := strings.CutSuffix(cfg.BaseURL, compatiblePath); ok {
		r.root = root
	}
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		r.shared = dashScopeHost.MatchString(u.Hostname())
	}
	opts := r.options()
	r.chat = openai.NewChatCompletionService(opts...)
	r.embeddings = openai.NewEmbeddingService(opts...)
	r.models = openai.NewModelService(opts...)
	return r, nil
}

// Descriptor reports the instance's stable identity and scheduling summary.
// Descriptor 报告实例的稳定标识与调度摘要。
func (r *Runtime) Descriptor() runtime.Descriptor { return r.base.Descriptor() }

// Close makes every later call fail with ErrorClosed. It is idempotent.
// Close 使之后的每次调用都以 ErrorClosed 失败，可重复调用。
func (r *Runtime) Close() error {
	r.download.CloseIdleConnections()
	return r.base.Close()
}

// listModels reads GET {base}/models. A declared catalogue replaces what the
// endpoint lists, and also stands in for an endpoint without a listing route
// (404/405); a refused key is never masked.
//
// listModels 读取 GET {base}/models。声明的目录取代端点列出的内容，也在端点没有列表路由
// （404/405）时代替它；被拒绝的 Key 从不被掩盖。
func (r *Runtime) listModels(ctx context.Context, operation string) (ids []string, listed bool, err error) {
	declared := r.cfg.Models
	page, err := r.models.List(ctx)
	if err != nil {
		err = r.failure(ctx, operation, err)
		var rerr *runtime.RuntimeError
		if errors.As(err, &rerr) && (rerr.StatusCode == http.StatusNotFound || rerr.StatusCode == http.StatusMethodNotAllowed) {
			if len(declared) > 0 {
				return declared, false, nil
			}
			return nil, false, r.base.Errorf(runtime.ErrorUpstream, operation, "models endpoint unavailable (HTTP %d); declare models in the runtime configuration", rerr.StatusCode)
		}
		return nil, false, err
	}
	if len(declared) > 0 {
		return declared, true, nil
	}
	seen := make(map[string]bool, len(page.Data))
	for _, m := range page.Data {
		if id := strings.TrimSpace(m.ID); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, true, nil
}

// Probe proves the configured key is accepted by listing models.
// Probe 通过列出模型证明所配置的 Key 被接受。
func (r *Runtime) Probe(ctx context.Context) (runtime.ProbeResult, error) {
	if err := r.base.CheckOpen("probe"); err != nil {
		return runtime.ProbeResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	ids, listed, err := r.listModels(ctx, "probe")
	if err != nil {
		return runtime.ProbeResult{}, err
	}
	evidence := fmt.Sprintf("Model Studio: GET models listed %d model(s)", len(ids))
	if !listed {
		evidence = fmt.Sprintf("Model Studio: models listing unavailable; %d declared model(s)", len(ids))
	}
	return runtime.ProbeResult{Kind: runtime.KindQwen, IdentityVerified: listed, Evidence: evidence, ProbedAt: r.base.Clock().Now()}, nil
}

// Health lists models, which costs no inference and checks the key too.
// Health 列出模型：不消耗推理，同时检查 Key。
func (r *Runtime) Health(ctx context.Context) (runtime.HealthReport, error) {
	clock := r.base.Clock()
	if err := r.base.CheckOpen("health"); err != nil {
		return runtime.HealthReport{State: runtime.StateClosed, CheckedAt: clock.Now()}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	start := clock.Now()
	_, _, err := r.listModels(ctx, "health")
	checkedAt := clock.Now()
	report := runtime.HealthReport{State: runtime.StateHealthy, Latency: checkedAt.Sub(start), CheckedAt: checkedAt}
	if err != nil {
		report.State, report.ErrorSummary = runtime.StateUnhealthy, oaibase.ErrorSummary(err)
	}
	return report, err
}

// profile is what every chat model here documents. Vision and structured
// output depend on the model, so they stay unknown until declared through
// capability overrides.
//
// profile 是这里每个聊天模型都有文档的能力。视觉与结构化输出取决于具体模型，因此在通过
// 能力覆盖声明之前保持未知。
func profile() runtime.CapabilitySet {
	set := runtime.CapabilitySet{}
	for _, c := range []runtime.Capability{runtime.CapabilityChat, runtime.CapabilityChatStream, runtime.CapabilityTools} {
		set[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile,
			Detail: "Alibaba Cloud Model Studio documented OpenAI-compatible chat completions with function calling"}
	}
	return set
}

// Discover publishes the models this key may serve.
//
// Image and video models are published only when the configuration names
// them. They cost far more per request than a chat reply, so a node must not
// start offering them because a catalogue happened to list them.
//
// Discover 发布这把 Key 可以提供的模型。
//
// 图像与视频模型只有在配置中点名时才发布。它们的单次费用远高于一次对话，因此节点不能仅
// 因为目录里出现了它们就开始提供。
func (r *Runtime) Discover(ctx context.Context) (runtime.Discovery, error) {
	const op = "discover"
	if err := r.base.CheckOpen(op); err != nil {
		return runtime.Discovery{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()
	ids, listed, err := r.listModels(ctx, op)
	if err != nil {
		return runtime.Discovery{}, err
	}
	caps := runtime.Merge(profile(), r.base.OverrideCapabilities())
	warnings := oaibase.ConflictWarnings(caps)
	if !listed {
		warnings = append(warnings, "models endpoint unavailable; publishing the declared catalogue")
	}
	if r.cfg.ReasoningParser != "" {
		warnings = append(warnings, "reasoning_parser is ignored: Model Studio separates reasoning itself")
	}
	declared := len(r.cfg.Models) > 0
	models := make([]runtime.Model, 0, len(ids))
	for _, id := range ids {
		c := classify(id)
		switch {
		case c == classUnsupported:
			if declared {
				warnings = append(warnings, fmt.Sprintf("model %q is not a supported image or video model; not published", id))
			}
			continue
		case !declared && (c == classImage || c == classVideo || c == classChat && unserved(id)):
			continue
		case r.root == "" && c != classChat && c != classEmbedding:
			warnings = append(warnings, fmt.Sprintf("model %q needs a base_url ending in %s; not published", id, compatiblePath))
			continue
		case r.shared && workspaceOnly(id):
			warnings = append(warnings, fmt.Sprintf("model %q needs the workspace's own domain as base_url (https://{WorkspaceId}.{region}.maas.aliyuncs.com%s); not published", id, compatiblePath))
			continue
		}
		models = append(models, runtime.Model{ID: id, Capabilities: modelCapabilities(caps, c)})
	}
	if len(models) == 0 {
		warnings = append(warnings, "no models found; declare models in the runtime configuration")
	}
	discovery := runtime.Discovery{Models: models, Capabilities: caps, Warnings: warnings, DiscoveredAt: r.base.Clock().Now()}
	r.base.PublishDiscovery(discovery)
	return discovery, nil
}

// ListModels reports the published models.
// ListModels 报告已发布的模型。
func (r *Runtime) ListModels(ctx context.Context) ([]runtime.Model, error) {
	discovery, err := r.Discover(ctx)
	return discovery.Models, err
}

// Transcribe is gated on an operator-declared transcription capability.
// Transcribe 受运维声明的转录能力门禁约束。
func (r *Runtime) Transcribe(ctx context.Context, req runtime.AudioTranscriptionRequest, audio io.Reader) (runtime.AudioTranscriptionResponse, error) {
	return r.base.Transcribe(ctx, req, audio)
}
