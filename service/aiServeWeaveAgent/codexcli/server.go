package codexcli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// withServer owns one isolated process and reaps its whole process group;
// phases, when not nil, times the process and its protocol replies.
// withServer 管理一个隔离进程，并在每条退出路径回收整个进程组；phases 不为 nil 时为进程及其
// 协议应答计时。
func withServer(ctx context.Context, executable string, env []string, phases *cliphase.Timeline, run func(*protocol, string) error) error {
	return startServer(ctx, executable, env, false, false, phases, run)
}

// withReadServer is withServer for a process that never runs inference: a
// catalogue, account or quota read. After it succeeds, its state index may
// become the account's next seed (see promoteSeed); an inference process's
// never does, because it holds that request's threads.
//
// withReadServer 是用于从不执行推理的进程（目录、账户或额度读取）的 withServer。它成功
// 结束后，其状态索引可以成为该账户的下一个种子（见 promoteSeed）；推理进程的索引从不
// 提升，因为其中有该请求的会话。
func withReadServer(ctx context.Context, executable string, env []string, run func(*protocol, string) error) error {
	return startServer(ctx, executable, env, false, true, nil, run)
}

// withServerMode is withServer with image generation optionally enabled for
// this one process; chat processes never get the image tool.
// withServerMode 与 withServer 相同，但可只为这一个进程开启图像生成；聊天进程
// 永远拿不到生图工具。
func withServerMode(ctx context.Context, executable string, env []string, image bool, run func(*protocol, string) error) error {
	return startServer(ctx, executable, env, image, false, nil, run)
}

// startServer runs one isolated app-server whose working directory and
// sqlite_home are a fresh private directory, seeded with the account's state
// index (see restoreSeed) so app-server does not index the whole sessions
// directory again. promote offers the index to promoteSeed once the process
// has exited after run succeeded.
//
// startServer 运行一个隔离的 app-server，其工作目录与 sqlite_home 是新建的私有目录，
// 并预置该账户的状态索引（见 restoreSeed），使 app-server 不必再为整个 sessions 目录
// 建索引。promote 表示 run 成功且进程退出后，把索引交给 promoteSeed。
func startServer(ctx context.Context, executable string, env []string, image, promote bool, phases *cliphase.Timeline, run func(*protocol, string) error) error {
	server, err := launchServer(ctx, executable, env, image, phases)
	if err != nil {
		return err
	}
	defer os.RemoveAll(server.dir)
	defer server.close(nil)
	err = server.close(run(server.p, server.dir))
	if err == nil && promote && server.seeds != "" {
		promoteSeed(server.seeds, server.dir, time.Now())
	}
	return err
}

type serverProcess struct {
	p          *protocol
	dir, seeds string
	stop       func(error) error
}

func (s *serverProcess) close(err error) error {
	if s.stop == nil {
		return err
	}
	err = s.stop(err)
	s.stop = nil
	return err
}

func launchServer(ctx context.Context, executable string, env []string, image bool, phases *cliphase.Timeline) (_ *serverProcess, err error) {
	path, err := exec.LookPath(executable)
	if err != nil {
		return nil, ErrProcess
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, ErrProcess
	}
	dir, err := os.MkdirTemp("", "aisw-codex-runtime-")
	if err != nil {
		return nil, ErrProcess
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	seeds := seedRoot(env)
	if seeds != "" {
		restoreSeed(seeds, dir)
	}
	stderr := &cliprocess.StderrTail{}
	cmd := exec.CommandContext(ctx, path, serverArgs(dir, image)...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, stderr
	cmd.WaitDelay = processStopGrace
	kill, err := cliprocess.ConfigureGraceful(cmd, processStopGrace)
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, ErrProcess
	}
	defer func() {
		if err != nil {
			_ = in.Close()
		}
	}()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrProcess
	}
	defer func() {
		if err != nil {
			_ = out.Close()
		}
	}()
	if err := cliprocess.Start(cmd); err != nil {
		return nil, ErrProcess
	}
	phases.Mark(cliphase.ProcessStarted)
	p := &protocol{scanner: bufio.NewScanner(out), output: in, image: image, phases: phases}
	limit := maxFrameBytes
	if image {
		limit = maxImageFrameBytes
	}
	p.scanner.Buffer(make([]byte, 4096), limit+1)
	return &serverProcess{p: p, dir: dir, seeds: seeds, stop: func(cause error) error {
		if ctx.Err() == nil {
			_ = kill()
		}
		_ = in.Close()
		_ = out.Close()
		_ = cmd.Wait()
		p.phases.Exited(cmd.ProcessState)
		_ = kill()
		if cause != nil && ctx.Err() == nil {
			if cause == errStreamClosed && cmd.ProcessState != nil {
				p.exitCode = cmd.ProcessState.ExitCode()
			}
			return withStderr(cause, stderr)
		}
		return cause
	}}, nil
}

// processStopGrace is how long a canceled app-server has to handle SIGTERM
// before its process group is killed; codex-cli 0.169.0 exits about 0.08 s
// after SIGTERM, so this rarely runs out. It lets a process canceled while
// refreshing its login save the new token instead of losing it.
// processStopGrace 是被取消的 app-server 在进程组被杀之前处理 SIGTERM 的时间；codex-cli
// 0.169.0 收到 SIGTERM 后约 0.08 秒退出，因此很少用完。它让在刷新登录时被取消的进程能保存
// 新令牌，而不是将其丢失。
const processStopGrace = 2 * time.Second

// stderrNote attaches the fixed category of a failed app-server's standard
// error (see cliprocess.StderrTail) to its failure; the text never leaves
// the Agent.
// stderrNote 把失败 app-server 标准错误的固定分类（见 cliprocess.StderrTail）附加到其失败上；
// 文本从不离开 Agent。
type stderrNote struct {
	error
	category string
}

func (n *stderrNote) Unwrap() error { return n.error }

func withStderr(err error, stderr *cliprocess.StderrTail) error {
	if category := stderr.Category(); category != "" {
		return &stderrNote{error: err, category: category}
	}
	return err
}

func initializeServer(p *protocol) error {
	if err := p.request(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "aisw-codex-runtime", "version": "0.1.0"}, "capabilities": map[string]bool{"experimentalApi": true}}, new(map[string]any)); err != nil {
		return err
	}
	p.pending = "initialized"
	if err := p.write(map[string]string{"method": "initialized"}); err != nil {
		return err
	}
	var result struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if err := p.request(2, "account/read", map[string]bool{"refreshToken": false}, &result); err != nil {
		return err
	}
	if result.Account == nil || result.Account.Type != "chatgpt" {
		return ErrAuthentication
	}
	return nil
}

// configReadID is the JSON-RPC id of the config/read request sent before
// every thread/start; no other request in those processes uses it.
// configReadID 是每次 thread/start 前发送的 config/read 请求的 JSON-RPC id，
// 这些进程中的其他请求不使用它。
const configReadID = 7

// disableHostMCP turns off every MCP server app-server would start for a
// thread in dir, by setting enabled=false on each in the thread's config.
// An empty table (-c mcp_servers={} or a thread config {"mcp_servers":{}})
// is merged into the host's config.toml and removes nothing: on codex-cli
// 0.179.0 the host's servers were still spawned for every request and health
// check, and a required one that never answered failed thread/start after
// 30 s. config/read reports the merged system, user, profile and project
// layers for dir, so servers from any of them are covered. A failed read
// fails the request rather than starting host servers.
//
// disableHostMCP 关闭 app-server 会为 dir 中线程启动的全部 MCP 服务：在线程配置里把每个
// 服务设为 enabled=false。空表（-c mcp_servers={} 或线程配置 {"mcp_servers":{}}）会与宿主
// config.toml 合并，什么也删不掉：codex-cli 0.179.0 上宿主服务仍会在每次请求和健康检查时
// 启动，一个不应答的 required 服务会让 thread/start 在 30 秒后失败。config/read 报告 dir
// 合并后的系统、用户、profile 与项目各层，因此任一层的服务都被覆盖。读取失败时请求失败，
// 而不是启动宿主服务。
func disableHostMCP(p *protocol, dir string, params map[string]any) error {
	var result struct {
		Config *struct {
			MCPServers map[string]json.RawMessage `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := p.request(configReadID, "config/read", map[string]any{"cwd": dir, "includeLayers": false}, &result); err != nil {
		return err
	}
	if result.Config == nil {
		return ErrProtocol
	}
	if len(result.Config.MCPServers) == 0 {
		return nil
	}
	off := make(map[string]any, len(result.Config.MCPServers))
	for name := range result.Config.MCPServers {
		off[name] = map[string]bool{"enabled": false}
	}
	params["config"] = map[string]any{"mcp_servers": off}
	return nil
}
