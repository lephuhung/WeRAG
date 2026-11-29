"use client";

/* Reminder in the app shell while the signed-in account's address is
 * unconfirmed (the next password sign-in would be refused): says so, offers
 * "Gửi lại thư" (POST /auth/email/resend) and can be dismissed for the
 * browser session. Right after an invite sign-up it says the activation
 * mail was just sent. The button waits out the server's one-minute resend
 * cooldown (inside it the server skips the mail and still answers success,
 * so the note after a resend never claims a mail went out for sure). The
 * session is re-read when the tab comes back, so confirming in another tab
 * hides the banner. */
import { useEffect, useRef, useState } from "react";
import { useAuth } from "@/lib/auth";
import { useT } from "@/lib/i18n";
import { resendVerificationEmail } from "@/lib/api/auth";
import { userErrorMessage } from "@/lib/user-error";
import { IconClose } from "@/components/icons";
import {
  ACTIVATION_SENT_KEY,
  EMAIL_VERIFY_DISMISS_KEY,
  emailVerifyBanner,
  parseActivationSent,
  resendWaitSeconds,
  type ActivationSent,
} from "@/lib/email-verify-banner";

/* at most one /auth/me re-read per this many ms from focus events */
const REFRESH_THROTTLE_MS = 10_000;

export function EmailVerifyBannerBar() {
  const { t } = useT();
  const { user, emailVerificationPending, refreshMe } = useAuth();
  const [loaded, setLoaded] = useState(false);
  const [sent, setSent] = useState<ActivationSent | null>(null);
  const [dismissed, setDismissed] = useState<string | null>(null);
  const [lastSentAt, setLastSentAt] = useState<number | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<string | null>(null);
  const lastRefresh = useRef(0);

  // the just-sent record is shown once: read, then removed from storage
  useEffect(() => {
    try {
      const record = parseActivationSent(sessionStorage.getItem(ACTIVATION_SENT_KEY));
      sessionStorage.removeItem(ACTIVATION_SENT_KEY);
      // a second run (React dev double effect) finds it gone: keep the first
      if (record) {
        setSent(record);
        setLastSentAt(record.at);
      }
      setDismissed(sessionStorage.getItem(EMAIL_VERIFY_DISMISS_KEY));
    } catch {
      /* private mode */
    }
    setLoaded(true);
  }, []);

  const banner = loaded
    ? emailVerifyBanner({
        pending: emailVerificationPending === true,
        userId: user?.id ?? null,
        email: user?.email ?? "",
        justSentTo: sent?.email ?? null,
        dismissedFor: dismissed,
      })
    : null;
  const visible = banner != null;

  // confirmed in another tab: re-read the session when this one comes back
  useEffect(() => {
    if (!visible) return;
    const onBack = () => {
      if (document.visibilityState !== "visible") return;
      const at = Date.now();
      if (at - lastRefresh.current < REFRESH_THROTTLE_MS) return;
      lastRefresh.current = at;
      void refreshMe();
    };
    window.addEventListener("focus", onBack);
    document.addEventListener("visibilitychange", onBack);
    return () => {
      window.removeEventListener("focus", onBack);
      document.removeEventListener("visibilitychange", onBack);
    };
  }, [visible, refreshMe]);

  const wait = resendWaitSeconds(lastSentAt, now);
  const counting = visible && wait > 0;
  // tick the countdown while it runs
  useEffect(() => {
    if (!counting) return;
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [counting]);

  if (!banner) return null;

  const dismiss = () => {
    try {
      if (user?.id) sessionStorage.setItem(EMAIL_VERIFY_DISMISS_KEY, user.id);
    } catch {
      /* private mode: hidden until reload */
    }
    setDismissed(user?.id ?? null);
  };

  const send = async () => {
    setBusy(true);
    setNote(null);
    try {
      await resendVerificationEmail(banner.email);
      const at = Date.now();
      setLastSentAt(at);
      setNow(at);
      setNote(t("evb.resentSoft", { email: banner.email }));
    } catch (err) {
      setNote(userErrorMessage(err, t, "evb.resendFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="shrink-0 px-3 pt-2 sm:px-4">
      <div
        role="status"
        className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-[12px] border border-info/30 bg-info-surface px-3.5 py-2 text-[13px] leading-relaxed text-info"
      >
        <span className="min-w-0 flex-1">
          {banner.kind === "just_sent" ? t("evb.justSent", { email: banner.email }) : t("evb.reminder", { email: banner.email })}
          {note && <span className="mt-0.5 block text-ink/80">{note}</span>}
        </span>
        <span className="ml-auto flex shrink-0 items-center gap-1.5">
          {wait > 0 ? (
            <span className="text-[12px] text-ink/70">{t("evb.resendIn", { n: wait })}</span>
          ) : (
            <button type="button" className="btn btn-sm btn-outline" disabled={busy} onClick={() => void send()}>
              {busy ? t("auth.resendBusy") : t("evb.resend")}
            </button>
          )}
          <button type="button" className="btn btn-ghost btn-sm px-1.5" aria-label={t("evb.hide")} title={t("evb.hide")} onClick={dismiss}>
            <IconClose className="h-4 w-4" />
          </button>
        </span>
      </div>
    </div>
  );
}
