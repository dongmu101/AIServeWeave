package claudecode

import (
	"encoding/json"
	"strings"
)

var identityPrefixes = []string{
	"You are Claude Code, Anthropic's official CLI for Claude",
	"You are a Claude agent, built on Anthropic's Claude Agent SDK",
}

type systemBlock = map[string]json.RawMessage

// systemBlocks reads a Messages system: absent, a string, or an array of
// blocks. An empty string has no blocks.
//
// systemBlocks 读取 Messages 的 system：缺省、字符串或内容块数组。空字符串没有块。
func systemBlocks(raw json.RawMessage) ([]systemBlock, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if text == "" {
			return nil, true
		}
		encoded, _ := json.Marshal(text)
		return []systemBlock{{"type": json.RawMessage(`"text"`), "text": encoded}}, true
	}
	var blocks []systemBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil, false
	}
	return blocks, true
}

func blockText(block systemBlock) string {
	var kind, text string
	_ = json.Unmarshal(block["type"], &kind)
	if kind != "text" {
		return ""
	}
	_ = json.Unmarshal(block["text"], &text)
	return text
}

func hasPrefixBlock(blocks []systemBlock, prefixes ...string) bool {
	for _, block := range blocks {
		if hasAnyPrefix(blockText(block), prefixes...) {
			return true
		}
	}
	return false
}

func hasAnyPrefix(text string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}
