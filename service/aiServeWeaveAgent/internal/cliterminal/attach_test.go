//go:build darwin || linux

package cliterminal

import (
	"context"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/term"
)

// A second real PTY stands in for the operator. Never touch the test runner's tty.
// 使用另一个真实 PTY 模拟操作者，不切换测试进程自身的终端模式。
func TestAttach(t *testing.T) {
	for _, tc := range []struct{ name, keys, script, want string }{
		{"normal exit", "hello\r", `printf 'reply=%s' "$line"`, "reply=hello"},
		{"escape", "\x1d", "exit 65", "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCLI(t, "codex", `stty -echo
printf '\033[?1049h\033[?25lready'
IFS= read -r line
`+tc.script)
			host, err := xpty.NewUnixPty(80, 24)
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			tty := host.Slave()
			fd := int(tty.Fd())
			before, err := term.GetState(fd)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- Attach(ctx, "codex", tty, tty) }()
			seen := make(chan string, 1)
			go func() {
				var output strings.Builder
				buf := make([]byte, 1024)
				sent := false
				for {
					n, err := host.Read(buf)
					output.Write(buf[:n])
					if !sent && strings.Contains(output.String(), "ready") {
						sent = true
						_, _ = io.WriteString(host, tc.keys)
					}
					if err != nil || strings.Contains(output.String(), "\x1b[?25h") {
						break
					}
				}
				seen <- output.String()
			}()
			select {
			case err := <-ended:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("Attach did not exit")
			}
			after, err := term.GetState(fd)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("host tty state not restored, err=%v", err)
			}
			select {
			case output := <-seen:
				if !strings.Contains(output, tc.want) || !strings.Contains(output, "\x1b[?1049l") {
					t.Fatalf("terminal output %q", output)
				}
			case <-ctx.Done():
				t.Fatal("terminal reset missing")
			}
		})
	}
}

func TestRejectRedirectedTerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "non-tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := Attach(t.Context(), "claude", f, f); err == nil {
		t.Fatal("accepted non-terminal input")
	}
}
