package cliphase

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
)

// Round retains only counts, fixed labels and timings. A missing counter
// is unknown, even when the same CLI sometimes reports an explicit zero.
type Round struct {
	*Timeline
	start time.Time
	clock runtime.Clock

	HistoryBytes int
	SchemaBytes  int
	Tools        int
	Images       int
	ImageBytes   int
	Retries      int

	Input, Output, Read, Write *int
}

func NewRound(clock runtime.Clock) *Round {
	return &Round{Timeline: New(clock), clock: clock, start: clock.Now()}
}

func (r *Round) Tokens(raw json.RawMessage, input, output, read, write string) {
	if r == nil {
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return
	}
	counter := func(key string) *int {
		if key == "" {
			return nil
		}
		var n *int
		if json.Unmarshal(fields[key], &n) != nil || n == nil || *n < 0 {
			return nil
		}
		return n
	}
	r.Input, r.Output, r.Read, r.Write = counter(input), counter(output), counter(read), counter(write)
}

func (r *Round) Log(ctx context.Context, logger *slog.Logger, title, id string, kind runtime.Kind, model, scope string, err error) {
	if r == nil || logger == nil {
		return
	}
	outcome := "completed"
	if errors.Is(err, context.Canceled) || errors.Is(err, runtime.ErrStreamClosed) {
		outcome = "canceled"
	} else if err != nil {
		outcome = "failed"
	}
	attrs := []any{"request_id", reqid.FromContext(ctx), "runtime_id", id, "runtime_kind", kind, "runtime_model", model, "quota_scope", scope, "outcome", outcome,
		"history_bytes", r.HistoryBytes, "schema_bytes", r.SchemaBytes, "tool_count", r.Tools, "image_count", r.Images, "image_bytes", r.ImageBytes, "duration_ms", r.clock.Now().Sub(r.start).Milliseconds()}
	if kind == runtime.KindCodex {
		attrs = append(attrs, "cli_retry_notices", r.Retries)
	}
	for _, counter := range []struct {
		name string
		n    *int
	}{{"input_tokens", r.Input}, {"output_tokens", r.Output}, {"cache_read_tokens", r.Read}, {"cache_creation_tokens", r.Write}} {
		if counter.n != nil {
			attrs = append(attrs, counter.name, *counter.n)
		}
	}
	var re *runtime.RuntimeError
	if errors.As(err, &re) {
		attrs = append(attrs, "error_code", re.Code, "status", re.StatusCode, "retry_after_ms", re.RetryAfter.Milliseconds())
	}
	logger.InfoContext(ctx, title, append(attrs, r.LogAttrs()...)...)
}
