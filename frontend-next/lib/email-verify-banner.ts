/* The app shell's reminder for an unconfirmed address: after an invite
 * sign-up the account is signed in, but the next password sign-in is
 * refused until the activation mail is opened. Pure state so it can be
 * unit-tested; the component (components/email-verify-banner.tsx) reads and
 * writes the storage. */

/** sessionStorage: the address an activation mail was just sent to (set by
 * the invite sign-up, read once by the banner for the "we sent" wording). */
export const ACTIVATION_SENT_KEY = "werag.activationMailSent";
/** sessionStorage: the reminder was dismissed for this browser session, for
 * this user id. */
export const EMAIL_VERIFY_DISMISS_KEY = "werag.emailVerifyBannerDismissed";

export type EmailVerifyBannerInput = {
  /** /auth/me email_verification_pending */
  pending: boolean;
  userId: string | null;
  email: string;
  /** ACTIVATION_SENT_KEY value */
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
