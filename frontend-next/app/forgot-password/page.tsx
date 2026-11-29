"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { useT } from "@/lib/i18n";
import { requestPasswordReset } from "@/lib/api/auth";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";

/* Forgotten password, step 1: the address. The backend answers 200 whether
 * or not the address has an account, so the page says the same either way. */
function ForgotPasswordForm() {
  const { t } = useT();
  const searchParams = useSearchParams();
  const [email, setEmail] = useState(searchParams.get("email") ?? "");
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await requestPasswordReset(email.trim());
      setDone(true);
    } catch (err) {
      const key = registerErrorKey(err);
      setError(key ? t(key) : userErrorMessage(err, t, "auth.forgotFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthShell mode="login">
      <AuthCard kicker={t("auth.forgotKicker")} title={t("auth.forgotTitle")} subtitle={t("auth.forgotSubtitle")}>
        {done ? (
          <>
            <p role="status" className="body text-ink">
              {t("auth.forgotDone")}
            </p>
            <div className={styles.links}>
              <Link href="/login">{t("auth.goToLogin")}</Link>
            </div>
          </>
        ) : (
          <form onSubmit={submit}>
            <label className="mb-6 block">
              <span className="caption mb-1.5 block text-muted">{t("auth.email")}</span>
              <input
                className="input"
                type="email"
                required
                autoFocus
                autoComplete="email"
                placeholder={t("auth.emailPlaceholder")}
                value={email}
                onChange={(e) => setEmail(e.target.value)}
              />
            </label>
            {error && (
              <p role="alert" className={styles.error}>
                {error}
              </p>
            )}
            <button type="submit" className="btn btn-primary h-11 w-full" disabled={busy}>
              {busy ? t("auth.forgotBusy") : t("auth.forgotSubmit")}
            </button>
            <div className={styles.links}>
              <Link href="/login">{t("auth.backToLogin")}</Link>
            </div>
          </form>
        )}
      </AuthCard>
    </AuthShell>
  );
}

export default function ForgotPassword() {
  return (
    <Suspense>
      <ForgotPasswordForm />
    </Suspense>
  );
}
