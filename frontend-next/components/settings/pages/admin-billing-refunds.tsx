"use client";

/* SuperAdmin refund queue: what is held (approved, not transferred yet) and
 * for how long, the requests to review with the computed breakdown, the
 * decision (approve / reject), the conversation with the requester, and
 * "đã chuyển" once the money left the bank. The system never moves money. */

import { useCallback, useEffect, useState } from "react";
import { useT, type LocaleKey } from "@/lib/i18n";
import { Modal } from "@/components/modal";
import { useConfirm } from "@/components/confirm-dialog";
import { useToast } from "@/components/toast";
import { DataTable } from "@/components/settings/data-table";
import { Pill, PillGroup } from "@/components/settings/pill";
import { FieldLabel } from "@/components/settings/field";
import { IconRefresh } from "@/components/icons";
import { formatPriceVND } from "@/lib/api/usage";
import { formatDateTime } from "@/lib/datetime";
import {
  REFUND_SUMMARY_EVENT,
  adminQuoteRefund,
  approveRefund,
  cancelRefund,
  getRefund,
  getRefundSummary,
  payoutComplete,
  listAllRefunds,
  markRefundPaid,
  rejectRefund,
  type Refund,
  type RefundBreakdown,
  type RefundStatus,
  type RefundSummary,
} from "@/lib/api/billing-refund";
import { RefundBreakdownView, RefundOutcome, RefundStatusPill, RefundThread, refundErrorText, refusalText } from "@/components/billing/refund-parts";

type Filter = RefundStatus | "open" | "";
const FILTERS: Filter[] = ["open", "requested", "awaiting_payout_info", "paid", "rejected", "cancelled", ""];

function vnDate(v: string | number): string {
  return new Date(new Date(v).getTime() + 7 * 3600 * 1000).toISOString().slice(0, 10);
}

function todayVN(): string {
  return vnDate(Date.now());
}

export function AdminRefunds({ focusId }: { focusId?: string | null }) {
  const { t, locale } = useT();
  const [filter, setFilter] = useState<Filter>("open");
  const [rows, setRows] = useState<Refund[]>([]);
  const [summary, setSummary] = useState<RefundSummary | null>(null);
  const [error, setError] = useState("");
  const [openId, setOpenId] = useState<string | null>(focusId ?? null);
  useEffect(() => {
    if (focusId) setOpenId(focusId);
  }, [focusId]);

  const load = useCallback(async (f: Filter) => {
    try {
      const [list, s] = await Promise.all([listAllRefunds(f), getRefundSummary()]);
      setRows(list);
      setSummary(s);
      setError("");
      window.dispatchEvent(new CustomEvent(REFUND_SUMMARY_EVENT, { detail: s }));
    } catch (e) {
      setError(refundErrorText(e, t, t("badm.loadFailed")));
    }
  }, [t]);
  useEffect(() => {
    void load(filter);
  }, [filter, load]);

  return (
    <section id="tabpanel-refunds" role="tabpanel" aria-labelledby="tab-refunds">
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <h3 className="text-[14px] font-medium text-ink">{t("refund.adm.tab")}</h3>
        {summary && summary.held > 0 && (
          <span className="badge-pill badge-warning text-[11px]">
            {t("refund.adm.heldTotal", { amount: formatPriceVND(summary.held_vnd), n: summary.held })}
            {summary.oldest_held_at ? ` · ${t("refund.adm.oldest", { at: formatDateTime(summary.oldest_held_at, locale) })}` : ""}
          </span>
        )}
        {summary && summary.awaiting_admin > 0 && (
          <span className="badge-pill badge-warning text-[11px]">{t("refund.adm.toHandle", { n: summary.awaiting_admin })}</span>
        )}
        <PillGroup ariaLabel={t("common.filters")}>
          {FILTERS.map((f) => (
            <Pill key={f || "all"} active={filter === f} onClick={() => setFilter(f)}>
              {f === "open" ? t("refund.adm.filterOpen") : f === "" ? t("refund.adm.filterAll") : t(`refund.status.${f}` as LocaleKey)}
            </Pill>
          ))}
        </PillGroup>
        <button type="button" className="btn btn-outline btn-sm h-9 w-9 p-0" onClick={() => void load(filter)} title={t("badm.refresh")} aria-label={t("badm.refresh")}>
          <IconRefresh className="h-3.5 w-3.5" />
        </button>
      </div>
      {error && <p className="caption mb-2 text-danger">{error}</p>}
      <DataTable<Refund>
        columns={[
          { key: "code", header: t("refund.adm.colCode"), className: "w-[13%]" },
          { key: "order", header: t("refund.adm.colOrder"), className: "w-[13%]" },
          { key: "buyer", header: t("refund.adm.colBuyer"), className: "w-[22%]" },
          { key: "amount", header: t("refund.adm.colAmount"), className: "w-[14%]", align: "right" },
          { key: "status", header: t("refund.adm.colStatus"), className: "w-[18%]" },
          { key: "created", header: t("refund.adm.colCreated"), className: "w-[12%]" },
          { key: "actions", header: "", className: "w-[8%]", align: "right" },
        ]}
        rows={rows}
        rowKey={(r) => r.id}
        emptyLabel={t("refund.adm.noRefunds")}
        renderRow={(r) => (
          <>
            <td className="whitespace-nowrap px-5 py-3.5 align-middle font-mono text-[12px] text-ink">{r.refund_code}</td>
            <td className="whitespace-nowrap px-5 py-3.5 align-middle font-mono text-[12px] text-ink">{r.order_code}</td>
            <td className="break-words px-5 py-3.5 align-middle text-ink">
              {r.scope_name}{" "}
              <span className="caption text-muted-soft">({r.scope_type === "tenant" ? t("usg.scopeTenant") : t("usg.scopeUser")})</span>
              <span className="caption block text-muted">{r.plan_name}</span>
            </td>
            <td className="px-5 py-3.5 text-right align-middle tabular-nums text-ink">
              {formatPriceVND(r.amount_vnd)}
              {r.status === "awaiting_payout_info" && <span className="caption block text-warning">{t("refund.heldDays", { n: r.held_days })}</span>}
            </td>
            <td className="px-5 py-3.5 align-middle">
              <RefundStatusPill status={r.status} />
              {r.status === "awaiting_payout_info" && (
                <span className={`caption block ${r.payout_info_at ? "text-success" : "text-muted-soft"}`}>
                  {r.payout_info_at ? t("refund.accountNo") + " ✓" : t("refund.payoutMissing")}
                </span>
              )}
            </td>
            <td className="caption whitespace-nowrap px-5 py-3.5 align-middle text-muted">{formatDateTime(r.created_at, locale)}</td>
            <td className="px-5 py-3.5 text-right align-middle">
              <button type="button" className="btn btn-row btn-soft w-full px-2" onClick={() => setOpenId(r.id)}>
                {t("refund.view")}
              </button>
            </td>
          </>
        )}
      />
      {openId && (
        <RefundDetail
          id={openId}
          onClose={() => setOpenId(null)}
          onChanged={() => void load(filter)}
        />
      )}
    </section>
  );
}

function RefundDetail({ id, onClose, onChanged }: { id: string; onClose: () => void; onChanged: () => void }) {
  const { t } = useT();
  const confirm = useConfirm();
  const toast = useToast();
  const [r, setR] = useState<Refund | null>(null);
  const [live, setLive] = useState<RefundBreakdown | null>(null);
  const [liveNote, setLiveNote] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [rejectText, setRejectText] = useState("");
  const [cancelText, setCancelText] = useState("");
  const [pay, setPay] = useState({ ref: "", date: todayVN(), note: "" });

  useEffect(() => {
    let alive = true;
    getRefund(id, true)
      .then((x) => {
        if (!alive) return;
        setR(x);
        if (x.status === "requested") {
          adminQuoteRefund(x.order_id)
            .then((q) => {
              if (!alive) return;
              setLive(q.breakdown ?? null);
              setLiveNote(q.breakdown ? "" : refusalText(q, t));
            })
            .catch(() => undefined);
        }
      })
      .catch((e) => alive && setError(refundErrorText(e, t, t("badm.loadFailed"))));
    return () => {
      alive = false;
    };
  }, [id, t]);

  const act = async (fn: () => Promise<Refund>, done?: string) => {
    setBusy(true);
    setError("");
    try {
      const x = await fn();
      setR(x);
      setLive(null);
      if (done) toast.success(done);
      onChanged();
    } catch (e) {
      setError(refundErrorText(e, t, t("common.error")));
    } finally {
      setBusy(false);
    }
  };

  const approve = async () => {
    if (!r) return;
    const b = live ?? r.breakdown;
    const message = [
      t("refund.adm.approveConfirm", { code: r.refund_code, amount: formatPriceVND(b.amount_vnd) }),
      b.invoice_issued ? t("refund.bd.invoiceIssued") : "",
    ].filter(Boolean).join("\n\n");
    if (!(await confirm({ title: t("refund.adm.approve"), message, danger: true }))) return;
    await act(() => approveRefund(r.id).then((x) => {
      toast.success(t("refund.adm.approved", { amount: formatPriceVND(x.amount_vnd) }));
      return x;
    }));
  };

  return (
    <Modal open title={r ? `${t("refund.title")} ${r.refund_code}` : t("refund.title")} onClose={onClose} width="720px">
      {!r ? (
        <p className="caption text-muted-soft">{error || t("common.loading")}</p>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2 text-[13.5px]">
            <RefundStatusPill status={r.status} />
            <span className="text-ink">
              {t("refund.orderLabel", { code: r.order_code })} · {r.plan_name} · {r.scope_name} ({r.scope_type === "tenant" ? t("usg.scopeTenant") : t("usg.scopeUser")})
            </span>
            {r.by_admin && <span className="caption text-muted-soft">{t("refund.adm.byAdmin")}</span>}
          </div>
          {r.reason && <p className="caption text-muted">{t("refund.yourReason", { reason: r.reason })}</p>}
          <RefundOutcome r={r} />

          <RefundBreakdownView b={live ?? r.breakdown} live={!!live} />
          {liveNote && <p className="caption text-warning">{t("refund.notEligible")}: {liveNote}</p>}

          {error && <p className="caption text-danger">{error}</p>}

          {r.status === "requested" && (
            <div className="space-y-2 rounded-lg border border-hairline p-3">
              <div className="flex flex-wrap justify-end gap-2">
                <button type="button" className="btn btn-primary btn-sm" disabled={busy || !live} onClick={() => void approve()}>
                  {t("refund.adm.approve")}
                </button>
              </div>
              <FieldLabel htmlFor="refund-reject">{t("refund.adm.rejectReason")}</FieldLabel>
              <div className="flex gap-2">
                <input id="refund-reject" className="input w-full" maxLength={2000} value={rejectText} onChange={(e) => setRejectText(e.target.value)} />
                <button type="button" className="btn btn-outline btn-sm shrink-0" disabled={busy || !rejectText.trim()} onClick={() => void act(() => rejectRefund(r.id, rejectText), t("common.saved"))}>
                  {t("refund.adm.reject")}
                </button>
              </div>
            </div>
          )}

          {r.status === "awaiting_payout_info" && (
            <div className="space-y-2 rounded-lg border border-hairline p-3">
              <p className="caption text-muted">{t("refund.adm.noMoney")}</p>
              <div className="grid gap-2 sm:grid-cols-3">
                <div>
                  <FieldLabel htmlFor="refund-ref">{t("refund.adm.transferRef")}</FieldLabel>
                  <input id="refund-ref" className="input w-full" maxLength={128} value={pay.ref} onChange={(e) => setPay({ ...pay, ref: e.target.value })} />
                </div>
                <div>
                  <FieldLabel htmlFor="refund-date">{t("refund.adm.transferDate")}</FieldLabel>
                  <input id="refund-date" type="date" className="input w-full" value={pay.date} max={todayVN()} min={r.decided_at ? vnDate(r.decided_at) : undefined} onChange={(e) => setPay({ ...pay, date: e.target.value })} />
                </div>
                <div>
                  <FieldLabel htmlFor="refund-note">{t("refund.adm.note")}</FieldLabel>
                  <input id="refund-note" className="input w-full" maxLength={2000} value={pay.note} onChange={(e) => setPay({ ...pay, note: e.target.value })} />
                </div>
              </div>
              <div className="flex justify-end">
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={busy || !pay.ref.trim() || !payoutComplete(r)}
                  onClick={() => void act(() => markRefundPaid(r.id, { transfer_ref: pay.ref, transferred_at: pay.date, note: pay.note }), t("common.saved"))}
                >
                  {t("refund.adm.markPaid")}
                </button>
              </div>
            </div>
          )}

          <RefundThread key={r.updated_at} refund={r} admin onChange={setR} />

          {(r.status === "requested" || r.status === "awaiting_payout_info") && (
            <div className="space-y-2 border-t border-hairline pt-3">
              <FieldLabel htmlFor="refund-cancel">{t("refund.adm.cancelReason")}</FieldLabel>
              <div className="flex gap-2">
                <input id="refund-cancel" className="input w-full" maxLength={2000} value={cancelText} onChange={(e) => setCancelText(e.target.value)} />
                <button
                  type="button"
                  className="btn btn-soft-danger btn-sm shrink-0"
                  disabled={busy || (r.status === "awaiting_payout_info" && !cancelText.trim())}
                  onClick={() => void act(() => cancelRefund(r.id, cancelText, true), t("common.saved"))}
                >
                  {t("refund.adm.cancel")}
                </button>
              </div>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}
