"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { accountErrorKey } from "@/components/settings/account-self-service";
import { useT } from "@/lib/i18n";
import { clearTokens, getTokens } from "@/lib/api-client";
import { confirmEmailChange, signedInUserId } from "@/lib/api/account";
import { userErrorMessage } from "@/lib/user-error";

/* The link of the change-email mail (?token=), sent to the new address.
 * The account's password is asked again: the link alone went to an address
 * that may have been mistyped. Every session of the account is revoked, so
 * a session of this same account in this browser is signed out; another
 * account signed in here is left alone. */
function ConfirmEmailCard() {
  const { t } = useT();
  const searchParams = useSearchParams();
  const token = searchParams.get("token") ?? "";
  const [password, setPassword] = useState("");
  const [state, setState] = useState<"form" | "busy" | "done">("form");
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(token ? null : t("auth.verifyMissingToken"));

  const submit = async () => {
    setState("busy");
    setError(null);
    const before = signedInUserId(getTokens().token);
    try {
      const r = await confirmEmailChange(token, password);
      setEmail(r.email ?? "");
      if (before && r.user_id && before === r.user_id) clearTokens();
      setState("done");
    } catch (err) {
      const key = accountErrorKey(err);
      setError(key ? t(key) : userErrorMessage(err, t, "acctSelf.confirmFailedTitle"));
      setState("form");
    }
  };

  return (
    <AuthShell mode="login">
      <AuthCard
        kicker={t("acctSelf.confirmKicker")}
        title={state === "done" ? t("acctSelf.confirmDoneTitle") : t("acctSelf.confirmTitle")}
      >
        {state === "done" ? (
          <p role="status" className="body text-ink">
            {t("acctSelf.confirmDone", { email })}
          </p>
        ) : (
          token && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (password) void submit();
              }}
            >
              <p className="caption mb-3 text-muted">{t("acctSelf.confirmPasswordHint")}</p>
              <label className="mb-4 block">
                <span className="caption mb-1.5 block text-muted">{t("acctSelf.currentPassword")}</span>
                <input className="input" type="password" autoComplete="current-password" required
                  value={password} onChange={(e) => setPassword(e.target.value)} />
              </label>
              <button type="submit" className="btn btn-primary h-11 w-full" disabled={state === "busy" || !password}>
                {state === "busy" ? t("common.loading") : t("acctSelf.confirmSubmit")}
              </button>
            </form>
          )
        )}
        {error && (
          <p role="alert" className={styles.error}>
            {error}
          </p>
        )}
        <div className={styles.links}>
          <Link href="/login">{t("auth.goToLogin")}</Link>
        </div>
      </AuthCard>
    </AuthShell>
  );
}

export default function ConfirmEmail() {
  return (
    <Suspense>
      <ConfirmEmailCard />
    </Suspense>
  );
}
