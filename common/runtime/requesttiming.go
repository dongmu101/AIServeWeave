package runtime

import (
	"context"
	"time"
)

// RequestTiming reports elapsed time spent on parts of an inference request.
type RequestTiming struct {
	QueueWait time.Duration
	ClaudeCLI time.Duration
	// CLI retry events and scheduled backoff, not Gateway attempts or elapsed time.
	ClaudeRetries    uint32
	ClaudeRetryDelay time.Duration
}

type requestTimingObserverKey struct{}

// WithRequestTimingObserver reports time spent in queues and Claude CLI rounds.
// The observer may be called from concurrent attempts.
func WithRequestTimingObserver(ctx context.Context, observe func(RequestTiming)) context.Context {
	return context.WithValue(ctx, requestTimingObserverKey{}, observe)
}

// RecordRequestTiming reports measured intervals for the current request.
func RecordRequestTiming(ctx context.Context, timing RequestTiming) {
	timing.QueueWait = max(0, timing.QueueWait)
	timing.ClaudeCLI = max(0, timing.ClaudeCLI)
	if timing == (RequestTiming{}) {
		return
	}
	if observe, ok := ctx.Value(requestTimingObserverKey{}).(func(RequestTiming)); ok {
		observe(timing)
	}
}
