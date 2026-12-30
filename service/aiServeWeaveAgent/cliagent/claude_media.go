package cliagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

type agentInput struct {
	prompt string
	images []attachments.Part
	live   bool
	// effort is the CLI's effort level, empty for the CLI's own default.
	// effort 是 CLI 的思考强度，为空时沿用 CLI 默认值。
	effort string
	// room is set for a turn of a collaboration room, see collab.go.
	// room 用于协作房间的回合，见 collab.go。
	room *roomTurn
}

// claudeEffort maps ChatRequest.Reasoning onto Claude Code's effort levels
// (low, medium, high, xhigh, max). minimal and ultra take the nearest one.
// A hint that names no level, or turns thinking off, keeps the CLI default.
//
// claudeEffort 把 ChatRequest.Reasoning 映射为 Claude Code 的思考强度（low、medium、
// high、xhigh、max）。minimal 与 ultra 取最接近的一档；没给档位或要求关闭思考时沿用
// CLI 默认值。
func claudeEffort(reasoning *runtime.ReasoningConfig) string {
	if reasoning == nil || !reasoning.Enabled {
		return ""
	}
	switch level := reasoning.EffortLevel(); level {
	case runtime.ReasoningEffortMinimal:
		return runtime.ReasoningEffortLow
	case runtime.ReasoningEffortUltra:
		return runtime.ReasoningEffortMax
	case runtime.ReasoningEffortLow, runtime.ReasoningEffortMedium, runtime.ReasoningEffortHigh,
		runtime.ReasoningEffortXHigh, runtime.ReasoningEffortMax:
		return level
	}
	return ""
}

func inlineSource(raw string) (*attachments.Source, error) {
	rest, ok := strings.CutPrefix(raw, "data:")
	meta, data, found := strings.Cut(rest, ",")
	media, encoded := strings.CutSuffix(meta, ";base64")
	if !ok || !found || !encoded || data == "" || media == "" {
		return nil, ErrRequest
	}
	return &attachments.Source{Type: "base64", MediaType: media, Data: data}, nil
}

func imageBlock(raw string) (attachments.Part, error) {
	src, err := inlineSource(raw)
	if err != nil {
		return attachments.Part{}, err
	}
	switch src.MediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return attachments.Part{}, errUnsupported
	}
	if n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(src.Data))); err != nil || n == 0 {
		return attachments.Part{}, ErrRequest
	}
	return attachments.Part{Type: "image", Source: src}, nil
}

// Keep the original history immutable. Only inline files are converted on the
// node. Remote image URLs are resolved by the provider, never by the host.
func (r *Runtime) prepareMedia(ctx context.Context, req runtime.ChatRequest) (runtime.ChatRequest, error) {
	req.Messages = slices.Clone(req.Messages)
	size := 0
	for i, m := range req.Messages {
		if len(m.ContentParts) == 0 {
			continue
		}
		if m.Content != "" {
			return req, ErrRequest
		}
		var parts []runtime.ContentPart
		for _, part := range m.ContentParts {
			if part.Type != "text" && m.Role != "user" {
				return req, errUnsupported
			}
			switch part.Type {
			case "text":
				size += len(part.Text)
				parts = append(parts, part)
			case "image_url":
				if part.ImageURL == nil {
					return req, ErrRequest
				}
				raw := part.ImageURL.URL
				size += len(raw)
				if strings.HasPrefix(raw, "data:") {
					if _, err := imageBlock(raw); err != nil {
						return req, err
					}
				} else if u, err := url.Parse(raw); err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
					return req, ErrRequest
				}
				parts = append(parts, part)
			case "file":
				if part.File == nil {
					return req, ErrRequest
				}
				src, err := inlineSource(part.File.URL)
				if err != nil {
					return req, err
				}
				converted, err := r.attachments.Convert(ctx, attachments.Part{Type: "document", Title: part.File.Filename, Source: src}, true)
				if err != nil {
					return req, err
				}
				for _, block := range converted {
					switch block.Type {
					case "text":
						size += len(block.Text)
						parts = append(parts, runtime.ContentPart{Type: "text", Text: block.Text})
					case "image":
						raw := "data:" + block.Source.MediaType + ";base64," + block.Source.Data
						size += len(raw)
						parts = append(parts, runtime.ContentPart{Type: "image_url", ImageURL: &runtime.ContentImageURL{URL: raw}})
					default:
						return req, errUnsupported
					}
				}
			default:
				return req, errUnsupported
			}
			if size > 32<<20 {
				return req, ErrRequest
			}
		}
		req.Messages[i].ContentParts = parts
	}
	return req, nil
}

// The CLI accepts one structured user turn. Numbered references keep images
// associated with their original position in the role-tagged transcript.
func (r *Runtime) agentPrompt(req runtime.ChatRequest, live bool) (agentInput, error) {
	input := agentInput{live: live, effort: claudeEffort(req.Reasoning)}
	for _, m := range req.Messages {
		for j, part := range m.ContentParts {
			if part.Type != "image_url" {
				continue
			}
			block, err := imageBlock(part.ImageURL.URL)
			if err != nil {
				return input, err
			}
			input.images = append(input.images, block)
			m.ContentParts[j] = runtime.ContentPart{Type: "text", Text: fmt.Sprintf("[Image %d]", len(input.images))}
		}
	}
	prompt, err := buildPrompt(r.spec, req, antigravityOutput{})
	input.prompt = prompt
	return input, err
}

// Native Messages preserves provider-specific fields. For the default DeepSeek
// endpoint, expand inline binary documents to the same text and page images
// used by Chat. Leave URL/file references and text sources with the provider.
func (r *Runtime) nativeDocuments(ctx context.Context, req runtime.MessagesRequest, messages []json.RawMessage, doc map[string]json.RawMessage) error {
	if !r.provider.expandDocuments {
		return nil
	}
	budget := 32 << 20
	changed := false
	for i, raw := range messages {
		msg := object(raw)
		if str(msg, "role") != "user" {
			continue
		}
		converted, err := r.convertDocuments(ctx, req, msg["content"], &budget, true)
		if err != nil {
			return err
		}
		if converted != nil {
			changed = true
			msg["content"] = converted
			messages[i], _ = json.Marshal(msg)
		}
	}
	if changed {
		doc["messages"], _ = json.Marshal(messages)
	}
	return nil
}

func (r *Runtime) convertDocuments(ctx context.Context, req runtime.MessagesRequest, raw json.RawMessage, budget *int, allowTool bool) (json.RawMessage, error) {
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return nil, nil
	}
	changed := false
	var out []json.RawMessage
	for _, value := range blocks {
		block := object(value)
		switch str(block, "type") {
		case "tool_result":
			if allowTool {
				content, err := r.convertDocuments(ctx, req, block["content"], budget, false)
				if err != nil {
					return nil, err
				}
				if content != nil {
					changed = true
					block["content"] = content
					value, _ = json.Marshal(block)
				}
			}
		case "document":
			if str(object(block["source"]), "type") == "base64" {
				var part attachments.Part
				if json.Unmarshal(value, &part) != nil {
					return nil, ErrRequest
				}
				converted, err := r.convertDocument(ctx, req, part, value)
				if err != nil {
					return nil, err
				}
				for j, b := range converted {
					data, _ := json.Marshal(b)
					if cache := block["cache_control"]; cache != nil && j == len(converted)-1 {
						item := object(data)
						item["cache_control"] = cache
						data, _ = json.Marshal(item)
					}
					*budget -= len(data)
					if *budget < 0 {
						return nil, attachments.ErrLimit
					}
					out = append(out, data)
				}
				changed = true
				continue
			}
		}
		out = append(out, value)
	}
	if !changed {
		return nil, nil
	}
	return json.Marshal(out)
}
