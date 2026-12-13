import { createHmac } from "node:crypto";

import { deriveSessionKey } from "@/lib/console/session-payload";
import type { CaptchaSecrets } from "@/lib/server/captcha";
import { handoffKey } from "@/lib/console/studio-handoff";

/**
 * This module reads the Console server's configuration. Nothing here is
 * prefixed `NEXT_PUBLIC_`, and nothing here may be imported by a client
 * component: the upstream address and the session key are server facts, and a
 * browser that could read either would make the forwarding entry point
 * pointless.
 *
 * 本模块读取 Console 服务端的配置。这里没有任何 `NEXT_PUBLIC_` 前缀的东西，也不允许
 * 被任何客户端组件引用：上游地址与会话密钥是服务端事实，浏览器若能读到其中任何一个，
 * 转发入口就失去了意义。
 */

/** DEFAULT_CONTROL_PLANE_URL matches the control plane's local default.
 *
 * DEFAULT_CONTROL_PLANE_URL 与控制面的本地默认地址一致。 */
const DEFAULT_CONTROL_PLANE_URL = "http://127.0.0.1:8090";

/** DEFAULT_GATEWAY_URL matches the Gateway's local default (`-addr`).
 *
 * DEFAULT_GATEWAY_URL 与 Gateway 的本地默认地址一致（`-addr`）。 */
const DEFAULT_GATEWAY_URL = "http://127.0.0.1:8080";
const DEFAULT_STUDIO_URL = "https://studio.open7x.com";

/** DEFAULT_TIMEOUT_MS bounds one call to the control plane.
 *
 * DEFAULT_TIMEOUT_MS 限定一次对控制面的调用。 */
const DEFAULT_TIMEOUT_MS = 10_000;

/**
 * ServerConfig is the resolved configuration of one request's server side.
 *
 * ServerConfig 是单次请求服务端一侧解析后的配置。
 */
export interface ServerConfig {
  controlPlaneUrl: string;
  /** gatewayUrl is the Gateway's data-plane base address — the declared
   * exception's upstream. See SessionPayload.gatewayApiKey for why Console
   * ever needs one.
   *
   * gatewayUrl 是 Gateway 数据面的基地址——那个已声明例外所对应的上游。为什么
   * Console 会需要它，见 SessionPayload.gatewayApiKey。 */
  gatewayUrl: string;
  sessionKey: Buffer;
  /** cookieSecure marks the session cookie HTTPS-only. It is on in production
   * and off in development, where the Console is served over plain HTTP.
   *
   * cookieSecure 把会话 cookie 标记为仅 HTTPS。生产开启；开发关闭，因为那时
   * Console 走的是明文 HTTP。 */
  cookieSecure: boolean;
  timeoutMs: number;
  /** signupEnabled shows the self-service sign-up page and its link on the
   * sign-in page. The control plane's sign-up endpoint is always open; this
   * flag only decides what the Console offers.
   *
   * signupEnabled 决定是否提供自助注册页及登录页上的注册入口。控制面的注册接口
   * 始终开放，本开关只决定 Console 展示什么。 */
  signupEnabled: boolean;
  /** signupEmailVerification asks for a mailed code during sign-up. It must
   * match the control plane: on exactly when Email.Brevo is configured there.
   *
   * signupEmailVerification 让注册流程要求邮件验证码。它必须与控制面一致：当且仅当控制面
   * 配置了 Email.Brevo 时开启。 */
  signupEmailVerification: boolean;
  /** captchaEnabled puts ALTCHA's human check on the tenant sign-in and
   * sign-up pages and makes their routes require a verified solution.
   *
   * captchaEnabled 在租户登录页与注册页启用 ALTCHA 人机验证，并要求对应路由校验通过
   * 的解。 */
  captchaEnabled: boolean;
  /** captchaSecrets sign ALTCHA challenges. They are derived from the
   * session secret under their own labels, so they need no configuration of
   * their own and reveal nothing about the session key.
   *
   * captchaSecrets 用于签名 ALTCHA 挑战。它们以独立用途标签从会话密钥派生，因此无需
   * 单独配置，也不泄露会话密钥的任何信息。 */
  captchaSecrets: CaptchaSecrets;
}

/** cached holds the resolved configuration for the life of the process.
 *
 * cached 在进程生命期内保存已解析的配置。 */
let cached: ServerConfig | null = null;

/**
 * serverConfig resolves the configuration, once per process.
 *
 * It is a function rather than a module constant because a build must not
 * require the deployment's secrets: reading the environment at first use means
 * `next build` succeeds on a machine that has none, and a missing secret is
 * reported when a request actually needs it.
 *
 * serverConfig 解析配置，每个进程一次。
 *
 * 它是函数而不是模块常量，因为构建不该要求部署环境的密钥：在首次使用时才读取环境变量，
 * 意味着 `next build` 在一台没有这些密钥的机器上也能成功，而缺失的密钥会在某次请求真正
 * 需要它时被报出。
 */
export function serverConfig(): ServerConfig {
  if (cached) {
    return cached;
  }
  const sessionKey = deriveSessionKey(sessionSecret());
  cached = {
    controlPlaneUrl: controlPlaneUrl(),
    gatewayUrl: gatewayUrl(),
    sessionKey,
    cookieSecure: flag(
      process.env.AISW_CONSOLE_COOKIE_SECURE,
      process.env.NODE_ENV === "production"
    ),
    timeoutMs: positiveInt(
      process.env.AISW_CONSOLE_UPSTREAM_TIMEOUT_MS,
      DEFAULT_TIMEOUT_MS
    ),
    signupEnabled: flag(process.env.AISW_CONSOLE_SIGNUP_ENABLED, false),
    signupEmailVerification: flag(process.env.AISW_CONSOLE_SIGNUP_EMAIL_VERIFICATION, false),
    captchaEnabled: flag(process.env.AISW_CONSOLE_CAPTCHA_ENABLED, false),
    captchaSecrets: {
      signature: subkey(sessionKey, "aisw-console-captcha-signature-v1"),
      keySignature: subkey(sessionKey, "aisw-console-captcha-key-signature-v1"),
    },
  };
  return cached;
}

/** controlPlaneUrl reads the upstream base address and refuses one that is not
 * an absolute HTTP URL — a relative or malformed value would otherwise be
 * discovered as a confusing failure inside a forwarded request.
 *
 * controlPlaneUrl 读取上游基地址，并拒绝不是绝对 HTTP URL 的值 —— 相对或畸形的值否则
 * 会在某次转发请求内部以令人费解的失败形式被发现。 */
function controlPlaneUrl(): string {
  const raw = process.env.AISW_CONSOLE_CONTROL_PLANE_URL?.trim();
  if (!raw) {
    return DEFAULT_CONTROL_PLANE_URL;
  }
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error(
      "AISW_CONSOLE_CONTROL_PLANE_URL must be an absolute URL such as http://127.0.0.1:8090"
    );
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("AISW_CONSOLE_CONTROL_PLANE_URL must use http or https");
  }
  return parsed.origin;
}

/** gatewayUrl reads the Gateway data-plane base address, with the same
 * validation controlPlaneUrl applies. Unlike the control plane, an unset
 * value is not an error at read time: only sessions that actually configure
 * a gatewayApiKey ever reach it, and a deployment that never uses the
 * cancel/artifact exception should not have to set a variable it does not
 * need.
 *
 * gatewayUrl 读取 Gateway 数据面的基地址，校验规则与 controlPlaneUrl 相同。与
 * 控制面不同，未设置在读取时不算错误：只有真的配置了 gatewayApiKey 的会话才会
 * 用到它，而一个从不使用取消/产物这个例外的部署，不该被要求设置一个自己用不上的
 * 变量。 */
function gatewayUrl(): string {
  const raw = process.env.AISW_CONSOLE_GATEWAY_URL?.trim();
  if (!raw) {
    return DEFAULT_GATEWAY_URL;
  }
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error(
      "AISW_CONSOLE_GATEWAY_URL must be an absolute URL such as http://127.0.0.1:8080"
    );
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("AISW_CONSOLE_GATEWAY_URL must use http or https");
  }
  return parsed.origin;
}

/** publicGatewayUrl is the base address the API reference shows tenants in
 * its examples. The Console's own gatewayUrl is often a loopback or cluster
 * address a tenant cannot reach, so AISW_CONSOLE_PUBLIC_GATEWAY_URL names the
 * public one; unset, the reference falls back to gatewayUrl. Unlike the other
 * readers it keeps a path prefix, since a public Gateway may sit behind one.
 * A malformed value is not fatal here — it only decorates documentation — so
 * it falls back too.
 *
 * publicGatewayUrl 是 API 参考文档在示例中向租户展示的基地址。Console 自己的
 * gatewayUrl 往往是租户访问不到的回环或集群地址，因此由
 * AISW_CONSOLE_PUBLIC_GATEWAY_URL 指定公开地址；未设置时退回 gatewayUrl。与其他
 * 读取函数不同，它保留路径前缀，因为公开的 Gateway 可能挂在某个前缀之下。畸形的值在
 * 这里不致命——它只用于装饰文档——同样退回。 */
export function publicGatewayUrl(): string {
  const raw = process.env.AISW_CONSOLE_PUBLIC_GATEWAY_URL?.trim();
  if (raw) {
    try {
      const parsed = new URL(raw);
      if (parsed.protocol === "http:" || parsed.protocol === "https:") {
        return `${parsed.origin}${parsed.pathname.replace(/\/+$/, "")}`;
      }
    } catch {
      // Fall through to the data-plane address. / 退回数据面地址。
    }
  }
  try {
    return gatewayUrl();
  } catch {
    return DEFAULT_GATEWAY_URL;
  }
}

/** studioUrl is the public address of Studio, the separate chat workspace the
 * console header always links to. AISW_CONSOLE_STUDIO_URL overrides the
 * default; unset or malformed, the default is used. Like publicGatewayUrl it
 * keeps a path prefix.
 *
 * studioUrl 是 Studio 的公开地址，控制台顶栏始终链接到这个独立的对话工作台。
 * AISW_CONSOLE_STUDIO_URL 可覆盖默认地址；未设置或格式不对时使用默认地址。与
 * publicGatewayUrl 一样保留路径前缀。 */
export function studioUrl(): string {
  const raw = process.env.AISW_CONSOLE_STUDIO_URL?.trim();
  if (!raw) {
    return DEFAULT_STUDIO_URL;
  }
  try {
    const parsed = new URL(raw);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return `${parsed.origin}${parsed.pathname.replace(/\/+$/, "")}`;
    }
  } catch {
    // Fall through to the default. / 退回默认地址。
  }
  console.warn(`[console] AISW_CONSOLE_STUDIO_URL is not an absolute http(s) URL; the Studio entry uses ${DEFAULT_STUDIO_URL}.`);
  return DEFAULT_STUDIO_URL;
}

/** studioHandoff is what signing into Studio from the Console needs: where
 * Studio receives the ticket and the key that seals it. It needs
 * AISW_STUDIO_HANDOFF_SECRET (shared with Studio); without it, it is null and
 * the entry is a plain link to Studio's sign-in.
 *
 * studioHandoff 是从 Console 登录 Studio 所需的：Studio 接收票据的地址与密封票据的
 * 密钥。须设置 AISW_STUDIO_HANDOFF_SECRET（与 Studio 共用）；否则为 null，入口只是
 * 指向 Studio 登录页的普通链接。 */
export function studioHandoff(): { action: string; key: Buffer } | null {
  const base = studioUrl();
  const secret = process.env.AISW_STUDIO_HANDOFF_SECRET?.trim();
  if (!secret) {
    return null;
  }
  try {
    return { action: `${base}/api/session/handoff`, key: handoffKey(secret) };
  } catch {
    console.warn("[console] AISW_STUDIO_HANDOFF_SECRET is shorter than 32 characters; the Studio entry falls back to Studio's sign-in.");
    return null;
  }
}

/**
 * sessionSecret reads the key material the session cookie is sealed with.
 *
 * In production it is required: without it there is no way to tell a cookie
 * this server issued from one a visitor wrote. In development an ephemeral
 * per-process secret is generated instead, so a fresh clone runs without
 * setup — sessions then end when the dev server restarts, which is the visible
 * cost of not configuring one.
 *
 * sessionSecret 读取密封会话 cookie 所用的密钥材料。
 *
 * 生产环境必须提供：没有它就无从分辨一个 cookie 是本服务签发的还是访客自己写的。开发
 * 环境则改为生成一个进程级的临时密钥，让新克隆的仓库无需配置即可运行——代价是开发服务器
 * 重启后会话即失效，这就是不配置它的那份可见成本。
 */
function sessionSecret(): string {
  const configured = process.env.AISW_CONSOLE_SESSION_SECRET?.trim();
  if (configured) {
    if (configured.length < 32) {
      throw new Error(
        "AISW_CONSOLE_SESSION_SECRET must be at least 32 characters"
      );
    }
    return configured;
  }
  if (process.env.NODE_ENV === "production") {
    throw new Error("AISW_CONSOLE_SESSION_SECRET is required in production");
  }
  console.warn(
    "[console] AISW_CONSOLE_SESSION_SECRET is unset; using an ephemeral development secret. Sessions end when this process restarts."
  );
  return crypto.randomUUID() + crypto.randomUUID();
}

/** subkey derives a purpose-bound hex key from the session key.
 *
 * subkey 从会话密钥派生一把绑定用途的十六进制密钥。 */
function subkey(sessionKey: Buffer, label: string): string {
  return createHmac("sha256", sessionKey).update(label).digest("hex");
}

/** flag reads a boolean environment variable.
 *
 * flag 读取一个布尔类型的环境变量。 */
function flag(raw: string | undefined, fallback: boolean): boolean {
  const value = raw?.trim().toLowerCase();
  if (value === undefined || value === "") {
    return fallback;
  }
  return value === "1" || value === "true" || value === "yes";
}

/** positiveInt reads a positive integer environment variable.
 *
 * positiveInt 读取一个正整数环境变量。 */
function positiveInt(raw: string | undefined, fallback: number): number {
  const value = Number(raw?.trim());
  return Number.isInteger(value) && value > 0 ? value : fallback;
}
