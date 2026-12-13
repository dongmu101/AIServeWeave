import assert from "node:assert/strict";
import test from "node:test";

import { request } from "./api-client.ts";
import { ApiError, kindForStatus } from "./errors.ts";
import {
  EMAIL_PATH,
  EMAIL_TEST_PATH,
  TEST_SEND_TIMEOUT_MS,
  buildEmailPutBody,
  checkEmailDraft,
  deleteEmailSettingsRequest,
  draftFromSettings,
  emailSaveErrorMessage,
  emailSettingsRequest,
  emailTestErrorMessage,
  isEmailAddress,
  needsSecret,
  parseEmailSettings,
  parseEmailSettingsState,
  putEmailSettingsRequest,
  sanitizeEmailError,
  secretKept,
  testEmailRequest,
  type EmailDraft,
  type EmailSettings,
} from "./email-settings.ts";

const SMTP_WIRE = {
  enabled: true, provider: "smtp", sender_email: "no-reply@example.com", sender_name: "AISW",
  smtp_host: "smtp.example.com", smtp_port: 587, smtp_username: "mailer", smtp_security: "starttls",
  has_secret: true, secret_last4: "", updated_by: "plt_1", updated_at: "2026-12-13T08:00:00Z",
};

const BREVO_WIRE = {
  enabled: false, provider: "brevo", sender_email: "a@example.com", sender_name: "",
  smtp_host: "", smtp_port: 0, smtp_username: "", smtp_security: "",
  has_secret: true, secret_last4: "0001", updated_by: "plt_1", updated_at: "2026-12-13T08:00:00Z",
};

function saved(wire: Record<string, unknown> = SMTP_WIRE): EmailSettings {
  return parseEmailSettings(wire);
}

function draft(patch: Partial<EmailDraft> = {}, from: EmailSettings | null = null): EmailDraft {
  return { ...draftFromSettings(from), ...patch };
}

test("the settings view is parsed, and a malformed one is a contract failure", () => {
  const smtp = saved();
  assert.equal(smtp.provider, "smtp");
  assert.equal(smtp.smtpPort, 587);
  assert.equal(smtp.smtpSecurity, "starttls");
  assert.equal(smtp.hasSecret, true);
  assert.equal(saved(BREVO_WIRE).secretLast4, "0001");

  for (const bad of [
    { ...SMTP_WIRE, provider: "sendgrid" },
    { ...SMTP_WIRE, smtp_security: "ssl" },
    { ...SMTP_WIRE, smtp_port: 70000 },
    { ...SMTP_WIRE, has_secret: "yes" },
    { ...SMTP_WIRE, enabled: undefined },
    { ...SMTP_WIRE, updated_at: "yesterday" },
    { ...SMTP_WIRE, secret_last4: "a-very-long-tail" },
  ]) {
    assert.throws(() => parseEmailSettings(bad), (e: unknown) => e instanceof ApiError && e.kind === "contract", JSON.stringify(bad));
  }
});

test("the GET answer distinguishes unavailable, nothing saved and saved", () => {
  assert.deepEqual(parseEmailSettingsState({ available: false, settings: null }), { available: false, settings: null });
  assert.deepEqual(parseEmailSettingsState({ available: true, settings: null }), { available: true, settings: null });
  assert.equal(parseEmailSettingsState({ available: true, settings: SMTP_WIRE }).settings?.smtpHost, "smtp.example.com");
  assert.throws(() => parseEmailSettingsState({ settings: null }));
});

test("the form starts from the saved settings and never holds the secret", () => {
  const fresh = draftFromSettings(null);
  assert.equal(fresh.provider, "brevo");
  assert.equal(fresh.enabled, true);
  assert.equal(fresh.smtpPort, "587");
  const filled = draftFromSettings(saved());
  assert.equal(filled.secret, "");
  assert.equal(filled.smtpHost, "smtp.example.com");
  assert.equal(filled.smtpUsername, "mailer");
  // A Brevo row has no SMTP security; the form still offers a sensible one.
  assert.equal(draftFromSettings(saved(BREVO_WIRE)).smtpSecurity, "starttls");
});

test("a blank secret is kept only while it would go to the same place", () => {
  const smtp = saved();
  assert.equal(secretKept(draft({}, smtp), smtp), true);
  assert.equal(secretKept(draft({ smtpHost: "  SMTP.Example.com " }, smtp), smtp), true, "the host is normalised before comparing");
  assert.equal(secretKept(draft({ smtpHost: "smtp.other.com" }, smtp), smtp), false);
  assert.equal(secretKept(draft({ smtpUsername: "other" }, smtp), smtp), false);
  assert.equal(secretKept(draft({ provider: "brevo" }, smtp), smtp), false);
  assert.equal(secretKept(draft({}, smtp), null), false);
  assert.equal(secretKept(draft({}, smtp), { ...smtp, hasSecret: false }), false);
  const brevo = saved(BREVO_WIRE);
  assert.equal(secretKept(draft({ senderEmail: "b@example.com" }, brevo), brevo), true);
});

test("an SMTP relay without login needs no secret; Brevo always does", () => {
  assert.equal(needsSecret(draft({ provider: "brevo" })), true);
  assert.equal(needsSecret(draft({ provider: "smtp", smtpUsername: "" })), false);
  assert.equal(needsSecret(draft({ provider: "smtp", smtpUsername: "u" })), true);
});

test("drafts are checked field by field, mirroring the control plane", () => {
  const smtp = saved();
  const ok = draft({}, smtp);
  assert.equal(checkEmailDraft(ok, smtp), null);
  assert.equal(checkEmailDraft(draft({ senderEmail: "nope" }, smtp), smtp), "sender_email");
  assert.equal(checkEmailDraft(draft({ senderEmail: "A <a@example.com>" }, smtp), smtp), "sender_email");
  assert.equal(checkEmailDraft(draft({ senderName: "x".repeat(129) }, smtp), smtp), "sender_name");
  assert.equal(checkEmailDraft(draft({ senderName: "a\nb" }, smtp), smtp), "sender_name");
  for (const host of ["", "smtp://mail.example.com", "mail.example.com:587", "bad host", "-x.example.com", "a..b"]) {
    assert.equal(checkEmailDraft(draft({ smtpHost: host, secret: "pw" }, smtp), smtp), "smtp_host", host);
  }
  for (const host of ["10.0.0.5", "::1", "mail-1.example.com", "localhost"]) {
    assert.equal(checkEmailDraft(draft({ smtpHost: host, secret: "pw" }, smtp), smtp), null, host);
  }
  for (const port of ["", "0", "65536", "25a", "-1"]) {
    assert.equal(checkEmailDraft(draft({ smtpPort: port }, smtp), smtp), "smtp_port", port);
  }
  assert.equal(checkEmailDraft(draft({ smtpSecurity: "none" }, smtp), smtp), "smtp_security", "a password is never sent in the clear");
  assert.equal(checkEmailDraft(draft({ smtpSecurity: "none", smtpUsername: "" }, smtp), smtp), null, "a relay without login may be unencrypted");
  assert.equal(checkEmailDraft(draft({ smtpUsername: "u".repeat(256), secret: "pw" }, smtp), smtp), "smtp_username");
});

test("the secret is required, or checked, where it is used", () => {
  assert.equal(checkEmailDraft(draft({ senderEmail: "a@example.com" }), null), "secret_required", "a first Brevo save needs a key");
  assert.equal(checkEmailDraft(draft({ senderEmail: "a@example.com", secret: "xkeysib-1" }), null), null);
  assert.equal(checkEmailDraft(draft({ senderEmail: "a@example.com", secret: "key with space" }), null), "secret", "a Brevo key is printable ASCII");
  assert.equal(checkEmailDraft(draft({ senderEmail: "a@example.com", secret: "k".repeat(513) }), null), "secret");
  const smtp = saved();
  assert.equal(checkEmailDraft(draft({ smtpHost: "smtp.other.com" }, smtp), smtp), "secret_required", "a new host needs the password again");
  assert.equal(checkEmailDraft(draft({ smtpHost: "smtp.other.com", secret: "pässwörd with space" }, smtp), smtp), null, "an SMTP password may be any text");
  assert.equal(checkEmailDraft(draft({ secret: "a\u0000b" }, smtp), smtp), "secret");
});

test("the PUT body leaves out a blank secret and the SMTP fields for Brevo", () => {
  const smtp = saved();
  assert.deepEqual(buildEmailPutBody(draft({ smtpHost: " SMTP.Example.com ", senderEmail: " no-reply@example.com " }, smtp)), {
    enabled: true, provider: "smtp", sender_email: "no-reply@example.com", sender_name: "AISW",
    smtp_host: "smtp.example.com", smtp_port: 587, smtp_username: "mailer", smtp_security: "starttls",
  });
  assert.equal(buildEmailPutBody(draft({ secret: " pw " }, smtp)).secret, "pw");
  assert.equal("secret" in buildEmailPutBody(draft({ smtpUsername: "", secret: "pw" }, smtp)), false, "a relay without login sends none");
  assert.deepEqual(buildEmailPutBody(draft({ provider: "brevo", senderEmail: "a@example.com", secret: "xkeysib-1", smtpHost: "ignored" })), {
    enabled: true, provider: "brevo", sender_email: "a@example.com", sender_name: "AIServeWeave",
    smtp_host: "", smtp_port: 0, smtp_username: "", smtp_security: "", secret: "xkeysib-1",
  });
});

test("requests name the operator surface; writes are sent once", async () => {
  assert.deepEqual({ ...emailSettingsRequest(), parse: undefined }, { surface: "operator", method: "GET", path: EMAIL_PATH, parse: undefined });
  assert.equal(putEmailSettingsRequest(draft()).method, "PUT");
  assert.equal(deleteEmailSettingsRequest().method, "DELETE");
  const test = testEmailRequest(" to@example.com ");
  assert.equal(test.path, EMAIL_TEST_PATH);
  assert.deepEqual(test.body, { to: "to@example.com" });
  assert.equal(test.timeoutMs, TEST_SEND_TIMEOUT_MS);

  let calls = 0;
  const fetchImpl = (async () => {
    calls += 1;
    return new Response(JSON.stringify({ error: "upstream_error", code: "secret_required", reason: "secret" }), { status: 400, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await assert.rejects(
    request(putEmailSettingsRequest(draft({ senderEmail: "a@example.com" })), { fetchImpl, sleep: async () => {} }),
    (error: unknown) => error instanceof ApiError && error.status === 400 && error.code === "secret_required",
  );
  assert.equal(calls, 1, "a write is never retried");
});

test("a refused save passes on only the documented code and field", () => {
  assert.deepEqual(sanitizeEmailError(JSON.stringify({ error: "the email settings were not saved", code: "invalid_email_settings", field: "smtp_host" })), { code: "invalid_email_settings", reason: "smtp_host" });
  assert.deepEqual(sanitizeEmailError(JSON.stringify({ code: "secret_required", field: "secret" })), { code: "secret_required", reason: "secret" });
  assert.deepEqual(sanitizeEmailError(JSON.stringify({ code: "invalid_email_settings", field: "<script>" })), { code: "invalid_email_settings" });
  assert.equal(sanitizeEmailError(JSON.stringify({ code: "something_else" })), null);
  assert.equal(sanitizeEmailError("not json"), null);
  assert.equal(sanitizeEmailError("[]"), null);
});

test("failures map to fixed copy", () => {
  assert.equal(emailSaveErrorMessage(new ApiError(kindForStatus(400), 400, { code: "invalid_email_settings", reason: "smtp_port" })), "operator.emailProblemSmtpPort");
  assert.equal(emailSaveErrorMessage(new ApiError(kindForStatus(400), 400, { code: "invalid_email_settings" })), "operator.emailProblemInvalid");
  assert.equal(emailSaveErrorMessage(new ApiError(kindForStatus(400), 400, { code: "secret_required" })), "operator.emailProblemSecretRequired");
  assert.equal(emailSaveErrorMessage(new ApiError(kindForStatus(400), 400)), null);
  assert.equal(emailSaveErrorMessage(new ApiError("server", 503)), null);
  assert.equal(emailTestErrorMessage(new ApiError(kindForStatus(400), 400)), "operator.emailTestBadAddress");
  assert.equal(emailTestErrorMessage(new ApiError(kindForStatus(404), 404)), "operator.emailTestNothingSaved");
  assert.equal(emailTestErrorMessage(new ApiError("server", 503)), "operator.emailTestRefused");
  assert.equal(emailTestErrorMessage(new ApiError("server", 500)), null);
  assert.equal(emailTestErrorMessage(new Error("x")), null);
});

test("addresses are shape-checked", () => {
  assert.equal(isEmailAddress(" a.b+c@example.co.uk "), true);
  for (const bad of ["", "a", "a@", "@example.com", "a@example", "a b@example.com", "A <a@example.com>", "a@example.com, b@example.com", `${"a".repeat(250)}@example.com`]) {
    assert.equal(isEmailAddress(bad), false, bad);
  }
});
