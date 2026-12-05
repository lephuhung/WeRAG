// Runs with: node --experimental-strip-types --test lib/referral-ref.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import {
  REFERRAL_REF_KEY,
  REFERRAL_REF_TTL_MS,
  captureReferralFromSearch,
  clearReferralCode,
  isReferralCode,
  normalizeReferralCode,
  rememberReferralCode,
  storedReferralCode,
  type RefStorage,
} from "./referral-ref.ts";

function memory(): RefStorage & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => void data.set(k, v),
    removeItem: (k) => void data.delete(k),
  };
}

function broken(): RefStorage {
  return {
    getItem: () => {
      throw new Error("blocked");
    },
    setItem: () => {
      throw new Error("blocked");
    },
    removeItem: () => {
      throw new Error("blocked");
    },
  };
}

describe("normalizeReferralCode", () => {
  it("upper-cases and trims", () => {
    assert.equal(normalizeReferralCode("  abcd2345 "), "ABCD2345");
  });
  it("refuses codes outside the alphabet or length", () => {
    assert.equal(normalizeReferralCode("ABC"), "");
    assert.equal(normalizeReferralCode("ABCD0123"), ""); // 0 and 1 are not in the alphabet
    assert.equal(normalizeReferralCode("A".repeat(17)), "");
    assert.equal(normalizeReferralCode("AB-CD234"), "");
    assert.equal(normalizeReferralCode(null), "");
    assert.equal(normalizeReferralCode(undefined), "");
  });
  it("accepts 6 to 16 characters", () => {
    assert.equal(isReferralCode("ABCDEF"), true);
    assert.equal(isReferralCode("A".repeat(16)), true);
  });
});

describe("remember / read the stored code", () => {
  it("round-trips a valid code", () => {
    const s = memory();
    assert.equal(rememberReferralCode(s, "abcd2345", 1000), true);
    assert.equal(storedReferralCode(s, 2000), "ABCD2345");
  });
  it("does not store an invalid code", () => {
    const s = memory();
    assert.equal(rememberReferralCode(s, "x", 1000), false);
    assert.equal(s.data.size, 0);
  });
  it("expires after 30 days and removes the entry", () => {
    const s = memory();
    rememberReferralCode(s, "ABCD2345", 0);
    assert.equal(storedReferralCode(s, REFERRAL_REF_TTL_MS), "ABCD2345");
    assert.equal(storedReferralCode(s, REFERRAL_REF_TTL_MS + 1), "");
    assert.equal(s.data.has(REFERRAL_REF_KEY), false);
  });
  it("drops malformed entries", () => {
    const s = memory();
    s.data.set(REFERRAL_REF_KEY, "{not json");
    assert.equal(storedReferralCode(s), "");
    assert.equal(s.data.has(REFERRAL_REF_KEY), false);
    s.data.set(REFERRAL_REF_KEY, JSON.stringify({ code: "bad!", at: Date.now() }));
    assert.equal(storedReferralCode(s), "");
  });
  it("clears", () => {
    const s = memory();
    rememberReferralCode(s, "ABCD2345");
    clearReferralCode(s);
    assert.equal(storedReferralCode(s), "");
  });
  it("survives a storage that throws or is missing", () => {
    assert.equal(rememberReferralCode(broken(), "ABCD2345"), false);
    assert.equal(storedReferralCode(broken()), "");
    assert.doesNotThrow(() => clearReferralCode(broken()));
    assert.equal(storedReferralCode(null), "");
  });
});

describe("captureReferralFromSearch", () => {
  it("stores ?ref= and returns it", () => {
    const s = memory();
    assert.equal(captureReferralFromSearch("?ref=abcd2345&x=1", s, 5), "ABCD2345");
    assert.equal(storedReferralCode(s, 6), "ABCD2345");
  });
  it("ignores a missing or invalid ref and keeps the stored one", () => {
    const s = memory();
    rememberReferralCode(s, "ABCD2345", 5);
    assert.equal(captureReferralFromSearch("?ref=no", s, 6), "");
    assert.equal(captureReferralFromSearch("", s, 6), "");
    assert.equal(storedReferralCode(s, 7), "ABCD2345");
  });
});
