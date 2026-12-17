package cliagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

// Immutable conversion results only. The normal per-request byte budget and
// cache marker projection still run for every use, including hits.
type documentCache struct {
	mu      sync.Mutex
	entries map[[32]byte]*cachedDocument
	bytes   int
	closed  bool
}
type cachedDocument struct {
	parts []attachments.Part
	size  int
	timer *time.Timer
	until time.Time
}

func (c *documentCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for _, v := range c.entries {
		v.timer.Stop()
	}
	clear(c.entries)
	c.bytes = 0
}

func (r *Runtime) convertDocument(ctx context.Context, req runtime.MessagesRequest, part attachments.Part, raw json.RawMessage) ([]attachments.Part, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := r.provider.documents
	if c == nil || req.TenantID == "" || req.KeyID == "" {
		return r.attachments.Convert(ctx, part, true)
	}
	scope, _ := json.Marshal([]string{req.TenantID, req.KeyID})
	hash := sha256.New()
	hash.Write(scope)
	hash.Write(raw)
	var key [32]byte
	hash.Sum(key[:0])
	c.mu.Lock()
	entry := c.entries[key]
	c.mu.Unlock()
	if entry != nil && time.Now().Before(entry.until) {
		return entry.parts, nil
	}
	parts, err := r.attachments.Convert(ctx, part, true)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, p := range parts {
		n += len(p.Type) + len(p.Title) + len(p.Text) + 128
		if p.Source != nil {
			n += len(p.Source.Data) + len(p.Source.MediaType)
		}
	}
	c.put(key, parts, n)
	return parts, nil
}

func (c *documentCache) put(key [32]byte, parts []attachments.Part, n int) {
	const budget = 16 << 20
	const ttl = 5 * time.Minute
	if n > budget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.entries[key] != nil {
		return
	}
	if c.entries == nil {
		c.entries = make(map[[32]byte]*cachedDocument)
	}
	for c.bytes+n > budget || len(c.entries) >= 32 {
		var oldest [32]byte
		for k, e := range c.entries {
			if c.entries[oldest] == nil || e.until.Before(c.entries[oldest].until) {
				oldest = k
			}
		}
		c.entries[oldest].timer.Stop()
		c.bytes -= c.entries[oldest].size
		delete(c.entries, oldest)
	}
	entry := &cachedDocument{parts: parts, size: n, until: time.Now().Add(ttl)}
	c.entries[key] = entry
	c.bytes += n
	entry.timer = time.AfterFunc(ttl, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[key] == entry {
			delete(c.entries, key)
			c.bytes -= entry.size
		}
	})
}
