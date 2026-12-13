package signupcode

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"AIServeWeave/common/runtime"
)

// Key prefixes in the shared Redis.
//
// 共享 Redis 中的键前缀。
const (
	codePrefix     = "aisw:signup:code:"
	cooldownPrefix = "aisw:signup:cooldown:"
	windowPrefix   = "aisw:signup:send:window:"
)

// consumeScript spends the code at KEYS[1] when its digest equals ARGV[1],
// and otherwise uses up one attempt, deleting the code with the last one.
// It answers 1 for a match and 0 otherwise. Running it as one script keeps
// two replicas from both accepting, or both forgiving, the same guess.
//
// The digests are compared with Lua's ==, which is not constant-time; what a
// timing difference could reveal is a prefix of a SHA-256, which does not
// help find the code.
//
// consumeScript 在 KEYS[1] 的摘要等于 ARGV[1] 时作废该验证码，否则消耗一次机会，用完最后
// 一次时删除验证码。命中返回 1，否则返回 0。作为一个脚本执行，避免两个副本同时接受、或同时
// 放过同一次猜测。
//
// 摘要用 Lua 的 == 比较，它不是常数时间的；计时差异最多泄露 SHA-256 的前缀，对猜出验证码
// 没有帮助。
var consumeScript = redis.NewScript(`
local digest = redis.call('HGET', KEYS[1], 'd')
if not digest then
  return 0
end
if digest == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
if redis.call('HINCRBY', KEYS[1], 'n', -1) <= 0 then
  redis.call('DEL', KEYS[1])
end
return 0
`)

// Redis is a Store shared by every replica that points at the same Redis.
//
// Redis 是指向同一 Redis 的所有副本共享的 Store。
type Redis struct {
	client redis.Cmdable
	clock  runtime.Clock
}

// NewRedis returns a Redis store.
//
// NewRedis 返回一个 Redis 存储。
func NewRedis(client redis.Cmdable, clock runtime.Clock) *Redis {
	return &Redis{client: client, clock: clock}
}

// Issue implements Store. The cooldown is claimed first with SET NX, so two
// concurrent requests for one address send one email. The window counter
// and its expiry are set in one transaction, as in signupgate.
//
// Issue 实现 Store。冷却先用 SET NX 抢占，同一邮箱的两个并发请求只会发出一封邮件。窗口计数与
// 其过期时间在同一事务中设置，与 signupgate 相同。
func (s *Redis) Issue(ctx context.Context, email string) (string, error) {
	key := addressKey(email)
	claimed, err := s.client.SetNX(ctx, cooldownPrefix+key, "1", Cooldown).Result()
	if err != nil {
		return "", err
	}
	if !claimed {
		return "", ErrCooldown
	}

	window := s.clock.Now().Unix() / int64(Window/time.Second)
	windowKey := windowPrefix + strconv.FormatInt(window, 10)
	var incr *redis.IntCmd
	if _, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		incr = pipe.Incr(ctx, windowKey)
		pipe.Expire(ctx, windowKey, Window)
		return nil
	}); err != nil {
		return "", err
	}
	if incr.Val() > MaxSendsPerWindow {
		return "", ErrWindowFull
	}

	code, err := newCode()
	if err != nil {
		return "", err
	}
	codeKey := codePrefix + key
	if _, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Del(ctx, codeKey)
		pipe.HSet(ctx, codeKey, "d", codeDigest(email, code), "n", MaxAttempts)
		pipe.Expire(ctx, codeKey, TTL)
		return nil
	}); err != nil {
		return "", err
	}
	return code, nil
}

// Consume implements Store.
func (s *Redis) Consume(ctx context.Context, email, code string) error {
	if !wellFormed(code) {
		return ErrMismatch
	}
	matched, err := consumeScript.Run(ctx, s.client, []string{codePrefix + addressKey(email)}, codeDigest(email, code)).Int()
	if err != nil {
		return err
	}
	if matched != 1 {
		return ErrMismatch
	}
	return nil
}

// Discard implements Store.
func (s *Redis) Discard(ctx context.Context, email string) error {
	key := addressKey(email)
	err := s.client.Del(ctx, codePrefix+key, cooldownPrefix+key).Err()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	return err
}
