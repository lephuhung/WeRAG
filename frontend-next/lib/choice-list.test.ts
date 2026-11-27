// Runs with: node --experimental-strip-types --test lib/choice-list.test.ts
import assert from "node:assert/strict";
import { test } from "node:test";
import { AGENT_HANDOFF_TYPE, otherMessage, parseChoiceList, takeChoiceList } from "./choice-list.ts";

const named = {
  display_type: AGENT_HANDOFF_TYPE, target_agent_id: "builtin-document-assistant", target_agent_name: "Soạn thảo văn bản",
  template_id: "ke-hoach", template_name: "Kế hoạch", resend: "Soạn kế hoạch từ nội dung đã trao đổi", from_conversation: true,
};

test("a hand-off card naming the type is one switch option (older payload without options)", () => {
  const c = parseChoiceList(named);
  assert.equal(c?.kind, AGENT_HANDOFF_TYPE);
  assert.equal(c?.options.length, 1);
  assert.deepEqual(c?.options[0].handoff, { templateId: "ke-hoach", agentId: "builtin-document-assistant" });
  assert.equal(c?.options[0].resend, "Soạn kế hoạch từ nội dung đã trao đổi");
  assert.equal(c?.options[0].label, "Kế hoạch");
});

test("with no type named, one option per type", () => {
  const c = parseChoiceList({
    ...named, template_id: "", resend: undefined,
    options: [
      { template_id: "cong-van", label: "Công văn", resend: "Soạn công văn từ nội dung đã trao đổi" },
      { template_id: "bao-cao", label: "Báo cáo", resend: "Soạn báo cáo từ nội dung đã trao đổi" },
      { template_id: "", label: "x", resend: "y" },
    ],
  });
  assert.deepEqual(c?.options.map((o) => o.handoff?.templateId), ["cong-van", "bao-cao"]);
});

test("a hand-off card with no target agent is not shown", () => {
  assert.equal(parseChoiceList({ ...named, target_agent_id: "" }), null);
});

test("history steps keep the card out of the timeline", () => {
  const { card, steps } = takeChoiceList([{ tool_data: named }, { tool_data: { display_type: "x" } }]);
  assert.equal(card?.kind, AGENT_HANDOFF_TYPE);
  assert.equal(steps?.length, 1);
});

test("the guessed type comes first and is the main button; the other types follow", () => {
  const c = parseChoiceList({
    ...named,
    options: [
      { template_id: "cong-van", label: "Công văn", resend: "Soạn công văn từ nội dung đã trao đổi" },
      { template_id: "ke-hoach", label: "Kế hoạch", resend: "Soạn kế hoạch từ nội dung đã trao đổi" },
      { template_id: "bao-cao", label: "Báo cáo", resend: "Soạn báo cáo từ nội dung đã trao đổi" },
    ],
  });
  assert.deepEqual(c?.options.map((o) => [o.handoff?.templateId, !!o.primary]), [["ke-hoach", true], ["cong-van", false], ["bao-cao", false]]);
});

test("a legal card takes a free answer in place of the bare reference", () => {
  const c = parseChoiceList({
    display_type: "legal_candidates", query: "Nghị định 53 quy định gì?", reference: "Nghị định 53", doc_type: "Nghị định", total: 2,
    candidates: [{ document_number: "53/2022/NĐ-CP", title: "A", resend: "Nghị định 53/2022/NĐ-CP quy định gì?" }],
  });
  assert.ok(c?.other);
  assert.equal(otherMessage(c!.other!, " 53/2024/NĐ-CP "), "Nghị định 53/2024/NĐ-CP quy định gì?");
  assert.equal(otherMessage(c!.other!, "nghị định về an ninh mạng"), "nghị định về an ninh mạng quy định gì?");
});

test("a meanings card answers another meaning as 'ABC = …'; the unclear-word card keeps its own input", () => {
  const meanings = parseChoiceList({
    display_type: "abbreviation_choice", subject: "ATTT",
    options: [{ label: "An toàn thông tin", resend: "ATTT = An toàn thông tin" }],
  });
  assert.equal(otherMessage(meanings!.other!, "An toàn thực tập"), "ATTT = An toàn thực tập");
  const word = parseChoiceList({
    display_type: "abbreviation_choice", subject: "cascc",
    options: [{ label: "Khác", input: "Nhập…", template: "cascc → {text}" }],
  });
  assert.equal(word?.other, undefined);
});

test("a broad-question card sends the free answer as typed; the hand-off has no free answer", () => {
  const broad = parseChoiceList({ display_type: "broad_query_clarification", topic: "đất đai", options: [{ label: "x", resend: "y" }] });
  assert.equal(otherMessage(broad!.other!, "Luật Đất đai 2024 điều 5"), "Luật Đất đai 2024 điều 5");
  assert.equal(parseChoiceList(named)?.other, undefined);
});
