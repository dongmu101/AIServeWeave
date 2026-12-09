package claudecode

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func TestNativeCLITokenCountContract(t *testing.T) {
	program := installedContractCLI(t)
	const model = "claude-opus-5-5"
	const caller = `{"model":"alias","messages":[{"role":"user","content":"original input"}],"inference_geo":"us"}`
	captured := make(chan struct{}, 2)
	env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/messages":
			t.Error("token count reached the generation endpoint")
			w.WriteHeader(http.StatusBadRequest)
		case "/v1/messages/count_tokens":
			var doc map[string]json.RawMessage
			if json.NewDecoder(req.Body).Decode(&doc) != nil || req.Method != http.MethodPost || len(doc) != 3 ||
				string(doc["model"]) != `"`+model+`"` || string(doc["inference_geo"]) != `"us"` || !strings.Contains(string(doc["messages"]), "original input") {
				t.Error("count request was not the caller document with its routed model")
			}
			if req.Header.Get("X-Api-Key") != "loopback-fixture-only" || req.Header.Get("Anthropic-Version") != "2023-06-01" ||
				!strings.HasPrefix(req.Header.Get("Anthropic-Beta"), "future-fixture-2026-12-09") ||
				!slices.Equal(req.Header.Values("Anthropic-Fixture"), []string{"first", "second"}) {
				t.Error("count request lost its CLI authentication or caller protocol selectors")
			}
			captured <- struct{}{}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Request-Id", "count-fixture")
			_, _ = io.WriteString(w, `{"input_tokens":173}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	local, err := NewFactory(program)(runtime.Config{ID: "count-fixture", Kind: runtime.KindClaude, RequestTimeout: 25 * time.Second}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := local.(*Runtime)
	t.Cleanup(func() { _ = r.Close() })
	r.models = map[string]struct{}{model: {}}
	r.bridge.env = env
	got, err := r.CountMessagesTokens(t.Context(), runtime.MessagesRequest{Model: model, TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(caller),
		APIVersion: "2023-06-01", BetaFeatures: "future-fixture-2026-12-09", Headers: http.Header{"Anthropic-Fixture": {"first", "second"}},
	})
	if err != nil || got.InputTokens != 173 || got.Header.Get("Request-Id") != "count-fixture" || len(captured) != 1 {
		t.Fatalf("count=%+v error=%v upstream calls=%d", got, err, len(captured))
	}
}
