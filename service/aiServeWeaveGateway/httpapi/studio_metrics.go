package httpapi

import (
	"time"

	"AIServeWeave/common/metrics"
)

// Studio metric names. Their labels take closed values only: a run's or a
// step's status, a node type from common/flowdef, and which control plane
// write failed. No tenant, user, flow, model or error text ever becomes a
// label.
//
// Studio 指标名。它们的标签只取封闭的值：运行或步骤的状态、common/flowdef 中的节点类型、
// 以及失败的是哪一种控制面写入。租户、用户、编排、模型与错误文本都不会成为标签。
const (
	// MetricStudioFlowRunsTotal counts flow runs this replica executed, by
	// how they ended: succeeded, failed, canceled, or interrupted (the run
	// was lost to another replica's lease or to shutdown).
	// MetricStudioFlowRunsTotal 按结束方式统计本副本执行的编排运行：succeeded、failed、
	// canceled，或 interrupted（运行因租约被收回或进程关闭而失去）。
	MetricStudioFlowRunsTotal = "gateway_studio_flow_runs_total"
	// MetricStudioFlowRunDurationSeconds observes a run's wall-clock time
	// from start to end, by the same status.
	// MetricStudioFlowRunDurationSeconds 按同一状态观测运行从开始到结束的墙钟时间。
	MetricStudioFlowRunDurationSeconds = "gateway_studio_flow_run_duration_seconds"
	// MetricStudioFlowRunsActive is how many runs this replica is executing.
	// MetricStudioFlowRunsActive 是本副本正在执行的运行数。
	MetricStudioFlowRunsActive = "gateway_studio_flow_runs_active"
	// MetricStudioFlowStepsTotal counts finished nodes, by node type and
	// status (succeeded, failed, canceled, skipped).
	// MetricStudioFlowStepsTotal 按节点类型与状态（succeeded、failed、canceled、skipped）
	// 统计已结束的节点。
	MetricStudioFlowStepsTotal = "gateway_studio_flow_steps_total"
	// MetricStudioFlowPersistFailedTotal counts control plane writes of a
	// run that failed for good, by write: step (after its retries), finish
	// (after retrying for a lease), or lease (each failed renewal).
	// MetricStudioFlowPersistFailedTotal 按写入种类统计最终失败的运行控制面写入：step
	// （重试之后）、finish（重试满一个租约之后）或 lease（每次续租失败）。
	MetricStudioFlowPersistFailedTotal = "gateway_studio_flow_persist_failed_total"
	// MetricStudioMessagesTotal counts conversation replies, by how they
	// ended: complete, incomplete (the client went away) or error.
	// MetricStudioMessagesTotal 按结束方式统计对话回复：complete、incomplete（客户端离开）
	// 或 error。
	MetricStudioMessagesTotal = "gateway_studio_messages_total"
	// MetricStudioCollabTurnsTotal counts collaboration turns this replica
	// claimed, by how it was done with them: succeeded, failed, canceled,
	// interrupted, released (not started, queued again) or lost.
	// MetricStudioCollabTurnsTotal 按处理结果统计本副本认领的协作回合：succeeded、failed、
	// canceled、interrupted、released（未开始，重新排队）或 lost。
	MetricStudioCollabTurnsTotal = "gateway_studio_collab_turns_total"
)

// Studio label keys and the values of LabelStudioWrite.
//
// Studio 标签键，以及 LabelStudioWrite 的取值。
const (
	LabelNodeType    = "node_type"
	LabelStudioWrite = "write"

	StudioWriteStep   = "step"
	StudioWriteFinish = "finish"
	StudioWriteLease  = "lease"
)

func studioDescriptions() metrics.Descriptions {
	return metrics.Descriptions{
		MetricStudioFlowRunsTotal: {
			Kind: metrics.KindCounter,
			Help: "Studio flow runs this replica executed, by how they ended.",
		},
		MetricStudioFlowRunDurationSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Wall-clock time of a Studio flow run, by how it ended.",
			Buckets: metrics.SecondsBuckets(),
		},
		MetricStudioFlowRunsActive: {
			Kind: metrics.KindGauge,
			Help: "Studio flow runs this replica is executing.",
		},
		MetricStudioFlowStepsTotal: {
			Kind: metrics.KindCounter,
			Help: "Finished Studio flow nodes, by node type and status.",
		},
		MetricStudioFlowPersistFailedTotal: {
			Kind: metrics.KindCounter,
			Help: "Studio flow run writes to the control plane that failed for good, by write.",
		},
		MetricStudioCollabTurnsTotal: {
			Kind: metrics.KindCounter,
			Help: "Collaboration turns this replica claimed, by how it was done with them.",
		},
		MetricStudioMessagesTotal: {
			Kind: metrics.KindCounter,
			Help: "Studio conversation replies, by how they ended.",
		},
	}
}

// StudioFlowRunStarted records a run starting on this replica and returns
// the function that records it ending with status.
//
// StudioFlowRunStarted 记录一次运行在本副本开始，并返回记录它以 status 结束的函数。
func (r *recorder) StudioFlowRunStarted() func(status string, d time.Duration) {
	r.addStudioRuns(1)
	return func(status string, d time.Duration) {
		r.addStudioRuns(-1)
		labels := map[string]string{LabelStatus: status}
		r.sink.Counter(MetricStudioFlowRunsTotal, labels).Add(1)
		r.sink.Histogram(MetricStudioFlowRunDurationSeconds, labels).Observe(d.Seconds())
	}
}

func (r *recorder) addStudioRuns(delta int) {
	r.mu.Lock()
	r.studioRuns += delta
	n := r.studioRuns
	r.mu.Unlock()
	r.sink.Gauge(MetricStudioFlowRunsActive, nil).Set(float64(n))
}

// StudioFlowStep records one finished node.
// StudioFlowStep 记录一个已结束的节点。
func (r *recorder) StudioFlowStep(nodeType, status string) {
	r.sink.Counter(MetricStudioFlowStepsTotal, map[string]string{LabelNodeType: nodeType, LabelStatus: status}).Add(1)
}

// StudioFlowPersistFailed records a run write that failed for good.
// StudioFlowPersistFailed 记录一次最终失败的运行写入。
func (r *recorder) StudioFlowPersistFailed(write string) {
	r.sink.Counter(MetricStudioFlowPersistFailedTotal, map[string]string{LabelStudioWrite: write}).Add(1)
}

// StudioCollabTurn records this replica being done with one turn.
// StudioCollabTurn 记录本副本处理完一个协作回合。
func (r *recorder) StudioCollabTurn(status string) {
	r.sink.Counter(MetricStudioCollabTurnsTotal, map[string]string{LabelStatus: status}).Add(1)
}

// StudioMessage records one conversation reply ending with status.
// StudioMessage 记录一条以 status 结束的对话回复。
func (r *recorder) StudioMessage(status string) {
	r.sink.Counter(MetricStudioMessagesTotal, map[string]string{LabelStatus: status}).Add(1)
}
