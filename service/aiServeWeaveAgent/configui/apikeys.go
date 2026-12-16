package configui

import (
	"errors"
	"net/url"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
)

// Form field prefixes carrying a hosted runtime's key and its clear request.
// The page names the fields after the runtime id, so they never share the
// runtimes text area, which is echoed back into the HTML.
//
// 携带托管运行时 Key 及清除请求的表单字段前缀。页面按运行时 id 命名这些字段，它们
// 从不进入会回显到 HTML 的 runtimes 文本框。
const (
	apiKeyField      = "api_key:"
	apiKeyClearField = "api_key_clear:"
)

// New keys are saved in the private YAML together with the runtime.
func applyAPIKeys(runtimes []agentconfig.RuntimeConfig, form url.Values) error {
	for i := range runtimes {
		rc := &runtimes[i]
		if !runtime.Kind(rc.Kind).UsesProviderKey() {
			rc.APIKey = ""
			continue
		}
		if form.Get(apiKeyClearField+rc.ID) != "" {
			rc.APIKey = ""
		}
		key := strings.TrimSpace(form.Get(apiKeyField + rc.ID))
		if key == "" {
			continue
		}
		if strings.ContainsAny(key, "\r\n") || len(key) > 16<<10 {
			return errors.New("invalid API key")
		}
		rc.APIKey = agentconfig.InlineKey(key)
	}
	return nil
}

// keyedRuntimes returns the ids of hosted runtimes with a saved key.
// keyedRuntimes 返回已保存 Key 的托管运行时 id。
func keyedRuntimes(runtimes []agentconfig.RuntimeConfig) []string {
	ids := []string{}
	for _, rc := range runtimes {
		if rc.APIKey != "" && runtime.Kind(rc.Kind).UsesProviderKey() {
			ids = append(ids, rc.ID)
		}
	}
	return ids
}
