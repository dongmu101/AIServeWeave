package claudecode

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func accountRuntime(t *testing.T, id, dir string) *Runtime {
	t.Helper()
	local, err := NewFactory(os.Args[0])(runtime.Config{ID: id, Kind: runtime.KindClaude, AccountDir: dir}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := local.(*Runtime)
	t.Cleanup(func() { _ = r.Close() })
	r.models = map[string]struct{}{"sonnet": {}}
	return r
}

func accountRequest() runtime.MessagesRequest {
	return runtime.MessagesRequest{Model: "sonnet", TenantID: "tenant", KeyID: "key", Native: true,
		JSON: []byte(`{"model":"sonnet","max_tokens":16,"messages":[{"role":"user","content":"fixture"}]}`)}
}

func expectCode(t *testing.T, err error, code runtime.ErrorCode) {
	t.Helper()
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Code != code {
		t.Fatalf("got %v, want %v", err, code)
	}
}

func expectAccountStop(t *testing.T, err error) {
	t.Helper()
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) || failure.Code != runtime.ErrorUpstream || failure.Retryable || failure.Upstream != nil || failure.Operation != "account" {
		t.Fatalf("expected a non-retryable backend account error, got %v", err)
	}
}

func TestClaudeAccountSharesEightSlotsAcrossRuntimeIDs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("PATH", t.TempDir())
	first := accountRuntime(t, "a", "")
	alias := accountRuntime(t, "b", dir)
	separate := accountRuntime(t, "c", t.TempDir())
	block := func(s *messagesSession) { <-s.ctx.Done() }
	first.bridge.start, alias.bridge.start, separate.bridge.start = block, block, block
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var streams []runtime.Stream[runtime.MessagesEvent]
	for i := range 8 {
		stream, err := first.Messages(ctx, accountRequest())
		if err != nil {
			t.Fatalf("CLI %d of 8: %v", i+1, err)
		}
		defer stream.Close()
		streams = append(streams, stream)
	}
	if other, err := alias.Messages(ctx, accountRequest()); err == nil {
		other.Close()
		t.Fatal("another runtime started a ninth CLI for the same login")
	} else {
		expectCode(t, err, runtime.ErrorBackpressure)
	}
	if _, err := alias.CountMessagesTokens(ctx, accountRequest()); err == nil {
		t.Fatal("count exceeded the login limit")
	} else {
		expectCode(t, err, runtime.ErrorBackpressure)
	}
	if _, err := alias.Health(ctx); err != nil {
		t.Fatal("an active turn must not fail health checks", err)
	}
	if _, err := AccountUsageReader(dir)(ctx); !errors.Is(err, errCapacity) {
		t.Fatalf("usage check did not respect the login limit: %v", err)
	}
	other, err := separate.Messages(ctx, accountRequest())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	streams[3].Close()
	next, err := alias.Messages(ctx, accountRequest())
	if err != nil {
		t.Fatal("slot not returned on cancellation", err)
	}
	defer next.Close()
	if extra, err := first.Messages(ctx, accountRequest()); err == nil {
		extra.Close()
		t.Fatal("a released slot was assigned twice")
	} else {
		expectCode(t, err, runtime.ErrorBackpressure)
	}
}

func TestClaudeHoldStopsConcurrentSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	first := accountRuntime(t, "generating", dir)
	second := accountRuntime(t, "counting", dir)
	trigger := accountRuntime(t, "restricted", dir)
	started := make(chan struct{}, 2)
	block := func(s *messagesSession) { started <- struct{}{}; <-s.ctx.Done() }
	first.bridge.start, second.bridge.start = block, block
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := first.Messages(ctx, accountRequest())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	countErr := make(chan error, 1)
	go func() {
		_, err := second.CountMessagesTokens(ctx, accountRequest())
		countErr <- err
	}()
	for range 2 {
		select {
		case <-started:
		case err := <-countErr:
			t.Fatalf("count finished before hold: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	trigger.bridge.env = append(trigger.bridge.env, "AISW_HOLD_FIXTURE=stderr")
	_, err = trigger.Probe(ctx)
	expectCode(t, err, runtime.ErrorUnauthorized)
	_, err = stream.Recv()
	expectAccountStop(t, err)
	expectAccountStop(t, <-countErr)
}

const holdNotice = "Your account is on hold and can't use Claude Code. View details or appeal: https://claude.ai/restricted"

func holdFixture(scenario string) {
	switch scenario {
	case "http":
		pool := x509.NewCertPool()
		ca, _ := os.ReadFile(os.Getenv("NODE_EXTRA_CA_CERTS"))
		if !pool.AppendCertsFromPEM(ca) {
			os.Exit(2)
		}
		client := http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: pool}}}
		resp, err := client.Post("https://"+upstreamAPIHost+"/v1/messages", "application/json", strings.NewReader(`{"stream":true}`))
		if err != nil {
			os.Exit(3)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		fmt.Println(`{"type":"result","is_error":true,"result":"upstream error"}`)
	case "stderr":
		fmt.Fprintln(os.Stderr, strings.Replace(holdNotice, " https://", " \n  https://", 1))
	case "plain":
		fmt.Println(strings.Replace(holdNotice, " https://", " \n  https://", 1))
	case "result":
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "result", "is_error": true, "result": holdNotice})
	case "synthetic":
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "assistant", "error": "authentication_failed", "message": map[string]any{"model": "<synthetic>", "content": []any{map[string]string{"type": "text", "text": holdNotice}}}})
	case "answer":
		fixtureRound(os.Stdout, "", holdNotice)
		fmt.Println(`{"type":"result","subtype":"success"}`)
		os.Exit(0)
	case "permission":
		fmt.Println(`{"type":"result","is_error":true,"result":"API Error: 403 this model is not available"}`)
	}
}

func TestClaudeAccountHold(t *testing.T) {
	for _, scenario := range []string{"result", "stderr", "plain", "synthetic", "answer", "permission"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			dir := t.TempDir()
			r := accountRuntime(t, "first", dir)
			alias := accountRuntime(t, "second", dir)
			r.bridge.env = append(r.bridge.env, "AISW_HOLD_FIXTURE="+scenario)
			stream, err := r.Messages(t.Context(), accountRequest())
			if err != nil {
				t.Fatal(err)
			}
			for err == nil {
				_, err = stream.Recv()
			}
			stream.Close()
			if scenario == "answer" || scenario == "permission" {
				if (err == io.EOF) != (scenario == "answer") {
					t.Fatalf("unexpected result %v", err)
				}
				if _, err = alias.Probe(t.Context()); err != nil {
					t.Fatal("false positive", err)
				}
				return
			}
			expectAccountStop(t, err)
			if _, err = alias.Messages(t.Context(), accountRequest()); err == nil {
				t.Fatal("alias accepted a blocked generation")
			} else {
				expectAccountStop(t, err)
			}
			_, err = alias.CountMessagesTokens(t.Context(), accountRequest())
			expectAccountStop(t, err)
			report, err := alias.Health(t.Context())
			if report.State != runtime.StateUnhealthy || err == nil {
				t.Fatal("health did not reflect the hold")
			}
			_, err = alias.Discover(t.Context())
			expectCode(t, err, runtime.ErrorUnauthorized)
			if _, err = accountRuntime(t, "other", t.TempDir()).Probe(t.Context()); err != nil {
				t.Fatal("unrelated login blocked", err)
			}
			if scenario == "result" {
				for _, state := range []string{"held", "cleared"} {
					if state == "cleared" {
						markers, err := filepath.Glob(filepath.Join(home, ".aiserveweave", "claude-holds", "*.hold"))
						if err != nil || len(markers) != 1 {
							t.Fatalf("unexpected hold markers: %v, %v", markers, err)
						}
						if err := os.Rename(markers[0], markers[0]+".reviewed"); err != nil {
							t.Fatal(err)
						}
						if _, err := alias.Probe(t.Context()); err == nil {
							t.Fatal("a running Agent resumed without restart")
						}
					}
					cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestClaudeAccountAfterRestart$")
					cmd.Env = append(os.Environ(), "AISW_RESTART_FIXTURE="+dir, "AISW_EXPECT_STATE="+state)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("restart %s: %v: %s", state, err, out)
					}
				}
			}
		})
	}
}

func TestClaudeAccountAfterRestart(t *testing.T) {
	dir := os.Getenv("AISW_RESTART_FIXTURE")
	if dir == "" {
		t.Skip("subprocess only")
	}
	_, err := accountRuntime(t, "after-restart", dir).Probe(t.Context())
	if os.Getenv("AISW_EXPECT_STATE") == "cleared" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	expectCode(t, err, runtime.ErrorUnauthorized)
}

func TestClaudeAccountRestrictionDuringProbe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	r := accountRuntime(t, "health", dir)
	r.bridge.env = append(r.bridge.env, "AISW_HOLD_FIXTURE=stderr")
	_, err := r.Probe(t.Context())
	expectCode(t, err, runtime.ErrorUnauthorized)
	alias := accountRuntime(t, "alias", dir)
	if _, err = alias.Probe(t.Context()); err == nil {
		t.Fatal("an explicit hold during the auth check did not stop other runtimes")
	}
	t.Setenv("PATH", t.TempDir())
	_, err = AccountUsageReader(dir)(t.Context())
	expectCode(t, err, runtime.ErrorUnauthorized)
}

func TestClaudeAccountUpstreamHold(t *testing.T) {
	for _, mode := range []string{"count", "messages", "sse"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			r := accountRuntime(t, "native", t.TempDir())
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				body := `{"type":"error","error":{"type":"permission_error","message":"` + holdNotice + `"}}`
				if mode == "sse" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: error\ndata: %s\n\n", body)
					return
				}
				w.WriteHeader(403)
				fmt.Fprint(w, body)
			}))
			r.bridge.env = append(env, "AISW_HOLD_FIXTURE=http")
			var err error
			if mode == "count" {
				_, err = r.CountMessagesTokens(t.Context(), accountRequest())
			} else {
				stream, startErr := r.Messages(t.Context(), accountRequest())
				if startErr != nil {
					t.Fatal(startErr)
				}
				_, err = stream.Recv()
				stream.Close()
			}
			expectAccountStop(t, err)
			if _, err = r.Probe(t.Context()); err == nil {
				t.Fatal("upstream hold lost")
			}
		})
	}
}

func TestClaudeAccountAuthPause(t *testing.T) {
	for _, status := range []int{401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			dir := t.TempDir()
			r := accountRuntime(t, "native", dir)
			alias := accountRuntime(t, "alias", dir)
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, `{"type":"error","error":{"type":"permission_error","message":"not authorized for this resource"}}`)
			}))
			r.bridge.env = append(env, "AISW_HOLD_FIXTURE=http")
			_, err := r.CountMessagesTokens(t.Context(), accountRequest())
			if err == nil {
				t.Fatal("expected a count error")
			}
			_, err = alias.CountMessagesTokens(t.Context(), accountRequest())
			expectAccountStop(t, err)
			if !AccountRestriction(dir)().IsZero() {
				t.Fatal("temporary denial created a permanent hold")
			}
			alias.bridge.start = func(s *messagesSession) { <-s.ctx.Done() }
			stream, err := alias.Messages(t.Context(), accountRequest())
			if status == 401 {
				expectAccountStop(t, err)
			} else if err != nil {
				t.Fatal("a count permission failure blocked generation", err)
			} else {
				stream.Close()
			}
		})
	}
}
