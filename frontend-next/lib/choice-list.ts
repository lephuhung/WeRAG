/* A question answered by picking one option under it (document assistant):
 * "Nghị định 53 — which document?" (display_type legal_candidates) and
 * "ABC — which meaning?" / "what is the word X?" (display_type
 * abbreviation_choice). Picking an option sends option.resend as the next
 * user message and the assistant continues; an option with an input asks
 * for text first and sends its template with "{text}" filled in. Under
 * the options a free text box takes the answer none of them gives (the
 * full số hiệu or title, another meaning, a sharper question).
 *
 * The payload arrives as a tool result (live) or an agent step (history).
 * Pure helpers here; the component is choice-list.tsx.
 */

export const LEGAL_CANDIDATES_TYPE = "legal_candidates";
export const ABBREVIATION_CHOICE_TYPE = "abbreviation_choice";
/** "luật đất đai — which group?" (a broad question over dozens of documents). */
export const BROAD_QUERY_TYPE = "broad_query_clarification";
/** Another agent was asked for a Word file: switch to "Soạn thảo văn bản",
 * which drafts it from the conversation (one option per document type). */
export const AGENT_HANDOFF_TYPE = "agent_handoff";

export interface ChoiceOption {
  /** Main text of the option (a số hiệu, a full form). */
  label: string;
  /** Second line (a title, a description). */
  detail?: string;
  /** Short tag after the label (a validity status). */
  badge?: string;
  /** Whether the badge is the "good" state (in force). */
  badgeOk?: boolean;
  /** Small muted text at the end of the first line (a date). */
  meta?: string;
  /** The message to send when picked (empty for an option with an input). */
  resend: string;
  /** Placeholder of the text box shown when picked; the message is then
   * `template` with "{text}" replaced by what was typed. */
  input?: string;
  template?: string;
  /** Agent hand-off: picking opens an empty document in the document
   * assistant and drafts this type from the conversation. */
  handoff?: { templateId: string; agentId: string };
  /** The hand-off's guessed type: the main button; the others are smaller. */
  primary?: boolean;
}

/** The message an option sends: its resend, or its template filled with text. */
export function optionMessage(o: ChoiceOption, text = ""): string {
  return o.input ? (o.template ?? "").split("{text}").join(text.trim()) : o.resend;
}

/** The free answer under the options, for when none of them is what the
 * user meant. */
export interface ChoiceOther {
  /** The message sent: "{text}" replaced by what was typed. */
  template: string;
  /** Put before a typed bare number ("53/2024/NĐ-CP" → "Nghị định 53/2024/NĐ-CP"). */
  numberPrefix?: string;
}

/** The message the free answer sends. */
export function otherMessage(other: ChoiceOther, text: string): string {
  let v = text.trim();
  const prefix = other.numberPrefix?.trim();
  if (prefix && /^\d/.test(v)) v = `${prefix} ${v}`;
  return other.template.split("{text}").join(v);
}

export interface ChoiceList {
  kind: typeof LEGAL_CANDIDATES_TYPE | typeof ABBREVIATION_CHOICE_TYPE | typeof BROAD_QUERY_TYPE | typeof AGENT_HANDOFF_TYPE;
  /** What is being asked about ("Nghị định 53", "ABC"). */
  subject: string;
  /** How many options there are in all (the list may be shorter). */
  total: number;
  options: ChoiceOption[];
  /** The free text box under the options (none for the agent hand-off). */
  other?: ChoiceOther;
}

function rec(v: unknown): Record<string, unknown> | null {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
}

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function statusInForce(status: string): boolean {
  const s = status.toLowerCase();
  return s.startsWith("còn hiệu lực") || s.startsWith("chưa có hiệu lực");
}

/** Reads a choice-list payload out of tool-result data; null when it is not one. */
export function parseChoiceList(data: unknown): ChoiceList | null {
  const d = rec(data);
  if (!d) return null;
  if (d.display_type === LEGAL_CANDIDATES_TYPE) {
    const options: ChoiceOption[] = [];
    for (const raw of Array.isArray(d.candidates) ? d.candidates : []) {
      const c = rec(raw);
      if (!c || !str(c.document_number)) continue;
      const status = str(c.status);
      options.push({
        label: str(c.document_number),
        detail: str(c.title) || undefined,
        badge: status || undefined,
        badgeOk: status ? statusInForce(status) : undefined,
        meta: str(c.issued_on).slice(0, 10) || undefined,
        resend: str(c.resend) || `${str(d.query)} (${str(c.document_number)})`.trim(),
      });
    }
    if (options.length === 0) return null;
    // the typed answer takes the place of the bare reference in the question
    const query = str(d.query).trim();
    const reference = str(d.reference).trim();
    const template = !query ? "{text}" : reference && query.includes(reference) ? query.replace(reference, "{text}") : `${query} ({text})`;
    return {
      kind: LEGAL_CANDIDATES_TYPE, subject: reference, total: Number(d.total) || options.length, options,
      other: { template, numberPrefix: str(d.doc_type) || undefined },
    };
  }
  if (d.display_type === BROAD_QUERY_TYPE) {
    const options: ChoiceOption[] = [];
    for (const raw of Array.isArray(d.options) ? d.options : []) {
      const o = rec(raw);
      if (!o || !str(o.label) || !str(o.resend)) continue;
      options.push({ label: str(o.label), detail: str(o.detail) || undefined, resend: str(o.resend) });
    }
    if (options.length === 0) return null;
    return { kind: BROAD_QUERY_TYPE, subject: str(d.topic), total: options.length, options, other: { template: "{text}" } };
  }
  if (d.display_type === AGENT_HANDOFF_TYPE) {
    const agentId = str(d.target_agent_id);
    // every type, the guessed one (template_id) first
    const raw: unknown[] = Array.isArray(d.options) && d.options.length
      ? d.options
      : str(d.template_id) ? [{ template_id: d.template_id, label: d.template_name, resend: d.resend }] : [];
    const options: ChoiceOption[] = [];
    for (const r of raw) {
      const o = rec(r);
      if (!o || !agentId || !str(o.template_id) || !str(o.resend)) continue;
      options.push({
        label: str(o.label) || str(o.template_id), detail: str(o.resend), resend: str(o.resend),
        handoff: { templateId: str(o.template_id), agentId },
      });
    }
    if (options.length === 0) return null;
    const guess = str(d.template_id);
    options.sort((a, b) => Number(b.handoff?.templateId === guess) - Number(a.handoff?.templateId === guess));
    if (guess && options[0]?.handoff?.templateId === guess) options[0].primary = true;
    return { kind: AGENT_HANDOFF_TYPE, subject: str(d.target_agent_name), total: options.length, options };
  }
  if (d.display_type === ABBREVIATION_CHOICE_TYPE) {
    const options: ChoiceOption[] = [];
    for (const raw of Array.isArray(d.options) ? d.options : []) {
      const o = rec(raw);
      if (!o || !str(o.label)) continue;
      if (str(o.input) && str(o.template).includes("{text}")) {
        options.push({ label: str(o.label), detail: str(o.detail) || undefined, resend: "", input: str(o.input), template: str(o.template) });
      } else if (str(o.resend)) {
        options.push({ label: str(o.label), detail: str(o.detail) || undefined, resend: str(o.resend) });
      }
    }
    if (options.length === 0) return null;
    // the meanings card: another meaning is answered as "ABC = …"; the
    // unclear-word card already has its own "another answer" input
    const subject = str(d.subject).trim();
    const other = subject && !options.some((o) => o.input) ? { template: `${subject} = {text}` } : undefined;
    return { kind: ABBREVIATION_CHOICE_TYPE, subject, total: options.length, options, other };
  }
  return null;
}

/** Splits a history/live step list into the choice list (its last one)
 * and the steps the timeline shows. */
export function takeChoiceList<S extends object>(steps: S[] | undefined): {
  card: ChoiceList | null;
  steps: S[] | undefined;
} {
  if (!steps?.length) return { card: null, steps };
  let card: ChoiceList | null = null;
  const rest: S[] = [];
  for (const s of steps) {
    const c = parseChoiceList((s as { tool_data?: unknown }).tool_data);
    if (c) card = c;
    else rest.push(s);
  }
  return { card, steps: rest.length === steps.length ? steps : rest.length ? rest : undefined };
}
