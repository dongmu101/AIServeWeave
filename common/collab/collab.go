// Package collab holds the rules of a collaboration room (协作房间): several
// CLI members with different roles that share a task board, talk to each other
// and pass files, one turn at a time.
//
// State is one room loaded whole. Every change is a method on it that edits
// the state in memory and appends to Events; nothing here does I/O or reads a
// clock. The control plane loads a State under the room's row lock, calls one
// method and writes the result back, so two replicas can never apply two
// changes to the same room at once, and the rules are the same on every
// database and in tests.
//
// Members never wait for each other. A member is woken for a turn, is shown
// the room as it is then, and hands back actions that are applied together
// when the turn ends. What wakes a member is being addressed, handed or
// offered work, never a message to everyone.
//
// collab 包保存协作房间的规则：若干角色不同的 CLI 成员共用任务板、互相发消息并传递
// 文件，每次进行一个回合。
//
// State 是整体装载的一个房间。每个改动都是它的一个方法：在内存中修改状态，并向 Events
// 追加事件；这里不做 I/O，也不读时钟。控制面在房间行锁下装载 State、调用一个方法、写回
// 结果，因此两个副本不可能同时改动同一个房间，规则在每种数据库与测试中也都相同。
//
// 成员之间从不互相等待。成员被唤醒进行一个回合，看到房间当时的样子，交回的动作在回合
// 结束时一并生效。唤醒成员的是被点名、收到交接或被询问认领，而不是发给所有人的消息。
package collab

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Identifier prefixes, and the files table's business type for a room's files.
// 标识符前缀，以及房间文件在 files 表中的业务类型。
const (
	PrefixRoom = "crm_"
	PrefixTurn = "ctn_"
	PrefixFile = "cfl_"
	FileBiz    = "collab_room"
)

// Limits of one room. MaxSilentTurns is how many turns may start in a row
// without the user saying anything before the room pauses for them.
//
// 单个房间的上限。MaxSilentTurns 是用户没有发言时最多可连续进行的回合数，达到后房间暂停
// 等待用户。
const (
	MinMembers        = 2
	MaxMembers        = 8
	MaxTasks          = 200
	MaxSilentTurns    = 60
	MaxActionsPerTurn = 50
	MaxNameRunes      = 32
	MaxTitleRunes     = 200
	MaxTextBytes      = 16 << 10
	MaxRoleBytes      = 16 << 10
	MaxFileBytes      = 64 << 20
	MaxStartAttempts  = 10
	DefaultTokenLimit = 5_000_000
	MaxTokenLimit     = 1_000_000_000
)

// Human is how the user is named in events; no member may take the name.
// Human 是用户在事件中的名字，成员不得使用。
const Human = "human"

// Refusals. A handler maps each to its own code.
// 拒绝原因，handler 为每一个给出自己的错误码。
var (
	ErrInvalid  = errors.New("collab: invalid request")
	ErrNotFound = errors.New("collab: not found")
	ErrStale    = errors.New("collab: changed by someone else")
	ErrTurnLost = errors.New("collab: the turn is no longer held by this replica")
	ErrState    = errors.New("collab: not possible in the room's current state")
)

// RoomStatus is where a room is. Waiting means nothing can run until the user
// acts and any message resumes it; Paused means it stays put until the user
// resumes it.
//
// RoomStatus 是房间所处的状态。Waiting 表示在用户行动之前没有可运行的内容，任何消息都会
// 让它继续；Paused 表示一直停住，直到用户点继续。
type RoomStatus string

const (
	RoomActive  RoomStatus = "active"
	RoomWaiting RoomStatus = "waiting"
	RoomPaused  RoomStatus = "paused"
	RoomDone    RoomStatus = "done"
	RoomDeleted RoomStatus = "deleted"
)

// Why a room is waiting or paused.
// 房间等待或暂停的原因。
const (
	ReasonQuestion  = "question"
	ReasonBlocked   = "blocked"
	ReasonIdle      = "idle"
	ReasonUser      = "user"
	ReasonTurnLimit = "turn_limit"
	ReasonTokens    = "token_limit"
	ReasonBalance   = "insufficient_balance"
	ReasonAccess    = "access_revoked"
)

// Placement is a node and runtime that hold a member's workspace.
// Placement 是保存某个成员工作区的节点与运行时。
type Placement struct {
	NodeID    string `json:"node_id"`
	RuntimeID string `json:"runtime_id"`
}

// Room is one collaboration room. Version changes with every write, and Seq
// is the last event's number. Placements lists everywhere a workspace of this
// room was ever created, so deleting the room can remove them all.
//
// Room 是一个协作房间。Version 每次写入都会变化，Seq 是最后一个事件的编号。Placements
// 列出本房间曾创建过工作区的所有位置，使删除房间时能全部清除。
type Room struct {
	ID          string      `json:"id" gorm:"primaryKey;size:40"`
	TenantID    string      `json:"tenant_id" gorm:"size:40;not null;index:idx_collab_rooms_owner,priority:1"`
	UserID      string      `json:"user_id" gorm:"size:40;not null;index:idx_collab_rooms_owner,priority:2"`
	Name        string      `json:"name" gorm:"size:200;not null"`
	Goal        string      `json:"goal" gorm:"type:text;not null"`
	Status      RoomStatus  `json:"status" gorm:"size:16;not null;index:idx_collab_rooms_status,priority:1"`
	Reason      string      `json:"reason,omitempty" gorm:"size:32;not null"`
	TokenLimit  int64       `json:"token_limit" gorm:"not null"`
	TokensUsed  int64       `json:"tokens_used" gorm:"not null"`
	SilentTurns int         `json:"silent_turns" gorm:"not null"`
	Reviewer    string      `json:"reviewer,omitempty" gorm:"size:128;not null"`
	Reviewed    bool        `json:"reviewed" gorm:"not null"`
	LastDoneBy  string      `json:"last_done_by,omitempty" gorm:"size:128;not null"`
	Placements  []Placement `json:"placements,omitempty" gorm:"type:text;serializer:json"`
	Seq         int64       `json:"seq" gorm:"not null"`
	Version     int64       `json:"version" gorm:"not null"`
	CreatedAt   time.Time   `json:"created_at" gorm:"not null;autoCreateTime:false"`
	UpdatedAt   time.Time   `json:"updated_at" gorm:"not null;autoUpdateTime:false;index:idx_collab_rooms_owner,priority:3;index:idx_collab_rooms_status,priority:2"`
}

// TableName pins the table name.
// TableName 钉死表名。
func (Room) TableName() string { return "collab_rooms" }

// Wake is why a member gets a turn.
// Wake 是成员得到一个回合的原因。
type Wake string

const (
	WakeStart    Wake = "start"
	WakeMessage  Wake = "message"
	WakeAssigned Wake = "assigned"
	WakeOffer    Wake = "offer"
	WakeContinue Wake = "continue"
	WakeReview   Wake = "review"
	WakeRetry    Wake = "retry"
)

// Member is one participant (协作成员), known everywhere by its Name, which
// never changes. Wake is the turn it is owed. ReadSeq is the last event it has
// been shown. Stall is why it stopped: a turn of it failed or was interrupted,
// and only the user starts it again. Asking is set while it waits for the
// user's answer. Restore asks for its own last code to be put back, because
// its workspace moved.
//
// Member 是一个参与者（协作成员），处处以 Name 指代，且从不改变。Wake 是欠它的回合。
// ReadSeq 是它已看过的最后一个事件。Stall 是它停下的原因：它的某个回合失败或中断，只有
// 用户能让它重新开始。Asking 表示它在等用户答复。Restore 表示工作区换了位置，需要把它
// 自己最后的代码放回去。
type Member struct {
	RoomID    string `json:"-" gorm:"primaryKey;size:40"`
	Name      string `json:"name" gorm:"primaryKey;size:128"`
	Ordinal   int    `json:"ordinal" gorm:"not null"`
	Role      string `json:"role" gorm:"type:text;not null"`
	Model     string `json:"model" gorm:"size:256;not null"`
	NodeID    string `json:"node_id,omitempty" gorm:"size:128;not null"`
	RuntimeID string `json:"runtime_id,omitempty" gorm:"size:128;not null"`
	Wake      Wake   `json:"wake,omitempty" gorm:"size:16;not null"`
	ReadSeq   int64  `json:"read_seq" gorm:"not null"`
	Asking    bool   `json:"asking,omitempty" gorm:"not null"`
	Nudged    bool   `json:"nudged,omitempty" gorm:"not null"`
	Restore   bool   `json:"restore,omitempty" gorm:"not null"`
	Stall     string `json:"stall,omitempty" gorm:"size:64;not null"`
	// Code is the digest of its last stored snapshot, the snapshot's file
	// name, and CodeFile is that file.
	// Code 是它最后一份已存快照的摘要，即快照的文件名；CodeFile 是该文件。
	Code     string `json:"code,omitempty" gorm:"size:64;not null"`
	CodeFile string `json:"code_file,omitempty" gorm:"size:64;not null"`
}

// TableName pins the table name.
// TableName 钉死表名。
func (Member) TableName() string { return "collab_members" }

// TaskStatus is where a task is.
// TaskStatus 是任务所处的状态。
type TaskStatus string

const (
	TaskOpen    TaskStatus = "open"
	TaskDoing   TaskStatus = "doing"
	TaskBlocked TaskStatus = "blocked"
	TaskDone    TaskStatus = "done"
)

// Why a task is blocked. A failed turn blocks with its own error code.
// 任务阻塞的原因。失败的回合以自己的错误码阻塞。
const (
	BlockDeclined   = "declined_by_all"
	BlockNoProgress = "no_progress"
)

// Task is one item on the board (协作任务). Asked is the member it is held
// for: the one being asked to take an unassigned task, or the assignee once
// told about it. While it is set nobody else may take the task, so two members
// never both start it. Version changes with the task, and a user's edit names
// the version it was based on.
//
// Task 是任务板上的一项（协作任务）。Asked 是为之保留任务的成员：未指定的任务正在询问的
// 那一位，或已被告知的指定成员。它非空时别人不能认领，因此不会有两个成员同时开始同一任务。
// Version 随任务变化，用户的修改要指明其所依据的版本。
type Task struct {
	RoomID    string     `json:"-" gorm:"primaryKey;size:40"`
	Number    int        `json:"number" gorm:"primaryKey;autoIncrement:false"`
	Title     string     `json:"title" gorm:"size:200;not null"`
	Body      string     `json:"body,omitempty" gorm:"type:text;not null"`
	Status    TaskStatus `json:"status" gorm:"size:16;not null"`
	Block     string     `json:"block,omitempty" gorm:"size:64;not null"`
	Assignee  string     `json:"assignee,omitempty" gorm:"size:128;not null"`
	Asked     string     `json:"asked,omitempty" gorm:"size:128;not null"`
	Declined  []string   `json:"declined,omitempty" gorm:"type:text;serializer:json"`
	DependsOn []int      `json:"depends_on,omitempty" gorm:"type:text;serializer:json"`
	CreatedBy string     `json:"created_by" gorm:"size:128;not null"`
	Result    string     `json:"result,omitempty" gorm:"type:text;not null"`
	Version   int64      `json:"version" gorm:"not null"`
	UpdatedAt time.Time  `json:"updated_at" gorm:"not null;autoUpdateTime:false"`
}

// TableName pins the table name.
// TableName 钉死表名。
func (Task) TableName() string { return "collab_tasks" }

// TurnStatus is where a turn is. Queued and running turns are open; a member
// has at most one open turn.
//
// TurnStatus 是回合所处的状态。queued 与 running 的回合是打开的；一个成员至多有一个打开
// 的回合。
type TurnStatus string

const (
	TurnQueued      TurnStatus = "queued"
	TurnRunning     TurnStatus = "running"
	TurnSucceeded   TurnStatus = "succeeded"
	TurnFailed      TurnStatus = "failed"
	TurnCanceled    TurnStatus = "canceled"
	TurnInterrupted TurnStatus = "interrupted"
)

// Turn is one member's run (协作回合). DueAt is when it needs attention: a
// queued turn may be claimed from then, a running one has lost its replica
// once it passes. Started is set before the node is told to run it; a turn
// that lapses without it certainly did nothing and is queued again, one that
// lapses with it is never repeated on its own. FromSeq is the member's ReadSeq
// before the turn, put back when it must be shown the same events again.
// Placed is set when this turn chose the member's node, which is undone if the
// turn never runs there. ErrorCode is why the turn ended without success, or,
// while it is queued, why it could not start last time.
//
// Turn 是一个成员的一次运行（协作回合）。DueAt 是它需要被处理的时刻：排队的回合从此刻起
// 可被认领，运行中的回合过了此刻即失去其副本。Started 在通知节点运行之前写入：没有它就
// 失效的回合必然什么都没做，会重新排队；带着它失效的回合绝不自动重跑。FromSeq 是回合之前
// 成员的 ReadSeq，需要让它重新看到同样的事件时放回。Placed 表示成员的节点是由这个回合选定
// 的；若回合始终没有在那里运行，则撤销该选择。ErrorCode 是回合未能成功的原因；排队时则是上次
// 未能开始的原因。
type Turn struct {
	ID               string     `json:"id" gorm:"primaryKey;size:40"`
	RoomID           string     `json:"room_id" gorm:"size:40;not null;index:idx_collab_turns_room,priority:1"`
	TenantID         string     `json:"-" gorm:"size:40;not null;index:idx_collab_turns_tenant,priority:1"`
	UserID           string     `json:"-" gorm:"size:40;not null"`
	Member           string     `json:"member" gorm:"size:128;not null"`
	Wake             Wake       `json:"wake" gorm:"size:16;not null"`
	Status           TurnStatus `json:"status" gorm:"size:16;not null;index:idx_collab_turns_due,priority:1;index:idx_collab_turns_tenant,priority:2"`
	DueAt            time.Time  `json:"due_at" gorm:"not null;index:idx_collab_turns_due,priority:2"`
	Attempts         int        `json:"attempts" gorm:"not null"`
	ReplicaID        string     `json:"replica_id,omitempty" gorm:"size:128;not null"`
	Started          bool       `json:"started" gorm:"not null"`
	Placed           bool       `json:"-" gorm:"not null"`
	Cancel           bool       `json:"cancel,omitempty" gorm:"not null"`
	FromSeq          int64      `json:"from_seq" gorm:"not null"`
	ErrorCode        string     `json:"error_code,omitempty" gorm:"size:64;not null"`
	RequestID        string     `json:"request_id,omitempty" gorm:"size:64;not null"`
	PromptTokens     int64      `json:"prompt_tokens" gorm:"not null"`
	CompletionTokens int64      `json:"completion_tokens" gorm:"not null"`
	CreatedAt        time.Time  `json:"created_at" gorm:"not null;autoCreateTime:false;index:idx_collab_turns_room,priority:2"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
}

// TableName pins the table name.
// TableName 钉死表名。
func (Turn) TableName() string { return "collab_turns" }

func (t Turn) open() bool { return t.Status == TurnQueued || t.Status == TurnRunning }

// EventKind is what an event records.
// EventKind 是事件记录的内容。
type EventKind string

const (
	EventMessage  EventKind = "message"
	EventFile     EventKind = "file"
	EventQuestion EventKind = "question"
	EventTask     EventKind = "task"
	EventTurn     EventKind = "turn"
	EventRejected EventKind = "rejected"
	EventRoom     EventKind = "room"
)

// Event is one line of the room's timeline and is never changed. Detail says
// which of its kind it is: a task's new state, a turn's outcome, the room's
// new status.
//
// Event 是房间时间线上的一行，写入后不再改变。Detail 说明它是同类事件中的哪一种：任务的
// 新状态、回合的结果、房间的新状态。
type Event struct {
	RoomID string    `json:"-" gorm:"primaryKey;size:40"`
	Seq    int64     `json:"seq" gorm:"primaryKey;autoIncrement:false"`
	Kind   EventKind `json:"kind" gorm:"size:16;not null"`
	From   string    `json:"from,omitempty" gorm:"column:sender;size:128;not null"`
	To     string    `json:"to,omitempty" gorm:"column:recipient;size:128;not null"`
	Task   int       `json:"task,omitempty" gorm:"column:task_number;not null"`
	Detail string    `json:"detail,omitempty" gorm:"size:64;not null"`
	Text   string    `json:"text,omitempty" gorm:"type:text;not null"`
	TurnID string    `json:"turn_id,omitempty" gorm:"size:40;not null"`
	File   *File     `json:"file,omitempty" gorm:"type:text;serializer:json"`
	At     time.Time `json:"at" gorm:"column:created_at;not null"`
}

// TableName pins the table name.
// TableName 钉死表名。
func (Event) TableName() string { return "collab_events" }

// Kinds of file. A bundle is a git bundle of a member's branches; a snapshot
// is the bundle made automatically at the end of a turn, of which only the
// newest per member matters.
//
// 文件的种类。bundle 是成员各分支的 git bundle；snapshot 是每个回合结束时自动生成的
// bundle，每个成员只有最新的一份有意义。
const (
	FileAttachment = "attachment"
	FileBundle     = "bundle"
	FileSnapshot   = "snapshot"
)

// File is a file of the room, stored in object storage under its ID.
// File 是房间的一个文件，以其 ID 存放在对象存储。
type File struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// State is one room with its board and its open turns. Events holds the
// events added since it was loaded, Closed the turns that ended, and Stale the
// files nothing needs any more.
//
// State 是一个房间及其任务板与打开的回合。Events 保存装载之后新增的事件，Closed 保存期间
// 结束的回合，Stale 保存不再需要的文件。
type State struct {
	Room    Room     `json:"room"`
	Members []Member `json:"members"`
	Tasks   []Task   `json:"tasks"`
	Turns   []Turn   `json:"turns"`
	Events  []Event  `json:"-"`
	Closed  []Turn   `json:"-"`
	Stale   []string `json:"-"`
	// NewID mints a turn id. NewID 铸造回合标识。
	NewID func() string `json:"-"`
}

var memberName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]*$`)

// ValidName reports whether name can name a member. It is also a git ref
// component and a prompt word, so it is letters, digits, - and _ only.
//
// ValidName 报告 name 能否作为成员名。它还会用作 git 引用的一段与提示中的词，因此只含
// 字母、数字、- 与 _。
func ValidName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxNameRunes && memberName.MatchString(name) &&
		!strings.EqualFold(name, Human) && !strings.EqualFold(name, "all") && !strings.EqualFold(name, "inbox")
}

func validText(s string, max int) bool { return len(s) <= max && utf8.ValidString(s) }

func validTitle(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= MaxTitleRunes
}

// NewMember describes a member of a room being created.
// NewMember 描述正在创建的房间的一个成员。
type NewMember struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Model string `json:"model"`
}

// Create is a room as the user asks for it.
// Create 是用户所要求创建的房间。
type Create struct {
	Name       string      `json:"name"`
	Goal       string      `json:"goal"`
	TokenLimit int64       `json:"token_limit,omitempty"`
	Members    []NewMember `json:"members"`
	// Hold creates the room paused, so files can be added before it starts.
	// Hold 让房间以暂停状态创建，以便开始前先添加文件。
	Hold bool `json:"hold,omitempty"`
}

// New builds a room whose first member is owed the opening turn. Being first
// grants it nothing else.
//
// New 建立一个房间，其第一个成员得到开场回合。排在第一位不带来任何其他权力。
func New(id, tenant, user string, c Create, newID func() string, now time.Time) (*State, error) {
	c.Name, c.Goal = strings.TrimSpace(c.Name), strings.TrimSpace(c.Goal)
	if c.TokenLimit == 0 {
		c.TokenLimit = DefaultTokenLimit
	}
	if !validTitle(c.Name) || c.Goal == "" || !validText(c.Goal, MaxTextBytes) || c.TokenLimit < 1 || c.TokenLimit > MaxTokenLimit ||
		len(c.Members) < MinMembers || len(c.Members) > MaxMembers {
		return nil, ErrInvalid
	}
	s := &State{NewID: newID, Room: Room{ID: id, TenantID: tenant, UserID: user, Name: c.Name, Goal: c.Goal, Status: RoomActive,
		TokenLimit: c.TokenLimit, Placements: []Placement{}, CreatedAt: now, UpdatedAt: now}}
	for i, m := range c.Members {
		if !ValidName(m.Name) || !validText(m.Role, MaxRoleBytes) || m.Model == "" || !validText(m.Model, 256) ||
			slices.ContainsFunc(s.Members, func(o Member) bool { return strings.EqualFold(o.Name, m.Name) }) {
			return nil, ErrInvalid
		}
		s.Members = append(s.Members, Member{RoomID: id, Name: m.Name, Ordinal: i, Role: strings.TrimSpace(m.Role), Model: m.Model})
	}
	s.Members[0].Wake = WakeStart
	s.event(Event{Kind: EventRoom, From: Human, Detail: "created", Text: c.Goal}, now)
	if c.Hold {
		s.Room.Status, s.Room.Reason = RoomPaused, ReasonUser
	}
	s.settle(now)
	return s, nil
}

func (s *State) event(e Event, now time.Time) {
	s.Room.Seq++
	e.RoomID, e.Seq, e.At = s.Room.ID, s.Room.Seq, now
	s.Events = append(s.Events, e)
}

// Member returns the member called name.
// Member 返回名为 name 的成员。
func (s *State) Member(name string) *Member {
	for i := range s.Members {
		if s.Members[i].Name == name {
			return &s.Members[i]
		}
	}
	return nil
}

func (s *State) task(number int) *Task {
	for i := range s.Tasks {
		if s.Tasks[i].Number == number {
			return &s.Tasks[i]
		}
	}
	return nil
}

func (s *State) turnOf(member string) *Turn {
	for i := range s.Turns {
		if s.Turns[i].Member == member && s.Turns[i].open() {
			return &s.Turns[i]
		}
	}
	return nil
}

// Turn returns the open turn called id.
// Turn 返回标识为 id 的打开的回合。
func (s *State) Turn(id string) *Turn {
	for i := range s.Turns {
		if s.Turns[i].ID == id {
			return &s.Turns[i]
		}
	}
	return nil
}

func (s *State) ready(t *Task) bool {
	for _, n := range t.DependsOn {
		if d := s.task(n); d == nil || d.Status != TaskDone {
			return false
		}
	}
	return true
}

func (t *Task) set(status TaskStatus, now time.Time) {
	t.Status, t.UpdatedAt = status, now
	t.Version++
	if status != TaskBlocked {
		t.Block = ""
	}
}

// ActionType is what a member asks for during its turn.
// ActionType 是成员在回合中提出的要求。
type ActionType string

const (
	ActionSend     ActionType = "send"
	ActionAddTask  ActionType = "add_task"
	ActionTake     ActionType = "take"
	ActionHandoff  ActionType = "handoff"
	ActionDone     ActionType = "done"
	ActionDrop     ActionType = "drop"
	ActionAttach   ActionType = "attach"
	ActionAskHuman ActionType = "ask_human"
)

// Action is one thing a member asks for. To is a member's name, empty for
// everyone. A negative Task or DependsOn names a task added earlier in the
// same turn: -1 is the first. File describes an attached file; its ID is the
// name in the node's outbox until the Gateway has stored the bytes.
//
// Action 是成员提出的一个要求。To 是成员名，空表示所有人。负的 Task 或 DependsOn 指代同一
// 回合中先前新增的任务：-1 是第一个。File 描述附带的文件；在 Gateway 存下字节之前，其 ID
// 是节点发件目录中的名字。
type Action struct {
	Type      ActionType `json:"type"`
	To        string     `json:"to,omitempty"`
	Task      int        `json:"task,omitempty"`
	Title     string     `json:"title,omitempty"`
	Text      string     `json:"text,omitempty"`
	DependsOn []int      `json:"depends_on,omitempty"`
	File      *File      `json:"file,omitempty"`
}

var hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate checks an action's shape alone: whether the room allows it is
// decided when the turn ends. The Agent and the control plane both call it.
//
// Validate 只检查动作的形状：房间是否允许它，在回合结束时决定。Agent 与控制面都会调用。
func (a Action) Validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }
	if !validText(a.Text, MaxTextBytes) {
		return bad("text is too long")
	}
	if a.To != "" && !ValidName(a.To) {
		return bad("unknown member")
	}
	if len(a.DependsOn) > MaxTasks {
		return bad("too many dependencies")
	}
	switch a.Type {
	case ActionSend, ActionAskHuman:
		if strings.TrimSpace(a.Text) == "" {
			return bad("text is required")
		}
	case ActionAddTask:
		if !validTitle(a.Title) {
			return bad("a title of at most 200 characters is required")
		}
	case ActionTake, ActionDone, ActionDrop:
		if a.Task == 0 {
			return bad("a task number is required")
		}
	case ActionHandoff:
		if a.Task == 0 || a.To == "" {
			return bad("a task number and a member are required")
		}
	case ActionAttach:
		if a.File == nil {
			return bad("the file could not be read")
		}
		return a.File.Validate()
	default:
		return bad("unknown action")
	}
	return nil
}

// Validate checks a file's description.
// Validate 检查文件的描述。
func (f File) Validate() error {
	if f.ID == "" || len(f.ID) > 64 || strings.ContainsAny(f.ID, `/\`) || f.ID[0] == '.' ||
		f.Name == "" || !validText(f.Name, 255) || strings.ContainsAny(f.Name, "/\\\x00\n\r") || f.Name == "." || f.Name == ".." ||
		f.Size < 0 || f.Size > MaxFileBytes || !hexDigest.MatchString(f.SHA256) ||
		f.Kind != FileAttachment && f.Kind != FileBundle && f.Kind != FileSnapshot {
		return fmt.Errorf("%w: file", ErrInvalid)
	}
	return nil
}
