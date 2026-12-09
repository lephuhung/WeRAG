/* Pure helpers of the in-app notifications, shared by the web bell and the
 * Word add-in pane (no imports, so node --test runs it as is).
 * Runs with: node --experimental-strip-types --test lib/notifications.test.ts */

/** How often the unread count is polled while the app is open. */
export const NOTIFICATION_POLL_MS = 60_000;
/** A focus / visibility poll is skipped within this long of the last one. */
export const NOTIFICATION_MIN_GAP_MS = 10_000;
/** At most this many toasts / banners at once; the rest are summarised. */
export const NOTIFICATION_MAX_TOASTS = 3;
/** Every notification link is a page of the app. */
export const NOTIFICATION_LINK_PREFIX = "/platform/";
/** Window event (detail: the path) the web bell dispatches when it opens a
 * notification's link: a page already showing that link re-applies its
 * query (the same URL pushed again changes nothing in the router). */
export const NOTIFICATION_OPENED_EVENT = "weknora:notification-opened";

/** linkParam reads the query parameter name of an app path ("" if none). */
export function linkParam(path: string, name: string): string {
  const i = path.indexOf("?");
  if (i < 0) return "";
  return new URLSearchParams(path.slice(i + 1).split("#")[0]).get(name) ?? "";
}

export const KIND_LEGAL_REQUEST_ADDED = "legal_request_added";
/** An organization invited the person (link: the invitations page). */
export const KIND_ORG_INVITATION = "org_invitation";
/** The person someone invited answered (to the inviter; link: members). */
export const KIND_ORG_INVITATION_ANSWERED = "org_invitation_answered";
/** A SuperAdmin made the person an organization's admin (link: members). */
export const KIND_ORG_ADMIN_ASSIGNED = "org_admin_assigned";
/** SuperAdmins: new abbreviation suggestions wait for review (a digest). */
export const KIND_ABBREVIATION_PENDING = "abbreviation_pending";
/** The page listing the suggestions waiting for review. */
export const ABBREVIATION_REVIEW_PATH = "/platform/system/extensions/abbreviations?status=pending";
/** A full form longer than this is cut with "…" in the digest body. */
const ABBREVIATION_FULL_FORM_MAX = 40;

/* SuperAdmin review-queue digests (payload: { count, items: [{ ref, title?,
 * count?, plan?, amount_vnd?, org? }] }), one unread per SuperAdmin and
 * kind, like abbreviation_pending. */
/** Payment orders waiting for their transfer / confirmation. */
export const KIND_PAYMENT_ORDER_PENDING = "payment_order_pending";
/** Legal documents people asked for in chat. */
export const KIND_LEGAL_REQUEST_PENDING = "legal_request_pending";
/** OCR drafts of scanned legal documents ready for review. */
export const KIND_LEGAL_DRAFT_READY = "legal_draft_ready";
/** Amendment links a legal feed pushed, waiting for review. */
export const KIND_LEGAL_LINK_PENDING = "legal_link_pending";
/** Public-KB documents waiting for their identity review. */
export const KIND_LEGAL_IDENTITY_PENDING = "legal_identity_pending";
export const QUEUE_KINDS = [
  KIND_PAYMENT_ORDER_PENDING,
  KIND_LEGAL_REQUEST_PENDING,
  KIND_LEGAL_DRAFT_READY,
  KIND_LEGAL_LINK_PENDING,
  KIND_LEGAL_IDENTITY_PENDING,
] as const;
export type QueueKind = (typeof QUEUE_KINDS)[number];
/** A plan, organization or title longer than this is cut in the body. */
const QUEUE_TEXT_MAX = 60;

/** SuperAdmins: backup jobs failed or are overdue (payload: { count, jobs:
 * [{ job, problem, finished_at?, last_ok_at?, note? }], signature }), one
 * unread per SuperAdmin, closed once every job is healthy again. */
export const KIND_BACKUP_ALERT = "backup_alert";
/** The SuperAdmin page listing the backup jobs. */
export const BACKUP_STATUS_PATH = "/platform/admin?section=backups";
/** SuperAdmins: the BM25 index behind keyword search has fragmented past its
 * segment threshold and wants a REINDEX (payload: { index, segments,
 * threshold, deleted_docs, signature }), one unread per SuperAdmin, closed
 * once the index is back under the threshold. It exists because the cost
 * fragmentation adds is the same for every query, so a slow search gives no
 * hint of it. */
export const KIND_SEARCH_INDEX_ALERT = "search_index_alert";
/** The SuperAdmin runtime page holding the index card. */
export const SEARCH_INDEX_PATH = "/platform/admin?section=queues";
/** A package the person can renew (their own, or their organization's as
 * its admin) ends soon (14, 7 and 1 day(s) before its last usable day) or
 * has ended (payload: { subscription_id, plan_id, plan_name, scope_type,
 * org_name?, ends_at, days_left }; the days are counted when shown, from
 * ends_at; link: the renew page). */
export const KIND_PACKAGE_EXPIRING = "package_expiring";
export const KIND_PACKAGE_EXPIRED = "package_expired";

/** Security notices of the account owner (payload: at, ip, user_agent,
 * lock_minutes): password changed / reset by mail / reset by a SuperAdmin,
 * two-step verification turned off, sign-in locked after wrong attempts. */
export const SECURITY_KINDS = [
  "security_password_changed",
  "security_password_reset",
  "security_password_reset_admin",
  "security_2fa_disabled",
  "security_login_locked",
] as const;
export type SecurityKind = (typeof SECURITY_KINDS)[number];

export function isSecurityKind(kind: string): kind is SecurityKind {
  return (SECURITY_KINDS as readonly string[]).includes(kind);
}
export type PackageNoticeState = "expiring" | "lastDay" | "expired";
export const BACKUP_PROBLEMS = ["failed", "stale", "missing", "unreadable"] as const;
export type BackupProblem = (typeof BACKUP_PROBLEMS)[number];
/** A job's note longer than this is cut in the body. */
const BACKUP_NOTE_MAX = 120;

/** SuperAdmins: the legal data workers failed, are overdue or stopped
 * (payload: { count, workers: [{ worker, problem, step?, at?, last_ok_at?,
 * note?, hours? }], signature }), one unread per SuperAdmin, closed once
 * every worker is healthy again. hours: the sync's own threshold behind
 * running_long / stale (absent in older alerts); importer_revision /
 * source_revision: of image_stale, the importer revision the vbpl-sync image
 * runs (absent: none recorded) and the source's. */
export const KIND_LEGAL_SYNC_ALERT = "legal_sync_alert";

/** SuperAdmins: the result of one nightly vbpl.vn sync, one notice per run
 * whatever it brought (payload: { run_id, status, step, started_at, error?,
 * new_documents, new_by_type, documents: [{ document_number, title }],
 * queued_auto_ingest, queued_text_changed, validity_updated,
 * relations_added, fetch_failed, … }; link: the admin dashboard). */
export const KIND_LEGAL_SYNC_NIGHTLY = "legal_sync_nightly";

/** What a legal_sync_nightly notice says, read from its payload. */
export type LegalSyncNightlyNotice = {
  /** the night's start (ISO) */
  startedAt: string;
  failed: boolean;
  /** the step a failed run stopped at, "" if none */
  step: string;
  error: string;
  newDocuments: number;
  /** số hiệu (or a cut title) of the new documents the notice names */
  documents: string[];
  /** the run recorded its validity changes (false: the two below unknown) */
  validityRecorded: boolean;
  /** documents whose validity was adjusted / that became fully expired */
  validityChanged: number;
  expired: number;
  changedDocuments: string[];
  expiredDocuments: string[];
  queuedAutoIngest: number;
  queuedTextChanged: number;
  relationsAdded: number;
  fetchFailed: number;
};

/** The sign-in email of the account was changed, or moved back (payload:
 * email, reverted). Optional texts: a reader without them keeps the
 * stored (Vietnamese) text. */
export const KIND_EMAIL_CHANGED = "email_changed";
/** A referral reward (thưởng giới thiệu) was added to the person's reward
 * balance (payload: amount_vnd, referee_name (masked), order_code; link:
 * the referral page, which is also where a notice without a link goes). */
export const KIND_REFERRAL_REWARD = "referral_reward";
export const REFERRAL_PAGE_LINK = "/platform/system/workspace/referrals";
/** The SuperAdmin page of the legal data workers. */
export const LEGAL_SYNC_STATUS_PATH = "/platform/admin?section=legal-documents&view=sync";
export const LEGAL_SYNC_WORKERS = [
  "vbpl_sync",
  "dcs_sync",
  "auto_ingest",
  "expired_retention",
  "image_check",
  "invariants",
] as const;
export type LegalSyncAlertWorker = (typeof LEGAL_SYNC_WORKERS)[number];
export const LEGAL_SYNC_PROBLEMS = ["last_failed", "running_long", "stale", "heartbeat_stale", "no_heartbeat", "tick_error", "image_stale"] as const;
export type LegalSyncProblem = (typeof LEGAL_SYNC_PROBLEMS)[number];
/** The steps of the scheduled syncs, in order: vbpl.vn (prepare … push,
 * the MinIO backup), Party documents (fetch, build, upload to WeRAG), the
 * host's image check (check), the backend's daily data check (audit). */
export const LEGAL_SYNC_STEPS = ["prepare", "crawl", "import", "push", "fetch", "build", "upload", "check", "audit"] as const;
export type LegalSyncStep = (typeof LEGAL_SYNC_STEPS)[number];
/** A worker's note longer than this is cut in the body. */
const LEGAL_SYNC_NOTE_MAX = 120;

export function isQueueKind(kind: string): kind is QueueKind {
  return (QUEUE_KINDS as readonly string[]).includes(kind);
}

/** isReviewDigest: a SuperAdmin digest (review queues, backup and legal
 * sync alerts), whose page is in the web app's admin console (the Word
 * add-in only says where). */
export function isReviewDigest(kind: string): boolean {
  return (
    kind === KIND_ABBREVIATION_PENDING ||
    kind === KIND_BACKUP_ALERT ||
    kind === KIND_LEGAL_SYNC_ALERT ||
    kind === KIND_SEARCH_INDEX_ALERT ||
    isQueueKind(kind)
  );
}

/** The fields these helpers read (lib/api/notifications UserNotification). */
export interface NotificationLike {
  id: string;
  kind: string;
  title: string;
  body: string;
  link: string;
  tenant_id?: number;
  payload: Record<string, unknown> | null;
  /** Moves forward when a digest (abbreviation_pending) is updated. */
  created_at?: string;
  seen_at: string | null;
  read_at: string | null;
}

/** toastKey names one version of a notification: a digest updated in
 * place keeps its id but gets a new created_at (and seen_at cleared), so
 * it is toasted again. Tabs remember what they toasted by this key. */
export function toastKey(n: Pick<NotificationLike, "id" | "created_at">): string {
  return `${n.id}@${n.created_at ?? ""}`;
}

/** toastable: unread notifications no toast was shown for yet, oldest
 * first, skipping the versions this tab already toasted (toastKey; a POST
 * seen may lag). */
export function toastable<T extends NotificationLike>(items: T[], alreadyToasted: ReadonlySet<string>): T[] {
  return items.filter((n) => !n.seen_at && !n.read_at && !alreadyToasted.has(toastKey(n))).reverse();
}

/** mergeFresh puts freshly fetched notifications into a list already
 * shown (null: none fetched yet, kept null): a known id is replaced by its
 * new version (an updated digest), an unknown one is added; newest first. */
export function mergeFresh<T extends NotificationLike>(shown: T[] | null, fresh: T[]): T[] | null {
  if (!shown) return shown;
  const byId = new Map(fresh.map((n) => [n.id, n]));
  const merged = shown.map((n) => byId.get(n.id) ?? n);
  const known = new Set(shown.map((n) => n.id));
  merged.push(...fresh.filter((n) => !known.has(n.id)));
  const at = (n: T) => Date.parse(n.created_at ?? "") || 0;
  return merged.sort((a, b) => at(b) - at(a));
}

/** unseenIds: every fetched notification still without seen_at, so a seen
 * POST that failed before is sent again. */
export function unseenIds(items: Pick<NotificationLike, "id" | "seen_at">[]): string[] {
  return items.filter((n) => !n.seen_at).map((n) => n.id);
}

/** toastPlan keeps the newest `max` of fresh (oldest first) to toast and
 * counts the rest for one "+N more" summary. */
export function toastPlan<T>(fresh: T[], max: number = NOTIFICATION_MAX_TOASTS): { show: T[]; more: number } {
  if (fresh.length <= max) return { show: fresh, more: 0 };
  return { show: fresh.slice(fresh.length - max), more: fresh.length - max };
}

/** shouldPoll: a focus / visibility poll waits NOTIFICATION_MIN_GAP_MS
 * after the last one; the timer's poll always runs. */
export function shouldPoll(lastPollAt: number, now: number, fromTimer: boolean): boolean {
  return fromTimer || now - lastPollAt >= NOTIFICATION_MIN_GAP_MS;
}

// eslint-disable-next-line no-control-regex
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

/** safeAppLink keeps a link to a page of this app under /platform/ and
 * returns its path (with query and hash); "" otherwise. Control characters
 * (browsers drop tabs and newlines, so "/\t/evil.example" would leave the
 * site), backslashes and protocol-relative links are refused, and the link
 * must resolve to this origin. */
export function safeAppLink(link: string | null | undefined, origin: string): string {
  const l = link ?? "";
  if (!l || CONTROL_CHARS.test(l) || !l.startsWith("/") || l.startsWith("//") || l.includes("\\")) return "";
  let url: URL;
  try {
    url = new URL(l, origin);
  } catch {
    return "";
  }
  if (url.origin !== new URL(origin).origin || !url.pathname.startsWith(NOTIFICATION_LINK_PREFIX)) return "";
  return url.pathname + url.search + url.hash;
}

/** badgeLabel is the bell badge text: "" for none, "9+" past nine. */
export function badgeLabel(unread: number): string {
  if (!unread || unread < 0) return "";
  return unread > 9 ? "9+" : String(unread);
}

/** payloadString reads a string field of a notification payload. */
export function payloadString(n: Pick<NotificationLike, "payload">, key: string): string {
  const v = n.payload?.[key];
  return typeof v === "string" ? v : "";
}

/** A finite, non-negative number from the payload; 0 when absent or unusable. */
export function payloadNumber(n: Pick<NotificationLike, "payload">, key: string): number {
  const v = n.payload?.[key];
  return typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : 0;
}

/** The lookup page searching for a document. */
export function legalLookupPath(doc: string): string {
  return `/platform/legal-lookup?q=${encodeURIComponent(doc)}`;
}

/** Where a click on a notification goes, which its hint names. */
export type NotificationHint =
  | "chat" // the conversation it was asked in opens
  | "word" // asked in the Word add-in, from another file: reopen that file
  | "web" // (add-in) a web conversation: open it on the web
  | "lookup" // the conversation is gone: the legal lookup page
  | "otherOrg"; // the conversation belongs to another organization

/** The words a notification is shown with, in the reader's language. */
export interface NotificationTexts {
  legalAddedTitle: (doc: string) => string;
  legalAddedChat: string;
  legalAddedWord: string;
  legalAddedWeb: string;
  legalAddedLookup: string;
  /** org "" = its name is not known */
  legalAddedOtherOrg: (org: string) => string;
  /** "{n} new abbreviations waiting for review" */
  abbreviationPendingTitle: (count: number) => string;
  /** a proper name kept as typed: "PV01 (proper name)" */
  abbreviationProperName: (short: string) => string;
  /** the suggestions the digest does not name: "and {n} more" */
  abbreviationPendingMore: (count: number) => string;
  /** a review-queue digest: "{n} new payment orders awaiting confirmation" */
  queueTitle: (kind: QueueKind, count: number) => string;
  /** the items a review-queue digest does not name: "and {n} more orders"
   * (never for links: their items carry the link counts) */
  queueMore: (kind: Exclude<QueueKind, typeof KIND_LEGAL_LINK_PENDING>, count: number) => string;
  /** how often a legal document was requested: "3 requests" */
  queueRequestCount: (count: number) => string;
  /** the pending links of a pushed document: "12 links" */
  queueLinkCount: (count: number) => string;
  /** an amount in đồng: "1,250,000 VND" / "1.250.000 đ" */
  money: (vnd: number) => string;
  /** an item with neither số hiệu nor title: "untitled document" */
  queueUntitled: string;
  /** "Backup problems: {n} job(s)" */
  backupAlertTitle: (count: number) => string;
  /** a job's problem; at = its last run (failed) in the reader's format, "" if unknown */
  backupProblem: (problem: BackupProblem, at: string) => string;
  /** "last success {at}" (backup jobs and legal workers) */
  backupLastOk: (at: string) => string;
  /** "Keyword search index needs a rebuild" */
  searchIndexAlertTitle: string;
  /** "187 segments (threshold 60), 20,607 deleted documents still indexed" */
  searchIndexAlertBody: (segments: number, threshold: number, deleted: number) => string;
  /** "Legal data collection problems: {n}" */
  legalSyncAlertTitle: (count: number) => string;
  /** a legal worker's name: "vbpl.vn nightly sync" */
  legalSyncWorker: (worker: LegalSyncAlertWorker) => string;
  /** a sync step's name in a sentence: "crawl" */
  legalSyncStep: (step: LegalSyncStep) => string;
  /** a worker's problem; step = the step's name ("" if none), at = the
   * failed run's start in the reader's format ("" if none), hours = the
   * threshold of running_long / stale (0 if unknown), rev = of image_stale
   * the image's importer revision (0 if not recorded) and the source's */
  legalSyncProblem: (problem: LegalSyncProblem, step: string, at: string, hours: number, rev?: { image: number; source: number }) => string;
  /** an ISO time in Vietnam time ("14h05 - 16/10/2026"); "" when invalid */
  dateTime: (iso: string) => string;
  /** a package notice's title; plan without its leading "gói", org "" for
   * a personal package, days = usable days left now (expiring) */
  packageTitle: (state: PackageNoticeState, plan: string, org: string, days: number) => string;
  /** a package notice's body; lastDay = its last usable day, formatted */
  packageBody: (state: PackageNoticeState, lastDay: string) => string;
  /** the last usable day of a package ending at endsAt (ISO), formatted; "" when invalid */
  lastDay: (endsAt: string) => string;
  /** the word a plan name may start with ("gói" / "package") */
  planWord: string;
  /** a security notice in the reader's language; at = its time formatted,
   * ip "" when unknown, minutes = the lock length (security_login_locked).
   * Optional: without it the stored (Vietnamese) text is shown. */
  security?: (kind: SecurityKind, at: string, ip: string, minutes: number) => { title: string; body: string };
  /** a legal_sync_nightly notice in the reader's language (optional:
   * without it the stored Vietnamese text is shown) */
  legalSyncNightly?: (r: LegalSyncNightlyNotice) => { title: string; body: string };
  /** an email_changed notice in the reader's language (optional) */
  emailChanged?: (email: string, reverted: boolean) => { title: string; body: string };
  /** a referral_reward notice in the reader's language (optional) */
  referralReward?: (amountVnd: number, refereeName: string) => { title: string; body: string };
}

/** Usable days of a package ending at endsAt (the Vietnam midnight after
 * its last day), today and the last day both counted, as the renewal banner
 * counts (plan-banner usableDaysLeft): 1 = today is the last day, 0 or less
 * = over; null when endsAt is not a time. */
export function usableDaysLeft(now: Date, endsAt: string): number | null {
  const end = Date.parse(endsAt);
  if (!Number.isFinite(end)) return null;
  const vn = 7 * 60 * 60 * 1000;
  const day = 24 * 60 * 60 * 1000;
  const today = Math.floor((now.getTime() + vn) / day);
  const lastDay = Math.floor((end - 1 + vn) / day);
  return lastDay - today + 1;
}

/** name without a leading word ("Gói cơ bản" → "cơ bản"), so "Gói {plan}"
 * never reads "Gói Gói cơ bản" (billing-order planNameAfterWord). */
function stripPlanWord(name: string, word: string): string {
  const n = name.trim();
  const w = word.trim();
  if (!w) return n;
  const rest = n.slice(w.length);
  if (n.slice(0, w.length).toLocaleLowerCase("vi") === w.toLocaleLowerCase("vi") && /^\s+\S/.test(rest)) return rest.trim();
  return n;
}

type QueueItem = { ref: string; title: string; count: number; plan: string; amount: number; org: string; untitled: boolean };

/** The items a review-queue digest names, newest first. */
function queueItems(n: Pick<NotificationLike, "payload">): QueueItem[] {
  const raw = n.payload?.items;
  if (!Array.isArray(raw)) return [];
  const str = (o: Record<string, unknown>, k: string) => (typeof o[k] === "string" ? (o[k] as string).trim() : "");
  const num = (o: Record<string, unknown>, k: string) => (typeof o[k] === "number" && Number.isFinite(o[k]) ? (o[k] as number) : 0);
  return raw.flatMap((it) => {
    if (!it || typeof it !== "object") return [];
    const o = it as Record<string, unknown>;
    const ref = str(o, "ref");
    const untitled = o.untitled === true && !ref;
    return ref || untitled
      ? [{ ref, title: str(o, "title"), count: num(o, "count"), plan: str(o, "plan"), amount: num(o, "amount_vnd"), org: str(o, "org"), untitled }]
      : [];
  });
}

/** "53/2022/NĐ-CP – Quy định chi tiết…" */
function refTitle(it: QueueItem, texts: NotificationTexts): string {
  if (it.untitled) return texts.queueUntitled;
  return it.title && it.title.toLowerCase() !== it.ref.toLowerCase()
    ? `${it.ref} – ${cut(it.title, QUEUE_TEXT_MAX)}`
    : cut(it.ref, QUEUE_TEXT_MAX);
}

function queueItemText(kind: QueueKind, it: QueueItem, texts: NotificationTexts): string {
  switch (kind) {
    case KIND_PAYMENT_ORDER_PENDING:
      return [it.ref, cut(it.plan, QUEUE_TEXT_MAX), it.amount > 0 ? texts.money(it.amount) : "", cut(it.org, QUEUE_TEXT_MAX)]
        .filter(Boolean)
        .join(" · ");
    case KIND_LEGAL_REQUEST_PENDING:
      return it.count > 1 ? `${refTitle(it, texts)} (${texts.queueRequestCount(it.count)})` : refTitle(it, texts);
    case KIND_LEGAL_LINK_PENDING:
      return it.count > 0 ? `${it.ref} (${texts.queueLinkCount(it.count)})` : it.ref;
    case KIND_LEGAL_DRAFT_READY:
      return refTitle(it, texts);
    default:
      return it.untitled ? texts.queueUntitled : cut(it.ref, QUEUE_TEXT_MAX);
  }
}

type BackupJob = { job: string; problem: BackupProblem; finishedAt: string; lastOkAt: string; note: string };

/** The jobs a backup_alert names, in job order. */
function backupJobs(n: Pick<NotificationLike, "payload">): BackupJob[] {
  const raw = n.payload?.jobs;
  if (!Array.isArray(raw)) return [];
  const str = (o: Record<string, unknown>, k: string) => (typeof o[k] === "string" ? (o[k] as string).trim() : "");
  return raw.flatMap((it) => {
    if (!it || typeof it !== "object") return [];
    const o = it as Record<string, unknown>;
    const job = str(o, "job");
    const problem = str(o, "problem");
    if (!job || !(BACKUP_PROBLEMS as readonly string[]).includes(problem)) return [];
    return [{ job, problem: problem as BackupProblem, finishedAt: str(o, "finished_at"), lastOkAt: str(o, "last_ok_at"), note: str(o, "note") }];
  });
}

/** "files: failed at 09h00 - 12/11/2026, last success … — tar: …" */
function backupJobText(j: BackupJob, texts: NotificationTexts): string {
  const at = j.problem === "failed" && j.finishedAt ? texts.dateTime(j.finishedAt) : "";
  let s = `${j.job}: ${texts.backupProblem(j.problem, at)}`;
  const ok = j.lastOkAt ? texts.dateTime(j.lastOkAt) : "";
  if (ok) s += `, ${texts.backupLastOk(ok)}`;
  if (j.note) s += ` — ${cut(j.note, BACKUP_NOTE_MAX)}`;
  return s;
}

type LegalSyncWorkerAlert = {
  worker: LegalSyncAlertWorker;
  problem: LegalSyncProblem;
  step: string;
  at: string;
  lastOkAt: string;
  note: string;
  hours: number;
  importerRevision: number;
  sourceRevision: number;
};

/** n when it is a positive whole number, else 0. */
const posInt = (n: unknown) => (typeof n === "number" && Number.isInteger(n) && n > 0 ? n : 0);

/** The workers a legal_sync_alert names, in monitor order. */
function legalSyncWorkers(n: Pick<NotificationLike, "payload">): LegalSyncWorkerAlert[] {
  const raw = n.payload?.workers;
  if (!Array.isArray(raw)) return [];
  const str = (o: Record<string, unknown>, k: string) => (typeof o[k] === "string" ? (o[k] as string).trim() : "");
  return raw.flatMap((it) => {
    if (!it || typeof it !== "object") return [];
    const o = it as Record<string, unknown>;
    const worker = str(o, "worker");
    const problem = str(o, "problem");
    if (!(LEGAL_SYNC_WORKERS as readonly string[]).includes(worker) || !(LEGAL_SYNC_PROBLEMS as readonly string[]).includes(problem)) {
      return [];
    }
    return [
      {
        worker: worker as LegalSyncAlertWorker,
        problem: problem as LegalSyncProblem,
        step: str(o, "step"),
        at: str(o, "at"),
        lastOkAt: str(o, "last_ok_at"),
        note: str(o, "note"),
        hours: typeof o.hours === "number" && Number.isInteger(o.hours) && o.hours > 0 ? o.hours : 0,
        importerRevision: posInt(o.importer_revision),
        sourceRevision: posInt(o.source_revision),
      },
    ];
  });
}

/** "vbpl.vn nightly sync: failed at step crawl (run of 09h30 - 12/11/2026), last success … — HTTP 503" */
function legalSyncWorkerText(w: LegalSyncWorkerAlert, texts: NotificationTexts): string {
  // the step and the run's time tell a failed or a stuck run of the sync
  const withRun = w.problem === "last_failed" || w.problem === "running_long";
  const step = withRun && w.step ? ((LEGAL_SYNC_STEPS as readonly string[]).includes(w.step) ? texts.legalSyncStep(w.step as LegalSyncStep) : w.step) : "";
  const at = w.problem === "last_failed" && w.at ? texts.dateTime(w.at) : "";
  const hours = w.problem === "running_long" || w.problem === "stale" ? w.hours : 0;
  const rev = w.problem === "image_stale" ? { image: w.importerRevision, source: w.sourceRevision } : undefined;
  let s = `${texts.legalSyncWorker(w.worker)}: ${texts.legalSyncProblem(w.problem, step, at, hours, rev)}`;
  const ok = w.lastOkAt ? texts.dateTime(w.lastOkAt) : "";
  if (ok) s += `, ${texts.backupLastOk(ok)}`;
  if (w.note) s += ` — ${cut(w.note, LEGAL_SYNC_NOTE_MAX)}`;
  return s;
}

/** The notice of a legal_sync_nightly payload; null without its night. */
function legalSyncNightlyNotice(n: Pick<NotificationLike, "payload">): LegalSyncNightlyNotice | null {
  const p = n.payload;
  const startedAt = typeof p?.started_at === "string" ? p.started_at : "";
  if (!p || !startedAt) return null;
  // số hiệu of a list's documents, a cut title when a document has none
  const refs = (key: string) =>
    (Array.isArray(p[key]) ? (p[key] as unknown[]) : []).flatMap((d) => {
      if (!d || typeof d !== "object") return [];
      const o = d as Record<string, unknown>;
      const number = typeof o.document_number === "string" ? o.document_number.trim() : "";
      const title = typeof o.title === "string" ? o.title.trim() : "";
      return number ? [number] : title ? [cut(title, 40)] : [];
    });
  const count = (k: string) => payloadNumber(n, k);
  const documents = refs("documents");
  const changedDocuments = refs("changed_documents");
  const expiredDocuments = refs("expired_documents");
  return {
    startedAt,
    failed: p.status === "failed",
    step: typeof p.step === "string" ? p.step : "",
    error: typeof p.error === "string" ? p.error.trim() : "",
    newDocuments: Math.max(count("new_documents"), documents.length),
    documents,
    validityRecorded: p.validity_recorded === true,
    validityChanged: Math.max(count("validity_changed"), changedDocuments.length),
    expired: Math.max(count("expired"), expiredDocuments.length),
    changedDocuments,
    expiredDocuments,
    queuedAutoIngest: count("queued_auto_ingest"),
    queuedTextChanged: count("queued_text_changed"),
    relationsAdded: count("relations_added"),
    fetchFailed: count("fetch_failed"),
  };
}

/** The suggestions an abbreviation_pending digest names, newest first. */
function abbreviationItems(n: Pick<NotificationLike, "payload">): { short: string; full: string; proper: boolean }[] {
  const raw = n.payload?.items;
  if (!Array.isArray(raw)) return [];
  return raw.flatMap((it) => {
    if (!it || typeof it !== "object") return [];
    const o = it as Record<string, unknown>;
    const short = typeof o.short_form === "string" ? o.short_form.trim() : "";
    const full = typeof o.full_form === "string" ? o.full_form.trim() : "";
    return short ? [{ short, full, proper: o.proper_name === true }] : [];
  });
}

function cut(s: string, max: number): string {
  const chars = Array.from(s);
  return chars.length <= max ? s : `${chars.slice(0, max - 1).join("").trim()}…`;
}

/** The hint of n when nothing else is known: from its link and channel. */
export function defaultHint(n: Pick<NotificationLike, "link" | "payload">): NotificationHint {
  if (!n.link.startsWith("/platform/chat/")) return "lookup";
  return payloadString(n, "channel") === "word_addin" ? "word" : "chat";
}

/** notificationText renders a known kind from its payload in the reader's
 * language, its hint matching where a click goes (dest; the link's when
 * absent); an unknown kind (or a payload without what it needs) keeps the
 * stored (Vietnamese) title and body. */
export function notificationText(
  n: NotificationLike,
  texts: NotificationTexts,
  dest?: { hint: NotificationHint; orgName?: string },
  now: Date = new Date(),
): { title: string; body: string } {
  if (n.kind === KIND_ABBREVIATION_PENDING) {
    const items = abbreviationItems(n);
    const count = typeof n.payload?.count === "number" ? Math.max(n.payload.count, items.length) : 0;
    if (count > 0 && items.length > 0) {
      const parts = items.map((it) =>
        it.proper || !it.full ? texts.abbreviationProperName(it.short) : `${it.short} → ${cut(it.full, ABBREVIATION_FULL_FORM_MAX)}`,
      );
      if (count > items.length) parts.push(texts.abbreviationPendingMore(count - items.length));
      return { title: texts.abbreviationPendingTitle(count), body: parts.join(", ") };
    }
  }
  if (isQueueKind(n.kind)) {
    const items = queueItems(n);
    const count = typeof n.payload?.count === "number" ? Math.max(n.payload.count, items.length) : 0;
    // the title alone when no item is named: never the stored Vietnamese
    if (count > 0) {
      const parts = items.map((it) => queueItemText(n.kind as QueueKind, it, texts));
      // links count links while the items name documents: no "and N more"
      if (n.kind !== KIND_LEGAL_LINK_PENDING && items.length > 0 && count > items.length) parts.push(texts.queueMore(n.kind, count - items.length));
      return { title: texts.queueTitle(n.kind, count), body: parts.join(", ") };
    }
  }
  if (n.kind === KIND_BACKUP_ALERT) {
    const jobs = backupJobs(n);
    if (jobs.length > 0) {
      return { title: texts.backupAlertTitle(jobs.length), body: jobs.map((j) => backupJobText(j, texts)).join("; ") };
    }
  }
  if (n.kind === KIND_SEARCH_INDEX_ALERT) {
    const segments = payloadNumber(n, "segments");
    if (segments > 0) {
      return {
        title: texts.searchIndexAlertTitle,
        body: texts.searchIndexAlertBody(segments, payloadNumber(n, "threshold"), payloadNumber(n, "deleted_docs")),
      };
    }
  }
  if (n.kind === KIND_LEGAL_SYNC_ALERT) {
    const workers = legalSyncWorkers(n);
    if (workers.length > 0) {
      return { title: texts.legalSyncAlertTitle(workers.length), body: workers.map((w) => legalSyncWorkerText(w, texts)).join("; ") };
    }
  }
  if (n.kind === KIND_LEGAL_SYNC_NIGHTLY && texts.legalSyncNightly) {
    const r = legalSyncNightlyNotice(n);
    if (r) return texts.legalSyncNightly(r);
  }
  if (n.kind === KIND_PACKAGE_EXPIRING || n.kind === KIND_PACKAGE_EXPIRED) {
    const plan = stripPlanWord(payloadString(n, "plan_name"), texts.planWord);
    const endsAt = payloadString(n, "ends_at");
    const last = texts.lastDay(endsAt);
    const days = usableDaysLeft(now, endsAt);
    if (plan && last && days !== null) {
      // counted now, not when the notice was written: it reads like the
      // banner on any later day, and "ended" once the package is over
      const state: PackageNoticeState = n.kind === KIND_PACKAGE_EXPIRED || days <= 0 ? "expired" : days === 1 ? "lastDay" : "expiring";
      return { title: texts.packageTitle(state, plan, payloadString(n, "org_name").trim(), days), body: texts.packageBody(state, last) };
    }
  }
  if (isSecurityKind(n.kind) && texts.security) {
    const at = texts.dateTime(payloadString(n, "at"));
    if (at) return texts.security(n.kind, at, payloadString(n, "ip"), payloadNumber(n, "lock_minutes"));
  }
  if (n.kind === KIND_LEGAL_REQUEST_ADDED) {
    const number = payloadString(n, "document_number").trim();
    const docTitle = payloadString(n, "title").trim();
    const doc = number || docTitle;
    if (doc) {
      const hintKind = dest?.hint ?? defaultHint(n);
      const hint = {
        chat: texts.legalAddedChat,
        word: texts.legalAddedWord,
        web: texts.legalAddedWeb,
        lookup: texts.legalAddedLookup,
        otherOrg: texts.legalAddedOtherOrg(dest?.orgName ?? ""),
      }[hintKind];
      return { title: texts.legalAddedTitle(doc), body: docTitle && docTitle !== doc ? `${docTitle}. ${hint}` : hint };
    }
  }
  if (n.kind === KIND_REFERRAL_REWARD && texts.referralReward) {
    const amount = payloadNumber(n, "amount_vnd");
    if (amount > 0) return texts.referralReward(amount, payloadString(n, "referee_name").trim());
  }
  if (n.kind === KIND_EMAIL_CHANGED && texts.emailChanged) {
    const email = payloadString(n, "email").trim();
    if (email) return texts.emailChanged(email, n.payload?.reverted === true);
  }
  return { title: n.title, body: n.body };
}

export type MembershipLike = { tenant_id: number; tenant_name?: string };

/** The organization of n when it is not the one the person works in now
 * (a Guest, or an unknown current organization, never differs). */
function otherOrg(
  n: Pick<NotificationLike, "tenant_id">,
  currentTenantId: number | null,
  memberships: MembershipLike[],
  isGuest: boolean,
): { differs: boolean; orgName: string } {
  const tenant = n.tenant_id ?? 0;
  if (isGuest || !tenant || currentTenantId == null || tenant === currentTenantId) return { differs: false, orgName: "" };
  return { differs: true, orgName: memberships.find((m) => m.tenant_id === tenant)?.tenant_name ?? "" };
}

/** Where a click on n goes in the web app, and the hint to show: its link;
 * the legal lookup page when the conversation belongs to another
 * organization (the web app has no organization switcher, so it never
 * switches on its own). */
export function resolveTarget(
  n: NotificationLike,
  ctx: { origin: string; currentTenantId: number | null; memberships: MembershipLike[]; isGuest: boolean },
): { path: string; hint: NotificationHint; orgName: string } {
  const path = safeAppLink(n.link || (n.kind === KIND_REFERRAL_REWARD ? REFERRAL_PAGE_LINK : ""), ctx.origin);
  const hint = defaultHint(n);
  if (!path) return { path: "", hint, orgName: "" };
  // a Tổ chức package of another organization than the one worked in: its
  // renew page would open on the current organization's shop
  if ((n.kind === KIND_PACKAGE_EXPIRING || n.kind === KIND_PACKAGE_EXPIRED) && payloadString(n, "scope_type") === "tenant") {
    const other = otherOrg(n, ctx.currentTenantId, ctx.memberships, ctx.isGuest);
    return other.differs ? { path: "", hint: "otherOrg", orgName: other.orgName } : { path, hint, orgName: "" };
  }
  if (!path.startsWith("/platform/chat/")) return { path, hint, orgName: "" };
  const other = otherOrg(n, ctx.currentTenantId, ctx.memberships, ctx.isGuest);
  if (!other.differs) return { path, hint, orgName: "" };
  const doc = payloadString(n, "document_number") || payloadString(n, "title");
  return { path: doc ? legalLookupPath(doc) : "", hint: "otherOrg", orgName: other.orgName };
}

/** wordFileTarget: the conversation the Word add-in may open for n, when
 * the notification names a session bound to the Word file open now (and
 * happened in the organization the pane works in); "" otherwise (the pane
 * then shows the text only). */
export function wordFileTarget(
  n: Pick<NotificationLike, "payload" | "tenant_id">,
  openWordFileId: string | null | undefined,
  currentTenantId?: number | null,
): string {
  const session = payloadString(n, "session_id");
  const file = payloadString(n, "word_file_id");
  if (!session || !file || !openWordFileId || file !== openWordFileId) return "";
  if (currentTenantId != null && n.tenant_id && n.tenant_id !== currentTenantId) return "";
  return session;
}

/** The hint of n in the Word add-in pane: what a click there does. */
export function paneHint(
  n: NotificationLike,
  ctx: { openable: boolean; currentTenantId: number | null; memberships: MembershipLike[]; isGuest: boolean },
): { hint: NotificationHint; orgName: string } {
  if (ctx.openable) return { hint: "chat", orgName: "" };
  if (!n.link.startsWith("/platform/chat/")) return { hint: "lookup", orgName: "" };
  const other = otherOrg(n, ctx.currentTenantId, ctx.memberships, ctx.isGuest);
  if (other.differs) return { hint: "otherOrg", orgName: other.orgName };
  return { hint: payloadString(n, "word_file_id") ? "word" : "web", orgName: "" };
}
