import { signupEmailVerificationFrom } from "@/lib/console/signup";
import { callControlPlane } from "@/lib/server/control-plane";

/**
 * signupEmailVerification asks the control plane whether sign-up currently
 * requires a mailed code. The answer follows the operator's email settings
 * (/operator/email), so it is asked per request rather than configured here.
 * null means the control plane could not be asked or gave no usable answer.
 *
 * signupEmailVerification 询问控制面注册当前是否需要邮件验证码。答案随运维的邮件设置
 * （/operator/email）变化，因此每次请求时询问，而不是在这里配置。null 表示无法询问控制面或
 * 没有得到可用的回答。
 */
export async function signupEmailVerification(): Promise<boolean | null> {
  const result = await callControlPlane({ method: "GET", path: "/admin/v1/auth/signup/options" });
  if (result.kind !== "response") return null;
  return signupEmailVerificationFrom(result.status, result.text);
}
