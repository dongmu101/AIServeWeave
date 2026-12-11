package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"AIServeWeave/common/runtime"
)

type streamResult string

const (
	streamCompleted       streamResult = "completed"
	streamIncomplete      streamResult = "incomplete"
	streamUpstreamError   streamResult = "upstream_error"
	streamTimeout         streamResult = "timeout"
	streamRateLimited     streamResult = "rate_limited"
	streamRejected        streamResult = "rejected"
	streamClientCancelled streamResult = "client_cancelled"
	streamWriteError      streamResult = "write_error"
)

// inferenceStream observes what each protocol actually writes. The handler
// owns the writer and marks effective content after flushing its frame.
type inferenceStream struct {
	statusWriter
	ctx          context.Context
	metrics      *recorder
	endpoint     string
	route        string
	start        time.Time
	result       streamResult
	firstContent bool
	writeFailed  bool
}

func (h *handlers) observeInferenceStream(w http.ResponseWriter, r *http.Request, endpoint, model string, start time.Time) *inferenceStream {
	var route string
	if h.sched != nil && h.sched.HasModelRoute(model) {
		route = model
	}
	return &inferenceStream{
		statusWriter: statusWriter{ResponseWriter: w}, ctx: r.Context(), metrics: h.metrics,
		endpoint: endpoint, route: route, start: start,
	}
}

func observedStream(w http.ResponseWriter) *inferenceStream {
	s, _ := w.(*inferenceStream)
	return s
}

func (s *inferenceStream) Write(b []byte) (int, error) {
	n, err := s.statusWriter.Write(b)
	s.writeFailed = s.writeFailed || err != nil || n != len(b)
	return n, err
}

func (s *inferenceStream) Flush() { _ = s.FlushError() }

func (s *inferenceStream) FlushError() error {
	err := s.statusWriter.FlushError()
	s.writeFailed = s.writeFailed || err != nil
	return err
}

func (s *inferenceStream) content() {
	if s == nil || s.firstContent || s.writeFailed {
		return
	}
	s.firstContent = true
	s.metrics.StreamFirstContent(s.endpoint, s.route, time.Since(s.start))
}

func (s *inferenceStream) end(result streamResult) {
	if s != nil && s.result == "" {
		s.result = result
	}
}

func (s *inferenceStream) fail(err error) {
	if s == nil {
		return
	}
	switch {
	case errors.Is(err, &runtime.RuntimeError{Code: runtime.ErrorTimeout}), runtime.ClassifyTransportError(err) == runtime.ErrorTimeout:
		s.end(streamTimeout)
	case errors.Is(err, &runtime.RuntimeError{Code: runtime.ErrorRateLimited}):
		s.end(streamRateLimited)
	default:
		s.end(streamUpstreamError)
	}
}

func streamResultForHTTPError(status int) streamResult {
	switch {
	case status == http.StatusGatewayTimeout:
		return streamTimeout
	case status == http.StatusTooManyRequests:
		return streamRateLimited
	case status >= http.StatusBadRequest && status < http.StatusInternalServerError:
		return streamRejected
	default:
		return streamUpstreamError
	}
}

func (s *inferenceStream) finish() {
	status := statusOf(&s.statusWriter)
	result := s.result
	switch {
	case s.writeFailed && (result == "" || result == streamCompleted || result == streamIncomplete):
		result = streamWriteError
	case s.ctx.Err() == context.Canceled && (result == "" || result == streamUpstreamError):
		result = streamClientCancelled
	case s.ctx.Err() == context.DeadlineExceeded && (result == "" || result == streamUpstreamError):
		result = streamTimeout
	case status >= http.StatusBadRequest && (status < http.StatusInternalServerError || result != streamTimeout):
		result = streamResultForHTTPError(status)
	case result == "":
		result = streamUpstreamError
	}
	s.metrics.StreamResult(s.endpoint, s.route, result, s.firstContent)
	if note, ok := s.ctx.Value(requestLogNoteKey{}).(*requestLogNote); ok {
		note.stream = result
	}
}

// hasToolCallContent excludes index/type-only deltas and empty input updates.
func hasToolCallContent(calls []runtime.ToolCallDelta) bool {
	for _, call := range calls {
		if call.ID != "" || call.Function.Name != "" || call.Function.Arguments != "" {
			return true
		}
	}
	return false
}
