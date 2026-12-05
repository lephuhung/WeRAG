/* Referrals ("Giới thiệu"): every account has a referral code; a person who
 * signs up with it (or enters it later) is "referred", and when they pay an
 * order the referrer's reward balance (số dư thưởng) grows by a share of
 * it. The balance only pays the holder's own orders (use_reward on the
 * quote / order, see lib/api/usage.ts). Kept apart from lib/api/usage.ts,
 * which the Word add-in copies. */

import { apiGet, apiPost } from "@/lib/api-client";

export type ReferralLedgerKind = "earn" | "reversal" | "spend" | "release" | "adjust";
export const REFERRAL_LEDGER_KINDS: ReferralLedgerKind[] = ["earn", "reversal", "spend", "release", "adjust"];

/** Why binding a code is refused (details.reason / bind_blocked_reason). */
export type ReferralBindReason =
  | "referral_disabled"
  | "code_not_found"
  | "own_code"
  | "already_bound"
  | "has_paid_order"
  | "bind_window_passed"
  | "cycle";
export const REFERRAL_BIND_REASONS: ReferralBindReason[] = [
  "referral_disabled",
  "code_not_found",
  "own_code",
  "already_bound",
  "has_paid_order",
  "bind_window_passed",
  "cycle",
];

/** GET /me/referral (also the answer of POST /me/referral/bind). */
export interface MyReferral {
  enabled: boolean;
  code: string;
  reward_percent: number;
  /** Cap per order, 0 = none. */
  reward_max_vnd: number;
  first_order_only: boolean;
  /** Orders paid within N days of the binding earn; 0 = no limit. */
  window_days: number;
  /** Max share of one order payable with the reward balance. */
  spend_max_percent: number;
  balance_vnd: number;
  /** earn + reversal. */
  earned_vnd: number;
  /** −(spend + release). */
  spent_vnd: number;
  referee_count: number;
  paying_referee_count: number;
  /** Who referred this account (masked name), null when nobody. */
  referrer: { name: string; bound_at: string } | null;
  can_bind: boolean;
  bind_blocked_reason: ReferralBindReason | "" | string;
}

export interface ReferralLedgerEntry {
  id: string;
  kind: ReferralLedgerKind;
  /** Signed. */
  amount_vnd: number;
  order_code: string;
  /** Masked for the account itself; the username on SuperAdmin views. */
  referee_name: string;
  base_vnd: number;
  rate_percent: number;
  note: string;
  created_at: string;
}

export interface ReferralReferee {
  /** Masked. */
  name: string;
  joined_at: string;
  has_paid: boolean;
  earned_vnd: number;
}

export interface Paged<T> {
  items: T[];
  total: number;
}

export interface ReferralAdminSummary {
  referrers: number;
  referees: number;
  earned_vnd: number;
  spent_vnd: number;
  outstanding_vnd: number;
}

export interface ReferralAdminRow {
  user_id: string;
  username: string;
  email: string;
  code: string;
  referee_count: number;
  paying_referee_count: number;
  earned_vnd: number;
  spent_vnd: number;
  balance_vnd: number;
}

export interface ReferralAdminList extends Paged<ReferralAdminRow> {
  summary: ReferralAdminSummary;
}

/** system_settings keys of the referral programme (category billing). */
export const REFERRAL_SETTING_KEYS = {
  enabled: "referral.enabled",
  rewardPercent: "referral.reward_percent",
  rewardMaxVND: "referral.reward_max_vnd",
  firstOrderOnly: "referral.first_order_only",
  windowDays: "referral.window_days",
  bindDays: "referral.bind_days",
  spendMaxPercent: "referral.spend_max_percent",
} as const;

/** The settings' defaults (as the backend registry declares them). */
export const REFERRAL_SETTING_DEFAULTS = {
  enabled: false,
  rewardPercent: 10,
  rewardMaxVND: 0,
  firstOrderOnly: true,
  windowDays: 0,
  bindDays: 30,
  spendMaxPercent: 100,
} as const;

/** The settings section of the user's referral page (deep link). */
export const REFERRAL_PAGE_PATH = "/platform/system/workspace/referrals";
export const REFERRAL_PAGE_SIZE = 20;

const ME = "/api/v1/me/referral";
const ADMIN = "/api/v1/system/admin/usage/referrals";
const enc = encodeURIComponent;

function pageQuery(page: number, pageSize: number, extra?: Record<string, string>): string {
  const q = new URLSearchParams({ page: String(page), page_size: String(pageSize), ...(extra ?? {}) });
  return q.toString();
}

function paged<T>(d: Partial<Paged<T>> | undefined): Paged<T> {
  return { items: d?.items ?? [], total: d?.total ?? 0 };
}

/** The share link of a code on this site. */
export function referralLink(origin: string, code: string): string {
  return `${origin.replace(/\/+$/, "")}/register?ref=${enc(code)}`;
}

// public

/** Anonymous, like listPublicPlans: whether a code can be used now (false
 * when unknown or the programme is off). Never throws: false on failure. */
export async function checkReferralCode(code: string, signal?: AbortSignal): Promise<boolean> {
  try {
    const response = await fetch(`/api/v1/public/referral/check?code=${enc(code)}`, { signal, credentials: "omit", cache: "no-store" });
    if (!response.ok) return false;
    const result = await response.json();
    return result?.success === true && result?.data?.valid === true;
  } catch {
    return false;
  }
}

// signed-in person

export function getMyReferral(): Promise<MyReferral> {
  return apiGet<{ data: MyReferral }>(ME).then((r) => r.data);
}

export function listMyReferralLedger(page = 1, pageSize = REFERRAL_PAGE_SIZE): Promise<Paged<ReferralLedgerEntry>> {
  return apiGet<{ data?: Partial<Paged<ReferralLedgerEntry>> }>(`${ME}/ledger?${pageQuery(page, pageSize)}`).then((r) => paged(r.data));
}

export function listMyReferees(page = 1, pageSize = REFERRAL_PAGE_SIZE): Promise<Paged<ReferralReferee>> {
  return apiGet<{ data?: Partial<Paged<ReferralReferee>> }>(`${ME}/referees?${pageQuery(page, pageSize)}`).then((r) => paged(r.data));
}

export function bindReferralCode(code: string): Promise<MyReferral> {
  return apiPost<{ data: MyReferral }>(`${ME}/bind`, { code }).then((r) => r.data);
}

// SuperAdmin

export function listReferralAccounts(q = "", page = 1, pageSize = REFERRAL_PAGE_SIZE): Promise<ReferralAdminList> {
  return apiGet<{ data?: Partial<ReferralAdminList> }>(`${ADMIN}?${pageQuery(page, pageSize, q ? { q } : undefined)}`).then((r) => ({
    ...paged(r.data),
    summary: r.data?.summary ?? { referrers: 0, referees: 0, earned_vnd: 0, spent_vnd: 0, outstanding_vnd: 0 },
  }));
}

export function adminReferralLedger(userId: string, page = 1, pageSize = REFERRAL_PAGE_SIZE): Promise<Paged<ReferralLedgerEntry>> {
  return apiGet<{ data?: Partial<Paged<ReferralLedgerEntry>> }>(`${ADMIN}/${enc(userId)}/ledger?${pageQuery(page, pageSize)}`).then((r) => paged(r.data));
}

/** amountVND: signed, ≠ 0; note required. */
export function adjustReferralBalance(userId: string, amountVND: number, note: string): Promise<{ balance_vnd: number }> {
  return apiPost<{ data: { balance_vnd: number } }>(`${ADMIN}/${enc(userId)}/adjust`, { amount_vnd: amountVND, note }).then((r) => r.data);
}

/** Locale key for a referral refusal's details.reason (null = unknown). */
export function referralErrorKey(reason: string | undefined | null): string | null {
  if (reason && (REFERRAL_BIND_REASONS as string[]).includes(reason)) return `ref.err.${reason}`;
  return null;
}
