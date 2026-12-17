package deepseek

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	largeResult = 4096
	bashEdge    = 8192
	grepLimit   = 200
)

type toolCall struct {
	name  string
	input json.RawMessage
}

type readBase struct {
	ordinal int
	body    string
	lines   []string
}

// Never reuse a file or an output across requests. References point to
// retained full text, never to another patch, excerpt or reference.
type resultHistory struct {
	opts    CacheOptions
	ordinal int
	seen    map[[32]byte]int
	reads   map[[32]byte]readBase
}

func (o CacheOptions) compactResults(doc object) {
	var msgs []json.RawMessage
	if json.Unmarshal(doc["messages"], &msgs) != nil {
		return
	}
	history := resultHistory{opts: o, seen: make(map[[32]byte]int), reads: make(map[[32]byte]readBase)}
	// Only transform older rounds with the new policies. A trailing user
	// message can contain parallel tool results that the model hasn't seen.
	lastAssistant := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if text(parse(msgs[i]), "role") == "assistant" {
			lastAssistant = i
			break
		}
	}
	changed := false
	var calls map[string]toolCall
	for i, raw := range msgs {
		msg := parse(raw)
		role := text(msg, "role")
		var blocks []json.RawMessage
		if role == "assistant" {
			calls = make(map[string]toolCall)
			if json.Unmarshal(msg["content"], &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				part := parse(b)
				id := text(part, "id")
				if text(part, "type") != "tool_use" || id == "" {
					continue
				}
				if _, duplicate := calls[id]; duplicate {
					calls[id] = toolCall{}
					continue
				}
				calls[id] = toolCall{text(part, "name"), part["input"]}
			}
			continue
		}
		if role != "user" || json.Unmarshal(msg["content"], &blocks) != nil {
			continue
		}
		dirty := false
		for j, b := range blocks {
			part := parse(b)
			if text(part, "type") != "tool_result" {
				continue
			}
			history.ordinal++
			id := text(part, "tool_use_id")
			if id == "" || part["cache_control"] != nil || (part["is_error"] != nil && string(part["is_error"]) != "false") {
				continue
			}
			body, wrapped := resultText(part["content"])
			if body == "" {
				continue
			}
			next := history.reduce(calls[id], body, i < lastAssistant)
			if len(next) >= len(body) {
				continue
			}
			if wrapped {
				part["content"], _ = json.Marshal([]map[string]string{{"type": "text", "text": next}})
			} else {
				part["content"], _ = json.Marshal(next)
			}
			blocks[j], _ = json.Marshal(part)
			dirty = true
		}
		if dirty {
			msg["content"], _ = json.Marshal(blocks)
			msgs[i], _ = json.Marshal(msg)
			changed = true
		}
	}
	if changed {
		doc["messages"], _ = json.Marshal(msgs)
	}
}

func resultText(raw json.RawMessage) (string, bool) {
	var body string
	if json.Unmarshal(raw, &body) == nil {
		return body, false
	}
	var blocks []object
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) != 1 || len(blocks[0]) != 2 || text(blocks[0], "type") != "text" {
		return "", false
	}
	return text(blocks[0], "text"), true
}

func (h *resultHistory) reduce(call toolCall, body string, historical bool) string {
	var key [32]byte
	dedup := h.opts.CompactToolResults && len(body) >= largeResult
	if dedup {
		key = sha256.Sum256([]byte(body))
		if first, ok := h.seen[key]; ok {
			return fmt.Sprintf("[Exact duplicate of tool result #%d above, counting from 1. Reuse its full text.]", first)
		}
	}
	if historical {
		if next := h.shorten(call, body); len(next) < len(body) {
			return next
		}
	}
	if dedup {
		h.seen[key] = h.ordinal
	}
	return body
}

func (h *resultHistory) shorten(call toolCall, body string) string {
	if call.name == "Read" {
		if h.opts.DiffReads && len(body) >= largeResult {
			return h.readDiff(call.input, body)
		}
		return body
	}
	if !h.opts.CompactJSON && !(call.name == "Bash" && h.opts.CompactBash) && !(call.name == "Grep" && h.opts.CompactGrep) {
		return body
	}
	// Never clip a JSON object or array as if it were a log. Compact only
	// insignificant whitespace, preserving key order, escapes and numbers.
	trimmed := strings.TrimSpace(body)
	if len(body) >= largeResult && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
		var buf bytes.Buffer
		if json.Compact(&buf, []byte(body)) == nil {
			if h.opts.CompactJSON {
				return buf.String()
			}
			return body
		}
	}
	switch call.name {
	case "Bash":
		if h.opts.CompactBash && len(body) > 2*bashEdge {
			return bashExcerpt(body)
		}
	case "Grep":
		if h.opts.CompactGrep {
			return grepExcerpt(body)
		}
	}
	return body
}

func bashExcerpt(body string) string {
	// Even successful shell pipelines can print a failure or stack trace.
	lower := strings.ToLower(body)
	for _, marker := range []string{"error", "exception", "traceback", "stack trace", "panic:", "fatal", "failed", "failure", "--- fail", "goroutine ", "\n    at ", "\n\tat ", "exit code", "segmentation fault", "错误", "失败", "异常"} {
		if strings.Contains(lower, marker) {
			return body
		}
	}
	left, right := bashEdge, len(body)-bashEdge
	for !utf8.RuneStart(body[left]) {
		left--
	}
	for !utf8.RuneStart(body[right]) {
		right++
	}
	return fmt.Sprintf("%s\n[... %d bytes omitted from Bash output ...]\n%s", body[:left], right-left, body[right:])
}

func grepExcerpt(body string) string {
	// Bound memory even for millions of distinct lines.
	seen := make(map[string]bool)
	lines := make([]string, 0, grepLimit)
	size := 0
	skipped := 0
	for line := range strings.SplitAfterSeq(body, "\n") {
		if line == "" {
			continue
		}
		key := strings.TrimSuffix(line, "\n")
		if seen[key] {
			continue
		}
		if len(seen) >= grepLimit {
			skipped++
			continue
		}
		seen[key] = true
		lines = append(lines, line)
		size += len(line)
	}
	if skipped > 0 {
		// Leave room for the notice even if the only excess line is short.
		for len(lines) > 0 {
			note := fmt.Sprintf("[Grep: %d more lines omitted]\n", skipped)
			if size+len(note) < len(body) {
				return strings.Join(lines, "") + note
			}
			size -= len(lines[len(lines)-1])
			lines = lines[:len(lines)-1]
			skipped++
		}
		return body
	}
	return strings.Join(lines, "")
}

// Use the last full read with exactly the same file and range. An appended
// turn cannot change the choice of base for any earlier patch.
func (h *resultHistory) readDiff(input json.RawMessage, body string) string {
	if strings.TrimSpace(text(parse(input), "file_path")) == "" {
		return body
	}
	key := sha256.Sum256(canonical(input))
	base, ok := h.reads[key]
	if ok {
		if body == base.body {
			return fmt.Sprintf("[Read unchanged from tool result #%d above, counting from 1.]", base.ordinal)
		}
	}
	// Split each retained baseline once, including when many later reads
	// are much smaller than the first. Bound pathological line counts.
	if strings.Count(body, "\n") > 65536 {
		delete(h.reads, key)
		return body
	}
	lines := strings.SplitAfter(body, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if ok {
		if patch := readPatch(base, lines, len(body)); len(patch) < len(body) {
			return patch
		}
	}
	h.reads[key] = readBase{h.ordinal, body, lines}
	return body
}

func readPatch(base readBase, after []string, limit int) string {
	before := base.lines
	var out strings.Builder
	fmt.Fprintf(&out, "[Read changes from tool result #%d. Lines are 1-based in the original output. Each edit lists the start line, lines removed and lines inserted.]\n", base.ordinal)
	edit := func(start, stop, end int) {
		fmt.Fprintf(&out, "@@ line %d -%d +%d @@\n", start+1, stop-start, end-start)
		for _, line := range after[start:end] {
			out.WriteString(line)
		}
	}
	start := 0
	for start < min(len(before), len(after)) && before[start] == after[start] {
		start++
	}
	if len(before) != len(after) {
		old, newEnd := len(before), len(after)
		for old > start && newEnd > start && before[old-1] == after[newEnd-1] {
			old--
			newEnd--
		}
		edit(start, old, newEnd)
	} else {
		for start < len(before) {
			end := start
			for end < len(before) && before[end] != after[end] {
				end++
			}
			edit(start, end, end)
			if out.Len() >= limit {
				break
			}
			start = end
			for start < len(before) && before[start] == after[start] {
				start++
			}
		}
	}
	return out.String()
}
