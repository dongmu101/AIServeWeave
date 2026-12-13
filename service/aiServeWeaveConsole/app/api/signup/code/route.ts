import { isTrustedWrite } from "@/lib/console/request-origin";
import {
  parseSignupCodeBody,
  upstreamSignupCodeDisposition,
} from "@/lib/console/signup";
import { verifyCaptcha } from "@/lib/server/captcha";
import { serverConfig } from "@/lib/server/config";
import { callControlPlane } from "@/lib/server/control-plane";
import { errorResponse, readBoundedText } from "@/lib/server/responses";

/**
 * POST asks the control plane to mail a sign-up verification code. Sending
 * mail is what a stranger could abuse, so the human check, when on, is
 * verified here rather than on the sign-up itself; the mailed code then
 * proves the rest.
 *
 * When the Console does not offer sign-up, the route answers 404 without
 * calling upstream. Whether email verification is on is the control plane's
 * call: it answers 404, passed on as email_verification_disabled, when the
 * operator has not enabled email delivery. Upstream text is never passed
 * through; a 429 keeps the control plane's Retry-After so the form can wait
 * it out.
 *
 * POST 请求控制面发送注册验证码。陌生人可以滥用的是发信，因此人机验证（开启时）在这里校验，
 * 而不是在注册本身；之后由邮件里的验证码证明其余部分。
 *
 * Console 不提供注册时，本路由不调用上游直接回答 404。是否开启邮箱验证由控制面决定：运维
 * 未启用邮件发送时它回答 404，转为 email_verification_disabled。上游文本从不透传；429 保留
 * 控制面的 Retry-After，供表单等待。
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
  const body = parseSignupCodeBody(raw);
  if (!body) {
    return errorResponse(400, "invalid_request");
  }
  if (config.captchaEnabled && !(await verifyCaptcha(body.captcha, config.captchaSecrets))) {
    return errorResponse(428, "captcha_failed");
  }

  const result = await callControlPlane({
    method: "POST",
    path: "/admin/v1/auth/signup/code",
    forwardedFor: request.headers.get("x-forwarded-for"),
    body: JSON.stringify({ email: body.email.trim() }),
  });
  if (result.kind !== "response") {
    return errorResponse(result.kind === "timeout" ? 504 : 502, "upstream");
  }
  const disposition = upstreamSignupCodeDisposition(result.status);
  if (disposition.sent) {
    return new Response(null, { status: 204 });
  }
  const response = errorResponse(disposition.status, disposition.code);
  const retryAfter = result.retryAfter;
  if (disposition.status === 429 && retryAfter && /^[0-9]{1,5}$/.test(retryAfter)) {
    response.headers.set("Retry-After", retryAfter);
  }
  return response;
}
