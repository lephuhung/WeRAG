"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useEffect, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { useT } from "@/lib/i18n";
import { getAuthConfig, resetPasswordWithToken } from "@/lib/api/auth";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";
import { IconEye } from "@/components/icons";

/* Forgotten password, step 2: the link from the mail (?token=) and the new
 * password. The token is spent on success; a used or stale link says so and
 * points back to step 1. */
function ResetPasswordForm() {
  const { t } = useT();
  const searchParams = useSearchParams();
  const token = searchParams.get("token") ?? "";
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [complexPassword, setComplexPassword] = useState(false);
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    getAuthConfig()
      .then((c) => {
        if (alive) setComplexPassword(!!c.complex_password_enabled);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (password !== confirm) {
      setError(t("auth.passwordMismatch"));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await resetPasswordWithToken(token, password);
      setDone(true);
    } catch (err) {
      const key = registerErrorKey(err);
      setError(key ? t(key) : userErrorMessage(err, t, "auth.resetFailed"));
    } finally {
      setBusy(false);
    }
  };

  const invalidLink = error === t("auth.linkInvalid") || error === t("auth.linkExpired");

  return (
    <AuthShell mode="login">
      <AuthCard kicker={t("auth.resetKicker")} title={t("auth.resetTitle")} subtitle={done ? undefined : t("auth.resetSubtitle")}>
        {done ? (
          <>
            <p role="status" className="body text-ink">
              {t("auth.resetDone")}
            </p>
            <div className={styles.links}>
              <Link href="/login">{t("auth.goToLogin")}</Link>
            </div>
          </>
        ) : !token ? (
          <>
            <p role="alert" className={styles.error}>
              {t("auth.resetMissingToken")}
            </p>
            <div className={styles.links}>
              <Link href="/forgot-password">{t("auth.requestNewLink")}</Link>
            </div>
          </>
        ) : (
          <form onSubmit={submit}>
            <div className="mb-4">
              <label htmlFor="reset-password" className="caption mb-1.5 block text-muted">
                {t("auth.newPassword")}
              </label>
              <div className="relative">
                <input
                  id="reset-password"
                  className="input pr-12"
                  type={showPassword ? "text" : "password"}
                  autoComplete="new-password"
                  placeholder={t("auth.passwordPlaceholderNew")}
                  required
                  autoFocus
                  aria-describedby="reset-password-rule"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <button
                  type="button"
                  className="absolute inset-y-0 right-1 flex w-10 items-center justify-center rounded text-muted transition-colors hover:text-ink"
                  aria-label={showPassword ? t("auth.hidePassword") : t("auth.showPassword")}
                  aria-pressed={showPassword}
                  aria-controls="reset-password"
                  onClick={() => setShowPassword((visible) => !visible)}
                >
                  <span className="relative" aria-hidden="true">
                    <IconEye className="h-5 w-5" />
                    {showPassword && <span className="absolute left-0 top-1/2 h-px w-5 -rotate-45 bg-current" />}
                  </span>
                </button>
              </div>
              <p id="reset-password-rule" className="caption mt-1.5 text-muted">
                {t(complexPassword ? "auth.passwordRuleComplex" : "auth.passwordRule")}
              </p>
            </div>
            <label className="mb-6 block">
              <span className="caption mb-1.5 block text-muted">{t("auth.confirmPassword")}</span>
              <input
                className="input"
                type={showPassword ? "text" : "password"}
                autoComplete="new-password"
                required
                value={confirm}
                onChange={(e) => setConfirm(e.target.value)}
              />
            </label>
            {error && (
              <p role="alert" className={styles.error}>
                {error}
              </p>
            )}
            <button type="submit" className="btn btn-primary h-11 w-full" disabled={busy}>
              {busy ? t("auth.resetBusy") : t("auth.resetSubmit")}
            </button>
            <div className={styles.links}>
              {invalidLink ? (
                <Link href="/forgot-password">{t("auth.requestNewLink")}</Link>
              ) : (
                <Link href="/login">{t("auth.backToLogin")}</Link>
              )}
            </div>
          </form>
        )}
      </AuthCard>
    </AuthShell>
  );
}

export default function ResetPassword() {
  return (
    <Suspense>
      <ResetPasswordForm />
    </Suspense>
  );
}
