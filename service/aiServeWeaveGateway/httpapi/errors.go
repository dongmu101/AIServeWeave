package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// openAIErrorBody is the error shape every OpenAI-compatible client already
// knows how to parse.
type openAIErrorBody struct {
	Error openAIError `json:"error"`
}

type openAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

// writeOpenAIError writes an OpenAI-shaped error body. message is a fixed,
// generic string per error class — never the upstream error text, which may
// echo backend detail this Gateway has no business repeating to the caller.
func writeOpenAIError(w http.ResponseWriter, status int, errType, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(openAIErrorBody{Error: openAIError{Message: message, Type: errType, Code: code}})
}

// handleDispatchError logs the real error server-side and writes a generic,
// classified error to the client. It is the single place a *runtime.RuntimeError
// or scheduler.ErrNoCapableNode becomes an HTTP response, so every handler
// maps errors the same way.
func handleDispatchError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status, errType, code, message := dispatchErrorDetails(logger, err)
	noteDispatchError(w, code, err)
	setRetryAfter(w, err)
	writeOpenAIError(w, status, errType, code, message)
}

// modelUnavailableRetryAfter is the Retry-After, in seconds, sent with
// scheduler.ErrModelUnavailable: the request already waited for the node, so
// a client that retries this much later is most likely served.
//
// modelUnavailableRetryAfter 是随 scheduler.ErrModelUnavailable 发送的 Retry-After
// 秒数：请求已经等过节点，客户端在这之后重试多半能得到服务。
const modelUnavailableRetryAfter = "5"

// backpressureRetryAfter is the Retry-After, in seconds, sent when every
// candidate was busy. A slot frees when some request finishes, which no one
// can predict, so this is the shortest hint that is not a busy-retry
// invitation, the same choice the tenant concurrency limit makes.
//
// backpressureRetryAfter 是所有候选都繁忙时发送的 Retry-After 秒数。名额在某个请求结束时
// 才腾出，无法预测，因此取不至于变成忙重试邀请的最短提示，与租户并发限额的取值相同。
const backpressureRetryAfter = "1"

// setRetryAfter sets the Retry-After header from a rate_limited error's
// RetryAfter, rounded up to whole seconds, so a client that honours the header
// waits until the quota the scheduler is cooling down on comes back.
// scheduler.ErrModelUnavailable gets modelUnavailableRetryAfter and
// backpressure gets backpressureRetryAfter. Any other error, or a
// rate_limited one with no RetryAfter, leaves the header unset.
//
// setRetryAfter 依据 rate_limited 错误的 RetryAfter 设置 Retry-After 响应头（向上取整
// 到秒），让遵守该头的客户端等到调度器正在冷却的那份额度恢复。
// scheduler.ErrModelUnavailable 设置为 modelUnavailableRetryAfter，backpressure 设置为
// backpressureRetryAfter。其他错误、或没有 RetryAfter 的 rate_limited 错误不设置该头。
func setRetryAfter(w http.ResponseWriter, err error) {
	if errors.Is(err, scheduler.ErrModelUnavailable) {
		w.Header().Set("Retry-After", modelUnavailableRetryAfter)
		return
	}
	var rtErr *runtime.RuntimeError
	if !errors.As(err, &rtErr) {
		return
	}
	if seconds := retryAfterSeconds(rtErr); seconds != "" {
		w.Header().Set("Retry-After", seconds)
	}
}

func retryAfterSeconds(rtErr *runtime.RuntimeError) string {
	if rtErr.Code == runtime.ErrorBackpressure {
		return backpressureRetryAfter
	}
	if rtErr.Code != runtime.ErrorRateLimited || rtErr.RetryAfter <= 0 {
		return ""
	}
	return strconv.FormatInt(int64((rtErr.RetryAfter-1)/time.Second)+1, 10)
}

// Only fixed tunnel tags can select a public response. Do not echo the
// Agent's message, including when talking to older versions.
// 仅按固定分类生成响应，不回显旧版或未知 Agent 的错误原文。
func claudeLimitDetails(e *runtime.RuntimeError) (stage, reason, message string) {
	if e.Operation == "schedule" {
		return "gateway_cooldown", "cooldown", "gateway cooldown after a rate limit"
	}
	switch e.Message {
	case runtime.ClaudeTemporaryLimit:
		return "agent", "temporary_rate_limit", "Claude is temporarily rate limited"
	case runtime.ClaudeResetLimit:
		return "agent", "upstream_rate_limit", "Claude upstream rate limit reached"
	case string(runtime.QuotaBackoff):
		return "agent", "quota_backoff", "agent backoff after a temporary rate limit"
	case string(runtime.QuotaReset):
		return "agent", "quota_reset", "agent is waiting for the upstream reset"
	case string(runtime.QuotaSpent):
		return "agent", "quota_spent", "Claude subscription quota exhausted"
	default:
		return "agent", "rate_limited", "Claude is rate limited"
	}
}

// dispatchErrorDetails classifies a scheduler/runtime dispatch failure into
// the status, error type, code and message every front door reports it as,
// and logs the real error server-side. It is the single place a
// *runtime.RuntimeError or scheduler.ErrNoCapableNode is turned into a
// classification, so a second wire protocol (anthropic.go's error body) can
// reuse the same judgment handleDispatchError already makes instead of
// re-deriving it.
func dispatchErrorDetails(logger *slog.Logger, err error) (status int, errType, code, message string) {
	if errors.Is(err, scheduler.ErrModelUnavailable) {
		logger.Warn("the requested model's nodes are temporarily unavailable")
		return http.StatusServiceUnavailable, "api_error", "model_unavailable",
			"the requested model is temporarily unavailable, retry shortly"
	}
	if errors.Is(err, scheduler.ErrNoCapableNode) {
		logger.Warn("no node can serve this request")
		return http.StatusNotFound, "invalid_request_error", "model_not_found",
			"the requested model is not available on any connected node"
	}

	var rtErr *runtime.RuntimeError
	if !errors.As(err, &rtErr) {
		logger.Error("dispatch failed with an unclassified error")
		return http.StatusInternalServerError, "api_error", "internal_error", "internal error"
	}

	attrs := []any{"code", string(rtErr.Code), "runtime_id", rtErr.RuntimeID, "retryable", rtErr.Retryable}
	filter, rejection := runtime.ClaudeFilterReason(err), runtime.MessagesRejectionReason(err)
	if errors.Is(err, scheduler.ErrAmbiguousMessagesDocument) {
		filter = "ambiguous_original_json"
	}
	if runtime.IsManagedCLI(rtErr.Kind) {
		stage, reason, detail := cliFailureDetails(rtErr)
		logger.Error("dispatch failed", "kind", rtErr.Kind, "runtime_id", rtErr.RuntimeID, "stage", stage, "reason", reason, "status", rtErr.StatusCode, "retry_after_ms", rtErr.RetryAfter.Milliseconds())
		if seconds := retryAfterSeconds(rtErr); seconds != "" {
			return 429, "rate_limit_error", string(rtErr.Code), detail + "; retry in " + seconds + "s"
		}
		switch {
		case rtErr.Code == runtime.ErrorRateLimited:
			return 429, "rate_limit_error", string(rtErr.Code), detail
		case rtErr.StatusCode == 413:
			return 413, "invalid_request_error", "request_too_large", "the request exceeds the CLI size limit"
		case rtErr.Code == runtime.ErrorUnauthorized:
			return 503, "api_error", "cli_unavailable", "CLI authentication or permission unavailable"
		case rtErr.StatusCode == 503 || rtErr.StatusCode == 529:
			return 503, "overloaded_error", "overloaded_error", "the CLI upstream is temporarily overloaded"
		case rtErr.Code == runtime.ErrorProtocol:
			return 502, "api_error", "protocol_error", "the CLI returned an invalid response"
		}
		return classify(rtErr.Code)
	}
	switch {
	case filter != "":
		attrs = append(attrs, "stage", "gateway_filter", "filter_reason", filter)
	case rejection != "":
		attrs = append(attrs, "stage", "claude_cli", "rejection", rejection, "status", rtErr.StatusCode)
	case rtErr.Code == runtime.ErrorBackpressure:
		attrs = append(attrs, "reason", "capacity")
		message = "no node has capacity for this request"
	case rtErr.Kind == runtime.KindClaude && rtErr.Code == runtime.ErrorRateLimited:
		stage, reason, detail := claudeLimitDetails(rtErr)
		attrs = append(attrs, "stage", stage, "reason", reason)
		message = detail
		if rtErr.RetryAfter > 0 {
			attrs = append(attrs, "retry_after_ms", rtErr.RetryAfter.Milliseconds())
		}
	case rtErr.Kind == runtime.KindClaude:
		attrs = append(attrs, "stage", "agent", "status", rtErr.StatusCode)
		if rtErr.Message == runtime.ClaudeUnsafeTools {
			attrs = append(attrs, "reason", "unsafe_tools")
		}
	default:
		attrs = append(attrs, "error", rtErr)
	}
	logger.Error("dispatch failed", attrs...)
	if rtErr.Code == runtime.ErrorInvalidConfig && (rtErr.Kind == runtime.KindClaude || rtErr.Kind == runtime.KindAnthropic || rtErr.Kind == runtime.KindAnthropicCompatible) && runtime.Claude56Error(rtErr.Message).Known() {
		return http.StatusBadRequest, "invalid_request_error", string(rtErr.Code), rtErr.Message
	}
	if message != "" {
		if seconds := retryAfterSeconds(rtErr); seconds != "" {
			message += "; retry in " + seconds + "s"
		}
		return http.StatusTooManyRequests, "rate_limit_error", string(rtErr.Code), message
	}
	if message := runtime.MessagesRejectionMessage(rtErr); message != "" {
		status := http.StatusBadRequest
		if rtErr.StatusCode == http.StatusRequestEntityTooLarge || rtErr.StatusCode == http.StatusUnprocessableEntity {
			status = rtErr.StatusCode
		}
		return status, "invalid_request_error", string(rtErr.Code), message
	}

	if rtErr.Kind == runtime.KindClaude && rtErr.Operation == "account" && rtErr.Code == runtime.ErrorUpstream {
		return 503, "api_error", "subscription_unavailable", "the Claude subscription is temporarily unavailable"
	}
	if rtErr.Kind == runtime.KindClaude && rtErr.Operation == "messages" && rtErr.Code == runtime.ErrorUpstream {
		if rtErr.Message == runtime.ClaudeUnsafeTools {
			return http.StatusBadGateway, "api_error", "unsafe_tool_call", "the model called a tool this request did not declare, so the turn was stopped"
		}
		switch rtErr.StatusCode {
		case 529:
			return 529, "overloaded_error", "overloaded_error", "Claude is temporarily overloaded"
		case 401, 403:
			return 503, "api_error", "subscription_unavailable", "the Claude subscription is temporarily unavailable"
		}
	}
	return classify(rtErr.Code)
}

// classify maps a runtime.ErrorCode to the HTTP status and generic body an
// OpenAI-compatible client gets back. The mapping only needs to be
// consistent, not identical to OpenAI's own — no client branches on our
// exact code string, only on the type and status.
func classify(code runtime.ErrorCode) (status int, errType, errCode, message string) {
	switch code {
	case runtime.ErrorInvalidConfig, runtime.ErrorProtocol:
		return http.StatusBadRequest, "invalid_request_error", string(code), "the request could not be processed"
	case runtime.ErrorUnauthorized:
		return http.StatusUnauthorized, "invalid_request_error", string(code), "the node rejected this request's credentials"
	case runtime.ErrorCapability:
		return http.StatusBadRequest, "invalid_request_error", string(code), "the selected model does not support this request"
	case runtime.ErrorRateLimited, runtime.ErrorBackpressure:
		return http.StatusTooManyRequests, "rate_limit_error", string(code), "no node had capacity for this request; retry shortly"
	case runtime.ErrorTimeout:
		return http.StatusGatewayTimeout, "timeout_error", string(code), "the request timed out"
	case runtime.ErrorResponseTooLarge:
		return http.StatusRequestEntityTooLarge, "invalid_request_error", string(code), "the response exceeded the size limit"
	case runtime.ErrorConnection, runtime.ErrorClosed:
		return http.StatusServiceUnavailable, "api_error", string(code), "the selected node is unavailable"
	case runtime.ErrorUpstream:
		return http.StatusBadGateway, "api_error", string(code), "the backend returned an error"
	default:
		return http.StatusInternalServerError, "api_error", string(code), "internal error"
	}
}

func cliFailureDetails(e *runtime.RuntimeError) (stage, reason, message string) {
	if e.Code == runtime.ErrorBackpressure {
		return "agent", "capacity", "no node has capacity for this request"
	}
	if e.Code != runtime.ErrorRateLimited {
		return "agent", string(e.Code), ""
	}
	if e.Operation == "schedule" {
		return "gateway_cooldown", "cooldown", "gateway cooldown after a rate limit"
	}
	switch e.Message {
	case runtime.CLITemporaryLimit:
		return "cli", "temporary_rate_limit", "CLI upstream is temporarily rate limited"
	case runtime.CLIResetLimit:
		return "cli", "upstream_rate_limit", "CLI upstream rate limit reached"
	case string(runtime.QuotaSpent), string(runtime.QuotaReset), string(runtime.QuotaBackoff):
		return "agent", e.Message, "CLI is cooling down after a rate limit"
	}
	return "cli", "rate_limited", "CLI upstream is rate limited"
}

// The status line may already be committed. Record one safe terminal cause
// and let each front door use its existing stream envelope.
func (h *handlers) cliStreamFailure(w http.ResponseWriter, r *http.Request, c scheduler.Candidate, err error) (int, string, string, string) {
	status, typ, code, msg := dispatchErrorDetails(h.logger.With("request_id", requestIDFrom(r.Context()), "node_id", c.NodeID, "response_stage", "model_event"), err)
	noteDispatchError(w, code, err)
	return status, typ, code, msg
}
