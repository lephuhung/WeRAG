/* SuperAdmin monitor of the legal data workers: the nightly vbpl.vn sync
 * (container vbpl-sync: crawl → import → MinIO push), the Party documents
 * sync (container dcs-sync, every 4 hours: fetch → build → upload), the backend's
 * auto-ingest and expired-retention workers, the queues they drain and the
 * push activity of the legal feeds (TVPL extension, Party documents).
 * Read only. Backend: /api/v1/system/legal-sync — SuperAdmin-only. */
import { apiGet, type ApiEnvelope } from "@/lib/api-client";

export type LegalSyncWorker =
  | "vbpl_sync"
  | "dcs_sync"
  | "auto_ingest"
  | "expired_retention"
  | "image_check"
  | "invariants";
export type LegalSyncRunStatus = "running" | "ok" | "failed";
export type LegalSyncHealth = "ok" | "unknown" | "warning" | "error";
export type LegalSyncReason =
  | "no_runs"
  | "last_failed"
  | "stale"
  | "running_long"
  | "no_heartbeat"
  | "starting"
  | "heartbeat_stale"
  | "tick_error"
  | "not_started"
  | "silent"
  | "image_stale";

/** Timing of one step of a run (RFC 3339, UTC). */
export interface LegalSyncStepTiming {
  started_at?: string;
  finished_at?: string;
}

/** A run's summary: counts by step ("crawl", "import") or the worker's own
 * keys, the step timings under "steps", and for the sync its "schedule". */
export type LegalSyncSummary = Record<string, unknown> & {
  steps?: Record<string, LegalSyncStepTiming>;
  schedule?: string;
};

/** One copy named by a data check's lists. */
export interface LegalInvariantItem {
  id: string;
  title?: string;
}

/** The snapshot of the daily data check (worker invariants, summary
 * "snapshot"): counts keyed relations.list, relations.text.<source>,
 * catalogue.<source>, kb.<id>.readable|in_progress|failed|approved_links,
 * copies.*, links.*, provisions.*, candidates.<status>,
 * requests.<status>.<source>; kbs names the KB ids. */
export interface LegalInvariantSnapshot {
  counts: Record<string, number>;
  kbs?: Record<string, string>;
  failed_copies?: LegalInvariantItem[];
  stuck_copies?: LegalInvariantItem[];
  dangling_knowledge?: string[];
  dangling_catalogue?: string[];
  dangling_superseded?: string[];
}

/** The previous check a data check compared with (summary "previous"). */
export interface LegalInvariantPrevious {
  run_id: number;
  at: string;
  counts: Record<string, number>;
}

export interface LegalSyncRun {
  id: number;
  worker: LegalSyncWorker;
  status: LegalSyncRunStatus;
  step: string;
  started_at: string;
  finished_at: string | null;
  summary: LegalSyncSummary | null;
  error: string;
  /** last sign of life of the run */
  heartbeat_at?: string | null;
}

export interface LegalSyncWorkerStatus {
  worker: LegalSyncWorker;
  /** container: deploy/vbpl-sync or deploy/dcs-sync, seen through its runs; backend: a
   * goroutine of the server, with a heartbeat. */
  kind: "container" | "backend";
  last: LegalSyncRun | null;
  last_ok: LegalSyncRun | null;
  /** while the sync runs: its previous finished run */
  last_finished?: LegalSyncRun | null;
  schedule?: string;
  /** the worker's alert is silenced on its own (legal.sync_alert.disabled_workers) */
  alert_muted?: boolean;
  /** a container's thresholds: stale after, stuck after (hours) */
  stale_after_hours?: number;
  long_run_hours?: number;
  interval_seconds?: number;
  last_tick_at?: string;
  last_error?: string;
  last_error_at?: string;
  /** a backend worker's passes have failed since then */
  failing_since?: string;
  /** vbpl_sync: the importer revision / commit its newest run recorded
   * (absent: an image older than the stamp) and the backend's revision */
  importer_revision?: number;
  image_commit?: string;
  source_revision?: number;
  health: LegalSyncHealth;
  reasons: LegalSyncReason[];
}

export interface LegalSyncQueues {
  auto_ingest: number;
  auto_ingest_retrying: number;
  requested: number;
  /** open requests by source: vbpl_no_text (the sync), dangcongsan_no_text,
   * feed:tvpl, catalogue (a user's question) … */
  requested_by_source: Record<string, number>;
  retention_days: number;
  retention_waiting: number;
  retention_due: number;
  retention_next_due?: string;
}

export interface LegalFeedActivity {
  feed: string;
  last_at: string | null;
  last_24h: number;
  last_7d: number;
  last_30d: number;
  /** push_full, push_links, push_catalogue, push_draft … over 7 days */
  by_action: Record<string, number>;
}

export interface LegalSyncStatus {
  now: string;
  /** the legal_sync_alert digest is kept (system setting legal.sync_alert.enabled) */
  alerts_enabled: boolean;
  workers: LegalSyncWorkerStatus[];
  queues: LegalSyncQueues;
  feeds: LegalFeedActivity[];
}

export function getLegalSyncStatus(): Promise<ApiEnvelope<LegalSyncStatus>> {
  return apiGet("/api/v1/system/legal-sync/status");
}

export function listLegalSyncRuns(params: {
  worker?: LegalSyncWorker | "";
  limit?: number;
}): Promise<ApiEnvelope<{ items: LegalSyncRun[] }>> {
  const q = new URLSearchParams();
  if (params.worker) q.set("worker", params.worker);
  if (params.limit) q.set("limit", String(params.limit));
  const qs = q.toString();
  return apiGet(`/api/v1/system/legal-sync/runs${qs ? `?${qs}` : ""}`);
}

/** One document a nightly vbpl.vn sync added to the catalogue. */
export interface LegalSyncNightlyDocument {
  id: string;
  document_number: string;
  title: string;
  doc_type: string;
  issuer?: string;
  issued_on?: string;
  status?: string;
}

/** One catalogued document whose validity a nightly import changed
 * (dates yyyy-mm-dd, empty when unknown). */
export interface LegalSyncValidityChange {
  id: string;
  document_number: string;
  title: string;
  doc_type?: string;
  issued_on?: string;
  old_status: string;
  new_status: string;
  old_effective_on?: string;
  effective_on?: string;
  old_expired_on?: string;
  expired_on?: string;
}

/** The result of one nightly vbpl.vn sync run: the documents new in the
 * catalogue (all counted, by type; the newest issued listed) and the run's
 * counts of what it queued and updated. */
export interface LegalSyncNightly {
  run_id: number;
  status: LegalSyncRunStatus;
  step: string;
  started_at: string;
  finished_at?: string | null;
  /** last line of a failed run's output */
  error?: string;
  new_documents: number;
  /** by document type ("" = unknown) */
  new_by_type: Record<string, number>;
  documents: LegalSyncNightlyDocument[];
  queued_auto_ingest: number;
  queued_text_changed: number;
  queued_no_full_text: number;
  validity_updated: number;
  relations_added: number;
  relations_removed: number;
  fetch_failed: number;
  /** catalogue size after the import (0 when the run did not import) */
  catalogue_size: number;
  /** the run recorded which documents changed validity (importer revision
   * 9+); false: the lists below are unknown, not empty */
  validity_recorded: boolean;
  /** documents whose status (or a date) was adjusted, and those that became
   * fully expired; the lists name the newest issued of them */
  validity_changed: number;
  expired: number;
  changed_documents: LegalSyncValidityChange[];
  expired_documents: LegalSyncValidityChange[];
}

export function listLegalSyncNightly(params: {
  limit?: number;
  docs?: number;
}): Promise<ApiEnvelope<{ items: LegalSyncNightly[] }>> {
  const q = new URLSearchParams();
  if (params.limit) q.set("limit", String(params.limit));
  if (params.docs !== undefined) q.set("docs", String(params.docs));
  const qs = q.toString();
  return apiGet(`/api/v1/system/legal-sync/nightly${qs ? `?${qs}` : ""}`);
}
