package cliagent

import (
	"encoding/json"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/deepseek"
)

// Optional provider hooks. An unknown Anthropic-compatible endpoint has no
// implicit thinking policy, attachment expansion or private continuation store.
type messagesProvider struct {
	expandDocuments bool
	prepare         func(map[string]json.RawMessage)
	begin           func(runtime.MessagesRequest, map[string]json.RawMessage, []json.RawMessage) observeEvent
	close           func()
}
type observeEvent func(string, map[string]json.RawMessage)

func providerFor(cfg runtime.Config) messagesProvider {
	if cfg.Kind != runtime.KindClaudeCodeAgent || !deepseek.Matches(cfg.BaseURL) {
		return messagesProvider{}
	}
	p := messagesProvider{expandDocuments: true, prepare: cfg.DeepSeek.Apply}
	if cfg.DeepSeek.ToolContinuity && cfg.DeepSeek.Thinking != "disabled" {
		cache := new(deepseek.Continuity)
		p.close = cache.Close
		p.begin = func(req runtime.MessagesRequest, doc map[string]json.RawMessage, messages []json.RawMessage) observeEvent {
			scope := deepseek.Scope{Tenant: req.TenantID, Principal: req.KeyID, Model: req.Model, PublicModel: req.PublicModel}
			return cache.Begin(scope, doc, messages).Observe
		}
	}
	return p
}
