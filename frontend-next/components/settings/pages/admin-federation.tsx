"use client";

/* SuperAdmin "Server federation": this server's link to its upstream
 * (central) server — the federation.upstream_* settings, the live link
 * state and the legal catalogue sync — plus the two settings this server
 * applies when it is itself the upstream of other servers. Only the status
 * GET fires on mount; it is refreshed every 30 s while the page is visible
 * and every 3 s while a sync runs. Server guards stay authoritative. */

import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "@/lib/api-client";
import { useT, type LocaleKey } from "@/lib/i18n";
import { formatDateTime, vnParts } from "@/lib/datetime";
import { formatCount } from "@/lib/context-usage";
import { getSystemSetting, updateSystemSetting } from "@/lib/api/system";
import {
  FEDERATION_ERROR_KINDS,
  FEDERATION_SETTING_KEYS as K,
  getFederationStatus,
  startFederationSync,
  testFederationUpstream,
  type FederationErrorKind,
  type FederationProbeResult,
  type FederationSettingsView,
  type FederationStatus,
  type FederationSyncRun,
  type LegalUpstreamApplyCount,
} from "@/lib/api/federation";
import { ConsolePage } from "@/components/settings/console-page";
import { DeniedView } from "@/components/settings/system-section";
import { Loading } from "@/components/settings/loading";
import { Notice } from "@/components/settings/notice";
import { FieldLabel } from "@/components/settings/field";
import { DataTable } from "@/components/settings/data-table";
import { useConfirm } from "@/components/confirm-dialog";
import { useToast } from "@/components/toast";
import { IconRefresh } from "@/components/icons";

const API_KEYS_HREF = "/platform/system/workspace/api-keys";
const STATUS_POLL_MS = 30_000;
const SYNC_POLL_MS = 3_000;
const SYNC_TIME_RE = /^([01]\d|2[0-3]):([0-5]\d)$/;

type T = (k: LocaleKey, vars?: Record<string, string | number>) => string;

/* ---------- helpers ---------- */

function isErrorKind(k: string | undefined): k is FederationErrorKind {
  return !!k && (FEDERATION_ERROR_KINDS as readonly string[]).includes(k);
}

/** The localized sentence of an upstream failure class. */
function errorKindText(t: T, kind: string | undefined): string {
  return isErrorKind(kind) ? t(`fed.err.${kind}` as LocaleKey) : t("fed.err.unknown");
}

/** A refusal's own text (validation, 4xx) or a localized fallback. */
function errText(e: unknown, fallback: string): string {
  if (e instanceof ApiError && e.status < 500 && e.message) return e.message;
  return fallback;
}

/** Mirrors types.ParseFederationUpstreamURL; returns a locale key or "". */
function urlProblem(raw: string): LocaleKey | "" {
  const v = raw.trim();
  if (!v) return "";
  let u: URL;
  try {
    u = new URL(v);
  } catch {
    return "fed.v.urlInvalid";
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return "fed.v.urlScheme";
  if (!u.hostname) return "fed.v.urlInvalid";
  if (u.username || u.password) return "fed.v.urlCredentials";
  if (u.search || u.hash || v.includes("?") || v.includes("#")) return "fed.v.urlExtra";
  if (u.pathname.includes("/api/v1/federation")) return "fed.v.urlApiPath";
  return "";
}

function timeoutProblem(raw: string): LocaleKey | "" {
  const n = Number(raw);
  if (!raw.trim() || !Number.isInteger(n) || n < 500 || n > 60000) return "fed.v.timeout";
  return "";
}

function keyProblem(raw: string): LocaleKey | "" {
  if (!raw) return "";
  if (raw.includes("••••")) return "fed.v.keyMasked";
  if (raw.length > 512 || /\s/.test(raw)) return "fed.v.keyShape";
  return "";
}

/** The next nightly run of an "HH:MM" Vietnam-time clock. */
function nextNightly(syncTime: string, now = new Date()): Date | null {
  const m = SYNC_TIME_RE.exec(syncTime.trim());
  const p = vnParts(now);
  if (!m || !p) return null;
  // Vietnam is UTC+7 with no daylight saving
  let ts = Date.UTC(p.year, p.month - 1, p.day, Number(m[1]) - 7, Number(m[2]));
  if (ts <= now.getTime()) ts += 86_400_000;
  return new Date(ts);
}

type LinkState = "connected" | "unreachable" | "paused" | "idle" | "unconfigured";

function linkState(s: FederationStatus["upstream"]): LinkState {
  if (!s.configured) return "unconfigured";
  if (s.circuit_open) return "paused";
  const ok = s.last_ok_at ? Date.parse(s.last_ok_at) : 0;
  const err = s.last_error_at ? Date.parse(s.last_error_at) : 0;
  if (err > ok) return "unreachable";
  if (ok > 0) return "connected";
  return "idle";
}

const LINK_PILL: Record<LinkState, string> = {
  connected: "badge-success",
  unreachable: "badge-error",
  paused: "badge-warning",
  idle: "",
  unconfigured: "",
};

const OUTCOME_PILL: Record<string, string> = {
  succeeded: "badge-success",
  failed: "badge-error",
  refused: "badge-warning",
  skipped: "",
};

function triggerLabel(t: T, trigger: string): string {
  return ["manual", "nightly", "boot"].includes(trigger) ? t(`fed.trigger.${trigger}` as LocaleKey) : trigger;
}

function outcomeLabel(t: T, outcome: string): string {
  return ["succeeded", "failed", "refused", "skipped"].includes(outcome) ? t(`fed.outcome.${outcome}` as LocaleKey) : outcome;
}

type Form = { url: string; timeout: string; syncTime: string };

function formFrom(s: FederationSettingsView): Form {
  return { url: s.upstream_url ?? "", timeout: String(s.upstream_timeout_ms ?? 10000), syncTime: s.sync_time || "04:00" };
}

/* ---------- page ---------- */

export default function AdminFederation() {
  const { t } = useT();
  const toast = useToast();
  const [status, setStatus] = useState<FederationStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [denied, setDenied] = useState(false);
  const [loadError, setLoadError] = useState("");

  const refresh = useCallback(
    async (quiet = false) => {
      if (!quiet) setRefreshing(true);
      try {
        const s = await getFederationStatus();
        setStatus(s);
        setLoadError("");
      } catch (e) {
        if (e instanceof ApiError && e.status === 403) setDenied(true);
        else setLoadError(errText(e, t("fed.loadFailed")));
      } finally {
        setLoading(false);
        if (!quiet) setRefreshing(false);
      }
    },
    [t],
  );

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const running = status?.sync?.running === true;

  // 30 s while visible, 3 s while a sync runs; catch up when the tab returns
  useEffect(() => {
    if (!status) return;
    const id = window.setInterval(() => {
      if (!document.hidden) void refresh(true);
    }, running ? SYNC_POLL_MS : STATUS_POLL_MS);
    const onVisible = () => {
      if (!document.hidden) void refresh(true);
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", onVisible);
    };
    // only the cadence matters, not every new status object
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [running, status !== null, refresh]);

  // a run that just ended: say how it went
  const wasRunning = useRef(false);
  useEffect(() => {
    if (wasRunning.current && !running && status?.sync?.last_run) {
      const run = status.sync.last_run;
      if (run.outcome === "succeeded") toast.success(t("fed.syncDone"));
      else toast.error(t("fed.syncEnded", { outcome: outcomeLabel(t, run.outcome) }));
    }
    wasRunning.current = running;
  }, [running, status, t, toast]);

  if (denied) return <DeniedView message={t("fed.denied")} />;
  if (loading) {
    return (
      <ConsolePage>
        <Loading label={t("common.loading")} className="py-12" />
      </ConsolePage>
    );
  }

  return (
    <ConsolePage>
      <div className="max-w-[880px] space-y-5 pb-6">
        <p className="caption text-muted">{t("fed.desc")}</p>
        {loadError && (
          <Notice
            tone="error"
            action={
              <button type="button" className="btn btn-outline btn-sm" onClick={() => void refresh()}>
                {t("common.retry")}
              </button>
            }
          >
            {loadError}
          </Notice>
        )}
        {status && (
          <>
            <UpstreamSettingsCard status={status} onSaved={() => refresh(true)} />
            {status.upstream.configured ? (
              <>
                <LinkStatusCard status={status} refreshing={refreshing} onRefresh={() => void refresh()} />
                <SyncCard status={status} onChanged={(s) => setStatus((prev) => (prev ? { ...prev, sync: s } : prev))} onRefresh={() => refresh(true)} />
              </>
            ) : (
              <div className="card p-5 text-center">
                <div className="text-[14px] font-medium text-ink">{t("fed.standaloneTitle")}</div>
                <p className="caption mt-1 text-muted">{t("fed.standaloneBody")}</p>
              </div>
            )}
          </>
        )}
        <CentralCard />
      </div>
    </ConsolePage>
  );
}

/* ---------- (a) upstream connection ---------- */

function UpstreamSettingsCard({ status, onSaved }: { status: FederationStatus; onSaved: () => Promise<void> }) {
  const { t, locale } = useT();
  const toast = useToast();
  const confirm = useConfirm();
  const settings = status.settings;
  const [base, setBase] = useState<Form>(() => formFrom(settings));
  const [form, setForm] = useState<Form>(() => formFrom(settings));
  const [keyEditing, setKeyEditing] = useState(false);
  const [keyInput, setKeyInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [testing, setTesting] = useState(false);
  const [test, setTest] = useState<FederationProbeResult | null>(null);
  const [testError, setTestError] = useState("");

  /* an edit makes the last connection test stale: its notice goes */
  const clearTest = () => {
    setTest(null);
    setTestError("");
  };
  const editForm = (next: Form) => {
    setForm(next);
    clearTest();
  };

  const keyMasked = settings.upstream_key_set ? settings.upstream_key : "";
  const showKeyInput = !keyMasked || keyEditing;

  const urlErr = urlProblem(form.url);
  const timeoutErr = timeoutProblem(form.timeout);
  const syncErr = SYNC_TIME_RE.test(form.syncTime.trim()) ? "" : ("fed.v.syncTime" as LocaleKey);
  const keyErr = keyProblem(keyInput);
  const invalid = !!(urlErr || timeoutErr || syncErr || keyErr);
  const dirty = JSON.stringify(form) !== JSON.stringify(base) || keyInput !== "";

  const save = async () => {
    if (invalid) return;
    setBusy(true);
    setError("");
    try {
      // one key per call, only what changed: a refusal leaves the rest as it was
      if (form.url.trim() !== base.url.trim()) await updateSystemSetting(K.upstreamURL, form.url.trim().replace(/\/+$/, ""));
      if (keyInput !== "") await updateSystemSetting(K.upstreamKey, keyInput);
      if (form.timeout !== base.timeout) await updateSystemSetting(K.upstreamTimeoutMS, Number(form.timeout));
      if (form.syncTime.trim() !== base.syncTime.trim()) await updateSystemSetting(K.syncTime, form.syncTime.trim());
      const saved: Form = { url: form.url.trim().replace(/\/+$/, ""), timeout: form.timeout, syncTime: form.syncTime.trim() };
      setForm(saved);
      setBase(saved);
      setKeyInput("");
      setKeyEditing(false);
      setTest(null);
      toast.success(t("common.saved"));
    } catch (e) {
      setError(errText(e, t("fed.saveFailed")));
    } finally {
      setBusy(false);
      await onSaved();
    }
  };

  const clearKey = async () => {
    const yes = await confirm({ title: t("fed.keyClear"), message: t("fed.keyClearConfirm"), danger: true, confirmLabel: t("fed.keyClear") });
    if (!yes) return;
    setBusy(true);
    setError("");
    try {
      await updateSystemSetting(K.upstreamKey, "");
      setKeyInput("");
      setKeyEditing(false);
      setTest(null);
      toast.success(t("common.saved"));
    } catch (e) {
      setError(errText(e, t("fed.saveFailed")));
    } finally {
      setBusy(false);
      await onSaved();
    }
  };

  const runTest = async () => {
    setTesting(true);
    setTest(null);
    setTestError("");
    try {
      setTest(await testFederationUpstream());
    } catch (e) {
      setTestError(errText(e, t("fed.testFailed")));
    } finally {
      setTesting(false);
      void onSaved();
    }
  };

  return (
    <section className="card p-5">
      <h3 className="title-sm">{t("fed.upstreamTitle")}</h3>
      <p className="caption mt-1 text-muted">{t("fed.upstreamHelp")}</p>
      {error && (
        <Notice tone="error" className="mt-3">
          <span className="break-words">{error}</span>
        </Notice>
      )}

      <div className="mt-4 grid grid-cols-1 gap-4 sm:grid-cols-2">
        <div className="min-w-0 sm:col-span-2">
          <FieldLabel htmlFor="fed-url">{t("fed.url")}</FieldLabel>
          <input
            id="fed-url"
            className="input w-full"
            value={form.url}
            placeholder="https://trung-uong.example.vn"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={!!urlErr}
            onChange={(e) => editForm({ ...form, url: e.target.value })}
          />
          {urlErr ? <p className="caption mt-1 text-error">{t(urlErr)}</p> : <p className="caption mt-1 text-muted-soft">{t("fed.urlHint")}</p>}
        </div>

        <div className="min-w-0 sm:col-span-2">
          <FieldLabel htmlFor="fed-key">{t("fed.key")}</FieldLabel>
          {showKeyInput ? (
            <div className="flex flex-wrap items-center gap-2">
              <input
                id="fed-key"
                className="input min-w-0 flex-1"
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                value={keyInput}
                placeholder={keyMasked ? t("fed.keyNewPlaceholder") : t("fed.keyPlaceholder")}
                aria-invalid={!!keyErr}
                onChange={(e) => {
                  setKeyInput(e.target.value);
                  clearTest();
                }}
              />
              {keyEditing && (
                <button
                  type="button"
                  className="btn btn-outline btn-sm"
                  disabled={busy}
                  onClick={() => {
                    setKeyEditing(false);
                    setKeyInput("");
                    clearTest();
                  }}
                >
                  {t("common.cancel")}
                </button>
              )}
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-2">
              <code id="fed-key" className="rounded bg-surface-strong px-2 py-1 font-mono text-[12px] text-ink">
                {keyMasked}
              </code>
              <button type="button" className="btn btn-outline btn-sm" disabled={busy} onClick={() => setKeyEditing(true)}>
                {t("fed.keyReplace")}
              </button>
              <button type="button" className="btn btn-tertiary btn-sm text-error" disabled={busy} onClick={() => void clearKey()}>
                {t("fed.keyClear")}
              </button>
            </div>
          )}
          {keyErr ? <p className="caption mt-1 text-error">{t(keyErr)}</p> : <p className="caption mt-1 text-muted-soft">{t("fed.keyHint")}</p>}
        </div>

        <div className="min-w-0">
          <FieldLabel htmlFor="fed-timeout">{t("fed.timeout")}</FieldLabel>
          <input
            id="fed-timeout"
            className="input w-full"
            type="number"
            min={500}
            max={60000}
            step={100}
            value={form.timeout}
            aria-invalid={!!timeoutErr}
            onChange={(e) => editForm({ ...form, timeout: e.target.value })}
          />
          {timeoutErr ? <p className="caption mt-1 text-error">{t(timeoutErr)}</p> : <p className="caption mt-1 text-muted-soft">{t("fed.timeoutHint")}</p>}
        </div>

        <div className="min-w-0">
          <FieldLabel htmlFor="fed-sync-time">{t("fed.syncTime")}</FieldLabel>
          <input
            id="fed-sync-time"
            className="input w-full"
            value={form.syncTime}
            placeholder="04:00"
            inputMode="numeric"
            maxLength={5}
            aria-invalid={!!syncErr}
            onChange={(e) => editForm({ ...form, syncTime: e.target.value })}
          />
          {syncErr ? <p className="caption mt-1 text-error">{t(syncErr)}</p> : <p className="caption mt-1 text-muted-soft">{t("fed.syncTimeHint")}</p>}
        </div>
      </div>

      <div className="mt-5 flex flex-wrap items-center justify-end gap-3">
        <button
          type="button"
          className="btn btn-outline"
          disabled={busy || testing || dirty}
          title={dirty ? t("fed.saveFirst") : undefined}
          onClick={() => void runTest()}
        >
          {testing && <IconRefresh className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />}
          {testing ? t("fed.testing") : t("fed.test")}
        </button>
        <button type="button" className="btn btn-primary" disabled={busy || !dirty || invalid} onClick={() => void save()}>
          {busy ? t("fed.saving") : t("common.save")}
        </button>
      </div>

      {testError && (
        <Notice tone="error" className="mt-3">
          <span className="break-words">{testError}</span>
        </Notice>
      )}
      {test && test.ok && test.health && (
        <Notice tone="success" className="mt-3">
          <span className="block">
            {t("fed.testOk", { version: test.health.server_version || "—", contract: test.health.contract_version })}
          </span>
          <span className="block">
            {t("fed.testCounts", {
              documents: formatCount(test.health.documents, locale),
              relations: formatCount(test.health.relations, locale),
              holdings: formatCount(test.health.holdings, locale),
            })}
          </span>
        </Notice>
      )}
      {test && !test.ok && (
        <Notice tone="error" className="mt-3">
          <span className="block">{errorKindText(t, test.error_kind)}</span>
          {test.error && <span className="caption mt-0.5 block break-words opacity-80">{test.error}</span>}
        </Notice>
      )}
    </section>
  );
}

/* ---------- (b) link status ---------- */

function LinkStatusCard({ status, refreshing, onRefresh }: { status: FederationStatus; refreshing: boolean; onRefresh: () => void }) {
  const { t, locale } = useT();
  const up = status.upstream;
  const state = linkState(up);
  const dt = (v?: string) => (v ? formatDateTime(v, locale) : "—");

  return (
    <section className="card p-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="title-sm">{t("fed.linkTitle")}</h3>
        <button type="button" className="btn btn-outline btn-sm" disabled={refreshing} onClick={onRefresh}>
          <IconRefresh className={`h-3.5 w-3.5 ${refreshing ? "animate-spin motion-reduce:animate-none" : ""}`} /> {t("common.refresh")}
        </button>
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <span className={`badge-pill ${LINK_PILL[state]}`}>{t(`fed.link.${state}` as LocaleKey)}</span>
        {state === "paused" && up.retry_at && <span className="caption text-muted">{t("fed.pausedUntil", { time: dt(up.retry_at) })}</span>}
        {up.url && <code className="caption min-w-0 break-all text-muted-soft">{up.url}</code>}
      </div>
      <dl className="mt-4 grid grid-cols-1 gap-x-6 gap-y-2 text-[13.5px] sm:grid-cols-[max-content_1fr]">
        <dt className="text-muted">{t("fed.lastOk")}</dt>
        <dd className="text-ink">{dt(up.last_ok_at)}</dd>
        <dt className="text-muted">{t("fed.lastError")}</dt>
        <dd className="min-w-0 text-ink">
          {up.last_error_at ? (
            <>
              <span className="block">
                {dt(up.last_error_at)} · {errorKindText(t, up.last_error_kind)}
              </span>
              {up.last_error && <span className="caption block break-words text-muted-soft">{up.last_error}</span>}
            </>
          ) : (
            "—"
          )}
        </dd>
        <dt className="text-muted">{t("fed.versions")}</dt>
        <dd className="text-ink">
          {up.server_version || up.contract_version
            ? t("fed.versionsValue", { version: up.server_version || "—", contract: up.contract_version ?? "—" })
            : "—"}
        </dd>
      </dl>
      <p className="caption mt-3 text-muted-soft">{t("fed.autoRefresh")}</p>
    </section>
  );
}

/* ---------- (c) catalogue sync ---------- */

function SyncCard({
  status,
  onChanged,
  onRefresh,
}: {
  status: FederationStatus;
  onChanged: (s: FederationStatus["sync"]) => void;
  onRefresh: () => Promise<void>;
}) {
  const { t, locale } = useT();
  const confirm = useConfirm();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const sync = status.sync;
  const running = sync?.running === true;
  const lastSuccess = sync?.last_success;
  const lastRun = sync?.last_run;
  const lastRunDiffers = !!lastRun && (!lastSuccess || lastRun.started_at !== lastSuccess.started_at);
  const cat = status.catalogue;
  const next = nextNightly(status.settings.sync_time || "04:00");
  const catalogueUpdated = lastSuccess?.upstream?.catalogue_updated_at;
  const dt = (v?: string | null) => (v ? formatDateTime(v, locale) : "—");

  const start = async (force: boolean) => {
    if (force) {
      const yes = await confirm({ title: t("fed.forceSync"), message: t("fed.forceConfirm"), danger: true, confirmLabel: t("fed.forceSync") });
      if (!yes) return;
    }
    setBusy(true);
    setError("");
    try {
      onChanged(await startFederationSync(force));
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setError(t("fed.syncConflict"));
      else if (e instanceof ApiError && e.status === 400) setError(t("fed.syncNotConfigured"));
      else setError(errText(e, t("fed.syncFailed")));
    } finally {
      setBusy(false);
      await onRefresh();
    }
  };

  return (
    <section className="card p-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="title-sm">{t("fed.syncTitle")}</h3>
        <button type="button" className="btn btn-primary btn-sm" disabled={busy || running} onClick={() => void start(false)}>
          {(busy || running) && <IconRefresh className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />}
          {running ? t("fed.syncRunning") : t("fed.syncNow")}
        </button>
      </div>
      {running && (
        <p className="caption mt-2 text-muted">
          {sync?.running_since ? t("fed.runningSince", { time: dt(sync.running_since) }) : t("fed.runningElsewhere")}
        </p>
      )}
      {error && (
        <Notice tone="error" className="mt-3">
          <span className="break-words">{error}</span>
        </Notice>
      )}

      {/* current catalogue */}
      {cat && (
        <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
          <Stat label={t("fed.cat.documents")} main={cat.local_documents + cat.upstream_documents}
            sub={t("fed.cat.split", { local: formatCount(cat.local_documents, locale), upstream: formatCount(cat.upstream_documents, locale) })} />
          <Stat label={t("fed.cat.relations")} main={cat.local_relations + cat.upstream_relations}
            sub={t("fed.cat.split", { local: formatCount(cat.local_relations, locale), upstream: formatCount(cat.upstream_relations, locale) })} />
          <Stat label={t("fed.cat.holdings")} main={cat.upstream_holdings} sub={t("fed.cat.holdingsHint")} />
        </div>
      )}

      <dl className="mt-4 grid grid-cols-1 gap-x-6 gap-y-2 text-[13.5px] sm:grid-cols-[max-content_1fr]">
        <dt className="text-muted">{t("fed.lastSuccess")}</dt>
        <dd className="text-ink">
          {lastSuccess ? `${dt(lastSuccess.finished_at ?? lastSuccess.started_at)} · ${triggerLabel(t, lastSuccess.trigger)}` : t("fed.never")}
        </dd>
        <dt className="text-muted">{t("fed.catalogueUpdated")}</dt>
        <dd className="text-ink">{dt(catalogueUpdated)}</dd>
        <dt className="text-muted">{t("fed.nextNightly")}</dt>
        <dd className="text-ink">{next ? dt(next.toISOString()) : "—"}</dd>
      </dl>

      {lastSuccess?.stats && (
        <div className="mt-4">
          <div className="caption-uppercase mb-2 text-muted">{t("fed.changes")}</div>
          <ChangesTable run={lastSuccess} />
          {!!lastSuccess.requests_closed && (
            <p className="caption mt-2 text-muted">{t("fed.requestsClosed", { n: formatCount(lastSuccess.requests_closed, locale) })}</p>
          )}
        </div>
      )}

      {lastRunDiffers && lastRun && (
        <div className="mt-4 rounded-lg border border-hairline px-4 py-3">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[14px] font-medium text-ink">{t("fed.lastRun")}</span>
            <span className={`badge-pill ${OUTCOME_PILL[lastRun.outcome] ?? ""}`}>{outcomeLabel(t, lastRun.outcome)}</span>
            <span className="caption text-muted">
              {dt(lastRun.finished_at ?? lastRun.started_at)} · {triggerLabel(t, lastRun.trigger)}
              {lastRun.force ? ` · ${t("fed.forced")}` : ""}
            </span>
          </div>
          {(lastRun.outcome === "failed" || lastRun.outcome === "refused" || lastRun.outcome === "skipped") && (
            <div className="mt-2 text-[13.5px]">
              {lastRun.error_kind && <p className="text-ink">{errorKindText(t, lastRun.error_kind)}</p>}
              {lastRun.error && <p className="caption break-words text-muted">{lastRun.error}</p>}
              {!lastRun.error && !lastRun.error_kind && <p className="caption text-muted">{t("fed.err.unknown")}</p>}
            </div>
          )}
          {lastRun.outcome === "refused" && (
            <Notice
              tone="warning"
              className="mt-3"
              action={
                <button type="button" className="btn btn-outline btn-sm" disabled={busy || running} onClick={() => void start(true)}>
                  {t("fed.forceSync")}
                </button>
              }
            >
              {t("fed.refusedExplain", {
                documents: formatCount(lastRun.downloaded?.documents ?? 0, locale),
                relations: formatCount(lastRun.downloaded?.relations ?? 0, locale),
              })}
            </Notice>
          )}
        </div>
      )}
    </section>
  );
}

function Stat({ label, main, sub }: { label: string; main: number; sub: string }) {
  const { locale } = useT();
  return (
    <div className="min-w-0 rounded-lg border border-hairline px-4 py-3">
      <div className="caption-uppercase text-[10px] text-muted-soft">{label}</div>
      <div className="display-sm mt-1 tabular-nums">{formatCount(main, locale)}</div>
      <div className="caption mt-0.5 text-muted">{sub}</div>
    </div>
  );
}

function ChangesTable({ run }: { run: FederationSyncRun }) {
  const { t, locale } = useT();
  const stats = run.stats;
  if (!stats) return null;
  const rows: { key: string; label: string; c: LegalUpstreamApplyCount }[] = [
    { key: "documents", label: t("fed.cat.documents"), c: stats.documents },
    { key: "relations", label: t("fed.cat.relations"), c: stats.relations },
    { key: "holdings", label: t("fed.cat.holdings"), c: stats.holdings },
  ];
  /* rows this server owns that the sync left alone: shown when there are any */
  const showSkipped = rows.some((r) => (r.c?.skipped_local ?? 0) > 0);
  const cols: { key: keyof LegalUpstreamApplyCount; header: string; muted?: boolean }[] = [
    { key: "inserted", header: t("fed.col.inserted") },
    { key: "updated", header: t("fed.col.updated") },
    { key: "deleted", header: t("fed.col.deleted") },
    { key: "unchanged", header: t("fed.col.unchanged"), muted: true },
    ...(showSkipped ? [{ key: "skipped_local" as const, header: t("fed.col.skippedLocal"), muted: true }] : []),
  ];
  const n = (r: (typeof rows)[number], k: keyof LegalUpstreamApplyCount) => formatCount(r.c?.[k] ?? 0, locale);
  const num = "px-5 py-2.5 text-right tabular-nums text-[13.5px]";
  return (
    <>
      {/* phones: one stacked card per kind, no sideways scroll */}
      <div className="card divide-y divide-hairline shadow-sm sm:hidden">
        {rows.map((r) => (
          <div key={r.key} className="px-4 py-3">
            <div className="text-[13.5px] font-medium text-ink">{r.label}</div>
            <dl className="mt-1.5 grid grid-cols-2 gap-x-4 gap-y-1 text-[13px]">
              {cols.map((c) => (
                <div key={c.key} className="flex min-w-0 items-baseline justify-between gap-2">
                  <dt className="min-w-0 text-muted">{c.header}</dt>
                  <dd className={`tabular-nums ${c.muted ? "text-muted" : "text-ink"}`}>{n(r, c.key)}</dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
      </div>
      <div className="hidden sm:block">
        <DataTable
          minWidth={showSkipped ? "min-w-[600px]" : "min-w-[460px]"}
          columns={[
            { key: "kind", header: t("fed.col.kind") },
            ...cols.map((c) => ({ key: c.key, header: c.header, align: "right" as const })),
          ]}
          rows={rows}
          rowKey={(r) => r.key}
          renderRow={(r) => (
            <>
              <td className="px-5 py-2.5 text-[13.5px] text-ink">{r.label}</td>
              {cols.map((c) => (
                <td key={c.key} className={`${num}${c.muted ? " text-muted" : ""}`}>
                  {n(r, c.key)}
                </td>
              ))}
            </>
          )}
        />
      </div>
    </>
  );
}

/* ---------- this server as an upstream ---------- */

type CentralForm = { rate: string; rerank: string };

function CentralCard() {
  const { t } = useT();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [base, setBase] = useState<CentralForm | null>(null);
  const [form, setForm] = useState<CentralForm>({ rate: "", rerank: "" });

  // loaded on demand, so the page fires nothing but the status GET on mount
  const load = async () => {
    setLoading(true);
    setError("");
    try {
      const [rate, rerank] = await Promise.all([getSystemSetting(K.rateLimitPerMinute), getSystemSetting(K.rerankModelID)]);
      const f = { rate: String(rate.value ?? "120"), rerank: String(rerank.value ?? "") };
      setBase(f);
      setForm(f);
    } catch (e) {
      setError(errText(e, t("fed.loadFailed")));
    } finally {
      setLoading(false);
    }
  };

  const toggle = () => {
    const next = !open;
    setOpen(next);
    if (next && !base && !loading) void load();
  };

  const rateN = Number(form.rate);
  const rateErr = !form.rate.trim() || !Number.isInteger(rateN) || rateN < 0;
  const dirty = !!base && (form.rate !== base.rate || form.rerank.trim() !== base.rerank.trim());

  const save = async () => {
    if (!base || rateErr) return;
    setBusy(true);
    setError("");
    try {
      if (form.rate !== base.rate) await updateSystemSetting(K.rateLimitPerMinute, rateN);
      if (form.rerank.trim() !== base.rerank.trim()) await updateSystemSetting(K.rerankModelID, form.rerank.trim());
      const saved = { rate: String(rateN), rerank: form.rerank.trim() };
      setBase(saved);
      setForm(saved);
      toast.success(t("common.saved"));
    } catch (e) {
      setError(errText(e, t("fed.saveFailed")));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="card p-5">
      <h3 className="title-sm">{t("fed.centralTitle")}</h3>
      <p className="caption mt-1 text-muted">
        {t("fed.centralBody")}{" "}
        <Link href={API_KEYS_HREF} className="underline hover:text-ink">
          {t("fed.centralKeysLink")}
        </Link>
      </p>
      <button type="button" className="btn btn-outline btn-sm mt-3" aria-expanded={open} onClick={toggle}>
        {open ? t("fed.centralHide") : t("fed.centralEdit")}
      </button>
      {open && (
        <div className="mt-4">
          {error && (
            <Notice
              tone="error"
              className="mb-3"
              action={
                !base ? (
                  <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()}>
                    {t("common.retry")}
                  </button>
                ) : undefined
              }
            >
              <span className="break-words">{error}</span>
            </Notice>
          )}
          {loading && <Loading label={t("common.loading")} className="py-4" />}
          {base && (
            <>
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div className="min-w-0">
                  <FieldLabel htmlFor="fed-rate">{t("fed.rateLimit")}</FieldLabel>
                  <input id="fed-rate" className="input w-full" type="number" min={0} step={1} value={form.rate}
                    aria-invalid={rateErr} onChange={(e) => setForm({ ...form, rate: e.target.value })} />
                  {rateErr ? <p className="caption mt-1 text-error">{t("fed.v.rateLimit")}</p> : <p className="caption mt-1 text-muted-soft">{t("fed.rateLimitHint")}</p>}
                </div>
                <div className="min-w-0">
                  <FieldLabel htmlFor="fed-rerank">{t("fed.rerankModel")}</FieldLabel>
                  <input id="fed-rerank" className="input w-full" value={form.rerank} autoComplete="off" spellCheck={false}
                    onChange={(e) => setForm({ ...form, rerank: e.target.value })} />
                  <p className="caption mt-1 text-muted-soft">{t("fed.rerankModelHint")}</p>
                </div>
              </div>
              <div className="mt-4 flex justify-end">
                <button type="button" className="btn btn-primary" disabled={busy || !dirty || rateErr} onClick={() => void save()}>
                  {busy ? t("fed.saving") : t("common.save")}
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </section>
  );
}
