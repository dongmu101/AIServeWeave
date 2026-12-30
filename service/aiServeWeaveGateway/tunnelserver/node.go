package tunnelserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/comfyuimanagedstatus"
	"AIServeWeave/common/modelpullstatus"
	"AIServeWeave/common/nodeload"
	"AIServeWeave/common/remoteprovider"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// node is everything this replica knows about one connected Agent: its Control
// streams, its parked slots, and the runtime inventory it last reported.
//
// A node entry is keyed by node_id and shared by every stream that
// authenticated as that node, because slots and Control arrive as separate
// gRPC streams with no ordering between them. It is dropped only once the last
// of those streams is gone.
type node struct {
	id      string
	srv     *Server
	metrics *recorder

	mu sync.Mutex

	// controls holds the live Control streams. There is normally exactly
	// one; a second appears briefly when an Agent reconnects before this
	// replica has noticed the old stream die, and both are kept so a
	// broadcast reaches whichever one is actually alive.
	controls map[*controlSession]struct{}

	agentVersion string
	resources    *tunnelv1.NodeResources
	// runtimeIDs records the IDs at handshake. Status reports carry later changes.
	runtimeIDs []string
	// labels are what the Agent declared in Hello. They are taken at face
	// value and must never decide authorization — see the proto's note on
	// Hello.labels.
	//
	// labels 是 Agent 在 Hello 中声明的内容。它们被原样采信，且绝不能参与授权判断
	// ——见 proto 中对 Hello.labels 的说明。
	labels map[string]string

	// snapshots is the runtime inventory, keyed by runtime_id. A report with
	// full set replaces the map wholesale; an incremental report merges, so
	// an instance that stopped changing is not forgotten between full
	// reconciliations.
	snapshots map[string]runtime.Snapshot
	// modelPulls is this node's last-reported model pull status, keyed by
	// name (STATUS.md's P2 model distribution subtask 2). Unlike snapshots
	// this is always replaced wholesale on every report: the Agent's
	// manifest is small and operator-authored, so there is no incremental-
	// merge case worth the complexity RuntimeStatus's full/partial split
	// carries.
	//
	// modelPulls 是该节点最后一次上报的模型拉取状态，按名字索引（STATUS.md
	// P2 模型分发子任务二）。与 snapshots 不同，它每次上报都整份替换：
	// Agent 的清单是运维手写的、体量有限，不值得为它承担 RuntimeStatus
	// full/partial 拆分那份复杂度。
	modelPulls map[string]modelpullstatus.Status
	// comfyUIManaged is this node's last-reported Managed ComfyUI container
	// status, keyed by container name (STATUS.md's P2 ComfyUI Managed
	// Docker deployment subtask 2). Like modelPulls, it is always replaced
	// wholesale on every report — an Agent manages at most one Managed
	// instance today, so there is nothing to merge incrementally.
	//
	// comfyUIManaged 是该节点最后一次上报的 Managed ComfyUI 容器状态，按容
	// 器名索引（STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务二）。与
	// modelPulls 一样，它每次上报都整份替换——今天一个 Agent 最多管理一个
	// Managed 实例，没有什么需要增量合并。
	comfyUIManaged map[string]comfyuimanagedstatus.Status
	// cliUsage is this node's last-reported CLI subscription quota. Like
	// modelPulls it is replaced wholesale on every report, and it is held as
	// the Agent sent it: bounding and vocabulary checks happen where it is
	// rendered (nodeview.CLIUsageFromAccounts), the one allowlist every
	// console-facing view passes through.
	//
	// cliUsage 是该节点最后一次上报的 CLI 订阅额度。与 modelPulls 一样，每次上报都整份
	// 替换，并按 Agent 发来的原样保存：数量与词表检查发生在渲染处
	// （nodeview.CLIUsageFromAccounts），那是所有面向控制台的视图都要经过的唯一允许列表。
	cliUsage []cliusagestatus.Account
	// cliUsageAt is when this replica received cliUsage, on its own clock.
	// cliUsageAt 是本副本按自己的时钟收到 cliUsage 的时刻。
	cliUsageAt time.Time
	// nodeKey is the DER SubjectPublicKeyInfo of the certificate on the most
	// recent Control stream; remoteProviders is the node's last-reported
	// remote provider outcome, hasRemoteProviders whether one arrived. See
	// remoteproviders.go.
	//
	// nodeKey 是最近一条 Control 流所用证书的 DER SubjectPublicKeyInfo；remoteProviders
	// 是该节点最后一次上报的远程供应商结果，hasRemoteProviders 表示是否收到过。见
	// remoteproviders.go。
	nodeKey            []byte
	remoteProviders    remoteprovider.Report
	hasRemoteProviders bool

	lastHeartbeat time.Time
	inflight      int
	reportedIdle  int
	cliSessions   map[string]runtime.CLISessionLoad
	// load is the host load the last heartbeat carried; hasLoad is false when
	// that heartbeat carried none, so an older Agent stays "not reported".
	//
	// load 是最近一次心跳携带的主机负载；该心跳未携带时 hasLoad 为 false，使旧版 Agent
	// 保持「未上报」。
	load    nodeload.Report
	hasLoad bool
	// rtt is the smoothed round trip time of this replica's Control pings
	// to the node; hasRTT is false until the current stream answered one.
	//
	// rtt 是本副本对该节点 Control Ping 往返时间的平滑值；当前流应答第一个 Ping 之前
	// hasRTT 为 false。
	rtt      time.Duration
	hasRTT   bool
	draining bool
	// maintenance is set from the Registry's GatewayRoster.maintenance_node_ids
	// (STATUS.md's P01), not by the Agent. Unlike draining it never closes
	// idle slots or the Control stream: a node under operator-forced
	// maintenance stays fully connected and finishes in-flight work, it is
	// merely excluded from new dispatch (scheduler.go).
	maintenance bool

	// idle holds parked slots per class, most recently parked last. Reuse is
	// LIFO because a slot that just finished a request is the one most likely
	// to still have a warm TCP window and an unexpired NAT mapping.
	idle map[tunnelv1.SlotClass][]*slot
	// live counts every open slot stream, parked or busy, so the node entry
	// is not dropped while a request is still running on it.
	live int
	// slots holds the same open slots, so those of a retired link can be found
	// whether parked or busy.
	// slots 保存同一批已打开的槽，使已退役链路上的槽无论停放还是忙碌都能找到。
	slots map[*slot]struct{}
	// linkID is the link of the newest Control stream, and warming marks the
	// classes that link has parked no slot of yet. A node that has just
	// reconnected has no idle slot for a round trip or two, which says nothing
	// about its load.
	//
	// linkID 是最新 Control 流的链路；warming 标记该链路尚未停放过槽的 class。刚重连的节点
	// 会有一两个往返没有空闲槽，这不代表它忙。
	linkID  string
	warming map[tunnelv1.SlotClass]bool
	// liveByClass is the same count split per class, which is what the slot
	// occupancy gauge needs: busy is what is open minus what is parked, and
	// that subtraction is only meaningful within one class.
	//
	// liveByClass 是同一个计数按 class 拆开的结果，这正是槽位占用量表所需要的：
	// busy 等于已打开减去已停放，而这个减法只在同一个 class 内才有意义。
	liveByClass map[tunnelv1.SlotClass]int

	// opened marks the classes this node has ever had a slot of. It tells a
	// class whose slots are all busy or rotating, which is worth waiting for,
	// from one the node does not offer at all.
	//
	// opened 标记该节点曾经有过槽的 class。它把「槽都在忙或正在轮换」（值得等）与
	// 「节点根本不提供该 class」区分开。
	opened map[tunnelv1.SlotClass]bool
	// waiters are the dispatches waiting for a slot of a class, oldest first.
	// While a class has waiters every slot that frees up goes straight to the
	// first of them and none is parked, so a later arrival cannot overtake.
	//
	// waiters 是正在等待某个 class 的槽的分发，最早的在前。某 class 有等待者时，每个空出
	// 的槽都直接交给最前面的等待者而不停放，因此后到者无法插队。
	waiters map[tunnelv1.SlotClass][]*slotWaiter
	// gone is set once the server dropped this entry; a dispatch that looked
	// it up just before must not start waiting on it.
	// gone 在服务端移除该条目后置位；在此之前刚查到它的分发不得再开始等待。
	gone bool

	// revoked is closed exactly once, by kill, to interrupt every Control
	// stream's blocking Recv from outside its own read loop — the mechanism
	// STATUS.md's S03 needs so a disable takes effect against a connection
	// that is already open, not just against the next handshake attempt.
	revoked     chan struct{}
	revokedOnce sync.Once

	// static is the immutable part of this node's scheduling view: what the
	// Hello declared and the runtime inventory sorted by runtime_id. It is
	// replaced, never edited, by publishStaticLocked whenever one of its
	// sources changes (under mu), so a reader can use it without mu and
	// without copying. Everything that moves per request — idle slots,
	// in-flight count, liveness, drain and maintenance flags — stays under
	// mu and is read fresh each time. See schedview.go.
	//
	// static 是该节点调度视图中不可变的部分：Hello 所声明的内容，以及按 runtime_id 排序
	// 的运行时清单。其来源之一变化时，publishStaticLocked 会（在 mu 下）整份替换而绝不
	// 原地修改，因此读者无需持有 mu、也无需拷贝。每请求都在变的部分——空闲槽、在途数、
	// 存活、draining 与 maintenance 标志——仍然受 mu 保护并每次实时读取。见 schedview.go。
	static atomic.Pointer[nodeStatic]
}

// nodeStatic is the value node.static holds. Nothing reachable from it is
// ever mutated after publication.
//
// nodeStatic 是 node.static 持有的值。发布之后，从它可达的任何内容都不会再被修改。
type nodeStatic struct {
	resources *tunnelv1.NodeResources
	labels    map[string]string
	runtimes  []runtime.Snapshot
}

// publishStaticLocked rebuilds and publishes n.static from the node's
// current fields. The caller holds n.mu. labels and resources are only ever
// replaced wholesale (Control's Hello handling), never edited in place,
// which is what makes sharing them safe.
//
// publishStaticLocked 依据节点当前字段重建并发布 n.static。调用方须持有 n.mu。labels
// 与 resources 只会被整份替换（Control 的 Hello 处理），从不原地修改，这正是共享它们
// 安全的原因。
func (n *node) publishStaticLocked() {
	runtimes := make([]runtime.Snapshot, 0, len(n.snapshots))
	for _, snap := range n.snapshots {
		runtimes = append(runtimes, snap)
	}
	slices.SortFunc(runtimes, func(a, b runtime.Snapshot) int {
		return strings.Compare(a.Descriptor.ID, b.Descriptor.ID)
	})
	n.static.Store(&nodeStatic{resources: n.resources, labels: n.labels, runtimes: runtimes})
}

// liveLocked reports whether the node is live at now. The caller holds n.mu.
//
// A node with no Control stream is not live no matter how recent its last
// heartbeat was: without Control there is nothing to send it a roster or a
// shutdown, and its slots are about to follow.
//
// liveLocked 报告节点在 now 时刻是否存活。调用方须持有 n.mu。
//
// 没有 Control 流的节点，无论最近一次心跳多新，都不算存活：没有 Control 就无法向它下发
// 名册或 shutdown，它的槽位也即将随之消失。
func (n *node) liveLocked(now time.Time, heartbeatTimeout time.Duration) bool {
	return len(n.controls) > 0 && !n.draining &&
		!n.lastHeartbeat.IsZero() && now.Sub(n.lastHeartbeat) <= heartbeatTimeout
}

func newNode(id string, srv *Server) *node {
	return &node{
		id:             id,
		srv:            srv,
		metrics:        srv.metrics.forNode(id),
		controls:       make(map[*controlSession]struct{}),
		snapshots:      make(map[string]runtime.Snapshot),
		modelPulls:     make(map[string]modelpullstatus.Status),
		comfyUIManaged: make(map[string]comfyuimanagedstatus.Status),
		idle:           make(map[tunnelv1.SlotClass][]*slot),
		slots:          make(map[*slot]struct{}),
		warming:        make(map[tunnelv1.SlotClass]bool),
		liveByClass:    make(map[tunnelv1.SlotClass]int),
		opened:         make(map[tunnelv1.SlotClass]bool),
		waiters:        make(map[tunnelv1.SlotClass][]*slotWaiter),
		revoked:        make(chan struct{}),
	}
}

// kill forcibly ends this node's connection: every open Control stream's read
// loop observes n.revoked closed and returns, which ends that Control RPC and
// closes the stream from this replica's side — an Agent whose node_id was
// just disabled cannot keep the link open by refusing to cooperate, unlike a
// graceful Draining notice, which only ever asks. Idle slots are closed the
// same way an Agent-announced drain closes them; a request already in flight
// on a busy slot is left to finish or fail on its own, the same restraint
// Server.Close already applies fleet-wide — severing a data-plane stream
// mid-request is a strictly worse failure mode for whoever is waiting on it
// than letting it run out.
//
// kill 强制结束该节点的连接：每一条打开的 Control 流的读循环观察到 n.revoked 被关闭后
// 返回，从而结束那次 Control RPC 并由本副本一侧关闭连接——一个刚被禁用节点的 Agent
// 无法通过拒绝配合来维持这条链路，这与只是请求的 Draining 通告不同。空闲槽的处理方式与
// Agent 主动宣告 draining 时一致；仍在处理中的忙碌槽不做打断，这与 Server.Close 在整个
// 副本范围内已经采用的克制一致——对正等待结果的一方来说，中途掐断数据面的流，是比让它
// 跑完更糟的失败方式。
func (n *node) kill() {
	n.revokedOnce.Do(func() {
		close(n.revoked)

		n.drain(errors.New("node is disabled"))
	})
}

// drain stops dispatching to the node: idle slots are closed with cause,
// because leaving them in the set would make the node look like it still has
// capacity, and whoever waits for a slot is told there will be none.
//
// drain 停止向该节点分发：空闲槽以 cause 关闭，因为留在集合里会让节点看起来仍有容量；
// 正在等槽的一方则得知不会再有槽。
func (n *node) drain(cause error) {
	n.mu.Lock()
	n.draining = true
	idle := n.idle
	n.idle = make(map[tunnelv1.SlotClass][]*slot)
	n.releaseWaitersLocked()
	n.mu.Unlock()

	for _, stack := range idle {
		for _, sl := range stack {
			sl.close(cause)
		}
	}
}

// setMaintenance records the Registry's current maintenance flag for this
// node_id (STATUS.md's P01). It is not idempotent-checked against the
// previous value: the caller (Server.SetRoster) already diffs the roster's
// set, and a redundant call here is a cheap no-op assignment either way.
func (n *node) setMaintenance(maintenance bool) {
	n.mu.Lock()
	n.maintenance = maintenance
	n.mu.Unlock()
}

// NodeInfo is a point-in-time view of one connected node, for the scheduler.
// It is a copy: holding one never blocks the tunnel.
type NodeInfo struct {
	NodeID       string
	AgentVersion string
	Resources    *tunnelv1.NodeResources
	// RuntimeIDs lists the instances advertised at handshake.
	RuntimeIDs []string
	// Labels are the operator-assigned facts the Agent declared, which routing
	// rules select on. They are a preference about where work should go, never
	// permission to receive it: a compromised Agent could claim any label.
	//
	// Labels 是 Agent 声明的、由运维赋予的事实，路由规则据此选择。它们表达的是「工作
	// 应该去哪」的偏好，绝不是「有权接收工作」：被攻破的 Agent 可以声称任何标签。
	Labels map[string]string
	// Runtimes is the last reported inventory, sorted by runtime_id so two
	// consecutive reads of an unchanged node compare equal.
	Runtimes []runtime.Snapshot
	// IdleSlots counts slots parked and ready to take a request right now,
	// per class. It is the only honest measure of spare capacity on this
	// link: the Agent's heartbeat figure is a snapshot from its side and is
	// already stale by the time it is read.
	IdleSlots map[tunnelv1.SlotClass]int
	// InflightRequests is what the Agent last reported across all replicas,
	// not just this one.
	InflightRequests int
	LastHeartbeat    time.Time
	// Draining is set once the Agent has announced it is shutting down. A
	// draining node must not be given new work, but its in-flight requests
	// are still running.
	Draining bool
	// Maintenance is set by an operator via the Registry (STATUS.md's P01),
	// not by the Agent. It excludes the node from new dispatch the same way
	// Draining does, but does not mean the node is on its way out: it stays
	// Live and its Control stream is untouched.
	Maintenance bool
	// Live reports whether a Control stream is established and the last
	// heartbeat is recent enough.
	Live bool
	// CLIUsage is the last-reported CLI subscription quota, sorted by kind.
	// It is untrusted Agent input, bounded when rendered.
	//
	// CLIUsage 是最后一次上报的 CLI 订阅额度，按 kind 排序。它是不受信任的 Agent
	// 输入，渲染时再做限制。
	CLIUsage []cliusagestatus.Account
	// Load is the live host load the node reported on its last heartbeat, or
	// nil when it has reported none (an older Agent, or no heartbeat yet).
	// Nil is "not reported", never "idle".
	//
	// Load 是该节点在最近一次心跳上报的实时主机负载；未上报时（旧版 Agent 或尚无心跳）
	// 为 nil。nil 表示「未上报」，绝不表示「空闲」。
	Load *nodeload.Report
	// RTT is the smoothed round trip time of this replica's link to the node,
	// zero while unknown (pinging disabled, or no Pong on this stream yet).
	//
	// RTT 是本副本到该节点链路的平滑往返时间；未知时（未启用 Ping，或本条流尚无 Pong）为零。
	RTT time.Duration
}

// Nodes returns a view of every node connected to this replica, sorted by
// node_id.
func (s *Server) Nodes() []NodeInfo {
	s.mu.RLock()
	nodes := make([]*node, 0, len(s.nodes))
	for _, n := range s.nodes {
		nodes = append(nodes, n)
	}
	s.mu.RUnlock()

	now := s.clock.Now()
	infos := make([]NodeInfo, 0, len(nodes))
	for _, n := range nodes {
		infos = append(infos, n.info(now, s.cfg.HeartbeatTimeout))
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].NodeID < infos[j].NodeID })
	return infos
}

// Node returns the view of one node, or false when this replica holds no
// tunnel to it.
func (s *Server) Node(nodeID string) (NodeInfo, bool) {
	n, ok := s.lookup(nodeID)
	if !ok {
		return NodeInfo{}, false
	}
	return n.info(s.clock.Now(), s.cfg.HeartbeatTimeout), true
}

// TriggerModelPull asks nodeID to start pulling names, if it holds an active
// Control stream to this replica (STATUS.md's P2 model distribution subtask
// 2). It returns an error otherwise — including when the node is connected
// only to a sibling replica — per the tunnelserver package's "no forwarding"
// boundary (README's 四条约束第四条): a caller that does not already know
// which replica a node is on has to be told by whatever tracks roster
// membership, the same limitation the admin listener's per-replica views
// already carry.
//
// A successful call only means the trigger reached the Agent over the wire;
// per GatewayControl_Config's existing precedent there is no dedicated ack,
// so whether a name was known to the Agent's manifest is only observable
// from the ModelPullReport that follows (ModelPullStatus, below).
func (s *Server) TriggerModelPull(nodeID string, names []string) error {
	n, ok := s.lookup(nodeID)
	if !ok {
		return fmt.Errorf("tunnelserver: node %q is not connected to this replica", nodeID)
	}
	n.mu.Lock()
	connected := len(n.controls) > 0
	n.mu.Unlock()
	if !connected {
		return fmt.Errorf("tunnelserver: node %q has no active control stream on this replica", nodeID)
	}
	n.broadcast(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ModelPullTrigger{
		ModelPullTrigger: tunnelwire.ModelPullTriggerToProto(names),
	}})
	return nil
}

// ModelPullStatus returns this replica's last-known model pull status for
// nodeID, and whether the node is known to this replica at all. A known node
// with no reports yet (no manifest configured, Agent predates this feature,
// or no report has arrived) returns an empty, true result.
func (s *Server) ModelPullStatus(nodeID string) ([]modelpullstatus.Status, bool) {
	n, ok := s.lookup(nodeID)
	if !ok {
		return nil, false
	}
	return n.modelPullSnapshot(), true
}

// TriggerComfyUIManagedAction asks nodeID to apply action to its one
// locally-declared Managed ComfyUI instance, if it holds an active Control
// stream to this replica (STATUS.md's P2 ComfyUI Managed Docker deployment,
// subtask 2). It returns an error otherwise — including when the node is
// connected only to a sibling replica — the same "no forwarding" boundary
// TriggerModelPull observes.
//
// A successful call only means the action reached the Agent over the wire;
// per GatewayControl_ModelPullTrigger's existing precedent there is no
// dedicated ack, so its effect is only observable from the
// ComfyUIManagedReport that follows (ComfyUIManagedStatus, below).
func (s *Server) TriggerComfyUIManagedAction(nodeID string, action comfyuimanagedstatus.Action) error {
	n, ok := s.lookup(nodeID)
	if !ok {
		return fmt.Errorf("tunnelserver: node %q is not connected to this replica", nodeID)
	}
	n.mu.Lock()
	connected := len(n.controls) > 0
	n.mu.Unlock()
	if !connected {
		return fmt.Errorf("tunnelserver: node %q has no active control stream on this replica", nodeID)
	}
	n.broadcast(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ComfyuiManagedAction{
		ComfyuiManagedAction: tunnelwire.ComfyUIManagedActionToProto(action),
	}})
	return nil
}

// TriggerComfyUIManagedCustomNodeInstall asks nodeID to install name — its
// own local allowlist decides whether name is known, never a URL this call
// carries — into its one locally-declared Managed ComfyUI instance's
// custom-nodes directory (STATUS.md's P2 ComfyUI Managed Docker deployment,
// subtask 4). Same "connected to this replica or refused" boundary as
// TriggerComfyUIManagedAction; same "no dedicated ack" contract — a
// ComfyUIManagedReport is how the caller observes what happened.
//
// TriggerComfyUIManagedCustomNodeInstall 要求 nodeID 把 name（是否已知由它
// 自己本地的允许列表决定，本调用从不携带 URL）安装进它本地已声明的那一个
// Managed ComfyUI 实例的自定义节点目录（STATUS.md 的 P2 ComfyUI Managed
// Docker 部署子任务四）。与 TriggerComfyUIManagedAction 同一"连到本副本才
// 转发，否则拒绝"边界；同一"不设专门 ack"约定——调用方经由
// ComfyUIManagedReport 观察发生了什么。
func (s *Server) TriggerComfyUIManagedCustomNodeInstall(nodeID, name string) error {
	n, ok := s.lookup(nodeID)
	if !ok {
		return fmt.Errorf("tunnelserver: node %q is not connected to this replica", nodeID)
	}
	n.mu.Lock()
	connected := len(n.controls) > 0
	n.mu.Unlock()
	if !connected {
		return fmt.Errorf("tunnelserver: node %q has no active control stream on this replica", nodeID)
	}
	n.broadcast(&tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ComfyuiManagedCustomNodeInstall{
		ComfyuiManagedCustomNodeInstall: tunnelwire.ComfyUIManagedCustomNodeInstallTriggerToProto(name),
	}})
	return nil
}

// ComfyUIManagedStatus returns this replica's last-known Managed ComfyUI
// status for nodeID, and whether the node is known to this replica at all. A
// known node with no reports yet (Managed mode not configured, Agent
// predates this feature, or no report has arrived) returns an empty, true
// result.
func (s *Server) ComfyUIManagedStatus(nodeID string) ([]comfyuimanagedstatus.Status, bool) {
	n, ok := s.lookup(nodeID)
	if !ok {
		return nil, false
	}
	return n.comfyUIManagedSnapshot(), true
}

func (n *node) info(now time.Time, heartbeatTimeout time.Duration) NodeInfo {
	n.mu.Lock()
	defer n.mu.Unlock()

	var runtimes []runtime.Snapshot
	if st := n.static.Load(); st != nil {
		runtimes = slices.Clone(st.runtimes)
	}
	if runtimes == nil {
		runtimes = []runtime.Snapshot{}
	}

	idle := make(map[tunnelv1.SlotClass]int, len(n.idle))
	for class, slots := range n.idle {
		if len(slots) > 0 {
			idle[class] = len(slots)
		}
	}

	return NodeInfo{
		NodeID:           n.id,
		AgentVersion:     n.agentVersion,
		Resources:        n.resources,
		RuntimeIDs:       append([]string(nil), n.runtimeIDs...),
		Labels:           maps.Clone(n.labels),
		Runtimes:         runtimes,
		IdleSlots:        idle,
		InflightRequests: n.inflight,
		LastHeartbeat:    n.lastHeartbeat,
		Draining:         n.draining,
		Maintenance:      n.maintenance,
		Live:             n.liveLocked(now, heartbeatTimeout),
		CLIUsage:         cloneCLIUsage(n.cliUsage),
		Load:             n.loadLocked(),
		RTT:              n.rttLocked(),
	}
}

// rttLocked returns the smoothed RTT, or zero while unknown. n.mu is held.
// rttLocked 返回平滑后的 RTT，未知时为零。调用方持有 n.mu。
func (n *node) rttLocked() time.Duration {
	if !n.hasRTT {
		return 0
	}
	return n.rtt
}

// observeRTT folds one ping round trip into the smoothed RTT: the first
// sample is taken as is, later ones move it a quarter of the way, so a single
// delayed Pong does not flip the scheduler's preference.
//
// observeRTT 把一次 Ping 往返并入平滑 RTT：第一个样本原样采用，之后每个样本只把它
// 推动四分之一，单个迟到的 Pong 不会让调度偏好翻转。
func (n *node) observeRTT(sample time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.hasRTT {
		n.rtt, n.hasRTT = sample, true
		return
	}
	n.rtt += (sample - n.rtt) / 4
}

// loadLocked returns a copy of the last heartbeat's load, or nil. n.mu is held.
// The report's pointer fields are never mutated after decoding, so a shallow
// copy with its own reasons slice does not alias anything that changes.
//
// loadLocked 返回最近一次心跳负载的副本，或 nil。调用方持有 n.mu。报告的指针字段解码后
// 不再修改，因此一个带独立 reasons 切片的浅拷贝不会与任何会变化的东西共用内存。
func (n *node) loadLocked() *nodeload.Report {
	if !n.hasLoad {
		return nil
	}
	load := n.load
	load.PressureReasons = slices.Clone(n.load.PressureReasons)
	return &load
}

// cloneCLIUsage copies accounts and their windows, so a NodeInfo never aliases
// the node's own slices.
//
// cloneCLIUsage 复制账户及其窗口，让 NodeInfo 不与节点自己的切片共用内存。
func cloneCLIUsage(accounts []cliusagestatus.Account) []cliusagestatus.Account {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]cliusagestatus.Account, len(accounts))
	for i, account := range accounts {
		out[i] = account
		out[i].Windows = slices.Clone(account.Windows)
	}
	return out
}

// applyCLIUsageReport replaces the node's CLI quota wholesale with the Agent's
// latest report.
//
// applyCLIUsageReport 用 Agent 的最新上报整份替换该节点的 CLI 额度。
func (n *node) applyCLIUsageReport(accounts []cliusagestatus.Account, now time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cliUsage = accounts
	n.cliUsageAt = now
}

// isEmpty reports whether the entry holds neither a Control stream nor a slot,
// and may therefore be forgotten. Callers must hold no node lock.
func (n *node) isEmpty() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.controls) == 0 && n.live == 0
}

// broadcast sends frame on every Control stream of this node. A stream that
// fails is left alone: its own reader will notice and tear it down, and
// duplicating that teardown here would race with it.
func (n *node) broadcast(frame *tunnelv1.GatewayControl) {
	n.mu.Lock()
	sessions := make([]*controlSession, 0, len(n.controls))
	for s := range n.controls {
		sessions = append(sessions, s)
	}
	n.mu.Unlock()

	for _, s := range sessions {
		if err := s.send(frame); err != nil {
			n.srv.logger.Debug("control broadcast failed",
				slog.String("node_id", n.id), slog.String("error", err.Error()))
		}
	}
}

// applyStatus merges a RuntimeStatus report into the inventory.
func (n *node) applyStatus(status *tunnelv1.RuntimeStatus, snaps []runtime.Snapshot) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if status.GetFull() {
		n.snapshots = make(map[string]runtime.Snapshot, len(snaps))
	}
	for _, snap := range snaps {
		n.snapshots[snap.Descriptor.ID] = snap
	}
	n.publishStaticLocked()
}

// applyModelPullReport replaces the node's model pull status wholesale with
// the Agent's latest report (STATUS.md's P2 model distribution subtask 2).
func (n *node) applyModelPullReport(statuses []modelpullstatus.Status) {
	n.mu.Lock()
	defer n.mu.Unlock()
	next := make(map[string]modelpullstatus.Status, len(statuses))
	for _, st := range statuses {
		next[st.Name] = st
	}
	n.modelPulls = next
}

// modelPullSnapshot returns this replica's last-known model pull status for
// the node, sorted by name.
func (n *node) modelPullSnapshot() []modelpullstatus.Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]modelpullstatus.Status, 0, len(n.modelPulls))
	for _, st := range n.modelPulls {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// applyComfyUIManagedReport replaces the node's Managed ComfyUI status
// wholesale with the Agent's latest report (STATUS.md's P2 ComfyUI Managed
// Docker deployment subtask 2).
func (n *node) applyComfyUIManagedReport(statuses []comfyuimanagedstatus.Status) {
	n.mu.Lock()
	defer n.mu.Unlock()
	next := make(map[string]comfyuimanagedstatus.Status, len(statuses))
	for _, st := range statuses {
		next[st.ContainerName] = st
	}
	n.comfyUIManaged = next
}

// comfyUIManagedSnapshot returns this replica's last-known Managed ComfyUI
// status for the node, sorted by container name.
func (n *node) comfyUIManagedSnapshot() []comfyuimanagedstatus.Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]comfyuimanagedstatus.Status, 0, len(n.comfyUIManaged))
	for _, st := range n.comfyUIManaged {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ContainerName < out[j].ContainerName })
	return out
}

// park puts a slot back into the idle set, or hands it to the dispatch that
// has waited longest for its class. It reports false when the node is
// draining or the slot is already dead, in which case the caller closes the
// slot rather than offering work to something on its way out.
//
// park 把槽放回空闲集合，或交给等待该 class 最久的分发。节点正在 draining 或槽已失效时
// 返回 false，此时调用方应关闭该槽，而不是把活派给正在离开的对象。
func (n *node) park(s *slot) bool {
	n.mu.Lock()
	if n.draining {
		n.mu.Unlock()
		return false
	}
	if queue := n.waiters[s.class]; len(queue) > 0 {
		if !s.take() {
			n.mu.Unlock()
			return false
		}
		n.setWaitersLocked(s.class, queue[1:])
		queue[0].slot <- s
	} else {
		n.idle[s.class] = append(n.idle[s.class], s)
	}
	if s.linkID == n.linkID {
		delete(n.warming, s.class)
	}
	idle, busy := n.occupancyLocked(s.class)
	n.mu.Unlock()

	n.metrics.Slots(s.class, idle, busy)
	return true
}

// acquire takes one parked slot of the given class, or returns nil when there
// is none. It never blocks and never queues: an empty idle set is backpressure,
// and the answer to backpressure is another node, not a wait. acquireWait is
// for the operations that have no other node to go to.
//
// acquire 取一个给定 class 的已停放槽，没有则返回 nil。它从不阻塞、从不排队：空闲集合
// 为空就是背压，而背压的答案是换一个节点，不是等待。没有别的节点可去的操作用
// acquireWait。
func (n *node) acquire(class tunnelv1.SlotClass) *slot {
	n.mu.Lock()
	if n.draining {
		n.mu.Unlock()
		return nil
	}
	taken := n.takeIdleLocked(class)
	idle, busy := n.occupancyLocked(class)
	n.mu.Unlock()

	n.metrics.Slots(class, idle, busy)
	return taken
}

// slotWaiter is one dispatch waiting for a slot. slot has room for the one
// value it ever carries and is closed instead when no slot will come.
//
// slotWaiter 是一次正在等槽的分发。slot 恰好容纳它唯一会携带的那个值；不会再有槽时则
// 被关闭。
type slotWaiter struct {
	slot chan *slot
}

// acquireWait takes a slot of the given class, waiting in arrival order for
// one to free up when all are busy. The wait has no limit of its own: it ends
// with ctx. It returns nil and no error as soon as no slot can be expected —
// the node is draining or gone, or never offered the class — and ctx's error
// when that ended the wait.
//
// acquireWait 取一个给定 class 的槽，全部忙碌时按到达顺序等待空出。等待自身没有上限：
// 随 ctx 结束。一旦不可能再有槽——节点正在 draining 或已离开，或从未提供该 class——立即
// 返回 nil 且无错误；因 ctx 结束等待时返回 ctx 的错误。
func (n *node) acquireWait(ctx context.Context, class tunnelv1.SlotClass) (*slot, error) {
	n.mu.Lock()
	if n.draining || n.gone {
		n.mu.Unlock()
		return nil, nil
	}
	taken := n.takeIdleLocked(class)
	var w *slotWaiter
	if taken == nil && n.opened[class] {
		w = &slotWaiter{slot: make(chan *slot, 1)}
		n.waiters[class] = append(n.waiters[class], w)
	}
	idle, busy := n.occupancyLocked(class)
	n.mu.Unlock()

	n.metrics.Slots(class, idle, busy)
	if w == nil {
		return taken, nil
	}
	select {
	case s := <-w.slot:
		return s, nil
	case <-ctx.Done():
	}
	if !n.leaveQueue(class, w) {
		// A slot was handed over, or the queue released, as ctx ended. A slot
		// goes back untouched: the Agent has not heard of this request.
		// ctx 结束的同时，槽已交出或队列已解散。槽原样归还：Agent 并不知道这次请求。
		if s := <-w.slot; s != nil && !s.park() {
			s.close(errors.New("node is draining"))
		}
	}
	return nil, ctx.Err()
}

// leaveQueue removes w from its queue, reporting false when it is no longer
// in it.
// leaveQueue 把 w 移出队列；它已不在队列中时返回 false。
func (n *node) leaveQueue(class tunnelv1.SlotClass, w *slotWaiter) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	queue := n.waiters[class]
	i := slices.Index(queue, w)
	if i < 0 {
		return false
	}
	n.setWaitersLocked(class, slices.Delete(queue, i, i+1))
	return true
}

// setWaitersLocked replaces one class's queue, dropping an empty one so its
// backing array does not outlive a burst. The caller holds n.mu.
//
// setWaitersLocked 替换某 class 的队列；队列为空时删除，使其底层数组不会在一阵突发之后
// 留存。调用方须持有 n.mu。
func (n *node) setWaitersLocked(class tunnelv1.SlotClass, queue []*slotWaiter) {
	if len(queue) == 0 {
		delete(n.waiters, class)
		return
	}
	n.waiters[class] = queue
}

// releaseWaitersLocked ends every wait without a slot. The caller holds n.mu.
// releaseWaitersLocked 让所有等待以没有槽告终。调用方须持有 n.mu。
func (n *node) releaseWaitersLocked() {
	for _, queue := range n.waiters {
		for _, w := range queue {
			close(w.slot)
		}
	}
	clear(n.waiters)
}

// linkedLocked records that the newest Control stream belongs to linkID. Every
// class the node has offered then waits for its first slot on that link. The
// caller holds n.mu.
//
// linkedLocked 记录最新的 Control 流属于 linkID；此后节点提供过的每个 class 都在等该链路上的
// 第一个槽。调用方须持有 n.mu。
func (n *node) linkedLocked(linkID string) {
	n.linkID = linkID
	clear(n.warming)
	if linkID == "" {
		return
	}
	for class := range n.opened {
		n.warming[class] = true
	}
}

// isWarming reports whether the node has just reconnected and its first slot of
// a class is still on its way.
//
// isWarming 报告节点是否刚重连，且某 class 的第一个槽仍在途中。
func (n *node) isWarming(class tunnelv1.SlotClass) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.warming[class] && !n.draining && !n.gone
}

// retireLink ends the slots of a link the Agent has left and returns how many.
// Their stream may be on a connection that is cut without this side knowing, so
// a request written to one would wait until keepalive notices.
//
// retireLink 结束 Agent 已离开的链路上的槽，并返回其数量。它们的流可能位于已断开、而本端
// 尚不知情的连接上，写到其上的请求要等 keepalive 发现才会结束。
func (n *node) retireLink(r *tunnelv1.LinkRetirement) int {
	linkID := r.GetLinkId()
	if linkID == "" {
		return 0
	}
	received := make(map[string]uint64, len(r.GetSlots()))
	for _, p := range r.GetSlots() {
		received[p.GetSlotId()] = p.GetReceived()
	}
	n.mu.Lock()
	var slots []*slot
	for s := range n.slots {
		if s.linkID == linkID {
			slots = append(slots, s)
		}
	}
	n.mu.Unlock()

	ended := 0
	for _, s := range slots {
		count, known := received[s.id]
		if s.evict(count, known) {
			ended++
		}
	}
	return ended
}

// retire marks the entry as dropped by the server and ends every wait on it.
// retire 标记该条目已被服务端移除，并结束其上的所有等待。
func (n *node) retire() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.gone = true
	n.releaseWaitersLocked()
}

// takeIdleLocked claims the most recently parked live slot of a class, or
// returns nil. The caller holds n.mu.
//
// takeIdleLocked 认领某 class 最近停放的可用槽，没有则返回 nil。调用方须持有 n.mu。
func (n *node) takeIdleLocked(class tunnelv1.SlotClass) *slot {
	var taken *slot
	stack := n.idle[class]
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if s.take() {
			taken = s
			break
		}
		// The slot died while parked; drop it and try the next one.
	}
	n.idle[class] = stack
	return taken
}

// unpark removes a slot from the idle set, used when its stream ends while it
// was parked.
func (n *node) unpark(s *slot) {
	n.mu.Lock()
	stack := n.idle[s.class]
	for i, cur := range stack {
		if cur == s {
			n.idle[s.class] = append(stack[:i], stack[i+1:]...)
			break
		}
	}
	idle, busy := n.occupancyLocked(s.class)
	n.mu.Unlock()

	n.metrics.Slots(s.class, idle, busy)
}

// addLive adjusts the open-slot counts by delta and republishes the class's
// occupancy. It is how a slot stream's arrival and departure reach the gauge:
// opening a stream changes what is open without changing what is parked, and
// only reporting the park would leave busy overstated for the life of the
// stream.
//
// addLive 按 delta 调整已打开槽的计数，并重新发布该 class 的占用情况。槽流的到来
// 与离开正是这样传到量表上的：打开一条流会改变「已打开」而不改变「已停放」，若只
// 上报停放动作，busy 在该流的整个生命周期里都会偏高。
func (n *node) addLive(s *slot, delta int) {
	class := s.class
	n.mu.Lock()
	n.live += delta
	if delta > 0 {
		n.slots[s] = struct{}{}
	} else {
		delete(n.slots, s)
	}
	n.liveByClass[class] += delta
	if delta > 0 {
		n.opened[class] = true
	}
	if n.liveByClass[class] <= 0 {
		delete(n.liveByClass, class)
	}
	idle, busy := n.occupancyLocked(class)
	n.mu.Unlock()

	n.metrics.Slots(class, idle, busy)
}

// occupancyLocked returns one class's parked and busy slot counts. Callers
// must hold n.mu.
//
// occupancyLocked 返回某个 class 已停放与忙碌的槽数。调用方必须持有 n.mu。
func (n *node) occupancyLocked(class tunnelv1.SlotClass) (idle, busy int) {
	idle = len(n.idle[class])
	busy = n.liveByClass[class] - idle
	if busy < 0 {
		// A slot removed from the idle set before its stream count caught up
		// would otherwise report a negative gauge, which reads as a defect in
		// whoever consumes it rather than in the moment it describes.
		//
		// 一个先于流计数更新就被移出空闲集合的槽，否则会让量表出现负值——那读起来
		// 像是消费方的缺陷，而不是它所描述的那个瞬间。
		busy = 0
	}
	return idle, busy
}

// durationProto converts a Go duration to its proto form, mapping a
// non-positive duration to an unset field so "no grace period" and "the caller
// did not say" look the same on the wire.
func durationProto(d time.Duration) *durationpb.Duration {
	if d <= 0 {
		return nil
	}
	return durationpb.New(d)
}
