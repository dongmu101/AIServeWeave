package claudecode

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// startupCache reuses, across the rounds of one runtime, the answers to the
// start-up requests every CLI process waits on before it sends its model
// request: GET /api/claude_code/policy_limits and the feature-flag
// evaluation POST /api/eval/… (or /api/eval-authed/…). Each round's CLI is a
// new process, so without it every round pays those upstream round trips in
// series.
//
// A hit returns locally without extending the lifetime of the entry. Only
// the next CLI request after expiry can fetch a new answer. The key covers
// method, path, query, every end-to-end request header — including the credential, so accounts and
// tokens never share an entry — and the body, with the evaluation's
// per-process attributes.sessionId removed. Anything the cache cannot
// handle takes the original path, so the cache adds no failure of its own.
//
// startupCache 在同一运行时的各回合之间复用 CLI 进程发模型请求前必须等待的启动请求答复：
// GET /api/claude_code/policy_limits 与功能开关求值 POST /api/eval/…（或 /api/eval-authed/…）。每个回合的 CLI
// 都是新进程，没有缓存时每个回合都要串行付这几次上游往返。
//
// 命中时只返回缓存的答复，不延长有效期。过期后等下一次 CLI 请求再向上游取值。
// 缓存键覆盖方法、路径、查询串、全部端到端请求头（包括凭据，因此不同账户与 token 从不共用条目）以及请求体，其中去掉求值
// 请求里每个进程不同的 attributes.sessionId。缓存处理不了的请求一律走原路径，缓存因此
// 不引入自己的失败。
type startupCache struct {
	now   func() time.Time
	mu    sync.Mutex
	items map[[sha256.Size]byte]*startupEntry
	// seen holds each family's most recent request parts, for miss reasons.
	// seen 保存每个类别最近一个请求的各部分摘要，用于说明未命中原因。
	seen map[string]map[string][sha256.Size]byte
}

type startupEntry struct {
	status  int
	header  http.Header
	body    []byte
	fetched time.Time
}

const (
	// The lifetime starts when the upstream answer is stored.
	// 从保存上游答复时开始计算有效期。
	startupCacheMaxAge = 10 * time.Minute
	// maxStartupAnswerBytes bounds the body of an answer kept in the cache;
	// a larger one is relayed as before and not cached.
	// maxStartupAnswerBytes 限定缓存中单个答复的响应体大小；更大的答复照常转发且不缓存。
	maxStartupAnswerBytes = 1 << 20
)

func newStartupCache() *startupCache {
	return &startupCache{
		now:   time.Now,
		items: make(map[[sha256.Size]byte]*startupEntry),
		seen:  make(map[string]map[string][sha256.Size]byte),
	}
}

// close drops cached data and prevents in-flight requests from repopulating it.
// close 清空缓存，并阻止尚未结束的请求重新写入。
func (c *startupCache) close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items, c.seen = nil, nil
}

// startupRequest is a start-up request the cache handles: its key, the
// family it belongs to, and a digest of each of its parts, kept so a miss can
// name the parts that differ from the family's previous request.
// startupRequest 是缓存处理的启动请求：缓存键、所属类别，以及各组成部分的摘要；保存摘要
// 是为了在未命中时说出与同类别上一个请求不同的部分。
type startupRequest struct {
	key    [sha256.Size]byte
	family string
	parts  map[string][sha256.Size]byte
}

// newStartupRequest describes a decrypted upstreamAPIHost request whose
// whole body is body, and returns false for a request the cache does not
// handle.
// newStartupRequest 描述完整请求体为 body 的解密后 upstreamAPIHost 请求；缓存不处理的
// 请求返回 false。
func newStartupRequest(r *http.Request, body []byte) (startupRequest, bool) {
	req := startupRequest{parts: make(map[string][sha256.Size]byte)}
	path := r.URL.Path
	evalFamily := func(prefix string) bool {
		return r.Method == http.MethodPost && strings.HasPrefix(path, prefix) && len(path) > len(prefix)
	}
	var doc map[string]any
	switch {
	case r.Method == http.MethodGet && path == "/api/claude_code/policy_limits":
		if len(body) != 0 {
			return req, false
		}
		req.family = "policy_limits"
	case evalFamily("/api/eval/"), evalFamily("/api/eval-authed/"):
		if r.Header.Get("Content-Encoding") != "" {
			return req, false
		}
		var ok bool
		if body, doc, ok = normalizeEvalBody(body); !ok {
			return req, false
		}
		req.family = strings.Split(strings.TrimPrefix(path, "/api/"), "/")[0]
	default:
		return req, false
	}
	header := r.Header.Clone()
	stripHop(header)
	header.Del("Content-Length")
	header.Del("Accept-Encoding")
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, http.CanonicalHeaderKey(name))
	}
	sort.Strings(names)
	h := sha256.New()
	write := func(s string) {
		_, _ = io.WriteString(h, s)
		_, _ = h.Write([]byte{0})
	}
	write(r.Method)
	write(path)
	write(r.URL.RawQuery)
	req.parts["path"] = sha256.Sum256([]byte(path))
	req.parts["query"] = sha256.Sum256([]byte(r.URL.RawQuery))
	for _, name := range names {
		write(name)
		values := header.Values(name)
		for _, value := range values {
			write(value)
		}
		req.parts["header:"+name] = sha256.Sum256([]byte(strings.Join(values, "\x00")))
	}
	write("")
	_, _ = h.Write(body)
	copy(req.key[:], h.Sum(nil))
	for name, value := range doc {
		if attributes, ok := value.(map[string]any); ok && name == "attributes" {
			for attr, v := range attributes {
				encoded, _ := json.Marshal(v)
				req.parts["attributes."+attr] = sha256.Sum256(encoded)
			}
			continue
		}
		encoded, _ := json.Marshal(value)
		req.parts["body:"+name] = sha256.Sum256(encoded)
	}
	return req, true
}

// normalizeEvalBody removes attributes.sessionId, which differs in every
// CLI process, and re-encodes the document with sorted keys.
// normalizeEvalBody 去掉每个 CLI 进程都不同的 attributes.sessionId，并按键排序重新编码文档。
func normalizeEvalBody(body []byte) ([]byte, map[string]any, bool) {
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || doc == nil {
		return nil, nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, nil, false
	}
	if attributes, ok := doc["attributes"].(map[string]any); ok {
		delete(attributes, "sessionId")
	}
	out, err := json.Marshal(doc)
	return out, doc, err == nil
}

// cacheableStartupStatus reports whether an answer with status is kept:
// success, not modified, and policy_limits' "no policy" 404.
// cacheableStartupStatus 判断该状态码的答复是否缓存：成功、未修改，以及 policy_limits
// 表示“没有策略”的 404。
func cacheableStartupStatus(status int) bool {
	return status == http.StatusOK || status == http.StatusNotModified || status == http.StatusNotFound
}

// maxMissParts bounds how many differing part names a miss reports.
// maxMissParts 限定一次未命中报告的不同部分名称个数。
const maxMissParts = 8

// lookup returns the entry for req when it is fresh enough to serve, or
// else why there is none: "first" for the family's first request, "stale"
// for an entry past startupCacheMaxAge, "differs=<names>" for the parts —
// names only, never values — that differ from the family's previous
// request, and "not_cached" when nothing differs but no answer was kept.
// lookup 在条目足够新、可以使用时返回它，否则返回原因："first" 表示该类别的第一个请求，
// "stale" 表示条目已超过 startupCacheMaxAge，"differs=<名称>" 列出与同类别上一个请求不同的
// 部分（只有名称，从不含值），"not_cached" 表示没有不同之处但没有保存答复。
func (c *startupCache) lookup(req startupRequest) (*startupEntry, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return nil, "not_cached"
	}
	previous, seen := c.seen[req.family]
	c.seen[req.family] = req.parts
	entry, ok := c.items[req.key]
	if ok && c.now().Sub(entry.fetched) <= startupCacheMaxAge {
		return entry, ""
	}
	if ok {
		delete(c.items, req.key)
		return nil, "stale"
	}
	if !seen {
		return nil, "first"
	}
	var differs []string
	for name, digest := range req.parts {
		if previous[name] != digest {
			differs = append(differs, name)
		}
	}
	for name := range previous {
		if _, ok := req.parts[name]; !ok {
			differs = append(differs, name)
		}
	}
	if len(differs) == 0 {
		return nil, "not_cached"
	}
	sort.Strings(differs)
	if len(differs) > maxMissParts {
		differs = append(differs[:maxMissParts], "…")
	}
	return nil, "differs=" + strings.Join(differs, ",")
}

// store keeps an upstream answer, or removes the entry when status is not
// cached.
// store 保存上游答复；状态码不缓存时删除条目。
func (c *startupCache) store(key [sha256.Size]byte, status int, header http.Header, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return
	}
	if !cacheableStartupStatus(status) || len(body) > maxStartupAnswerBytes {
		delete(c.items, key)
		return
	}
	kept := header.Clone()
	stripHop(kept)
	kept.Del("Content-Length")
	kept.Del("Set-Cookie")
	now := c.now()
	// An entry past startupCacheMaxAge is never served again; one whose key
	// will not recur (a rotated token, a new CLI version) would otherwise
	// stay until the runtime closes.
	// 超过 startupCacheMaxAge 的条目不会再被使用；键不会再出现的条目（token 已轮换、CLI
	// 已升级）否则会一直保留到运行时关闭。
	for k, entry := range c.items {
		if now.Sub(entry.fetched) > startupCacheMaxAge {
			delete(c.items, k)
		}
	}
	c.items[key] = &startupEntry{status: status, header: kept, body: bytes.Clone(body), fetched: now}
}

// serve writes a cached answer.
// serve 写出缓存的答复。
func (e *startupEntry) serve(w http.ResponseWriter) {
	for name, values := range e.header {
		w.Header()[name] = append([]string(nil), values...)
	}
	w.WriteHeader(e.status)
	_, _ = w.Write(e.body)
}

// startupRecorder keeps the bytes of an answer relayed on a cache miss, up to
// maxStartupAnswerBytes.
// startupRecorder 保存未命中时转发的答复字节，最多 maxStartupAnswerBytes。
type startupRecorder struct {
	buffer bytes.Buffer
	over   bool
}

func (r *startupRecorder) Write(p []byte) (int, error) {
	if !r.over {
		if r.buffer.Len()+len(p) > maxStartupAnswerBytes {
			r.over = true
			r.buffer = bytes.Buffer{}
		} else {
			r.buffer.Write(p)
		}
	}
	return len(p), nil
}
