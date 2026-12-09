/* The app shell's reminder for an unconfirmed address: after an invite
 * sign-up the account is signed in, but the next password sign-in is
 * refused until the activation mail is opened. Pure state so it can be
 * unit-tested; the component (components/email-verify-banner.tsx) reads and
 * writes the storage. */

/** sessionStorage: the activation mail just sent by the invite sign-up,
 * as JSON {email, at} (at = ms epoch). The banner reads it once and removes
 * it; logout removes it too (lib/auth.tsx repeats the literal). */
export const ACTIVATION_SENT_KEY = "werag.activationMailSent";

/** The server mails at most one activation mail a minute and answers a
 * resend inside that minute with a silent success
 * (types.EmailTokenResendCooldown): the button waits it out. */
export const RESEND_COOLDOWN_MS = 60_000;

export type ActivationSent = { email: string; at: number };

export function activationSentValue(email: string, at: number): string {
  return JSON.stringify({ email: email.trim(), at });
}

export function parseActivationSent(raw: string | null): ActivationSent | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as Partial<ActivationSent>;
    if (typeof v.email === "string" && v.email && typeof v.at === "number" && Number.isFinite(v.at)) {
      return { email: v.email, at: v.at };
    }
  } catch {
    /* not ours */
  }
  return null;
}

/** Whole seconds until a resend may go out (0 = now). */
export function resendWaitSeconds(lastSentAt: number | null, now: number): number {
  if (lastSentAt == null) return 0;
  const left = lastSentAt + RESEND_COOLDOWN_MS - now;
  return left > 0 ? Math.ceil(left / 1000) : 0;
}
/** sessionStorage: the reminder was dismissed for this browser session, for
 * this user id. */
export const EMAIL_VERIFY_DISMISS_KEY = "werag.emailVerifyBannerDismissed";

export type EmailVerifyBannerInput = {
  /** /auth/me email_verification_pending */
  pending: boolean;
  userId: string | null;
  email: string;
  /** the address of the ACTIVATION_SENT_KEY record */
  justSentTo: string | null;
  /** EMAIL_VERIFY_DISMISS_KEY value */
  dismissedFor: string | null;
};

export type EmailVerifyBanner = { kind: "just_sent" | "reminder"; email: string } | null;

export function emailVerifyBanner(i: EmailVerifyBannerInput): EmailVerifyBanner {
  if (!i.pending || !i.userId || !i.email) return null;
  if (i.dismissedFor === i.userId) return null;
  const sentHere = !!i.justSentTo && i.justSentTo.trim().toLowerCase() === i.email.trim().toLowerCase();
  return { kind: sentHere ? "just_sent" : "reminder", email: i.email };
}
