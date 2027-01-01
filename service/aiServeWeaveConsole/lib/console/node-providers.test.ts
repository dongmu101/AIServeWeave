import assert from "node:assert/strict";
import test from "node:test";

import { ApiError } from "./errors.ts";
import {
  checkProviderDraft,
  kindClass,
  deleteNodeProviderRequest,
  isRemoteId,
  parseNodeProviderWrite,
  parseNodeProviders,
  putNodeProviderRequest,
  QWEN_REGIONS,
  qwenRegion,
  type NodeProvider,
  type ProviderDraft,
} from "./node-providers.ts";

const provider = {
  id: "remote-openai", kind: "openai", base_url: "", models: ["gpt-5"], key_last4: "abcd",
  updated_by: "usr_1", updated_at: "2026-11-02T00:00:00Z", state: "active",
};

test("parseNodeProviders accepts the documented shape", () => {
  const parsed = parseNodeProviders({
    version: 3, connected: true, items: [provider],
    report: { applied_version: 3, attempted_version: 3, outcome: "applied", updated_at: "2026-11-02T00:00:01Z" },
  });
  assert.equal(parsed.items[0].id, "remote-openai");
  assert.equal(parsed.items[0].state, "active");
  assert.equal(parsed.report?.outcome, "applied");
  assert.deepEqual(parseNodeProviders({ version: 0, connected: false, items: [] }).report, null);
});

test("parseNodeProviders rejects contract violations", () => {
  for (const [name, value] of [
    ["not an object", []],
    ["missing connected", { version: 1, items: [] }],
    ["negative version", { version: -1, connected: true, items: [] }],
    ["id without prefix", { version: 1, connected: true, items: [{ ...provider, id: "openai" }] }],
    ["duplicate ids", { version: 1, connected: true, items: [provider, provider] }],
    ["unknown state", { version: 1, connected: true, items: [{ ...provider, state: "weird" }] }],
    ["unknown outcome", { version: 1, connected: true, items: [], report: { applied_version: 1, attempted_version: 1, outcome: "x" } }],
    ["long key tail", { version: 1, connected: true, items: [{ ...provider, key_last4: "123456789" }] }],
    ["too many", { version: 1, connected: true, items: Array.from({ length: 33 }, (_, i) => ({ ...provider, id: `remote-${i}` })) }],
  ] as const) {
    assert.throws(() => parseNodeProviders(value), ApiError, name);
  }
});

test("parseNodeProviderWrite accepts put and delete answers", () => {
  assert.equal(parseNodeProviderWrite({ item: provider, version: 2, delivered: true }).item?.id, "remote-openai");
  assert.equal(parseNodeProviderWrite({ version: 3, delivered: false }).item, null);
  assert.throws(() => parseNodeProviderWrite({ version: 3 }), ApiError);
});

test("isRemoteId mirrors remoteprovider.ValidID", () => {
  for (const [id, want] of [
    ["remote-a", true], ["remote-a.b_c-1", true], ["remote-", false], ["openai", false],
    ["remote-a/b", false], ["remote-" + "x".repeat(57), true], ["remote-" + "x".repeat(58), false],
  ] as const) {
    assert.equal(isRemoteId(id), want, id);
  }
});

const saved: NodeProvider = {
  id: "remote-openai", kind: "openai", baseUrl: "", models: [], accountDir: "", hasKey: true, keyLast4: "abcd", updatedBy: "u", updatedAt: "2026-11-02T00:00:00Z", state: "active",
};
const draft = (patch: Partial<ProviderDraft>): ProviderDraft => ({ id: "remote-openai", kind: "openai", baseUrl: "", apiKey: "sk-test", models: "", accountDir: "", ...patch });

test("checkProviderDraft mirrors the control plane's input rules", () => {
  for (const [name, d, s, want] of [
    ["valid new", draft({}), null, null],
    ["bad id", draft({ id: "openai" }), null, "id"],
    ["unknown kind", draft({ kind: "nope" }), null, "kind"],
    ["compatible needs url", draft({ kind: "openai_compatible" }), null, "base_url"],
    ["http refused", draft({ baseUrl: "http://api.example.com/v1" }), null, "base_url"],
    ["loopback refused", draft({ baseUrl: "https://127.0.0.1/v1" }), null, "base_url"],
    ["private refused", draft({ baseUrl: "https://10.1.2.3/v1" }), null, "base_url"],
    ["localhost refused", draft({ baseUrl: "https://localhost/v1" }), null, "base_url"],
    ["ipv6 loopback refused", draft({ baseUrl: "https://[::1]/v1" }), null, "base_url"],
    ["credentials in url refused", draft({ baseUrl: "https://u:p@api.example.com" }), null, "base_url"],
    ["public https accepted", draft({ kind: "openai_compatible", baseUrl: "https://api.example.com/v1" }), null, null],
    ["new needs key", draft({ apiKey: "" }), null, "key_required"],
    ["keep key unchanged", draft({ apiKey: "" }), saved, null],
    ["kind change needs key", draft({ apiKey: "", kind: "deepseek" }), saved, "key_required"],
    ["url change needs key", draft({ apiKey: "", baseUrl: "https://api.example.com/v1" }), saved, "key_required"],
    ["multiline key", draft({ apiKey: "a\nb" }), null, "key"],
    ["padded key", draft({ apiKey: " sk" }), null, "key"],
    ["duplicate model", draft({ models: "a, a" }), null, "models"],
    ["models split", draft({ models: "a,\nb" }), null, null],
  ] as const) {
    assert.equal(checkProviderDraft(d, s), want, name);
  }
});

test("request builders target the chosen surface and omit an empty key", () => {
  const put = putNodeProviderRequest("admin", "tnode.t.0123", draft({ apiKey: "", models: "a, b" }));
  assert.equal(put.surface, "admin");
  assert.equal(put.method, "PUT");
  assert.equal(put.path, "/admin/v1/nodes/tnode.t.0123/providers/remote-openai");
  assert.deepEqual(put.body, { kind: "openai", base_url: "", models: ["a", "b"] });
  const withKey = putNodeProviderRequest("operator", "gpu 1", draft({}));
  assert.equal(withKey.path, "/operator/v1/nodes/gpu%201/providers/remote-openai");
  assert.equal((withKey.body as Record<string, unknown>).api_key, "sk-test");
  assert.equal(deleteNodeProviderRequest("operator", "n1", "remote-x").method, "DELETE");
});

test("parseNodeProviders reads local runtime fields and defaults them for older control planes", () => {
  const parsed = parseNodeProviders({
    version: 1, connected: true,
    items: [{ ...provider, id: "remote-claude", kind: "claude", models: [], key_last4: "", account_dir: "~/.claude-b", has_key: false, state: "" }, provider],
  });
  assert.equal(parsed.items[0].accountDir, "~/.claude-b");
  assert.equal(parsed.items[0].hasKey, false);
  assert.equal(parsed.items[1].accountDir, "");
  assert.equal(parsed.items[1].hasKey, true);
  assert.throws(() => parseNodeProviders({ version: 1, connected: true, items: [{ ...provider, has_key: "yes" }] }), ApiError);
});

test("kindClass groups every provisionable kind", () => {
  assert.equal(kindClass("openai"), "hosted");
  assert.equal(kindClass("apimart"), "hosted");
  assert.equal(kindClass("claude"), "cli");
  assert.equal(kindClass("gemini-cli"), "cli");
  assert.equal(kindClass("ollama"), "server");
  assert.equal(kindClass("nope"), null);
});

test("checkProviderDraft applies the local CLI and local server rules", () => {
  const keyless: NodeProvider = { ...saved, hasKey: false };
  for (const [name, d, s, want] of [
    ["cli needs nothing", draft({ id: "remote-claude", kind: "claude", apiKey: "", baseUrl: "ignored" }), null, null],
    ["cli home account dir", draft({ id: "remote-codex", kind: "codex", apiKey: "", accountDir: "~/.codex-b" }), null, null],
    ["cli absolute account dir", draft({ id: "remote-codex", kind: "codex", apiKey: "", accountDir: "/home/ai/.codex-b" }), null, null],
    ["cli relative account dir", draft({ id: "remote-codex", kind: "codex", apiKey: "", accountDir: ".codex-b" }), null, "account_dir"],
    ["cli dotdot account dir", draft({ id: "remote-codex", kind: "codex", apiKey: "", accountDir: "~/../root" }), null, "account_dir"],
    ["cli bare home", draft({ id: "remote-codex", kind: "codex", apiKey: "", accountDir: "~/" }), null, "account_dir"],
    ["account dir ignored for grok", draft({ id: "remote-grok", kind: "grok", apiKey: "", accountDir: "relative" }), null, null],
    ["server loopback http", draft({ id: "remote-ollama", kind: "ollama", apiKey: "", baseUrl: "http://127.0.0.1:11434" }), null, null],
    ["server localhost", draft({ id: "remote-ollama", kind: "ollama", apiKey: "", baseUrl: "http://localhost:11434" }), null, null],
    ["server private with key", draft({ id: "remote-vllm", kind: "vllm", baseUrl: "http://10.0.0.5:8000/v1" }), null, null],
    ["server needs url", draft({ id: "remote-vllm", kind: "vllm", apiKey: "" }), null, "base_url"],
    ["server link-local refused", draft({ id: "remote-vllm", kind: "vllm", apiKey: "", baseUrl: "http://169.254.169.254" }), null, "base_url"],
    ["server unspecified refused", draft({ id: "remote-vllm", kind: "vllm", apiKey: "", baseUrl: "http://0.0.0.0:8000" }), null, "base_url"],
    ["server bad key", draft({ id: "remote-vllm", kind: "vllm", apiKey: " k", baseUrl: "http://10.0.0.5:8000" }), null, "key"],
    ["hosted saved without a key needs one", draft({ apiKey: "" }), keyless, "key_required"],
  ] as const) {
    assert.equal(checkProviderDraft(d, s), want, name);
  }
});

test("putNodeProviderRequest sends only the fields the kind takes", () => {
  const cli = putNodeProviderRequest("operator", "n1", draft({ id: "remote-claude", kind: "claude", baseUrl: "x", apiKey: "k", models: "m", accountDir: " ~/.claude-b " }));
  assert.deepEqual(cli.body, { kind: "claude", base_url: "", models: [], account_dir: "~/.claude-b" });
  const server = putNodeProviderRequest("operator", "n1", draft({ id: "remote-vllm", kind: "vllm", baseUrl: "http://10.0.0.5:8000", apiKey: "", models: "m", accountDir: "/x" }));
  assert.deepEqual(server.body, { kind: "vllm", base_url: "http://10.0.0.5:8000", models: [] });
});

test("Model Studio regions round-trip and the workspace ID must be filled in", () => {
  for (const [region, url] of Object.entries(QWEN_REGIONS)) assert.equal(qwenRegion(url), region);
  assert.equal(qwenRegion("https://dashscope.aliyuncs.com/compatible-mode/v1/"), "beijing");
  assert.equal(qwenRegion("https://ws-1.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1"), "workspace");
  assert.equal(qwenRegion("https://proxy.example.com/v1"), "custom");

  const draft: ProviderDraft = { id: "remote-qwen", kind: "qwen", baseUrl: QWEN_REGIONS.workspace, apiKey: "sk-test", models: "wan2.7-t2v", accountDir: "" };
  assert.equal(checkProviderDraft(draft, null), "base_url");
  for (const baseUrl of [QWEN_REGIONS.beijing, QWEN_REGIONS.singapore, "https://ws-1.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"]) {
    assert.equal(checkProviderDraft({ ...draft, baseUrl }, null), null, baseUrl);
  }
});
