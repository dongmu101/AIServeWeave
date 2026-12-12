//go:build darwin || linux

package cliterminal

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/unix"

	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// Use a pollable copy for I/O so shutdown can interrupt a read even if an
// independent descendant has inherited a slave handle.
// 使用可中断读写的主端副本，避免独立后代进程持有从端导致退出阻塞。
type terminal struct {
	*xpty.UnixPty
	data *os.File
}

func (t *terminal) Read(b []byte) (int, error)  { return t.data.Read(b) }
func (t *terminal) Write(b []byte) (int, error) { return t.data.Write(b) }

func startChild(pt xpty.Pty, cmd *exec.Cmd) (xpty.Pty, error) {
	p := pt.(*xpty.UnixPty)
	if err := cliprocess.Configure(cmd); err != nil {
		return nil, err
	}
	// setsid creates the process group and allows the slave to become /dev/tty.
	// setsid 同时建立进程组并允许把从端设置为控制终端。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	fd, err := unix.FcntlInt(p.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	data := os.NewFile(uintptr(fd), "pty-master")
	if err = p.Start(cmd); err != nil {
		_ = data.Close()
		return nil, err
	}
	_ = p.Slave().Close()
	return &terminal{UnixPty: p, data: data}, nil
}

func endOfPTY(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed)
}

func finishOutput(pt xpty.Pty, output <-chan error) error {
	t := pt.(*terminal)
	defer t.Master().Close()
	defer t.data.Close()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case err := <-output:
		return err
	case <-timer.C:
		_ = t.data.Close()
		return <-output
	}
}

func prepareOutput(*os.File) (func(), error) { return func() {}, nil }
