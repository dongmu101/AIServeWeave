/**
 * types.ts is the shape of the public data-security page in every language.
 * Every statement on it must match what the code actually does; when the
 * behaviour changes (what a request log holds, a default retention, how the
 * Agent launches a CLI), change the text in all three languages and
 * TRUST_UPDATED with it.
 *
 * types.ts 定义公开「数据安全」页面在每种语言下的结构。页面上的每一句陈述都必须与代码的
 * 实际行为一致；行为变化时（请求日志存哪些字段、默认保留期、Agent 如何启动 CLI），
 * 同步修改三种语言的正文与 TRUST_UPDATED。
 */

import type { LegalBlock } from "../legal/types.ts";

/** TRUST_GLANCE_IDS name the at-a-glance cards, in display order; the page maps each to an icon.
 *
 * TRUST_GLANCE_IDS 是「一览」卡片的标识，按显示顺序排列；页面据此为每张卡片配图标。 */
export const TRUST_GLANCE_IDS = ["no-content", "no-training", "no-tracking", "hashed-secrets", "no-session-files", "open-source"] as const;

/** TrustGlanceId names one at-a-glance card. / TrustGlanceId 指名一张「一览」卡片。 */
export type TrustGlanceId = typeof TRUST_GLANCE_IDS[number];

/** TRUST_FLOW_IDS name the steps a request passes through, in order.
 *
 * TRUST_FLOW_IDS 是一次请求依次经过的步骤标识。 */
export const TRUST_FLOW_IDS = ["auth", "route", "model", "meter"] as const;

/** TrustFlowId names one request step. / TrustFlowId 指名请求经过的一个步骤。 */
export type TrustFlowId = typeof TRUST_FLOW_IDS[number];

/** TRUST_SECTION_IDS are the detail sections, in order; each id is the section's URL anchor in every language.
 *
 * TRUST_SECTION_IDS 是各详细章节的标识，按顺序排列；每个标识在所有语言中都是该章节的 URL 锚点。 */
export const TRUST_SECTION_IDS = ["data-handling", "training", "what-we-record", "retention", "security", "providers", "open-source", "contact"] as const;

/** TrustSectionId names one detail section. / TrustSectionId 指名一个详细章节。 */
export type TrustSectionId = typeof TRUST_SECTION_IDS[number];

/** TrustCard is a short titled statement. / TrustCard 是一条带标题的简短陈述。 */
export interface TrustCard<Id extends string> {
  id: Id;
  title: string;
  body: string;
}

/** TrustTable is a two-column table, such as data kind and default retention.
 *
 * TrustTable 是两列的表格，例如数据类别与默认保留期。 */
export interface TrustTable {
  columns: readonly [string, string];
  rows: readonly (readonly [string, string])[];
}

/** TrustSection is one detail section: blocks, an optional table, then closing blocks.
 *
 * TrustSection 是一个详细章节：正文块、可选的表格，以及表格之后的正文块。 */
export interface TrustSection {
  id: TrustSectionId;
  heading: string;
  blocks: readonly LegalBlock[];
  table?: TrustTable;
  after?: readonly LegalBlock[];
}

/** TrustDocument is the whole page in one language. / TrustDocument 是一种语言的完整页面。 */
export interface TrustDocument {
  /** title is the page name, shown in the tab and above the headline. / title 是页面名称，显示在标签页与大标题上方。 */
  title: string;
  headline: string;
  summary: string;
  flow: { heading: string; steps: readonly TrustCard<TrustFlowId>[]; note: string };
  glance: { heading: string; items: readonly TrustCard<TrustGlanceId>[] };
  sections: readonly TrustSection[];
  /** githubLabel and privacyLabel are the link texts under the open-source and contact sections.
   *
   * githubLabel 与 privacyLabel 是开源与联系章节下方的链接文字。 */
  githubLabel: string;
  privacyLabel: string;
}

/**
 * TRUST_UPDATED is the date the page text was last revised; change it with the
 * text. The facts it rests on, as of that date:
 *
 * - request_logs never holds a body (Gateway httpapi.RequestLogRecord);
 *   response_turns is written only for an explicit store: true.
 * - Retention defaults: control plane RequestLogRetention, ResponseTurnRetention
 *   and StudioRunRetention 30 days, UsageRecordRetention and AuditLogRetention
 *   400 days; Gateway -artifact-retention 30 days, -artifact-preview-retention
 *   24 hours; Studio conversations are not swept by default.
 * - Agent CLIs run with --no-session-persistence / --no-session, or as an
 *   ephemeral Codex thread, each in a temporary directory removed afterwards.
 * - The Agent holds recent conversation requests in memory for
 *   tunnelwire.PayloadBaseTTL (10 minutes) after their last use, unless the
 *   Gateway runs with -tunnel-request-delta=false; the Gateway keeps only hashes.
 * - tenant_storage and ark_credentials hold secrets as master-key ciphertext.
 *
 * TRUST_UPDATED 是页面正文最后修订的日期，修改正文时一并更新。截至该日期，正文依据的事实：
 *
 * - request_logs 从不保存请求体（Gateway httpapi.RequestLogRecord）；response_turns
 *   只在显式 store: true 时写入。
 * - 保留期默认值：控制面 RequestLogRetention、ResponseTurnRetention、StudioRunRetention
 *   为 30 天，UsageRecordRetention、AuditLogRetention 为 400 天；Gateway
 *   -artifact-retention 为 30 天，-artifact-preview-retention 为 24 小时；Studio 对话
 *   默认不清理。
 * - Agent 以 --no-session-persistence / --no-session 或 Codex ephemeral thread 启动 CLI，
 *   每次使用事后删除的临时目录。
 * - Agent 在内存中保留近期对话请求，最后一次用到后保留 tunnelwire.PayloadBaseTTL
 *   （10 分钟）；Gateway 以 -tunnel-request-delta=false 运行时不保留。Gateway 只保存哈希。
 * - tenant_storage 与 ark_credentials 以主密钥密文保存凭据。
 */
export const TRUST_UPDATED = "2026-12-30";
