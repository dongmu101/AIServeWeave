package tunnelwire

import "time"

// Transport keepalive shared by both tunnel ends. A connection is declared
// dead when a ping goes unanswered for KeepaliveTimeout, and on Linux gRPC
// also sets TCP_USER_TIMEOUT to it, so sent data left unacknowledged that long
// ends the connection too. The shorter of the two ends' timeouts is the one in
// force, which is why they share one value.
//
// The timeout is longer than the interval on purpose: a cross-border path
// stalls for ten seconds or more at times and then recovers, and cutting the
// connection over such a stall fails every request on it.
//
// 隧道两端共用的传输层 keepalive。ping 在 KeepaliveTimeout 内没有应答即判定连接已死；在
// Linux 上 gRPC 还会把 TCP_USER_TIMEOUT 设为它，已发出的数据这么久没有确认也会结束连接。
// 两端中较短的超时才是实际生效的那个，所以两端共用一个值。
//
// 超时长于间隔是有意的：跨境链路时常停顿十秒以上后又恢复，因这样的停顿切断连接会让其上
// 每个请求都失败。
const (
	KeepaliveInterval = 120 * time.Second
	KeepaliveTimeout  = 300 * time.Second
)
