import { isTrustedWrite } from "@/lib/console/request-origin";
import {
  isVerificationCode,
  parseSignupBody,
  upstreamSignupDisposition,
} from "@/lib/console/signup";
import { verifyCaptcha } from "@/lib/server/captcha";
import { serverConfig } from "@/lib/server/config";
import { callControlPlane } from "@/lib/server/control-plane";
import { errorResponse, readBoundedText } from "@/lib/server/responses";
import { exchangeCredentials } from "@/lib/server/sign-in";
import { signupEmailVerification } from "@/lib/server/signup-options";

/**
 * POST creates a tenant and its owner through the control plane's public
 * sign-up endpoint, then signs the new owner in with the same credentials so
 * the person lands in the console rather than on a sign-in form. Like the
 * sign-in route, it is not part of the forwarding allowlist: it holds a
 * password and ends in a session cookie, and neither belongs in a generic
 * forwarder.
 *
 * When the Console does not offer sign-up, the route answers 404 without
 * calling upstream, matching the page itself. When the human check is on, a
 * request without a verified ALTCHA solution gets 428 captcha_failed, also
 * without calling upstream.
 *
 * Whether a mailed code is required is asked of the control plane on every
 * sign-up; it follows the operator's email settings. When it is, the body
 * must carry the six-digit code mailed through /api/signup/code, and the
 * human check is not repeated here: it already guarded the send, and the code
 * proves the rest. A missing, wrong or expired code comes back as 422
 * invalid_verification_code. When the control plane cannot say, the route
 * answers 502 rather than guess, since guessing "off" would skip the human
 * check.
 *
 * If the tenant is created but the follow-up sign-in fails, the error from
 * that sign-in is returned. The account exists, and signing in by hand works
 * once whatever failed recovers; retrying the sign-up would only report the
 * email as taken.
 *
 * POST 经控制面的公开注册端点创建一个租户及其 owner，然后用同一组凭据为新 owner 登录，
 * 让人直接进入控制台而不是停在登录表单上。与登录路由一样，它不属于转发白名单：它经手
 * 密码、以会话 cookie 收尾，两者都不该出现在通用转发器里。
 *
 * Console 不提供注册时，本路由不调用上游直接回答 404，与页面本身一致。人机验证开启时，
 * 没有校验通过的 ALTCHA 解的请求得到 428 captcha_failed，同样不调用上游。
 *
 * 是否需要邮件验证码，每次注册时都询问控制面；它随运维的邮件设置变化。需要时，请求体必须
 * 带经 /api/signup/code 发出的 6 位验证码，此处不再重复人机验证：发码时已经校验过，验证码
 * 证明其余部分。验证码缺失、错误或过期时返回 422 invalid_verification_code。控制面无法回答时
 * 返回 502 而不是猜测，因为猜成「关闭」会跳过人机验证。
 *
 * 如果租户已创建而随后的登录失败，返回的是那次登录的错误。账户已经存在，待失败的那一环
 * 恢复后手动登录即可；重试注册只会得到「邮箱已注册」。
 */
export async function POST(request: Request): Promise<Response> {
  const config = serverConfig();
  if (!config.signupEnabled) {
    return errorResponse(404, "signup_disabled");
  }
  const trusted = isTrustedWrite({
    method: request.method,
    origin: request.headers.get("origin"),
    host: request.headers.get("host"),
    secFetchSite: request.headers.get("sec-fetch-site"),
  });
  if (!trusted) {
    return errorResponse(403, "forbidden_origin");
  }

  const raw = await readBoundedText(request);
  if (raw === null) {
    return errorResponse(413, "body_too_large");
  }
  const credentials = parseSignupBody(raw);
  if (!credentials) {
    return errorResponse(400, "invalid_request");
  }
  const emailVerification = await signupEmailVerification();
  if (emailVerification === null) {
    return errorResponse(502, "upstream");
  }
  const verificationCode = credentials.verificationCode?.trim() ?? "";
  if (emailVerification) {
    // Also what a form loaded before verification was turned on sends.
    // 在开启验证之前加载的表单提交时，得到的也是这个回答。
    if (!isVerificationCode(verificationCode)) {
      return errorResponse(422, "invalid_verification_code");
    }
  } else if (config.captchaEnabled && !(await verifyCaptcha(credentials.captcha, config.captchaSecrets))) {
    // Checked before the control plane is called, so a failed check never
    // counts against the deployment's hourly sign-up bound.
    // 在调用控制面之前检查，失败的验证因此不会占用部署的每小时注册上限。
    return errorResponse(428, "captcha_failed");
  }

  const result = await callControlPlane({
    method: "POST",
    path: "/admin/v1/auth/signup",
    // Recorded as the new owner's sign-up address. / 记为新 owner 的注册地址。
    forwardedFor: request.headers.get("x-forwarded-for"),
    body: JSON.stringify({
      tenant_name: credentials.tenantName,
      email: credentials.email,
      password: credentials.password,
      ...(emailVerification ? { verification_code: verificationCode } : {}),
    }),
  });
  if (result.kind !== "response") {
    return errorResponse(result.kind === "timeout" ? 504 : 502, "upstream");
  }
  const disposition = upstreamSignupDisposition(result.status);
  if (!disposition.proceed) {
    return errorResponse(disposition.status, disposition.code);
  }

  return exchangeCredentials({
    email: credentials.email,
    password: credentials.password,
  });
}
