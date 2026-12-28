package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	probeModel  = "aisw-vscode-echo"
	probePrefix = "Offline echo request: "
	hopHeader   = "X-AISW-VSCode-Hop"
)

type request struct {
	Model     string    `json:"model"`
	Messages  []message `json:"messages"`
	MaxTokens int       `json:"max_tokens"`
	Stream    bool      `json:"stream"`
}

// This offline model counts one Unicode code point per simulated token.
func clip(s string, n int) string {
	runes := []rune(s)
	return string(runes[:min(len(runes), n)])
}
func parseInput(r *http.Request, model string) (request, string, error) {
	var q request
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	d.DisallowUnknownFields()
	bad := fmt.Errorf("expected one text-only user message, model %s and max_tokens 1..4096", model)
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || q.Model != model || q.MaxTokens < 1 || q.MaxTokens > 4096 || len(q.Messages) != 1 || q.Messages[0].Role != "user" {
		return q, "", bad
	}
	raw := q.Messages[0].Content
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(raw, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
			return q, "", bad
		}
		text = blocks[0].Text
	}
	if text == "" || len(text) > 4096 {
		return q, "", bad
	}
	return q, text, nil
}

type object = map[string]any

func respond(w http.ResponseWriter, status int, v object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, status int, kind, reason string) {
	respond(w, status, object{"type": "error", "error": object{"type": kind, "message": reason}})
}

func event(w http.ResponseWriter, name string, payload object) error {
	payload["type"] = name
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

func delta(w http.ResponseWriter, text string) error {
	return event(w, "content_block_delta", object{"index": 0, "delta": object{"type": "text_delta", "text": text}})
}

func acceptRequest(w http.ResponseWriter, r *http.Request, key, model string, healthy bool) (request, string, bool) {
	catalogue := r.URL.Path == "/v1/models" && r.Method == http.MethodGet
	if !catalogue && (r.URL.Path != "/v1/messages" || r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return request{}, "", false
	}
	if len(r.Header.Values(hopHeader)) > 0 {
		reject(w, 508, "invalid_request_error", "recursive plugin request")
		return request{}, "", false
	}
	keys := r.Header.Values("x-api-key")
	if len(keys) != 1 || key == "" || subtle.ConstantTimeCompare([]byte(keys[0]), []byte(key)) != 1 {
		reject(w, 401, "authentication_error", "invalid probe key")
		return request{}, "", false
	}
	if r.Header.Get("anthropic-version") != "2023-06-01" {
		reject(w, 400, "invalid_request_error", "expected anthropic-version 2023-06-01")
		return request{}, "", false
	}
	if catalogue {
		// A busy worker is healthy. Only withdraw the pool when all workers
		// are recovering, without taking a slot or generating a model request.
		if !healthy {
			reject(w, 503, "api_error", "no healthy workspace")
			return request{}, "", false
		}
		w.Header().Set("Cache-Control", "no-store")
		respond(w, 200, object{"aisw_runtime": "claude_vscode", "data": []object{{"id": model, "type": "model"}}, "has_more": false})
		return request{}, "", false
	}
	q, input, err := parseInput(r, model)
	if err != nil {
		reject(w, 400, "invalid_request_error", err.Error())
		return request{}, "", false
	}
	return q, input, true
}

// Send only an immutable prefix observed in the UI. Do not derive append-only
// deltas from Markdown snapshots that can be rewritten during rendering.
func (p *pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q, input, ok := acceptRequest(w, r, p.key, probeModel, p.healthy.Load() > 0)
	if !ok {
		return
	}
	var worker *slot
	select {
	case worker = <-p.ready:
	default:
		w.Header().Set("Retry-After", "1")
		reject(w, 429, "rate_limit_error", "no idle workspace")
		return
	}
	w.Header().Set("X-Probe-Worker", worker.lane)
	w.Header().Set("X-Probe-Usage", "simulated")
	usage := object{"input_tokens": utf8.RuneCountInString(input), "output_tokens": 0}
	msg := object{"type": "message", "role": "assistant", "model": probeModel, "id": "msg_" + rand.Text(), "content": []object{}, "stop_reason": nil, "stop_sequence": nil, "usage": usage}
	var sent string
	answer, err := worker.execute(r.Context(), input, func(part string) error {
		if !q.Stream {
			return nil
		}
		sent = clip(part, q.MaxTokens)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		if err := event(w, "message_start", object{"message": msg}); err != nil {
			return err
		}
		if err := event(w, "content_block_start", object{"index": 0, "content_block": object{"type": "text", "text": ""}}); err != nil {
			return err
		}
		return delta(w, sent)
	})
	if err != nil {
		log.Printf("worker %s turn failed: %v", worker.lane, err)
		p.retire(worker)
		if sent == "" {
			reject(w, 503, "api_error", "workspace unavailable")
		} else {
			_ = event(w, "error", object{"error": object{"type": "api_error", "message": "workspace interrupted"}})
		}
		return
	}
	p.ready <- worker
	text := clip(answer, q.MaxTokens)
	reason := "end_turn"
	if text != answer {
		reason = "max_tokens"
	}
	usage["output_tokens"] = utf8.RuneCountInString(text)
	if !q.Stream {
		msg["stop_reason"] = reason
		msg["content"] = []object{{"type": "text", "text": text}}
		respond(w, 200, msg)
		return
	}
	if rest := strings.TrimPrefix(text, sent); rest != "" {
		if delta(w, rest) != nil {
			return
		}
	}
	if event(w, "content_block_stop", object{"index": 0}) != nil {
		return
	}
	if event(w, "message_delta", object{"delta": object{"stop_reason": reason, "stop_sequence": nil}, "usage": usage}) != nil {
		return
	}
	_ = event(w, "message_stop", object{})
}
