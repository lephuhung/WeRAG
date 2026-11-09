/* Server federation, SuperAdmin side (internal/handler/federation_admin.go):
 * this server's link to its upstream (central) server — link state, a
 * connection test and the legal catalogue sync. The federation.* settings
 * themselves are written through the generic system settings API
 * (lib/api/system.ts updateSystemSetting). */
import { apiGet, apiPost } from "@/lib/api-client";

/** Classes of an upstream failure (types.FederationErr*), plus "disabled"
 * (no upstream configured) from the test/probe. */
export type FederationErrorKind =
  | "network"
  | "timeout"
  | "server_error"
  | "rate_limited"
  | "key_rejected"
  | "bad_response"
  | "client_error"
  | "disabled"
  | "circuit_open";

export const FEDERATION_ERROR_KINDS: readonly FederationErrorKind[] = [
  "network",
  "timeout",
  "server_error",
  "rate_limited",
  "key_rejected",
  "bad_response",
  "client_error",
  "disabled",
  "circuit_open",
];

/** types.FederationHealth: what the upstream reports about itself. */
export interface FederationHealth {
  contract_version: number;
  server_version: string;
  server_commit?: string;
  documents: number;
  relations: number;
  holdings: number;
  catalogue_updated_at?: string | null;
  server_time?: string;
}

/** types.FederationUpstreamStatus */
export interface FederationUpstreamStatus {
  configured: boolean;
  url?: string;
  last_ok_at?: string;
  last_error_at?: string;
  last_error?: string;
  last_error_kind?: string;
  circuit_open: boolean;
  retry_at?: string;
  contract_version?: number;
  server_version?: string;
}

/** One live Health call (POST /test, GET /status?probe=1). */
export interface FederationProbeResult {
  ok: boolean;
  health?: FederationHealth;
  error?: string;
  error_kind?: string;
}

export interface FederationSyncCounts {
  documents: number;
  relations: number;
  holdings: number;
}

export interface FederationSyncUpstream {
  contract_version: number;
  server_version?: string;
  server_commit?: string;
  catalogue_updated_at?: string;
  counts: FederationSyncCounts;
}

/** types.LegalUpstreamApplyCount */
export interface LegalUpstreamApplyCount {
  inserted: number;
  updated: number;
  unchanged: number;
  deleted: number;
  skipped_local: number;
  skipped_missing: number;
}

/** types.LegalUpstreamApplyStats */
export interface LegalUpstreamApplyStats {
  documents: LegalUpstreamApplyCount;
  relations: LegalUpstreamApplyCount;
  holdings: LegalUpstreamApplyCount;
}

export type FederationSyncTrigger = "manual" | "nightly" | "boot";
export type FederationSyncOutcome = "succeeded" | "failed" | "refused" | "skipped";

/** types.FederationSyncRun */
export interface FederationSyncRun {
  trigger: FederationSyncTrigger | string;
  force?: boolean;
  started_at: string;
  finished_at?: string;
  outcome: FederationSyncOutcome | string;
  /** Vietnamese reason of a failed, refused or skipped run. */
  error?: string;
  error_kind?: string;
  attempts: number;
  downloaded: FederationSyncCounts;
  upstream?: FederationSyncUpstream;
  stats?: LegalUpstreamApplyStats;
  requests_closed?: number;
}

/** types.FederationSyncState */
export interface FederationSyncState {
  last_run?: FederationSyncRun;
  last_success?: FederationSyncRun;
  last_nightly_slot?: string;
  running: boolean;
  running_since?: string;
}

/** types.LegalOriginCounts */
export interface LegalOriginCounts {
  local_documents: number;
  upstream_documents: number;
  local_relations: number;
  upstream_relations: number;
  upstream_holdings: number;
}

/** The federation.* settings as the status route returns them. */
export interface FederationSettingsView {
  upstream_url: string;
  /** Masked ("••••••••" + last 4 characters), "" when unset. */
  upstream_key: string;
  upstream_key_set: boolean;
  upstream_timeout_ms: number;
  /** "HH:MM", Vietnam time. */
  sync_time: string;
}

export interface FederationStatus {
  upstream: FederationUpstreamStatus;
  probe?: FederationProbeResult;
  sync: FederationSyncState | null;
  catalogue: LegalOriginCounts | null;
  settings: FederationSettingsView;
}

/** System settings keys of the federation (internal/types/federation*.go). */
export const FEDERATION_SETTING_KEYS = {
  upstreamURL: "federation.upstream_url",
  upstreamKey: "federation.upstream_key",
  upstreamTimeoutMS: "federation.upstream_timeout_ms",
  syncTime: "federation.sync_time",
  /** Central side: requests per minute one downstream key may make. */
  rateLimitPerMinute: "federation.rate_limit_per_minute",
  /** Central side: rerank model used to order passages for downstream servers. */
  rerankModelID: "federation.rerank_model_id",
} as const;

const BASE = "/api/v1/system/admin/federation";

/** GET /status; probe=true calls the upstream's health once (bypassing the
 * circuit breaker). */
export function getFederationStatus(probe = false): Promise<FederationStatus> {
  return apiGet<{ success: boolean; data: FederationStatus }>(`${BASE}/status${probe ? "?probe=1" : ""}`).then((r) => r.data);
}

/** POST /test — always 200; the result carries ok or a classified error. */
export function testFederationUpstream(): Promise<FederationProbeResult> {
  return apiPost<{ success: boolean; data: FederationProbeResult }>(`${BASE}/test`, {}).then((r) => r.data);
}

/** POST /sync — starts a run in the background. 409 while one runs, 400
 * when no upstream is configured (thrown as ApiError). */
export function startFederationSync(force = false): Promise<FederationSyncState> {
  return apiPost<{ success: boolean; data: FederationSyncState }>(`${BASE}/sync`, force ? { force: true } : {}).then((r) => r.data);
}
