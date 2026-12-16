package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"
)

// A local log label only. No session table, persistent key or routing decision.
// 仅供单副本日志短时关联，不保存会话表，不参与路由或续接。
type nativeSessionLabels struct {
	mu    sync.Mutex
	since time.Time
	key   [32]byte
}

func (l *nativeSessionLabels) tag(now time.Time, identity Identity, session string) string {
	principal := nativePrincipal(identity)
	if session == "" || principal == "" || identity.TenantID == "" {
		return ""
	}
	l.mu.Lock()
	if l.since.IsZero() || now.Before(l.since) || now.Sub(l.since) >= time.Hour {
		rand.Read(l.key[:])
		l.since = now
	}
	key := l.key
	l.mu.Unlock()
	mac := hmac.New(sha256.New, key[:])
	var length [8]byte
	for _, part := range []string{identity.TenantID, principal, session} {
		binary.BigEndian.PutUint64(length[:], uint64(len(part)))
		mac.Write(length[:])
		mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

type nativeCacheStats struct {
	plain, read, create, five, hour int
	known, ttlKnown                 bool
	ratio                           float64
}

// Only JSON numbers explicitly reported on every contributing iteration
// are useful for a hit ratio. Billing and the public response are untouched.
// 缺项与显式 0 分开处理，迭代用量与外层汇总绝不重复计入。
func nativeCacheDiagnostics(raw map[string]any) nativeCacheStats {
	unknown := nativeCacheStats{ratio: -1}
	stats := nativeCacheStats{known: true, ttlKnown: true, ratio: -1}
	count := func(item map[string]any, key string) (int, bool) {
		n, ok := item[key].(float64)
		return int(n), ok && n >= 0 && n < 1<<53 && float64(int(n)) == n
	}
	var total int
	add := func(item map[string]any) bool {
		input, a := count(item, "input_tokens")
		read, b := count(item, "cache_read_input_tokens")
		create, c := count(item, "cache_creation_input_tokens")
		if !a || !b || !c {
			return false
		}
		var ok bool
		total, ok = addCounts(total, input, read, create)
		if !ok {
			return false
		}
		stats.plain += input
		stats.read += read
		stats.create += create
		ttl, _ := item["cache_creation"].(map[string]any)
		five, f := count(ttl, "ephemeral_5m_input_tokens")
		hour, h := count(ttl, "ephemeral_1h_input_tokens")
		if !f || !h || five > create || hour != create-five {
			stats.ttlKnown = false
		} else {
			stats.five += five
			stats.hour += hour
		}
		return true
	}
	iterations, ok := raw["iterations"].([]any)
	if !ok && raw["iterations"] != nil {
		return unknown
	}
	if len(iterations) == 0 {
		if !add(raw) {
			return unknown
		}
	} else {
		for _, iteration := range iterations {
			item, _ := iteration.(map[string]any)
			if !add(item) {
				return unknown
			}
		}
	}
	if total > 0 {
		stats.ratio = float64(stats.read) / float64(total)
	}
	return stats
}

type nativeRoundDiagnostics struct {
	complete     bool
	firstContent time.Duration
	calls        int
	cache        nativeCacheStats
}

func (d *nativeRoundDiagnostics) log(logger *slog.Logger, requestID string, req anthropicMessagesRequest) {
	attrs := []any{"request_id", requestID, "model", req.Model, "stream", req.Stream, "guarded", len(req.Safeguards) > 0,
		"message_count", len(req.Messages), "tool_count", len(req.Tools), "tool_call_count", d.calls, "completed", d.complete}
	if req.sessionTag != "" {
		attrs = append(attrs, "native_session", req.sessionTag)
	}
	if d.firstContent > 0 {
		attrs = append(attrs, "first_content_ms", d.firstContent.Milliseconds())
	}
	c := d.cache
	if !c.known {
		attrs = append(attrs, "cache_usage", "unknown")
	} else {
		attrs = append(attrs, "cache_usage", "reported", "input_tokens", c.plain, "cache_read_input_tokens", c.read, "cache_creation_input_tokens", c.create)
		if c.ttlKnown {
			attrs = append(attrs, "ephemeral_5m_input_tokens", c.five, "ephemeral_1h_input_tokens", c.hour)
		}
		if c.ratio >= 0 {
			attrs = append(attrs, "cache_read_ratio", c.ratio)
		}
	}
	logger.Info("Claude native round", attrs...)
}
