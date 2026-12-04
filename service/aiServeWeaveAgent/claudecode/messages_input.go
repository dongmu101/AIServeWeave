package claudecode

import (
	"bytes"
	"encoding/json"
	"slices"

	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

// Claude Code 2.1.319 refuses settings files larger than 2 MiB before emitting any result.
// Claude Code 2.1.319 在输出结果之前便拒绝大于 2 MiB 的设置文件。
const maxCLISettingsBytes = 2 << 20

func encodeMessagesJSON(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, errMessages
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}

// nativeInputSettings builds bounded CLI settings and the caller's HTTP document.
// The proxy applies the document after the CLI builds its request because the
// CLI can rewrite cache checkpoints, tools, and safeguards even when the input
// fits in CLAUDE_CODE_EXTRA_BODY. Betas belong to the SDK's header selector.
// nativeInputSettings 构造有大小限制的 CLI 设置与调用方 HTTP 文档。代理在 CLI 构造请求后
// 覆盖文档；即使输入放得进 CLAUDE_CODE_EXTRA_BODY，CLI 也可能改写缓存断点、工具与
// safeguards。betas 属于 SDK 的请求头选择参数。
//
// system and metadata never enter the settings: the CLI would let them
// replace its own identity blocks and user_id before the proxy sees the
// request, so they reach the proxy instead, which merges them with what the
// CLI sent (see mergeNativeRequest).
//
// system 与 metadata 从不进入设置文件：CLI 会让它们在代理看到请求之前替换掉 CLI 自己的身份块
// 与 user_id，因此改由代理接收，并与 CLI 发出的内容合并（见 mergeNativeRequest）。
func nativeInputSettings(extra map[string]any) (settings, request []byte, err error) {
	request, err = encodeMessagesJSON(withoutKeys(extra, "betas"))
	if err != nil {
		return nil, nil, err
	}
	if len(request) > maxRequestBytes {
		return nil, nil, &attachmentFailure{attachments.ErrLimit}
	}
	body, err := encodeMessagesJSON(withoutKeys(extra, "system", "metadata"))
	if err != nil {
		return nil, nil, err
	}
	encodeSettings := func(body []byte) ([]byte, error) {
		return encodeMessagesJSON(map[string]any{"disableAllHooks": true, "autoMemoryEnabled": false, "env": map[string]string{"CLAUDE_CODE_EXTRA_BODY": string(body)}})
	}
	settings, err = encodeSettings(body)
	if err != nil {
		return nil, nil, err
	}
	if len(settings) <= maxCLISettingsBytes {
		return settings, request, nil
	}
	// Large documents use the proxy for the body and the CLI for beta headers.
	// 大文档由代理写入正文，CLI 生成 beta 请求头。
	selectors := map[string]any{}
	if betas, ok := extra["betas"]; ok {
		selectors["betas"] = betas
	}
	body, err = encodeMessagesJSON(selectors)
	if err != nil {
		return nil, nil, err
	}
	settings, err = encodeSettings(body)
	return settings, request, err
}

// withoutKeys returns a shallow copy of fields without keys.
// withoutKeys 返回去掉 keys 后的 fields 浅拷贝。
func withoutKeys(fields map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(fields))
	for key, value := range fields {
		if !slices.Contains(keys, key) {
			out[key] = value
		}
	}
	return out
}
