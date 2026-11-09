// Runs with: node --experimental-strip-types --test lib/turn-failure.test.ts
import assert from "node:assert/strict";
import { test } from "node:test";
import { failedTurnRetryPlan, isTurnFailure, turnFailureView } from "./turn-failure.ts";

const tr = (k: string) => `T(${k})`;

test("an unavailable model shows the translated note", () => {
  assert.deepEqual(turnFailureView("llm_unavailable", tr), { isError: true, errorText: "T(chat.err.llmUnavailable)" });
  assert.deepEqual(turnFailureView("llm_unavailable_after_search", tr), {
    isError: true,
    errorText: "T(chat.err.llmUnavailableAfterSearch)",
  });
});

test("an interrupted answer is an error without a second note", () => {
  assert.deepEqual(turnFailureView("llm_interrupted", tr), { isError: true });
});

test("anything else is not a turn failure", () => {
  assert.equal(turnFailureView(undefined, tr), null);
  assert.equal(turnFailureView("", tr), null);
  assert.equal(turnFailureView("toString", tr), null);
  assert.equal(isTurnFailure("other"), false);
});

test("a failed turn is retried by replacing its question and answer", () => {
  const msgs = [
    { id: "u1", role: "user" as const, content: "hỏi", messageId: "U1" },
    { id: "a1", role: "assistant" as const, content: "", failure: "llm_unavailable", assistantMessageId: "A1" },
  ];
  assert.deepEqual(failedTurnRetryPlan(msgs, 1), { query: "hỏi", userRowId: "U1", assistantRowId: "A1" });
});

test("anything a plain re-send cannot carry keeps today's retry", () => {
  const q = { id: "u1", role: "user" as const, content: "hỏi", messageId: "U1" };
  const a = { id: "a1", role: "assistant" as const, content: "", failure: "llm_interrupted", assistantMessageId: "A1" };
  // a normal answer
  assert.equal(failedTurnRetryPlan([q, { ...a, failure: undefined }], 1), null);
  // unknown failure code
  assert.equal(failedTurnRetryPlan([q, { ...a, failure: "other" }], 1), null);
  // row ids not known yet
  assert.equal(failedTurnRetryPlan([{ ...q, messageId: undefined }, a], 1), null);
  assert.equal(failedTurnRetryPlan([q, { ...a, assistantMessageId: undefined }], 1), null);
  // the question had files / a selection / @-mentions
  assert.equal(failedTurnRetryPlan([{ ...q, attachments: [{ name: "x.pdf" }] }, a], 1), null);
  assert.equal(failedTurnRetryPlan([{ ...q, document_selection: { text: "x" } }, a], 1), null);
  assert.equal(failedTurnRetryPlan([{ ...q, document_mentions: ["x.docx"] }, a], 1), null);
  // the question is not right before the answer
  assert.equal(failedTurnRetryPlan([a], 0), null);
  assert.equal(failedTurnRetryPlan([q, { ...a, failure: undefined }, a], 2), null);
});
