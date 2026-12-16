// requestlog.go is the Gateway's side of STATUS.md's P09/C28: it classifies
// a finished, authenticated front-door request into the closed vocabulary
// the design doc requires, and defines the record shape the background
// pusher (requestlogpush.go) batches to the control plane. Each record can
// include the requested model. HTTP error responses keep the response's code
// and message and any dispatch detail, each truncated to a fixed length.
// Stream failures after the HTTP response started use fixed codes and messages.
//
// requestlog.go 是 Gateway 一侧对 STATUS.md P09/C28 的实现：把一次已完成、
// 已鉴权的前门请求，分类进设计文档要求的封闭词汇表，并定义后台推送器
// (requestlogpush.go)批量发往控制面所用的记录形状。每条记录可以包含所请求的模型。
// HTTP 错误答复保留错误码、错误信息与派发详情，各自截断到固定长度。
// HTTP 响应开始后的流失败使用固定错误码和文案。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"AIServeWeave/common/apikey"
	"AIServeWeave/common/runtime"
)

// Outcome values. Closed by design: STATUS.md's P09/C28 requires that no
// free-text error ever reaches the searchable request_logs table, so every
// possible status code must land in one of these, never in the status
// code's own message text.
//
// Outcome 取值。设计上是封闭的：STATUS.md 的 P09/C28 要求任何自由文本错误都
// 不得进入可检索的 request_logs 表，因此每一个可能的状态码都必须落进这些
// 取值之一，而绝不是状态码自身的消息文本。
const (
	OutcomeOK                  = "ok"
	OutcomeInvalidRequest      = "invalid_request"
	OutcomeUnauthorized        = "unauthorized"
	OutcomeForbidden           = "forbidden"
	OutcomeNotFound            = "not_found"
	OutcomeRateLimited         = "rate_limited"
	OutcomeInternal            = "internal"
	OutcomeUpstreamUnavailable = "upstream_unavailable"
	OutcomeError               = "error"
)

// requestLogEndpoint values, the closed set request_logs.endpoint accepts —
// one per inference front door. It is narrower than httpapi's own
// endpointFor, which also covers job-related routes that STATUS.md's P09/C28
// explicitly excludes (they already have J07's persisted history) and the
// Ollama model-management routes, which never dispatch. Values are short
// rather than copied from endpointFor or the usage ledger because the column
// is VARCHAR(16): anthropic_messages would not fit, and widening it is a
// migration this vocabulary does not need.
//
// requestLogEndpoint 取值，是 request_logs.endpoint 所接受的封闭集合——每个
// 推理前门一个。它比 httpapi 自己的 endpointFor 更窄，后者还覆盖了 STATUS.md
// P09/C28 明确排除的 job 相关路由(它们已经有 J07 的持久化历史)，以及从不派发
// 的 Ollama 模型管理路由。取值刻意写短，而不是照搬 endpointFor 或用量账本的
// 名字，因为该列是 VARCHAR(16)：anthropic_messages 放不下，而为这份词汇表
// 加宽列是一次不必要的迁移。
const (
	requestLogEndpointModels         = "models"
	requestLogEndpointChat           = "chat"
	requestLogEndpointEmbeddings     = "embeddings"
	requestLogEndpointResponses      = "responses"
	requestLogEndpointImages         = "images"
	requestLogEndpointMessages       = "messages"
	requestLogEndpointTranscriptions = "transcriptions"
	requestLogEndpointTranslations   = "translations"
	requestLogEndpointRerank         = "rerank"
	requestLogEndpointMessagesCount  = "messages_count"
	requestLogEndpointOllamaChat     = "ollama_chat"
	requestLogEndpointOllamaGenerate = "ollama_generate"
	requestLogEndpointOllamaEmbed    = "ollama_embed"
	requestLogEndpointGeminiGenerate = "gemini_generate"
	requestLogEndpointGeminiEmbed    = "gemini_embed"
	// requestLogEndpointStudioChat and requestLogEndpointStudioFlow are the
	// model calls Studio makes in process for a conversation reply and for a
	// flow's nodes; they never come in over the front door's paths.
	// requestLogEndpointStudioChat 与 requestLogEndpointStudioFlow 是 Studio 在进程内为
	// 对话回复与编排节点发起的模型调用；它们从不经前门的路径进来。
	requestLogEndpointStudioChat = "studio_chat"
	requestLogEndpointStudioFlow = "studio_flow"
)

// outcomeForStatus maps an HTTP status code onto the closed Outcome
// vocabulary. It is a pure function of the status code alone, precisely so
// that no business handler (chat.go, responses.go, embeddings.go, models.go)
// needs to change to support request search — see the design doc's
// "零改动业务 handler" decision.
//
// outcomeForStatus 把一个 HTTP 状态码映射到封闭的 Outcome 词汇表上。它是一个
// 只依赖状态码本身的纯函数，这正是为了让任何业务 handler(chat.go、
// responses.go、embeddings.go、models.go)都无需为支持请求检索而改动——见
// 设计文档"零改动业务 handler"的决定。
func outcomeForStatus(status int) string {
	switch {
	case status >= 200 && status < 300:
		return OutcomeOK
	case status == 400:
		return OutcomeInvalidRequest
	case status == 401:
		return OutcomeUnauthorized
	case status == 403:
		return OutcomeForbidden
	case status == 404:
		return OutcomeNotFound
	case status == 429:
		return OutcomeRateLimited
	case status == 500:
		return OutcomeInternal
	case status == 502 || status == 503 || status == 504:
		return OutcomeUpstreamUnavailable
	default:
		return OutcomeError
	}
}

// requestLogEndpoint reports the closed endpoint value for path, and
// whether path is one of the inference front doors request search covers at
// all. Every other path — job routes, artifact routes, Ollama model
// management, anything unrecognized — returns ok=false, which is the
// middleware's signal to record nothing.
//
// requestLogEndpoint 报告 path 对应的封闭 endpoint 取值，以及 path 是否属于
// 请求检索覆盖的推理前门之一。其余任何路径——job 路由、产物路由、Ollama 模型
// 管理路由、任何无法识别的路径——都返回 ok=false，这是中间件"不记录"的信号。
func requestLogEndpoint(path string) (string, bool) {
	switch path {
	case "/v1/models":
		return requestLogEndpointModels, true
	case "/v1/chat/completions":
		return requestLogEndpointChat, true
	case "/v1/embeddings":
		return requestLogEndpointEmbeddings, true
	case "/v1/responses":
		return requestLogEndpointResponses, true
	case "/v1/images/generations", "/v1/images/edits":
		return requestLogEndpointImages, true
	case "/v1/messages":
		return requestLogEndpointMessages, true
	case anthropicCountPath:
		return requestLogEndpointMessagesCount, true
	case "/v1/audio/transcriptions":
		return requestLogEndpointTranscriptions, true
	case "/v1/audio/translations":
		return requestLogEndpointTranslations, true
	case "/v1/rerank":
		return requestLogEndpointRerank, true
	case "/api/chat":
		return requestLogEndpointOllamaChat, true
	case "/api/generate":
		return requestLogEndpointOllamaGenerate, true
	case "/api/embeddings":
		return requestLogEndpointOllamaEmbed, true
	}
	// Gemini paths carry the model, so they are matched by shape; countTokens
	// never dispatches and is not recorded.
	// Gemini 路径里带模型名，因此按形状匹配；countTokens 从不派发，不记录。
	if action, ok := geminiPathAction(path); ok {
		switch action {
		case "":
			return requestLogEndpointModels, true
		case geminiActionGenerate, geminiActionStream:
			return requestLogEndpointGeminiGenerate, true
		case geminiActionEmbed, geminiActionBatchEmbed:
			return requestLogEndpointGeminiEmbed, true
		}
	}
	return "", false
}

// RequestLogRecord is one finished, authenticated front-door request,
// ready to be pushed to the control plane. It never carries a request or
// response body. Model is set when the requested model is known. ErrorCode,
// ErrorMessage and ErrorDetail are only set for failed requests. It is
// exported specifically so controlplaneclient's RequestLogsClient — an
// implementation of RequestLogClient living outside this package — can be
// typed against it.
//
// RequestLogRecord 是一条已完成、已鉴权的前门请求，可供推送至控制面。它从不
// 携带请求体或响应体。已知请求模型时填写 Model。ErrorCode、ErrorMessage 与
// ErrorDetail 只为失败请求设置。它被特意导出，正是为了让本包之外、RequestLogClient 的实现方
// controlplaneclient 的 RequestLogsClient 能够以它为类型。
type RequestLogRecord struct {
	RequestID   string
	TenantID    string
	KeyDisplay  string
	Endpoint    string
	StatusCode  int
	Outcome     string
	DurationMS  int64
	QueueWaitMS *int64
	ClaudeCLIMS *int64
	CreatedAt   time.Time
	// Model is the model the client asked for, as sent.
	// Model 是客户端请求的模型，按原样记录。
	Model string
	// ErrorCode and ErrorMessage are what the client was answered with: the
	// classification code (model_not_found, internal_error, a runtime error
	// code, …) and the error body's message.
	//
	// ErrorCode 与 ErrorMessage 是答复客户端的内容：分类错误码（model_not_found、
	// internal_error、某个运行时错误码……）与错误体中的信息。
	ErrorCode    string
	ErrorMessage string
	// ErrorDetail is the server-side reason for a failure. Only the operator
	// search shows it.
	//
	// ErrorDetail 是请求失败的服务端原因。只有运维检索会显示它。
	ErrorDetail string
}

// Length limits for the model and error fields, matching the request_logs columns
// they are stored in. Values are cut on a rune boundary.
//
// 模型和错误字段的长度上限，与存放它们的 request_logs 列一致。按 rune 边界截断。
const (
	requestLogModelMax        = 128
	requestLogErrorCodeMax    = 64
	requestLogErrorMessageMax = 512
	requestLogErrorDetailMax  = 1024
	// requestLogErrorBodyMax bounds how much of an error response is kept to
	// read its code and message from; every error body this package writes
	// is far smaller.
	// requestLogErrorBodyMax 限定为读取错误码与错误信息而保留的错误响应长度；本包
	// 写出的任何错误体都远小于它。
	requestLogErrorBodyMax = 4096
)

// requestLogNote collects the requested model and error context while a request is served.
//
// requestLogNote 在请求服务期间收集请求模型和错误上下文。
type requestLogNote struct {
	model     string
	errorCode string
	detail    string
	stream    streamResult
	claude    bool
}

type requestLogNoteKey struct{}

type requestTimingKey struct{}

type requestTimingTotals struct {
	queueWait atomic.Int64
	claudeCLI atomic.Int64
}

// withRequestTiming reuses the totals for Studio calls that log one record
// after several attempts.
func withRequestTiming(ctx context.Context) (context.Context, *requestTimingTotals) {
	if total, ok := ctx.Value(requestTimingKey{}).(*requestTimingTotals); ok {
		return ctx, total
	}
	total := &requestTimingTotals{}
	ctx = context.WithValue(ctx, requestTimingKey{}, total)
	return runtime.WithRequestTimingObserver(ctx, func(timing runtime.RequestTiming) {
		total.queueWait.Add(int64(timing.QueueWait))
		total.claudeCLI.Add(int64(timing.ClaudeCLI))
	}), total
}

// noteRequestModel records the model a request asked for. It is a no-op
// when the request is not being logged.
//
// noteRequestModel 记下请求所要的模型。请求未被记录时为空操作。
func noteRequestModel(ctx context.Context, model string) {
	if note, ok := ctx.Value(requestLogNoteKey{}).(*requestLogNote); ok && note.model == "" {
		note.model = model
	}
}

func noteRequestErrorDetail(ctx context.Context, detail string) {
	if note, ok := ctx.Value(requestLogNoteKey{}).(*requestLogNote); ok && note.detail == "" {
		note.detail = detail
	}
}

// noteDispatchError records a dispatch failure for stream metrics and request
// search. The first logged failure is the one the client was answered with.
//
// noteDispatchError 在 w 是（或包装了）请求日志 writer 时，把一次派发失败的分类
// 错误码与服务端错误记到它的请求日志上。以第一次记下的失败为准：那正是答复客户端
// 的那一次。
func noteDispatchError(w http.ResponseWriter, code string, err error) {
	observedStream(w).fail(err)
	for w != nil {
		if lw, ok := w.(*requestLogWriter); ok {
			if lw.note.errorCode == "" && lw.note.detail == "" {
				lw.note.errorCode = code
				var re *runtime.RuntimeError
				if errors.As(err, &re) && runtime.IsManagedCLI(re.Kind) {
					_, lw.note.detail, _ = cliFailureDetails(re)
				} else if re != nil && re.Kind == runtime.KindClaude {
					lw.note.claude = true
					// Never persist CLI prose or a caller-provided beta name.
					lw.note.detail = runtime.MessagesRejectionReason(re)
					if re.Code == runtime.ErrorRateLimited {
						_, lw.note.detail, _ = claudeLimitDetails(re)
					}
				} else if err != nil {
					lw.note.detail = err.Error()
				}
			}
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

// requestLogWriter is the statusWriter requestLogMiddleware serves through.
// On top of the status it keeps the beginning of an error response, so the
// code and message the client received can be recorded without any handler
// having to report them.
//
// requestLogWriter 是 requestLogMiddleware 所用的 statusWriter。除状态码外，它还
// 保留错误响应的开头，使客户端收到的错误码与错误信息无需任何 handler 上报就能记录。
type requestLogWriter struct {
	*statusWriter
	note *requestLogNote
	body []byte
}

// Write keeps the first requestLogErrorBodyMax bytes of an error response.
// Write 保留错误响应的前 requestLogErrorBodyMax 字节。
func (w *requestLogWriter) Write(b []byte) (int, error) {
	if statusOf(w.statusWriter) >= http.StatusBadRequest && len(w.body) < requestLogErrorBodyMax {
		w.body = append(w.body, b[:min(len(b), requestLogErrorBodyMax-len(w.body))]...)
	}
	return w.statusWriter.Write(b)
}

// errorBodyFields reads the code and message out of an error body in any of
// the shapes this package writes: OpenAI ({"error":{"code","type",
// "message"}}), Anthropic ({"type":"error","error":{"type","message"}}) and
// Ollama ({"error":"message"}) and Gemini ({"error":{"code","message",
// "status"}}). Without a code the error type, or Gemini's status, stands in.
// An unrecognized body yields empty strings.
//
// errorBodyFields 从本包写出的任一形状的错误体中读取错误码与错误信息：OpenAI、
// Anthropic、Ollama 与 Gemini。没有错误码时以错误类型（或 Gemini 的 status）代替。无法识别的错误体返回空字符串。
func errorBodyFields(body []byte) (code, message string) {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil || len(envelope.Error) == 0 {
		return "", ""
	}
	var text string
	if json.Unmarshal(envelope.Error, &text) == nil {
		return "", text
	}
	var detail struct {
		Code    any    `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Status  string `json:"status"`
	}
	if json.Unmarshal(envelope.Error, &detail) != nil {
		return "", ""
	}
	code = detail.Type
	if code == "" {
		code = detail.Status // Gemini: {"error":{"code":400,"status":"INVALID_ARGUMENT"}}
	}
	if c, ok := detail.Code.(string); ok && c != "" {
		code = c
	}
	return code, detail.Message
}

// truncateRunes cuts s to at most limit bytes on a rune boundary.
// truncateRunes 在 rune 边界上把 s 截断到最多 limit 字节。
func truncateRunes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// requestLogSink is what the middleware hands a finished record to. It is
// satisfied by the bounded background pusher (requestlogpush.go); tests use
// a fake. enqueue reports whether the record was accepted, purely so the
// middleware's own tests can observe the outcome — the middleware itself
// never acts differently on false, since a dropped record is the sink's own
// bounded-buffer policy, not something the middleware retries or escalates.
//
// requestLogSink 是中间件把一条完成的记录交付给的对象。它由有界后台推送器
// (requestlogpush.go)实现；测试中用假实现替代。enqueue 报告该记录是否被
// 接受，纯粹是为了让中间件自己的测试能够观察结果——中间件本身从不因 false
// 而采取不同行动，因为一条记录被丢弃是接收端自己的有界缓冲策略，不是中间件
// 需要重试或上报的事情。
type requestLogSink interface {
	enqueue(RequestLogRecord) bool
}

// requestLogMiddleware records one RequestLogRecord per finished request
// that both resolved a tenant identity (auth.middleware already ran) and
// matches one of the front doors requestLogEndpoint covers. It is placed
// after auth.middleware in the chain specifically so IdentityFrom(ctx) is
// already populated when this code runs — see the design doc's "采集链路"
// section for why that ordering avoids any cross-middleware context-sharing
// machinery.
//
// A nil h.requestLogs (no control plane configured to push to) makes this
// middleware a pure pass-through, the same nil-degrades convention every
// other background feature in this package already follows.
//
// requestLogMiddleware 为每一个既解析出了租户身份(auth.middleware 已经跑过)
// 又匹配 requestLogEndpoint 覆盖的前门之一的、已完成的请求，记录一条
// RequestLogRecord。它被特意放在链路中 auth.middleware 之后，好让这段代码
// 运行时 IdentityFrom(ctx) 已经就绪——为什么这个顺序能避免任何跨中间件的
// context 共享机制，见设计文档「采集链路」一节。
//
// h.requestLogs 为 nil(未配置可供推送的控制面)时，本中间件是纯粹的透传，
// 与本包其余每一个后台特性已经遵循的同一种"为 nil 时退化"约定相同。
func (h *handlers) requestLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint, ok := requestLogEndpoint(r.URL.Path)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		h.serveLogged(endpoint, h.clock.Now(), w, r, next)()
	})
}

// serveLogged serves r through next, then returns the function that records
// it as one request under endpoint, timed from start. The caller decides
// whether to record: a Studio call that will be retried records only its last
// attempt. Without a request-log sink or an identity on r, it only serves r
// and returns a no-op.
//
// serveLogged 经 next 服务 r，然后返回一个函数，把它以 endpoint 记为一次请求，计时从 start
// 起算。是否记录由调用方决定：将被重试的 Studio 调用只记最后一次尝试。没有请求日志接收端、
// 或 r 上没有身份时，它只服务 r 并返回空操作。
func (h *handlers) serveLogged(endpoint string, start time.Time, w http.ResponseWriter, r *http.Request, next http.Handler) func() {
	if h.requestLogs == nil {
		next.ServeHTTP(w, r)
		return func() {}
	}
	identity, ok := IdentityFrom(r.Context())
	if !ok {
		next.ServeHTTP(w, r)
		return func() {}
	}
	note := &requestLogNote{}
	sw := &requestLogWriter{statusWriter: &statusWriter{ResponseWriter: w, status: http.StatusOK}, note: note}
	ctx, timing := withRequestTiming(r.Context())
	next.ServeHTTP(sw, r.WithContext(context.WithValue(ctx, requestLogNoteKey{}, note)))
	status := statusOf(sw.statusWriter)
	return func() {
		var keyDisplay string
		if key, ok := requestKey(r); ok {
			keyDisplay = apikey.Display(key)
		}
		durationMS := h.clock.Now().Sub(start).Milliseconds()
		queueWaitMS := max(0, min(durationMS, time.Duration(timing.queueWait.Load()).Milliseconds()))
		record := RequestLogRecord{
			RequestID:   requestIDFrom(r.Context()),
			TenantID:    identity.TenantID,
			KeyDisplay:  keyDisplay,
			Endpoint:    endpoint,
			StatusCode:  status,
			Outcome:     outcomeForStatus(status),
			DurationMS:  durationMS,
			QueueWaitMS: &queueWaitMS,
			CreatedAt:   start,
			Model:       truncateRunes(note.model, requestLogModelMax),
		}
		if elapsed := time.Duration(timing.claudeCLI.Load()); elapsed > 0 {
			cliMS := max(0, min(durationMS, elapsed.Milliseconds()))
			record.ClaudeCLIMS = &cliMS
		}
		if status >= http.StatusBadRequest {
			code, message := errorBodyFields(sw.body)
			if note.errorCode != "" {
				code = note.errorCode
			}
			record.ErrorCode = truncateRunes(code, requestLogErrorCodeMax)
			if note.claude {
				switch status {
				case http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
					record.Outcome = OutcomeInvalidRequest
				case 529:
					record.Outcome = OutcomeUpstreamUnavailable
				}
				if note.detail == "beta_header" {
					message = "capability_rejected: beta_header"
				}
			}
			record.ErrorMessage = truncateRunes(message, requestLogErrorMessageMax)
			record.ErrorDetail = truncateRunes(note.detail, requestLogErrorDetailMax)
		} else if outcome, code, message := streamLogError(note.stream); code != "" {
			record.Outcome = outcome
			record.ErrorCode = code
			record.ErrorMessage = message
		}
		if !h.requestLogs.enqueue(record) {
			h.metrics.RequestLogDropped()
		}
	}
}

// streamLogError keeps the HTTP status on the record and classifies failures
// reported after the response was committed using the existing outcome values.
func streamLogError(result streamResult) (outcome, code, message string) {
	switch result {
	case streamUpstreamError:
		return OutcomeUpstreamUnavailable, "stream_upstream_error", "The upstream stream ended with an error."
	case streamTimeout:
		return OutcomeUpstreamUnavailable, "stream_timeout", "The stream timed out."
	case streamRateLimited:
		return OutcomeRateLimited, "stream_rate_limited", "The upstream rate limit ended the stream."
	case streamIncomplete:
		return OutcomeError, "stream_incomplete", "The stream reported an incomplete response."
	case streamRejected:
		return OutcomeError, "stream_rejected", "The stream was rejected after the response started."
	case streamClientCancelled:
		return OutcomeError, "stream_client_cancelled", "The client cancelled the stream."
	case streamWriteError:
		return OutcomeError, "stream_write_error", "The Gateway could not write the stream to the client."
	default:
		return "", "", ""
	}
}

// studioLogged adapts next so each call through it is recorded in request
// search under endpoint, for a front-door handler Studio calls in process.
//
// studioLogged 包装 next，使经它的每次调用都以 endpoint 记入请求检索，用于 Studio 在进程内
// 调用的前门 handler。
func (h *handlers) studioLogged(endpoint string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.serveLogged(endpoint, h.clock.Now(), w, r, next)()
	}
}
