package cliterminal

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/windows"

	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

func startChild(pt xpty.Pty, cmd *exec.Cmd) (xpty.Pty, error) {
	if err := cliprocess.Configure(cmd); err != nil {
		return nil, err
	}
	cmd.SysProcAttr.CreationFlags &^= windows.CREATE_NO_WINDOW
	err := cliprocess.StartWith(cmd, func() error {
		// Keep the original handle only until os.FindProcess takes its own.
		// os.FindProcess 取得独立句柄后及时释放 Spawn 返回的原始句柄。
		pid, handle, err := pt.(*xpty.ConPty).Spawn(cmd.Path, cmd.Args, &syscall.ProcAttr{Dir: cmd.Dir, Env: cmd.Env, Sys: cmd.SysProcAttr})
		if err != nil {
			return err
		}
		defer windows.CloseHandle(windows.Handle(handle))
		cmd.Process, err = os.FindProcess(pid)
		if err != nil {
			_ = windows.TerminateProcess(windows.Handle(handle), 1)
		}
		return err
	})
	return pt, err
}

func endOfPTY(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_INVALID_HANDLE) || errors.Is(err, windows.ERROR_OPERATION_ABORTED)
}

func finishOutput(pt xpty.Pty, output <-chan error) error {
	// ClosePseudoConsole flushes its output while the reader is still active.
	_ = pt.Close()
	return <-output
}

func prepareOutput(out *os.File) (func(), error) {
	h := windows.Handle(out.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.ENABLE_PROCESSED_OUTPUT); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(h, mode) }, nil
}
