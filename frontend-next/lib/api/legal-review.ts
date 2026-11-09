/* SuperAdmin review of the legal identity (số hiệu, dates, validity) of
 * documents in platform public KBs. Every route requires an explicit human
 * SuperAdmin; the server enforces it, the UI only hides the page. */
import { ApiError, apiGet, apiPost, apiPut } from "@/lib/api-client";

export type LegalReviewStatus = "pending" | "approved" | "rejected";
export type LegalReviewFilter = LegalReviewStatus | "alerts" | "source_changed" | "basis_expired";

/* Who owns a catalogue row: this server, or the upstream (central) server
 * whose catalogue the nightly sync copies — read-only here. */
export type LegalOrigin = "local" | "upstream";

/* details.reason of the 409 refusing a write on an upstream row. */
export const LEGAL_UPSTREAM_READ_ONLY = "upstream_read_only";

export type LegalRelation =
  | "replaces"
  | "repeals"
  | "expires"
  | "partially_expires"
  | "suspends"
  | "amends"
  | "guides"
  | "interprets"
  | "consolidates"
  | "corrects"
  | "based_on"
  | "references"
  | "related";

export interface LegalDocument {
  id: string;
  source: string;
  document_number: string;
  title: string;
  doc_type: string;
  issuer: string;
  signer: string;
  signer_title: string;
  field: string;
  issued_on: string | null;
  effective_on: string | null;
  expired_on: string | null;
  status: string;
  source_updated_at: string | null;
  reviewed_by: string;
  reviewed_at: string | null;
  /* Portal values that differ from the reviewed row (field → value). */
  source_pending: Record<string, string> | null;
  /* Older servers omit it: treat a missing origin as local. */
  origin?: LegalOrigin;
}

export interface LegalDocumentLink {
  knowledge_id: string;
  knowledge_base_id: string;
  legal_document_id: string;
  review_status: LegalReviewStatus;
  reviewed_by: string;
  reviewed_at: string | null;
}

export interface LegalIdentitySuggestion {
  document_number?: string;
  doc_type?: string;
  issuer?: string;
  issued_on?: string; // dd/mm/yyyy as printed
  catalog_matches?: string[];
}

export interface LegalSupersession {
  relation: LegalRelation;
  document: LegalDocument;
  in_kb: boolean;
  /** Not in a local KB but held by the upstream (central) legal store, so
   * answers can still cite it. Absent on older backends / no upstream. */
  in_upstream?: boolean;
}

/* An upstream document a local one is based on (or guides) that no longer
 * applies (list basis_expired only). */
export interface LegalExpiredBasis {
  relation: LegalRelation;
  /* The server's wording of the relation ("Căn cứ", …). */
  relation_label: string;
  document: LegalDocument;
  replaced_by: LegalSupersession[] | null;
}

export interface LegalReviewItem {
  link: LegalDocumentLink;
  knowledge_title: string;
  knowledge_base_name: string;
  suggestion?: LegalIdentitySuggestion;
  document?: LegalDocument;
  candidates?: LegalDocument[];
  superseded_by?: LegalSupersession[];
  expired_bases?: LegalExpiredBasis[];
}

/* Reviewer-editable fields. Dates are YYYY-MM-DD; empty clears. */
export interface LegalDocumentFields {
  document_number: string;
  title: string;
  doc_type: string;
  issuer: string;
  signer: string;
  field: string;
  issued_on: string;
  effective_on: string;
  expired_on: string;
  status: string;
}

export interface LegalReviewDecision {
  action: "approve" | "reject";
  /* Omit to create a manual catalogue row from `document`. An upstream row
   * is linked as it is: send no `document` for it. */
  legal_document_id?: string;
  document?: LegalDocumentFields;
}

export function listLegalReviews(params: {
  status?: LegalReviewFilter;
  /* Only this KB's documents. */
  knowledgeBaseId?: string;
  /* Only links whose catalogue row has this origin. */
  origin?: LegalOrigin;
  page?: number;
  pageSize?: number;
}): Promise<{ success: boolean; data: LegalReviewItem[]; total: number }> {
  const q = new URLSearchParams();
  if (params.status) q.set("status", params.status);
  if (params.knowledgeBaseId) q.set("knowledge_base_id", params.knowledgeBaseId);
  if (params.origin) q.set("origin", params.origin);
  if (params.page) q.set("page", String(params.page));
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  const qs = q.toString();
  return apiGet(`/api/v1/system/legal-reviews${qs ? `?${qs}` : ""}`);
}

export function scanLegalReviews(): Promise<{ success: boolean; data: { created: number } }> {
  return apiPost("/api/v1/system/legal-reviews/scan", {});
}

export function decideLegalReview(
  knowledgeId: string,
  body: LegalReviewDecision,
): Promise<{ success: boolean; data: LegalReviewItem }> {
  return apiPut(`/api/v1/system/legal-reviews/${encodeURIComponent(knowledgeId)}`, body);
}

export function searchLegalCatalog(q: string): Promise<{ success: boolean; data: LegalDocument[] }> {
  return apiGet(`/api/v1/system/legal-catalog/search?q=${encodeURIComponent(q)}`);
}

/* One chunk text sent for proofreading — saved content or an unsaved draft. */
export interface LegalSpellcheckItem {
  chunk_id: string;
  content: string;
}

/* `wrong` is copied verbatim from the submitted content. */
export interface LegalSpellcheckFinding {
  chunk_id: string;
  wrong: string;
  correct: string;
  reason: string;
}

/* Proofreads up to 40 chunk texts with the KB's summary model (an LLM call,
 * 10–60 s). Nothing is saved server-side. */
export function spellcheckLegalReview(
  knowledgeId: string,
  items: LegalSpellcheckItem[],
): Promise<{ success: boolean; data: LegalSpellcheckFinding[] }> {
  return apiPost(`/api/v1/system/legal-reviews/${encodeURIComponent(knowledgeId)}/spellcheck`, { items });
}

/* True when `e` is the server refusing an edit of an upstream catalogue row. */
export function isUpstreamReadOnlyError(e: unknown): boolean {
  if (!(e instanceof ApiError) || e.status !== 409) return false;
  const p = e.payload as { error?: { details?: { reason?: unknown } } } | undefined;
  return p?.error?.details?.reason === LEGAL_UPSTREAM_READ_ONLY;
}
