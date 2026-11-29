"use client";

/* Pieces of the refund flow shared by the buyer's billing page and the
 * SuperAdmin queue: the computed breakdown (shown wherever an amount is),
 * the status pill, the refund conversation with its payout fields, and the
 * error text of a refusal. */

import { useState } from "react";
import { useT, type LocaleKey } from "@/lib/i18n";
import { ApiError } from "@/lib/api-client";
import { formatPriceVND } from "@/lib/api/usage";
import { formatDate, formatDateTime } from "@/lib/datetime";
import { FieldLabel } from "@/components/settings/field";
import {
  postRefundMessage,
  refundErrorKey,
  refundOpen,
  type Refund,
  type RefundBreakdown,
  type RefundMessageInput,
  type RefundQuote,
  type RefundStatus,
} from "@/lib/api/billing-refund";

export function refundErrorText(e: unknown, t: (k: LocaleKey, v?: Record<string, string | number>) => string, fallback: string): string {
  if (e instanceof ApiError) {
    const reason = (e.payload as { error?: { details?: { reason?: string } } } | undefined)?.error?.details?.reason;
    const key = refundErrorKey(reason);
    if (key) return t(key as LocaleKey);
    if (e.status < 500 && e.message) return e.message;
  }
  return fallback;
}

function tokens(n: number, locale: string): string {
  return Math.max(0, Math.round(n)).toLocaleString(locale === "vi" ? "vi-VN" : "en-US");
}

/** Why a quote cannot be computed, in the reader's language (the server's
 * Vietnamese message only for an unknown reason). */
export function refusalText(q: Pick<RefundQuote, "reason" | "message">, t: (k: LocaleKey) => string): string {
  const key = refundErrorKey(q.reason);
  return key ? t(key as LocaleKey) : q.message || t("refund.notEligible");
}

export function RefundStatusPill({ status }: { status: RefundStatus }) {
  const { t } = useT();
  const tone =
    status === "paid" ? "badge-success" : status === "requested" || status === "awaiting_payout_info" ? "badge-warning" : "badge-neutral";
  return <span className={`badge-pill text-[11px] ${tone}`}>{t(`refund.status.${status}` as LocaleKey)}</span>;
}

/** The computation: paid, tokens included and used, ratio, amount. */
export function RefundBreakdownView({ b, live = false }: { b: RefundBreakdown; live?: boolean }) {
  const { t, locale } = useT();
  const period = t(`refund.period.${b.limit_period}` as LocaleKey);
  const unit = t(`refund.unit.${b.limit_period}` as LocaleKey);
  const row = (label: string, value: React.ReactNode, detail?: string) => (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-1.5">
      <span className="text-muted">{label}</span>
      <span className="text-right tabular-nums text-ink">
        {value}
        {detail ? <span className="caption block text-muted-soft">{detail}</span> : null}
      </span>
    </div>
  );
  return (
    <div className="text-[13.5px]">
      <div className="divide-y divide-hairline rounded-lg border border-hairline px-3">
        {row(
          t("refund.bd.paid"),
          formatPriceVND(b.paid_vnd),
          b.credit_vnd > 0 ? t("refund.bd.paidParts", { total: formatPriceVND(b.total_vnd), credit: formatPriceVND(b.credit_vnd) }) : undefined,
        )}
        {!!b.kept_vnd && row(t("refund.bd.kept"), `−${formatPriceVND(b.kept_vnd)}`, t("refund.bd.keptDetail"))}
        {!!b.dependents?.length &&
          row(
            t("refund.bd.dependents"),
            formatPriceVND(b.dependents_vnd ?? 0),
            b.dependents
              .map((d) =>
                d.kind === "seats"
                  ? t("refund.bd.dependent.seats", { code: d.order_code, tokens: tokens(d.included_tokens, locale) })
                  : t("refund.bd.dependent.addon", { code: d.order_code }),
              )
              .join(" · "),
          )}
        {row(
          t("refund.bd.included"),
          tokens(b.included_tokens, locale),
          `${t("refund.bd.includedDetail", { limit: tokens(b.limit_tokens, locale), period, periods: b.periods, unit })}${b.units > 1 ? ` ${t("refund.bd.seats", { n: b.units })}` : ""}`,
        )}
        {row(
          t("refund.bd.used"),
          tokens(b.used_tokens, locale),
          t("refund.bd.usedRange", { from: formatDate(b.period_starts_at), until: formatDateTime(b.used_until, locale) }),
        )}
        {row(t("refund.bd.ratio"), `${(Math.min(1, b.used_ratio) * 100).toLocaleString(locale === "vi" ? "vi-VN" : "en-US", { maximumFractionDigits: 2 })} %`)}
        {row(t("refund.bd.amount"), <strong className="font-medium">{formatPriceVND(b.amount_vnd)}</strong>, t("refund.bd.formula"))}
      </div>
      <p className="caption mt-2 text-muted">
        {t("refund.bd.period")}: {formatDate(b.period_starts_at)} – {formatDate(new Date(new Date(b.period_ends_at).getTime() - 1))} ·{" "}
        {live ? t("refund.adm.liveQuote") : t("refund.bd.computedAt", { at: formatDateTime(b.computed_at, locale) })}
      </p>
      <p className="caption mt-1 text-muted">
        {b.end_mode === "rewind" && b.rewind_to
          ? t("refund.bd.rewind", { date: formatDate(new Date(new Date(b.rewind_to).getTime() - 1)) })
          : t("refund.bd.endNow")}
      </p>
      {b.invoice_issued && <p className="caption mt-1 text-warning">{t("refund.bd.invoiceIssued")}</p>}
    </div>
  );
}

/** What happened to a refund, in one line (paid, rejected, cancelled). */
export function RefundOutcome({ r }: { r: Refund }) {
  const { t } = useT();
  if (r.status === "paid")
    return (
      <p className="caption text-success">
        {t("refund.paidInfo", { amount: formatPriceVND(r.amount_vnd), date: formatDate(r.transferred_at), ref: r.transfer_ref })}
      </p>
    );
  if (r.status === "rejected") return <p className="caption text-muted">{t("refund.rejectedInfo", { reason: r.decision_note })}</p>;
  if (r.status === "cancelled")
    return <p className="caption text-muted">{r.cancel_reason ? t("refund.cancelledReason", { reason: r.cancel_reason }) : t("refund.cancelledInfo")}</p>;
  return null;
}

/** The refund conversation; the requester's composer offers the payout
 * fields. admin: the SuperAdmin side (its routes, no payout fields). */
export function RefundThread({ refund, admin, onChange }: { refund: Refund; admin: boolean; onChange: (r: Refund) => void }) {
  const { t, locale } = useT();
  const [body, setBody] = useState("");
  const [withPayout, setWithPayout] = useState(!admin && refund.status === "awaiting_payout_info" && !refund.payout_info_at);
  const [bank, setBank] = useState(refund.payout_bank_name);
  const [accountNo, setAccountNo] = useState(refund.payout_account_no);
  const [holder, setHolder] = useState(refund.payout_account_name);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const messages = refund.messages ?? [];
  const open = refundOpen(refund.status);

  const send = async () => {
    const input: RefundMessageInput = { body };
    if (!admin && withPayout) Object.assign(input, { bank_name: bank, account_no: accountNo, account_name: holder });
    setBusy(true);
    setError("");
    try {
      const r = await postRefundMessage(refund.id, input, admin);
      setBody("");
      setWithPayout(false);
      onChange(r);
    } catch (e) {
      setError(refundErrorText(e, t, t("common.error")));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      <h4 className="mb-2 text-[13.5px] font-medium text-ink">{t("refund.thread")}</h4>
      {refund.payout_account_no ? (
        <p className="caption mb-2 text-ink">
          {t("refund.payoutGiven", { bank: refund.payout_bank_name, no: refund.payout_account_no, name: refund.payout_account_name })}
          {refund.payout_set_by_name ? ` (${t("refund.payoutSetBy", { name: refund.payout_set_by_name })})` : ""}
        </p>
      ) : refund.status === "awaiting_payout_info" ? (
        <p className="caption mb-2 text-warning">{admin ? t("refund.payoutMissing") : t("refund.awaitingHint")}</p>
      ) : null}
      {messages.length === 0 ? (
        <p className="caption text-muted-soft">{t("refund.noMessages")}</p>
      ) : (
        <ul className="max-h-72 space-y-2 overflow-y-auto">
          {messages.map((m) => {
            const mine = admin ? m.author_role === "admin" : m.author_role === "requester";
            return (
              <li key={m.id} className={`rounded-lg px-3 py-2 text-[13.5px] ${mine ? "ml-8 bg-surface-strong" : "mr-8 border border-hairline"}`}>
                <div className="caption mb-0.5 text-muted-soft">
                  {m.author_role === "admin" && !admin ? t("refund.adminName") : m.author_name || m.author_id} · {formatDateTime(m.created_at, locale)}
                </div>
                {m.body && <div className="whitespace-pre-wrap break-words text-ink">{m.body}</div>}
                {m.account_no && (
                  <div className="caption mt-1 text-ink">{t("refund.payoutGiven", { bank: m.bank_name, no: m.account_no, name: m.account_name })}</div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {open && (
        <div className="mt-3 space-y-2">
          <FieldLabel htmlFor={`refund-msg-${refund.id}`}>{t("refund.message")}</FieldLabel>
          <textarea
            id={`refund-msg-${refund.id}`}
            className="input min-h-[64px] w-full text-sm"
            value={body}
            maxLength={4000}
            onChange={(e) => setBody(e.target.value)}
          />
          {!admin && (
            <label className="flex items-center gap-2 text-[13px] text-ink">
              <input type="checkbox" checked={withPayout} onChange={(e) => setWithPayout(e.target.checked)} />
              {t("refund.payoutToggle")}
            </label>
          )}
          {!admin && withPayout && (
            <div className="grid gap-2 sm:grid-cols-3">
              <div>
                <FieldLabel htmlFor={`refund-bank-${refund.id}`}>{t("refund.bankName")}</FieldLabel>
                <input id={`refund-bank-${refund.id}`} className="input w-full" value={bank} maxLength={128} onChange={(e) => setBank(e.target.value)} placeholder="BIDV" />
              </div>
              <div>
                <FieldLabel htmlFor={`refund-acct-${refund.id}`}>{t("refund.accountNo")}</FieldLabel>
                <input id={`refund-acct-${refund.id}`} className="input w-full" inputMode="numeric" value={accountNo} maxLength={40} onChange={(e) => setAccountNo(e.target.value)} />
              </div>
              <div>
                <FieldLabel htmlFor={`refund-holder-${refund.id}`}>{t("refund.accountName")}</FieldLabel>
                <input id={`refund-holder-${refund.id}`} className="input w-full" value={holder} maxLength={128} onChange={(e) => setHolder(e.target.value)} />
              </div>
            </div>
          )}
          {error && <p className="caption text-danger">{error}</p>}
          <div className="flex justify-end">
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busy || (!body.trim() && !(withPayout && accountNo.trim()))}
              onClick={() => void send()}
            >
              {t("refund.send")}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
