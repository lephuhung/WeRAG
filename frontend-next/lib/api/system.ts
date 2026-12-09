/* Ported from frontend/src/api/system/index.ts.
 * Note the old axios layer unwrapped response.data AND attached
 * $httpStatus — request() in api-client.ts reproduces both.
 */
import { apiDel, apiGet, apiPatch, apiPost, apiPut, apiUpload, type ApiError } from "@/lib/api-client";
import type {
  CreatedTenantAPIKey,
  TenantAPIKey,
  TenantAPIKeyCapability,
  TenantRole,
} from "./tenants";
import {
  auditLogQueryString,
  type AuditLog,
  type AuditAction,
  type AuditOutcome,
  type ListAuditLogParams,
  type ListAuditLogResponse,
} from "./audit";
import type { KnowledgeProcessOverrides } from "./knowledge";

export type { AuditLog, AuditAction, AuditOutcome, ListAuditLogParams, ListAuditLogResponse };

// ---- system-wide parse defaults ---------------------------------------------------

/* system_settings key holding the platform-wide default parse configuration.
 * Read/write for SystemAdmins goes through the generic settings endpoints;
 * members read the resolved value via GET /system/parse-defaults. */
export const PARSE_DEFAULTS_SETTING_KEY = "knowledge.parse_defaults";

/* system_settings key holding the platform-wide UI theme ("elevenlabs" |
 * "anthropic"). SuperAdmin writes it in Settings → General; every user (and
 * the Word add-in) reads the resolved value via GET /system/ui-theme. */
export const SYSTEM_UI_THEME_KEY = "ui.theme";

/* Platform-wide default parse settings published by a SystemAdmin. When
 * `enabled` is true the backend ignores per-upload process_config and resolves
 * every parse against these overrides merged over the KB config — uploads and
 * reparses run immediately without the parse-settings dialog. */
export type SystemParseDefaults = KnowledgeProcessOverrides & { enabled: boolean };

export function getSystemParseDefaults(): Promise<SystemParseDefaults> {
  return apiGet<{ success: boolean; data?: SystemParseDefaults }>(
    "/api/v1/system/parse-defaults",
  ).then((r) => r.data ?? { enabled: false });
}

// ---- platform API keys ---------------------------------------------------------

export interface CreatePlatformAPIKeyPayload {
  name: string;
  capabilities: TenantAPIKeyCapability[];
  expires_at_unix?: number;
}

export function listPlatformAPIKeys(): Promise<{ success: boolean; data?: TenantAPIKey[] }> {
  return apiGet("/api/v1/system/admin/api-keys");
}

export function createPlatformAPIKey(
  payload: CreatePlatformAPIKeyPayload,
): Promise<{ success: boolean; data?: CreatedTenantAPIKey }> {
  return apiPost("/api/v1/system/admin/api-keys", payload);
}

export function deletePlatformAPIKey(keyId: number): Promise<{ success: boolean }> {
  return apiDel(`/api/v1/system/admin/api-keys/${keyId}`);
}

// ---- system info / capabilities --------------------------------------------------

export interface SystemInfo {
  version: string;
  edition?: string;
  commit_id?: string;
  build_time?: string;
  go_version?: string;
  keyword_index_engine?: string;
  vector_store_engine?: string;
  graph_database_engine?: string;
  minio_enabled?: boolean;
  db_version?: string;
  /** Human-readable error when startup migration failed — surface a
   * troubleshooting banner (docs/migration-troubleshooting.md). */
  db_migration_error?: string;
  /** Server process boot time (RFC3339, UTC). */
  started_at?: string;
  /** Seconds since process start. */
  uptime_seconds?: number;
}

export interface DeploymentCapability {
  supported: boolean;
  reason?: string;
}

export interface DeploymentCapabilitiesResponse {
  edition: string;
  capabilities: Record<string, DeploymentCapability>;
}

export function getDeploymentCapabilities(): Promise<{ data: DeploymentCapabilitiesResponse }> {
  return apiGet("/api/v1/system/capabilities");
}

export interface PlaceholderDefinition {
  name: string;
  label: string;
  description: string;
}

export interface PromptTemplate {
  id: string;
  name: string;
  description: string;
  content: string;
  user?: string;
  has_knowledge_base?: boolean;
  has_web_search?: boolean;
  default?: boolean;
  mode?: string;
}

export interface PromptTemplatesConfig {
  system_prompt: PromptTemplate[];
  context_template: PromptTemplate[];
  // Rewrite templates — each template carries both content (system) + user fields
  rewrite: PromptTemplate[];
  // Fallback templates — fixed responses + model fallback prompts (mode: "model")
  fallback: PromptTemplate[];
  generate_session_title?: PromptTemplate[];
  generate_summary?: PromptTemplate[];
  keywords_extraction?: PromptTemplate[];
  chat_summary?: PromptTemplate[];
  agent_system_prompt?: PromptTemplate[];
  intent_prompts?: PromptTemplate[];
}

export function getSystemInfo(): Promise<{ data: SystemInfo }> {
  return apiGet("/api/v1/system/info");
}

export function getPromptTemplates(): Promise<{ data: PromptTemplatesConfig }> {
  return apiGet("/api/v1/tenants/kv/prompt-templates");
}

// ---- parser engines ---------------------------------------------------------------

export interface ParserEngineInfo {
  Name: string;
  Description: string;
  FileTypes: string[];
  Available?: boolean;
  UnavailableReason?: string;
}

/* Parser engine config — connection params live on the workspace; chat
 * attachment parse strategy is configured on the agent. */
export interface ParserEngineConfig {
  docreader_addr?: string;
  docreader_transport?: string;
  // PaddleOCR-VL self-hosted, or an OpenAI-compatible OCR model (vLLM)
  // when the endpoint ends in /v1 or paddleocr_vl_api is "openai"
  paddleocr_vl_endpoint?: string;
  paddleocr_vl_api?: string; // "" (auto) | layout | openai
  paddleocr_vl_model?: string;
  paddleocr_vl_api_key?: string;
  paddleocr_vl_prompt?: string;
  paddleocr_vl_vllm_xargs?: string;
  paddleocr_vl_repetition_penalty?: string;
  paddleocr_vl_use_seal_recognition?: boolean | null;
  paddleocr_vl_use_chart_recognition?: boolean | null;
}

export interface ParserEnginesResponse {
  data: ParserEngineInfo[];
  docreader_addr?: string;
  /** Transport: grpc | http, decided by server env/config. */
  docreader_transport?: string;
  connected?: boolean;
}

export function getParserEngines(): Promise<ParserEnginesResponse> {
  return apiGet("/api/v1/system/parser-engines");
}

/** Probe availability with the currently typed params (not saved). */
export function checkParserEngines(config: ParserEngineConfig): Promise<ParserEnginesResponse> {
  return apiPost("/api/v1/system/parser-engines/check", config);
}

export function getParserEngineConfig(): Promise<{ data: ParserEngineConfig }> {
  return apiGet("/api/v1/tenants/kv/parser-engine-config");
}

export function updateParserEngineConfig(
  config: ParserEngineConfig,
): Promise<{ data: ParserEngineConfig }> {
  return apiPut("/api/v1/tenants/kv/parser-engine-config", config);
}

export function reconnectDocReader(addr: string): Promise<ParserEnginesResponse & { msg?: string }> {
  return apiPost("/api/v1/system/docreader/reconnect", { addr });
}

// ---- storage engines (workspace-scoped) --------------------------------------------

export interface StorageEngineConfig {
  default_provider: string; // "local" | "minio"
  local: { path_prefix: string };
  minio: {
    mode: string;
    endpoint: string;
    access_key_id: string;
    secret_access_key: string;
    bucket_name: string;
    use_ssl: boolean;
    path_prefix: string;
  };
}

export interface StorageEngineStatusItem {
  name: string;
  allowed?: boolean;
  available: boolean;
  description: string;
}

export interface GetStorageEngineStatusResponse {
  engines: StorageEngineStatusItem[];
  allowed_providers?: string[];
  minio_env_available: boolean;
}

export function getStorageEngineConfig(): Promise<{ data: StorageEngineConfig }> {
  return apiGet("/api/v1/tenants/kv/storage-engine-config");
}

export function updateStorageEngineConfig(
  config: StorageEngineConfig,
): Promise<{ data: StorageEngineConfig }> {
  return apiPut("/api/v1/tenants/kv/storage-engine-config", config);
}

export function getStorageEngineStatus(): Promise<{ data: GetStorageEngineStatusResponse }> {
  return apiGet("/api/v1/system/storage-engine-status");
}

export interface StorageCheckRequest {
  provider: string;
  minio?: StorageEngineConfig["minio"];
}

export interface StorageCheckResponse {
  ok: boolean;
  message: string;
  bucket_created?: boolean;
}

export function checkStorageEngine(
  req: StorageCheckRequest,
): Promise<{ data: StorageCheckResponse }> {
  return apiPost("/api/v1/system/storage-engine-check", req);
}

// ---- system admin management ---------------------------------------------------------

export interface SystemUserMembership {
  tenant_id: number;
  tenant_name: string;
  role: TenantRole;
}

export interface SystemAdminUser {
  id: string;
  username: string;
  email: string;
  avatar?: string;
  is_active: boolean;
  is_system_admin: boolean;
  /** When the address was confirmed; null = not yet. Only the user list
   * (/system/admin/users) carries it. */
  email_verified_at?: string | null;
  /** Last successful sign-in (not a token refresh); null = never. Only the
   * user list (/system/admin/users) carries it. */
  last_login_at?: string | null;
  memberships?: SystemUserMembership[];
  /** Profile answers; work_unit is the đơn vị công tác given at sign-up. */
  preferences?: { work_unit?: string; [key: string]: unknown };
  created_at: string;
  updated_at: string;
}

export interface ListSystemAdminsResponse {
  total: number;
  admins: SystemAdminUser[];
}

export interface PromoteUserToSystemAdminRequest {
  /** UUID of the user to promote. Optional; supply this OR `email`. */
  user_id?: string;
  /** Email of the user to promote. Optional; supply this OR `user_id`. */
  email?: string;
}

/* Identify the target by user_id (API clients) or email (the UI path);
 * user_id wins when both are set. The handler returns the updated UserInfo
 * directly as the body — no {data: ...} wrapping. */
export function promoteUserToSystemAdmin(
  req: PromoteUserToSystemAdminRequest,
): Promise<SystemAdminUser> {
  return apiPost("/api/v1/system/admin/promote", req);
}

export function revokeSystemAdmin(userId: string): Promise<SystemAdminUser> {
  return apiPost("/api/v1/system/admin/revoke", { user_id: userId });
}

/** Returns {total, admins[]} directly — no {data: ...} wrapping. */
export function listSystemAdmins(params?: {
  offset?: number;
  limit?: number;
}): Promise<ListSystemAdminsResponse> {
  const qs = new URLSearchParams();
  if (params?.offset != null) qs.set("offset", String(params.offset));
  if (params?.limit != null) qs.set("limit", String(params.limit));
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return apiGet(`/api/v1/system/admin/list${suffix}`);
}

export interface ListSystemUsersResponse {
  total: number;
  users: SystemAdminUser[];
}

/** Account state of the user list: locked, address not confirmed, or
 * active (confirmed and not locked). */
export type SystemUserStatus = "active" | "unverified" | "disabled";

/** Filters of the user list: an account state, or "idle" = not locked and
 * no sign-in for 90 days (never signed in counts from the creation). */
export type SystemUserFilter = SystemUserStatus | "idle";

export function systemUserStatus(u: Pick<SystemAdminUser, "is_active" | "email_verified_at">): SystemUserStatus {
  if (!u.is_active) return "disabled";
  return u.email_verified_at ? "active" : "unverified";
}

/* GET /api/v1/system/admin/users — every account (admins + regular
 * users), not just the admin subset. `q` filters username/email
 * server-side, `status` the account state. Returns {total, users[]}
 * directly. SystemAdmin only. */
export function listSystemUsers(params?: {
  offset?: number;
  limit?: number;
  q?: string;
  status?: SystemUserFilter;
}): Promise<ListSystemUsersResponse> {
  const qs = new URLSearchParams();
  if (params?.offset != null) qs.set("offset", String(params.offset));
  if (params?.limit != null) qs.set("limit", String(params.limit));
  if (params?.q) qs.set("q", params.q);
  if (params?.status) qs.set("status", params.status);
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return apiGet(`/api/v1/system/admin/users${suffix}`);
}

/* PUT /api/v1/system/admin/tenants/:tenant_id/members/:user_id — change a
 * user's role inside any workspace (SystemAdmin only; does not require the
 * caller to be Owner of that tenant). The backend still rejects demoting
 * the last owner. */
export function updateSystemUserRole(
  tenantId: number,
  userId: string,
  role: TenantRole,
): Promise<{ success: boolean }> {
  return apiPut(`/api/v1/system/admin/tenants/${tenantId}/members/${userId}`, { role });
}

export interface ResetUserPasswordRequest {
  email: string;
  new_password: string;
}

/* Replace another user's password and revoke all their active sessions.
 * SystemAdmin only; the backend rejects resetting the caller's own password. */
export function resetUserPassword(req: ResetUserPasswordRequest): Promise<{ message: string }> {
  return apiPost("/api/v1/system/admin/users/reset-password", req);
}

/* PUT /api/v1/system/admin/users/:id/active — lock (false) or unlock an
 * account. Locking signs the account out everywhere at once. The backend
 * refuses locking yourself (code CANNOT_LOCK_SELF) and the last active
 * SuperAdmin (LAST_ACTIVE_SUPERADMIN). Returns the updated row. */
export function setSystemUserActive(
  userId: string,
  isActive: boolean,
  reason?: string,
): Promise<SystemAdminUser> {
  return apiPut(`/api/v1/system/admin/users/${encodeURIComponent(userId)}/active`, {
    is_active: isActive,
    ...(reason ? { reason } : {}),
  });
}

/* POST …/verify-email — mark the address as confirmed. Returns the row. */
export function verifySystemUserEmail(userId: string): Promise<SystemAdminUser> {
  return apiPost(`/api/v1/system/admin/users/${encodeURIComponent(userId)}/verify-email`, {});
}

/* POST …/resend-verification — mail a fresh activation link. Errors carry
 * code EMAIL_NOT_CONFIGURED (503), EMAIL_RESEND_TOO_SOON (429),
 * EMAIL_ALREADY_VERIFIED or ACCOUNT_LOCKED (400). */
export function resendSystemUserVerification(userId: string): Promise<{ success: boolean }> {
  return apiPost(`/api/v1/system/admin/users/${encodeURIComponent(userId)}/resend-verification`, {});
}

export interface CreateSystemUserRequest {
  /** 2-50 characters. */
  username: string;
  email: string;
  /** Omit (or null) to have the server mint a random password, returned
   * exactly once in `generated_password`. A provided value — including ""
   * — is subject to password policy. */
  password?: string;
}

export interface CreateSystemUserResponse {
  user: SystemAdminUser;
  /** Present only when `password` was omitted: the server-minted plaintext,
   * returned exactly once. */
  generated_password?: string;
}

export interface CreateSystemUserResult extends CreateSystemUserResponse {
  /** True on HTTP 201 (created); false on the idempotent 200 retry. */
  created: boolean;
}

export async function createSystemUser(
  req: CreateSystemUserRequest,
): Promise<CreateSystemUserResult> {
  const response = await apiPost<CreateSystemUserResponse>(
    "/api/v1/system/admin/users/create",
    req,
  );
  return { ...response, created: (response as { $httpStatus?: number }).$httpStatus === 201 };
}

// ---- system settings (P1) -------------------------------------------------------------

/* Mirrors backend types.SystemSetting. `value` is unknown because the JSONB
 * column can hold int / string / bool depending on `value_type` — narrow
 * via that field. New fields must also land in types/system_setting.go. */
export interface SystemSettingItem {
  id: number;
  key: string;
  /** Raw JSON value — narrow via value_type before rendering. */
  value: unknown;
  value_type: "int" | "string" | "bool" | "string_list" | "json";
  category: string;
  description: string;
  /** True for secret keys (billing.webhook_secret): `value` is masked to
   * "••••••••" + its last 4 characters, "" when unset. */
  is_secret: boolean;
  /** P3+ — currently always false. May show "needs restart" badge when true. */
  requires_restart: boolean;
  last_modified_by: string;
  /* Display label resolved from last_modified_by (UUID) server-side —
   * username when known, email as fallback. Empty for virtual rows never
   * persisted; the UI then falls back to the UUID prefix. */
  last_modified_by_name?: string;
  created_at: string;
  updated_at: string;
  /** Constrained values for `value`, populated from the in-code registry;
   * absent/empty means free-form (render an input, not a select). */
  enum?: string[];
}

export function listSystemSettings(): Promise<SystemSettingItem[]> {
  return apiGet("/api/v1/system/admin/settings");
}

export function getSystemSetting(key: string): Promise<SystemSettingItem> {
  return apiGet(`/api/v1/system/admin/settings/${encodeURIComponent(key)}`);
}

/* The backend validates value against the registry-declared value_type and
 * rejects mismatches with 400. Successful updates emit an audit row
 * (system.setting_changed) carrying old/new values. */
export function updateSystemSetting(key: string, value: unknown): Promise<SystemSettingItem> {
  return apiPut(`/api/v1/system/admin/settings/${encodeURIComponent(key)}`, { value });
}

/* Outgoing email (SMTP) settings, edited on the SuperAdmin "Email" page.
 * The password is a secret: reads return it masked ("••••••••"). */
export const EMAIL_SETTING_KEYS = {
  enabled: "email.smtp_enabled",
  host: "email.smtp_host",
  port: "email.smtp_port",
  username: "email.smtp_username",
  password: "email.smtp_password",
  fromAddress: "email.smtp_from_address",
  fromName: "email.smtp_from_name",
  security: "email.smtp_security",
} as const;

export type SMTPSecurity = "none" | "starttls" | "tls";

export interface EmailTestResult {
  sent: boolean;
  /** The SuperAdmin address the test went to. */
  to: string;
  /** The SMTP error text when the send failed. */
  error?: string;
}

/** Sends a test email to the signed-in SuperAdmin with the saved SMTP settings. */
export function sendTestEmail(): Promise<EmailTestResult> {
  return apiPost("/api/v1/system/admin/email/test", {});
}

/* The system alert bot on Telegram (SuperAdmin "Telegram" page). The
 * token is a secret: reads return it masked. */
export const TELEGRAM_SETTING_KEYS = {
  enabled: "telegram_alerts.enabled",
  token: "telegram_alerts.bot_token",
  muted: "telegram_alerts.muted_kinds",
} as const;

export type TelegramAlertGroup = "billing" | "review" | "incident" | "report";

export interface TelegramAlertKind {
  kind: string;
  group: TelegramAlertGroup;
  /** Vietnamese name (the page uses its own dictionary keyed by kind). */
  label: string;
  resolvable: boolean;
}

export interface TelegramAlertStatus {
  enabled: boolean;
  has_token: boolean;
  bot_username: string;
  bot_name: string;
  bot_error?: string;
  pending: number;
  failed_24h: number;
  last_sent_at: string | null;
  kinds: TelegramAlertKind[];
  muted_kinds: string[];
}

export interface TelegramAlertChat {
  id: string;
  chat_type: "private" | "group" | "supergroup" | string;
  title: string;
  linked_by: string;
  linked_by_name: string;
  linked_at: string;
  disabled_at: string | null;
  last_error: string;
  active: boolean;
  /** The linking SuperAdmin's own Telegram (personal code): may confirm or cancel orders. */
  can_act: boolean;
}

export interface TelegramLinkCode {
  code: string;
  /** Links the SuperAdmin's own Telegram (private chat only, may act on orders); no group link. */
  personal: boolean;
  private_link: string;
  group_link: string;
  expires_at: string;
}

type Wrapped<T> = { success: boolean; data: T };

export async function getTelegramAlertStatus(): Promise<TelegramAlertStatus> {
  return (await apiGet<Wrapped<TelegramAlertStatus>>("/api/v1/system/admin/telegram")).data;
}

export async function createTelegramLinkCode(personal: boolean): Promise<TelegramLinkCode> {
  return (await apiPost<Wrapped<TelegramLinkCode>>("/api/v1/system/admin/telegram/link-code", { personal })).data;
}

export async function listTelegramAlertChats(): Promise<TelegramAlertChat[]> {
  return (await apiGet<Wrapped<TelegramAlertChat[]>>("/api/v1/system/admin/telegram/chats")).data ?? [];
}

export function deleteTelegramAlertChat(id: string): Promise<void> {
  return apiDel(`/api/v1/system/admin/telegram/chats/${encodeURIComponent(id)}`);
}

/** Queues a test message to every chat that gets alerts; returns how many. */
export async function sendTelegramTest(): Promise<number> {
  return (await apiPost<Wrapped<{ chats: number }>>("/api/v1/system/admin/telegram/test", {})).data.chats;
}

/** Reset to ENV/built-in default by deleting the DB override. Idempotent. */
export function resetSystemSetting(key: string): Promise<void> {
  return apiDel(`/api/v1/system/admin/settings/${encodeURIComponent(key)}`);
}

export interface ApplyDefaultStorageQuotaResult {
  affected: number;
  quota_bytes: number;
  quota_gb: number;
}

/* Apply the resolved `tenant.default_storage_quota_gb` (DB > ENV > default)
 * to every existing tenant row. SystemAdmin only. Idempotent. */
export function applyDefaultStorageQuotaToAllTenants(): Promise<ApplyDefaultStorageQuotaResult> {
  return apiPost("/api/v1/system/admin/tenants/apply-default-storage-quota", {});
}

// ---- platform audit log (system-scope, tenant_id=0) ----------------------------------

/* GET /api/v1/system/admin/audit-log (SystemAdmin only). Covers
 * system.setting_changed / system.admin_promoted / system.admin_revoked etc.
 * Cursor-paginated by descending id — pass after_id=next_cursor until 0. */
export function listSystemAuditLog(
  params: ListAuditLogParams = {},
): Promise<ListAuditLogResponse> {
  const tail = auditLogQueryString(params);
  return apiGet(`/api/v1/system/admin/audit-log${tail ? "?" + tail : ""}`);
}

// ---- runtime queue observability (system-scope) ---------------------------------------

/* QueueStat mirrors types.QueueStat: a read-only depth snapshot of one asynq
 * queue. `active` = tasks being processed, `pending` = backlog. */
export interface QueueStat {
  name: string;
  pool: string;
  weight: number;
  size: number;
  pending: number;
  active: number;
  scheduled: number;
  retry: number;
  archived: number;
  completed: number;
  processed: number;
  failed: number;
  paused: boolean;
  latency_ms: number;
  memory_usage_bytes: number;
}

export interface RuntimeWorkerPool {
  name: string;
  concurrency: number;
  queue_count: number;
  instances: number;
  cluster_capacity: number;
  active: number;
  utilization: number;
}

export interface ModelRuntimeStat {
  model_id: string;
  name: string;
  active: number;
  waiting: number;
  limit: number;
}

/* `available` is false in Lite mode (no Redis/asynq) — render an
 * "unavailable in this deployment" state rather than an empty table. */
export interface RuntimeQueuesResponse {
  available: boolean;
  upstream_concurrency: number;
  parse_concurrency: number;
  wiki_concurrency: number;
  pools: RuntimeWorkerPool[];
  queues: QueueStat[];
  model_limiter_available: boolean;
  models: ModelRuntimeStat[];
  wiki_run_window?: WikiRunWindowStatus;
  /** Absent when the deployment does not wire the BM25 index check. */
  search_index?: SearchIndexHealth;
  timestamp: number;
}

/* State of the BM25 index behind keyword retrieval. It loses performance as
 * it fragments, and silently: the cost it adds is fixed per query rather
 * than proportional to the rows matched. `available` is false where the
 * check cannot run (non-PostgreSQL, no pg_search, no index, failing query);
 * `reason` is then a code the UI translates — never a server error string —
 * and the counters are meaningless. The remedy when `needs_rebuild` is set
 * is a REINDEX, see docs/paradedb-upgrade.md. */
export interface SearchIndexHealth {
  index: string;
  available: boolean;
  segments: number;
  documents: number;
  deleted_docs: number;
  total_bytes: number;
  largest_bytes: number;
  /** Segment count above which a rebuild is advised; 0 disables the verdict. */
  threshold: number;
  needs_rebuild: boolean;
  checked_at: string;
  /** Set only when `available` is false: one of not_configured, no_database,
   *  not_postgres, pg_search_missing, index_missing, query_failed. */
  reason?: string;
}

/* Value of the `wiki.run_window` system setting: the daily window (HH:MM in
 * an IANA timezone; end before start spans midnight) in which wiki
 * generation runs. Outside it the wiki queue is paused so chat keeps the LLM. */
export const WIKI_RUN_WINDOW_KEY = "wiki.run_window";

/* Input gates (limits.*): page caps an upload must pass before it is
 * parsed. One row per cap; 0 disables it. Defaults mirror
 * internal/types/input_limits.go. */
export const INPUT_LIMIT_KEYS = [
  { key: "limits.chat.pdf_text_pages", labelKey: "q.limitsChatPdfText", def: 20 },
  { key: "limits.chat.pdf_scan_pages", labelKey: "q.limitsChatPdfScan", def: 6 },
  { key: "limits.chat.docx_pages", labelKey: "q.limitsChatDocx", def: 15 },
  { key: "limits.kb.pdf_text_pages", labelKey: "q.limitsKbPdfText", def: 500 },
  { key: "limits.kb.pdf_scan_pages", labelKey: "q.limitsKbPdfScan", def: 200 },
  { key: "limits.kb.docx_pages", labelKey: "q.limitsKbDocx", def: 300 },
  { key: "limits.chat.question_max_runes", labelKey: "q.limitsQuestionRunes", def: 4000 },
  { key: "limits.parse.max_concurrent_per_user", labelKey: "q.limitsParsePerUser", def: 3 },
] as const;
/** Whether a short generic question is answered with the narrowing card. */
export const BROAD_QUESTION_GATE_KEY = "limits.chat.broad_question_gate";
export type InputLimitKey = (typeof INPUT_LIMIT_KEYS)[number]["key"];

export interface WikiRunWindow {
  enabled: boolean;
  start: string;
  end: string;
  timezone: string;
}

export interface WikiRunWindowStatus extends WikiRunWindow {
  open: boolean;
  /** RFC3339; set only while the window is closed. */
  next_open?: string;
}

export type RuntimeTaskState =
  | "pending"
  | "active"
  | "scheduled"
  | "retry"
  | "archived"
  | "completed";
export type RuntimeTaskAction = "cancel" | "run_now" | "delete";

export interface RuntimeTask {
  id: string;
  queue: string;
  type: string;
  state: RuntimeTaskState;
  allowed_actions: RuntimeTaskAction[];
  last_error?: string;
  last_failed_at?: string;
  next_process_at?: string;
  started_at?: string;
  completed_at?: string;
  deadline?: string;
  enqueued_at?: string;
  retried: number;
  max_retry: number;
  is_orphaned?: boolean;
  worker?: string;
  tenant_id?: number;
  knowledge_base_id?: string;
  knowledge_id?: string;
  task_id?: string;
  source_id?: string;
  target_id?: string;
  source_kb_id?: string;
  target_kb_id?: string;
  knowledge_count?: number;
}

export interface RuntimeTasksResponse {
  available: boolean;
  tasks: RuntimeTask[];
  page_size: number;
  has_more: boolean;
  next_cursor?: string;
}

/** GET /api/v1/system/admin/runtime/queues (SystemAdmin only). */
export function getRuntimeQueues(): Promise<RuntimeQueuesResponse> {
  return apiGet("/api/v1/system/admin/runtime/queues");
}

export function getRuntimeTasks(
  queue: string,
  state: RuntimeTaskState,
  cursor = "",
  pageSize = 20,
): Promise<RuntimeTasksResponse> {
  const qs = new URLSearchParams({ state, page_size: String(pageSize) });
  if (cursor) qs.set("cursor", cursor);
  return apiGet(`/api/v1/system/admin/runtime/queues/${encodeURIComponent(queue)}/tasks?${qs}`);
}

export async function mutateRuntimeTask(
  queue: string,
  taskID: string,
  action: RuntimeTaskAction,
): Promise<void> {
  await apiPost(
    `/api/v1/system/admin/runtime/queues/${encodeURIComponent(queue)}/tasks/${encodeURIComponent(taskID)}/actions/${encodeURIComponent(action)}`,
    {},
  );
}

/* Clear every archived (finally-failed) task in one queue. Only touches the
 * dead-letter set — live tasks are never affected.
 * DELETE /api/v1/system/admin/runtime/queues/{queue}/archived */
export function purgeArchivedRuntimeTasks(
  queue: string,
): Promise<{ success: boolean; deleted: number }> {
  return apiDel(`/api/v1/system/admin/runtime/queues/${encodeURIComponent(queue)}/archived`);
}

// ---- platform usage statistics (system-scope) -------------------------------------------

/* Mirrors types.SystemStats — GET /api/v1/system/admin/stats (SystemAdmin
 * only). All counters are platform-wide across every tenant. */
export interface AccountStats {
  total_users: number;
  active_users: number;
  inactive_users: number;
  system_admins: number;
  total_tenants: number;
  new_users_last_30d: number;
}

export interface DocumentStatusCount {
  status: string;
  count: number;
}

export interface DocumentStats {
  total: number;
  by_status: DocumentStatusCount[];
}

export interface MessageDayActivity {
  /** YYYY-MM-DD (server-side calendar day). */
  date: string;
  count: number;
  user: number;
  assistant: number;
}

export interface MessageStats {
  total: number;
  total_sessions: number;
  /** Trailing window covered by by_day. */
  days: number;
  /** Only days with at least one message — gaps render as zero. */
  by_day: MessageDayActivity[];
}

/** Chat activity over the trailing `hours` window (24h). */
export interface ChatWindowStats {
  hours: number;
  /** role='user' messages — one per chat turn. */
  questions: number;
  answers: number;
  active_sessions: number;
  active_users: number;
}

export interface FeedbackStats {
  likes: number;
  dislikes: number;
  likes_24h: number;
  dislikes_24h: number;
}

/** Document breakdown of one platform-public knowledge base. */
export interface PublicKBDocumentCount {
  id: string;
  name: string;
  type: string;
  total: number;
  completed: number;
  processing: number;
  failed: number;
}

/* Usage counters live in ./usage (shared with the Word add-in, which has
 * no copy of this file); re-exported so dashboard code keeps importing
 * them from here. */
import type { UsagePeriodTotals, UsageStats } from "./usage";
export type { UsagePeriodTotals, UsageStats };

export interface SystemStats {
  accounts: AccountStats;
  documents: DocumentStats;
  messages: MessageStats;
  chat_24h: ChatWindowStats;
  feedback: FeedbackStats;
  /** Largest first. */
  public_kbs: PublicKBDocumentCount[];
  usage: UsageStats;
}

/** GET /api/v1/system/admin/stats?days=N (SystemAdmin only, 1-365). */
export function getSystemStats(days = 90): Promise<{ data: SystemStats }> {
  return apiGet(`/api/v1/system/admin/stats?days=${days}`);
}

/* Mirrors types.ProcessingDocuments — documents still in the ingest
 * pipeline across every tenant, oldest first. */
export interface ProcessingDocument {
  id: string;
  title: string;
  file_name: string;
  file_type: string;
  parse_status: "pending" | "processing" | "finalizing" | string;
  pending_subtasks_count: number;
  knowledge_base_id: string;
  knowledge_base_name: string;
  tenant_id: number;
  tenant_name: string;
  created_at: string;
  updated_at: string;
}

export interface ProcessingDocuments {
  total: number;
  items: ProcessingDocument[];
  failed_24h: number;
}

/** GET /api/v1/system/admin/stats/processing?limit=N (SystemAdmin only, 1-200). */
export function getProcessingDocuments(limit = 50): Promise<{ data: ProcessingDocuments }> {
  return apiGet(`/api/v1/system/admin/stats/processing?limit=${limit}`);
}

// ---- sandbox backend configuration (per workspace) -------------------------------------

export interface SandboxVolumeMountConfig {
  enabled: boolean;
  mount_path?: string;
  provider?: string;
  volume_id?: string;
  volume_name?: string;
  volume_owner_fingerprint?: string;
}

export interface SandboxCubeConfig {
  api_url?: string;
  proxy_url?: string;
  sandbox_domain?: string;
  api_key?: string;
  template_id?: string;
  http_timeout_sec?: number;
  cube_sandbox_ttl_seconds?: number;
  dns_servers?: string[];
}

export interface SandboxE2BConfig {
  api_url?: string;
  proxy_url?: string;
  sandbox_domain?: string;
  api_key?: string;
  template_id?: string;
  http_timeout_sec?: number;
  e2b_sandbox_ttl_seconds?: number;
}

export interface SandboxSkillImage {
  snapshot_id?: string;
  generation?: number;
  built_at?: string;
  base_template_id?: string;
  owner_fingerprint?: string;
}

export interface SandboxConfig {
  sandbox_type?: string;
  default_timeout_sec?: number;
  terminal_idle_disconnect_sec?: number;
  desktop_enabled?: boolean;
  allow_private_endpoints?: boolean;
  env_vars?: Record<string, string>;
  volume_mount?: SandboxVolumeMountConfig;
  skill_image?: SandboxSkillImage;
  skill_rollout?: "next_turn" | "new_session";
  network?: SandboxNetworkPolicy;
  cube?: SandboxCubeConfig;
  e2b?: SandboxE2BConfig;
  docker?: SandboxDockerConfig;
}

/** Docker backend: one daemon, one long-lived container per session. */
export interface SandboxDockerConfig {
  image?: string;
  host?: string;
  tls_cert_path?: string;
  cpu_limit?: number;
  memory_limit_mb?: number;
  pids_limit?: number;
  network_mode?: string;
  runtime?: string;
  idle_ttl_seconds?: number;
  http_timeout_sec?: number;
}

/** One injected credential header on a Cube L7 rule. */
export interface SandboxCubeHeaderInject {
  header: string;
  /** Masked as '***' in responses; send the placeholder back to keep it. */
  secret?: string;
  /** Defaults to '${SECRET}' server-side. */
  format?: string;
}

/** One CubeEgress L7 rule. Match fields are AND-ed; methods are OR-ed. */
export interface SandboxCubeEgressRule {
  name: string;
  scheme?: string;
  sni?: string;
  host?: string;
  methods?: string[];
  path?: string;
  /** Absent means allow. A deny rule still needs host or sni. */
  deny?: boolean;
  audit?: string;
  inject?: SandboxCubeHeaderInject[];
}

/** One E2B per-host request transform. host must also be in allow_out. */
export interface SandboxE2BHostRule {
  host: string;
  /** Values are masked as '***' in responses. */
  headers?: Record<string, string>;
}

/* Network policy for every sandbox created from this config. Absent fields
 * mean egress allowed. Inbound is always credential-required:
 * allow_public_inbound is accepted then ignored/cleared. */
export interface SandboxNetworkPolicy {
  deny_egress_by_default?: boolean;
  /** Ignored. Inbound is always credential-required. */
  allow_public_inbound?: boolean;
  allow_out?: string[];
  deny_out?: string[];
  cube_rules?: SandboxCubeEgressRule[];
  e2b_host_rules?: SandboxE2BHostRule[];
}

/** `ok: null` means the probe was not executed in this run. */
export interface SandboxCheckItem {
  name: string;
  ok: boolean | null;
  message?: string;
  /** Stable code for why a probe was skipped; localized by the caller. */
  reason?: string;
  latency_ms?: number;
}

export interface SandboxCheckResult {
  ok: boolean;
  provider: string;
  checks: SandboxCheckItem[];
  capabilities?: Record<string, boolean>;
}

export interface SandboxTemplate {
  id: string;
  name: string;
  status?: string;
  version?: string;
  image?: string;
  created_at?: string;
  updated_at?: string;
  standard: boolean;
  /** XFCE sibling of `standard`. The admin picks one ID as boot target. */
  desktop?: boolean;
  /** Provider's own explanation for a failed build, when reported. */
  error?: string;
  instance_type?: string;
  network_type?: string;
  allow_internet_access?: boolean;
}

export interface SandboxTemplateCatalog {
  templates: SandboxTemplate[];
  standard_template_id?: string;
  desktop_template_id?: string;
  provisioned: boolean;
}

/** One named sandbox backend config. Credentials arrive masked. */
export interface SandboxConfigRecord {
  id: string;
  name: string;
  description?: string;
  sandbox_type: string;
  config: SandboxConfig;
  created_at: string;
  updated_at: string;
}

export interface SandboxConfigUpsert {
  name: string;
  description?: string;
  config: SandboxConfig;
}

/* What a config currently holds. `sandbox_count` comes from the provider —
 * non-zero is authoritative: identity edits and deletion are refused until
 * it reaches zero. `unverifiable` means the count is UNKNOWN (provider
 * unreachable), not zero — never render as "0 sandboxes". */
export interface SandboxInventory {
  sandbox_count: number;
  session_ids?: string[];
  agent_names?: string[];
  unverifiable?: boolean;
}

/** Sandbox backends managed as named workspace configurations. */
export const NAMED_SANDBOX_BACKEND_TYPES = ["cube", "e2b", "docker"] as const;

export function isNamedSandboxBackend(type: string): boolean {
  return (NAMED_SANDBOX_BACKEND_TYPES as readonly string[]).includes(type);
}

export function listSandboxConfigs(): Promise<{
  data: SandboxConfigRecord[];
  workspace_scripts_disabled?: boolean;
}> {
  return apiGet("/api/v1/sandbox-configs");
}

export function setSandboxWorkspacePolicy(scriptsDisabled: boolean): Promise<{
  workspace_scripts_disabled: boolean;
}> {
  return apiPut("/api/v1/sandbox-configs/workspace-policy", {
    scripts_disabled: scriptsDisabled,
  });
}

export function createSandboxConfig(
  payload: SandboxConfigUpsert,
): Promise<{ data: SandboxConfigRecord }> {
  return apiPost("/api/v1/sandbox-configs", payload);
}

export function getSandboxConfigById(id: string): Promise<{ data: SandboxConfigRecord }> {
  return apiGet(`/api/v1/sandbox-configs/${id}`);
}

export function updateSandboxConfigById(
  id: string,
  payload: SandboxConfigUpsert,
): Promise<{ data: SandboxConfigRecord }> {
  return apiPut(`/api/v1/sandbox-configs/${id}`, payload);
}

/* `force` only overrides an inventory the backend could not verify; it never
 * overrides sandboxes the backend can actually see. Ask for it exclusively in
 * response to a `sandbox_inventory_unverifiable` conflict. */
export function deleteSandboxConfig(id: string, force = false): Promise<void> {
  const query = force ? "?force=true" : "";
  return apiDel(`/api/v1/sandbox-configs/${id}${query}`);
}

export function getSandboxConfigInventory(id: string): Promise<{ data: SandboxInventory }> {
  return apiGet(`/api/v1/sandbox-configs/${id}/sandboxes`);
}

/* Fetch templates using the connection currently entered in the drawer.
 * `ensure_standard`/`ensure_desktop` start provider-side CLI builds when the
 * template is missing (the settings UI only sends ensure_desktop on explicit
 * Create — listing must not provision as a side effect). `replace_standard` /
 * `replace_desktop` rebuild so a new spec takes effect; they need config_id.
 * Poll the returned building item through the same endpoint. */
export function querySandboxTemplates(payload: {
  config: SandboxConfig;
  config_id?: string;
  ensure_standard?: boolean;
  replace_standard?: boolean;
  ensure_desktop?: boolean;
  replace_desktop?: boolean;
}): Promise<{ data: SandboxTemplateCatalog }> {
  return apiPost("/api/v1/sandbox-configs/templates/query", payload);
}

/* Probe a sandbox config without saving. Redacted secrets resolve server-side —
 * pass `config_id` alongside an edited `config` to test unsaved changes.
 * Omit `config` to probe a stored config as-is. `deep` additionally creates
 * and destroys one sandbox (the only way to validate template ID, Cube proxy
 * data plane and egress) — it consumes real sandbox time. */
export function checkSandboxConfig(payload: {
  config?: SandboxConfig;
  config_id?: string;
  deep?: boolean;
}): Promise<{ data: SandboxCheckResult }> {
  return apiPost("/api/v1/system/sandbox-check", payload);
}

/* The two/three refusals a save or delete can hit:
 * - `sandboxes_still_live`: backend counted live sandboxes — end owning
 *   sessions or create a second config.
 * - `sandbox_inventory_unverifiable`: backend unreachable, nothing could be
 *   counted — the one case a force delete may override. */
export type SandboxConflictCode =
  | "sandboxes_still_live"
  | "sandbox_inventory_unverifiable"
  | "skill_snapshot_blocks_template";

export interface SandboxConflict {
  code: SandboxConflictCode;
  message?: string;
  /** Present for `sandboxes_still_live`; nothing to report otherwise. */
  inventory?: SandboxInventory;
}

/* Reads a sandbox-config conflict out of a rejected request, or null when the
 * failure is anything else. The ApiError carries the body on `payload`, so the
 * code sits at err.payload.error.code. */
export function parseSandboxConflict(err: unknown): SandboxConflict | null {
  if (typeof err !== "object" || err === null) return null;
  const payload = (err as ApiError).payload;
  const detail =
    payload && typeof payload === "object"
      ? (payload as { error?: { code?: string; message?: string; data?: SandboxInventory } }).error
      : undefined;
  if (!detail || typeof detail !== "object") return null;
  if (
    detail.code !== "sandboxes_still_live" &&
    detail.code !== "sandbox_inventory_unverifiable" &&
    detail.code !== "skill_snapshot_blocks_template"
  ) {
    return null;
  }
  return { code: detail.code, message: detail.message, inventory: detail.data };
}

// ---- agent skills installed onto a sandbox config's image ----------------------------

export type ConfigSkillStatus = "installing" | "ready" | "failed" | "removing" | "removed";

/* One env var the skill's installer declared. `is_set` reports whether a
 * workspace-wide value exists; the value itself is never returned. */
export interface ConfigSkillEnv {
  name: string;
  description?: string;
  required?: boolean;
  is_set: boolean;
}

export interface ConfigSkill {
  id: string;
  name: string;
  version?: string;
  description?: string;
  enabled: boolean;
  status: ConfigSkillStatus | string;
  error?: string;
  bundle_sha256?: string;
  installed_snapshot_id?: string;
  // Locators for this skill's most recent install conversation. Absent for
  // skills installed before transcripts existed — that's how the drawer
  // decides whether to offer "view install".
  install_session_id?: string;
  install_message_id?: string;
  // Present while a newer install is in flight/failed and the sandbox still
  // runs the previous version.
  served?: { version?: string };
  created_at: string;
  updated_at: string;
  // Absent when the installer declared nothing — controls whether the env
  // var editor is offered at all.
  envs?: ConfigSkillEnv[];
}

export interface ConfigSkillInstallEvent {
  percent: number;
  stage: string;
  log?: string;
  status?: string;
  done: boolean;
}

export function listConfigSkills(configId: string): Promise<{ data: ConfigSkill[] }> {
  return apiGet(`/api/v1/sandbox-configs/${configId}/skills`);
}

export function uploadConfigSkill(
  configId: string,
  file: File,
  onProgress?: (percent: number) => void,
): Promise<{ data: { skill_id: string } }> {
  const form = new FormData();
  form.append("file", file);
  return apiUpload<{ data: { skill_id: string } }>(
    `/api/v1/sandbox-configs/${configId}/skills`,
    form,
    onProgress,
    { timeoutMs: 5 * 60 * 1000 },
  );
}

export function installConfigSkillFromSource(
  configId: string,
  payload: { source: string },
): Promise<{ data: { skill_id: string } }> {
  return apiPost(`/api/v1/sandbox-configs/${configId}/skills`, payload, {
    timeoutMs: 2 * 60 * 1000,
  });
}

/* Retries an install from the archive the server already stores — a failure
 * unrelated to the bundle shouldn't send the operator hunting for the
 * original zip or registry URL. */
export function reinstallConfigSkill(
  configId: string,
  skillId: string,
  instructions = "",
): Promise<{ data: { skill_id: string } }> {
  return apiPost(`/api/v1/sandbox-configs/${configId}/skills/${skillId}/reinstall`, {
    instructions,
  });
}

/* Aborts an in-flight install so retry/uninstall become available. After a
 * process restart the row may still say "installing" with nothing running. */
export function stopConfigSkill(
  configId: string,
  skillId: string,
): Promise<{ data: ConfigSkill }> {
  return apiPost(`/api/v1/sandbox-configs/${configId}/skills/${skillId}/stop`, {});
}

/* Partial update: absent fields are left alone. `envs` names only the
 * variables to write — empty string clears the stored value while keeping
 * the declaration; undeclared names are ignored server-side. */
export function patchConfigSkill(
  configId: string,
  skillId: string,
  payload: { enabled?: boolean; envs?: Record<string, string> },
): Promise<{ data: ConfigSkill }> {
  return apiPatch(`/api/v1/sandbox-configs/${configId}/skills/${skillId}`, payload);
}

export function deleteConfigSkill(
  configId: string,
  skillId: string,
): Promise<{ data: { skill_id: string } }> {
  return apiDel(`/api/v1/sandbox-configs/${configId}/skills/${skillId}`);
}

export function getConfigSkill(
  configId: string,
  skillId: string,
): Promise<{ data: ConfigSkill }> {
  return apiGet(`/api/v1/sandbox-configs/${configId}/skills/${skillId}`);
}

export function configSkillInstallEventsUrl(configId: string, skillId: string): string {
  return `/api/v1/sandbox-configs/${configId}/skills/${skillId}/install-events`;
}

/* The installer agent's own transcript — prompt, thinking, commands and
 * output, replayed then followed live. Answers 404 once the event log
 * expires: the signal to read durable message history instead. */
export function configSkillTranscriptUrl(configId: string, skillId: string): string {
  return `/api/v1/sandbox-configs/${configId}/skills/${skillId}/transcript`;
}

export interface ConfigSkillFileEntry {
  path: string;
  size: number;
}

export interface ConfigSkillFileContent {
  path: string;
  size: number;
  encoding: "utf-8" | "base64" | "binary" | string;
  content?: string;
  media_type?: string;
  truncated?: boolean;
  binary?: boolean;
}

export function listConfigSkillFiles(
  configId: string,
  skillId: string,
): Promise<{ data: ConfigSkillFileEntry[] }> {
  return apiGet(`/api/v1/sandbox-configs/${configId}/skills/${skillId}/files`);
}

export function getConfigSkillFile(
  configId: string,
  skillId: string,
  path: string,
): Promise<{ data: ConfigSkillFileContent }> {
  return apiGet(
    `/api/v1/sandbox-configs/${configId}/skills/${skillId}/files/content?path=${encodeURIComponent(path)}`,
  );
}

export interface SkillInstallGuidanceState {
  accepting: boolean;
  messages: Array<{ id: string; content: string; status: "pending" | "injected" | "unprocessed" }>;
}

export function getConfigSkillGuidance(
  configId: string,
  skillId: string,
): Promise<{ data: SkillInstallGuidanceState }> {
  return apiGet(`/api/v1/sandbox-configs/${configId}/skills/${skillId}/guidance`);
}

// ---- workspace provisioning (SuperAdmin) -------------------------------------

/* Who becomes a workspace member: an existing account by user id or email,
 * or a new local account (password optional — the server then generates
 * one and returns it once). Exactly one of the three. */
export type TenantMemberTarget =
  | { user_id: string }
  | { email: string }
  | { new_user: { username: string; email: string; password?: string } };

export interface ProvisionTenantResult {
  tenant: { id: number; name: string; description?: string };
  admin: SystemAdminUser;
  admin_created: boolean;
  generated_password?: string;
}

/* PUT /api/v1/system/admin/tenants/{id} — SuperAdmin renames any workspace
 * (no membership needed). Omitted fields stay unchanged. */
export function updateSystemTenant(
  tenantId: number,
  req: { name?: string; description?: string },
): Promise<{ success: boolean; data: { id: number; name: string; description?: string } }> {
  return apiPut(`/api/v1/system/admin/tenants/${tenantId}`, req);
}

/* POST /api/v1/system/admin/tenants — only SuperAdmins create workspaces,
 * each with its Tenant Admin. The SuperAdmin does not join it. */
export function provisionTenant(req: {
  name: string;
  description?: string;
  admin: TenantMemberTarget;
}): Promise<ProvisionTenantResult> {
  return apiPost("/api/v1/system/admin/tenants", req);
}

export interface SystemTenantMember {
  user_id: string;
  email: string;
  username: string;
  role: TenantRole;
  status: string;
  joined_at: string;
}

/** One organization on the SuperAdmin organizations page. */
export interface SystemTenantEntry {
  id: number;
  name: string;
  /** Active members (the same rows the members dialog lists). */
  member_count: number;
}

/* GET /api/v1/system/admin/tenants — every enabled organization with its
 * member count (SuperAdmin only). */
export function listSystemTenants(): Promise<SystemTenantEntry[]> {
  return apiGet<{ success: boolean; data?: SystemTenantEntry[] }>("/api/v1/system/admin/tenants").then(
    (r) => r.data ?? [],
  );
}

export function listSystemTenantMembers(tenantId: number): Promise<SystemTenantMember[]> {
  return apiGet<{ success: boolean; data?: SystemTenantMember[] }>(
    `/api/v1/system/admin/tenants/${tenantId}/members`,
  ).then((r) => r.data ?? []);
}

export function addSystemTenantMember(
  tenantId: number,
  req: TenantMemberTarget & { role: "admin" | "member" },
): Promise<{
  success?: boolean;
  user_created?: boolean;
  generated_password?: string;
  /** An existing account added as a member was invited; it joins once it
   * accepts (an admin the SuperAdmin picks joins at once). */
  invited?: boolean;
  invitation_id?: number;
}> {
  return apiPost(`/api/v1/system/admin/tenants/${tenantId}/members`, req);
}

export function removeSystemTenantMember(tenantId: number, userId: string) {
  return apiDel(`/api/v1/system/admin/tenants/${tenantId}/members/${userId}`);
}

/* Backup jobs (deploy/backup) as the backend's monitor last read them. */
export type BackupJobState = "ok" | "unknown" | "failed" | "stale" | "missing" | "unreadable";

export interface BackupJobStatus {
  job: string;
  ok: boolean;
  /** ISO time of the last run */
  finished_at: string;
  duration_s: number;
  object: string;
  bytes: number;
  note: string;
  error: string;
  host: string;
  /** objects job only */
  objects?: number;
  source_bytes?: number;
}

export interface BackupJobReport {
  job: string;
  state: BackupJobState;
  max_age_s: number;
  status?: BackupJobStatus;
  last_ok_at?: string;
  read_error?: string;
}

export interface BackupReport {
  /** false: BACKUP_S3_* is not configured on the server */
  enabled: boolean;
  checked_at: string;
  problems: number;
  jobs: BackupJobReport[];
}

/** GET /api/v1/system/admin/backups (SuperAdmin only). */
export async function getBackupStatus(): Promise<BackupReport> {
  const res = await apiGet<{ success: boolean; data: BackupReport }>("/api/v1/system/admin/backups");
  return res.data;
}
