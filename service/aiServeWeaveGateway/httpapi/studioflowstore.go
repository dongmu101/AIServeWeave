package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Studio flow refusals, beyond the shared ErrStudioNotFound, ErrStudioLimit
// and ErrStudioInvalid. A definition the control plane refuses comes back as
// a *flowdef.ValidationError carrying its issues.
//
// Studio 编排的拒绝，共享的 ErrStudioNotFound、ErrStudioLimit 与 ErrStudioInvalid 之外的
// 部分。控制面拒绝的定义以携带问题列表的 *flowdef.ValidationError 返回。
var (
	// ErrStudioFlowChanged: the flow was saved elsewhere since the editor's
	// base version.
	// ErrStudioFlowChanged：编排在编辑器的基础版本之后已在别处保存。
	ErrStudioFlowChanged = errors.New("studio: flow changed")
	// ErrStudioRunLimit: the user or tenant has as many runs in progress as
	// allowed.
	// ErrStudioRunLimit：用户或租户进行中的运行数已达上限。
	ErrStudioRunLimit = errors.New("studio: too many runs in progress")
	// ErrStudioRunFinished: this replica no longer holds the run — it ended,
	// its lease passed, or the flow was deleted.
	// ErrStudioRunFinished：本副本已不再持有该运行——运行已结束、租约已过，或编排已删除。
	ErrStudioRunFinished = errors.New("studio: run no longer held")
)

// StudioFlow is one stored flow. Definition is the latest version's
// common/flowdef JSON; lists leave it empty.
//
// StudioFlow 是一个已存储的编排。Definition 是最新版本的 common/flowdef JSON；列表中为空。
type StudioFlow struct {
	ID         string
	Name       string
	Version    int64
	Definition json.RawMessage
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// StudioFlowPage is one page of flows; Next is empty on the last page.
// StudioFlowPage 是一页编排；最后一页的 Next 为空。
type StudioFlowPage struct {
	Flows []StudioFlow
	Next  string
}

// StudioFlowPatch renames a flow and/or saves a new definition; nil keeps a
// field. BaseVersion, when positive, is the version the editor started from.
//
// StudioFlowPatch 重命名编排和/或保存新定义；nil 表示保持不变。BaseVersion 为正时是编辑器
// 开始编辑时的版本。
type StudioFlowPatch struct {
	Name        *string
	Definition  json.RawMessage
	BaseVersion int64
}

// StudioFlowVersion is one saved version of a flow.
// StudioFlowVersion 是编排的一个已保存版本。
type StudioFlowVersion struct {
	Version    int64
	Definition json.RawMessage
	CreatedAt  time.Time
}

// StudioRun is one stored run. Inputs, Outputs, DraftDefinition and Steps are
// empty in lists. Mode, TargetNode and DraftDefinition are as in
// StudioRunStart.
//
// StudioRun 是一次已存储的运行。列表中 Inputs、Outputs、DraftDefinition 与 Steps 为空。
// Mode、TargetNode 与 DraftDefinition 同 StudioRunStart。
type StudioRun struct {
	ID               string
	Kind             string
	FlowID           string
	FlowVersion      int64
	Mode             string
	TargetNode       string
	DraftDefinition  json.RawMessage
	Status           string
	ErrorCode        string
	FailedNode       string
	Inputs           json.RawMessage
	Outputs          map[string]string
	PromptTokens     int64
	CompletionTokens int64
	ReplicaID        string
	CreatedAt        time.Time
	FinishedAt       *time.Time
	Steps            []StudioRunStep
}

// StudioRunPage is one page of a flow's runs; Next is empty on the last page.
// StudioRunPage 是某个编排运行记录的一页；最后一页的 Next 为空。
type StudioRunPage struct {
	Runs []StudioRun
	Next string
}

// StudioRunStep is how one node of a run ended. OutputsTruncated means some
// output was cut to be stored. SourceRunID is set on a node the run did not
// execute: its outcome was taken from that run, where any files it names are
// kept; a value given by hand is taken from the run itself. RequestID is the
// request the node's model call was recorded under.
//
// StudioRunStep 是运行中某个节点的结束情况。OutputsTruncated 表示有输出为存储而被截断。
// SourceRunID 在运行没有执行的节点上设置：其结果取自那次运行，所指的文件也存放在那里；手工
// 给出的取值视为取自本次运行。RequestID 是该节点的模型调用所记录的请求号。
type StudioRunStep struct {
	NodeID           string
	NodeType         string
	Status           string
	ErrorCode        string
	Model            string
	Inputs           map[string]string
	Outputs          map[string]string
	OutputsTruncated bool
	SourceRunID      string
	RequestID        string
	PromptTokens     int64
	CompletionTokens int64
	StartedAt        time.Time
	FinishedAt       time.Time
}

// StudioRunStart records a run this replica is about to execute. Mode is a
// flow.Mode; a debug run names its TargetNode and, when it runs an unsaved
// definition instead of FlowVersion's, has it in DraftDefinition.
//
// StudioRunStart 记录本副本即将执行的一次运行。Mode 是 flow.Mode；调试运行指明 TargetNode，
// 在运行未保存的定义而不是 FlowVersion 的定义时，以 DraftDefinition 携带它。
type StudioRunStart struct {
	ID              string
	Kind            string
	FlowID          string
	FlowVersion     int64
	Mode            string
	TargetNode      string
	DraftDefinition json.RawMessage
	Inputs          json.RawMessage
	ReplicaID       string
	Lease           time.Duration
}

// StudioPriceItem is the sale price of one meter of a model, in
// micro-credits per million units.
// StudioPriceItem 是模型一个计量项的售价，单位为每百万单位的微点数。
type StudioPriceItem struct {
	Meter            string
	Variant          string
	AboveInputTokens int64
	SaleMicroPerM    int64
}

// StudioRunFinish is how a run ended.
// StudioRunFinish 是运行的结束方式。
type StudioRunFinish struct {
	Status           string
	ErrorCode        string
	FailedNode       string
	Outputs          map[string]string
	PromptTokens     int64
	CompletionTokens int64
}

// StudioFlowStore persists Studio flows and their runs; the control plane
// client implements it. Every method is scoped by owner. The run writes name
// the replica holding the run and fail with ErrStudioRunFinished once it no
// longer does.
//
// StudioFlowStore 持久化 Studio 编排及其运行，由控制面客户端实现。每个方法都按 owner
// 限定。写入运行的方法指明持有该运行的副本，一旦它不再持有就以 ErrStudioRunFinished 失败。
type StudioFlowStore interface {
	CreateFlow(ctx context.Context, owner StudioOwner, name string, definition json.RawMessage) (StudioFlow, error)
	ListFlows(ctx context.Context, owner StudioOwner, cursor string, limit int) (StudioFlowPage, error)
	GetFlow(ctx context.Context, owner StudioOwner, id string) (StudioFlow, error)
	UpdateFlow(ctx context.Context, owner StudioOwner, id string, patch StudioFlowPatch) (StudioFlow, error)
	DeleteFlow(ctx context.Context, owner StudioOwner, id string) error
	GetFlowVersion(ctx context.Context, owner StudioOwner, id string, version int64) (StudioFlowVersion, error)
	ListRuns(ctx context.Context, owner StudioOwner, flowID, cursor string, limit int, debug bool) (StudioRunPage, error)
	StartRun(ctx context.Context, owner StudioOwner, start StudioRunStart) (StudioRun, error)
	// ListGenerations reads one page of the owner's generation runs of kind,
	// newest first, with their inputs, outputs and definitions but no steps.
	// ListGenerations 读取该所有者某种类生成运行的一页，最新的在前，含输入、输出与定义，
	// 不含步骤。
	ListGenerations(ctx context.Context, owner StudioOwner, kind, cursor string, limit int) (StudioRunPage, error)
	// ModelPrices returns what the owner's tenant pays for each of models
	// that has a price, by model.
	// ModelPrices 返回所有者所在租户为 models 中每个有单价的模型支付的单价，按模型索引。
	ModelPrices(ctx context.Context, owner StudioOwner, models []string) (map[string][]StudioPriceItem, error)
	GetRun(ctx context.Context, owner StudioOwner, id string) (StudioRun, error)
	RenewRun(ctx context.Context, owner StudioOwner, id, replica string, lease time.Duration) error
	RecordStep(ctx context.Context, owner StudioOwner, runID, replica string, step StudioRunStep) error
	FinishRun(ctx context.Context, owner StudioOwner, id, replica string, finish StudioRunFinish) error
}
