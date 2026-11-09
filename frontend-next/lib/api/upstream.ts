/* The upstream (central) legal store, province side, for the web UI
 * (internal/handler/upstream_document.go, internal/router/routes_upstream.go).
 * Objects of the upstream carry ids prefixed "tw-" (chunk, knowledge and
 * knowledge-base ids): they exist only on the upstream, so no local
 * knowledge/chunk/KB API can resolve them — the browser reads them through
 * THIS server's /upstream/documents/:id, never the upstream itself. */
import { apiGet } from "@/lib/api-client";

export const UPSTREAM_ID_PREFIX = "tw-";
export const UPSTREAM_ORIGIN = "upstream";

/** True for an id of an upstream object ("tw-…"). */
export function isUpstreamId(id: string | null | undefined): boolean {
  return typeof id === "string" && id.startsWith(UPSTREAM_ID_PREFIX);
}

/** The reference fields that tell an upstream passage apart. */
export type UpstreamRefLike = {
  id?: string;
  chunk_id?: string;
  knowledge_id?: string;
  knowledge_base_id?: string;
  knowledge_source?: string;
  metadata?: Record<string, string> | null;
};

/** A chat reference (or tool result row) that came from the upstream. */
export function isUpstreamRef(r: UpstreamRefLike | null | undefined): boolean {
  if (!r) return false;
  return (
    r.metadata?.origin === UPSTREAM_ORIGIN ||
    r.knowledge_source === UPSTREAM_ORIGIN ||
    isUpstreamId(r.knowledge_id) ||
    isUpstreamId(r.chunk_id) ||
    isUpstreamId(r.id) ||
    isUpstreamId(r.knowledge_base_id)
  );
}

/** An http(s) link only — never a javascript:/data: URL from stored data. */
export function safeHttpUrl(u: string | null | undefined): string | undefined {
  const s = (u ?? "").trim();
  return /^https?:\/\//i.test(s) ? s : undefined;
}

export interface UpstreamDocumentSummary {
  knowledge_id: string;
  knowledge_base_id: string;
  knowledge_base_name: string;
  title: string;
  file_name?: string;
  file_type?: string;
  legal_document_id?: string;
  updated_at?: string;
}

/** One chunk row of the read tool's data (read_document.go chunkDataMap). */
export interface UpstreamChunkRow {
  seq?: number;
  chunk_id?: string;
  chunk_index?: number;
  content?: string;
  chunk_type?: string;
  knowledge_id?: string;
  /** focus | context_before | context_after | match */
  role?: string;
  match_snippet?: string;
  legal_cite?: string;
  source_url?: string;
}

/** The read tool's data (read_document / search_document_section). */
export interface UpstreamReadData {
  knowledge_id?: string;
  knowledge_title?: string;
  total_chunks?: number;
  fetched_chunks?: number;
  chunks?: UpstreamChunkRow[];
  offset?: number;
  page_size?: number;
  page?: number;
  next_offset?: number;
  focus_chunk_id?: string;
  single_chunk?: boolean;
  query?: string;
  match_count?: number;
  truncated?: boolean;
  [key: string]: unknown;
}

export interface UpstreamDocumentView {
  contract_version: number;
  document: UpstreamDocumentSummary;
  tool: string;
  success: boolean;
  error?: string;
  output?: string;
  data?: UpstreamReadData;
  origin: "upstream" | string;
  origin_label: string;
}

export interface UpstreamDocumentParams {
  offset?: number;
  limit?: number;
  query?: string;
  section?: string;
  /** Neighbour chunks on each side when the id is a chunk (max 5). */
  context?: number;
}

/** GET /upstream/documents/:id — `id` WITH its "tw-" prefix (knowledge or
 * chunk id). Errors: 403 not allowed, 400 not an upstream id, 404 no
 * upstream / not found, 503 upstream unreachable (ApiError.status). */
export function getUpstreamDocument(id: string, params: UpstreamDocumentParams = {}) {
  const q = new URLSearchParams();
  if (params.offset !== undefined) q.set("offset", String(params.offset));
  if (params.limit !== undefined) q.set("limit", String(params.limit));
  if (params.query) q.set("query", params.query);
  if (params.section) q.set("section", params.section);
  if (params.context !== undefined) q.set("context", String(params.context));
  const qs = q.toString();
  return apiGet<{ success: boolean; data: UpstreamDocumentView }>(
    `/api/v1/upstream/documents/${encodeURIComponent(id)}${qs ? `?${qs}` : ""}`,
  );
}

export interface UpstreamStatus {
  /** This server has an upstream configured. */
  enabled: boolean;
  /** The link is believed up (no upstream call is made to answer). */
  available: boolean;
}

/** GET /upstream/status. The route is absent on servers without an
 * upstream (404): callers treat any failure as "show nothing". */
export function getUpstreamStatus() {
  return apiGet<{ success: boolean; data: UpstreamStatus }>("/api/v1/upstream/status");
}

/** The `upstream` status a search/read tool result carries
 * (tools.UpstreamStatus.Map). */
export interface UpstreamToolStatus {
  asked?: boolean;
  ok?: boolean;
  count?: number;
  kept?: number;
  unavailable?: boolean;
  reason?: string;
}
