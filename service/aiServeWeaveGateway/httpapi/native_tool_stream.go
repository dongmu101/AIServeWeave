package httpapi

import (
	"bytes"

	"AIServeWeave/common/runtime"
)

// nativeToolStream converts Messages block indexes to consecutive tool indexes.
// Only the first event carries the name and ID. A placeholder becomes {} at
// block stop only when no arguments arrived.
// 三种输出协议共用按请求分配的工具下标。仅首帧携带名称和 ID，无参数的调用在块结束时补一次 {}。
type nativeToolStream struct {
	blocks map[int]nativeToolBlock
	next   int
}

type nativeToolBlock struct {
	index        int
	hasArguments bool
}

func emptyToolInput(input []byte) bool {
	return len(input) >= 2 && input[0] == '{' && input[len(input)-1] == '}' && len(bytes.TrimSpace(input[1:len(input)-1])) == 0
}

func (s *nativeToolStream) delta(e *nativeMessagesEvent) (runtime.ToolCallDelta, bool) {
	var d runtime.ToolCallDelta
	switch e.Type {
	case "content_block_start":
		if e.Block.Type != "tool_use" {
			return d, false
		}
		if s.blocks == nil {
			s.blocks = make(map[int]nativeToolBlock)
		}
		d.Index, d.ID, d.Type = s.next, e.Block.ID, "function"
		s.next++
		d.Function.Name = e.Block.Name
		if !emptyToolInput(e.Block.Input) {
			d.Function.Arguments = string(e.Block.Input)
		}
		s.blocks[e.Index] = nativeToolBlock{index: d.Index, hasArguments: d.Function.Arguments != ""}
		return d, true
	case "content_block_delta", "content_block_stop":
		b, ok := s.blocks[e.Index]
		if !ok {
			return d, false
		}
		d.Index = b.index
		if e.Type == "content_block_stop" {
			delete(s.blocks, e.Index)
			if b.hasArguments {
				return d, false
			}
			d.Function.Arguments = "{}"
			return d, true
		}
		if e.Delta.Type != "input_json_delta" || e.Delta.PartialJSON == "" {
			return d, false
		}
		d.Function.Arguments = e.Delta.PartialJSON
		if !b.hasArguments {
			b.hasArguments = true
			s.blocks[e.Index] = b
		}
		return d, true
	}
	return d, false
}
