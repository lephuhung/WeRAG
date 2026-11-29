/* Ported from frontend/src/api/chat/index.ts + chat/steer.ts +
 * chat-history.ts + message-suggestion.ts + artifacts.ts.
 * SSE streaming itself lives in ./stream.ts (postChat equivalent).
 */
import { apiDel, apiDownload, apiDownloadNamed, apiGet, apiPost, apiPut, type ApiRequestOptions } from "@/lib/api-client";
import { clientChannel } from "./client-channel.ts";

// ---- sessions ---------------------------------------------------------------

export type SessionLastRequestState = {
  agent_id?: string;
  agent_enabled?: boolean;
  model_id?: string;
  knowledge_base_ids?: string[];
  knowledge_ids?: string[];
  tag_ids?: string[];
  mcp_service_ids?: string[];
  skill_names?: string[];
  local_browser_enabled?: boolean;
  web_search_enabled?: boolean;
};

export type SessionRow = {
  id: string;
  title?: string;
  description?: string;
  created_at?: string;
  updated_at?: string;
  is_pinned?: boolean;
  last_request_state?: SessionLastRequestState;
  /** Set on a sub-chat ("chat nhỏ"): the document-assistant chat whose
   * documents it works on. */
  chat_root_id?: string;
};

type SessionListResponse = {
  success: boolean;
  data?: SessionRow[];
  total?: number;
};

export function listSessions(page = 1, pageSize = 30, source?: string, keyword?: string) {
  const params = new URLSearchParams({ page: String(page), page_size: String(pageSize) });
  if (source) params.set("source", source);
  if (keyword) params.set("keyword", keyword);
  return apiGet<SessionListResponse>(`/api/v1/sessions?${params.toString()}`);
}

/** A session whose messages contain the searched text: its newest matching
 * message as a snippet (before / match / after, "…" where cut). */
export type SessionContentHit = {
  session_id: string;
  title: string;
  chat_root_id?: string;
  message_id: string;
  role: "user" | "assistant" | string;
  matched_at: string;
  match_count: number;
  snippet: { before: string; match: string; after: string };
};

/** Search the text of the caller's own conversations (same scope as the
 * session list: Word add-in chats hidden on the web). Case-insensitive,
 * accent-sensitive; 2–200 characters. */
export function searchSessionContent(q: string, page = 1, pageSize = 8, source?: string) {
  const params = new URLSearchParams({ q, page: String(page), page_size: String(pageSize) });
  if (source) params.set("source", source);
  return apiGet<{ success: boolean; data?: SessionContentHit[]; has_more?: boolean }>(
    `/api/v1/sessions/search?${params.toString()}`,
  );
}

export function createSession(data: Record<string, unknown> = {}) {
  return apiPost<{ success: boolean; data?: { id: string } }>(`/api/v1/sessions`, data);
}

export function getSession(id: string) {
  return apiGet<{ success: boolean; data?: SessionRow }>(`/api/v1/sessions/${id}`);
}

export function updateSession(id: string, data: { title: string; description?: string }) {
  return apiPut(`/api/v1/sessions/${id}`, data);
}

export function deleteSession(id: string) {
  return apiDel(`/api/v1/sessions/${id}`);
}

export function batchDeleteSessions(ids: string[]) {
  return apiDel(`/api/v1/sessions/batch`, { ids });
}

export function deleteAllSessions() {
  return apiDel(`/api/v1/sessions/batch`, { delete_all: true });
}

export function pinSession(id: string) {
  return apiPost(`/api/v1/sessions/${id}/pin`, {});
}

export function unpinSession(id: string) {
  return apiDel(`/api/v1/sessions/${id}/pin`);
}

export function generateSessionTitle(id: string, data: Record<string, unknown>) {
  return apiPost(`/api/v1/sessions/${id}/generate_title`, data);
}

/* Fork can re-run pipeline work server-side — keep the 180s budget. */
export function forkSession(id: string, data: { message_id: string; title?: string }) {
  return apiPost(`/api/v1/sessions/${id}/fork`, data, { timeoutMs: 180_000 });
}

/** Opens a new session that carries on from `id` with its summary — the
 * way out of a session that reached its plan's per-session cap. */
export function continueSession(id: string) {
  return apiPost<{ success: boolean; data?: SessionRow }>(`/api/v1/sessions/${id}/continue`, {});
}

/** A document-assistant chat and its sub-chats ("chat nhỏ"), oldest first. */
export type SubChats = { root_id: string; chats: (SessionRow & { is_root?: boolean })[] };

export function listSubChats(id: string) {
  return apiGet<{ success: boolean; data?: SubChats }>(`/api/v1/sessions/${id}/sub-chats`);
}

/** Opens a new sub-chat of `id`'s document chat: same documents, its own
 * context, starting from a summary of `id`. */
export function createSubChat(id: string) {
  return apiPost<{ success: boolean; data?: SessionRow }>(`/api/v1/sessions/${id}/sub-chats`, {});
}

export function stopSession(id: string, messageId: string) {
  return apiPost(`/api/v1/sessions/${id}/stop`, { message_id: messageId });
}

export function clearSessionMessages(id: string) {
  return apiDel(`/api/v1/sessions/${id}/messages`);
}

import type { KnowledgeReferenceItem } from "@/components/chat/references-drawer";

// ---- messages ---------------------------------------------------------------

export type ChatMessageToolCall = {
  id?: string;
  name?: string;
  args?: Record<string, unknown>;
  /** Resolved proxy target; name/args stay the model's call for replay. */
  target?: { name?: string; args?: Record<string, unknown>; service_name?: string; tool_name?: string };
  result?: {
    success?: boolean;
    output?: string;
    data?: Record<string, unknown>;
    error?: string;
  };
  duration?: number;
};

export type ChatMessageAgentStep = {
  iteration?: number;
  /** LLM reasoning/think-phase text — the round preamble. */
  thought?: string;
  /** reasoning_content emitted by thinking-mode models. */
  reasoning_content?: string;
  /** Thought was a standalone intermediate answer, not a tool-round preamble. */
  intermediate_answer?: boolean;
  timestamp?: string;
  duration?: number;
  tool_calls?: ChatMessageToolCall[];
};

export interface ArtifactMeta {
  /* Position in the owning message's artifact list — the download endpoint
   * addresses files by it. Live `complete` events carry it; `LoadMessages`
   * history omits it, so callers normalize by array position
   * (withArtifactIndexes, mirroring the Vue `map((a,i)=>({index:i,...a}))`). */
  index?: number;
  /** `resource://<handle>` — stable identity the answer body references.
   * Empty when the deployment runs without a resource catalog. */
  handle?: string;
  /** History payloads (`LoadMessages`) serialize `Message.Artifacts` whose
   * storage reference is named `url` — same identity as `handle`. */
  url?: string;
  file_name: string;
  file_type: string;
  file_size: number;
  /** SHA-256 of the bytes: an illustration card finds its picture by it. */
  content_hash?: string;
  source_path: string;
  mod_time: string;
  created_at: string;
}

export type ChatMessageAttachment = {
  file_name?: string;
  file_type?: string;
  file_size?: number;
};

/** A word read without asking: a typo fixed (cascc → các) or, with
 * remembered, an abbreviation meaning the user picked earlier in the chat. */
export type TypoCorrection = { wrong: string; correct: string; remembered?: boolean };

function readingsOf(list: unknown, remembered: boolean): TypoCorrection[] {
  if (!Array.isArray(list)) return [];
  return list
    .filter((x): x is TypoCorrection => !!x && typeof x.wrong === "string" && typeof x.correct === "string")
    .map((x) => (remembered ? { wrong: x.wrong, correct: x.correct, remembered: true } : { wrong: x.wrong, correct: x.correct }));
}

/** The words an abbreviation_resolution payload read without asking: typo
 * fixes and meanings reused from an earlier pick in the conversation. */
export function autoCorrectionsOf(abbreviation: unknown): TypoCorrection[] | undefined {
  const a = abbreviation as { auto_corrections?: unknown; remembered_selections?: unknown } | null | undefined;
  const out = [...readingsOf(a?.auto_corrections, false), ...readingsOf(a?.remembered_selections, true)];
  return out.length > 0 ? out : undefined;
}

export type ChatMessage = {
  id?: string;
  role: "user" | "assistant" | string;
  content?: string;
  created_at?: string;
  is_completed?: boolean;
  /** Why the model left this turn without a (complete) answer (lib/turn-failure). */
  failure?: string;
  knowledge_references?: KnowledgeReferenceItem[];
  agent_steps?: ChatMessageAgentStep[];
  /** Total wall-clock time of the agent turn — shown in the steps header. */
  agent_duration_ms?: number;
  attachments?: ChatMessageAttachment[];
  /** Document assistant: editor passage the user had selected for this turn. */
  document_selection?: { text: string; paragraph_hint?: string; document_id?: string; document?: string };
  /** @-mentions sent with a user turn (type "document" = an open document). */
  mentioned_items?: { id?: string; name?: string; type?: string }[];
  /** Abbreviation gate state of the turn: auto_corrections are the words
   * read without asking (cascc → các), remembered_selections the meanings
   * reused from an earlier pick in the chat. */
  abbreviation?: { auto_corrections?: TypoCorrection[]; remembered_selections?: TypoCorrection[] };
  images?: { url?: string; caption?: string }[];
  /** Skill/tool-generated files of this turn — images render inline. */
  artifacts?: ArtifactMeta[];
  /** Owner's rating of an assistant answer: 1 helpful, -1 not helpful. */
  feedback?: MessageFeedback;
  feedback_comment?: string;
  /** Earlier conversation was summarized up to this turn (assistant rows
   * carrying a context checkpoint). */
  context_compacted?: { summary?: string; created_at?: string; degraded?: boolean };
};

export function listMessages(sessionId: string, limit = 30, beforeTime = "") {
  const qs = beforeTime
    ? `?before_time=${encodeURIComponent(beforeTime)}&limit=${limit}`
    : `?limit=${limit}`;
  return apiGet<{ success: boolean; data?: ChatMessage[] }>(`/api/v1/messages/${sessionId}/load${qs}`);
}

// ---- answer feedback --------------------------------------------------------

/** 1 = helpful, -1 = not helpful, 0 = no rating. */
export type MessageFeedback = 1 | -1 | 0;

export function setMessageFeedback(
  sessionId: string,
  messageId: string,
  value: MessageFeedback,
  comment = "",
) {
  return apiPut<{ success: boolean; data?: { feedback?: MessageFeedback; feedback_comment?: string } }>(
    `/api/v1/messages/${sessionId}/${messageId}/feedback`,
    { value, comment },
  );
}

// ---- steer (append to a running agent turn) ---------------------------------

export type SteerDelivery = "inject" | "after";

export type SteerQueueItem = {
  steer_id: string;
  content: string;
  delivery: SteerDelivery;
  mentioned_items?: unknown[];
  promoting?: boolean;
  awaitingIdleSend?: boolean;
  // True while POST /steer is in flight. The stable client UUID is also the
  // durable server ID; disable actions until its queue entry exists.
  pending?: boolean;
  failed?: boolean;
  expected_assistant_message_id?: string;
  client_id?: string;
};

/* Append a message to a running agent turn.
 * Returns { success, status: 'queued' | 'already_injected' | 'new_run', steer_id?, delivery?, assistant_message_id? }.
 * - delivery 'after' (default): waits until the current run exits, then starts a follow-up turn.
 * - delivery 'inject': the running engine injects it at the next round boundary.
 * - 'new_run': no run is live; the caller should fall back to a normal send.
 * Lookup failures (503) reject rather than returning new_run — treating them
 * as idle would start a second turn on top of the one still generating. */
export function steerSession(
  sessionId: string,
  query: string,
  mentionedItems: unknown[] = [],
  delivery: SteerDelivery = "after",
  expectedAssistantMessageId?: string,
  steerId?: string,
) {
  return apiPost(`/api/v1/sessions/${sessionId}/steer`, {
    query,
    expected_assistant_message_id: expectedAssistantMessageId,
    steer_id: steerId,
    mentioned_items: mentionedItems,
    channel: clientChannel(),
    delivery,
  });
}

/** Flip a queued after-message to inject so the running turn reads it next. */
export function promoteSteerSession(sessionId: string, steerId: string) {
  return apiPost(`/api/v1/sessions/${sessionId}/steer/${steerId}/inject`, {});
}

/** Pending overlay items for the live run. Empty when nothing is generating. */
export function listSteerSession(sessionId: string) {
  return apiGet(`/api/v1/sessions/${sessionId}/steer`);
}

/** Drop a queued overlay item so it is neither injected nor sent as a follow-up. */
export function removeSteerSession(sessionId: string, steerId: string) {
  return apiDel(`/api/v1/sessions/${sessionId}/steer/${steerId}`);
}

// ---- artifacts --------------------------------------------------------------
// The backend keeps the physical storage path private and indexes each file by
// its position (:index) in the owning assistant message. List endpoints return
// metadata only — clients must go through downloadArtifact to fetch bytes so
// ownership checks always run server-side.

export function listMessageArtifacts(sessionId: string, messageId: string) {
  return apiGet(`/api/v1/sessions/${sessionId}/messages/${messageId}/artifacts`);
}

export function listSessionArtifacts(sessionId: string) {
  return apiGet(`/api/v1/sessions/${sessionId}/artifacts`);
}

/* Streams a single artifact's bytes as a Blob for a browser download. A plain
 * `<a href>` can't carry the Bearer token; apiDownload keeps auth intact.
 * `width` asks the backend for a downscaled image variant (inline previews);
 * omit it for the original bytes (lightbox view / file download). */
export function downloadArtifact(
  sessionId: string,
  messageId: string,
  index: number,
  opts?: { width?: number },
): Promise<Blob> {
  const width = opts?.width ? `?width=${opts.width}` : "";
  return apiDownload(
    `/api/v1/sessions/${sessionId}/messages/${messageId}/artifacts/${index}/download${width}`,
  );
}

/* One finished answer as a Word file: the stored answer's Markdown, the
 * question, the time and the sources, built on the server (no model call).
 * Same ownership rule as loading the session's messages. */
export function downloadAnswerDocx(sessionId: string, messageId: string): Promise<{ blob: Blob; fileName: string | null }> {
  return apiDownloadNamed(
    `/api/v1/sessions/${encodeURIComponent(sessionId)}/messages/${encodeURIComponent(messageId)}/export.docx`,
  );
}

/* The whole conversation as a Word file (or Markdown): every turn the chat
 * shows, each answer with its sources, built on the server. Same ownership
 * rule as loading the session's messages; at most the first 2,000 messages. */
export function downloadConversation(
  sessionId: string,
  format: "docx" | "md" = "docx",
): Promise<{ blob: Blob; fileName: string | null }> {
  return apiDownloadNamed(`/api/v1/sessions/${encodeURIComponent(sessionId)}/export.${format}`);
}

// ---- artifact library (cross-session) ---------------------------------------

export interface ArtifactLibraryItem {
  session_id: string;
  session_title: string;
  message_id: string;
  index: number;
  /** `resource://<handle>` when the deployment runs a resource catalog. */
  handle?: string;
  file_name: string;
  file_type: string;
  file_size: number;
  source_path: string;
  created_at: string;
  /** How many times this file was (re)generated in its session. */
  version_count: number;
}

export interface ArtifactLibraryParams {
  keyword?: string;
  /** Extensions such as ".pdf"; empty means every type. */
  fileTypes?: string[];
  page?: number;
  pageSize?: number;
}

export interface ArtifactLibraryPage {
  success: boolean;
  data: ArtifactLibraryItem[];
  total: number;
  page: number;
  page_size: number;
}

export function listArtifactLibrary(params: ArtifactLibraryParams = {}) {
  const query = new URLSearchParams();
  const keyword = params.keyword?.trim();
  if (keyword) query.set("keyword", keyword);
  if (params.fileTypes?.length) query.set("file_types", params.fileTypes.join(","));
  if (params.page) query.set("page", String(params.page));
  if (params.pageSize) query.set("page_size", String(params.pageSize));
  const qs = query.toString();
  return apiGet<ArtifactLibraryPage>(`/api/v1/artifacts${qs ? `?${qs}` : ""}`);
}

// ---- message suggestions -----------------------------------------------------

export interface MessageSuggestionItem {
  id: string;
  text: string;
  category?: "clarify" | "deepen" | "action";
  source: "model" | "faq" | "document" | "wiki" | string;
  knowledge_base_ids?: string[];
}

export interface MessageSuggestionSet {
  id: string;
  session_id: string;
  assistant_message_id: string;
  status: "generating" | "ready" | "suppressed" | "failed";
  allow_regenerate: boolean;
  suppression_reason?: string;
  questions: MessageSuggestionItem[];
  generated_at?: string;
}

export function ensureMessageSuggestions(
  sessionId: string,
  messageId: string,
  regenerate = false,
  opts?: ApiRequestOptions,
) {
  return apiPost<{ data: MessageSuggestionSet }>(
    `/api/v1/sessions/${sessionId}/messages/${messageId}/suggestions`,
    { regenerate },
    opts,
  );
}

export function getMessageSuggestions(
  sessionId: string,
  messageId: string,
  opts?: ApiRequestOptions,
) {
  return apiGet<{ data: MessageSuggestionSet }>(
    `/api/v1/sessions/${sessionId}/messages/${messageId}/suggestions`,
    opts,
  );
}

export function recordMessageSuggestionEvent(
  sessionId: string,
  suggestionSetId: string,
  eventType: "impression" | "click" | "dismiss",
  questionId = "",
) {
  return apiPost(`/api/v1/sessions/${sessionId}/suggestion-events`, {
    suggestion_set_id: suggestionSetId,
    question_id: questionId,
    event_type: eventType,
  });
}

// ---- chat history KB (tenant-scoped) ----------------------------------------

/* knowledge_base_id is auto-managed by the backend; frontend only sets the
 * other fields. */
export interface ChatHistoryConfig {
  enabled: boolean;
  embedding_model_id: string;
  knowledge_base_id?: string; // read-only, auto-managed
}

export interface ChatHistoryKBStats {
  enabled: boolean;
  embedding_model_id?: string;
  knowledge_base_id?: string;
  knowledge_base_name?: string;
  indexed_message_count: number;
  has_indexed_messages: boolean;
}

export function getTenantChatHistoryConfig() {
  return apiGet("/api/v1/tenants/kv/chat-history-config");
}

export function updateTenantChatHistoryConfig(config: ChatHistoryConfig) {
  return apiPut("/api/v1/tenants/kv/chat-history-config", config);
}

export function getChatHistoryKBStats() {
  return apiGet("/api/v1/messages/chat-history-stats");
}

