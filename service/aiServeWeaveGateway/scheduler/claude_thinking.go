package scheduler

import (
	"context"
	"encoding/json"
	"maps"

	"AIServeWeave/common/runtime"
)

type anthropicOptionsKey struct{}

// Claude56Route is used only for model suffixes, before a candidate exists.
// Mixed routes retain the existing suffix semantics.
func (s *Scheduler) Claude56Route(model string) bool {
	targets, ok := s.routes.Load().Resolve(model)
	if !ok {
		return runtime.IsClaude56(model)
	}
	for _, target := range targets {
		if !runtime.IsClaude56(target.RuntimeModel) {
			return false
		}
	}
	return len(targets) > 0
}

type anthropicOptions struct {
	thinking, output json.RawMessage
	topK             bool
}

// WithAnthropicOptions preserves Messages options that the generic Chat
// representation cannot express. Other providers keep the generic mapping.
func WithAnthropicOptions(ctx context.Context, thinking, output json.RawMessage, topK bool) context.Context {
	return context.WithValue(ctx, anthropicOptionsKey{}, anthropicOptions{thinking, output, topK})
}

func chatForTarget(ctx context.Context, req runtime.ChatRequest, c Candidate) (runtime.ChatRequest, error) {
	req = withModel(req, c)
	if !runtime.IsClaude56(req.Model) || (c.Kind != runtime.KindAnthropic && c.Kind != runtime.KindAnthropicCompatible) {
		return req, nil
	}
	opts, ok := ctx.Value(anthropicOptionsKey{}).(anthropicOptions)
	if !ok {
		return req, nil
	}
	if err := runtime.ValidateClaude56(opts.thinking, nil, opts.output, opts.topK, false); err != nil {
		return req, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: c.Kind, Operation: "chat", Message: err.Error()}
	}
	var config struct {
		Effort string `json:"effort"`
	}
	if json.Unmarshal(opts.output, &config) == nil && config.Effort != "" {
		req.Extra = maps.Clone(req.Extra)
		if req.Extra == nil {
			req.Extra = make(map[string]json.RawMessage)
		}
		req.Extra["output_config"], _ = json.Marshal(config)
	}
	return req, nil
}

type bridgeThinkingKey struct{}

type bridgeThinking struct {
	thinking json.RawMessage
	effort   string
}

// WithClaudeBridgeThinking keeps the original intent across alias resolution,
// fallback and pinned continuations. The ordinary document stays usable by
// older models. No private metadata goes into the tunnel.
func WithClaudeBridgeThinking(ctx context.Context, thinking json.RawMessage, reasoning *runtime.ReasoningConfig) context.Context {
	hint := bridgeThinking{thinking: thinking}
	if reasoning != nil {
		hint.thinking = json.RawMessage(`{"type":"adaptive"}`)
		hint.effort = reasoning.Effort
		if !reasoning.Enabled {
			hint.thinking = json.RawMessage(`{"type":"disabled"}`)
		}
	}
	if len(hint.thinking) == 0 {
		return ctx
	}
	return context.WithValue(ctx, bridgeThinkingKey{}, hint)
}

func (h bridgeThinking) apply(raw json.RawMessage) (json.RawMessage, error) {
	doc, err := runtime.DecodeMessagesDocument(raw)
	if err != nil {
		return nil, runtime.Claude56Thinking
	}
	if h.effort != "" {
		doc["output_config"], _ = json.Marshal(map[string]string{"effort": h.effort})
	}
	if err := runtime.ValidateClaude56(h.thinking, doc["tool_choice"], doc["output_config"], doc["temperature"] != nil, false); err != nil {
		return nil, err
	}
	// Only restore the validated mode. The bridge controls CLI display and
	// never forwards arbitrary nested caller fields into its environment.
	doc["thinking"] = json.RawMessage(`{"type":"adaptive"}`)
	return json.Marshal(doc)
}
