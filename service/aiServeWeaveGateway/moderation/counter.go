package moderation

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
	"github.com/redis/go-redis/v9"
)

const localCapacity = 4096

// Keep a local fixed-window count even when Redis is healthy so an outage
// does not reset all behavior on this replica.
// Redis 正常时也维护本地固定窗口，避免故障时本副本的计数全部归零。
type counter struct {
	clock   runtime.Clock
	client  *redis.Client
	window  time.Duration
	mu      sync.Mutex
	entries map[[32]byte]*list.Element
	expiry  list.List
}

type bucket struct {
	key     [32]byte
	expires time.Time
	count   int
}

var increment = redis.NewScript(`
local count = redis.call("INCR", KEYS[1])
if count == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
return count
`)

func counterKey(tenant, principal, kind string) [32]byte {
	return sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s:%s", kind, len(tenant), tenant, principal))
}

func redisKey(key [32]byte) string {
	return fmt.Sprintf("aisw:moderation:v1:%x", key)
}

func (c *counter) add(ctx context.Context, tenant, principal, kind string) (int, bool) {
	// Never pool unauthenticated traffic or use network addresses as identity.
	// 未鉴权的请求不共享计数，也不以网络地址推断身份。
	if principal == "" {
		return 1, false
	}
	key := counterKey(tenant, principal, kind)
	local := c.addLocal(key)
	if c.client == nil {
		return local, false
	}
	name := redisKey(key)
	n, err := increment.Run(ctx, c.client, []string{name}, c.window.Milliseconds()).Int()
	if err != nil {
		return local, true
	}
	return n, false
}

func (c *counter) addLocal(key [32]byte) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	for c.expiry.Len() > 0 {
		first := c.expiry.Front()
		b := first.Value.(*bucket)
		if now.Before(b.expires) && (len(c.entries) < localCapacity || c.entries[key] != nil) {
			break
		}
		delete(c.entries, b.key)
		c.expiry.Remove(first)
	}
	if elem := c.entries[key]; elem != nil {
		b := elem.Value.(*bucket)
		b.count++
		return b.count
	}
	if c.entries == nil {
		c.entries = make(map[[32]byte]*list.Element)
	}
	b := &bucket{key: key, expires: now.Add(c.window), count: 1}
	c.entries[key] = c.expiry.PushBack(b)
	return 1
}
