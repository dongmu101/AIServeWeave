package remoteprovider

import (
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestValidateProviderByKindClass(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    Provider
		ok   bool
	}{
		{"hosted default endpoint", Provider{ID: "remote-a", Kind: "openai", APIKey: "sk-1"}, true},
		{"hosted needs key", Provider{ID: "remote-a", Kind: "openai"}, false},
		{"hosted refuses http", Provider{ID: "remote-a", Kind: "openai_compatible", BaseURL: "http://api.example.com/v1", APIKey: "k"}, false},
		{"hosted refuses private", Provider{ID: "remote-a", Kind: "openai_compatible", BaseURL: "https://10.0.0.2/v1", APIKey: "k"}, false},
		{"hosted refuses localhost", Provider{ID: "remote-a", Kind: "openai_compatible", BaseURL: "https://localhost/v1", APIKey: "k"}, false},
		{"hosted refuses account dir", Provider{ID: "remote-a", Kind: "openai", APIKey: "k", AccountDir: "/srv/a"}, false},

		{"container execution is local only", Provider{ID: "remote-agent", Kind: "claude_code_agent"}, false},
		{"cli plain", Provider{ID: "remote-claude", Kind: "claude"}, true},
		{"cli absolute account dir", Provider{ID: "remote-claude", Kind: "claude", AccountDir: "/home/ai/.claude-b"}, true},
		{"cli home account dir", Provider{ID: "remote-codex", Kind: "codex", AccountDir: "~/.codex-b"}, true},
		{"cli relative account dir", Provider{ID: "remote-codex", Kind: "codex", AccountDir: ".codex-b"}, false},
		{"cli unclean account dir", Provider{ID: "remote-codex", Kind: "codex", AccountDir: "/home/ai/../root"}, false},
		{"cli home escape", Provider{ID: "remote-codex", Kind: "codex", AccountDir: "~/../root"}, false},
		{"cli bare home", Provider{ID: "remote-codex", Kind: "codex", AccountDir: "~/"}, false},
		{"cli control char", Provider{ID: "remote-codex", Kind: "codex", AccountDir: "/a\nb"}, false},
		{"cli account dir wrong kind", Provider{ID: "remote-grok", Kind: "grok", AccountDir: "/srv/a"}, false},
		{"cli refuses url", Provider{ID: "remote-claude", Kind: "claude", BaseURL: "https://api.anthropic.com"}, false},
		{"cli refuses key", Provider{ID: "remote-claude", Kind: "claude", APIKey: "k"}, false},
		{"cli refuses models", Provider{ID: "remote-claude", Kind: "claude", Models: []string{"m"}}, false},

		{"server loopback http", Provider{ID: "remote-ollama", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"}, true},
		{"server localhost", Provider{ID: "remote-ollama", Kind: "ollama", BaseURL: "http://localhost:11434"}, true},
		{"server private with key", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://192.168.1.20:8000/v1", APIKey: "token"}, true},
		{"server needs url", Provider{ID: "remote-vllm", Kind: "vllm"}, false},
		{"server refuses link-local", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://169.254.169.254/v1"}, false},
		{"server refuses unspecified", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://0.0.0.0:8000"}, false},
		{"server refuses other scheme", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "file:///etc/passwd"}, false},
		{"server refuses userinfo", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://u:p@10.0.0.1:8000"}, false},
		{"server refuses models", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://10.0.0.1:8000", Models: []string{"m"}}, false},
		{"server refuses multiline key", Provider{ID: "remote-vllm", Kind: "vllm", BaseURL: "http://10.0.0.1:8000", APIKey: "a\nb"}, false},

		{"unknown kind", Provider{ID: "remote-x", Kind: "nope"}, false},
		{"bad id", Provider{ID: "claude", Kind: "claude"}, false},
	} {
		err := ValidateProvider(tc.p)
		if (err == nil) != tc.ok {
			t.Errorf("%s: ValidateProvider = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestValidateProviderBoundsAccountDir(t *testing.T) {
	p := Provider{ID: "remote-claude", Kind: "claude", AccountDir: "/" + strings.Repeat("a", MaxAccountDirBytes)}
	if err := ValidateProvider(p); err == nil {
		t.Fatal("ValidateProvider accepted an over-long account_dir")
	}
}

func TestEveryRegisteredKindCanBeProvisioned(t *testing.T) {
	ok := map[runtime.Kind]Provider{
		runtime.KindClaude: {Kind: "claude"}, runtime.KindGeminiCLI: {Kind: "gemini-cli"},
		runtime.KindOllama: {Kind: "ollama", BaseURL: "http://127.0.0.1:11434"}, runtime.KindComfyUI: {Kind: "comfyui", BaseURL: "http://127.0.0.1:8188"},
		runtime.KindOpenAI: {Kind: "openai", APIKey: "k"},
	}
	for kind, p := range ok {
		p.ID = "remote-x"
		if err := ValidateProvider(p); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
