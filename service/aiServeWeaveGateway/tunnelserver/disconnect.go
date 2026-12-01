package tunnelserver

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// RecordDisconnects wraps creds so that each accepted connection remembers
// what ended it. gRPC cancels a server stream without saying why its
// connection died, so a Control stream alone cannot tell a timeout from a
// reset. Only the connection the handshake returns is wrapped: the raw TCP
// connection stays as gRPC expects it, so its socket options still apply.
//
// RecordDisconnects 包装 creds，使每条接受的连接记住是什么结束了它。gRPC 取消服务端流时
// 不说明连接为何断开，单靠 Control 流分不清超时与重置。被包装的只有握手返回的连接：底层
// TCP 连接保持 gRPC 期望的样子，它的套接字选项照常生效。
func RecordDisconnects(creds credentials.TransportCredentials) credentials.TransportCredentials {
	return recordingCredentials{creds}
}

type recordingCredentials struct {
	credentials.TransportCredentials
}

func (c recordingCredentials) ServerHandshake(raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ServerHandshake(raw)
	if err != nil {
		return nil, nil, err
	}
	return &recordingConn{Conn: conn, opened: time.Now()}, info, nil
}

func (c recordingCredentials) Clone() credentials.TransportCredentials {
	return recordingCredentials{c.TransportCredentials.Clone()}
}

// recordingConn keeps the first thing that ended its connection and when data
// last arrived on it.
//
// recordingConn 保留最先结束其连接的原因，以及最近一次收到数据的时间。
type recordingConn struct {
	net.Conn
	opened   time.Time
	lastRead atomic.Int64 // time.Duration since opened / 自 opened 起的时长
	cause    atomic.Pointer[string]
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.lastRead.Store(int64(time.Since(c.opened)))
	}
	if err != nil {
		c.ended(connCause(err))
	}
	return n, err
}

func (c *recordingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil {
		c.ended(connCause(err))
	}
	return n, err
}

// Close without an earlier error means this replica ended the connection: a
// keepalive ping went unanswered, the peer broke HTTP/2 rules, or the server
// is stopping.
//
// 没有更早的错误而 Close，说明是本副本结束了连接：keepalive ping 无应答、对端违反
// HTTP/2 规则，或服务正在停止。
func (c *recordingConn) Close() error {
	c.ended("closed_by_gateway")
	return c.Conn.Close()
}

// RemoteAddr carries the connection to its streams: gRPC hands it to them as
// peer.Addr.
//
// RemoteAddr 把连接带给它的流：gRPC 以 peer.Addr 把它交给它们。
func (c *recordingConn) RemoteAddr() net.Addr { return recordedAddr{c.Conn.RemoteAddr(), c} }

func (c *recordingConn) ended(cause string) { c.cause.CompareAndSwap(nil, &cause) }

type recordedAddr struct {
	net.Addr
	conn *recordingConn
}

// connCause names the failure that ended a connection. Its text never reaches
// a log, only a name from this closed set.
//
// connCause 为结束连接的失败命名。错误文本从不进入日志，只有这个封闭集合里的名字会。
func connCause(err error) string {
	var netErr net.Error
	var record tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "reset"
	case errors.As(err, &record), errors.As(err, &alert):
		return "tls"
	case errors.Is(err, net.ErrClosed):
		return "closed_by_gateway"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	default:
		return "other"
	}
}

// disconnectAttrs describes what ended a Control stream that returned err, for
// the "node disconnected" log line. What this replica decided comes first,
// then what ended the connection; a stream cancelled on a live connection was
// dropped by the Agent.
//
// disconnectAttrs 为「node disconnected」日志说明是什么结束了返回 err 的 Control 流。先看
// 本副本自己的决定，再看是什么结束了连接；连接还在而流被取消，是 Agent 放弃了它。
func disconnectAttrs(ctx context.Context, err error) []any {
	var conn *recordingConn
	if p, ok := peer.FromContext(ctx); ok {
		if addr, ok := p.Addr.(recordedAddr); ok {
			conn = addr.conn
		}
	}
	cause := "other"
	switch code := status.Code(err); {
	case err == nil:
		cause = "drained"
	case code == codes.PermissionDenied:
		cause = "node_disabled"
	case code == codes.InvalidArgument:
		cause = "protocol_error"
	case conn != nil && conn.cause.Load() != nil:
		cause = *conn.cause.Load()
	case code == codes.Canceled:
		cause = "stream_canceled"
	}
	attrs := []any{slog.String("cause", cause)}
	if conn != nil {
		attrs = append(attrs, slog.Duration("since_last_read", time.Since(conn.opened)-time.Duration(conn.lastRead.Load())))
	}
	return attrs
}
