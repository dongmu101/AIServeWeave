package claudecode

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"sync"

	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

// attachmentCacheBudget bounds the converted content one runtime keeps. It is
// memory for reuse, not a request limit: a conversion that does not fit is
// still returned, only not kept, and older entries are evicted first.
// attachmentCacheBudget 限制一个运行时保留的转换结果总量。它是复用所占的内存，不是请求上限：
// 放不下的转换结果照常返回，只是不保留；先淘汰最久未用的条目。
const attachmentCacheBudget = 64 << 20

// attachmentCache shares converted attachments across the rounds and sessions
// of one runtime. A native round runs in a session of its own, and a rebuilt
// or recovered bridge session renders the whole history again, so without it
// every round would convert each document and video of the history anew.
// Entries are keyed by the caller's tenant as well as the content: a hit is
// faster than a conversion, and that timing must not tell one tenant what
// another converted. Concurrent requests for one entry share one conversion.
//
// attachmentCache 在一个运行时的各回合与会话之间共享附件转换结果。原生回合各自使用独立会话，
// 重建或恢复的桥接会话也会重新渲染完整历史；没有它，每个回合都会把历史中的文档与视频重新转换
// 一遍。条目按内容和调用方租户共同区分：命中比转换快，这种时间差不能让一个租户得知另一个租户
// 转换过什么。对同一条目的并发请求共享一次转换。
type attachmentCache struct {
	mu       sync.Mutex
	budget   int
	size     int
	order    *list.List // most recently used first / 最近使用的在前
	entries  map[[32]byte]*list.Element
	inflight map[[32]byte]*attachmentCall
}

type attachmentEntry struct {
	key    [32]byte
	blocks []messageBlock
	size   int
}

type attachmentCall struct {
	done   chan struct{}
	blocks []messageBlock
	err    error
}

func newAttachmentCache(budget int) *attachmentCache {
	return &attachmentCache{budget: budget, order: list.New(), entries: make(map[[32]byte]*list.Element), inflight: make(map[[32]byte]*attachmentCall)}
}

// attachmentKey identifies one conversion: the tenant, the tool flag and every
// field of the part. Fields are length-prefixed so no two parts collide.
// attachmentKey 标识一次转换：租户、是否工具结果以及内容块的全部字段。各字段带长度前缀，
// 不同内容块不会得到相同的键。
func attachmentKey(tenant string, part attachments.Part, tool bool) [32]byte {
	h := sha256.New()
	write := func(h hash.Hash, s string) {
		_ = binary.Write(h, binary.BigEndian, uint64(len(s)))
		_, _ = h.Write([]byte(s))
	}
	write(h, tenant)
	write(h, part.Type)
	write(h, part.Text)
	write(h, part.Title)
	if part.Source != nil {
		write(h, "source")
		write(h, part.Source.Type)
		write(h, part.Source.MediaType)
		write(h, part.Source.Data)
	}
	if tool {
		write(h, "tool")
	}
	var key [32]byte
	h.Sum(key[:0])
	return key
}

// convert returns the content kept for key, or runs convert, which reports the
// content and its encoded size, and keeps a success. A caller waiting on
// another's conversion retries with its own context when that one was
// canceled; any other failure is shared, and failures are never kept.
// A nil cache converts every time.
//
// convert 返回 key 已保留的内容，否则执行 convert（返回内容及其编码大小）并保留成功结果。
// 等待他人转换的调用方在对方被取消时用自己的 context 重试；其他失败共享给等待者，失败从不保留。
// nil 缓存每次都转换。
func (c *attachmentCache) convert(ctx context.Context, key [32]byte, convert func(context.Context) ([]messageBlock, int, error)) ([]messageBlock, error) {
	if c == nil {
		blocks, _, err := convert(ctx)
		return blocks, err
	}
	for {
		c.mu.Lock()
		if element, ok := c.entries[key]; ok {
			c.order.MoveToFront(element)
			blocks := element.Value.(*attachmentEntry).blocks
			c.mu.Unlock()
			return blocks, nil
		}
		if call, ok := c.inflight[key]; ok {
			c.mu.Unlock()
			select {
			case <-call.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if call.err == nil {
				return call.blocks, nil
			}
			if (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) && ctx.Err() == nil {
				continue
			}
			return nil, call.err
		}
		call := &attachmentCall{done: make(chan struct{})}
		c.inflight[key] = call
		c.mu.Unlock()
		blocks, size, err := convert(ctx)
		c.mu.Lock()
		delete(c.inflight, key)
		if err == nil {
			c.storeLocked(key, blocks, size)
		}
		call.blocks, call.err = blocks, err
		close(call.done)
		c.mu.Unlock()
		return blocks, err
	}
}

func (c *attachmentCache) storeLocked(key [32]byte, blocks []messageBlock, size int) {
	if _, ok := c.entries[key]; ok || size > c.budget {
		return
	}
	for c.size+size > c.budget {
		oldest := c.order.Back()
		entry := oldest.Value.(*attachmentEntry)
		c.order.Remove(oldest)
		delete(c.entries, entry.key)
		c.size -= entry.size
	}
	c.entries[key] = c.order.PushFront(&attachmentEntry{key: key, blocks: blocks, size: size})
	c.size += size
}

// len reports the number of kept conversions.
// len 返回保留的转换结果数量。
func (c *attachmentCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
