package httpapi

import (
	"encoding/json"
	"reflect"
	"regexp"
	"sync"
	"testing"
	"time"
)

func TestNativeSessionLabelScope(t *testing.T) {
	var labels, other nativeSessionLabels
	now := time.Unix(1_700_000_000, 0)
	id := Identity{TenantID: "team", KeyID: "principal"}
	key := "team\x00PRIVATE_SESSION"
	first := labels.tag(now, id, key)
	if !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(first) || labels.tag(now, id, "") != "" || labels.tag(now, Identity{}, key) != "" {
		t.Fatal("unsafe or missing session label")
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if labels.tag(now.Add(59*time.Minute), id, key) != first {
				t.Error("unstable session label")
			}
		})
	}
	wg.Wait()
	for _, label := range []string{other.tag(now, id, key), labels.tag(now, id, key+"x"), labels.tag(now, Identity{TenantID: "other", KeyID: id.KeyID}, key), labels.tag(now, Identity{TenantID: id.TenantID, KeyID: "other"}, key), labels.tag(now, Identity{TenantID: id.TenantID, UserID: id.KeyID}, key), labels.tag(now.Add(time.Hour), id, key), labels.tag(now, id, key)} {
		if label == "" || label == first {
			t.Fatal("label was reused outside its scope")
		}
	}
}

func TestNativeCacheDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, raw  string
		known, ttl bool
		ratio      float64
	}{
		{"read", `{"input_tokens":1,"cache_read_input_tokens":6,"cache_creation_input_tokens":3,"cache_creation":{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":2}}`, true, true, 0.6},
		{"zero", `{"input_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}`, true, false, 0},
		{"empty", `{"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}`, true, false, -1},
		{"iterations", `{"input_tokens":999,"iterations":[{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":1},{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":1}]}`, true, false, 0.5},
		{"missing", `{"input_tokens":1,"cache_read_input_tokens":1}`, false, false, -1},
		{"null", `{"input_tokens":null,"cache_read_input_tokens":1,"cache_creation_input_tokens":0}`, false, false, -1},
		{"incomplete", `{"iterations":[{"input_tokens":0,"cache_read_input_tokens":2,"cache_creation_input_tokens":0},{"input_tokens":1}]}`, false, false, -1},
		{"inconsistent", `{"input_tokens":1,"cache_read_input_tokens":1,"cache_creation_input_tokens":2,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":1}}`, true, false, 0.25},
		{"fraction", `{"input_tokens":0.5,"cache_creation_input_tokens":0,"cache_read_input_tokens":1}`, false, false, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			if json.Unmarshal([]byte(tc.raw), &raw) != nil {
				t.Fatal("invalid fixture")
			}
			got := nativeCacheDiagnostics(raw)
			if got.known != tc.known || got.ttlKnown != tc.ttl || got.ratio != tc.ratio {
				t.Fatalf("unexpected diagnostics %+v", got)
			}
			if tc.ttl && (got.five != 1 || got.hour != 2 || got.plain != 1 || got.create != 3 || got.read != 6) {
				t.Fatal("lost usage breakdown")
			}
			if tc.name == "iterations" && (got.plain != 2 || got.read != 4 || got.create != 2) {
				t.Fatal("counted outer usage or lost iteration")
			}
		})
	}
}

// Cache policy may change the TTL, never the caller's tool order or history.
func TestNativeCacheInputStability(t *testing.T) {
	const a = `{"name":"a","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`
	const b = `{"name":"b","input_schema":{"type":"object"}}`
	const changed = `{"name":"a","input_schema":{"type":"object","properties":{"q":{"type":"number"}}}}`
	var previous string
	for _, tc := range []struct {
		model, first, second, history string
		same                          bool
	}{
		{"m", a, b, "start", false}, {"m", a, b, "start", true}, {"m", changed, b, "start", false},
		{"m", b, changed, "start", false}, {"m", b, changed, "next", false}, {"n", b, changed, "next", false},
	} {
		raw := `{"model":"` + tc.model + `","tools":[` + tc.first + "," + tc.second + `],"messages":[{"role":"user","content":"` + tc.history + `"}]}`
		var doc, original map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &doc) != nil || json.Unmarshal([]byte(raw), &original) != nil {
			t.Fatal("bad fixture")
		}
		if applyClaudePromptCache(doc, "5m") || !applyClaudePromptCache(doc, "1h") || applyClaudePromptCache(doc, "1h") {
			t.Fatal("cache policy is not idempotent")
		}
		encoded := string(encodePromptCacheJSON(doc))
		if (encoded == previous) != tc.same {
			t.Fatal("changed or collapsed a cache input")
		}
		previous = encoded
		delete(doc, "cache_control")
		if !reflect.DeepEqual(doc, original) {
			t.Fatal("cache policy mutated transcript or tools")
		}
	}
}

func TestNativeResponseBudgetBoundary(t *testing.T) {
	remaining := nativeResponseBudget(maxNativeResponseBytes)
	if !remaining.take(32<<20) || !remaining.take(32<<20-1) || remaining.take(2) || !remaining.take(1) || remaining.take(1) {
		t.Fatal("native response limit must accept exactly 64 MiB without partial events")
	}
}
