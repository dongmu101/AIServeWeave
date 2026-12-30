package cliagent

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

var (
	//go:embed collab.cjs
	collabRunner string
	//go:embed collab_mcp.cjs
	collabTools string
)

// agentRunOperation names a room's turn in errors.
// agentRunOperation 是协作回合在错误中的操作名。
const agentRunOperation = "agent_run"

// errWorkspaceFull means a turn was stopped because its workspace outgrew the
// configured size.
// errWorkspaceFull 表示回合因工作区超过配置的大小而被停止。
var errWorkspaceFull = errors.New("cliagent: the workspace is full")

const (
	// collabMaxTurn bounds one turn whatever deadline the Gateway sends.
	// collabMaxTurn 限制单个回合的时长，不论 Gateway 给出的期限是多少。
	collabMaxTurn = 30 * time.Minute
	// collabMaxTurns bounds the model calls of one turn's main agent. A turn
	// that reaches it ends normally and the member continues in its next one.
	// collabMaxTurns 限制一个回合中主 Agent 的模型调用次数。达到后回合正常结束，成员在
	// 下一回合继续。
	collabMaxTurns = 200
	// collabMaxOutput bounds a whole turn's stdout, most of which is the
	// conversation sent again with every model call.
	// collabMaxOutput 限制整个回合的 stdout，其中大部分是每次模型调用都会重发的对话。
	collabMaxOutput = 2 << 30
	collabFileLimit = 2 * time.Minute

	// Every volume and container of a room carries these labels, and only
	// those carrying them are ever removed.
	// 房间的每个卷与容器都带有这些标签，也只会删除带有它们的卷与容器。
	collabLabel     = "ai.aiserveweave.collab"
	collabRoomLabel = "ai.aiserveweave.collab.room"
)

var _ runtime.AgentRunner = (*Runtime)(nil)

// roomTurn is what agentExchange needs for a turn of a collaboration room.
// roomTurn 是 agentExchange 运行协作房间回合所需的内容。
type roomTurn struct {
	start     map[string]any
	container string
	args      []string
	usage     func(runtime.Usage) error
	action    func(json.RawMessage) error
}

// workspaceName is the volume of one member. It is derived, never received,
// so a request cannot name another volume.
//
// workspaceName 是一个成员的卷名。它由推导得出而从不接收，因此请求无法指明别的卷。
func workspaceName(room, member string) string {
	sum := sha256.Sum256([]byte(room + "\x00" + member))
	return "aisw-collab-" + hex.EncodeToString(sum[:16])
}

// roomArgs is sandboxArgs with the member's volume at the one fixed path.
// roomArgs 是把成员的卷挂在唯一固定路径上的 sandboxArgs。
func roomArgs(name, volume, room string) []string {
	return append(sandboxArgs(name), "--label", collabLabel+"=1", "--label", collabRoomLabel+"="+room,
		"--mount", "type=volume,src="+volume+",dst=/workspace")
}

// notStarted reports a refusal that certainly ran nothing, so the Gateway may
// try the same turn again.
//
// notStarted 报告一次必然没有运行任何内容的拒绝，因此 Gateway 可以再次尝试同一回合。
func (r *Runtime) notStarted(operation, message string, cause error) error {
	return &runtime.RuntimeError{Code: runtime.ErrorBackpressure, RuntimeID: r.cfg.ID, Kind: r.spec.Kind, Operation: operation, Message: message, Cause: cause}
}

func (r *Runtime) collabEnabled(operation string) error {
	if !r.cfg.AgentCollab {
		return &runtime.RuntimeError{Code: runtime.ErrorCapability, RuntimeID: r.cfg.ID, Kind: r.spec.Kind, Operation: operation,
			Message: "collaboration is not enabled on this node", Cause: runtime.ErrCapabilityUnsupported}
	}
	return nil
}

// withDocker runs fn with the docker CLI under timeout.
// withDocker 在 timeout 内以 docker CLI 运行 fn。
func (r *Runtime) withDocker(parent context.Context, timeout time.Duration, fn func(c *call) error) error {
	ctx, finish, touch, err := r.operation(parent, timeout, 0)
	if err != nil {
		return err
	}
	defer finish()
	err = withHome(r.spec, r.executable, r.env, func(c *call) error {
		c.ctx, c.touch = ctx, touch
		return fn(c)
	})
	if cause := context.Cause(ctx); err != nil && cause != nil {
		return cause
	}
	return err
}

// ensureWorkspace creates the member's volume unless it exists, within the
// node's limit.
//
// ensureWorkspace 在成员的卷不存在时创建它，受节点上限约束。
func (r *Runtime) ensureWorkspace(c *call, room, volume string) error {
	volumes, err := docker(c, "volume", "ls", "--quiet", "--filter", "label="+collabLabel)
	if err != nil {
		return err
	}
	if slices.Contains(volumes, volume) {
		return nil
	}
	if len(volumes) >= r.cfg.AgentMaxWorkspaces {
		return errWorkspaceLimit
	}
	_, err = docker(c, "volume", "create", "--label", collabLabel+"=1", "--label", collabRoomLabel+"="+room, volume)
	return err
}

var errWorkspaceLimit = errors.New("cliagent: this node keeps as many workspaces as it is allowed to")

// hold reserves volume for one turn and reports whether it was free.
// hold 为一个回合占用 volume，并报告它此前是否空闲。
func (r *Runtime) hold(volume string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy[volume] {
		return false
	}
	if r.busy == nil {
		r.busy = map[string]bool{}
	}
	r.busy[volume] = true
	return true
}

func (r *Runtime) letGo(volume string) {
	r.mu.Lock()
	delete(r.busy, volume)
	r.mu.Unlock()
}

// RunAgent implements runtime.AgentRunner. Everything that can refuse the turn
// is done before it returns; once it returns a stream the turn has begun.
//
// RunAgent 实现 runtime.AgentRunner。一切可能拒绝回合的检查都在返回之前完成；一旦返回流，
// 回合即已开始。
func (r *Runtime) RunAgent(parent context.Context, req runtime.AgentRunRequest) (runtime.Stream[runtime.AgentEvent], error) {
	const operation = agentRunOperation
	if err := r.collabEnabled(operation); err != nil {
		return nil, err
	}
	if !r.knownModel(req.Model) {
		return nil, r.wrap(operation, ErrRequest)
	}
	model, volume := r.cliModel(req.Model, nil), workspaceName(req.RoomID, req.Member)
	timeout := collabMaxTurn
	if deadline, ok := parent.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if !r.hold(volume) {
		return nil, r.notStarted(operation, "the member's previous turn is still ending", nil)
	}
	container := volume
	err := r.withDocker(parent, 30*time.Second, func(c *call) error {
		if err := r.ensureWorkspace(c, req.RoomID, volume); err != nil {
			return err
		}
		// Nothing in this process holds the volume, so a container of that
		// name is one an earlier Agent process left behind.
		// 本进程没有占用这个卷，因此同名容器是此前的 Agent 进程遗留下来的。
		cleanupSandbox(c, container)
		return nil
	})
	if err != nil {
		r.letGo(volume)
		if errors.Is(err, errWorkspaceLimit) {
			return nil, r.notStarted(operation, "this node keeps as many collaboration workspaces as it is allowed to", err)
		}
		return nil, r.notStarted(operation, "the member's workspace could not be prepared", err)
	}
	stream, err := startCLIStreamFor(r, parent, operation, model, timeout, 0, func(ctx context.Context, touch func(), s *chatStream[runtime.AgentEvent]) error {
		defer r.letGo(volume)
		emit := func(e runtime.AgentEvent) error {
			if !s.SendContext(ctx, e) {
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				return errConsumerGone
			}
			return nil
		}
		actions := 0
		var last int
		room := &roomTurn{
			container: container,
			args:      append(roomArgs(container, volume, req.RoomID), "--interactive", "--entrypoint=node", r.cfg.AgentImage, "-e", collabRunner+"\n"+agentRunner),
			start: map[string]any{"member": req.Member, "system": req.System, "members": req.Members, "tasks": append([]int{}, req.Tasks...), "code": req.Code,
				"limit": int64(r.cfg.AgentWorkspaceMB) << 20, "timeout": timeout.Milliseconds(), "seed": collabTools},
			usage: func(u runtime.Usage) error {
				if u.TotalTokens == last {
					return nil
				}
				last = u.TotalTokens
				return emit(runtime.AgentEvent{Usage: cloneUsage(u)})
			},
			action: func(raw json.RawMessage) error {
				var a collab.Action
				if actions++; actions > collab.MaxActionsPerTurn || json.Unmarshal(raw, &a) != nil || a.Validate() != nil {
					return ErrProtocol
				}
				return emit(runtime.AgentEvent{Action: &a})
			},
		}
		err := withHome(r.spec, r.executable, r.env, func(c *call) error {
			c.ctx, c.touch = ctx, touch
			return r.runAgent(c, model, agentInput{prompt: req.Prompt, live: true, room: room}, func(e runtime.ChatEvent) error {
				if e.Delta.Content == "" {
					return nil
				}
				return emit(runtime.AgentEvent{Text: e.Delta.Content})
			})
		})
		if err != nil {
			return err
		}
		return emit(runtime.AgentEvent{Done: true})
	})
	if err != nil {
		r.letGo(volume)
		return nil, err
	}
	return stream, nil
}

func cloneUsage(u runtime.Usage) *runtime.Usage {
	details := make(map[string]int64, len(u.Details))
	for k, n := range u.Details {
		details[k] = n
	}
	if u.Details = details; len(details) == 0 {
		u.Details = nil
	}
	return &u
}

// putScript writes stdin to the inbox under a name given as an argument. The
// file appears only once its size and hash are right.
//
// putScript 把 stdin 写入收件目录，文件名由参数给出。只有大小与哈希都正确时文件才会出现。
const putScript = `const fs=require('node:fs'),crypto=require('node:crypto')
const [name,size,sha]=process.argv.slice(1),dir='/workspace/inbox/',tmp=dir+'.'+process.pid
fs.mkdirSync(dir,{recursive:true})
const out=fs.createWriteStream(tmp),hash=crypto.createHash('sha256');let n=0
const bad=()=>{fs.rmSync(tmp,{force:true});process.exit(3)}
process.stdin.on('data',b=>{n+=b.length;hash.update(b);if(n>Number(size))bad()})
process.stdin.pipe(out).on('error',bad).on('finish',()=>{if(n!==Number(size)||(sha&&hash.digest('hex')!==sha))bad();fs.renameSync(tmp,dir+name)})`

const openScript = `require('node:fs').createReadStream('/workspace/.collab/outbox/'+process.argv[1]).on('error',()=>process.exit(3)).pipe(process.stdout)`

// PutAgentFile implements runtime.AgentRunner. The bytes are written by a
// container with the same limits as a turn, never by this process.
//
// PutAgentFile 实现 runtime.AgentRunner。字节由与回合同等限制的容器写入，从不由本进程写入。
func (r *Runtime) PutAgentFile(ctx context.Context, ref runtime.AgentFileRef, body io.Reader) error {
	const operation = "agent_file_put"
	if err := r.collabEnabled(operation); err != nil {
		return err
	}
	volume, name := workspaceName(ref.RoomID, ref.Member), "aisw-collab-put-"+randomHex()
	err := r.withDocker(ctx, collabFileLimit, func(c *call) error {
		if err := r.ensureWorkspace(c, ref.RoomID, volume); err != nil {
			return err
		}
		args := append(roomArgs(name, volume, ref.RoomID), "--interactive", "--entrypoint=node", r.cfg.AgentImage, "-e", putScript, "--",
			ref.Name, strconv.FormatInt(ref.Size, 10), ref.SHA256)
		cmd := exec.CommandContext(c.ctx, c.exe, args...)
		cmd.Dir, cmd.Env, cmd.WaitDelay, cmd.Stdin = c.dir, c.env, 2*time.Second, body
		if cliprocess.Configure(cmd) != nil {
			return ErrProcess
		}
		if err := cmd.Run(); err != nil {
			cleanupSandbox(c, name)
			return ErrProcess
		}
		return nil
	})
	if errors.Is(err, errWorkspaceLimit) {
		return r.notStarted(operation, "this node keeps as many collaboration workspaces as it is allowed to", err)
	}
	return r.wrap(operation, err)
}

// OpenAgentFile implements runtime.AgentRunner. The caller checks the hash:
// the file was described by the sandbox and is served by it.
//
// OpenAgentFile 实现 runtime.AgentRunner。哈希由调用方检查：文件由沙箱描述，也由沙箱提供。
func (r *Runtime) OpenAgentFile(parent context.Context, ref runtime.AgentFileRef) (runtime.Artifact, error) {
	const operation = "agent_file_open"
	if err := r.collabEnabled(operation); err != nil {
		return runtime.Artifact{}, err
	}
	volume, name := workspaceName(ref.RoomID, ref.Member), "aisw-collab-get-"+randomHex()
	ctx, finish, touch, err := r.operation(parent, collabFileLimit, 0)
	if err != nil {
		return runtime.Artifact{}, err
	}
	read, write := io.Pipe()
	go func() {
		defer finish()
		err := withHome(r.spec, r.executable, r.env, func(c *call) error {
			c.ctx, c.touch = ctx, touch
			args := append(roomArgs(name, volume, ref.RoomID), "--entrypoint=node", r.cfg.AgentImage, "-e", openScript, "--", ref.Name)
			cmd := exec.CommandContext(c.ctx, c.exe, args...)
			cmd.Dir, cmd.Env, cmd.WaitDelay = c.dir, c.env, 2*time.Second
			cmd.Stdout = &cappedWriter{w: write, left: collab.MaxFileBytes}
			if cliprocess.Configure(cmd) != nil {
				return ErrProcess
			}
			if err := cmd.Run(); err != nil {
				cleanupSandbox(c, name)
				return ErrProcess
			}
			return nil
		})
		_ = write.CloseWithError(r.wrap(operation, err)) // nil closes with EOF
	}()
	return runtime.Artifact{ContentType: "application/octet-stream", Size: -1, Body: read}, nil
}

type cappedWriter struct {
	w    io.Writer
	left int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.left -= len(p); c.left < 0 {
		return 0, ErrProtocol
	}
	return c.w.Write(p)
}

// DeleteAgentWorkspaces implements runtime.AgentRunner. It works with
// collaboration switched off as well, so a node can still be cleaned up.
//
// DeleteAgentWorkspaces 实现 runtime.AgentRunner。协作关闭时同样可用，使节点仍能被清理。
func (r *Runtime) DeleteAgentWorkspaces(ctx context.Context, roomID string) error {
	if r.cfg.AgentMode != runtime.AgentModeDocker || roomID == "" || strings.ContainsAny(roomID, " \t\r\n,") {
		return r.wrap("agent_workspace_delete", errUnsupported)
	}
	return r.wrap("agent_workspace_delete", r.withDocker(ctx, time.Minute, func(c *call) error {
		filter := []string{"--quiet", "--filter", "label=" + collabLabel, "--filter", "label=" + collabRoomLabel + "=" + roomID}
		containers, err := docker(c, append([]string{"ps", "--all"}, filter...)...)
		if err != nil {
			return err
		}
		if len(containers) > 0 {
			if _, err := docker(c, append([]string{"rm", "--force"}, containers...)...); err != nil {
				return err
			}
		}
		volumes, err := docker(c, append([]string{"volume", "ls"}, filter...)...)
		if err != nil || len(volumes) == 0 {
			return err
		}
		_, err = docker(c, append([]string{"volume", "rm"}, volumes...)...)
		return err
	}))
}
