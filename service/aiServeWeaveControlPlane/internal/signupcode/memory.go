package signupcode

import (
	"context"
	"crypto/subtle"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
)

// Memory is a Store held in one process. It is for tests and single-replica
// runs; replicas behind a load balancer need Redis.
//
// Memory 是保存在单个进程内的 Store，用于测试与单副本运行；负载均衡后的多副本需要 Redis。
type Memory struct {
	clock runtime.Clock

	mu        sync.Mutex
	codes     map[string]memoryCode
	cooldowns map[string]time.Time
	window    int64
	sends     int
}

type memoryCode struct {
	digest   string
	attempts int
	expires  time.Time
}

// NewMemory returns an empty Memory store.
//
// NewMemory 返回一个空的 Memory 存储。
func NewMemory(clock runtime.Clock) *Memory {
	return &Memory{clock: clock, codes: map[string]memoryCode{}, cooldowns: map[string]time.Time{}}
}

// Issue implements Store.
func (m *Memory) Issue(_ context.Context, email string) (string, error) {
	now := m.clock.Now()
	key := addressKey(email)

	m.mu.Lock()
	defer m.mu.Unlock()
	if until, ok := m.cooldowns[key]; ok && now.Before(until) {
		return "", ErrCooldown
	}
	if window := now.Unix() / int64(Window/time.Second); window != m.window {
		m.window, m.sends = window, 0
	}
	// The cooldown starts before the window check, as in Redis: an address
	// refused for a full window still waits out its cooldown.
	// 与 Redis 实现一样，冷却在窗口检查之前开始：因窗口已满被拒的邮箱同样要等冷却结束。
	m.cooldowns[key] = now.Add(Cooldown)
	m.sends++
	if m.sends > MaxSendsPerWindow {
		return "", ErrWindowFull
	}
	code, err := newCode()
	if err != nil {
		return "", err
	}
	m.codes[key] = memoryCode{digest: codeDigest(email, code), attempts: MaxAttempts, expires: now.Add(TTL)}
	return code, nil
}

// Consume implements Store.
func (m *Memory) Consume(_ context.Context, email, code string) error {
	if !wellFormed(code) {
		return ErrMismatch
	}
	now := m.clock.Now()
	key := addressKey(email)

	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.codes[key]
	if !ok || !now.Before(live.expires) {
		delete(m.codes, key)
		return ErrMismatch
	}
	if subtle.ConstantTimeCompare([]byte(live.digest), []byte(codeDigest(email, code))) == 1 {
		delete(m.codes, key)
		return nil
	}
	live.attempts--
	if live.attempts <= 0 {
		delete(m.codes, key)
	} else {
		m.codes[key] = live
	}
	return ErrMismatch
}

// Discard implements Store.
func (m *Memory) Discard(_ context.Context, email string) error {
	key := addressKey(email)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.codes, key)
	delete(m.cooldowns, key)
	return nil
}
