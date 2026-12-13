import assert from "node:assert/strict";
import test from "node:test";
import { kindForStatus } from "./errors.ts";
import {
  isVerificationCode,
  localSignupProblem,
  parseSignupBody,
  parseSignupCodeBody,
  signupCodeErrorKind,
  signupErrorKind,
  upstreamSignupCodeDisposition,
  upstreamSignupDisposition,
} from "./signup.ts";

const valid = { tenantName: "A", email: "synthetic@example.invalid", password: "abcdefgh", confirmPassword: "abcdefgh" };
test("signup validation translates the reason without changing submitted values", () => {
  assert.equal(localSignupProblem({ ...valid, tenantName: "" }, "en-US"), "Enter a tenant name.");
  assert.equal(localSignupProblem({ ...valid, password: "x" }, "en-US"), "Password must contain at least 8 characters.");
  assert.equal(localSignupProblem({ ...valid, confirmPassword: "different" }, "en-US"), "The passwords do not match.");
  assert.equal(localSignupProblem(valid, "ja-JP"), null);
});

test("signup body accepts an optional string captcha and nothing else in its place", () => {
  const base = { tenantName: "A", email: "synthetic@example.invalid", password: "abcdefgh" };
  const cases: Array<[string, unknown, unknown]> = [
    ["without captcha", base, base],
    ["with captcha", { ...base, captcha: "cGF5bG9hZA==" }, { ...base, captcha: "cGF5bG9hZA==" }],
    ["empty captcha is kept for the route to refuse", { ...base, captcha: "" }, { ...base, captcha: "" }],
    ["numeric captcha", { ...base, captcha: 1 }, null],
    ["null captcha", { ...base, captcha: null }, null],
    ["object captcha", { ...base, captcha: {} }, null],
  ];
  for (const [name, body, want] of cases) {
    assert.deepEqual(parseSignupBody(JSON.stringify(body)), want, name);
  }
});

test("a 428 from the sign-up route is a failed human check", () => {
  assert.equal(signupErrorKind(428, kindForStatus), "captcha_failed");
});

test("email verification requires a six-digit code only when on", () => {
  assert.equal(localSignupProblem(valid, "en-US", { emailVerification: true }), "Enter the 6-digit verification code.");
  assert.equal(localSignupProblem({ ...valid, verificationCode: "12345" }, "en-US", { emailVerification: true }), "Enter the 6-digit verification code.");
  assert.equal(localSignupProblem({ ...valid, verificationCode: "12345a" }, "en-US", { emailVerification: true }), "Enter the 6-digit verification code.");
  assert.equal(localSignupProblem({ ...valid, verificationCode: "012345" }, "en-US", { emailVerification: true }), null);
  assert.equal(localSignupProblem(valid, "en-US"), null);
  assert.equal(isVerificationCode("000000"), true);
  assert.equal(isVerificationCode("٠١٢٣٤٥"), false);
});

test("signup body carries an optional string verification code", () => {
  const base = { tenantName: "A", email: "synthetic@example.invalid", password: "abcdefgh" };
  assert.deepEqual(parseSignupBody(JSON.stringify({ ...base, verificationCode: "123456" })), { ...base, verificationCode: "123456" });
  assert.equal(parseSignupBody(JSON.stringify({ ...base, verificationCode: 123456 })), null);
});

test("send-code body needs an email and allows a string captcha", () => {
  assert.deepEqual(parseSignupCodeBody(JSON.stringify({ email: "a@example.invalid" })), { email: "a@example.invalid" });
  assert.deepEqual(parseSignupCodeBody(JSON.stringify({ email: "a@example.invalid", captcha: "x" })), { email: "a@example.invalid", captcha: "x" });
  assert.equal(parseSignupCodeBody(JSON.stringify({ email: " " })), null);
  assert.equal(parseSignupCodeBody(JSON.stringify({ email: "a@example.invalid", captcha: 1 })), null);
  assert.equal(parseSignupCodeBody("[]"), null);
  assert.equal(parseSignupCodeBody("{"), null);
});

test("control plane statuses map onto the Console's verification answers", () => {
  assert.deepEqual(upstreamSignupDisposition(422), { proceed: false, status: 422, code: "invalid_verification_code" });
  assert.equal(signupErrorKind(422, kindForStatus), "invalid_verification_code");
  assert.deepEqual(upstreamSignupCodeDisposition(204), { sent: true });
  assert.deepEqual(upstreamSignupCodeDisposition(404), { sent: false, status: 404, code: "email_verification_disabled" });
  assert.deepEqual(upstreamSignupCodeDisposition(409), { sent: false, status: 409, code: "email_taken" });
  assert.deepEqual(upstreamSignupCodeDisposition(429), { sent: false, status: 429, code: "rate_limited" });
  assert.deepEqual(upstreamSignupCodeDisposition(503), { sent: false, status: 502, code: "upstream" });
  assert.equal(signupCodeErrorKind(404, kindForStatus), "email_verification_disabled");
  assert.equal(signupCodeErrorKind(428, kindForStatus), "captcha_failed");
  assert.equal(signupCodeErrorKind(429, kindForStatus), "rate_limited");
});

test("the sign-up options answer is read strictly", async () => {
  const { signupEmailVerificationFrom } = await import("./signup.ts");
  assert.equal(signupEmailVerificationFrom(200, '{"email_verification":true}'), true);
  assert.equal(signupEmailVerificationFrom(200, '{"email_verification":false}'), false);
  assert.equal(signupEmailVerificationFrom(404, "not found"), false, "an older control plane never asks for a code");
  assert.equal(signupEmailVerificationFrom(200, '{"email_verification":"yes"}'), null);
  assert.equal(signupEmailVerificationFrom(200, "{}"), null);
  assert.equal(signupEmailVerificationFrom(200, "nope"), null);
  assert.equal(signupEmailVerificationFrom(503, '{"email_verification":false}'), null, "an outage is not an answer");
});
