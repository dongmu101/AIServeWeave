package flow

import (
	"encoding/json"
	"fmt"
	"slices"

	"AIServeWeave/common/flowdef"
)

// Mode is which nodes of a flow a run executes.
// / Mode 是一次运行执行编排中的哪些节点。
type Mode string

// Modes. A full run executes every node. A node run executes one node; its
// definition may be a draft that does not validate as a whole. A from run
// executes one node and everything downstream of it.
//
// 模式。full 执行每个节点。node 执行一个节点；其定义可以是整体通不过校验的草稿。from 执行
// 一个节点及其全部下游。
const (
	ModeFull Mode = "full"
	ModeNode Mode = "node"
	ModeFrom Mode = "from"
)

// Partial describes a run that executes only part of a flow. Nodes it does
// not execute are not run again: they take the outcome Seeds gives them.
//
// Partial 描述只执行编排一部分的运行。它不执行的节点不会再次运行，而是采用 Seeds 给出的
// 结果。
type Partial struct {
	Mode  Mode // ModeNode or ModeFrom
	Node  string
	Seeds map[string]Seed // by node id; a seed the run does not need is not used
}

// Executes returns the nodes of def the run executes.
// Executes 返回运行会执行 def 的哪些节点。
func (p Partial) Executes(def flowdef.Definition) map[string]bool {
	if p.Mode == ModeNode {
		return map[string]bool{p.Node: true}
	}
	seen := map[string]bool{p.Node: true}
	for queue := []string{p.Node}; len(queue) > 0; queue = queue[1:] {
		for _, e := range def.Edges {
			if e.From == queue[0] && !seen[e.To] {
				seen[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return seen
}

// Seed is a node's outcome taken from elsewhere. Status is NodeSucceeded or
// NodeSkipped. Truncated means Outputs may have been cut when they were
// stored, except the fields Exact lists. SourceRunID ends up in the node's
// Step, and is how the caller finds the files the outputs name.
//
// Seed 是取自别处的节点结果。Status 为 NodeSucceeded 或 NodeSkipped。Truncated 表示
// Outputs 存储时可能被截断，Exact 列出的字段除外。SourceRunID 会出现在该节点的 Step 中，
// 调用方据此找到输出所指的文件。
type Seed struct {
	Status      NodeStatus
	Outputs     map[string]string
	Truncated   bool
	Exact       map[string]bool
	SourceRunID string
}

// cut reports whether an output may have been cut.
func (s Seed) cut() bool {
	for field := range s.Outputs {
		if s.Truncated && !s.Exact[field] {
			return true
		}
	}
	return false
}

// SeedError means a partial run refers to values its seeds do not supply:
// Missing were not given at all, Truncated only as a value that was cut.
//
// SeedError 表示部分运行引用了预置没有提供的取值：Missing 完全没有给出，Truncated 只有被
// 截断过的取值。
type SeedError struct {
	Missing   []flowdef.Ref
	Truncated []flowdef.Ref
}

func (e *SeedError) Error() string {
	return fmt.Sprintf("flow: partial run lacks %d values and has %d truncated ones", len(e.Missing), len(e.Truncated))
}

// PlanPartial prepares a run of part of def. Like Plan it returns a
// *flowdef.ValidationError for a definition or input values that do not do —
// for ModeNode, only what the node itself involves has to — and a *SeedError
// when a value the executed nodes refer to was not supplied.
//
// The target node always executes, whichever branch it is on. An input the
// executed nodes do not refer to need not be supplied.
//
// PlanPartial 准备运行 def 的一部分。与 Plan 一样，定义或输入值不可用时返回
// *flowdef.ValidationError（ModeNode 只要求该节点本身涉及的内容可用）；执行的节点引用的
// 取值没有提供时返回 *SeedError。
//
// 目标节点总会执行，无论它在哪个分支上。执行的节点没有引用的输入可以不提供。
func (e *Engine) PlanPartial(def flowdef.Definition, inputs map[string]json.RawMessage, part Partial) (*Plan, error) {
	if part.Mode != ModeNode && part.Mode != ModeFrom {
		return nil, fmt.Errorf("flow: mode %q does not run part of a flow", part.Mode)
	}
	if part.Mode == ModeFrom {
		if err := flowdef.Validate(def); err != nil {
			return nil, err
		}
	}
	if err := flowdef.ValidateNode(def, part.Node); err != nil {
		return nil, err
	}

	runs := part.Executes(def)
	p := e.newPlan(len(def.Nodes))
	for _, n := range def.Nodes {
		pn := p.addNode(n)
		if pn == nil {
			continue
		}
		pn.seeded = !runs[n.ID]
		if pn.seeded {
			continue
		}
		if err := p.prepare(pn, def); err != nil {
			return nil, err
		}
	}
	if part.Mode == ModeFrom {
		p.addEdges(def)
		if err := p.addOutputs(def); err != nil {
			return nil, err
		}
		// Asking for the node overrides the branch that would skip it.
		// 点名要运行的节点不受会跳过它的分支影响。
		p.byID[part.Node].in = nil
	}

	refs := p.refs()
	if err := p.bind(def, inputs, func(name string) bool {
		return refs[flowdef.Ref{Scope: flowdef.InputsScope, Field: name}]
	}); err != nil {
		return nil, err
	}
	if err := p.seed(part, refs); err != nil {
		return nil, err
	}
	return p, p.buildGraph()
}

// refs is every reference the executed nodes make.
func (p *Plan) refs() map[flowdef.Ref]bool {
	out := map[flowdef.Ref]bool{}
	add := func(t flowdef.Template) {
		for _, r := range t.Refs() {
			out[r] = true
		}
	}
	for _, n := range p.nodes {
		if n.seeded {
			continue
		}
		for _, t := range n.tmpl {
			add(t)
		}
		if n.Type == flowdef.NodeOutput {
			for _, o := range p.outputs {
				add(o.tmpl)
			}
		}
	}
	return out
}

// seed gives the nodes that are not executed their outcomes, and checks that
// the executed ones refer to nothing that is missing.
func (p *Plan) seed(part Partial, refs map[flowdef.Ref]bool) error {
	referred := map[string]bool{}
	problems := &SeedError{}
	for ref := range refs {
		if ref.Scope == flowdef.InputsScope || !p.byID[ref.Scope].seeded {
			continue
		}
		referred[ref.Scope] = true
		s := part.Seeds[ref.Scope]
		_, given := s.Outputs[ref.Field]
		switch {
		case s.Status == NodeSkipped:
		case s.Status != NodeSucceeded || !given:
			problems.Missing = append(problems.Missing, ref)
		case s.Truncated && !s.Exact[ref.Field]:
			problems.Truncated = append(problems.Truncated, ref)
		}
	}
	if len(problems.Missing)+len(problems.Truncated) > 0 {
		byName := func(a, b flowdef.Ref) int {
			return slices.Compare([]string{a.Scope, a.Field}, []string{b.Scope, b.Field})
		}
		slices.SortFunc(problems.Missing, byName)
		slices.SortFunc(problems.Truncated, byName)
		return problems
	}
	for _, n := range p.nodes {
		s, ok := part.Seeds[n.ID]
		usable := s.Status == NodeSucceeded || s.Status == NodeSkipped
		if ok && usable && n.seeded && (part.Mode == ModeFrom || referred[n.ID]) {
			n.seed = &s
		}
	}
	return nil
}

// settle takes the seeded nodes' outcomes as their own. The caller holds r.mu.
// settle 把预置的结果当作这些节点自己的结果。调用方持有 r.mu。
func (r *run) settle() {
	for _, n := range r.p.nodes {
		if n.seed == nil {
			continue
		}
		now := r.clock.Now()
		step := Step{Node: n.ID, Type: n.Type, Status: n.seed.Status, SourceRunID: n.seed.SourceRunID, StartedAt: now, FinishedAt: now}
		event := EventNodeSkipped
		if step.Status == NodeSucceeded {
			event, step.Outputs, step.Truncated = EventNodeFinished, n.seed.Outputs, n.seed.cut()
			r.values[n.index] = step.Outputs
		}
		r.status[n.index] = step.Status
		r.send(Event{Type: event, Node: n.ID, Step: &step})
	}
}
