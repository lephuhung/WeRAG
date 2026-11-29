"use client";

/* The buyer's side of refunds on the billing page: "Yêu cầu hoàn tiền" on
 * a paid order (the server computes the estimate, or says why it cannot),
 * and the list of the person's / their Tổ chức's refunds with the status,
 * the breakdown and the conversation where the payout account is given. */

import { useCallback, useEffect, useState } from "react";
import { useT } from "@/lib/i18n";
import { Modal } from "@/components/modal";
import { useConfirm } from "@/components/confirm-dialog";
import { useToast } from "@/components/toast";
import { FieldLabel } from "@/components/settings/field";
import { formatPriceVND, type UsageOrder } from "@/lib/api/usage";
import { formatDateTime } from "@/lib/datetime";
import {
  cancelRefund,
  getRefund,
  listMyRefunds,
  quoteRefund,
  requestRefund,
  type Refund,
  type RefundQuote,
} from "@/lib/api/billing-refund";
import { RefundBreakdownView, RefundOutcome, RefundStatusPill, RefundThread, refundErrorText, refusalText } from "@/components/billing/refund-parts";

/** A paid plan order can be asked for a refund (the server decides). */
export function refundableOrder(o: UsageOrder): boolean {
  const refunded = !!(o as UsageOrder & { refunded_at?: string | null }).refunded_at;
  return o.status === "paid" && !refunded && (o.kind ?? "plan") === "plan" && o.total_vnd + (o.credit_vnd ?? 0) > 0;
}

export function RefundRequestDialog({ order, onClose, onDone }: { order: UsageOrder | null; onClose: () => void; onDone: (r: Refund) => void }) {
  const { t } = useT();
  const toast = useToast();
  const [quote, setQuote] = useState<RefundQuote | null>(null);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!order) return;
    let alive = true;
    setQuote(null);
    setReason("");
    setError("");
    quoteRefund(order.order_code)
      .then((q) => alive && setQuote(q))
      .catch((e) => alive && setError(refundErrorText(e, t, t("common.error"))));
    return () => {
      alive = false;
    };
  }, [order, t]);
  if (!order) return null;
  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await requestRefund(order.order_code, reason);
      toast.success(t("refund.sent", { code: r.refund_code }));
      onDone(r);
    } catch (e) {
      setError(refundErrorText(e, t, t("common.error")));
    } finally {
      setBusy(false);
    }
  };
  const refusal = quote && !quote.eligible ? refusalText(quote, t) : "";
  return (
    <Modal open title={t("refund.requestTitle", { code: order.order_code })} onClose={onClose} width="560px">
      <div className="space-y-3">
        <p className="caption text-muted">{t("refund.policy")}</p>
        {!quote && !error && <p className="caption text-muted-soft">{t("refund.loading")}</p>}
        {quote?.breakdown && (
          <div>
            <h4 className="mb-1.5 text-[13.5px] font-medium text-ink">{t("refund.estimate")}</h4>
            <RefundBreakdownView b={quote.breakdown} />
          </div>
        )}
        {refusal && (
          <p className="rounded-lg border border-hairline px-3 py-2 text-[13.5px] text-warning">
            {t("refund.notEligible")}: {refusal}
          </p>
        )}
        {quote?.eligible && (
          <div>
            <FieldLabel htmlFor="refund-reason">{t("refund.reason")}</FieldLabel>
            <textarea id="refund-reason" className="input min-h-[64px] w-full text-sm" maxLength={2000} value={reason} onChange={(e) => setReason(e.target.value)} />
          </div>
        )}
        {error && <p className="caption text-danger">{error}</p>}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn btn-outline btn-sm" onClick={onClose}>
            {t("common.close")}
          </button>
          {quote?.eligible && (
            <button type="button" className="btn btn-primary btn-sm" disabled={busy} onClick={() => void submit()}>
              {t("refund.submit")}
            </button>
          )}
        </div>
      </div>
    </Modal>
  );
}

/** The refunds of the person and, as its admin, of their Tổ chức. version
 * changes reload the list. */
export function MyRefunds({ version, tenantAdmin }: { version: number; tenantAdmin: boolean }) {
  const { t, locale } = useT();
  const confirm = useConfirm();
  const [refunds, setRefunds] = useState<Refund[]>([]);
  const [openId, setOpenId] = useState<string | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      const [mine, org] = await Promise.all([listMyRefunds("user"), tenantAdmin ? listMyRefunds("tenant") : Promise.resolve([])]);
      setRefunds([...mine, ...org].sort((a, b) => b.created_at.localeCompare(a.created_at)));
      setError("");
    } catch (e) {
      setError(refundErrorText(e, t, t("common.error")));
    }
  }, [tenantAdmin, t]);
  useEffect(() => {
    void load();
  }, [load, version]);
  const replace = (r: Refund) => setRefunds((list) => list.map((x) => (x.id === r.id ? r : x)));
  const withdraw = async (r: Refund) => {
    if (!(await confirm({ title: t("refund.withdraw"), message: t("refund.withdrawConfirm", { code: r.refund_code }), danger: true }))) return;
    try {
      replace(await cancelRefund(r.id));
    } catch (e) {
      setError(refundErrorText(e, t, t("common.error")));
    }
  };
  const toggle = async (r: Refund) => {
    if (openId === r.id) {
      setOpenId(null);
      return;
    }
    setOpenId(r.id);
    try {
      replace(await getRefund(r.id));
    } catch {
      /* the list row stays */
    }
  };
  if (refunds.length === 0 && !error) return null;
  return (
    <section>
      <h3 className="mb-2 text-[14px] font-medium text-ink">{t("refund.title")}</h3>
      {error && <p className="caption mb-2 text-danger">{error}</p>}
      <div className="divide-y divide-hairline rounded-lg border border-hairline">
        {refunds.map((r) => (
          <div key={r.id}>
            <button type="button" className="flex w-full flex-wrap items-center gap-3 px-3 py-2 text-left text-[13.5px] hover:bg-surface-strong" onClick={() => void toggle(r)}>
              <span className="font-mono text-ink">{r.refund_code}</span>
              <span className="min-w-0 flex-1 truncate text-muted">
                {t("refund.orderLabel", { code: r.order_code })} · {r.plan_name} · {r.scope_name}
              </span>
              <span className="tabular-nums text-ink">{formatPriceVND(r.amount_vnd)}</span>
              <RefundStatusPill status={r.status} />
              <span className="caption text-muted-soft">{formatDateTime(r.created_at, locale)}</span>
            </button>
            {openId === r.id && (
              <div className="space-y-4 border-t border-hairline px-3 py-3">
                {r.reason && <p className="caption text-muted">{t("refund.yourReason", { reason: r.reason })}</p>}
                <RefundOutcome r={r} />
                <RefundBreakdownView b={r.breakdown} />
                <RefundThread key={r.updated_at} refund={r} admin={false} onChange={replace} />
                {r.status === "requested" && (
                  <div className="flex justify-end">
                    <button type="button" className="btn btn-outline btn-sm" onClick={() => void withdraw(r)}>
                      {t("refund.withdraw")}
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        ))}
      </div>
    </section>
  );
}
