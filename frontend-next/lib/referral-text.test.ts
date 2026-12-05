// Runs with: node --experimental-strip-types --test lib/referral-text.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import { parseAdjustAmount, referralRuleParts, signedAmount } from "./referral-text.ts";

const fmt = (n: number) => `${n} đ`;
const base = { reward_percent: 10, reward_max_vnd: 0, first_order_only: true, window_days: 0, spend_max_percent: 100 };

describe("referralRuleParts", () => {
  it("first order only, no cap, no window", () => {
    assert.deepEqual(
      referralRuleParts(base, fmt).map((p) => p.key),
      ["ref.rule.earnFirst", "ref.rule.spend"],
    );
    assert.deepEqual(referralRuleParts(base, fmt)[0].vars, { percent: 10 });
  });
  it("every order, cap, window and spend share", () => {
    const parts = referralRuleParts({ ...base, first_order_only: false, reward_max_vnd: 50000, window_days: 90, spend_max_percent: 50 }, fmt);
    assert.deepEqual(parts.map((p) => p.key), ["ref.rule.earnEach", "ref.rule.cap", "ref.rule.window", "ref.rule.spendMax"]);
    assert.deepEqual(parts[1].vars, { amount: "50000 đ" });
    assert.deepEqual(parts[2].vars, { days: 90 });
    assert.deepEqual(parts[3].vars, { percent: 50 });
  });
});

describe("signedAmount", () => {
  it("signs", () => {
    assert.equal(signedAmount(4900, fmt), "+4900 đ");
    assert.equal(signedAmount(-4900, fmt), "−4900 đ");
    assert.equal(signedAmount(0, fmt), "0 đ");
  });
});

describe("parseAdjustAmount", () => {
  it("reads signed amounts with separators", () => {
    assert.equal(parseAdjustAmount("12000"), 12000);
    assert.equal(parseAdjustAmount("+12.000"), 12000);
    assert.equal(parseAdjustAmount("-5,000"), -5000);
    assert.equal(parseAdjustAmount("−5 000"), -5000);
  });
  it("refuses zero and junk", () => {
    assert.equal(parseAdjustAmount("0"), null);
    assert.equal(parseAdjustAmount(""), null);
    assert.equal(parseAdjustAmount("12a"), null);
    assert.equal(parseAdjustAmount("1.5e3"), null);
  });
});
