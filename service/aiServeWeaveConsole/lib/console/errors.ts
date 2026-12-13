import { coreTranslator } from "../i18n/core.ts";
import { DEFAULT_LOCALE, type Locale } from "../i18n/locale.ts";
import type { MessageKey } from "../i18n/messages.ts";
/**
 * ApiErrorKind is the classification every Console request failure collapses
 * into. The set is closed on purpose: the UI decides what to show from the
 * kind alone, so a new upstream message can never become new copy on screen.
 *
 * ApiErrorKind 是 Console 每一次请求失败最终归入的分类。这个集合是刻意封闭的：
 * 界面只根据 kind 决定展示什么，因此上游新增的报错文本永远不会变成屏幕上的新文案。
 */
export type ApiErrorKind =
  | "insufficient_credit"
  | "account_unavailable"
  | "account_checkout_disabled"
  | "presale_unavailable"
  | "alipay_purchase_unavailable"
  | "presale_assign_unavailable"
  | "refund_unavailable"
  | "payment_unavailable"
  | "invalid_credentials"
  | "unauthorized"
  | "forbidden"
  | "not_found"
  | "conflict"
  | "invalid"
  | "server"
  | "network"
  | "timeout"
  | "canceled"
  | "contract"
  | "email_taken"
  | "rate_limited"
  | "signup_disabled"
  | "captcha_failed"
  | "invalid_verification_code"
  | "email_verification_disabled";

/**
 * MESSAGE_KEYS identifies the fixed copy shown for each kind. Upstream error text is never
 * rendered: it is written for operators, may name internals, and the repository
 * treats leaking it as a defect rather than a wording problem.
 *
 * MESSAGE_KEYS 标识每个 kind 对应的固定文案。上游的错误文本一律不渲染：那是写给运维看的，
 * 可能点出内部实现，而本仓库把泄漏它当作缺陷而非措辞问题。
 */
const MESSAGE_KEYS: Record<ApiErrorKind, MessageKey> = {
  insufficient_credit: "tenant.accountInsufficientCredit",
  account_unavailable: "tenant.accountUnavailable",
  account_checkout_disabled: "tenant.accountCheckoutDisabled",
  presale_unavailable: "tenant.presaleUnavailable",
  alipay_purchase_unavailable: "tenant.alipayPurchaseUnavailable",
  presale_assign_unavailable: "tenant.presaleAssignUnavailable",
  refund_unavailable: "tenant.refundUnavailable",
  payment_unavailable: "tenant.billingPaymentUnavailable",
  invalid_credentials: "common.incorrectEmailOrPasswordCheckThemAndTry",
  unauthorized: "common.yourSignInSessionHasExpiredSignIn",
  forbidden: "common.yourCurrentRoleDoesNotHavePermissionTo",
  not_found: "common.theTargetDoesNotExistOrDoesNot",
  conflict: "common.aRecordWithThisNameOrIdentifierAlready",
  invalid: "tenant.theSubmittedDataDoesNotMeetTheRequirements",
  server: "common.theServerCouldNotProcessTheRequestPlease",
  network: "tenant.unableToConnectToTheServerCheckYour",
  timeout: "common.theRequestTimedOutPleaseTryAgainLater",
  canceled: "common.theRequestWasCanceled",
  contract: "common.theServerReturnedAnUnrecognizedDataFormat",
  email_taken: "common.thisEmailAddressIsAlreadyRegisteredSignIn",
  rate_limited: "common.tooManyRegistrationRequestsPleaseTryAgainLater",
  signup_disabled: "common.selfRegistrationIsDisabledForThisDeploymentContact",
  captcha_failed: "common.captchaFailed",
  invalid_verification_code: "common.invalidVerificationCode",
  email_verification_disabled: "common.emailVerificationDisabled",
};

/**
 * ApiError is the only error type the Console request layer throws. It carries
 * the kind and, when a response was actually received, its status code.
 *
 * ApiError 是 Console 请求层唯一抛出的错误类型。它携带 kind，以及在确实收到响应时
 * 携带该响应的状态码。
 */
export class ApiError extends Error {
  readonly kind: ApiErrorKind;
  /**
   * status is the HTTP status, or 0 when the failure happened before a
   * response existed — a dropped connection, a timeout, an abort.
   *
   * status 是 HTTP 状态码；在响应尚不存在时失败（连接中断、超时、取消）则为 0。
   */
  readonly status: number;
  /**
   * code and reason are the machine-readable parts of a 400 (or 503) answer,
   * set only where the Console server forwards them after checking them
   * against a fixed vocabulary (the tenant storage and Ark endpoints). They
   * are empty otherwise, and upstream error text is never carried.
   *
   * code 与 reason 是 400（或 503）响应里机器可读的部分，只在 Console 服务端对照固定词汇
   * 校验后才会转交（租户对象存储与火山方舟端点）。其余情况为空，上游的错误文本从不携带。
   */
  readonly code: string;
  readonly reason: string;

  constructor(kind: ApiErrorKind, status = 0, detail: { code?: string; reason?: string } = {}) {
    super(coreTranslator()(MESSAGE_KEYS[kind]));
    this.name = "ApiError";
    this.kind = kind;
    this.status = status;
    this.code = detail.code ?? "";
    this.reason = detail.reason ?? "";
  }
}

/**
 * kindForStatus maps an HTTP status onto a kind. Anything unrecognized becomes
 * "server": an unexpected status is a server-side problem the user cannot act
 * on, and guessing a friendlier kind would tell them something untrue.
 *
 * kindForStatus 把 HTTP 状态码映射成 kind。无法识别的一律归为 "server"：意外的状态码
 * 是用户无法处置的服务端问题，猜一个更友好的 kind 只会告诉他们不实的信息。
 */
export function kindForStatus(status: number): ApiErrorKind {
  switch (status) {
    case 400:
      return "invalid";
    case 402:
      return "insufficient_credit";
    case 401:
      return "unauthorized";
    case 403:
      return "forbidden";
    case 404:
      return "not_found";
    case 409:
      return "conflict";
    case 428:
      // Only the sign-in and sign-up routes answer 428: the human check failed.
      // 只有登录与注册路由会回答 428：人机验证未通过。
      return "captcha_failed";
    default:
      return "server";
  }
}

/**
 * isRetryable reports whether a read may be attempted again. A write is never
 * retried on this signal alone — see requestJson in api-client.
 *
 * isRetryable 报告一次读取是否可以再试。仅凭这个信号绝不重试写请求
 * —— 见 api-client 中的 requestJson。
 */
export function isRetryable(kind: ApiErrorKind): boolean {
  return kind === "network" || kind === "timeout" || kind === "server";
}

/**
 * describe returns the message to show for any thrown value. A value that is
 * not an ApiError gets the generic server copy rather than its own text: a
 * stack trace or a bundler error string is not something to put on screen.
 *
 * describe 返回任意被抛出的值所对应的展示文案。非 ApiError 的值得到的是通用的服务端
 * 文案，而不是它自己的文本：调用栈或打包器的错误字符串不该出现在屏幕上。
 */
export function describe(error: unknown, locale: Locale = DEFAULT_LOCALE): string {
  return coreTranslator(locale)(MESSAGE_KEYS[error instanceof ApiError ? error.kind : "server"]);
}
