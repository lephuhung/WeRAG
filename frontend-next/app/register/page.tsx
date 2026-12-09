"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useState } from "react";
import { apiGet, apiPost, getTokens, setPersonalSpaceSelected, setTokens } from "@/lib/api-client";
import { getAuthConfig, getInvitationByToken, resendVerificationEmail } from "@/lib/api/auth";
import { acceptInvitationByToken } from "@/lib/api/tenants";
import Link from "next/link";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { useT } from "@/lib/i18n";
import { IconEye } from "@/components/icons";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";
import { DEFAULT_POST_LOGIN_ROUTE, resolveOptionalNextPath } from "@/lib/safe-next";
import { withNext } from "@/lib/plan-checkout";
import { ACTIVATION_SENT_KEY, activationSentValue } from "@/lib/email-verify-banner";
import {
  browserRefStorage,
  captureReferralFromSearch,
  clearReferralCode,
  normalizeReferralCode,
  storedReferralCode,
  tidyReferralInput,
} from "@/lib/referral-ref";
import { checkReferralCode } from "@/lib/api/referral";

function RegisterForm() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { t } = useT();
  const token = searchParams.get("token") ?? "";
  /* Where to go once signed in (a plan picked on the pricing table brings
   * the shop link): validated like the login page's ?next=. */
  const rawNext = searchParams.get("next");
  const next = resolveOptionalNextPath(rawNext);
  const [showPassword, setShowPassword] = useState(false);
  const [username, setUsername] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  /* Consent to the terms and the privacy policy (required; the backend
   * refuses a sign-up without accept_terms). */
  const [acceptTerms, setAcceptTerms] = useState(false);
  const [tenantName, setTenantName] = useState<string | null>(null);
  const [inviteOnly, setInviteOnly] = useState(false);
  const [complexPassword, setComplexPassword] = useState(false);
  /* Optional referral code: prefilled from ?ref= or the code remembered
   * from an earlier visit (then shown open), otherwise behind a "Có mã
   * giới thiệu?" button. A wrong code only gets a hint, it never blocks
   * the sign-up (the server ignores an unknown one). */
  const refParam = searchParams.get("ref") ?? "";
  const [refCode, setRefCode] = useState("");
  const [refOpen, setRefOpen] = useState(false);
  const [refInvalid, setRefInvalid] = useState(false);
  useEffect(() => {
    const storage = browserRefStorage();
    const code = captureReferralFromSearch(`?ref=${encodeURIComponent(refParam)}`, storage) || storedReferralCode(storage);
    if (code) {
      setRefCode(code);
      setRefOpen(true);
    }
  }, [refParam]);
  const checkRef = async () => {
    const tidy = tidyReferralInput(refCode);
    setRefCode(tidy);
    if (!tidy) {
      setRefInvalid(false);
      return;
    }
    const code = normalizeReferralCode(tidy);
    setRefInvalid(!code || !(await checkReferralCode(code)));
  };
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  /* Self-serve sign-up with the activation mail: the account exists but
   * cannot sign in before the link in the mail is opened. mailError is the
   * backend's note when the mail itself could not be sent. */
  const [awaitingEmail, setAwaitingEmail] = useState<{ email: string; mailError: string | null } | null>(null);
  const [resendState, setResendState] = useState<"idle" | "busy" | "done">("idle");
  const [resendNote, setResendNote] = useState<string | null>(null);
  /* Signed-in visitors landing on an invite link can join with their
   * current account (auth/me/invitations/accept-by-token) instead of
   * registering a second one — they can still opt into the form below. */
  const [hasSession] = useState(() => !!getTokens().token);
  const [useNewAccount, setUseNewAccount] = useState(false);
  const showJoinCard = !!token && hasSession && !useNewAccount;
  /* Someone already signed in who reaches the sign-up form (a plan clicked
   * before the landing page knew the session) goes on to where the link
   * was heading; invite links keep their join card. */
  useEffect(() => {
    if (!token && hasSession) router.replace(next || DEFAULT_POST_LOGIN_ROUTE);
  }, [token, hasSession, next, router]);

  useEffect(() => {
    let alive = true;
    getAuthConfig()
      .then((c) => {
        if (!alive) return;
        setInviteOnly(c.registration_mode === "invite_only");
        setComplexPassword(!!c.complex_password_enabled);
      })
      .catch(() => {});
    if (token) {
      getInvitationByToken(token)
        .then((r) => {
          if (alive && r.data?.tenant_name) setTenantName(r.data.tenant_name);
        })
        .catch(() => {});
    }
    return () => {
      alive = false;
    };
  }, [token]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const path = token ? "/api/v1/auth/register-by-invite" : "/api/v1/auth/register";
      const referral = normalizeReferralCode(refCode);
      const extra = referral ? { referral_code: referral } : {};
      const res = await apiPost<{
        success: boolean;
        message?: string;
        token?: string;
        refresh_token?: string;
        email_verification_required?: boolean;
        activation_mail_sent?: boolean;
      }>(
        path,
        token
          ? { token, username, email, password, accept_terms: acceptTerms, ...extra }
          : { username, email, password, accept_terms: acceptTerms, ...extra },
      );
      if (!res.success) throw new Error(res.message ?? t("auth.registerFailed"));
      // the account exists: the remembered code has done its job
      clearReferralCode(browserRefStorage());
      if (res.email_verification_required) {
        // The activation mail is out (or failed: the message says so);
        // signing in now would be refused until the link is opened.
        const mailFailed = !!res.message && /could not be sent/i.test(res.message);
        setAwaitingEmail({ email, mailError: mailFailed ? res.message ?? null : null });
        return;
      }
      // Self-serve registration answers with the account only (the invite
      // path also signs in): sign in with what was just typed.
      const session = res.token
        ? res
        : await apiPost<{ success: boolean; message?: string; token?: string; refresh_token?: string }>(
            "/api/v1/auth/login",
            { email, password },
          );
      if (!session.success || !session.token) {
        router.push(withNext("/login", next));
        return;
      }
      setTokens(session.token, session.refresh_token ?? "");
      // Invite sign-up: signed in, but the next password sign-in needs the
      // address confirmed; the app shell's banner says the mail was sent.
      if (res.activation_mail_sent) {
        try {
          sessionStorage.setItem(ACTIVATION_SENT_KEY, activationSentValue(email, Date.now()));
        } catch {
          /* private mode: the banner still shows its plain reminder */
        }
      }
      // Mirror persistLoginResponse: probe /auth/me, then onboard only when
      // this deployment lets users create organizations (onboarding offers
      // to skip to the chat). Otherwise a new account stays a Guest until a
      // SuperAdmin or Tenant Admin adds it to an organization, and meanwhile
      // chats with the basic assistants in the public portal.
      const me = await apiGet<{
        success: boolean;
        data?: { tenant?: unknown; capabilities?: { can_create_tenant?: boolean } };
      }>(`/api/v1/auth/me`).catch(() => null);
      const hasTenant = !!me?.data?.tenant;
      const canCreate = !!me?.data?.capabilities?.can_create_tenant;
      // a picked plan's shop link (a Tổ chức plan detours through
      // onboarding there) or any other page the visitor was heading to
      if (next) {
        router.push(next);
        return;
      }
      router.push(hasTenant ? "/platform/knowledge-bases" : canCreate ? "/onboarding/workspace" : "/platform/creatChat");
    } catch (err) {
      const key = registerErrorKey(err);
      setError(key ? t(key) : userErrorMessage(err, t, "auth.registerFailed"));
    } finally {
      setBusy(false);
    }
  };

  const joinWithSession = async () => {
    setBusy(true);
    setError(null);
    try {
      const res = await acceptInvitationByToken(token);
      if (!res.success) throw new Error(res.message ?? t("auth.joinFailed"));
      // open the organization just joined (not "Cá nhân" or another one)
      const joined = res.data?.membership?.tenant_id;
      if (joined) {
        try {
          localStorage.setItem("weknora_selected_tenant_id", String(joined));
        } catch {
          /* private mode */
        }
        setPersonalSpaceSelected(false);
      }
      router.push("/platform/knowledge-bases");
    } catch (err) {
      setError(userErrorMessage(err, t, "auth.joinFailed"));
    } finally {
      setBusy(false);
    }
  };

  const resend = async () => {
    if (!awaitingEmail) return;
    setResendState("busy");
    setResendNote(null);
    try {
      await resendVerificationEmail(awaitingEmail.email);
      setResendState("done");
      setResendNote(t("auth.resendDone"));
    } catch (err) {
      setResendState("idle");
      const key = registerErrorKey(err);
      setResendNote(key ? t(key) : userErrorMessage(err, t, "auth.forgotFailed"));
    }
  };

  const tenant = tenantName ?? t("auth.orgFallback");

  if (awaitingEmail) {
    return (
      <AuthShell mode="register" next={next}>
        <AuthCard
          kicker={t("auth.registerKicker")}
          title={t("auth.checkInboxTitle")}
          subtitle={t("auth.checkInboxSubtitle", { email: awaitingEmail.email })}
        >
          {awaitingEmail.mailError && (
            <p role="alert" className={styles.error}>
              {t("auth.checkInboxMailFailed")}
            </p>
          )}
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
          <div className={styles.links}>
            <Link href={withNext("/login", next)}>{t("auth.goToLogin")}</Link>
          </div>
        </AuthCard>
      </AuthShell>
    );
  }

  return (
    <AuthShell mode="register" next={next}>
      <AuthCard
        kicker={t("auth.registerKicker")}
        title={token ? t("auth.joinOrgTitle") : t("auth.createAccountTitle")}
        subtitle={
          token
            ? showJoinCard
              ? t("auth.joinOrgSubtitleSession", { tenant })
              : t("auth.joinOrgSubtitle", { tenant })
            : t("auth.createAccountSubtitle")
        }
        note={t("auth.registerNote")}
      >
        {inviteOnly && !token ? (
          <div role="status" className={styles.error}>
            {t("auth.inviteOnly")}
            <div className={styles.links}>
              <Link href={withNext("/login", next)}>{t("auth.backToLogin")}</Link>
            </div>
          </div>
        ) : showJoinCard ? (
          <>
            {error && (
              <p role="alert" className={styles.error}>
                {error}
              </p>
            )}
            <button
              type="button"
              className="btn btn-primary h-11 w-full"
              disabled={busy}
              onClick={() => void joinWithSession()}
            >
              {busy ? t("auth.joiningBusy") : t("auth.joinOrgSubmit")}
            </button>
            <button
              type="button"
              className="btn btn-outline h-11 w-full"
              onClick={() => setUseNewAccount(true)}
            >
              {t("auth.createNewAccount")}
            </button>
          </>
        ) : (
          <form onSubmit={submit}>
            <label className="mb-4 block">
              <span className="caption mb-1.5 block text-muted">{t("auth.username")}</span>
              <input
                className="input"
                autoComplete="username"
                placeholder={t("auth.usernamePlaceholder")}
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
              />
            </label>
            <label className="mb-4 block">
              <span className="caption mb-1.5 block text-muted">{t("auth.email")}</span>
              <input
                className="input"
                type="email"
                autoComplete="email"
                placeholder={t("auth.emailPlaceholder")}
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
              />
            </label>
            {/* a div, not a wrapping <label>: the toggle button's name must
                not become part of the password field's label (login page
                markup) */}
            <div className="mb-6">
              <label htmlFor="register-password" className="caption mb-1.5 block text-muted">
                {t("auth.password")}
              </label>
              <div className="relative">
                <input
                  id="register-password"
                  className="input pr-12"
                  type={showPassword ? "text" : "password"}
                  autoComplete="new-password"
                  placeholder={t("auth.passwordPlaceholderNew")}
                  required
                  aria-describedby="register-password-rule"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <button
                  type="button"
                  className="absolute inset-y-0 right-1 flex w-10 items-center justify-center rounded text-muted transition-colors hover:text-ink"
                  aria-label={showPassword ? t("auth.hidePassword") : t("auth.showPassword")}
                  aria-pressed={showPassword}
                  aria-controls="register-password"
                  onClick={() => setShowPassword((visible) => !visible)}
                >
                  <span className="relative" aria-hidden="true">
                    <IconEye className="h-5 w-5" />
                    {showPassword && <span className="absolute left-0 top-1/2 h-px w-5 -rotate-45 bg-current" />}
                  </span>
                </button>
              </div>
              <p id="register-password-rule" className="caption mt-1.5 text-muted">
                {t(complexPassword ? "auth.passwordRuleComplex" : "auth.passwordRule")}
              </p>
            </div>
            <div className="mb-5">
              {refOpen ? (
                <>
                  <label htmlFor="register-referral" className="caption mb-1.5 block text-muted">
                    {t("ref.signup.label")}
                  </label>
                  <input
                    id="register-referral"
                    className="input uppercase"
                    autoComplete="off"
                    spellCheck={false}
                    maxLength={16}
                    placeholder={t("ref.signup.placeholder")}
                    aria-describedby="register-referral-hint"
                    aria-invalid={refInvalid || undefined}
                    value={refCode}
                    onChange={(e) => {
                      setRefCode(e.target.value);
                      setRefInvalid(false);
                    }}
                    onBlur={() => void checkRef()}
                  />
                  <p id="register-referral-hint" className={`caption mt-1.5 ${refInvalid ? "text-warning" : "text-muted"}`}>
                    {refInvalid ? t("ref.signup.invalid") : t("ref.signup.hint")}
                  </p>
                </>
              ) : (
                <button type="button" className="caption text-muted underline underline-offset-2 hover:text-ink" onClick={() => setRefOpen(true)}>
                  {t("ref.signup.toggle")}
                </button>
              )}
            </div>
            <label className="mb-5 flex items-start gap-2.5">
              <input
                type="checkbox"
                className="mt-0.5 h-4 w-4 shrink-0"
                required
                checked={acceptTerms}
                onChange={(e) => setAcceptTerms(e.target.checked)}
              />
              <span className="caption text-muted">
                {t("auth.acceptTermsPrefix")}
                <Link href="/dieu-khoan" target="_blank" rel="noopener" className="underline hover:text-ink">
                  {t("auth.acceptTermsTerms")}
                </Link>
                {t("auth.acceptTermsAnd")}
                <Link href="/chinh-sach-bao-mat" target="_blank" rel="noopener" className="underline hover:text-ink">
                  {t("auth.acceptTermsPrivacy")}
                </Link>
                {t("auth.acceptTermsSuffix")}
              </span>
            </label>
            {error && (
              <p role="alert" className={styles.error}>
                {error}
              </p>
            )}
            <button type="submit" className="btn btn-primary h-11 w-full" disabled={busy || !acceptTerms}>
              {busy
                ? t("auth.registerBusy")
                : token
                  ? t("auth.registerJoinSubmit")
                  : t("auth.registerSubmit")}
            </button>
          </form>
        )}
      </AuthCard>
    </AuthShell>
  );
}

export default function Register() {
  return (
    <Suspense>
      <RegisterForm />
    </Suspense>
  );
}
