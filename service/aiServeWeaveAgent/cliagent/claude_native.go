package cliagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// Never run with the service user's Claude profile, proxies, hooks or API key.
// 仅保留启动 CLI 必需的环境，探测和推理均不加载宿主机的个人配置。
func nativeClaudeEnv(dir string, env, _ []string) ([]string, error) {
	clean := []string{"PATH=" + envValue(env, "PATH"), "HOME=" + dir, "CLAUDE_CONFIG_DIR=" + filepath.Join(dir, ".claude")}
	for _, key := range []string{"SYSTEMROOT", "PATHEXT"} {
		if value := envValue(env, key); value != "" {
			clean = append(clean, key+"="+value)
		}
	}
	for _, key := range []string{"TMPDIR", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		clean = append(clean, key+"="+dir)
	}
	return append(cliprocess.ClaudeBackgroundEnv(clean, false), "DISABLE_AUTOUPDATER=1"), nil
}

func discoverNativeAgent(c *call, ids []string) ([]string, error) {
	found := false
	_, err := c.run([]string{"--version"}, nil, func(line []byte) (bool, error) {
		found = found || bytes.Contains(line, []byte("Claude Code"))
		return false, nil
	})
	if err != nil || !found {
		return nil, ErrProcess
	}
	return ids, nil
}

// Each CLI has a single-use loopback endpoint. Only the Agent sees the
// provider credential and selects the upstream, model and billable usage.
// 每个请求独享回环地址与临时令牌。上游地址、Key、模型和计费用量由 Agent 控制。
type nativeRelay struct {
	r            *Runtime
	model, token string
	touch        func()
	mu           sync.Mutex
	calls        int
	usage        runtime.Usage
	err          error
	// rejected reports that the latest upstream answer was a refusal.
	// rejected 表示最近一次上游应答是拒绝。
	rejected bool
}

func (h *nativeRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost || req.URL.Path != "/v1/messages" || req.Header.Get("Authorization") != "Bearer "+h.token {
		http.NotFound(w, req)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil || h.calls >= h.r.cfg.AgentMaxTurns+4 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	h.calls++
	writer := &nativeResponse{ResponseWriter: w, touch: h.touch}
	if err := h.forward(writer, req); err != nil {
		h.err = err
		if writer.size > 0 {
			return
		}
		if err == ErrAuthentication {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
	}
}

func (h *nativeRelay) forward(w *nativeResponse, req *http.Request) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 32<<20))
	if err != nil {
		return ErrRequest
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return ErrRequest
	}
	// Caller-defined tools use callerChat and never pass through the local CLI.
	// 自定义工具走 callerChat，不允许本机 CLI 启用任何工具。
	if tools := body["tools"]; len(tools) > 0 && string(tools) != "[]" && string(tools) != "null" {
		return ErrUnexpectedTool
	}
	resp, err := h.r.postAgentMessages(req.Context(), h.model, body)
	var rejection *upstreamRejection
	if errors.As(err, &rejection) {
		// Let the CLI see the upstream refusal, as a direct API call would.
		// 让 CLI 像直接调用 API 那样看到上游的拒绝。
		h.rejected = true
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rejection.status)
		_, _ = w.Write(rejection.body)
		return nil
	}
	var failure *upstreamFailure
	if errors.As(err, &failure) {
		failure.spent = h.usage.TotalTokens > 0
	}
	if err != nil {
		return err
	}
	h.rejected = false
	defer resp.Body.Close()
	streaming := strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	w.Header().Set("Content-Type", "application/json")
	if streaming {
		w.Header().Set("Content-Type", "text/event-stream")
	}
	return meterAgentResponse(io.TeeReader(resp.Body, w), streaming, &h.usage)
}

type nativeResponse struct {
	http.ResponseWriter
	touch func()
	size  int
}

func (w *nativeResponse) Write(p []byte) (int, error) {
	w.size += len(p)
	if w.size > maxOutputBytes {
		return 0, ErrProtocol
	}
	w.touch()
	n, err := w.ResponseWriter.Write(p)
	if err == nil {
		err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, err
}

func (r *Runtime) runNativeAgent(c *call, model string, input agentInput, emit func(runtime.ChatEvent) error) error {
	content := append(input.images, attachments.Part{Type: "text", Text: input.prompt})
	data, err := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	if err != nil || len(data) > 32<<20 {
		return ErrRequest
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return ErrProcess
	}
	relay := &nativeRelay{r: r, model: model, token: rand.Text(), touch: c.touch}
	server := &http.Server{Handler: relay, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 32 << 10,
		BaseContext: func(net.Listener) context.Context { return c.ctx }}
	go server.Serve(listener)
	c.env = append(c.env, "ANTHROPIC_BASE_URL=http://"+listener.Addr().String(), "ANTHROPIC_AUTH_TOKEN="+relay.token,
		"ANTHROPIC_MODEL="+model, "ANTHROPIC_MAX_RETRIES=0")
	for key, value := range r.provider.cliEnv {
		c.env = append(c.env, key+"="+value)
	}
	if input.effort != "" {
		// Not --effort: a CLI too old to know the flag would exit, while an
		// unknown variable is ignored, and effort is only a hint.
		// 不用 --effort：旧版 CLI 遇到未知参数会退出，未知环境变量则被忽略，而思考强度只是提示。
		c.env = append(c.env, "CLAUDE_CODE_EFFORT_LEVEL="+input.effort)
	}
	args := []string{"--print", "--model", model, "--output-format", "stream-json", "--input-format", "stream-json", "--verbose", "--include-partial-messages",
		"--restricted", "--tools", "", "--disallowedTools", "*", "--permission-mode", "dontAsk", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--setting-sources", "", "--settings", `{"disableAllHooks":true,"autoMemoryEnabled":false}`,
		"--disable-slash-commands", "--no-chrome", "--no-session-persistence", "--max-turns", strconv.Itoa(r.cfg.AgentMaxTurns)}
	var parser claudeParser
	var size int
	out := sink{reasoning: func(string) error { return nil }}
	out.text = func(text string) error {
		if text == "" {
			return nil
		}
		size += len(text)
		if size > maxTextBytes {
			return ErrProtocol
		}
		return emit(runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: text}})
	}
	_, err = c.run(args, append(data, '\n'), func(line []byte) (bool, error) {
		if !jsonObject(line) {
			return false, ErrProtocol
		}
		obj := object(line)
		if len(lookup(obj, "parent_tool_use_id")) > 0 || string(obj["isApiErrorMessage"]) == "true" || len(lookup(obj, "error")) > 0 {
			return false, ErrTurn
		}
		return parser.line(line, out)
	})
	// Stop the listener and settle any in-flight upstream response before
	// reading the metered usage, including on cancellation or CLI failure.
	_ = server.Close()
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if relay.err != nil {
		return relay.err
	}
	if relay.rejected && (errors.Is(err, ErrTurn) || errors.Is(err, errExit)) {
		return ErrRequest
	}
	if err != nil {
		return err
	}
	if !parser.done || size == 0 || relay.usage.TotalTokens == 0 {
		return ErrProtocol
	}
	return emit(runtime.ChatEvent{FinishReason: "stop", Usage: &relay.usage})
}
