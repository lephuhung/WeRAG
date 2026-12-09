/* Refunds of paid orders (mirrors types/usage_refund.go). The amount is
 * computed by the server pro rata to the tokens used; a SuperAdmin approves,
 * the money is then held until the requester gives payout details in the
 * refund thread and a SuperAdmin marks the transfer made outside the
 * system. Kept apart from lib/api/usage.ts, which the Word add-in copies. */

import { apiGet, apiPost } from "@/lib/api-client";
import type { UsageScopeKind } from "@/lib/api/usage";

export type RefundStatus = "requested" | "awaiting_payout_info" | "paid" | "rejected" | "cancelled";
export const REFUND_STATUSES: RefundStatus[] = ["requested", "awaiting_payout_info", "paid", "rejected", "cancelled"];

export interface RefundBreakdown {
  order_id: string;
  order_code: string;
  plan_name: string;
  /** total_vnd (transferred, after promo codes) + credit_vnd (plan-change
   * credit) + dependents_vnd − kept_vnd. */
  paid_vnd: number;
  total_vnd: number;
  credit_vnd: number;
  /** A renewal paid ahead: what it paid for the current period (stays in use). */
  kept_vnd?: number;
  /** Add-on and seat orders refunded with the plan order. */
  dependents?: { order_id: string; order_code: string; kind: "addon" | "seats"; paid_vnd: number; included_tokens: number }[];
  dependents_vnd?: number;
  limit_tokens: number;
  limit_period: "month" | "day";
  periods: number;
  units: number;
  included_tokens: number;
  used_tokens: number;
  counted_scope: UsageScopeKind;
  counted_scopes?: string[];
  used_ratio: number;
  amount_vnd: number;
  period_starts_at: string;
  period_ends_at: string;
  used_until: string;
  /** end_now: the package is cancelled at approval; rewind: a renewal paid
   * ahead, the package end goes back to rewind_to. */
  end_mode: "end_now" | "rewind";
  subscription_id: string;
  rewind_to?: string;
  /** A VAT invoice was marked issued: an adjustment invoice may be needed. */
  invoice_issued: boolean;
  computed_at: string;
}

export interface RefundMessage {
  id: string;
  refund_id: string;
  author_id: string;
  author_role: "requester" | "admin";
  author_name: string;
  body: string;
  bank_name: string;
  account_no: string;
  account_name: string;
  created_at: string;
}

export interface Refund {
  id: string;
  refund_code: string;
  order_id: string;
  order_code: string;
  scope_type: UsageScopeKind;
  scope_id: string;
  scope_name: string;
  plan_name: string;
  status: RefundStatus;
  requested_by: string;
  by_admin: boolean;
  reason: string;
  /** The estimate while requested; the held amount once approved. */
  amount_vnd: number;
  breakdown: RefundBreakdown;
  decided_at: string | null;
  decision_note: string;
  payout_bank_name: string;
  payout_account_no: string;
  payout_account_name: string;
  payout_info_at: string | null;
  /** Who set the payout details last. */
  payout_set_by_name?: string;
  paid_at: string | null;
  transfer_ref: string;
  transferred_at: string | null;
  paid_note: string;
  cancelled_at: string | null;
  cancel_reason: string;
  created_at: string;
  updated_at: string;
  /** Whole days the amount has been held (awaiting_payout_info). */
  held_days: number;
  messages?: RefundMessage[];
}

export interface RefundQuote {
  eligible: boolean;
  reason?: string;
  message?: string;
  breakdown?: RefundBreakdown;
  open?: Refund;
}

export interface RefundSummary {
  requested: number;
  held: number;
  held_vnd: number;
  oldest_held_at?: string;
  /** Requested, or held with payout details given: the badge count. */
  awaiting_admin: number;
}

export interface RefundMessageInput {
  body: string;
  bank_name?: string;
  account_no?: string;
  account_name?: string;
}

const BILLING = "/api/v1/billing";
const ADMIN = "/api/v1/system/admin/usage";
const enc = encodeURIComponent;

/** Bank, account number and holder are all on file. */
export function payoutComplete(r: Pick<Refund, "payout_bank_name" | "payout_account_no" | "payout_account_name">): boolean {
  return !!(r.payout_bank_name && r.payout_account_no && r.payout_account_name);
}

export function refundOpen(status: RefundStatus): boolean {
  return status === "requested" || status === "awaiting_payout_info";
}

// buyer side

export function listMyRefunds(scope: UsageScopeKind): Promise<Refund[]> {
  return apiGet<{ data?: Refund[] }>(`${BILLING}/refunds?scope=${scope}`).then((r) => r.data ?? []);
}

export function quoteRefund(orderCode: string): Promise<RefundQuote> {
  return apiGet<{ data: RefundQuote }>(`${BILLING}/orders/${enc(orderCode)}/refund-quote`).then((r) => r.data);
}

export function requestRefund(orderCode: string, reason: string): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${BILLING}/orders/${enc(orderCode)}/refund`, { reason }).then((r) => r.data);
}

export function getRefund(id: string, admin = false): Promise<Refund> {
  return apiGet<{ data: Refund }>(`${admin ? ADMIN : BILLING}/refunds/${enc(id)}`).then((r) => r.data);
}

export function postRefundMessage(id: string, input: RefundMessageInput, admin = false): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${admin ? ADMIN : BILLING}/refunds/${enc(id)}/messages`, input).then((r) => r.data);
}

export function cancelRefund(id: string, reason = "", admin = false): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${admin ? ADMIN : BILLING}/refunds/${enc(id)}/cancel`, { reason }).then((r) => r.data);
}

// SuperAdmin side

/** status: one status, "open" (requested + awaiting_payout_info) or "" (all). */
export function listAllRefunds(status: RefundStatus | "open" | "" = ""): Promise<Refund[]> {
  return apiGet<{ data?: Refund[] }>(`${ADMIN}/refunds${status ? `?status=${status}` : ""}`).then((r) => r.data ?? []);
}

export function getRefundSummary(): Promise<RefundSummary> {
  return apiGet<{ data: RefundSummary }>(`${ADMIN}/refunds/summary`).then((r) => r.data);
}

export function approveRefund(id: string): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${ADMIN}/refunds/${enc(id)}/approve`, {}).then((r) => r.data);
}

export function rejectRefund(id: string, reason: string): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${ADMIN}/refunds/${enc(id)}/reject`, { reason }).then((r) => r.data);
}

/** transferredAt: YYYY-MM-DD (Vietnam date). */
export function markRefundPaid(id: string, input: { transfer_ref: string; transferred_at?: string; note?: string }): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${ADMIN}/refunds/${enc(id)}/paid`, input).then((r) => r.data);
}

export function adminQuoteRefund(orderId: string): Promise<RefundQuote> {
  return apiGet<{ data: RefundQuote }>(`${ADMIN}/orders/${enc(orderId)}/refund-quote`).then((r) => r.data);
}

export function adminOpenRefund(orderId: string, reason: string): Promise<Refund> {
  return apiPost<{ data: Refund }>(`${ADMIN}/orders/${enc(orderId)}/refund`, { reason }).then((r) => r.data);
}

/** Window event fired with a fresh RefundSummary, so the console badge follows. */
export const REFUND_SUMMARY_EVENT = "werag:billing-refund-summary";

/** Locale key for a refund refusal's details.reason (null = unknown). */
export function refundErrorKey(reason: string | undefined): string | null {
  switch (reason) {
    case "refund_order_not_paid":
    case "refund_order_kind":
    case "refund_nothing_paid":
    case "refund_package_not_active":
    case "refund_no_token_quota":
    case "refund_later_order":
    case "refund_period_over":
    case "refund_open":
    case "refund_already_refunded":
    case "refund_wrong_state":
    case "refund_reason_required":
    case "refund_transfer_ref_required":
    case "refund_transfer_date_invalid":
    case "refund_account_invalid":
    case "refund_account_incomplete":
    case "refund_message_empty":
    case "refund_legacy_order":
    case "refund_request_limit":
    case "refund_payout_missing":
    case "refund_self_approval":
    case "refund_manual":
      return `refund.err.${reason}`;
  }
  return null;
}
