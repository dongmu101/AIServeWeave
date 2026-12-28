package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	first  = "请检查中文、emoji 和标点。"
	follow = "继续上一个主题，给出代码示例。"
	cancel = "等待操作完成。"
)

type sample struct{ start, end, markdown, waiting, done string }

func responses(lane string) sample {
	id := lane + "-" + os.Getenv("PROBE_ID")
	return sample{
		"微风 🌊 " + id,
		"，旅人说：“你好！”",
		"## 示例 " + id + "\n\n**中文** 与 `x < y`，emoji 🧵。\n\n```go\nif x < y {\n\tfmt.Println(\"你好\")\n}\n```",
		"等待中 " + id,
		"，已完成。",
	}
}

func proof(name string) string { return os.TempDir() + "/aisw-proof/" + name }

func mark(name string) error {
	return os.WriteFile(proof(name), nil, 0600)
}

type hookResult struct {
	Session string `json:"session_id"`
	Last    string `json:"last_assistant_message"`
}

// Publish the final source atomically. The driver consumes it before
// submitting another prompt to this isolated workspace.
func stopHook(r io.Reader) error {
	var event hookResult
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&event); err != nil {
		return err
	}
	if event.Session == "" || event.Last == "" {
		return fmt.Errorf("incomplete Stop event")
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if err = os.WriteFile(proof("pending.json"), body, 0600); err != nil {
		return err
	}
	return os.Rename(proof("pending.json"), proof("result"))
}

func takeResult(ctx context.Context, out io.Writer) error {
	path := proof("result")
	if err := awaitFile(ctx, path); err != nil {
		return err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if _, err = out.Write(body); err != nil {
		return err
	}
	return os.Remove(path)
}

func awaitFile(ctx context.Context, path string) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type message struct {
	Role    string
	Content json.RawMessage
}

func lastText(m message) string {
	var blocks []struct{ Text string }
	if json.Unmarshal(m.Content, &blocks) == nil && len(blocks) > 0 {
		return blocks[len(blocks)-1].Text
	}
	var text string
	_ = json.Unmarshal(m.Content, &text)
	return text
}

func classify(messages []message) string {
	// A title request embeds the same prompt inside longer text. Match
	// the last user block after removing trailing system messages.
	for len(messages) > 0 && messages[len(messages)-1].Role == "system" {
		messages = messages[:len(messages)-1]
	}
	if len(messages) == 0 || messages[len(messages)-1].Role != "user" {
		return "aux"
	}
	prompt := strings.TrimSpace(lastText(messages[len(messages)-1]))
	switch prompt {
	case livePrompt:
		if len(messages) == 1 {
			return "live"
		}
	case first:
		return "first"
	case follow, cancel:
		expected := responses(os.Getenv("PROBE_LANE"))
		var history []string
		for _, m := range messages[:len(messages)-1] {
			if m.Role == "assistant" {
				history = append(history, lastText(m))
			}
		}
		if len(history) == 0 || history[0] != expected.start+expected.end {
			return "lost-history"
		}
		if prompt == follow && len(history) == 1 {
			return "follow"
		}
		if prompt == cancel && len(history) == 2 && history[1] == expected.markdown {
			return "cancel"
		}
		return "lost-history"
	}
	return "aux"
}

func upstream(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Messages []message
		Model    string
		Stream   bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		http.Error(w, "bad input", 400)
		return
	}
	kind := classify(req.Messages)
	var input string
	if os.Getenv("PROBE_MODE") == "pool" || os.Getenv("PROBE_MODE") == "serve" {
		if len(req.Messages) > 0 && req.Messages[0].Role == "user" {
			// The main request must be the first turn of a fresh conversation.
			// An embedded title prompt must never release the gate.
			text := lastText(req.Messages[0])
			if strings.HasPrefix(text, probePrefix) && json.Unmarshal([]byte(strings.TrimPrefix(text, probePrefix)), &input) == nil {
				if r.Header.Get(hopHeader) != "1" {
					http.Error(w, "missing hop marker", 400)
					return
				}
				for _, m := range req.Messages[1:] {
					if m.Role != "system" {
						http.Error(w, "history leaked", 409)
						return
					}
				}
				kind = "echo"
			}
		}
	}
	log.Printf("mock request=%s stream=%t model=%s count=%d", kind, req.Stream, req.Model, len(req.Messages))
	// Non-streaming auxiliary requests do not participate in the proof.
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"type":"message","id":"msg_aux","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":1,"output_tokens":1}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flush := http.NewResponseController(w)
	send := func(event, fields string) {
		fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", event, event, fields)
		_ = flush.Flush()
	}
	model, _ := json.Marshal(req.Model)
	send("message_start", fmt.Sprintf(`,"message":{"id":"msg_%s","type":"message","role":"assistant","model":%s,"content":[],"stop_reason":null,"usage":{"input_tokens":3,"output_tokens":0}}`, kind, model))
	send("content_block_start", `,"index":0,"content_block":{"type":"text","text":""}`)
	delta := func(s string) {
		b, _ := json.Marshal(s)
		send("content_block_delta", fmt.Sprintf(`,"index":0,"delta":{"type":"text_delta","text":%s}`, b))
	}
	ctx, stop := context.WithTimeout(r.Context(), 60*time.Second)
	defer stop()
	lane := os.Getenv("PROBE_LANE")
	reply := responses(lane)
	switch kind {
	case "echo":
		delta("Echo")
		if err := awaitFile(ctx, proof("continue")); err != nil {
			return
		}
		if os.Remove(proof("continue")) != nil {
			return
		}
		// Preserve even trailing whitespace across the extension's text trimming.
		quoted, _ := json.Marshal(input)
		delta(": " + string(quoted))
	case "first":
		delta(reply.start)
		if err := awaitFile(ctx, proof("release")); err != nil {
			log.Print("first: ", err)
			return
		}
		delta(reply.end)
	case "follow":
		title, body, _ := strings.Cut(reply.markdown, "\n\n")
		delta(title)
		if err := awaitFile(ctx, proof("body")); err != nil {
			return
		}
		delta("\n\n" + body)
	case "cancel":
		delta(reply.waiting)
		if lane == "B" {
			if err := awaitFile(ctx, proof("finish")); err != nil {
				return
			}
			delta(reply.done)
			break
		}
		<-ctx.Done()
		if ctx.Err() == context.Canceled {
			if err := mark("aborted"); err != nil {
				log.Print("mock: ", err)
				return
			}
			log.Print("mock observed client disconnect")
		}
		return
	default:
		delta("OK")
	}
	send("content_block_stop", `,"index":0`)
	send("message_delta", `,"delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}`)
	send("message_stop", "")
}
