package cliprocess

import (
	"errors"
	"time"

	"AIServeWeave/common/runtime"
)

var (
	ErrRequestTooLarge = errors.New("CLI request size limit exceeded")
	ErrOverloaded      = errors.New("CLI upstream overloaded")
)

// Held only reads the guard. A preflight rejection cannot start a new streak.
func Held(deps runtime.Dependencies, kind runtime.Kind, id, model, op string) *runtime.RuntimeError {
	var wait time.Duration
	reason := runtime.QuotaBackoff
	if guard, ok := deps.Quota.(runtime.QuotaRecovery); ok {
		wait, reason = guard.HoldDetails(id, model)
	} else if remaining, held := deps.QuotaHold(id, model); held {
		wait = remaining
	}
	if wait <= 0 {
		return nil
	}
	return &runtime.RuntimeError{Kind: kind, RuntimeID: id, Code: runtime.ErrorRateLimited, StatusCode: 429, Operation: op, Message: string(reason), RetryAfter: wait}
}

// Refused records one terminal refusal and returns the guard's actual delay.
// An estimated delay is never advertised as a verified account reset.
func Refused(deps runtime.Dependencies, kind runtime.Kind, id, model, op string, reset time.Time, cause error) *runtime.RuntimeError {
	deps.QuotaRefused(id, model, reset)
	e := Held(deps, kind, id, model, op)
	if e == nil {
		wait := reset.Sub(deps.Clock.Now())
		if wait <= 0 {
			wait = time.Minute
		}
		e = &runtime.RuntimeError{Kind: kind, RuntimeID: id, Code: runtime.ErrorRateLimited, StatusCode: 429, Operation: op, RetryAfter: wait}
	}
	if e.Message == string(runtime.QuotaReset) || e.Message == string(runtime.QuotaSpent) || (e.Message == "" && reset.After(deps.Clock.Now())) {
		e.Message = runtime.CLIResetLimit
	} else {
		e.Message = runtime.CLITemporaryLimit
	}
	e.Cause = cause
	return e
}

func Succeeded(deps runtime.Dependencies, id, model string, started time.Time) {
	if guard, ok := deps.Quota.(runtime.QuotaRecovery); ok {
		guard.Succeeded(id, model, started)
	}
}
