package claudecode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// One login may be declared under several IDs or reloaded while a CLI is running.
// 同一登录可以有多个运行时 ID，热重载时旧进程也可能尚未退出。
var accounts sync.Map // canonical configuration directory -> *accountGuard

type accountGuard struct {
	mu       sync.Mutex
	logger   *slog.Logger
	marker   string
	since    time.Time
	denied   map[string]time.Time
	sessions map[*messagesSession]chan struct{} // closed after the process exits
	check    context.CancelFunc
	login    loginCheck
	usage    usageCache // serialized by beginCheck / 由 beginCheck 串行保护
}

const loginCacheTTL = time.Hour

// Cache the quota identity digest only. Never retain raw auth status or credentials.
type loginCheck struct {
	checked time.Time
	digest  string
	err     error
}

// beginCheck serializes CLI probes across all runtimes and the quota reader.
// Inference can invalidate a login concurrently, so never lock across a CLI call.
func (a *accountGuard) checkLogin(ctx context.Context, program string, env []string, now time.Time) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	a.mu.Lock()
	login := a.login
	paused := a.denied[""].After(now)
	a.mu.Unlock()
	if paused {
		return "", errAuthCheck
	}
	if age := now.Sub(login.checked); !login.checked.IsZero() && age >= 0 && age < loginCacheTTL {
		return login.digest, login.err
	}
	var status authStatus
	err := checkAuthStatus(ctx, program, env, &status)
	if errors.Is(err, errAccountRestricted) {
		a.usage.clear()
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, errLoginRequired) {
		a.usage.clear()
	}
	login = loginCheck{checked: now, err: err}
	if err == nil {
		login.digest = a.usage.loginDigest(status)
	}
	a.mu.Lock()
	// A concurrent 401 takes precedence over a probe that started earlier.
	if a.denied[""].After(now) || !a.since.IsZero() {
		a.mu.Unlock()
		return "", errAuthCheck
	}
	a.login = login
	logger := a.logger
	a.mu.Unlock()
	if err != nil && logger != nil {
		reason := "auth_check_failed"
		switch {
		case errors.Is(err, errLoginRequired) && !status.LoggedIn:
			reason = "not_logged_in"
		case errors.Is(err, errLoginRequired):
			reason = "wrong_auth_method"
		case errors.Is(err, errProbeSetup):
			reason = "probe_setup_failed"
		}
		logger.Warn("Claude Code login check failed", "reason", reason, "cache_expires_at", now.Add(loginCacheTTL))
	}
	return login.digest, err
}

func (a *accountGuard) bindLogger(logger *slog.Logger, runtimeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logger = logger.With("runtime_id", runtimeID)
	if !a.since.IsZero() {
		logger.Warn("Claude Code login remains paused", "runtime_id", runtimeID, "marker", filepath.Base(a.marker))
	}
}

func guardFor(dir string) *accountGuard {
	if dir == "" {
		dir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	home, _ := os.UserHomeDir()
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	dir = cliprocess.CanonicalDir(dir)
	if guard, ok := accounts.Load(dir); ok {
		return guard.(*accountGuard)
	}
	a := &accountGuard{sessions: make(map[*messagesSession]chan struct{})}
	// Never write into a remotely supplied account_dir. Only a digest is stored.
	// 不向远程指定的账户目录写入文件。状态文件名只使用目录摘要。
	if filepath.IsAbs(home) {
		a.marker = filepath.Join(home, ".aiserveweave", "claude-holds", fmt.Sprintf("%x.hold", sha256.Sum256([]byte(dir))))
		a.usage.path = filepath.Join(home, ".aiserveweave", "claude-usage", fmt.Sprintf("%x.json", sha256.Sum256([]byte(dir))))
		if info, err := os.Lstat(a.marker); err == nil {
			a.since = info.ModTime()
		} else if !errors.Is(err, os.ErrNotExist) {
			a.since = time.Now()
			slog.Error("Claude hold marker inaccessible. Login paused", "marker", filepath.Base(a.marker))
		}
	}
	guard, _ := accounts.LoadOrStore(dir, a)
	return guard.(*accountGuard)
}

// Background checks share the login's slots and run one at a time.
// 同一登录的后台检查串行执行，与推理共用名额。
func (a *accountGuard) beginCheck(ctx context.Context) (context.Context, func(), error) {
	if a == nil {
		return ctx, func() {}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.since.IsZero() {
		return nil, nil, loginRestricted()
	}
	if a.check != nil {
		return nil, nil, errCapacity
	}
	if len(a.sessions) >= maxSessions {
		idle := reclaimIdle(a.sessions)
		if idle == nil {
			return nil, nil, errCapacity
		}
		released := a.sessions[idle]
		a.mu.Unlock()
		select {
		case <-released:
		case <-ctx.Done():
		}
		a.mu.Lock()
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if !a.since.IsZero() {
			return nil, nil, loginRestricted()
		}
		if a.check != nil || len(a.sessions) >= maxSessions {
			return nil, nil, errCapacity
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	a.check = cancel
	return ctx, func() {
		cancel()
		a.mu.Lock()
		a.check = nil
		a.mu.Unlock()
	}, nil
}

// Do not queue work behind an active CLI. Only wait for an already canceled
// process to exit, including when a waiting tool session has just been evicted.
// 仅等待已取消的旧进程退出，其他情况直接背压，不在 Agent 内堆积请求。
func (a *accountGuard) acquire(s *messagesSession) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for {
		if !a.since.IsZero() {
			return accountHeld()
		}
		if err := a.denialLocked(s.request.Model); err != nil {
			return err
		}
		used := len(a.sessions)
		if a.check != nil {
			used++
		}
		if used < maxSessions {
			a.sessions[s] = make(chan struct{})
			return nil
		}
		var released chan struct{}
		for prev, done := range a.sessions {
			if prev.ctx.Err() != nil {
				released = done
				break
			}
		}
		if released == nil {
			// An idle CLI of any runtime on this login yields its slot.
			// 同一登录下任一运行时的空闲 CLI 都会让出名额。
			idle := reclaimIdle(a.sessions)
			if idle == nil {
				return errCapacity
			}
			released = a.sessions[idle]
		}
		a.mu.Unlock()
		<-released
		a.mu.Lock()
	}
}

func (a *accountGuard) release(s *messagesSession) {
	if a == nil {
		return
	}
	a.mu.Lock()
	close(a.sessions[s])
	delete(a.sessions, s)
	a.mu.Unlock()
}

func loginRestricted() error {
	return &runtime.RuntimeError{Code: runtime.ErrorUnauthorized, Kind: runtime.KindClaude, Operation: "account", Message: "Claude Code account restricted. Manual review required"}
}

// A backend login failure must not invalidate the caller's Gateway key.
// 上游登录失败不能被误报成调用方的 Gateway Key 失效。
func accountHeld() error {
	return &runtime.RuntimeError{Code: runtime.ErrorUpstream, Kind: runtime.KindClaude, Operation: "account", Message: "Claude Code account unavailable"}
}

// A 401 pauses the login. A 403 pauses only the affected model.
func (a *accountGuard) pauseAuth(status int, scope string) {
	if a == nil || (status != http.StatusUnauthorized && status != http.StatusForbidden) {
		return
	}
	if status == http.StatusUnauthorized {
		scope = ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if status == http.StatusUnauthorized {
		a.login = loginCheck{}
	}
	now := time.Now()
	if a.denied == nil {
		a.denied = make(map[string]time.Time)
	}
	for k, until := range a.denied {
		if !now.Before(until) {
			delete(a.denied, k)
		}
	}
	a.denied[scope] = now.Add(time.Minute)
}

func (a *accountGuard) denialLocked(scope string) error {
	for _, key := range []string{"", scope} {
		if until, ok := a.denied[key]; ok && time.Now().Before(until) {
			return accountHeld()
		}
	}
	return nil
}

func (a *accountGuard) restrictedAt() time.Time {
	if a == nil {
		return time.Time{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.since
}

// Hold until the operator removes the marker and restarts after review. Even
// when persistence fails no more CLI processes may start in this Agent.
// 确认恢复后由运维移走标记并重启。写盘失败时仍在本进程内停用。
func (a *accountGuard) restrict() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.since.IsZero() {
		return
	}
	a.since = time.Now().UTC()
	a.login = loginCheck{}
	for s := range a.sessions {
		s.cancelCause(errAccountRestricted)
	}
	if a.check != nil {
		a.check()
	}
	persisted := false
	if a.marker != "" && os.MkdirAll(filepath.Dir(a.marker), 0700) == nil {
		f, err := os.OpenFile(a.marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			persisted = f.Close() == nil
		} else {
			persisted = errors.Is(err, os.ErrExist)
		}
	}
	logger := a.logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Error("Claude Code account restricted. Review at https://claude.ai/restricted", "marker", filepath.Base(a.marker), "persisted", persisted)
}
