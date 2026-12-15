//go:build linux || darwin || windows

// Package cliterminal runs a local interactive CLI in a private PTY.
// It has no Gateway transport, inference API, or persistent transcript.
// cliterminal 提供独立的本机交互终端，不接入推理隧道，不保存转录。
package cliterminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"charm.land/cvt"
	"github.com/charmbracelet/x/xpty"

	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// Screen is a consistent view of the visible VT grid. Coordinates start at zero.
// Screen 是当前可见终端的快照。光标坐标从 0 开始。
type Screen struct {
	Text                    string
	Columns, Rows           int
	CursorX, CursorY        int
	Alternate, CursorHidden bool
}

// Session owns one child and its terminal. Wait includes the last screen update.
// Session 拥有一个子进程和终端，Wait 返回时最后一次屏幕更新已完成。
type Session struct {
	pty      xpty.Pty
	vt       *cvt.Emulator
	screenMu sync.Mutex
	writeMu  sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	changed  chan struct{}
	err      error
}

func program(kind string) (string, error) {
	switch kind {
	case "claude", "codex":
		return kind, nil
	case "antigravity":
		return "agy", nil
	default:
		return "", errors.New("expected claude, codex or antigravity")
	}
}

func validSize(cols, rows int) bool {
	// Bound both main and alternate grids before allocating any cells.
	return cols > 0 && rows > 0 && cols <= 1024 && rows <= 512 && cols*rows <= 128*1024
}

// Start uses the local operator's PATH, working directory and, for Claude, a filtered environment.
// With no attached terminal CVT answers terminal queries on the child's PTY.
// Start 使用当前操作者的 PATH、工作目录，Claude 仅继承筛选过的环境变量。没有外部终端时由 VT 应答终端查询。
func Start(ctx context.Context, kind string, cols, rows int) (*Session, error) {
	return start(ctx, kind, cols, rows, nil)
}

func start(ctx context.Context, kind string, cols, rows int, attached *os.File) (*Session, error) {
	name, err := program(kind)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validSize(cols, rows) {
		return nil, fmt.Errorf("invalid terminal size %dx%d", cols, rows)
	}
	// Cancellation is coordinated with Wait below on both Unix and ConPTY.
	cmd := exec.CommandContext(context.Background(), name)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	cmd.Env = os.Environ()
	if name == "claude" {
		cmd.Env = cliprocess.ClaudeTerminalEnv(cmd.Env)
		cmd.Args = append(cmd.Args, "--settings", `{"spinnerTipsEnabled":false}`)
	}
	pt, err := xpty.NewPty(cols, rows)
	if err != nil {
		return nil, fmt.Errorf("open PTY: %w", err)
	}
	child, err := startChild(pt, cmd)
	if err != nil {
		_ = pt.Close()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{pty: child, vt: cvt.NewEmulator(cols, rows), cancel: cancel, done: make(chan struct{}), changed: make(chan struct{}, 1)}
	s.vt.SetScrollbackSize(1)
	go s.run(ctx, cmd, attached)
	return s, nil
}

// CVT writes replies to an unbuffered pipe. Drain it even when a physical
// terminal is already answering the queries or the child has closed its input.
// VT 的应答管道没有缓冲。真实终端已应答或子进程不再接受输入时仍需读完。
func (s *Session) run(ctx context.Context, cmd *exec.Cmd, attached *os.File) {
	defer close(s.done)
	defer s.cancel()
	repliesDone := make(chan struct{})
	go func() {
		defer close(repliesDone)
		if attached == nil {
			_, _ = io.Copy(s, s.vt)
		}
		_, _ = io.Copy(io.Discard, s.vt)
	}()

	stop := sync.OnceFunc(func() { _ = cmd.Cancel() })
	afterCancel := context.AfterFunc(ctx, stop)
	output := make(chan error, 1)
	go func() {
		err := s.readOutput(attached)
		if err != nil {
			stop()
		}
		output <- err
	}()
	exitErr := xpty.WaitProcess(context.Background(), cmd)
	afterCancel()
	// Reap descendants holding the slave before draining the final output.
	// 先回收仍持有从端的子进程，再读完最后一批输出。
	stop()
	outputErr := finishOutput(s.pty, output)
	switch {
	case ctx.Err() != nil:
		s.err = ctx.Err()
	case outputErr != nil:
		s.err = outputErr
	default:
		s.err = exitErr
	}
	_ = s.vt.Close()
	<-repliesDone
}

func (s *Session) readOutput(attached *os.File) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.screenMu.Lock()
			_, writeErr := s.vt.Write(buf[:n])
			s.screenMu.Unlock()
			if writeErr != nil {
				return writeErr
			}
			s.notify()
			if attached != nil {
				if _, err := attached.Write(buf[:n]); err != nil {
					return err
				}
			}
		}
		if err != nil {
			if endOfPTY(err) {
				return nil
			}
			return err
		}
	}
}

func (s *Session) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Changed coalesces redraws. Read Snapshot after a notification and Done for exit.
// Changed 合并连续重绘，收到通知后读取 Snapshot，退出由 Done 通知。
func (s *Session) Changed() <-chan struct{} { return s.changed }
func (s *Session) Done() <-chan struct{}    { return s.done }

func (s *Session) Snapshot() Screen {
	s.screenMu.Lock()
	defer s.screenMu.Unlock()
	pos := s.vt.CursorPosition()
	return Screen{Text: strings.TrimRight(s.vt.String(), "\n"), Columns: s.vt.Width(), Rows: s.vt.Height(),
		CursorX: pos.X, CursorY: pos.Y, Alternate: s.vt.IsAltScreen(), CursorHidden: s.vt.CursorHidden()}
}

func (s *Session) Write(input []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.done:
		return 0, os.ErrClosed
	default:
	}
	return s.pty.Write(input)
}

func (s *Session) Resize(cols, rows int) error {
	if !validSize(cols, rows) {
		return fmt.Errorf("invalid terminal size %dx%d", cols, rows)
	}
	s.screenMu.Lock()
	defer s.screenMu.Unlock()
	select {
	case <-s.done:
		return os.ErrClosed
	default:
	}
	if err := s.pty.Resize(cols, rows); err != nil {
		return err
	}
	s.vt.Resize(cols, rows)
	s.notify()
	return nil
}

func (s *Session) Wait() error { <-s.done; return s.err }
func (s *Session) Close() error {
	s.cancel()
	err := s.Wait()
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
