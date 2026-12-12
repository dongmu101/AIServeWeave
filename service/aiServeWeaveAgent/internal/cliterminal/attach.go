//go:build linux || darwin || windows

package cliterminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

// Attach runs the foreground operator console. Ctrl-] closes the session.
// Attach 在本机前台连接交互终端。Ctrl-] 关闭本次会话。
func Attach(ctx context.Context, kind string, in, out *os.File) error {
	if _, err := program(kind); err != nil {
		return err
	}
	inputFD, outputFD := int(in.Fd()), int(out.Fd())
	if !term.IsTerminal(inputFD) || !term.IsTerminal(outputFD) {
		return errors.New("interactive PTY requires terminal stdin and stdout")
	}
	w, h, err := term.GetSize(outputFD)
	if err != nil {
		return err
	}
	restore, err := prepareOutput(out)
	if err != nil {
		return err
	}
	defer restore()
	old, err := term.MakeRaw(inputFD)
	if err != nil {
		return err
	}
	defer term.Restore(inputFD, old)
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		return err
	}
	defer reader.Close()
	s, err := start(ctx, kind, w, h, out)
	if err != nil {
		return err
	}
	inputDone := make(chan error, 1)
	go func() { inputDone <- forwardInput(reader, s) }()
	defer func() {
		_ = s.Close()
		if inputDone != nil && reader.Cancel() {
			<-inputDone
		}
		// A forced exit may leave the host cursor hidden or the alt screen active.
		// 强制退出时恢复宿主终端的备用屏幕、光标和输入模式。
		if s.Snapshot().Alternate {
			_, _ = io.WriteString(out, "\x1b[?1049l")
		}
		_, _ = io.WriteString(out, "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?2004l\x1b[0m\x1b[?25h")
	}()
	// This also covers console hosts without SIGWINCH, including Windows.
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.Done():
			return s.Wait()
		case err := <-inputDone:
			inputDone = nil
			return err
		case <-tick.C:
			cols, rows, err := term.GetSize(outputFD)
			if err != nil {
				return err
			}
			if cols > 0 && rows > 0 && (cols != w || rows != h) {
				if err = s.Resize(cols, rows); err != nil {
					return err
				}
				w, h = cols, rows
			}
		}
	}
}

func forwardInput(in io.Reader, out io.Writer) error {
	buf := make([]byte, 4096)
	for {
		n, err := in.Read(buf)
		stop := bytes.IndexByte(buf[:n], 0x1d) // Ctrl-]
		if stop >= 0 {
			n = stop
		}
		if n > 0 {
			written, e := out.Write(buf[:n])
			if e != nil {
				return e
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
		if stop >= 0 || errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
