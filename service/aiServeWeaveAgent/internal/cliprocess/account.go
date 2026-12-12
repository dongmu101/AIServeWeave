package cliprocess

import (
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"

	"AIServeWeave/common/runtime"
)

// AccountConcurrency allows a runtime to advertise a smaller capacity than its login.
// AccountConcurrency 允许单个运行时设置低于登录目录上限的并发数。
func AccountConcurrency(configured int) int {
	if configured > 0 && configured < runtime.MaxCLIAccountConcurrency {
		return configured
	}
	return runtime.MaxCLIAccountConcurrency
}

// CanonicalDir resolves existing aliases without reading login credentials.
// CanonicalDir 统一已有登录目录的路径别名，不读取凭据。
func CanonicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if goruntime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dir
}

type accountKey struct {
	kind runtime.Kind
	dir  string
}

var (
	accountMu       sync.Mutex
	activeByAccount = make(map[accountKey]int)
)

// AcquireAccount shares slots across runtime IDs, reloads and background checks.
// AcquireAccount 让不同运行时 ID、热重载前后的实例与后台检查共享同一份登录的名额。
func AcquireAccount(kind runtime.Kind, dir string) (func(), error) {
	key := accountKey{kind, CanonicalDir(dir)}
	accountMu.Lock()
	defer accountMu.Unlock()
	if activeByAccount[key] >= runtime.MaxCLIAccountConcurrency {
		return nil, &runtime.RuntimeError{
			Code: runtime.ErrorBackpressure, Kind: kind, Operation: "acquire",
			Message: "CLI account concurrency limit reached", Cause: runtime.ErrConcurrencyLimit, Retryable: true,
		}
	}
	activeByAccount[key]++
	return sync.OnceFunc(func() {
		accountMu.Lock()
		defer accountMu.Unlock()
		activeByAccount[key]--
		if activeByAccount[key] == 0 {
			delete(activeByAccount, key)
		}
	}), nil
}
