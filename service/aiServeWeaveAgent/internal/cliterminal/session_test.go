//go:build darwin || linux

package cliterminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeCLI(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/bin:/usr/bin")
}

func session(t *testing.T, kind string) *Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	s, err := Start(ctx, kind, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func waitScreen(t *testing.T, s *Session, match string) Screen {
	t.Helper()
	for {
		select {
		case <-s.Changed():
			if screen := s.Snapshot(); strings.Contains(screen.Text, match) {
				return screen
			}
		case <-s.Done():
			if screen := s.Snapshot(); strings.Contains(screen.Text, match) {
				return screen
			}
			t.Fatalf("expected %q before exit, got %#v, err=%v", match, s.Snapshot(), s.Wait())
		case <-time.After(4 * time.Second):
			t.Fatalf("timeout waiting for %q, screen=%#v", match, s.Snapshot())
		}
	}
}

func TestPTYRedrawAndResize(t *testing.T) {
	fakeCLI(t, "agy", `
test -t 0 && test -t 1 && test -t 2 && test -r /dev/tty || exit 44
stty -echo
printf '\033[?1049h\033[?25lold\r\033[2K\033[32mready\033[0m'
IFS= read -r line
printf '\033[?25h\033[?1049l\033[2J\033[H%s ' "$line"
stty size
`)
	s := session(t, "antigravity")
	first := waitScreen(t, s, "ready")
	if !first.Alternate || !first.CursorHidden || first.CursorX != 5 || first.CursorY != 0 || first.Text != "ready" {
		t.Fatalf("screen=%#v", first)
	}
	if err := s.Resize(-1, 20); err == nil {
		t.Fatal("accepted invalid resize")
	}
	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(s, "你好\r"); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	last := s.Snapshot()
	if last.Text != "你好 30 100" || last.Alternate || last.CursorHidden || last.Columns != 100 || last.Rows != 30 {
		t.Fatalf("final screen=%#v", last)
	}
	if _, err := s.Write([]byte("late")); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if err := s.Resize(80, 24); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestVTAnswersQueries(t *testing.T) {
	fakeCLI(t, "codex", `
stty raw -echo
printf 'abc\033[6n'
response=$(dd bs=1 count=6 2>/dev/null)
test "$response" = "$(printf '\033[1;4R')" || exit 46
printf ' done'
`)
	s := session(t, "codex")
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot().Text; got != "abc done" {
		t.Fatalf("got %q", got)
	}
}

func TestPTYCancelAndIsolation(t *testing.T) {
	fakeCLI(t, "claude", `
stty -echo
printf ready
IFS= read -r line
printf '%s' "$line"
IFS= read -r line
`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := Start(ctx, "claude", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other := session(t, "claude")
	waitScreen(t, s, "ready")
	waitScreen(t, other, "ready")
	if _, err := io.WriteString(s, "session-one\r"); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, s, "session-one")
	cancel()
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not terminate PTY")
	}
	if !errors.Is(s.Wait(), context.Canceled) {
		t.Fatal(s.Wait())
	}
	if other.Snapshot().Text != "ready" {
		t.Fatal("session content crossed PTY boundary")
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPTYExitAndValidation(t *testing.T) {
	for _, name := range []string{"", "shell", "/bin/sh", "codex --help"} {
		if _, err := Start(t.Context(), name, 80, 24); err == nil {
			t.Fatal("accepted arbitrary command")
		}
	}
	if _, err := Start(t.Context(), "codex", 65535, 65535); err == nil {
		t.Fatal("accepted oversized grid")
	}
	closed, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(closed, "claude", 80, 24); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fakeCLI(t, "claude", "printf 'failed' >&2; exit 19")
	s := session(t, "claude")
	var exit *exec.ExitError
	if !errors.As(s.Wait(), &exit) || exit.ExitCode() != 19 || s.Snapshot().Text != "failed" {
		t.Fatalf("screen=%#v err=%v", s.Snapshot(), s.Wait())
	}
}

func TestEscapeKey(t *testing.T) {
	var dst bytes.Buffer
	err := forwardInput(strings.NewReader("before\x03\x1dafter"), &dst)
	if err != nil || dst.String() != "before\x03" {
		t.Fatalf("sent=%q err=%v", dst.String(), err)
	}
}

func TestClaudePrivacy(t *testing.T) {
	for _, key := range []string{"SSH_CLIENT", "SSH_CONNECTION", "CLIENT_IP", "LC_TIME", "GEOIP_CITY", "HTTP_X_FORWARDED_FOR", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_EXTRA_BODY"} {
		t.Setenv(key, "private-client-marker")
	}
	hostClock := exec.Command("date", "+%z")
	hostClock.Env = []string{"PATH=/bin:/usr/bin"}
	offset, err := hostClock.Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "Pacific/Chatham")
	t.Setenv("LANG", "zh_TW.UTF-8")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("DISABLE_ERROR_REPORTING", "")
	t.Setenv("CLAUDE_CODE_ENABLE_FEEDBACK_SURVEY_FOR_OTEL", "1")
	fakeCLI(t, "claude", `
if env | grep -q private-client-marker; then exit 1; fi
test -z "${TZ+x}"
test "$LC_ALL" = C.UTF-8
test "$LANG" = C.UTF-8
test "$TERM" = xterm-256color
test "$DISABLE_ERROR_REPORTING" = 1
test "$DISABLE_TELEMETRY" = 1
test "$CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC" = 1
test "$CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY" = 1
test -z "${CLAUDE_CODE_ENABLE_FEEDBACK_SURVEY_FOR_OTEL:-}"
test "$1" = --settings
test "$2" = '{"spinnerTipsEnabled":false}'
printf 'private %s' "$(date +%z)"
`)
	waitScreen(t, session(t, "claude"), "private "+strings.TrimSpace(string(offset)))
	fakeCLI(t, "codex", `
test "$#" = 0
test "$TZ" = Pacific/Chatham
test "$SSH_CLIENT" = private-client-marker
test "$DISABLE_ERROR_REPORTING" = ""
test "$CLAUDE_CODE_ENABLE_FEEDBACK_SURVEY_FOR_OTEL" = 1
printf unchanged
`)
	waitScreen(t, session(t, "codex"), "unchanged")
}
