package anthropic

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestCountMessagesTokensUsesProvider(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Api-Key") != "provider-fixture" {
			t.Error("provider API key is missing")
		}
		switch req.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"claude-test"}]}`)
		case "/v1/messages/count_tokens":
			var doc map[string]json.RawMessage
			if req.Method != http.MethodPost || json.NewDecoder(req.Body).Decode(&doc) != nil || string(doc["model"]) != `"claude-test"` ||
				string(doc["inference_geo"]) != `"us"` || req.Header.Get("Anthropic-Beta") != "beta-fixture" || req.Header.Get("Anthropic-Fixture") != "kept" {
				t.Error("provider did not receive the routed count document and selectors")
			}
			_, _ = io.WriteString(w, `{"input_tokens":0}`)
		default:
			t.Errorf("unexpected provider endpoint: %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()
	backend, err := New(runtime.Config{ID: "provider", Kind: runtime.KindAnthropic, BaseURL: provider.URL + "/v1", APIKey: "provider-fixture"}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	if _, err := backend.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	count, err := backend.(runtime.MessagesTokenCounter).CountMessagesTokens(t.Context(), runtime.MessagesRequest{Model: "claude-test",
		JSON: json.RawMessage(`{"model":"alias","messages":[],"inference_geo":"us"}`), BetaFeatures: "beta-fixture", Headers: http.Header{"Anthropic-Fixture": {"kept"}},
	})
	if err != nil || count.InputTokens != 0 {
		t.Fatalf("count=%+v err=%v", count, err)
	}
}
