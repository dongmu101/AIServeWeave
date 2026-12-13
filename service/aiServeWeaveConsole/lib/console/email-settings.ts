import type { RequestSpec } from "./api-client.ts";
import { ApiError } from "./errors.ts";
import type { MessageKey } from "../i18n/messages.ts";
import { DEFAULT_SERVICE_NAME } from "../legal/entity.ts";

/**
 * This module mirrors the control plane's platform email endpoints
 * (internal/types/email.go): GET/PUT/DELETE /operator/v1/email and
 * POST /operator/v1/email/test. The platform sends its mail — today only the
 * sign-up verification code — through Brevo's API or an SMTP server. While
 * the saved settings are enabled, sign-up asks for a mailed code.
 *
 * The secret (a Brevo API key or an SMTP password) is write-only: no response
 * carries it. Leaving it blank keeps the saved one only while it would go to
 * the same place — the same provider and, for SMTP, the same host and
 * username — which mirrors the control plane's rule.
 *
 * 本模块镜像控制面的平台邮件端点（internal/types/email.go）：GET/PUT/DELETE
 * /operator/v1/email 与 POST /operator/v1/email/test。平台经 Brevo API 或 SMTP 服务器发信，
 * 目前只发注册验证码。已保存的设置处于启用状态时，注册须先收取邮件验证码。
 *
 * 密钥（Brevo API Key 或 SMTP 密码）只写不读：任何响应都不携带它。留空只在密钥仍发往同一处时
 * 保留已保存的值——服务商相同，SMTP 还须主机与登录名相同——规则镜像控制面。
 */

/** EMAIL_PATH is the settings endpoint. / EMAIL_PATH 是设置端点。 */
export const EMAIL_PATH = "/operator/v1/email";
/** EMAIL_TEST_PATH sends a test message. / EMAIL_TEST_PATH 发送测试邮件。 */
export const EMAIL_TEST_PATH = "/operator/v1/email/test";

/**
 * TEST_SEND_TIMEOUT_MS bounds a test send in the browser and in the Console
 * server: the control plane allows the provider 20 seconds
 * (EmailTestSendTimeout).
 *
 * TEST_SEND_TIMEOUT_MS 限定浏览器与 Console 服务端里一次测试发送的时长：控制面给服务商
 * 20 秒（EmailTestSendTimeout）。
 */
export const TEST_SEND_TIMEOUT_MS = 30_000;

/** Limits mirroring logic/emailsettings.go. / 镜像 logic/emailsettings.go 的上限。 */
export const MAX_EMAIL_SECRET_BYTES = 512;
export const MAX_EMAIL_SENDER_NAME = 128;
export const MAX_SMTP_HOST_BYTES = 255;
export const MAX_SMTP_USERNAME_BYTES = 255;
/** MAX_EMAIL_LENGTH mirrors the control plane's maxEmailLength. / MAX_EMAIL_LENGTH 镜像控制面的 maxEmailLength。 */
export const MAX_EMAIL_LENGTH = 254;

export const EMAIL_PROVIDERS = ["brevo", "smtp"] as const;
export type EmailProvider = (typeof EMAIL_PROVIDERS)[number];

/** SMTP_SECURITIES mirror mailer.SMTPStartTLS, SMTPTLS and SMTPNone. / SMTP_SECURITIES 镜像 mailer.SMTPStartTLS、SMTPTLS 与 SMTPNone。 */
export const SMTP_SECURITIES = ["starttls", "tls", "none"] as const;
export type SmtpSecurity = (typeof SMTP_SECURITIES)[number];

/** SMTP_DEFAULT_PORTS are the usual ports for each security mode. / SMTP_DEFAULT_PORTS 是各安全方式的常用端口。 */
export const SMTP_DEFAULT_PORTS: Record<SmtpSecurity, number> = { starttls: 587, tls: 465, none: 25 };

/** EmailSettings mirrors types.EmailSettings. / EmailSettings 镜像 types.EmailSettings。 */
export interface EmailSettings {
  enabled: boolean;
  provider: EmailProvider;
  senderEmail: string;
  senderName: string;
  smtpHost: string;
  smtpPort: number;
  smtpUsername: string;
  smtpSecurity: SmtpSecurity | "";
  hasSecret: boolean;
  secretLast4: string;
  updatedBy: string;
  updatedAt: string;
}

/** EmailSettingsState mirrors types.EmailSettingsResponse. / EmailSettingsState 镜像 types.EmailSettingsResponse。 */
export interface EmailSettingsState {
  available: boolean;
  settings: EmailSettings | null;
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new ApiError("contract");
  return value as Record<string, unknown>;
}

function text(value: unknown): string {
  if (typeof value !== "string") throw new ApiError("contract");
  return value;
}

function optionalText(value: unknown): string {
  return value === undefined || value === null ? "" : text(value);
}

function flag(value: unknown): boolean {
  if (typeof value !== "boolean") throw new ApiError("contract");
  return value;
}

/** parseEmailSettings validates a saved settings view (the GET `settings` field and the PUT answer). / parseEmailSettings 校验已保存设置的视图（GET 的 settings 字段与 PUT 的响应）。 */
export function parseEmailSettings(value: unknown): EmailSettings {
  const data = object(value);
  const provider = text(data.provider);
  if (!(EMAIL_PROVIDERS as readonly string[]).includes(provider)) throw new ApiError("contract");
  const security = optionalText(data.smtp_security);
  if (security !== "" && !(SMTP_SECURITIES as readonly string[]).includes(security)) throw new ApiError("contract");
  const port = data.smtp_port === undefined || data.smtp_port === null ? 0 : data.smtp_port;
  if (typeof port !== "number" || !Number.isSafeInteger(port) || port < 0 || port > 65535) throw new ApiError("contract");
  const last4 = optionalText(data.secret_last4);
  if (last4.length > 8) throw new ApiError("contract");
  const updatedAt = text(data.updated_at);
  if (!Number.isFinite(Date.parse(updatedAt))) throw new ApiError("contract");
  return {
    enabled: flag(data.enabled),
    provider: provider as EmailProvider,
    senderEmail: text(data.sender_email),
    senderName: optionalText(data.sender_name),
    smtpHost: optionalText(data.smtp_host),
    smtpPort: port,
    smtpUsername: optionalText(data.smtp_username),
    smtpSecurity: security as SmtpSecurity | "",
    hasSecret: flag(data.has_secret),
    secretLast4: last4,
    updatedBy: optionalText(data.updated_by),
    updatedAt,
  };
}

/** parseEmailSettingsState validates GET /operator/v1/email. / parseEmailSettingsState 校验 GET /operator/v1/email。 */
export function parseEmailSettingsState(value: unknown): EmailSettingsState {
  const data = object(value);
  const available = flag(data.available);
  if (!available) return { available: false, settings: null };
  return { available: true, settings: data.settings === undefined || data.settings === null ? null : parseEmailSettings(data.settings) };
}

/** EmailDraft is the edit form's content. An empty secret keeps the saved one where allowed. / EmailDraft 是编辑表单的内容。密钥为空表示在允许时保留已保存的值。 */
export interface EmailDraft {
  enabled: boolean;
  provider: EmailProvider;
  senderEmail: string;
  senderName: string;
  secret: string;
  smtpHost: string;
  /** smtpPort is the input's text. / smtpPort 是输入框里的文本。 */
  smtpPort: string;
  smtpUsername: string;
  smtpSecurity: SmtpSecurity;
}

/** draftFromSettings fills the form from saved settings; the secret is never filled. / draftFromSettings 用已保存的设置填充表单；密钥永远不填充。 */
export function draftFromSettings(saved: EmailSettings | null): EmailDraft {
  if (!saved) {
    return { enabled: true, provider: "brevo", senderEmail: "", senderName: DEFAULT_SERVICE_NAME, secret: "", smtpHost: "", smtpPort: String(SMTP_DEFAULT_PORTS.starttls), smtpUsername: "", smtpSecurity: "starttls" };
  }
  const security = saved.smtpSecurity === "" ? "starttls" : saved.smtpSecurity;
  return {
    enabled: saved.enabled,
    provider: saved.provider,
    senderEmail: saved.senderEmail,
    senderName: saved.senderName,
    secret: "",
    smtpHost: saved.smtpHost,
    smtpPort: String(saved.smtpPort > 0 ? saved.smtpPort : SMTP_DEFAULT_PORTS[security]),
    smtpUsername: saved.smtpUsername,
    smtpSecurity: security,
  };
}

/** normalizeSmtpHost restates the control plane's normalisation: trimmed and lower-cased. / normalizeSmtpHost 复述控制面的规范化：去空白并转小写。 */
export function normalizeSmtpHost(raw: string): string {
  return raw.trim().toLowerCase();
}

/** needsSecret reports whether the draft sends a secret at all: always for Brevo, for SMTP only with a username. / needsSecret 报告草稿是否需要密钥：Brevo 总是需要，SMTP 只在有登录名时需要。 */
export function needsSecret(draft: EmailDraft): boolean {
  return draft.provider === "brevo" || draft.smtpUsername.trim() !== "";
}

/**
 * secretKept reports whether a save may leave the secret blank and keep the
 * saved one: one is saved and it would go to the same place.
 *
 * secretKept 报告保存时能否把密钥留空、保留已保存的值：已有保存的密钥，且它仍发往同一处。
 */
export function secretKept(draft: EmailDraft, saved: EmailSettings | null): boolean {
  if (!saved || !saved.hasSecret || saved.provider !== draft.provider) return false;
  return draft.provider === "brevo" ||
    (normalizeSmtpHost(draft.smtpHost) === saved.smtpHost && draft.smtpUsername.trim() === saved.smtpUsername);
}

/**
 * isEmailAddress is a shape check of one bare address; the control plane
 * parses it properly.
 *
 * isEmailAddress 只检查单个裸地址的形状；控制面会做完整解析。
 */
export function isEmailAddress(raw: string): boolean {
  const value = raw.trim();
  return value.length <= MAX_EMAIL_LENGTH && /^[^\s@<>()[\]\\,;:"]+@[^\s@<>()[\]\\,;:"]+\.[^\s@<>()[\]\\,;:".]+$/.test(value);
}

function bytes(value: string): number {
  return new TextEncoder().encode(value).length;
}

function hasControl(value: string): boolean {
  return /\p{Cc}/u.test(value);
}

function validSmtpHost(host: string): boolean {
  if (host === "" || bytes(host) > MAX_SMTP_HOST_BYTES) return false;
  if (/^(\d{1,3})(\.\d{1,3}){3}$/.test(host) && host.split(".").every((part) => Number(part) <= 255)) return true;
  if (host.includes(":")) return /^[0-9a-f:.]+$/.test(host);
  return host.split(".").every((label) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label));
}

/** EmailProblem names why a draft cannot be sent; field names match the control plane's. / EmailProblem 说明草稿为何不能发送；字段名与控制面一致。 */
export type EmailProblem = "sender_email" | "sender_name" | "smtp_host" | "smtp_port" | "smtp_security" | "smtp_username" | "secret" | "secret_required";

/**
 * checkEmailDraft returns the first problem with draft, or null. The control
 * plane checks again.
 *
 * checkEmailDraft 返回草稿的第一个问题，没有时返回 null。控制面会再检查一次。
 */
export function checkEmailDraft(draft: EmailDraft, saved: EmailSettings | null): EmailProblem | null {
  if (!isEmailAddress(draft.senderEmail)) return "sender_email";
  const name = draft.senderName.trim();
  if (Array.from(name).length > MAX_EMAIL_SENDER_NAME || hasControl(name)) return "sender_name";
  if (draft.provider === "smtp") {
    if (!validSmtpHost(normalizeSmtpHost(draft.smtpHost))) return "smtp_host";
    const port = draft.smtpPort.trim();
    if (!/^[0-9]{1,5}$/.test(port) || Number(port) < 1 || Number(port) > 65535) return "smtp_port";
    if (!(SMTP_SECURITIES as readonly string[]).includes(draft.smtpSecurity)) return "smtp_security";
    const username = draft.smtpUsername.trim();
    if (bytes(username) > MAX_SMTP_USERNAME_BYTES || hasControl(username)) return "smtp_username";
    // A password is never sent in the clear. / 密码绝不以明文发送。
    if (username !== "" && draft.smtpSecurity === "none") return "smtp_security";
  }
  if (!needsSecret(draft)) return null;
  const secret = draft.secret.trim();
  if (secret === "") return secretKept(draft, saved) ? null : "secret_required";
  if (bytes(secret) > MAX_EMAIL_SECRET_BYTES) return "secret";
  if (draft.provider === "brevo" ? !/^[\x21-\x7e]+$/.test(secret) : hasControl(secret)) return "secret";
  return null;
}

/**
 * buildEmailPutBody builds the PUT body. A blank secret is left out so the
 * control plane keeps the saved one; an SMTP relay without login sends none.
 * A Brevo body leaves the SMTP fields empty.
 *
 * buildEmailPutBody 构造 PUT 请求体。空密钥被省略，让控制面保留已保存的值；不登录的 SMTP
 * 中继不发送密钥。Brevo 的请求体 SMTP 字段留空。
 */
export function buildEmailPutBody(draft: EmailDraft): Record<string, unknown> {
  const smtp = draft.provider === "smtp";
  const body: Record<string, unknown> = {
    enabled: draft.enabled,
    provider: draft.provider,
    sender_email: draft.senderEmail.trim(),
    sender_name: draft.senderName.trim(),
    smtp_host: smtp ? normalizeSmtpHost(draft.smtpHost) : "",
    smtp_port: smtp ? Number(draft.smtpPort.trim()) : 0,
    smtp_username: smtp ? draft.smtpUsername.trim() : "",
    smtp_security: smtp ? draft.smtpSecurity : "",
  };
  const secret = draft.secret.trim();
  if (needsSecret(draft) && secret !== "") body.secret = secret;
  return body;
}

/** emailSettingsRequest reads the platform's email settings. / emailSettingsRequest 读取平台的邮件设置。 */
export function emailSettingsRequest(): RequestSpec<EmailSettingsState> {
  return { surface: "operator", method: "GET", path: EMAIL_PATH, parse: parseEmailSettingsState };
}

/** putEmailSettingsRequest saves a draft; sent once and never retried. / putEmailSettingsRequest 保存草稿；只发送一次、从不重试。 */
export function putEmailSettingsRequest(draft: EmailDraft): RequestSpec<EmailSettings> {
  return { surface: "operator", method: "PUT", path: EMAIL_PATH, body: buildEmailPutBody(draft), parse: parseEmailSettings };
}

/** deleteEmailSettingsRequest removes the saved settings. / deleteEmailSettingsRequest 删除已保存的设置。 */
export function deleteEmailSettingsRequest(): RequestSpec<null> {
  return { surface: "operator", method: "DELETE", path: EMAIL_PATH, parse: () => null };
}

/** testEmailRequest sends one test message with the saved settings; sent once. / testEmailRequest 用已保存的设置发送一封测试邮件；只发送一次。 */
export function testEmailRequest(to: string): RequestSpec<null> {
  return { surface: "operator", method: "POST", path: EMAIL_TEST_PATH, body: { to: to.trim() }, parse: () => null, timeoutMs: TEST_SEND_TIMEOUT_MS };
}

const CODES = ["invalid_email_settings", "secret_required"] as const;
const FIELDS = ["provider", "sender_email", "sender_name", "smtp_host", "smtp_port", "smtp_security", "smtp_username", "secret"] as const;

/**
 * sanitizeEmailError extracts the machine-readable part of a refused save:
 * the code and, as `reason`, the offending field. Anything outside the
 * documented values is dropped, and the upstream `error` text is never passed
 * on.
 *
 * sanitizeEmailError 从被拒的保存里取出机器可读的部分：code，以及作为 `reason` 的出错字段。
 * 文档之外的取值一律丢弃，上游的 `error` 文本从不转交。
 */
export function sanitizeEmailError(body: string): { code: string; reason?: string } | null {
  let value: unknown;
  try { value = JSON.parse(body); } catch { return null; }
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const { code, field } = value as Record<string, unknown>;
  if (!(CODES as readonly unknown[]).includes(code)) return null;
  return (FIELDS as readonly unknown[]).includes(field) ? { code: code as string, reason: field as string } : { code: code as string };
}

/** EMAIL_PROBLEM_MESSAGE is the copy for each problem. / EMAIL_PROBLEM_MESSAGE 是每种问题的文案。 */
export const EMAIL_PROBLEM_MESSAGE: Record<EmailProblem | "provider", MessageKey> = {
  provider: "operator.emailProblemProvider",
  sender_email: "operator.emailProblemSenderEmail",
  sender_name: "operator.emailProblemSenderName",
  smtp_host: "operator.emailProblemSmtpHost",
  smtp_port: "operator.emailProblemSmtpPort",
  smtp_security: "operator.emailProblemSmtpSecurity",
  smtp_username: "operator.emailProblemSmtpUsername",
  secret: "operator.emailProblemSecret",
  secret_required: "operator.emailProblemSecretRequired",
};

/**
 * emailSaveErrorMessage maps a refused save to fixed copy, or null when the
 * generic copy for the failure's kind should be used.
 *
 * emailSaveErrorMessage 把被拒的保存映射到固定文案；需要改用该失败类型的通用文案时返回 null。
 */
export function emailSaveErrorMessage(error: unknown): MessageKey | null {
  if (!(error instanceof ApiError) || error.status !== 400) return null;
  if (error.code === "secret_required") return EMAIL_PROBLEM_MESSAGE.secret_required;
  if (error.code !== "invalid_email_settings") return null;
  return (FIELDS as readonly string[]).includes(error.reason)
    ? EMAIL_PROBLEM_MESSAGE[error.reason as (typeof FIELDS)[number]]
    : "operator.emailProblemInvalid";
}

/**
 * emailTestErrorMessage maps a failed test send to fixed copy: a bad
 * address, nothing saved, or the provider refusing or being unreachable.
 *
 * emailTestErrorMessage 把失败的测试发送映射到固定文案：地址不合法、尚未保存，或服务商拒绝
 * 或无法连接。
 */
export function emailTestErrorMessage(error: unknown): MessageKey | null {
  if (!(error instanceof ApiError)) return null;
  switch (error.status) {
    case 400: return "operator.emailTestBadAddress";
    case 404: return "operator.emailTestNothingSaved";
    case 503: return "operator.emailTestRefused";
    default: return null;
  }
}
