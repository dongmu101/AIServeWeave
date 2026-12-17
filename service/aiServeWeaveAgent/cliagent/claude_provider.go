package cliagent

import (
	"encoding/hex"
	"encoding/json"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/deepseek"
)

// Optional provider hooks. An unknown Anthropic-compatible endpoint has no
// implicit thinking policy, attachment expansion or private continuation store.
type messagesProvider struct {
	expandDocuments bool
	documents       *documentCache
	snapshot        func(runtime.MessagesRequest, map[string]json.RawMessage) func() int32
	prepare         func(map[string]json.RawMessage)
	afterReplay     func(map[string]json.RawMessage)
	begin           func(runtime.MessagesRequest, map[string]json.RawMessage, []json.RawMessage) observeEvent
	close           func()
}
type observeEvent func(string, map[string]json.RawMessage)

func providerFor(cfg runtime.Config) messagesProvider {
	if cfg.Kind != runtime.KindClaudeCodeAgent || !deepseek.Matches(cfg.BaseURL) {
		return messagesProvider{}
	}
	p := messagesProvider{expandDocuments: true, prepare: cfg.DeepSeek.ApplyThinking, afterReplay: cfg.DeepSeek.Cache.Prepare}
	var continuity *deepseek.Continuity
	var tracker *deepseek.Tracker
	if opts := cfg.DeepSeek.Cache; opts.Enabled {
		if opts.ReuseDocuments {
			p.documents = new(documentCache)
		}
		if opts.Diagnostics {
			tracker = new(deepseek.Tracker)
			p.snapshot = func(req runtime.MessagesRequest, doc map[string]json.RawMessage) func() int32 {
				if len(req.CacheSession) != 32 {
					return nil
				}
				return tracker.Snapshot(deepseekScope(req), doc)
			}
		}
	}
	if cfg.DeepSeek.ToolContinuity && cfg.DeepSeek.Thinking != "disabled" {
		continuity = new(deepseek.Continuity)
		p.begin = func(req runtime.MessagesRequest, doc map[string]json.RawMessage, messages []json.RawMessage) observeEvent {
			return continuity.Begin(deepseekScope(req), doc, messages).Observe
		}
	}
	documents := p.documents
	p.close = func() {
		if continuity != nil {
			continuity.Close()
		}
		if tracker != nil {
			tracker.Close()
		}
		if documents != nil {
			documents.close()
		}
	}
	return p
}

func deepseekScope(req runtime.MessagesRequest) deepseek.Scope {
	return deepseek.Scope{Tenant: req.TenantID, Principal: req.KeyID, Model: req.Model, PublicModel: req.PublicModel, Session: hex.EncodeToString(req.CacheSession)}
}
