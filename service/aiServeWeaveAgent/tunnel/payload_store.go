package tunnel

import (
	"crypto/sha256"
	"sync"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/tunnelwire"
)

// This file holds recent request payloads in memory, so that the next turn of a
// conversation needs to carry only what is new (tunnelwire.PayloadIndex). It is
// never written to disk. Losing an entry costs one round trip: the Gateway is
// told and sends the payload whole.
//
// 本文件在内存中保存近期的请求 payload，使对话的下一轮只需携带新增内容
// （tunnelwire.PayloadIndex）。它从不落盘。丢失一项的代价是一个往返：Gateway 得知后会整份发送
// 该 payload。

const (
	// payloadStoreBytes bounds the memory held. The payload closest to its
	// expiry goes first: superseded ones in the order that happened, then the
	// least recently used.
	// payloadStoreBytes 限定占用的内存；最接近到期的 payload 最先被丢弃：先按被取代的先后，再按
	// 最久未使用。
	payloadStoreBytes = 64 << 20
	// supersededPayloadTTL is what a payload has left once a later one contains
	// it. A request sent before the Gateway knew may still refer to it.
	// supersededPayloadTTL 是一个 payload 被后来者包含之后剩余的时间。Gateway 得知之前发出的
	// 请求仍可能引用它。
	supersededPayloadTTL = time.Minute
)

type payloadStore struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]*storedPayload
	bytes   int
	// purge runs at or before the next expiry, so an idle Agent does not keep
	// content past its time. It is nil while nothing is stored.
	// purge 不晚于下一次到期运行，使空闲的 Agent 不会超时保留内容。没有内容时为 nil。
	purge *time.Timer
}

type storedPayload struct {
	payload []byte
	expires time.Time
}

func newPayloadStore() *payloadStore {
	return &payloadStore{entries: map[[sha256.Size]byte]*storedPayload{}}
}

// decode returns the payload h carries, rebuilding it from a held one when it is
// a delta, and holds it when the Gateway asked for that. The result is shared
// with the store and must not be modified.
//
// decode 返回 h 携带的 payload：若是增量，则依据持有的 payload 重建；Gateway 有要求时持有它。
// 结果与存储共享，不得修改。
func (s *payloadStore) decode(h *tunnelv1.RequestHeaders) ([]byte, error) {
	var sum [sha256.Size]byte
	keep := len(h.GetPayloadSha256()) == len(sum)
	copy(sum[:], h.GetPayloadSha256())

	if h.GetPayloadEncoding() != tunnelv1.PayloadEncoding_PAYLOAD_ENCODING_ZSTD_DELTA {
		payload, err := tunnelwire.DecodePayload(h.GetPayload(), h.GetPayloadEncoding())
		if err == nil && keep {
			s.put(sum, payload)
		}
		return payload, err
	}

	var name [sha256.Size]byte
	copy(name[:], h.GetPayloadBase())
	base := s.get(name)
	if base == nil {
		return nil, tunnelwire.PayloadBaseMissing()
	}
	payload, copied, err := tunnelwire.DecodePayloadDelta(h.GetPayload(), base, h.GetPayloadSha256())
	if err != nil {
		return nil, err
	}
	s.put(sum, payload)
	if name != sum && tunnelwire.Supersedes(copied, len(base)) {
		s.supersede(name)
	}
	return payload, nil
}

// get returns a held payload and renews it, or nil.
// get 返回持有的 payload 并为其续期；没有则返回 nil。
func (s *payloadStore) get(sum [sha256.Size]byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now := s.entries[sum], time.Now()
	if p == nil || !now.Before(p.expires) {
		return nil
	}
	p.expires = now.Add(tunnelwire.PayloadBaseTTL)
	return p.payload
}

func (s *payloadStore) put(sum [sha256.Size]byte, payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(sum)
	s.entries[sum] = &storedPayload{payload: payload, expires: time.Now().Add(tunnelwire.PayloadBaseTTL)}
	s.bytes += len(payload)
	s.scheduleLocked()
}

// supersede shortens the life of a payload that a later one contains.
// supersede 缩短被后来者包含的 payload 的保留时间。
func (s *payloadStore) supersede(sum [sha256.Size]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.entries[sum]; p != nil {
		p.expires = time.Now().Add(supersededPayloadTTL)
		s.scheduleLocked()
	}
}

func (s *payloadStore) dropLocked(sum [sha256.Size]byte) {
	if p := s.entries[sum]; p != nil {
		delete(s.entries, sum)
		s.bytes -= len(p.payload)
	}
}

// scheduleLocked drops what has expired or does not fit and arranges the next
// purge.
//
// scheduleLocked 丢弃已到期或放不下的内容，并安排下一次清理。
func (s *payloadStore) scheduleLocked() {
	if s.purge != nil {
		s.purge.Stop()
		s.purge = nil
	}
	now := time.Now()
	for len(s.entries) > 0 {
		var sum [sha256.Size]byte
		var next time.Time
		for candidate, p := range s.entries {
			if next.IsZero() || p.expires.Before(next) {
				sum, next = candidate, p.expires
			}
		}
		if s.bytes <= payloadStoreBytes && now.Before(next) {
			s.purge = time.AfterFunc(next.Sub(now), func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.scheduleLocked()
			})
			return
		}
		s.dropLocked(sum)
	}
}
