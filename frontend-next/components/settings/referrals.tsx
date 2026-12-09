"use client";

/* "Giới thiệu": the signed-in person's referral link and code, what a
 * referral earns (built from the SuperAdmin settings), the reward balance
 * (số dư thưởng — only usable on their own orders, never paid out), the
 * people they referred, the balance history, and entering the code of
 * whoever referred them while that is still allowed. Every signed-in
 * account sees it, also one without an organization. */

import { useCallback, useEffect, useState } from "react";
import { useT, type LocaleKey } from "@/lib/i18n";
import { ApiError } from "@/lib/api-client";
import { copyToClipboard } from "@/lib/clipboard";
import { formatDateTime } from "@/lib/datetime";
import { formatPriceVND } from "@/lib/api/usage";
import {
  REFERRAL_PAGE_SIZE,
  bindReferralCode,
  getMyReferral,
  listMyReferees,
  listMyReferralLedger,
  referralErrorKey,
  referralLink,
  type MyReferral,
  type Paged,
  type ReferralLedgerEntry,
  type ReferralReferee,
} from "@/lib/api/referral";
import { normalizeReferralCode, tidyReferralInput } from "@/lib/referral-ref";
import { referralRuleParts, signedAmount } from "@/lib/referral-text";
import { userErrorMessage } from "@/lib/user-error";
import { IconCheck, IconCopy, IconRefresh } from "@/components/icons";
import { ConsolePage } from "@/components/settings/console-page";
import { DataTable } from "@/components/settings/data-table";
import { FieldLabel } from "@/components/settings/field";
import { Loading } from "@/components/settings/loading";
import { Notice } from "@/components/settings/notice";
import { Pager } from "@/components/settings/pager";
import { SectionHeader } from "@/components/settings/section-header";
import { useToast } from "@/components/toast";

/* Nav icon of the section (a gift box), drawn like components/icons. */
export const IconGift = ({ className }: { className?: string }) => (
  <svg
    viewBox="0 0 24 24"
    className={className ?? "h-[18px] w-[18px]"}
    fill="none"
    stroke="currentColor"
    strokeWidth={1.6}
    strokeLinecap="round"
    strokeLinejoin="round"
  >
    <rect x="3" y="8" width="18" height="4" rx="1" />
    <path d="M12 8v13M19 12v7a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2v-7" />
    <path d="M7.5 8a2.5 2.5 0 0 1 0-5C10 3 12 8 12 8s2-5 4.5-5a2.5 2.5 0 0 1 0 5" />
  </svg>
);

function errReason(e: unknown): string | undefined {
  if (!(e instanceof ApiError)) return undefined;
  return (e.payload as { error?: { details?: { reason?: string } } } | undefined)?.error?.details?.reason;
}

/** A referral refusal in the reader's language. */
export function useReferralError() {
  const { t } = useT();
  return useCallback(
    (e: unknown) => {
      const key = referralErrorKey(errReason(e));
      return key ? t(key as LocaleKey) : userErrorMessage(e, t, "ref.errGeneric");
    },
    [t],
  );
}

export function ledgerKindLabel(kind: string, t: (k: LocaleKey) => string): string {
  switch (kind) {
    case "earn":
    case "reversal":
    case "spend":
    case "release":
    case "adjust":
      return t(`ref.kind.${kind}` as LocaleKey);
    default:
      return kind;
  }
}

export function StatTiles({ tiles, className = "md:grid-cols-4" }: { tiles: { label: string; value: string; sub?: string }[]; className?: string }) {
  return (
    <div className={`grid grid-cols-2 gap-3 ${className}`}>
      {tiles.map((k) => (
        <div key={k.label} className="card px-4 py-3">
          <div className="caption text-muted">{k.label}</div>
          <div className="mt-1 text-[18px] font-semibold tabular-nums text-ink">{k.value}</div>
          {k.sub && <div className="caption mt-0.5 text-muted-soft">{k.sub}</div>}
        </div>
      ))}
    </div>
  );
}

/** The balance history (newest first), paged. */
export function ReferralLedgerTable({
  page,
  loading,
  pageNo,
  onPage,
}: {
  page: Paged<ReferralLedgerEntry>;
  loading: boolean;
  pageNo: number;
  onPage: (n: number) => void;
}) {
  const { t, locale } = useT();
  const pageCount = Math.max(1, Math.ceil(page.total / REFERRAL_PAGE_SIZE));
  return (
    <>
      <DataTable<ReferralLedgerEntry>
        dense
        minWidth="min-w-[620px]"
        columns={[
          { key: "kind", header: t("ref.col.kind") },
          { key: "detail", header: t("ref.col.detail") },
          { key: "amount", header: t("ref.col.amount"), align: "right" },
          { key: "order", header: t("ref.col.order") },
          { key: "date", header: t("ref.col.date") },
        ]}
        rows={page.items}
        rowKey={(r) => r.id}
        loading={loading}
        loadingLabel={t("common.loading")}
        emptyLabel={t("ref.ledgerEmpty")}
        renderRow={(r) => (
          <>
            <td className="px-3 py-2.5 align-middle text-ink">{ledgerKindLabel(r.kind, t)}</td>
            <td className="break-words px-3 py-2.5 align-middle text-muted">
              {r.kind === "earn" && r.referee_name
                ? t("ref.earnDetail", { name: r.referee_name, percent: r.rate_percent, base: formatPriceVND(r.base_vnd) })
                : r.referee_name || ""}
              {r.note && <span className="caption block text-muted-soft">{r.note}</span>}
            </td>
            <td className={`whitespace-nowrap px-3 py-2.5 text-right align-middle tabular-nums ${r.amount_vnd < 0 ? "text-muted" : "text-success"}`}>
              {signedAmount(r.amount_vnd, formatPriceVND)}
            </td>
            <td className="whitespace-nowrap px-3 py-2.5 align-middle font-mono text-[12px] text-ink">{r.order_code || "—"}</td>
            <td className="whitespace-nowrap px-3 py-2.5 align-middle text-muted">{formatDateTime(r.created_at, locale)}</td>
          </>
        )}
      />
      <Pager page={pageNo} pageCount={pageCount} onPage={onPage} loading={loading} />
    </>
  );
}

function CopyRow({ label, value, mono = false }: { label: string; value: string; mono?: boolean }) {
  const { t } = useT();
  const toast = useToast();
  const [done, setDone] = useState(false);
  return (
    <div>
      <span className="caption mb-1 block text-muted">{label}</span>
      <div className="flex min-w-0 items-center gap-2">
        <span className={`min-w-0 flex-1 truncate rounded-md border border-hairline px-3 py-1.5 text-[13.5px] text-ink ${mono ? "font-mono tracking-wider" : ""}`} title={value}>
          {value}
        </span>
        <button
          type="button"
          className="btn btn-outline btn-sm shrink-0"
          aria-label={`${t("ref.copy")}: ${label}`}
          onClick={() => {
            void copyToClipboard(value).then((ok) => {
              if (!ok) {
                toast.error(t("ref.copyFailed"));
                return;
              }
              setDone(true);
              toast.success(t("ref.copied"));
              window.setTimeout(() => setDone(false), 1500);
            });
          }}
        >
          {done ? <IconCheck className="h-3.5 w-3.5" /> : <IconCopy className="h-3.5 w-3.5" />} {t("ref.copy")}
        </button>
      </div>
    </div>
  );
}

const EMPTY_PAGE = { items: [], total: 0 };

export function ReferralPage() {
  const { t, locale } = useT();
  const toast = useToast();
  const refError = useReferralError();
  const [data, setData] = useState<MyReferral | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [ledger, setLedger] = useState<Paged<ReferralLedgerEntry>>(EMPTY_PAGE);
  const [ledgerPage, setLedgerPage] = useState(1);
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [referees, setReferees] = useState<Paged<ReferralReferee>>(EMPTY_PAGE);
  const [refereePage, setRefereePage] = useState(1);
  const [refereesLoading, setRefereesLoading] = useState(false);
  const [bindText, setBindText] = useState("");
  const [bindError, setBindError] = useState("");
  const [binding, setBinding] = useState(false);
  const [origin, setOrigin] = useState("");
  useEffect(() => setOrigin(window.location.origin), []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      setData(await getMyReferral());
      setError("");
    } catch (e) {
      setError(refError(e));
    } finally {
      setLoading(false);
    }
  }, [refError]);
  useEffect(() => {
    void load();
  }, [load]);

  const loadLedger = useCallback(async (n: number) => {
    setLedgerLoading(true);
    try {
      setLedger(await listMyReferralLedger(n));
      setLedgerPage(n);
    } catch {
      /* the table keeps what it had */
    } finally {
      setLedgerLoading(false);
    }
  }, []);
  const loadReferees = useCallback(async (n: number) => {
    setRefereesLoading(true);
    try {
      setReferees(await listMyReferees(n));
      setRefereePage(n);
    } catch {
      /* the list keeps what it had */
    } finally {
      setRefereesLoading(false);
    }
  }, []);
  const enabled = data?.enabled === true;
  useEffect(() => {
    if (!data) return;
    void loadLedger(1);
    if (data.enabled) void loadReferees(1);
    // reload when the account's numbers change (bind, refresh)
  }, [data, loadLedger, loadReferees]);

  const bind = async () => {
    const code = normalizeReferralCode(bindText);
    if (!code) {
      setBindError(t("ref.err.code_not_found"));
      return;
    }
    setBinding(true);
    setBindError("");
    try {
      const next = await bindReferralCode(code);
      setData(next);
      setBindText("");
      toast.success(t("ref.bindDone"));
    } catch (e) {
      setBindError(refError(e));
    } finally {
      setBinding(false);
    }
  };

  if (loading && !data) {
    return (
      <ConsolePage size="form" className="px-5 py-6">
        <Loading />
      </ConsolePage>
    );
  }

  const header = (
    <SectionHeader
      title={t("ref.title")}
      subtitle={t("ref.intro")}
      actions={
        <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()} title={t("ref.refresh")} aria-label={t("ref.refresh")}>
          <IconRefresh className="h-3.5 w-3.5" />
        </button>
      }
    />
  );

  if (!data) {
    return (
      <ConsolePage size="form" className="space-y-6 px-5 py-6">
        {header}
        <Notice
          tone="error"
          action={
            <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()}>
              {t("common.retry")}
            </button>
          }
        >
          {error || t("ref.errGeneric")}
        </Notice>
      </ConsolePage>
    );
  }

  const money = formatPriceVND;
  const balanceTiles = [
    { label: t("ref.tile.balance"), value: money(data.balance_vnd) },
    { label: t("ref.tile.earned"), value: money(data.earned_vnd) },
    { label: t("ref.tile.spent"), value: money(data.spent_vnd) },
  ];
  const ledgerSection = (
    <section>
      <h3 className="mb-2 text-[14px] font-medium text-ink">{t("ref.ledgerTitle")}</h3>
      <ReferralLedgerTable page={ledger} loading={ledgerLoading} pageNo={ledgerPage} onPage={(n) => void loadLedger(n)} />
    </section>
  );

  // the programme is paused: what was earned stays visible (and usable)
  if (!enabled) {
    const hasHistory = data.balance_vnd !== 0 || data.earned_vnd !== 0 || data.spent_vnd !== 0 || ledger.total > 0;
    return (
      <ConsolePage size="form" className="space-y-6 px-5 py-6">
        {header}
        {error && <Notice tone="error">{error}</Notice>}
        <Notice tone="info">{t("ref.paused")}</Notice>
        {hasHistory && (
          <>
            <StatTiles tiles={balanceTiles} />
            {data.balance_vnd > 0 && <p className="caption text-muted">{t("ref.pausedBalanceHint")}</p>}
            {ledgerSection}
          </>
        )}
      </ConsolePage>
    );
  }

  const link = origin && data.code ? referralLink(origin, data.code) : "";
  const rules = referralRuleParts(data, money)
    .map((p) => t(p.key as LocaleKey, p.vars))
    .join(" ");
  const refereePages = Math.max(1, Math.ceil(referees.total / REFERRAL_PAGE_SIZE));
  const blocked = data.bind_blocked_reason;

  return (
    <ConsolePage size="form" className="space-y-6 px-5 py-6">
      {header}
      {error && <Notice tone="error">{error}</Notice>}

      <section className="rounded-lg border border-hairline p-4">
        <h3 className="text-[14px] font-medium text-ink">{t("ref.shareTitle")}</h3>
        <p className="caption mt-1 text-muted">{rules}</p>
        <div className="mt-3 grid gap-3 sm:grid-cols-[2fr_1fr]">
          {link && <CopyRow label={t("ref.link")} value={link} />}
          {data.code && <CopyRow label={t("ref.code")} value={data.code} mono />}
        </div>
      </section>

      <StatTiles
        tiles={[
          ...balanceTiles,
          {
            label: t("ref.tile.referees"),
            value: String(data.referee_count),
            sub: t("ref.tile.paying", { n: data.paying_referee_count }),
          },
        ]}
      />

      <section>
        <h3 className="mb-2 text-[14px] font-medium text-ink">{t("ref.refereesTitle")}</h3>
        {referees.items.length === 0 ? (
          refereesLoading ? null : <p className="caption text-muted-soft">{t("ref.refereesEmpty")}</p>
        ) : (
          <div className="divide-y divide-hairline rounded-lg border border-hairline">
            {referees.items.map((r, i) => (
              <div key={`${r.name}-${r.joined_at}-${i}`} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-[13.5px]">
                <span className="min-w-0 flex-1 truncate text-ink">{r.name}</span>
                <span className="caption text-muted-soft">{t("ref.joinedAt", { date: formatDateTime(r.joined_at, locale) })}</span>
                <span className={`badge-pill text-[11px] ${r.has_paid ? "badge-success" : "badge-neutral"}`}>
                  {r.has_paid ? t("ref.paidBadge") : t("ref.notPaidBadge")}
                </span>
                <span className="w-[110px] text-right tabular-nums text-ink">{money(r.earned_vnd)}</span>
              </div>
            ))}
          </div>
        )}
        <Pager page={refereePage} pageCount={refereePages} onPage={(n) => void loadReferees(n)} loading={refereesLoading} />
      </section>

      {ledgerSection}

      {data.can_bind ? (
        <section className="rounded-lg border border-hairline p-4">
          <h3 className="text-[14px] font-medium text-ink">{t("ref.bindTitle")}</h3>
          <p className="caption mt-1 text-muted">{t("ref.bindIntro")}</p>
          <form
            className="mt-3 flex flex-wrap items-start gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void bind();
            }}
          >
            <div className="min-w-[180px] flex-1 sm:max-w-[280px]">
              <FieldLabel htmlFor="ref-bind-code" className="sr-only">
                {t("ref.code")}
              </FieldLabel>
              <input
                id="ref-bind-code"
                className="input uppercase"
                autoComplete="off"
                spellCheck={false}
                maxLength={16}
                placeholder={t("ref.signup.placeholder")}
                value={bindText}
                onChange={(e) => {
                  setBindText(tidyReferralInput(e.target.value));
                  setBindError("");
                }}
              />
            </div>
            <button type="submit" className="btn btn-primary" disabled={binding || !bindText.trim()}>
              {t("ref.bindSubmit")}
            </button>
          </form>
          {bindError && <p className="caption mt-2 text-error">{bindError}</p>}
        </section>
      ) : data.referrer ? (
        <p className="caption text-muted">
          {t("ref.referredBy", { name: data.referrer.name, date: formatDateTime(data.referrer.bound_at, locale) })}
        </p>
      ) : blocked === "bind_window_passed" || blocked === "has_paid_order" ? (
        <p className="caption text-muted-soft">{t(`ref.blocked.${blocked}` as LocaleKey)}</p>
      ) : null}
    </ConsolePage>
  );
}
