package tunnelserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/nodeid"
	"AIServeWeave/common/nodeload"
	"AIServeWeave/common/tunnelwire"
)

// controlSession is one Control stream. Its only mutable state is the send
// mutex: gRPC allows one writer at a time, and a broadcast may race with the
// handler's own replies.
type controlSession struct {
	stream tunnelv1.Tunnel_ControlServer
	sendMu sync.Mutex
	// lastPing is the sent_unix_ms of the Ping still awaiting its Pong, zero
	// when none is. Only a Pong echoing it is measured, so an Agent cannot
	// claim a shorter round trip than the link has.
	//
	// lastPing 是仍在等待 Pong 的 Ping 的 sent_unix_ms，没有时为零。只有回显它的 Pong
	// 才会被计量，因此 Agent 无法声称比链路实际更短的往返时间。
	lastPing atomic.Int64
}

func (s *controlSession) send(frame *tunnelv1.GatewayControl) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.stream.Send(frame)
}

// Control implements tunnelv1.TunnelServer. It runs for the life of one
// Agent's control connection to this replica and returns when the Agent
// disconnects, when the stream fails, or when the handshake is rejected.
func (s *Server) Control(stream tunnelv1.Tunnel_ControlServer) (err error) {
	ctx := stream.Context()
	certNodeID, err := peerNodeID(ctx)
	if err != nil {
		return err
	}

	hello, err := recvHello(stream)
	if err != nil {
		return err
	}
	// The certificate is the authority; the declared node_id only has to
	// agree with it. Rejecting the mismatch rather than preferring the
	// certificate keeps the Agent's own view honest: a node that thinks it
	// is someone else has a configuration fault worth surfacing, not one
	// worth silently correcting.
	if hello.GetNodeId() != certNodeID {
		return status.Errorf(codes.PermissionDenied,
			"Hello declared a node_id that the client certificate does not authorize")
	}
	// A revoked node_id (STATUS.md's S03) is refused before a node entry is
	// even created for it: its certificate is still cryptographically valid
	// until it expires, so nothing but this check stops it from reconnecting
	// the instant kill (node.go) ends its previous stream.
	if s.isRevoked(certNodeID) {
		return status.Errorf(codes.PermissionDenied, "node_id %q is disabled", certNodeID)
	}

	n, err := s.node(certNodeID)
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	session := &controlSession{stream: stream}
	// The newest stream's certificate key is the one a remote provider
	// bundle must be sealed to; a renewal reconnects with a new key.
	// 最新一条流所用证书的密钥，就是远程供应商密文要发往的密钥；续期后会以新密钥重连。
	nodeKey, _ := nodeid.PublicKeyFromPeer(ctx)

	n.mu.Lock()
	n.controls[session] = struct{}{}
	n.agentVersion = hello.GetAgentVersion()
	n.resources = hello.GetResources()
	n.runtimeIDs = append([]string(nil), hello.GetRuntimeIds()...)
	n.labels = maps.Clone(hello.GetLabels())
	if len(nodeKey) > 0 {
		n.nodeKey = nodeKey
	}
	// A reconnecting Agent is not draining any more: Draining describes the
	// stream it was announced on, and that stream is gone. Maintenance is the
	// opposite: it is a Registry-level fact about the node_id, not the
	// stream, so a reconnect must pick up whatever this replica's roster
	// currently says instead of resetting it.
	n.draining = false
	n.maintenance = s.isMaintenance(certNodeID)
	// Load describes the previous stream's heartbeats; until this stream
	// sends one the node's load is not reported, not whatever it last was.
	// 负载描述的是上一条流的心跳；在本条流发出心跳之前，节点负载是「未上报」，而不是沿用
	// 上一次的值。
	n.load, n.hasLoad = nodeload.Report{}, false
	// Likewise the RTT was the previous stream's path, which a reconnect
	// may have changed.
	// 同理，RTT 描述的是上一条流的路径，重连可能已经换了路径。
	n.rtt, n.hasRTT = 0, false
	n.lastHeartbeat = s.clock.Now()
	n.linkedLocked(hello.GetLinkId())
	n.publishStaticLocked()
	streams := len(n.controls)
	n.mu.Unlock()

	if streams == 1 {
		s.controlsChanged(1)
	}
	n.metrics.ControlStreams(streams)
	n.metrics.NodeState(nodeConnected)

	s.logger.Info("node connected",
		slog.String("node_id", n.id),
		slog.String("agent_version", hello.GetAgentVersion()),
		slog.Int("runtime_ids", len(hello.GetRuntimeIds())))

	defer func() {
		n.mu.Lock()
		delete(n.controls, session)
		remaining := len(n.controls)
		n.mu.Unlock()

		if remaining == 0 {
			s.controlsChanged(-1)
			// The node keeps no state a later stream would inherit, so its
			// state gauge reads gone rather than being left at its last value:
			// a stale 1 on a departed node is exactly the reading that makes
			// an operator look for capacity that is not there.
			//
			// 该节点没有留给后来的流继承的状态，因此它的状态量表读作 gone，而不是
			// 停在最后一个值上：一个已离开节点上残留的 1，正是会让运维去找一份并
			// 不存在的容量的读数。
			n.metrics.NodeState(nodeGone)
			n.metrics.Pressure(false)
		}
		n.metrics.ControlStreams(remaining)
		s.forget(n)
		s.logger.Info("node disconnected",
			append([]any{slog.String("node_id", n.id)}, disconnectAttrs(ctx, err)...)...)
	}()

	if err := session.send(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ack{Ack: &tunnelv1.HelloAck{
		ReplicaId:    s.cfg.ReplicaID,
		ServerUnixMs: s.clock.Now().UnixMilli(),
	}}}); err != nil {
		return err
	}
	if hint := s.cfg.SlotHint; hint != nil {
		if err := session.send(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_SlotHint{SlotHint: hint}}); err != nil {
			return err
		}
	}
	if roster := s.currentRoster(); roster != nil {
		if err := session.send(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Roster{Roster: roster}}); err != nil {
			return err
		}
	}

	if s.cfg.PingInterval > 0 {
		pingCtx, stopPing := context.WithCancel(ctx)
		pingDone := make(chan struct{})
		go func() {
			defer close(pingDone)
			s.pingLoop(pingCtx, session)
		}()
		// The loop must not outlive the handler: a Send on a finished
		// stream is not allowed.
		// 循环不得比处理函数活得更久：不允许在已结束的流上 Send。
		defer func() {
			stopPing()
			<-pingDone
		}()
	}

	return s.serveControl(n, session)
}

// pingLoop pings the node right away, so the scheduler knows the link's RTT
// within one round trip of the connection, and then every PingInterval
// until ctx ends or a send fails.
//
// pingLoop 立即 Ping 一次，使调度器在连接后一个往返内就知道链路 RTT，之后每隔
// PingInterval 一次，直到 ctx 结束或发送失败。
func (s *Server) pingLoop(ctx context.Context, session *controlSession) {
	for {
		sent := s.clock.Now().UnixMilli()
		session.lastPing.Store(sent)
		if err := session.send(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: sent}}}); err != nil {
			return
		}
		timer, stop := s.clock.NewTimer(s.cfg.PingInterval)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-timer:
		}
	}
}

// maxPlausibleRTT bounds a measured round trip. A Pong later than this says
// more about a stalled stream than about the path, and must not teach the
// scheduler that a node is that far away.
//
// maxPlausibleRTT 限定一次测得的往返时间。比它更晚的 Pong 说明的是流卡住了，而不是路径
// 有多远，不应让调度器以为节点真有那么远。
const maxPlausibleRTT = 30 * time.Second

// observePong measures a Pong that echoes the session's outstanding Ping.
// observePong 计量回显本会话未决 Ping 的 Pong。
func (s *Server) observePong(n *node, session *controlSession, sent int64) {
	if sent == 0 || !session.lastPing.CompareAndSwap(sent, 0) {
		return
	}
	rtt := time.Duration(s.clock.Now().UnixMilli()-sent) * time.Millisecond
	if rtt < 0 || rtt > maxPlausibleRTT {
		return
	}
	n.observeRTT(rtt)
	n.metrics.RTT(rtt)
}

// recvHello reads the first frame of a Control stream and requires it to be
// Hello. Accepting anything else would mean tracking a node whose identity has
// not been stated yet.
func recvHello(stream tunnelv1.Tunnel_ControlServer) (*tunnelv1.Hello, error) {
	frame, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	hello := frame.GetHello()
	if hello == nil {
		return nil, status.Error(codes.InvalidArgument, "first control frame must be Hello")
	}
	if hello.GetNodeId() == "" {
		return nil, status.Error(codes.InvalidArgument, "Hello carried no node_id")
	}
	return hello, nil
}

// controlRecv is one result of session.stream.Recv(), carried over a channel
// so serveControl can select on it alongside n.revoked — a plain blocking
// Recv call gives kill (node.go) no way to interrupt this loop from outside
// it.
type controlRecv struct {
	frame *tunnelv1.AgentControl
	err   error
}

// serveControl is the read loop: it answers heartbeats, folds status reports
// into the node's inventory, and records a drain announcement. It returns
// early, without waiting for the next Recv, the moment n.revoked closes —
// STATUS.md's S03 needs a disable to end an already-open Control stream, not
// just refuse the next handshake.
func (s *Server) serveControl(n *node, session *controlSession) error {
	recvCh := make(chan controlRecv, 1)
	// An ACK failure or revocation can end the handler with queued frames.
	// Unblock delivery here. gRPC cancels a pending Recv on handler return.
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			frame, err := session.stream.Recv()
			select {
			case recvCh <- controlRecv{frame: frame, err: err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		var recv controlRecv
		select {
		case <-n.revoked:
			return status.Error(codes.PermissionDenied, "node is disabled")
		case recv = <-recvCh:
		}
		frame, err := recv.frame, recv.err
		if err != nil {
			if errors.Is(err, io.EOF) {
				// The Agent half-closed, which is how it reports that
				// draining finished. Returning nil closes our side too.
				return nil
			}
			return err
		}

		switch body := frame.GetBody().(type) {
		case *tunnelv1.AgentControl_Heartbeat:
			now := s.clock.Now()
			load, hasLoad := tunnelwire.NodeLoadFromProto(body.Heartbeat.GetLoad())
			sessions := cliSessionLoads(body.Heartbeat.GetCliSessions())
			n.mu.Lock()
			previous := n.lastHeartbeat
			n.lastHeartbeat = now
			n.inflight = int(body.Heartbeat.GetInflightRequests())
			n.reportedIdle = int(body.Heartbeat.GetIdleSlots())
			n.load, n.hasLoad = load, hasLoad
			n.cliSessions = sessions
			pressure := hasLoad && load.Pressure
			n.mu.Unlock()
			n.metrics.Pressure(pressure)

			// The interval is measured against the previous heartbeat rather
			// than against the Agent's own sent_unix_ms: the two clocks are
			// not synchronized, and a gap this replica actually waited is the
			// figure that matters for deciding a node is late.
			//
			// 间隔以上一次心跳为基准计算，而不是用 Agent 自己的 sent_unix_ms：两边
			// 时钟并不同步，而判断一个节点是否迟到，要看的是本副本实际等了多久。
			n.metrics.Heartbeat(now.Sub(previous))
			if err := session.send(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_HbAck{HbAck: &tunnelv1.HeartbeatAck{
				SentUnixMs:   body.Heartbeat.GetSentUnixMs(),
				ServerUnixMs: now.UnixMilli(),
			}}}); err != nil {
				return err
			}

		case *tunnelv1.AgentControl_Status:
			snaps := tunnelwire.SnapshotsFromProto(body.Status.GetSnapshots())
			n.applyStatus(body.Status, snaps)
			if body.Status.GetFull() {
				// Only a full report from the registered node entry replaces its retained inventory.
				s.mu.Lock()
				if s.nodes[n.id] == n {
					delete(s.departed, n.id)
				}
				s.mu.Unlock()
			}

		case *tunnelv1.AgentControl_ModelPull:
			n.applyModelPullReport(tunnelwire.ModelPullReportFromProto(body.ModelPull))

		case *tunnelv1.AgentControl_RemoteProviders:
			n.applyRemoteProvidersReport(tunnelwire.RemoteProvidersReportFromProto(body.RemoteProviders))

		case *tunnelv1.AgentControl_CliUsage:
			n.applyCLIUsageReport(tunnelwire.CLIUsageReportFromProto(body.CliUsage), s.clock.Now())

		case *tunnelv1.AgentControl_ComfyuiManaged:
			n.applyComfyUIManagedReport(tunnelwire.ComfyUIManagedReportFromProto(body.ComfyuiManaged))

		case *tunnelv1.AgentControl_Draining:
			n.drain(errors.New("node is draining"))
			n.metrics.NodeState(nodeDraining)
			s.logger.Info("node draining",
				slog.String("node_id", n.id),
				slog.String("reason", body.Draining.GetReason()))

		case *tunnelv1.AgentControl_LinkRetirement:
			if ended := n.retireLink(body.LinkRetirement); ended > 0 {
				s.logger.Info("closed the slots of a link the node has left",
					slog.String("node_id", n.id),
					slog.String("link_id", body.LinkRetirement.GetLinkId()),
					slog.Int("slots", ended))
			}

		case *tunnelv1.AgentControl_Pong:
			s.observePong(n, session, body.Pong.GetSentUnixMs())

		case *tunnelv1.AgentControl_Hello:
			return status.Error(codes.InvalidArgument, "Hello may only be the first frame on a control stream")

		default:
			// An unknown frame from a newer Agent is ignored rather than
			// fatal: the control plane must stay forward compatible, or a
			// mixed-version fleet cannot be upgraded one side at a time.
		}
	}
}
