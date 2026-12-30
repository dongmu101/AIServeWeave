package collab

// MaxClaimPlaces bounds ClaimRequest.Places.
// MaxClaimPlaces 限制 ClaimRequest.Places 的数量。
const MaxClaimPlaces = 1000

// ClaimRequest asks the control plane for a due turn for Replica, held for
// LeaseSeconds. Places are the runtimes Replica reaches that can run turns;
// with none it is given no turn, though lapsed ones are still dealt with.
//
// ClaimRequest 向控制面为 Replica 请求一个到期的回合，持有 LeaseSeconds 秒。Places 是
// Replica 能到达且能运行回合的运行时；为空时不会得到回合，但失效的回合仍会被处理。
type ClaimRequest struct {
	Replica      string      `json:"replica"`
	LeaseSeconds int         `json:"lease_seconds"`
	Places       []Placement `json:"places"`
}

// TurnRequest is what a replica says about a turn it holds. Renewing extends
// the lease, records where the turn runs and, with Started, that the node is
// about to be told. Releasing gives a turn that never ran back, with Code and
// Counted as in State.Release. Finishing carries the Outcome.
//
// TurnRequest 是副本对其所持回合的说明。续租延长租约、记录运行位置，Started 表示即将通知
// 节点；释放交回一个从未运行的回合，Code 与 Counted 含义同 State.Release；结束时携带
// Outcome。
type TurnRequest struct {
	Replica      string   `json:"replica"`
	LeaseSeconds int      `json:"lease_seconds,omitempty"`
	NodeID       string   `json:"node_id,omitempty"`
	RuntimeID    string   `json:"runtime_id,omitempty"`
	Started      bool     `json:"started,omitempty"`
	Code         string   `json:"code,omitempty"`
	Counted      bool     `json:"counted,omitempty"`
	Outcome      *Outcome `json:"outcome,omitempty"`
}

// TurnReply answers a TurnRequest. Cancel says the user wants the turn to
// stop. Status is the turn's status after the request; a finish repeated
// after the turn ended gets the status it ended with.
//
// TurnReply 答复 TurnRequest。Cancel 表示用户要求停止该回合。Status 是请求之后回合的状态；
// 回合结束后重复提交的结束请求得到它结束时的状态。
type TurnReply struct {
	Cancel bool       `json:"cancel,omitempty"`
	Status TurnStatus `json:"status"`
}

// Timeline is part of a room's events with the room's current numbers, so a
// watcher can tell from one small read whether the room itself changed.
//
// Timeline 是房间的一段事件，并附房间当前的编号，使观察者凭一次小读取就能知道房间本身
// 是否变化。
type Timeline struct {
	Version int64   `json:"version"`
	Seq     int64   `json:"seq"`
	Events  []Event `json:"events"`
}
