package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// antigravitySettings overrides, for this run only (--settings is never
// saved), the user's permission settings: strict mode, and a deny rule over
// every action namespace the CLI documents, MCP included. agy still offers
// its tools to the model, so the parser aborts on the first tool step anyway.
//
// antigravitySettings 仅对本次运行（--settings 从不落盘）覆盖用户的权限设置：
// strict 模式，并对 CLI 文档列出的每个动作命名空间（包括 MCP）设置拒绝规则。
// agy 仍会把它的工具提供给模型，因此解析器一看到工具步骤就中止回合。
const antigravitySettings = `{"agentMode":"","toolPermission":"strict","allowNonWorkspaceAccess":false,` +
	`"permissions":{"allow":[],"ask":[],"deny":["command(*)","unsandboxed(*)","read_file(*)","write_file(*)","read_url(*)","execute_url(*)","mcp(*)"]}}`

// antigravityCleanupTimeout bounds forgetting one turn's conversation.
// antigravityCleanupTimeout 限制删除一次回合会话所用的时间。
const antigravityCleanupTimeout = 10 * time.Second

// conversationID admits the UUIDs agy names its conversations with, and
// nothing that could read as a flag or a path.
// conversationID 只接受 agy 用来命名会话的 UUID，任何可能被当作参数或路径的值
// 都不接受。
var conversationID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func init() {
	register(&cliSpec{
		Kind:        runtime.KindAntigravity,
		Label:       "Antigravity",
		Executables: []string{"agy"},
		HomeBin:     ".local/bin",
		PassEnv:     []string{"GEMINI_API_KEY"},
		SignIn:      []string{"please sign in", "not signed in", "sign-in failed", "sign in required", "authentication required"},
		// agy updates itself in place; concurrent turns must not see the
		// binary swapped under them. The name is read from agy 1.5.25.
		// agy 会就地自我更新；并发回合不应遇到二进制被中途替换。变量名取自 agy 1.5.25。
		Setup: func(_ string, env, _ []string) ([]string, error) {
			return setEnv(env, "AGY_CLI_DISABLE_AUTO_UPDATE", "1"), nil
		},
		Discover: antigravityDiscover,
		// agy model IDs carry the thinking level ("-low", "-high"); the
		// Antigravity app asks for the bare name with the level in the body.
		// agy 的模型 ID 带思考档位（"-low"、"-high"）；Antigravity 应用请求的是
		// 不带后缀的名字，档位放在请求体中。
		EffortVariants: true,
		// The prompt goes in as one stream-json user message on stdin: --print
		// only takes it from argv. --disable-slash-commands keeps a prompt that
		// starts with "/" from expanding into a command or skill.
		// 提示词作为一条 stream-json user 消息经 stdin 传入：--print 只能从 argv
		// 取提示词。--disable-slash-commands 让以 "/" 开头的提示词不会展开为命令或技能。
		Turn: func(_, _, prompt, model string) ([]string, []byte) {
			return []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands",
				"--settings", antigravitySettings, "--model", model}, antigravityInput(prompt)
		},
		Parser:    func() parser { return &antigravityParser{} },
		AfterTurn: antigravityForget,
	})
}

// antigravityInput renders the prompt as agy's stream-json user message.
// antigravityInput 把提示词渲染为 agy 的 stream-json user 消息。
func antigravityInput(prompt string) []byte {
	type block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	message := struct {
		Event   string `json:"event"`
		Message struct {
			Role    string  `json:"role"`
			Content []block `json:"content"`
		} `json:"message"`
	}{Event: "user"}
	message.Message.Role = "user"
	message.Message.Content = []block{{Type: "text", Text: prompt}}
	encoded, err := json.Marshal(message)
	if err != nil {
		return nil
	}
	return append(encoded, '\n')
}

// antigravityDiscover parses `agy models`, whose model lines are
// "<id>\t<label>"; the "Fetching available models..." banner has no tab. A
// signed-out CLI prints "Please sign in" and still exits zero.
//
// antigravityDiscover 解析 `agy models`，其模型行形如 "<id>\t<label>"；
// "Fetching available models..." 提示行不含制表符。未登录时 CLI 打印
// "Please sign in"，仍以零状态退出。
func antigravityDiscover(c *call) ([]string, error) {
	var ids []string
	total, signedOut := 0, false
	diag, err := c.run([]string{"models"}, nil, func(line []byte) (bool, error) {
		if total += len(line); total > maxListBytes {
			return false, ErrProtocol
		}
		signedOut = signedOut || c.signedOut(line)
		id, _, found := strings.Cut(ansi.ReplaceAllString(string(line), ""), "\t")
		if id = strings.TrimSpace(id); found && id != "" && len(ids) < maxRawModels {
			ids = append(ids, id)
		}
		return false, nil
	})
	if signedOut || ((errors.Is(err, errExit) || (err == nil && len(ids) == 0)) && c.signedOut(diag)) {
		return nil, ErrAuthentication
	}
	if errors.Is(err, errExit) {
		return nil, ErrRPC
	}
	return ids, err
}

// antigravityParser reads agy's stream-json: an init event, step_update events
// and one result event. Reply text arrives as text_delta on agent_response
// steps; agy prints no thinking text, only a thinking_tokens count. Any tool
// step aborts the turn, and only a SUCCESS result ends it. The conversation ID
// is remembered so the turn can be forgotten afterwards.
//
// antigravityParser 读取 agy 的 stream-json：一个 init 事件、若干 step_update
// 事件与一个 result 事件。回复文本以 agent_response 步骤上的 text_delta 到达；
// agy 不输出思考文本，只给出 thinking_tokens 计数。任何工具步骤都会中止回合，只有
// SUCCESS 的 result 才会结束回合。会话 ID 被记下，以便事后删除该回合。
type antigravityParser struct {
	round        *cliphase.Round
	structured   bool
	output       json.RawMessage
	failed       bool
	initialized  bool
	conversation string
	cleanupID    string
	emitted      bool
	usage        *runtime.Usage
	done         bool
}

// A turn writes one user event. Only its init can nominate a conversation
// for cleanup. Never let a step, result or child session change that target.
// 每次调用只写一条 user 事件。只允许 init 指定清理目标，步骤、结果和子会话都不能改写它。
func (p *antigravityParser) checkConversation(id string) error {
	if id == "" {
		return nil
	}
	if !conversationID.MatchString(id) || (p.conversation != "" && id != p.conversation) {
		return ErrProtocol
	}
	p.conversation = id
	return nil
}

func (p *antigravityParser) line(event []byte, out sink) (bool, error) {
	if p.failed {
		return false, nil
	}
	if p.done {
		return false, ErrProtocol
	}
	obj := object(event)
	switch str(obj, "event") {
	case "init":
		if p.initialized || p.conversation != "" {
			return false, ErrProtocol
		}
		p.initialized = true
		if p.round != nil {
			p.round.Mark(cliphase.CLIReady)
		}
		init := object(obj["init"])
		id, nested := str(obj, "conversation_id"), str(init, "conversation_id")
		if id == "" {
			id = nested
		}
		if (nested != "" && nested != id) || p.checkConversation(id) != nil {
			return false, ErrProtocol
		}
		p.cleanupID = id
		if lookup(init, "permission_mode") != nil && str(init, "permission_mode") != "strict" {
			return false, ErrProtocol
		}
		return false, nil
	case "step_update":
		step := object(obj["step_update"])
		if err := p.checkConversation(str(step, "conversation_id")); err != nil {
			return false, err
		}
		kind := str(step, "step_type")
		if kind == "tool" || kind == "subagent" || lookup(step, "tool_name", "tool_info", "subagent_info") != nil {
			return false, ErrUnexpectedTool
		}
		if kind != "agent_response" {
			return false, nil // user_input echo and future step types / user_input 回显及未来新增步骤类型
		}
		if str(step, "state") == "ERROR" {
			p.failed = true
			return false, nil // agy reports the structured failure on stderr before exiting
		}
		if p.structured {
			return false, nil
		}
		s := str(step, "text_delta")
		p.emitted = p.emitted || s != ""
		return false, out.text(s)
	case "result":
		result := object(obj["result"])
		if err := p.checkConversation(str(result, "conversation_id")); err != nil {
			return false, err
		}
		if str(result, "status") != "SUCCESS" {
			p.failed = true
			return false, nil
		}
		if p.structured {
			p.output = result["structured_output"]
		} else if !p.emitted {
			if err := out.text(str(result, "response")); err != nil {
				return false, err
			}
		}
		// input_tokens excludes cache reads, and output_tokens already
		// includes thinking_tokens.
		// input_tokens 不含缓存读取，output_tokens 已包含 thinking_tokens。
		var err error
		p.round.Tokens(result["usage"], "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens")
		p.usage, err = usageWithDetails(object(result["usage"]),
			[][]string{{"input_tokens"}, {"cache_read_tokens"}, {"cache_write_tokens"}},
			[]string{"", pricing.MeterCacheRead, pricing.MeterCacheWrite},
			[][]string{{"output_tokens"}})
		// Not done yet: the process is left to exit by itself so its
		// conversation is fully written before it is forgotten.
		// 这里还不算结束：让进程自行退出，使其会话在被删除之前已完整写入。
		p.done = err == nil
		return false, err
	case "error":
		p.failed = true
	}
	return false, nil
}

func (p *antigravityParser) finish() (*runtime.Usage, error) {
	if p.failed {
		return nil, ErrTurn
	}
	if !p.done {
		return nil, ErrProtocol
	}
	return p.usage, nil
}

var errAntigravityQuota = errors.New("cliagent: Antigravity account rate limited")

// antigravityFailure reads only agy's structured stderr error. A model
// reply, an error message quoted inside JSON, and other failures are not quota.
func antigravityFailure(stderr []byte) error {
	for line := range bytes.SplitSeq(stderr, []byte{'\n'}) {
		raw, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("AGY_ERROR:"))
		if !ok {
			continue
		}
		var failure struct {
			Status     string `json:"status"`
			HTTPStatus int    `json:"http_status"`
		}
		if json.Unmarshal(raw, &failure) != nil {
			continue
		}
		switch failure.HTTPStatus {
		case 429:
			return errAntigravityQuota
		case 401, 403:
			return ErrAuthentication
		case 400, 422:
			return ErrRequest
		case 413:
			return cliprocess.ErrRequestTooLarge
		case 503, 529:
			return cliprocess.ErrOverloaded
		case 504:
			return context.DeadlineExceeded
		case 0:
			switch strings.ToUpper(failure.Status) {
			case "RESOURCE_EXHAUSTED":
				return errAntigravityQuota
			case "PERMISSION_DENIED", "UNAUTHENTICATED":
				return ErrAuthentication
			case "INVALID_ARGUMENT":
				return ErrRequest
			case "UNAVAILABLE":
				return cliprocess.ErrOverloaded
			case "DEADLINE_EXCEEDED":
				return context.DeadlineExceeded
			}
		}
	}
	return nil
}

// antigravityForget deletes the conversation agy saved for this turn — its
// conversation database through `agy conversations clean`, and the transcript
// directory under brain/ that the command leaves behind — so prompts served
// for the Gateway do not pile up under the operator's HOME. It is best effort:
// a failure leaves the files where agy put them.
//
// antigravityForget 删除 agy 为本回合保存的会话——经 `agy conversations clean`
// 删除会话数据库，并删除该命令遗留的 brain/ 下的转录目录——使为 Gateway 服务的
// 提示词不会堆积在运维账户的 HOME 下。尽力而为：失败时文件保留在 agy 写入的位置。
func antigravityForget(c *call, p parser) {
	ap, ok := p.(*antigravityParser)
	if !ok || ap.cleanupID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), antigravityCleanupTimeout)
	defer cancel()
	cleanup := *c
	cleanup.ctx, cleanup.touch, cleanup.round = ctx, nil, nil
	_, _ = cleanup.run([]string{"conversations", "clean", "--yes", ap.cleanupID}, nil, func([]byte) (bool, error) { return false, nil })
	if home := envValue(c.env, "HOME"); home != "" {
		_ = os.RemoveAll(filepath.Join(home, ".gemini", "antigravity-cli", "brain", ap.cleanupID))
	}
}
