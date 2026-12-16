package claudecode

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestNativeSizeDiagnostics(t *testing.T) {
	raw := json.RawMessage(`{"model":"fixture","system":"secret","tools":[],"messages":[{"role":"user","content":[{"type":"image","source":{"data":"abcdef"}},{"content":[{"type":"document","title":"private"}],"type":"tool_result"},{"type":"video"}]}]}`)
	var req messagesRequest
	if err := decodeMessagesRequest(raw, true, &req); err != nil {
		t.Fatal(err)
	}
	n := req.inputSize
	if n.uncertain || n.images != 1 || n.documents != 1 || n.videos != 1 || n.imageBytes != len(`{"type":"image","source":{"data":"abcdef"}}`) || n.documentBytes != len(`{"type":"document","title":"private"}`) {
		t.Fatalf("wrong sizes %+v", n)
	}
	report := string(mustMarshal(n.attrs(&req, maxCLISettingsBytes+1)))
	if strings.Contains(report, "secret") || strings.Contains(report, "private") || strings.Contains(report, "abcdef") || !strings.Contains(report, `"settings_oversized",true`) {
		t.Fatal("unsafe or incomplete size report")
	}
}

func BenchmarkNativeSettings(b *testing.B) {
	for _, images := range []bool{false, true} {
		name := "history"
		var messages []any
		if images {
			name = "four_images"
			blocks := make([]any, 4)
			for i := range blocks {
				blocks[i] = map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": "image/png", "data": strings.Repeat("A", 256<<10)}}
			}
			messages = []any{map[string]any{"role": "user", "content": blocks}}
		} else {
			for range 256 {
				messages = append(messages, map[string]any{"role": "user", "content": strings.Repeat("x", 4096)})
			}
		}
		extra := map[string]any{"messages": mustMarshal(messages), "stream": true}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := nativeInputSettings(extra); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestNativeEscapedSettingsExactBoundary(t *testing.T) {
	extra := map[string]any{"system": "引号 \" 和斜杠 \\ <>&\n", "messages": json.RawMessage(`[{"role":"user","content":"hello"}]`)}
	original, err := nativeInputSettings(extra)
	if err != nil {
		t.Fatal(err)
	}
	extra["system"] = extra["system"].(string) + strings.Repeat("x", maxCLISettingsBytes-len(original))
	data, err := nativeInputSettings(extra)
	if err != nil || len(data) != maxCLISettingsBytes || !bytes.Contains(data, []byte("<>&")) || !json.Valid(data) {
		t.Fatalf("size %d err=%v", len(data), err)
	}
	extra["system"] = extra["system"].(string) + "x"
	if data, err := nativeInputSettings(extra); data != nil || runtime.MessagesRejectionReason(err) != "prompt_too_long" {
		t.Fatalf("overrun: %v", err)
	}
}
