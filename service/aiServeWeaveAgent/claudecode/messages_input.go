package claudecode

import (
	"bytes"
	"encoding/json"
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

// The settings file is the only carrier of the native document. Never launch
// a CLI with just the placeholder prompt if the complete document cannot fit.
func nativeInputSettings(extra map[string]any) ([]byte, error) {
	body, err := encodeMessagesJSON(extra)
	if err != nil {
		return nil, err
	}
	if len(body) > maxCLISettingsBytes {
		return nil, promptTooLong(413)
	}
	settings, err := encodeMessagesJSON(map[string]any{
		"disableAllHooks": true, "autoMemoryEnabled": false,
		"env": map[string]string{"CLAUDE_CODE_EXTRA_BODY": string(body)},
	})
	if err != nil {
		return nil, err
	}
	if len(settings) > maxCLISettingsBytes {
		return nil, promptTooLong(413)
	}
	return settings, nil
}
