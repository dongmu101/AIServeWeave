"use client";

import { useI18n } from "@/components/i18n/provider";
import { Message } from "@/components/i18n/message";
import type { MessageKey } from "@/lib/i18n/messages";

import * as React from "react";
import Link from "next/link";
import {
  ArrowUpRightIcon,
  ChevronDownIcon,
  CodeIcon,
  DownloadIcon,
  KeyRoundIcon,
  LightbulbIcon,
  MessagesSquareIcon,
  TerminalIcon,
  TriangleAlertIcon,
  type LucideIcon,
} from "lucide-react";
import { cn } from "cn";

import { useDocs } from "@/app/console/docs/docs-shell";
import { ExampleModelField } from "@/app/console/docs/example-model-field";
import { CopyButton, ExamplePanel } from "@/components/console/api-doc-article";
import { buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { fillPlaceholders, type ExampleValues } from "@/lib/console/api-docs";
import { ccSwitchImportLink, type CcSwitchApp } from "@/lib/console/cc-switch";

/** Snippet is one sentence that may name up to three literal values, filled
 * into its {code}, {code2} and {code3} slots. Values are protocol text and may
 * carry the {{BASE_URL}}, {{API_KEY}} and {{MODEL}} placeholders.
 *
 * Snippet 是一句最多提及三个字面值的说明，依次填入 {code}、{code2}、{code3}。字面值属于
 * 协议文本，可以带 {{BASE_URL}}、{{API_KEY}} 与 {{MODEL}} 占位符。 */
interface Snippet {
  text: MessageKey;
  codes?: readonly string[];
}

type ClientGroup = "cli" | "sdk" | "app";

/**
 * A client's configuration: a one-line tagline, numbered steps, an optional
 * tip or caution, and code tabs. Code stays untranslated.
 *
 * 一个客户端的配置：一句话定位、编号步骤、可选的提示或注意事项，以及代码标签页。代码不翻译。
 */
interface ClientGuide {
  id: string;
  title: MessageKey | string;
  /** protocol is the wire protocol the client speaks, shown as a tag.
   * protocol 是该客户端使用的协议，以标签展示。 */
  protocol: string;
  group: ClientGroup;
  tagline: MessageKey;
  steps: readonly Snippet[];
  note?: Snippet & { tone: "tip" | "caution" };
  tabs: readonly { key: string; label: string; code: string }[];
}

const GROUPS: readonly { id: ClientGroup; label: MessageKey; icon: LucideIcon }[] = [
  { id: "cli", label: "tenant.docsClientsGroupCli", icon: TerminalIcon },
  { id: "sdk", label: "tenant.docsClientsGroupSdk", icon: CodeIcon },
  { id: "app", label: "tenant.docsClientsGroupApp", icon: MessagesSquareIcon },
];

const CLIENTS: readonly ClientGuide[] = [
  {
    id: "claude-code",
    protocol: "Anthropic Messages",
    title: "Claude Code",
    group: "cli",
    tagline: "tenant.docsClientClaudeCodeTagline",
    steps: [
      { text: "tenant.docsClientClaudeCodeStep1", codes: ["claude"] },
      { text: "tenant.docsClientClaudeCodeStep2", codes: ["~/.claude/settings.json", "env"] },
    ],
    note: { tone: "tip", text: "tenant.docsClientClaudeCodeNote", codes: ["ANTHROPIC_MODEL"] },
    tabs: [
      {
        key: "shell",
        label: "Shell",
        code: `export ANTHROPIC_BASE_URL={{BASE_URL}}
export ANTHROPIC_API_KEY={{API_KEY}}
export ANTHROPIC_MODEL={{MODEL}}
claude`,
      },
      {
        key: "settings",
        label: "settings.json",
        code: `{
  "env": {
    "ANTHROPIC_BASE_URL": "{{BASE_URL}}",
    "ANTHROPIC_API_KEY": "{{API_KEY}}",
    "ANTHROPIC_MODEL": "{{MODEL}}"
  }
}`,
      },
    ],
  },
  {
    id: "codex",
    protocol: "OpenAI Responses",
    title: "Codex CLI",
    group: "cli",
    tagline: "tenant.docsClientCodexTagline",
    steps: [
      { text: "tenant.docsClientCodexStep1", codes: ["~/.codex/config.toml"] },
      { text: "tenant.docsClientCodexStep2", codes: ["env_key", "GATEWAY_API_KEY", "codex"] },
    ],
    note: { tone: "tip", text: "tenant.docsClientCodexNote", codes: ["/v1/responses"] },
    tabs: [
      {
        key: "toml",
        label: "config.toml",
        code: `model = "{{MODEL}}"
model_provider = "gateway"

[model_providers.gateway]
name = "Gateway"
base_url = "{{BASE_URL}}/v1"
env_key = "GATEWAY_API_KEY"
wire_api = "responses"`,
      },
      {
        key: "shell",
        label: "Shell",
        code: `export GATEWAY_API_KEY={{API_KEY}}
codex`,
      },
    ],
  },
  {
    id: "deepseek-harness",
    protocol: "OpenAI / Anthropic",
    title: "DeepSeek Harness",
    group: "cli",
    tagline: "tenant.docsClientDeepseekHarnessTagline",
    steps: [
      { text: "tenant.docsClientDeepseekHarnessStep1", codes: ["{{BASE_URL}}/v1"] },
      { text: "tenant.docsClientDeepseekHarnessStep2", codes: ["$DSH_HOME/profiles/web/cordis.patch.yml", "apiKeyEnv"] },
      { text: "tenant.docsClientDeepseekHarnessStep3", codes: ["npx @deepseek-ai/dsh web"] },
    ],
    note: { tone: "caution", text: "tenant.docsClientDeepseekHarnessNote", codes: ["@huahao/dsh-llm-claude", "claude-"] },
    tabs: [
      {
        key: "yaml",
        label: "cordis.patch.yml",
        code: `- id: llm-pi-ai
  config:
    providers:
      gateway:
        apiKeyEnv: GATEWAY_API_KEY
        api: openai-completions
        baseURL: {{BASE_URL}}/v1
        models:
          - id: {{MODEL}}`,
      },
      {
        key: "claude",
        label: "Claude",
        code: `# Claude models need the @huahao/dsh-llm-claude plugin
# model ids must start with claude-
- id: llm-pi-ai
  config:
    providers:
      gateway:
        apiKeyEnv: GATEWAY_API_KEY
        api: anthropic-messages
        baseURL: {{BASE_URL}}
        models:
          - id: {{MODEL}}`,
      },
      {
        key: "shell",
        label: "Shell",
        code: `export GATEWAY_API_KEY={{API_KEY}}
# only for Claude models
npx @deepseek-ai/dsh plugin --profile web add @huahao/dsh-llm-claude
npx @deepseek-ai/dsh web`,
      },
    ],
  },
  {
    id: "cc-switch",
    protocol: "Deep link",
    title: "CC Switch",
    group: "cli",
    tagline: "tenant.docsClientCcSwitchTagline",
    steps: [
      { text: "tenant.docsClientCcSwitchStep1" },
      { text: "tenant.docsClientCcSwitchStep2", codes: ["{{BASE_URL}}", "{{BASE_URL}}/v1"] },
      { text: "tenant.docsClientCcSwitchStep3" },
    ],
    tabs: [],
  },
  {
    id: "openai-sdk",
    protocol: "OpenAI",
    title: "OpenAI SDK",
    group: "sdk",
    tagline: "tenant.docsClientOpenaiSdkTagline",
    steps: [
      { text: "tenant.docsClientOpenaiSdkStep1", codes: ["base_url", "{{BASE_URL}}/v1"] },
      { text: "tenant.docsClientOpenaiSdkStep2", codes: ["OPENAI_BASE_URL", "OPENAI_API_KEY"] },
    ],
    tabs: [
      {
        key: "python",
        label: "Python",
        code: `from openai import OpenAI

client = OpenAI(base_url="{{BASE_URL}}/v1", api_key="{{API_KEY}}")
resp = client.chat.completions.create(
    model="{{MODEL}}",
    messages=[{"role": "user", "content": "Hello"}],
)
print(resp.choices[0].message.content)`,
      },
      {
        key: "node",
        label: "Node.js",
        code: `import OpenAI from "openai";

const client = new OpenAI({ baseURL: "{{BASE_URL}}/v1", apiKey: "{{API_KEY}}" });
const resp = await client.chat.completions.create({
  model: "{{MODEL}}",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(resp.choices[0].message.content);`,
      },
      {
        key: "env",
        label: "Shell",
        code: `export OPENAI_BASE_URL={{BASE_URL}}/v1
export OPENAI_API_KEY={{API_KEY}}`,
      },
    ],
  },
  {
    id: "anthropic-sdk",
    protocol: "Anthropic",
    title: "Anthropic SDK",
    group: "sdk",
    tagline: "tenant.docsClientAnthropicSdkTagline",
    steps: [
      { text: "tenant.docsClientAnthropicSdkStep1", codes: ["base_url", "{{BASE_URL}}", "/v1/messages"] },
      { text: "tenant.docsClientAnthropicSdkStep2", codes: ["x-api-key"] },
    ],
    note: { tone: "tip", text: "tenant.docsClientAnthropicSdkNote", codes: ["/v1"] },
    tabs: [
      {
        key: "python",
        label: "Python",
        code: `from anthropic import Anthropic

client = Anthropic(base_url="{{BASE_URL}}", api_key="{{API_KEY}}")
msg = client.messages.create(
    model="{{MODEL}}",
    max_tokens=1024,
    messages=[{"role": "user", "content": "Hello"}],
)
print(msg.content[0].text)`,
      },
      {
        key: "node",
        label: "Node.js",
        code: `import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({ baseURL: "{{BASE_URL}}", apiKey: "{{API_KEY}}" });
const msg = await client.messages.create({
  model: "{{MODEL}}",
  max_tokens: 1024,
  messages: [{ role: "user", content: "Hello" }],
});
console.log(msg.content[0].text);`,
      },
    ],
  },
  {
    id: "ollama",
    protocol: "Ollama",
    title: "tenant.docsClientOllamaTitle",
    group: "sdk",
    tagline: "tenant.docsClientOllamaTagline",
    steps: [
      { text: "tenant.docsClientOllamaStep1", codes: ["host", "{{BASE_URL}}", "/api/*"] },
      { text: "tenant.docsClientOllamaStep2", codes: ["Authorization: Bearer {{API_KEY}}"] },
    ],
    note: { tone: "caution", text: "tenant.docsClientOllamaNote", codes: ["/api/tags"] },
    tabs: [
      {
        key: "python",
        label: "Python",
        code: `from ollama import Client

client = Client(host="{{BASE_URL}}", headers={"Authorization": "Bearer {{API_KEY}}"})
resp = client.chat(model="{{MODEL}}", messages=[{"role": "user", "content": "Hello"}])
print(resp["message"]["content"])`,
      },
      {
        key: "javascript",
        label: "JavaScript",
        code: `import { Ollama } from "ollama";

const client = new Ollama({ host: "{{BASE_URL}}", headers: { Authorization: "Bearer {{API_KEY}}" } });
const resp = await client.chat({ model: "{{MODEL}}", messages: [{ role: "user", content: "Hello" }] });
console.log(resp.message.content);`,
      },
    ],
  },
  {
    id: "chat-apps",
    protocol: "OpenAI-compatible",
    title: "tenant.docsClientChatAppsTitle",
    group: "app",
    tagline: "tenant.docsClientChatAppsTagline",
    steps: [{ text: "tenant.docsClientChatAppsStep1" }, { text: "tenant.docsClientChatAppsStep2" }],
    note: { tone: "tip", text: "tenant.docsClientChatAppsNote", codes: ["{{BASE_URL}}"] },
    tabs: [],
  },
];

/** CC_SWITCH_URL is where CC Switch is published. / CC_SWITCH_URL 是 CC Switch 的发布地址。 */
const CC_SWITCH_URL = "https://github.com/farion1231/cc-switch";

const TEST_TABS = [
  {
    key: "curl",
    label: "cURL",
    code: `curl {{BASE_URL}}/v1/models \\
  -H "Authorization: Bearer {{API_KEY}}"`,
  },
];

const INLINE_CODE = "rounded bg-muted px-1 py-0.5 font-mono text-[0.85em] break-all text-foreground";

function isMessageKey(value: string): value is MessageKey {
  return value.startsWith("tenant.");
}

/**
 * ClientsGuide shows how common tools and SDKs point at this Gateway: three
 * setup steps, a picker grouped by kind, one section per client and a short
 * FAQ. Every example uses the same base URL and example model as the endpoint
 * pages.
 *
 * ClientsGuide 说明常见工具与 SDK 如何指向本网关：三步接入、按类别分组的选择区、每个客户端
 * 一节，以及简短的常见问题。所有示例使用与端点页面相同的基地址和示例模型。
 */
export function ClientsGuide() {
  const { t } = useI18n();
  const { values } = useDocs();
  const title = (value: string) => (isMessageKey(value) ? t(value) : value);

  return (
    <div className="flex max-w-5xl flex-col gap-10">
      <header className="flex flex-col gap-2">
        <h1 className="font-heading text-2xl font-semibold tracking-tight"><Message id="tenant.docsClientsTitle" /></h1>
        <p className="max-w-3xl leading-relaxed text-muted-foreground"><Message id="tenant.docsClientsIntro" /></p>
      </header>

      <SetupSteps values={values} />

      <nav aria-label={t("tenant.docsOnThisPage")} className="flex flex-col gap-5">
        {GROUPS.map((group) => (
          <div key={group.id} className="flex flex-col gap-2">
            <GroupLabel group={group} />
            <div className="grid grid-cols-2 gap-2 lg:grid-cols-4">
              {CLIENTS.filter((client) => client.group === group.id).map((client) => (
                <a
                  key={client.id}
                  href={`#${client.id}`}
                  className="group flex min-w-0 flex-col gap-1 rounded-lg border bg-card px-3 py-2.5 transition-colors hover:border-brand/60 hover:bg-muted/50"
                >
                  <span className="flex items-center justify-between gap-2 text-sm font-medium">
                    <span className="truncate">{title(client.title)}</span>
                    <ArrowUpRightIcon aria-hidden className="size-3.5 shrink-0 text-muted-foreground group-hover:text-foreground" />
                  </span>
                  <span className="line-clamp-2 text-xs text-muted-foreground"><Message id={client.tagline} /></span>
                </a>
              ))}
            </div>
          </div>
        ))}
      </nav>

      <div className="flex flex-col gap-6">
        {GROUPS.map((group) => (
          <React.Fragment key={group.id}>
            <GroupLabel group={group} divider className="mt-2" />
            {CLIENTS.filter((client) => client.group === group.id).map((client) => (
              <ClientSection key={client.id} client={client} title={title(client.title)} values={values} />
            ))}
          </React.Fragment>
        ))}
      </div>

      <Faq values={values} />
    </div>
  );
}

function GroupLabel({ group, divider, className }: { group: (typeof GROUPS)[number]; divider?: boolean; className?: string }) {
  const Icon = group.icon;
  return (
    <p className={cn("flex items-center gap-1.5 text-xs font-semibold tracking-wide text-muted-foreground", className)}>
      <Icon aria-hidden className="size-3.5" />
      <Message id={group.label} />
      {divider ? <span aria-hidden className="ml-1.5 h-px flex-1 bg-border" /> : null}
    </p>
  );
}

function KeysLink() {
  return (
    <Link href="/console/keys" className="font-medium text-accent-foreground underline underline-offset-4">
      <Message id="tenant.apiKeyManagementPage" />
    </Link>
  );
}

/** SetupSteps walks a newcomer through key, base URL and client. / SetupSteps
 * 带新用户依次完成 Key、基地址与客户端三步。 */
function SetupSteps({ values }: { values: ExampleValues }) {
  const urls = [
    { label: "tenant.docsClientsUrlOpenai", value: `${values.baseUrl}/v1` },
    { label: "tenant.docsClientsUrlAnthropic", value: values.baseUrl },
  ] as const;
  return (
    <ol className="flex flex-col rounded-xl border bg-muted/30 p-4 sm:p-5">
      <SetupStep index={1} title="tenant.docsClientsStepKeyTitle">
        <p><Message id="tenant.docsClientsStepKeyBody" values={{ link: <KeysLink />, code: <code className={INLINE_CODE}>YOUR_API_KEY</code> }} /></p>
        <Link href="/console/keys" className={cn(buttonVariants({ size: "sm", variant: "outline" }), "self-start")}>
          <KeyRoundIcon aria-hidden />
          <Message id="tenant.docsClientsCreateKey" />
        </Link>
      </SetupStep>
      <SetupStep index={2} title="tenant.docsClientsStepUrlTitle">
        <p><Message id="tenant.docsClientsStepUrlBody" /></p>
        <dl className="flex flex-col gap-2">
          {urls.map((url) => (
            <div key={url.label} className="flex min-w-0 flex-col gap-1 sm:flex-row sm:items-center sm:gap-3">
              <dt className="text-xs sm:w-72 sm:shrink-0"><Message id={url.label} /></dt>
              <dd className="flex min-w-0 items-center gap-1">
                <code className="min-w-0 truncate rounded-md border bg-background px-2 py-1 font-mono text-xs text-foreground">{url.value}</code>
                <CopyButton text={url.value} />
              </dd>
            </div>
          ))}
        </dl>
      </SetupStep>
      <SetupStep index={3} title="tenant.docsClientsStepClientTitle" last>
        <p><Message id="tenant.docsClientsStepClientBody" /></p>
        <ExampleModelField />
      </SetupStep>
    </ol>
  );
}

function SetupStep({ index, title, last, children }: { index: number; title: MessageKey; last?: boolean; children: React.ReactNode }) {
  return (
    <li className="relative flex gap-3 sm:gap-4">
      <div className="flex flex-col items-center">
        <span className="flex size-7 shrink-0 items-center justify-center rounded-full bg-brand text-sm font-semibold text-brand-foreground">{index}</span>
        {last ? null : <span aria-hidden className="w-px flex-1 bg-border" />}
      </div>
      <div className={cn("flex min-w-0 flex-1 flex-col gap-2 text-sm text-muted-foreground", last ? "" : "pb-6")}>
        <h2 className="pt-0.5 font-heading text-base font-semibold text-foreground"><Message id={title} /></h2>
        {children}
      </div>
    </li>
  );
}

function SnippetText({ snippet, values }: { snippet: Snippet; values: ExampleValues }) {
  const slots = ["code", "code2", "code3"] as const;
  const filled: Record<string, React.ReactNode> = {};
  (snippet.codes ?? []).forEach((code, index) => {
    filled[slots[index]] = <code className={INLINE_CODE}>{fillPlaceholders(code, values)}</code>;
  });
  return <Message id={snippet.text} values={filled} />;
}

function ClientSection({ client, title, values }: { client: ClientGuide; title: string; values: ExampleValues }) {
  const Icon = GROUPS.find((group) => group.id === client.group)!.icon;
  return (
    <section id={client.id} className="flex scroll-mt-4 flex-col gap-4 rounded-xl border bg-card p-4 sm:p-5">
      <div className="flex items-start gap-3">
        <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-brand/15 text-accent-foreground">
          <Icon aria-hidden className="size-4.5" />
        </span>
        <div className="flex min-w-0 flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="font-heading text-lg leading-tight font-semibold">{title}</h2>
            <span className="rounded-full border bg-muted/50 px-2 py-0.5 font-mono text-[11px] text-muted-foreground">{client.protocol}</span>
          </div>
          <p className="text-sm text-muted-foreground"><Message id={client.tagline} /></p>
        </div>
      </div>

      <ol className="flex flex-col gap-2.5 text-sm leading-relaxed">
        {client.steps.map((step, index) => (
          <li key={step.text} className="flex gap-2.5">
            <span className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full border text-[11px] font-medium text-muted-foreground">{index + 1}</span>
            <span className="min-w-0 flex-1">
              <SnippetText snippet={step} values={values} />
              {client.id === "cc-switch" && index === 0 ? (
                <a href={CC_SWITCH_URL} target="_blank" rel="noreferrer" className="ml-2 inline-flex items-center gap-0.5 font-medium text-accent-foreground underline underline-offset-4">
                  GitHub
                  <ArrowUpRightIcon aria-hidden className="size-3.5" />
                </a>
              ) : null}
            </span>
          </li>
        ))}
      </ol>

      {client.id === "cc-switch" ? <CcSwitchImport values={values} /> : null}
      {client.id === "chat-apps" ? <ChatAppFields values={values} /> : null}
      {client.tabs.length > 0 ? (
        <ExamplePanel title={title} tabs={client.tabs.map((tab) => ({ ...tab, code: fillPlaceholders(tab.code, values) }))} />
      ) : null}
      {client.note ? <Note tone={client.note.tone}><SnippetText snippet={client.note} values={values} /></Note> : null}
    </section>
  );
}

function Note({ tone, children }: { tone: "tip" | "caution"; children: React.ReactNode }) {
  const caution = tone === "caution";
  const Icon = caution ? TriangleAlertIcon : LightbulbIcon;
  return (
    <div
      className={cn(
        "flex gap-2.5 rounded-lg border px-3 py-2.5 text-sm leading-relaxed",
        caution ? "border-amber-500/30 bg-amber-500/10 text-amber-950 dark:text-amber-100" : "border-blue-500/25 bg-blue-500/5 text-foreground"
      )}
    >
      <Icon aria-hidden className={cn("mt-0.5 size-4 shrink-0", caution ? "text-amber-600 dark:text-amber-400" : "text-blue-600 dark:text-blue-400")} />
      <p className="min-w-0">
        <strong className="mr-1.5 font-semibold"><Message id={caution ? "tenant.docsClientsCaution" : "tenant.docsClientsTip"} /></strong>
        {children}
      </p>
    </div>
  );
}

/** ChatAppFields lists what a chat app's provider form asks for. / ChatAppFields
 * 列出聊天应用提供方表单需要填写的内容。 */
function ChatAppFields({ values }: { values: ExampleValues }) {
  const { t } = useI18n();
  const rows = [
    { label: t("tenant.docsClientsFieldApiUrl"), value: `${values.baseUrl}/v1` },
    { label: "API Key", value: values.apiKey },
    { label: t("tenant.docsClientsFieldModel"), value: values.model },
  ];
  return (
    <dl className="flex flex-col divide-y rounded-lg border">
      {rows.map((row) => (
        <div key={row.label} className="flex min-w-0 items-center gap-3 px-3 py-2">
          <dt className="w-20 shrink-0 text-xs text-muted-foreground sm:w-28">{row.label}</dt>
          <dd className="flex min-w-0 flex-1 items-center justify-between gap-1">
            <code className="min-w-0 truncate font-mono text-xs">{row.value}</code>
            <CopyButton text={row.value} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** Faq answers what newcomers trip over first. / Faq 回答新用户最先遇到的问题。 */
function Faq({ values }: { values: ExampleValues }) {
  const { t } = useI18n();
  const link = (href: string, label: MessageKey) => (
    <Link href={href} className="font-medium text-accent-foreground underline underline-offset-4"><Message id={label} /></Link>
  );
  const code = (text: string) => <code className={INLINE_CODE}>{text}</code>;
  const items: readonly { id: string; question: React.ReactNode; answer: React.ReactNode }[] = [
    {
      id: "test",
      question: <Message id="tenant.docsClientsFaqTestQ" />,
      answer: (
        <>
          <p><Message id="tenant.docsClientsFaqTestA" /></p>
          <ExamplePanel title={t("tenant.docsClientsFaqTestQ")} tabs={TEST_TABS.map((tab) => ({ ...tab, code: fillPlaceholders(tab.code, values) }))} />
        </>
      ),
    },
    {
      id: "path",
      question: <Message id="tenant.docsClientsFaqPathQ" />,
      answer: <p><Message id="tenant.docsClientsFaqPathA" values={{ code: code(`${values.baseUrl}/v1`), code2: code(values.baseUrl) }} /></p>,
    },
    {
      id: "401",
      question: <Message id="tenant.docsClientsFaq401Q" values={{ code: code("invalid_api_key") }} />,
      answer: <p><Message id="tenant.docsClientsFaq401A" values={{ link: <KeysLink /> }} /></p>,
    },
    {
      id: "404",
      question: <Message id="tenant.docsClientsFaq404Q" values={{ code: code("model_not_found") }} />,
      answer: <p><Message id="tenant.docsClientsFaq404A" values={{ link: link("/console/models", "tenant.aiServicesModels") }} /></p>,
    },
    {
      id: "402",
      question: <Message id="tenant.docsClientsFaq402Q" values={{ code: code("insufficient_balance") }} />,
      answer: <p><Message id="tenant.docsClientsFaq402A" values={{ link: link("/console/billing", "tenant.billing") }} /></p>,
    },
  ];
  return (
    <section id="faq" className="flex scroll-mt-4 flex-col gap-3">
      <h2 className="font-heading text-lg font-semibold"><Message id="tenant.docsClientsFaqTitle" /></h2>
      <div className="flex flex-col divide-y rounded-xl border bg-card">
        {items.map((item) => (
          <details key={item.id} className="group px-4">
            <summary className="flex cursor-pointer list-none items-center justify-between gap-3 py-3 text-sm font-medium select-none [&::-webkit-details-marker]:hidden">
              <span className="min-w-0">{item.question}</span>
              <ChevronDownIcon aria-hidden className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
            </summary>
            <div className="flex flex-col gap-3 pb-4 text-sm leading-relaxed text-muted-foreground">{item.answer}</div>
          </details>
        ))}
      </div>
      <p className="text-sm text-muted-foreground">
        <Message id="tenant.docsClientsFaqMore" values={{ link: link("/console/docs#errors", "tenant.docsErrorHandling") }} />
      </p>
    </section>
  );
}

const CC_SWITCH_APPS: readonly { app: CcSwitchApp; label: MessageKey }[] = [
  { app: "claude", label: "tenant.docsClientCcSwitchImportClaude" },
  { app: "codex", label: "tenant.docsClientCcSwitchImportCodex" },
];

/**
 * CcSwitchImport offers one-click import links. The key typed here stays in
 * this component: it only goes into the link, which opens the local app.
 *
 * CcSwitchImport 提供一键导入链接。这里输入的 Key 只留在本组件中：它只写进链接，
 * 由链接打开本地应用。
 */
function CcSwitchImport({ values }: { values: ExampleValues }) {
  const { t } = useI18n();
  const id = React.useId();
  const [apiKey, setApiKey] = React.useState("");
  return (
    <div className="flex flex-col gap-3 rounded-lg border bg-muted/30 p-3">
      <div className="flex flex-col gap-1">
        <label htmlFor={id} className="text-xs font-medium"><Message id="tenant.docsClientCcSwitchKeyLabel" /></label>
        <Input
          id={id}
          type="password"
          autoComplete="off"
          spellCheck={false}
          value={apiKey}
          maxLength={256}
          onChange={(event) => setApiKey(event.target.value)}
          placeholder="YOUR_API_KEY"
          className="h-8 max-w-sm font-mono text-xs"
        />
        <p className="text-xs text-muted-foreground"><Message id="tenant.docsClientCcSwitchKeyHint" /></p>
      </div>
      <div className="flex flex-wrap gap-2">
        {CC_SWITCH_APPS.map(({ app, label }) => (
          <a
            key={app}
            href={ccSwitchImportLink({
              app,
              name: hostName(values.baseUrl),
              baseUrl: values.baseUrl,
              apiKey: apiKey.trim() || values.apiKey,
              model: values.model,
            })}
            className={cn(buttonVariants({ size: "sm" }))}
          >
            <DownloadIcon aria-hidden />
            {t(label)}
          </a>
        ))}
      </div>
    </div>
  );
}

function hostName(baseUrl: string): string {
  try {
    return new URL(baseUrl).host || "Gateway";
  } catch {
    return "Gateway";
  }
}
