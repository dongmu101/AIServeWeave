package claudecode

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestNativeCLIOmittedContextContract(t *testing.T) {
	program := installedContractCLI(t)
	const policy = `[{"type":"dangerous_tool_use","classifier_context":{"rule_roots":{"session":"/work"}}}]`
	for _, tc := range []struct{ name, fields, beta string }{
		{"omitted", "", ""},
		{"disabled", `,"thinking":{"type":"disabled"}`, "effort-2025-11-24"},
		{"adaptive", `,"thinking":{"type":"adaptive"}`, "context-management-2025-06-27"},
		{"guarded", `,"safeguards":` + policy, "future-feature-2099-01-01"},
		{"explicit", `,"context_management":{"edits":[]}`, "context-management-2025-06-27"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/messages") {
					io.WriteString(w, "{}")
					return
				}
				calls.Add(1)
				var doc map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&doc) != nil {
					t.Error("invalid JSON")
					return
				}
				context, has := doc["context_management"]
				betas := strings.Split(r.Header.Get("anthropic-beta"), ",")
				if tc.beta != "" && !slices.Contains(betas, tc.beta) {
					t.Error("lost beta")
				}
				if tc.name == "guarded" && (!slices.Contains(betas, "dangerous-tool-use-2026-09-03") || canonical(doc["safeguards"]) != canonical(json.RawMessage(policy))) {
					t.Error("lost safeguard policy or beta")
				}
				if tc.name == "explicit" && canonical(context) != canonical(json.RawMessage(`{"edits":[]}`)) {
					t.Error("changed caller policy")
				}
				if has && tc.name != "explicit" {
					t.Error("unexpected context_management on the wire")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(400)
					io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"context_management: Extra inputs are not permitted"}}`)
					return
				}
				writeNativeContractRound(w, 0, 1)
			}))
			rt, err := NewFactory(program)(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
			if err != nil {
				t.Fatal(err)
			}
			r := rt.(*Runtime)
			defer r.Close()
			model := "claude-opus-5-5"
			r.models = map[string]struct{}{model: {}}
			r.bridge.env = env
			raw := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}],"max_tokens":1024` + tc.fields + `}`)
			stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Model: model, Native: true, JSON: raw, TenantID: "tenant", KeyID: "key", BetaFeatures: tc.beta})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			for {
				_, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("expected one upstream request, got %d", calls.Load())
			}
		})
	}
}
