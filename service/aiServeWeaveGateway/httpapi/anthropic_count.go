package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

const anthropicCountPath = "/v1/messages/count_tokens"

func readAnthropicDocument(w http.ResponseWriter, r *http.Request) (json.RawMessage, error) {
	var raw json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMessagesRequestBytes))
	if err := decoder.Decode(&raw); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			err = errMessagesTrailingJSON
		}
		return nil, err
	}
	return raw, nil
}

func anthropicProtocolRequest(headers http.Header, extensions bool) runtime.MessagesRequest {
	request := runtime.MessagesRequest{APIVersion: headers.Get("Anthropic-Version"), BetaFeatures: strings.Join(headers.Values("Anthropic-Beta"), ",")}
	if extensions {
		request.Headers = make(http.Header)
		for name, values := range headers {
			// Browser access applies to the client connection and does not select inference behavior.
			if strings.EqualFold(name, "Anthropic-Dangerous-Direct-Browser-Access") {
				continue
			}
			if runtime.IsMessagesExtensionHeader(name) {
				request.Headers[http.CanonicalHeaderKey(name)] = values
			}
		}
	}
	return request
}

func copyAnthropicUpstreamHeaders(dst, src http.Header) {
	for name, values := range runtime.SanitizeUpstreamHeader(src) {
		if _, own := dst[name]; own {
			continue
		}
		if name == "Retry-After" {
			if delay := runtime.MessagesRetryAfter(values[0], time.Now()); delay != "" {
				dst.Set(name, delay)
			}
			continue
		}
		dst[name] = values
	}
}

func (h *handlers) anthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	identity, ok := IdentityFrom(r.Context())
	principal := nativePrincipal(identity)
	if !ok || identity.TenantID == "" || principal == "" {
		writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Messages token counting requires an authenticated API key")
		return
	}
	raw, err := readAnthropicDocument(w, r)
	if err != nil {
		writeMessagesJSONError(w, r, err)
		return
	}
	var body struct {
		requestProbe
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Model == "" || body.Messages == nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "model and a messages array are required")
		return
	}
	if _, err := runtime.DecodeMessagesDocument(raw); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	noteRequestModel(r.Context(), body.Model)
	model, _ := stripContextWindowSuffix(body.Model)
	if base, _, ok := parseModelSuffix(model); ok {
		model = base
	}
	request := anthropicProtocolRequest(r.Header, true)
	request.Model, request.TenantID, request.KeyID, request.JSON = model, identity.TenantID, principal, raw
	if err := request.ValidateProtocol(); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	ctx := scheduler.WithSessionKey(r.Context(), sessionKey(r, body.requestProbe))
	count, err := h.sched.CountMessagesTokens(ctx, request)
	if err != nil {
		if upstream := runtime.UpstreamOf(err); upstream != nil && runtime.ValidUpstreamErrorBody(upstream.Body) {
			copyAnthropicUpstreamHeaders(w.Header(), upstream.Header)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(upstream.StatusCode)
			_, _ = w.Write(upstream.Body)
			return
		}
		handleAnthropicDispatchError(w, h.logger.With("request_id", requestIDFrom(ctx), "model", model), err)
		return
	}
	copyAnthropicUpstreamHeaders(w.Header(), count.Header)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(count)
}
