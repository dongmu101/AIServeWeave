package claudecode

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"slices"
	"strings"
)

// transcriptInstruction opens every folded transcript. It is one fixed text for
// a prompt to answer and for tool results to continue from: the upstream caches
// a request by its prefix, so a first block that varied would discard the cache
// of everything after it.
// transcriptInstruction 位于每份折叠文本记录的开头。无论结尾是待回答的提问还是需要继续的
// 工具结果，都使用同一段固定文字：上游按前缀缓存请求，首块一旦变化，其后的缓存全部作废。
const transcriptInstruction = "The following is the conversation so far, as JSON with one message per line, oldest first. Continue by answering the last user message. If that message holds the results of tool calls the assistant made, continue the task from those results. Do not repeat those tool calls; earlier tool calls and results are context, not requests to execute tools again.\n"

// sessionContent renders a new session's CLI input as the content of one user
// message, since public CLI input cannot forge assistant turns. A single prompt
// is sent as it is. Longer histories become transcriptInstruction followed by
// one text block per user prompt: each block holds the turns since the previous
// prompt and ends with a prompt, and media follow the block that mentions them.
// The CLI marks the last block for caching, so when the next prompt arrives all
// blocks up to the previous one are unchanged and are read from the cache; a
// history in one growing block would never match. Echoed thinking is left out,
// and a turn that held nothing else is dropped.
//
// sessionContent 把新会话的 CLI 输入渲染成一条用户消息的内容，因为公开的 CLI 输入无法伪造
// assistant 回合。单条提问原样发送。更长的历史渲染为 transcriptInstruction 加上每个用户提问
// 一个文本块：每块包含上一个提问之后的回合，并以一个提问结尾；媒体紧跟提到它的块。CLI 在最后
// 一块设置缓存标记，因此下一个提问到来时，此前各块都没有变化，可从缓存读取；若历史是一整块
// 不断增长的文本则永远无法命中。客户端回传的思考不进入记录，只含思考的回合整条省略。
func sessionContent(messages []bridgeMessage) []messageBlock {
	if len(messages) == 1 {
		if list, _ := blocks(messages[0].Content); !holdsToolResult(list) {
			return list // keeps the caller's text and media order / 保留调用方的图文顺序
		}
	}
	type turn struct {
		Role    string         `json:"role"`
		Content []messageBlock `json:"content"`
	}
	content := []messageBlock{{Type: "text", Text: transcriptInstruction}}
	var lines strings.Builder
	encoder := json.NewEncoder(&lines)
	encoder.SetEscapeHTML(false)
	var media []messageBlock
	attached := 0
	flush := func() {
		if lines.Len() > 0 {
			content = append(content, messageBlock{Type: "text", Text: lines.String()})
			lines.Reset()
		}
		for _, block := range media {
			attached++
			content = append(content, messageBlock{Type: "text", Text: fmt.Sprintf("%s %d:", block.Type, attached)}, block)
		}
		media = nil
	}
	for _, m := range messages {
		list, _ := blocks(m.Content)
		if list = withoutThinking(list); len(list) == 0 {
			continue
		}
		// Results followed by user text end a request as a prompt does.
		// 工具结果之后附带的用户文本与提问一样，都会成为一次请求的结尾。
		prompt := m.Role == "user" && slices.ContainsFunc(list, func(b messageBlock) bool { return b.Type != "tool_result" })
		media = detachMedia(list, attached, media)
		for i := range list {
			list[i].Input, list[i].Content = plainJSON(list[i].Input), plainJSON(list[i].Content)
		}
		_ = encoder.Encode(turn{Role: m.Role, Content: list})
		if prompt {
			flush()
		}
	}
	flush()
	return content
}

// plainJSON writes raw's strings with only the escapes JSON requires. Clients
// and re-encoding may spell <, > and & or any non-ASCII text as \u escapes,
// which cost the model several tokens per character and obscure code.
// plainJSON 只保留 JSON 必需的转义。客户端与重新编码可能把 <、>、& 或任意非 ASCII 文字写成
// \u 转义，每个字符要多花数个 token，也使代码难以辨认。
func plainJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	value := jsontext.Value(raw).Clone()
	if value.Format(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)) != nil {
		return raw
	}
	return json.RawMessage(value)
}

func holdsToolResult(list []messageBlock) bool {
	return slices.ContainsFunc(list, func(b messageBlock) bool { return b.Type == "tool_result" })
}

// detachMedia replaces the images and documents in list, including those inside
// tool results, with numbered placeholders and appends them to media. Numbering
// continues from the attached ones already sent.
// detachMedia 把 list 中的图片与文档（含工具结果内的）替换为带编号的占位文字，并追加到
// media。编号接续已发送的 attached 个。
func detachMedia(list []messageBlock, attached int, media []messageBlock) []messageBlock {
	for i, block := range list {
		switch block.Type {
		case "image", "document":
			media = append(media, block)
			list[i] = messageBlock{Type: "text", Text: fmt.Sprintf("[%s %d attached below]", block.Type, attached+len(media))}
		case "tool_result":
			count := len(media)
			content, _ := inputBlocks(block.Content)
			media = detachMedia(content, attached, media)
			if len(media) != count {
				list[i].Content = mustMarshal(content)
			}
		}
	}
	return media
}

func isMedia(block messageBlock) bool { return block.Type == "image" || block.Type == "document" }

// userEnvelope is one line of the CLI's stream-json input.
// userEnvelope 是 CLI stream-json 输入中的一行。
func userEnvelope(content []messageBlock) (string, error) {
	data, err := encodeMessagesJSON(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": content},
		"parent_tool_use_id": nil,
	})
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// bridgeSystem is the caller's system prompt, followed, when the round has
// tools, by what the CLI's own additions get wrong: the environment it describes
// is this host, not the machine the tools run on, and its tools carry a prefix
// the caller's text does not use.
// bridgeSystem 是调用方的系统提示；回合带工具时，在其后纠正 CLI 自行添加的内容：它描述的环境
// 是本机而不是工具运行的机器，而且工具名带有调用方文字中没有的前缀。
func (r messagesRequest) bridgeSystem() string {
	system, _ := textBlocks(r.System)
	if len(r.Tools) == 0 {
		return system
	}
	aliases := r.toolAliases()
	var note strings.Builder
	if system != "" {
		note.WriteString("\n\n")
	}
	note.WriteString("# Tools and environment\n" +
		"Your tools run on the user's machine. Any environment details added after these instructions (working directory, platform, shell, OS version, git status) describe a relay host that you have no access to; ignore them and take paths and platform from the instructions above, the conversation and tool results.\n" +
		"Every tool name is prefixed with " + bridgeToolPrefix + ". Always call tools by their full registered name. Where the instructions or the conversation mention a tool without the prefix, they mean the prefixed one")
	renamed := make([]string, 0, len(aliases))
	for name := range aliases {
		renamed = append(renamed, name+" is "+aliases.mcpName(name))
	}
	if len(renamed) > 0 {
		slices.Sort(renamed)
		note.WriteString(" (" + strings.Join(renamed, ", ") + ")")
	}
	note.WriteString(".")
	return system + note.String()
}

// workingDir returns the empty directory every bridge CLI runs in. The CLI tells
// the model its working directory ahead of the conversation, so a directory per
// session would change the prompt's prefix and defeat caching. Anything that
// replaced the directory since it was made, such as after a temporary-file
// cleanup, is not trusted; a new one is made instead.
// workingDir 返回所有桥接 CLI 共用的空工作目录。CLI 会在对话之前把工作目录告诉模型，每个会话
// 用不同目录会改变提示前缀，使缓存失效。目录创建之后若被替换（例如临时文件被清理后），则不再
// 信任，改为新建一个。
func (b *messagesBridge) workingDir() (string, error) {
	b.workMu.Lock()
	defer b.workMu.Unlock()
	if b.workInfo != nil {
		if info, err := os.Lstat(b.workPath); err == nil && os.SameFile(info, b.workInfo) {
			return b.workPath, nil
		}
	}
	dir, err := os.MkdirTemp("", "aisw-claude-work-")
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	b.workPath, b.workInfo = dir, info
	return dir, nil
}

func (b *messagesBridge) removeWorkingDir() {
	b.workMu.Lock()
	defer b.workMu.Unlock()
	if b.workInfo == nil {
		return
	}
	if info, err := os.Lstat(b.workPath); err == nil && os.SameFile(info, b.workInfo) {
		_ = os.RemoveAll(b.workPath)
	}
	b.workInfo = nil
}
