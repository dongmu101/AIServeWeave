package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

var errAccountRestricted = errors.New("Claude Code account restricted")

// Probe commands can fail before stream-json starts, or report a control error.
// 探测命令可能在输出结构化事件前失败，也可能返回控制协议错误。
func runCheck(cmd *exec.Cmd, output *boundedCapture) error {
	var stderr cliprocess.StderrTail
	cmd.Stdout, cmd.Stderr = output, &stderr
	err := cliprocess.Run(cmd)
	if err != nil && (stderr.Matches(restrictionText) || (output.buffer.Len() <= maxDiagnostic && restrictionText(output.buffer.String()))) {
		return errAccountRestricted
	}
	for line := range bytes.Lines(output.buffer.Bytes()) {
		if restrictedEvent(line) {
			return errAccountRestricted
		}
	}
	return err
}

const maxDiagnostic = 16 << 10

// Match the CLI's own diagnostics, never a substring in a user or model turn.
// 只认 CLI 自身的诊断，不在用户消息或模型回复中搜索关键词。
func restrictionText(text string) bool {
	if len(text) > maxDiagnostic {
		return false
	}
	text = strings.TrimPrefix(strings.TrimSpace(text), "Error: ")
	for _, prefix := range []string{"API Error: 401 ", "API Error: 403 ", "API Error: 400 ", "API Error: "} {
		text = strings.TrimPrefix(text, prefix)
	}
	if strings.HasPrefix(text, "{") {
		kind, msg := runtime.UpstreamErrorDetail([]byte(text))
		if kind != "permission_error" && kind != "authentication_error" {
			return false
		}
		text = msg
	}
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "’", "'")), " ")
	// The plain-text CLI sometimes writes the review URL on a separate line.
	// 纯文本模式下 CLI 可能把复核地址另起一行。
	text = strings.TrimSuffix(text, " View details or appeal: https://claude.ai/restricted")
	text = strings.TrimSuffix(text, " View details or appeal:")
	for _, reason := range []string{"Your account is on hold and can't use Claude Code.", "Your account has been suspended.", "Your account is suspended.", "Your account has been disabled."} {
		if text == reason {
			return true
		}
	}
	return false
}

func restrictedEvent(line []byte) bool {
	var event struct {
		Type, Error, Result string
		IsError             bool   `json:"is_error"`
		Reason              string `json:"startup_failure_reason"`
		Errors              []string
		Message             struct {
			Model   string
			Content []struct{ Type, Text string }
		}
		Response struct{ Subtype, Error string }
	}
	if json.Unmarshal(line, &event) != nil {
		return false
	}
	switch event.Type {
	case "result":
		if !event.IsError {
			return false
		}
		if event.Reason == "account_on_hold" || event.Reason == "account_suspended" || restrictionText(event.Result) {
			return true
		}
		for _, msg := range event.Errors {
			if restrictionText(msg) {
				return true
			}
		}
	case "assistant":
		if event.Error != "" && event.Message.Model == "<synthetic>" {
			for _, block := range event.Message.Content {
				if block.Type == "text" && restrictionText(block.Text) {
					return true
				}
			}
		}
	case "control_response":
		return event.Response.Subtype == "error" && restrictionText(event.Response.Error)
	}
	return false
}
