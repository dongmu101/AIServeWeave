package qwen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"

	"AIServeWeave/common/runtime"
)

const (
	// maxResponseBytes bounds a JSON reply. The largest legitimate one is a
	// full embedding batch (10 vectors of 2048 numbers).
	// maxResponseBytes 限制 JSON 答复。最大的合法答复是一整批向量（10 条、每条 2048 维）。
	maxResponseBytes = 4 << 20
	// maxErrorText bounds how much provider error text is kept.
	// maxErrorText 限制保留的供应商错误文本长度。
	maxErrorText = 2048
)

// options are what every SDK call is made with. The SDK services are built
// directly rather than through openai.NewClient, which reads OPENAI_* from
// the environment and could send an unrelated key, organization or header to
// this provider. Retries belong to the Gateway, which knows what is safe to
// repeat.
//
// options 是每次 SDK 调用使用的选项。这里直接构造 SDK 服务而不经 openai.NewClient：后者
// 会读取环境中的 OPENAI_*，可能把无关的 Key、组织或请求头发给这个供应商。重试归
// Gateway，由它判断什么可以安全重复。
func (r *Runtime) options() []option.RequestOption {
	opts := []option.RequestOption{
		option.WithBaseURL(r.cfg.BaseURL),
		option.WithHTTPClient(r.http),
		option.WithMaxRetries(0),
		option.WithMiddleware(r.guard),
	}
	if r.cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(r.cfg.APIKey))
	}
	for name, value := range r.cfg.Headers {
		opts = append(opts, option.WithHeader(name, value))
	}
	return opts
}

// guard sits between the SDK and the HTTP client. It drops the SDK's
// telemetry headers, and turns any non-2xx answer into a RuntimeError before
// the SDK sees it: the SDK loses the status code when an error body is not
// shaped like OpenAI's, which this provider's gateway errors are not, and
// it reads response bodies without a limit.
//
// guard 位于 SDK 与 HTTP 客户端之间。它去掉 SDK 的遥测请求头，并在 SDK 看到之前把任何
// 非 2xx 答复转换为 RuntimeError：错误体不是 OpenAI 格式时 SDK 会丢掉状态码，而这个
// 供应商的网关错误正是如此；SDK 读取响应体也没有上限。
func (r *Runtime) guard(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	for name := range req.Header {
		if strings.HasPrefix(name, "X-Stainless-") {
			req.Header.Del(name)
		}
	}
	resp, err := next(req)
	if err != nil {
		return nil, err
	}
	return r.checked(resp)
}

// checked returns resp with a bounded body when it succeeded, and a
// RuntimeError otherwise. A redirect is a failure: following one would hand
// the key to an address nobody declared.
//
// checked 在成功时返回响应体有上限的 resp，否则返回 RuntimeError。重定向算失败：跟随它会
// 把 Key 交给没有人声明过的地址。
func (r *Runtime) checked(resp *http.Response) (*http.Response, error) {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType != "text/event-stream" {
			resp.Body = &boundedBody{ReadCloser: resp.Body, left: maxResponseBytes}
		}
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 400 {
		return nil, &runtime.RuntimeError{Code: runtime.ErrorProtocol, StatusCode: resp.StatusCode, Message: fmt.Sprintf("redirect not followed (HTTP %d)", resp.StatusCode)}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	err := r.providerError(resp.StatusCode, body)
	if err.Code == runtime.ErrorRateLimited {
		err.RetryAfter = runtime.ParseRetryAfter(resp.Header.Get("Retry-After"))
	}
	return nil, err
}

// errTooLarge is what boundedBody fails with.
// errTooLarge 是 boundedBody 失败时返回的错误。
var errTooLarge = &runtime.RuntimeError{Code: runtime.ErrorResponseTooLarge, Message: "response exceeded maximum allowed size"}

type boundedBody struct {
	io.ReadCloser
	left int64
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.left {
		return 0, errTooLarge
	}
	b.left -= int64(n)
	return n, err
}

// apiError is an error document in either of the provider's two shapes:
// {"error":{"code","message"}} from the OpenAI-compatible endpoints,
// {"code","message"} from the native ones.
//
// apiError 是供应商两种格式之一的错误文档：OpenAI 兼容端点为 {"error":{"code","message"}}，
// 原生端点为 {"code","message"}。
type apiError struct {
	Code    string
	Message string
}

func parseAPIError(body []byte) apiError {
	var doc struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Error   *struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return apiError{}
	}
	code, message := doc.Code, doc.Message
	if doc.Error != nil {
		code, message = doc.Error.Code, doc.Error.Message
	}
	var out apiError
	_ = json.Unmarshal(code, &out.Code) // a numeric code stays empty / 数字错误码保持为空
	out.Message = message
	return out
}

// contentRejected reports whether code is the provider's content check
// refusing an input or output.
//
// contentRejected 报告 code 是否为供应商内容检查拒绝输入或输出。
func contentRejected(code string) bool {
	code = strings.ToLower(strings.ReplaceAll(code, "_", ""))
	return strings.Contains(code, "datainspectionfailed") || strings.Contains(code, "ipinfringement")
}

// classifyCode refines a status with the provider's own error code. An
// account in arrears is answered with HTTP 400, yet no request on this key
// can succeed, so it is reported like a refused key.
//
// classifyCode 用供应商自己的错误码细化状态码。账户欠费以 HTTP 400 作答，但这把 Key 上
// 的任何请求都不会成功，因此按 Key 被拒绝上报。
func classifyCode(status int, code string) runtime.ErrorCode {
	lower := strings.ToLower(code)
	switch {
	case strings.Contains(lower, "arrearage"), strings.Contains(lower, "invalidapikey"), strings.Contains(lower, "invalid_api_key"):
		return runtime.ErrorUnauthorized
	case strings.Contains(lower, "throttling"), strings.Contains(lower, "limit_requests"), strings.Contains(lower, "limit_burst_rate"), strings.Contains(lower, "insufficient_quota"):
		return runtime.ErrorRateLimited
	case status == 0:
		return runtime.ErrorUpstream
	}
	return runtime.ErrorCodeFromStatus(status)
}

// providerError builds the error for a failed answer; status 0 means the
// error arrived inside an otherwise successful stream.
//
// providerError 为一次失败的答复构造错误；status 为 0 表示错误出现在原本成功的流中。
func (r *Runtime) providerError(status int, body []byte) *runtime.RuntimeError {
	parsed := parseAPIError(body)
	message := strings.TrimSpace(parsed.Message)
	switch {
	case message != "" && parsed.Code != "":
		message = parsed.Code + ": " + message
	case message == "" && parsed.Code != "":
		message = parsed.Code
	case message == "":
		// Not an error document: a proxy's page, which helps nobody.
		// 不是错误文档，而是代理的页面，对谁都没有帮助。
		message = "the provider refused the request"
	}
	if len(message) > maxErrorText {
		message = message[:maxErrorText] + "...(truncated)"
	}
	code := classifyCode(status, parsed.Code)
	return &runtime.RuntimeError{
		Code:       code,
		StatusCode: status,
		Message:    runtime.Redact(message, r.cfg.APIKey),
		Retryable:  code == runtime.ErrorRateLimited || code == runtime.ErrorUpstream,
		Cause:      providerCode(parsed.Code),
	}
}

// providerCode is the provider's own error code, kept as a cause so a caller
// can act on it without reading the message.
//
// providerCode 是供应商自己的错误码，作为 cause 保留，使调用方无需读取消息即可据此处理。
type providerCode string

var codePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func (c providerCode) Error() string {
	if !codePattern.MatchString(string(c)) {
		return "unspecified provider error"
	}
	return string(c)
}

// mediaFailure replaces a provider's message on an image or video request
// with its error code: those messages can quote the prompt, which must not
// reach a log.
//
// mediaFailure 把图像或视频请求上的供应商消息替换为其错误码：这些消息可能引用提示词，
// 而提示词不得进入日志。
func mediaFailure(err error) error {
	var rerr *runtime.RuntimeError
	var code providerCode
	if !errors.As(err, &rerr) || !errors.As(err, &code) {
		return err
	}
	out := *rerr
	out.Message = "the provider refused the request: " + code.Error()
	if contentRejected(string(code)) {
		out.Message = runtime.VideoContentRejected
	}
	return &out
}

// failure gives err this runtime's identity and a code. ctx is the request's
// own context: once it ended, whatever surfaced is a timeout.
//
// failure 为 err 补上本运行时的标识与错误码。ctx 是请求自己的上下文：它一旦结束，无论
// 浮现的是什么都算超时。
func (r *Runtime) failure(ctx context.Context, operation string, err error) error {
	var (
		rerr   *runtime.RuntimeError
		stream *ssestream.StreamError
		ue     *url.Error
		ne     net.Error
	)
	out := &runtime.RuntimeError{Code: runtime.ErrorProtocol, Message: "the provider's answer could not be read", Cause: err}
	switch {
	case errors.As(err, &rerr):
		out = rerr
	case ctx.Err() != nil:
		out = &runtime.RuntimeError{Code: runtime.ErrorTimeout, Message: "the request was cancelled or timed out", Cause: err, Retryable: true}
	case errors.As(err, &stream):
		out = r.providerError(0, bytes.TrimSpace(stream.Event.Data))
	case errors.As(err, &ue), errors.As(err, &ne), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		code := runtime.ClassifyTransportError(err)
		out = &runtime.RuntimeError{Code: code, Message: runtime.Redact(err.Error(), r.cfg.APIKey), Cause: err, Retryable: true}
	}
	return r.base.Annotate(operation, out)
}
