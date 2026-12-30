package tunnelserver

import (
	"container/list"
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// This file decides when a request payload travels as its differences from an
// earlier one. What is remembered per payload is a list of hashes, never the
// content (tunnelwire.PayloadIndex); the content is held by the Agent. A wrong
// guess about what the Agent still holds costs one round trip, after which the
// payload is sent whole.
//
// 本文件决定请求 payload 何时以它与早先某个 payload 之差发送。每个 payload 只记住一串哈希，从不
// 记住内容（tunnelwire.PayloadIndex）；内容由 Agent 持有。对 Agent 仍持有什么判断有误时，代价是
// 一个往返，之后整份发送。

const (
	// basesPerScope is how many payloads are remembered for one caller on one
	// node: its main conversation and those of its subagents.
	// basesPerScope 是为一个节点上的一个调用方记住的 payload 数：它的主对话及其子代理的对话。
	basesPerScope = 32
	// baseIndexBytes bounds the memory of all indexes. At 16 bytes per KiB of
	// payload it covers about 2 GiB of payloads.
	// baseIndexBytes 限定所有索引的内存。每 KiB payload 占 16 字节，约可覆盖 2 GiB payload。
	baseIndexBytes = 32 << 20
	// baseTTL is shorter than the Agent's, which starts to count later.
	// baseTTL 短于 Agent 的保留时间，后者开始计时更晚。
	baseTTL = tunnelwire.PayloadBaseTTL - time.Minute
)

// baseScope keeps callers apart: payloads are only ever compared with those of
// the same caller on the same node.
//
// baseScope 隔离调用方：payload 只会与同一节点上同一调用方的 payload 比较。
type baseScope struct {
	nodeID string
	caller [sha256.Size]byte
}

type payloadBase struct {
	scope baseScope
	index *tunnelwire.PayloadIndex
	used  time.Time
}

// payloadBases remembers which payloads each node holds.
// payloadBases 记住每个节点持有哪些 payload。
type payloadBases struct {
	clock runtime.Clock

	mu     sync.Mutex
	scopes map[baseScope][]*list.Element
	// recent orders every base, most recently used first.
	// recent 为所有基准排序，最近使用的在前。
	recent list.List
	bytes  int
}

func newPayloadBases(clock runtime.Clock) *payloadBases {
	return &payloadBases{clock: clock, scopes: map[baseScope][]*list.Element{}}
}

// best returns the base that shares the most with x, or nil.
// best 返回与 x 共有内容最多的基准，没有则返回 nil。
func (b *payloadBases) best(scope baseScope, x *tunnelwire.PayloadIndex) *tunnelwire.PayloadIndex {
	b.mu.Lock()
	b.expireLocked()
	bases := make([]*tunnelwire.PayloadIndex, 0, basesPerScope)
	for _, e := range b.scopes[scope] {
		bases = append(bases, e.Value.(*payloadBase).index)
	}
	b.mu.Unlock()

	var best *tunnelwire.PayloadIndex
	most := 0
	for i, shared := range x.Overlaps(bases) {
		if shared > most {
			best, most = bases[i], shared
		}
	}
	return best
}

// arrived records that the node holds the payload x describes since sent, and
// that it still held base, which may be nil.
//
// arrived 记录节点自 sent 起持有 x 所描述的 payload，且当时仍持有 base（可为 nil）。
func (b *payloadBases) arrived(scope baseScope, x, base *tunnelwire.PayloadIndex, sent time.Time) {
	b.mu.Lock()
	known := slices.Clone(b.scopes[scope])
	b.mu.Unlock()
	indexes := make([]*tunnelwire.PayloadIndex, len(known))
	for i, e := range known {
		indexes[i] = e.Value.(*payloadBase).index
	}
	overlaps := x.Overlaps(indexes)

	b.mu.Lock()
	defer b.mu.Unlock()
	for i, e := range known {
		if !slices.Contains(b.scopes[scope], e) {
			continue // Dropped while the lock was released.
		}
		switch p := e.Value.(*payloadBase); {
		case p.index.Sum == x.Sum || tunnelwire.Supersedes(overlaps[i], p.index.Size()):
			b.dropLocked(e)
		case p.index == base && sent.After(p.used):
			p.used = sent
			b.recent.MoveToFront(e)
		}
	}
	for len(b.scopes[scope]) >= basesPerScope {
		b.dropLocked(slices.MinFunc(b.scopes[scope], func(x, y *list.Element) int {
			return x.Value.(*payloadBase).used.Compare(y.Value.(*payloadBase).used)
		}))
	}
	b.scopes[scope] = append(b.scopes[scope], b.recent.PushFront(&payloadBase{scope: scope, index: x, used: sent}))
	b.bytes += x.MemoryBytes()
	for b.bytes > baseIndexBytes {
		b.dropLocked(b.recent.Back())
	}
}

// missing forgets a base the node turned out not to hold.
// missing 忘掉节点实际并未持有的基准。
func (b *payloadBases) missing(scope baseScope, base *tunnelwire.PayloadIndex) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.scopes[scope] {
		if e.Value.(*payloadBase).index == base {
			b.dropLocked(e)
			return
		}
	}
}

func (b *payloadBases) dropLocked(e *list.Element) {
	p := b.recent.Remove(e).(*payloadBase)
	b.bytes -= p.index.MemoryBytes()
	rest := slices.DeleteFunc(b.scopes[p.scope], func(o *list.Element) bool { return o == e })
	if len(rest) == 0 {
		delete(b.scopes, p.scope)
		return
	}
	b.scopes[p.scope] = rest
}

func (b *payloadBases) expireLocked() {
	now := b.clock.Now()
	for e := b.recent.Back(); e != nil && now.Sub(e.Value.(*payloadBase).used) >= baseTTL; e = b.recent.Back() {
		b.dropLocked(e)
	}
}

// outgoing is one request's payload on its way to a node, over however many
// attempts that takes. It belongs to one goroutine at a time.
//
// outgoing 是一个请求发往节点途中的 payload，不论尝试几次。同一时刻只属于一个协程。
type outgoing struct {
	bases   *payloadBases
	scope   baseScope
	payload []byte
	// index is nil until a slot can use it, and base until a delta was sent.
	// whole is set once the node lacked the base.
	// 在有槽能用上之前 index 为 nil；在发出过增量之前 base 为 nil。节点缺少基准后 whole 置位。
	index *tunnelwire.PayloadIndex
	base  *tunnelwire.PayloadIndex
	sent  time.Time
	whole bool

	encoding  tunnelv1.PayloadEncoding
	wireBytes int
}

// resendsHistory reports whether an operation's payload repeats the earlier
// turns of a conversation.
//
// resendsHistory 报告某操作的 payload 是否重复对话的早先轮次。
func resendsHistory(op tunnelv1.Operation) bool {
	switch op {
	case tunnelv1.Operation_OPERATION_CHAT, tunnelv1.Operation_OPERATION_CHAT_STREAM,
		tunnelv1.Operation_OPERATION_MESSAGES, tunnelv1.Operation_OPERATION_MESSAGES_COUNT_TOKENS:
		return true
	default:
		return false
	}
}

func (s *Server) outgoing(ctx context.Context, req Request) *outgoing {
	o := &outgoing{payload: req.Payload}
	if s.bases != nil && resendsHistory(req.Operation) &&
		len(req.Payload) >= tunnelwire.PayloadCompressionMinBytes && len(req.Payload) <= tunnelwire.MaxPayloadBaseBytes {
		o.bases = s.bases
		o.scope = baseScope{nodeID: req.NodeID, caller: runtime.ChatScopeFrom(ctx).Digest}
	}
	return o
}

// fill puts the payload into h in the smallest form a slot that accepts the
// given encodings can read.
//
// fill 以接受给定编码的槽所能读取的最小形式，把 payload 放入 h。
func (o *outgoing) fill(h *tunnelv1.RequestHeaders, accepted []tunnelv1.PayloadEncoding) {
	o.base = nil
	defer func() { o.encoding, o.wireBytes = h.PayloadEncoding, len(h.Payload) }()
	if o.bases == nil || !slices.Contains(accepted, tunnelv1.PayloadEncoding_PAYLOAD_ENCODING_ZSTD_DELTA) {
		o.index = nil
		h.Payload, h.PayloadEncoding = tunnelwire.EncodePayload(o.payload, accepted)
		return
	}
	if o.index == nil {
		o.index = tunnelwire.IndexPayload(o.payload)
	}
	o.sent = o.bases.clock.Now()
	h.PayloadSha256 = o.index.Sum[:]
	if !o.whole {
		if base := o.bases.best(o.scope, o.index); base != nil {
			if delta, ok := tunnelwire.EncodePayloadDelta(o.payload, o.index, base); ok {
				o.base = base
				h.Payload, h.PayloadEncoding, h.PayloadBase = delta, tunnelv1.PayloadEncoding_PAYLOAD_ENCODING_ZSTD_DELTA, base.Sum[:]
				return
			}
		}
	}
	h.Payload, h.PayloadEncoding = tunnelwire.EncodePayload(o.payload, accepted)
}

// answered records the node's first answer, which proves that it holds the
// payload now.
//
// answered 记录节点的首个应答，它证明节点现已持有该 payload。
func (o *outgoing) answered() {
	if o.index != nil {
		o.bases.arrived(o.scope, o.index, o.base, o.sent)
		o.index = nil
	}
}

// refused reports whether the node answered that it lacks the base, in which
// case the next attempt sends the payload whole.
//
// refused 报告节点是否应答它缺少基准；若是，下一次尝试会整份发送。
func (o *outgoing) refused() bool {
	if o.base == nil {
		return false
	}
	o.bases.missing(o.scope, o.base)
	o.base, o.whole = nil, true
	return true
}
