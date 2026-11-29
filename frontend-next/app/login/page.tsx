"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { AuthProvider, useAuth } from "@/lib/auth";
import { useT } from "@/lib/i18n";
import { resolveOptionalNextPath, resolveSafeNextPath } from "@/lib/safe-next";
import { withNext } from "@/lib/plan-checkout";
import { takeSignedOutDisabled } from "@/lib/account-disabled";
import { IconEye } from "@/components/icons";
import { resendVerificationEmail } from "@/lib/api/auth";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";

function LoginForm() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { t } = useT();
  /* The sign-in API lives in lib/auth.tsx — the page must not re-implement
   * the token handling (it used to store the tokens itself). */
  const { login } = useAuth();
  const rawNext = searchParams.get("next");
  const next = resolveOptionalNextPath(rawNext);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [totpRequired, setTotpRequired] = useState(false);
  const [totpDigits, setTotpDigits] = useState<string[]>(Array(6).fill(""));
  /* right password, unconfirmed address: offer to resend the activation mail */
  const [unverified, setUnverified] = useState(false);
  const [resendState, setResendState] = useState<"idle" | "busy" | "done">("idle");
  const [resendNote, setResendNote] = useState<string | null>(null);
  const totpRefs = useRef<(HTMLInputElement | null)[]>([]);
  const totpCode = totpDigits.join("");

  const setDigit = useCallback((index: number, value: string) => {
    const digit = value.replace(/\D/g, "").slice(-1);
    setTotpDigits((prev) => {
      const next = [...prev];
      next[index] = digit;
      return next;
    });
    if (digit && index < 5) totpRefs.current[index + 1]?.focus();
  }, []);

  const onTotpKeyDown = (index: number, e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Backspace" && !totpDigits[index] && index > 0) {
      totpRefs.current[index - 1]?.focus();
    } else if (e.key === "ArrowLeft" && index > 0) {
      totpRefs.current[index - 1]?.focus();
    } else if (e.key === "ArrowRight" && index < 5) {
      totpRefs.current[index + 1]?.focus();
    }
  };

  const onTotpPaste = (e: React.ClipboardEvent<HTMLInputElement>) => {
    const pasted = e.clipboardData.getData("text").replace(/\D/g, "").slice(0, 6);
    if (!pasted) return;
    e.preventDefault();
    setTotpDigits((prev) => {
      const next = [...prev];
      pasted.split("").forEach((d, i) => (next[i] = d));
      return next;
    });
    totpRefs.current[Math.min(pasted.length, 5)]?.focus();
  };

  // When the full code is present after the 2FA prompt, submit on its own —
  // authenticator users expect paste-and-go.
  useEffect(() => {
    if (totpRequired && totpCode.length === 6 && !totpDigits.includes("")) {
      void submit(new Event("submit") as unknown as React.FormEvent);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [totpCode, totpRequired]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  /* A refresh refused for a locked account signs out to this page; say why
   * once. In an effect, not the state initializer, so SSR and the Strict
   * Mode double render cannot drop the one-shot note. */
  useEffect(() => {
    if (takeSignedOutDisabled()) setError(t("auth.accountDisabled"));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    setUnverified(false);
    try {
      const result = await login(email, password, totpCode);
      if (!result) {
        router.push(resolveSafeNextPath(searchParams.get("next")));
        return;
      }
      if (result.twoFactorRequired) {
        // Correct password but a 6-digit authenticator code is required.
        setTotpRequired(true);
        setError(t("auth.totpRequired"));
        return;
      }
      if (result.emailVerificationRequired) {
        setUnverified(true);
        setResendState("idle");
        setResendNote(null);
        setError(t("auth.emailNotVerified"));
        return;
      }
      if (result.loginLockedMinutes) {
        setError(t("auth.loginLocked", { minutes: result.loginLockedMinutes }));
        return;
      }
      if (result.loginBusy) {
        setError(t("auth.loginBusyRetry"));
        return;
      }
      if (result.tooManyRequests) {
        setError(t("err.tooMany"));
        return;
      }
      if (result.serverError) {
        setError(t("err.server"));
        return;
      }
      setError(
        result.error === "Invalid email or password"
          ? t("auth.loginInvalid")
          : result.error === "Account is disabled"
            ? t("auth.accountDisabled")
            : result.error,
      );
    } catch {
      setError(t("auth.loginNetwork"));
    } finally {
      setBusy(false);
    }
  };

  const resend = async () => {
    setResendState("busy");
    setResendNote(null);
    try {
      await resendVerificationEmail(email);
      setResendState("done");
      setResendNote(t("auth.resendDone"));
    } catch (err) {
      setResendState("idle");
      const key = registerErrorKey(err);
      setResendNote(key ? t(key) : userErrorMessage(err, t, "auth.forgotFailed"));
    }
  };

  return (
    <AuthShell mode="login" next={next}>
      <AuthCard
        kicker={t("auth.loginKicker")}
        title={t("auth.loginTitle")}
        subtitle={t("auth.loginSubtitle")}
        note={t("auth.loginNote")}
      >
        <form onSubmit={submit}>
          <label className="mb-4 block">
            <span className="caption mb-1.5 block text-muted">{t("auth.email")}</span>
            <input
              className="input"
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder={t("auth.emailPlaceholder")}
              autoComplete="email"
            />
          </label>
          <div className="mb-2">
            <label htmlFor="login-password" className="block">
              <span className="caption mb-1.5 block text-muted">{t("auth.password")}</span>
            </label>
            <div className="relative">
              <input
                id="login-password"
                className="input pr-12"
                type={showPassword ? "text" : "password"}
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={t("auth.passwordPlaceholder")}
                autoComplete="current-password"
              />
              <button
                type="button"
                className="absolute inset-y-0 right-1 flex w-10 items-center justify-center rounded text-muted transition-colors hover:text-ink"
                aria-label={showPassword ? t("auth.hidePassword") : t("auth.showPassword")}
                aria-pressed={showPassword}
                aria-controls="login-password"
                onClick={() => setShowPassword((visible) => !visible)}
              >
                <span className="relative" aria-hidden="true">
                  <IconEye className="h-5 w-5" />
                  {showPassword && (
                    <span className="absolute left-0 top-1/2 h-px w-5 -rotate-45 bg-current" />
                  )}
                </span>
              </button>
            </div>
          </div>
          <div className="mb-6 text-right">
            <Link
              href={email ? `/forgot-password?email=${encodeURIComponent(email)}` : "/forgot-password"}
              className="caption text-muted underline underline-offset-2 transition-colors hover:text-ink"
            >
              {t("auth.forgotPassword")}
            </Link>
          </div>
          {totpRequired && (
            <div className={styles.totp}>
              <span className="caption mb-1.5 block text-muted">{t("auth.totpLabel")}</span>
              <div className={styles.totpRow} onPaste={onTotpPaste}>
                {totpDigits.map((digit, i) => (
                  <input
                    key={i}
                    ref={(el) => {
                      totpRefs.current[i] = el;
                    }}
                    className="input h-12 max-w-[48px] px-0 text-center text-[20px] font-semibold"
                    type="text"
                    inputMode="numeric"
                    autoComplete={i === 0 ? "one-time-code" : "off"}
                    maxLength={1}
                    autoFocus={i === 0}
                    required
                    aria-label={t("auth.totpDigit", { n: i + 1 })}
                    value={digit}
                    onChange={(e) => setDigit(i, e.target.value)}
                    onKeyDown={(e) => onTotpKeyDown(i, e)}
                  />
                ))}
              </div>
            </div>
          )}
          {error && (
            <p role="alert" className={styles.error}>
              {error}
            </p>
          )}
          {unverified && (
            <div className="mb-4">
              <button
                type="button"
                className="btn btn-outline h-11 w-full"
                disabled={resendState !== "idle"}
                onClick={() => void resend()}
              >
                {resendState === "busy" ? t("auth.resendBusy") : t("auth.resendVerification")}
              </button>
              {resendNote && (
                <p role="status" className="caption mt-2 text-muted">
                  {resendNote}
                </p>
              )}
            </div>
          )}
          <button type="submit" className="btn btn-primary h-11 w-full" disabled={busy}>
            {busy ? t("auth.loginBusy") : t("auth.loginSubmit")}
          </button>
        </form>
        <div className={styles.divider}>{t("auth.or")}</div>
        {/* a visitor without an account signs up here, keeping the page
            (e.g. a plan picked on the pricing table) they were heading to */}
        <Link href={withNext("/register", next)} className="btn btn-outline h-11 w-full">
          {t("auth.createNewAccount")}
        </Link>
      </AuthCard>
    </AuthShell>
  );
}

export default function Login() {
  return (
    <AuthProvider>
      <Suspense>
        <LoginForm />
      </Suspense>
    </AuthProvider>
  );
}
