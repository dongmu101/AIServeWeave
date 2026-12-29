package claudecode

import (
	"slices"
	"strings"
)

// historyTurn holds per-field digests of one history turn. It only names
// which part of a continuation's history changed; it never stores or logs
// the content itself.
// historyTurn 保存一个历史回合的逐字段摘要，只用于说明续接历史改了哪部分，从不保存或记录
// 内容本身。
type historyTurn struct {
	role   string
	blocks []historyBlock
}

type historyBlock struct {
	kind                                                     string
	whole, text, trimmed, id, name, input, resultID, content [8]byte
	isError                                                  bool
	inputFields                                              map[[8]byte]inputField
}

// historyDiff names, in fixed categories, how a continuation's history
// differs from the history the retained session expects.
// historyDiff 以固定分类说明续接历史与保留会话所期望历史的差异。
type historyDiff struct {
	// changes are sorted "<position>:<field>" entries plus message count
	// categories. Position is last_assistant (the CLI's own reply that asked
	// for the tools) or earlier.
	// changes 为排序后的「位置:字段」以及消息数量分类。位置为 last_assistant（请求工具的那条
	// CLI 回复）或 earlier。
	changes []string
	// turn is the first differing turn, counted from the start.
	// turn 为从头计数的第一个不同回合。
	turn               int
	expected, received int
}

// attrs returns log attributes; prefix distinguishes round and rejection logs.
// attrs 返回日志字段；prefix 区分回合日志与拒绝日志。
func (d *historyDiff) attrs(prefix string) []any {
	if d == nil {
		return nil
	}
	return []any{prefix + "history_diff", d.changes, prefix + "history_diff_turn", d.turn, prefix + "history_turns_expected", d.expected, prefix + "history_turns_received", d.received}
}

func shortDigest(v any) [8]byte {
	full := canonical(v)
	var out [8]byte
	copy(out[:], full[:])
	return out
}

func digestBlock(b messageBlock) historyBlock {
	return historyBlock{
		kind:     b.Type,
		whole:    shortDigest(b),
		text:     shortDigest(b.Text),
		trimmed:  shortDigest(strings.TrimSpace(b.Text)),
		id:       shortDigest(b.ID),
		name:     shortDigest(b.Name),
		input:    shortDigest(b.Input),
		resultID: shortDigest(b.ToolUseID),
		content:  shortDigest(b.Content),
		isError:  b.IsError,

		inputFields: inputFields(b.Input),
	}
}

// historyDigests digests history under the same equivalence as historyHash.
// historyDigests 按与 historyHash 相同的等价规则计算历史摘要。
func (s *messagesSession) historyDigests(messages []bridgeMessage) []historyTurn {
	view := s.historyView(messages)
	turns := make([]historyTurn, len(view))
	for i, m := range view {
		list := historyBlocks(m, s.request.Tools)
		turns[i].role = m.Role
		turns[i].blocks = make([]historyBlock, len(list))
		for j, b := range list {
			turns[i].blocks[j] = digestBlock(b)
		}
	}
	return turns
}

// diffHistory compares a continuation's history with the expected one.
// diffHistory 比较续接历史与期望历史。
func (s *messagesSession) diffHistory(messages []bridgeMessage) *historyDiff {
	return diffHistory(s.historyTurns, s.historyDigests(messages))
}

func diffHistory(want, got []historyTurn) *historyDiff {
	d := &historyDiff{turn: -1, expected: len(want), received: len(got)}
	add := func(change string) {
		if !slices.Contains(d.changes, change) {
			d.changes = append(d.changes, change)
		}
	}
	n := min(len(want), len(got))
	for i := range n {
		position := "earlier"
		if i == len(want)-1 {
			position = "last_assistant"
		}
		fields := compareTurn(want[i], got[i])
		if len(fields) > 0 && d.turn < 0 {
			d.turn = i
		}
		for _, field := range fields {
			add(position + ":" + field)
		}
	}
	if len(want) != len(got) {
		if d.turn < 0 {
			d.turn = n
		}
		if len(got) < len(want) {
			add("message_count_fewer")
		} else {
			add("message_count_more")
		}
		// The latest turns still match when aligned at the end: the client
		// dropped or compacted earlier turns.
		// 末尾对齐时最近的回合仍一致：客户端删除或压缩了更早的回合。
		if n > 0 && slices.EqualFunc(want[len(want)-n:], got[len(got)-n:], equalTurn) {
			add("suffix_aligned")
		}
	}
	slices.Sort(d.changes)
	return d
}

func equalTurn(a, b historyTurn) bool {
	return a.role == b.role && slices.EqualFunc(a.blocks, b.blocks, func(x, y historyBlock) bool { return x.whole == y.whole })
}

func compareTurn(a, b historyTurn) []string {
	var fields []string
	add := func(field string) {
		if !slices.Contains(fields, field) {
			fields = append(fields, field)
		}
	}
	if a.role != b.role {
		add("role")
	}
	if len(a.blocks) != len(b.blocks) {
		add("block_count")
	}
	for i := range min(len(a.blocks), len(b.blocks)) {
		for _, field := range compareBlock(a.blocks[i], b.blocks[i]) {
			add(field)
		}
	}
	return fields
}

func compareBlock(a, b historyBlock) []string {
	if a.kind != b.kind {
		return []string{"block_type"}
	}
	if a.whole == b.whole {
		return nil
	}
	var fields []string
	if a.text != b.text {
		if a.trimmed == b.trimmed {
			fields = append(fields, "text_whitespace")
		} else {
			fields = append(fields, "text")
		}
	}
	if a.id != b.id {
		fields = append(fields, "tool_id")
	}
	if a.name != b.name {
		fields = append(fields, "tool_name")
	}
	if a.input != b.input {
		fields = append(fields, "tool_input")
		fields = append(fields, compareInput(a.inputFields, b.inputFields)...)
	}
	if a.resultID != b.resultID {
		fields = append(fields, "tool_result_id")
	}
	if a.content != b.content {
		if a.kind == "tool_result" {
			fields = append(fields, "tool_result_content")
		} else {
			fields = append(fields, "content")
		}
	}
	if a.isError != b.isError {
		fields = append(fields, "tool_result_error")
	}
	if len(fields) == 0 {
		fields = append(fields, "other")
	}
	return fields
}
