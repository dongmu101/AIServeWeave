package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"AIServeWeave/common/pricing"
)

func TestAnthropicInputReuse(t *testing.T) {
	const doc = `{"model":"claude-x","max_tokens":42,"system":[{"type":"text","text":"sys"}],"messages":[
  {"role":"user","content":"a\nb\u4e2d"},
  {"role":"assistant","content":[{"type":"tool_use","id":"toolu_aisw_1","name":"test","input":{}}]},
  {"role":"user","content":[
   {"type":"text","text":"分"},
   {"type":"tool_result","tool_use_id":"toolu_aisw_1","content":"ignored"},
   {"type":"text","text":"段"},
   {"type":"tool_result","tool_use_id":"toolu_other","content":"ok"}
  ]}
 ]}`
	req, _, err := decodeAnthropicRequest([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	before, err := req.toRuntime(nil)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"toolu_aisw_1", "toolu_other"}
	if ids := nativeResultIDs(req); !slices.Equal(ids, wantIDs) {
		t.Fatalf("IDs without moderation %q", ids)
	}
	inputs := req.moderationMessages()
	if len(inputs) != 4 || inputs[0].Content != "sys" || inputs[1].Content != "a\nb中" || inputs[2].Content != "" || inputs[3].Content != "分段" {
		t.Fatalf("unexpected moderation input: %+v", inputs)
	}
	if !slices.Equal(req.resultIDs, wantIDs) || !slices.Equal(nativeResultIDs(req), wantIDs) {
		t.Fatalf("missing continuation IDs %q", req.resultIDs)
	}
	after, err := req.toRuntime(inputs)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("conversion changed after inspection: %v", err)
	}
	again, err := json.Marshal(req)
	if err != nil || string(wire) != string(again) {
		t.Fatalf("wire document changed after inspection: %v", err)
	}
}

func TestAnthropicProbeMatchesRouting(t *testing.T) {
	for _, fields := range []string{
		`"metadata":{"user_id":"example"}`,
		`"metadata":{"user_id":"fallback"},"prompt_cache_key":"preferred"`,
		`"metadata":{"user_id":"fallback"},"prompt_cache_key":42`,
		`"metadata":"unstructured"`,
	} {
		raw := json.RawMessage(`{"model":"claude-x(high)[1m]","max_tokens":4096,"messages":[{"role":"user","content":"text"}],` + fields + `}`)
		_, p, err := decodeAnthropicRequest(raw)
		if err != nil {
			t.Fatal(err)
		}
		var old requestProbe
		_ = json.Unmarshal(raw, &old)
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		if p.Model != old.Model || sessionKey(r, p) != sessionKey(r, old) {
			t.Fatalf("session hint changed for %s", fields)
		}
	}
}

func TestAnthropicInspectionPreservesNativeExtensions(t *testing.T) {
	raw := json.RawMessage(`{"model":"claude-x","max_tokens":16,"messages":[{"role":"user","content":[{"type":"custom_block","text":"ignored"},{"type":"text","text":"ok"}]}]}`)
	req, _, err := decodeAnthropicRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if messages := req.moderationMessages(); messages[0].Content != "ok" || req.resultIDs == nil {
		t.Fatal("expected only explicit text and an inspected turn with no results")
	}
	if _, err := req.toRuntime(req.moderationMessages()); err == nil {
		t.Fatal("a native extension bypassed compatibility validation")
	}
}

func TestInspectedBareStrings(t *testing.T) {
	for _, doc := range []string{
		`{"messages":[{"role":"user","content":"hello"}]}`,
		`{"system":"prompt","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"response"},{"role":"user","content":"next"}]}`,
		`{"system":"prompt","messages":[{"role":"user","content":""},{"role":"user","content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}]}`,
	} {
		req, _, err := decodeAnthropicRequest(json.RawMessage(doc))
		if err != nil {
			t.Fatal(err)
		}
		want, err := req.toRuntime(nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := req.toRuntime(req.moderationMessages())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("conversion changed with moderation: %v", err)
		}
	}
}

func TestPromptCacheInputScan(t *testing.T) {
	for _, tc := range []struct {
		name, messages, ttl string
		change              bool
	}{
		{"unmarked five minutes", `[{"role":"user","content":"hi"}]`, pricing.PromptCacheTTL5m, false},
		{"unmarked one hour", `[{"role":"user","content":"hi"}]`, pricing.PromptCacheTTL1h, true},
		{"escaped key", `[{"role":"user","content":[{"type":"text","text":"hi","cache_\u0063ontrol":{"type":"ephemeral","ttl":"1h"}}]}]`, pricing.PromptCacheTTL5m, true},
		{"nested result", `[{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}]`, pricing.PromptCacheTTL5m, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := map[string]json.RawMessage{"messages": json.RawMessage(tc.messages)}
			if got := applyClaudePromptCache(doc, tc.ttl); got != tc.change {
				t.Fatalf("changed = %v", got)
			}
			if tc.change && !strings.Contains(string(encodePromptCacheJSON(doc)), `"ttl":"`+tc.ttl+`"`) {
				t.Fatal("cache TTL was lost")
			}
		})
	}
}

func BenchmarkAnthropicInput(b *testing.B) {
	for _, tc := range []struct {
		name  string
		parts int
	}{{"single", 1}, {"split", 64}} {
		b.Run(tc.name, func(b *testing.B) {
			block := `{"type":"text","text":"` + strings.Repeat("x", 65536/tc.parts) + `"}`
			raw := json.RawMessage(`{"model":"claude-x","max_tokens":32,"messages":[{"role":"user","content":[` + strings.Repeat(block+",", tc.parts-1) + block + `]}]}`)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				req, _, err := decodeAnthropicRequest(raw)
				if err != nil {
					b.Fatal(err)
				}
				if len(req.moderationMessages()[0].Content) != 65536 || len(nativeResultIDs(req)) != 0 {
					b.Fatal("invalid input")
				}
			}
		})
	}
}
