import { test } from "node:test";
import assert from "node:assert/strict";
import {
  activationSentValue,
  emailVerifyBanner,
  parseActivationSent,
  resendWaitSeconds,
  type EmailVerifyBannerInput,
} from "./email-verify-banner.ts";

function input(over: Partial<EmailVerifyBannerInput> = {}): EmailVerifyBannerInput {
  return { pending: true, userId: "u1", email: "an@example.com", justSentTo: null, dismissedFor: null, ...over };
}

test("an unconfirmed address gets the reminder", () => {
  assert.deepEqual(emailVerifyBanner(input()), { kind: "reminder", email: "an@example.com" });
});

test("right after the invite sign-up the wording says the mail was sent", () => {
  assert.deepEqual(emailVerifyBanner(input({ justSentTo: " AN@example.com" })), { kind: "just_sent", email: "an@example.com" });
  // a mail sent to another address (another account in this tab) is not this one's
  assert.equal(emailVerifyBanner(input({ justSentTo: "other@example.com" }))?.kind, "reminder");
});

test("nothing when confirmed, signed out or dismissed for this user", () => {
  assert.equal(emailVerifyBanner(input({ pending: false })), null);
  assert.equal(emailVerifyBanner(input({ userId: null })), null);
  assert.equal(emailVerifyBanner(input({ email: "" })), null);
  assert.equal(emailVerifyBanner(input({ dismissedFor: "u1" })), null);
  assert.notEqual(emailVerifyBanner(input({ dismissedFor: "u2" })), null, "another user's dismissal does not count");
});

test("the just-sent record round-trips and rejects anything else", () => {
  assert.deepEqual(parseActivationSent(activationSentValue(" an@example.com ", 1000)), { email: "an@example.com", at: 1000 });
  assert.equal(parseActivationSent(null), null);
  assert.equal(parseActivationSent("an@example.com"), null, "a bare address (old format) is ignored");
  assert.equal(parseActivationSent(JSON.stringify({ email: "a@b.c" })), null);
});

test("a resend waits out the server's one-minute cooldown", () => {
  assert.equal(resendWaitSeconds(null, 5000), 0);
  assert.equal(resendWaitSeconds(0, 0), 60);
  assert.equal(resendWaitSeconds(0, 59_001), 1);
  assert.equal(resendWaitSeconds(0, 60_000), 0);
});
