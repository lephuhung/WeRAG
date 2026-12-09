/* Wording helpers of the referral page, pure (no imports) so node --test
 * runs them: node --experimental-strip-types --test lib/referral-text.test.ts */

export interface ReferralRules {
  reward_percent: number;
  reward_max_vnd: number;
  first_order_only: boolean;
  window_days: number;
  spend_max_percent: number;
}

export type TextPart = { key: string; vars?: Record<string, string | number> };

/** The sentences that explain the reward, as locale keys ("ref.rule.*")
 * with their values; formatVND formats an amount. */
export function referralRuleParts(r: ReferralRules, formatVND: (n: number) => string): TextPart[] {
  const parts: TextPart[] = [];
  const percent = Math.max(0, r.reward_percent);
  parts.push({ key: r.first_order_only ? "ref.rule.earnFirst" : "ref.rule.earnEach", vars: { percent } });
  if (r.reward_max_vnd > 0) parts.push({ key: "ref.rule.cap", vars: { amount: formatVND(r.reward_max_vnd) } });
  if (r.window_days > 0) parts.push({ key: "ref.rule.window", vars: { days: r.window_days } });
  if (r.spend_max_percent > 0 && r.spend_max_percent < 100) parts.push({ key: "ref.rule.spendMax", vars: { percent: r.spend_max_percent } });
  else parts.push({ key: "ref.rule.spend" });
  return parts;
}

/** A ledger amount with its sign: "+4.900 VNĐ", "−4.900 VNĐ". */
export function signedAmount(n: number, formatVND: (n: number) => string): string {
  if (n > 0) return `+${formatVND(n)}`;
  if (n < 0) return `−${formatVND(-n)}`;
  return formatVND(0);
}

/** A typed adjustment ("+12000", "-5.000", "12 000") as a signed whole
 * number of đồng; null when it is not one or is 0. */
export function parseAdjustAmount(raw: string): number | null {
  const s = raw.trim().replace(/[\s.,]/g, "").replace(/^−/, "-");
  if (!/^[+-]?\d+$/.test(s)) return null;
  const n = Number(s);
  if (!Number.isSafeInteger(n) || n === 0) return null;
  return n;
}
