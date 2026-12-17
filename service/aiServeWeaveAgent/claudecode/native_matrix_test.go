package claudecode

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"AIServeWeave/common/runtime"
)

func nativeParallelHistory() []any {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	image := map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": "image/png", "data": png}}
	call := func(id string) any {
		return map[string]any{"type": "tool_use", "id": id, "name": "read_file", "input": map[string]string{"path": "same.txt"}}
	}
	return []any{
		map[string]any{"role": "assistant", "content": []any{map[string]string{"type": "thinking", "thinking": "test", "signature": "test-signature"}, call("first"), call("second")}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "second", "content": "failed", "is_error": true},
			map[string]any{"type": "tool_result", "tool_use_id": "first", "content": []any{image, image, image, image}},
		}},
	}
}

func TestNativeIndependentParallelHistory(t *testing.T) {
	b := newMessagesBridge(os.Args[0], "sonnet", nil, runtime.NewSystemClock())
	defer b.close()
	for _, first := range []string{"before compaction", "summary"} {
		dir := t.TempDir()
		b.env = append(probeEnv(os.Environ()), "AISW_CLAUDE_INPUT_FIXTURE="+dir)
		history := append([]any{map[string]string{"role": "user", "content": first}}, nativeParallelHistory()...)
		input := map[string]any{"messages": history, "model": "sonnet", "max_tokens": 2048, "tools": json.RawMessage(`[{"name":"read_file","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral","ttl":"1h"}}]`)}
		req := nativeFixtureRequest(t, string(mustMarshal(input)))
		s := &messagesSession{ctx: t.Context(), request: req, events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
		if err := b.runProcess(s); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "settings"))
		var settings struct{ Env map[string]string }
		var actual map[string]json.RawMessage
		if err != nil || json.Unmarshal(raw, &settings) != nil || json.Unmarshal([]byte(settings.Env["CLAUDE_CODE_EXTRA_BODY"]), &actual) != nil {
			t.Fatal("missing native settings")
		}
		for _, field := range []string{"messages", "tools"} {
			if canonical(actual[field]) != canonical(json.RawMessage(bytes.ReplaceAll(mustMarshal(input[field]), []byte(`"read_file"`), []byte(`"Read"`)))) {
				t.Fatalf("changed %s in independent round", field)
			}
		}
	}
}
