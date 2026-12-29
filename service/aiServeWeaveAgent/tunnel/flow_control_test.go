package tunnel

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/tunnelwire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// limitedConn throttles writes in the Gateway → Agent direction so a large
// payload spans multiple flow-control windows.
type limitedConn struct {
	net.Conn
	bytesPerSec int64
	mu          sync.Mutex
	nextAllowed time.Time
}

func (c *limitedConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	now := time.Now()
	if now.Before(c.nextAllowed) {
		wait := c.nextAllowed.Sub(now)
		c.mu.Unlock()
		time.Sleep(wait)
	} else {
		c.mu.Unlock()
	}
	// 16 KiB chunks keep the pacing smooth without adding too many syscalls.
	const chunk = 16 << 10
	written := 0
	for written < len(p) {
		end := written + chunk
		if end > len(p) {
			end = len(p)
		}
		n, err := c.Conn.Write(p[written:end])
		written += n
		c.mu.Lock()
		c.nextAllowed = time.Now().Add(time.Duration(int64(n) * int64(time.Second) / c.bytesPerSec))
		c.mu.Unlock()
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

type limitedListener struct {
	net.Listener
	bytesPerSec int64
}

func (l *limitedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &limitedConn{Conn: c, bytesPerSec: l.bytesPerSec}, nil
}

type gatewaySideServer struct {
	tunnelv1.UnimplementedTunnelServer
}

func (gatewaySideServer) Serve(stream grpc.BidiStreamingServer[tunnelv1.AgentFrame, tunnelv1.GatewayFrame]) error {
	if err := stream.Send(&tunnelv1.GatewayFrame{
		RequestId: "slow-link",
		Body: &tunnelv1.GatewayFrame_Headers{Headers: &tunnelv1.RequestHeaders{
			Payload: make([]byte, 2<<20),
		}},
	}); err != nil {
		return err
	}
	for {
		if _, err := stream.Recv(); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// TestTunnelWindowKeepsKeepaliveAliveOnSlowLink guards the 2026-12-28 fix.
// A 66 MiB connection window let the Gateway queue a whole multi-MB request
// without the Agent ever returning a WINDOW_UPDATE; on a slow link the transport
// PING sat behind those frames until keepalive declared the tunnel dead and the
// Gateway reported "the selected node is unavailable". The connection window
// must stay bounded so updates keep flowing during a transfer. The stream window
// does not provide that bound: gRPC grows it to the size of the message being
// read. The transfer below fills the connection window, so it also checks
// delivery across window updates.
func TestTunnelWindowKeepsKeepaliveAliveOnSlowLink(t *testing.T) {
	if tunnelConnWindow >= int32(tunnelwire.MaxTunnelMessageBytes) {
		t.Fatalf("conn window %d lets a whole payload go out without a WINDOW_UPDATE; PING can starve on slow links", tunnelConnWindow)
	}
	if tunnelConnWindow <= 64<<10 {
		t.Fatalf("conn window %d is not larger than gRPC's 64 KiB default", tunnelConnWindow)
	}
	if tunnelStreamWindow < tunnelConnWindow {
		t.Fatalf("stream window %d is below conn window %d; a payload would wait on its own stream", tunnelStreamWindow, tunnelConnWindow)
	}

	const (
		payloadSize = 2 << 20
		bytesPerSec = 2 << 20
	)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(tunnelwire.MaxTunnelMessageBytes),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: time.Second, Timeout: 500 * time.Millisecond}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Millisecond, PermitWithoutStream: true}),
	)
	tunnelv1.RegisterTunnelServer(srv, gatewaySideServer{})
	go srv.Serve(&limitedListener{Listener: lis, bytesPerSec: bytesPerSec})
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(tunnelwire.MaxTunnelMessageBytes)),
		grpc.WithStaticStreamWindowSize(tunnelStreamWindow),
		grpc.WithStaticConnWindowSize(tunnelConnWindow),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream, err := tunnelv1.NewTunnelClient(conn).Serve(ctx)
	if err != nil {
		t.Fatalf("open Serve stream: %v", err)
	}
	if err := stream.Send(&tunnelv1.AgentFrame{RequestId: "slow-link"}); err != nil {
		t.Fatalf("send Ready: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("CloseSend: %v", err)
	}
	received := 0
	for {
		frame, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				if received != payloadSize {
					t.Fatalf("received %d bytes, want %d", received, payloadSize)
				}
				return
			}
			t.Fatalf("payload did not complete on slow link: %v", err)
		}
		received += len(frame.GetHeaders().GetPayload())
	}
}
