package tunnel

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/nodeload"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// This file is the Control stream itself: the heartbeat, the runtime status
// reports, the configuration the replica pushes down, the roster it
// broadcasts, and the graceful drain. It runs entirely in one goroutine —
// the loop in runControl — plus one reader goroutine, so nothing here needs
// a send lock: a gRPC stream tolerates exactly one concurrent sender, and
// there is exactly one.
//
// The Control stream is also this replica's liveness verdict. If it breaks,
// the replica drops the node from its scheduling candidates without waiting
// for any data slot to time out; the other replicas are unaffected, because
// they have their own streams and their own Clients.

// runControl runs the Control stream until it breaks, the replica asks for
// shutdown, or ctx is cancelled and the drain completes.
//
// On the direct path it also looks for a way back to the default one, and
// returns the link opened there, with no error, when the tunnel should move to
// it. l is then still up.
//
// 走直连时，它同时寻找返回默认路径的机会；隧道应当迁移时，返回在默认路径上打开的链路且无
// 错误，此时 l 仍然可用。
func (c *Client) runControl(ctx, base context.Context, l *link) (*defaultLink, error) {
	stream, reader := l.stream, l.reader
	back := c.seekDefaultPath(ctx, base)
	defer back.stop()
	sess := &controlSession{client: c, stream: stream, reader: reader, back: back, reported: map[string][]byte{}}

	// The replica gets the full picture immediately rather than up to a
	// minute later, so it can schedule to this node from the first heartbeat.
	if err := sess.report(true); err != nil {
		return nil, c.streamError("initial status report", err)
	}
	if err := sess.forceReportModelPull(); err != nil {
		return nil, c.streamError("initial model pull report", err)
	}
	if err := sess.forceReportComfyUIManaged(); err != nil {
		return nil, c.streamError("initial comfyui managed report", err)
	}
	if err := sess.forceReportAgentUpgrade(); err != nil {
		return nil, c.streamError("initial agent upgrade report", err)
	}
	if err := sess.reportCLIUsage(true); err != nil {
		return nil, c.streamError("initial cli usage report", err)
	}
	if err := sess.reportRemoteProviders(true); err != nil {
		return nil, c.streamError("initial remote providers report", err)
	}

	heartbeat := newRearmingTimer(c.clock, c.cfg.HeartbeatInterval)
	defer heartbeat.stop()
	statusPoll := newRearmingTimer(c.clock, c.cfg.StatusPollInterval)
	defer statusPoll.stop()
	statusFull := newRearmingTimer(c.clock, c.cfg.StatusFullInterval)
	defer statusFull.stop()

	for {
		select {
		case <-ctx.Done():
			// A Hello after Draining would put the node back in service.
			// Draining 之后再到的 Hello 会让节点重新接活。
			back.stop()
			return nil, c.drain(stream, reader, "agent shutting down", c.cfg.StopDrainTimeout, nil)

		case next := <-back.links():
			return next, nil

		case <-c.leftChanged:
			if err := c.sendLeftLinks(stream); err != nil {
				return nil, c.streamError("link retirement", err)
			}

		case err := <-reader.errs:
			return nil, c.streamError("recv", err)

		case frame := <-reader.frames:
			if err := sess.handle(ctx, frame); err != nil {
				return nil, err
			}

		case <-heartbeat.C():
			if err := sess.beat(); err != nil {
				return nil, err
			}
			heartbeat.arm()

		case <-statusPoll.C():
			if err := sess.report(false); err != nil {
				return nil, c.streamError("status report", err)
			}
			if err := sess.reportModelPull(false); err != nil {
				return nil, c.streamError("model pull report", err)
			}
			if err := sess.reportComfyUIManaged(false); err != nil {
				return nil, c.streamError("comfyui managed report", err)
			}
			if err := sess.reportAgentUpgrade(false); err != nil {
				return nil, c.streamError("agent upgrade report", err)
			}
			if err := sess.reportCLIUsage(false); err != nil {
				return nil, c.streamError("cli usage report", err)
			}
			if err := sess.reportRemoteProviders(false); err != nil {
				return nil, c.streamError("remote providers report", err)
			}
			if err := sess.reportPressureChange(); err != nil {
				return nil, c.streamError("load report", err)
			}
			statusPoll.arm()

		case <-statusFull.C():
			if err := sess.report(true); err != nil {
				return nil, c.streamError("status report", err)
			}
			statusFull.arm()
		}
	}
}

// controlSession is the mutable state of one Control stream.
type controlSession struct {
	client *Client
	stream ControlStream
	reader *controlReader
	back   *pathReturn

	// unacked counts heartbeats sent since the last HeartbeatAck.
	unacked int
	// sentLoad and sentVerdict record the admission verdict the last
	// heartbeat carried (pressure plus its reasons), so a change can be
	// reported before the next one.
	sentLoad    bool
	sentVerdict string
	// reported maps runtime id to the material part of the last reported
	// snapshot, so a report is only sent when something actually changed.
	reported map[string][]byte
	// reportedRev maps runtime id to the Snapshot.Revision that reported
	// holds the key of. While the Manager still reports the same non-zero
	// revisions, nothing material can have changed, so report skips the
	// Snapshot copy, the proto conversion and the key encoding altogether.
	//
	// reportedRev 记录 reported 中各 key 对应的 Snapshot.Revision。只要 Manager
	// 仍报告相同的非零版本号，实质内容就不可能变化，report 因而完全跳过 Snapshot
	// 拷贝、proto 转换与 key 编码。
	reportedRev map[string]uint64
	// reportedModelPull is the deterministic encoding of the last
	// ModelPullReport sent, so reportModelPull only sends again once
	// something in it actually changed (STATUS.md's P2 model distribution
	// subtask 2). nil before the first report, which always differs from
	// any real encoding and so is always sent.
	reportedModelPull []byte
	// reportedComfyUIManaged is reportedModelPull's counterpart for
	// ComfyUIManagedReport (STATUS.md's P2 ComfyUI Managed Docker
	// deployment, subtask 2).
	reportedComfyUIManaged []byte
	// reportedAgentUpgrade is reportedModelPull's counterpart for
	// AgentUpgradeReport (STATUS.md's P2 Agent auto-upgrade subtask 1).
	reportedAgentUpgrade []byte
	// reportedCLIUsage is reportedModelPull's counterpart for CLIUsageReport.
	reportedCLIUsage []byte
	// reportedRemoteProviders is reportedModelPull's counterpart for
	// RemoteProvidersReport.
	// reportedRemoteProviders 是 reportedModelPull 在 RemoteProvidersReport 上的对应物。
	reportedRemoteProviders []byte
}

// handle dispatches one frame from the replica.
func (s *controlSession) handle(ctx context.Context, frame *tunnelv1.GatewayControl) error {
	c := s.client
	switch body := frame.GetBody().(type) {
	case *tunnelv1.GatewayControl_HbAck:
		s.ack(body.HbAck)
		return nil

	case *tunnelv1.GatewayControl_Ping:
		return s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Pong{
			Pong: &tunnelv1.Pong{SentUnixMs: body.Ping.GetSentUnixMs()},
		}}, "pong")

	case *tunnelv1.GatewayControl_Config:
		s.applyConfig(ctx, body.Config)
		// Success or failure is observed through the status report rather
		// than a dedicated ack frame, so one always follows.
		return s.forceReport()

	case *tunnelv1.GatewayControl_ModelPullTrigger:
		if c.cfg.ModelPuller != nil {
			c.cfg.ModelPuller.Trigger(tunnelwire.ModelPullTriggerFromProto(body.ModelPullTrigger))
		}
		// Same rule as GatewayControl_Config: no dedicated ack, the next
		// status report (forced here) is how the Gateway observes an
		// unknown name being rejected or a known one starting to move.
		return s.forceReportModelPull()

	case *tunnelv1.GatewayControl_ComfyuiManagedAction:
		if c.cfg.ComfyUIManaged != nil {
			c.cfg.ComfyUIManaged.Trigger(tunnelwire.ComfyUIManagedActionFromProto(body.ComfyuiManagedAction))
		}
		// Same rule as GatewayControl_ModelPullTrigger: no dedicated ack,
		// the next report (forced here) is how the Gateway observes the
		// action taking effect.
		return s.forceReportComfyUIManaged()

	case *tunnelv1.GatewayControl_ComfyuiManagedCustomNodeInstall:
		if c.cfg.ComfyUIManaged != nil {
			c.cfg.ComfyUIManaged.TriggerCustomNodeInstall(tunnelwire.ComfyUIManagedCustomNodeInstallTriggerFromProto(body.ComfyuiManagedCustomNodeInstall))
		}
		// Same rule as GatewayControl_ComfyuiManagedAction: no dedicated
		// ack, the next report (forced here) is how the Gateway observes
		// the install taking effect.
		return s.forceReportComfyUIManaged()

	case *tunnelv1.GatewayControl_AgentUpgradeAction:
		if c.cfg.AgentUpgrader != nil {
			action, targetVersion := tunnelwire.AgentUpgradeActionFromProto(body.AgentUpgradeAction)
			c.cfg.AgentUpgrader.Trigger(action, targetVersion)
		}
		// Same rule as GatewayControl_ModelPullTrigger: no dedicated ack,
		// the next report (forced here) is how the Gateway observes an
		// unknown target version being rejected or a CHECK's result.
		return s.forceReportAgentUpgrade()

	case *tunnelv1.GatewayControl_RemoteProviders:
		if c.cfg.RemoteProviders == nil {
			return nil
		}
		c.cfg.RemoteProviders.Apply(tunnelwire.RemoteProvidersFromProto(body.RemoteProviders))
		// Decryption and the reload run off this goroutine; the forced report
		// carries whatever the store has so far, and the status poll sends the
		// outcome once it changes.
		// 解密与重新加载不在本协程执行；这里强制发送的回报携带存储当前的状态，结果变化后
		// 由状态轮询发送。
		return s.reportRemoteProviders(true)

	case *tunnelv1.GatewayControl_Roster:
		if c.cfg.OnRoster != nil {
			c.cfg.OnRoster(body.Roster)
		}
		return nil

	case *tunnelv1.GatewayControl_SlotHint:
		// The hint is advice; the pool clamps it to the locally configured
		// limits before acting on it.
		if pool := c.currentPool(); pool != nil {
			pool.ApplyHint(body.SlotHint)
		}
		if c.cfg.OnSlotHint != nil {
			c.cfg.OnSlotHint(body.SlotHint)
		}
		return nil

	case *tunnelv1.GatewayControl_Shutdown:
		grace := body.Shutdown.GetGracePeriod().AsDuration()
		if grace <= 0 || grace > c.cfg.DrainTimeout {
			grace = c.cfg.DrainTimeout
		}
		c.logger.Info("gateway requested shutdown; draining",
			slog.String("reason", body.Shutdown.GetReason()),
			slog.Duration("grace", grace))
		s.back.stop()
		return c.drain(s.stream, s.reader, body.Shutdown.GetReason(), grace, ErrShutdownRequested)

	case *tunnelv1.GatewayControl_Ack:
		// A second HelloAck is harmless but means the replica is confused
		// about the stream's state; note it and carry on.
		c.logger.Warn("gateway sent a duplicate HelloAck")
		return nil

	default:
		// Unknown frames are ignored on purpose: a newer Gateway must be able
		// to add control frames without breaking older Agents.
		c.logger.Debug("ignoring unknown control frame", slog.String("frame", controlFrameName(frame)))
		return nil
	}
}

// beat sends one heartbeat, or declares the replica dead once
// HeartbeatFailureThreshold heartbeats have gone unanswered. Dying here is
// what makes the Control stream the liveness verdict: the run loop reconnects
// with backoff and the replica drops this node in the meantime. Requests that
// are running are left alone (Client.lose).
func (s *controlSession) beat() error {
	c := s.client
	if s.unacked >= c.cfg.HeartbeatFailureThreshold {
		markControlTimeout(s.stream)
		return &runtime.RuntimeError{
			Code:      runtime.ErrorConnection,
			Operation: clientOperation,
			Message:   "gateway did not answer the last " + strconv.Itoa(s.unacked) + " heartbeats",
			Retryable: true,
		}
	}

	if err := s.sendHeartbeat(); err != nil {
		return err
	}
	s.unacked++
	return nil
}

// sendHeartbeat writes one heartbeat carrying the in-flight count and, when a
// load source is configured, the latest host-load sample.
//
// sendHeartbeat 写出一次心跳，携带在途请求数；配置了负载来源时一并携带最近一次主机负载采样。
func (s *controlSession) sendHeartbeat() error {
	c := s.client
	hb := &tunnelv1.Heartbeat{
		SentUnixMs:       c.clock.Now().UnixMilli(),
		InflightRequests: int32(c.inFlight()),
	}
	for id := range s.reported {
		rt, ok := c.cfg.Manager.Get(id)
		if !ok {
			continue
		}
		if reporter, ok := rt.(runtime.CLISessionReporter); ok {
			if l, ok := reporter.CLISessionLoad(); ok {
				hb.CliSessions = append(hb.CliSessions, &tunnelv1.CLISessionLoad{RuntimeId: id, Starting: l.Starting, Generating: l.Generating, WaitingTool: l.WaitingTool, Reclaimable: l.Reclaimable, Closing: l.Closing, Available: l.Available})
			}
		}
	}
	if source := c.cfg.Load; source != nil {
		if report, ok := source.Report(); ok {
			hb.Load = tunnelwire.NodeLoadToProto(report)
			s.sentVerdict, s.sentLoad = verdictOf(report), true
		}
	}
	return s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Heartbeat{Heartbeat: hb}}, "heartbeat")
}

// reportPressureChange sends an extra heartbeat when the admission verdict
// differs from the one the replica last saw, so a node coming under pressure
// is ranked last within one status poll instead of one heartbeat interval.
// The extra heartbeat does not count toward the unanswered-heartbeat
// threshold: it is a report, not a liveness probe.
//
// reportPressureChange 在准入判断与副本上次看到的不同时补发一次心跳，让进入资源紧张的
// 节点在一次状态轮询内就被排到最后，而不必等一个心跳间隔。补发的心跳不计入未应答心跳
// 阈值：它是一次上报，不是存活探测。
func (s *controlSession) reportPressureChange() error {
	source := s.client.cfg.Load
	if source == nil {
		return nil
	}
	report, ok := source.Report()
	if !ok || (s.sentLoad && verdictOf(report) == s.sentVerdict) {
		return nil
	}
	return s.sendHeartbeat()
}

// verdictOf is the part of a load report whose change is worth an extra
// heartbeat: whether the node refuses work, and why.
func verdictOf(r nodeload.Report) string {
	if !r.Pressure {
		return ""
	}
	verdict := "pressure"
	for _, reason := range r.PressureReasons {
		verdict += ":" + string(reason)
	}
	return verdict
}

// ack records the round trip of an answered heartbeat and clears the miss
// counter.
func (s *controlSession) ack(ack *tunnelv1.HeartbeatAck) {
	c := s.client
	s.unacked = 0
	if sent := ack.GetSentUnixMs(); sent > 0 {
		rtt := max(c.clock.Now().Sub(time.UnixMilli(sent)), 0)
		c.mu.Lock()
		c.rtt = rtt
		rec := c.metrics
		c.mu.Unlock()
		rec.HeartbeatRTT(rtt)
		c.leftLinksRead(time.UnixMilli(sent))
	}
}

// report sends a RuntimeStatus. A full report carries every instance and is
// the 60s reconciliation; a partial one carries only what changed since the
// last report and is sent as soon as a change is observed. Nothing is sent
// when a partial report would be empty, which is the common case.
//
// A change to the set of instances always forces a full report: a removal
// cannot be expressed by sending a subset.
func (s *controlSession) report(full bool) error {
	mgr := s.client.cfg.Manager

	// Fast path. The Manager stamps every instance with a revision that
	// moves whenever anything material changes (everything materialSnapshotKey
	// keeps), so an unchanged set of revisions proves a partial report would
	// be empty. This is the common case on every StatusPollInterval tick of
	// every replica connection, and it costs one map of integers instead of a
	// deep copy of up to 10000 discovery entries plus their proto encoding.
	// A full report never takes it: the 60s reconciliation must carry fresh
	// timestamps and re-assert the whole set.
	//
	// 快速路径。Manager 为每个实例标注一个版本号，任何实质变化（即
	// materialSnapshotKey 保留的所有内容）都会使其改变，所以版本号集合不变就证明
	// 部分上报必为空。这是每个副本连接每个 StatusPollInterval 周期里的常态，
	// 开销只是一个整数 map，而不是对多达 10000 条发现条目的深拷贝加 proto 编码。
	// 全量上报从不走这条路径：60 秒对账必须带上新的时间戳并重申整个集合。
	if src, ok := mgr.(runtime.RevisionSource); ok && !full && s.revisionsUnchanged(src.Revisions()) {
		return nil
	}

	snaps := mgr.Snapshot()
	keys := make(map[string][]byte, len(snaps))
	revs := make(map[string]uint64, len(snaps))
	// pbs[i] is nil for a snapshot whose revision matches the last report:
	// its key is reused and a proto is only built if a full report needs it.
	// pbs[i] 为 nil 表示该快照的版本号与上次上报一致：复用其 key，只有全量上报
	// 需要时才构造 proto。
	pbs := make([]*tunnelv1.RuntimeSnapshot, len(snaps))
	changedIdx := make([]int, 0, len(snaps))

	setChanged := len(snaps) != len(s.reported)
	for i, snap := range snaps {
		id := snap.Descriptor.ID
		revs[id] = snap.Revision
		prev, seen := s.reported[id]
		if !seen {
			setChanged = true
		}
		if seen && snap.Revision != 0 && s.reportedRev[id] == snap.Revision {
			keys[id] = prev
			continue
		}

		pb := tunnelwire.SnapshotToProto(snap)
		pbs[i] = pb
		key, err := materialSnapshotKey(pb)
		if err != nil {
			return err
		}
		keys[id] = key
		if !seen || !bytes.Equal(prev, key) {
			changedIdx = append(changedIdx, i)
		}
	}

	switch {
	case full || setChanged:
		all := make([]*tunnelv1.RuntimeSnapshot, len(snaps))
		for i, snap := range snaps {
			all[i] = pbs[i]
			if all[i] == nil {
				all[i] = tunnelwire.SnapshotToProto(snap)
			}
		}
		if err := s.sendStatus(all, true); err != nil {
			return err
		}
	case len(changedIdx) > 0:
		changed := make([]*tunnelv1.RuntimeSnapshot, 0, len(changedIdx))
		for _, i := range changedIdx {
			changed = append(changed, pbs[i])
		}
		if err := s.sendStatus(changed, false); err != nil {
			return err
		}
	}
	// In the nothing-to-send case keys equals reported entry for entry, so
	// recording it (and the revisions that produced it) is harmless and lets
	// the fast path resume after a revision bump that turned out immaterial.
	// 无需发送时 keys 与 reported 逐项相同，记录它（及产生它的版本号）无害，
	// 并让一次最终证明并不实质的版本号变动之后快速路径得以恢复。
	s.reported = keys
	s.reportedRev = revs
	return nil
}

// revisionsUnchanged reports whether revs is exactly the set of revisions the
// last successful report recorded, with no unversioned (zero) entry in it.
func (s *controlSession) revisionsUnchanged(revs map[string]uint64) bool {
	if len(revs) != len(s.reportedRev) || len(revs) != len(s.reported) {
		return false
	}
	for id, rev := range revs {
		if rev == 0 || s.reportedRev[id] != rev {
			return false
		}
	}
	return true
}

// forceReport sends a full report regardless of what changed, which is how a
// configuration change is acknowledged.
func (s *controlSession) forceReport() error {
	s.reported = map[string][]byte{}
	s.reportedRev = nil
	return s.report(true)
}

func (s *controlSession) sendStatus(snaps []*tunnelv1.RuntimeSnapshot, full bool) error {
	return s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
		Snapshots:  snaps,
		Full:       full,
		ReportedAt: timestamppb.New(s.client.clock.Now()),
	}}}, "runtime status")
}

// reportModelPull sends a ModelPullReport when the ModelPuller's snapshot has
// changed since the last one sent (or force is true). Unlike report/
// sendStatus there is no full/partial split: a manifest is operator-authored
// and small, so the whole known set is always sent, and "changed" is decided
// by comparing a deterministic encoding of that whole set rather than
// tracking each name's material part separately — the complexity
// materialSnapshotKey needs to stay a busy loop free of noisy timestamp
// churn does not pay for itself at this size (STATUS.md's P2 model
// distribution subtask 2).
//
// reportModelPull 在 ModelPuller 的快照自上次发送后发生变化（或 force 为
// true）时发送一次 ModelPullReport。与 report/sendStatus 不同，这里不做
// full/partial 拆分：清单是运维手写的、条目数量有限，所以总是发送完整的
// 已知集合，"是否变化"靠比较整个集合的确定性编码，而不是像 materialSnapshotKey
// 那样逐条追踪——那份复杂度是为了避免时间戳噪声造成忙循环，在这个规模上不
// 值得（STATUS.md P2 模型分发子任务二）。
func (s *controlSession) reportModelPull(force bool) error {
	puller := s.client.cfg.ModelPuller
	if puller == nil {
		return nil
	}
	report := tunnelwire.ModelPullReportToProto(puller.Snapshot())
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(report)
	if err != nil {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode a model pull report",
			Cause:     err,
		}
	}
	if !force && bytes.Equal(key, s.reportedModelPull) {
		return nil
	}
	if err := s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_ModelPull{ModelPull: report}}, "model pull report"); err != nil {
		return err
	}
	s.reportedModelPull = key
	return nil
}

// forceReportModelPull sends a ModelPullReport regardless of what changed,
// the ModelPuller counterpart to forceReport.
func (s *controlSession) forceReportModelPull() error {
	return s.reportModelPull(true)
}

// reportComfyUIManaged sends a ComfyUIManagedReport when the Supervisor's
// snapshot has changed since the last one sent (or force is true) —
// reportModelPull's counterpart for STATUS.md's P2 ComfyUI Managed Docker
// deployment, subtask 2. There is always at most one entry (an Agent
// manages at most one Managed instance today), so the same
// "whole-set deterministic encoding" comparison reportModelPull uses applies
// unchanged.
//
// reportComfyUIManaged 在 Supervisor 的快照自上次发送后发生变化（或 force 为
// true）时发送一次 ComfyUIManagedReport——是 reportModelPull 在 STATUS.md P2
// ComfyUI Managed Docker 部署子任务二里的对应物。今天一个 Agent 最多管理一个
// Managed 实例，因此总是最多一个条目，reportModelPull 那套"整个集合的确定性
// 编码"比较方式原样适用。
func (s *controlSession) reportComfyUIManaged(force bool) error {
	manager := s.client.cfg.ComfyUIManaged
	if manager == nil {
		return nil
	}
	report := tunnelwire.ComfyUIManagedReportToProto(manager.Snapshot())
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(report)
	if err != nil {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode a comfyui managed report",
			Cause:     err,
		}
	}
	if !force && bytes.Equal(key, s.reportedComfyUIManaged) {
		return nil
	}
	if err := s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_ComfyuiManaged{ComfyuiManaged: report}}, "comfyui managed report"); err != nil {
		return err
	}
	s.reportedComfyUIManaged = key
	return nil
}

// forceReportComfyUIManaged sends a ComfyUIManagedReport regardless of what
// changed, the Supervisor counterpart to forceReportModelPull.
func (s *controlSession) forceReportComfyUIManaged() error {
	return s.reportComfyUIManaged(true)
}

// reportAgentUpgrade sends an AgentUpgradeReport when the Checker's status
// has changed since the last one sent (or force is true) —
// reportModelPull's counterpart for STATUS.md's P2 Agent auto-upgrade
// subtask 1. There is always exactly one Status (an Agent has one running
// version, not one per named thing), so the same deterministic-encoding
// comparison reportModelPull/reportComfyUIManaged use applies unchanged,
// just over a single message instead of a repeated field.
//
// reportAgentUpgrade 在 Checker 的状态自上次发送后发生变化（或 force 为
// true）时发送一次 AgentUpgradeReport——是 reportModelPull 在 STATUS.md P2
// Agent 自动升级子任务一里的对应物。一个 Agent 只有一个正在运行的版本，不
// 是按名字各一份，因此总是恰好一个 Status，reportModelPull/
// reportComfyUIManaged 那套确定性编码比较方式原样适用，只是作用在单条消息
// 而不是 repeated 字段上。
func (s *controlSession) reportAgentUpgrade(force bool) error {
	upgrader := s.client.cfg.AgentUpgrader
	if upgrader == nil {
		return nil
	}
	report := tunnelwire.AgentUpgradeReportToProto(upgrader.Status())
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(report)
	if err != nil {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode an agent upgrade report",
			Cause:     err,
		}
	}
	if !force && bytes.Equal(key, s.reportedAgentUpgrade) {
		return nil
	}
	if err := s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_AgentUpgrade{AgentUpgrade: report}}, "agent upgrade report"); err != nil {
		return err
	}
	s.reportedAgentUpgrade = key
	return nil
}

// forceReportAgentUpgrade sends an AgentUpgradeReport regardless of what
// changed, the Checker counterpart to forceReportModelPull.
func (s *controlSession) forceReportAgentUpgrade() error {
	return s.reportAgentUpgrade(true)
}

// reportCLIUsage sends a CLIUsageReport when the cached quota has changed since
// the last one sent (or force is true) — reportModelPull's counterpart for the
// CLI subscription quota. The wire form leaves out the flags derived from the
// moment of reading, so heartbeats between two refreshes encode identically
// and send nothing; each successful query carries a new CheckedAt and is sent
// once, while a failed one keeps the last reading and so sends nothing.
//
// reportCLIUsage 在缓存的额度自上次发送后发生变化（或 force 为 true）时发送一次
// CLIUsageReport——是 reportModelPull 在 CLI 订阅额度上的对应物。线上形式不含取决于
// 读取时刻的派生标志，因此两次刷新之间的心跳编码完全相同、不发送；每次成功的查询带着新的
// CheckedAt，发送一次；失败的查询保留上一轮读数，因此也不发送。
func (s *controlSession) reportCLIUsage(force bool) error {
	source := s.client.cfg.CLIUsage
	if source == nil {
		return nil
	}
	accounts := source.Snapshot()
	// A node that never had a CLI account reports nothing; one that had and
	// lost them all (a runtime reload) reports the empty list once, so the
	// replica stops showing them.
	// 从未有过 CLI 账户的节点什么都不报；有过而全部失去（运行时重新加载）的节点报告一次
	// 空列表，让副本不再显示它们。
	if len(accounts) == 0 && !s.client.cliUsageReported.Load() {
		return nil
	}
	report := tunnelwire.CLIUsageReportToProto(accounts)
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(report)
	if err != nil {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode a cli usage report",
			Cause:     err,
		}
	}
	if !force && bytes.Equal(key, s.reportedCLIUsage) {
		return nil
	}
	if err := s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_CliUsage{CliUsage: report}}, "cli usage report"); err != nil {
		return err
	}
	s.reportedCLIUsage = key
	if len(accounts) > 0 {
		s.client.cliUsageReported.Store(true)
	}
	return nil
}

// reportRemoteProviders sends a RemoteProvidersReport when the store's report
// has changed since the last one sent (or force is true).
//
// reportRemoteProviders 在存储的回报自上次发送后发生变化（或 force 为 true）时发送一次
// RemoteProvidersReport。
func (s *controlSession) reportRemoteProviders(force bool) error {
	store := s.client.cfg.RemoteProviders
	if store == nil {
		return nil
	}
	report := tunnelwire.RemoteProvidersReportToProto(store.Snapshot())
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(report)
	if err != nil {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode a remote providers report",
			Cause:     err,
		}
	}
	if !force && bytes.Equal(key, s.reportedRemoteProviders) {
		return nil
	}
	if err := s.send(&tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_RemoteProviders{RemoteProviders: report}}, "remote providers report"); err != nil {
		return err
	}
	s.reportedRemoteProviders = key
	return nil
}

// applyConfig installs one control-plane configuration change. Failures are
// logged and left to surface in the following status report; they never break
// the stream, because a bad configuration is the control plane's problem, not
// a reason to drop a healthy tunnel.
func (s *controlSession) applyConfig(ctx context.Context, pb *tunnelv1.RuntimeConfig) {
	c := s.client
	id := pb.GetRuntimeId()
	log := c.logger.With(slog.String("runtime_id", id), slog.String("action", pb.GetAction().String()))

	switch pb.GetAction() {
	case tunnelv1.ConfigAction_CONFIG_ACTION_REMOVE:
		if err := c.cfg.Manager.Remove(ctx, id); err != nil {
			log.Error("control-plane runtime removal failed", slog.String("error", err.Error()))
			return
		}
		log.Info("runtime removed by the control plane")

	case tunnelv1.ConfigAction_CONFIG_ACTION_ADD, tunnelv1.ConfigAction_CONFIG_ACTION_REPLACE:
		cfg, apiKeyRef := tunnelwire.ConfigFromProto(pb.GetSpec())
		if cfg.ID == "" {
			cfg.ID = id
		}
		if cfg.ID == "" || (id != "" && cfg.ID != id) {
			log.Error("invalid control-plane runtime ID")
			return
		}
		// Configuration updates must not introduce a new upstream address.
		if c.cfg.LocalRuntime == nil {
			log.Error("local runtime declarations unavailable")
			return
		}
		local, ok := c.cfg.LocalRuntime(cfg.ID)
		if !ok || local.Kind != cfg.Kind || local.Normalize().BaseURL != cfg.Normalize().BaseURL {
			log.Error("runtime does not match the local declaration")
			return
		}
		if apiKeyRef != "" {
			key, err := c.resolveSecret(ctx, apiKeyRef)
			if err != nil {
				log.Error("cannot resolve the runtime credential", slog.String("error", err.Error()))
				return
			}
			cfg.APIKey = key
		}

		apply := c.cfg.Manager.Add
		if pb.GetAction() == tunnelv1.ConfigAction_CONFIG_ACTION_REPLACE {
			apply = c.cfg.Manager.Replace
		}
		if err := apply(ctx, cfg); err != nil {
			log.Error("control-plane runtime configuration failed", slog.String("error", err.Error()))
			return
		}
		log.Info("runtime configured by the control plane")

	default:
		log.Error("ignoring a runtime configuration with no action")
	}
}

// send writes one frame, tagging a failure with what was being sent.
func (s *controlSession) send(frame *tunnelv1.AgentControl, what string) error {
	if err := s.stream.Send(frame); err != nil {
		return s.client.streamError("send "+what, err)
	}
	return nil
}

// -----------------------------------------------------------------------
// Draining
// -----------------------------------------------------------------------

// drainAckTimeout bounds the wait for the replica to end the Control stream
// after the half-close.
// drainAckTimeout 限定半关闭之后等待副本结束 Control 流的时长。
const drainAckTimeout = 5 * time.Second

// drain performs the graceful shutdown of one tunnel: tell the replica to
// stop dispatching, half-close so it knows nothing more is coming, then give
// in-flight requests up to grace to finish. It returns cause unchanged so the
// caller distinguishes "the Agent is stopping" (nil) from "the replica asked
// us to leave" (ErrShutdownRequested).
//
// The caller cancels every stream once drain returns, and a cancelled stream
// drops what the replica has not read. So drain first waits for the replica
// to end the Control stream, which it does after reading Draining: from then
// on it dispatches nothing new, and whatever it dispatched before is already
// counted. The slots are then handed back, which also ends only after the
// replica has read the last response.
//
// 调用方在 drain 返回后取消所有流，而被取消的流会丢弃副本尚未读到的内容。因此 drain 先等
// 副本结束 Control 流——副本读到 Draining 之后才会这么做：此后它不再派发，而此前派发的都
// 已计入在途。随后归还槽位，这同样要等副本读完最后一个响应才结束。
func (c *Client) drain(stream ControlStream, reader *controlReader, reason string, grace time.Duration, cause error) error {
	c.setState(StateDraining)

	deadline := c.clock.Now().Add(grace)
	draining := &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Draining{Draining: &tunnelv1.Draining{
		Reason:         reason,
		DeadlineUnixMs: deadline.UnixMilli(),
	}}}
	if err := stream.Send(draining); err != nil {
		// The stream is already gone: there is nobody left to drain towards,
		// which is not a failure of the shutdown itself.
		c.logger.Debug("could not announce draining", slog.String("error", err.Error()))
		return cause
	}
	if err := stream.CloseSend(); err != nil {
		c.logger.Debug("could not half-close the control stream", slog.String("error", err.Error()))
	}

	// A replica that does not answer would never end the slots either, so
	// only the requests themselves are waited for.
	// 不应答的副本也不会结束槽位，此时只等请求本身。
	if c.waitControlEnd(context.Background(), reader, min(drainAckTimeout, grace)) {
		if pool := c.currentPool(); pool != nil {
			pool.SetDraining(true)
		}
		for _, pool := range c.retiringPools() {
			pool.SetDraining(true)
		}
	}
	if c.waitInFlight(deadline) {
		c.logger.Info("tunnel drained", slog.String("reason", reason))
	}
	return cause
}

// waitControlEnd discards frames until the replica ends the Control stream,
// and reports whether it did so cleanly within timeout and before ctx ended.
//
// waitControlEnd 丢弃收到的帧，直到副本结束 Control 流，并报告它是否在 timeout 内、且在
// ctx 结束之前正常结束。
func (c *Client) waitControlEnd(ctx context.Context, reader *controlReader, timeout time.Duration) bool {
	timer, stop := c.clock.NewTimer(timeout)
	defer stop()
	for {
		select {
		case <-reader.frames:
		case err := <-reader.errs:
			return errors.Is(err, io.EOF)
		case <-ctx.Done():
			return false
		case <-timer:
			c.logger.Debug("the replica did not end the control stream in time")
			return false
		}
	}
}

// waitInFlight blocks until no request is running or the deadline passes, and
// reports whether none is.
// waitInFlight 阻塞到没有请求在执行或期限已过，并报告是否已没有请求在执行。
func (c *Client) waitInFlight(deadline time.Time) bool {
	for c.inFlight() > 0 {
		remaining := deadline.Sub(c.clock.Now())
		if remaining <= 0 {
			c.logger.Warn("draining deadline reached with requests still in flight",
				slog.Int("inflight", c.inFlight()))
			return false
		}
		// A closing slot ends the wait at once; the poll covers a counter
		// of the caller's own, and a wake-up another drain took.
		// 槽关闭会立即结束等待；轮询兜住调用方自带的计数器，以及被另一次排空取走的唤醒。
		var finished <-chan struct{}
		if pool := c.currentPool(); pool != nil {
			finished = pool.finished
		}
		timer, stop := c.clock.NewTimer(min(c.cfg.StatusPollInterval, remaining))
		select {
		case <-timer:
		case <-finished:
		}
		stop()
	}
	return true
}

// inFlight counts the requests running on this tunnel: the slot pools' own
// tally, unless the caller installed a counter of its own.
func (c *Client) inFlight() int {
	if c.cfg.InFlight != nil {
		return c.cfg.InFlight()
	}
	n := 0
	if pool := c.currentPool(); pool != nil {
		n = pool.InFlight()
	}
	for _, pool := range c.retiringPools() {
		n += pool.InFlight()
	}
	return n
}

// resolveSecret turns an api_key_ref into a credential. Neither the reference
// nor the credential is ever logged.
func (c *Client) resolveSecret(ctx context.Context, ref string) (string, error) {
	if c.cfg.Secrets == nil {
		return "", &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			Operation: clientOperation,
			Message:   "the control plane named a secret but no secret resolver is configured",
		}
	}
	key, err := c.cfg.Secrets.Resolve(ctx, ref)
	if err != nil {
		return "", &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			Operation: clientOperation,
			Message:   "cannot resolve the named secret",
			Cause:     err,
		}
	}
	return key, nil
}

// -----------------------------------------------------------------------
// Stream reader
// -----------------------------------------------------------------------

// controlReader turns the blocking Recv of a stream into channels the control
// loop can select on. It owns exactly one goroutine, which ends when the
// stream fails or the stream context is cancelled — the caller cancels that
// context before calling wait, so no reader outlives its connection attempt.
type controlReader struct {
	frames chan *tunnelv1.GatewayControl
	errs   chan error
	done   chan struct{}
}

func startControlReader(ctx context.Context, stream ControlStream) *controlReader {
	r := &controlReader{
		frames: make(chan *tunnelv1.GatewayControl),
		errs:   make(chan error, 1),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(r.done)
		for {
			frame, err := stream.Recv()
			if err != nil {
				select {
				case r.errs <- err:
				case <-ctx.Done():
				}
				return
			}
			select {
			case r.frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return r
}

// wait blocks until the reader goroutine has exited.
func (r *controlReader) wait() { <-r.done }

// -----------------------------------------------------------------------
// Timers
// -----------------------------------------------------------------------

// rearmingTimer is a periodic timer built from runtime.Clock, which has no
// ticker. It is armed on creation and re-armed by the loop after each fire,
// so a slow iteration delays the next tick instead of queueing ticks up.
type rearmingTimer struct {
	clock    runtime.Clock
	interval time.Duration
	ch       <-chan time.Time
	stopFn   func() bool
}

func newRearmingTimer(clock runtime.Clock, interval time.Duration) *rearmingTimer {
	t := &rearmingTimer{clock: clock, interval: interval}
	t.arm()
	return t
}

func (t *rearmingTimer) C() <-chan time.Time { return t.ch }

func (t *rearmingTimer) arm() {
	t.ch, t.stopFn = t.clock.NewTimer(t.interval)
}

func (t *rearmingTimer) stop() {
	if t.stopFn != nil {
		t.stopFn()
	}
}

// -----------------------------------------------------------------------
// Helpers
// -----------------------------------------------------------------------

// materialSnapshotKey renders the part of a snapshot worth reporting a change
// for. Timestamps and the health-check latency are cleared first: they move
// on every health check even when nothing about the runtime changed, and
// reporting on them would turn the change-triggered report into a busy loop.
func materialSnapshotKey(pb *tunnelv1.RuntimeSnapshot) ([]byte, error) {
	clone, ok := proto.Clone(pb).(*tunnelv1.RuntimeSnapshot)
	if !ok {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot clone a runtime snapshot",
		}
	}
	clone.UpdatedAt = nil
	if clone.Probe != nil {
		clone.Probe.ProbedAt = nil
	}
	if clone.Health != nil {
		clone.Health.CheckedAt = nil
		clone.Health.Latency = nil
	}
	if clone.Discovery != nil {
		clone.Discovery.DiscoveredAt = nil
	}

	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	if err != nil {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorProtocol,
			Operation: clientOperation,
			Message:   "cannot encode a runtime snapshot",
			Cause:     err,
		}
	}
	return key, nil
}

// controlFrameName renders a Gateway frame's body for a log line, without
// touching its contents.
func controlFrameName(frame *tunnelv1.GatewayControl) string {
	switch frame.GetBody().(type) {
	case *tunnelv1.GatewayControl_Ack:
		return "HelloAck"
	case *tunnelv1.GatewayControl_HbAck:
		return "HeartbeatAck"
	case *tunnelv1.GatewayControl_Config:
		return "RuntimeConfig"
	case *tunnelv1.GatewayControl_SlotHint:
		return "SlotHint"
	case *tunnelv1.GatewayControl_Roster:
		return "GatewayRoster"
	case *tunnelv1.GatewayControl_Shutdown:
		return "Shutdown"
	case *tunnelv1.GatewayControl_Ping:
		return "Ping"
	case *tunnelv1.GatewayControl_ModelPullTrigger:
		return "ModelPullTrigger"
	case *tunnelv1.GatewayControl_AgentUpgradeAction:
		return "AgentUpgradeAction"
	case nil:
		return "empty frame"
	default:
		return "unknown frame"
	}
}
