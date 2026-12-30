package tunnelwire

import (
	"crypto/sha256"
	"errors"
	"hash/maphash"
	"math/rand/v2"
	"time"

	"google.golang.org/protobuf/proto"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
)

// Request payloads as differences. Every turn of a conversation resends all the
// turns before it, so compression alone still ships hundreds of KB that the
// Agent received a minute ago. The Agent therefore holds recent payloads in
// memory, and the Gateway sends a later one as references into an earlier one
// plus the bytes that are new.
//
// The Gateway keeps no payload for this. It cuts each one into chunks at places
// decided by the content, so an insertion moves the boundaries around it and no
// others, and remembers only a hash and a position per chunk (PayloadIndex).
//
// 请求 payload 的增量形式。对话每一轮都重发此前所有轮次，仅靠压缩，仍要发送 Agent 一分钟前刚
// 收到过的几百 KB。因此 Agent 在内存中持有近期的 payload，Gateway 把后来的 payload 发成对早先
// 某个 payload 的引用，加上新增的字节。
//
// Gateway 不为此保存任何 payload。它在由内容决定的位置把每个 payload 切成块，插入只会移动其
// 附近的边界而不影响其他，并且每块只记住一个哈希与位置（PayloadIndex）。

// MaxPayloadBaseBytes is the largest payload that may serve as a base, so one
// conversation cannot push all others out of the Agent's memory. A larger one
// travels whole.
//
// MaxPayloadBaseBytes 是可作为基准的最大 payload，使一段对话不会把其他对话全部挤出 Agent
// 内存。更大的 payload 整份发送。
const MaxPayloadBaseBytes = 16 << 20

// PayloadBaseTTL is how long the Agent holds a payload that nothing refers to.
// It covers the pauses inside a turn and short ones between turns.
//
// PayloadBaseTTL 是 Agent 持有未被引用的 payload 的时长，足以覆盖一轮之内的停顿与轮次之间的
// 短暂停顿。
const PayloadBaseTTL = 10 * time.Minute

// ErrPayloadBaseMissing is the cause of the error an Agent answers with when it
// does not hold the base a payload refers to. The request did not run, and the
// Gateway sends it again whole.
//
// ErrPayloadBaseMissing 是 Agent 不持有 payload 所引用的基准时应答的错误原因。请求没有执行，
// Gateway 会整份重发。
var ErrPayloadBaseMissing = errors.New("tunnelwire: payload base missing")

// Chunk sizes. Every edit costs about one chunk of resent bytes, and every
// chunk costs the Gateway 16 bytes to remember.
//
// 块大小。每处修改约多发一个块的字节，而每个块让 Gateway 多记 16 字节。
const (
	chunkMinBytes = 256
	chunkMaxBytes = 8 << 10
	// chunkMask selects the 10 top bits, for a boundary every 1 KiB on average.
	// chunkMask 取最高 10 位，平均每 1 KiB 一个边界。
	chunkMask = uint64(1<<10-1) << 54
)

// gear maps each byte to a random word. Shifting a hash left once per byte
// makes it depend on the last 64 bytes only.
//
// gear 把每个字节映射为一个随机字。哈希每个字节左移一位，因此只取决于最近 64 个字节。
var gear = func() (table [256]uint64) {
	r := rand.New(rand.NewPCG(0x9e3779b97f4a7c15, 0xbf58476d1ce4e5b9))
	for i := range table {
		table[i] = r.Uint64()
	}
	return table
}()

// chunkSeed keys the chunk hashes, so no caller can construct two chunks that
// collide. They never leave this process.
//
// chunkSeed 是块哈希的密钥，使调用方无法构造出相撞的两个块。这些哈希从不离开本进程。
var chunkSeed = maphash.MakeSeed()

// PayloadIndex describes a payload well enough to express another one as
// differences from it, without holding any of its content.
//
// PayloadIndex 对一个 payload 的描述足以把另一个 payload 表示为与它的差异，但不含其任何内容。
type PayloadIndex struct {
	// Sum is the SHA-256 of the payload and its name on the wire.
	// Sum 是 payload 的 SHA-256，也是它在线上的名字。
	Sum    [sha256.Size]byte
	size   int
	chunks []payloadChunk
}

type payloadChunk struct {
	hash           uint64
	offset, length uint32
}

// IndexPayload describes payload, which must not exceed MaxTunnelMessageBytes.
//
// IndexPayload 描述 payload，它不得超过 MaxTunnelMessageBytes。
func IndexPayload(payload []byte) *PayloadIndex {
	x := &PayloadIndex{
		Sum:    sha256.Sum256(payload),
		size:   len(payload),
		chunks: make([]payloadChunk, 0, len(payload)>>10+1),
	}
	start := 0
	var h uint64
	for i, b := range payload {
		h = h<<1 + gear[b]
		n := i + 1 - start
		if (n < chunkMinBytes || h&chunkMask != 0) && n < chunkMaxBytes && i+1 < len(payload) {
			continue
		}
		x.chunks = append(x.chunks, payloadChunk{
			hash:   maphash.Bytes(chunkSeed, payload[start:i+1]),
			offset: uint32(start),
			length: uint32(n),
		})
		start, h = i+1, 0
	}
	return x
}

// Size is the length of the payload.
// Size 是 payload 的长度。
func (x *PayloadIndex) Size() int { return x.size }

// MemoryBytes is about how much memory x takes.
// MemoryBytes 是 x 大约占用的内存。
func (x *PayloadIndex) MemoryBytes() int { return 128 + 16*cap(x.chunks) }

// Overlaps returns how many bytes of each base also occur in x.
//
// Overlaps 返回每个 base 中有多少字节也出现在 x 中。
func (x *PayloadIndex) Overlaps(bases []*PayloadIndex) []int {
	found := make(map[uint64]struct{}, len(x.chunks))
	for _, c := range x.chunks {
		found[c.hash] = struct{}{}
	}
	overlaps := make([]int, len(bases))
	for i, base := range bases {
		for _, c := range base.chunks {
			if _, ok := found[c.hash]; ok {
				overlaps[i] += int(c.length)
			}
		}
	}
	return overlaps
}

// Supersedes reports whether a payload that contains shared of a base's size
// bytes serves later payloads at least as well as the base does. That is every
// next turn of a conversation, so each one takes the place of the last. Both
// ends go by it: the Gateway stops naming such a base and the Agent soon drops
// it.
//
// Supersedes 报告一个包含了某基准 size 字节中 shared 字节的 payload，对后续 payload 是否至少
// 与该基准同样好用。对话的每个下一轮都是如此，因此每一轮取代上一轮。两端都以此为准：Gateway
// 不再引用这样的基准，Agent 也很快丢弃它。
func Supersedes(shared, size int) bool { return shared >= size-size/8 }

// EncodePayloadDelta returns payload, which x describes, as a zstd frame of its
// differences from base. It returns false when less than half of payload occurs
// in base, where sending it whole costs little more.
//
// EncodePayloadDelta 把 x 所描述的 payload 编码为它与 base 之差的 zstd 帧。payload 出现在 base
// 中的部分不足一半时返回 false：此时整份发送也多不了多少。
func EncodePayloadDelta(payload []byte, x, base *PayloadIndex) ([]byte, bool) {
	at := make(map[uint64]int, len(base.chunks))
	for i, c := range base.chunks {
		at[c.hash] = i
	}
	delta := &tunnelv1.PayloadDelta{}
	var last *tunnelv1.PayloadSegment
	copied := 0
	next := 0 // the base chunk that continues the current run
	for _, c := range x.chunks {
		i, ok := next, next < len(base.chunks) && base.chunks[next].hash == c.hash
		if !ok {
			i, ok = at[c.hash]
		}
		if !ok {
			if last == nil {
				last = &tunnelv1.PayloadSegment{}
				delta.Segments = append(delta.Segments, last)
			}
			last.Literal = append(last.Literal, payload[c.offset:c.offset+c.length]...)
			continue
		}
		copied += int(c.length)
		from := base.chunks[i]
		if last == nil || len(last.Literal) > 0 || last.Offset+last.Length != from.offset {
			last = &tunnelv1.PayloadSegment{Offset: from.offset}
			delta.Segments = append(delta.Segments, last)
		}
		last.Length += from.length
		next = i + 1
	}
	if copied < len(payload)/2 {
		return nil, false
	}
	raw, err := proto.Marshal(delta)
	if err != nil {
		return nil, false
	}
	enc, err := zstdEncoder()
	if err != nil {
		return nil, false
	}
	return enc.EncodeAll(raw, make([]byte, 0, len(raw)/2)), true
}

// DecodePayloadDelta rebuilds the payload whose SHA-256 is sum from base. It
// also returns how many bytes came from base. A result with another hash is
// reported as ErrPayloadBaseMissing, since a whole payload is the remedy for it
// too.
//
// DecodePayloadDelta 依据 base 重建 SHA-256 为 sum 的 payload，并返回其中来自 base 的字节数。
// 结果的哈希不符时报告为 ErrPayloadBaseMissing，因为整份重发同样能补救。
func DecodePayloadDelta(encoded, base, sum []byte) (payload []byte, copied int, err error) {
	raw, err := DecodePayload(encoded, tunnelv1.PayloadEncoding_PAYLOAD_ENCODING_ZSTD)
	if err != nil {
		return nil, 0, err
	}
	invalid := &runtime.RuntimeError{Code: runtime.ErrorProtocol, Message: "invalid request payload delta"}
	delta := &tunnelv1.PayloadDelta{}
	if proto.Unmarshal(raw, delta) != nil {
		return nil, 0, invalid
	}
	size := 0
	for _, s := range delta.GetSegments() {
		if uint64(s.GetOffset())+uint64(s.GetLength()) > uint64(len(base)) {
			return nil, 0, invalid
		}
		copied += int(s.GetLength())
		size += int(s.GetLength()) + len(s.GetLiteral())
		// Checked per segment: a few bytes on the wire can name the same large
		// range over and over.
		// 逐段检查：线上寥寥几字节就能反复引用同一大段。
		if size > MaxTunnelMessageBytes {
			return nil, 0, invalid
		}
	}
	payload = make([]byte, 0, size)
	for _, s := range delta.GetSegments() {
		payload = append(payload, base[s.GetOffset():s.GetOffset()+s.GetLength()]...)
		payload = append(payload, s.GetLiteral()...)
	}
	if got := sha256.Sum256(payload); string(got[:]) != string(sum) {
		return nil, 0, PayloadBaseMissing()
	}
	return payload, copied, nil
}

// PayloadBaseMissing is the error carrying ErrPayloadBaseMissing.
// PayloadBaseMissing 是携带 ErrPayloadBaseMissing 的错误。
func PayloadBaseMissing() error {
	return &runtime.RuntimeError{
		Code:    runtime.ErrorProtocol,
		Message: "the request refers to a payload this node no longer holds",
		Cause:   ErrPayloadBaseMissing,
	}
}
