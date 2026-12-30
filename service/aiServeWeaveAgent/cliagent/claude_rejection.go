package cliagent

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
)

// upstreamRejection is a 400, 413 or 422 answer from the configured
// upstream. The local relays hand status and document to the Claude Code CLI
// they started, so it can compact a long conversation and retry. The raw
// document never leaves this node. Direct native Messages publish only the
// fixed "prompt is too long" document, so callers can compact as well.
//
// upstreamRejection 是配置的上游返回的 400、413 或 422。本机中继把状态码与错误文档交给
// Agent 启动的 Claude Code CLI，使其压缩长对话后重试，原始文档不离开本节点。直连的原生
// Messages 只公开固定的 "prompt is too long" 文档，调用方同样可以据此压缩。
type upstreamRejection struct {
	status int
	body   []byte
	// public is the document a direct native caller may receive, or nil.
	// public 是直连原生调用方可收到的文档，没有时为 nil。
	public *runtime.UpstreamResponse
	cause  error
}

// upstreamFailure is any other refusal by the configured upstream. It is an
// ErrTurn that keeps the status, so wrap can tell a rate limit or an overload
// from a broken backend. The upstream's document is dropped.
//
// upstreamFailure 是配置的上游的其他拒绝。它仍是 ErrTurn，但保留状态码，使 wrap 能把限流、
// 过载与后端故障区分开。上游的错误文档被丢弃。
type upstreamFailure struct {
	status     int
	retryAfter time.Duration
	// spent reports that the task must not be run again elsewhere: earlier
	// upstream calls were already paid for, or a room's turn has begun.
	// spent 表示任务不能换处重跑：此前的上游调用已产生费用，或协作回合已经开始。
	spent bool
}

func (e *upstreamFailure) Error() string {
	return "cliagent: upstream answered " + strconv.Itoa(e.status)
}
func (e *upstreamFailure) Unwrap() error { return ErrTurn }

// busy reports a refusal that says nothing about the request or the node:
// the upstream did no work and may accept the same request elsewhere.
// busy 报告与请求和节点都无关的拒绝：上游没有执行，同一请求换一处可能成功。
func (e *upstreamFailure) busy() bool {
	return e.status == http.StatusTooManyRequests || e.status == http.StatusServiceUnavailable || e.status == 529
}

func (e *upstreamRejection) Error() string { return "cliagent: upstream rejected the request" }
func (e *upstreamRejection) Unwrap() error { return e.cause }

func rejectedStatus(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusUnprocessableEntity
}

// readRejection keeps at most one bounded error document. A larger body is
// not an error document the CLI could act on, so it is dropped.
// readRejection 最多保留一份有界的错误文档。更大的正文不是 CLI 可处理的错误文档，直接丢弃。
func readRejection(resp *http.Response, native bool) *upstreamRejection {
	body, err := io.ReadAll(io.LimitReader(resp.Body, runtime.MaxUpstreamErrorBytes+1))
	if err != nil || len(body) > runtime.MaxUpstreamErrorBytes {
		body = nil
	}
	rejection := &upstreamRejection{status: resp.StatusCode, body: body, cause: ErrTurn}
	if native {
		// Native Messages carries caller-supplied history. A rejected
		// request must not look like a transient backend failure.
		rejection.cause = ErrRequest
		if message, ok := contextOverflow(resp.StatusCode, body); ok {
			document, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": message}})
			rejection.public = &runtime.UpstreamResponse{StatusCode: resp.StatusCode, Body: document}
		}
	}
	return rejection
}

var (
	anthropicOverflow = regexp.MustCompile(`prompt is too long: (\d+) tokens > (\d+) maximum`)
	openAIOverflow    = regexp.MustCompile(`maximum context length is (\d+) tokens\. however, you requested (\d+) tokens`)
)

// contextOverflow recognises an input that exceeds the model's context
// window and rewrites it as the message Claude clients compact on. Only the
// two token counts are kept from the upstream wording.
// contextOverflow 识别超出模型上下文窗口的输入，并改写为 Claude 客户端据以压缩的文案。
// 上游原文中只保留两个 token 数。
func contextOverflow(status int, body []byte) (string, bool) {
	var document struct {
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(body, &document)
	var detail struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(document.Error, &detail) != nil {
		var text string
		if json.Unmarshal(document.Error, &text) == nil {
			detail.Message = text
		}
	}
	lower := strings.ToLower(detail.Message)
	// The output budget is the overflow here; compaction does not shorten it.
	// 这里超出的是输出预算，压缩无法缩短它。
	if strings.Contains(lower, "max_tokens") && strings.Contains(lower, "exceed context limit") {
		return "", false
	}
	if match := anthropicOverflow.FindStringSubmatch(lower); match != nil {
		return "prompt is too long: " + match[1] + " tokens > " + match[2] + " maximum", true
	}
	if match := openAIOverflow.FindStringSubmatch(lower); match != nil {
		return "prompt is too long: " + match[2] + " tokens > " + match[1] + " maximum", true
	}
	switch {
	case status == http.StatusRequestEntityTooLarge,
		detail.Code == "context_length_exceeded",
		strings.Contains(lower, "prompt is too long"),
		strings.Contains(lower, "input is too long"),
		strings.Contains(lower, "maximum context length"),
		strings.Contains(lower, "context length") && strings.Contains(lower, "exceed"),
		strings.Contains(lower, "context window") && (strings.Contains(lower, "exceed") || strings.Contains(lower, "too long")):
		return "prompt is too long", true
	}
	return "", false
}
