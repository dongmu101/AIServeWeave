import { MessageError } from "../i18n/problem.ts";
import { coreTranslator } from "../i18n/core.ts";
import { DEFAULT_LOCALE, type Locale } from "../i18n/locale.ts";
import type { ApiErrorKind } from "./errors.ts";

/**
 * This module holds the pure parts of self-service sign-up: the request shape
 * the Console's /api/signup route accepts, and how each answer on either side
 * of it becomes a status or an error kind. The control plane decides whether
 * a sign-up is valid; the checks here exist so a person sees a specific reason
 * before a round trip, not to replace that decision.
 *
 * 本模块承载自助注册中的纯逻辑部分：Console 的 /api/signup 路由接受的请求形状，以及
 * 它两侧的每种回答如何变成状态码或错误分类。注册是否有效由控制面决定；这里的检查是为了
 * 让人在一次往返之前就看到具体原因，而不是取代那个决定。
 */

/**
 * MIN_SIGNUP_PASSWORD_LENGTH mirrors the control plane's
 * logic.MinSignupPasswordLength, counted in characters (code points) the way
 * Go's utf8.RuneCountInString counts them. If the two drift apart, the
 * control plane's answer wins and the form shows the generic invalid message.
 *
 * MIN_SIGNUP_PASSWORD_LENGTH 与控制面的 logic.MinSignupPasswordLength 保持一致，
 * 按字符（码点）计数，与 Go 的 utf8.RuneCountInString 相同。两者若不一致，以控制面
 * 的回答为准，表单显示通用的「不符合要求」文案。
 */
export const MIN_SIGNUP_PASSWORD_LENGTH = 8;

/**
 * MAX_TENANT_NAME_LENGTH mirrors the control plane's tenant name column.
 *
 * MAX_TENANT_NAME_LENGTH 与控制面租户名列宽一致。
 */
export const MAX_TENANT_NAME_LENGTH = 128;

/**
 * SignupCredentials is the body the Console's sign-up route accepts.
 *
 * SignupCredentials 是 Console 注册路由接受的请求体。
 */
export interface SignupCredentials {
  tenantName: string;
  email: string;
  password: string;
  /** captcha is the ALTCHA widget's payload, present when the human check is on.
   * captcha 是 ALTCHA 组件的 payload，人机验证开启时携带。 */
  captcha?: string;
  /** verificationCode is the code mailed to email, present when the
   * deployment verifies sign-up email.
   * verificationCode 是发到 email 的验证码，部署开启注册邮箱验证时携带。 */
  verificationCode?: string;
}

/**
 * VERIFICATION_CODE_LENGTH mirrors the control plane's signupcode.CodeLength.
 *
 * VERIFICATION_CODE_LENGTH 与控制面的 signupcode.CodeLength 保持一致。
 */
export const VERIFICATION_CODE_LENGTH = 6;

/**
 * RESEND_COOLDOWN_SECONDS mirrors the control plane's signupcode.Cooldown.
 * The control plane enforces it; the form only counts it down.
 *
 * RESEND_COOLDOWN_SECONDS 与控制面的 signupcode.Cooldown 保持一致。由控制面强制执行，
 * 表单只负责倒计时。
 */
export const RESEND_COOLDOWN_SECONDS = 60;

/** isVerificationCode reports whether code is six ASCII digits.
 * isVerificationCode 报告 code 是否为 6 位 ASCII 数字。 */
export function isVerificationCode(code: string): boolean {
  return /^[0-9]{6}$/.test(code);
}

/**
 * parseSignupBody validates the sign-up body's shape: three strings, none of
 * the identifying ones empty, and an optional string captcha. Anything else
 * is null.
 *
 * parseSignupBody 校验注册请求体的形状：三个字符串，其中用于标识的两个不能为空，外加
 * 一个可选的字符串 captcha。其余情况一律返回 null。
 */
export function parseSignupBody(raw: string): SignupCredentials | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return null;
  }
  const { tenantName, email, password, captcha, verificationCode } = parsed as Record<string, unknown>;
  if (
    typeof tenantName !== "string" ||
    typeof email !== "string" ||
    typeof password !== "string"
  ) {
    return null;
  }
  if (captcha !== undefined && typeof captcha !== "string") {
    return null;
  }
  if (verificationCode !== undefined && typeof verificationCode !== "string") {
    return null;
  }
  if (tenantName.trim() === "" || email.trim() === "") {
    return null;
  }
  return {
    tenantName,
    email,
    password,
    ...(captcha === undefined ? {} : { captcha }),
    ...(verificationCode === undefined ? {} : { verificationCode }),
  };
}

/**
 * SignupCodeRequest is the body the Console's /api/signup/code route accepts.
 *
 * SignupCodeRequest 是 Console 的 /api/signup/code 路由接受的请求体。
 */
export interface SignupCodeRequest {
  email: string;
  /** captcha is the ALTCHA widget's payload, present when the human check is on.
   * captcha 是 ALTCHA 组件的 payload，人机验证开启时携带。 */
  captcha?: string;
}

/**
 * parseSignupCodeBody validates the send-code body: a non-empty email and an
 * optional string captcha. Anything else is null.
 *
 * parseSignupCodeBody 校验发码请求体：非空的 email，外加可选的字符串 captcha。其余情况
 * 一律返回 null。
 */
export function parseSignupCodeBody(raw: string): SignupCodeRequest | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return null;
  }
  const { email, captcha } = parsed as Record<string, unknown>;
  if (typeof email !== "string" || email.trim() === "") {
    return null;
  }
  if (captcha !== undefined && typeof captcha !== "string") {
    return null;
  }
  return captcha === undefined ? { email } : { email, captcha };
}

/**
 * SignupForm is what the sign-up page collects, confirmation included.
 *
 * SignupForm 是注册页收集的内容，包括确认密码。
 */
export interface SignupForm extends SignupCredentials {
  confirmPassword: string;
}

/**
 * localSignupProblem returns the first problem the page can name without
 * asking the control plane, or null when the form is worth submitting.
 *
 * localSignupProblem 返回页面无需询问控制面就能指出的第一个问题；表单值得提交时
 * 返回 null。
 */
export function localSignupProblem(form: SignupForm, locale: Locale = DEFAULT_LOCALE, options: SignupProblemOptions = {}): string | null {
  const problem = signupProblem(form, options);
  return problem ? coreTranslator(locale)(problem.key, problem.values) : null;
}

/** SignupProblemOptions says which optional checks apply.
 * SignupProblemOptions 说明适用哪些可选检查。 */
export interface SignupProblemOptions {
  /** emailVerification requires a well-formed verification code.
   * emailVerification 要求格式正确的验证码。 */
  emailVerification?: boolean;
}

/** signupProblem retains a fixed reason so open validation feedback can change language.
 * signupProblem 保留固定原因，使已显示的校验提示可随语言切换。 */
export function signupProblem(form: SignupForm, options: SignupProblemOptions = {}): MessageError | null {
  const name = form.tenantName.trim();
  if (name === "") {
    return new MessageError("common.enterATenantName");
  }
  if ([...name].length > MAX_TENANT_NAME_LENGTH) {
    return new MessageError("common.tenantNameMustNotExceedCharacters", { MAX_TENANT_NAME_LENGTH: MAX_TENANT_NAME_LENGTH });
  }
  if (form.email.trim() === "") {
    return new MessageError("tenant.enterAnEmailAddress");
  }
  if ([...form.password].length < MIN_SIGNUP_PASSWORD_LENGTH) {
    return new MessageError("common.passwordMustContainAtLeastCharacters", { MIN_SIGNUP_PASSWORD_LENGTH: MIN_SIGNUP_PASSWORD_LENGTH });
  }
  if (form.password !== form.confirmPassword) {
    return new MessageError("common.thePasswordsDoNotMatch");
  }
  if (options.emailVerification && !isVerificationCode((form.verificationCode ?? "").trim())) {
    return new MessageError("common.enterTheVerificationCode");
  }
  return null;
}

/**
 * UpstreamSignupDisposition is what the Console route answers for one
 * control plane sign-up status. `proceed` means the tenant exists and the
 * route goes on to sign the new owner in.
 *
 * UpstreamSignupDisposition 是 Console 路由针对控制面某个注册状态码给出的回答。
 * `proceed` 表示租户已创建，路由接着为新 owner 登录。
 */
export type UpstreamSignupDisposition =
  | { proceed: true }
  | { proceed: false; status: number; code: string };

/**
 * upstreamSignupDisposition maps the control plane's sign-up status onto the
 * Console route's own answer. Upstream text is never passed through; only
 * the statuses a person can act on keep their meaning, and everything else is
 * an upstream failure.
 *
 * upstreamSignupDisposition 把控制面的注册状态码映射成 Console 路由自己的回答。上游
 * 文本绝不透传；只有人能据此行动的那几种状态保留原意，其余一律视为上游故障。
 */
export function upstreamSignupDisposition(
  status: number
): UpstreamSignupDisposition {
  switch (status) {
    case 201:
      return { proceed: true };
    case 400:
      return { proceed: false, status: 400, code: "invalid_request" };
    case 404:
      return { proceed: false, status: 404, code: "signup_disabled" };
    case 409:
      return { proceed: false, status: 409, code: "email_taken" };
    case 422:
      return { proceed: false, status: 422, code: "invalid_verification_code" };
    case 429:
      return { proceed: false, status: 429, code: "rate_limited" };
    default:
      return { proceed: false, status: 502, code: "upstream" };
  }
}

/**
 * upstreamSignupCodeDisposition maps the control plane's send-code status
 * onto the Console route's own answer. `sent` means the code was handed to
 * the mail provider.
 *
 * upstreamSignupCodeDisposition 把控制面的发码状态码映射成 Console 路由自己的回答。
 * `sent` 表示验证码已交给邮件服务商。
 */
export function upstreamSignupCodeDisposition(
  status: number
): { sent: true } | { sent: false; status: number; code: string } {
  switch (status) {
    case 204:
      return { sent: true };
    case 400:
      return { sent: false, status: 400, code: "invalid_request" };
    case 404:
      return { sent: false, status: 404, code: "email_verification_disabled" };
    case 409:
      return { sent: false, status: 409, code: "email_taken" };
    case 429:
      return { sent: false, status: 429, code: "rate_limited" };
    default:
      return { sent: false, status: 502, code: "upstream" };
  }
}

/**
 * signupCodeErrorKind maps the Console send-code route's status onto the kind
 * the page shows.
 *
 * signupCodeErrorKind 把 Console 发码路由的状态码映射成页面展示用的分类。
 */
export function signupCodeErrorKind(
  status: number,
  fallback: (status: number) => ApiErrorKind
): ApiErrorKind {
  switch (status) {
    case 404:
      return "email_verification_disabled";
    case 409:
      return "email_taken";
    case 429:
      return "rate_limited";
    default:
      return fallback(status);
  }
}

/**
 * signupErrorKind maps the Console route's status onto the kind the page
 * shows. It differs from kindForStatus only where sign-up gives a status a
 * more specific meaning.
 *
 * signupErrorKind 把 Console 路由的状态码映射成页面展示用的分类。它与 kindForStatus
 * 的区别只在于注册赋予了某些状态码更具体的含义。
 */
export function signupErrorKind(
  status: number,
  fallback: (status: number) => ApiErrorKind
): ApiErrorKind {
  switch (status) {
    case 404:
      return "signup_disabled";
    case 409:
      return "email_taken";
    case 422:
      return "invalid_verification_code";
    case 429:
      return "rate_limited";
    default:
      return fallback(status);
  }
}

/**
 * signupEmailVerificationFrom reads the control plane's answer to
 * GET /admin/v1/auth/signup/options: whether sign-up currently asks for a
 * mailed code. A 404 comes from a control plane older than email
 * verification, which never asks for one. Anything else unexpected is null:
 * the Console cannot tell, and a sign-up must not guess.
 *
 * signupEmailVerificationFrom 读取控制面对 GET /admin/v1/auth/signup/options 的回答：注册
 * 当前是否要求邮件验证码。404 来自早于邮箱验证的控制面，它从不要求验证码。其余意外情况返回
 * null：Console 无从判断，注册也不能猜。
 */
export function signupEmailVerificationFrom(status: number, text: string): boolean | null {
  if (status === 404) return false;
  if (status !== 200) return null;
  let value: unknown;
  try { value = JSON.parse(text); } catch { return null; }
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const flag = (value as Record<string, unknown>).email_verification;
  return typeof flag === "boolean" ? flag : null;
}
