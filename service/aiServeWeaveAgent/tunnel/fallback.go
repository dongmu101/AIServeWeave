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

// fallbackTransport keeps one Transport open at a time, over the default path
// or the direct one, and moves to the other when the current path cannot carry
// the Control stream. The path that works is kept until it fails in turn.
//
// fallbackTransport 同一时刻只保持一个 Transport，经默认路径或直连路径；当前路径承载不了
// Control 流时换到另一条。能用的路径一直沿用，直到它也失败。
type fallbackTransport struct {
	open   [2]func() (Transport, error)
	logger *slog.Logger

	mu      sync.Mutex
	path    int
	current Transport
	// suspect moves the next Control stream to the other path.
	// suspect 使下一条 Control 流换到另一条路径。
	suspect bool
	closed  bool
}

func newFallbackTransport(defaultPath, directPath func() (Transport, error), logger *slog.Logger) (*fallbackTransport, error) {
	current, err := defaultPath()
	if err != nil {
		return nil, err
	}
	return &fallbackTransport{
		open:    [2]func() (Transport, error){defaultPath, directPath},
		logger:  logger,
		current: current,
	}, nil
}

// Control implements Transport.
func (f *fallbackTransport) Control(ctx context.Context) (ControlStream, error) {
	t, err := f.forControl()
	if err != nil {
		return nil, err
	}
	stream, err := t.Control(ctx)
	if err != nil {
		if ctx.Err() == nil && status.Code(err) == codes.Unavailable {
			f.suspectPath(t)
		}
		return nil, err
	}
	return &pathStream{ControlStream: stream, broken: func() { f.suspectPath(t) }}, nil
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
	return f.current.Close()
}

var errTransportClosed = errors.New("tunnel transport is closed")

func (f *fallbackTransport) live() (Transport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errTransportClosed
	}
	return f.current, nil
}

// forControl returns the transport for the next Control stream, moving to the
// other path first when the current one is suspect. Nothing in flight is cut:
// the Client opens a Control stream only once the previous one, and every slot
// with it, has ended.
//
// forControl 返回下一条 Control 流所用的 transport；当前路径可疑时先换到另一条。不会切断
// 在途请求：Client 只在上一条 Control 流连同其所有槽都结束后才打开新的。
func (f *fallbackTransport) forControl() (Transport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errTransportClosed
	}
	if !f.suspect {
		return f.current, nil
	}
	other := 1 - f.path
	next, err := f.open[other]()
	if err != nil {
		return nil, err
	}
	_ = f.current.Close()
	f.current, f.path, f.suspect = next, other, false
	f.logger.Info("switching the tunnel to the other network path", slog.String("path", tunnelPaths[other]))
	return next, nil
}

func (f *fallbackTransport) suspectPath(t Transport) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current == t {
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
	broken func()
}

// An application deadline can expire while gRPC still reports READY. Mark
// only this stream's path. forControl switches after the old slots drain.
// 应用层超时时 gRPC 仍可能显示 READY。只标记本流的路径，等旧槽退出后再切换。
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

// NewFallbackGRPCTransport is NewGRPCTransport with dial as the second path.
//
// NewFallbackGRPCTransport 是以 dial 为第二条路径的 NewGRPCTransport。
func NewFallbackGRPCTransport(endpoint string, id *Identity, keepaliveInterval, keepaliveTimeout time.Duration, dial DirectDial, logger *slog.Logger) (Transport, error) {
	return newFallbackTransport(
		func() (Transport, error) {
			return newGRPCTransport(endpoint, id, keepaliveInterval, keepaliveTimeout, nil)
		},
		func() (Transport, error) {
			return newGRPCTransport(endpoint, id, keepaliveInterval, keepaliveTimeout, dial)
		},
		logger.With(slog.String("endpoint", endpoint)))
}

// registryProbeTimeout bounds how long the default path may take to connect
// before the Registry connection moves to the direct one.
//
// registryProbeTimeout 限定默认路径建立连接的时间，超过后 Registry 连接换到直连路径。
const registryProbeTimeout = 10 * time.Second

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
	ctx, cancel := context.WithTimeout(ctx, registryProbeTimeout)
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
