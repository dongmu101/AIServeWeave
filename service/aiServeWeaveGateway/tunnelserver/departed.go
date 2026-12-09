package tunnelserver

import "time"

// departedNode is the scheduler view a node had when it was forgotten, kept
// for Config.DepartedRetention so the scheduler can tell a model whose only
// node is reconnecting from a model no node has ever served.
//
// departedNode 是节点被遗忘时的调度视图，保留 Config.DepartedRetention 时长，使调度器
// 能区分「唯一的节点正在重连」与「从来没有节点提供过」这两种模型。
type departedNode struct {
	view SchedNode
	at   time.Time
}

// recordDepartureLocked remembers n's last inventory and drops departures
// older than the retention. The caller holds s.mu for writing; n.mu is taken
// inside, the same s.mu-then-n.mu order forget already uses.
//
// recordDepartureLocked 记住 n 最后的清单，并丢弃超过保留时长的离开记录。调用方须持有
// s.mu 写锁；内部会再取 n.mu，与 forget 已有的先 s.mu 后 n.mu 顺序一致。
func (s *Server) recordDepartureLocked(n *node) {
	now := s.clock.Now()
	for id, d := range s.departed {
		if now.Sub(d.at) > s.cfg.DepartedRetention {
			delete(s.departed, id)
		}
	}
	view := n.schedView(now, s.cfg.HeartbeatTimeout)
	if len(view.Runtimes) == 0 {
		return
	}
	view.Live = false
	view.IdleInference = 0
	view.InflightRequests = 0
	if s.departed == nil {
		s.departed = make(map[string]departedNode)
	}
	s.departed[n.id] = departedNode{view: view, at: now}
}

// AppendRecentSchedNodes appends the current node views and inventories
// retained across a disconnect, until the Agent reports its full inventory
// or DepartedRetention elapses. It omits retained inventories for revoked
// or maintenance nodes. Retained views always have Live false.
//
// Read the connected list and retained inventories under the same lock:
// a disconnect or a full report can move the inventory between them.
//
// AppendRecentSchedNodes 追加当前节点视图及断线后保留的清单，直到 Agent 上报完整清单或保留期届满。
// 已吊销或维护中的节点不追加旧清单。旧清单只用于识别暂时不可用的模型。
func (s *Server) AppendRecentSchedNodes(dst []SchedNode) []SchedNode {
	now := s.clock.Now()
	s.mu.RLock()
	list := s.nodeList.Load()
	for id, d := range s.departed {
		if now.Sub(d.at) > s.cfg.DepartedRetention {
			continue
		}
		if _, revoked := s.revoked[id]; revoked {
			continue
		}
		if _, maintenance := s.maintenance[id]; maintenance {
			continue
		}
		view := d.view
		if n := s.nodes[id]; n != nil {
			if current := n.static.Load(); current != nil {
				view.Labels = current.labels
				view.Resources = current.resources
			}
		}
		dst = append(dst, view)
	}
	s.mu.RUnlock()
	if list == nil {
		return dst
	}
	return s.appendSchedNodes(dst, *list, now)
}
