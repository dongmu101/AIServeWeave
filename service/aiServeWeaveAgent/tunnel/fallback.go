package tunnel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
)

// DirectDial opens a connection to address (host:port) without using the
// system's default route. Both the tunnel and the Registry connection fall
// back to it when the default path fails; the TLS on top of it is unchanged.
//
// DirectDial 不经系统默认路由打开到 address（host:port）的连接。默认路径失败时，隧道与
// Registry 连接都会退到它；其上的 TLS 不变。
type DirectDial func(ctx context.Context, address string) (net.Conn, error)

// tunnelPaths name the two paths of a fallbackTransport in logs.
//
// tunnelPaths 是 fallbackTransport 两条路径在日志中的名字。
var tunnelPaths = [2]string{"default", "direct"}

// The direct path is the fallback, so a tunnel on it looks for a way back: one
// probe of the default path every returnProbeInterval, and a return after
// returnProbes consecutive successes. A default path that fails again within
// returnSettled of a return doubles the successes the next return needs, up to
// returnProbesMax, so an unstable path does not keep moving the tunnel.
//
// 直连是兜底路径，因此走在其上的隧道会寻找返回的机会：每隔 returnProbeInterval 探测一次
// 默认路径，连续成功 returnProbes 次后返回。返回后 returnSettled 之内默认路径再次失败，
// 下一次返回所需的成功次数加倍，至多 returnProbesMax，使不稳定的路径不会让隧道来回切换。
const (
	returnProbeInterval = time.Minute
	returnProbes        = 3
	returnProbesMax     = 24
	returnSettled       = 30 * time.Minute
)

// fallbackTransport carries new streams over one Transport at a time, on the
// default path or the direct one. It moves to the other path when the current
// one cannot carry the Control stream, and back to the default path once that
// has recovered (see path_return.go). With a single path it opens that one
// again instead: gRPC keeps using a silent connection until keepalive gives up
// on it, so a new stream needs a new connection.
//
// fallbackTransport 同一时刻只用一个 Transport 承载新流，经默认路径或直连路径。当前路径
// 承载不了 Control 流时换到另一条；默认路径恢复后再返回（见 path_return.go）。只有一条路径
// 时则重新打开它：keepalive 放弃之前，gRPC 会一直沿用已无响应的连接，新流需要新连接。
type fallbackTransport struct {
	// open[1] is nil when there is only one path.
	// 只有一条路径时 open[1] 为 nil。
	open   [2]func() (Transport, error)
	logger *slog.Logger
	// probe reports whether the default path reaches the replica, without
	// opening a stream. Nil means the tunnel never returns on its own.
	// probe 报告默认路径能否到达副本，不打开任何流。nil 表示隧道不会自行返回。
	probe func(context.Context) bool

	mu      sync.Mutex
	path    int
	current *carrier
	// suspect moves the next Control stream off the current Transport.
	// suspect 使下一条 Control 流离开当前 Transport。
	suspect bool
	closed  bool
	// passed counts consecutive successful probes and needed how many a return
	// takes. returned is when the tunnel last returned to the default path.
	// passed 是连续成功的探测次数，needed 是返回所需的次数；returned 是隧道上一次返回
	// 默认路径的时刻。
	passed   int
	needed   int
	returned time.Time
}

// carrier is a Transport and how many users it has: the fallbackTransport while
// it is the current one, and every link opened over it. A replaced Transport
// therefore closes only once the last request on it has finished. Its counters
// are guarded by fallbackTransport.mu.
//
// carrier 是一个 Transport 及其使用者数量：作为当前 Transport 时的 fallbackTransport，以及
// 经它打开的每条链路。因此被取代的 Transport 在其上最后一个请求完成后才关闭。计数由
// fallbackTransport.mu 保护。
type carrier struct {
	t      Transport
	users  int
	closed bool
}

func (c *carrier) close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	return c.t.Close()
}

// carry opens a Transport with one user, the caller.
// carry 打开一个 Transport，调用方是它的第一个使用者。
func carry(open func() (Transport, error)) (*carrier, error) {
	t, err := open()
	if err != nil {
		return nil, err
	}
	return &carrier{t: t, users: 1}, nil
}

func newFallbackTransport(defaultPath, directPath func() (Transport, error), logger *slog.Logger) (*fallbackTransport, error) {
	current, err := carry(defaultPath)
	if err != nil {
		return nil, err
	}
	return &fallbackTransport{
		open:    [2]func() (Transport, error){defaultPath, directPath},
		logger:  logger,
		current: current,
		needed:  returnProbes,
	}, nil
}

// Control implements Transport.
func (f *fallbackTransport) Control(ctx context.Context) (ControlStream, error) {
	c, err := f.forControl()
	if err != nil {
		return nil, err
	}
	return f.openControl(ctx, c)
}

// openControl opens a Control stream on c and watches it for a silent path. The
// link the stream belongs to uses c until it ends (releasePath).
//
// openControl 在 c 上打开 Control 流，并监视路径是否已无响应。该流所属的链路结束之前一直使用
// c（releasePath）。
func (f *fallbackTransport) openControl(ctx context.Context, c *carrier) (ControlStream, error) {
	f.mu.Lock()
	c.users++
	f.mu.Unlock()
	stream, err := c.t.Control(ctx)
	if err != nil {
		if ctx.Err() == nil && status.Code(err) == codes.Unavailable {
			f.suspectPath(c)
		}
		f.release(c)
		return nil, err
	}
	return &pathStream{
		ControlStream: stream,
		broken:        func() { f.suspectPath(c) },
		release:       sync.OnceFunc(func() { f.release(c) }),
	}, nil
}

// release ends one use of c.
// release 结束对 c 的一次使用。
func (f *fallbackTransport) release(c *carrier) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseLocked(c)
}

func (f *fallbackTransport) releaseLocked(c *carrier) {
	c.users--
	if c.users == 0 {
		_ = c.close()
	}
}

// Serve implements Transport.
func (f *fallbackTransport) Serve(ctx context.Context) (ServeStream, error) {
	t, err := f.live()
	if err != nil {
		return nil, err
	}
	return t.Serve(ctx)
}

// ServeBulk implements BulkTransport.
func (f *fallbackTransport) ServeBulk(ctx context.Context) (ServeStream, error) {
	t, err := f.live()
	if err != nil {
		return nil, err
	}
	if bulk, ok := t.(BulkTransport); ok {
		return bulk.ServeBulk(ctx)
	}
	return t.Serve(ctx)
}

// Close implements Transport.
func (f *fallbackTransport) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	return f.current.close()
}

var errTransportClosed = errors.New("tunnel transport is closed")

func (f *fallbackTransport) live() (Transport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errTransportClosed
	}
	return f.current.t, nil
}

// forControl returns the carrier for the next Control stream, moving to the
// other path, or to new connections on the only one, when the current one is
// suspect. Nothing in flight is cut: a link still finishing its requests keeps
// using the carrier it was opened over.
//
// forControl 返回下一条 Control 流所用的 carrier；当前的可疑时先换到另一条路径，只有一条
// 路径时换用新连接。不会切断在途请求：仍在收尾的链路继续使用它打开时的 carrier。
func (f *fallbackTransport) forControl() (*carrier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errTransportClosed
	}
	if !f.suspect {
		return f.current, nil
	}
	other := f.path
	if f.open[1] != nil {
		other = 1 - f.path
	}
	next, err := carry(f.open[other])
	if err != nil {
		return nil, err
	}
	f.releaseLocked(f.current)
	f.current, f.suspect = next, false
	if other == f.path {
		f.logger.Debug("opening new tunnel connections")
		return next, nil
	}
	f.path, f.passed = other, 0
	if other == 1 {
		if !f.returned.IsZero() && time.Since(f.returned) < returnSettled {
			f.needed = min(f.needed*2, returnProbesMax)
		} else {
			f.needed = returnProbes
		}
	}
	f.logger.Info("switching the tunnel to the other network path", slog.String("path", tunnelPaths[other]))
	return next, nil
}

// canReturn reports whether the tunnel is on the direct path and able to look
// for a way back.
//
// canReturn 报告隧道是否正走直连，且能够寻找返回的机会。
func (f *fallbackTransport) canReturn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probe != nil && f.path == 1 && !f.closed
}

// probeDefault probes the default path once and reports whether it has now
// succeeded often enough in a row to return to.
//
// probeDefault 探测一次默认路径，并报告它连续成功的次数是否已足以返回。
func (f *fallbackTransport) probeDefault(ctx context.Context) bool {
	ok := f.probe(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !ok {
		f.passed = 0
		return false
	}
	f.passed++
	return f.passed >= f.needed
}

// restartProbes makes the next return start counting from zero.
//
// restartProbes 使下一次返回从零开始计数。
func (f *fallbackTransport) restartProbes() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passed = 0
}

// adopt makes next, a carrier on the default path, the one new streams use, and
// takes over the caller's use of it. The direct one it replaces closes once the
// links on it have ended.
//
// adopt 让默认路径上的 next 成为新流所用的 carrier，并接过调用方对它的使用。被它取代的直连
// carrier 在其上的链路结束后关闭。
func (f *fallbackTransport) adopt(next *carrier) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errTransportClosed
	}
	f.releaseLocked(f.current)
	f.current, f.path, f.suspect = next, 0, false
	f.passed, f.returned = 0, time.Now()
	return nil
}

func (f *fallbackTransport) suspectPath(c *carrier) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current == c {
		f.suspect = true
	}
}

// pathStream watches a Control stream for the failure that says the path went
// silent. A connection the replica closed is not one: the path delivered that.
//
// pathStream 监视 Control 流，等待表明路径已无响应的失败。副本主动关闭的连接不算：那正是
// 路径送达的。
type pathStream struct {
	ControlStream
	broken  func()
	release func()
}

// releasePath ends the use a link makes of the Transport its Control stream was
// opened over.
//
// releasePath 结束链路对其 Control 流所在 Transport 的使用。
func releasePath(stream ControlStream) {
	if s, ok := stream.(*pathStream); ok {
		s.release()
	}
}

// An application deadline can expire while gRPC still reports READY. Mark
// only this stream's path; forControl switches when the next stream opens.
// 应用层超时时 gRPC 仍可能显示 READY。只标记本流的路径，打开下一条流时由 forControl 切换。
func markControlTimeout(stream ControlStream) {
	if s, ok := stream.(*pathStream); ok {
		s.broken()
	}
}

func (s *pathStream) Recv() (*tunnelv1.GatewayControl, error) {
	frame, err := s.ControlStream.Recv()
	if err != nil && matchDisconnect(disconnectCauses, strings.ToLower(err.Error())) == "keepalive_timeout" {
		s.broken()
	}
	return frame, err
}

// NewFallbackGRPCTransport is NewGRPCTransport with dial as the second path. A
// nil dial leaves only the default one.
//
// NewFallbackGRPCTransport 是以 dial 为第二条路径的 NewGRPCTransport；dial 为 nil 时只有默认
// 路径。
func NewFallbackGRPCTransport(endpoint string, id *Identity, keepaliveInterval, keepaliveTimeout time.Duration, dial DirectDial, logger *slog.Logger) (Transport, error) {
	over := func(dial DirectDial) func() (Transport, error) {
		return func() (Transport, error) {
			return newGRPCTransport(endpoint, id, keepaliveInterval, keepaliveTimeout, dial)
		}
	}
	var direct func() (Transport, error)
	if dial != nil {
		direct = over(dial)
	}
	f, err := newFallbackTransport(over(nil), direct, logger.With(slog.String("endpoint", endpoint)))
	if err != nil {
		return nil, err
	}
	if dial == nil {
		return f, nil
	}
	// A TUN proxy accepts any TCP connection itself, so only a finished mTLS
	// and HTTP/2 handshake shows that the path reaches the replica.
	// TUN 代理会自行接受任何 TCP 连接，因此只有完成 mTLS 与 HTTP/2 握手才说明路径能到达
	// 副本。
	f.probe = func(ctx context.Context) bool {
		t, err := newGRPCTransport(endpoint, id, keepaliveInterval, keepaliveTimeout, nil)
		if err != nil {
			return false
		}
		defer t.Close()
		return established(ctx, t.(*grpcTransport).controlConn)
	}
	return f, nil
}

// pathProbeTimeout bounds how long the default path may take to connect before
// it counts as failed: the Registry connection then moves to the direct path,
// and a tunnel already there stays on it.
//
// pathProbeTimeout 限定默认路径建立连接的时间，超过即视为不通：Registry 连接随之换到直连
// 路径，已在直连上的隧道则继续留在直连。
const pathProbeTimeout = 10 * time.Second

// fallbackRegistryConnector connects over the default path and, when that
// cannot be established, over the direct one. It settles this before any call
// is made, so a registration is never sent twice.
//
// fallbackRegistryConnector 先经默认路径连接，建立不了时改用直连。这在发出任何调用之前就
// 已确定，因此注册请求绝不会发送两次。
type fallbackRegistryConnector struct {
	*grpcRegistryConnector
	dial   DirectDial
	logger *slog.Logger
}

// NewFallbackRegistryConnector is NewGRPCRegistryConnector with dial as the
// second path.
//
// NewFallbackRegistryConnector 是以 dial 为第二条路径的 NewGRPCRegistryConnector。
func NewFallbackRegistryConnector(endpoint string, caPEM []byte, dial DirectDial, logger *slog.Logger) (RegistryConnector, error) {
	c, err := newGRPCRegistryConnector(endpoint, caPEM)
	if err != nil {
		return nil, err
	}
	return &fallbackRegistryConnector{grpcRegistryConnector: c, dial: dial, logger: logger}, nil
}

// Connect implements RegistryConnector.
func (c *fallbackRegistryConnector) Connect(ctx context.Context, id *Identity) (tunnelv1.NodeIdentityClient, io.Closer, error) {
	conn, err := c.open(id, nil)
	if err != nil {
		return nil, nil, err
	}
	if !established(ctx, conn) && ctx.Err() == nil {
		_ = conn.Close()
		c.logger.Info("the default network path to the Registry failed; connecting directly")
		if conn, err = c.open(id, c.dial); err != nil {
			return nil, nil, err
		}
	}
	return tunnelv1.NewNodeIdentityClient(conn), conn, nil
}

// established waits for conn to finish its first connection attempt.
//
// established 等待 conn 完成第一次连接尝试。
func established(ctx context.Context, conn *grpc.ClientConn) bool {
	ctx, cancel := context.WithTimeout(ctx, pathProbeTimeout)
	defer cancel()
	conn.Connect()
	for {
		state := conn.GetState()
		switch state {
		case connectivity.Ready:
			return true
		case connectivity.TransientFailure, connectivity.Shutdown:
			return false
		}
		if !conn.WaitForStateChange(ctx, state) {
			return false
		}
	}
}

// newClientConn is grpc.NewClient over the default path, or over dial when it
// is not nil.
//
// newClientConn 是经默认路径的 grpc.NewClient；dial 非 nil 时经 dial。
func newClientConn(endpoint string, dial DirectDial, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if dial == nil {
		return grpc.NewClient(endpoint, opts...)
	}
	// passthrough hands the host name to the dialer unresolved, while the
	// name TLS verifies still comes from it.
	// passthrough 把未解析的主机名交给拨号函数，TLS 校验的名字仍取自它。
	return grpc.NewClient("passthrough:///"+endpoint, append(opts, grpc.WithContextDialer(dial))...)
}
