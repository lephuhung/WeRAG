/* Dashboard card of the nightly vbpl.vn sync: last night's result (new
 * documents, what went to the queues, a failure's step), the new documents
 * per night over the last 30 runs (a bar per run; click one to list that
 * night) and the selected night's documents in three tabs: new, validity
 * adjusted, fully expired. SuperAdmin only, like the
 * dashboard; the same result reaches the SuperAdmins as a notification. */
"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useT, type LocaleKey } from "@/lib/i18n";
import { DataTable } from "@/components/settings/data-table";
import { Loading } from "@/components/settings/loading";
import {
  listLegalSyncNightly,
  type LegalSyncNightly,
  type LegalSyncValidityChange,
} from "@/lib/api/legal-sync";
import { formatDate, formatDateTime } from "@/lib/datetime";
import { legalLookupPath, LEGAL_SYNC_STATUS_PATH, LEGAL_SYNC_STEPS } from "@/lib/notifications";

const NIGHTS = 30;
const DOCS_PER_NIGHT = 50;
const REFRESH_MS = 5 * 60_000;

/* One series: the info token; a failed night is drawn in the error token and
 * is always named by its tooltip and the status line (never color alone). */
const COLOR_BAR = "var(--color-info)";
const COLOR_FAILED = "var(--color-error)";

type ListTab = "new" | "changed" | "expired";
const TABS: { key: ListTab; label: LocaleKey }[] = [
  { key: "new", label: "nightly.tabNew" },
  { key: "changed", label: "nightly.tabChanged" },
  { key: "expired", label: "nightly.tabExpired" },
];

/** "01/02/2021" from yyyy-mm-dd. */
function ymd(s?: string): string {
  return s ? formatDate(`${s}T00:00:00+07:00`) : "";
}

function nightOf(n: LegalSyncNightly): string {
  return formatDate(n.started_at);
}

function minutes(n: LegalSyncNightly): number | null {
  if (!n.finished_at) return null;
  const ms = Date.parse(n.finished_at) - Date.parse(n.started_at);
  return Number.isFinite(ms) ? Math.max(1, Math.round(ms / 60_000)) : null;
}

export function NightlySyncCard() {
  const { t, locale } = useT();
  const [items, setItems] = useState<LegalSyncNightly[] | null>(null);
  const [error, setError] = useState(false);
  const [selected, setSelected] = useState<number | null>(null);
  const [tab, setTab] = useState<ListTab>("new");
  const num = useCallback((n: number) => n.toLocaleString(locale === "vi" ? "vi-VN" : "en-US"), [locale]);

  const load = useCallback(() => {
    listLegalSyncNightly({ limit: NIGHTS, docs: DOCS_PER_NIGHT })
      .then((res) => {
        setItems(res.data?.items ?? []);
        setError(false);
      })
      .catch(() => setError(true));
  }, []);

  useEffect(() => {
    load();
    const id = window.setInterval(() => document.visibilityState === "visible" && load(), REFRESH_MS);
    return () => window.clearInterval(id);
  }, [load]);

  // the latest finished night leads; a run going on now is shown as such
  const latest = useMemo(() => items?.find((n) => n.status !== "running") ?? null, [items]);
  const running = items?.[0]?.status === "running" ? items[0] : null;
  const shown = useMemo(
    () => items?.find((n) => n.run_id === selected) ?? latest,
    [items, selected, latest],
  );
  const chart = useMemo(() => [...(items ?? [])].reverse(), [items]);
  const max = Math.max(1, ...chart.map((n) => n.new_documents));
  const total7 = (items ?? []).slice(0, 7).reduce((s, n) => s + n.new_documents, 0);
  const total30 = (items ?? []).reduce((s, n) => s + n.new_documents, 0);

  const stepName = (step: string) =>
    (LEGAL_SYNC_STEPS as readonly string[]).includes(step) ? t(`notif.legalSync.step.${step}` as LocaleKey) : step;

  const statusLine = (n: LegalSyncNightly) => {
    if (n.status === "running") return t("nightly.running");
    if (n.status === "failed") return n.step ? t("nightly.failedAt", { step: stepName(n.step) }) : t("nightly.failed");
    const m = minutes(n);
    return m ? t("nightly.okIn", { m }) : t("nightly.ok");
  };

  // validity counts are unknown (not 0) for a run of an older importer
  const counts = (n: LegalSyncNightly) =>
    [
      { key: "nightly.tabChanged", v: n.validity_recorded ? n.validity_changed : null },
      { key: "nightly.tabExpired", v: n.validity_recorded ? n.expired : null },
      { key: "nightly.queuedAutoIngest", v: n.queued_auto_ingest },
      { key: "nightly.queuedTextChanged", v: n.queued_text_changed },
      { key: "nightly.relationsAdded", v: n.relations_added },
      { key: "nightly.fetchFailed", v: n.fetch_failed },
    ] as { key: LocaleKey; v: number | null }[];

  const changeText = (d: LegalSyncValidityChange) => {
    if (d.old_status !== d.new_status)
      return `${d.old_status || t("nightly.unknownStatus")} → ${d.new_status || t("nightly.unknownStatus")}`;
    if (d.old_effective_on !== d.effective_on)
      return t("nightly.effectiveMoved", { from: ymd(d.old_effective_on), to: ymd(d.effective_on) });
    if (d.old_expired_on !== d.expired_on)
      return t("nightly.expiryMoved", { from: ymd(d.old_expired_on), to: ymd(d.expired_on) });
    return d.new_status;
  };

  const byType = (n: LegalSyncNightly) =>
    Object.entries(n.new_by_type ?? {}).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));

  return (
    <div className="card p-6">
      <div className="mb-4 flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="title-md">{t("nightly.title")}</h2>
        <Link href={LEGAL_SYNC_STATUS_PATH} className="caption text-muted hover:text-ink hover:underline">
          {t("nightly.openLog")}
        </Link>
      </div>
      {error && items === null && <p className="caption text-error">{t("nightly.loadFailed")}</p>}
      {items === null && !error && <Loading />}
      {items !== null && items.length === 0 && <p className="caption text-muted">{t("nightly.empty")}</p>}
      {items !== null && items.length > 0 && shown && (
        <>
          {running && (
            <p className="caption mb-3 text-muted">
              {t("nightly.runningNow", { at: formatDateTime(running.started_at, locale) })}
            </p>
          )}
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-5">
            <div className="lg:col-span-2">
              <div className="caption-uppercase text-muted-soft">
                {shown === latest ? t("nightly.lastNight", { night: nightOf(shown) }) : t("nightly.night", { night: nightOf(shown) })}
              </div>
              <div className="display-md mt-2 tabular-nums">{num(shown.new_documents)}</div>
              <div className="caption text-muted">{t("nightly.newDocuments")}</div>
              <div className={`caption mt-2 ${shown.status === "failed" ? "font-medium text-error" : "text-muted"}`}>
                {shown.status === "failed" ? "⚠ " : ""}
                {statusLine(shown)}
                {shown.catalogue_size > 0 && ` · ${t("nightly.catalogue", { n: num(shown.catalogue_size) })}`}
              </div>
              {shown.error && <div className="caption mt-1 break-words text-muted">{shown.error}</div>}
              {byType(shown).length > 0 && (
                <ul className="mt-3 flex flex-wrap gap-1.5">
                  {byType(shown).map(([type, n]) => (
                    <li key={type} className="card-inset px-2 py-0.5 text-[12px] text-ink">
                      {type || t("nightly.unknownType")} <span className="tabular-nums text-muted">{num(n)}</span>
                    </li>
                  ))}
                </ul>
              )}
              <dl className="mt-4 grid grid-cols-2 gap-2">
                {counts(shown).map((c) => (
                  <div key={c.key} className="card-inset px-3 py-2">
                    <dt className="caption text-muted">{t(c.key)}</dt>
                    <dd
                      className="mt-0.5 text-[16px] font-semibold tabular-nums text-ink"
                      title={c.v === null ? t("nightly.notRecorded") : undefined}
                    >
                      {c.v === null ? "—" : num(c.v)}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
            <div className="lg:col-span-3">
              <div className="mb-2 flex flex-wrap items-baseline justify-between gap-2">
                <span className="caption text-muted">{t("nightly.chartTitle", { n: chart.length })}</span>
                <span className="caption text-muted">
                  {t("nightly.totals", { w: num(total7), m: num(total30) })}
                </span>
              </div>
              {/* one bar per run, oldest left; the hit target is the full
               * column, the bar grows from the baseline */}
              <div className="flex h-36 items-end gap-[2px] border-b border-hairline" role="list" aria-label={t("nightly.chartTitle", { n: chart.length })}>
                {chart.map((n) => {
                  const active = n.run_id === shown.run_id;
                  const label = `${nightOf(n)}: ${t("nightly.barTip", { n: num(n.new_documents) })} · ${statusLine(n)}`;
                  return (
                    <button
                      key={n.run_id}
                      type="button"
                      role="listitem"
                      title={label}
                      aria-label={label}
                      aria-pressed={active}
                      onClick={() => setSelected(n.run_id)}
                      className={`group flex h-full min-w-0 flex-1 items-end rounded-t-[4px] ${active ? "bg-surface-strong/40" : "hover:bg-surface-strong/20"}`}
                    >
                      <span
                        className="block w-full rounded-t-[4px]"
                        style={{
                          height: n.new_documents > 0 ? `${Math.max(4, (n.new_documents / max) * 100)}%` : "2px",
                          backgroundColor: n.status === "failed" ? COLOR_FAILED : n.new_documents > 0 ? COLOR_BAR : "var(--color-muted-soft)",
                          opacity: active || selected === null ? 1 : 0.75,
                        }}
                      />
                    </button>
                  );
                })}
              </div>
              <div className="caption mt-1 flex justify-between text-muted-soft">
                <span>{chart.length > 0 ? nightOf(chart[0]) : ""}</span>
                <span>{t("nightly.maxBar", { n: num(max) })}</span>
                <span>{chart.length > 0 ? nightOf(chart[chart.length - 1]) : ""}</span>
              </div>
            </div>
          </div>

          <div className="mb-2 mt-6 flex flex-wrap items-center gap-2" role="tablist">
            {TABS.map((tb) => {
              const total =
                tb.key === "new" ? shown.new_documents : tb.key === "changed" ? shown.validity_changed : shown.expired;
              const known = tb.key === "new" || shown.validity_recorded;
              return (
                <button
                  key={tb.key}
                  type="button"
                  role="tab"
                  aria-selected={tab === tb.key}
                  onClick={() => setTab(tb.key)}
                  className={`btn btn-sm ${tab === tb.key ? "btn-primary" : "btn-outline"}`}
                >
                  {t(tb.label)} <span className="tabular-nums opacity-80">({known ? num(total) : "—"})</span>
                </button>
              );
            })}
            <span className="caption ml-auto text-muted">{t("nightly.listTitle", { night: nightOf(shown) })}</span>
          </div>
          {tab === "new" ? (
            <>
              {shown.new_documents > shown.documents.length && (
                <p className="caption mb-2 text-muted">
                  {t("nightly.listMore", { shown: shown.documents.length, n: num(shown.new_documents) })}
                </p>
              )}
              <DataTable
                columns={[
                  { key: "number", header: t("nightly.colNumber"), className: "w-[180px]" },
                  { key: "title", header: t("nightly.colTitle") },
                  { key: "type", header: t("nightly.colType"), className: "w-[140px]" },
                  { key: "issued", header: t("nightly.colIssued"), className: "w-[120px]", align: "right" },
                ]}
                rows={shown.documents}
                rowKey={(d) => d.id}
                minWidth="min-w-[720px]"
                dense
                emptyLabel={t("nightly.noNew")}
                renderRow={(d) => (
                  <>
                    <td className="px-3 py-2.5 align-top text-[13px] font-medium text-ink">
                      <DocNumber number={d.document_number} />
                    </td>
                    <td className="px-3 py-2.5 align-top text-[13px] text-ink">
                      <div className="line-clamp-2" title={d.title}>{d.title || "—"}</div>
                      {d.issuer && <div className="caption text-muted">{d.issuer}</div>}
                    </td>
                    <td className="px-3 py-2.5 align-top text-[13px] text-muted">{d.doc_type || "—"}</td>
                    <td className="px-3 py-2.5 align-top text-right text-[13px] tabular-nums text-muted">
                      {d.issued_on ? formatDate(d.issued_on) : "—"}
                    </td>
                  </>
                )}
              />
            </>
          ) : !shown.validity_recorded ? (
            <p className="caption card-inset px-4 py-3 text-muted">{t("nightly.notRecorded")}</p>
          ) : (
            <>
              {(tab === "changed" ? shown.validity_changed : shown.expired) >
                (tab === "changed" ? shown.changed_documents : shown.expired_documents).length && (
                <p className="caption mb-2 text-muted">
                  {t("nightly.listMore", {
                    shown: (tab === "changed" ? shown.changed_documents : shown.expired_documents).length,
                    n: num(tab === "changed" ? shown.validity_changed : shown.expired),
                  })}
                </p>
              )}
              <DataTable
                columns={[
                  { key: "number", header: t("nightly.colNumber"), className: "w-[180px]" },
                  { key: "title", header: t("nightly.colTitle") },
                  {
                    key: "change",
                    header: tab === "changed" ? t("nightly.colChange") : t("nightly.colExpiredOn"),
                    className: tab === "changed" ? "w-[260px]" : "w-[140px]",
                  },
                  { key: "issued", header: t("nightly.colIssued"), className: "w-[120px]", align: "right" },
                ]}
                rows={tab === "changed" ? shown.changed_documents : shown.expired_documents}
                rowKey={(d) => d.id}
                minWidth="min-w-[760px]"
                dense
                emptyLabel={tab === "changed" ? t("nightly.noChanged") : t("nightly.noExpired")}
                renderRow={(d) => (
                  <>
                    <td className="px-3 py-2.5 align-top text-[13px] font-medium text-ink">
                      <DocNumber number={d.document_number} />
                    </td>
                    <td className="px-3 py-2.5 align-top text-[13px] text-ink">
                      <div className="line-clamp-2" title={d.title}>{d.title || "—"}</div>
                      {d.doc_type && <div className="caption text-muted">{d.doc_type}</div>}
                    </td>
                    <td className="px-3 py-2.5 align-top text-[13px] text-ink">
                      {tab === "changed" ? changeText(d) : ymd(d.expired_on) || "—"}
                    </td>
                    <td className="px-3 py-2.5 align-top text-right text-[13px] tabular-nums text-muted">
                      {ymd(d.issued_on) || "—"}
                    </td>
                  </>
                )}
              />
            </>
          )}
        </>
      )}
    </div>
  );
}

/** A số hiệu linking to the legal lookup. */
function DocNumber({ number }: { number: string }) {
  if (!number) return <>—</>;
  return (
    <Link href={legalLookupPath(number)} className="hover:underline">
      {number}
    </Link>
  );
}
