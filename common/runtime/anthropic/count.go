package anthropic

import (
	"context"
	"encoding/json"
	"net/http"

	"AIServeWeave/common/runtime"
)

// CountMessagesTokens forwards to the selected provider's own tokenizer.
func (r *Runtime) CountMessagesTokens(ctx context.Context, req runtime.MessagesRequest) (runtime.MessagesTokenCount, error) {
	const operation = "messages_count_tokens"
	if err := req.ValidateProtocol(); err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	doc, err := runtime.DecodeMessagesDocument(req.JSON)
	if err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	release, err := r.base.BeginRequest(operation, req.Model, runtime.CapabilityMessagesTokenCount)
	if err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.base.Config().RequestTimeout)
	defer cancel()
	doc["model"], _ = json.Marshal(req.Model)
	headers := req.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if req.APIVersion != "" {
		headers.Set("Anthropic-Version", req.APIVersion)
	}
	if req.BetaFeatures != "" {
		headers.Set("Anthropic-Beta", req.BetaFeatures)
	}
	var raw json.RawMessage
	response, err := r.base.Client().DoWithHeaders(ctx, operation, http.MethodPost, "/v1/messages/count_tokens", headers, doc, &raw)
	if err != nil {
		return runtime.MessagesTokenCount{}, err
	}
	count, err := runtime.DecodeMessagesTokenCount(raw)
	count.Header = runtime.SanitizeUpstreamHeader(response)
	return count, err
}
