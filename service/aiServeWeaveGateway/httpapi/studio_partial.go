package httpapi

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"AIServeWeave/common/flowdef"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
)

// Debug runs: a run of one node, or of one node and everything downstream.
//
// Nodes the run does not execute take their outcomes from an earlier run of
// the same member and flow, from values given in the request, or both. Values
// given in the request are text and nothing else: an artifact id is only ever
// taken from the earlier run's own steps, so a member cannot name a file their
// run was not given or did not produce. Files are not copied: each step
// records the run its files are stored under, and a later run taking over that
// step keeps that record, so a file is always looked up where it was written.
//
// A run of one node may use a definition that has not been saved. It is stored
// with the run.
//
// 调试运行：只运行一个节点，或运行一个节点及其全部下游。
//
// 运行不执行的节点从同一成员、同一编排的更早运行、请求中给出的取值或两者取得结果。请求中
// 给出的取值只能是文本：产物 id 只取自更早运行自己的步骤，因此成员无法指定其运行没有收到、
// 也没有产出的文件。文件不复制：每个步骤记录其文件存放在哪次运行之下，之后沿用该步骤的运行
// 保留这一记录，因此总是在写入的地方查找文件。
//
// 单节点运行可以使用未保存的定义，该定义随运行保存。

// studioPartialRequest is the "partial" field of a run request.
// studioPartialRequest 是运行请求的「partial」字段。
type studioPartialRequest struct {
	Mode        string                       `json:"mode"`
	Node        string                       `json:"node"`
	SourceRunID string                       `json:"source_run_id"`
	Values      map[string]map[string]string `json:"values"`
}

// Problems with the values a debug run needs.
// 调试运行所需取值的问题码。
const (
	codeMissingValues  = "missing_values"
	codeMissingValue   = "missing_value"
	codeValueTruncated = "value_truncated"
)

// valid reports whether the request's partial run is well-formed.
// valid 报告请求中的部分运行是否格式正确。
func (r studioRunRequest) valid() bool {
	p := r.Partial
	if p == nil {
		return len(r.Definition) == 0
	}
	switch flow.Mode(p.Mode) {
	case flow.ModeNode:
		return len(r.Definition) == 0 || r.Version == 0
	case flow.ModeFrom:
		return len(r.Definition) == 0
	}
	return false
}

// partOf turns a partial run request into what the engine runs, and names the
// run each artifact it takes over is stored under. It answers a request it
// refuses itself.
//
// partOf 把部分运行的请求转换为引擎要运行的内容，并指明它沿用的每个产物存放在哪次运行之下。
// 拒绝的请求由它自行应答。
func (s *studioFlows) partOf(w http.ResponseWriter, r *http.Request, owner StudioOwner, runID, flowID string, def flowdef.Definition, req *studioPartialRequest) (*flow.Partial, map[string]string, bool) {
	nodes := make(map[string]flowdef.Node, len(def.Nodes))
	seeds := map[string]flow.Seed{}
	for _, n := range def.Nodes {
		nodes[n.ID] = n
		if n.Type == flowdef.NodeInput {
			seeds[n.ID] = flow.Seed{Status: flow.NodeSucceeded, SourceRunID: runID}
		}
	}
	if req.SourceRunID != "" {
		source, err := StudioRun{}, error(ErrStudioNotFound)
		if validStudioID(req.SourceRunID, studioRunIDPrefix) {
			source, err = s.ownRun(r.Context(), owner, req.SourceRunID)
		}
		if err == nil && source.FlowID != flowID {
			err = ErrStudioNotFound
		}
		if err != nil {
			s.storeError(w, err)
			return nil, nil, false
		}
		for _, step := range source.Steps {
			status := flow.NodeStatus(step.Status)
			n, ok := nodes[step.NodeID]
			if !ok || string(n.Type) != step.NodeType || status != flow.NodeSucceeded && status != flow.NodeSkipped {
				continue
			}
			origin := step.SourceRunID
			if origin == "" {
				origin = source.ID
			}
			seeds[n.ID] = flow.Seed{Status: status, Outputs: step.Outputs, Truncated: step.OutputsTruncated, SourceRunID: origin}
		}
	}
	var issues []flowdef.Issue
	for _, id := range slices.Sorted(maps.Keys(req.Values)) {
		n, known := nodes[id]
		fields := flowdef.OutputFields(n)
		seed := seeds[id]
		if seed.Status != flow.NodeSucceeded {
			seed = flow.Seed{SourceRunID: runID}
		}
		seed.Outputs = maps.Clone(seed.Outputs)
		if seed.Outputs == nil {
			seed.Outputs = map[string]string{}
		}
		seed.Status, seed.Exact = flow.NodeSucceeded, map[string]bool{}
		for _, field := range slices.Sorted(maps.Keys(req.Values[id])) {
			value := req.Values[id][field]
			code, msg := flowdef.IssueCode(""), ""
			switch {
			case !known || !slices.Contains(fields, field):
				code, msg = flowdef.CodeUnknownReference, "names a field no node produces"
			case flowdef.IsArtifactField(n.Type, field):
				code, msg = flowdef.CodeArtifactReference, "a file cannot be given as a value; take it from an earlier run"
			case n.Type == flowdef.NodeCondition && value != string(flowdef.BranchTrue) && value != string(flowdef.BranchFalse):
				code, msg = flowdef.CodeInvalidValue, "a condition's result is true or false"
			}
			if code != "" {
				issues = append(issues, flowdef.Issue{Node: truncateStudioName(id), Field: "values." + truncateStudioName(field), Code: code, Message: msg})
				continue
			}
			seed.Outputs[field], seed.Exact[field] = value, true
		}
		if len(seed.Exact) > 0 {
			seeds[id] = seed
		}
	}
	if len(issues) > 0 {
		if len(issues) > flowdef.MaxIssues {
			issues = issues[:flowdef.MaxIssues]
		}
		writeStudioIssues(w, "invalid_values", "the values given are not valid", issues, false)
		return nil, nil, false
	}
	origins := map[string]string{}
	for id, seed := range seeds {
		for _, a := range nodeArtifacts(nodes[id].Type, seed.Outputs) {
			if strings.HasPrefix(a.ID, studioArtifactPrefix) {
				origins[a.ID] = seed.SourceRunID
			}
		}
	}
	return &flow.Partial{Mode: flow.Mode(req.Mode), Node: req.Node, Seeds: seeds}, origins, true
}

// writeSeedError answers 400 with the values the run lacks, each located on
// the node that produces it, for the debug form to ask for.
//
// writeSeedError 以 400 返回运行缺少的取值，每条都定位到产生它的节点，供调试表单询问。
func writeSeedError(w http.ResponseWriter, e *flow.SeedError) {
	var issues []flowdef.Issue
	for _, ref := range e.Missing {
		issues = append(issues, flowdef.Issue{Node: ref.Scope, Field: ref.Field, Code: codeMissingValue, Message: "the run needs this value"})
	}
	for _, ref := range e.Truncated {
		issues = append(issues, flowdef.Issue{Node: ref.Scope, Field: ref.Field, Code: codeValueTruncated, Message: "the earlier run's value was cut when it was stored; run the node again"})
	}
	if len(e.Missing) == 0 {
		writeStudioIssues(w, codeValueTruncated, "a value this run needs was cut when it was stored", issues, false)
		return
	}
	writeStudioIssues(w, codeMissingValues, "the run needs values that were not given", issues, false)
}
