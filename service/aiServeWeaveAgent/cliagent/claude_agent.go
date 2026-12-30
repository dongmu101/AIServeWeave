package cliagent

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/openai"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

//go:embed claude_agent.cjs
var agentRunner string

func init() {
	register(&cliSpec{Kind: runtime.KindClaudeCodeAgent, Label: "Claude Code Agent", Executables: []string{"docker"}, WorkspaceTools: true})
}

// An isolated container cannot read the host's /etc/localtime. Pass only a
// verified zone name, never a client-supplied TZ, a path or a host mount.
// 容器无法读取宿主机的 /etc/localtime。只传递已验证的时区名，不挂载宿主机目录。
func hostZoneName() string {
	target, _ := os.Readlink("/etc/localtime")
	_, zone, found := strings.Cut(target, "zoneinfo/")
	if !found {
		data, _ := os.ReadFile("/etc/timezone")
		zone = strings.TrimSpace(string(data))
	}
	if zone == "" || zone == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return ""
	}
	return zone
}

// No host bind mounts, Docker socket, credentials or external network.
// /tmp allows exec so compiled programs and go test binaries can run; the
// model can already run arbitrary code through the image's interpreters.
// 镜像只读，每个请求独享临时工作区和 HOME。容器不能直接访问上游。
// /tmp 允许执行，编译产物和 go test 二进制才能运行；模型本就能经解释器执行任意代码。
func sandboxArgs(name string) []string {
	args := []string{"run", "--rm", "--name", name, "--pull=never", "--network=none", "--read-only",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=1000:1000", "--pids-limit=128",
		"--memory=1536m", "--cpus=2", "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=512m,mode=1777",
		"--env", "HOME=/tmp/home", "--env", "LANG=C.UTF-8", "--env", "LC_ALL=C.UTF-8",
		"--workdir=/tmp", "--log-driver=none"}
	if zone := hostZoneName(); zone != "" {
		args = append(args, "--env", "TZ="+zone)
	}
	return args
}

// Probe, Health and Discover share one check per runtime. Image inspection
// also tests daemon access without creating a container or a writable layer.
// The bool result is verifyAgentImage's workspace, cached with the rest.
// 同一运行时共用探测结果。检查镜像即可确认 Docker 可达，无需创建容器和可写层。
// 返回的 bool 即 verifyAgentImage 的 workspace，与其余结果一同缓存。
func newAgentDiscovery(clock runtime.Clock, image string, ids []string) func(*call) ([]string, bool, error) {
	gate := make(chan struct{}, 1)
	var lastID string
	var nextCheck time.Time
	var backoff time.Duration
	var workspace bool

	return func(c *call) ([]string, bool, error) {
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-c.ctx.Done():
			return nil, false, context.Cause(c.ctx)
		}
		if err := context.Cause(c.ctx); err != nil {
			return nil, false, err
		}
		// An unavailable daemon or missing image backs off inspection itself.
		// Docker 不可达或镜像缺失时，镜像检查本身也退避。
		if lastID == "" && clock.Now().Before(nextCheck) {
			return nil, false, ErrProcess
		}
		lines, err := docker(c, "image", "inspect", "--format", "{{.Id}}", image)
		var id string
		if err == nil && len(lines) == 1 && imageIDPattern.MatchString(lines[0]) {
			id = lines[0]
			if id == lastID && clock.Now().Before(nextCheck) {
				if backoff > 0 {
					return nil, false, ErrProcess
				}
				return ids, workspace, nil
			}
			// Pin the check to the inspected image even if an update moves the tag.
			// 按 ID 验证，避免更新期间标签移动导致缓存与实际镜像不符。
			workspace, err = verifyAgentImage(c, id)
		} else {
			err = ErrProcess
		}
		if cause := context.Cause(c.ctx); cause != nil {
			return nil, false, cause
		}
		if id != lastID {
			lastID, backoff = id, 0
		}
		if err != nil {
			backoff = min(5*time.Minute, max(30*time.Second, 2*backoff))
			nextCheck = clock.Now().Add(backoff)
			return nil, false, err
		}
		backoff = 0
		nextCheck = clock.Now().Add(time.Hour)
		return ids, workspace, nil
	}
}

// verifyAgentImage checks that image runs Claude Code. workspace reports
// whether it can also hold a collaboration workspace: git, and /workspace
// owned by the sandbox user, whose ownership a new volume takes over.
//
// verifyAgentImage 检查镜像能运行 Claude Code。workspace 报告它能否承载协作工作区：有
// git，且 /workspace 属于沙箱用户，新建的卷会继承这一属主。
func verifyAgentImage(c *call, image string) (workspace bool, err error) {
	name := "aisw-probe-" + randomHex()
	args := append(sandboxArgs(name), "--entrypoint=node", image, "-e",
		`const run=require('node:child_process').execFileSync
run('claude',['--version'],{stdio:'inherit'})
try{run('git',['--version']);if(require('node:fs').statSync('/workspace').uid===process.getuid())console.log('collab-workspace')}catch{}`)
	found := false
	_, err = c.run(args, nil, func(line []byte) (bool, error) {
		found = found || bytes.Contains(line, []byte("Claude Code"))
		workspace = workspace || string(bytes.TrimSpace(line)) == "collab-workspace"
		return false, nil
	})
	if err != nil || !found {
		cleanupSandbox(c, name)
		return false, ErrProcess
	}
	return workspace, nil
}

func cleanupSandbox(c *call, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = runCLI(ctx, c.exe, c.env, c.dir, []string{"rm", "--force", name}, nil, false, func([]byte) (bool, error) { return false, nil })
}

func (r *Runtime) runAgent(c *call, model string, input agentInput, emit func(runtime.ChatEvent) error) error {
	name := "aisw-agent-" + randomHex()
	args := append(sandboxArgs(name), "--interactive", "--entrypoint=node", r.cfg.AgentImage, "-e", agentRunner)
	if input.room != nil {
		name, args = input.room.container, input.room.args
	}
	cmd := exec.CommandContext(c.ctx, c.exe, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = c.dir, c.env, 2*time.Second
	if cliprocess.Configure(cmd) != nil {
		return ErrProcess
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return ErrProcess
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return ErrProcess
	}
	if cliprocess.Start(cmd) != nil {
		return ErrProcess
	}
	defer func() {
		_ = in.Close()
		_ = cmd.Cancel()
		_ = cmd.Wait()
		cleanupSandbox(c, name)
	}()
	return r.agentExchange(c, model, input, in, out, emit, func() { _ = cmd.Cancel() })
}

// The untrusted runner may only request size-bounded Messages calls on this
// one model, within the call deadline. Its stdin carries response chunks, never upstream headers or keys.
func (r *Runtime) agentExchange(c *call, model string, input agentInput, in io.Writer, out io.Reader, emit func(runtime.ChatEvent) error, abort func()) error {
	enc := json.NewEncoder(in)
	// The container stops itself shortly after the task's own deadline.
	// 容器在任务自身期限稍后自行停止。
	start := map[string]any{"model": model, "turns": r.cfg.AgentMaxTurns, "timeout": (r.cfg.RequestTimeout + 30*time.Second).Milliseconds(), "prompt": input.prompt, "images": input.images, "effort": input.effort, "env": r.provider.cliEnv}
	if input.room != nil {
		start["turns"], start["collab"] = collabMaxTurns, input.room.start
	}
	if enc.Encode(start) != nil {
		return ErrProcess
	}
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 64<<10), 33<<20)
	var usage runtime.Usage
	// Drain CLI deltas while the HTTPS request is still in flight. The
	// runner serializes upstream calls. Join before reusing enc or usage.
	ctx, cancel := context.WithCancel(c.ctx)
	relay := *c
	relay.ctx = ctx
	var pending chan error
	// quiet is set while the CLI runs its own tools or a busy upstream is
	// waited for. Nothing is expected to arrive then, so the idle limit, which
	// is there for a container or an upstream that hangs, must not end the task.
	// quiet 在 CLI 运行自己的工具或等待繁忙上游期间置位。此时本就没有数据到达，而空闲时限
	// 针对的是卡住的容器或上游，不应结束任务。
	var quiet atomic.Bool
	go r.keepAwake(ctx, &quiet, c.touch)
	// rejected remembers an upstream refusal the CLI could not recover from
	// by compacting, so the task fails as a rejected request.
	// rejected 记录 CLI 未能靠压缩恢复的上游拒绝，使任务按请求被拒失败。
	var rejected error
	join := func() error {
		if pending == nil {
			return nil
		}
		err := <-pending
		pending = nil
		var rejection *upstreamRejection
		if errors.As(err, &rejection) {
			rejected = ErrRequest
			return nil
		}
		var failure *upstreamFailure
		if errors.As(err, &failure) {
			failure.spent = usage.TotalTokens > 0 || input.room != nil
		}
		if err == nil {
			rejected = nil
			if input.room != nil {
				return input.room.usage(usage)
			}
		}
		return err
	}
	defer func() {
		cancel()
		if pending != nil {
			abort()
			_ = join()
		}
	}()
	// Streamed text covers every main-agent message, intermediate ones
	// included; the result frame repeats only the last. Chat replays the same
	// text so the two modes never disagree.
	// 增量文本包含主 Agent 的每条消息（含中间轮次）；result 帧只重复最后一条。
	// 非流式回放同一份文本，两种模式的回复始终一致。
	var buffered strings.Builder
	calls, total, streamed := 0, 0, 0
	for scan.Scan() {
		c.touch()
		total += len(scan.Bytes())
		if total > agentMaxOutput {
			return ErrProtocol
		}
		var frame struct {
			Request map[string]json.RawMessage
			Result  json.RawMessage
			Text    string
			Action  json.RawMessage
			Failed  string
		}
		if json.Unmarshal(scan.Bytes(), &frame) != nil {
			return ErrProtocol
		}
		if frame.Text != "" {
			streamed += len(frame.Text)
			if calls == 0 || frame.Request != nil || frame.Result != nil || streamed > maxTextBytes {
				return ErrProtocol
			}
			if !input.live {
				buffered.WriteString(frame.Text)
				continue
			}
			if err := emit(runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: frame.Text}}); err != nil {
				return err
			}
			continue
		}
		if frame.Action != nil {
			if input.room == nil || calls == 0 {
				return ErrProtocol
			}
			if err := input.room.action(frame.Action); err != nil {
				return err
			}
			continue
		}
		if frame.Failed == "workspace_full" && input.room != nil {
			return errWorkspaceFull
		}
		if err := join(); err != nil {
			return err
		}
		if frame.Request != nil && frame.Result == nil {
			// Subagents and compaction add upstream calls beyond the main
			// agent's turns. The CLI's --max-turns and the call deadline
			// bound the task, so the relay does not count calls against a cap.
			// 子代理与压缩会在主 Agent 回合之外增加上游调用。任务由 CLI 的
			// --max-turns 与调用时限约束，中继不按次数截断。
			calls++
			pending = make(chan error, 1)
			// Once calls were paid for or a room's turn has begun, the task
			// cannot start over elsewhere, so it waits for a busy upstream.
			// 已有调用产生费用或协作回合已开始时，任务不能换处重来，因此等待繁忙的上游。
			var patient *atomic.Bool
			if usage.TotalTokens > 0 || input.room != nil {
				patient = &quiet
			}
			quiet.Store(false)
			go func(done chan error) {
				err := r.relayMessages(&relay, model, frame.Request, enc, &usage, patient)
				var rejection *upstreamRejection
				if err != nil && !errors.As(err, &rejection) {
					abort()
				}
				quiet.Store(true)
				done <- err
			}(pending)
			continue
		}
		result := object(frame.Result)
		if calls == 0 || frame.Request != nil || str(result, "type") != "result" {
			return ErrProtocol
		}
		if input.room != nil && str(result, "subtype") == "error_max_turns" {
			return nil
		}
		if str(result, "subtype") != "success" || string(result["is_error"]) == "true" {
			if rejected != nil {
				return rejected
			}
			return ErrTurn
		}
		if input.room != nil {
			return nil // its text was streamed, and may be empty 文本已流式发送，也可以为空
		}
		text := str(result, "result")
		if text == "" || len(text) > maxTextBytes || usage.TotalTokens == 0 {
			return ErrProtocol
		}
		switch {
		case streamed == 0:
			// No partial messages reached the runner; fall back to the result.
		case input.live:
			text = ""
		default:
			text = buffered.String()
		}
		if text != "" {
			if err := emit(runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: text}}); err != nil {
				return err
			}
		}
		return emit(runtime.ChatEvent{FinishReason: "stop", Usage: &usage})
	}
	cancel()
	if err := join(); err != nil {
		return err
	}
	if rejected != nil {
		return rejected
	}
	return ErrTurn
}

// keepAwake resets the idle limit for as long as quiet is set.
// keepAwake 在 quiet 置位期间持续重置空闲时限。
func (r *Runtime) keepAwake(ctx context.Context, quiet *atomic.Bool, touch func()) {
	for {
		tick, stop := r.deps.Clock.NewTimer(r.cfg.StreamIdleTimeout / 3)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-tick:
			if quiet.Load() {
				touch()
			}
		}
	}
}

const (
	// agentMaxOutput bounds a whole task's stdout, most of which is the
	// conversation, images included, sent again with every model call.
	// agentMaxOutput 限制整个任务的 stdout，其中大部分是每次模型调用都会重发的对话（含图片）。
	agentMaxOutput = 2 << 30

	// busyPatience bounds how long one call waits for a busy upstream. The CLI
	// gives up on a call after ten minutes.
	// busyPatience 限制单次调用等待繁忙上游的总时长。CLI 单次调用的期限是十分钟。
	busyPatience  = 5 * time.Minute
	busyFirstWait = 2 * time.Second
	busyMaxWait   = time.Minute
)

// postPatiently is postAgentMessages for a task that cannot start over: while
// the upstream is busy it asks again, after Retry-After or a growing pause. It
// gives up once the wait would pass busyPatience or the task's deadline, so
// the caller learns of the rate limit rather than of a timeout.
//
// postPatiently 是用于不能重来的任务的 postAgentMessages：上游繁忙时按 Retry-After 或
// 逐次加长的间隔重新请求。等待将超过 busyPatience 或任务期限时放弃，使调用方得知的是限流
// 而不是超时。
func (r *Runtime) postPatiently(c *call, model string, body map[string]json.RawMessage, quiet *atomic.Bool) (*http.Response, error) {
	r.prepareAgentMessages(body)
	var waited time.Duration
	for pause := busyFirstWait; ; pause = min(2*pause, busyMaxWait) {
		resp, err := r.postMessages(c.ctx, model, body, runtime.MessagesRequest{})
		var failure *upstreamFailure
		if !errors.As(err, &failure) || !failure.busy() {
			return resp, err
		}
		// Tasks refused together must not all come back together.
		// 同时被拒绝的任务不应同时重试。
		wait := max(failure.retryAfter, pause) + rand.N(pause/4)
		waited += wait
		if waited > busyPatience || !c.deadline.IsZero() && r.deps.Clock.Now().Add(wait).After(c.deadline) {
			return nil, err
		}
		if r.deps.Logger != nil {
			r.deps.Logger.Warn("Claude Code Agent upstream is busy, waiting / Claude Code Agent 上游繁忙，等待后重试",
				"runtime_id", r.cfg.ID, "status", failure.status, "wait", wait.Round(time.Millisecond))
		}
		quiet.Store(true)
		ready, stop := r.deps.Clock.NewTimer(wait)
		select {
		case <-c.ctx.Done():
			stop()
			return nil, context.Cause(c.ctx)
		case <-ready:
		}
		c.touch()
		quiet.Store(false)
	}
}

// relayMessages runs one upstream call of the container. A non-nil quiet lets
// it wait for a busy upstream, see postPatiently.
// relayMessages 执行容器的一次上游调用。quiet 非 nil 时可以等待繁忙的上游，见 postPatiently。
func (r *Runtime) relayMessages(c *call, model string, body map[string]json.RawMessage, enc *json.Encoder, total *runtime.Usage, quiet *atomic.Bool) error {
	var resp *http.Response
	var err error
	if quiet != nil {
		resp, err = r.postPatiently(c, model, body, quiet)
	} else {
		resp, err = r.postAgentMessages(c.ctx, model, body)
	}
	var rejection *upstreamRejection
	if errors.As(err, &rejection) {
		// The CLI may compact its conversation and retry. Nothing is metered.
		// CLI 可以压缩对话后重试。本次调用不计量。
		if enc.Encode(map[string]any{"status": rejection.status, "sse": false}) != nil {
			return ErrProcess
		}
		if len(rejection.body) > 0 {
			if _, err := (&agentResponse{enc: enc, touch: c.touch}).Write(rejection.body); err != nil {
				return err
			}
		}
		if enc.Encode(map[string]bool{"end": true}) != nil {
			return ErrProcess
		}
		return rejection
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sse := strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	if enc.Encode(map[string]any{"status": resp.StatusCode, "sse": sse}) != nil {
		return ErrProcess
	}
	// Meter at the HTTPS boundary. The workspace can execute code, so a
	// result event originating inside it cannot be authoritative for billing.
	stream := &agentResponse{enc: enc, touch: c.touch}
	reader := io.TeeReader(resp.Body, stream)
	if err := meterAgentResponse(reader, sse, total); err != nil {
		return err
	}
	if enc.Encode(map[string]bool{"end": true}) != nil {
		return ErrProcess
	}
	return nil
}

func meterAgentResponse(reader io.Reader, sse bool, total *runtime.Usage) error {
	usage, err := agentUsage(reader, sse)
	if err != nil {
		return err
	}
	if usage == nil {
		return ErrProtocol
	}
	total.PromptTokens += usage.PromptTokens
	total.CompletionTokens += usage.CompletionTokens
	total.TotalTokens += usage.TotalTokens
	for k, n := range usage.Details {
		total.AddDetail(k, n)
	}
	return nil
}

type agentResponse struct {
	enc   *json.Encoder
	touch func()
	size  int
}

func (s *agentResponse) Write(p []byte) (int, error) {
	s.size += len(p)
	if s.size > maxOutputBytes {
		return 0, ErrProtocol
	}
	s.touch()
	if err := s.enc.Encode(map[string][]byte{"data": p}); err != nil {
		return 0, ErrProcess
	}
	return len(p), nil
}

// Each message_delta carries cumulative counts for that call.
func agentUsage(r io.Reader, sse bool) (*runtime.Usage, error) {
	if !sse {
		var result struct{ Usage map[string]json.RawMessage }
		if json.NewDecoder(r).Decode(&result) != nil {
			return nil, ErrProtocol
		}
		return claudeUsage(result.Usage)
	}
	decoder := openai.NewSSEDecoder(r, 4<<20, 4<<20)
	counts := map[string]json.RawMessage{}
	for {
		_, data, err := decoder.Next()
		if err != nil {
			return nil, ErrProtocol
		}
		var event struct {
			Type    string
			Message struct{ Usage map[string]json.RawMessage }
			Usage   map[string]json.RawMessage
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			return nil, ErrProtocol
		}
		switch event.Type {
		case "message_start":
			for key, value := range event.Message.Usage {
				counts[key] = value
			}
		case "message_delta":
			for key, value := range event.Usage {
				counts[key] = value
			}
		case "message_stop":
			return claudeUsage(counts)
		case "error":
			return nil, ErrTurn
		}
	}
}

func (r *Runtime) postAgentMessages(ctx context.Context, model string, body map[string]json.RawMessage) (*http.Response, error) {
	r.prepareAgentMessages(body)
	return r.postMessages(ctx, model, body, runtime.MessagesRequest{})
}

func (r *Runtime) prepareAgentMessages(body map[string]json.RawMessage) {
	if r.provider.prepare != nil {
		r.provider.prepare(body)
	}
	if r.provider.afterReplay != nil {
		r.provider.afterReplay(body)
	}
}

func (r *Runtime) postMessages(ctx context.Context, model string, body map[string]json.RawMessage, protocol runtime.MessagesRequest) (*http.Response, error) {
	body["model"], _ = json.Marshal(model)
	data, err := json.Marshal(body)
	if err != nil || len(data) > 32<<20 {
		return nil, ErrProtocol
	}
	endpoint, err := url.JoinPath(r.cfg.BaseURL, "v1/messages")
	if err != nil {
		return nil, ErrRequest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, ErrRequest
	}
	req.Header.Set("Content-Type", "application/json")
	if protocol.APIVersion == "" {
		protocol.APIVersion = "2023-06-01"
	}
	req.Header.Set("anthropic-version", protocol.APIVersion)
	if protocol.BetaFeatures != "" {
		req.Header.Set("anthropic-beta", protocol.BetaFeatures)
	}
	for k, values := range protocol.Headers {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	client := *r.deps.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrTurn
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
			return nil, ErrAuthentication
		case rejectedStatus(resp.StatusCode):
			return nil, readRejection(resp, protocol.Native)
		}
		return nil, &upstreamFailure{status: resp.StatusCode, retryAfter: runtime.ParseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	return resp, nil
}
