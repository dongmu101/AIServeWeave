package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

type tokenCountResult struct {
	count runtime.MessagesTokenCount
	err   error
}

type upstreamTokenCount struct {
	model    string
	document []byte
	started  atomic.Bool
	result   chan tokenCountResult
}

// CountMessagesTokens gets authentication from the CLI's API request. The
// proxy sends that request to the upstream count endpoint before any model
// generation can start.
func (r *Runtime) CountMessagesTokens(parent context.Context, req runtime.MessagesRequest) (runtime.MessagesTokenCount, error) {
	if err := parent.Err(); err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	if err := req.ValidateProtocol(); err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	if req.TenantID == "" || req.KeyID == "" || len(req.TenantID) > 256 || len(req.KeyID) > 256 || len(req.JSON) > tunnelwire.MaxMessagesJSONBytes {
		return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorInvalidConfig)
	}
	if !r.bridge.account.restrictedAt().IsZero() {
		return runtime.MessagesTokenCount{}, accountHeld()
	}
	doc, err := runtime.DecodeMessagesDocument(req.JSON)
	if err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	var messages []json.RawMessage
	if json.Unmarshal(doc["messages"], &messages) != nil || messages == nil {
		return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorInvalidConfig)
	}
	r.modelsMu.RLock()
	_, known := r.models[req.Model]
	r.modelsMu.RUnlock()
	if !known {
		return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorCapability)
	}
	doc["model"], _ = json.Marshal(req.Model)
	body, err := encodeMessagesJSON(doc)
	if err != nil || len(body) > tunnelwire.MaxMessagesJSONBytes {
		return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorInvalidConfig)
	}
	count := &upstreamTokenCount{model: req.Model, document: body, result: make(chan tokenCountResult, 1)}
	// The CLI sees only this fixed seed. The caller's document goes to the
	// count endpoint and never becomes a generation prompt.
	seed := json.RawMessage(`[{"role":"user","content":"Count tokens."}]`)
	parsed := messagesRequest{Model: req.Model, cliModel: req.Model, MaxTokens: 1, native: true,
		apiVersion: req.APIVersion, betaFeatures: req.BetaFeatures, protocolHeaders: req.Headers.Clone(), count: count,
		Messages:       []bridgeMessage{{Role: "user", Content: json.RawMessage(`"Count tokens."`)}},
		nativeDocument: map[string]json.RawMessage{"messages": seed, "max_tokens": json.RawMessage("1")}}
	started := r.bridge.clock.Now()
	session, err := r.bridge.acquire(principal{req.TenantID, req.KeyID}, parsed)
	if err != nil {
		if _, ok := err.(*runtime.RuntimeError); ok {
			return runtime.MessagesTokenCount{}, err
		}
		switch {
		case errors.Is(err, errClosed):
			return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorClosed)
		case errors.Is(err, errCapacity):
			return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorBackpressure)
		default:
			return runtime.MessagesTokenCount{}, claudeError(runtime.ErrorInvalidConfig)
		}
	}
	defer func() { session.cancel(); <-session.done }()
	defer func() {
		runtime.RecordRequestTiming(parent, runtime.RequestTiming{ClaudeCLI: r.bridge.clock.Now().Sub(started)})
	}()
	stopRoot := context.AfterFunc(r.root, session.cancel)
	defer stopRoot()
	ctx, cancel := context.WithTimeout(parent, r.cfg.RequestTimeout)
	defer cancel()
	var failure error
	select {
	case result := <-count.result:
		return result.count, result.err
	case <-ctx.Done():
		return runtime.MessagesTokenCount{}, ctx.Err()
	case <-session.done:
		if errors.Is(context.Cause(session.ctx), errAccountRestricted) {
			return runtime.MessagesTokenCount{}, accountHeld()
		}
		failure = claudeError(runtime.ErrorUpstream)
	case event := <-session.events:
		failure = claudeError(runtime.ErrorProtocol)
		if event.err != nil {
			failure = r.roundError(event.err)
		}
	}
	select {
	case result := <-count.result:
		return result.count, result.err
	default:
		return runtime.MessagesTokenCount{}, failure
	}
}

// capture reads one upstream count response without using the CLI's
// generation response parser.
func (c *upstreamTokenCount) capture(response *http.Response, account *accountGuard) tokenCountResult {
	body, err := io.ReadAll(io.LimitReader(response.Body, runtime.MaxUpstreamErrorBytes+1))
	if err != nil || len(body) > runtime.MaxUpstreamErrorBytes {
		return tokenCountResult{err: claudeError(runtime.ErrorUpstream)}
	}
	header := runtime.SanitizeUpstreamHeader(response.Header)
	if response.StatusCode != http.StatusOK {
		if account.observeUpstream(body, header) {
			return tokenCountResult{err: accountHeld()}
		}
		account.pauseAuth(response.StatusCode, authScope{model: c.model, count: true})
		failure := &runtime.RuntimeError{Code: runtime.ErrorUpstream, Operation: "messages_count_tokens", Message: "upstream Messages token count failed"}
		if response.StatusCode == http.StatusTooManyRequests {
			failure.Code, failure.Retryable = runtime.ErrorRateLimited, true
			failure.RetryAfter = runtime.ParseRetryAfter(runtime.MessagesRetryAfter(header.Get("Retry-After"), time.Now()))
		}
		switch response.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusProxyAuthRequired:
			// A different authorized runtime may have access to the count endpoint.
			failure.Retryable = true
		default:
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed || response.StatusCode >= 500 {
				failure.Retryable = true
			}
			if response.StatusCode >= 400 && runtime.ValidUpstreamErrorBody(body) {
				failure.Upstream = &runtime.UpstreamResponse{StatusCode: response.StatusCode, Header: header, Body: body}
			}
		}
		return tokenCountResult{err: failure}
	}
	count, err := runtime.DecodeMessagesTokenCount(body)
	count.Header = header
	return tokenCountResult{count: count, err: err}
}
