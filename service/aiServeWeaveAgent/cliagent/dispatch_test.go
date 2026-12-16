package cliagent

import (
	"errors"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

func TestAntigravityIncompleteHistory(t *testing.T) {
	m := runtime.ChatMessage{Role: "assistant", ToolCalls: []runtime.ToolCall{{ID: "call1", Type: "function"}}}
	m.ToolCalls[0].Function.Name = "lookup"
	m.ToolCalls[0].Function.Arguments = "{}"
	_, err := buildPrompt(&cliSpec{Kind: runtime.KindAntigravity}, runtime.ChatRequest{Model: "agy", Messages: []runtime.ChatMessage{m, {Role: "user", Content: "next"}}}, antigravityOutput{})
	if err == nil {
		t.Fatal("unanswered tool call accepted")
	}
}

func TestAntigravityOnlyClassifiesStructuredFailures(t *testing.T) {
	for _, tc := range []struct {
		line string
		want error
	}{
		{`{"message":"AGY_ERROR: 429"}`, nil},
		{`AGY_ERROR: {"message":"RESOURCE_EXHAUSTED 429"}`, nil},
		{`AGY_ERROR: {"status":"RESOURCE_EXHAUSTED"}`, errAntigravityQuota},
		{`AGY_ERROR: {"http_status":403}`, ErrAuthentication},
		{`AGY_ERROR: {"http_status":503}`, cliprocess.ErrOverloaded},
		{`AGY_ERROR: {"http_status":400}`, ErrRequest},
	} {
		if got := antigravityFailure([]byte(tc.line)); !errors.Is(got, tc.want) {
			t.Fatalf("%s: %v", tc.line, got)
		}
	}
}
func TestAntigravitySizeAfterEncoding(t *testing.T) {
	_, err := buildPrompt(&cliSpec{Kind: runtime.KindAntigravity}, runtime.ChatRequest{Model: "agy", Messages: []runtime.ChatMessage{{Role: "user", Content: strings.Repeat("<", maxPromptBytes/4)}}}, antigravityOutput{})
	if !errors.Is(err, cliprocess.ErrRequestTooLarge) {
		t.Fatalf("prompt: %v", err)
	}
	if err := validateAntigravitySchema([]byte(strings.Repeat(" ", maxPromptBytes+1)), true); !errors.Is(err, cliprocess.ErrRequestTooLarge) {
		t.Fatalf("schema: %v", err)
	}
}
