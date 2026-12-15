// Package textparts joins text from protocol-specific message blocks.
// textparts 拼接各协议消息块中的文本。
package textparts

import "strings"

// Join returns the sole nonempty fragment directly or copies multiple fragments
// into one allocation, without separators. The selector must be pure and return
// "" for non-text blocks.
// Join 直接复用唯一的非空片段。多个片段只分配一次，块间不插入分隔符。
// 选择函数应无副作用，非文本块返回空字符串。
func Join[T any](parts []T, text func(*T) string) string {
	var first string
	var size int
	for i := range parts {
		s := text(&parts[i])
		if size == 0 {
			first = s
		}
		size += len(s)
	}
	if size == len(first) {
		return first
	}
	var b strings.Builder
	b.Grow(size)
	for i := range parts {
		b.WriteString(text(&parts[i]))
	}
	return b.String()
}
