"use client";

/* SuperAdmin referrals (tab of the billing page): the programme's settings
 * (referral.* system settings), the totals, the accounts that referred
 * someone or hold a reward balance, and per account the balance history
 * with a manual adjustment (± amount, note required). The reward balance
 * only pays the holder's own orders; nothing is ever paid out. */

import { useCallback, useEffect, useState } from "react";
import { useT } from "@/lib/i18n";
import { ApiError } from "@/lib/api-client";
import { getSystemSetting, updateSystemSetting } from "@/lib/api/system";
import { formatPriceVND } from "@/lib/api/usage";
import {
  REFERRAL_PAGE_SIZE,
  REFERRAL_SETTING_DEFAULTS,
  REFERRAL_SETTING_KEYS,
  adjustReferralBalance,
  adminReferralLedger,
  listReferralAccounts,
  type Paged,
  type ReferralAdminList,
  type ReferralAdminRow,
  type ReferralLedgerEntry,
} from "@/lib/api/referral";
import { parseAdjustAmount } from "@/lib/referral-text";
import { Modal } from "@/components/modal";
import { useToast } from "@/components/toast";
import { IconRefresh, IconSearch } from "@/components/icons";
import { DataTable } from "@/components/settings/data-table";
import { FieldLabel } from "@/components/settings/field";
import { Notice } from "@/components/settings/notice";
import { Pager } from "@/components/settings/pager";
import { Toggle } from "@/components/settings/toggle";
import { ReferralLedgerTable, StatTiles } from "@/components/settings/referrals";

type SettingsForm = {
  enabled: boolean;
  rewardPercent: string;
  rewardMaxVND: string;
  firstOrderOnly: boolean;
  windowDays: string;
  bindDays: string;
  spendMaxPercent: string;
};

const D = REFERRAL_SETTING_DEFAULTS;
const DEFAULT_FORM: SettingsForm = {
  enabled: D.enabled,
  rewardPercent: String(D.rewardPercent),
  rewardMaxVND: String(D.rewardMaxVND),
  firstOrderOnly: D.firstOrderOnly,
  windowDays: String(D.windowDays),
  bindDays: String(D.bindDays),
  spendMaxPercent: String(D.spendMaxPercent),
};

function asBool(v: unknown, dflt: boolean): boolean {
  if (typeof v === "boolean") return v;
  if (v === "true") return true;
  if (v === "false") return false;
  return dflt;
}

function asIntText(v: unknown, dflt: number): string {
  const n = typeof v === "number" ? v : typeof v === "string" && v.trim() !== "" ? Number(v) : NaN;
  return String(Number.isFinite(n) ? Math.round(n) : dflt);
}

/** A whole number in [min, max], or null. */
function intIn(v: string, min: number, max = Number.MAX_SAFE_INTEGER): number | null {
  const s = v.trim();
  if (!/^\d+$/.test(s)) return null;
  const n = Number(s);
  return n >= min && n <= max ? n : null;
}

function adminError(e: unknown, fallback: string): string {
  const status = e instanceof ApiError ? e.status : undefined;
  return e instanceof Error && e.message && status !== undefined && status < 500 ? e.message : fallback;
}

function NumberField({
  id,
  label,
  help,
  value,
  onChange,
  invalid,
  suffix,
}: {
  id: string;
  label: string;
  help: string;
  value: string;
  onChange: (v: string) => void;
  invalid: boolean;
  suffix?: string;
}) {
  return (
    <div className="min-w-0">
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <div className="flex items-center gap-2">
        <input
          id={id}
          className="input w-full tabular-nums"
          inputMode="numeric"
          value={value}
          aria-invalid={invalid || undefined}
          aria-describedby={`${id}-help`}
          onChange={(e) => onChange(e.target.value)}
        />
        {suffix && <span className="caption shrink-0 text-muted">{suffix}</span>}
      </div>
      <p id={`${id}-help`} className={`caption mt-1 ${invalid ? "text-error" : "text-muted-soft"}`}>
        {help}
      </p>
    </div>
  );
}

function ToggleField({ label, help, checked, onChange }: { label: string; help: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="flex items-start justify-between gap-3">
      <div className="min-w-0">
        <div className="text-[13.5px] text-ink">{label}</div>
        <p className="caption mt-0.5 text-muted-soft">{help}</p>
      </div>
      <Toggle checked={checked} onChange={onChange} label={label} />
    </div>
  );
}

function ReferralSettingsCard() {
  const { t } = useT();
  const toast = useToast();
  const [form, setForm] = useState<SettingsForm>(DEFAULT_FORM);
  const [base, setBase] = useState<SettingsForm>(DEFAULT_FORM);
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      const K = REFERRAL_SETTING_KEYS;
      const [en, pct, max, first, win, bind, spend] = await Promise.all([
        getSystemSetting(K.enabled),
        getSystemSetting(K.rewardPercent),
        getSystemSetting(K.rewardMaxVND),
        getSystemSetting(K.firstOrderOnly),
        getSystemSetting(K.windowDays),
        getSystemSetting(K.bindDays),
        getSystemSetting(K.spendMaxPercent),
      ]);
      const f: SettingsForm = {
        enabled: asBool(en.value, D.enabled),
        rewardPercent: asIntText(pct.value, D.rewardPercent),
        rewardMaxVND: asIntText(max.value, D.rewardMaxVND),
        firstOrderOnly: asBool(first.value, D.firstOrderOnly),
        windowDays: asIntText(win.value, D.windowDays),
        bindDays: asIntText(bind.value, D.bindDays),
        spendMaxPercent: asIntText(spend.value, D.spendMaxPercent),
      };
      setForm(f);
      setBase(f);
      setLoaded(true);
      setError("");
    } catch (e) {
      setError(adminError(e, t("refAdm.loadFailed")));
    }
  }, [t]);
  useEffect(() => {
    void load();
  }, [load]);

  const pct = intIn(form.rewardPercent, 0, 100);
  const max = intIn(form.rewardMaxVND, 0);
  const win = intIn(form.windowDays, 0, 3650);
  const bind = intIn(form.bindDays, 0, 3650);
  const spend = intIn(form.spendMaxPercent, 0, 100);
  const valid = pct !== null && max !== null && win !== null && bind !== null && spend !== null;
  const dirty = JSON.stringify(form) !== JSON.stringify(base);

  const save = async () => {
    if (!valid) return;
    setBusy(true);
    setError("");
    try {
      const K = REFERRAL_SETTING_KEYS;
      // the switch last: the numbers it turns on are saved first
      await updateSystemSetting(K.rewardPercent, pct);
      await updateSystemSetting(K.rewardMaxVND, max);
      await updateSystemSetting(K.firstOrderOnly, form.firstOrderOnly);
      await updateSystemSetting(K.windowDays, win);
      await updateSystemSetting(K.bindDays, bind);
      await updateSystemSetting(K.spendMaxPercent, spend);
      await updateSystemSetting(K.enabled, form.enabled);
      setBase(form);
      toast.success(t("common.saved"));
    } catch (e) {
      setError(adminError(e, t("refAdm.saveFailed")));
    } finally {
      setBusy(false);
    }
  };

  const set = <K extends keyof SettingsForm>(k: K, v: SettingsForm[K]) => setForm((f) => ({ ...f, [k]: v }));
  return (
    <section className="rounded-lg border border-hairline p-4">
      <h3 className="text-[14px] font-medium text-ink">{t("refAdm.settingsTitle")}</h3>
      <p className="caption mt-1 text-muted">{t("refAdm.settingsIntro")}</p>
      {error && <Notice tone="error" className="mt-3">{error}</Notice>}
      <div className={`mt-4 space-y-4 ${loaded ? "" : "opacity-60"}`}>
        <ToggleField label={t("refAdm.enabled")} help={t("refAdm.enabledHelp")} checked={form.enabled} onChange={(v) => set("enabled", v)} />
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <NumberField id="ref-pct" label={t("refAdm.rewardPercent")} help={t("refAdm.rewardPercentHelp")} value={form.rewardPercent} onChange={(v) => set("rewardPercent", v)} invalid={pct === null} suffix="%" />
          <NumberField id="ref-max" label={t("refAdm.rewardMax")} help={t("refAdm.rewardMaxHelp")} value={form.rewardMaxVND} onChange={(v) => set("rewardMaxVND", v)} invalid={max === null} suffix="VNĐ" />
          <NumberField id="ref-window" label={t("refAdm.windowDays")} help={t("refAdm.windowDaysHelp")} value={form.windowDays} onChange={(v) => set("windowDays", v)} invalid={win === null} suffix={t("refAdm.days")} />
          <NumberField id="ref-bind" label={t("refAdm.bindDays")} help={t("refAdm.bindDaysHelp")} value={form.bindDays} onChange={(v) => set("bindDays", v)} invalid={bind === null} suffix={t("refAdm.days")} />
          <NumberField id="ref-spend" label={t("refAdm.spendMax")} help={t("refAdm.spendMaxHelp")} value={form.spendMaxPercent} onChange={(v) => set("spendMaxPercent", v)} invalid={spend === null} suffix="%" />
        </div>
        <ToggleField label={t("refAdm.firstOrderOnly")} help={t("refAdm.firstOrderOnlyHelp")} checked={form.firstOrderOnly} onChange={(v) => set("firstOrderOnly", v)} />
      </div>
      <div className="mt-4 flex justify-end gap-2">
        {dirty && (
          <button type="button" className="btn btn-outline btn-sm" disabled={busy} onClick={() => setForm(base)}>
            {t("refAdm.reset")}
          </button>
        )}
        <button type="button" className="btn btn-primary btn-sm" disabled={!loaded || !dirty || !valid || busy} onClick={() => void save()}>
          {t("common.save")}
        </button>
      </div>
    </section>
  );
}

function LedgerDialog({ row, onClose, onChanged }: { row: ReferralAdminRow | null; onClose: () => void; onChanged: () => void }) {
  const { t } = useT();
  const toast = useToast();
  const [page, setPage] = useState<Paged<ReferralLedgerEntry>>({ items: [], total: 0 });
  const [pageNo, setPageNo] = useState(1);
  const [loading, setLoading] = useState(false);
  const [balance, setBalance] = useState(0);
  const [amount, setAmount] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const userId = row?.user_id ?? "";

  const load = useCallback(
    async (n: number) => {
      if (!userId) return;
      setLoading(true);
      try {
        setPage(await adminReferralLedger(userId, n));
        setPageNo(n);
      } catch (e) {
        setError(adminError(e, t("refAdm.loadFailed")));
      } finally {
        setLoading(false);
      }
    },
    [userId, t],
  );
  useEffect(() => {
    if (!row) return;
    setBalance(row.balance_vnd);
    setAmount("");
    setNote("");
    setError("");
    void load(1);
  }, [row, load]);

  if (!row) return null;
  const parsed = parseAdjustAmount(amount);
  const amountBad = amount.trim() !== "" && parsed === null;
  const submit = async () => {
    if (parsed === null || !note.trim()) return;
    setBusy(true);
    setError("");
    try {
      const r = await adjustReferralBalance(row.user_id, parsed, note.trim());
      setBalance(r.balance_vnd);
      setAmount("");
      setNote("");
      toast.success(t("refAdm.adjusted", { amount: formatPriceVND(r.balance_vnd) }));
      onChanged();
      await load(1);
    } catch (e) {
      setError(adminError(e, t("refAdm.saveFailed")));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal open title={t("refAdm.ledgerTitle", { name: row.username || row.email || row.user_id })} onClose={onClose} width="w-[820px]">
      <div className="space-y-4">
        <p className="text-[13.5px] text-muted">
          {row.email && <span className="mr-2">{row.email}</span>}
          {row.code && <span className="font-mono text-ink">{row.code}</span>}
        </p>
        <p className="text-[14px] text-ink">
          {t("ref.tile.balance")}: <span className="font-medium tabular-nums">{formatPriceVND(balance)}</span>
        </p>
        <ReferralLedgerTable page={page} loading={loading} pageNo={pageNo} onPage={(n) => void load(n)} />
        <form
          className="rounded-lg border border-hairline p-3"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <h4 className="text-[13.5px] font-medium text-ink">{t("refAdm.adjustTitle")}</h4>
          <p className="caption mt-0.5 text-muted-soft">{t("refAdm.adjustHelp")}</p>
          <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-[180px_1fr]">
            <div>
              <FieldLabel htmlFor="ref-adj-amount" required>
                {t("refAdm.adjustAmount")}
              </FieldLabel>
              <input
                id="ref-adj-amount"
                className="input w-full tabular-nums"
                inputMode="numeric"
                placeholder="+50000 / -20000"
                aria-required="true"
                aria-invalid={amountBad || undefined}
                value={amount}
                onChange={(e) => setAmount(e.target.value)}
              />
              {amountBad && <p className="caption mt-1 text-error">{t("refAdm.adjustAmountBad")}</p>}
            </div>
            <div>
              <FieldLabel htmlFor="ref-adj-note" required>
                {t("refAdm.adjustNote")}
              </FieldLabel>
              <input id="ref-adj-note" className="input w-full" aria-required="true" maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
            </div>
          </div>
          {error && <p className="caption mt-2 text-error">{error}</p>}
          <div className="mt-3 flex justify-end gap-2">
            <button type="button" className="btn btn-outline btn-sm" onClick={onClose}>
              {t("common.close")}
            </button>
            <button type="submit" className="btn btn-primary btn-sm" disabled={busy || parsed === null || !note.trim()}>
              {t("refAdm.adjustSubmit")}
            </button>
          </div>
        </form>
      </div>
    </Modal>
  );
}

export function AdminReferrals() {
  const { t } = useT();
  const [qText, setQText] = useState("");
  const [q, setQ] = useState("");
  const [pageNo, setPageNo] = useState(1);
  const [data, setData] = useState<ReferralAdminList | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [openRow, setOpenRow] = useState<ReferralAdminRow | null>(null);

  useEffect(() => {
    const id = window.setTimeout(() => setQ(qText.trim()), 300);
    return () => window.clearTimeout(id);
  }, [qText]);

  const load = useCallback(
    async (n: number) => {
      setLoading(true);
      try {
        setData(await listReferralAccounts(q, n));
        setPageNo(n);
        setError("");
      } catch (e) {
        setError(adminError(e, t("refAdm.loadFailed")));
      } finally {
        setLoading(false);
      }
    },
    [q, t],
  );
  useEffect(() => {
    void load(1);
  }, [load]);

  const s = data?.summary;
  const pageCount = Math.max(1, Math.ceil((data?.total ?? 0) / REFERRAL_PAGE_SIZE));
  return (
    <section id="tabpanel-referrals" role="tabpanel" aria-labelledby="tab-referrals" className="space-y-6">
      <ReferralSettingsCard />
      {error && (
        <Notice
          tone="error"
          action={
            <button type="button" className="btn btn-outline btn-sm" onClick={() => void load(pageNo)}>
              {t("common.retry")}
            </button>
          }
        >
          {error}
        </Notice>
      )}
      <StatTiles
        className="md:grid-cols-3 xl:grid-cols-5"
        tiles={[
          { label: t("refAdm.tile.referrers"), value: String(s?.referrers ?? 0) },
          { label: t("refAdm.tile.referees"), value: String(s?.referees ?? 0) },
          { label: t("refAdm.tile.earned"), value: formatPriceVND(s?.earned_vnd ?? 0) },
          { label: t("refAdm.tile.spent"), value: formatPriceVND(s?.spent_vnd ?? 0) },
          { label: t("refAdm.tile.outstanding"), value: formatPriceVND(s?.outstanding_vnd ?? 0) },
        ]}
      />
      <div>
        <div className="mb-3 flex flex-wrap items-center gap-3">
          <h3 className="text-[14px] font-medium text-ink">{t("refAdm.listTitle")}</h3>
          <div className="relative min-w-[200px] flex-1 sm:max-w-[320px]">
            <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-soft" />
            <input
              type="search"
              className="input pl-8"
              aria-label={t("refAdm.search")}
              placeholder={t("refAdm.search")}
              value={qText}
              onChange={(e) => setQText(e.target.value)}
            />
          </div>
          <button type="button" className="btn btn-outline btn-sm ml-auto" onClick={() => void load(pageNo)} title={t("ref.refresh")} aria-label={t("ref.refresh")}>
            <IconRefresh className="h-3.5 w-3.5" />
          </button>
        </div>
        <DataTable<ReferralAdminRow>
          columns={[
            { key: "account", header: t("refAdm.col.account"), className: "w-[26%]" },
            { key: "code", header: t("ref.code"), className: "w-[12%]" },
            { key: "referees", header: t("refAdm.col.referees"), className: "w-[12%]", align: "right" },
            { key: "earned", header: t("ref.tile.earned"), className: "w-[13%]", align: "right" },
            { key: "spent", header: t("ref.tile.spent"), className: "w-[13%]", align: "right" },
            { key: "balance", header: t("ref.tile.balance"), className: "w-[13%]", align: "right" },
            { key: "actions", header: "", className: "w-[11%]", align: "right" },
          ]}
          rows={data?.items ?? []}
          rowKey={(r) => r.user_id}
          loading={loading && !data}
          loadingLabel={t("common.loading")}
          emptyLabel={q ? t("refAdm.noMatch") : t("refAdm.empty")}
          renderRow={(r) => (
            <>
              <td className="break-words px-5 py-3 align-middle text-ink">
                {r.username || "—"}
                {r.email && <span className="caption block text-muted">{r.email}</span>}
              </td>
              <td className="whitespace-nowrap px-5 py-3 align-middle font-mono text-[12px] text-ink">{r.code || "—"}</td>
              <td className="px-5 py-3 text-right align-middle tabular-nums text-ink">
                {r.referee_count}
                <span className="caption block text-muted">{t("ref.tile.paying", { n: r.paying_referee_count })}</span>
              </td>
              <td className="px-5 py-3 text-right align-middle tabular-nums text-ink">{formatPriceVND(r.earned_vnd)}</td>
              <td className="px-5 py-3 text-right align-middle tabular-nums text-ink">{formatPriceVND(r.spent_vnd)}</td>
              <td className={`px-5 py-3 text-right align-middle tabular-nums ${r.balance_vnd < 0 ? "text-error" : "text-ink"}`}>{formatPriceVND(r.balance_vnd)}</td>
              <td className="px-5 py-3 text-right align-middle">
                <button type="button" className="btn btn-outline btn-sm" onClick={() => setOpenRow(r)}>
                  {t("refAdm.openLedger")}
                </button>
              </td>
            </>
          )}
        />
        <Pager page={pageNo} pageCount={pageCount} onPage={(n) => void load(n)} loading={loading} />
      </div>
      <LedgerDialog row={openRow} onClose={() => setOpenRow(null)} onChanged={() => void load(pageNo)} />
    </section>
  );
}
