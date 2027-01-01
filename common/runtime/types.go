package runtime

import (
	"encoding/json"
	"io"
	"time"

	"AIServeWeave/common/runtime/deepseek"
)

type Kind string

const (
	AgentModeDocker = "docker"
	AgentModeNative = "native"
	// DefaultAgentImage is the Docker image whose Claude Code the Agent keeps current.
	// DefaultAgentImage 是 Agent 负责保持 Claude Code 为最新版的 Docker 镜像。
	DefaultAgentImage = "aisw-claude-code:local"
)

const (
	KindVLLM    Kind = "vllm"
	KindSGLang  Kind = "sglang"
	KindOllama  Kind = "ollama"
	KindComfyUI Kind = "comfyui"
	// KindTRTLLM names an NVIDIA TensorRT-LLM `trtllm-serve` OpenAI-compatible server.
	// KindTRTLLM 表示 NVIDIA TensorRT-LLM 的 `trtllm-serve` OpenAI 兼容服务。
	KindTRTLLM Kind = "trtllm"
	// KindTokenSpeed names a `tokenspeed serve` deployment, whose HTTP front end is an SMG gateway.
	// KindTokenSpeed 表示 `tokenspeed serve` 部署，其 HTTP 前端是一个 SMG 网关。
	KindTokenSpeed Kind = "tokenspeed"
	// KindCodex names the Agent-local Codex app-server adapter.
	// KindCodex 表示 Agent 本地的 Codex app-server 适配器。
	KindCodex Kind = "codex"
	// KindClaude names the locally declared Claude Code Messages adapter.
	// KindClaude 表示本地声明的 Claude Code Messages 适配器。
	KindClaude Kind = "claude"
	// KindClaudeCodeAgent runs Claude Code with a locally configured upstream.
	KindClaudeCodeAgent Kind = "claude_code_agent"
	// KindClaudeVSCode uses a locally declared pool of VS Code workspaces.
	KindClaudeVSCode Kind = "claude_vscode"

	// Agent-local headless CLI text adapters live in
	// service/aiServeWeaveAgent/cliagent.
	// Agent 本地的 headless CLI 文本适配器位于 service/aiServeWeaveAgent/cliagent。

	// KindGrok names the Agent-local Grok CLI adapter.
	// KindGrok 表示 Agent 本地的 Grok CLI 适配器。
	KindGrok Kind = "grok"
	// KindOpenCode names the Agent-local OpenCode CLI adapter.
	// KindOpenCode 表示 Agent 本地的 OpenCode CLI 适配器。
	KindOpenCode Kind = "opencode"
	// KindCursor names the Agent-local Cursor Agent CLI adapter.
	// KindCursor 表示 Agent 本地的 Cursor Agent CLI 适配器。
	KindCursor Kind = "cursor"
	// KindCodeBuddy names the Agent-local CodeBuddy Code CLI adapter.
	// KindCodeBuddy 表示 Agent 本地的 CodeBuddy Code CLI 适配器。
	KindCodeBuddy Kind = "codebuddy"
	// KindQoder names the Agent-local Qoder CLI adapter.
	// KindQoder 表示 Agent 本地的 Qoder CLI 适配器。
	KindQoder Kind = "qoder"
	// KindPi names the Agent-local Pi Coding Agent CLI adapter.
	// KindPi 表示 Agent 本地的 Pi Coding Agent CLI 适配器。
	KindPi Kind = "pi"
	// KindAntigravity names the Agent-local Google Antigravity CLI (agy) adapter.
	// KindAntigravity 表示 Agent 本地的 Google Antigravity CLI（agy）适配器。
	KindAntigravity Kind = "antigravity"
	// KindGeminiCLI names the local Gemini CLI Nano Banana image extension.
	// KindGeminiCLI 表示本地 Gemini CLI 的 Nano Banana 生图扩展。
	KindGeminiCLI Kind = "gemini-cli"

	// Hosted OpenAI-compatible providers live in common/runtime/hosted.
	// 托管的 OpenAI 兼容供应商位于 common/runtime/hosted。

	// KindOpenAI names the OpenAI API.
	// KindOpenAI 表示 OpenAI API。
	KindOpenAI Kind = "openai"
	// KindGemini names the Gemini API through Google's OpenAI-compatible endpoint.
	// KindGemini 表示经 Google OpenAI 兼容端点访问的 Gemini API。
	KindGemini   Kind = "gemini"
	KindAPIMart  Kind = "apimart"
	APIMartModel      = "gemini-nano-banana-3"
	// KindDeepSeek names the DeepSeek API.
	// KindDeepSeek 表示 DeepSeek API。
	KindDeepSeek Kind = "deepseek"
	// KindKimi names the Moonshot Kimi API.
	// KindKimi 表示月之暗面 Kimi API。
	KindKimi Kind = "kimi"
	// KindQwen names the Alibaba Cloud DashScope Qwen API in compatible mode.
	// KindQwen 表示阿里云百炼通义千问兼容模式 API。
	KindQwen Kind = "qwen"
	// KindZhipu names the Zhipu GLM API.
	// KindZhipu 表示智谱 GLM API。
	KindZhipu Kind = "zhipu"
	// KindMiniMax names the MiniMax API.
	// KindMiniMax 表示 MiniMax API。
	KindMiniMax Kind = "minimax"
	// KindOpenAICompatible names any OpenAI-compatible endpoint; base_url is
	// required.
	// KindOpenAICompatible 表示任意 OpenAI 兼容端点，必须填写 base_url。
	KindOpenAICompatible Kind = "openai_compatible"

	// Anthropic Messages providers live in common/runtime/anthropic.
	// Anthropic Messages 供应商位于 common/runtime/anthropic。

	// KindAnthropic names the official Anthropic Claude API.
	// KindAnthropic 表示 Anthropic 官方 Claude API。
	KindAnthropic Kind = "anthropic"
	// KindAnthropicCompatible names any Anthropic Messages-compatible endpoint;
	// base_url is required.
	// KindAnthropicCompatible 表示任意 Anthropic Messages 兼容端点，必须填写 base_url。
	KindAnthropicCompatible Kind = "anthropic_compatible"
)

// IsLocalCLI identifies node-side processes for admission. Only claude_code_agent
// also uses a locally configured HTTP provider key.
// 本机 CLI 按进程准入。只有 claude_code_agent 还使用本地声明的 HTTP 上游。
func (k Kind) IsLocalCLI() bool {
	switch k {
	case KindCodex, KindClaude, KindClaudeCodeAgent, KindGrok, KindOpenCode, KindCursor, KindCodeBuddy, KindQoder, KindPi, KindAntigravity, KindGeminiCLI:
		return true
	}
	return false
}

// IsLocalServer reports whether k is an inference server the operator runs
// on or near the node and reaches over HTTP: vllm, sglang, ollama, comfyui,
// trtllm, tokenspeed or claude_vscode. The VS Code pool is loopback-only.
//
// IsLocalServer 报告 k 是否为运维在节点本机或附近运行、经 HTTP 访问的推理服务：vllm、
// sglang、ollama、comfyui、trtllm、tokenspeed 或 claude_vscode。VS Code 实例池仅允许回环地址。
func (k Kind) IsLocalServer() bool {
	switch k {
	case KindVLLM, KindSGLang, KindOllama, KindComfyUI, KindTRTLLM, KindTokenSpeed, KindClaudeVSCode:
		return true
	}
	return false
}

// IsHosted reports whether k is a hosted API provider reached over the
// internet with an operator-held API key. Such runtimes must be declared
// locally, because their credential must never be pointed at an address a
// Gateway chose.
//
// IsHosted 报告 k 是否为经互联网访问、使用运维持有的 API 密钥的托管 API 供应商。
// 这类运行时必须在本地声明，因为它们的凭据绝不能被指向 Gateway 选定的地址。
func (k Kind) IsHosted() bool {
	switch k {
	case KindOpenAI, KindAPIMart, KindGemini, KindDeepSeek, KindKimi, KindQwen, KindZhipu, KindMiniMax, KindOpenAICompatible,
		KindAnthropic, KindAnthropicCompatible:
		return true
	}
	return false
}

// UsesProviderKey includes locally configured credentials for the CLI upstream and workspace pool.
func (k Kind) UsesProviderKey() bool {
	return k.IsHosted() || k == KindClaudeCodeAgent || k == KindClaudeVSCode
}

// defaultBaseURLs are the documented API roots Normalize fills in when a
// runtime leaves base_url empty. OpenAI-compatible roots include the
// version segment, as each provider documents for its SDK base_url; the
// Anthropic root does not, matching ANTHROPIC_BASE_URL. The *_compatible
// kinds have no default.
//
// defaultBaseURLs 是运行时未填写 base_url 时由 Normalize 填入的默认 API 根
// 地址。OpenAI 兼容的根地址包含版本段，与各供应商为 SDK base_url 给出的写法一致；
// Anthropic 根地址不含版本段，与 ANTHROPIC_BASE_URL 一致。*_compatible 种类没有
// 默认值。
var defaultBaseURLs = map[Kind]string{
	KindClaudeCodeAgent: "https://api.deepseek.com/anthropic",
	KindClaudeVSCode:    "http://127.0.0.1:18081",
	KindOpenAI:          "https://api.openai.com/v1",
	KindAPIMart:         "https://api.apimart.ai",
	KindGemini:          "https://generativelanguage.googleapis.com/v1beta/openai",
	KindDeepSeek:        "https://api.deepseek.com/v1",
	KindKimi:            "https://api.moonshot.cn/v1",
	KindQwen:            "https://dashscope.aliyuncs.com/compatible-mode/v1",
	KindZhipu:           "https://open.bigmodel.cn/api/paas/v4",
	KindMiniMax:         "https://api.minimaxi.com/v1",
	KindAnthropic:       "https://api.anthropic.com",
}

// DefaultBaseURL returns the documented default API root for a kind, or "".
// DefaultBaseURL 返回指定种类的默认 API 根地址，没有则返回 ""。
func DefaultBaseURL(k Kind) string { return defaultBaseURLs[k] }

type Config struct {
	// AllowUnavailable keeps failed initial probes as unhealthy instances and retries them.
	// AllowUnavailable 允许初始探测失败时保留未就绪实例，并定期重试。
	// This is a local startup policy and is never accepted over the tunnel.
	// 此字段仅控制本地启动策略，不通过隧道接收。
	AllowUnavailable bool

	// Identity and endpoint / 身份与端点
	ID      string
	Kind    Kind
	BaseURL string
	APIKey  string
	Headers map[string]string

	// Deadlines, periodic checks and capacity / 期限、周期检查与容量
	ProbeTimeout      time.Duration
	RequestTimeout    time.Duration
	StreamIdleTimeout time.Duration
	HealthInterval    time.Duration
	DiscoveryInterval time.Duration
	MaxConcurrent     int

	// Connection and model policies / 连接与模型策略
	TLS                 TLSConfig
	CapabilityOverrides map[Capability]SupportLevel
	Exclusive           bool

	// Models is an operator-declared model catalogue for an endpoint that
	// cannot list its own models. When set, a hosted runtime publishes
	// exactly these IDs instead of the endpoint's listing. Local only; it is
	// never accepted over the tunnel.
	//
	// Models 是运维为无法列出自身模型的端点声明的模型目录。设置后，托管运行时
	// 发布的正是这些 ID，而不是端点返回的列表。仅限本地，从不通过隧道接收。
	Models []string
	// Local-only Claude Code sandbox policy, never populated from tunnel specs.
	DeepSeek           deepseek.Options
	SupportsSafeguards bool
	AgentMode          string
	AgentImage         string
	AgentMaxTurns      int
	// AgentCollab lets a Docker claude_code_agent run turns of collaboration
	// rooms (AgentRunner), each member in a Docker volume of its own.
	// AgentMaxWorkspaces bounds how many volumes the node keeps and
	// AgentWorkspaceMB the size of each. Off by default.
	// AgentCollab 允许 Docker 模式的 claude_code_agent 运行协作房间的回合（AgentRunner），
	// 每个成员使用自己的 Docker 卷。AgentMaxWorkspaces 限制节点保留的卷数，AgentWorkspaceMB
	// 限制每个卷的大小。默认关闭。
	AgentCollab        bool
	AgentMaxWorkspaces int
	AgentWorkspaceMB   int
	// ModelAliases maps upstream IDs to the exact IDs advertised by this local Agent.
	ModelAliases map[string][]string
	// ReasoningParser names a fallback that splits reasoning out of the
	// reply text for a backend that leaves it inline: ReasoningParserThinkTags
	// or ReasoningParserThinkTagsPrefilled. Empty means none. It never
	// overrides reasoning the backend already separated itself. Local only;
	// it is never accepted over the tunnel.
	//
	// ReasoningParser 指定一个兜底解析器，为把思考留在回复文本里的后端把思考切分出来：
	// ReasoningParserThinkTags 或 ReasoningParserThinkTagsPrefilled。为空表示不启用。
	// 它从不覆盖后端自己已经分离出的思考。仅限本地，从不通过隧道接收。
	ReasoningParser string

	// Local CLI login and Claude Code options / 本机 CLI 登录与 Claude Code 选项

	// AccountDir is the CLI's own configuration directory, holding the login
	// a codex or claude runtime runs under: it becomes CODEX_HOME or
	// CLAUDE_CONFIG_DIR for every process the runtime starts. Empty inherits
	// the Agent's environment, which is the single-account setup. Declaring
	// two runtimes of the same kind with different directories is how one
	// Agent serves several accounts. It must be an absolute path. Local only;
	// it is never accepted over the tunnel.
	//
	// AccountDir 是 CLI 自己的配置目录，保存 codex 或 claude 运行时所使用的登录：它会
	// 成为该运行时启动的每个进程的 CODEX_HOME 或 CLAUDE_CONFIG_DIR。为空时继承 Agent 的
	// 环境，即单账户部署。声明两个同种类、目录不同的运行时，就是一个 Agent 服务多个账户的
	// 方式。必须是绝对路径。仅限本地，从不通过隧道接收。
	AccountDir string
	// Deprecated: the Claude subscription CLI owns its connections and startup requests.
	DisableSharedUpstream bool
	// Deprecated: retained for source compatibility. Ignored by the direct CLI.
	DisableStartupCache bool
	// EnableCLITelemetry opts the Claude runtime bridge into telemetry and
	// feature-flag fetching. It does not affect separate usage probes.
	// Only local configuration can set this field.
	// EnableCLITelemetry 开启 Claude 运行时桥接的遥测与功能开关拉取。
	// 独立的额度查询始终关闭遥测。仅本地配置可设置此字段。
	EnableCLITelemetry bool
}

// The fallback reasoning parsers Config.ReasoningParser may name.
//
// ReasoningParserThinkTags expects the reply to open with <think>; a reply
// that does not is all answer. ReasoningParserThinkTagsPrefilled is for chat
// templates that already put <think> into the prompt (Qwen3, DeepSeek-R1), so
// the reply starts inside the reasoning and only </think> appears.
//
// Config.ReasoningParser 可指定的兜底思考解析器。
//
// ReasoningParserThinkTags 要求回复以 <think> 开头；不以它开头的回复全部是回答。
// ReasoningParserThinkTagsPrefilled 用于已经把 <think> 放进提示的聊天模板（Qwen3、
// DeepSeek-R1），回复从思考内部开始，只会出现 </think>。
const (
	ReasoningParserThinkTags          = "think_tags"
	ReasoningParserThinkTagsPrefilled = "think_tags_prefilled"
)

type TLSConfig struct {
	CAFile             string
	ServerName         string
	InsecureSkipVerify bool
}

type State string

const (
	StateRegistering State = "registering"
	StateUnknown     State = "unknown"
	StateHealthy     State = "healthy"
	StateUnhealthy   State = "unhealthy"
	StateClosed      State = "closed"
)

// Descriptor is the stable, non-secret identity and scheduling summary of a
// runtime instance. Dynamic state and discovered capabilities are reported by
// HealthReport and Discovery instead.
//
// Descriptor must never contain credentials or custom header values.
type Descriptor struct {
	ID            string
	Kind          Kind
	BaseURL       string
	MaxConcurrent int
	Exclusive     bool
}

// ProbeResult records the evidence collected while validating that an
// endpoint satisfies the minimum contract for the configured runtime kind.
// Evidence must be safe to expose in logs and status snapshots.
type ProbeResult struct {
	Kind             Kind
	Version          string
	IdentityVerified bool
	Evidence         string
	ProbedAt         time.Time
}

// HealthReport is a point-in-time health snapshot. ErrorSummary contains a
// sanitized diagnostic message and must not include credentials, headers, or
// request payloads. QueueRunning and QueuePending are a ComfyUI-only
// occupancy signal (STATUS.md's P2 realtime-utilization subtask): every
// other runtime kind leaves both 0, and the scheduler treats that the same
// as "not reported", so it never penalizes a runtime kind that has no queue
// concept.
//
// HealthReport 是某一时刻的健康快照。ErrorSummary 是脱敏后的诊断信息，不得包含
// 凭据、Header 或请求体。QueueRunning 与 QueuePending 是仅 ComfyUI 才有的占用信号
// （STATUS.md P2 的实时利用率子任务）：其余运行时种类两者恒为 0，调度器把这与
// "未上报"同等对待，因此不会惩罚本就没有队列概念的运行时种类。
type HealthReport struct {
	State        State
	Latency      time.Duration
	CheckedAt    time.Time
	ErrorSummary string
	QueueRunning int
	QueuePending int
}

// Discovery is an immutable-by-convention snapshot of runtime metadata and
// capabilities. Callers must not mutate its slices or maps.
type Discovery struct {
	Version      string
	Models       []Model
	NodeTypes    []string
	Capabilities CapabilitySet
	Warnings     []string
	DiscoveredAt time.Time
}

// Model describes a backend model and the capabilities supported by that
// specific model. Unknown capabilities remain explicitly unknown.
// Model 描述后端模型及其能力；未知能力保持未知。
type Model struct {
	ID           string
	Capabilities CapabilitySet
	// DisplayName is an optional backend-provided label; ID remains the request identifier.
	// DisplayName 是后端提供的可选显示名称；请求仍使用 ID。
	DisplayName string
	// DisplayOrder is a one-based backend catalogue position; zero keeps ID ordering.
	// DisplayOrder 是从 1 开始的后端目录位置；零值保持按 ID 排序。
	DisplayOrder uint32
}

// ChatRequest is the protocol-neutral request Chat and ChatStream accept.
// Stream is deliberately not a field: streaming or not is chosen by calling
// Chat vs ChatStream, and the openai conversion layer sets the wire-level
// "stream"/"stream_options" fields accordingly.
type ChatRequest struct {
	// PublicModel is the Gateway catalogue ID for display only. Model selects the runtime model.
	PublicModel string `json:"-"`
	Model       string
	Messages    []ChatMessage

	// Sampling parameters use pointers so "caller did not set this" can be
	// distinguished from "caller explicitly set this to the zero value";
	// the latter must reach the backend unchanged rather than being
	// silently dropped to a default. A nil field is omitted from the wire
	// request entirely.
	Temperature *float64
	TopP        *float64
	MaxTokens   *int
	Stop        []string
	Seed        *int64

	// Tools requires CapabilityTools support; ResponseFormat requires
	// CapabilityStructuredOutput. Callers must check CapabilitySet.Require
	// before setting either — Runtime implementations reject the request
	// rather than silently drop the field.
	Tools          []Tool
	ToolChoice     string
	ResponseFormat *ResponseFormat

	// Reasoning asks the model to think, or not to, before answering. Nil
	// leaves the backend's own default. It is a hint, not a capability
	// requirement: an adapter maps it onto its backend's switch where one
	// exists, and does not forward it to a model whose discovery reports
	// CapabilityReasoning unsupported, since such a model cannot think and
	// its backend would reject the switch.
	//
	// Reasoning 要求模型在回答之前思考或不思考。nil 表示沿用后端自己的默认值。它是
	// 提示而不是能力要求：适配器在后端有对应开关时映射过去；对发现结果报告
	// CapabilityReasoning 不支持的模型不转发，因为这样的模型不会思考，其后端还会
	// 拒绝这个开关。
	Reasoning *ReasoningConfig

	// Extra forwards backend-private parameters verbatim. A key that
	// collides with an already-modeled field (e.g. "model", "temperature")
	// must be rejected by the conversion layer with ErrorInvalidConfig
	// rather than silently overwriting the modeled value.
	Extra map[string]json.RawMessage
}

// ReasoningConfig is ChatRequest.Reasoning. Front doors fill whichever of
// Effort and BudgetTokens their protocol speaks (OpenAI's reasoning_effort,
// Anthropic's budget_tokens); an adapter whose backend speaks the other one
// derives it with EffortLevel or Budget.
//
// ReasoningConfig 即 ChatRequest.Reasoning。前门按自己协议的说法填 Effort 或
// BudgetTokens（OpenAI 的 reasoning_effort、Anthropic 的 budget_tokens）；后端用另一种
// 说法的适配器用 EffortLevel 或 Budget 换算。
type ReasoningConfig struct {
	// Enabled false explicitly turns thinking off.
	// Enabled 为 false 表示显式关闭思考。
	Enabled bool
	// Effort is one of ReasoningEffortMinimal through ReasoningEffortUltra,
	// or "" when the caller gave none.
	//
	// Effort 是 ReasoningEffortMinimal 到 ReasoningEffortUltra 之一；调用方没给时为 ""。
	Effort string
	// BudgetTokens caps the tokens spent thinking, or 0 when the caller
	// gave none.
	//
	// BudgetTokens 是思考可用的 token 上限；调用方没给时为 0。
	BudgetTokens int
}

// The effort levels ReasoningConfig.Effort may hold, OpenAI's vocabulary,
// lowest first. max and ultra are the levels above xhigh that Codex offers
// for models such as gpt-6.2; an adapter whose backend stops lower folds them
// onto its own highest level.
//
// ReasoningConfig.Effort 可取的思考强度，沿用 OpenAI 的词汇，由低到高。max 与 ultra 是
// Codex 为 gpt-6.2 等模型提供的高于 xhigh 的档位；后端最高档更低的适配器把它们折算到
// 自己的最高档。
const (
	ReasoningEffortMinimal = "minimal"
	ReasoningEffortLow     = "low"
	ReasoningEffortMedium  = "medium"
	ReasoningEffortHigh    = "high"
	ReasoningEffortXHigh   = "xhigh"
	ReasoningEffortMax     = "max"
	ReasoningEffortUltra   = "ultra"
)

// ValidReasoningEffort reports whether effort is one of the levels above.
// ValidReasoningEffort 报告 effort 是否为上述强度之一。
func ValidReasoningEffort(effort string) bool {
	switch effort {
	case ReasoningEffortMinimal, ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh, ReasoningEffortXHigh,
		ReasoningEffortMax, ReasoningEffortUltra:
		return true
	}
	return false
}

// reasoningBudgets maps each effort level to the thinking budget Budget
// derives from it, and back again for EffortLevel. The steps follow
// Anthropic's guidance: 1024 tokens is its minimum budget, and returns
// diminish past roughly 32k. max and ultra therefore share xhigh's budget,
// and a budget never maps back to them: a backend that takes a budget gets
// no more than it did for xhigh.
//
// reasoningBudgets 是 Budget 从各强度换算出的思考预算，EffortLevel 反向使用。档位依照
// Anthropic 的建议：1024 token 是其最小预算，超过约 32k 后收益递减。因此 max 与 ultra
// 沿用 xhigh 的预算，预算也从不反推为这两档：按预算思考的后端得到的不会多于 xhigh。
var reasoningBudgets = []struct {
	effort string
	budget int
}{
	{ReasoningEffortMinimal, 1024},
	{ReasoningEffortLow, 2048},
	{ReasoningEffortMedium, 8192},
	{ReasoningEffortHigh, 16384},
	{ReasoningEffortXHigh, 32768},
}

// EffortLevel returns Effort, or the level whose budget is the smallest
// one not below BudgetTokens, or "" when the caller gave neither.
//
// EffortLevel 返回 Effort；没有时返回预算不低于 BudgetTokens 的最小档位；两者都没给时
// 返回 ""。
func (r ReasoningConfig) EffortLevel() string {
	if r.Effort != "" || r.BudgetTokens <= 0 {
		return r.Effort
	}
	for _, step := range reasoningBudgets {
		if r.BudgetTokens <= step.budget {
			return step.effort
		}
	}
	return ReasoningEffortXHigh
}

// Budget returns BudgetTokens, or the budget of Effort's level, or the
// medium level's budget when the caller gave neither.
//
// Budget 返回 BudgetTokens；没有时返回 Effort 对应档位的预算；两者都没给时返回 medium
// 档位的预算。
func (r ReasoningConfig) Budget() int {
	if r.BudgetTokens > 0 {
		return r.BudgetTokens
	}
	effort := r.Effort
	switch effort {
	case "":
		effort = ReasoningEffortMedium
	case ReasoningEffortMax, ReasoningEffortUltra:
		effort = ReasoningEffortXHigh
	}
	for _, step := range reasoningBudgets {
		if step.effort == effort {
			return step.budget
		}
	}
	return reasoningBudgets[2].budget
}

// ReasoningBlock is one provider-signed reasoning block, kept so it can be
// replayed verbatim to the provider that produced it. Anthropic requires the
// thinking blocks of the turn that called a tool to come back with the tool
// result, signature intact; no other backend reads these.
//
// ReasoningBlock 是一个由供应商签名的思考块，保存下来以便原样回放给产生它的供应商。
// Anthropic 要求调用了工具的那一回合的 thinking 块随工具结果原样带回、签名完好；其他
// 后端都不读它。
type ReasoningBlock struct {
	// Type is ReasoningBlockThinking or ReasoningBlockRedacted.
	// Type 是 ReasoningBlockThinking 或 ReasoningBlockRedacted。
	Type string
	// Thinking and Signature are set on a thinking block. On a streamed
	// ChatMessageDelta.ReasoningBlock, Thinking is empty: the text already
	// arrived as ReasoningContent deltas.
	//
	// Thinking 与 Signature 设置在 thinking 块上。在流式的
	// ChatMessageDelta.ReasoningBlock 上 Thinking 为空：文本已经以 ReasoningContent
	// 增量到达。
	Thinking  string
	Signature string
	// Data is a redacted block's encrypted payload.
	// Data 是 redacted 块的加密载荷。
	Data string
}

// The block types ReasoningBlock.Type may hold, Anthropic's names.
// ReasoningBlock.Type 可取的块类型，沿用 Anthropic 的名字。
const (
	ReasoningBlockThinking = "thinking"
	ReasoningBlockRedacted = "redacted_thinking"
)

// Tool describes a callable function the model may invoke, mirroring the
// OpenAI-compatible "function" tool shape vLLM, SGLang and Ollama all
// implement.
type Tool struct {
	// Type is currently always "function", kept as a string so a future
	// tool type can round-trip without a Runtime code change.
	Type     string
	Function FunctionDefinition
}

// FunctionDefinition describes one callable function's name, human-readable
// purpose, and JSON Schema parameters.
type FunctionDefinition struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object, passed through verbatim; Runtime
	// does not validate or interpret schema contents.
	Parameters json.RawMessage
}

// ResponseFormat constrains the shape of a model's output, mirroring the
// OpenAI-compatible response_format parameter.
type ResponseFormat struct {
	// Type is one of "text", "json_object", or "json_schema".
	Type string
	// JSONSchema is set when Type == "json_schema" and nil otherwise.
	JSONSchema *JSONSchemaFormat
}

// JSONSchemaFormat is the json_schema variant of ResponseFormat.
type JSONSchemaFormat struct {
	Name   string
	Strict bool
	Schema json.RawMessage
}

type ChatMessage struct {
	Role string
	// Content is the message's text. For a multi-part message that mixes
	// text with images, ContentParts is set instead and Content stays
	// empty — see ContentParts. This is the overwhelmingly common case, so
	// every existing caller that only ever sets Content is unaffected by
	// ContentParts existing.
	//
	// Content 是消息的文本。混合文本与图片的多部分消息改用 ContentParts 承载，
	// 此时 Content 留空——见 ContentParts。纯文本是绝大多数情况，因此只设置
	// Content 的既有调用方不受 ContentParts 存在的影响。
	Content string
	// ContentParts carries a multi-part message body (STATUS.md's P2
	// ChatMessage.Content structured rework): ordered text and image
	// parts, mirroring the content-array shape OpenAI and the
	// OpenAI-compatible vLLM/SGLang/Ollama endpoints for vision models all
	// accept. Nil for a text-only message — see Content.
	//
	// ContentParts 承载多部分消息体（STATUS.md 的 P2 ChatMessage.Content
	// 结构化改造）：有序的文本与图片片段，对应 OpenAI 以及面向视觉模型的
	// vLLM/SGLang/Ollama OpenAI 兼容端点共同接受的 content 数组形状。纯文本
	// 消息留空——见 Content。
	ContentParts []ContentPart
	Name         string
	ToolCallID   string
	ToolCalls    []ToolCall
	// ReasoningContent is the model's visible chain of thought, kept apart
	// from Content so each front door can render it in its own protocol's
	// slot. Adapters set it only on assistant output; front doors never set
	// it on a request, and adapters never send it upstream, so a prior
	// turn's reasoning is not replayed to the backend.
	//
	// ReasoningContent 是模型可见的思考过程，与 Content 分开存放，好让每个前门
	// 按自己协议的位置渲染它。适配器只在 assistant 输出上设置它；前门从不在请求上
	// 设置它，适配器也从不把它发往上游，因此上一轮的思考不会回放给后端。
	ReasoningContent string
	// ReasoningBlocks are the provider-signed blocks behind ReasoningContent,
	// in order. Unlike ReasoningContent they do travel on a request: a front
	// door that receives signed blocks back from its client puts them here,
	// and the adapter of the provider that signed them replays them.
	//
	// ReasoningBlocks 是 ReasoningContent 背后由供应商签名的块，按顺序排列。与
	// ReasoningContent 不同，它们会随请求传递：前门从客户端收回签过名的块时放在这里，
	// 由签名供应商的适配器回放。
	ReasoningBlocks []ReasoningBlock
}

// ContentPart is one piece of a multi-part ChatMessage.ContentParts: a text
// run, an image reference, an inline audio payload, or an inline file/
// document reference — the four part types this codebase's front doors and
// adapters support.
//
// ContentPart 是 ChatMessage.ContentParts 的一个片段：文本、图片引用、内联
// 音频负载，或内联文件/文档引用——是本代码库前门与适配器所支持的四种片段
// 类型。
type ContentPart struct {
	// Type is "text", "image_url", "input_audio", or "file".
	Type string
	// Text is set when Type == "text".
	Text string
	// ImageURL is set when Type == "image_url".
	ImageURL *ContentImageURL
	// Audio is set when Type == "input_audio".
	Audio *ContentAudio
	// File is set when Type == "file".
	File *ContentFile
}

// ContentImageURL is an image content part's source, mirroring the
// OpenAI-compatible image_url object. URL may be an http(s) URL or a data:
// URI carrying inline base64 image bytes — this package does not
// distinguish them; the backend does.
//
// ContentImageURL 是图片内容片段的来源，对应 OpenAI 兼容的 image_url 对象。
// URL 既可以是 http(s) 地址，也可以是内联 base64 图片字节的 data: URI——本包
// 不区分两者，交给后端处理。
type ContentImageURL struct {
	URL string
	// Detail is optional and mirrors OpenAI's image_url.detail ("auto",
	// "low", "high"); empty means the backend's own default.
	//
	// Detail 可选，对应 OpenAI 的 image_url.detail（"auto"、"low"、
	// "high"）；留空表示交给后端自己的默认值。
	Detail string
}

// ContentAudio is an "input_audio" content part's inline payload, mirroring
// OpenAI Chat Completions' audio input shape for an audio-capable model
// (STATUS.md's P2 multimodal input). Unlike ContentImageURL/ContentFile it
// is never a URL — OpenAI defines this part as raw base64 bytes plus a
// format string, so this package preserves that shape rather than wrapping
// it in a data: URI.
//
// ContentAudio 是 "input_audio" 内容片段的内联负载，对应 OpenAI Chat
// Completions 面向具备音频能力模型的音频输入形状（STATUS.md 的 P2 多模态
// 输入）。与 ContentImageURL/ContentFile 不同，它从不是 URL——OpenAI 把这个
// 部件定义为原始 base64 字节加一个格式字符串，因此本包保留这个形状，而不是
// 把它包进 data: URI。
type ContentAudio struct {
	// Data is base64-encoded audio bytes, mirroring OpenAI's
	// input_audio.data.
	//
	// Data 是 base64 编码的音频字节，对应 OpenAI 的 input_audio.data。
	Data string
	// Format is e.g. "wav" or "mp3", mirroring OpenAI's input_audio.format.
	//
	// Format 例如 "wav" 或 "mp3"，对应 OpenAI 的 input_audio.format。
	Format string
}

// ContentFile is a "file" content part's source: an inline document such as
// a PDF, mirroring Anthropic's "document" content block and the OpenAI
// Responses "input_file" part (STATUS.md's P2 multimodal input). URL
// follows the same http(s)-URL-or-data:-URI convention as
// ContentImageURL.URL.
//
// ContentFile 是 "file" 内容片段的来源：一份内联文档（例如 PDF），对应
// Anthropic 的 "document" 内容块与 OpenAI Responses 的 "input_file" 部件
// （STATUS.md 的 P2 多模态输入）。URL 遵循与 ContentImageURL.URL 相同的
// http(s) 地址或 data: URI 约定。
type ContentFile struct {
	URL string
	// Filename is optional, carried through for a backend that wants to
	// show or log it; this package does not interpret it.
	//
	// Filename 可选，透传给可能想展示或记录它的后端；本包不解读它。
	Filename string
}

type ChatResponse struct {
	ID           string
	Model        string
	Message      ChatMessage
	FinishReason string
	Usage        Usage
	CreatedAt    time.Time
}

type ChatEvent struct {
	ID           string
	Model        string
	Delta        ChatMessageDelta
	FinishReason string
	Usage        *Usage
}

type ChatMessageDelta struct {
	Role      string
	Content   string
	ToolCalls []ToolCallDelta
	// ReasoningContent is one fragment of ChatMessage.ReasoningContent.
	// ReasoningContent 是 ChatMessage.ReasoningContent 的一个片段。
	ReasoningContent string
	// ReasoningBlock, when set, closes a provider-signed block: a thinking
	// block's signature, sealing the ReasoningContent streamed since the
	// previous block, or a whole redacted block.
	//
	// ReasoningBlock 非空时结束一个供应商签名的块：要么是 thinking 块的签名，封住自上一
	// 个块以来流出的 ReasoningContent；要么是一整个 redacted 块。
	ReasoningBlock *ReasoningBlock
}

type ToolCallDelta struct {
	Index    int
	ID       string
	Type     string
	Function FunctionCallDelta
}

type FunctionCallDelta struct {
	Name      string
	Arguments string
}

type Usage struct {
	CachePrefix      int32 `json:"-"`
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	// ReasoningTokens is the part of CompletionTokens the model spent
	// reasoning, or 0 when the backend does not break it out.
	//
	// ReasoningTokens 是 CompletionTokens 中用于思考的部分；后端不单独报告时为 0。
	ReasoningTokens int
	// Details breaks PromptTokens and CompletionTokens down by meter
	// (common/pricing): meter name → quantity, each a part of its parent,
	// for example pricing.MeterCacheRead. PromptTokens always counts every
	// input token, cached ones included. Nil when the backend reports no
	// breakdown; the reasoning share stays in ReasoningTokens.
	//
	// Details 按计量项（common/pricing）细分 PromptTokens 与 CompletionTokens：计量项
	// 名称 → 数量，每一项都是其父项的一部分，例如 pricing.MeterCacheRead。
	// PromptTokens 始终计入全部输入 token，包括命中缓存的部分。后端不报告细分时为
	// nil；推理部分仍放在 ReasoningTokens。
	Details map[string]int64
	// Attributes are facts about the request that pricing may key on, such
	// as the selected Claude prompt cache TTL or a service tier.
	//
	// Attributes 是计价可能依据的请求属性，例如所选的 Claude 提示词缓存时长或服务等级。
	Attributes map[string]string
}

// AddDetail adds n to meter name's quantity in u.Details, allocating the map
// on first use. A non-positive n is ignored.
//
// AddDetail 把 n 加到 u.Details 中计量项 name 的数量上，首次使用时分配 map。n 不为正
// 时忽略。
func (u *Usage) AddDetail(name string, n int64) {
	if n <= 0 {
		return
	}
	if u.Details == nil {
		u.Details = make(map[string]int64, 2)
	}
	u.Details[name] += n
}

type ToolCall struct {
	ID       string
	Type     string
	Function FunctionCall
}

type FunctionCall struct {
	Name      string
	Arguments string
}

type EmbeddingRequest struct {
	Model      string
	Input      []string
	Dimensions *int
}

type EmbeddingResponse struct {
	Model string
	Data  []Embedding
	Usage Usage
}

type Embedding struct {
	Index  int
	Vector []float32
}

// RerankRequest asks a backend to score Documents against Query and return
// them ordered by relevance. TopN, when set, asks the backend to return only
// the best-scoring TopN results rather than the whole list — a nil TopN
// means "all of them."
//
// RerankRequest 请求后端把 Documents 相对 Query 打分并按相关性排序。TopN
// 设置时，要求后端只返回打分最高的 TopN 条而非全部——TopN 为 nil 表示「全部」。
type RerankRequest struct {
	Model     string
	Query     string
	Documents []string
	TopN      *int
}

// RerankResponse is what Rerank returns: Results ordered best-first,
// each naming which original Documents entry it scored via Index.
//
// RerankResponse 是 Rerank 的返回值：Results 按最优先排序，每一项通过
// Index 指明它为 Documents 中的哪一条打分。
type RerankResponse struct {
	Model   string
	Results []RerankResult
	// Usage is what the provider billed, when it reports it.
	// Usage 是供应商计费的用量，供应商报告时才有值。
	Usage Usage
}

// RerankResult scores one document from the original RerankRequest.Documents
// slice. Index is the document's position in that slice, not a rank.
//
// RerankResult 为原始 RerankRequest.Documents 切片中的一条文档打分。Index 是
// 该文档在切片中的位置，不是名次。
type RerankResult struct {
	Index int
	Score float64
}

// WorkflowRequest submits an API Format ComfyUI workflow. Template must
// already be validated and size-limited by the caller; the runtime does not
// inspect node contents beyond what it needs for cancellation and event
// routing.
type WorkflowRequest struct {
	Template       json.RawMessage
	ClientID       string
	IdempotencyKey string
	// MinGPUMemoryBytes is the smallest GPU memory total a candidate node must
	// declare to run this workflow, mirroring modelroute.Target's field of the
	// same name and the same default-open semantics: zero applies no filter,
	// and a node that has not reported hardware is never excluded by it. It
	// is the caller's to set — the scheduler has no notion of what a workflow
	// graph requires — closing the gap where workflow submissions previously
	// could never reach STATUS.md's P2 admission-threshold filtering at all,
	// since it only ever flowed through modelroute.Target for the Chat/Embed/
	// Rerank paths.
	//
	// MinGPUMemoryBytes 是候选节点必须声明的最小 GPU 显存总量才能运行本工作流，
	// 与 modelroute.Target 同名字段及其默认放行语义一致：零值不做任何过滤，一个
	// 尚未上报硬件的节点同样不会被它排除。它由调用方设置——调度器本身不理解某张
	// 工作流图需要什么——补上此前的缺口：工作流提交此前完全无法触达 STATUS.md P2
	// 的准入门槛过滤，因为该过滤只经由 modelroute.Target 流向 Chat/Embed/Rerank
	// 路径。
	MinGPUMemoryBytes int64
}

// WorkflowRun is the local handle for a submitted workflow. ID wraps the
// backend's prompt_id; it is not the public job ID used by upper layers.
type WorkflowRun struct {
	ID          string
	RuntimeID   string
	SubmittedAt time.Time
}

// WorkflowEventType is the normalized event vocabulary produced by
// WorkflowRuntime.Subscribe, independent of the backend's native event
// names.
type WorkflowEventType string

const (
	WorkflowEventQueueChanged WorkflowEventType = "queue_changed"
	WorkflowEventStarted      WorkflowEventType = "started"
	WorkflowEventCached       WorkflowEventType = "cached"
	WorkflowEventNodeStarted  WorkflowEventType = "node_started"
	WorkflowEventCompleted    WorkflowEventType = "completed"
	WorkflowEventProgress     WorkflowEventType = "progress"
	WorkflowEventNodeOutput   WorkflowEventType = "node_output"
	WorkflowEventSucceeded    WorkflowEventType = "succeeded"
	WorkflowEventFailed       WorkflowEventType = "failed"
	WorkflowEventCancelled    WorkflowEventType = "cancelled"
	WorkflowEventUnknown      WorkflowEventType = "unknown"
)

// WorkflowEvent is one normalized event from a subscribed workflow run. Raw
// preserves the size-limited, unparsed backend payload for event types the
// adapter does not fully model.
type WorkflowEvent struct {
	Type       WorkflowEventType
	RunID      string
	NodeID     string
	Raw        json.RawMessage
	ReceivedAt time.Time
}

type WorkflowState string

const (
	WorkflowPending   WorkflowState = "pending"
	WorkflowRunning   WorkflowState = "running"
	WorkflowSucceeded WorkflowState = "succeeded"
	WorkflowFailed    WorkflowState = "failed"
	WorkflowCancelled WorkflowState = "cancelled"
)

// WorkflowStatus is a point-in-time status snapshot, sourced from the
// backend's queue and history so it remains accurate even if events were
// missed on the WebSocket connection.
type WorkflowStatus struct {
	State         WorkflowState
	QueuePosition int
	StartedAt     *time.Time
	FinishedAt    *time.Time
	ErrorSummary  string
	// OutOfMemory is the adapter's best-effort classification of a Failed run
	// as a backend out-of-memory error, from whatever structured evidence the
	// backend's own failure report carries (STATUS.md's A06). It is never set
	// for a State other than WorkflowFailed, and a false value means either
	// success or a failure the adapter could not attribute to memory
	// exhaustion — not proof memory was not the cause.
	//
	// OutOfMemory 是适配器对一次 Failed 运行的尽力而为分类：是否为后端显存/内存
	// 不足，依据后端失败报告自身携带的结构化证据判断（STATUS.md 的 A06）。它
	// 从不在 State 非 WorkflowFailed 时被置位；取值为 false 既可能是成功，也
	// 可能是适配器无法归因到内存耗尽的失败——不是「确认不是内存问题」的证明。
	OutOfMemory bool
	// Usage is what a provider billed for a succeeded run, when it reports
	// it (video generation does). Nil for a run on the node's own hardware.
	// Usage 是供应商为一次成功运行计费的用量，供应商报告时才有值（视频生成会报告）。
	// 在节点自有硬件上的运行为 nil。
	Usage *Usage
}

// ArtifactRef identifies a single output artifact produced by a workflow
// run, as returned in history/executed events.
type ArtifactRef struct {
	RunID     string
	Filename  string
	Subfolder string
	Type      string
}

// Artifact is a streamed artifact body. Callers must call Body.Close(); the
// runtime does not buffer artifact contents in memory.
type Artifact struct {
	Ref         ArtifactRef
	ContentType string
	Size        int64
	Body        io.ReadCloser
}

// InputUploadMeta describes an input file about to be uploaded to a
// workflow-capable backend (STATUS.md's P04), before any of its bytes.
// Filename and Subfolder are caller-supplied labels, never a filesystem
// path — where the bytes actually land on disk is decided entirely by the
// adapter implementing WorkflowRuntime.UploadInput, the same separation
// ArtifactRef already draws for an output's locator.
//
// InputUploadMeta 描述一个即将上传给具备工作流能力的后端的输入文件
// （STATUS.md 的 P04），发生在它的任何字节之前。Filename 与 Subfolder 是
// 调用方提供的标签，绝不是文件系统路径——字节最终落在磁盘的什么位置，完全
// 由实现 WorkflowRuntime.UploadInput 的适配器决定，与 ArtifactRef 已经为
// 一个输出的定位信息划出的界线相同。
type InputUploadMeta struct {
	Filename  string
	Subfolder string
	// Size is the exact byte count the caller will supply, or -1 if unknown.
	//
	// Size 是调用方将提供的确切字节数，未知则为 -1。
	Size int64
	// SHA256 is an optional hex-encoded integrity check the caller computed
	// before sending; empty if not computed.
	//
	// SHA256 是调用方发送前算好的、可选的十六进制整体性校验；未计算则为空。
	SHA256 string
}

// InputUploadResult is what UploadInput returns once an input's bytes have
// been fully received.
//
// InputUploadResult 是一个输入的字节被完整接收之后，UploadInput 返回的东西。
type InputUploadResult struct {
	// InputRef is an opaque handle a later WorkflowRequest's Template can
	// reference — e.g. the filename ComfyUI's own /upload/image assigned,
	// which may differ from the requested filename on a collision.
	// Meaningful only to the adapter that produced it; callers must not
	// parse or construct one.
	//
	// InputRef 是一个不透明句柄，供之后某个 WorkflowRequest 的 Template
	// 引用——例如 ComfyUI 自己的 /upload/image 所分配的文件名，遇到重名时
	// 可能与请求的文件名不同。它只对产生它的适配器有意义；调用方不得解析
	// 或自行构造它。
	InputRef string
}

// AudioTask names which of the two OpenAI-compatible audio endpoints a
// AudioTranscriptionRequest targets: transcription keeps the source language,
// translation always answers in English. They share one Capability and one
// request/response shape because the wire and backend contracts differ only
// in this one field, not in how bytes flow.
//
// AudioTask 指明一次 AudioTranscriptionRequest 面向 OpenAI 兼容的两个音频端点中的
// 哪一个：转录保留原语言，翻译始终以英文作答。两者共用一个 Capability 与一套
// 请求/响应形状，因为 wire 层与后端契约的差异只在这一个字段上，不在字节如何流动上。
type AudioTask string

const (
	AudioTaskTranscribe AudioTask = "transcribe"
	AudioTaskTranslate  AudioTask = "translate"
)

// AudioTranscriptionRequest describes an audio transcription or translation
// call, before any of the audio bytes — which travel separately as the
// audio io.Reader InferenceRuntime.Transcribe takes, the same split
// InputUploadMeta makes for an upload's bytes. Filename carries the source
// extension a backend may need to pick a decoder; it is a label, never a
// filesystem path.
//
// AudioTranscriptionRequest 描述一次音频转录或翻译调用，发生在任何音频字节之前
// ——字节作为 InferenceRuntime.Transcribe 单独接受的 audio io.Reader 传输，与
// InputUploadMeta 对一次上传字节所做的拆分相同。Filename 携带源文件扩展名，供
// 后端据此选择解码器；它是一个标签，绝不是文件系统路径。
type AudioTranscriptionRequest struct {
	Model    string
	Filename string
	Task     AudioTask
	// Language is a BCP-47/ISO-639-1 hint for AudioTaskTranscribe; a backend
	// may ignore it. Meaningless for AudioTaskTranslate, whose output
	// language is always English.
	//
	// Language 是 AudioTaskTranscribe 的 BCP-47/ISO-639-1 提示；后端可以忽略
	// 它。对 AudioTaskTranslate 无意义——它的输出语言恒为英文。
	Language *string
	// Prompt steers the backend's decoding the way OpenAI's own transcription
	// prompt parameter does; it is not a chat prompt.
	//
	// Prompt 按 OpenAI 自家转录接口 prompt 参数的方式引导后端解码；它不是
	// 一个 chat 提示词。
	Prompt      *string
	Temperature *float64
	// ResponseFormat is "text" or "json" (the default when empty). Other
	// OpenAI values (srt, vtt, verbose_json) are out of v1's scope and are
	// rejected by the caller before a request reaches this type.
	//
	// ResponseFormat 取 "text" 或 "json"（留空时默认为 "json"）。OpenAI 的其余
	// 取值（srt、vtt、verbose_json）不在 v1 范围内，调用方在请求到达这个类型
	// 之前就已拒绝。
	ResponseFormat string
}

// AudioTranscriptionResponse is what Transcribe returns once the backend has
// fully processed the audio. Language and Duration are best-effort: a
// backend that does not report them leaves both zero.
//
// AudioTranscriptionResponse 是后端完整处理完音频之后 Transcribe 返回的结果。
// Language 与 Duration 是尽力而为：不报告它们的后端会让两者都保持零值。
type AudioTranscriptionResponse struct {
	Text     string
	Language string
	Duration *float64
}
