package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
)

// A workspace pool must identify itself and confirm the locally pinned model.
// In particular, a generic Messages endpoint or a missing catalogue must not
// make a declared Claude model routable via an offline echo pool.
func (r *Runtime) poolModels(ctx context.Context) ([]string, bool, error) {
	var page struct {
		modelsPage
		Kind runtime.Kind `json:"aisw_runtime"`
	}
	if err := r.base.Client().Do(ctx, "list_models", http.MethodGet, "/v1/models", nil, &page); err != nil {
		return nil, false, err
	}
	if page.Kind != runtime.KindClaudeVSCode || page.HasMore || len(page.Data) != 1 || page.Data[0].ID != r.poolModel {
		return nil, false, r.base.Errorf(runtime.ErrorUpstream, "list_models", "VS Code pool identity or model mismatch")
	}
	return []string{page.Data[0].ID}, true, nil
}

func (r *Runtime) buildRequest(req runtime.ChatRequest, stream bool) (map[string]json.RawMessage, error) {
	if r.poolModel != "" {
		if err := validatePoolRequest(req, r.poolModel); err != nil {
			return nil, err
		}
	}
	return buildRequest(req, stream)
}

// Validate before Messages conversion can merge adjacent turns or drop fields.
func validatePoolRequest(req runtime.ChatRequest, model string) error {
	const invalid = errRequest("claude_vscode expects one user text of 1..4096 bytes and max_tokens of 1..4096")
	if req.Model != model || len(req.Messages) != 1 || req.MaxTokens != nil && (*req.MaxTokens < 1 || *req.MaxTokens > 4096) {
		return invalid
	}
	if req.Temperature != nil || req.TopP != nil || req.Seed != nil || len(req.Stop) != 0 || len(req.Extra) != 0 ||
		req.Reasoning != nil || len(req.Tools) != 0 || req.ToolChoice != "" || req.ResponseFormat != nil {
		return errRequest("claude_vscode supports only plain text without extra parameters")
	}
	m := req.Messages[0]
	if m.Role != "user" || m.Name != "" || m.ToolCallID != "" || len(m.ToolCalls) != 0 || len(m.ReasoningBlocks) != 0 || m.ReasoningContent != "" {
		return invalid
	}
	text := m.Content
	if len(m.ContentParts) != 0 {
		p := m.ContentParts[0]
		if len(m.ContentParts) != 1 || text != "" || p.Type != "text" || p.ImageURL != nil || p.File != nil || p.Audio != nil {
			return invalid
		}
		text = p.Text
	}
	if text == "" || len(text) > 4096 || !utf8.ValidString(text) {
		return invalid
	}
	return nil
}
