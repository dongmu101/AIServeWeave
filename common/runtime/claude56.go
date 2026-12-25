package runtime

import "encoding/json"

// IsClaude56 matches the resolved upstream ID. Public aliases may also point
// to older models or unrelated providers.
func IsClaude56(model string) bool {
	return model == "claude-opus-5-6" || model == "claude-sonnet-5-6"
}

// Only these fixed validation messages can be exposed across the tunnel.
type Claude56Error string

func (e Claude56Error) Error() string { return string(e) }

const (
	Claude56Thinking   Claude56Error = "Claude 5.6 requires adaptive thinking or omitted thinking, without budget_tokens"
	Claude56Effort     Claude56Error = "Claude 5.6 effort must be low, medium, high, xhigh or max"
	Claude56Sampling   Claude56Error = "Claude 5.6 does not support temperature, top_p or top_k"
	Claude56ToolChoice Claude56Error = "Claude 5.6 tool_choice must be auto or none"
	Claude56Prefill    Claude56Error = "Claude 5.6 does not support assistant prefill"
)

func (e Claude56Error) Known() bool {
	switch e {
	case Claude56Thinking, Claude56Effort, Claude56Sampling, Claude56ToolChoice, Claude56Prefill:
		return true
	}
	return false
}

func ValidateClaude56Effort(effort string) error {
	switch effort {
	case "low", "medium", "high", "xhigh", "max":
		return nil
	}
	return Claude56Effort
}

// ValidateClaude56 checks only model restrictions. Never rewrite a native
// document, especially a conversation containing signed thinking blocks.
func ValidateClaude56(thinking, choice, output json.RawMessage, sampling, prefill bool) error {
	if sampling {
		return Claude56Sampling
	}
	if prefill {
		return Claude56Prefill
	}
	if len(thinking) > 0 {
		var t struct {
			Type   string          `json:"type"`
			Budget json.RawMessage `json:"budget_tokens"`
		}
		if json.Unmarshal(thinking, &t) != nil || t.Type != "adaptive" || t.Budget != nil {
			return Claude56Thinking
		}
	}
	if len(choice) > 0 {
		var c struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(choice, &c) != nil || (c.Type != "auto" && c.Type != "none") {
			return Claude56ToolChoice
		}
	}
	if len(output) > 0 {
		var config struct {
			Effort *string `json:"effort"`
		}
		if json.Unmarshal(output, &config) != nil {
			return Claude56Effort
		}
		if config.Effort != nil {
			return ValidateClaude56Effort(*config.Effort)
		}
	}
	return nil
}
