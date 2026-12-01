package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudwego/eino/compose"

	"AIServeWeave/common/flowdef"
)

// This file is the only place the engine meets Eino. Eino is given the
// topology and nothing else: it visits a node once every node before it has
// been visited, in parallel where it can.
//
// Skipping is deliberately not an Eino branch. Eino says nothing when a branch
// passes a node over, and fails the run when the one passed over is the last;
// here a skip is an event, and a run whose output was skipped succeeds. So
// Eino visits every node, and run.visit decides. Node values do not travel on
// Eino's edges either, because a node may refer to any node upstream of it,
// not just the one before. Nor are Eino's checkpoints used: it writes one only
// when a run interrupts itself, so they would not survive a crash.
//
// 本文件是引擎与 Eino 唯一的接触点。Eino 只得到拓扑：一个节点之前的节点都访问过之后就访问
// 它，能并行则并行。
//
// 跳过刻意不用 Eino 的分支。分支绕过节点时 Eino 不给出任何信息，被绕过的是最后一个节点时还会
// 令运行失败；而这里跳过是一个事件，输出被跳过的运行仍然成功。因此 Eino 访问每个节点，由
// run.visit 判断。节点取值也不走 Eino 的边，因为节点可以引用任意上游节点，而不只是前一个。
// Eino 的检查点也没有使用：它只在运行主动中断时写入，进程崩溃时派不上用场。

// graph is a plan's compiled topology. It holds no state of a run and may be
// invoked concurrently.
type graph = compose.Runnable[token, token]

// token is what travels along the graph's edges: the keys of the nodes it
// came from, distinct so that a join can merge them.
type token map[string]any

// runKey is the context key a run travels under to the graph's nodes.
type runKey struct{}

// nodeKey keeps node ids clear of the names Eino reserves, "start" and "end".
func nodeKey(id string) string { return "n:" + id }

func (p *Plan) buildGraph() error {
	g := compose.NewGraph[token, token]()
	var errs []error
	edge := func(from, to string) { errs = append(errs, g.AddEdge(from, to)) }
	for _, n := range p.nodes {
		if n.seeded {
			continue
		}
		key := nodeKey(n.ID)
		visit := func(ctx context.Context, _ token) (token, error) {
			return token{key: nil}, ctx.Value(runKey{}).(*run).visit(n)
		}
		errs = append(errs, g.AddLambdaNode(key, compose.InvokableLambda(visit)))
	}
	for _, n := range p.nodes {
		if n.seeded {
			continue
		}
		// A seeded node is settled before the graph starts.
		// 预置的节点在图开始之前就已落定。
		if !slices.ContainsFunc(n.in, func(e flowdef.Edge) bool { return !p.byID[e.From].seeded }) {
			edge(compose.START, nodeKey(n.ID))
		}
		// A node that leads nowhere still has to finish before the run does.
		// 没有去处的节点也必须在运行结束之前完成。
		if len(n.out) == 0 {
			edge(nodeKey(n.ID), compose.END)
		}
		// Both branches of a condition may lead to the same node.
		// 条件的两个分支可以通向同一个节点。
		seen := make(map[string]bool, len(n.out))
		for _, e := range n.out {
			if !seen[e.To] {
				seen[e.To] = true
				edge(nodeKey(n.ID), nodeKey(e.To))
			}
		}
	}
	err := errors.Join(errs...)
	if err == nil {
		p.graph, err = g.Compile(context.Background(), compose.WithNodeTriggerMode(compose.AllPredecessor))
	}
	if err != nil {
		// An accepted definition always makes a graph, so this is a bug.
		// 被接受的定义总能构成图，因此这是缺陷。
		return fmt.Errorf("flow: graph: %w", err)
	}
	return nil
}

// calls reports whether running n makes a call, which counts against
// Config.MaxParallel.
func (n *planNode) calls() bool {
	switch n.Type {
	case flowdef.NodeLLM, flowdef.NodeImage, flowdef.NodeComfyUI, flowdef.NodeVideo:
		return true
	}
	return false
}
