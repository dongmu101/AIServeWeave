package runtime

// ToolDelivery distinguishes admission refusal from already applied tool results.
// 工具续接投递状态，旧节点和不确定的失败默认未知，不可重放。
type ToolDelivery int32

const (
	ToolDeliveryUnknown ToolDelivery = iota
	ToolNotApplied
	ToolApplied
)

// CLISessionLoad is a scheduling hint. Reclaimable is a subset of WaitingTool.
// Available includes the account-wide limit and must never be summed across aliases.
// 可回收数包含在等待数内。可用名额已经受登录目录限额约束，不可跨别名累加。
type CLISessionLoad struct {
	Starting, Generating, WaitingTool, Reclaimable, Closing, Available uint32
}

type CLISessionReporter interface {
	CLISessionLoad() (CLISessionLoad, bool)
}

// MaxBridgeToolsPerRound bounds both pending calls and the Redis lease.
const MaxBridgeToolsPerRound = 64
