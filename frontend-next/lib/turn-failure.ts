// A turn the language model could not answer (backend types/turn_failure.go).
// The live SSE error event carries the code as data.error_code; a reloaded
// message carries it as `failure`. Both views show the same note.

/** Failure codes; keep in sync with types.TurnFailure* in Go. */
export const TURN_FAILURE_KEYS = {
  llm_unavailable: "chat.err.llmUnavailable",
  llm_unavailable_after_search: "chat.err.llmUnavailableAfterSearch",
  // the partial answer already ends with the interruption note
  llm_interrupted: null,
} as const;

export type TurnFailureCode = keyof typeof TURN_FAILURE_KEYS;

export function isTurnFailure(code: unknown): code is TurnFailureCode {
  return typeof code === "string" && Object.prototype.hasOwnProperty.call(TURN_FAILURE_KEYS, code);
}

/**
 * The bubble state for a failed turn: always an error (no rating, no
 * follow-ups); `errorText` only when the note is not already in the answer.
 * null for anything that is not a turn failure.
 */
export function turnFailureView<K extends string>(
  code: unknown,
  tr: (key: K) => string,
): { isError: true; errorText?: string } | null {
  if (!isTurnFailure(code)) return null;
  const key = TURN_FAILURE_KEYS[code];
  return key ? { isError: true, errorText: tr(key as K) } : { isError: true };
}

/** The parts of a chat bubble the retry of a failed turn looks at. */
export type RetryableMessage = {
  id: string;
  role: "user" | "assistant";
  content: string;
  failure?: string;
  assistantMessageId?: string;
  /** Server row id of a user turn (a live bubble's `id` is a client id). */
  messageId?: string;
  attachments?: unknown[];
  document_selection?: unknown;
  document_mentions?: unknown[];
};

/**
 * How "regenerate" retries the failed turn at `index`: the stored question
 * and answer rows to delete and the question to send again, so the retry
 * replaces the pair instead of repeating the question. null when the turn
 * did not fail, either row id is unknown, or the question carried files, a
 * selection or @-mentions that a plain re-send cannot carry (deleting it
 * would lose them) — the caller then re-sends as for any other turn.
 */
export function failedTurnRetryPlan(
  messages: readonly RetryableMessage[],
  index: number,
): { query: string; userRowId: string; assistantRowId: string } | null {
  const answer = messages[index];
  const question = index > 0 ? messages[index - 1] : undefined;
  if (!answer || answer.role !== "assistant" || !isTurnFailure(answer.failure)) return null;
  if (!question || question.role !== "user" || !question.content.trim()) return null;
  if (question.attachments?.length || question.document_selection || question.document_mentions?.length) return null;
  const assistantRowId = answer.assistantMessageId;
  const userRowId = question.messageId;
  if (!assistantRowId || !userRowId) return null;
  return { query: question.content, userRowId, assistantRowId };
}
