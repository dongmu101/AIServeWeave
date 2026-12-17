package httpapi

import (
	"net/http"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// The direct Messages relay forwards the requested limit to the provider.
func writeChatLimitWarning(w http.ResponseWriter, candidate scheduler.Candidate, req runtime.ChatRequest, parameters ...string) {
	if candidate.Kind == runtime.KindClaudeCodeAgent && req.ClaudeAgentDirect() {
		return
	}
	writeOutputLimitWarning(w, candidate, parameters...)
}

// writeOutputLimitWarning reports advisory limits only for the backend that actually served the request.
// writeOutputLimitWarning 仅在实际服务请求的后端采用建议性输出上限时给出明确提示。
func writeOutputLimitWarning(w http.ResponseWriter, candidate scheduler.Candidate, parameters ...string) {
	if len(parameters) == 0 {
		return
	}
	switch candidate.Kind {
	case runtime.KindClaudeCodeAgent, runtime.KindCodex, runtime.KindGrok, runtime.KindOpenCode,
		runtime.KindCursor, runtime.KindCodeBuddy, runtime.KindQoder, runtime.KindPi, runtime.KindAntigravity:
		w.Header().Set("X-Gateway-Ignored-Parameters", strings.Join(parameters, ","))
		w.Header().Set("Warning", `299 - "output token limit is not enforced"`)
	}
}
