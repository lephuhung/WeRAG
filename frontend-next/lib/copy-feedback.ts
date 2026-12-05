/* State of a copy control: idle → copied | failed → idle after a moment.
 * Each result carries a sequence number so the reset timer of an earlier
 * click can never clear the state of a later one. Pure, so it runs under
 * `node --experimental-strip-types --test lib/copy-feedback.test.ts`. */

export type CopyStatus = "idle" | "copied" | "failed";

export interface CopyFeedbackState {
  status: CopyStatus;
  /** Which control of a list the result belongs to; null for a single one. */
  key: string | null;
  seq: number;
}

/** How long the copied/failed state stays on the button. */
export const COPY_FEEDBACK_MS = 2000;

export const initialCopyFeedback: CopyFeedbackState = { status: "idle", key: null, seq: 0 };

/** The state right after a copy attempt numbered seq. */
export function copyResult(ok: boolean, key: string | null, seq: number): CopyFeedbackState {
  return { status: ok ? "copied" : "failed", key, seq };
}

/** The timer of attempt seq ran out: back to idle, unless a later attempt
 * owns the state now. */
export function copyReset(state: CopyFeedbackState, seq: number): CopyFeedbackState {
  return state.seq === seq ? { status: "idle", key: null, seq } : state;
}

/** What the control with this key shows. */
export function copyStatusFor(state: CopyFeedbackState, key: string | null = null): CopyStatus {
  return state.key === key ? state.status : "idle";
}
