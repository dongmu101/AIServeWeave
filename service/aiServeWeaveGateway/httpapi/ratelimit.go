package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"time"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// This file enforces a tenant's quota on the way in, and charges what the
// request actually cost on the way out.
//
// Two things make that awkward enough to be worth stating. The cost of a
// request is not known when it is admitted — a chat completion's token count
// arrives with the response — so the charge happens at the end, through a sink
// the handlers write their usage into. And the enforcement has to sit inside
// authentication, because there is no tenant to enforce against until the key
// has been resolved.
//
// 本文件在入口处执行租户的配额，并在出口处按请求的实际代价扣费。
//
// 有两件事让这件事别扭到值得写下来。请求被接纳时它的代价还不知道——一次 chat
// completion 的 token 数随响应一起到达——因此扣费发生在末尾，经由一个各处理器把用量
// 写进去的 sink。而执行必须坐在鉴权内侧，因为在 key 被解析出来之前，根本没有可供执行
// 的租户。

// usageSink collects what one request cost, for the charge at its end. It is
// carried on the request context rather than returned, because the handlers
// that know the cost are several layers below the middleware that charges it.
//
// usageSink 收集一个请求的代价，供其末尾扣费使用。它挂在请求 context 上而不是被返回，
// 因为知道代价的那些处理器，比扣费的那个中间件低好几层。
type usageSink struct {
	tokens int
}

type usageSinkKey struct{}

// recordUsage records a backend-reported usage against the metrics, the
// tenant's token allowance (when the request is subject to a quota), and the
// durable usage ledger (STATUS.md's P2 "按租户/模型的持久化用量账本"). Every
// handler that learns a token count calls it instead of the metrics recorder
// directly, so a new endpoint cannot start serving traffic that is metered but
// never billed or never ledgered.
//
// endpoint and model identify the record for the ledger only — h.metrics.Usage
// deliberately never receives them, for the cardinality reason its own doc
// comment (metrics.go) explains. model is never raw client free text: this
// method is only ever called from a dispatch success path, after the
// scheduler has already resolved the request against a modelroute alias.
//
// recordUsage 把后端上报的用量同时记入指标、（当该请求受配额约束时）租户的
// token 额度，以及持久化用量账本（STATUS.md 的 P2「按租户/模型的持久化用量
// 账本」）。每个得知 token 数的处理器都调用它而不是直接调用指标记录器，这样
// 新端点就不会开始承载「有度量却从不计费、也从不入账」的流量。
//
// endpoint 与 model 只用来标识账本里的这条记录——h.metrics.Usage 刻意从不
// 接收它们，理由见它自己的文档注释（metrics.go）里关于基数的说明。model
// 从不是客户端的自由文本：本方法只在派发成功路径上被调用，此时调度器早已
// 把请求解析到了一个 modelroute 别名上。
func (h *handlers) recordUsage(ctx context.Context, usage runtime.Usage, elapsed time.Duration, endpoint, model string) {
	h.recordUsageOn(ctx, scheduler.Candidate{}, usage, elapsed, endpoint, model)
}

// recordUsageOn is recordUsage for a request known to have been served by
// nodeID, which the ledger record carries when that node is tenant-owned.
//
// recordUsageOn 是已知由 nodeID 服务的请求所用的 recordUsage；该节点为商户自有时，
// 账本记录会带上它。
func (h *handlers) recordUsageOn(ctx context.Context, candidate scheduler.Candidate, usage runtime.Usage, elapsed time.Duration, endpoint, model string) {
	h.metrics.Usage(usage, elapsed)
	if sink, ok := ctx.Value(usageSinkKey{}).(*usageSink); ok {
		sink.tokens += usage.TotalTokens
	}
	h.ledgerUsage(ctx, candidate, usage, endpoint, model)
}

// ledgerUsage enqueues usage into the durable usage ledger, when one is
// configured and there is something to record. Two conditions skip the
// enqueue rather than writing a record: a usage with neither tokens nor a
// counted meter such as images or video seconds (some backends omit it on
// intermediate chunks; there is nothing to bill) and a request
// with no resolved tenant identity (an unauthenticated deployment has no
// tenant to ledger against — the same no-op rateLimit already applies).
// nodeID reaches the record so the control plane can leave a tenant's own
// node, or a platform node an operator made free, unbilled.
//
// ledgerUsage 在配置了账本、且确有内容可记时，把用量入队进持久化用量账本。
// 两种情形会跳过入队而不是写入一条记录：既没有 token、也没有图像张数或视频秒数等
// 数量计量项的用量（部分后端在中间 chunk 上不上报用量；此时无可计费之物），与没有
// 解析出租户身份的请求（未启用鉴权的
// 部署没有可记账的租户——与 rateLimit 已经采用的同一种空操作）。
// nodeID 写入记录，使控制面不对商户自有节点或运维设为免费的平台节点计费。
func (h *handlers) ledgerUsage(ctx context.Context, candidate scheduler.Candidate, usage runtime.Usage, endpoint, model string) {
	if h.usageLedger == nil {
		return
	}
	if usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.TotalTokens == 0 && !countsUnits(usage) {
		return
	}
	identity, ok := IdentityFrom(ctx)
	if !ok || identity.TenantID == "" {
		return
	}
	details, attributes := h.usageDetails(usage)
	var agentID string
	if candidate.Kind == runtime.KindClaudeCodeAgent {
		agentID = candidate.RuntimeID
	}
	accepted := h.usageLedger.enqueue(UsageRecord{
		Details:       details,
		Attributes:    attributes,
		NodeID:        candidate.NodeID,
		ClaudeAgentID: agentID, CachePrefix: usage.CachePrefix,
		KeyID:            identity.KeyID,
		UserID:           identity.UserID,
		RequestID:        requestIDFrom(ctx),
		TenantID:         identity.TenantID,
		Model:            model,
		Endpoint:         endpoint,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
		CreatedAt:        h.clock.Now(),
	})
	if !accepted {
		h.metrics.UsageLedgerDropped()
	}
}

// countsUnits reports whether usage counts something other than tokens.
// countsUnits 报告 usage 是否计量了 token 之外的数量。
func countsUnits(usage runtime.Usage) bool {
	for meter, n := range usage.Details {
		if n > 0 && !pricing.IsTokenMeter(meter) {
			return true
		}
	}
	return false
}

// ledgerImage records what a provider billed for one image request, when it
// bills by the image. Other image backends report tokens or nothing, and are
// not charged for.
//
// ledgerImage 在供应商按张计费时，记录它为一次图像请求计费的数量。其他图像后端上报 token
// 或不上报，不收费。
func (h *handlers) ledgerImage(ctx context.Context, candidate scheduler.Candidate, usage *runtime.Usage, model string) {
	if usage == nil || usage.Details[pricing.MeterImage] <= 0 {
		return
	}
	h.ledgerUsage(ctx, candidate, runtime.Usage{Details: map[string]int64{pricing.MeterImage: usage.Details[pricing.MeterImage]}}, UsageEndpointImageGeneration, model)
}

// usageDetails returns the details and attributes a ledger record carries:
// the backend's breakdown plus the reasoning share as
// pricing.MeterReasoning, filtered so that one misbehaving backend cannot
// get a whole batch refused by the control plane's strict check. Dropped
// entries are counted, and the record itself is kept.
//
// usageDetails 返回账本记录携带的明细与属性：后端的细分，加上作为
// pricing.MeterReasoning 的推理部分，并经过过滤，使一个行为异常的后端不会让控制面的
// 严格校验拒绝整批。被丢弃的项计入指标，记录本身保留。
func (h *handlers) usageDetails(usage runtime.Usage) (map[string]int64, map[string]string) {
	raw := usage.Details
	if usage.ReasoningTokens > 0 {
		raw = maps.Clone(raw)
		if raw == nil {
			raw = map[string]int64{}
		}
		if _, reported := raw[pricing.MeterReasoning]; !reported {
			raw[pricing.MeterReasoning] = int64(usage.ReasoningTokens)
		}
	}
	details, droppedDetails := pricing.SanitizeDetails(raw)
	attributes, droppedAttributes := pricing.SanitizeAttributes(usage.Attributes)
	if dropped := droppedDetails + droppedAttributes; dropped > 0 {
		h.metrics.UsageDetailsDropped(dropped)
	}
	return details, attributes
}

// rateLimit wraps next with quota enforcement. It is a no-op for a request
// with no identity: an unauthenticated deployment has no tenant to bill, and
// inventing one would mean every local development request shared a single
// bucket.
//
// rateLimit 用配额执行包裹 next。对没有身份的请求它什么都不做：未启用认证的部署没有
// 可记账的租户，而凭空造一个会让所有本地开发请求共用同一个桶。
func (h *handlers) rateLimit(next http.Handler) http.Handler {
	if h.limiter == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := IdentityFrom(r.Context())
		if !ok || identity.TenantID == "" || identity.Limits.Unlimited() {
			next.ServeHTTP(w, r)
			return
		}

		lease, err := h.limiter.Acquire(r.Context(), identity.TenantID, identity.Limits)
		if err != nil {
			// A canceled wait is not a limiter outage. Never dispatch it.
			// 请求在等待期间已结束，不能作为限流器故障放行。
			if cause := r.Context().Err(); cause != nil {
				if errors.Is(cause, context.DeadlineExceeded) {
					writeOpenAIError(w, http.StatusGatewayTimeout, "timeout_error", "timeout", "request deadline passed while waiting for tenant capacity")
				}
				return
			}
			if rejected, isRejection := asRejection(err); isRejection {
				h.metrics.RateLimited(rejected.Reason)
				writeRateLimited(w, rejected)
				return
			}
			// The limiter itself could not answer. Failing the request would
			// hand every caller a 5xx the moment the limiter's backing store
			// blinks, so the request is let through and the failure is logged:
			// a quota briefly unenforced is a smaller harm than an outage, and
			// this is the choice the Limiter contract leaves to the caller.
			//
			// 限流器自身无法作答。让请求失败，就会在限流器的后端存储一眨眼的工夫里
			// 给每个调用方一个 5xx，因此请求被放行、失败被记录：配额短暂失去执行，
			// 比一次服务中断危害更小，而这正是 Limiter 契约留给调用方的选择。
			h.logger.Error("the rate limiter could not answer; letting the request through",
				slog.Any("error", err),
				slog.String("request_id", requestIDFrom(r.Context())))
			h.metrics.LimiterUnavailable()
			next.ServeHTTP(w, r)
			return
		}

		sink := &usageSink{}
		r = r.WithContext(context.WithValue(r.Context(), usageSinkKey{}, sink))
		// Release runs on the way out whatever happened, including a panic
		// unwinding through here: a concurrency slot that is only returned on
		// the happy path is a slot that leaks on the unhappy one.
		//
		// 无论发生什么，Release 都在出口处运行，包括 panic 从这里穿过：一个只在顺利
		// 路径上归还的并发槽，在不顺利的路径上就是泄漏。
		defer func() {
			// The request's own context may already be cancelled — a client
			// that hung up — and the charge must still be recorded, so the
			// release does not inherit that cancellation.
			//
			// 请求自身的 context 可能已被取消——调用方挂断了——而这笔扣费仍然必须
			// 记上，因此释放不继承那次取消。
			lease.Release(context.WithoutCancel(r.Context()), sink.tokens)
		}()
		next.ServeHTTP(w, r)
	})
}

// asRejection narrows an Acquire error to a limit rejection.
//
// asRejection 把一个 Acquire 错误收窄为「被限制拒绝」。
func asRejection(err error) (*ratelimit.RejectedError, bool) {
	var rejected *ratelimit.RejectedError
	if errors.As(err, &rejected) {
		return rejected, true
	}
	return nil, false
}

// writeRateLimited answers a rejected request. Retry-After carries the
// limiter's own computed wait, so a well-behaved client retries once at the
// right moment instead of polling and turning one rejection into a storm.
//
// writeRateLimited 应答一个被拒绝的请求。Retry-After 携带限流器自己算出的等待时长，
// 因此守规矩的客户端只会在正确的时刻重试一次，而不是靠轮询把一次拒绝变成一场风暴。
func writeRateLimited(w http.ResponseWriter, rejected *ratelimit.RejectedError) {
	seconds := int(rejected.RetryAfter.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", string(rejected.Reason),
		"this tenant is over its "+string(rejected.Reason)+" limit; retry after "+strconv.Itoa(seconds)+"s")
}
