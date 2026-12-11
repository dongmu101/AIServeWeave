package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"time"
)

// bodyTimer wraps a request body to record how many bytes the handler read
// and when, measured from when the request reached the handler chain (its
// headers had arrived). The last read that returned data approximates when the
// client finished uploading, so body_bytes / body_last_read is the upload rate
// a client actually achieved. A slow client network shows up here, before any
// dispatch, rather than being mistaken for a slow node.
//
// Nothing is limited or changed: reads pass straight through.
//
// bodyTimer 包装请求体，记录处理链读到的字节数和读取时间，计时从请求进入处理链
// （请求头已到达）起算。最后一次读到数据的时间近似于客户端上传完成的时间，因此
// body_bytes / body_last_read 就是客户端实际达到的上传速度。客户端网络慢会在这里、
// 在派发之前显现出来，而不会被误认为节点慢。
//
// 不做任何限制或改动：读取原样透传。
type bodyTimer struct {
	body  io.ReadCloser
	start time.Time
	now   func() time.Time

	bytes         int64
	firstRead     time.Duration
	lastRead      time.Duration
	readAny       bool
	unexpectedEOF bool
}

func newBodyTimer(body io.ReadCloser, start time.Time, now func() time.Time) *bodyTimer {
	return &bodyTimer{body: body, start: start, now: now}
}

func (t *bodyTimer) Read(p []byte) (int, error) {
	if !t.readAny {
		t.readAny = true
		t.firstRead = t.now().Sub(t.start)
	}
	n, err := t.body.Read(p)
	if n > 0 {
		t.bytes += int64(n)
		t.lastRead = t.now().Sub(t.start)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		t.unexpectedEOF = true
	}
	return n, err
}

func (t *bodyTimer) Close() error { return t.body.Close() }

// logAttrs returns the body fields for the request log line, or nil when no
// byte was read, so bodiless requests log exactly as before.
//
// logAttrs 返回请求日志行的请求体字段；一个字节都没读到时返回 nil，没有请求体的
// 请求日志与以前完全相同。
func (t *bodyTimer) logAttrs() []any {
	if t == nil || t.bytes == 0 {
		return nil
	}
	return []any{
		slog.Int64("body_bytes", t.bytes),
		slog.Duration("body_first_read", t.firstRead),
		slog.Duration("body_last_read", t.lastRead),
	}
}
