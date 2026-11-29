"use client";

/* Reminder in the app shell while the signed-in account's address is
 * unconfirmed (the next password sign-in would be refused): says so, offers
 * "Gửi lại thư" (POST /auth/email/resend) and can be dismissed for the
 * browser session. Right after an invite sign-up it says the activation
 * mail was just sent. */
import { useEffect, useState } from "react";
import { useAuth } from "@/lib/auth";
import { useT } from "@/lib/i18n";
import { resendVerificationEmail } from "@/lib/api/auth";
import { userErrorMessage } from "@/lib/user-error";
import { IconClose } from "@/components/icons";
import { ACTIVATION_SENT_KEY, EMAIL_VERIFY_DISMISS_KEY, emailVerifyBanner } from "@/lib/email-verify-banner";

function readSession(key: string): string | null {
  try {
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

export function EmailVerifyBannerBar() {
  const { t } = useT();
  const { user, emailVerificationPending } = useAuth();
  const [stored, setStored] = useState<{ sent: string | null; dismissed: string | null } | null>(null);
  const [resend, setResend] = useState<"idle" | "busy" | "done">("idle");
  const [note, setNote] = useState<string | null>(null);

  useEffect(() => {
    setStored({ sent: readSession(ACTIVATION_SENT_KEY), dismissed: readSession(EMAIL_VERIFY_DISMISS_KEY) });
  }, []);

  if (!stored) return null;
  const banner = emailVerifyBanner({
    pending: emailVerificationPending === true,
    userId: user?.id ?? null,
    email: user?.email ?? "",
    justSentTo: stored.sent,
    dismissedFor: stored.dismissed,
  });
  if (!banner) return null;

  const dismiss = () => {
    try {
      if (user?.id) sessionStorage.setItem(EMAIL_VERIFY_DISMISS_KEY, user.id);
      sessionStorage.removeItem(ACTIVATION_SENT_KEY);
    } catch {
      /* private mode: hidden until reload */
    }
    setStored({ sent: null, dismissed: user?.id ?? null });
  };

  const send = async () => {
    setResend("busy");
    setNote(null);
    try {
      await resendVerificationEmail(banner.email);
      setResend("done");
      setNote(t("evb.resent", { email: banner.email }));
    } catch (err) {
      setResend("idle");
      setNote(userErrorMessage(err, t, "evb.resendFailed"));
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
          <button type="button" className="btn btn-sm btn-outline" disabled={resend !== "idle"} onClick={() => void send()}>
            {resend === "busy" ? t("auth.resendBusy") : t("evb.resend")}
          </button>
          <button type="button" className="btn btn-ghost btn-sm px-1.5" aria-label={t("evb.hide")} title={t("evb.hide")} onClick={dismiss}>
            <IconClose className="h-4 w-4" />
          </button>
        </span>
      </div>
    </div>
  );
}
